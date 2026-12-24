package e2e_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	neturl "net/url"
	"os"
	"strings"
	"testing"
	"time"
)

func baseURL(t *testing.T) string {
	t.Helper()
	u := strings.TrimRight(os.Getenv("MATRIX_E2E_URL"), "/")
	if u == "" {
		t.Skip("未设置 MATRIX_E2E_URL，跳过实机 E2E 集成测试")
	}
	return u
}

func doJSON(t *testing.T, client *http.Client, method, url string, payload any, wantStatus int) map[string]any {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if u, perr := neturl.Parse(url); perr == nil && client.Jar != nil {
		for _, c := range client.Jar.Cookies(u) {
			if c.Name == "matrix_csrf" {
				req.Header.Set("X-CSRF-Token", c.Value)
			}
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantStatus {
		t.Fatalf("%s %s status = %d, want %d; body = %s", method, url, resp.StatusCode, wantStatus, string(raw))
	}
	var out map[string]any
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func TestFullPostgreSQLE2EFlow(t *testing.T) {
	base := baseURL(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 15 * time.Second}

	// 1. 健康检查
	health := doJSON(t, client, http.MethodGet, base+"/api/health", nil, http.StatusOK)
	hData := health["data"].(map[string]any)
	if hData["status"] != "ok" || hData["db"] != "postgres" {
		t.Fatalf("unexpected health: %+v", hData)
	}

	// 2. 未登录访问受保护接口必须返回 401
	unauthClient := &http.Client{Timeout: 5 * time.Second}
	doJSON(t, unauthClient, http.MethodGet, base+"/api/v1/projects", nil, http.StatusUnauthorized)

	// 3. 使用预填演示账号登录并验证 /auth/me
	loginRes := doJSON(t, client, http.MethodPost, base+"/api/v1/auth/login", map[string]string{
		"email":    "yaoji@acme.dev",
		"password": "matrix2026",
	}, http.StatusOK)
	lData := loginRes["data"].(map[string]any)
	if lData["email"] != "yaoji@acme.dev" || lData["organization_id"] == "" {
		t.Fatalf("unexpected login response: %+v", lData)
	}
	doJSON(t, client, http.MethodGet, base+"/api/v1/auth/me", nil, http.StatusOK)

	// 4. 仪表盘
	doJSON(t, client, http.MethodGet, base+"/api/v1/dashboard", nil, http.StatusOK)

	// 5. 创建项目、查询详情与更新配置
	slug := fmt.Sprintf("e2e-app-%d", time.Now().UnixNano()%100000)
	projRes := doJSON(t, client, http.MethodPost, base+"/api/v1/projects", map[string]any{
		"name":        "E2E 自动化测试应用",
		"slug":        slug,
		"description": "由自动化 E2E 测试创建",
		"repo_url":    "https://example.invalid/e2e/repo.git",
		"tech_stack":  []string{"Go 1.27", "Lit 3", "PostgreSQL"},
		"build_cmd":   "",
		"test_cmd":    "",
		"start_cmd":   "",
		"app_port":    8080,
		"health_path": "/api/health",
	}, http.StatusCreated)
	projID := projRes["data"].(map[string]any)["id"].(string)
	if projID == "" {
		t.Fatal("empty created project id")
	}

	doJSON(t, client, http.MethodGet, base+"/api/v1/projects", nil, http.StatusOK)
	pDet := doJSON(t, client, http.MethodGet, base+"/api/v1/projects/"+projID, nil, http.StatusOK)
	pData := pDet["data"].(map[string]any)
	envs := pData["environments"].([]any)
	if len(envs) < 2 {
		t.Fatalf("expected default preview & production environments, got %d", len(envs))
	}
	envID := envs[0].(map[string]any)["id"].(string)

	doJSON(t, client, http.MethodPatch, base+"/api/v1/projects/"+projID, map[string]any{
		"coding_guidelines": "严格遵守 Go 1.27 规范",
	}, http.StatusOK)

	// 6. 添加资源、环境变量与切换部署目标
	doJSON(t, client, http.MethodPost, base+"/api/v1/projects/"+projID+"/resources", map[string]any{
		"resource_type":  "database",
		"name":           "E2E Postgres",
		"engine":         "postgres",
		"env_inject_key": "DATABASE_URL",
	}, http.StatusCreated)
	doJSON(t, client, http.MethodPost, base+"/api/v1/projects/"+projID+"/env-vars", map[string]any{
		"key":       "APP_MODE",
		"value":     "e2e",
		"is_secret": false,
	}, http.StatusCreated)
	doJSON(t, client, http.MethodPut, base+"/api/v1/projects/"+projID+"/deploy-target", map[string]any{
		"provider": "docker_local",
	}, http.StatusOK)

	// 7. 创建需求并立即启动 Worker 真实异步研发 + 测试闭环
	reqRes := doJSON(t, client, http.MethodPost, base+"/api/v1/projects/"+projID+"/requirements", map[string]any{
		"title":       "E2E 自动研发闭环需求",
		"description": "验证 PG 模式下 Worker 真实流转",
		"priority":    "P1",
		"criteria":    []string{"构建通过", "预览可用"},
		"start_now":   true,
	}, http.StatusCreated)
	reqID := reqRes["data"].(map[string]any)["requirement"].(map[string]any)["id"].(string)

	// 轮询等待 Worker 完成 develop -> testing -> reviewing
	var reqDetail map[string]any
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		rd := doJSON(t, client, http.MethodGet, base+"/api/v1/requirements/"+reqID, nil, http.StatusOK)
		reqDetail = rd["data"].(map[string]any)
		status := reqDetail["requirement"].(map[string]any)["status"].(string)
		if status == "reviewing" {
			break
		}
		if status == "failed" {
			t.Fatalf("requirement transitioned to failed: %+v", reqDetail)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if reqDetail["requirement"].(map[string]any)["status"] != "reviewing" {
		t.Fatalf("timed out waiting for reviewing status, got %+v", reqDetail["requirement"])
	}

	// 8. 核对 AI 独立自检已产出验收条目 -> 通过验收 -> 触发部署
	checkItems := reqDetail["check_items"].([]any)
	if len(checkItems) < 2 {
		t.Fatalf("expected 2 check items, got %d", len(checkItems))
	}

	doJSON(t, client, http.MethodPost, base+"/api/v1/requirements/"+reqID+"/transition", map[string]any{
		"target_status": "accepted",
		"note":          "E2E 自动验收通过",
	}, http.StatusOK)

	depRes := doJSON(t, client, http.MethodPost, base+"/api/v1/projects/"+projID+"/deployments", map[string]any{
		"environment_id":  envID,
		"version_tag":     "v1.0.0-e2e",
		"requirement_ids": []string{reqID},
	}, http.StatusCreated)
	if depRes["data"].(map[string]any)["id"] == "" {
		t.Fatal("expected deployment id")
	}

	// 9. 任务队列与日志查询
	jobsRes := doJSON(t, client, http.MethodGet, base+"/api/v1/jobs", nil, http.StatusOK)
	jobs := jobsRes["data"].([]any)
	if len(jobs) == 0 {
		t.Fatal("expected at least 1 job")
	}
	jobID := jobs[0].(map[string]any)["id"].(string)
	doJSON(t, client, http.MethodGet, base+"/api/v1/jobs/"+jobID+"?since=0", nil, http.StatusOK)

	// 10. 组织设置、密钥库、BYOK 模型渠道、成员、账本、充值、AI 助手
	doJSON(t, client, http.MethodGet, base+"/api/v1/org/settings", nil, http.StatusOK)
	doJSON(t, client, http.MethodPatch, base+"/api/v1/org/settings", map[string]any{
		"ai_engine": "builtin",
	}, http.StatusOK)
	// 沙箱隔离级别属于平台部署配置，租户设置接口必须拒绝覆盖 sandbox_mode。
	doJSON(t, client, http.MethodPatch, base+"/api/v1/org/settings", map[string]any{
		"sandbox_mode": "local",
	}, http.StatusUnprocessableEntity)

	doJSON(t, client, http.MethodPost, base+"/api/v1/org/secrets", map[string]any{
		"scope": "org",
		"name":  fmt.Sprintf("E2E_SECRET_%d", time.Now().UnixNano()%100000),
		"value": "super-secret-val",
	}, http.StatusCreated)
	doJSON(t, client, http.MethodGet, base+"/api/v1/org/secrets", nil, http.StatusOK)

	llmRes := doJSON(t, client, http.MethodPost, base+"/api/v1/org/llm-providers", map[string]any{
		"provider_type": "openai_compat",
		"display_name":  fmt.Sprintf("E2E OpenAI %d", time.Now().UnixNano()%100000),
		"base_url":      "https://api.openai.com/v1",
		"default_model": "gpt-4.1",
		"api_key":       "sk-e2e-test-key",
		"is_default":    false,
	}, http.StatusCreated)
	llmID := llmRes["data"].(map[string]any)["id"].(string)
	doJSON(t, client, http.MethodGet, base+"/api/v1/org/llm-providers", nil, http.StatusOK)
	doJSON(t, client, http.MethodDelete, base+"/api/v1/org/llm-providers/"+llmID, nil, http.StatusOK)

	doJSON(t, client, http.MethodGet, base+"/api/v1/org/members", nil, http.StatusOK)
	// Plan + Usage：套餐目录、用量汇总与套餐切换契约（旧 Credits 充值入口已下线）。
	doJSON(t, client, http.MethodGet, base+"/api/v1/billing/plans", nil, http.StatusOK)
	billRes := doJSON(t, client, http.MethodGet, base+"/api/v1/billing/summary", nil, http.StatusOK)
	if summary, ok := billRes["data"].(map[string]any); !ok || summary["included_micros"] == nil {
		t.Fatalf("billing summary unexpected payload: %+v", billRes)
	}
	doJSON(t, client, http.MethodPatch, base+"/api/v1/billing/subscription", map[string]any{"plan_code": "team"}, http.StatusOK)
	doJSON(t, client, http.MethodGet, base+"/api/v1/org/ledger", nil, http.StatusOK)
	doJSON(t, client, http.MethodPost, base+"/api/v1/ai/assist", map[string]any{"prompt": "列出验收要点", "project_id": projID}, http.StatusOK)

	// 11. 前端 SPA 路由校验
	for _, route := range []string{"/", "/dashboard", "/projects", "/settings", "/dev/components"} {
		resp, err := client.Get(base + route)
		if err != nil {
			t.Fatalf("GET %s failed: %v", route, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), "<mx-app>") {
			t.Fatalf("SPA route %s unexpected status=%d", route, resp.StatusCode)
		}
	}
}
