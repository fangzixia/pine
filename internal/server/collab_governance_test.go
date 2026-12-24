package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/domain"
	"matrix/internal/preview"
	"matrix/internal/store"
)

func newCollabGovernanceTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	mem := store.NewMemStore(nil)
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	authSvc := auth.NewService(mem, cipher)
	billSvc := billing.NewService(mem)
	px := preview.NewProxy(cipher, "preview.local")
	srv := New(config.Config{Mode: "dev"}, slog.New(slog.NewTextHandler(io.Discard, nil)), mem, authSvc, billSvc, px, nil)
	srv.AttachRuntime(nil, nil, cipher)

	// 注册一个 owner 账号并拿到 session cookie。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(`{"email":"owner@roadmap.test","password":"password123","display_name":"Owner"}`))
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie")
	}
	return srv, cookies[0].String()
}

func doJSONReq(t *testing.T, srv *Server, method, path, cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
		if method != http.MethodGet && method != http.MethodHead {
			for part := range strings.SplitSeq(cookie, ";") {
				kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
				if len(kv) == 2 && kv[0] == auth.SessionCookieName && kv[1] != "" {
					req.Header.Set(auth.CSRFHeaderName, auth.CSRFForSession(kv[1]))
					break
				}
			}
		}
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func TestCollabGovernanceAndPREndToEnd(t *testing.T) {
	srv, cookie := newCollabGovernanceTestServer(t)

	// 1. P0.1 获取内置模板 & 零配置全托管创建项目
	rec := doJSONReq(t, srv, http.MethodGet, "/api/v1/project-templates", cookie, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "crm") {
		t.Fatalf("list templates failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie, `{"name":"托管CRM","description":"客户跟进看板","managed_mode":true,"template_id":"crm"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create managed project failed: %d %s", rec.Code, rec.Body.String())
	}
	var projEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projEnv)
	projID := projEnv.Data.ID
	if projID == "" {
		t.Fatalf("expected project id")
	}

	// 2. P0.2 创建需求 -> 上传附件 -> AI 需求澄清 -> 确认 PRD
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements", cookie, `{"title":"客户线索列表","description":"支持按阶段筛选客户"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	var reqEnv struct {
		Data struct {
			Requirement struct {
				ID string `json:"id"`
			} `json:"requirement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqEnv)
	reqID := reqEnv.Data.Requirement.ID

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/attachments", cookie, `{"name":"mockup.png","mime_type":"image/png","kind":"image","size_bytes":128,"extracted_text":"首页布局"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload attachment failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/clarify", cookie, `{"answers":"面向内部销售团队"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "clarified_prd") {
		t.Fatalf("clarify requirement failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/confirm-prd", cookie, `{"clarified_prd":"## 目标\nCRM线索管理","criteria":["支持筛选"],"start_develop":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm prd failed: %d %s", rec.Code, rec.Body.String())
	}

	// 3. P0.3 可视化预览标注 & 免登录外部预览分享链接
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/annotations", cookie, `{"selector":"#submit-btn","element_label":"提交按钮","pos_x":42,"pos_y":68,"comment":"把按钮颜色改为靛蓝"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create annotation failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/share-links", cookie, `{"requirement_id":"`+reqID+`","label":"客户体验版","expires_hours":24}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create share link failed: %d %s", rec.Code, rec.Body.String())
	}
	var shareEnv struct {
		Data struct {
			ShareURL string `json:"share_url"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &shareEnv)
	// 免登录直接访问 /share/{token}
	pubRec := doJSONReq(t, srv, http.MethodGet, shareEnv.Data.ShareURL, "", "")
	if pubRec.Code != http.StatusOK {
		t.Fatalf("public share preview failed: %d %s", pubRec.Code, pubRec.Body.String())
	}

	// 4. P0.4 异步通知与外部渠道配置
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/org/notification-channels", cookie, `{"channel_type":"feishu","name":"产研群","webhook_url":"https://open.feishu.cn/open-apis/bot/v2/hook/demo"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create notification channel failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONReq(t, srv, http.MethodGet, "/api/v1/notifications", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list notifications failed: %d", rec.Code)
	}

	// 5. P1.5 项目长期记忆与设计规范
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/memories", cookie, `{"category":"design_system","title":"品牌主色","content":"统一使用靛蓝 #4F46E5"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project memory failed: %d %s", rec.Code, rec.Body.String())
	}

	// 6. P1.6 自定义域名、运行日志、AI 诊断与源码 ZIP 导出
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/domains", cookie, `{"hostname":"crm.demo.local","tls_mode":"auto_https"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "caddy_snippet") {
		t.Fatalf("create domain failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/diagnose", cookie, `{"error_log":"panic: nil pointer dereference","create_requirement":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "diagnosis") {
		t.Fatalf("diagnose failed: %d %s", rec.Code, rec.Body.String())
	}
	zipRec := doJSONReq(t, srv, http.MethodGet, "/api/v1/projects/"+projID+"/export.zip", cookie, "")
	if zipRec.Code != http.StatusOK || !bytes.HasPrefix(zipRec.Body.Bytes(), []byte("PK")) {
		t.Fatalf("export zip failed: %d len=%d", zipRec.Code, zipRec.Body.Len())
	}

	// 7. P1.7 团队邀请、审计日志与 RBAC
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/org/invitations", cookie, `{"email":"pm@roadmap.test","role":"member"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create invitation failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = doJSONReq(t, srv, http.MethodGet, "/api/v1/org/audit-logs", cookie, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "member.invite") {
		t.Fatalf("audit logs missing expected action: %d %s", rec.Code, rec.Body.String())
	}

	// 8. P2.9 基于官方 go-sdk 的真实 Streamable HTTP MCP Server 握手、Tools & Resources 发现及凭证加密验证
	sdkSrv := sdkmcp.NewServer(&sdkmcp.Implementation{Name: "figma-test-mcp", Version: "1.0.0"}, nil)
	sdkSrv.AddTool(&sdkmcp.Tool{
		Name:        "get_figma_frame",
		Description: "读取 Figma 设计稿节点",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"file_key": map[string]any{"type": "string"}}},
	}, func(_ context.Context, _ *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
		return &sdkmcp.CallToolResult{
			Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: "frame: HeroSection"}},
		}, nil
	})
	sdkSrv.AddResource(&sdkmcp.Resource{
		URI:         "figma://design/tokens",
		Name:        "Design Tokens",
		Description: "品牌色板与字体规范",
		MIMEType:    "application/json",
	}, func(_ context.Context, _ *sdkmcp.ReadResourceRequest) (*sdkmcp.ReadResourceResult, error) {
		return &sdkmcp.ReadResourceResult{
			Contents: []*sdkmcp.ResourceContents{{URI: "figma://design/tokens", MIMEType: "application/json", Text: `{"primary":"#4F46E5"}`}},
		}, nil
	})

	var gotAuth string
	streamHandler := sdkmcp.NewStreamableHTTPHandler(func(_ *http.Request) *sdkmcp.Server { return sdkSrv }, nil)
	mockMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		streamHandler.ServeHTTP(w, r)
	}))
	defer mockMCP.Close()

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/mcp-servers", cookie, `{"name":"Figma","transport":"streamable_http","endpoint_url":"`+mockMCP.URL+`","auth_header":"Bearer super-secret-token"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mcp server failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-token") {
		t.Fatalf("MCP auth_header must not leak in plaintext response")
	}
	var mcpEnv struct {
		Data struct {
			ID        string `json:"id"`
			HasSecret bool   `json:"has_secret"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &mcpEnv)
	if !mcpEnv.Data.HasSecret {
		t.Fatalf("expected has_secret=true")
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/mcp-servers/"+mcpEnv.Data.ID+"/discover", cookie, `{}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "get_figma_frame") || !strings.Contains(rec.Body.String(), "figma://design/tokens") {
		t.Fatalf("discover official go-sdk mcp capabilities failed: %d %s", rec.Code, rec.Body.String())
	}
	if gotAuth != "Bearer super-secret-token" {
		t.Fatalf("expected decrypted Authorization header to be sent, got %q", gotAuth)
	}
}

