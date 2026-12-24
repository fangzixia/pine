package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/domain"
	"matrix/internal/pipeline"
	"matrix/internal/preview"
	"matrix/internal/store"
	"matrix/web"
)

// TestUIAcceptanceCapture 启动内嵌真实前端产物的控制面服务，构造逼真业务数据并使用 chromedp 采集全量 UI 验收截图。
// 仅在设置环境变量 MATRIX_CAPTURE_UI_DIR 时执行，避免常规单测耗时。
func TestUIAcceptanceCapture(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("MATRIX_CAPTURE_UI_DIR"))
	if outDir == "" {
		t.Skip("set MATRIX_CAPTURE_UI_DIR to run full UI visual capture")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir outDir: %v", err)
	}

	cfg := config.Config{
		Version:           "v1.0.0-ui-verify",
		Slot:              "blue",
		Mode:              "all",
		PreviewBaseDomain: "preview.matrix.local",
		MasterKeyHex:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	cipher, err := crypto.NewCipher(cfg.MasterKeyHex)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	mem := store.NewMemStore(pipeline.NewMockRunner())
	authSvc := auth.NewService(mem, cipher)
	billSvc := billing.NewService(mem)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	srv := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), mem, authSvc, billSvc, px, web.DistFS)
	srv.AttachRuntime(nil, nil, cipher)

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. 注册真实账号并获取会话 Cookie
	regResp := doJSONReq(t, srv, http.MethodPost, "/api/v1/auth/register", "", `{"email":"product@matrix.test","password":"Password123!","display_name":"林清"}`)
	if regResp.Code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", regResp.Code, regResp.Body.String())
	}
	cookies := regResp.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("missing session cookie")
	}
	sessionCookie := cookies[0]
	cookieHeader := sessionCookie.String()

	var regEnv struct {
		Data struct {
			OrganizationID string `json:"organization_id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(regResp.Body.Bytes(), &regEnv)
	orgID := regEnv.Data.OrganizationID

	// 2. 创建零配置全托管项目
	projResp := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookieHeader, `{"name":"客户预约门户","description":"对外客户在线选择时段预约与到店签到","project_type":"web","managed_mode":true,"template_id":"crm"}`)
	if projResp.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", projResp.Code, projResp.Body.String())
	}
	var projEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(projResp.Body.Bytes(), &projEnv)
	projID := projEnv.Data.ID

	// 3. 创建待验收需求（含结构化自测报告、实时静态预览页、验收清单与视觉标注）
	req1Resp := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements", cookieHeader, `{"title":"客户在线预约与时段选择","description":"访客可在页面选择服务项目、日期与时间段并提交预约，提交后展示预约编号。","priority":"P0","criteria":["访客可选择日期与可用时间段并提交预约","表单未填必填项时给出清晰中文提示","桌面端与移动端页面排版清晰无错位"],"start_now":false}`)
	if req1Resp.Code != http.StatusCreated {
		t.Fatalf("create req1 failed: %d %s", req1Resp.Code, req1Resp.Body.String())
	}
	var req1Env struct {
		Data struct {
			Requirement struct {
				ID string `json:"id"`
			} `json:"requirement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(req1Resp.Body.Bytes(), &req1Env)
	req1ID := req1Env.Data.Requirement.ID

	// 挂载真实可交互静态预览页面
	previewDir := t.TempDir()
	previewHTML := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>客户在线预约</title><style>body{margin:0;font-family:-apple-system,BlinkMacSystemFont,"PingFang SC",sans-serif;background:#f8fafc;color:#0f172a;padding:28px}.card{max-width:520px;margin:0 auto;background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:24px;box-shadow:0 8px 24px -12px rgba(15,23,42,.12)}h1{margin:0 0 16px;font-size:20px}.grid{display:grid;grid-template-columns:1fr 1fr;gap:10px;margin-bottom:14px}.slot{padding:10px;border:1px solid #cbd5e1;border-radius:9px;text-align:center;font-size:13px;background:#fff}.slot.on{border-color:#4f46e5;background:#eef2ff;color:#4f46e5;font-weight:600}.btn{width:100%;height:40px;border:none;border-radius:9px;background:#4f46e5;color:#fff;font-weight:600;font-size:14px}</style></head><body><div class="card"><h1>客户到店预约</h1><div class="grid"><div class="slot on">明天 10:00</div><div class="slot">明天 14:00</div><div class="slot">后天 10:00</div><div class="slot">后天 16:00</div></div><button class="btn">确认提交预约</button></div></body></html>`
	_ = os.WriteFile(filepath.Join(previewDir, "index.html"), []byte(previewHTML), 0o644)
	if err := px.RegisterStaticDir(t.Context(), orgID, req1ID, previewDir); err != nil {
		t.Fatalf("RegisterStaticDir: %v", err)
	}

	ctx := context.Background()
	_ = mem.UpdateRequirementRuntime(ctx, orgID, req1ID, domain.StatusReviewing, "a1b2c3d4", "sbx-demo-1")
	_, _ = mem.UpdateRequirementMeta(ctx, orgID, req1ID, map[string]any{
		"business_summary": "已完成客户到店预约页与时段选择交互，桌面端与移动端均已通过无头浏览器实测。",
	})
	det1, _ := mem.GetRequirementDetail(ctx, orgID, req1ID)
	for i := range det1.CheckItems {
		det1.CheckItems[i].AIStatus = "passed"
		det1.CheckItems[i].Evidence = "自动化功能自测与真实浏览器渲染检查均已通过"
	}
	_, _ = mem.UpsertCheckItems(ctx, orgID, req1ID, det1.CheckItems)
	_, _ = mem.SaveTestRun(ctx, domain.TestRun{
		RequirementID: req1ID,
		RunID:         "run-demo-1",
		Attempt:       1,
		Status:        "passed",
		Passed:        3,
		Failed:        0,
		Total:         3,
		DurationMS:    1820,
	})
	_, _ = mem.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
		OrganizationID:  orgID,
		RequirementID:   req1ID,
		RunID:           "run-demo-1",
		SandboxID:       "sbx-demo-1",
		RoundNo:         1,
		GitCommitSHA:    "a1b2c3d4",
		PreviewURL:      "/preview/" + req1ID + "/",
		AIChangeSummary: "- 新增客户到店预约卡片与四个可选时段按钮\n- 选中状态高亮展示，支持一键确认提交预约",
		GateResults: map[string]any{
			"build_ok":         true,
			"test_ok":          true,
			"baseline_ok":      true,
			"business_summary": "全部自动化自测项与真实浏览器渲染体检均已通过，请直接体验并签收。",
			"checks": []map[string]any{
				{"id": "baseline", "title": "核心基线保护检查", "category": "baseline", "status": "passed", "summary": "既有核心功能边界未受影响。", "duration_ms": 12},
				{"id": "build", "title": "应用构建与打包检查", "category": "build", "status": "passed", "summary": "应用已完成构建打包。", "duration_ms": 640, "command": "npm run build", "output": "dist built in 640ms"},
				{"id": "visual_runtime", "title": "真实浏览器打开与渲染体检", "category": "quality", "status": "passed", "summary": "桌面端与移动端均可正常渲染，无前端报错。", "duration_ms": 1168},
			},
		},
		Decision: "pending",
	})
	_, _ = mem.CreatePreviewAnnotation(ctx, domain.PreviewAnnotation{
		OrganizationID: orgID,
		ProjectID:      projID,
		RequirementID:  req1ID,
		ElementLabel:   "确认提交预约按钮",
		Comment:        "希望按钮左侧加上日历小图标",
		Status:         "open",
		CreatedBy:      "product@matrix.test",
	})

	// 创建第二条进行中需求，让工作台与看板数据饱满
	req2Resp := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+projID+"/requirements", cookieHeader, `{"title":"预约记录按日期筛选与导出","description":"支持按预约日期筛选列表并一键导出 Excel。","priority":"P1","start_now":false}`)
	if req2Resp.Code == http.StatusCreated {
		var req2Env struct {
			Data struct {
				Requirement struct {
					ID string `json:"id"`
				} `json:"requirement"`
			} `json:"data"`
		}
		_ = json.Unmarshal(req2Resp.Body.Bytes(), &req2Env)
		_ = mem.UpdateRequirementRuntime(ctx, orgID, req2Env.Data.Requirement.ID, domain.StatusDeveloping, "", "")
	}

	// 创建第二个 CLI 项目与待验收需求，验证 Web 与 CLI 验收台差异化渲染
	cliProjResp := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookieHeader, `{"name":"账单汇总 CLI 工具","description":"批量转换 CSV 账单为中文汇总报表","project_type":"cli","managed_mode":true}`)
	if cliProjResp.Code != http.StatusCreated {
		t.Fatalf("create cli project failed: %d %s", cliProjResp.Code, cliProjResp.Body.String())
	}
	var cliProjEnv struct {
		Data struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	_ = json.Unmarshal(cliProjResp.Body.Bytes(), &cliProjEnv)
	cliProjID := cliProjEnv.Data.ID

	cliReqResp := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+cliProjID+"/requirements", cookieHeader, `{"title":"CSV 账单批量汇总为 Markdown 日报","description":"支持指定目录与输出格式，遇非法文件时输出中文原因并安全退出。","priority":"P1","criteria":["执行命令可准确汇总金额与笔数","运行 --help 展示清晰中文用法","缺少输入目录时返回非零退出码并提示原因"],"start_now":false}`)
	if cliReqResp.Code != http.StatusCreated {
		t.Fatalf("create cli req failed: %d %s", cliReqResp.Code, cliReqResp.Body.String())
	}
	var cliReqEnv struct {
		Data struct {
			Requirement struct {
				ID string `json:"id"`
			} `json:"requirement"`
		} `json:"data"`
	}
	_ = json.Unmarshal(cliReqResp.Body.Bytes(), &cliReqEnv)
	cliReqID := cliReqEnv.Data.Requirement.ID
	_ = mem.UpdateRequirementRuntime(ctx, orgID, cliReqID, domain.StatusReviewing, "c9d8e7f6", "sbx-cli-1")
	_, _ = mem.UpdateRequirementMeta(ctx, orgID, cliReqID, map[string]any{
		"business_summary": "已完成 CSV 账单汇总命令与 --help 帮助文档，全部单测与命令行冒烟测试通过。",
	})
	cliDet, _ := mem.GetRequirementDetail(ctx, orgID, cliReqID)
	for i := range cliDet.CheckItems {
		cliDet.CheckItems[i].AIStatus = "passed"
		cliDet.CheckItems[i].Evidence = "命令行自动冒烟测试与单元测试均已通过"
	}
	_, _ = mem.UpsertCheckItems(ctx, orgID, cliReqID, cliDet.CheckItems)
	_, _ = mem.SaveTestRun(ctx, domain.TestRun{
		RequirementID: cliReqID,
		RunID:         "run-cli-1",
		Attempt:       1,
		Status:        "passed",
		Passed:        3,
		Failed:        0,
		Total:         3,
		DurationMS:    940,
	})
	_, _ = mem.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
		OrganizationID:  orgID,
		RequirementID:   cliReqID,
		RunID:           "run-cli-1",
		SandboxID:       "sbx-cli-1",
		RoundNo:         1,
		GitCommitSHA:    "c9d8e7f6",
		AIChangeSummary: "- 新增 `billconv summarize` 子命令，支持 `--input` 与 `--format markdown|json`\n- 补齐 8 项边界单元测试与完整 `--help` 中文用法说明",
		GateResults: map[string]any{
			"build_ok":         true,
			"test_ok":          true,
			"baseline_ok":      true,
			"project_type":     "cli",
			"business_summary": "构建、单元测试与命令行 --help 运行体检均已通过。",
			"checks": []map[string]any{
				{"id": "baseline", "title": "核心基线保护检查", "category": "baseline", "status": "passed", "summary": "未触碰受保护基线测试。", "duration_ms": 8},
				{"id": "unit_test", "title": "自动化功能自测", "category": "test", "status": "passed", "summary": "8 项账单汇总与异常边界测试全部通过。", "duration_ms": 620, "command": "go test ./..."},
				{"id": "cli_smoke", "title": "命令行运行与帮助说明体检", "category": "quality", "status": "passed", "summary": "命令行工具可正常启动并输出清晰的帮助用法，退出状态正常。", "duration_ms": 312, "command": "go run ./cmd/billconv --help"},
			},
			"cli_verification": []map[string]any{
				{
					"label":       "帮助说明检查 (--help)",
					"command":     "go run ./cmd/billconv --help",
					"exit_code":   0,
					"duration_ms": 312,
					"passed":      true,
					"output":      "账单汇总 CLI 工具 (billconv v1.0)\n\n用法:\n  billconv summarize --input <目录> [--format markdown|json]\n\n常用参数:\n  --input   CSV 账单目录路径（必填）\n  --format  输出格式：markdown（默认）或 json",
				},
			},
		},
		Decision: "pending",
	})

	// 创建后端服务 / 桌面端 / 通用软件三类项目与待验收需求，完成全部 5 种项目形态的差异化 UI 实测
	seedTypedReq := func(projName, projType, reqTitle, bizSum string, gateRes map[string]any) (string, string) {
		pr := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects", cookieHeader, fmt.Sprintf(`{"name":%q,"project_type":%q,"managed_mode":true}`, projName, projType))
		if pr.Code != http.StatusCreated {
			t.Fatalf("create %s project failed: %d %s", projType, pr.Code, pr.Body.String())
		}
		var pe struct {
			Data struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(pr.Body.Bytes(), &pe)
		rr := doJSONReq(t, srv, http.MethodPost, "/api/v1/projects/"+pe.Data.ID+"/requirements", cookieHeader, fmt.Sprintf(`{"title":%q,"description":%q,"priority":"P1","criteria":["核心功能符合预期","异常输入有清晰中文提示"],"start_now":false}`, reqTitle, bizSum))
		if rr.Code != http.StatusCreated {
			t.Fatalf("create %s req failed: %d %s", projType, rr.Code, rr.Body.String())
		}
		var re struct {
			Data struct {
				Requirement struct {
					ID string `json:"id"`
				} `json:"requirement"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rr.Body.Bytes(), &re)
		rid := re.Data.Requirement.ID
		_ = mem.UpdateRequirementRuntime(ctx, orgID, rid, domain.StatusReviewing, "d4e5f6a7", "sbx-"+projType)
		_, _ = mem.UpdateRequirementMeta(ctx, orgID, rid, map[string]any{"business_summary": bizSum})
		det, _ := mem.GetRequirementDetail(ctx, orgID, rid)
		for i := range det.CheckItems {
			det.CheckItems[i].AIStatus = "passed"
			det.CheckItems[i].Evidence = "专项自测校验通过"
		}
		_, _ = mem.UpsertCheckItems(ctx, orgID, rid, det.CheckItems)
		_, _ = mem.SaveTestRun(ctx, domain.TestRun{RequirementID: rid, RunID: "run-" + projType, Attempt: 1, Status: "passed", Passed: 2, Total: 2, DurationMS: 880})
		_, _ = mem.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
			OrganizationID:  orgID,
			RequirementID:   rid,
			RunID:           "run-" + projType,
			SandboxID:       "sbx-" + projType,
			RoundNo:         1,
			GitCommitSHA:    "d4e5f6a7",
			AIChangeSummary: "- " + bizSum,
			GateResults:     gateRes,
			Decision:        "pending",
		})
		return pe.Data.ID, rid
	}

	beProjID, beReqID := seedTypedReq("订单履约接口服务", "backend", "新增订单状态查询与核销回调接口", "已完成 3 个核心业务接口与 12 项接口单测，全部通过。", map[string]any{
		"build_ok": true, "test_ok": true, "baseline_ok": true, "project_type": "backend",
		"business_summary": "后端构建、接口自动化测试与契约扫描全部通过。",
		"checks": []map[string]any{
			{"id": "unit_test", "title": "自动化功能自测", "category": "test", "status": "passed", "summary": "12 项订单与异常边界测试通过。", "duration_ms": 540},
			{"id": "api_smoke", "title": "后端接口契约与服务体检", "category": "quality", "status": "passed", "summary": "已识别 3 个核心接口并全部通过契约校验。", "duration_ms": 110},
		},
		"api_verification": map[string]any{
			"endpoints": []map[string]any{
				{"method": "GET", "path": "/api/v1/orders", "description": "分页查询订单列表", "status_code": 200, "passed": true},
				{"method": "POST", "path": "/api/v1/orders/verify", "description": "订单核销与状态更新", "status_code": 200, "passed": true},
				{"method": "GET", "path": "/api/health", "description": "服务健康探针", "status_code": 200, "passed": true},
			},
		},
	})

	dtProjID, dtReqID := seedTypedReq("门店离线收银桌面端", "desktop", "支持离线扫码录单与小票打印", "已完成 Tauri 桌面端打包与离线存储单测，产出 Windows 与 macOS 安装包。", map[string]any{
		"build_ok": true, "test_ok": true, "baseline_ok": true, "project_type": "desktop",
		"business_summary": "桌面端打包与核心离线业务逻辑自测通过，已检测到安装包产物。",
		"checks": []map[string]any{
			{"id": "build", "title": "应用构建与打包检查", "category": "build", "status": "passed", "summary": "桌面端原生构建打包成功。", "duration_ms": 2100},
			{"id": "desktop_artifact", "title": "桌面端构建产物与安装包体检", "category": "quality", "status": "passed", "summary": "已检测到 2 个平台安装包产物。", "duration_ms": 45},
		},
		"desktop_verification": map[string]any{
			"framework": "Tauri",
			"artifacts": []map[string]any{
				{"name": "StorePOS-1.0.0-setup.exe", "rel_path": "src-tauri/target/release/bundle/nsis/StorePOS-1.0.0-setup.exe", "size_bytes": 8421376, "platform": "Windows"},
				{"name": "StorePOS-1.0.0.dmg", "rel_path": "src-tauri/target/release/bundle/dmg/StorePOS-1.0.0.dmg", "size_bytes": 9185280, "platform": "macOS"},
			},
		},
	})

	genProjID, genReqID := seedTypedReq("合同条款解析引擎", "general", "提取合同金额与履约日期结构化结果", "已完成核心解析模块、使用文档与 15 项边界测试。", map[string]any{
		"build_ok": true, "test_ok": true, "baseline_ok": true, "project_type": "general",
		"business_summary": "构建、测试与文档产物完整性校验全部通过。",
		"checks": []map[string]any{
			{"id": "unit_test", "title": "自动化功能自测", "category": "test", "status": "passed", "summary": "15 项解析与边界测试全部通过。", "duration_ms": 410},
			{"id": "general_deliverable", "title": "通用软件交付物与文档完整性体检", "category": "quality", "status": "passed", "summary": "交付物结构完整，包含 README 与自动化测试文件。", "duration_ms": 22},
		},
		"general_verification": map[string]any{
			"summary": map[string]any{
				"has_readme":      true,
				"test_file_count": 4,
				"doc_files":       []string{"README.md", "docs/usage.md"},
				"output_files":    []string{"dist/contract-parser.js", "dist/contract-parser.d.ts"},
			},
		},
	})

	// 4. 启动无头 Chromium 依次访问并截图验证
	runCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(runCtx, allocOpts...)
	defer allocCancel()
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	var (
		errMu    sync.Mutex
		jsErrors []string
	)
	_ = chromedp.Listen(browserCtx, func(ev any) {
		if ex, ok := ev.(*runtime.EventExceptionThrown); ok && ex.ExceptionDetails != nil {
			msg := strings.TrimSpace(ex.ExceptionDetails.Text)
			if ex.ExceptionDetails.Exception != nil && ex.ExceptionDetails.Exception.Description != "" {
				msg = ex.ExceptionDetails.Exception.Description
			}
			if msg != "" {
				errMu.Lock()
				jsErrors = append(jsErrors, msg)
				errMu.Unlock()
			}
		}
	})

	capture := func(filename, path, theme string) {
		t.Helper()
		fullURL := ts.URL + path
		if err := chromedp.Do(browserCtx,
			chromedp.EmulateViewport(1440, 900),
			chromedp.Navigate(fullURL),
			chromedp.WaitReady("body"),
			chromedp.Sleep(900*time.Millisecond),
		); err != nil {
			t.Fatalf("navigate %s failed: %v", path, err)
		}
		_, _ = chromedp.Run(browserCtx, chromedp.Evaluate[string](fmt.Sprintf(`localStorage.setItem('matrix_theme', %q); document.documentElement.dataset.theme = %q; document.documentElement.dataset.theme`, theme, theme)))
		_ = chromedp.Do(browserCtx, chromedp.Sleep(350*time.Millisecond))
		png, err := chromedp.Run(browserCtx, chromedp.CaptureScreenshot())
		if err != nil {
			t.Fatalf("screenshot %s failed: %v", filename, err)
		}
		dest := filepath.Join(outDir, filename)
		if err := os.WriteFile(dest, png, 0o644); err != nil {
			t.Fatalf("write %s failed: %v", dest, err)
		}
	}

	// 1) 未登录状态截取登录页
	capture("01_auth_light.png", "/auth", "light")

	// 2) 在真实浏览器上下文中调用登录接口写入 HttpOnly 会话 Cookie
	loginStatus, err := chromedp.Run(browserCtx, chromedp.Evaluate[int](`(async () => {
		const r = await fetch('/api/v1/auth/login', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ email: 'product@matrix.test', password: 'Password123!' })
		});
		return r.status;
	})()`, chromedp.EvalAwaitPromise))
	if err != nil || loginStatus != http.StatusOK {
		t.Fatalf("browser login failed: status=%d err=%v", loginStatus, err)
	}

	// 3) 依次截取全量核心业务页面（亮色 + 暗色）
	capture("02_dashboard_light.png", "/dashboard", "light")
	capture("03_dashboard_dark.png", "/dashboard", "dark")
	capture("04_projects_light.png", "/projects", "light")
	capture("05_new_project_light.png", "/projects/new", "light")
	capture("06_requirements_kanban_light.png", "/projects/"+projID+"/requirements", "light")
	capture("07_acceptance_workbench_light.png", "/projects/"+projID+"/requirements/"+req1ID, "light")
	capture("08_acceptance_workbench_dark.png", "/projects/"+projID+"/requirements/"+req1ID, "dark")
	capture("09_project_overview_light.png", "/projects/"+projID+"/overview", "light")
	capture("10_deployments_light.png", "/projects/"+projID+"/deployments", "light")
	capture("11_cli_acceptance_light.png", "/projects/"+cliProjID+"/requirements/"+cliReqID, "light")
	capture("12_cli_acceptance_dark.png", "/projects/"+cliProjID+"/requirements/"+cliReqID, "dark")
	capture("13_backend_acceptance_light.png", "/projects/"+beProjID+"/requirements/"+beReqID, "light")
	capture("14_backend_acceptance_dark.png", "/projects/"+beProjID+"/requirements/"+beReqID, "dark")
	capture("15_desktop_acceptance_light.png", "/projects/"+dtProjID+"/requirements/"+dtReqID, "light")
	capture("16_general_acceptance_light.png", "/projects/"+genProjID+"/requirements/"+genReqID, "light")

	errMu.Lock()
	defer errMu.Unlock()
	if len(jsErrors) > 0 {
		t.Fatalf("detected uncaught frontend JS errors during UI acceptance: %v", jsErrors)
	}
}
