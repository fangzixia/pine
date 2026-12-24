package server_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"matrix/internal/auth"
	"matrix/internal/mail"
	"matrix/internal/server"
)

type apiEnvelope[T any] struct {
	Data T `json:"data"`
}

type apiErrorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeData[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var env apiEnvelope[T]
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response data failed: %v, body = %s", err, rec.Body.String())
	}
	return env.Data
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var env apiErrorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error body failed: %v, body = %s", err, rec.Body.String())
	}
	return env.Error.Code
}

func expectStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, label string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s status = %d, want %d, body = %s", label, rec.Code, want, rec.Body.String())
	}
}

func sessionCookie(cookies []*http.Cookie) *http.Cookie {
	for _, c := range cookies {
		if c.Name == auth.SessionCookieName {
			return c
		}
	}
	return nil
}

type registeredUser struct {
	cookie *http.Cookie
	userID string
	orgID  string
}

func registerUser(t *testing.T, srv *server.Server, email, name string) registeredUser {
	t.Helper()
	rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":        email,
		"password":     "SecurePass123",
		"display_name": name,
	})
	expectStatus(t, rec, http.StatusCreated, "register "+email)
	data := decodeData[struct {
		UserID         string `json:"user_id"`
		OrganizationID string `json:"organization_id"`
	}](t, rec)
	ck := sessionCookie(rec.Result().Cookies())
	if ck == nil {
		t.Fatalf("register %s: missing session cookie", email)
	}
	return registeredUser{cookie: ck, userID: data.UserID, orgID: data.OrganizationID}
}

// joinOrg 由 owner 发出邀请，受邀用户接受邀请并切换会话到目标组织。
func joinOrg(t *testing.T, srv *server.Server, ownerCookie *http.Cookie, orgID string, u registeredUser, email, role string) {
	t.Helper()
	recInv := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations", map[string]string{
		"email": email,
		"role":  role,
	}, ownerCookie)
	expectStatus(t, recInv, http.StatusCreated, "invite "+email)
	inv := decodeData[struct {
		InviteCode string `json:"invite_code"`
	}](t, recInv)

	recAccept := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations/accept", map[string]string{
		"invite_code": inv.InviteCode,
	}, u.cookie)
	expectStatus(t, recAccept, http.StatusOK, "accept invite "+email)

	recSwitch := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{
		"organization_id": orgID,
	}, u.cookie)
	expectStatus(t, recSwitch, http.StatusOK, "switch org "+email)
}

type meResponse struct {
	UserID       string   `json:"user_id"`
	Email        string   `json:"email"`
	DisplayName  string   `json:"display_name"`
	Role         string   `json:"role"`
	PlatformRole string   `json:"platform_role"`
	OrgStatus    string   `json:"org_status"`
	OrgName      string   `json:"org_name"`
	Permissions  []string `json:"permissions"`
	AuthzVersion int      `json:"authz_version"`
}

func TestRolePermissionEnforcement(t *testing.T) {
	srv := newTestServer(t)
	ownerCookies := loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026")
	ownerCookie := sessionCookie(ownerCookies)

	me := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, ownerCookie))
	if me.Role != "owner" || me.PlatformRole != "system_admin" || me.OrgStatus != "active" {
		t.Fatalf("owner me = %+v", me)
	}
	if me.AuthzVersion != 1 || len(me.Permissions) == 0 {
		t.Fatalf("owner me missing permissions/authz_version: %+v", me)
	}
	acmeOrgID := "01940000-0000-7000-8000-000000000010"

	admin := registerUser(t, srv, "bob-admin@example.com", "Bob Admin")
	joinOrg(t, srv, ownerCookie, acmeOrgID, admin, "bob-admin@example.com", "admin")

	member := registerUser(t, srv, "carol-member@example.com", "Carol Member")
	joinOrg(t, srv, ownerCookie, acmeOrgID, member, "carol-member@example.com", "member")

	// 非成员的普通用户不能切换到 Acme 组织。
	outsider := registerUser(t, srv, "outsider@example.com", "Outsider")
	recSwitch := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{
		"organization_id": acmeOrgID,
	}, outsider.cookie)
	expectStatus(t, recSwitch, http.StatusForbidden, "outsider switch-org")

	// 成员：基础协作可用，管理与高风险接口一律 403。
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, member.cookie), http.StatusOK, "member dashboard")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/roles", nil, member.cookie), http.StatusOK, "member org roles")
	memberMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, member.cookie))
	if memberMe.Role != "member" || len(memberMe.Permissions) != 3 {
		t.Fatalf("member me = %+v", memberMe)
	}
	memberDenied := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/org/audit-logs", nil},
		{http.MethodGet, "/api/v1/org/secrets", nil},
		{http.MethodGet, "/api/v1/org/invitations", nil},
		{http.MethodPost, "/api/v1/org/invitations", map[string]string{"email": "x@example.com", "role": "member"}},
		{http.MethodGet, "/api/v1/billing/plans", nil},
		{http.MethodPatch, "/api/v1/billing/subscription", map[string]any{"plan_code": "team"}},
		{http.MethodPatch, "/api/v1/org/settings", map[string]any{"auto_preview": true}},
		{http.MethodPost, "/api/v1/projects/01940000-0000-7000-8000-000000000101/deployments", map[string]any{}},
		{http.MethodPatch, "/api/v1/org/members/" + admin.userID + "/role", map[string]string{"role": "member"}},
	}
	for _, tc := range memberDenied {
		rec := doJSONRequest(t, srv, tc.method, tc.path, tc.body, member.cookie)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("member %s %s = %d, want 403, body = %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 管理员：日常运营可用，但计费管理与 owner 核心权限越权必须 403。
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/secrets", nil, admin.cookie), http.StatusOK, "admin secrets")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/audit-logs", nil, admin.cookie), http.StatusOK, "admin audit logs")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/billing/plans", nil, admin.cookie), http.StatusOK, "admin billing plans")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/billing/subscription", map[string]any{"auto_overage": false}, admin.cookie), http.StatusForbidden, "admin change subscription")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations", map[string]string{"email": "x@example.com", "role": "admin"}, admin.cookie), http.StatusForbidden, "admin invite admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations", map[string]string{"email": "newbie@example.com", "role": "member"}, admin.cookie), http.StatusCreated, "admin invite member")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+member.userID+"/role", map[string]string{"role": "admin"}, admin.cookie), http.StatusForbidden, "admin grant admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+member.userID+"/role", map[string]string{"role": "member"}, admin.cookie), http.StatusForbidden, "admin adjust member role without member:manage")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/01940000-0000-7000-8000-000000000001/role", map[string]string{"role": "member"}, admin.cookie), http.StatusForbidden, "admin demote owner")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+member.userID, nil, admin.cookie), http.StatusForbidden, "admin remove member without member:manage")

	// 所有者：可变更套餐、可任免成员，但最后一名所有者不可降级或自我移除。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/billing/subscription", map[string]any{"plan_code": "team"}, ownerCookie), http.StatusOK, "owner change subscription")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+member.userID+"/role", map[string]string{"role": "admin"}, ownerCookie), http.StatusOK, "owner promote member")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+member.userID+"/role", map[string]string{"role": "member"}, ownerCookie), http.StatusOK, "owner demote member")
	recLastOwner := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/01940000-0000-7000-8000-000000000001/role", map[string]string{"role": "member"}, ownerCookie)
	expectStatus(t, recLastOwner, http.StatusUnprocessableEntity, "owner demote last owner")
	recSelfRemove := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/01940000-0000-7000-8000-000000000001", nil, ownerCookie)
	expectStatus(t, recSelfRemove, http.StatusUnprocessableEntity, "owner remove self")
}

