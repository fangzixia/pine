package store

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/db"
	"matrix/internal/domain"
)

func (m *MemStore) ResolvePlatformSession(_ context.Context, tokenHash []byte) (*auth.OrgContext, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[string(tokenHash)]
	if !ok || time.Now().After(sess.exp) {
		return nil, apperr.Unauthorized("会话无效")
	}
	u := m.users[sess.userID].user
	org := m.orgs[sess.orgID]
	status := org.Status
	if status == "" {
		status = "active"
	}
	return &auth.OrgContext{
		UserID: u.ID, Email: u.Email, DisplayName: u.DisplayName,
		OrganizationID: org.ID, OrgName: org.Name, PlatformRole: m.platformRoles[sess.userID], OrgStatus: status,
	}, nil
}

func (m *MemStore) SetUserPlatformRoleByEmail(_ context.Context, email, role string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	uid, ok := m.usersByEmail[strings.ToLower(strings.TrimSpace(email))]
	if !ok {
		return nil
	}
	if strings.TrimSpace(role) == "" {
		delete(m.platformRoles, uid)
	} else {
		m.platformRoles[uid] = strings.TrimSpace(role)
	}
	return nil
}

func (m *MemStore) SetUserPlatformRole(_ context.Context, userID, role string) (domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	role = strings.TrimSpace(role)
	if role != "" && role != "system_admin" {
		return domain.AdminUser{}, apperr.Validation("平台角色仅支持置空或 system_admin", map[string]string{"platform_role": "非法值"})
	}
	mu, ok := m.users[userID]
	if !ok {
		return domain.AdminUser{}, apperr.NotFound("用户不存在")
	}
	current := m.platformRoles[userID]
	if current == "system_admin" && role == "" {
		count := 0
		for _, r := range m.platformRoles {
			if r == "system_admin" {
				count++
			}
		}
		if count <= 1 {
			return domain.AdminUser{}, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能降级最后一名系统管理员")
		}
	}
	if role == "" {
		delete(m.platformRoles, userID)
	} else {
		m.platformRoles[userID] = role
	}
	orgCount := 0
	for _, list := range m.members {
		for _, mem := range list {
			if mem.UserID == userID {
				orgCount++
				break
			}
		}
	}
	return domain.AdminUser{ID: mu.user.ID, Email: mu.user.Email, DisplayName: mu.user.DisplayName, PlatformRole: role, OrgCount: orgCount, PendingActivation: mu.passwordHash == "", CreatedAt: mu.user.CreatedAt}, nil
}

// adminOrgCountLocked 统计用户在团队组织（非个人工作区）中担任所有者/管理员的数量。
func (m *MemStore) adminOrgCountLocked(userID string) int {
	count := 0
	for oid, list := range m.members {
		org, ok := m.orgs[oid]
		if !ok || org.IsPersonal {
			continue
		}
		for _, mem := range list {
			if mem.UserID == userID && (mem.Role == "owner" || mem.Role == "admin") {
				count++
				break
			}
		}
	}
	return count
}

// activeOrgCountLocked 统计用户当前仍有效的组织归属数量（含个人工作区）。
func (m *MemStore) activeOrgCountLocked(userID string) int {
	count := 0
	for oid, list := range m.members {
		if _, ok := m.orgs[oid]; !ok {
			continue
		}
		for _, mem := range list {
			if mem.UserID == userID {
				count++
				break
			}
		}
	}
	return count
}

