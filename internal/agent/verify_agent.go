// Package agent 提供基于统一 Thin Harness 的独立验收测试智能体（Verify Profile）：
// 与编码构建智能体（Coding Profile）在会话、上下文与工具权限上完全隔离——采用分级验证架构：
// 客观门禁全绿且改动范围可控时，优先执行单轮无工具快速审阅（Tier 1）；存在动态核查疑点、
// 无自动化测试（Unverified）、大改动或核心路径改动时，自动升级为只读沙箱深度核验（Tier 2），
// 严禁写入或修改业务代码，杜绝“自己编码自己测试”与双重重型验收。
package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/builtin"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/sandbox"
	"pine/internal/timeutil"
)

const (
	// quickReviewMaxChangedLines 是触发 Tier 1 单轮快速审阅的净增删行数上限；超出则直接进入 Tier 2 深度核验。
	quickReviewMaxChangedLines = 500
	// verifyDiffMaxRunes 是注入给独立验收智能体的代码 Diff 字符上限，避免超大补丁撑爆上下文。
	verifyDiffMaxRunes = 12000
)

// VerifyRequest 描述一次交由独立验收测试智能体执行的自检请求。
// 注意：刻意不接收 Coding Agent 的会话历史与自述摘要，确保检查完全基于客观需求、代码 Diff 与运行证据。
type VerifyRequest struct {
	ProjectName            string
	ProjectType            string
	RequirementTitle       string
	RequirementDescription string
	StyleSpecMD            string
	AcceptanceCriteria     string
	ChangedFiles           []string
	CodeDiff               string
	CodeDiffTruncated      bool
	ChangedLineCount       int
	HasCorePathChange      bool
	GateFullyVerified      bool
	GateSummary            string
	GateEvidence           string
	ScreenshotPaths        []string
	PreviewServiceURL      string
	SupportsVisualCheck    bool
	Sandbox                sandbox.Provider
	SandboxID              string
	OrganizationID         string
	ProjectID              string
	RequirementID          string
	MemoryIndex            string
	MemoryStore            builtin.MemoryStore
	Engine                 engine.Config
	LLMRequest             llm.ChatRequest
	Timeout                time.Duration
	OnEvent                func(Event)
}

// VerifyReportSummary 表示持久化在验收报告中的独立验收核验摘要（不维护逐条结构化状态）。
type VerifyReportSummary struct {
	Passed             bool     `json:"passed"`
	Status             string   `json:"status,omitempty"` // passed | failed | timed_out | budget_exceeded | error | mock
	Tier               string   `json:"tier,omitempty"`   // quick_review | deep_verify
	Summary            string   `json:"summary"`
	VerificationMethod string   `json:"verification_method"` // unit_test | api_probe | cli_check | web_preview | mixed
	Issues             []string `json:"issues,omitempty"`
}

// VerifyResult 记录独立验收测试智能体的核验总评、自检自修决策信号与热缓存记忆提取快照。
type VerifyResult struct {
	Report             *VerifyReportSummary
	UIReview           *domain.UIReviewReport
	MemoryForkSnapshot *harness.ForkSnapshot // 仅内置 Harness Tier 2 深度核验产出，供独立后台记忆提取代理复用热缓存
	HasFailedChecks    bool
	HasHighVisualIssue bool
	FixInstruction     string
	Rounds             int
	ToolCalls          int
	TokenInput         int64
	TokenOutput        int64
	DurationMS         int64
}

// VerifyAgent 封装独立验收测试智能体（Verify Profile），支持 builtin、codex 与 antigravity 三个平级系统引擎。
type VerifyAgent struct {
	runner  *harness.Runner
	gateway *llm.Gateway
}

// NewVerifyAgent 创建独立验收测试智能体。
func NewVerifyAgent(gw *llm.Gateway) *VerifyAgent {
	return &VerifyAgent{
		runner:  harness.NewRunner(gw),
		gateway: gw,
	}
}

// canTryQuickReview 判断当前请求是否满足 Tier 1 单轮快速审阅条件：
// 客观门禁已实际验证通过、完整 Diff 可内联、未触及核心路径且改动规模可控。
func canTryQuickReview(req VerifyRequest) bool {
	return req.GateFullyVerified &&
		!req.CodeDiffTruncated &&
		!req.HasCorePathChange &&
		strings.TrimSpace(req.CodeDiff) != "" &&
		req.ChangedLineCount <= quickReviewMaxChangedLines
}

