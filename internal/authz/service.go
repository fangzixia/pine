package authz

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"pine/internal/apperr"
	"pine/internal/domain"
)

// Repository 定义权限策略持久化契约（由 store.Repository 实现）。
type Repository interface {
	EnsureAuthzCatalog(ctx context.Context, roles []domain.AuthzRole, perms []domain.AuthzPermission, defaultDirect map[string][]string) error
	GetAuthzPolicy(ctx context.Context) (roles []domain.AuthzRole, perms []domain.AuthzPermission, direct map[string][]string, version int, err error)
	SaveAuthzPolicy(ctx context.Context, expectedVersion int, direct map[string][]string, actorID, actorEmail, reason, action, summary string) (newVersion int, err error)
	ListOrgAuthzOverrides(ctx context.Context) (map[string]map[string][]string, error)
	SaveOrgAuthzPolicy(ctx context.Context, orgID string, direct map[string][]string, actorID, actorEmail, reason, summary string) error
	DeleteOrgAuthzPolicy(ctx context.Context, orgID, actorID, actorEmail, reason string) error
	ListAuthzRevisions(ctx context.Context, limit int) ([]domain.AuthzRevision, error)
	GetAuthzRevision(ctx context.Context, revisionID string) (*domain.AuthzRevision, error)
}

type orgPolicyEntry struct {
	enforcer  *casbin.SyncedEnforcer
	direct    map[string][]string
	effective map[string][]string
}

// Service 封装 Casbin 决策器与数据库策略快照，支持平台默认矩阵、按组织独立策略覆写与运行时热更新。
type Service struct {
	repo Repository

	mu          sync.RWMutex
	enforcer    *casbin.SyncedEnforcer
	orgPolicies map[string]*orgPolicyEntry
	roles       []domain.AuthzRole
	perms       []domain.AuthzPermission
	direct      map[string][]string
	effective   map[string][]string
	version     int

	permSet map[string]domain.AuthzPermission
}