func TestPlatformAdminAndOrgSuspension(t *testing.T) {
	srv := newTestServer(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))
	acmeOrgID := "01940000-0000-7000-8000-000000000010"

	// dave 作为组织管理员（admin）加入 Acme：属于系统管理员可管理的“管理员账号”。
	user := registerUser(t, srv, "dave@example.com", "Dave")
	joinOrg(t, srv, ownerCookie, acmeOrgID, user, "dave@example.com", "admin")

	// 非系统管理员无法访问平台管理接口。
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, user.cookie), http.StatusForbidden, "member admin overview")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/users", nil, user.cookie), http.StatusForbidden, "member admin users")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/authz", nil, user.cookie), http.StatusForbidden, "member admin authz")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": map[string][]string{}, "reason": "x",
	}, user.cookie), http.StatusForbidden, "member save authz")

	// 系统管理员概览、组织、用户、审计接口。
	overviewRec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, ownerCookie)
	expectStatus(t, overviewRec, http.StatusOK, "admin overview")
	overview := decodeData[struct {
		OrganizationCount int `json:"organization_count"`
		ActiveOrgs        int `json:"active_orgs"`
		SystemAdminCount  int `json:"system_admin_count"`
	}](t, overviewRec)
	if overview.OrganizationCount < 1 || overview.ActiveOrgs < 1 || overview.SystemAdminCount < 1 {
		t.Fatalf("unexpected overview: %+v", overview)
	}

	orgsRec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/orgs?q=acme", nil, ownerCookie)
	expectStatus(t, orgsRec, http.StatusOK, "admin list orgs")
	orgs := decodeData[[]struct {
		ID          string `json:"id"`
		Slug        string `json:"slug"`
		Status      string `json:"status"`
		MemberCount int    `json:"member_count"`
		PlanCode    string `json:"plan_code"`
	}](t, orgsRec)
	if len(orgs) == 0 || orgs[0].ID != acmeOrgID || orgs[0].Status != "active" || orgs[0].MemberCount != 3 {
		t.Fatalf("unexpected orgs: %+v", orgs)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/orgs/"+acmeOrgID, nil, ownerCookie), http.StatusOK, "admin get org")

	// 停用组织必须带原因；停用后租户接口 403 ORG_SUSPENDED，但 /auth/me 与平台管理接口仍可用。
	recNoReason := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+acmeOrgID, map[string]any{"status": "suspended"}, ownerCookie)
	expectStatus(t, recNoReason, http.StatusUnprocessableEntity, "suspend without reason")
	recSuspend := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+acmeOrgID, map[string]any{
		"status": "suspended", "reason": "欠费核查",
	}, ownerCookie)
	expectStatus(t, recSuspend, http.StatusOK, "suspend org")
	suspended := decodeData[struct {
		Status          string `json:"status"`
		SuspendedReason string `json:"suspended_reason"`
	}](t, recSuspend)
	if suspended.Status != "suspended" || suspended.SuspendedReason != "欠费核查" {
		t.Fatalf("suspended org = %+v", suspended)
	}

	recSuspendedDash := doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, user.cookie)
	expectStatus(t, recSuspendedDash, http.StatusForbidden, "suspended org dashboard")
	if code := errorCode(t, recSuspendedDash); code != "ORG_SUSPENDED" {
		t.Fatalf("suspended org dashboard code = %q, want ORG_SUSPENDED", code)
	}
	recSuspendedMe := doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, user.cookie)
	expectStatus(t, recSuspendedMe, http.StatusOK, "suspended org me")
	if me := decodeData[meResponse](t, recSuspendedMe); me.OrgStatus != "suspended" {
		t.Fatalf("suspended org me = %+v", me)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, ownerCookie), http.StatusOK, "admin overview while org suspended")

	// 恢复组织后租户接口恢复。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+acmeOrgID, map[string]any{"status": "active"}, ownerCookie), http.StatusOK, "activate org")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, user.cookie), http.StatusOK, "active org dashboard")

	// 平台管理员可调整组织套餐与预算，并写入审计。
	recPlan := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+acmeOrgID, map[string]any{
		"plan_code": "team", "reason": "客户升级",
	}, ownerCookie)
	expectStatus(t, recPlan, http.StatusOK, "admin change org plan")
	if updated := decodeData[struct {
		PlanCode   string `json:"plan_code"`
		PlanStatus string `json:"subscription_status"`
	}](t, recPlan); updated.PlanCode != "team" {
		t.Fatalf("org plan = %+v, want team", updated)
	}

	// 平台管理员任免；最后一名系统管理员不可被回收。
	recGrant := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+user.userID, map[string]any{
		"platform_role": "system_admin", "reason": "值班管理员",
	}, ownerCookie)
	expectStatus(t, recGrant, http.StatusOK, "grant system admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, user.cookie), http.StatusOK, "new system admin overview")

	recRevoke := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+user.userID, map[string]any{
		"platform_role": "", "reason": "撤销值班",
	}, ownerCookie)
	expectStatus(t, recRevoke, http.StatusOK, "revoke system admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, user.cookie), http.StatusForbidden, "revoked system admin overview")

	recLastAdmin := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/01940000-0000-7000-8000-000000000001", map[string]any{
		"platform_role": "", "reason": "尝试回收自己",
	}, ownerCookie)
	expectStatus(t, recLastAdmin, http.StatusUnprocessableEntity, "revoke last system admin")
	if code := errorCode(t, recLastAdmin); code != "LAST_SYSTEM_ADMIN" {
		t.Fatalf("revoke last admin code = %q, want LAST_SYSTEM_ADMIN", code)
	}

	// 非法平台角色与非法组织状态被拒绝。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+user.userID, map[string]any{
		"platform_role": "super_admin",
	}, ownerCookie), http.StatusUnprocessableEntity, "invalid platform role")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+acmeOrgID, map[string]any{
		"status": "deleted",
	}, ownerCookie), http.StatusUnprocessableEntity, "invalid org status")

	// 平台审计包含组织与用户变更记录。
	auditRec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/audit?limit=50", nil, ownerCookie)
	expectStatus(t, auditRec, http.StatusOK, "admin audit list")
	audits := decodeData[[]struct {
		Action string `json:"action"`
	}](t, auditRec)
	seen := map[string]bool{}
	for _, a := range audits {
		seen[a.Action] = true
	}
	for _, want := range []string{"org.update", "user.platform_admin_grant", "user.platform_admin_revoke"} {
		if !seen[want] {
			t.Fatalf("platform audit missing action %q, got %+v", want, audits)
		}
	}
}

func TestAuthzMatrixPolicyAndRollback(t *testing.T) {
	srv := newTestServer(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))
	acmeOrgID := "01940000-0000-7000-8000-000000000010"

	member := registerUser(t, srv, "erin@example.com", "Erin")
	joinOrg(t, srv, ownerCookie, acmeOrgID, member, "erin@example.com", "member")

	type matrixResponse struct {
		Version     int                 `json:"version"`
		Direct      map[string][]string `json:"direct"`
		Effective   map[string][]string `json:"effective"`
		LockedOwner []string            `json:"locked_owner"`
		Roles       []struct {
			Code string `json:"code"`
		} `json:"roles"`
		Permissions []struct {
			Code string `json:"code"`
		} `json:"permissions"`
	}

	// 读取初始矩阵：默认版本 1，3 个角色，16 个权限点，2 个锁定 owner 权限。
	recGet := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/authz", nil, ownerCookie)
	expectStatus(t, recGet, http.StatusOK, "get authz matrix")
	matrix := decodeData[matrixResponse](t, recGet)
	if matrix.Version != 1 || len(matrix.Roles) != 3 || len(matrix.Permissions) != 16 || len(matrix.LockedOwner) != 2 {
		t.Fatalf("initial matrix = version %d roles %d perms %d locked %d", matrix.Version, len(matrix.Roles), len(matrix.Permissions), len(matrix.LockedOwner))
	}
	if len(matrix.Effective["owner"]) <= len(matrix.Direct["owner"]) {
		t.Fatalf("owner effective permissions should include inherited ones: direct=%v effective=%v", matrix.Direct["owner"], matrix.Effective["owner"])
	}

	// 缺少原因。
	recNoReason := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": matrix.Direct,
	}, ownerCookie)
	expectStatus(t, recNoReason, http.StatusUnprocessableEntity, "save authz without reason")

	// 取消 owner 锁定权限（member:manage）。
	withoutLocked := map[string][]string{}
	for k, v := range matrix.Direct {
		withoutLocked[k] = append([]string(nil), v...)
	}
	var filtered []string
	for _, code := range withoutLocked["owner"] {
		if code != "member:manage" {
			filtered = append(filtered, code)
		}
	}
	withoutLocked["owner"] = filtered
	recLocked := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": withoutLocked, "reason": "取消 owner 成员管理", "confirm": true,
	}, ownerCookie)
	expectStatus(t, recLocked, http.StatusUnprocessableEntity, "remove locked owner permission")

	// 给 member 增加高风险权限 requirement:accept：未二次确认拒绝。
	withHighRisk := map[string][]string{}
	for k, v := range matrix.Direct {
		withHighRisk[k] = append([]string(nil), v...)
	}
	withHighRisk["member"] = append(withHighRisk["member"], "requirement:accept")
	recHighRisk := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": withHighRisk, "reason": "允许成员验收",
	}, ownerCookie)
	expectStatus(t, recHighRisk, http.StatusUnprocessableEntity, "high risk without confirm")
	if code := errorCode(t, recHighRisk); code != "HIGH_RISK_CHANGE_CONFIRM_REQUIRED" {
		t.Fatalf("high risk code = %q", code)
	}

	// 二次确认后保存成功，版本递增且成员立即获得新权限。
	recSave := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": withHighRisk, "reason": "允许成员验收", "confirm": true,
	}, ownerCookie)
	expectStatus(t, recSave, http.StatusOK, "save authz confirmed")
	saved := decodeData[matrixResponse](t, recSave)
	if saved.Version != 2 {
		t.Fatalf("saved version = %d, want 2", saved.Version)
	}
	memberMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, member.cookie))
	found := false
	for _, p := range memberMe.Permissions {
		if p == "requirement:accept" {
			found = true
		}
	}
	if !found || memberMe.AuthzVersion != 2 {
		t.Fatalf("member permissions after policy change = %+v", memberMe)
	}
	// 获得验收权限不等于获得成员管理权限。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/01940000-0000-7000-8000-000000000001/role", map[string]string{"role": "member"}, member.cookie), http.StatusForbidden, "member still cannot manage members")

	// 旧版本保存冲突 409。
	recConflict := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": 1, "direct": withHighRisk, "reason": "过期版本", "confirm": true,
	}, ownerCookie)
	expectStatus(t, recConflict, http.StatusConflict, "stale authz version")
	if code := errorCode(t, recConflict); code != "AUTHZ_VERSION_CONFLICT" {
		t.Fatalf("conflict code = %q", code)
	}

	// 修订记录与回滚：回滚到 v2 快照会生成 v3，并把版本恢复到保存时的策略。
	recRevs := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/authz/revisions", nil, ownerCookie)
	expectStatus(t, recRevs, http.StatusOK, "list authz revisions")
	revs := decodeData[[]struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
		Reason  string `json:"reason"`
	}](t, recRevs)
	if len(revs) != 1 || revs[0].Version != 2 {
		t.Fatalf("revisions = %+v", revs)
	}
	recRollbackNoReason := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/authz/revisions/"+revs[0].ID+"/rollback", map[string]any{}, ownerCookie)
	expectStatus(t, recRollbackNoReason, http.StatusUnprocessableEntity, "rollback without reason")
	recRollback := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/authz/revisions/"+revs[0].ID+"/rollback", map[string]any{
		"reason": "回滚验证",
	}, ownerCookie)
	expectStatus(t, recRollback, http.StatusOK, "rollback authz")
	rolled := decodeData[matrixResponse](t, recRollback)
	if rolled.Version != 3 {
		t.Fatalf("rollback version = %d, want 3", rolled.Version)
	}
	recRevs2 := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/authz/revisions", nil, ownerCookie)
	revs2 := decodeData[[]struct {
		Version int    `json:"version"`
		Reason  string `json:"reason"`
	}](t, recRevs2)
	if len(revs2) != 2 || revs2[0].Version != 3 || revs2[0].Reason != "回滚验证" {
		t.Fatalf("revisions after rollback = %+v", revs2)
	}

	// 组织端只读角色矩阵：成员可查看，返回生效权限。
	recRoles := doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/roles", nil, member.cookie)
	expectStatus(t, recRoles, http.StatusOK, "org roles read-only")
	roles := decodeData[struct {
		Version   int                 `json:"version"`
		Effective map[string][]string `json:"effective"`
	}](t, recRoles)
	if roles.Version != 3 || len(roles.Effective["member"]) == 0 {
		t.Fatalf("org roles = %+v", roles)
	}
}