// Execute 启动独立只读验证会话，对照需求、验收标准、代码 Diff、客观门禁证据与真实截图完成分级核验。
func (v *VerifyAgent) Execute(ctx context.Context, req VerifyRequest) (*VerifyResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}

	if req.Engine.IsExternal() {
		return v.executeWithExternalEngine(ctx, req)
	}

	// Mock 或未配置真实模型时返回确定性基础结论，保证离线演示与自动化测试稳定。
	if req.LLMRequest.ProviderType == "" || req.LLMRequest.ProviderType == "mock" {
		return buildMockVerifyResult(req, time.Since(start).Milliseconds()), nil
	}

	totalTimeout := req.Timeout
	if totalTimeout <= 0 {
		totalTimeout = 3 * time.Minute
	}
	images := loadVerifyScreenshots(req.ScreenshotPaths, 2)
	res := &VerifyResult{}
	accumulateRun := func(rr *harness.RunResult) {
		if rr == nil {
			return
		}
		res.Rounds += rr.Turns
		res.ToolCalls += rr.ToolCalls
		res.TokenInput += rr.TokenInput
		res.TokenOutput += rr.TokenOutput
	}

	// Tier 1：客观门禁全绿且改动范围可控时，先执行单轮无工具多模态审阅；
	// 信息充分则直接收口（1 轮完成），存在动态行为或边界疑点则携焦点升级至 Tier 2 深度核验。
	deepFocus := ""
	if canTryQuickReview(req) {
		emit(Event{
			Kind: "ai",
			Text: fmt.Sprintf("独立验收测试智能体已启动快速审阅（模型：%s，单轮 Diff + 门禁证据 + 截图审阅）...", req.LLMRequest.Model),
		})
		quickTimeout := min(45*time.Second, totalTimeout/2)
		quickPayload, quickRun, quickErr := v.runQuickReview(ctx, req, images, quickTimeout, emit)
		accumulateRun(quickRun)
		if ctx.Err() != nil {
			res.DurationMS = time.Since(start).Milliseconds()
			return res, ctx.Err()
		}
		if quickPayload != nil && !quickPayload.NeedsDeepVerify {
			res.DurationMS = time.Since(start).Milliseconds()
			populateVerifyResult(res, req, quickPayload, "quick_review")
			return res, nil
		}
		if quickPayload != nil && quickPayload.NeedsDeepVerify {
			deepFocus = strings.TrimSpace(quickPayload.DeepVerifyFocus)
			if deepFocus != "" {
				emit(Event{Kind: "info", Text: "快速审阅识别到需实测核查的焦点，已自动升级为只读沙箱深度核验：" + truncateVerifyRunes(deepFocus, 180)})
			} else {
				emit(Event{Kind: "info", Text: "快速审阅建议进一步沙箱实测，已自动升级为只读沙箱深度核验..."})
			}
		} else {
			if quickErr != nil {
				emit(Event{Kind: "info", Text: "快速审阅未直接得出结论，已自动切换为只读沙箱深度核验..."})
			} else {
				emit(Event{Kind: "info", Text: "快速审阅未提交结构化报告，已自动切换为只读沙箱深度核验..."})
			}
		}
	}

	// Tier 2：多轮只读沙箱深度核验（预留软截止收口窗口与工作区只读防污染守卫，避免 run_command 脏写污染已提交代码）。
	remaining := max(totalTimeout-time.Since(start), 60*time.Second)
	softLead := min(40*time.Second, remaining/4)

	var verifyToolState *builtin.CodingToolState
	if req.Sandbox != nil && strings.TrimSpace(req.SandboxID) != "" {
		verifyToolState = builtin.NewCodingToolState()
	}

	restoreWorkspace := snapshotVerifyWorkspaceGuard(ctx, req.Sandbox, req.SandboxID, verifyToolState)
	defer restoreWorkspace()

	var submitted atomic.Pointer[verifySubmissionPayload]
	verifyLLM := req.LLMRequest
	if strings.TrimSpace(verifyLLM.PromptCacheKey) == "" && strings.TrimSpace(req.RequirementID) != "" {
		verifyLLM.PromptCacheKey = "pine:verify:" + strings.TrimSpace(req.RequirementID)
	}

	sysPrompt := buildVerifySystemPrompt(req)
	emit(Event{
		Kind: "ai",
		Text: fmt.Sprintf("独立验收测试智能体已启动深度核验（模型：%s，只读隔离环境），开始核验需求产出...", verifyLLM.Model),
	})

	runWithImages := func(imgs []llm.ImagePart) (*engine.RunResult, error) {
		userPrompt := buildVerifyUserPrompt(req, len(imgs) > 0, deepFocus)
		return runSystemEngine(ctx, v.gateway, req.Sandbox, req.SandboxID, req.Engine, systemEngineRunOpts{
			ReadOnly: true,
			Timeout:  remaining,
			OnEvent:  emit,
			Builtin: &builtin.RunSpec{
				AgentID:          "verifier",
				LLMRequest:       verifyLLM,
				SystemPrompt:     sysPrompt,
				Messages:         []llm.Message{{Role: "user", Content: userPrompt, Images: imgs}},
				ExcludeTools:     []string{"edit_file", "write_file", "apply_patch"},
				SoftDeadlineLead: softLead,
				MaxTotalTokens:   800_000,
				RequireToolStop:  true,
				ToolState:        verifyToolState,
				RegisterExtraTools: func(reg *harness.Registry, st *builtin.CodingToolState) {
					if req.Sandbox != nil && strings.TrimSpace(req.SandboxID) != "" && strings.EqualFold(strings.TrimSpace(req.ProjectType), "web") {
						builtin.RegisterVisualScreenshotTool(reg, req.Sandbox, req.SandboxID, req.PreviewServiceURL, st)
					}
					registerVerifySubmitTool(reg, &submitted, false)
				},
				MemoryStore:         req.MemoryStore,
				MemoryOrgID:         req.OrganizationID,
				MemoryProjectID:     req.ProjectID,
				MemoryRequirementID: req.RequirementID,
				MemoryReadOnly:      false,
				CanUseTool:          builtin.MainFlowMemoryReadOnlyGate(),
				CaptureMemoryFork:   true,
			},
		})
	}

	accumulateEngineRun := func(rr *engine.RunResult) {
		if rr == nil {
			return
		}
		res.Rounds += rr.Turns
		res.ToolCalls += rr.ToolCalls
		res.TokenInput += rr.TokenInput
		res.TokenOutput += rr.TokenOutput
	}

	runRes, err := runWithImages(images)
	accumulateEngineRun(runRes)
	// 仅在底层明确报告不支持多模态图片且首轮尚未产出工具调用时，降级纯文本重试。
	shouldFallbackText := err != nil &&
		len(images) > 0 &&
		submitted.Load() == nil &&
		ctx.Err() == nil &&
		llm.IsVisionUnsupportedError(err) &&
		(runRes == nil || (runRes.StopReason != "canceled" && runRes.StopReason != "timeout" && runRes.ToolCalls == 0))
	if shouldFallbackText {
		emit(Event{Kind: "info", Text: "当前模型不支持图片输入，已降级为代码与门禁证据核验..."})
		runRes, err = runWithImages(nil)
		accumulateEngineRun(runRes)
	}
	res.DurationMS = time.Since(start).Milliseconds()

	payload := submitted.Load()
	if payload == nil && runRes != nil && strings.TrimSpace(runRes.Output) != "" {
		var fallback verifySubmissionPayload
		if decodeVerifyJSON(runRes.Output, &fallback) == nil {
			payload = &fallback
		}
	}

	if payload == nil {
		if err != nil {
			return res, err
		}
		emit(Event{Kind: "info", Text: "独立验收智能体未提交结构化核验报告，已保留客观门禁结果"})
		return res, nil
	}

	if runRes != nil {
		if meta, ok := runRes.BuiltinMeta.(*builtin.RunMeta); ok && meta != nil && meta.MemoryForkSnapshot != nil {
			res.MemoryForkSnapshot = meta.MemoryForkSnapshot
		}
	}

	populateVerifyResult(res, req, payload, "deep_verify")
	return res, nil
}

