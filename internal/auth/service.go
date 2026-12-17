// Package auth 提供多租户用户认证（Argon2id / GitHub OAuth）、组织 RBAC 校验与 AES-256-GCM 密钥库管理。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
	"matrix/internal/apperr"
	"matrix/internal/crypto"
	"matrix/internal/domain"
)

// SessionCookieName 定义控制台认证会话 Cookie 名称。
const SessionCookieName = "matrix_session"

// OrgContext 保存当前请求经认证后的租户与角色上下文。
type OrgContext struct {
	UserID         string `json:"user_id"`
	Email          string `json:"email"`
	DisplayName    string `json:"display_name"`
	OrganizationID string `json:"organization_id"`
	OrgName        string `json:"org_name"`
	Role           string `json:"role"` // owner | admin | member
}

// Store 定义认证与密钥库所需的消费侧持久化接口。
type Store interface {
	RegisterUserWithDefaultOrg(ctx context.Context, email, passwordHash, displayName, orgName, orgSlug string, initialCreditsMicros int64) (userID, orgID string, err error)
	FindUserByEmail(ctx context.Context, email string) (userID, passwordHash, displayName string, err error)
	CreateSession(ctx context.Context, userID, orgID string, tokenHash []byte, userAgent, ip string, expiresAt time.Time) (sessionID string, err error)
	ResolveSession(ctx context.Context, tokenHash []byte) (*OrgContext, error)
	SwitchSessionOrg(ctx context.Context, tokenHash []byte, orgID string) error
	DeleteSession(ctx context.Context, tokenHash []byte) error
	ListUserOrgs(ctx context.Context, userID string) ([]domain.Organization, error)
	ListOrgMembers(ctx context.Context, orgID string) ([]OrgMember, error)
	SaveSecret(ctx context.Context, orgID, projectID, scope, kind, name string, ciphertext, nonce []byte, expiresAt *time.Time, createdBy string) (domain.SecretMeta, error)
	ListSecrets(ctx context.Context, orgID string) ([]domain.SecretMeta, error)
	GetEncryptedSecret(ctx context.Context, orgID, secretID string) (ciphertext, nonce []byte, err error)
}

// OrgMember 表示组织成员视图模型。
type OrgMember struct {
	UserID      string    `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

// Service 封装认证、会话管理、组织切换与统一密钥保管箱业务。
type Service struct {
	store  Store
	cipher *crypto.Cipher
}

// NewService 创建认证与密钥库服务实例。
func NewService(store Store, cipher *crypto.Cipher) *Service {
	return &Service{store: store, cipher: cipher}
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
	}, rawToken, nil
}

// Login 校验邮箱与 Argon2id 密码并签发会话令牌。
func (s *Service) Login(ctx context.Context, email, password, userAgent, ip string) (*OrgContext, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	userID, hash, displayName, err := s.store.FindUserByEmail(ctx, email)
	if err != nil {
		return nil, "", apperr.Unauthorized("邮箱或密码错误")
	}
	if !VerifyPassword(password, hash) {
		return nil, "", apperr.Unauthorized("邮箱或密码错误")
	}

	orgs, err := s.store.ListUserOrgs(ctx, userID)
	if err != nil || len(orgs) == 0 {
		return nil, "", apperr.Forbidden("当前用户未归属任何可用组织")
	}

	rawToken, tokenHash, err := generateSessionToken()
	if err != nil {
		return nil, "", err
	}
	if _, err := s.store.CreateSession(ctx, userID, orgs[0].ID, tokenHash, userAgent, ip, time.Now().Add(7*24*time.Hour)); err != nil {
		return nil, "", fmt.Errorf("创建登录会话失败: %w", err)
	}

	orgCtx, err := s.store.ResolveSession(ctx, tokenHash)
	if err != nil {
		return nil, "", err
	}
	orgCtx.DisplayName = displayName
	return orgCtx, rawToken, nil
}

// ResolveRequest 从 HTTP Cookie 或 Authorization Bearer 提取并校验当前租户上下文。
func (s *Service) ResolveRequest(ctx context.Context, r *http.Request) (*OrgContext, error) {
	var rawToken string
	if c, err := r.Cookie(SessionCookieName); err == nil && c.Value != "" {
		rawToken = c.Value
	} else if authz := r.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
		rawToken = strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
	}
	if rawToken == "" {
		return nil, apperr.Unauthorized("请先登录")
	}
	orgCtx, err := s.store.ResolveSession(ctx, crypto.HashToken(rawToken))
	if err != nil {
		return nil, apperr.Unauthorized("登录会话已失效，请重新登录")
	}
	return orgCtx, nil
}

// StoreSecret 加密并保存租户或项目级敏感凭证。
func (s *Service) StoreSecret(ctx context.Context, orgCtx *OrgContext, projectID, scope, kind, name, plaintext string, expiresAt *time.Time) (domain.SecretMeta, error) {
	if orgCtx.Role == "member" && scope == "org" {
		return domain.SecretMeta{}, apperr.Forbidden("仅管理员可管理组织级密钥")
	}
	if strings.TrimSpace(name) == "" || plaintext == "" {
		return domain.SecretMeta{}, apperr.Validation("密钥名称与内容不能为空", map[string]string{"name": "必填", "value": "必填"})
	}
	ct, nonce, err := s.cipher.EncryptSecret(plaintext)
	if err != nil {
		return domain.SecretMeta{}, err
	}
	return s.store.SaveSecret(ctx, orgCtx.OrganizationID, projectID, scope, kind, name, ct, nonce, expiresAt, orgCtx.UserID)
}

// RevealSecret 解密指定组织内的密钥明文（仅供内部执行器/GitOps/部署模块调用，绝不直接暴露给前端列表）。
func (s *Service) RevealSecret(ctx context.Context, orgID, secretID string) (string, error) {
	ct, nonce, err := s.store.GetEncryptedSecret(ctx, orgID, secretID)
	if err != nil {
		return "", err
	}
	return s.cipher.DecryptSecret(ct, nonce)
}

type ctxKey struct{}

// WithOrgContext 将租户上下文写入标准 context。
func WithOrgContext(ctx context.Context, org *OrgContext) context.Context {
	return context.WithValue(ctx, ctxKey{}, org)
}

// FromContext 从 context 读取当前租户上下文。
func FromContext(ctx context.Context) (*OrgContext, bool) {
	org, ok := ctx.Value(ctxKey{}).(*OrgContext)
	return org, ok && org != nil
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