func (m *MemStore) ListAdminUsers(_ context.Context, q string, limit int) ([]domain.AdminUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]domain.AdminUser, 0, len(m.users))
	for uid := range m.users {
		adminOrgCount := m.adminOrgCountLocked(uid)
		if !domain.PlatformManagesUser(m.platformRoles[uid], adminOrgCount, m.activeOrgCountLocked(uid)) {
			continue
		}
		u := m.adminUserLocked(uid)
		if q != "" && !strings.Contains(strings.ToLower(u.Email), q) && !strings.Contains(strings.ToLower(u.DisplayName), q) {
			continue
		}
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// adminUserLocked 组装用户元数据视图（调用方需持有锁）；所属组织数不包含已删除组织。
func (m *MemStore) adminUserLocked(userID string) domain.AdminUser {
	mu := m.users[userID]
	orgCount := 0
	for oid, list := range m.members {
		if _, ok := m.orgs[oid]; !ok {
			continue
		}
		for _, mem := range list {
			if mem.UserID == userID {
				orgCount++
				break
			}
		}
	}
	adminOrgCount := m.adminOrgCountLocked(userID)
	platformRole := m.platformRoles[userID]
	return domain.AdminUser{
		ID: mu.user.ID, Email: mu.user.Email, DisplayName: mu.user.DisplayName,
		PlatformRole: platformRole, OrgCount: orgCount, AdminOrgCount: adminOrgCount,
		AdminAccount:      domain.IsAdminAccount(platformRole, adminOrgCount),
		PendingActivation: mu.passwordHash == "", CreatedAt: mu.user.CreatedAt,
	}
}

// GetAdminUser 返回单个管理员账号元数据（内存版）。
func (m *MemStore) GetAdminUser(_ context.Context, userID string) (*domain.AdminUser, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.users[userID]; !ok {
		return nil, apperr.NotFound("用户不存在")
	}
	u := m.adminUserLocked(userID)
	return &u, nil
}

// CreateAdminUser 由系统管理员创建管理员账号（内存版）：账号固定为非系统管理员，并在指定团队组织中担任所有者（owner）。
func (m *MemStore) CreateAdminUser(_ context.Context, input domain.CreateAdminUserInput) (*domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	email := strings.ToLower(strings.TrimSpace(input.Email))
	if _, exists := m.usersByEmail[email]; exists {
		return nil, apperr.Conflict("EMAIL_EXISTS", "该邮箱已被注册")
	}
	displayName := strings.TrimSpace(input.DisplayName)
	if displayName == "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	orgID := strings.TrimSpace(input.OrganizationID)
	if orgID == "" {
		return nil, apperr.Validation("创建账号必须指定组织", map[string]string{"organization_id": "必填"})
	}
	if _, ok := m.orgs[orgID]; !ok {
		return nil, apperr.BadRequest("ORG_NOT_FOUND", "指定组织不存在或已删除")
	}
	uid := db.NewUUIDv7()
	now := time.Now()
	m.users[uid] = memUser{
		user:         domain.User{ID: uid, Email: email, DisplayName: displayName, CreatedAt: now},
		passwordHash: "",
	}
	m.usersByEmail[email] = uid
	m.members[orgID] = append(m.members[orgID], auth.OrgMember{
		UserID: uid, Email: email, DisplayName: displayName, Role: domain.RoleOwner, JoinedAt: now,
	})
	u := m.adminUserLocked(uid)
	return &u, nil
}

// UpdateAdminUser 调整管理员账号的平台角色（内存版）；账号资料与密码归账号本人管理，平台端不再代改。
func (m *MemStore) UpdateAdminUser(_ context.Context, userID string, input domain.UpdateAdminUserInput) (*domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[userID]; !ok {
		return nil, apperr.NotFound("用户不存在")
	}
	currentPlatformRole := m.platformRoles[userID]
	if currentPlatformRole != "system_admin" && m.adminOrgCountLocked(userID) == 0 {
		return nil, apperr.New(http.StatusForbidden, "NOT_ADMIN_ACCOUNT", "系统管理员只能管理管理员账号，该用户是普通成员账号，请由所属组织管理员管理")
	}
	if input.PlatformRole != nil {
		role := strings.TrimSpace(*input.PlatformRole)
		if role != "" && role != "system_admin" {
			return nil, apperr.Validation("平台角色仅支持置空或 system_admin", map[string]string{"platform_role": "非法值"})
		}
		if currentPlatformRole == "system_admin" && role == "" {
			count := 0
			for uid, r := range m.platformRoles {
				if r == "system_admin" {
					if _, exists := m.users[uid]; exists {
						count++
					}
				}
			}
			if count <= 1 {
				return nil, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能降级最后一名系统管理员")
			}
		}
		if role == "" {
			delete(m.platformRoles, userID)
		} else {
			m.platformRoles[userID] = role
		}
		u := m.adminUserLocked(userID)
		return &u, nil
	}
	u := m.adminUserLocked(userID)
	return &u, nil
}

// DeleteAdminUser 删除用户（内存版）：吊销会话并移除组织成员关系；最后一名系统管理员不可删除；
// 若用户是仍有其他成员组织的唯一所有者则拒绝（ORG_LAST_OWNER），仅剩其一人的个人工作区随用户一并清理。
func (m *MemStore) DeleteAdminUser(_ context.Context, userID string) (*domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mu, ok := m.users[userID]
	if !ok {
		return nil, apperr.NotFound("用户不存在")
	}
	currentRole := m.platformRoles[userID]
	// 管理员账号与无组织账号（不属于任何有效组织，不在组织管理员管理范围内）可由平台删除。
	if currentRole != "system_admin" && m.adminOrgCountLocked(userID) == 0 && m.activeOrgCountLocked(userID) > 0 {
		return nil, apperr.New(http.StatusForbidden, "NOT_ADMIN_ACCOUNT", "系统管理员只能管理管理员账号，该用户是普通成员账号，请由所属组织管理员管理")
	}
	if currentRole == "system_admin" {
		count := 0
		for uid, r := range m.platformRoles {
			if r == "system_admin" {
				if _, exists := m.users[uid]; exists {
					count++
				}
			}
		}
		if count <= 1 {
			return nil, apperr.New(http.StatusUnprocessableEntity, "LAST_SYSTEM_ADMIN", "至少需要保留一名系统管理员，不能删除最后一名系统管理员")
		}
	}
	type membership struct {
		orgID, orgName, role string
	}
	var memberships []membership
	for oid, list := range m.members {
		org, exists := m.orgs[oid]
		if !exists {
			continue
		}
		for _, mem := range list {
			if mem.UserID == userID {
				memberships = append(memberships, membership{orgID: oid, orgName: org.Name, role: mem.Role})
				break
			}
		}
	}
	var orphanOrgIDs []string
	for _, mem := range memberships {
		if mem.role != "owner" {
			continue
		}
		otherOwners, otherMembers := 0, 0
		for _, x := range m.members[mem.orgID] {
			if x.UserID == userID {
				continue
			}
			otherMembers++
			if x.Role == "owner" {
				otherOwners++
			}
		}
		if otherOwners == 0 {
			if otherMembers > 0 {
				return nil, apperr.New(http.StatusUnprocessableEntity, "ORG_LAST_OWNER",
					"用户是组织「"+mem.orgName+"」唯一的所有者，请先在该组织内指定其他所有者后再删除")
			}
			orphanOrgIDs = append(orphanOrgIDs, mem.orgID)
		}
	}
	delete(m.users, userID)
	if m.usersByEmail[mu.user.Email] == userID {
		delete(m.usersByEmail, mu.user.Email)
	}
	delete(m.platformRoles, userID)
	for key, sess := range m.sessions {
		if sess.userID == userID {
			delete(m.sessions, key)
		}
	}
	for oid, list := range m.members {
		filtered := make([]auth.OrgMember, 0, len(list))
		for _, mem := range list {
			if mem.UserID != userID {
				filtered = append(filtered, mem)
			}
		}
		m.members[oid] = filtered
	}
	for _, oid := range orphanOrgIDs {
		delete(m.orgs, oid)
		delete(m.members, oid)
		delete(m.subscriptions, oid)
	}
	return &domain.AdminUser{
		ID: mu.user.ID, Email: mu.user.Email, DisplayName: mu.user.DisplayName,
		PlatformRole: currentRole, OrgCount: len(memberships), CreatedAt: mu.user.CreatedAt,
	}, nil
}

func (m *MemStore) adminOrgFromLocked(orgID string) domain.AdminOrg {
	org := m.orgs[orgID]
	status := org.Status
	if status == "" {
		status = "active"
	}
	countProjects := 0
	for _, p := range m.projects {
		if p.OrganizationID == orgID {
			countProjects++
		}
	}
	out := domain.AdminOrg{
		ID: org.ID, Slug: org.Slug, Name: org.Name, Status: status, SuspendedReason: org.SuspendedReason,
		MemberCount: len(m.members[orgID]), ProjectCount: countProjects, CreatedAt: org.CreatedAt,
	}
	if sub, ok := m.subscriptions[orgID]; ok {
		out.PlanCode = sub.PlanCode
		out.SubscriptionStat = sub.Status
		out.AutoOverage = sub.AutoOverage
		out.MonthlyCapMicros = sub.MonthlyCapMicros
	}
	return out
}

func (m *MemStore) ListAdminOrgs(_ context.Context, q string, limit int) ([]domain.AdminOrg, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]domain.AdminOrg, 0, len(m.orgs))
	for oid := range m.orgs {
		org := m.orgs[oid]
		if q != "" && !strings.Contains(strings.ToLower(org.Name), q) && !strings.Contains(strings.ToLower(org.Slug), q) {
			continue
		}
		out = append(out, m.adminOrgFromLocked(oid))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *MemStore) GetAdminOrg(_ context.Context, orgID string) (*domain.AdminOrg, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.orgs[orgID]; !ok {
		return nil, apperr.NotFound("组织不存在")
	}
	o := m.adminOrgFromLocked(orgID)
	return &o, nil
}