// runQuickReview 执行 Tier 1 单轮无工具多模态审阅：仅提供 submit_verification_report 工具，
// 基于完整代码 Diff、客观门禁结果与渲染截图直接判断通过/失败，或给出明确焦点升级至 Tier 2 深度核验。
func (v *VerifyAgent) runQuickReview(
	ctx context.Context,
	req VerifyRequest,
	images []llm.ImagePart,
	timeout time.Duration,
	emit func(Event),
) (*verifySubmissionPayload, *harness.RunResult, error) {
	tools := harness.NewRegistry()
	var submitted atomic.Pointer[verifySubmissionPayload]
	registerVerifySubmitTool(tools, &submitted, true)

	quickLLM := req.LLMRequest
	if strings.TrimSpace(quickLLM.PromptCacheKey) == "" && strings.TrimSpace(req.RequirementID) != "" {
		quickLLM.PromptCacheKey = "pine:verify-quick:" + strings.TrimSpace(req.RequirementID)
	}
	sysPrompt := buildQuickVerifySystemPrompt(req)
	runOnce := func(imgs []llm.ImagePart) (*harness.RunResult, error) {
		userPrompt := buildVerifyUserPrompt(req, len(imgs) > 0, "")
		return v.runner.Run(ctx, harness.RunRequest{
			AgentID:             "verifier",
			ContextWindowTokens: llm.ResolveContextWindowTokens(quickLLM.Model),
			LLMRequest:          quickLLM,
			SystemPrompt:        sysPrompt,
			Messages:            []llm.Message{{Role: "user", Content: userPrompt, Images: imgs}},
			Tools:               tools,
			Timeout:             timeout,
			MaxTotalTokens:      200_000,
			RequireToolStop:     true,
			OnEvent: func(ev harness.Event) {
				emit(Event{
					Kind:          ev.Kind,
					Text:          ev.Text,
					AgentID:       ev.AgentID,
					ParentAgentID: ev.ParentAgentID,
					ToolName:      ev.ToolName,
					Meta:          ev.Meta,
				})
			},
		})
	}

	runRes, err := runOnce(images)
	shouldFallbackText := err != nil &&
		len(images) > 0 &&
		submitted.Load() == nil &&
		ctx.Err() == nil &&
		llm.IsVisionUnsupportedError(err) &&
		(runRes == nil || (runRes.StopReason != "canceled" && runRes.StopReason != "timeout" && runRes.ToolCalls == 0))
	if shouldFallbackText {
		emit(Event{Kind: "info", Text: "当前模型不支持图片输入，快速审阅已降级为纯文本 Diff 与门禁证据审阅..."})
		runRes, err = runOnce(nil)
	}

	payload := submitted.Load()
	if payload == nil && runRes != nil && strings.TrimSpace(runRes.Summary) != "" {
		var fallback verifySubmissionPayload
		if decodeVerifyJSON(runRes.Summary, &fallback) == nil {
			payload = &fallback
		}
	}
	return payload, runRes, err
}

type verifySubmissionPayload struct {
	Passed             bool                   `json:"passed"`
	Summary            string                 `json:"summary"`
	VerificationMethod string                 `json:"verification_method"`
	Issues             []string               `json:"issues,omitempty"`
	UIReview           *domain.UIReviewReport `json:"ui_review,omitempty"`
	NeedsDeepVerify    bool                   `json:"needs_deep_verify,omitempty"`
	DeepVerifyFocus    string                 `json:"deep_verify_focus,omitempty"`
}

