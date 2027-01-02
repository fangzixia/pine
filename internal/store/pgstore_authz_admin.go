package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/db"
	"pine/internal/domain"
)

// ResolvePlatformSession 仅按会话与用户解析平台管理员上下文，不要求组织成员关系。
func (p *PGStore) ResolvePlatformSession(ctx context.Context, tokenHash []byte) (*auth.OrgContext, error) {
	var out auth.OrgContext
	err := p.pool.QueryRow(ctx, `
		SELECT u.id::text, u.email, u.display_name, u.platform_role,
		       COALESCE(o.id::text, ''), COALESCE(o.name, ''), COALESCE(o.status, 'active')
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		LEFT JOIN organizations o ON o.id = s.active_organization_id
		WHERE s.token_hash = $1 AND s.expires_at > NOW() AND u.deleted_at IS NULL
	`, tokenHash).Scan(&out.UserID, &out.Email, &out.DisplayName, &out.PlatformRole, &out.OrganizationID, &out.OrgName, &out.OrgStatus)
	if err != nil {
		return nil, apperr.Unauthorized("登录会话无效")
	}
	return &out, nil
}

// SetUserPlatformRoleByEmail 按邮箱幂等授予平台角色；邮箱未注册时静默忽略。
func (p *PGStore) SetUserPlatformRoleByEmail(ctx context.Context, email, role string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE users SET platform_role = $2, updated_at = NOW()
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
	`, strings.TrimSpace(email), strings.TrimSpace(role))
	return err
}

// SetUserPlatformRole 系统管理员任免；禁止降级最后一名系统管理员。
func (p *PGStore) SetUserPlatformRole(ctx context.Context, userID, role string) (domain.AdminUser, error) {
	role = strings.TrimSpace(role)
	if role != "" && role != "system_admin" {
		return domain.AdminUser{}, apperr.Validation("平台角色仅支持置空或 system_admin", map[string]string{"platform_role": "非法值"})
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.AdminUser{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var u domain.AdminUser
	var currentRole string
	if err := tx.QueryRow(ctx, `
		SELECT id::text, email, display_name, platform_role, created_at
		FROM users WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE
	`, userID).Scan(&u.ID, &u.Email, &u.DisplayName, &currentRole, &u.CreatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return domain.AdminUser{}, apperr.NotFound("用户不存在")
		}
		return domain.AdminUser{}, err
	}
	if currentRole == "system_admin" && role == "" {
		rows, qerr := tx.Query(ctx, `SELECT id FROM users WHERE platform_role = 'system_admin' AND deleted_at IS NULL FOR UPDATE`)
		if qerr != nil {
			return domain.AdminUser{}, qerr
		}
		count := 0
		for rows.Next() {
			count++
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return domain.AdminUser{}, rerr
		}
		rows.Close()
		if count <= 1 {
			return domain.AdminUser{}, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能降级最后一名系统管理员")
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET platform_role = $2, updated_at = NOW() WHERE id = $1::uuid`, userID, role); err != nil {
		return domain.AdminUser{}, err
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM organization_members WHERE user_id = $1::uuid`, userID).Scan(&u.OrgCount); err != nil {
		return domain.AdminUser{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.AdminUser{}, err
	}
	u.PlatformRole = role
	return u, nil
}

// ListConsoleUsers 返回平台管理控制台可管理的账号列表（仅元数据）：
// 管理员账号（系统管理员，或在非个人工作区的团队组织中担任所有者/管理员的账号），
// 以及当前不属于任何有效组织的无组织账号（供平台查看并清理）；其余普通成员账号由组织管理员管理。
func (p *PGStore) ListConsoleUsers(ctx context.Context, q string, limit int) ([]domain.AdminUser, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q = strings.TrimSpace(q)
	rows, err := p.pool.Query(ctx, `
		SELECT u.id::text, u.email, u.display_name, u.platform_role, u.created_at,
		       (SELECT COUNT(*) FROM organization_members om
		        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		        WHERE om.user_id = u.id) AS org_count,
		       (SELECT COUNT(*) FROM organization_members om
		        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		        WHERE om.user_id = u.id AND om.role IN ('owner', 'admin') AND NOT o.is_personal) AS admin_org_count,
		       (u.password_hash IS NULL) AS pending_activation
		FROM users u
		WHERE u.deleted_at IS NULL
		  AND (u.platform_role = 'system_admin' OR EXISTS (
		        SELECT 1 FROM organization_members om
		        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		        WHERE om.user_id = u.id AND om.role IN ('owner', 'admin') AND NOT o.is_personal
		      ) OR NOT EXISTS (
		        SELECT 1 FROM organization_members om
		        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		        WHERE om.user_id = u.id
		      ))
		  AND ($1 = '' OR u.email ILIKE '%' || $1 || '%' OR u.display_name ILIKE '%' || $1 || '%')
		ORDER BY u.created_at DESC
		LIMIT $2
	`, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.AdminUser, 0)
	for rows.Next() {
		var u domain.AdminUser
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName, &u.PlatformRole, &u.CreatedAt, &u.OrgCount, &u.AdminOrgCount, &u.PendingActivation); err != nil {
			return nil, err
		}
		u.AdminAccount = domain.IsAdminAccount(u.PlatformRole, u.AdminOrgCount)
		out = append(out, u)
	}
	return out, rows.Err()
}

const adminUserSelect = `
	SELECT u.id::text, u.email, u.display_name, u.platform_role, u.created_at,
	       (SELECT COUNT(*) FROM organization_members om
	        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
	        WHERE om.user_id = u.id),
	       (SELECT COUNT(*) FROM organization_members om
	        JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
	        WHERE om.user_id = u.id AND om.role IN ('owner', 'admin') AND NOT o.is_personal),
	       (u.password_hash IS NULL)
	FROM users u
	WHERE u.id = $1::uuid AND u.deleted_at IS NULL
`

func (p *PGStore) getAdminUser(ctx context.Context, userID string) (*domain.AdminUser, error) {
	var u domain.AdminUser
	if err := p.pool.QueryRow(ctx, adminUserSelect, userID).Scan(&u.ID, &u.Email, &u.DisplayName, &u.PlatformRole, &u.CreatedAt, &u.OrgCount, &u.AdminOrgCount, &u.PendingActivation); err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("用户不存在")
		}
		return nil, err
	}
	u.AdminAccount = domain.IsAdminAccount(u.PlatformRole, u.AdminOrgCount)
	return &u, nil
}

// GetAdminUser 返回单个管理员账号元数据（平台端发送重置密码邮件前校验管理员范围）。
func (p *PGStore) GetAdminUser(ctx context.Context, userID string) (*domain.AdminUser, error) {
	return p.getAdminUser(ctx, userID)
}

// rowQuerier 抽象 pgxpool.Pool 与 pgx.Tx 的 QueryRow，供事务内外复用统计查询。
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// adminAccountOrgCount 统计用户在团队组织（非个人工作区）中担任所有者/管理员的数量。
func adminAccountOrgCount(ctx context.Context, q rowQuerier, userID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT COUNT(*) FROM organization_members om
		JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		WHERE om.user_id = $1::uuid AND om.role IN ('owner', 'admin') AND NOT o.is_personal
	`, userID).Scan(&n)
	return n, err
}