func (m *MemStore) UpdateOrgStatus(_ context.Context, orgID, status, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	org, ok := m.orgs[orgID]
	if !ok {
		return apperr.NotFound("组织不存在")
	}
	org.Status = status
	org.SuspendedReason = strings.TrimSpace(reason)
	m.orgs[orgID] = org
	return nil
}

// CreateAdminOrg 由系统管理员创建组织（内存版）：所有者邮箱已注册则直接绑定为 owner，
// 未注册时自动新建待激活账号（passwordHash 为空）并绑定为 owner，由调用方签发激活令牌发邮件。
func (m *MemStore) CreateAdminOrg(_ context.Context, input domain.CreateAdminOrgInput) (*domain.AdminOrg, *domain.AdminUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	name := strings.TrimSpace(input.Name)
	slug := strings.TrimSpace(input.Slug)
	for _, o := range m.orgs {
		if o.Slug == slug {
			return nil, nil, apperr.Conflict("ORG_SLUG_EXISTS", "组织标识 slug 已被占用")
		}
	}
	var owner *auth.OrgMember
	var pendingOwner *domain.AdminUser
	ownerEmail := strings.ToLower(strings.TrimSpace(input.OwnerEmail))
	if ownerEmail != "" {
		uid, ok := m.usersByEmail[ownerEmail]
		if !ok {
			now := time.Now()
			displayName, _, _ := strings.Cut(ownerEmail, "@")
			uid = db.NewUUIDv7()
			m.users[uid] = memUser{
				user:         domain.User{ID: uid, Email: ownerEmail, DisplayName: displayName, CreatedAt: now},
				passwordHash: "",
			}
			m.usersByEmail[ownerEmail] = uid
			pendingOwner = &domain.AdminUser{
				ID: uid, Email: ownerEmail, DisplayName: displayName, PendingActivation: true,
			}
		}
		u := m.users[uid].user
		owner = &auth.OrgMember{UserID: uid, Email: u.Email, DisplayName: u.DisplayName, Role: "owner", JoinedAt: time.Now()}
	}
	oid := db.NewUUIDv7()
	now := time.Now()
	m.orgs[oid] = domain.Organization{
		ID: oid, Slug: slug, Name: name, Status: "active",
		Settings: map[string]any{"ai_engine": "builtin"}, CreatedAt: now,
	}
	if owner != nil {
		m.members[oid] = []auth.OrgMember{*owner}
	}
	planCode := strings.TrimSpace(input.PlanCode)
	if planCode == "" {
		planCode = "trial"
	}
	subStatus := "trialing"
	periodEnd := now.AddDate(0, 0, 30)
	if planCode != "trial" {
		subStatus = "active"
		periodEnd = now.AddDate(0, 1, 0)
	}
	m.subscriptions[oid] = domain.OrgSubscription{
		ID: db.NewUUIDv7(), OrganizationID: oid, PlanCode: planCode, Status: subStatus,
		PeriodStart: now, PeriodEnd: periodEnd, CreatedAt: now, UpdatedAt: now,
	}
	out := m.adminOrgFromLocked(oid)
	if pendingOwner != nil {
		out.OwnerPendingActivation = true
	}
	return &out, pendingOwner, nil
}