func registerVerifySubmitTool(tools *harness.Registry, out *atomic.Pointer[verifySubmissionPayload], allowEscalate bool) {
	props := map[string]any{
		"passed": map[string]any{
			"type":        "boolean",
			"description": "核心功能与验收提示整体是否核验通过",
		},
		"summary": map[string]any{
			"type":        "string",
			"description": "面向业务与研发的简明客观核验总评",
		},
		"verification_method": map[string]any{
			"type":        "string",
			"description": "核验方式：unit_test | api_probe | cli_check | web_preview | mixed",
		},
		"issues": map[string]any{
			"type":        "array",
			"description": "当 passed=false 时列出客观存在、必须退回编码修复的具体缺陷描述；全部通过时留空数组",
			"items":       map[string]any{"type": "string"},
		},
		"ui_review": map[string]any{
			"type":        "object",
			"description": "附带界面渲染截图时填写，否则省略",
			"properties": map[string]any{
				"score":      map[string]any{"type": "integer", "description": "0-100 客观综合评分"},
				"verdict":    map[string]any{"type": "string", "description": "优秀 | 良好 | 存在严重缺陷"},
				"summary":    map[string]any{"type": "string", "description": "视觉与可用性总体结论"},
				"highlights": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"issues": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type":     "object",
						"required": []string{"severity", "area", "title", "suggestion"},
						"properties": map[string]any{
							"severity":   map[string]any{"type": "string", "description": "high | medium | low（high 表示阻断核心使用或严重违背需求/项目规范的缺陷）"},
							"area":       map[string]any{"type": "string", "description": "视觉统一 | 排版与留白 | 交互完整度 | 易用性"},
							"title":      map[string]any{"type": "string"},
							"suggestion": map[string]any{"type": "string"},
						},
					},
				},
			},
		},
	}
	if allowEscalate {
		props["needs_deep_verify"] = map[string]any{
			"type":        "boolean",
			"description": "仅当已提供的 Diff、门禁结果与首屏截图不足以确认动态运行行为或存在必须进入沙箱实测核查的疑点时设为 true；若已有足够证据做出客观判断则设为 false",
		}
		props["deep_verify_focus"] = map[string]any{
			"type":        "string",
			"description": "当 needs_deep_verify=true 时填写需进入只读沙箱重点核查的具体问题焦点",
		}
	}

	tools.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "submit_verification_report",
			Description: "提交独立验收核验的最终总评与客观缺陷（如有）并结束本轮核验。",
			Parameters: map[string]any{
				"type":       "object",
				"required":   []string{"passed", "summary", "verification_method"},
				"properties": props,
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			raw, err := json.Marshal(args)
			if err != nil {
				return harness.ToolResult{Output: "error: 参数序列化失败: " + err.Error(), IsError: true}
			}
			var parsed verifySubmissionPayload
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return harness.ToolResult{Output: "error: 参数结构非法: " + err.Error(), IsError: true}
			}
			if !allowEscalate {
				parsed.NeedsDeepVerify = false
				parsed.DeepVerifyFocus = ""
			}
			if strings.TrimSpace(parsed.Summary) == "" && !parsed.NeedsDeepVerify {
				return harness.ToolResult{Output: "error: summary 不能为空", IsError: true}
			}
			out.Store(&parsed)
			if parsed.NeedsDeepVerify {
				emit(harness.Event{Kind: "info", Text: "快速审阅请求升级为只读沙箱深度核验"})
			} else {
				emit(harness.Event{Kind: "ok", Text: "独立验收智能体已提交核验报告"})
			}
			return harness.ToolResult{
				Output:     "ok: verification report accepted",
				StopLoop:   true,
				StopReason: "tool_stop",
				Summary:    parsed.Summary,
			}
		},
	})
}

func buildQuickVerifySystemPrompt(req VerifyRequest) string {
	var sb strings.Builder
	sb.WriteString(`你是独立于编码实现的质量验收智能体，当前处于「快速审阅（Tier 1）」模式，不负责修改业务代码。

【现实状态】
- 本轮产出的自动化构建/测试门禁已执行通过，下方已提供完整代码变更 Diff、客观门禁摘要与自动采集的首屏渲染截图（如有）。
- 你的核验结论将直接决定本轮产出是交付人工验收台、自动升级为沙箱深度核验，还是退回编码智能体修复（passed=false 或 severity="high" 的视觉缺陷会触发自动回炉修复）。

【期望目标】
- 直接对照需求说明、验收标准提示、真实代码 Diff、客观门禁证据与渲染截图做出客观判断，并调用 submit_verification_report 提交结论。
- 若现有证据已足以做出明确判断（通过或明确存在客观缺陷），直接设置 needs_deep_verify=false 收口，避免无意义的二次探测。
- 仅当静态 Diff 与首屏快照不足以确认关键动态行为、跨模块联动或存在必须进入沙箱实测核查的明确疑点时，才设置 needs_deep_verify=true 并在 deep_verify_focus 中写明待核查焦点。
- 运行时的思考、推理过程与核验结论统一使用中文（代码标识符、路径与命令除外）。`)
	if req.SupportsVisualCheck && strings.TrimSpace(req.StyleSpecMD) != "" {
		sb.WriteString("\n\n【项目设计规范】\n")
		sb.WriteString(truncateVerifyRunes(req.StyleSpecMD, 2500))
	}
	if strings.TrimSpace(req.MemoryIndex) != "" {
		sb.WriteString("\n")
		sb.WriteString(builtin.FormatMemoryPromptSection(req.MemoryIndex))
	}
	return sb.String()
}

