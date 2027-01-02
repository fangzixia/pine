package store

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/crypto"
	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/eventbus"
	"pine/internal/timeutil"
)

// PGStore 基于 PostgreSQL pgxpool 实现全量多租户核心持久化仓储。
type PGStore struct {
	pool       *pgxpool.Pool
	cipher     *crypto.Cipher
	bus        *eventbus.Bus
	jobScopeMu sync.RWMutex
	jobScopes  map[string]jobScope
}

// NewPGStore 创建 PostgreSQL 仓储实例。
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

// FindUserByEmail 按邮箱查询未删除用户的基础信息与密码哈希。
func (p *PGStore) FindUserByEmail(ctx context.Context, email string) (string, string, string, error) {
	var id, hash, name string
	err := p.pool.QueryRow(ctx, `SELECT id::text, COALESCE(password_hash, ''), display_name FROM users WHERE email = $1 AND deleted_at IS NULL`, email).Scan(&id, &hash, &name)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", "", "", apperr.NotFound("用户不存在")
		}
		return "", "", "", err
	}
	return id, hash, name, nil
}

// CreateSession 创建一条绑定用户与当前活跃组织的登录会话记录。
func (p *PGStore) CreateSession(ctx context.Context, userID, orgID string, tokenHash []byte, userAgent, ip string, expiresAt time.Time) (string, error) {
	sid := db.NewUUIDv7()
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	if net.ParseIP(ip) == nil {
		ip = ""
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO sessions (id, user_id, token_hash, active_organization_id, user_agent, ip_address, expires_at)
		VALUES ($1, $2::uuid, $3, $4::uuid, $5, NULLIF($6, '')::inet, $7)
	`, sid, userID, tokenHash, orgID, userAgent, ip, expiresAt)
	return sid, err
}

// ResolveSession 按会话令牌哈希解析未过期会话对应的用户与活跃组织上下文。
func (p *PGStore) ResolveSession(ctx context.Context, tokenHash []byte) (*auth.OrgContext, error) {
	var out auth.OrgContext
	err := p.pool.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.display_name, u.platform_role, o.id::text, o.name, o.status, om.role
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		JOIN organizations o ON o.id = s.active_organization_id
		JOIN organization_members om ON om.organization_id = o.id AND om.user_id = u.id
		WHERE s.token_hash = $1 AND s.expires_at > NOW() AND u.deleted_at IS NULL AND o.deleted_at IS NULL
	`, tokenHash).Scan(&out.UserID, &out.Email, &out.DisplayName, &out.PlatformRole, &out.OrganizationID, &out.OrgName, &out.OrgStatus, &out.Role)
	if err != nil {
		return nil, apperr.Unauthorized("登录会话无效")
	}
	return &out, nil
}

// SwitchSessionOrg 将指定会话的当前活跃组织切换至用户所属的目标组织。
func (p *PGStore) SwitchSessionOrg(ctx context.Context, tokenHash []byte, orgID string) error {
	// 仅允许切换到当前用户仍是成员且未删除的组织。
	ct, err := p.pool.Exec(ctx, `
		UPDATE sessions s SET active_organization_id = $2::uuid
		WHERE s.token_hash = $1
		  AND EXISTS (
			SELECT 1 FROM organization_members om
			JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
			WHERE om.organization_id = $2::uuid AND om.user_id = s.user_id
		  )
	`, tokenHash, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.Forbidden("您不是目标组织的成员，无法切换")
	}
	return nil
}

// DeleteSession 按令牌哈希吊销并删除对应登录会话。
func (p *PGStore) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

// ListUserOrgs 返回指定用户加入且未删除的全部组织列表。
func (p *PGStore) ListUserOrgs(ctx context.Context, userID string) ([]domain.Organization, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT o.id::text, o.slug, o.name, o.settings, o.created_at
		FROM organizations o
		JOIN organization_members om ON om.organization_id = o.id
		WHERE om.user_id = $1::uuid AND o.deleted_at IS NULL
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Organization
	for rows.Next() {
		var org domain.Organization
		var rawSettings []byte
		if err := rows.Scan(&org.ID, &org.Slug, &org.Name, &rawSettings, &org.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawSettings, &org.Settings)
		out = append(out, org)
	}
	return out, rows.Err()
}

// ListOrgMembers 返回指定组织的全部成员及其角色与激活状态。
func (p *PGStore) ListOrgMembers(ctx context.Context, orgID string) ([]auth.OrgMember, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT u.id::text, u.email, u.display_name, om.role, om.created_at,
		       (u.password_hash IS NULL) AS pending_activation
		FROM organization_members om
		JOIN users u ON u.id = om.user_id
		WHERE om.organization_id = $1::uuid AND u.deleted_at IS NULL
		ORDER BY om.created_at ASC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.OrgMember
	for rows.Next() {
		var mem auth.OrgMember
		if err := rows.Scan(&mem.UserID, &mem.Email, &mem.DisplayName, &mem.Role, &mem.JoinedAt, &mem.PendingActivation); err != nil {
			return nil, err
		}
		out = append(out, mem)
	}
	return out, rows.Err()
}

