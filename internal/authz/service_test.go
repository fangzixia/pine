package authz

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"matrix/internal/apperr"
	"matrix/internal/domain"
)

type fakeRepo struct {
	roles     []domain.AuthzRole
	perms     []domain.AuthzPermission
	direct    map[string][]string
	version   int
	revisions []domain.AuthzRevision
	audits    []domain.PlatformAuditLog
	nextRev   int
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{direct: map[string][]string{}}
}

func (f *fakeRepo) EnsureAuthzCatalog(_ context.Context, roles []domain.AuthzRole, perms []domain.AuthzPermission, defaults map[string][]string) error {
	f.roles = append([]domain.AuthzRole(nil), roles...)
	f.perms = append([]domain.AuthzPermission(nil), perms...)
	if f.version == 0 {
		f.version = 1
		f.direct = map[string][]string{}
		for role, codes := range defaults {
			f.direct[role] = append([]string(nil), codes...)
		}
	}
	return nil
}

func (f *fakeRepo) GetAuthzPolicy(_ context.Context) ([]domain.AuthzRole, []domain.AuthzPermission, map[string][]string, int, error) {
	return append([]domain.AuthzRole(nil), f.roles...), append([]domain.AuthzPermission(nil), f.perms...), cloneStringMap(f.direct), f.version, nil
}

func (f *fakeRepo) SaveAuthzPolicy(_ context.Context, expectedVersion int, direct map[string][]string, actorID, actorEmail, reason, action, summary string) (int, error) {
	if f.version != expectedVersion {
		return 0, apperr.New(http.StatusConflict, "AUTHZ_VERSION_CONFLICT", "权限策略已被其他人修改，请刷新后重试")
	}
	f.direct = cloneStringMap(direct)
	f.version++
	f.nextRev++
	snapshot := cloneStringMap(direct)
	rev := domain.AuthzRevision{
		ID:          fmt.Sprintf("rev-%d", f.nextRev),
		Version:     f.version,
		Snapshot:    snapshot,
		Reason:      reason,
		ActorUserID: actorID,
		ActorEmail:  actorEmail,
	}
	f.revisions = append(f.revisions, rev)
	f.audits = append(f.audits, domain.PlatformAuditLog{
		ActorUserID: actorID, ActorEmail: actorEmail, Action: action, Summary: summary,
		TargetType: "authz_policy", TargetID: fmt.Sprintf("v%d", f.version),
	})
	return f.version, nil
}

func (f *fakeRepo) ListAuthzRevisions(_ context.Context, limit int) ([]domain.AuthzRevision, error) {
	if limit <= 0 || limit > len(f.revisions) {
		limit = len(f.revisions)
	}
	out := make([]domain.AuthzRevision, 0, limit)
	for i := len(f.revisions) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, f.revisions[i])
	}
	return out, nil
}

func (f *fakeRepo) GetAuthzRevision(_ context.Context, revisionID string) (*domain.AuthzRevision, error) {
	for i := range f.revisions {
		if f.revisions[i].ID == revisionID {
			rev := f.revisions[i]
			return &rev, nil
		}
	}
	return nil, apperr.NotFound("权限策略修订版本不存在")
}

func newTestAuthzService(t *testing.T) (*Service, *fakeRepo) {
	t.Helper()
	repo := newFakeRepo()
	svc, err := NewService(context.Background(), repo)
	if err != nil {
		t.Fatalf("NewService() error = %v", err)
	}
	return svc, repo
}

