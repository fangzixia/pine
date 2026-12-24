package store

import (
	"context"
	"net/http"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// syncMemberProfileLocked 将账号邮箱/显示名同步到所有组织成员列表副本（调用方需持有锁）。
func (m *MemStore) syncMemberProfileLocked(userID, email, displayName string) {
	for oid, list := range m.members {
		for i := range list {
			if list[i].UserID == userID {
				list[i].Email = email
				list[i].DisplayName = displayName
			}
		}
		m.members[oid] = list
	}
}

// CreateOrgMemberAccount 由组织所有者/管理员为未注册邮箱开户并建立组织成员关系（内存版）：
// 账号为全局账号、初始无密码（待激活），按 input.Role 分配 admin/member（缺省 member），不创建个人工作区。
func (m *MemStore) CreateOrgMemberAccount(_ context.Context, input domain.CreateOrgMemberAccountInput) (*auth.OrgMember, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	email := strings.ToLower(strings.TrimSpace(input.Email))
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	role := strings.ToLower(strings.TrimSpace(input.Role))
	if role != domain.RoleAdmin && role != domain.RoleMember {
		role = domain.RoleMember
	}
	if _, exists := m.usersByEmail[email]; exists {
		return nil, apperr.Conflict("ACCOUNT_EXISTS", "该邮箱已有账号，请通过「邀请成员」发送加入邀请，由账号本人接受后建立组织关系")
	}
	if _, ok := m.orgs[input.OrganizationID]; !ok {
		return nil, apperr.NotFound("组织不存在")
	}
	uid := db.NewUUIDv7()
	now := time.Now()
	m.users[uid] = memUser{
		user:         domain.User{ID: uid, Email: email, DisplayName: displayName, CreatedAt: now},
		passwordHash: "",
	}
	m.usersByEmail[email] = uid
	m.members[input.OrganizationID] = append(m.members[input.OrganizationID], auth.OrgMember{
		UserID: uid, Email: email, DisplayName: displayName, Role: role, JoinedAt: now,
	})
	return &auth.OrgMember{
		UserID: uid, Email: email, DisplayName: displayName, Role: role,
		PendingActivation: true, JoinedAt: now,
	}, nil
}

// CreateAccountToken 为账号签发一次性令牌（内存版）；同用途旧令牌自动失效。
func (m *MemStore) CreateAccountToken(_ context.Context, userID, purpose string, tokenHash []byte, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, t := range m.accountTokens {
		if t.userID == userID && t.purpose == purpose && t.usedAt.IsZero() {
			t.usedAt = now
			m.accountTokens[k] = t
		}
	}
	m.accountTokens[string(tokenHash)] = memAccountToken{userID: userID, purpose: purpose, expiresAt: expiresAt}
	return nil
}

// ConsumeAccountToken 校验并消费一次性令牌（内存版）：设置新密码、失效其余令牌并吊销全部会话。
func (m *MemStore) ConsumeAccountToken(_ context.Context, tokenHash []byte, newPasswordHash string, now time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.accountTokens[string(tokenHash)]
	if !ok || !t.usedAt.IsZero() || now.After(t.expiresAt) {
		return "", apperr.New(http.StatusBadRequest, "INVALID_TOKEN", "链接无效或已过期，请重新获取")
	}
	mu, ok := m.users[t.userID]
	if !ok {
		return "", apperr.New(http.StatusBadRequest, "INVALID_TOKEN", "链接无效或已过期，请重新获取")
	}
	mu.passwordHash = newPasswordHash
	m.users[t.userID] = mu
	for k, tok := range m.accountTokens {
		if tok.userID == t.userID && tok.usedAt.IsZero() {
			tok.usedAt = now
			m.accountTokens[k] = tok
		}
	}
	for k, sess := range m.sessions {
		if sess.userID == t.userID {
			delete(m.sessions, k)
		}
	}
	return t.userID, nil
}

// GetUserPasswordHash 返回账号当前密码哈希（内存版）。
func (m *MemStore) GetUserPasswordHash(_ context.Context, userID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	mu, ok := m.users[userID]
	if !ok {
		return "", apperr.NotFound("账号不存在")
	}
	return mu.passwordHash, nil
}

// UpdateUserPassword 更新账号本人的密码哈希并吊销除当前会话外的其他会话（内存版）。
func (m *MemStore) UpdateUserPassword(_ context.Context, userID, passwordHash string, keepSessionTokenHash []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mu, ok := m.users[userID]
	if !ok {
		return apperr.NotFound("账号不存在")
	}
	mu.passwordHash = passwordHash
	m.users[userID] = mu
	keep := string(keepSessionTokenHash)
	for key, sess := range m.sessions {
		if sess.userID == userID && (keep == "" || key != keep) {
			delete(m.sessions, key)
		}
	}
	return nil
}

// UpdateUserProfile 由账号本人更新显示名与/或登录邮箱（内存版），返回更新后的邮箱与显示名。
func (m *MemStore) UpdateUserProfile(_ context.Context, userID string, displayName, email *string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mu, ok := m.users[userID]
	if !ok {
		return "", "", apperr.NotFound("账号不存在")
	}
	newEmail := mu.user.Email
	if email != nil {
		newEmail = strings.ToLower(strings.TrimSpace(*email))
		if existing, exists := m.usersByEmail[newEmail]; exists && existing != userID {
			return "", "", apperr.Conflict("EMAIL_EXISTS", "该邮箱已被其他账号使用")
		}
	}
	newName := mu.user.DisplayName
	if displayName != nil {
		newName = strings.TrimSpace(*displayName)
	}
	if newEmail != mu.user.Email {
		if m.usersByEmail[mu.user.Email] == userID {
			delete(m.usersByEmail, mu.user.Email)
		}
		m.usersByEmail[newEmail] = userID
	}
	mu.user.Email = newEmail
	mu.user.DisplayName = newName
	m.users[userID] = mu
	m.syncMemberProfileLocked(userID, newEmail, newName)
	return newEmail, newName, nil
}
