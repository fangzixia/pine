// Package auth 提供多租户用户认证（Argon2id / GitHub OAuth）、组织 RBAC 校验与 AES-256-GCM 密钥库管理。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
	"matrix/internal/apperr"
	"matrix/internal/crypto"
	"matrix/internal/domain"
)

// SessionCookieName 定义控制台认证会话 Cookie 名称。
const SessionCookieName = "matrix_session"

// CSRFCookieName 定义客户端读取并回传的 CSRF 双提交 Cookie 名称（非 HttpOnly）。
const CSRFCookieName = "matrix_csrf"

// CSRFHeaderName 定义写请求必须携带的 CSRF 请求头。
const CSRFHeaderName = "X-CSRF-Token"

// CSRFForSession 由会话令牌确定性派生 CSRF 令牌：攻击者无法读取同源会话 Cookie，也就无法伪造该头。
func CSRFForSession(rawToken string) string {
	sum := sha256.Sum256([]byte("matrix-csrf:" + rawToken))
	return hex.EncodeToString(sum[:])
}

// 登录失败限流参数：同一邮箱 + 来源 IP 在窗口期内连续失败达到阈值后临时锁定，抵御暴力破解。
const (
	loginMaxFailures  = 5
	loginLockWindow   = 15 * time.Minute
	loginFailureTTL   = 15 * time.Minute
	loginLimiterSweep = 5 * time.Minute
)

type loginAttempt struct {
	failures    int
	lockedUntil time.Time
	lastSeen    time.Time
}

// OrgContext 保存当前请求经认证后的租户与角色上下文。
type OrgContext struct {
	UserID         string `json:"user_id"`
	Email          string `json:"email"`
	DisplayName    string `json:"display_name"`
	OrganizationID string `json:"organization_id"`
	OrgName        string `json:"org_name"`
	Role           string `json:"role"` // owner | admin | member
	PlatformRole   string `json:"platform_role,omitempty"`
	OrgStatus      string `json:"org_status,omitempty"`
	// Permissions 与 AuthzVersion 仅在 /auth/me 响应中填充，供前端按权限控制界面显隐。
	Permissions  []string `json:"permissions,omitempty"`
	AuthzVersion int      `json:"authz_version,omitempty"`
}

// IsSystemAdmin 判断当前用户是否拥有平台级系统管理员角色。
func (o *OrgContext) IsSystemAdmin() bool {
	return o != nil && o.PlatformRole == "system_admin"
}

// Store 定义认证与密钥库所需的消费侧持久化接口。
type Store interface {
	RegisterUserWithDefaultOrg(ctx context.Context, email, passwordHash, displayName, orgName, orgSlug string, initialCreditsMicros int64) (userID, orgID string, err error)
	FindUserByEmail(ctx context.Context, email string) (userID, passwordHash, displayName string, err error)
	CreateSession(ctx context.Context, userID, orgID string, tokenHash []byte, userAgent, ip string, expiresAt time.Time) (sessionID string, err error)
	ResolveSession(ctx context.Context, tokenHash []byte) (*OrgContext, error)
	// ResolvePlatformSession 仅按会话与用户解析平台管理员上下文，不要求当前用户仍是激活组织的成员。
	ResolvePlatformSession(ctx context.Context, tokenHash []byte) (*OrgContext, error)
	SwitchSessionOrg(ctx context.Context, tokenHash []byte, orgID string) error
	// SetUserPlatformRoleByEmail 用于按引导邮箱授予系统管理员角色（幂等）。
	SetUserPlatformRoleByEmail(ctx context.Context, email, role string) error
	DeleteSession(ctx context.Context, tokenHash []byte) error
	// 账号自助能力：一次性令牌、密码与资料均由账号本人维护，组织与平台管理员不代管凭证。
	CreateAccountToken(ctx context.Context, userID, purpose string, tokenHash []byte, expiresAt time.Time) error
	ConsumeAccountToken(ctx context.Context, tokenHash []byte, newPasswordHash string, now time.Time) (userID string, err error)
	GetUserPasswordHash(ctx context.Context, userID string) (string, error)
	UpdateUserPassword(ctx context.Context, userID, passwordHash string, keepSessionTokenHash []byte) error
	UpdateUserProfile(ctx context.Context, userID string, displayName, email *string) (newEmail, newDisplayName string, err error)
	ListUserOrgs(ctx context.Context, userID string) ([]domain.Organization, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]OrgMember, error)
	SaveSecret(ctx context.Context, orgID, projectID, scope, kind, name string, ciphertext, nonce []byte, expiresAt *time.Time, createdBy string) (domain.SecretMeta, error)
	ListSecrets(ctx context.Context, orgID string) ([]domain.SecretMeta, error)
	GetEncryptedSecret(ctx context.Context, orgID, secretID string) (ciphertext, nonce []byte, err error)
}

