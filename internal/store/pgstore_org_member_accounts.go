package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

// CreateOrgMemberAccount 由组织所有者/管理员按邮箱为本组织新增成员：
//   - 若邮箱尚未注册：创建全局待激活账号（初始无密码）并建立组织成员关系，后续发送激活邮件由本人设置密码；
//   - 若邮箱已注册且已是本组织成员：返回 409 冲突；
//   - 若邮箱已注册但属于其他组织：禁止免同意强行拉人或回显对方真实姓名/激活状态，改为写入待接受的组织邀请（org_invitations），
//     必须由该账号本人在个人中心确认接受后才正式加入本组织。
func (p *PGStore) CreateOrgMemberAccount(ctx context.Context, input domain.CreateOrgMemberAccountInput) (*auth.OrgMember, error) {
	email := strings.ToLower(strings.TrimSpace(input.Email))
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	role := strings.ToLower(strings.TrimSpace(input.Role))
	if role != domain.RoleAdmin && role != domain.RoleMember {
		role = domain.RoleMember
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var orgExists bool
	if err := tx.QueryRow(ctx, `SELECT TRUE FROM organizations WHERE id = $1::uuid AND deleted_at IS NULL`, input.OrganizationID).Scan(&orgExists); err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("组织不存在")
		}
		return nil, err
	}

	now := timeutil.Now()
	var existingUserID string
	err = tx.QueryRow(ctx, `
		SELECT id::text FROM users WHERE lower(email) = $1 AND deleted_at IS NULL
	`, email).Scan(&existingUserID)
	if err != nil && err != pgx.ErrNoRows {
		return nil, fmt.Errorf("查询邮箱账号失败: %w", err)
	}

	if err == nil {
		// 已有全局账号：先检查是否已是本组织成员；若不是，则创建待本人确认的加入邀请而非强行拉入。
		var alreadyMember bool
		if merr := tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM organization_members WHERE organization_id = $1::uuid AND user_id = $2::uuid)
		`, input.OrganizationID, existingUserID).Scan(&alreadyMember); merr != nil {
			return nil, fmt.Errorf("校验组织成员关系失败: %w", merr)
		}
		if alreadyMember {
			return nil, apperr.Conflict("ALREADY_MEMBER", "该邮箱已是当前组织成员")
		}
		// 撤销同组织同邮箱的旧待处理邀请，生成新的 7 天有效随机邀请码。
		if _, rerr := tx.Exec(ctx, `
			UPDATE org_invitations SET status = 'revoked'
			WHERE organization_id = $1::uuid AND lower(email) = $2 AND status = 'pending'
		`, input.OrganizationID, email); rerr != nil {
			return nil, fmt.Errorf("更新历史邀请状态失败: %w", rerr)
		}
		rawCode := make([]byte, 24)
		if _, rerr := rand.Read(rawCode); rerr != nil {
			return nil, fmt.Errorf("生成邀请码失败: %w", rerr)
		}
		inviteCode := base64.RawURLEncoding.EncodeToString(rawCode)
		if _, ierr := tx.Exec(ctx, `
			INSERT INTO org_invitations (id, organization_id, email, role, invite_code, status, invited_by, expires_at, created_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, 'pending', $6, $7, $8)
		`, db.NewUUIDv7(), input.OrganizationID, email, role, inviteCode, input.CreatedBy, now.Add(7*24*time.Hour), now); ierr != nil {
			return nil, fmt.Errorf("创建组织加入邀请失败: %w", ierr)
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("提交邀请事务失败: %w", err)
		}
		// 返回调用方输入的显示名（不回显目标用户的真实姓名与激活状态，避免跨租户账号信息泄露）。
		return &auth.OrgMember{
			Email:             email,
			DisplayName:       displayName,
			Role:              role,
			PendingActivation: false,
			InvitationPending: true,
			InviteCode:        inviteCode,
			JoinedAt:          now,
		}, nil
	}

	userID := db.NewUUIDv7()
	if _, err := tx.Exec(ctx, `
		INSERT INTO users (id, email, password_hash, display_name) VALUES ($1::uuid, $2, NULL, $3)
	`, userID, email, displayName); err != nil {
		if isUniqueViolation(err) {
			return nil, apperr.Conflict("EMAIL_EXISTS", "该邮箱已被注册，请重试邀请")
		}
		return nil, fmt.Errorf("创建账号失败: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $4)
	`, input.OrganizationID, userID, role, now); err != nil {
		return nil, fmt.Errorf("建立组织成员关系失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交开户事务失败: %w", err)
	}
	return &auth.OrgMember{
		UserID: userID, Email: email, DisplayName: displayName, Role: role,
		PendingActivation: true, JoinedAt: now,
	}, nil
}

