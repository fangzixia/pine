package server

import (
	"io"
	"log/slog"
	"strings"
	"testing"

	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/store"
	"matrix/web"
)

func newCoverageServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.Config{
		Version:           "v0.1.0-test",
		Slot:              "blue",
		Mode:              "all",
		PreviewBaseDomain: "preview.matrix.local",
		MasterKeyHex:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	cipher, err := crypto.NewCipher(cfg.MasterKeyHex)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	repo := store.NewMemStore(pipeline.NewMockRunner())
	authSvc := auth.NewService(repo, cipher)
	billSvc := billing.NewService(repo)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(cfg, logger, repo, authSvc, billSvc, px, web.DistFS)
}

// TestAllRoutesDeclareExplicitAuthz 确保 Gin 引擎中的每条路由都显式归类：
// 受保护租户路由必须登记权限点，系统管理员路由、仅登录路由与公开路由均进入对应白名单，
// 避免新增接口时遗漏权限声明导致越权。
func TestAllRoutesDeclareExplicitAuthz(t *testing.T) {
	s := newCoverageServer(t)

	// 无需登录或自行处理鉴权的路由白名单（新增时必须显式评审）。
	publicAllowlist := map[string]bool{
		"GET /api/health":                   true,
		"POST /api/v1/auth/register":        true,
		"POST /api/v1/auth/login":           true,
		"POST /api/v1/auth/logout":          true,
		"POST /api/v1/auth/password/forgot": true,
		"POST /api/v1/auth/password/reset":  true,
		"GET /share/:token":                 true,
		"GET /share/:token/*rest":           true,
		"GET /apps/:slug":                   true,
		"GET /apps/:slug/*rest":             true,
	}

	routes := s.engine.Routes()
	if len(routes) < 100 {
		t.Fatalf("unexpectedly few routes registered: %d", len(routes))
	}
	registered := make(map[string]bool, len(routes))
	for _, r := range routes {
		key := r.Method + " " + r.Path
		registered[key] = true

		if perm, ok := s.protectedRoutes[key]; ok {
			if strings.TrimSpace(perm) == "" {
				t.Errorf("protected route %s registered with empty permission", key)
			}
			continue
		}
		if s.authOnlyRoutes[key] || s.adminRoutes[key] || publicAllowlist[key] {
			continue
		}
		t.Errorf("route %s is not declared with a permission point, authOnly, adminAPI or public allowlist", key)
	}

	for key := range s.protectedRoutes {
		if !registered[key] {
			t.Errorf("protectedRoutes contains unregistered route %s", key)
		}
		if s.authOnlyRoutes[key] || s.adminRoutes[key] {
			t.Errorf("route %s registered in multiple categories", key)
		}
	}
	for key := range s.authOnlyRoutes {
		if !registered[key] {
			t.Errorf("authOnlyRoutes contains unregistered route %s", key)
		}
	}
	for key := range s.adminRoutes {
		if !registered[key] {
			t.Errorf("adminRoutes contains unregistered route %s", key)
		}
		if !strings.Contains(key, " /api/v1/admin/") {
			t.Errorf("admin route %s must live under /api/v1/admin/", key)
		}
	}
	if len(s.adminRoutes) != 16 {
		t.Errorf("adminRoutes count = %d, want 16", len(s.adminRoutes))
	}
	// 所有 /api/v1/admin 路由必须走平台管理员中间件，而不是租户权限点。
	for key := range registered {
		if strings.Contains(key, " /api/v1/admin/") && !s.adminRoutes[key] {
			t.Errorf("route %s under /api/v1/admin/ must use adminAPI", key)
		}
	}

	// 关键敏感路由的权限点必须与设计一致。
	expected := map[string]string{
		"GET /api/v1/org/secrets":                     "secret:manage",
		"POST /api/v1/org/secrets":                    "secret:manage",
		"PATCH /api/v1/billing/subscription":          "billing:manage",
		"GET /api/v1/billing/summary":                 "billing:read",
		"PATCH /api/v1/org/members/:userId/role":      "member:manage",
		"DELETE /api/v1/org/members/:userId":          "member:manage",
		"POST /api/v1/org/members":                    "member:account",
		"POST /api/v1/org/members/:userId/activation": "member:account",
		"POST /api/v1/org/invitations":                "member:invite",
		"POST /api/v1/projects/:id/deployments":       "project:deploy",
		"POST /api/v1/requirements/:id/tech-review":   "requirement:review",
		"GET /api/v1/org/audit-logs":                  "audit:read",
		"GET /api/v1/org/roles":                       "member:read",
		"PATCH /api/v1/org/settings":                  "org:manage",
		"POST /api/v1/org/llm-providers":              "org:manage",
		"GET /api/v1/projects/:id/export.zip":         "project:manage",
		"POST /api/v1/requirements/:id/pr/merge":      "project:deploy",
		"GET /preview/:id":                            "project:read",
	}
	for key, want := range expected {
		if got := s.protectedRoutes[key]; got != want {
			t.Errorf("permission for %s = %q, want %q", key, got, want)
		}
	}
}

func TestAuthzCatalogCoversEveryDeclaredPermission(t *testing.T) {
	s := newCoverageServer(t)
	catalog := make(map[string]bool)
	for _, p := range s.authz.Matrix().Permissions {
		catalog[p.Code] = true
	}
	for key, perm := range s.protectedRoutes {
		if !catalog[perm] {
			t.Errorf("route %s uses permission %q which is not in authz catalog", key, perm)
		}
	}
	// 权限点与角色默认授权都必须是闭集：默认授权不得出现目录外权限。
	matrix := s.authz.Matrix()
	for role, perms := range matrix.Direct {
		for _, code := range perms {
			if !catalog[code] {
				t.Errorf("role %s direct permission %q not in catalog", role, code)
			}
		}
	}
	if len(catalog) != 16 {
		t.Errorf("catalog permission count = %d, want 16", len(catalog))
	}
}