func TestDefaultPermissionMatrix(t *testing.T) {
	svc, _ := newTestAuthzService(t)
	org := "org-1"

	// member：基础协作，无管理/验收通过/密钥/审计/计费权限
	for _, perm := range []Permission{PermMemberRead, PermProjectRead, PermProjectWrite} {
		if !svc.Can("member", org, perm) {
			t.Fatalf("member should have %s", perm)
		}
	}
	for _, perm := range []Permission{PermMemberInvite, PermMemberAccount, PermRequirementAccept, PermProjectDeploy, PermOrgManage, PermSecretManage, PermAuditRead, PermBillingRead, PermBillingManage, PermMemberManage, PermMCPStdio} {
		if svc.Can("member", org, perm) {
			t.Fatalf("member should NOT have %s", perm)
		}
	}

	// admin：继承 member，并拥有日常运营权限；无 owner 核心权限
	for _, perm := range []Permission{PermMemberRead, PermProjectWrite, PermMemberInvite, PermMemberAccount, PermRequirementAccept, PermRequirementReview, PermProjectManage, PermProjectDeploy, PermOrgManage, PermSecretManage, PermAuditRead, PermBillingRead} {
		if !svc.Can("admin", org, perm) {
			t.Fatalf("admin should have %s", perm)
		}
	}
	for _, perm := range []Permission{PermBillingManage, PermMemberManage, PermMCPStdio} {
		if svc.Can("admin", org, perm) {
			t.Fatalf("admin should NOT have %s", perm)
		}
	}

	// owner：继承 admin，并拥有锁定核心权限
	for _, perm := range []Permission{PermProjectWrite, PermRequirementAccept, PermBillingManage, PermMemberManage, PermMCPStdio} {
		if !svc.Can("owner", org, perm) {
			t.Fatalf("owner should have %s", perm)
		}
	}
	// 未知角色一律拒绝
	if svc.Can("guest", org, PermMemberRead) {
		t.Fatal("unknown role should not have any permission")
	}

	// 生效权限包含继承
	ownerPerms := toSet(svc.Permissions("owner"))
	for _, code := range []string{string(PermMemberRead), string(PermBillingManage), string(PermAuditRead), string(PermMCPStdio)} {
		if !ownerPerms[code] {
			t.Fatalf("owner effective permissions missing %s", code)
		}
	}
	if got := len(svc.Permissions("member")); got != 3 {
		t.Fatalf("member effective permission count = %d, want 3", got)
	}
	if svc.Version() != 1 {
		t.Fatalf("initial version = %d, want 1", svc.Version())
	}
}

func TestSavePolicyValidation(t *testing.T) {
	svc, _ := newTestAuthzService(t)
	ctx := context.Background()
	base := cloneStringMap(DefaultDirectPermissions())

	// 原因为空
	if _, err := svc.SavePolicy(ctx, 1, base, "u1", "a@b.c", "  ", false); err == nil {
		t.Fatal("empty reason should be rejected")
	}

	// 未知角色
	badRole := cloneStringMap(base)
	badRole["guest"] = []string{string(PermMemberRead)}
	if _, err := svc.SavePolicy(ctx, 1, badRole, "u1", "a@b.c", "test", false); err == nil {
		t.Fatal("unknown role should be rejected")
	}

	// 未知权限点
	badPerm := cloneStringMap(base)
	badPerm["member"] = append(badPerm["member"], "root:all")
	if _, err := svc.SavePolicy(ctx, 1, badPerm, "u1", "a@b.c", "test", false); err == nil {
		t.Fatal("unknown permission should be rejected")
	}

	// 锁定 owner 核心权限：直接从 owner 移除 billing:manage（admin/member 均无该权限）
	noOwnerBilling := cloneStringMap(base)
	noOwnerBilling["owner"] = []string{string(PermMemberManage), string(PermMCPStdio)}
	if _, err := svc.SavePolicy(ctx, 1, noOwnerBilling, "u1", "a@b.c", "试图取消 owner 计费权限", true); err == nil {
		t.Fatal("removing locked owner permission should be rejected")
	}
	// 通过继承保留在 admin 上也不行：owner 仍生效，但此用例验证的是 owner 直接授权缺失但 admin 拥有时允许。
	viaAdmin := cloneStringMap(base)
	viaAdmin["admin"] = append(viaAdmin["admin"], string(PermBillingManage))
	viaAdmin["owner"] = []string{string(PermMemberManage), string(PermMCPStdio)}
	if _, err := svc.SavePolicy(ctx, 1, viaAdmin, "u1", "a@b.c", "将计费权限下放到管理员", true); err != nil {
		t.Fatalf("owner keeping locked permission via admin inheritance should be allowed, got %v", err)
	}
}

