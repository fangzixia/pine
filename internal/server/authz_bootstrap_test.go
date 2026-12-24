package server_test

import (
	"io"
	"log/slog"
	"net/http"
	"testing"

	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/server"
	"matrix/internal/store"
	"matrix/web"
)

// TestSystemAdminBootstrapEmail 验证 MATRIX_SYSTEM_ADMIN_EMAILS 引导名单命中的新注册账号自动成为系统管理员，
// 而未命中名单的账号保持普通用户且无法访问平台管理接口。
func TestSystemAdminBootstrapEmail(t *testing.T) {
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
	authSvc.SetPlatformAdminEmails([]string{"Ops@Example.com", "  "})
	billSvc := billing.NewService(repo)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := server.New(cfg, logger, repo, authSvc, billSvc, px, web.DistFS)

	ops := registerUser(t, srv, "ops@example.com", "Ops")
	me := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, ops.cookie))
	if me.PlatformRole != "system_admin" {
		t.Fatalf("bootstrap admin platform_role = %q, want system_admin", me.PlatformRole)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, ops.cookie), http.StatusOK, "bootstrap admin overview")

	normal := registerUser(t, srv, "normal@example.com", "Normal")
	meNormal := decodeData[meResponse](t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/auth/me", nil, normal.cookie))
	if meNormal.PlatformRole != "" {
		t.Fatalf("normal user platform_role = %q, want empty", meNormal.PlatformRole)
	}
	expectStatus(t, doJSONRequest(t, srv, http.MethodGet, "/api/v1/admin/overview", nil, normal.cookie), http.StatusForbidden, "normal user admin overview")
}