// SaveSecret 创建或覆盖保存一条经 AES-256-GCM 加密的租户或项目密钥记录。
func (p *PGStore) SaveSecret(ctx context.Context, orgID, projectID, scope, kind, name string, ciphertext, nonce []byte, expiresAt *time.Time, createdBy string) (domain.SecretMeta, error) {
	id := db.NewUUIDv7()
	now := time.Now()
	var savedID string
	err := p.pool.QueryRow(ctx, `
		INSERT INTO secrets (id, organization_id, project_id, scope, kind, name, ciphertext, nonce, expires_at, created_by)
		VALUES ($1, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)
		ON CONFLICT (organization_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), kind, name)
		WHERE deleted_at IS NULL
		DO UPDATE SET ciphertext = EXCLUDED.ciphertext, nonce = EXCLUDED.nonce, expires_at = EXCLUDED.expires_at, updated_at = NOW()
		RETURNING id::text
	`, id, orgID, projectID, scope, kind, name, ciphertext, nonce, expiresAt, createdBy).Scan(&savedID)
	if err != nil {
		return domain.SecretMeta{}, err
	}
	return domain.SecretMeta{ID: savedID, OrganizationID: orgID, ProjectID: projectID, Scope: scope, Kind: kind, Name: name, ExpiresAt: expiresAt, CreatedAt: now}, nil
}

// ListSecrets 返回指定组织下未删除的全部脱敏密钥元数据列表。
func (p *PGStore) ListSecrets(ctx context.Context, orgID string) ([]domain.SecretMeta, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), scope, kind, name, expires_at, last_used_at, created_at
		FROM secrets WHERE organization_id = $1::uuid AND deleted_at IS NULL ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.SecretMeta
	for rows.Next() {
		var s domain.SecretMeta
		if err := rows.Scan(&s.ID, &s.OrganizationID, &s.ProjectID, &s.Scope, &s.Kind, &s.Name, &s.ExpiresAt, &s.LastUsedAt, &s.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// GetEncryptedSecret 按组织与密钥 ID 读取密文及随机数，供调用方解密使用。
func (p *PGStore) GetEncryptedSecret(ctx context.Context, orgID, secretID string) ([]byte, []byte, error) {
	var ct, nonce []byte
	err := p.pool.QueryRow(ctx, `
		SELECT ciphertext, nonce FROM secrets WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, secretID, orgID).Scan(&ct, &nonce)
	return ct, nonce, err
}

// UpdateEncryptedSecret 按组织与密钥 ID 原子覆盖密文、随机数与过期时间（用于 OAuth Token 刷新轮换）。
func (p *PGStore) UpdateEncryptedSecret(ctx context.Context, orgID, secretID string, ciphertext, nonce []byte, expiresAt *time.Time) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE secrets
		SET ciphertext = $3, nonce = $4, expires_at = $5, last_used_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, secretID, orgID, ciphertext, nonce, expiresAt)
	return err
}

// TouchSecretUsed 记录组织密钥被沙箱或部署运行时引用的最近使用时间。
func (p *PGStore) TouchSecretUsed(ctx context.Context, orgID, secretID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE secrets SET last_used_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, secretID, orgID)
	return err
}

// DeleteSecret 软删除指定组织下用户自定义的通用密钥（仅允许删除 kind='env_secret'，避免误删引擎/模型/Git 托管凭据）。
func (p *PGStore) DeleteSecret(ctx context.Context, orgID, secretID string) error {
	var kind string
	err := p.pool.QueryRow(ctx, `
		SELECT kind FROM secrets
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, secretID, orgID).Scan(&kind)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("密钥不存在")
		}
		return err
	}
	if kind != "env_secret" {
		return apperr.Validation("该凭据由对应业务模块自动托管，请前往所属设置页解绑或删除", map[string]string{"kind": kind})
	}
	_, err = p.pool.Exec(ctx, `
		UPDATE secrets SET deleted_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid AND kind = 'env_secret' AND deleted_at IS NULL
	`, secretID, orgID)
	return err
}