func TestRequirementAlignmentAndRetestFlow(t *testing.T) {
	srv, cookie := newCollabGovernanceTestServer(t)

	// 1. 创建零配置全托管项目
	rec := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie, `{"name":"客户预约小程序","managed_mode":true,"template_id":"crm"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", rec.Code, rec.Body.String())
	}
	var projEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projEnv)
	projID := projEnv.Data.ID

	// 2. 首次需求对齐澄清：简短描述应返回产品维度选择题（而非直接跳过或询问技术参数）
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements/clarify-draft", cookie, `{"title":"客户在线预约","description":"做一个预约页面"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clarify-draft round 1 failed: %d %s", rec.Code, rec.Body.String())
	}
	var round1 struct {
		Data struct {
			Ready     bool `json:"ready"`
			Questions []struct {
				ID      string   `json:"id"`
				Options []string `json:"options"`
			} `json:"questions"`
			SuggestedCriteria []string `json:"suggested_criteria"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &round1)
	if round1.Data.Ready || len(round1.Data.Questions) == 0 {
		t.Fatalf("expected product-dimension clarifying questions for brief input, got %+v", round1.Data)
	}
	if len(round1.Data.SuggestedCriteria) == 0 {
		t.Fatalf("expected suggested business acceptance criteria")
	}

	// 3. 携带用户产品选择进行第二轮细化：应收敛为 ready=true 并融入确认细节
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements/clarify-draft", cookie, `{"title":"客户在线预约","description":"做一个预约页面","previous_answers":{"q_audience":"外部客户或访客直接使用"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("clarify-draft round 2 failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "外部客户或访客直接使用") {
		t.Fatalf("expected refined description to incorporate user answers, got %s", rec.Body.String())
	}

	// 4. 创建需求并验证一键重新运行自测接口
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements", cookie, `{"title":"客户在线预约","description":"外部客户可在线选择时间段提交预约","priority":"P1","start_now":false}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	var reqEnv struct {
		Data struct {
			Requirement struct {
				ID string `json:"id"`
			} `json:"requirement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqEnv)
	reqID := reqEnv.Data.Requirement.ID

	// 确认 PRD 与 AI 生成的验收标准，并验证一键重新运行自测接口
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/confirm-prd", cookie, `{"clarified_prd":"访客可在线选择日期与时段提交预约","criteria":["访客可以选择日期与时段并提交预约","提交成功后页面给出清晰的预约编号"],"start_develop":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm prd failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/requirements/"+reqID+"/retest", cookie, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("retest requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"status":"testing"`) {
		t.Fatalf("expected status=testing in retest response, got %s", rec.Body.String())
	}
}

// TestCreateShareLinkValidatesSandboxOwnership 验证创建分享链接时校验需求/沙箱归属当前组织与项目，
// 拒绝跨租户或伪造沙箱的保活请求，同时保留无沙箱及需求 ID 作为沙箱键的历史兼容行为。
func TestCreateShareLinkValidatesSandboxOwnership(t *testing.T) {
	t.Setenv("MATRIX_DATA_DIR", t.TempDir())
	srv, cookie := newCollabGovernanceTestServer(t)
	ctx := t.Context()

	rec := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookie, `{"name":"分享归属校验","description":"校验分享链接沙箱归属","managed_mode":true,"template_id":"blank"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", rec.Code, rec.Body.String())
	}
	var projEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projEnv)
	projID := projEnv.Data.ID
	if projID == "" {
		t.Fatal("expected project id")
	}

	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements", cookie, `{"title":"分享归属校验需求","description":"校验沙箱归属"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create requirement failed: %d %s", rec.Code, rec.Body.String())
	}
	var reqEnv struct {
		Data struct {
			Requirement struct {
				ID             string `json:"id"`
				OrganizationID string `json:"organization_id"`
			} `json:"requirement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &reqEnv)
	reqID := reqEnv.Data.Requirement.ID
	orgID := reqEnv.Data.Requirement.OrganizationID
	if reqID == "" || orgID == "" {
		t.Fatalf("expected requirement id and organization id, got req=%q org=%q", reqID, orgID)
	}

	// 伪造/不属于当前需求的沙箱必须被拒绝，且不生成分享链接。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/share-links", cookie, `{"requirement_id":"`+reqID+`","sandbox_id":"sbx-foreign-999","label":"伪造沙箱","expires_hours":24}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "SANDBOX_NOT_OWNED") {
		t.Fatalf("foreign sandbox share link should be rejected with 403 SANDBOX_NOT_OWNED: %d %s", rec.Code, rec.Body.String())
	}

	// 不存在的需求 ID 返回 NotFound，不得跨租户查询或建链。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/share-links", cookie, `{"requirement_id":"req-not-exist","sandbox_id":"sbx-foreign-999","label":"不存在需求","expires_hours":24}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing requirement should return 404: %d %s", rec.Code, rec.Body.String())
	}

	// 历史兼容：未提供活跃沙箱时前端以需求 ID 作为沙箱路由键，应允许创建。
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/share-links", cookie, `{"requirement_id":"`+reqID+`","sandbox_id":"`+reqID+`","label":"兼容沙箱键","expires_hours":24}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("requirement-id fallback sandbox key should be accepted: %d %s", rec.Code, rec.Body.String())
	}

	// 当前需求真实运行过的沙箱（由需求运行态记录归属）允许保活并创建分享链接。
	if err := srv.repo.UpdateRequirementRuntime(ctx, orgID, reqID, domain.StatusTesting, "", "sbx-owned-1"); err != nil {
		t.Fatalf("UpdateRequirementRuntime() error = %v", err)
	}
	rec = doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/share-links", cookie, `{"requirement_id":"`+reqID+`","sandbox_id":"sbx-owned-1","label":"真实沙箱","expires_hours":24}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("owned sandbox share link should be accepted: %d %s", rec.Code, rec.Body.String())
	}
}
