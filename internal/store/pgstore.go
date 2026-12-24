package store

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// PGStore 基于 PostgreSQL pgxpool 实现全量多租户核心持久化仓储。
type PGStore struct {
	pool   *pgxpool.Pool
	cipher *crypto.Cipher
}

// NewPGStore 创建 PostgreSQL 仓储实例。
func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool}
}

func (p *PGStore) RegisterUserWithDefaultOrg(ctx context.Context, email, passwordHash, displayName, orgName, orgSlug string, initialCreditsMicros int64) (string, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", "", fmt.Errorf("开启注册事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	userID := db.NewUUIDv7()
	orgID := db.NewUUIDv7()

	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, display_name) VALUES ($1, $2, $3, $4)
	`, userID, email, passwordHash, displayName); err != nil {
		return "", "", apperr.Conflict("EMAIL_EXISTS", "该邮箱已注册")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organizations (id, slug, name, credits_balance_micros, created_by, is_personal) VALUES ($1, $2, $3, $4, $5, TRUE)
	`, orgID, orgSlug, orgName, initialCreditsMicros, userID); err != nil {
		return "", "", fmt.Errorf("初始化默认组织失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1, $2, 'owner')
	`, orgID, userID); err != nil {
		return "", "", fmt.Errorf("绑定组织成员失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO usage_ledger (id, organization_id, entry_type, amount_micros, balance_after_micros, quantity, unit, idempotency_key, created_by)
		VALUES ($1, $2, 'credit_grant', $3, $3, $4, 'credits', $5, $6)
	`, db.NewUUIDv7(), orgID, initialCreditsMicros, initialCreditsMicros/1_000_000, "register:"+orgID, userID); err != nil {
		return "", "", fmt.Errorf("写入初始额度账本失败: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", "", fmt.Errorf("提交注册事务失败: %w", err)
	}
	return userID, orgID, nil
}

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

func (p *PGStore) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}

func (p *PGStore) ListUserOrgs(ctx context.Context, userID string) ([]domain.Organization, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT o.id::text, o.slug, o.name, o.credits_balance_micros, o.settings, o.created_at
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
		if err := rows.Scan(&org.ID, &org.Slug, &org.Name, &org.CreditsBalanceMicros, &rawSettings, &org.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(rawSettings, &org.Settings)
		out = append(out, org)
	}
	return out, rows.Err()
}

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

func (p *PGStore) SaveSecret(ctx context.Context, orgID, projectID, scope, kind, name string, ciphertext, nonce []byte, expiresAt *time.Time, createdBy string) (domain.SecretMeta, error) {
	id := db.NewUUIDv7()
	now := time.Now()
	_, err := p.pool.Exec(ctx, `
		INSERT INTO secrets (id, organization_id, project_id, scope, kind, name, ciphertext, nonce, expires_at, created_by)
		VALUES ($1, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)
	`, id, orgID, projectID, scope, kind, name, ciphertext, nonce, expiresAt, createdBy)
	if err != nil {
		return domain.SecretMeta{}, err
	}
	return domain.SecretMeta{ID: id, OrganizationID: orgID, ProjectID: projectID, Scope: scope, Kind: kind, Name: name, ExpiresAt: expiresAt, CreatedAt: now}, nil
}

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

func (p *PGStore) GetEncryptedSecret(ctx context.Context, orgID, secretID string) ([]byte, []byte, error) {
	var ct, nonce []byte
	err := p.pool.QueryRow(ctx, `
		SELECT ciphertext, nonce FROM secrets WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, secretID, orgID).Scan(&ct, &nonce)
	return ct, nonce, err
}

func (p *PGStore) GetOrgCreditsBalance(ctx context.Context, orgID string) (int64, error) {
	var bal int64
	err := p.pool.QueryRow(ctx, `SELECT credits_balance_micros FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&bal)
	return bal, err
}