// UpdateAdminOrgProfile 修改组织名称 / slug（内存版）。
func (m *MemStore) UpdateAdminOrgProfile(_ context.Context, orgID string, name, slug *string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	org, ok := m.orgs[orgID]
	if !ok {
		return apperr.NotFound("组织不存在")
	}
	if slug != nil {
		for oid, other := range m.orgs {
			if oid != orgID && other.Slug == *slug {
				return apperr.Conflict("ORG_SLUG_EXISTS", "组织标识 slug 已被占用")
			}
		}
		org.Slug = *slug
	}
	if name != nil {
		org.Name = *name
	}
	m.orgs[orgID] = org
	return nil
}

// DeleteAdminOrg 软删除组织（内存版）：移除组织及其成员关系与订阅，相关租户会话随之失效。
func (m *MemStore) DeleteAdminOrg(_ context.Context, orgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.orgs[orgID]; !ok {
		return apperr.NotFound("组织不存在")
	}
	delete(m.orgs, orgID)
	delete(m.members, orgID)
	delete(m.subscriptions, orgID)
	return nil
}

func (m *MemStore) GetAdminOverview(_ context.Context) (domain.AdminOverview, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := domain.AdminOverview{}
	planCounts := map[string]int{}
	for oid, org := range m.orgs {
		out.OrganizationCount++
		status := org.Status
		if status == "suspended" {
			out.SuspendedOrgs++
		} else {
			out.ActiveOrgs++
		}
		if sub, ok := m.subscriptions[oid]; ok && sub.PlanCode != "" {
			planCounts[sub.PlanCode]++
		} else {
			planCounts["unassigned"]++
		}
	}
	out.UserCount = len(m.users)
	for _, r := range m.platformRoles {
		if r == "system_admin" {
			out.SystemAdminCount++
		}
	}
	for _, p := range m.projects {
		_ = p
		out.ProjectCount++
	}
	keys := make([]string, 0, len(planCounts))
	for k := range planCounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out.PlanDistribution = make([]domain.PlanCount, 0, len(keys))
	for _, k := range keys {
		out.PlanDistribution = append(out.PlanDistribution, domain.PlanCount{PlanCode: k, Count: planCounts[k]})
	}
	return out, nil
}