func buildVerifySystemPrompt(req VerifyRequest) string {
	var sb strings.Builder
	sb.WriteString(`你是独立于编码实现的质量验收智能体，职责是对项目产出进行客观核验，不负责修改业务代码。

【现实状态】
- 你运行在与编码会话隔离的只读 Linux 容器环境中，已预先提供本轮代码变更 Diff、自动化门禁已执行的客观结果与预览服务状态；如确有必要，可按需读取关联源码、执行补充探测命令或截取关键画面（Docker 沙箱已预装 git、curl、jq、rg、fd、python3、ps/pkill、ss/nc/lsof、unzip/zip 等工具链）。
- 运行器原生支持在单轮内并发执行多个独立的只读工具调用（如同时调用多个 read_file / find_files / grep_search / capture_screenshot），可减少多轮往返。
- 自动化构建/测试门禁刚在进入本阶段前执行完毕，客观结果已在下方给出，无需重复执行已通过的相同测试或重复启动已就绪的预览服务。
- 你的核验结论将直接决定本轮产出是交付真实验收台，还是将客观缺陷退回编码智能体修复（passed=false 或 severity="high" 的视觉缺陷会触发自动回炉修复）。

【期望目标】
- 对照需求说明与验收标准提示，聚焦真实代码改动与客观证据高效核验，在掌握足以支撑结论的事实后立即调用 submit_verification_report 提交清晰、可追溯的核验报告；如附带渲染截图，同时对照项目规范评估界面表现。
- 运行时的思考、推理过程与核验结论统一使用中文（代码标识符、路径与命令除外），便于用户实时理解验收进展。`)
	if req.SupportsVisualCheck && strings.TrimSpace(req.StyleSpecMD) != "" {
		sb.WriteString("\n\n【项目设计规范】\n")
		sb.WriteString(truncateVerifyRunes(req.StyleSpecMD, 2500))
	}
	if req.MemoryStore != nil || strings.TrimSpace(req.MemoryIndex) != "" {
		sb.WriteString("\n")
		sb.WriteString(builtin.FormatMemoryPromptSection(req.MemoryIndex))
	}
	return sb.String()
}

func buildVerifyUserPrompt(req VerifyRequest, hasScreenshots bool, deepFocus string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "项目名称：%s（项目形态：%s）\n", req.ProjectName, req.ProjectType)
	fmt.Fprintf(&sb, "需求标题：%s\n需求说明：\n%s\n\n", req.RequirementTitle, truncateVerifyRunes(req.RequirementDescription, 2000))

	if ac := strings.TrimSpace(req.AcceptanceCriteria); ac != "" {
		fmt.Fprintf(&sb, "【验收标准提示（核验参考）】\n%s\n\n", truncateVerifyRunes(ac, 2500))
	}

	if focus := strings.TrimSpace(deepFocus); focus != "" {
		fmt.Fprintf(&sb, "【初审待核查焦点】\n%s\n\n", truncateVerifyRunes(focus, 1200))
	}

	if len(req.ChangedFiles) > 0 {
		limit := min(len(req.ChangedFiles), 30)
		fmt.Fprintf(&sb, "【本轮变更文件】\n%s\n\n", strings.Join(req.ChangedFiles[:limit], "\n"))
	}

	if diff := strings.TrimSpace(req.CodeDiff); diff != "" {
		sb.WriteString("【本轮代码变更 Diff（已由平台提取，无需重复执行 git diff）】\n")
		sb.WriteString(truncateVerifyRunes(diff, verifyDiffMaxRunes))
		if req.CodeDiffTruncated {
			sb.WriteString("\n（注：Diff 较长已截断，如需查看完整上下文可按路径读取对应文件）")
		}
		sb.WriteString("\n\n")
	}

	if summary := strings.TrimSpace(req.GateSummary); summary != "" {
		fmt.Fprintf(&sb, "【自动化门禁已执行项】\n%s\n\n", truncateVerifyRunes(summary, 2000))
	}

	if strings.TrimSpace(req.GateEvidence) != "" {
		fmt.Fprintf(&sb, "【自动化门禁客观证据】\n%s\n\n", truncateVerifyRunes(req.GateEvidence, 3500))
	} else {
		sb.WriteString("【自动化门禁客观证据】无。\n\n")
	}

	if previewURL := strings.TrimSpace(req.PreviewServiceURL); strings.HasPrefix(strings.ToLower(previewURL), "http") {
		fmt.Fprintf(&sb, "【已就绪的预览服务】当前隔离沙箱内的应用服务已在 %s 启动就绪；如需页面截图可直接调用 capture_screenshot（省略 port 即直连该服务），无需重复启动本地服务。\n\n", previewURL)
	}

	if req.SupportsVisualCheck && hasScreenshots {
		sb.WriteString("【渲染截图】已随消息附带客观门禁自动采集的首屏真实渲染截图（桌面端 1280×800 / 移动端 390×844，为页面初始加载时刻快照）。\n")
	}
	return sb.String()
}

