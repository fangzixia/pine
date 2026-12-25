package store

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// CreateOrgMemberAccount 由组织所有者/管理员按邮箱为本组织新增成员：
// 若邮箱尚未注册，创建全局账号（初始无密码、待激活）并建立组织成员关系；
// 若邮箱已存在且尚未加入本组织，直接复用该账号建立组织成员关系；若已是本组织成员则返回冲突。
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

	now := time.Now().UTC()
	var userID, resolvedName string
	var pendingActivation bool
	err = tx.QueryRow(ctx, `
		SELECT id::text, display_name, (password_hash IS NULL OR password_hash = '')
		FROM users
		WHERE email = $1 AND deleted_at IS NULL
	`, email).Scan(&userID, &resolvedName, &pendingActivation)
	if err == pgx.ErrNoRows {
		userID = db.NewUUIDv7()
		resolvedName = displayName
		pendingActivation = true
		if _, err := tx.Exec(ctx, `
			INSERT INTO users (id, email, password_hash, display_name) VALUES ($1::uuid, $2, NULL, $3)
		`, userID, email, resolvedName); err != nil {
			return nil, fmt.Errorf("创建账号失败: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("查询邮箱账号失败: %w", err)
	}

	ct, err := tx.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role, created_at, updated_at)
		SELECT o.id, $2::uuid, $3, $4, $4
		FROM organizations o
		WHERE o.id = $1::uuid AND o.deleted_at IS NULL
	`, input.OrganizationID, userID, role, now)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, apperr.Conflict("ALREADY_MEMBER", "该邮箱已是当前组织成员")
		}
		return nil, fmt.Errorf("建立组织成员关系失败: %w", err)
	}
	if ct.RowsAffected() == 0 {
		return nil, apperr.NotFound("组织不存在")
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交开户事务失败: %w", err)
	}
	return &auth.OrgMember{
		UserID: userID, Email: email, DisplayName: resolvedName, Role: role,
		PendingActivation: pendingActivation, JoinedAt: now,
	}, nil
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