// DeleteSecretsByKind 软删除指定组织下某类敏感凭据（例如解绑 CLI 引擎订阅凭据）。
func (p *PGStore) DeleteSecretsByKind(ctx context.Context, orgID, kind string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE secrets SET deleted_at = NOW(), updated_at = NOW()
		WHERE organization_id = $1::uuid AND kind = $2 AND deleted_at IS NULL
	`, orgID, kind)
	return err
}

// GetOrgSettings 查询指定组织的 JSON 配置项。
func (p *PGStore) GetOrgSettings(ctx context.Context, orgID string) (map[string]any, error) {
	var raw []byte
	if err := p.pool.QueryRow(ctx, `SELECT settings FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&raw); err != nil {
		return nil, apperr.NotFound("组织不存在")
	}
	out := make(map[string]any)
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

// UpdateOrgSettings 合并更新指定组织的 JSON 配置项。
func (p *PGStore) UpdateOrgSettings(ctx context.Context, orgID string, settings map[string]any) error {
	b, _ := json.Marshal(settings)
	_, err := p.pool.Exec(ctx, `
		UPDATE organizations SET settings = settings || $2::jsonb, updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID, b)
	return err
}

// ListLLMProviders 列出指定组织配置的自有 LLM 渠道列表。
func (p *PGStore) ListLLMProviders(ctx context.Context, orgID string) ([]domain.OrgLLMProvider, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, provider_type, display_name, base_url, default_model, COALESCE(secret_id::text, ''), is_default, enable_web_search, enabled, created_at
		FROM org_llm_providers WHERE organization_id = $1::uuid AND deleted_at IS NULL ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.OrgLLMProvider
	for rows.Next() {
		var item domain.OrgLLMProvider
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.ProviderType, &item.DisplayName, &item.BaseURL, &item.DefaultModel, &item.SecretID, &item.IsDefault, &item.EnableWebSearch, &item.Enabled, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// CreateLLMProvider 为组织创建新的 LLM 渠道，并在设为默认时重置同组织旧默认渠道。
func (p *PGStore) CreateLLMProvider(ctx context.Context, item domain.OrgLLMProvider) (domain.OrgLLMProvider, error) {
	if item.ID == "" {
		item.ID = db.NewUUIDv7()
	}
	item.CreatedAt = time.Now()
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.OrgLLMProvider{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if item.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE org_llm_providers SET is_default = FALSE WHERE organization_id = $1::uuid`, item.OrganizationID); err != nil {
			return domain.OrgLLMProvider{}, err
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO org_llm_providers (id, organization_id, provider_type, display_name, base_url, default_model, secret_id, is_default, enable_web_search, enabled)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, NULLIF($7, '')::uuid, $8, $9, $10)
	`, item.ID, item.OrganizationID, item.ProviderType, item.DisplayName, item.BaseURL, item.DefaultModel, item.SecretID, item.IsDefault, item.EnableWebSearch, item.Enabled); err != nil {
		return domain.OrgLLMProvider{}, err
	}
	return item, tx.Commit(ctx)
}

// UpdateLLMProviderWebSearch 更新指定组织自有 LLM 渠道的内置联网搜索开关并返回最新记录。
func (p *PGStore) UpdateLLMProviderWebSearch(ctx context.Context, orgID, providerID string, enabled bool) (domain.OrgLLMProvider, error) {
	var item domain.OrgLLMProvider
	err := p.pool.QueryRow(ctx, `
		UPDATE org_llm_providers
		SET enable_web_search = $3
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
		RETURNING id::text, organization_id::text, provider_type, display_name, base_url, default_model, COALESCE(secret_id::text, ''), is_default, enable_web_search, enabled, created_at
	`, providerID, orgID, enabled).Scan(
		&item.ID, &item.OrganizationID, &item.ProviderType, &item.DisplayName, &item.BaseURL,
		&item.DefaultModel, &item.SecretID, &item.IsDefault, &item.EnableWebSearch, &item.Enabled, &item.CreatedAt,
	)
	if err != nil {
		return domain.OrgLLMProvider{}, err
	}
	return item, nil
}

// DeleteLLMProvider 软删除组织下指定的 LLM 渠道配置。
func (p *PGStore) DeleteLLMProvider(ctx context.Context, orgID, providerID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE org_llm_providers SET deleted_at = NOW() WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, providerID, orgID)
	return err
}

// GetDashboard 汇总组织工作台所需的项目计数、待验收需求、活跃任务与 30 天交付遥测趋势。
func (p *PGStore) GetDashboard(ctx context.Context, orgID string) (DashboardSummary, error) {
	sum := DashboardSummary{
		PendingReviewItems: make([]domain.Requirement, 0),
		InProgressItems:    make([]domain.Requirement, 0),
		RecentDeployments:  make([]domain.Deployment, 0),
		ActiveJobs:         make([]domain.Job, 0),
	}
	_ = p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM projects WHERE organization_id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&sum.ProjectCount)
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM requirements r
		JOIN projects p ON p.id = r.project_id AND p.deleted_at IS NULL
		WHERE r.organization_id = $1::uuid AND r.deleted_at IS NULL AND r.status IN ('planning','plan_review','developing','testing','merging','failed')
	`, orgID).Scan(&sum.ActiveReqCount)
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM requirements r
		JOIN projects p ON p.id = r.project_id AND p.deleted_at IS NULL
		WHERE r.organization_id = $1::uuid AND r.deleted_at IS NULL AND r.status = 'reviewing'
	`, orgID).Scan(&sum.PendingReviewCount)
	todayStart := timeutil.StartOfDay(timeutil.Now())
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM deployments d
		JOIN projects p ON p.id = d.project_id AND p.deleted_at IS NULL
		WHERE d.organization_id = $1::uuid AND d.created_at >= $2
	`, orgID, todayStart).Scan(&sum.TodayDeployCount)

	reqs, _ := p.ListRequirements(ctx, orgID, "")
	for _, r := range reqs {
		switch r.Status {
		case domain.StatusReviewing:
			sum.PendingReviewItems = append(sum.PendingReviewItems, r)
		case domain.StatusPlanning, domain.StatusPlanReview, domain.StatusDeveloping, domain.StatusTesting, domain.StatusMerging, domain.StatusFailed:
			sum.InProgressItems = append(sum.InProgressItems, r)
		}
	}
	if deps, derr := p.ListDeployments(ctx, orgID, ""); derr == nil && len(deps) > 0 {
		sum.RecentDeployments = deps
	}
	// 近 30 天全量部署遥测（不受 ListDeployments LIMIT 50 截断，且排除已软删项目）。
	var windowDeps []domain.Deployment
	if rows, err := p.pool.Query(ctx, `
		SELECT d.status, d.duration_ms, d.created_at
		FROM deployments d
		JOIN projects p ON p.id = d.project_id AND p.deleted_at IS NULL
		WHERE d.organization_id = $1::uuid AND d.created_at >= NOW() - INTERVAL '30 days'
	`, orgID); err == nil {
		defer rows.Close()
		for rows.Next() {
			var dep domain.Deployment
			if err := rows.Scan(&dep.Status, &dep.DurationMS, &dep.CreatedAt); err == nil {
				windowDeps = append(windowDeps, dep)
			}
		}
	} else {
		windowDeps = sum.RecentDeployments
	}
	sum.DailyTrend, sum.DeliverySuccessCount, sum.DeliveryFailedCount, sum.AvgDeliverySeconds = buildDashboardTelemetry(reqs, windowDeps)
	jobs, _ := p.ListJobs(ctx, orgID)
	for _, j := range jobs {
		if j.Status == "running" || j.Status == "queued" {
			sum.ActiveJobs = append(sum.ActiveJobs, j)
		}
	}
	p.attachLatestActivities(ctx, orgID, nil, sum.ActiveJobs)
	return sum, nil
}