func loadVerifyScreenshots(paths []string, limit int) []llm.ImagePart {
	var imgs []llm.ImagePart
	for _, p := range paths {
		if len(imgs) >= limit {
			break
		}
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) == 0 || len(raw) > 4*1024*1024 {
			continue
		}
		imgs = append(imgs, llm.ImagePart{
			MimeType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(raw),
		})
	}
	return imgs
}

func populateVerifyResult(res *VerifyResult, req VerifyRequest, payload *verifySubmissionPayload, tier string) {
	method := strings.TrimSpace(payload.VerificationMethod)
	if method == "" {
		method = "mixed"
	}

	issues := make([]string, 0, len(payload.Issues))
	for _, iss := range payload.Issues {
		if t := strings.TrimSpace(iss); t != "" {
			issues = append(issues, t)
		}
	}
	if !payload.Passed || len(issues) > 0 {
		res.HasFailedChecks = true
	}
	if strings.TrimSpace(payload.Summary) != "" || len(issues) > 0 {
		passed := payload.Passed && len(issues) == 0
		status := "passed"
		if !passed {
			status = "failed"
		}
		res.Report = &VerifyReportSummary{
			Passed:             passed,
			Status:             status,
			Tier:               tier,
			Summary:            strings.TrimSpace(payload.Summary),
			VerificationMethod: method,
			Issues:             issues,
		}
	}

	var highVisualIssues []domain.UIReviewIssue
	if req.SupportsVisualCheck && payload.UIReview != nil {
		ur := *payload.UIReview
		if ur.Score < 0 {
			ur.Score = 0
		}
		if ur.Score > 100 {
			ur.Score = 100
		}
		if strings.TrimSpace(ur.Verdict) == "" {
			switch {
			case ur.Score >= 85:
				ur.Verdict = "优秀"
			case ur.Score >= 70:
				ur.Verdict = "良好"
			default:
				ur.Verdict = "存在严重缺陷"
			}
		}
		if ur.Highlights == nil {
			ur.Highlights = []string{}
		}
		if ur.Issues == nil {
			ur.Issues = []domain.UIReviewIssue{}
		}
		ur.EvaluatedAt = timeutil.Now()
		for _, iss := range ur.Issues {
			if strings.EqualFold(strings.TrimSpace(iss.Severity), "high") {
				res.HasHighVisualIssue = true
				highVisualIssues = append(highVisualIssues, iss)
			}
		}
		res.UIReview = &ur
	}

	if res.HasFailedChecks || res.HasHighVisualIssue {
		var fixSB strings.Builder
		fixSB.WriteString("独立验收测试智能体在构建自检中发现以下必须修复的缺陷，请直接定位并修复代码后重新自测：\n")
		idx := 1
		for _, iss := range issues {
			fmt.Fprintf(&fixSB, "%d. [核验未通过] %s\n", idx, iss)
			idx++
		}
		if len(issues) == 0 && res.HasFailedChecks && strings.TrimSpace(payload.Summary) != "" {
			fmt.Fprintf(&fixSB, "%d. [核验未通过] %s\n", idx, strings.TrimSpace(payload.Summary))
			idx++
		}
		for _, hi := range highVisualIssues {
			fmt.Fprintf(&fixSB, "%d. [严重视觉缺陷 · %s] %s：%s\n", idx, hi.Area, hi.Title, hi.Suggestion)
			idx++
		}
		res.FixInstruction = strings.TrimSpace(fixSB.String())
	}
}

// buildMockVerifyResult 在未配置真实模型时返回明确的「未核验」结论：禁止伪造通过状态。
func buildMockVerifyResult(_ VerifyRequest, durMS int64) *VerifyResult {
	return &VerifyResult{
		DurationMS: durMS,
		Report: &VerifyReportSummary{
			Passed:             false,
			Status:             "mock",
			Summary:            "当前未配置真实 AI 模型渠道，独立验收智能体未执行核验。",
			VerificationMethod: "mock",
		},
	}
}

