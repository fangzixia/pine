package server_test

import (
	"bytes"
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
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/server"
	"matrix/internal/store"
	"matrix/web"
)

func newTestServer(t *testing.T) *server.Server {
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
	dep := deploy.NewDockerSSHProvider("docker_local")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return server.New(cfg, logger, repo, authSvc, billSvc, px, dep, web.DistFS)
}

func TestHealthAndAuthIsolation(t *testing.T) {
	srv := newTestServer(t)

	// 健康检查返回预期字段。
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/health status = %d, want 200", rec.Code)
	}

	// 显式要求认证时，未登录访问受保护接口应返回 401。
	reqUnauth := httptest.NewRequest(http.MethodGet, "/api/v1/projects", nil)
	reqUnauth.Header.Set("X-Require-Auth", "1")
	recUnauth := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/v1/projects = %d, want 401", recUnauth.Code)
	}

	// 注册新用户后自动创建组织并可访问工作台。
	body, _ := json.Marshal(map[string]string{
		"email":        "tester@example.com",
		"password":     "SecurePass123",
		"display_name": "Tester",
	})
	reqReg := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewReader(body))
	recReg := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recReg, reqReg)
	if recReg.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", recReg.Code, recReg.Body.String())
	}
	cookies := recReg.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie on register")
	}

	reqDash := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil)
	reqDash.Header.Set("X-Require-Auth", "1")
	reqDash.AddCookie(cookies[0])
	recDash := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDash, reqDash)
	if recDash.Code != http.StatusOK {
		t.Fatalf("authed dashboard status = %d", recDash.Code)
	}
}

func TestAPIContractsAndBYOKFlow(t *testing.T) {
	srv := newTestServer(t)

	// 1. 仪表盘响应字段对齐验证
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("dashboard status = %d", rec.Code)
	}
	var dashEnv struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dashEnv); err != nil {
		t.Fatalf("decode dashboard: %v", err)
	}
	for _, key := range []string{"project_count", "active_req_count", "pending_review_count", "today_deploy_count"} {
		if _, ok := dashEnv.Data[key]; !ok {
			t.Fatalf("dashboard missing key %q", key)
		}
	}

	// 2. 需求详情与验收条目契约验证
	recReq := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recReq, httptest.NewRequest(http.MethodGet, "/api/v1/requirements/01940000-0000-7000-8000-000000000524", nil))
	if recReq.Code != http.StatusOK {
		t.Fatalf("requirement detail status = %d", recReq.Code)
	}
	var reqEnv struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(recReq.Body.Bytes(), &reqEnv)
	if _, ok := reqEnv.Data["actions"]; !ok {
		t.Fatal("requirement detail missing actions")
	}

	// 3. BYOK 模型渠道创建、列表与删除验证
	createBody, _ := json.Marshal(map[string]any{
		"provider_type": "openai_compat",
		"display_name":  "OpenAI Test",
		"base_url":      "https://api.openai.com/v1",
		"default_model": "gpt-4.1",
		"api_key":       "sk-dummy-123",
		"is_default":    false,
	})
	recCreate := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recCreate, httptest.NewRequest(http.MethodPost, "/api/v1/org/llm-providers", bytes.NewReader(createBody)))
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create llm provider status = %d, body = %s", recCreate.Code, recCreate.Body.String())
	}
	var createdEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &createdEnv)
	if createdEnv.Data.ID == "" {
		t.Fatal("expected created llm provider id")
	}

	recDel := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recDel, httptest.NewRequest(http.MethodDelete, "/api/v1/org/llm-providers/"+createdEnv.Data.ID, nil))
	if recDel.Code != http.StatusOK {
		t.Fatalf("delete llm provider status = %d", recDel.Code)
	}

	// 4. AI 助手对话与账本契约验证
	assistBody, _ := json.Marshal(map[string]any{"prompt": "生成验收检查项"})
	recAssist := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAssist, httptest.NewRequest(http.MethodPost, "/api/v1/ai/assist", bytes.NewReader(assistBody)))
	if recAssist.Code != http.StatusOK {
		t.Fatalf("ai assist status = %d, body = %s", recAssist.Code, recAssist.Body.String())
	}

	recLedger := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recLedger, httptest.NewRequest(http.MethodGet, "/api/v1/org/ledger", nil))
	if recLedger.Code != http.StatusOK {
		t.Fatalf("ledger status = %d", recLedger.Code)
	}
	var ledgerEnv struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(recLedger.Body.Bytes(), &ledgerEnv)
	if _, ok := ledgerEnv.Data["balance_micros"]; !ok {
		t.Fatal("ledger missing balance_micros")
	}
}