// activeOrgCount 统计用户当前仍有效的组织归属数量（含个人工作区，不含已删除组织）。
func activeOrgCount(ctx context.Context, q rowQuerier, userID string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `
		SELECT COUNT(*) FROM organization_members om
		JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		WHERE om.user_id = $1::uuid
	`, userID).Scan(&n)
	return n, err
}

// BootstrapSystemAdmin 在首次冷启动时原子创建系统管理员账号与初始团队组织（供 `pine admin bootstrap` CLI 使用）。
func (p *PGStore) BootstrapSystemAdmin(ctx context.Context, input domain.BootstrapAdminInput) (*domain.AdminUser, *domain.AdminOrg, error) {
	email := strings.ToLower(strings.TrimSpace(input.Email))
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	orgName := strings.TrimSpace(input.OrgName)
	orgSlug := strings.TrimSpace(input.OrgSlug)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	userID := db.NewUUIDv7()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, display_name, platform_role)
		VALUES ($1::uuid, $2, $3, $4, 'system_admin')
	`, userID, email, input.PasswordHash, displayName); err != nil {
		if isUniqueViolation(err) {
			return nil, nil, apperr.Conflict("EMAIL_EXISTS", "该邮箱已注册，无法重复引导")
		}
		return nil, nil, fmt.Errorf("创建初始系统管理员失败: %w", err)
	}

	orgID := db.NewUUIDv7()
	if _, err := tx.Exec(ctx, `
		INSERT INTO organizations (id, slug, name, created_by, status)
		VALUES ($1::uuid, $2, $3, $4::uuid, 'active')
	`, orgID, orgSlug, orgName, userID); err != nil {
		if isUniqueViolation(err) {
			return nil, nil, apperr.Conflict("ORG_SLUG_EXISTS", "组织标识 slug 已被占用")
		}
		return nil, nil, fmt.Errorf("创建初始组织失败: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1::uuid, $2::uuid, $3)
	`, orgID, userID, domain.RoleOwner); err != nil {
		return nil, nil, fmt.Errorf("绑定初始组织所有者失败: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("提交引导初始化事务失败: %w", err)
	}
	user, err := p.getAdminUser(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	org, err := p.GetAdminOrg(ctx, orgID)
	if err != nil {
		return nil, nil, err
	}
	return user, org, nil
}

// CreateAdminUser 由系统管理员创建管理员账号：账号固定为非系统管理员，并在指定团队组织中担任所有者（owner）。
func (p *PGStore) CreateAdminUser(ctx context.Context, input domain.CreateAdminUserInput) (*domain.AdminUser, error) {
	email := strings.ToLower(strings.TrimSpace(input.Email))
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	orgID := strings.TrimSpace(input.OrganizationID)
	if orgID == "" {
		return nil, apperr.Validation("创建账号必须指定组织", map[string]string{"organization_id": "必填"})
	}

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	userID := db.NewUUIDv7()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, display_name)
		VALUES ($1::uuid, $2, NULL, $3)
	`, userID, email, displayName); err != nil {
		if isUniqueViolation(err) {
			return nil, apperr.Conflict("EMAIL_EXISTS", "该邮箱已被其他账号使用")
		}
		return nil, fmt.Errorf("创建用户失败: %w", err)
	}

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT TRUE FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&exists); err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.BadRequest("ORG_NOT_FOUND", "指定组织不存在或已删除")
		}
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1::uuid, $2::uuid, $3)
	`, orgID, userID, domain.RoleOwner); err != nil {
		return nil, fmt.Errorf("绑定组织所有者失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交创建用户事务失败: %w", err)
	}
	return p.getAdminUser(ctx, userID)
}