// TestAdminWithMemberManageInvariant 验证权限矩阵把 member:manage 授予管理员后，
// 处理器仍遵守领域不变量：管理员只能管理/授予 member，不能动 admin 与 owner。
func TestAdminWithMemberManageInvariant(t *testing.T) {
	srv := newTestServer(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))
	acmeOrgID := "01940000-0000-7000-8000-000000000010"
	const ownerID = "01940000-0000-7000-8000-000000000001"

	admin := registerUser(t, srv, "frank-admin@example.com", "Frank Admin")
	joinOrg(t, srv, ownerCookie, acmeOrgID, admin, "frank-admin@example.com", "admin")
	carol := registerUser(t, srv, "carol2@example.com", "Carol Two")
	joinOrg(t, srv, ownerCookie, acmeOrgID, carol, "carol2@example.com", "member")
	dan := registerUser(t, srv, "dan@example.com", "Dan")
	joinOrg(t, srv, ownerCookie, acmeOrgID, dan, "dan@example.com", "admin")

	recGet := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/authz", nil, ownerCookie)
	expectStatus(t, recGet, http.StatusOK, "get matrix")
	matrix := decodeData[struct {
		Version int                 `json:"version"`
		Direct  map[string][]string `json:"direct"`
	}](t, recGet)
	direct := map[string][]string{}
	for k, v := range matrix.Direct {
		direct[k] = append([]string(nil), v...)
	}
	direct["admin"] = append(direct["admin"], "member:manage")
	recSave := doJSONRequest(t, srv, http.MethodPut, "/api/v1/admin/authz", map[string]any{
		"version": matrix.Version, "direct": direct, "reason": "允许管理员管理普通成员", "confirm": true,
	}, ownerCookie)
	expectStatus(t, recSave, http.StatusOK, "grant admin member:manage")

	// 管理员可把普通成员保持为 member、提升为 member（幂等），并可移除普通成员。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+carol.userID+"/role", map[string]string{"role": "member"}, admin.cookie), http.StatusOK, "admin keep member")
	// 不能授予 admin/owner，也不能调整 admin/owner。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+carol.userID+"/role", map[string]string{"role": "admin"}, admin.cookie), http.StatusForbidden, "admin grant admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+carol.userID+"/role", map[string]string{"role": "owner"}, admin.cookie), http.StatusForbidden, "admin grant owner")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+dan.userID+"/role", map[string]string{"role": "member"}, admin.cookie), http.StatusForbidden, "admin demote peer admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+ownerID+"/role", map[string]string{"role": "member"}, admin.cookie), http.StatusForbidden, "admin demote owner")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+ownerID, nil, admin.cookie), http.StatusForbidden, "admin remove owner")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+dan.userID, nil, admin.cookie), http.StatusForbidden, "admin remove peer admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+carol.userID, nil, admin.cookie), http.StatusNoContent, "admin remove member")

	// 所有者仍可任免 admin/owner。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+dan.userID+"/role", map[string]string{"role": "owner"}, ownerCookie), http.StatusOK, "owner promote to owner")
	// 此时存在两名 owner，原所有者可降级自己。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+ownerID+"/role", map[string]string{"role": "admin"}, ownerCookie), http.StatusOK, "owner demote self with another owner")
}