// buildDashboardTelemetry 按平台本地时区（默认 UTC+8）聚合近 30 天每日验收完成/发布交付趋势、交付成功与失败次数以及平均交付耗时（秒）。
func buildDashboardTelemetry(reqs []domain.Requirement, deps []domain.Deployment) ([]DashboardTrendPoint, int, int, int) {
	const windowDays = 30
	loc := timeutil.Location()
	now := time.Now().In(loc)
	today := timeutil.StartOfDay(now)
	start := today.AddDate(0, 0, -(windowDays - 1))

	trend := make([]DashboardTrendPoint, windowDays)
	indexByDay := make(map[string]int, windowDays)
	for i := range windowDays {
		d := start.AddDate(0, 0, i)
		key := d.Format("2006-01-02")
		trend[i] = DashboardTrendPoint{Date: d.Format("01-02")}
		indexByDay[key] = i
	}

	for _, r := range reqs {
		if r.Status != domain.StatusAccepted {
			continue
		}
		key := r.UpdatedAt.In(loc).Format("2006-01-02")
		if idx, ok := indexByDay[key]; ok {
			trend[idx].CompletedCount++
		}
	}

	var successCount, failedCount int
	var totalDurationMS int64
	var durationSamples int64
	for _, dep := range deps {
		key := dep.CreatedAt.In(loc).Format("2006-01-02")
		idx, ok := indexByDay[key]
		if !ok {
			continue
		}
		trend[idx].DeliveryCount++
		switch dep.Status {
		case "active", "succeeded", "deployed":
			successCount++
		case "failed":
			failedCount++
		}
		if dep.DurationMS > 0 {
			totalDurationMS += dep.DurationMS
			durationSamples++
		}
	}

	avgSeconds := 0
	if durationSamples > 0 {
		avgSeconds = int((totalDurationMS / durationSamples) / 1000)
	}
	return trend, successCount, failedCount, avgSeconds
}
