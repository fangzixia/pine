package server_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/mail"
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/server"
	"matrix/internal/store"
	"matrix/web"
)

func newTestServer(t *testing.T) *server.Server {
	t.Helper()
	srv, _ := newTestServerWithMail(t)
	return srv
}

// newTestServerWithMail 创建测试服务并注入捕获型邮件发送器，供测试从邮件正文提取激活/重置令牌。
func newTestServerWithMail(t *testing.T) (*server.Server, *mail.CaptureSender) {
	t.Helper()
	cfg := config.Config{
		Version:           "v0.1.0-test",
		Slot:              "blue",
		Mode:              "all",
		PreviewBaseDomain: "preview.matrix.local",
		MasterKeyHex:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		PublicBaseURL:     "http://console.test",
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
	srv := server.New(cfg, logger, repo, authSvc, billSvc, px, web.DistFS)
	capture := mail.NewCaptureSender()
	srv.SetMailer(capture)
	return srv, capture
}

func doJSONRequest(t *testing.T, srv *server.Server, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, c := range cookies {
		req.AddCookie(c)
		if c.Name == auth.SessionCookieName && method != http.MethodGet && method != http.MethodHead {
			req.Header.Set(auth.CSRFHeaderName, auth.CSRFForSession(c.Value))
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func loginTestUser(t *testing.T, srv *server.Server, email, password string) []*http.Cookie {
	t.Helper()
	rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"email":    email,
		"password": password,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("login %s status = %d, body = %s", email, rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("login %s: expected session cookie", email)
	}
	return cookies
}

func TestHealthAndAuthIsolation(t *testing.T) {
	srv := newTestServer(t)

	// 健康检查返回预期字段。
	rec := doJSONRequest(t, srv, http.MethodGet, "/api/health", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/health status = %d, want 200", rec.Code)
	}

	// 未登录访问受保护接口必须返回 401，不存在任何免鉴权后门。
	if recUnauth := doJSONRequest(t, srv, http.MethodGet, "/api/v1/projects", nil); recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /api/v1/projects = %d, want 401", recUnauth.Code)
	}

	// 注册新用户后自动创建组织并可访问工作台。
	recReg := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"email":        "tester@example.com",
		"password":     "SecurePass123",
		"display_name": "Tester",
	})
	if recReg.Code != http.StatusCreated {
		t.Fatalf("register status = %d, body = %s", recReg.Code, recReg.Body.String())
	}
	cookies := recReg.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie on register")
	}

	if recDash := doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, cookies[0]); recDash.Code != http.StatusOK {
		t.Fatalf("authed dashboard status = %d", recDash.Code)
	}

	// 登出必须吊销服务端会话：旧 Cookie 立即失效，而不是仅清除浏览器端。
	recLogout := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/logout", nil, cookies[0])
	if recLogout.Code != http.StatusOK {
		t.Fatalf("logout status = %d, body = %s", recLogout.Code, recLogout.Body.String())
	}
	if recAfter := doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, cookies[0]); recAfter.Code != http.StatusUnauthorized {
		t.Fatalf("dashboard after logout = %d, want 401", recAfter.Code)
	}
}