// TestAdminOrgCRUD 验证平台管理端组织的增删改：创建（校验/唯一 slug/绑定所有者/初始套餐）、
// 编辑（名称/slug/状态/冲突检测）、删除（原因必填/防自锁/软删除后不可查/slug 可复用）与审计记录。
func TestAdminOrgCRUD(t *testing.T) {
	srv, mailer := newTestServerWithMail(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))

	// 普通组织用户不是系统管理员，不能访问组织管理写接口。
	member := registerUser(t, srv, "org-owner-candidate@example.com", "Owner Candidate")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "越权组织", "slug": "forbidden-org",
	}, member.cookie), http.StatusForbidden, "non-admin create org")

	// 参数校验：空名称、非法 slug、非法所有者邮箱、重复 slug。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "", "slug": "valid-slug",
	}, ownerCookie), http.StatusUnprocessableEntity, "create org empty name")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "非法标识", "slug": "bad slug!",
	}, ownerCookie), http.StatusUnprocessableEntity, "create org bad slug")
	recBadOwner := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "非法所有者", "slug": "bad-owner-email", "owner_email": "not-an-email",
	}, ownerCookie)
	expectStatus(t, recBadOwner, http.StatusUnprocessableEntity, "create org invalid owner email")
	recDupSlug := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "重复标识组织", "slug": "acme-cloud",
	}, ownerCookie)
	expectStatus(t, recDupSlug, http.StatusConflict, "create org duplicate slug")
	if code := errorCode(t, recDupSlug); code != "ORG_SLUG_EXISTS" {
		t.Fatalf("duplicate slug code = %q, want ORG_SLUG_EXISTS", code)
	}

	type orgView struct {
		ID                     string `json:"id"`
		Name                   string `json:"name"`
		Slug                   string `json:"slug"`
		Status                 string `json:"status"`
		PlanCode               string `json:"plan_code"`
		MemberCount            int    `json:"member_count"`
		OwnerPendingActivation bool   `json:"owner_pending_activation"`
	}

	// 创建：指定已注册用户为所有者、初始套餐 team。
	recCreate := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "星海科技", "slug": "xinghai-tech", "owner_email": "org-owner-candidate@example.com",
		"plan_code": "team", "reason": "签约客户开通",
	}, ownerCookie)
	expectStatus(t, recCreate, http.StatusCreated, "create org")
	created := decodeData[orgView](t, recCreate)
	if created.Name != "星海科技" || created.Slug != "xinghai-tech" || created.Status != "active" ||
		created.PlanCode != "team" || created.MemberCount != 1 {
		t.Fatalf("created org = %+v", created)
	}

	// 被指定的所有者可以切换到新组织并拥有 owner 角色与完整权限。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{
		"organization_id": created.ID,
	}, member.cookie), http.StatusOK, "owner switch to created org")
	recMe := doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, member.cookie)
	expectStatus(t, recMe, http.StatusOK, "owner me in created org")
	if me := decodeData[meResponse](t, recMe); me.Role != "owner" || me.OrgName != "星海科技" {
		t.Fatalf("owner me in created org = %+v", me)
	}

	// 所有者为未注册邮箱：不再报错，自动创建待激活账号（不设密码）并发送激活邮件。
	pendingEmail := "pending.owner@example.com"
	recPending := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "待激活所有者组织", "slug": "pending-owner-org", "owner_email": pendingEmail, "reason": "签约客户开通",
	}, ownerCookie)
	expectStatus(t, recPending, http.StatusCreated, "create org with unregistered owner")
	pendingOrg := decodeData[orgView](t, recPending)
	if !pendingOrg.OwnerPendingActivation || pendingOrg.MemberCount != 1 || pendingOrg.PlanCode != "trial" {
		t.Fatalf("pending owner org = %+v", pendingOrg)
	}
	// 待激活的所有者账号属于管理员账号范围，出现在平台管理员账号列表中且标记 pending_activation。
	recAdminUsers := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/users?limit=200", nil, ownerCookie)
	expectStatus(t, recAdminUsers, http.StatusOK, "list admin users for pending owner")
	adminUsers := decodeData[[]struct {
		Email             string `json:"email"`
		AdminAccount      bool   `json:"admin_account"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recAdminUsers)
	foundPending := false
	for _, u := range adminUsers {
		if u.Email == pendingEmail {
			foundPending = true
			if !u.AdminAccount || !u.PendingActivation {
				t.Fatalf("pending owner admin user = %+v", u)
			}
		}
	}
	if !foundPending {
		t.Fatalf("pending owner %s missing from admin users list", pendingEmail)
	}
	// 激活前无法登录；通过激活邮件设置密码后可登录并成为该组织所有者。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": pendingEmail, "password": "OwnerPass123",
	}), http.StatusUnauthorized, "pending owner login before activation")
	activateWithToken(t, srv, pendingEmail, resetTokenFromMail(t, mailer, pendingEmail), "OwnerPass123")
	pendingCookie := loginWithOrg(t, srv, pendingEmail, "OwnerPass123", "")
	mePending := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, pendingCookie))
	if mePending.Role != "owner" || mePending.OrgName != "待激活所有者组织" {
		t.Fatalf("pending owner me = %+v", mePending)
	}

	// 不指定所有者与套餐：创建空组织，默认 trial 套餐。
	recEmpty := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "空组织", "slug": "empty-org",
	}, ownerCookie)
	expectStatus(t, recEmpty, http.StatusCreated, "create org without owner")
	emptyOrg := decodeData[orgView](t, recEmpty)
	if emptyOrg.PlanCode != "trial" || emptyOrg.MemberCount != 0 {
		t.Fatalf("empty org = %+v", emptyOrg)
	}

	// 编辑：修改名称与 slug。
	recRename := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+created.ID, map[string]any{
		"name": "星海科技集团", "slug": "xinghai-group", "reason": "客户更名",
	}, ownerCookie)
	expectStatus(t, recRename, http.StatusOK, "rename org")
	renamed := decodeData[orgView](t, recRename)
	if renamed.Name != "星海科技集团" || renamed.Slug != "xinghai-group" || renamed.ID != created.ID {
		t.Fatalf("renamed org = %+v", renamed)
	}
	// slug 冲突与非法 slug。
	recConflict := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+created.ID, map[string]any{
		"slug": "empty-org", "reason": "占用已有标识",
	}, ownerCookie)
	expectStatus(t, recConflict, http.StatusConflict, "rename org duplicate slug")
	if code := errorCode(t, recConflict); code != "ORG_SLUG_EXISTS" {
		t.Fatalf("rename duplicate slug code = %q, want ORG_SLUG_EXISTS", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+created.ID, map[string]any{
		"slug": "a", "reason": "非法标识",
	}, ownerCookie), http.StatusUnprocessableEntity, "rename org invalid slug")
	// 停用/恢复仍可用。
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+created.ID, map[string]any{
		"status": "suspended", "reason": "违规内容核查",
	}, ownerCookie), http.StatusOK, "suspend renamed org")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/orgs/"+created.ID, map[string]any{
		"status": "active", "reason": "核查通过恢复",
	}, ownerCookie), http.StatusOK, "activate renamed org")

	// 删除：缺少原因、删除当前登录会话所在组织均被拒绝。
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/orgs/"+emptyOrg.ID, nil, ownerCookie),
		http.StatusUnprocessableEntity, "delete org without reason")
	recSelf := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/orgs/01940000-0000-7000-8000-000000000010?reason=尝试删除自己的组织", nil, ownerCookie)
	expectStatus(t, recSelf, http.StatusUnprocessableEntity, "delete active session org")
	if code := errorCode(t, recSelf); code != "CANNOT_DELETE_ACTIVE_ORG" {
		t.Fatalf("delete active org code = %q, want CANNOT_DELETE_ACTIVE_ORG", code)
	}

	// 删除空组织成功，随后查询 404 且从列表隐藏，slug 可复用。
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/orgs/"+emptyOrg.ID+"?reason=测试数据清理", nil, ownerCookie),
		http.StatusNoContent, "delete empty org")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/orgs/"+emptyOrg.ID, nil, ownerCookie),
		http.StatusNotFound, "get deleted org")
	recList := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/orgs?q=empty-org", nil, ownerCookie)
	expectStatus(t, recList, http.StatusOK, "list orgs after delete")
	if list := decodeData[[]orgView](t, recList); len(list) != 0 {
		t.Fatalf("deleted org still listed: %+v", list)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "空组织重建", "slug": "empty-org",
	}, ownerCookie), http.StatusCreated, "reuse deleted org slug")

	// 列表与审计：改名后的组织可见，平台审计包含 create / update / delete。
	recListRenamed := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/orgs?q=xinghai", nil, ownerCookie)
	expectStatus(t, recListRenamed, http.StatusOK, "list renamed org")
	if list := decodeData[[]orgView](t, recListRenamed); len(list) != 1 || list[0].Name != "星海科技集团" || list[0].Slug != "xinghai-group" {
		t.Fatalf("renamed org list = %+v", list)
	}
	recAudit := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/audit?limit=50", nil, ownerCookie)
	expectStatus(t, recAudit, http.StatusOK, "audit after org crud")
	audits := decodeData[[]struct {
		Action   string `json:"action"`
		TargetID string `json:"target_id"`
	}](t, recAudit)
	seen := map[string]bool{}
	for _, a := range audits {
		seen[a.Action] = true
	}
	for _, want := range []string{"org.create", "org.update", "org.delete"} {
		if !seen[want] {
			t.Fatalf("platform audit missing action %q, got %+v", want, audits)
		}
	}
}

type platformUserView struct {
	ID                string `json:"id"`
	Email             string `json:"email"`
	OrgCount          int    `json:"org_count"`
	AdminOrgCount     int    `json:"admin_org_count"`
	AdminAccount      bool   `json:"admin_account"`
	PendingActivation bool   `json:"pending_activation"`
}

// findPlatformUser 在平台账号列表中按邮箱精确查找账号（列表同时包含管理员账号与无组织账号）。
func findPlatformUser(t *testing.T, srv *server.Server, cookie *http.Cookie, email string) (platformUserView, bool) {
	t.Helper()
	rec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/users?limit=200&q="+url.QueryEscape(email), nil, cookie)
	expectStatus(t, rec, http.StatusOK, "list platform users")
	for _, u := range decodeData[[]platformUserView](t, rec) {
		if u.Email == email {
			return u, true
		}
	}
	return platformUserView{}, false
}

// TestPlatformOrglessAccounts 验证平台系统管理员可查看并删除“无组织账号”，而仍属于组织的普通成员账号保持不可见、不可删：
// 1) 创建组织时为未注册所有者自动创建的待激活账号，在组织被删除后成为无组织账号；
// 2) 组织开户的成员被移除出最后一个组织后成为无组织账号；
// 无组织账号在平台列表可见（admin_account=false、org_count=0），仅支持删除，调整平台角色与发送重置邮件仍返回 403 NOT_ADMIN_ACCOUNT。
func TestPlatformOrglessAccounts(t *testing.T) {
	srv, mailer := newTestServerWithMail(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))

	// 1. 未注册所有者：创建组织时自动生成待激活账号；删除组织后成为无组织账号。
	ghostEmail := "ghost.owner@example.com"
	recOrg := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "临时组织", "slug": "ghost-org", "owner_email": ghostEmail,
	}, ownerCookie)
	expectStatus(t, recOrg, http.StatusCreated, "create org for unregistered owner")
	ghostOrgID := decodeData[struct {
		ID string `json:"id"`
	}](t, recOrg).ID
	ghost, ok := findPlatformUser(t, srv, ownerCookie, ghostEmail)
	if !ok || !ghost.AdminAccount || !ghost.PendingActivation || ghost.OrgCount != 1 || ghost.AdminOrgCount != 1 {
		t.Fatalf("pending owner before org delete = %+v (found=%v)", ghost, ok)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/orgs/"+ghostOrgID+"?reason="+url.QueryEscape("清理测试组织"), nil, ownerCookie),
		http.StatusNoContent, "delete ghost org")

	// 删除组织后账号不属于任何组织：平台列表仍可见，但不再是管理员账号。
	ghost, ok = findPlatformUser(t, srv, ownerCookie, ghostEmail)
	if !ok || ghost.AdminAccount || ghost.OrgCount != 0 || ghost.AdminOrgCount != 0 || !ghost.PendingActivation {
		t.Fatalf("orgless ghost after org delete = %+v (found=%v)", ghost, ok)
	}
	// 无组织账号仅可删除：调整平台角色、发送重置密码邮件仍被拒绝。
	recPatch := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+ghost.ID, map[string]any{
		"platform_role": "system_admin", "reason": "尝试调整无组织账号",
	}, ownerCookie)
	expectStatus(t, recPatch, http.StatusForbidden, "patch orgless account")
	if code := errorCode(t, recPatch); code != "NOT_ADMIN_ACCOUNT" {
		t.Fatalf("patch orgless code = %q, want NOT_ADMIN_ACCOUNT", code)
	}
	recReset := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users/"+ghost.ID+"/password-reset", map[string]any{
		"reason": "尝试重置无组织账号",
	}, ownerCookie)
	expectStatus(t, recReset, http.StatusForbidden, "reset orgless account")
	if code := errorCode(t, recReset); code != "NOT_ADMIN_ACCOUNT" {
		t.Fatalf("reset orgless code = %q, want NOT_ADMIN_ACCOUNT", code)
	}
	// 删除必须填写原因；删除后从列表隐藏且无法登录。
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+ghost.ID, nil, ownerCookie),
		http.StatusUnprocessableEntity, "delete orgless account without reason")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+ghost.ID+"?reason="+url.QueryEscape("清理无组织账号"), nil, ownerCookie),
		http.StatusNoContent, "delete orgless ghost account")
	if _, ok := findPlatformUser(t, srv, ownerCookie, ghostEmail); ok {
		t.Fatalf("deleted orgless ghost account still listed")
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": ghostEmail, "password": "Whatever123",
	}), http.StatusUnauthorized, "login deleted orgless account")

	// 2. 组织开户成员被移除出最后一个组织后成为无组织账号，可由平台删除。
	recTeam := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "测试团队组织", "slug": "team-org", "owner_email": "yaoji@acme.dev",
	}, ownerCookie)
	expectStatus(t, recTeam, http.StatusCreated, "create team org owned by yaoji")
	teamOrgID := decodeData[struct {
		ID string `json:"id"`
	}](t, recTeam).ID
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{
		"organization_id": teamOrgID,
	}, ownerCookie), http.StatusOK, "switch yaoji to team org")

	removedEmail := "removed.member@example.com"
	removedID := onboardOrgMember(t, srv, ownerCookie, removedEmail, "Removed Member")
	activateWithToken(t, srv, removedEmail, resetTokenFromMail(t, mailer, removedEmail), "MemberPass123")

	// 仍属于组织的普通成员账号：平台列表不可见，平台删除返回 403 NOT_ADMIN_ACCOUNT。
	if _, ok := findPlatformUser(t, srv, ownerCookie, removedEmail); ok {
		t.Fatalf("ordinary member with org should be hidden from platform list")
	}
	recMemberDel := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+removedID+"?reason="+url.QueryEscape("越权删除"), nil, ownerCookie)
	expectStatus(t, recMemberDel, http.StatusForbidden, "delete member with org")
	if code := errorCode(t, recMemberDel); code != "NOT_ADMIN_ACCOUNT" {
		t.Fatalf("delete member with org code = %q, want NOT_ADMIN_ACCOUNT", code)
	}

	// 所有者移除成员后，成员不属于任何组织：列表可见、admin_account=false、org_count=0。
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+removedID, nil, ownerCookie),
		http.StatusNoContent, "owner remove member")
	removed, ok := findPlatformUser(t, srv, ownerCookie, removedEmail)
	if !ok || removed.AdminAccount || removed.OrgCount != 0 || removed.PendingActivation {
		t.Fatalf("orgless member after removal = %+v (found=%v)", removed, ok)
	}
	// 账号本身未被删除：仍可用原密码登录，但因不属于任何组织返回 403。
	recLogin := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": removedEmail, "password": "MemberPass123",
	})
	expectStatus(t, recLogin, http.StatusForbidden, "removed member login without org")

	// 平台删除无组织账号成功，随后列表隐藏、登录失效。
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+removedID+"?reason="+url.QueryEscape("清理无组织账号"), nil, ownerCookie),
		http.StatusNoContent, "delete orgless removed member")
	if _, ok := findPlatformUser(t, srv, ownerCookie, removedEmail); ok {
		t.Fatalf("deleted orgless member still listed")
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": removedEmail, "password": "MemberPass123",
	}), http.StatusUnauthorized, "login deleted orgless member")

	// 平台审计记录无组织账号删除（orgless=true）。
	recAudit := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/audit?limit=100", nil, ownerCookie)
	expectStatus(t, recAudit, http.StatusOK, "platform audit after orgless deletes")
	audits := decodeData[[]struct {
		Action   string         `json:"action"`
		TargetID string         `json:"target_id"`
		Summary  string         `json:"summary"`
		Metadata map[string]any `json:"metadata"`
	}](t, recAudit)
	foundOrglessAudit := false
	for _, a := range audits {
		if a.Action == "user.delete" && a.TargetID == ghost.ID {
			if orgl, _ := a.Metadata["orgless"].(bool); orgl && strings.Contains(a.Summary, "无组织账号") {
				foundOrglessAudit = true
			}
		}
	}
	if !foundOrglessAudit {
		t.Fatalf("platform audit missing orgless user.delete for %s: %+v", ghost.ID, audits)
	}
}

// resetTokenFromMail 从捕获的发往指定邮箱的最近一封邮件正文中提取 /reset-password?token= 令牌。
func resetTokenFromMail(t *testing.T, mailer *mail.CaptureSender, to string) string {
	t.Helper()
	msg, ok := mailer.LastTo(to)
	if !ok {
		t.Fatalf("no mail captured for %s", to)
	}
	const marker = "/reset-password?token="
	i := strings.Index(msg.Text, marker)
	if i < 0 {
		t.Fatalf("mail to %s missing reset link: %s", to, msg.Text)
	}
	rest := msg.Text[i+len(marker):]
	if end := strings.IndexAny(rest, " \r\n\t"); end >= 0 {
		rest = rest[:end]
	}
	tok, err := url.QueryUnescape(rest)
	if err != nil || tok == "" {
		t.Fatalf("bad token in mail to %s: %q", to, rest)
	}
	return tok
}

// loginWithOrg 登录并返回会话 Cookie；orgID 为空时要求账号只有一个组织（或由调用方另行断言多组织选择）。
func loginWithOrg(t *testing.T, srv *server.Server, email, password, orgID string) *http.Cookie {
	t.Helper()
	body := map[string]string{"email": email, "password": password}
	if orgID != "" {
		body["organization_id"] = orgID
	}
	rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", body)
	expectStatus(t, rec, http.StatusOK, "login "+email)
	ck := sessionCookie(rec.Result().Cookies())
	if ck == nil {
		t.Fatalf("login %s: missing session cookie, body = %s", email, rec.Body.String())
	}
	return ck
}

// activateWithToken 使用激活/重置令牌为账号设置新密码。
func activateWithToken(t *testing.T, srv *server.Server, email, token, password string) {
	t.Helper()
	rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{
		"token": token, "password": password,
	})
	expectStatus(t, rec, http.StatusOK, "set password for "+email)
}

// onboardOrgMember 组织管理员为未注册邮箱开户并返回新账号 ID（账号待激活、已发送激活邮件）。
func onboardOrgMember(t *testing.T, srv *server.Server, adminCookie *http.Cookie, email, name string) string {
	t.Helper()
	rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": email, "display_name": name, "reason": "新员工入职",
	}, adminCookie)
	expectStatus(t, rec, http.StatusCreated, "onboard "+email)
	data := decodeData[struct {
		UserID            string `json:"user_id"`
		Role              string `json:"role"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, rec)
	if data.UserID == "" || data.Role != "member" || !data.PendingActivation {
		t.Fatalf("onboard %s unexpected result: %+v", email, data)
	}
	return data.UserID
}