// ListUserPendingInvitations 列出指定邮箱当前未过期的待确认组织加入邀请。
func (p *PGStore) ListUserPendingInvitations(ctx context.Context, email string) ([]domain.OrgInvitation, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return []domain.OrgInvitation{}, nil
	}
	rows, err := p.pool.Query(ctx, `
		SELECT inv.id::text, inv.organization_id::text, o.name, o.slug, inv.email, inv.role,
		       inv.invite_code, inv.status, inv.invited_by, inv.expires_at, inv.created_at
		FROM org_invitations inv
		JOIN organizations o ON o.id = inv.organization_id AND o.deleted_at IS NULL AND o.status = 'active'
		WHERE lower(inv.email) = $1 AND inv.status = 'pending' AND inv.expires_at > NOW()
		ORDER BY inv.created_at DESC
	`, email)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.OrgInvitation, 0)
	for rows.Next() {
		var inv domain.OrgInvitation
		if err := rows.Scan(&inv.ID, &inv.OrganizationID, &inv.OrganizationName, &inv.OrganizationSlug,
			&inv.Email, &inv.Role, &inv.InviteCode, &inv.Status, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// AcceptOrgInvitation 由受邀账号本人确认接受组织邀请并建立成员关系。
func (p *PGStore) AcceptOrgInvitation(ctx context.Context, userID, email, inviteCode string) (*domain.OrgInvitation, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	inviteCode = strings.TrimSpace(inviteCode)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var inv domain.OrgInvitation
	err = tx.QueryRow(ctx, `
		SELECT inv.id::text, inv.organization_id::text, o.name, o.slug, inv.email, inv.role,
		       inv.invite_code, inv.status, inv.invited_by, inv.expires_at, inv.created_at
		FROM org_invitations inv
		JOIN organizations o ON o.id = inv.organization_id AND o.deleted_at IS NULL AND o.status = 'active'
		WHERE inv.invite_code = $1 AND lower(inv.email) = $2 AND inv.status = 'pending' AND inv.expires_at > NOW()
		FOR UPDATE OF inv
	`, inviteCode, email).Scan(
		&inv.ID, &inv.OrganizationID, &inv.OrganizationName, &inv.OrganizationSlug,
		&inv.Email, &inv.Role, &inv.InviteCode, &inv.Status, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("邀请不存在、已失效或不属于当前账号")
		}
		return nil, err
	}
	now := timeutil.Now()
	if _, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $4)
		ON CONFLICT (organization_id, user_id) DO NOTHING
	`, inv.OrganizationID, userID, inv.Role, now); err != nil {
		return nil, fmt.Errorf("加入目标组织失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE org_invitations SET status = 'accepted' WHERE id = $1::uuid`, inv.ID); err != nil {
		return nil, fmt.Errorf("更新邀请状态失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	inv.Status = "accepted"
	return &inv, nil
}

// DeclineOrgInvitation 由受邀账号本人拒绝组织邀请。
func (p *PGStore) DeclineOrgInvitation(ctx context.Context, email, inviteCode string) error {
	ct, err := p.pool.Exec(ctx, `
		UPDATE org_invitations SET status = 'revoked'
		WHERE invite_code = $1 AND lower(email) = $2 AND status = 'pending'
	`, strings.TrimSpace(inviteCode), strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("邀请不存在或已处理")
	}
	return nil
}

// CreateAccountToken 为账号签发一次性令牌（激活/密码重置）；同用途旧令牌自动失效。
func (p *PGStore) CreateAccountToken(ctx context.Context, userID, purpose string, tokenHash []byte, expiresAt time.Time) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE account_tokens SET used_at = NOW()
		WHERE user_id = $1::uuid AND purpose = $2 AND used_at IS NULL
	`, userID, purpose); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO account_tokens (id, user_id, purpose, token_hash, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5)
	`, db.NewUUIDv7(), userID, purpose, tokenHash, expiresAt); err != nil {
		return fmt.Errorf("签发账号令牌失败: %w", err)
	}
	return tx.Commit(ctx)
}