// OrgMember 表示组织成员视图模型。
type OrgMember struct {
	UserID      string `json:"user_id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	// PendingActivation 表示账号尚未激活：密码由账号本人通过激活邮件设置后方可登录。
	PendingActivation bool      `json:"pending_activation"`
	JoinedAt          time.Time `json:"joined_at"`
}

// 账号一次性令牌用途。
const (
	AccountTokenActivate      = "activate"
	AccountTokenPasswordReset = "password_reset"
)

// ProfilePatch 表示账号本人可修改的资料字段；nil 表示不修改。
type ProfilePatch struct {
	DisplayName     *string
	Email           *string
	CurrentPassword string
}

// Service 封装认证、会话管理、组织切换与统一密钥保管箱业务。
type Service struct {
	store  Store
	cipher *crypto.Cipher

	loginMu        sync.Mutex
	loginAttempts  map[string]*loginAttempt
	lastSweep      time.Time
	forgotMu       sync.Mutex
	forgotAttempts map[string][]time.Time

	adminMu             sync.RWMutex
	platformAdminEmails map[string]bool
}

// NewService 创建认证与密钥库服务实例。
func NewService(store Store, cipher *crypto.Cipher) *Service {
	return &Service{
		store:               store,
		cipher:              cipher,
		loginAttempts:       make(map[string]*loginAttempt),
		forgotAttempts:      make(map[string][]time.Time),
		platformAdminEmails: make(map[string]bool),
	}
}

// SetPlatformAdminEmails 设置启动引导用的系统管理员邮箱名单；命中的新注册账号会自动授予 system_admin。
func (s *Service) SetPlatformAdminEmails(emails []string) {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	s.platformAdminEmails = make(map[string]bool, len(emails))
	for _, raw := range emails {
		email := strings.ToLower(strings.TrimSpace(raw))
		if email != "" {
			s.platformAdminEmails[email] = true
		}
	}
}

func (s *Service) isBootstrapAdminEmail(email string) bool {
	s.adminMu.RLock()
	defer s.adminMu.RUnlock()
	return s.platformAdminEmails[strings.ToLower(strings.TrimSpace(email))]
}

func loginAttemptKey(email, ip string) string {
	return strings.ToLower(strings.TrimSpace(email)) + "|" + strings.TrimSpace(ip)
}

// checkLoginLocked 在密码校验前检查该邮箱与来源 IP 是否处于失败锁定中。
func (s *Service) checkLoginLocked(email, ip string) error {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	if s.lastSweep.IsZero() || now.Sub(s.lastSweep) > loginLimiterSweep {
		for key, att := range s.loginAttempts {
			if now.Sub(att.lastSeen) > loginFailureTTL && now.After(att.lockedUntil) {
				delete(s.loginAttempts, key)
			}
		}
		s.lastSweep = now
	}
	att, ok := s.loginAttempts[loginAttemptKey(email, ip)]
	if !ok {
		return nil
	}
	if now.Before(att.lockedUntil) {
		remaining := att.lockedUntil.Sub(now)
		secs := int((remaining + time.Second - 1) / time.Second)
		return apperr.New(http.StatusTooManyRequests, "LOGIN_RATE_LIMITED",
			fmt.Sprintf("登录失败次数过多，请在 %d 秒后重试", secs))
	}
	return nil
}

// recordLoginFailure 记录一次失败尝试，达到阈值后锁定该邮箱 + IP 组合。
func (s *Service) recordLoginFailure(email, ip string) {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	now := time.Now()
	key := loginAttemptKey(email, ip)
	att, ok := s.loginAttempts[key]
	if !ok || now.Sub(att.lastSeen) > loginFailureTTL {
		att = &loginAttempt{}
		s.loginAttempts[key] = att
	}
	att.failures++
	att.lastSeen = now
	if att.failures >= loginMaxFailures {
		att.lockedUntil = now.Add(loginLockWindow)
		att.failures = 0
	}
}

// resetLoginFailures 在登录成功后清除该邮箱 + IP 的失败计数。
func (s *Service) resetLoginFailures(email, ip string) {
	s.loginMu.Lock()
	delete(s.loginAttempts, loginAttemptKey(email, ip))
	s.loginMu.Unlock()
}

// Register 注册新用户并自动初始化默认个人组织与初始 Credits。
func (s *Service) Register(ctx context.Context, email, password, displayName string) (*OrgContext, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return nil, "", apperr.Validation("请输入有效的邮箱地址", map[string]string{"email": "邮箱格式无效"})
	}
	if len(password) < 8 {
		return nil, "", apperr.Validation("密码长度不能少于 8 位", map[string]string{"password": "至少 8 位字符"})
	}
	if strings.TrimSpace(displayName) == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}

	hash, err := HashPassword(password)
	if err != nil {
		return nil, "", fmt.Errorf("密码哈希失败: %w", err)
	}

	orgName := displayName + " Workspace"
	orgSlug := sanitizeSlug(displayName) + "-" + randomSuffix(4)
	// 新组织赠送 10,000 Credits（1 Credit = 1,000,000 micros）。
	const initialCreditsMicros int64 = 10_000 * 1_000_000

	userID, orgID, err := s.store.RegisterUserWithDefaultOrg(ctx, email, hash, displayName, orgName, orgSlug, initialCreditsMicros)
	if err != nil {
		return nil, "", err
	}
	platformRole := ""
	if s.isBootstrapAdminEmail(email) {
		if grantErr := s.store.SetUserPlatformRoleByEmail(ctx, email, "system_admin"); grantErr == nil {
			platformRole = "system_admin"
		}
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return nil, "", err
	}
	if _, err := s.store.CreateSession(ctx, userID, orgID, tokenHash, "", "", time.Now().Add(7*24*time.Hour)); err != nil {
		return nil, "", fmt.Errorf("创建登录会话失败: %w", err)
	}

	return &OrgContext{
		UserID:         userID,
		Email:          email,
		DisplayName:    displayName,
		OrganizationID: orgID,
		OrgName:        orgName,
		Role:           "owner",
		PlatformRole:   platformRole,
		OrgStatus:      "active",
	}, rawToken, nil
}

// OrgOption 表示登录时供用户选择的所属组织。
type OrgOption struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

// ListLoginOrgs 返回用户可登录进入的组织列表（按创建顺序）。
func (s *Service) ListLoginOrgs(ctx context.Context, userID string) ([]OrgOption, error) {
	orgs, err := s.store.ListUserOrgs(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgOption, 0, len(orgs))
	for _, o := range orgs {
		out = append(out, OrgOption{ID: o.ID, Slug: o.Slug, Name: o.Name})
	}
	return out, nil
}

// Login 校验邮箱与 Argon2id 密码并签发会话令牌；同一邮箱 + IP 连续失败 5 次将临时锁定 15 分钟。
// 账号属于多个组织且未指定 organizationID 时，不创建会话，返回可选组织列表供登录页选择。
func (s *Service) Login(ctx context.Context, email, password, orgID, userAgent, ip string) (*OrgContext, string, []OrgOption, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if err := s.checkLoginLocked(email, ip); err != nil {
		return nil, "", nil, err
	}
	userID, hash, displayName, err := s.store.FindUserByEmail(ctx, email)
	if err != nil {
		s.recordLoginFailure(email, ip)
		return nil, "", nil, apperr.Unauthorized("邮箱或密码错误")
	}
	if hash == "" || !VerifyPassword(password, hash) {
		s.recordLoginFailure(email, ip)
		return nil, "", nil, apperr.Unauthorized("邮箱或密码错误")
	}
	s.resetLoginFailures(email, ip)

	orgs, err := s.store.ListUserOrgs(ctx, userID)
	if err != nil || len(orgs) == 0 {
		return nil, "", nil, apperr.Forbidden("当前账号尚未加入任何组织，请联系组织管理员或平台管理员")
	}
	selectedOrgID := strings.TrimSpace(orgID)
	if selectedOrgID != "" {
		allowed := false
		for _, o := range orgs {
			if o.ID == selectedOrgID {
				allowed = true
				break
			}
		}
		if !allowed {
			return nil, "", nil, apperr.Forbidden("您不是所选组织的成员，无法登录该组织")
		}
	} else if len(orgs) > 1 {
		options := make([]OrgOption, 0, len(orgs))
		for _, o := range orgs {
			options = append(options, OrgOption{ID: o.ID, Slug: o.Slug, Name: o.Name})
		}
		return nil, "", options, nil
	} else {
		selectedOrgID = orgs[0].ID
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return nil, "", nil, err
	}
	if _, err := s.store.CreateSession(ctx, userID, selectedOrgID, tokenHash, userAgent, ip, time.Now().Add(7*24*time.Hour)); err != nil {
		return nil, "", nil, fmt.Errorf("创建登录会话失败: %w", err)
	}

	orgCtx, err := s.store.ResolveSession(ctx, tokenHash)
	if err != nil {
		return nil, "", nil, err
	}
	orgCtx.DisplayName = displayName
	return orgCtx, rawToken, nil, nil
}

// SessionTokenFromRequest 从请求 Cookie 或 Authorization Bearer 头中提取原始会话令牌。
func SessionTokenFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if c, err := r.Cookie(SessionCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	return ""
}

// ResolveRequest 从 HTTP Cookie 或 Authorization Bearer 提取并校验当前租户上下文。
func (s *Service) ResolveRequest(ctx context.Context, r *http.Request) (*OrgContext, error) {
	rawToken := SessionTokenFromRequest(r)
	if rawToken == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	orgCtx, err := s.store.ResolveSession(ctx, crypto.HashToken(rawToken))
	if err != nil {
		return nil, apperr.Unauthorized("登录会话已失效，请重新登录")
	}
	return orgCtx, nil
}

// ResolvePlatformRequest 解析仅用于 /api/v1/admin/* 的平台管理员上下文：不要求组织成员关系，也不受组织停用影响。
func (s *Service) ResolvePlatformRequest(ctx context.Context, r *http.Request) (*OrgContext, error) {
	rawToken := SessionTokenFromRequest(r)
	if rawToken == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	orgCtx, err := s.store.ResolvePlatformSession(ctx, crypto.HashToken(rawToken))
	if err != nil {
		return nil, apperr.Unauthorized("登录会话已失效，请重新登录")
	}
	return orgCtx, nil
}

// Logout 吊销请求携带的会话：删除服务端会话记录，使旧 Cookie 或 Bearer Token 立即失效。
func (s *Service) Logout(ctx context.Context, r *http.Request) error {
	rawToken := SessionTokenFromRequest(r)
	if rawToken == "" {
		return nil
	}
	return s.store.DeleteSession(ctx, crypto.HashToken(rawToken))
}

// SwitchOrg 切换当前会话激活的所属组织。
func (s *Service) SwitchOrg(ctx context.Context, rawToken, orgID string) error {
	if strings.TrimSpace(rawToken) == "" || strings.TrimSpace(orgID) == "" {
		return apperr.BadRequest("INVALID_ORG_SWITCH", "缺少有效的会话或目标组织 ID")
	}
	return s.store.SwitchSessionOrg(ctx, crypto.HashToken(rawToken), orgID)
}

const (
	activationTokenTTL    = 7 * 24 * time.Hour
	passwordResetTokenTTL = 30 * time.Minute
	forgotMaxPerWindow    = 5
	forgotWindow          = 15 * time.Minute
)

// validateAccountPassword 校验账号本人设置的密码（8~128 位）。
func validateAccountPassword(password string) error {
	if len(password) < 8 {
		return apperr.Validation("密码长度不能少于 8 位", map[string]string{"password": "至少 8 位字符"})
	}
	if len(password) > 128 {
		return apperr.Validation("密码长度不能超过 128 位", map[string]string{"password": "不能超过 128 位字符"})
	}
	return nil
}

func normalizeAccountEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > 254 || strings.ContainsAny(email, " \t\r\n") || strings.Count(email, "@") != 1 {
		return "", apperr.Validation("请输入有效的邮箱地址", map[string]string{"email": "邮箱格式无效"})
	}
	local, domainPart, _ := strings.Cut(email, "@")
	if local == "" || domainPart == "" || !strings.Contains(domainPart, ".") ||
		strings.HasPrefix(domainPart, ".") || strings.HasSuffix(domainPart, ".") {
		return "", apperr.Validation("请输入有效的邮箱地址", map[string]string{"email": "邮箱格式无效"})
	}
	return email, nil
}

// allowForgotRequest 对“忘记密码”请求按邮箱 + 来源 IP 做滑动窗口限流，防止邮件轰炸与枚举。
func (s *Service) allowForgotRequest(email, ip string) bool {
	key := loginAttemptKey(email, ip)
	now := time.Now()
	s.forgotMu.Lock()
	defer s.forgotMu.Unlock()
	hits := s.forgotAttempts[key]
	kept := hits[:0]
	for _, t := range hits {
		if now.Sub(t) < forgotWindow {
			kept = append(kept, t)
		}
	}
	if len(kept) >= forgotMaxPerWindow {
		s.forgotAttempts[key] = kept
		return false
	}
	kept = append(kept, now)
	s.forgotAttempts[key] = kept
	return true
}

// IssueActivationToken 为待激活账号签发一次性激活令牌（7 天有效），返回明文令牌用于邮件链接。
func (s *Service) IssueActivationToken(ctx context.Context, userID string) (string, error) {
	return s.issueAccountToken(ctx, userID, AccountTokenActivate, activationTokenTTL)
}

// IssuePasswordResetToken 为指定账号签发一次性密码重置令牌（30 分钟有效）。
func (s *Service) IssuePasswordResetToken(ctx context.Context, userID string) (string, error) {
	return s.issueAccountToken(ctx, userID, AccountTokenPasswordReset, passwordResetTokenTTL)
}

func (s *Service) issueAccountToken(ctx context.Context, userID, purpose string, ttl time.Duration) (string, error) {
	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return "", err
	}
	if err := s.store.CreateAccountToken(ctx, userID, purpose, tokenHash, time.Now().Add(ttl)); err != nil {
		return "", err
	}
	return rawToken, nil
}

// RequestPasswordReset 校验邮箱与限流后签发重置令牌；邮箱不存在时返回 NotFound，由调用方统一静默处理避免枚举。
func (s *Service) RequestPasswordReset(ctx context.Context, email, ip string) (rawToken, displayName string, err error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", "", apperr.Validation("请输入注册邮箱", map[string]string{"email": "必填"})
	}
	if !s.allowForgotRequest(email, ip) {
		return "", "", apperr.New(http.StatusTooManyRequests, "RESET_RATE_LIMITED", "请求过于频繁，请稍后再试")
	}
	userID, _, displayName, err := s.store.FindUserByEmail(ctx, email)
	if err != nil {
		return "", "", err
	}
	raw, err := s.IssuePasswordResetToken(ctx, userID)
	if err != nil {
		return "", "", err
	}
	return raw, displayName, nil
}

// ResetPassword 使用激活或密码重置令牌设置新密码：令牌一次性使用，成功后吊销该账号全部会话。
func (s *Service) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return apperr.Validation("缺少有效的重置令牌", map[string]string{"token": "必填"})
	}
	if err := validateAccountPassword(newPassword); err != nil {
		return err
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("密码哈希失败: %w", err)
	}
	_, err = s.store.ConsumeAccountToken(ctx, crypto.HashToken(rawToken), hash, time.Now())
	return err
}

// ChangePassword 由账号本人修改密码：必须校验当前密码，成功后吊销除当前会话外的其他会话。
func (s *Service) ChangePassword(ctx context.Context, userID, currentPassword, newPassword string, keepSessionTokenHash []byte) error {
	currentHash, err := s.store.GetUserPasswordHash(ctx, userID)
	if err != nil {
		return err
	}
	if currentHash == "" {
		return apperr.BadRequest("PASSWORD_NOT_SET", "账号尚未设置密码，请通过激活/重置密码邮件设置")
	}
	if !VerifyPassword(currentPassword, currentHash) {
		return apperr.New(http.StatusUnprocessableEntity, "CURRENT_PASSWORD_INVALID", "当前密码不正确")
	}
	if err := validateAccountPassword(newPassword); err != nil {
		return err
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("密码哈希失败: %w", err)
	}
	return s.store.UpdateUserPassword(ctx, userID, hash, keepSessionTokenHash)
}

// UpdateProfile 由账号本人更新显示名或邮箱；修改邮箱必须校验当前密码。
func (s *Service) UpdateProfile(ctx context.Context, userID string, patch ProfilePatch) (email, displayName string, err error) {
	if patch.DisplayName == nil && patch.Email == nil {
		return "", "", apperr.Validation("请至少提供显示名或邮箱中的一项", map[string]string{"body": "无变更字段"})
	}
	var nameArg, emailArg *string
	if patch.DisplayName != nil {
		name := strings.TrimSpace(*patch.DisplayName)
		if name == "" {
			return "", "", apperr.Validation("显示名不能为空", map[string]string{"display_name": "必填"})
		}
		if len([]rune(name)) > 80 {
			return "", "", apperr.Validation("显示名不能超过 80 个字符", map[string]string{"display_name": "不能超过 80 个字符"})
		}
		nameArg = &name
	}
	if patch.Email != nil {
		normalized, verr := normalizeAccountEmail(*patch.Email)
		if verr != nil {
			return "", "", verr
		}
		currentHash, herr := s.store.GetUserPasswordHash(ctx, userID)
		if herr != nil {
			return "", "", herr
		}
		if currentHash == "" || !VerifyPassword(patch.CurrentPassword, currentHash) {
			return "", "", apperr.New(http.StatusUnprocessableEntity, "CURRENT_PASSWORD_INVALID", "修改登录邮箱需要验证当前密码")
		}
		emailArg = &normalized
	}
	return s.store.UpdateUserProfile(ctx, userID, nameArg, emailArg)
}

// StoreSecret 加密并保存租户或项目级敏感凭证。
func (s *Service) StoreSecret(ctx context.Context, orgCtx *OrgContext, projectID, scope, kind, name, plaintext string, expiresAt *time.Time) (domain.SecretMeta, error) {
	if strings.TrimSpace(name) == "" || plaintext == "" {
		return domain.SecretMeta{}, apperr.Validation("密钥名称与内容不能为空", map[string]string{"name": "必填", "value": "必填"})
	}
	ct, nonce, err := s.cipher.EncryptSecret(plaintext)
	if err != nil {
		return domain.SecretMeta{}, err
	}
	return s.store.SaveSecret(ctx, orgCtx.OrganizationID, projectID, scope, kind, name, ct, nonce, expiresAt, orgCtx.UserID)
}

type ctxKey struct{}

// WithOrgContext 将租户上下文写入标准 context。
func WithOrgContext(ctx context.Context, org *OrgContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, org)
}

// OrgContextFrom 从标准 context 提取租户上下文（由认证中间件写入）。
func OrgContextFrom(ctx context.Context) *OrgContext {
	org, _ := ctx.Value(ctxKey{}).(*OrgContext)
	return org
}

// HashPassword 使用 Argon2id 对用户密码加盐哈希。
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成密码盐失败: %w", err)
	}
	sum := argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, 32)
	return base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(sum), nil
}

// VerifyPassword 常量时间校验明文密码与 Argon2id 哈希是否匹配。
func VerifyPassword(password, encoded string) bool {
	saltB64, sumB64, ok := strings.Cut(encoded, "$")
	if !ok {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(saltB64)
	if err != nil {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(sumB64)
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(password), salt, 1, 64*1024, 4, uint32(len(expected)))
	return subtle.ConstantTimeCompare(got, expected) == 1
}

func generateSessionToken() (raw string, hash []byte, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", nil, fmt.Errorf("生成会话令牌失败: %w", err)
	}
	raw = base64.RawURLEncoding.EncodeToString(buf)
	return raw, crypto.HashToken(raw), nil
}

func sanitizeSlug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "org"
	}
	return out
}

func randomSuffix(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)[:n]
}