func decodeVerifyJSON(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if start := strings.Index(trimmed, "```"); start >= 0 {
		trimmed = trimmed[start+3:]
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			trimmed = trimmed[nl+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
		trimmed = strings.TrimSpace(trimmed)
	}
	l := strings.IndexByte(trimmed, '{')
	r := strings.LastIndexByte(trimmed, '}')
	if l >= 0 && r > l {
		trimmed = trimmed[l : r+1]
	}
	return json.Unmarshal([]byte(trimmed), dst)
}

func truncateVerifyRunes(s string, maxLen int) string {
	rs := []rune(s)
	if len(rs) <= maxLen {
		return s
	}
	return string(rs[:maxLen]) + "..."
}

// snapshotVerifyWorkspaceGuard 在独立验收进入 Tier 2 深度核验前记录沙箱内各 Git 仓库干净基线与既有进程快照，
// 并在验收结束时自动：
// 1）终止核验期间由 VerifyAgent 派生的托管后台任务与新启动的孤立监听/临时进程，防止污染后续复用沙箱；
// 2）回滚核验期间 run_command 意外改动的追踪文件与新产生的未跟踪脏文件，守住只读隔离底线。
func snapshotVerifyWorkspaceGuard(ctx context.Context, sbx sandbox.Provider, sandboxID string, state *builtin.CodingToolState) func() {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return func() {}
	}
	scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	// 探测工作区根及一级子目录中的 Git 仓库，记录验证前已存在的脏路径以免误删编码期既有文件。
	res, err := sbx.Exec(scanCtx, sandboxID, sandbox.ExecCmd{
		Command: `for d in . */; do if [ -d "${d}.git" ]; then echo "===REPO:${d}==="; git -C "$d" status --porcelain 2>/dev/null || true; fi; done`,
		Timeout: 8 * time.Second,
	}, nil)
	var baselineDirty map[string]map[string]string
	if err == nil && res != nil {
		baselineDirty = parseRepoPorcelainPaths(res.Stdout)
	}
	// 快照核验前沙箱中已存在的 PID 集合，避免退出清理时误杀原本运行的预览/业务服务进程。
	baselinePIDs := snapshotSandboxPIDs(scanCtx, sbx, sandboxID)

	return func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cleanCancel()

		// 1. 清理核验期间通过 background=true 登记的托管后台任务。
		state.StopBGTasks(cleanCtx, sbx, sandboxID)

		// 2. 清理核验期间通过 nohup/& 等方式遗留的新增后台监听进程（排除 PID 1 与核验前已存在的进程）。
		if len(baselinePIDs) > 0 {
			afterPIDs := snapshotSandboxPIDs(cleanCtx, sbx, sandboxID)
			var orphanPIDs []string
			for pid := range afterPIDs {
				if pid == "1" {
					continue
				}
				if _, existed := baselinePIDs[pid]; !existed {
					orphanPIDs = append(orphanPIDs, pid)
				}
			}
			if len(orphanPIDs) > 0 {
				// 仅向仍在运行且非当前清理命令自身的残留进程发送温和 SIGTERM。
				_, _ = sbx.Exec(cleanCtx, sandboxID, sandbox.ExecCmd{
					Command: fmt.Sprintf("for p in %s; do [ \"$p\" != \"$$\" ] && [ -d \"/proc/$p\" ] && kill -TERM \"$p\" 2>/dev/null || true; done", strings.Join(orphanPIDs, " ")),
					Timeout: 4 * time.Second,
				}, nil)
			}
		}

		// 3. 回滚核验期间意外写入的 Git 仓库脏文件。
		if len(baselineDirty) == 0 {
			return
		}
		afterRes, aerr := sbx.Exec(cleanCtx, sandboxID, sandbox.ExecCmd{
			Command: `for d in . */; do if [ -d "${d}.git" ]; then echo "===REPO:${d}==="; git -C "$d" status --porcelain 2>/dev/null || true; fi; done`,
			Timeout: 8 * time.Second,
		}, nil)
		if aerr != nil || afterRes == nil {
			return
		}
		afterDirty := parseRepoPorcelainPaths(afterRes.Stdout)
		for repoDir, entries := range afterDirty {
			beforeMap := baselineDirty[repoDir]
			var restoreTracked []string
			var removeUntracked []string
			for relPath, code := range entries {
				if _, existed := beforeMap[relPath]; existed {
					continue
				}
				if code == "??" {
					removeUntracked = append(removeUntracked, relPath)
				} else {
					restoreTracked = append(restoreTracked, relPath)
				}
			}
			if len(restoreTracked) > 0 {
				var qPaths []string
				for _, p := range restoreTracked {
					qPaths = append(qPaths, engine.ShellQuote(p))
				}
				_, _ = sbx.Exec(cleanCtx, sandboxID, sandbox.ExecCmd{
					Command: fmt.Sprintf("git -C %s checkout -- %s", engine.ShellQuote(repoDir), strings.Join(qPaths, " ")),
					Timeout: 5 * time.Second,
				}, nil)
			}
			if len(removeUntracked) > 0 {
				var qPaths []string
				for _, p := range removeUntracked {
					qPaths = append(qPaths, engine.ShellQuote(p))
				}
				_, _ = sbx.Exec(cleanCtx, sandboxID, sandbox.ExecCmd{
					Command: fmt.Sprintf("git -C %s clean -fd -- %s", engine.ShellQuote(repoDir), strings.Join(qPaths, " ")),
					Timeout: 5 * time.Second,
				}, nil)
			}
		}
	}
}

// snapshotSandboxPIDs 采集沙箱内当前监听或后台常驻的进程 PID 集合，供验收结束时精准回收新增残留进程。
func snapshotSandboxPIDs(ctx context.Context, sbx sandbox.Provider, sandboxID string) map[string]struct{} {
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: `for p in /proc/[0-9]*; do pid=${p#/proc/}; [ "$pid" = "$$" ] && continue; [ -r "$p/stat" ] && echo "$pid"; done`,
		Timeout: 4 * time.Second,
	}, nil)
	if err != nil || res == nil {
		return nil
	}
	out := make(map[string]struct{})
	for line := range strings.SplitSeq(res.Stdout, "\n") {
		if pid := strings.TrimSpace(line); pid != "" {
			out[pid] = struct{}{}
		}
	}
	return out
}

func parseRepoPorcelainPaths(raw string) map[string]map[string]string {
	out := make(map[string]map[string]string)
	var curRepo string
	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimRight(line, "\r")
		if strings.HasPrefix(trimmed, "===REPO:") && strings.HasSuffix(trimmed, "===") {
			curRepo = strings.TrimSuffix(strings.TrimPrefix(trimmed, "===REPO:"), "===")
			if _, ok := out[curRepo]; !ok {
				out[curRepo] = make(map[string]string)
			}
			continue
		}
		if curRepo == "" || len(trimmed) < 4 {
			continue
		}
		code := trimmed[:2]
		relPath := strings.TrimSpace(trimmed[3:])
		if _, after, ok := strings.Cut(relPath, " -> "); ok {
			relPath = strings.TrimSpace(after)
		}
		if relPath != "" {
			out[curRepo][relPath] = code
		}
	}
	return out
}