func (m *MemStore) AppendPlatformAuditLog(_ context.Context, entry domain.PlatformAuditLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.ID == "" {
		entry.ID = db.NewUUIDv7()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	m.platformAudits = append(m.platformAudits, entry)
	return nil
}

func (m *MemStore) ListPlatformAuditLogs(_ context.Context, limit int) ([]domain.PlatformAuditLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	n := min(len(m.platformAudits), limit)
	out := make([]domain.PlatformAuditLog, 0, n)
	for i := len(m.platformAudits) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.platformAudits[i])
	}
	return out, nil
}

func (m *MemStore) EnsureAuthzCatalog(_ context.Context, roles []domain.AuthzRole, perms []domain.AuthzPermission, defaultDirect map[string][]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existingCodes := map[string]bool{}
	for _, p := range m.authzPerms {
		existingCodes[p.Code] = true
	}
	m.authzRoles = append([]domain.AuthzRole(nil), roles...)
	m.authzPerms = append([]domain.AuthzPermission(nil), perms...)
	if m.authzVersion == 0 {
		m.authzVersion = 1
		m.authzDirect = make(map[string][]string, len(defaultDirect))
		for role, codes := range defaultDirect {
			m.authzDirect[role] = append([]string(nil), codes...)
		}
		return nil
	}
	// 已有策略：仅对新增权限点按默认授权补授，不覆盖管理端已有配置。
	for _, perm := range perms {
		if existingCodes[perm.Code] {
			continue
		}
		for _, role := range roles {
			for _, code := range defaultDirect[role.Code] {
				if code != perm.Code {
					continue
				}
				has := slices.Contains(m.authzDirect[role.Code], code)
				if !has {
					m.authzDirect[role.Code] = append(m.authzDirect[role.Code], code)
				}
			}
		}
	}
	return nil
}