// NewService 同步权限目录（首次写入默认授权），并加载当前策略构建 Casbin 决策器。
func NewService(ctx context.Context, repo Repository) (*Service, error) {
	roles := Roles()
	perms := Catalog()
	if err := repo.EnsureAuthzCatalog(ctx, roles, perms, DefaultDirectPermissions()); err != nil {
		return nil, fmt.Errorf("同步权限目录失败: %w", err)
	}
	s := &Service{repo: repo, permSet: make(map[string]domain.AuthzPermission, len(perms))}
	for _, p := range perms {
		s.permSet[p.Code] = p
	}
	if err := s.Reload(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Reload 从数据库读取平台默认策略及全部组织级自定义覆写策略，并原子替换内存决策器。
func (s *Service) Reload(ctx context.Context) error {
	roles, perms, direct, version, err := s.repo.GetAuthzPolicy(ctx)
	if err != nil {
		return fmt.Errorf("加载权限策略失败: %w", err)
	}
	enforcer, effective, err := buildEnforcer(roles, direct, "*")
	if err != nil {
		return err
	}
	orgOverrides, err := s.repo.ListOrgAuthzOverrides(ctx)
	if err != nil {
		return fmt.Errorf("加载组织级权限覆写失败: %w", err)
	}
	orgPolicies := make(map[string]*orgPolicyEntry, len(orgOverrides))
	for orgID, orgDirect := range orgOverrides {
		filled := make(map[string][]string, len(roles))
		for _, r := range roles {
			filled[r.Code] = append([]string(nil), orgDirect[r.Code]...)
		}
		oe, oeff, berr := buildEnforcer(roles, filled, orgID)
		if berr != nil {
			continue
		}
		orgPolicies[orgID] = &orgPolicyEntry{
			enforcer:  oe,
			direct:    filled,
			effective: oeff,
		}
	}
	s.mu.Lock()
	s.roles = roles
	s.perms = perms
	s.direct = cloneStringMap(direct)
	s.effective = effective
	s.orgPolicies = orgPolicies
	s.version = version
	s.enforcer = enforcer
	s.mu.Unlock()
	return nil
}

func buildEnforcer(roles []domain.AuthzRole, direct map[string][]string, domainScope string) (*casbin.SyncedEnforcer, map[string][]string, error) {
	if strings.TrimSpace(domainScope) == "" {
		domainScope = "*"
	}
	m := model.NewModel()
	m.AddDef("r", "r", "sub, dom, obj, act")
	m.AddDef("p", "p", "sub, dom, obj, act")
	m.AddDef("g", "g", "_, _")
	m.AddDef("e", "e", "some(where (p.eft == allow))")
	m.AddDef("m", "m", `g(r.sub, p.sub) && (r.dom == p.dom || p.dom == "*") && (p.obj == "*" || r.obj == p.obj) && (p.act == "*" || r.act == p.act)`)
	e, err := casbin.NewSyncedEnforcer(m)
	if err != nil {
		return nil, nil, fmt.Errorf("初始化 Casbin 决策器失败: %w", err)
	}
	for _, role := range roles {
		if role.ParentCode != "" {
			if _, err := e.AddGroupingPolicy(role.Code, role.ParentCode); err != nil {
				return nil, nil, fmt.Errorf("加载角色继承失败: %w", err)
			}
		}
		for _, code := range direct[role.Code] {
			obj, act, ok := splitPermission(code)
			if !ok {
				return nil, nil, fmt.Errorf("非法权限点编码: %s", code)
			}
			if _, err := e.AddPolicy(role.Code, domainScope, obj, act); err != nil {
				return nil, nil, fmt.Errorf("加载权限策略失败: %w", err)
			}
		}
	}
	effective := map[string][]string{}
	for _, role := range roles {
		effective[role.Code] = effectivePermissions(role.Code, roles, direct, map[string]bool{})
	}
	return e, effective, nil
}

func effectivePermissions(role string, roles []domain.AuthzRole, direct map[string][]string, visiting map[string]bool) []string {
	if visiting[role] {
		return nil
	}
	visiting[role] = true
	seen := map[string]bool{}
	var out []string
	for _, p := range direct[role] {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	parent := ""
	for _, r := range roles {
		if r.Code == role {
			parent = r.ParentCode
			break
		}
	}
	if parent != "" {
		for _, p := range effectivePermissions(parent, roles, direct, visiting) {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func splitPermission(code string) (obj, act string, ok bool) {
	code = strings.TrimSpace(code)
	idx := strings.Index(code, ":")
	if idx <= 0 || idx >= len(code)-1 {
		return "", "", false
	}
	return code[:idx], code[idx+1:], true
}

func cloneStringMap(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}

// Can 判断某角色在指定组织域下是否拥有权限点 perm：若该组织配置了独立策略覆写则优先使用组织策略，否则回退平台默认策略。
func (s *Service) Can(role, orgID string, perm Permission) bool {
	if s == nil {
		return false
	}
	obj, act, ok := splitPermission(string(perm))
	if !ok {
		return false
	}
	s.mu.RLock()
	e := s.enforcer
	if orgEntry := s.orgPolicies[strings.TrimSpace(orgID)]; orgEntry != nil && orgEntry.enforcer != nil {
		e = orgEntry.enforcer
	}
	s.mu.RUnlock()
	if e == nil {
		return false
	}
	allowed, err := e.Enforce(strings.TrimSpace(role), strings.TrimSpace(orgID), obj, act)
	return err == nil && allowed
}

// Permissions 返回某角色在平台默认矩阵下生效的全部权限点（含继承）。
func (s *Service) Permissions(role string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.effective[role]...)
}

// PermissionsForOrg 返回某角色在指定组织内生效的全部权限点（优先使用组织独立覆写策略）。
func (s *Service) PermissionsForOrg(role, orgID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if orgEntry := s.orgPolicies[strings.TrimSpace(orgID)]; orgEntry != nil {
		return append([]string(nil), orgEntry.effective[role]...)
	}
	return append([]string(nil), s.effective[role]...)
}

// MatrixForOrg 返回指定组织的权限矩阵以及是否启用了组织级覆写。
func (s *Service) MatrixForOrg(orgID string) (domain.AuthzMatrix, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roles := append([]domain.AuthzRole(nil), s.roles...)
	perms := append([]domain.AuthzPermission(nil), s.perms...)
	locked := make([]string, 0)
	for _, p := range perms {
		if p.LockOwner {
			locked = append(locked, p.Code)
		}
	}
	if orgEntry := s.orgPolicies[strings.TrimSpace(orgID)]; orgEntry != nil {
		return domain.AuthzMatrix{
			Roles:          roles,
			Permissions:    perms,
			PermissionTree: PermissionTree(perms),
			Direct:         cloneStringMap(orgEntry.direct),
			Effective:      cloneStringMap(orgEntry.effective),
			LockedOwner:    locked,
			Version:        s.version,
		}, true
	}
	return domain.AuthzMatrix{
		Roles:          roles,
		Permissions:    perms,
		PermissionTree: PermissionTree(perms),
		Direct:         cloneStringMap(s.direct),
		Effective:      cloneStringMap(s.effective),
		LockedOwner:    locked,
		Version:        s.version,
	}, false
}

// Version 返回当前策略版本号。
func (s *Service) Version() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.version
}

// Matrix 返回角色权限矩阵（直接授权 + 生效授权）。
func (s *Service) Matrix() domain.AuthzMatrix {
	s.mu.RLock()
	defer s.mu.RUnlock()
	roles := append([]domain.AuthzRole(nil), s.roles...)
	perms := append([]domain.AuthzPermission(nil), s.perms...)
	locked := make([]string, 0)
	for _, p := range perms {
		if p.LockOwner {
			locked = append(locked, p.Code)
		}
	}
	return domain.AuthzMatrix{
		Roles:          roles,
		Permissions:    perms,
		PermissionTree: PermissionTree(perms),
		Direct:         cloneStringMap(s.direct),
		Effective:      cloneStringMap(s.effective),
		LockedOwner:    locked,
		Version:        s.version,
	}
}

func (s *Service) normalizeDirect(input map[string][]string) (map[string][]string, error) {
	knownRoles := map[string]bool{}
	for _, r := range s.roles {
		knownRoles[r.Code] = true
	}
	for role := range input {
		if !knownRoles[role] {
			return nil, apperr.Validation(fmt.Sprintf("未知角色：%s", role), map[string]string{"roles": "仅支持系统内置角色"})
		}
	}
	out := make(map[string][]string, len(s.roles))
	for _, r := range s.roles {
		chosen := map[string]bool{}
		for _, code := range input[r.Code] {
			code = strings.TrimSpace(code)
			if _, ok := s.permSet[code]; !ok {
				return nil, apperr.Validation(fmt.Sprintf("未知权限点：%s", code), map[string]string{"permissions": "包含目录外权限点"})
			}
			chosen[code] = true
		}
		// 按权限目录顺序输出，保证快照与审计摘要稳定。
		list := make([]string, 0, len(chosen))
		for _, p := range s.perms {
			if chosen[p.Code] {
				list = append(list, p.Code)
			}
		}
		out[r.Code] = list
	}
	return out, nil
}

func (s *Service) validateLockedOwner(roles []domain.AuthzRole, direct map[string][]string) error {
	effective := map[string][]string{}
	for _, r := range roles {
		effective[r.Code] = effectivePermissions(r.Code, roles, direct, map[string]bool{})
	}
	ownerPerms := map[string]bool{}
	for _, p := range effective["owner"] {
		ownerPerms[p] = true
	}
	for _, p := range s.perms {
		if p.LockOwner && !ownerPerms[p.Code] {
			return apperr.Validation(fmt.Sprintf("不能取消所有者（owner）的核心权限：%s", p.Code), map[string]string{"permissions": "owner 核心权限不可取消"})
		}
	}
	return nil
}

func (s *Service) diffSummary(oldDirect, newDirect map[string][]string) (summary string, hasHighRisk bool) {
	var parts []string
	oldEff := effectiveFor(s.roles, oldDirect)
	newEff := effectiveFor(s.roles, newDirect)
	// 以角色生效权限对比，能反映继承带来的实际变化。
	roleOrder := []string{"member", "admin", "owner"}
	roleNames := map[string]string{"member": "成员", "admin": "管理员", "owner": "所有者"}
	for _, role := range roleOrder {
		oldSet := toSet(oldEff[role])
		newSet := toSet(newEff[role])
		var added, removed []string
		for code := range newSet {
			if !oldSet[code] {
				added = append(added, code)
				if p, ok := s.permSet[code]; ok && p.Risk == "high" {
					hasHighRisk = true
				}
			}
		}
		for code := range oldSet {
			if !newSet[code] {
				removed = append(removed, code)
				if p, ok := s.permSet[code]; ok && p.Risk == "high" {
					hasHighRisk = true
				}
			}
		}
		sort.Strings(added)
		sort.Strings(removed)
		if len(added) > 0 {
			parts = append(parts, fmt.Sprintf("%s +%s", roleNames[role], strings.Join(added, ",")))
		}
		if len(removed) > 0 {
			parts = append(parts, fmt.Sprintf("%s -%s", roleNames[role], strings.Join(removed, ",")))
		}
	}
	if len(parts) == 0 {
		return "权限矩阵无实际变化", false
	}
	return strings.Join(parts, "；"), hasHighRisk
}

func effectiveFor(roles []domain.AuthzRole, direct map[string][]string) map[string][]string {
	out := map[string][]string{}
	for _, r := range roles {
		out[r.Code] = effectivePermissions(r.Code, roles, direct, map[string]bool{})
	}
	return out
}

func toSet(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, v := range list {
		out[v] = true
	}
	return out
}

// SavePolicy 原子保存完整权限矩阵：校验版本、锁定权限、高风险确认，写入修订与审计后热更新决策器。
func (s *Service) SavePolicy(ctx context.Context, expectedVersion int, input map[string][]string, actorID, actorEmail, reason string, confirm bool) (domain.AuthzMatrix, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return domain.AuthzMatrix{}, apperr.Validation("请填写权限变更原因", map[string]string{"reason": "必填"})
	}
	normalized, err := s.normalizeDirect(input)
	if err != nil {
		return domain.AuthzMatrix{}, err
	}
	s.mu.RLock()
	curRoles := append([]domain.AuthzRole(nil), s.roles...)
	oldDirect := cloneStringMap(s.direct)
	s.mu.RUnlock()
	if err := s.validateLockedOwner(curRoles, normalized); err != nil {
		return domain.AuthzMatrix{}, err
	}
	summary, highRisk := s.diffSummary(oldDirect, normalized)
	if highRisk && !confirm {
		return domain.AuthzMatrix{}, apperr.New(http.StatusUnprocessableEntity, "HIGH_RISK_CHANGE_CONFIRM_REQUIRED", "本次变更涉及高风险权限，需要二次确认后再保存")
	}
	if _, _, err := buildEnforcer(curRoles, normalized, "*"); err != nil {
		return domain.AuthzMatrix{}, apperr.Validation("权限策略无效："+err.Error(), map[string]string{"permissions": "策略校验失败"})
	}
	if _, err := s.repo.SaveAuthzPolicy(ctx, expectedVersion, normalized, actorID, actorEmail, reason, "authz.policy_updated", summary); err != nil {
		return domain.AuthzMatrix{}, err
	}
	if err := s.Reload(ctx); err != nil {
		return domain.AuthzMatrix{}, err
	}
	return s.Matrix(), nil
}

// SaveOrgPolicy 为指定组织保存独立的角色权限矩阵覆写（不影响其他租户），并热更新内存决策器。
func (s *Service) SaveOrgPolicy(ctx context.Context, orgID string, input map[string][]string, actorID, actorEmail, reason string, confirm bool) (domain.AuthzMatrix, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return domain.AuthzMatrix{}, apperr.Validation("请填写权限变更原因", map[string]string{"reason": "必填"})
	}
	normalized, err := s.normalizeDirect(input)
	if err != nil {
		return domain.AuthzMatrix{}, err
	}
	s.mu.RLock()
	curRoles := append([]domain.AuthzRole(nil), s.roles...)
	baseDirect := cloneStringMap(s.direct)
	if existing := s.orgPolicies[strings.TrimSpace(orgID)]; existing != nil {
		baseDirect = cloneStringMap(existing.direct)
	}
	s.mu.RUnlock()
	if err := s.validateLockedOwner(curRoles, normalized); err != nil {
		return domain.AuthzMatrix{}, err
	}
	summary, highRisk := s.diffSummary(baseDirect, normalized)
	if highRisk && !confirm {
		return domain.AuthzMatrix{}, apperr.New(http.StatusUnprocessableEntity, "HIGH_RISK_CHANGE_CONFIRM_REQUIRED", "本次变更涉及高风险权限，需要二次确认后再保存")
	}
	if _, _, err := buildEnforcer(curRoles, normalized, strings.TrimSpace(orgID)); err != nil {
		return domain.AuthzMatrix{}, apperr.Validation("权限策略无效："+err.Error(), map[string]string{"permissions": "策略校验失败"})
	}
	fullSummary := fmt.Sprintf("更新组织 %s 自定义权限矩阵（%s）：%s", orgID, summary, reason)
	if err := s.repo.SaveOrgAuthzPolicy(ctx, strings.TrimSpace(orgID), normalized, actorID, actorEmail, reason, fullSummary); err != nil {
		return domain.AuthzMatrix{}, err
	}
	if err := s.Reload(ctx); err != nil {
		return domain.AuthzMatrix{}, err
	}
	matrix, _ := s.MatrixForOrg(orgID)
	return matrix, nil
}

// DeleteOrgPolicy 移除指定组织的自定义权限覆写，恢复继承平台默认策略。
func (s *Service) DeleteOrgPolicy(ctx context.Context, orgID, actorID, actorEmail, reason string) (domain.AuthzMatrix, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "恢复平台默认权限矩阵"
	}
	if err := s.repo.DeleteOrgAuthzPolicy(ctx, strings.TrimSpace(orgID), actorID, actorEmail, reason); err != nil {
		return domain.AuthzMatrix{}, err
	}
	if err := s.Reload(ctx); err != nil {
		return domain.AuthzMatrix{}, err
	}
	matrix, _ := s.MatrixForOrg(orgID)
	return matrix, nil
}

// Rollback 将权限策略恢复到指定修订版本，生成新的版本并记录审计。
func (s *Service) Rollback(ctx context.Context, revisionID, actorID, actorEmail, reason string) (domain.AuthzMatrix, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return domain.AuthzMatrix{}, apperr.Validation("请填写回滚原因", map[string]string{"reason": "必填"})
	}
	rev, err := s.repo.GetAuthzRevision(ctx, strings.TrimSpace(revisionID))
	if err != nil {
		return domain.AuthzMatrix{}, err
	}
	if rev == nil {
		return domain.AuthzMatrix{}, apperr.NotFound("权限策略修订版本不存在")
	}
	normalized, err := s.normalizeDirect(rev.Snapshot)
	if err != nil {
		return domain.AuthzMatrix{}, apperr.Validation("该历史版本包含已下线的权限点，无法直接恢复", map[string]string{"revision_id": "不兼容"})
	}
	s.mu.RLock()
	curRoles := append([]domain.AuthzRole(nil), s.roles...)
	currentVersion := s.version
	s.mu.RUnlock()
	if err := s.validateLockedOwner(curRoles, normalized); err != nil {
		return domain.AuthzMatrix{}, err
	}
	if _, _, err := buildEnforcer(curRoles, normalized, "*"); err != nil {
		return domain.AuthzMatrix{}, apperr.Validation("历史策略无效："+err.Error(), map[string]string{"revision_id": "策略校验失败"})
	}
	summary := fmt.Sprintf("恢复权限策略到版本 v%d：%s", rev.Version, reason)
	if _, err := s.repo.SaveAuthzPolicy(ctx, currentVersion, normalized, actorID, actorEmail, reason, "authz.policy_rollback", summary); err != nil {
		return domain.AuthzMatrix{}, err
	}
	if err := s.Reload(ctx); err != nil {
		return domain.AuthzMatrix{}, err
	}
	return s.Matrix(), nil
}

// Revisions 返回历史修订列表。
func (s *Service) Revisions(ctx context.Context, limit int) ([]domain.AuthzRevision, error) {
	return s.repo.ListAuthzRevisions(ctx, limit)
}