// TestAdminUserCRUD 验证平台管理端“管理员账号”生命周期（账号不归属任何组织）：
// 创建管理员账号 = 创建全局账号 + 建立组织管理关系并发送激活邮件；平台不设定/代改密码与资料；
// 平台仅管理管理员账号，普通成员账号由组织管理员通过开户/邀请/移除关系管理。
func TestAdminUserCRUD(t *testing.T) {
	srv, mailer := newTestServerWithMail(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))
	const acmeOrgID = "01940000-0000-7000-8000-000000000010"
	const ownerID = "01940000-0000-7000-8000-000000000001"

	// 1. 创建参数校验：平台端只创建“非系统管理员 + 组织所有者”账号，必须指定组织，且不接受 platform_role 与非 owner 的 org_role
	invalid := []struct {
		name string
		body map[string]any
	}{
		{"empty email", map[string]any{"email": "", "organization_id": acmeOrgID}},
		{"bad email", map[string]any{"email": "not-an-email", "organization_id": acmeOrgID}},
		{"missing organization", map[string]any{"email": "noorg@example.com"}},
		{"platform role not allowed", map[string]any{"email": "sysrole@example.com", "platform_role": "system_admin", "organization_id": acmeOrgID}},
		{"org role without org", map[string]any{"email": "badorg@example.com", "org_role": "owner"}},
		{"unknown org", map[string]any{"email": "ghostorg@example.com", "organization_id": "00000000-0000-7000-8000-000000000999"}},
		{"bad org uuid", map[string]any{"email": "baduuid@example.com", "organization_id": "not-a-uuid"}},
		{"member org role not allowed", map[string]any{"email": "member-role@example.com", "organization_id": acmeOrgID, "org_role": "member"}},
		{"admin org role not allowed", map[string]any{"email": "admin-role@example.com", "organization_id": acmeOrgID, "org_role": "admin"}},
		{"bad org role", map[string]any{"email": "badorgrole@example.com", "organization_id": acmeOrgID, "org_role": "super"}},
	}
	for _, tc := range invalid {
		rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users", tc.body, ownerCookie)
		expectStatus(t, rec, http.StatusUnprocessableEntity, "create admin invalid: "+tc.name)
	}
	recDup := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": "Yaoji@Acme.dev", "organization_id": acmeOrgID,
	}, ownerCookie)
	expectStatus(t, recDup, http.StatusConflict, "create admin with existing email")
	if code := errorCode(t, recDup); code != "EMAIL_EXISTS" {
		t.Fatalf("duplicate email code = %q, want EMAIL_EXISTS", code)
	}

	// 2. 创建管理员账号：固定为非系统管理员的组织所有者（owner），即使请求带 password 也不采用，账号待激活并由激活邮件设密。
	adminEmail := "new.admin@example.com"
	recCreate := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": adminEmail, "display_name": "New Admin", "organization_id": acmeOrgID,
		"password": "InitPass123", "reason": "新管理员入职",
	}, ownerCookie)
	expectStatus(t, recCreate, http.StatusCreated, "create org owner")
	created := decodeData[struct {
		ID                string `json:"id"`
		Email             string `json:"email"`
		PlatformRole      string `json:"platform_role"`
		OrgCount          int    `json:"org_count"`
		AdminOrgCount     int    `json:"admin_org_count"`
		AdminAccount      bool   `json:"admin_account"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recCreate)
	if created.ID == "" || created.Email != adminEmail || created.PlatformRole != "" ||
		created.OrgCount != 1 || created.AdminOrgCount != 1 || !created.AdminAccount || !created.PendingActivation {
		t.Fatalf("created admin unexpected: %+v", created)
	}
	// 激活前无法登录（平台管理员不设定初始密码）
	recPreLogin := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": adminEmail, "password": "InitPass123"})
	expectStatus(t, recPreLogin, http.StatusUnauthorized, "login before activation")
	tok := resetTokenFromMail(t, mailer, adminEmail)
	activateWithToken(t, srv, adminEmail, tok, "AdminPass123")
	// 令牌一次性使用
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{
		"token": tok, "password": "OtherPass123",
	}), http.StatusBadRequest, "reuse activation token")
	adminCookie := loginWithOrg(t, srv, adminEmail, "AdminPass123", "")
	admMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, adminCookie))
	if admMe.Role != "owner" || admMe.Email != adminEmail || admMe.PlatformRole != "" {
		t.Fatalf("created org owner me = %+v", admMe)
	}
	// 组织管理员没有平台管理端权限
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/users", nil, adminCookie), http.StatusForbidden, "org admin cannot access platform admin")

	// 3. 平台列表仅管理员账号；普通成员不可被平台端管理
	memberEmail := "plain.member@example.com"
	memberID := onboardOrgMember(t, srv, ownerCookie, memberEmail, "Plain Member")
	activateWithToken(t, srv, memberEmail, resetTokenFromMail(t, mailer, memberEmail), "MemberPass123")
	recList := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/users?limit=200", nil, ownerCookie)
	expectStatus(t, recList, http.StatusOK, "list admin users")
	adminList := decodeData[[]struct {
		Email        string `json:"email"`
		AdminAccount bool   `json:"admin_account"`
	}](t, recList)
	foundAdmin, foundMember := false, false
	for _, u := range adminList {
		if !u.AdminAccount {
			t.Fatalf("platform list includes non-admin account: %+v", u)
		}
		if u.Email == adminEmail {
			foundAdmin = true
		}
		if u.Email == memberEmail {
			foundMember = true
		}
	}
	if !foundAdmin || foundMember {
		t.Fatalf("platform list admin=%v member=%v, want admin=true member=false", foundAdmin, foundMember)
	}
	// 平台端修改/删除/重置普通成员账号一律 403 NOT_ADMIN_ACCOUNT
	for _, req := range []struct {
		name, method, path string
		body               any
	}{
		{"patch member platform role", http.MethodPatch, "/api/v1/admin/users/" + memberID, map[string]any{"platform_role": "system_admin"}},
		{"delete member", http.MethodDelete, "/api/v1/admin/users/" + memberID + "?reason=" + url.QueryEscape("越权删除"), nil},
		{"reset member password", http.MethodPost, "/api/v1/admin/users/" + memberID + "/password-reset", map[string]any{"reason": "越权重置"}},
	} {
		rec := doJSONRequest(t, srv, req.method, req.path, req.body, ownerCookie)
		expectStatus(t, rec, http.StatusForbidden, req.name)
		if code := errorCode(t, rec); code != "NOT_ADMIN_ACCOUNT" {
			t.Fatalf("%s code = %q, want NOT_ADMIN_ACCOUNT", req.name, code)
		}
	}

	// 4. 平台更新仅支持平台角色；资料与密码归账号本人
	recPwdPatch := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{"password": "HackPass123"}, ownerCookie)
	expectStatus(t, recPwdPatch, http.StatusUnprocessableEntity, "admin patch password rejected")
	recEmailPatch := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{"email": "hijack@example.com"}, ownerCookie)
	expectStatus(t, recEmailPatch, http.StatusUnprocessableEntity, "admin patch email rejected")
	recGrant := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{"platform_role": "system_admin", "reason": "值班"}, ownerCookie)
	expectStatus(t, recGrant, http.StatusOK, "grant system admin")
	granted := decodeData[struct {
		PlatformRole      string `json:"platform_role"`
		AdminAccount      bool   `json:"admin_account"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recGrant)
	if granted.PlatformRole != "system_admin" || !granted.AdminAccount || granted.PendingActivation {
		t.Fatalf("granted admin unexpected: %+v", granted)
	}
	recRevoke := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+created.ID, map[string]any{"platform_role": "", "reason": "撤销系统管理员"}, ownerCookie)
	expectStatus(t, recRevoke, http.StatusOK, "revoke system admin")
	if after := decodeData[struct {
		PlatformRole string `json:"platform_role"`
		AdminAccount bool   `json:"admin_account"`
	}](t, recRevoke); after.PlatformRole != "" || !after.AdminAccount {
		t.Fatalf("revoked admin should remain org admin: %+v", after)
	}

	// 5. 平台发送重置密码邮件（不直接设定密码；原因必填；写平台审计）
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users/"+created.ID+"/password-reset", map[string]any{}, ownerCookie),
		http.StatusUnprocessableEntity, "password reset mail missing reason")
	recSend := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users/"+created.ID+"/password-reset", map[string]any{"reason": "管理员遗忘密码"}, ownerCookie)
	expectStatus(t, recSend, http.StatusOK, "send reset mail")
	adminResetTok := resetTokenFromMail(t, mailer, adminEmail)
	activateWithToken(t, srv, adminEmail, adminResetTok, "AdminPass456")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, adminCookie), http.StatusUnauthorized, "old admin session after reset")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": adminEmail, "password": "AdminPass123"}),
		http.StatusUnauthorized, "old admin password after reset")
	adminCookie = loginWithOrg(t, srv, adminEmail, "AdminPass456", "")

	// 6. 平台创建账号固定为非系统管理员；系统管理员角色通过 PATCH 单独授予，回收后仍保留组织所有者身份
	opsEmail := "ops.owner@example.com"
	recOps := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": opsEmail, "display_name": "Ops Owner", "organization_id": acmeOrgID, "reason": "值班所有者",
	}, ownerCookie)
	expectStatus(t, recOps, http.StatusCreated, "create ops owner")
	opsUser := decodeData[struct {
		ID            string `json:"id"`
		PlatformRole  string `json:"platform_role"`
		OrgCount      int    `json:"org_count"`
		AdminOrgCount int    `json:"admin_org_count"`
		AdminAccount  bool   `json:"admin_account"`
	}](t, recOps)
	if opsUser.PlatformRole != "" || opsUser.OrgCount != 1 || opsUser.AdminOrgCount != 1 || !opsUser.AdminAccount {
		t.Fatalf("ops owner unexpected: %+v", opsUser)
	}
	activateWithToken(t, srv, opsEmail, resetTokenFromMail(t, mailer, opsEmail), "OpsPass123")
	opsCookie := loginWithOrg(t, srv, opsEmail, "OpsPass123", "")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, opsCookie), http.StatusForbidden, "org owner platform access before grant")
	recOpsGrant := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+opsUser.ID, map[string]any{"platform_role": "system_admin", "reason": "值班管理员"}, ownerCookie)
	expectStatus(t, recOpsGrant, http.StatusOK, "grant ops owner system admin")
	opsCookie = loginWithOrg(t, srv, opsEmail, "OpsPass123", "")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, opsCookie), http.StatusOK, "ops owner platform access after grant")
	recOpsRevoke := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+opsUser.ID, map[string]any{"platform_role": "", "reason": "结束值班"}, ownerCookie)
	expectStatus(t, recOpsRevoke, http.StatusOK, "revoke ops owner")
	if after := decodeData[struct {
		PlatformRole string `json:"platform_role"`
		AdminAccount bool   `json:"admin_account"`
	}](t, recOpsRevoke); after.PlatformRole != "" || !after.AdminAccount {
		t.Fatalf("revoked ops owner should remain org owner: %+v", after)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, opsCookie), http.StatusForbidden, "ops owner platform access after revoke")
	// 最后一名系统管理员不可降级
	recLast := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/admin/users/"+ownerID, map[string]any{"platform_role": "", "reason": "唯一系统管理员"}, ownerCookie)
	expectStatus(t, recLast, http.StatusUnprocessableEntity, "demote last system admin")
	if code := errorCode(t, recLast); code != "LAST_SYSTEM_ADMIN" {
		t.Fatalf("last system admin code = %q", code)
	}

	// 7. 删除管理员账号：原因必填、不可自删、唯一所有者保护、删除后会话失效且邮箱可重新开户
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+created.ID, nil, ownerCookie),
		http.StatusUnprocessableEntity, "delete admin missing reason")
	recSelfDelete := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+ownerID+"?reason="+url.QueryEscape("自删"), nil, ownerCookie)
	expectStatus(t, recSelfDelete, http.StatusUnprocessableEntity, "delete self")
	if code := errorCode(t, recSelfDelete); code != "CANNOT_DELETE_SELF" {
		t.Fatalf("delete self code = %q", code)
	}
	recOrg := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/orgs", map[string]any{
		"name": "E2E 临时组织", "slug": "e2e-temp-org", "owner_email": adminEmail, "reason": "测试唯一所有者保护",
	}, ownerCookie)
	expectStatus(t, recOrg, http.StatusCreated, "create org owned by admin")
	org := decodeData[struct {
		ID string `json:"id"`
	}](t, recOrg)
	// 临时组织由 created 担任所有者，再由其为该组织成员开户（组织内仍有其他成员）：此时删除 created 应受唯一所有者保护。
	tempOwnerCookie := loginWithOrg(t, srv, adminEmail, "AdminPass456", org.ID)
	recTempMember := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": "temp.member@example.com", "display_name": "Temp Member", "role": "member", "reason": "临时组织成员",
	}, tempOwnerCookie)
	expectStatus(t, recTempMember, http.StatusCreated, "temp org owner onboard member")
	recLastOwner := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+created.ID+"?reason="+url.QueryEscape("清理"), nil, ownerCookie)
	expectStatus(t, recLastOwner, http.StatusUnprocessableEntity, "delete admin who is last owner")
	if code := errorCode(t, recLastOwner); code != "ORG_LAST_OWNER" {
		t.Fatalf("last owner code = %q", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/orgs/"+org.ID+"?reason="+url.QueryEscape("清理"), nil, ownerCookie),
		http.StatusNoContent, "delete temp org")
	recDelete := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/admin/users/"+created.ID+"?reason="+url.QueryEscape("管理员离职"), nil, ownerCookie)
	expectStatus(t, recDelete, http.StatusNoContent, "delete admin")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, adminCookie), http.StatusUnauthorized, "deleted admin session")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": adminEmail, "password": "AdminPass456"}),
		http.StatusUnauthorized, "deleted admin login")
	// 软删除后邮箱可重新开户（新账号仍待激活）
	recReuse := doJSONRequest(t, srv, http.MethodPost, "/api/v1/admin/users", map[string]any{
		"email": adminEmail, "organization_id": acmeOrgID, "reason": "重新入职",
	}, ownerCookie)
	expectStatus(t, recReuse, http.StatusCreated, "reuse admin email")
	reused := decodeData[struct {
		ID                string `json:"id"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recReuse)
	if reused.ID == created.ID || !reused.PendingActivation {
		t.Fatalf("reused admin unexpected: %+v", reused)
	}

	// 8. 平台审计：创建、发送重置邮件、删除等动作齐全
	recAudit := doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/audit?limit=100", nil, ownerCookie)
	expectStatus(t, recAudit, http.StatusOK, "platform audit")
	audits := decodeData[[]struct {
		Action string `json:"action"`
	}](t, recAudit)
	actions := map[string]int{}
	for _, item := range audits {
		actions[item.Action]++
	}
	for _, want := range []string{"user.create", "user.password_reset_send", "user.delete", "user.platform_admin_grant", "user.platform_admin_revoke"} {
		if actions[want] == 0 {
			t.Fatalf("platform audit missing action %s: %+v", want, actions)
		}
	}
}

// TestOrgMemberAccountManagement 验证账号去归属化后的组织端成员管理、多组织登录选择与账号自助能力：
// 组织管理员为未注册邮箱开户（建立账号+关系，待激活）、重发激活邮件、移除关系；不能修改/删除账号凭证；
// 账号属于多组织时登录需选择组织，登录后可切换；密码仅本人管理（激活/找回/改密），资料本人修改。
func TestOrgMemberAccountManagement(t *testing.T) {
	srv, mailer := newTestServerWithMail(t)
	ownerCookie := sessionCookie(loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026"))
	const acmeOrgID = "01940000-0000-7000-8000-000000000010"

	// 1. 组织管理员开户：创建全局账号 + 组织关系，不接收密码，账号待激活
	staffEmail := "staff@example.com"
	recCreate := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": staffEmail, "display_name": "Staff One", "password": "IgnoredPass123", "reason": "新员工入职",
	}, ownerCookie)
	expectStatus(t, recCreate, http.StatusCreated, "onboard staff")
	staff := decodeData[struct {
		UserID            string `json:"user_id"`
		Role              string `json:"role"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recCreate)
	if staff.UserID == "" || staff.Role != "member" || !staff.PendingActivation {
		t.Fatalf("onboard staff unexpected: %+v", staff)
	}
	// 请求携带的 password 被忽略：激活前无法登录
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": staffEmail, "password": "IgnoredPass123"}),
		http.StatusUnauthorized, "login pending staff")

	// 已存在邮箱（无论是否是本组织账号）只能走邀请，不能重复开户
	for _, email := range []string{staffEmail, "yaoji@acme.dev"} {
		rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{"email": email}, ownerCookie)
		expectStatus(t, rec, http.StatusConflict, "onboard existing email "+email)
		if code := errorCode(t, rec); code != "ACCOUNT_EXISTS" {
			t.Fatalf("onboard existing %s code = %q, want ACCOUNT_EXISTS", email, code)
		}
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{"email": "bad"}, ownerCookie),
		http.StatusUnprocessableEntity, "onboard invalid email")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{"email": "long-name@example.com", "display_name": strings.Repeat("名", 81)}, ownerCookie),
		http.StatusUnprocessableEntity, "onboard display name too long")
	// 开户时可分配组织角色：仅支持 admin/member；所有者可创建管理员，管理员操作者仅可为成员开户
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{"email": "owner-role@example.com", "role": "owner"}, ownerCookie),
		http.StatusUnprocessableEntity, "onboard owner role rejected")
	adminEmail := "org-admin@example.com"
	recAdminOnboard := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": adminEmail, "display_name": "Org Admin", "role": "admin", "reason": "管理岗位",
	}, ownerCookie)
	expectStatus(t, recAdminOnboard, http.StatusCreated, "owner onboard admin")
	onboardedAdmin := decodeData[struct {
		UserID            string `json:"user_id"`
		Role              string `json:"role"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recAdminOnboard)
	if onboardedAdmin.UserID == "" || onboardedAdmin.Role != "admin" || !onboardedAdmin.PendingActivation {
		t.Fatalf("onboard admin unexpected: %+v", onboardedAdmin)
	}
	activateWithToken(t, srv, adminEmail, resetTokenFromMail(t, mailer, adminEmail), "OrgAdminPass123")
	adminCookie := loginWithOrg(t, srv, adminEmail, "OrgAdminPass123", "")
	adminMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, adminCookie))
	hasMemberAccount := false
	for _, perm := range adminMe.Permissions {
		if perm == "member:account" {
			hasMemberAccount = true
		}
	}
	if adminMe.Role != "admin" || !hasMemberAccount {
		t.Fatalf("onboarded admin should have admin role with member:account: %+v", adminMe)
	}
	recAdminGrantAdmin := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": "another-admin@example.com", "role": "admin",
	}, adminCookie)
	expectStatus(t, recAdminGrantAdmin, http.StatusForbidden, "org admin cannot onboard admin")
	recAdminOnboardMember := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{
		"email": "admin-made-member@example.com", "role": "member", "reason": "新员工",
	}, adminCookie)
	expectStatus(t, recAdminOnboardMember, http.StatusCreated, "org admin onboard member")
	if got := decodeData[struct {
		Role string `json:"role"`
	}](t, recAdminOnboardMember); got.Role != "member" {
		t.Fatalf("admin-made member role = %q, want member", got.Role)
	}

	// 2. 激活令牌：无效/过期/弱密码/一次性
	staffTok := resetTokenFromMail(t, mailer, staffEmail)
	recBadTok := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": "bogus-token", "password": "StaffPass123"})
	expectStatus(t, recBadTok, http.StatusBadRequest, "reset with bogus token")
	if code := errorCode(t, recBadTok); code != "INVALID_TOKEN" {
		t.Fatalf("bogus token code = %q, want INVALID_TOKEN", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": staffTok, "password": "short"}),
		http.StatusUnprocessableEntity, "reset with weak password")
	activateWithToken(t, srv, staffEmail, staffTok, "StaffPass123")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": staffTok, "password": "StaffPass456"}),
		http.StatusBadRequest, "reuse activation token")

	// 3. 普通成员没有成员开户/管理账号权限；成员列表标记待激活状态
	staffCookie := loginWithOrg(t, srv, staffEmail, "StaffPass123", "")
	staffMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, staffCookie))
	if staffMe.Role != "member" || staffMe.Email != staffEmail {
		t.Fatalf("staff me unexpected: %+v", staffMe)
	}
	for _, perm := range staffMe.Permissions {
		if perm == "member:account" {
			t.Fatalf("member should not have member:account permission: %+v", staffMe.Permissions)
		}
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members", map[string]any{"email": "denied@example.com"}, staffCookie),
		http.StatusForbidden, "member cannot onboard")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members/"+staff.UserID+"/activation", nil, staffCookie),
		http.StatusForbidden, "member cannot resend activation")

	// 重发激活：为第二个待激活成员生成新令牌，旧令牌立即失效
	pendingEmail := "pending@example.com"
	pendingID := onboardOrgMember(t, srv, ownerCookie, pendingEmail, "Pending One")
	firstTok := resetTokenFromMail(t, mailer, pendingEmail)
	recResend := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members/"+pendingID+"/activation", nil, ownerCookie)
	expectStatus(t, recResend, http.StatusOK, "resend activation")
	secondTok := resetTokenFromMail(t, mailer, pendingEmail)
	if firstTok == secondTok {
		t.Fatalf("resend activation should issue a new token")
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": firstTok, "password": "PendingPass123"}),
		http.StatusBadRequest, "old token invalid after resend")
	activateWithToken(t, srv, pendingEmail, secondTok, "PendingPass123")
	recResendDone := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members/"+pendingID+"/activation", nil, ownerCookie)
	expectStatus(t, recResendDone, http.StatusUnprocessableEntity, "resend for activated member")
	if code := errorCode(t, recResendDone); code != "ALREADY_ACTIVATED" {
		t.Fatalf("resend activated code = %q, want ALREADY_ACTIVATED", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/members/01940000-0000-7000-8000-0000000009ff/activation", nil, ownerCookie),
		http.StatusNotFound, "resend for non-member")

	recMembers := doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/members", nil, ownerCookie)
	expectStatus(t, recMembers, http.StatusOK, "list members")
	members := decodeData[[]struct {
		UserID            string `json:"user_id"`
		Email             string `json:"email"`
		Role              string `json:"role"`
		PendingActivation bool   `json:"pending_activation"`
	}](t, recMembers)
	statusByEmail := map[string]bool{}
	for _, m := range members {
		statusByEmail[m.Email] = m.PendingActivation
	}
	if pending, ok := statusByEmail[staffEmail]; !ok || pending {
		t.Fatalf("activated staff should be listed as active: %+v", members)
	}
	if pending, ok := statusByEmail[pendingEmail]; !ok || pending {
		t.Fatalf("activated pending should be listed as active: %+v", members)
	}
	if pending, ok := statusByEmail["yaoji@acme.dev"]; !ok || pending {
		t.Fatalf("owner should be active: %+v", members)
	}

	// 4. 账号不归属组织：旧的“修改/删除成员账号”接口已下线，组织端只能移除成员关系
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/members/"+staff.UserID+"/account", map[string]any{"display_name": "x"}, ownerCookie),
		http.StatusNotFound, "removed member account patch route")
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+staff.UserID+"/account?reason=x", nil, ownerCookie),
		http.StatusNotFound, "removed member account delete route")

	// 5. 邀请邮箱一致性 + 多组织账号登录选择组织 + 登录后切换组织
	multi := registerUser(t, srv, "multi@example.com", "Multi")
	recInv := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations", map[string]string{
		"email": "multi@example.com", "role": "member",
	}, ownerCookie)
	expectStatus(t, recInv, http.StatusCreated, "invite multi")
	inv := decodeData[struct {
		InviteCode string `json:"invite_code"`
	}](t, recInv)
	other := registerUser(t, srv, "other@example.com", "Other")
	recMismatch := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations/accept", map[string]string{"invite_code": inv.InviteCode}, other.cookie)
	expectStatus(t, recMismatch, http.StatusForbidden, "accept invite with wrong account")
	if code := errorCode(t, recMismatch); code != "INVITE_EMAIL_MISMATCH" {
		t.Fatalf("invite mismatch code = %q, want INVITE_EMAIL_MISMATCH", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/invitations/accept", map[string]string{"invite_code": inv.InviteCode}, multi.cookie),
		http.StatusOK, "invitee accepts invitation")

	// 多组织账号登录：未指定组织时先返回可选择的组织列表，不创建会话
	recSel := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "multi@example.com", "password": "SecurePass123",
	})
	expectStatus(t, recSel, http.StatusOK, "multi-org login selection")
	if ck := sessionCookie(recSel.Result().Cookies()); ck != nil {
		t.Fatalf("multi-org login should not create a session before org selection")
	}
	sel := decodeData[struct {
		RequiresOrgSelection bool `json:"requires_org_selection"`
		Organizations        []struct {
			ID   string `json:"id"`
			Slug string `json:"slug"`
			Name string `json:"name"`
		} `json:"organizations"`
	}](t, recSel)
	if !sel.RequiresOrgSelection || len(sel.Organizations) != 2 {
		t.Fatalf("multi-org selection unexpected: %+v", sel)
	}
	hasAcme, hasPersonal := false, false
	for _, o := range sel.Organizations {
		if o.ID == acmeOrgID {
			hasAcme = true
		}
		if o.ID == multi.orgID {
			hasPersonal = true
		}
	}
	if !hasAcme || !hasPersonal {
		t.Fatalf("multi-org options should contain both orgs: %+v", sel.Organizations)
	}
	// 指定非成员组织被拒
	recNotMember := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email": "multi@example.com", "password": "SecurePass123", "organization_id": "01940000-0000-7000-8000-000000000999",
	})
	expectStatus(t, recNotMember, http.StatusForbidden, "login to non-member org")
	// 指定 Acme 登录：当前会话权限按所选组织角色计算（member）
	multiAcmeCookie := loginWithOrg(t, srv, "multi@example.com", "SecurePass123", acmeOrgID)
	multiAcmeMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, multiAcmeCookie))
	if multiAcmeMe.Role != "member" || multiAcmeMe.OrgName != "Acme Cloud Labs" {
		t.Fatalf("multi acme me unexpected: %+v", multiAcmeMe)
	}
	// 同一口令选择个人工作区登录：角色为 owner
	multiPersonalCookie := loginWithOrg(t, srv, "multi@example.com", "SecurePass123", multi.orgID)
	multiPersonalMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, multiPersonalCookie))
	if multiPersonalMe.Role != "owner" {
		t.Fatalf("multi personal me unexpected: %+v", multiPersonalMe)
	}
	// 登录后可切换组织：Acme 会话切到个人工作区后角色变为 owner；切回 Acme 恢复 member
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{"organization_id": multi.orgID}, multiAcmeCookie),
		http.StatusOK, "switch to personal org")
	switchedMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, multiAcmeCookie))
	if switchedMe.Role != "owner" || switchedMe.OrgName != multiPersonalMe.OrgName {
		t.Fatalf("switched me unexpected: %+v", switchedMe)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/switch-org", map[string]string{"organization_id": acmeOrgID}, multiAcmeCookie),
		http.StatusOK, "switch back to acme org")

	// 组织端移除成员关系只解除本组织关系，不影响账号与其他组织
	expectStatus(t, doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/members/"+multi.userID, nil, ownerCookie),
		http.StatusNoContent, "remove multi from acme")
	afterRemove := loginWithOrg(t, srv, "multi@example.com", "SecurePass123", "")
	afterRemoveMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, afterRemove))
	if afterRemoveMe.Role != "owner" || afterRemoveMe.OrgName != multiPersonalMe.OrgName {
		t.Fatalf("multi should still login to personal workspace after removal: %+v", afterRemoveMe)
	}

	// 6. 密码找回（忘记密码）：未知邮箱静默成功且不发信；已知邮箱发信并可重置；令牌一次性；旧会话被吊销
	beforeMailCount := len(mailer.Messages())
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": "nobody@example.com"}),
		http.StatusOK, "forgot unknown email")
	if len(mailer.Messages()) != beforeMailCount {
		t.Fatalf("forgot unknown email should not send mail")
	}
	recForgot := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": staffEmail})
	expectStatus(t, recForgot, http.StatusOK, "forgot staff password")
	forgotTok := resetTokenFromMail(t, mailer, staffEmail)
	activateWithToken(t, srv, staffEmail, forgotTok, "StaffPass456")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, staffCookie), http.StatusUnauthorized, "old session after forgot reset")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": staffEmail, "password": "StaffPass123"}),
		http.StatusUnauthorized, "old password after forgot reset")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/reset", map[string]string{"token": forgotTok, "password": "StaffPass999"}),
		http.StatusBadRequest, "reuse forgot token")
	staffCookie = loginWithOrg(t, srv, staffEmail, "StaffPass456", "")
	// 忘记密码请求限流（同邮箱 + IP 15 分钟内 5 次，第 6 次 429）
	rateEmail := "rate.limit@example.com"
	for range 5 {
		expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": rateEmail}),
			http.StatusOK, "forgot rate allowed")
	}
	recLimited := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/forgot", map[string]string{"email": rateEmail})
	expectStatus(t, recLimited, http.StatusTooManyRequests, "forgot rate limited")
	if code := errorCode(t, recLimited); code != "RESET_RATE_LIMITED" {
		t.Fatalf("rate limited code = %q, want RESET_RATE_LIMITED", code)
	}

	// 7. 账号本人修改密码：校验当前密码；成功后仅保留当前会话
	secondSession := loginWithOrg(t, srv, staffEmail, "StaffPass456", "")
	recWrongCur := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/change", map[string]string{
		"current_password": "WrongPass123", "new_password": "StaffPass789",
	}, staffCookie)
	expectStatus(t, recWrongCur, http.StatusUnprocessableEntity, "change password wrong current")
	if code := errorCode(t, recWrongCur); code != "CURRENT_PASSWORD_INVALID" {
		t.Fatalf("wrong current code = %q, want CURRENT_PASSWORD_INVALID", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/change", map[string]string{
		"current_password": "StaffPass456", "new_password": "short",
	}, staffCookie), http.StatusUnprocessableEntity, "change password weak new")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/password/change", map[string]string{
		"current_password": "StaffPass456", "new_password": "StaffPass789",
	}, staffCookie), http.StatusOK, "change password")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, staffCookie), http.StatusOK, "current session kept after change password")
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, secondSession), http.StatusUnauthorized, "other session revoked after change password")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": staffEmail, "password": "Staff456"}),
		http.StatusUnauthorized, "old password after change")

	// 8. 账号本人修改资料：显示名自由修改；修改邮箱需校验当前密码且邮箱唯一
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{}, staffCookie),
		http.StatusUnprocessableEntity, "profile empty patch")
	recName := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{"display_name": "Staff Renamed"}, staffCookie)
	expectStatus(t, recName, http.StatusOK, "profile display name")
	if got := decodeData[struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	}](t, recName); got.DisplayName != "Staff Renamed" || got.Email != staffEmail {
		t.Fatalf("profile rename unexpected: %+v", got)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{"email": "staff2@example.com"}, staffCookie),
		http.StatusUnprocessableEntity, "profile email without current password")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{"email": "staff2@example.com", "current_password": "WrongPass123"}, staffCookie),
		http.StatusUnprocessableEntity, "profile email wrong current password")
	recEmailConflict := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{"email": "yaoji@acme.dev", "current_password": "StaffPass789"}, staffCookie)
	expectStatus(t, recEmailConflict, http.StatusConflict, "profile email conflict")
	if code := errorCode(t, recEmailConflict); code != "EMAIL_EXISTS" {
		t.Fatalf("profile email conflict code = %q, want EMAIL_EXISTS", code)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodPatch, "/api/v1/auth/profile", map[string]any{"email": "staff2@example.com", "current_password": "StaffPass789"}, staffCookie),
		http.StatusOK, "profile email change")
	expectStatus(t, doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{"email": staffEmail, "password": "StaffPass789"}),
		http.StatusUnauthorized, "login with old email after email change")
	staffCookie = loginWithOrg(t, srv, "staff2@example.com", "StaffPass789", "")
	updatedMe := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, staffCookie))
	if updatedMe.Email != "staff2@example.com" || updatedMe.DisplayName != "Staff Renamed" {
		t.Fatalf("updated me after profile change: %+v", updatedMe)
	}

	// 9. 组织审计：开户与重发激活均留痕
	recAudit := doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/audit-logs", nil, ownerCookie)
	expectStatus(t, recAudit, http.StatusOK, "org audit logs")
	orgAudit := decodeData[[]struct {
		Action string `json:"action"`
	}](t, recAudit)
	orgActions := map[string]int{}
	for _, item := range orgAudit {
		orgActions[item.Action]++
	}
	if orgActions["member.account_create"] < 2 || orgActions["member.activation_resend"] < 1 {
		t.Fatalf("org audit missing member onboarding actions: %+v", orgActions)
	}
}