func (p *PGStore) AppendLedgerEntry(ctx context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.UsageLedgerEntry{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var existing domain.UsageLedgerEntry
	err = tx.QueryRow(ctx, `SELECT id::text, balance_after_micros, created_at FROM usage_ledger WHERE idempotency_key = $1`, entry.IdempotencyKey).
		Scan(&existing.ID, &existing.BalanceAfterMicros, &existing.CreatedAt)
	if err == nil {
		entry.ID = existing.ID
		entry.BalanceAfterMicros = existing.BalanceAfterMicros
		entry.CreatedAt = existing.CreatedAt
		return entry, nil
	}

	var newBal int64
	if err := tx.QueryRow(ctx, `
		UPDATE organizations SET credits_balance_micros = credits_balance_micros + $2, updated_at = NOW()
		WHERE id = $1::uuid RETURNING credits_balance_micros
	`, entry.OrganizationID, entry.AmountMicros).Scan(&newBal); err != nil {
		return domain.UsageLedgerEntry{}, err
	}

	entry.ID = db.NewUUIDv7()
	entry.BalanceAfterMicros = newBal
	entry.CreatedAt = time.Now()
	metaBytes, _ := json.Marshal(entry.Metadata)
	if _, err := tx.Exec(ctx, `
		INSERT INTO usage_ledger (id, organization_id, entry_type, amount_micros, balance_after_micros, is_byok, provider, model, quantity, unit, idempotency_key, metadata)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, entry.ID, entry.OrganizationID, entry.EntryType, entry.AmountMicros, newBal, entry.IsBYOK, entry.Provider, entry.Model, entry.Quantity, entry.Unit, entry.IdempotencyKey, metaBytes); err != nil {
		return domain.UsageLedgerEntry{}, err
	}
	return entry, tx.Commit(ctx)
}

func (p *PGStore) ListLedgerEntries(ctx context.Context, orgID string, limit int) ([]domain.UsageLedgerEntry, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, entry_type, amount_micros, balance_after_micros, is_byok, provider, model, quantity, unit, idempotency_key, created_at
		FROM usage_ledger WHERE organization_id = $1::uuid ORDER BY created_at DESC LIMIT $2
	`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.UsageLedgerEntry
	for rows.Next() {
		var e domain.UsageLedgerEntry
		if err := rows.Scan(&e.ID, &e.OrganizationID, &e.EntryType, &e.AmountMicros, &e.BalanceAfterMicros, &e.IsBYOK, &e.Provider, &e.Model, &e.Quantity, &e.Unit, &e.IdempotencyKey, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (p *PGStore) GetOrgSettings(ctx context.Context, orgID string) (map[string]any, error) {
	var raw []byte
	if err := p.pool.QueryRow(ctx, `SELECT settings FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&raw); err != nil {
		return nil, apperr.NotFound("组织不存在")
	}
	out := make(map[string]any)
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (p *PGStore) UpdateOrgSettings(ctx context.Context, orgID string, settings map[string]any) error {
	b, _ := json.Marshal(settings)
	_, err := p.pool.Exec(ctx, `
		UPDATE organizations SET settings = settings || $2::jsonb, updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID, b)
	return err
}

func (p *PGStore) ListLLMProviders(ctx context.Context, orgID string) ([]domain.OrgLLMProvider, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, provider_type, display_name, base_url, default_model, secret_id::text, is_default, enabled, created_at
		FROM org_llm_providers WHERE organization_id = $1::uuid AND deleted_at IS NULL ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.OrgLLMProvider
	for rows.Next() {
		var item domain.OrgLLMProvider
		if err := rows.Scan(&item.ID, &item.OrganizationID, &item.ProviderType, &item.DisplayName, &item.BaseURL, &item.DefaultModel, &item.SecretID, &item.IsDefault, &item.Enabled, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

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
		INSERT INTO org_llm_providers (id, organization_id, provider_type, display_name, base_url, default_model, secret_id, is_default, enabled)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7::uuid, $8, $9)
	`, item.ID, item.OrganizationID, item.ProviderType, item.DisplayName, item.BaseURL, item.DefaultModel, item.SecretID, item.IsDefault, item.Enabled); err != nil {
		return domain.OrgLLMProvider{}, err
	}
	return item, tx.Commit(ctx)
}

func (p *PGStore) DeleteLLMProvider(ctx context.Context, orgID, providerID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE org_llm_providers SET deleted_at = NOW() WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, providerID, orgID)
	return err
}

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
		WHERE r.organization_id = $1::uuid AND r.deleted_at IS NULL AND r.status IN ('developing','testing','failed','deploying')
	`, orgID).Scan(&sum.ActiveReqCount)
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM requirements r
		JOIN projects p ON p.id = r.project_id AND p.deleted_at IS NULL
		WHERE r.organization_id = $1::uuid AND r.deleted_at IS NULL AND r.status = 'reviewing'
	`, orgID).Scan(&sum.PendingReviewCount)
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM deployments d
		JOIN projects p ON p.id = d.project_id AND p.deleted_at IS NULL
		WHERE d.organization_id = $1::uuid AND d.created_at >= CURRENT_DATE
	`, orgID).Scan(&sum.TodayDeployCount)

	reqs, _ := p.ListRequirements(ctx, orgID, "")
	for _, r := range reqs {
		if r.Status == domain.StatusReviewing {
			sum.PendingReviewItems = append(sum.PendingReviewItems, r)
		} else if r.Status == domain.StatusDeveloping || r.Status == domain.StatusTesting || r.Status == domain.StatusFailed || r.Status == domain.StatusDeploying {
			sum.InProgressItems = append(sum.InProgressItems, r)
		}
	}
	if deps, derr := p.ListDeployments(ctx, orgID, ""); derr == nil && len(deps) > 0 {
		sum.RecentDeployments = deps
	}
	jobs, _ := p.ListJobs(ctx, orgID)
	for _, j := range jobs {
		if j.Status == "running" || j.Status == "queued" {
			sum.ActiveJobs = append(sum.ActiveJobs, j)
		}
	}
	return sum, nil
}