func TestSavePolicyHighRiskConfirmVersionAndReload(t *testing.T) {
	svc, repo := newTestAuthzService(t)
	ctx := context.Background()
	base := cloneStringMap(DefaultDirectPermissions())

	// 给 member 增加高风险权限 requirement:accept，未确认时拒绝
	withHighRisk := cloneStringMap(base)
	withHighRisk["member"] = append(withHighRisk["member"], string(PermRequirementAccept))
	_, err := svc.SavePolicy(ctx, 1, withHighRisk, "admin-1", "admin@acme.dev", "允许成员验收", false)
	if err == nil {
		t.Fatal("high-risk change without confirm should be rejected")
	}
	ae, ok := apperr.AsAppError(err)
	if !ok || ae.Code != "HIGH_RISK_CHANGE_CONFIRM_REQUIRED" {
		t.Fatalf("expected HIGH_RISK_CHANGE_CONFIRM_REQUIRED, got %v", err)
	}
	if svc.Version() != 1 || svc.Can("member", "org-1", PermRequirementAccept) {
		t.Fatal("rejected change must not take effect")
	}

	// 二次确认后保存成功，版本递增并热更新
	matrix, err := svc.SavePolicy(ctx, 1, withHighRisk, "admin-1", "admin@acme.dev", "允许成员验收", true)
	if err != nil {
		t.Fatalf("confirmed save failed: %v", err)
	}
	if matrix.Version != 2 || svc.Version() != 2 {
		t.Fatalf("version after save = %d, want 2", matrix.Version)
	}
	if !svc.Can("member", "org-1", PermRequirementAccept) {
		t.Fatal("new permission should be effective after reload")
	}
	if len(repo.revisions) != 1 || len(repo.audits) != 1 {
		t.Fatalf("expected 1 revision and 1 audit, got %d/%d", len(repo.revisions), len(repo.audits))
	}
	if repo.audits[0].Action != "authz.policy_updated" {
		t.Fatalf("audit action = %q", repo.audits[0].Action)
	}
	if matrix.Effective["member"] == nil || len(matrix.LockedOwner) != 2 {
		t.Fatal("matrix view missing fields")
	}

	// 过期版本保存返回 409
	_, err = svc.SavePolicy(ctx, 1, withHighRisk, "admin-1", "admin@acme.dev", "过期版本", true)
	ae, ok = apperr.AsAppError(err)
	if !ok || ae.Code != "AUTHZ_VERSION_CONFLICT" || ae.HTTPStatus != http.StatusConflict {
		t.Fatalf("expected AUTHZ_VERSION_CONFLICT(409), got %v", err)
	}
}

func TestRollbackRestoresSnapshot(t *testing.T) {
	svc, _ := newTestAuthzService(t)
	ctx := context.Background()
	base := cloneStringMap(DefaultDirectPermissions())

	// v2：从 admin 去掉 audit:read（相对默认是减少，不涉及高风险）
	noAudit := cloneStringMap(base)
	noAudit["admin"] = []string{
		string(PermMemberInvite), string(PermMemberAccount), string(PermRequirementAccept), string(PermRequirementReview),
		string(PermProjectManage), string(PermProjectDeploy), string(PermOrgManage),
		string(PermSecretManage), string(PermBillingRead),
	}
	matrix, err := svc.SavePolicy(ctx, 1, noAudit, "admin-1", "admin@acme.dev", "收紧管理员审计权限", false)
	if err != nil {
		t.Fatalf("save v2 failed: %v", err)
	}
	if matrix.Version != 2 || svc.Can("admin", "org-1", PermAuditRead) {
		t.Fatal("audit:read should be revoked for admin at v2")
	}
	revs, err := svc.Revisions(ctx, 10)
	if err != nil || len(revs) != 1 {
		t.Fatalf("Revisions() = %v, %d, want 1", err, len(revs))
	}
	revID := revs[0].ID

	// v3：恢复默认授权（重新给 admin audit:read）
	if _, err := svc.SavePolicy(ctx, 2, base, "admin-1", "admin@acme.dev", "恢复管理员审计权限", false); err != nil {
		t.Fatalf("save v3 failed: %v", err)
	}
	if !svc.Can("admin", "org-1", PermAuditRead) {
		t.Fatal("audit:read should be back at v3")
	}

	// 回滚原因为空
	if _, err := svc.Rollback(ctx, revID, "admin-1", "admin@acme.dev", ""); err == nil {
		t.Fatal("rollback without reason should be rejected")
	}
	// 不存在的修订版本
	if _, err := svc.Rollback(ctx, "missing", "admin-1", "admin@acme.dev", "恢复"); err == nil {
		t.Fatal("rollback with unknown revision should fail")
	}

	// 回滚到 v2 的快照（移除 admin audit:read），生成 v4 并热更新
	restored, err := svc.Rollback(ctx, revID, "admin-1", "admin@acme.dev", "回滚到收紧后的策略")
	if err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}
	if restored.Version != 4 {
		t.Fatalf("version after rollback = %d, want 4", restored.Version)
	}
	if svc.Can("admin", "org-1", PermAuditRead) {
		t.Fatal("audit:read should be revoked again after rollback to v2 snapshot")
	}
	revs, _ = svc.Revisions(ctx, 10)
	if len(revs) != 3 || revs[0].Reason != "回滚到收紧后的策略" {
		t.Fatalf("rollback should append a new revision, got %+v", revs)
	}
}

func TestNilAndInvalidPermissionSafe(t *testing.T) {
	var svc *Service
	if svc.Can("owner", "org-1", PermMemberRead) {
		t.Fatal("nil service should deny")
	}
	s, _ := newTestAuthzService(t)
	if s.Can("owner", "org-1", Permission("invalid")) {
		t.Fatal("invalid permission code should deny")
	}
	if got := s.Permissions("unknown"); len(got) != 0 {
		t.Fatalf("unknown role permissions = %v, want empty", got)
	}
}