func TestAPIContractsAndBYOKFlow(t *testing.T) {
	srv := newTestServer(t)
	// 使用内存仓储预置的演示账号（Acme Cloud Labs 所有者）登录，覆盖种子数据相关契约。
	cookies := loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026")

	// 1. 仪表盘响应字段对齐验证
	rec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/dashboard", nil, cookies[0])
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
	recReq := doJSONRequest(t, srv, http.MethodGet, "/api/v1/requirements/01940000-0000-7000-8000-000000000524", nil, cookies[0])
	if recReq.Code != http.StatusOK {
		t.Fatalf("requirement detail status = %d, body = %s", recReq.Code, recReq.Body.String())
	}
	var reqEnv struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(recReq.Body.Bytes(), &reqEnv)
	if _, ok := reqEnv.Data["actions"]; !ok {
		t.Fatal("requirement detail missing actions")
	}

	// 3. BYOK 模型渠道创建、列表与删除验证
	recCreate := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/llm-providers", map[string]any{
		"provider_type": "openai_compat",
		"display_name":  "OpenAI Test",
		"base_url":      "https://api.openai.com/v1",
		"default_model": "gpt-4.1",
		"api_key":       "sk-dummy-123",
		"is_default":    false,
	}, cookies[0])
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

	if recDel := doJSONRequest(t, srv, http.MethodDelete, "/api/v1/org/llm-providers/"+createdEnv.Data.ID, nil, cookies[0]); recDel.Code != http.StatusOK {
		t.Fatalf("delete llm provider status = %d, body = %s", recDel.Code, recDel.Body.String())
	}

	// 4. AI 助手对话可用（未配置平台引擎/ByOK 时走内置模拟引擎）
	recAssist := doJSONRequest(t, srv, http.MethodPost, "/api/v1/ai/assist", map[string]any{"prompt": "生成验收检查项"}, cookies[0])
	if recAssist.Code != http.StatusOK {
		t.Fatalf("ai assist status = %d, body = %s", recAssist.Code, recAssist.Body.String())
	}
}

func TestPlanUsageBillingContracts(t *testing.T) {
	srv := newTestServer(t)
	cookies := loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026")

	// 1. 套餐目录与内置引擎概况
	recPlans := doJSONRequest(t, srv, http.MethodGet, "/api/v1/billing/plans", nil, cookies[0])
	if recPlans.Code != http.StatusOK {
		t.Fatalf("billing plans status = %d, body = %s", recPlans.Code, recPlans.Body.String())
	}
	var plansEnv struct {
		Data struct {
			Plans []struct {
				Code string `json:"code"`
			} `json:"plans"`
			Engines []struct {
				Code       string `json:"code"`
				Configured bool   `json:"configured"`
			} `json:"engines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recPlans.Body.Bytes(), &plansEnv); err != nil {
		t.Fatalf("decode billing plans: %v", err)
	}
	if len(plansEnv.Data.Plans) < 4 {
		t.Fatalf("expected at least 4 plans, got %d", len(plansEnv.Data.Plans))
	}
	if len(plansEnv.Data.Engines) < 2 {
		t.Fatalf("expected at least 2 built-in engines, got %d", len(plansEnv.Data.Engines))
	}

	// 2. 用量汇总：演示组织为团队版，含套餐、已用/剩余与明细数组
	recSummary := doJSONRequest(t, srv, http.MethodGet, "/api/v1/billing/summary", nil, cookies[0])
	if recSummary.Code != http.StatusOK {
		t.Fatalf("billing summary status = %d, body = %s", recSummary.Code, recSummary.Body.String())
	}
	var summaryEnv struct {
		Data struct {
			Plan struct {
				Code string `json:"code"`
			} `json:"plan"`
			Subscription struct {
				PlanCode string `json:"plan_code"`
				Status   string `json:"status"`
			} `json:"subscription"`
			UsedMicros      int64            `json:"used_micros"`
			IncludedMicros  int64            `json:"included_micros"`
			RemainingMicros int64            `json:"remaining_micros"`
			Charges         []map[string]any `json:"charges"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recSummary.Body.Bytes(), &summaryEnv); err != nil {
		t.Fatalf("decode billing summary: %v", err)
	}
	if summaryEnv.Data.Plan.Code != "team" || summaryEnv.Data.Subscription.Status != "active" {
		t.Fatalf("unexpected subscription: %+v", summaryEnv.Data.Subscription)
	}
	if summaryEnv.Data.IncludedMicros <= 0 {
		t.Fatalf("expected positive included usage, got %d", summaryEnv.Data.IncludedMicros)
	}

	// 3. 旧 Credits 充值入口已下线（不再允许无支付直接充值）
	if recTopUp := doJSONRequest(t, srv, http.MethodPost, "/api/v1/org/credits/topup", map[string]any{"credits": 1000}, cookies[0]); recTopUp.Code == http.StatusOK || recTopUp.Code == http.StatusCreated {
		t.Fatalf("legacy topup endpoint should be removed, got status %d", recTopUp.Code)
	}

	// 4. 管理员切换套餐；开启超量后付但未设置上限时被拒绝
	recSwitch := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/billing/subscription", map[string]any{"plan_code": "lite"}, cookies[0])
	if recSwitch.Code != http.StatusOK {
		t.Fatalf("change subscription status = %d, body = %s", recSwitch.Code, recSwitch.Body.String())
	}
	if !bytes.Contains(recSwitch.Body.Bytes(), []byte(`"code":"lite"`)) {
		t.Fatalf("expected plan lite in response, body = %s", recSwitch.Body.String())
	}
	recBadCap := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/billing/subscription", map[string]any{"auto_overage": true}, cookies[0])
	if recBadCap.Code != http.StatusBadRequest {
		t.Fatalf("auto overage without cap status = %d, want 400, body = %s", recBadCap.Code, recBadCap.Body.String())
	}
	recGoodCap := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/billing/subscription", map[string]any{
		"auto_overage":       true,
		"monthly_cap_micros": 260_000_000,
	}, cookies[0])
	if recGoodCap.Code != http.StatusOK {
		t.Fatalf("auto overage with valid cap status = %d, body = %s", recGoodCap.Code, recGoodCap.Body.String())
	}

	// 5. 未登录访问计费接口返回 401
	if recUnauth := doJSONRequest(t, srv, http.MethodGet, "/api/v1/billing/summary", nil); recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth billing summary = %d, want 401", recUnauth.Code)
	}
}