// ConsumeAccountToken 校验并消费一次性令牌（激活或密码重置）：设置新密码、令该令牌及其余未用令牌失效、吊销全部会话。
func (p *PGStore) ConsumeAccountToken(ctx context.Context, tokenHash []byte, newPasswordHash string, now time.Time) (string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var tokenID, userID string
	if err := tx.QueryRow(ctx, `
		SELECT t.id::text, t.user_id::text
		FROM account_tokens t
		JOIN users u ON u.id = t.user_id AND u.deleted_at IS NULL
		WHERE t.token_hash = $1 AND t.used_at IS NULL AND t.expires_at > $2
		FOR UPDATE OF t
	`, tokenHash, now).Scan(&tokenID, &userID); err != nil {
		if err == pgx.ErrNoRows {
			return "", apperr.New(http.StatusBadRequest, "INVALID_TOKEN", "链接无效或已过期，请重新获取")
		}
		return "", err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, updated_at = NOW() WHERE id = $1::uuid`, userID, newPasswordHash); err != nil {
		return "", fmt.Errorf("设置密码失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE account_tokens SET used_at = NOW() WHERE user_id = $1::uuid AND used_at IS NULL`, userID); err != nil {
		return "", fmt.Errorf("失效账号令牌失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid`, userID); err != nil {
		return "", fmt.Errorf("吊销会话失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return userID, nil
}

// GetUserPasswordHash 返回账号当前密码哈希（未设置密码的待激活账号返回空字符串）。
func (p *PGStore) GetUserPasswordHash(ctx context.Context, userID string) (string, error) {
	var hash string
	if err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(password_hash, '') FROM users WHERE id = $1::uuid AND deleted_at IS NULL
	`, userID).Scan(&hash); err != nil {
		if err == pgx.ErrNoRows {
			return "", apperr.NotFound("账号不存在")
		}
		return "", err
	}
	return hash, nil
}

// UpdateUserPassword 更新账号本人的密码哈希，并吊销除当前会话外的其他会话。
func (p *PGStore) UpdateUserPassword(ctx context.Context, userID, passwordHash string, keepSessionTokenHash []byte) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ct, err := tx.Exec(ctx, `
		UPDATE users SET password_hash = $2, updated_at = NOW() WHERE id = $1::uuid AND deleted_at IS NULL
	`, userID, passwordHash)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("账号不存在")
	}
	var keep any
	if len(keepSessionTokenHash) > 0 {
		keep = keepSessionTokenHash
	}
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid AND ($2::bytea IS NULL OR token_hash <> $2)`, userID, keep); err != nil {
		return fmt.Errorf("吊销其他会话失败: %w", err)
	}
	return tx.Commit(ctx)
}

// UpdateUserProfile 由账号本人更新显示名与/或登录邮箱，返回更新后的邮箱与显示名。
func (p *PGStore) UpdateUserProfile(ctx context.Context, userID string, displayName, email *string) (string, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var currentEmail, currentName string
	if err := tx.QueryRow(ctx, `
		SELECT email, display_name FROM users WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE
	`, userID).Scan(&currentEmail, &currentName); err != nil {
		if err == pgx.ErrNoRows {
			return "", "", apperr.NotFound("账号不存在")
		}
		return "", "", err
	}
	newEmail := currentEmail
	if email != nil {
		newEmail = strings.ToLower(strings.TrimSpace(*email))
	}
	newName := currentName
	if displayName != nil {
		newName = strings.TrimSpace(*displayName)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE users SET email = $2, display_name = $3, updated_at = NOW()
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, userID, newEmail, newName); err != nil {
		if isUniqueViolation(err) {
			return "", "", apperr.Conflict("EMAIL_EXISTS", "该邮箱已被其他账号使用")
		}
		return "", "", fmt.Errorf("更新账号资料失败: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", "", err
	}
	return newEmail, newName, nil
}