// executeWithExternalEngine 使用与内置 Harness 同级的系统引擎（OpenAI Codex / Google Antigravity）
// 在隔离沙箱中执行只读独立验收核验，并解析结构化验收结论与自检自修信号。
func (v *VerifyAgent) executeWithExternalEngine(ctx context.Context, req VerifyRequest) (*VerifyResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}
	emit(Event{
		Kind: "ai",
		Text: fmt.Sprintf("独立验收核验已启动（系统引擎：%s，只读核验模式）...", req.Engine.DisplayLabel()),
	})

	var sb strings.Builder
	fmt.Fprintf(&sb, "# 独立验收核验任务\n\n")
	fmt.Fprintf(&sb, "- 项目：%s（类型：%s）\n", strings.TrimSpace(req.ProjectName), strings.TrimSpace(req.ProjectType))
	fmt.Fprintf(&sb, "- 需求标题：%s\n", strings.TrimSpace(req.RequirementTitle))
	if req.PreviewServiceURL != "" {
		fmt.Fprintf(&sb, "- 预览服务地址：%s\n", req.PreviewServiceURL)
	}
	if len(req.ChangedFiles) > 0 {
		fmt.Fprintf(&sb, "- 变更文件：%s\n", strings.Join(req.ChangedFiles, ", "))
	}
	sb.WriteString("\n## 需求说明\n\n" + strings.TrimSpace(req.RequirementDescription) + "\n\n")
	if ac := strings.TrimSpace(req.AcceptanceCriteria); ac != "" {
		sb.WriteString("## 验收标准\n\n" + ac + "\n\n")
	}
	if gs := strings.TrimSpace(req.GateSummary); gs != "" {
		sb.WriteString("## 客观门禁摘要\n\n" + gs + "\n\n")
	}
	if ge := strings.TrimSpace(req.GateEvidence); ge != "" {
		sb.WriteString("## 客观门禁证据\n\n" + engine.TruncateText(ge, 4000) + "\n\n")
	}
	if diff := strings.TrimSpace(req.CodeDiff); diff != "" {
		sb.WriteString("## 本轮代码 Diff\n\n```diff\n" + diff + "\n```\n\n")
	}
	sb.WriteString(`【只读验收与输出契约】
1. 严禁修改、创建或删除业务代码文件；可按需读取仓库代码核实关键逻辑。
2. 核验完成后，在回复末尾输出一个合法的 JSON 对象（可使用 ` + "```json" + ` 代码块），字段如下：
{
  "passed": true,
  "summary": "简明中文验收总评",
  "verification_method": "unit_test | api_probe | cli_check | web_preview | mixed",
  "issues": ["仅在发现真实阻塞/未达标项时列出"],
  "fix_instruction": "若 passed 为 false，给出明确可执行的修复方向；通过时留空"
}
`)

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	runRes, err := runSystemEngine(ctx, v.gateway, req.Sandbox, req.SandboxID, req.Engine, systemEngineRunOpts{
		Prompt:   sb.String(),
		ReadOnly: true,
		Timeout:  timeout,
		OnEvent:  req.OnEvent,
	})
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Passed             bool     `json:"passed"`
		Summary            string   `json:"summary"`
		VerificationMethod string   `json:"verification_method"`
		Issues             []string `json:"issues"`
		FixInstruction     string   `json:"fix_instruction"`
	}
	if perr := extractStructuredJSON(runRes.Output, &parsed); perr != nil {
		return nil, fmt.Errorf("%s 未返回有效的结构化验收 JSON: %w", req.Engine.DisplayLabel(), perr)
	}
	method := strings.TrimSpace(parsed.VerificationMethod)
	if method == "" {
		method = "mixed"
	}
	status := "passed"
	if !parsed.Passed {
		status = "failed"
	}
	summary := strings.TrimSpace(parsed.Summary)
	if summary == "" {
		if parsed.Passed {
			summary = "独立验收核验通过。"
		} else {
			summary = "独立验收发现未达标项，需要修复。"
		}
	}
	fixInstr := strings.TrimSpace(parsed.FixInstruction)
	if !parsed.Passed && fixInstr == "" && len(parsed.Issues) > 0 {
		fixInstr = "请修复以下独立验收发现的问题：\n- " + strings.Join(parsed.Issues, "\n- ")
	}
	return &VerifyResult{
		Report: &VerifyReportSummary{
			Passed:             parsed.Passed,
			Status:             status,
			Tier:               "deep_verify",
			Summary:            summary,
			VerificationMethod: method,
			Issues:             parsed.Issues,
		},
		HasFailedChecks: !parsed.Passed,
		FixInstruction:  fixInstr,
		Rounds:          max(1, runRes.Turns),
		ToolCalls:       runRes.ToolCalls,
		TokenInput:      runRes.TokenInput,
		TokenOutput:     runRes.TokenOutput,
		DurationMS:      time.Since(start).Milliseconds(),
	}, nil
}