func (m *MemStore) GetAuthzPolicy(_ context.Context) ([]domain.AuthzRole, []domain.AuthzPermission, map[string][]string, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	roles := append([]domain.AuthzRole(nil), m.authzRoles...)
	perms := append([]domain.AuthzPermission(nil), m.authzPerms...)
	direct := make(map[string][]string, len(m.authzDirect))
	for k, v := range m.authzDirect {
		direct[k] = append([]string(nil), v...)
	}
	return roles, perms, direct, m.authzVersion, nil
}

func (m *MemStore) SaveAuthzPolicy(_ context.Context, expectedVersion int, direct map[string][]string, actorID, actorEmail, reason, action, summary string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.authzVersion != expectedVersion {
		return 0, apperr.New(http.StatusConflict, "AUTHZ_VERSION_CONFLICT", "权限策略已被其他人修改，请刷新后重试")
	}
	next := make(map[string][]string, len(direct))
	for role, codes := range direct {
		next[role] = append([]string(nil), codes...)
	}
	m.authzDirect = next
	m.authzVersion++
	snapshot := make(map[string][]string, len(next))
	for role, codes := range next {
		snapshot[role] = append([]string(nil), codes...)
	}
	rev := domain.AuthzRevision{ID: db.NewUUIDv7(), Version: m.authzVersion, Snapshot: snapshot, Reason: reason, ActorUserID: actorID, ActorEmail: actorEmail, CreatedAt: time.Now()}
	m.authzRevisions = append(m.authzRevisions, rev)
	m.platformAudits = append(m.platformAudits, domain.PlatformAuditLog{
		ID: db.NewUUIDv7(), ActorUserID: actorID, ActorEmail: actorEmail, Action: action,
		TargetType: "authz_policy", TargetID: "v" + itoa(m.authzVersion), Summary: summary,
		Metadata: map[string]any{"version": m.authzVersion, "revision_id": rev.ID}, CreatedAt: time.Now(),
	})
	return m.authzVersion, nil
}

func (m *MemStore) ListAuthzRevisions(_ context.Context, limit int) ([]domain.AuthzRevision, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	out := make([]domain.AuthzRevision, 0, limit)
	for i := len(m.authzRevisions) - 1; i >= 0 && len(out) < limit; i-- {
		rev := m.authzRevisions[i]
		snap := make(map[string][]string, len(rev.Snapshot))
		for k, v := range rev.Snapshot {
			snap[k] = append([]string(nil), v...)
		}
		rev.Snapshot = snap
		out = append(out, rev)
	}
	return out, nil
}

func (m *MemStore) GetAuthzRevision(_ context.Context, revisionID string) (*domain.AuthzRevision, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, rev := range m.authzRevisions {
		if rev.ID == revisionID {
			snap := make(map[string][]string, len(rev.Snapshot))
			for k, v := range rev.Snapshot {
				snap[k] = append([]string(nil), v...)
			}
			rev.Snapshot = snap
			return &rev, nil
		}
	}
	return nil, apperr.NotFound("权限策略修订版本不存在")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