// UpdateAdminUser 调整管理员账号的平台角色（任免 system_admin）。
// 账号资料与密码归账号本人管理，平台端不再代改；平台角色降级遵守最后一名系统管理员保护。
func (p *PGStore) UpdateAdminUser(ctx context.Context, userID string, input domain.UpdateAdminUserInput) (*domain.AdminUser, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var currentRole string
	if err := tx.QueryRow(ctx, `SELECT COALESCE(platform_role, '') FROM users WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, userID).Scan(&currentRole); err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("用户不存在")
		}
		return nil, err
	}
	adminOrgCount, err := adminAccountOrgCount(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if currentRole != "system_admin" && adminOrgCount == 0 {
		return nil, apperr.New(http.StatusForbidden, "NOT_ADMIN_ACCOUNT", "系统管理员只能管理管理员账号，该用户是普通成员账号，请由所属组织管理员管理")
	}
	if input.PlatformRole != nil {
		role := strings.TrimSpace(*input.PlatformRole)
		if role != "" && role != "system_admin" {
			return nil, apperr.Validation("平台角色仅支持置空或 system_admin", map[string]string{"platform_role": "非法值"})
		}
		if currentRole == "system_admin" && role == "" {
			var count int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE platform_role = 'system_admin' AND deleted_at IS NULL`).Scan(&count); err != nil {
				return nil, err
			}
			if count <= 1 {
				return nil, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能降级最后一名系统管理员")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET platform_role = $2, updated_at = NOW() WHERE id = $1::uuid`, userID, role); err != nil {
			return nil, fmt.Errorf("更新平台角色失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return p.getAdminUser(ctx, userID)
}

// DeleteAdminUser 软删除用户：吊销全部会话并移除其组织成员关系。
// 保护规则：不能删除最后一名系统管理员；若用户是某个仍有其他成员组织的唯一所有者，
// 必须先指定其他所有者（返回 422 ORG_LAST_OWNER）；若组织仅剩该用户一人（个人工作区），随用户一并软删除。
func (p *PGStore) DeleteAdminUser(ctx context.Context, userID string) (*domain.AdminUser, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var u domain.AdminUser
	var currentRole string
	if err := tx.QueryRow(ctx, `
		SELECT id::text, email, display_name, platform_role, created_at
		FROM users WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE
	`, userID).Scan(&u.ID, &u.Email, &u.DisplayName, &currentRole, &u.CreatedAt); err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("用户不存在")
		}
		return nil, err
	}
	u.PlatformRole = currentRole
	adminOrgCount, err := adminAccountOrgCount(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if currentRole != "system_admin" && adminOrgCount == 0 {
		// 无组织账号不在任何组织管理员的管理范围内，允许平台管理员删除以释放邮箱。
		orgCount, oerr := activeOrgCount(ctx, tx, userID)
		if oerr != nil {
			return nil, oerr
		}
		if orgCount > 0 {
			return nil, apperr.New(http.StatusForbidden, "NOT_ADMIN_ACCOUNT", "系统管理员只能管理管理员账号，该用户是普通成员账号，请由所属组织管理员管理")
		}
	}
	if currentRole == "system_admin" {
		var count int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE platform_role = 'system_admin' AND deleted_at IS NULL`).Scan(&count); err != nil {
			return nil, err
		}
		if count <= 1 {
			return nil, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能删除最后一名系统管理员")
		}
	}

	type membership struct {
		orgID, orgName, role string
	}
	rows, err := tx.Query(ctx, `
		SELECT o.id::text, o.name, om.role
		FROM organization_members om
		JOIN organizations o ON o.id = om.organization_id AND o.deleted_at IS NULL
		WHERE om.user_id = $1::uuid
	`, userID)
	if err != nil {
		return nil, err
	}
	var memberships []membership
	for rows.Next() {
		var m membership
		if err := rows.Scan(&m.orgID, &m.orgName, &m.role); err != nil {
			rows.Close()
			return nil, err
		}
		memberships = append(memberships, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	u.OrgCount = len(memberships)

	var orphanOrgIDs []string
	for _, m := range memberships {
		if m.role != "owner" {
			continue
		}
		var otherOwners, otherMembers int
		if err := tx.QueryRow(ctx, `
			SELECT
			  (SELECT COUNT(*) FROM organization_members om2 JOIN users u2 ON u2.id = om2.user_id
			    WHERE om2.organization_id = $1::uuid AND om2.role = 'owner' AND om2.user_id <> $2::uuid AND u2.deleted_at IS NULL),
			  (SELECT COUNT(*) FROM organization_members om3 JOIN users u3 ON u3.id = om3.user_id
			    WHERE om3.organization_id = $1::uuid AND om3.user_id <> $2::uuid AND u3.deleted_at IS NULL)
		`, m.orgID, userID).Scan(&otherOwners, &otherMembers); err != nil {
			return nil, err
		}
		if otherOwners == 0 {
			if otherMembers > 0 {
				return nil, apperr.New(http.StatusUnprocessableEntity, "ORG_LAST_OWNER",
					fmt.Sprintf("用户是组织「%s」唯一的所有者，请先在该组织内指定其他所有者后再删除", m.orgName))
			}
			orphanOrgIDs = append(orphanOrgIDs, m.orgID)
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE users SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1::uuid`, userID); err != nil {
		return nil, fmt.Errorf("删除用户失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE user_id = $1::uuid`, userID); err != nil {
		return nil, fmt.Errorf("移除用户组织成员关系失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid`, userID); err != nil {
		return nil, fmt.Errorf("吊销用户会话失败: %w", err)
	}
	for _, oid := range orphanOrgIDs {
		if _, err := tx.Exec(ctx, `UPDATE organizations SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1::uuid AND deleted_at IS NULL`, oid); err != nil {
			return nil, fmt.Errorf("清理个人工作区失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &u, nil
}

const adminOrgSelect = `
	SELECT o.id::text, o.slug, o.name, o.status, o.suspended_reason, o.created_at,
	       (SELECT COUNT(*) FROM organization_members om JOIN users u ON u.id = om.user_id WHERE om.organization_id = o.id AND u.deleted_at IS NULL),
	       (SELECT COUNT(*) FROM projects p WHERE p.organization_id = o.id AND p.deleted_at IS NULL),
	       o.max_projects, o.daily_token_limit, o.max_active_sandboxes
	FROM organizations o
`

func scanAdminOrg(row pgx.Row) (domain.AdminOrg, error) {
	var o domain.AdminOrg
	err := row.Scan(&o.ID, &o.Slug, &o.Name, &o.Status, &o.SuspendedReason,
		&o.CreatedAt, &o.MemberCount, &o.ProjectCount,
		&o.MaxProjects, &o.DailyTokenLimit, &o.MaxActiveSandboxes)
	return o, err
}

// ListAdminOrgs 返回平台管理端组织列表（元数据与计数，不含租户业务内容）。
func (p *PGStore) ListAdminOrgs(ctx context.Context, q string, limit int) ([]domain.AdminOrg, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q = strings.TrimSpace(q)
	rows, err := p.pool.Query(ctx, adminOrgSelect+`
		WHERE o.deleted_at IS NULL
		  AND ($1 = '' OR o.name ILIKE '%' || $1 || '%' OR o.slug ILIKE '%' || $1 || '%')
		ORDER BY o.created_at DESC
		LIMIT $2
	`, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.AdminOrg, 0)
	for rows.Next() {
		o, err := scanAdminOrg(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// GetAdminOrg 返回单个组织元数据。
func (p *PGStore) GetAdminOrg(ctx context.Context, orgID string) (*domain.AdminOrg, error) {
	o, err := scanAdminOrg(p.pool.QueryRow(ctx, adminOrgSelect+` WHERE o.id = $1::uuid AND o.deleted_at IS NULL`, orgID))
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("组织不存在")
		}
		return nil, err
	}
	return &o, nil
}

// UpdateOrgStatus 更新组织启停状态与原因；停用组织时在同一事务中取消该组织在途/排队任务，避免停用后继续消耗资源。
func (p *PGStore) UpdateOrgStatus(ctx context.Context, orgID, status, reason string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ct, err := tx.Exec(ctx, `
		UPDATE organizations SET status = $2, suspended_reason = $3, updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID, status, strings.TrimSpace(reason))
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织不存在")
	}
	if status == "suspended" {
		if _, err := tx.Exec(ctx, `
			UPDATE jobs SET status = 'canceled', last_error = '组织已被平台管理员停用', finished_at = NOW(), updated_at = NOW()
			WHERE organization_id = $1::uuid AND status IN ('queued', 'running')
		`, orgID); err != nil {
			return fmt.Errorf("取消已停用组织在途任务失败: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// IsOrgActive 判断指定组织是否存在且处于 active 状态（供预览代理、后台任务执行器二次校验）。
func (p *PGStore) IsOrgActive(ctx context.Context, orgID string) (bool, error) {
	var active bool
	err := p.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL AND status = 'active')
	`, strings.TrimSpace(orgID)).Scan(&active)
	return active, err
}

// GetOrgQuotas 返回组织的平台管控配额（0 表示不限）。
func (p *PGStore) GetOrgQuotas(ctx context.Context, orgID string) (domain.OrgQuotas, error) {
	var q domain.OrgQuotas
	err := p.pool.QueryRow(ctx, `
		SELECT max_projects, daily_token_limit, max_active_sandboxes
		FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL
	`, strings.TrimSpace(orgID)).Scan(&q.MaxProjects, &q.DailyTokenLimit, &q.MaxActiveSandboxes)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.OrgQuotas{}, apperr.NotFound("组织不存在")
		}
		return domain.OrgQuotas{}, err
	}
	return q, nil
}

// UpdateAdminOrgQuotas 由平台管理员更新租户配额（项目数、日 Token 限额、最大活跃沙箱数）。
func (p *PGStore) UpdateAdminOrgQuotas(ctx context.Context, orgID string, maxProjects *int, dailyTokenLimit *int64, maxActiveSandboxes *int) error {
	if maxProjects == nil && dailyTokenLimit == nil && maxActiveSandboxes == nil {
		return nil
	}
	var mpArg, dtArg, msArg any
	if maxProjects != nil {
		mpArg = *maxProjects
	}
	if dailyTokenLimit != nil {
		dtArg = *dailyTokenLimit
	}
	if maxActiveSandboxes != nil {
		msArg = *maxActiveSandboxes
	}
	ct, err := p.pool.Exec(ctx, `
		UPDATE organizations
		SET max_projects = COALESCE($2, max_projects),
		    daily_token_limit = COALESCE($3, daily_token_limit),
		    max_active_sandboxes = COALESCE($4, max_active_sandboxes),
		    updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID, mpArg, dtArg, msArg)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织不存在")
	}
	return nil
}

// CountOrgProjects 统计指定组织当前活跃（未软删除）项目数量。
func (p *PGStore) CountOrgProjects(ctx context.Context, orgID string) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM projects WHERE organization_id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&n)
	return n, err
}

// CountOrgActiveSandboxLeases 统计指定组织当前未过期的活跃/保活沙箱租约数量。
func (p *PGStore) CountOrgActiveSandboxLeases(ctx context.Context, orgID string) (int, error) {
	var n int
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM sandbox_leases WHERE organization_id = $1 AND expires_at > NOW()`, strings.TrimSpace(orgID)).Scan(&n)
	return n, err
}

// isUniqueViolation 判断数据库错误是否为唯一约束冲突（PostgreSQL 23505）。
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// CreateAdminOrg 由系统管理员创建组织：可指定所有者邮箱。
// 账号不归属组织，组织只维护成员关系：所有者邮箱已注册时直接绑定为 owner；
// 尚未注册时自动新建待激活账号（password_hash IS NULL）并绑定为 owner，由调用方签发激活令牌发邮件。
func (p *PGStore) CreateAdminOrg(ctx context.Context, input domain.CreateAdminOrgInput) (*domain.AdminOrg, *domain.AdminUser, error) {
	name := strings.TrimSpace(input.Name)
	slug := strings.TrimSpace(input.Slug)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ownerID string
	var pendingOwner *domain.AdminUser
	if ownerEmail := strings.ToLower(strings.TrimSpace(input.OwnerEmail)); ownerEmail != "" {
		if err := tx.QueryRow(ctx, `
			SELECT id::text FROM users WHERE lower(email) = $1 AND deleted_at IS NULL
		`, ownerEmail).Scan(&ownerID); err != nil {
			if err != pgx.ErrNoRows {
				return nil, nil, err
			}
			// 未注册：自动创建待激活账号，密码由所有者本人在激活邮件中设置。
			displayName, _, _ := strings.Cut(ownerEmail, "@")
			ownerID = db.NewUUIDv7()
			if _, ierr := tx.Exec(ctx, `
				INSERT INTO users (id, email, password_hash, display_name, platform_role)
				VALUES ($1::uuid, $2, NULL, $3, '')
			`, ownerID, ownerEmail, displayName); ierr != nil {
				if isUniqueViolation(ierr) {
					return nil, nil, apperr.Conflict("EMAIL_EXISTS", "该邮箱已被其他账号使用")
				}
				return nil, nil, fmt.Errorf("创建所有者账号失败: %w", ierr)
			}
			pendingOwner = &domain.AdminUser{
				ID: ownerID, Email: ownerEmail, DisplayName: displayName, PendingActivation: true,
			}
		}
	}

	orgID := db.NewUUIDv7()
	var createdBy any
	if v := strings.TrimSpace(input.CreatedBy); v != "" {
		createdBy = v
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO organizations (id, slug, name, created_by, status)
		VALUES ($1::uuid, $2, $3, $4::uuid, 'active')
	`, orgID, slug, name, createdBy); err != nil {
		if isUniqueViolation(err) {
			return nil, nil, apperr.Conflict("ORG_SLUG_EXISTS", "组织标识 slug 已被占用")
		}
		return nil, nil, fmt.Errorf("创建组织失败: %w", err)
	}
	if ownerID != "" {
		if _, err := tx.Exec(ctx, `
			INSERT INTO organization_members (organization_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'owner')
		`, orgID, ownerID); err != nil {
			return nil, nil, fmt.Errorf("绑定组织所有者失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("提交创建组织事务失败: %w", err)
	}
	created, err := p.GetAdminOrg(ctx, orgID)
	if err != nil {
		return nil, nil, err
	}
	if pendingOwner != nil {
		created.OwnerPendingActivation = true
	}
	return created, pendingOwner, nil
}

// UpdateAdminOrgProfile 修改组织基础信息（名称 / slug），slug 冲突返回 409。
func (p *PGStore) UpdateAdminOrgProfile(ctx context.Context, orgID string, name, slug *string) error {
	if name == nil && slug == nil {
		return nil
	}
	var nameArg, slugArg any
	if name != nil {
		nameArg = *name
	}
	if slug != nil {
		slugArg = *slug
	}
	ct, err := p.pool.Exec(ctx, `
		UPDATE organizations
		SET name = COALESCE($2, name), slug = COALESCE($3, slug), updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID, nameArg, slugArg)
	if err != nil {
		if isUniqueViolation(err) {
			return apperr.Conflict("ORG_SLUG_EXISTS", "组织标识 slug 已被占用")
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织不存在")
	}
	return nil
}

// DeleteAdminOrg 软删除组织：在同一事务中软删组织、吊销该组织活跃会话、取消在途任务并清理预览路由与沙箱租约。
func (p *PGStore) DeleteAdminOrg(ctx context.Context, orgID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	ct, err := tx.Exec(ctx, `
		UPDATE organizations SET deleted_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织不存在")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE active_organization_id = $1::uuid`, orgID); err != nil {
		return fmt.Errorf("吊销组织会话失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE jobs SET status = 'canceled', finished_at = NOW(), updated_at = NOW()
		WHERE organization_id = $1::uuid AND status IN ('queued', 'running')
	`, orgID); err != nil {
		return fmt.Errorf("取消组织在途任务失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM preview_routes WHERE organization_id = $1::uuid`, orgID); err != nil {
		return fmt.Errorf("清理组织预览路由失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sandbox_leases WHERE organization_id = $1::uuid`, orgID); err != nil {
		return fmt.Errorf("清理组织沙箱租约失败: %w", err)
	}
	return tx.Commit(ctx)
}

// GetAdminOverview 返回平台管理端概览统计。
func (p *PGStore) GetAdminOverview(ctx context.Context) (domain.AdminOverview, error) {
	var out domain.AdminOverview
	if err := p.pool.QueryRow(ctx, `
		SELECT
			(SELECT COUNT(*) FROM organizations WHERE deleted_at IS NULL),
			(SELECT COUNT(*) FROM organizations WHERE deleted_at IS NULL AND status = 'active'),
			(SELECT COUNT(*) FROM organizations WHERE deleted_at IS NULL AND status = 'suspended'),
			(SELECT COUNT(*) FROM users WHERE deleted_at IS NULL),
			(SELECT COUNT(*) FROM users WHERE deleted_at IS NULL AND platform_role = 'system_admin'),
			(SELECT COUNT(*) FROM projects WHERE deleted_at IS NULL),
			(SELECT COALESCE(SUM(token_input + token_output), 0) FROM ai_usage_events)
	`).Scan(&out.OrganizationCount, &out.ActiveOrgs, &out.SuspendedOrgs, &out.UserCount, &out.SystemAdminCount, &out.ProjectCount, &out.TokenTotal); err != nil {
		return domain.AdminOverview{}, err
	}
	return out, nil
}

// AppendPlatformAuditLog 追加平台级审计日志。
func (p *PGStore) AppendPlatformAuditLog(ctx context.Context, entry domain.PlatformAuditLog) error {
	if entry.ID == "" {
		entry.ID = db.NewUUIDv7()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	meta, _ := json.Marshal(entry.Metadata)
	if _, err := p.pool.Exec(ctx, `
		INSERT INTO platform_audit_logs (id, actor_user_id, actor_email, action, target_type, target_id, summary, metadata, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)
	`, entry.ID, entry.ActorUserID, entry.ActorEmail, entry.Action, entry.TargetType, entry.TargetID, entry.Summary, meta, entry.CreatedAt); err != nil {
		return fmt.Errorf("写入平台审计失败: %w", err)
	}
	return nil
}

// ListPlatformAuditLogs 返回平台级审计日志（倒序）。
func (p *PGStore) ListPlatformAuditLogs(ctx context.Context, limit int) ([]domain.PlatformAuditLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, actor_user_id::text, actor_email, action, target_type, target_id, summary, metadata, created_at
		FROM platform_audit_logs ORDER BY created_at DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.PlatformAuditLog, 0)
	for rows.Next() {
		var a domain.PlatformAuditLog
		var meta []byte
		if err := rows.Scan(&a.ID, &a.ActorUserID, &a.ActorEmail, &a.Action, &a.TargetType, &a.TargetID, &a.Summary, &meta, &a.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(meta, &a.Metadata)
		out = append(out, a)
	}
	return out, rows.Err()
}

// EnsureAuthzCatalog 同步代码声明的权限目录与角色；仅在 role_permissions 为空时写入默认授权。
func (p *PGStore) EnsureAuthzCatalog(ctx context.Context, roles []domain.AuthzRole, perms []domain.AuthzPermission, defaultDirect map[string][]string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 记录升级前已存在的权限点，用于识别本次新增权限点并自动按默认授权下发。
	existingPermCodes := map[string]bool{}
	erows, err := tx.Query(ctx, `SELECT code FROM authz_permissions`)
	if err != nil {
		return err
	}
	for erows.Next() {
		var code string
		if err := erows.Scan(&code); err != nil {
			erows.Close()
			return err
		}
		existingPermCodes[code] = true
	}
	erows.Close()
	if err := erows.Err(); err != nil {
		return err
	}

	for _, r := range roles {
		if _, err := tx.Exec(ctx, `
			INSERT INTO authz_roles (code, name, description, rank, parent_code, is_system)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), TRUE)
			ON CONFLICT (code) DO UPDATE SET
				name = EXCLUDED.name, description = EXCLUDED.description, rank = EXCLUDED.rank,
				parent_code = EXCLUDED.parent_code, is_system = TRUE
		`, r.Code, r.Name, r.Description, r.Rank, r.ParentCode); err != nil {
			return fmt.Errorf("同步角色 %s 失败: %w", r.Code, err)
		}
	}
	keep := map[string]bool{}
	for _, perm := range perms {
		keep[perm.Code] = true
		if _, err := tx.Exec(ctx, `
			INSERT INTO authz_permissions (code, module, label, description, risk, lock_owner, sort_order)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (code) DO UPDATE SET
				module = EXCLUDED.module, label = EXCLUDED.label, description = EXCLUDED.description,
				risk = EXCLUDED.risk, lock_owner = EXCLUDED.lock_owner, sort_order = EXCLUDED.sort_order
		`, perm.Code, perm.Module, perm.Label, perm.Description, perm.Risk, perm.LockOwner, perm.SortOrder); err != nil {
			return fmt.Errorf("同步权限点 %s 失败: %w", perm.Code, err)
		}
	}
	rows, err := tx.Query(ctx, `SELECT code FROM authz_permissions`)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			rows.Close()
			return err
		}
		if !keep[code] {
			stale = append(stale, code)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, code := range stale {
		if _, err := tx.Exec(ctx, `DELETE FROM authz_permissions WHERE code = $1`, code); err != nil {
			return err
		}
	}

	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM role_permissions`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		for _, r := range roles {
			for _, code := range defaultDirect[r.Code] {
				if !keep[code] {
					continue
				}
				if _, err := tx.Exec(ctx, `
					INSERT INTO role_permissions (role_code, permission_code) VALUES ($1, $2)
					ON CONFLICT DO NOTHING
				`, r.Code, code); err != nil {
					return fmt.Errorf("写入默认授权失败: %w", err)
				}
			}
		}
	} else {
		// 已有自定义策略的组织：仅对本次新增的权限点按默认授权补授，不覆盖管理端已有配置。
		for _, perm := range perms {
			if existingPermCodes[perm.Code] {
				continue
			}
			for _, r := range roles {
				for _, code := range defaultDirect[r.Code] {
					if code != perm.Code {
						continue
					}
					if _, err := tx.Exec(ctx, `
						INSERT INTO role_permissions (role_code, permission_code) VALUES ($1, $2)
						ON CONFLICT DO NOTHING
					`, r.Code, code); err != nil {
						return fmt.Errorf("写入新增权限点默认授权失败: %w", err)
					}
				}
			}
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO authz_meta (id, version) VALUES (1, 1) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// GetAuthzPolicy 读取当前角色、权限目录、直接授权与策略版本。
func (p *PGStore) GetAuthzPolicy(ctx context.Context) ([]domain.AuthzRole, []domain.AuthzPermission, map[string][]string, int, error) {
	var roles []domain.AuthzRole
	rrows, err := p.pool.Query(ctx, `SELECT code, name, description, rank, COALESCE(parent_code, ''), is_system FROM authz_roles ORDER BY rank ASC`)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	for rrows.Next() {
		var r domain.AuthzRole
		if err := rrows.Scan(&r.Code, &r.Name, &r.Description, &r.Rank, &r.ParentCode, &r.IsSystem); err != nil {
			rrows.Close()
			return nil, nil, nil, 0, err
		}
		roles = append(roles, r)
	}
	rrows.Close()
	if err := rrows.Err(); err != nil {
		return nil, nil, nil, 0, err
	}

	var perms []domain.AuthzPermission
	prows, err := p.pool.Query(ctx, `SELECT code, module, label, description, risk, lock_owner, sort_order FROM authz_permissions ORDER BY sort_order ASC, code ASC`)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	for prows.Next() {
		var perm domain.AuthzPermission
		if err := prows.Scan(&perm.Code, &perm.Module, &perm.Label, &perm.Description, &perm.Risk, &perm.LockOwner, &perm.SortOrder); err != nil {
			prows.Close()
			return nil, nil, nil, 0, err
		}
		perms = append(perms, perm)
	}
	prows.Close()
	if err := prows.Err(); err != nil {
		return nil, nil, nil, 0, err
	}

	direct := make(map[string][]string, len(roles))
	for _, r := range roles {
		direct[r.Code] = []string{}
	}
	drows, err := p.pool.Query(ctx, `SELECT role_code, permission_code FROM role_permissions`)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	for drows.Next() {
		var role, code string
		if err := drows.Scan(&role, &code); err != nil {
			drows.Close()
			return nil, nil, nil, 0, err
		}
		direct[role] = append(direct[role], code)
	}
	drows.Close()
	if err := drows.Err(); err != nil {
		return nil, nil, nil, 0, err
	}

	version := 1
	if err := p.pool.QueryRow(ctx, `SELECT version FROM authz_meta WHERE id = 1`).Scan(&version); err != nil && err != pgx.ErrNoRows {
		return nil, nil, nil, 0, err
	}
	return roles, perms, direct, version, nil
}

// ListOrgAuthzOverrides 加载全部已配置的组织级 RBAC 覆写策略（orgID -> role -> permissions）。
func (p *PGStore) ListOrgAuthzOverrides(ctx context.Context) (map[string]map[string][]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT organization_id::text, role_code, permission_code
		FROM org_role_permissions
		ORDER BY organization_id, role_code, permission_code
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]map[string][]string)
	for rows.Next() {
		var orgID, role, perm string
		if err := rows.Scan(&orgID, &role, &perm); err != nil {
			return nil, err
		}
		if out[orgID] == nil {
			out[orgID] = make(map[string][]string)
		}
		out[orgID][role] = append(out[orgID][role], perm)
	}
	return out, rows.Err()
}

// SaveOrgAuthzPolicy 保存指定组织的独立角色权限覆写策略并记录平台审计日志。
func (p *PGStore) SaveOrgAuthzPolicy(ctx context.Context, orgID string, direct map[string][]string, actorID, actorEmail, reason, summary string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT TRUE FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, orgID).Scan(&exists); err != nil {
		if err == pgx.ErrNoRows {
			return apperr.NotFound("组织不存在")
		}
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM org_role_permissions WHERE organization_id = $1::uuid`, orgID); err != nil {
		return err
	}
	for role, codes := range direct {
		for _, code := range codes {
			if _, err := tx.Exec(ctx, `
				INSERT INTO org_role_permissions (organization_id, role_code, permission_code, updated_by)
				VALUES ($1::uuid, $2, $3, NULLIF($4, '')::uuid)
			`, orgID, role, code, actorID); err != nil {
				return fmt.Errorf("保存组织权限策略失败: %w", err)
			}
		}
	}
	meta, _ := json.Marshal(map[string]any{"organization_id": orgID, "reason": reason})
	if _, err := tx.Exec(ctx, `
		INSERT INTO platform_audit_logs (id, actor_user_id, actor_email, action, target_type, target_id, summary, metadata)
		VALUES ($1::uuid, $2::uuid, $3, 'authz.org_policy_updated', 'organization', $4, $5, $6)
	`, db.NewUUIDv7(), actorID, actorEmail, orgID, summary, meta); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// DeleteOrgAuthzPolicy 清除指定组织的自定义权限覆写，使其恢复继承平台默认权限矩阵。
func (p *PGStore) DeleteOrgAuthzPolicy(ctx context.Context, orgID, actorID, actorEmail, reason string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM org_role_permissions WHERE organization_id = $1::uuid`, orgID); err != nil {
		return err
	}
	meta, _ := json.Marshal(map[string]any{"organization_id": orgID, "reason": reason})
	if _, err := tx.Exec(ctx, `
		INSERT INTO platform_audit_logs (id, actor_user_id, actor_email, action, target_type, target_id, summary, metadata)
		VALUES ($1::uuid, $2::uuid, $3, 'authz.org_policy_reset', 'organization', $4, $5, $6)
	`, db.NewUUIDv7(), actorID, actorEmail, orgID, "重置组织自定义权限策略为平台默认："+reason, meta); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SaveAuthzPolicy 事务保存矩阵：乐观锁校验版本、写修订快照与平台审计、递增版本号。
func (p *PGStore) SaveAuthzPolicy(ctx context.Context, expectedVersion int, direct map[string][]string, actorID, actorEmail, reason, action, summary string) (int, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var current int
	if err := tx.QueryRow(ctx, `SELECT version FROM authz_meta WHERE id = 1 FOR UPDATE`).Scan(&current); err != nil {
		if err == pgx.ErrNoRows {
			if _, ierr := tx.Exec(ctx, `INSERT INTO authz_meta (id, version) VALUES (1, 1)`); ierr != nil {
				return 0, ierr
			}
			current = 1
		} else {
			return 0, err
		}
	}
	if current != expectedVersion {
		return 0, apperr.New(http.StatusConflict, "AUTHZ_VERSION_CONFLICT", "权限策略已被其他人修改，请刷新后重试")
	}
	if _, err := tx.Exec(ctx, `DELETE FROM role_permissions`); err != nil {
		return 0, err
	}
	for role, codes := range direct {
		for _, code := range codes {
			if _, err := tx.Exec(ctx, `
				INSERT INTO role_permissions (role_code, permission_code, updated_by)
				VALUES ($1, $2, NULLIF($3, '')::uuid)
			`, role, code, actorID); err != nil {
				return 0, fmt.Errorf("保存权限授予失败: %w", err)
			}
		}
	}
	newVersion := current + 1
	if _, err := tx.Exec(ctx, `UPDATE authz_meta SET version = $1, updated_at = NOW() WHERE id = 1`, newVersion); err != nil {
		return 0, err
	}
	snapshot, _ := json.Marshal(direct)
	revID := db.NewUUIDv7()
	if _, err := tx.Exec(ctx, `
		INSERT INTO authz_policy_revisions (id, version, snapshot, reason, actor_user_id, actor_email)
		VALUES ($1::uuid, $2, $3, $4, NULLIF($5, '')::uuid, $6)
	`, revID, newVersion, snapshot, reason, actorID, actorEmail); err != nil {
		return 0, err
	}
	meta, _ := json.Marshal(map[string]any{"version": newVersion, "revision_id": revID})
	if _, err := tx.Exec(ctx, `
		INSERT INTO platform_audit_logs (id, actor_user_id, actor_email, action, target_type, target_id, summary, metadata)
		VALUES ($1::uuid, $2::uuid, $3, $4, 'authz_policy', $5, $6, $7)
	`, db.NewUUIDv7(), actorID, actorEmail, action, fmt.Sprintf("%d", newVersion), summary, meta); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return newVersion, nil
}

// ListAuthzRevisions 返回权限策略修订记录（倒序）。
func (p *PGStore) ListAuthzRevisions(ctx context.Context, limit int) ([]domain.AuthzRevision, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, version, snapshot, reason, COALESCE(actor_user_id::text, ''), actor_email, created_at
		FROM authz_policy_revisions ORDER BY created_at DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.AuthzRevision, 0)
	for rows.Next() {
		var rev domain.AuthzRevision
		var raw []byte
		if err := rows.Scan(&rev.ID, &rev.Version, &raw, &rev.Reason, &rev.ActorUserID, &rev.ActorEmail, &rev.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &rev.Snapshot)
		out = append(out, rev)
	}
	return out, rows.Err()
}

// GetAuthzRevision 读取单个修订快照。
func (p *PGStore) GetAuthzRevision(ctx context.Context, revisionID string) (*domain.AuthzRevision, error) {
	var rev domain.AuthzRevision
	var raw []byte
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, version, snapshot, reason, COALESCE(actor_user_id::text, ''), actor_email, created_at
		FROM authz_policy_revisions WHERE id = $1::uuid
	`, revisionID).Scan(&rev.ID, &rev.Version, &raw, &rev.Reason, &rev.ActorUserID, &rev.ActorEmail, &rev.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("权限策略修订版本不存在")
		}
		return nil, err
	}
	_ = json.Unmarshal(raw, &rev.Snapshot)
	return &rev, nil
}