// TestP0SecurityHardening 验证 P0 漏洞修复：组织设置白名单、/preview 鉴权与跨租户隔离、项目 slug 全局唯一。
func TestP0SecurityHardening(t *testing.T) {
	srv := newTestServer(t)
	register := func(email string) []*http.Cookie {
		rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/auth/register", map[string]string{
			"email":        email,
			"password":     "SecurePass123",
			"display_name": "P0 Tester",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("register %s status = %d, body = %s", email, rec.Code, rec.Body.String())
		}
		return rec.Result().Cookies()
	}
	cookiesA := register("p0-a@example.com")
	cookiesB := register("p0-b@example.com")

	// 1) 沙箱隔离级别属于平台配置，租户不得通过组织设置覆盖。
	if rec := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/settings", map[string]any{"sandbox_mode": "local"}, cookiesA...); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch sandbox_mode status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/org/settings", map[string]any{"auto_fix_tests": true}, cookiesA...); rec.Code != http.StatusOK {
		t.Fatalf("patch allowed setting status = %d, want 200; body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSONRequest(t, srv, http.MethodGet, "/api/v1/org/settings", nil, cookiesA...); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "sandbox_mode") {
		t.Fatalf("get org settings should not expose sandbox_mode: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2) /preview/{id} 必须登录，且已登录用户不能访问其他组织的需求预览。
	seedReqID := "01940000-0000-7000-8000-000000000524"
	if rec := doJSONRequest(t, srv, http.MethodGet, "/preview/"+seedReqID+"/", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth preview status = %d, want 401", rec.Code)
	}
	if rec := doJSONRequest(t, srv, http.MethodGet, "/preview/"+seedReqID+"/", nil, cookiesA...); rec.Code != http.StatusNotFound {
		t.Fatalf("cross-org preview status = %d, want 404 placeholder; body = %s", rec.Code, rec.Body.String())
	}

	// 3) 项目 slug 全平台唯一：另一租户使用同名 slug 创建必须被拒绝。
	projectPayload := map[string]any{
		"name":     "Shared Slug Project",
		"slug":     "shared-slug-p0",
		"repo_url": "https://github.com/acme/shared-slug.git",
	}
	if rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/projects", projectPayload, cookiesA...); rec.Code != http.StatusCreated {
		t.Fatalf("create project A status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec := doJSONRequest(t, srv, http.MethodPost, "/api/v1/projects", projectPayload, cookiesB...); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("duplicate slug across orgs status = %d, want 422; body = %s", rec.Code, rec.Body.String())
	}
}

func TestRepoProbeBranchesAndUpdateProjectType(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not available")
	}
	srv := newTestServer(t)
	cookies := loginTestUser(t, srv, "yaoji@acme.dev", "matrix2026")

	// 1. 构造含多分支且默认分支为 develop 的本地 Git 仓库，验证探测返回真实分支列表与默认分支。
	repoDir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
		}
	}
	runGit("init", "-b", "develop")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# demo\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit("add", "README.md")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "init")
	runGit("branch", "release/v1")

	recProbe := doJSONRequest(t, srv, http.MethodPost, "/api/v1/projects/test-repo", map[string]any{
		"repo_url": repoDir,
	}, cookies...)
	if recProbe.Code != http.StatusOK {
		t.Fatalf("test-repo status = %d, body = %s", recProbe.Code, recProbe.Body.String())
	}
	var probeEnv struct {
		Data struct {
			Connected     bool     `json:"connected"`
			DefaultBranch string   `json:"default_branch"`
			Branches      []string `json:"branches"`
			BranchCount   int      `json:"branch_count"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recProbe.Body.Bytes(), &probeEnv); err != nil {
		t.Fatalf("decode probe response: %v", err)
	}
	if !probeEnv.Data.Connected {
		t.Fatalf("expected connected=true, body = %s", recProbe.Body.String())
	}
	if probeEnv.Data.DefaultBranch != "develop" {
		t.Fatalf("default_branch = %q, want %q", probeEnv.Data.DefaultBranch, "develop")
	}
	wantBranches := []string{"develop", "release/v1"}
	if !slices.Equal(probeEnv.Data.Branches, wantBranches) {
		t.Fatalf("branches = %v, want %v", probeEnv.Data.Branches, wantBranches)
	}

	// 2. 分离 HEAD 且多个分支指向同一提交时，无默认分支，应返回空串 default_branch 与完整分支列表。
	runGit("checkout", "--detach", "HEAD")
	recDetached := doJSONRequest(t, srv, http.MethodPost, "/api/v1/projects/test-repo", map[string]any{
		"repo_url": repoDir,
	}, cookies...)
	if recDetached.Code != http.StatusOK {
		t.Fatalf("test-repo detached status = %d, body = %s", recDetached.Code, recDetached.Body.String())
	}
	if err := json.Unmarshal(recDetached.Body.Bytes(), &probeEnv); err != nil {
		t.Fatalf("decode detached probe response: %v", err)
	}
	if probeEnv.Data.DefaultBranch != "" {
		t.Fatalf("detached ambiguous HEAD default_branch = %q, want empty", probeEnv.Data.DefaultBranch)
	}
	if !slices.Equal(probeEnv.Data.Branches, wantBranches) {
		t.Fatalf("detached branches = %v, want %v", probeEnv.Data.Branches, wantBranches)
	}

	// 3. 存量项目更新 project_type 与 default_branch，并拒绝非法 project_type。
	recCreate := doJSONRequest(t, srv, http.MethodPost, "/api/v1/projects", map[string]any{
		"name":           "Legacy App",
		"slug":           "legacy-app-type-test",
		"repo_url":       repoDir,
		"default_branch": "develop",
	}, cookies...)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create project status = %d, body = %s", recCreate.Code, recCreate.Body.String())
	}
	var createEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(recCreate.Body.Bytes(), &createEnv)

	recBadType := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/projects/"+createEnv.Data.ID, map[string]any{
		"project_type": "invalid_kind",
	}, cookies...)
	if recBadType.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch invalid project_type status = %d, want 422; body = %s", recBadType.Code, recBadType.Body.String())
	}

	recPatch := doJSONRequest(t, srv, http.MethodPatch, "/api/v1/projects/"+createEnv.Data.ID, map[string]any{
		"project_type":   "backend",
		"default_branch": "release/v1",
	}, cookies...)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("patch project status = %d, body = %s", recPatch.Code, recPatch.Body.String())
	}
	var patchEnv struct {
		Data struct {
			ProjectType   string `json:"project_type"`
			DefaultBranch string `json:"default_branch"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recPatch.Body.Bytes(), &patchEnv); err != nil {
		t.Fatalf("decode patch response: %v", err)
	}
	if patchEnv.Data.ProjectType != "backend" || patchEnv.Data.DefaultBranch != "release/v1" {
		t.Fatalf("patched project = %+v, want backend / release/v1", patchEnv.Data)
	}
}
