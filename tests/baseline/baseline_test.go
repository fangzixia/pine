package baseline_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/server"
	"matrix/internal/store"
	"matrix/web"
)

func TestBaselineHealthAndCoreRoutes(t *testing.T) {
	cfg := config.Config{
		Version:           "baseline-test",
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
	dep := deploy.NewDockerSSHProvider("docker_local")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := server.New(cfg, logger, repo, authSvc, billSvc, px, dep, web.DistFS)

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /api/health, got %d", rec.Code)
	}

	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if env.Data["status"] != "ok" {
		t.Fatalf("expected status ok, got %v", env.Data["status"])
	}

	// 核心保护路径校验
	if !domain.IsCorePath("cmd/deployer/main.go") {
		t.Fatalf("expected cmd/deployer/main.go to be core path")
	}
}
