// Package agent 提供基于统一 Thin Harness 的独立验收测试智能体（Verify Profile）：
// 与编码构建智能体（Coding Profile）在会话、上下文与工具权限上完全隔离——仅授予只读代码浏览、
// 沙箱测试探测命令与真实截图多模态审查权限，严禁写入或修改业务代码，杜绝“自己编码自己测试”。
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

	"matrix/internal/agent/harness"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
)

// VerifyRequest 描述一次交由独立验收测试智能体执行的自检请求。
// 注意：刻意不接收 Coding Agent 的会话历史与自述摘要，确保检查完全基于客观需求、代码与运行证据。
type VerifyRequest struct {
	ProjectName            string
	ProjectType            string
	RequirementTitle       string
	RequirementDescription string
	StyleSpecMD            string
	CheckItems             []domain.AcceptanceCheckItem
	ChangedFiles           []string
	GateEvidence           string
	ScreenshotPaths        []string
	SupportsVisualCheck    bool
	Sandbox                sandbox.Provider
	SandboxID              string
	LLMRequest             llm.ChatRequest
	Timeout                time.Duration
	BudgetGuard            harness.BudgetGuard
	OnEvent                func(Event)
}

// VerifyCriteriaItem 表示独立验收智能体对单条验收标准的客观核验结论。
type VerifyCriteriaItem struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	AIStatus string `json:"ai_status"` // passed | failed | needs_review
	Evidence string `json:"evidence"`
}

// VerifyCriteriaReport 表示持久化在验收报告中的逐条验收核验摘要。
type VerifyCriteriaReport struct {
	Summary            string               `json:"summary"`
	VerificationMethod string               `json:"verification_method"` // unit_test | api_probe | cli_check | web_preview | mixed
	Items              []VerifyCriteriaItem `json:"items"`
}

// VerifyResult 记录独立验收测试智能体的结构化检查结果与自检自修决策信号。
type VerifyResult struct {
	CriteriaReport     *VerifyCriteriaReport
	UIReview           *domain.UIReviewReport
	HasFailedCriteria  bool
	HasHighVisualIssue bool
	FixInstruction     string
	Rounds             int
	ToolCalls          int
	TokenInput         int64
	TokenOutput        int64
	DurationMS         int64
}

// VerifyAgent 封装运行在统一 Thin Harness 上的独立验收测试智能体（Verify Profile）。
type VerifyAgent struct {
	runner *harness.Runner
}

// NewVerifyAgent 创建独立验收测试智能体。
func NewVerifyAgent(gw *llm.Gateway) *VerifyAgent {
	return &VerifyAgent{
		runner: harness.NewRunner(gw),
	}
}

// Execute 启动独立只读验证会话，对照需求、验收标准、客观门禁证据与真实截图完成核验。
func (v *VerifyAgent) Execute(ctx context.Context, req VerifyRequest) (*VerifyResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}

	// Mock 或未配置真实模型时返回确定性基础结论，保证离线演示与自动化测试稳定。
	if req.LLMRequest.ProviderType == "" || req.LLMRequest.ProviderType == "mock" {
		return buildMockVerifyResult(req, time.Since(start).Milliseconds()), nil
	}

	tools := harness.NewRegistry()
	if req.Sandbox != nil && strings.TrimSpace(req.SandboxID) != "" {
		// 角色职责隔离：移除文件写入工具，保留代码读取与命令执行能力供智能体自主验证。
		baseTools := buildCodingToolRegistry(req.Sandbox, req.SandboxID, newCodingToolState())
		tools = baseTools.CloneExcluding("edit_file", "write_file")
	}

	var submitted atomic.Pointer[verifySubmissionPayload]
	registerVerifySubmitTool(tools, &submitted)

	sysPrompt := buildVerifySystemPrompt(req)
	images := loadVerifyScreenshots(req.ScreenshotPaths, 2)

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}

	emit(Event{
		Kind: "ai",
		Text: fmt.Sprintf("独立验收测试智能体已启动（模型：%s，只读隔离环境），开始核验需求产出...", req.LLMRequest.Model),
	})

	runWithImages := func(imgs []llm.ImagePart) (*harness.RunResult, error) {
		userPrompt := buildVerifyUserPrompt(req, len(imgs) > 0)
		return v.runner.Run(ctx, harness.RunRequest{
			AgentID:      "verifier",
			LLMRequest:   req.LLMRequest,
			SystemPrompt: sysPrompt,
			Messages: []llm.Message{
				{Role: "user", Content: userPrompt, Images: imgs},
			},
			Tools:       tools,
			Timeout:     timeout,
			BudgetGuard: req.BudgetGuard,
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

	runRes, err := runWithImages(images)
	accumulateRun(runRes)
	// 仅在上下文未取消、非预算超限且首轮尚未产出工具调用时，判定为模型不支持多模态图片并降级纯文本重试。
	shouldFallbackText := err != nil &&
		len(images) > 0 &&
		submitted.Load() == nil &&
		ctx.Err() == nil &&
		(runRes == nil || (runRes.StopReason != "budget_exceeded" && runRes.StopReason != "canceled" && runRes.ToolCalls == 0))
	if shouldFallbackText {
		emit(Event{Kind: "info", Text: "当前模型不支持图片输入，已降级为代码与门禁证据核验..."})
		runRes, err = runWithImages(nil)
		accumulateRun(runRes)
	}
	res.DurationMS = time.Since(start).Milliseconds()

	payload := submitted.Load()
	if payload == nil && runRes != nil && strings.TrimSpace(runRes.Summary) != "" {
		var fallback verifySubmissionPayload
		if decodeVerifyJSON(runRes.Summary, &fallback) == nil {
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

	populateVerifyResult(res, req, payload)
	return res, nil
}

type verifySubmissionPayload struct {
	Summary            string                 `json:"summary"`
	VerificationMethod string                 `json:"verification_method"`
	CriteriaItems      []VerifyCriteriaItem   `json:"criteria_items"`
	UIReview           *domain.UIReviewReport `json:"ui_review,omitempty"`
}

func registerVerifySubmitTool(tools *harness.Registry, out *atomic.Pointer[verifySubmissionPayload]) {
	tools.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "submit_verification_report",
			Description: "提交独立验收核验的结构化最终结论并结束本轮核验。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"summary", "verification_method"},
				"properties": map[string]any{
					"summary": map[string]any{
						"type":        "string",
						"description": "面向业务与研发的简明客观核验总评",
					},
					"verification_method": map[string]any{
						"type":        "string",
						"description": "核验方式：unit_test | api_probe | cli_check | web_preview | mixed",
					},
					"criteria_items": map[string]any{
						"type":        "array",
						"description": "逐条验收标准的核验结论（无验收标准时为空数组）",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"id", "ai_status", "evidence"},
							"properties": map[string]any{
								"id":        map[string]any{"type": "string", "description": "验收标准 id"},
								"title":     map[string]any{"type": "string", "description": "验收标准描述"},
								"ai_status": map[string]any{"type": "string", "description": "passed | failed | needs_review"},
								"evidence":  map[string]any{"type": "string", "description": "支撑该结论的客观事实依据"},
							},
						},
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
				},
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
			if strings.TrimSpace(parsed.Summary) == "" {
				return harness.ToolResult{Output: "error: summary 不能为空", IsError: true}
			}
			out.Store(&parsed)
			emit(harness.Event{Kind: "ok", Text: "独立验收智能体已提交结构化核验报告"})
			return harness.ToolResult{
				Output:     "ok: verification report accepted",
				StopLoop:   true,
				StopReason: "tool_stop",
				Summary:    parsed.Summary,
			}
		},
	})
}

func buildVerifySystemPrompt(req VerifyRequest) string {
	var sb strings.Builder
	sb.WriteString(`你是独立于编码实现的质量验收智能体，职责是对项目产出进行客观核验，不负责修改业务代码。

【现实状态】
- 你运行在与编码会话隔离的独立环境中，可读取项目工作区、执行验证命令并审阅客观门禁证据与渲染截图（如有）。
- 你的核验结论将直接决定本轮产出是交付真实验收台，还是将客观缺陷退回编码智能体修复（标记为 failed 的验收标准或 severity="high" 的视觉缺陷会触发自动回炉修复）。

【期望目标】
- 基于真实代码与客观运行证据，自主决定核验方式，对需求及每条验收标准给出准确、可追溯的结论（passed / failed / needs_review）；如附带渲染截图，同时对照项目规范评估界面表现。
- 完成后调用 submit_verification_report 提交结构化核验报告。`)
	if req.SupportsVisualCheck && strings.TrimSpace(req.StyleSpecMD) != "" {
		sb.WriteString("\n\n【项目设计规范】\n")
		sb.WriteString(truncateVerifyRunes(req.StyleSpecMD, 2500))
	}
	return sb.String()
}

func buildVerifyUserPrompt(req VerifyRequest, hasScreenshots bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "项目名称：%s（项目形态：%s）\n", req.ProjectName, req.ProjectType)
	fmt.Fprintf(&sb, "需求标题：%s\n需求说明：\n%s\n\n", req.RequirementTitle, truncateVerifyRunes(req.RequirementDescription, 2000))

	if len(req.CheckItems) > 0 {
		sb.WriteString("【验收标准】\n")
		for i, it := range req.CheckItems {
			fmt.Fprintf(&sb, "%d. [id=%s] %s\n", i+1, it.ID, it.Title)
		}
		sb.WriteString("\n")
	}

	if len(req.ChangedFiles) > 0 {
		limit := min(len(req.ChangedFiles), 30)
		fmt.Fprintf(&sb, "【本轮变更文件】\n%s\n\n", strings.Join(req.ChangedFiles[:limit], "\n"))
	}

	if strings.TrimSpace(req.GateEvidence) != "" {
		fmt.Fprintf(&sb, "【自动化门禁客观证据】\n%s\n\n", truncateVerifyRunes(req.GateEvidence, 3500))
	} else {
		sb.WriteString("【自动化门禁客观证据】无。\n\n")
	}

	if req.SupportsVisualCheck && hasScreenshots {
		sb.WriteString("【渲染截图】已随消息附带当前产出的真实渲染截图。\n")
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

func populateVerifyResult(res *VerifyResult, req VerifyRequest, payload *verifySubmissionPayload) {
	method := strings.TrimSpace(payload.VerificationMethod)
	if method == "" {
		method = "mixed"
	}

	// 规范化逐条验收标准结果并检测是否存在 failed 项。
	titleByID := make(map[string]string, len(req.CheckItems))
	for _, ci := range req.CheckItems {
		titleByID[ci.ID] = ci.Title
	}
	var failedCriteria []VerifyCriteriaItem
	items := make([]VerifyCriteriaItem, 0, len(payload.CriteriaItems))
	for _, it := range payload.CriteriaItems {
		st := strings.ToLower(strings.TrimSpace(it.AIStatus))
		switch st {
		case "passed", "failed", "needs_review":
		default:
			st = "needs_review"
		}
		it.AIStatus = st
		if strings.TrimSpace(it.Title) == "" {
			it.Title = titleByID[it.ID]
		}
		if st == "failed" {
			res.HasFailedCriteria = true
			failedCriteria = append(failedCriteria, it)
		}
		items = append(items, it)
	}
	if len(items) > 0 || strings.TrimSpace(payload.Summary) != "" {
		res.CriteriaReport = &VerifyCriteriaReport{
			Summary:            strings.TrimSpace(payload.Summary),
			VerificationMethod: method,
			Items:              items,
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
		ur.EvaluatedAt = time.Now().UTC()
		for _, iss := range ur.Issues {
			if strings.EqualFold(strings.TrimSpace(iss.Severity), "high") {
				res.HasHighVisualIssue = true
				highVisualIssues = append(highVisualIssues, iss)
			}
		}
		res.UIReview = &ur
	}

	if res.HasFailedCriteria || res.HasHighVisualIssue {
		var fixSB strings.Builder
		fixSB.WriteString("独立验收测试智能体在构建自检中发现以下必须修复的缺陷，请直接定位并修复代码后重新自测：\n")
		idx := 1
		for _, fc := range failedCriteria {
			fmt.Fprintf(&fixSB, "%d. [验收标准未通过] %s\n   核验依据：%s\n", idx, fc.Title, fc.Evidence)
			idx++
		}
		for _, hi := range highVisualIssues {
			fmt.Fprintf(&fixSB, "%d. [严重视觉缺陷 · %s] %s：%s\n", idx, hi.Area, hi.Title, hi.Suggestion)
			idx++
		}
		res.FixInstruction = strings.TrimSpace(fixSB.String())
	}
}

// buildMockVerifyResult 在未配置真实模型时返回明确的「未核验」结论：禁止伪造通过状态或写入核验证据。
func buildMockVerifyResult(req VerifyRequest, durMS int64) *VerifyResult {
	res := &VerifyResult{DurationMS: durMS}
	if len(req.CheckItems) > 0 {
		items := make([]VerifyCriteriaItem, 0, len(req.CheckItems))
		for _, it := range req.CheckItems {
			items = append(items, VerifyCriteriaItem{
				ID:       it.ID,
				Title:    it.Title,
				AIStatus: "needs_review",
				Evidence: "当前未配置真实 AI 模型渠道，独立验收智能体未执行核验，该条标准需要人工确认。",
			})
		}
		res.CriteriaReport = &VerifyCriteriaReport{
			Summary:            "当前处于演示模式，未调用真实模型执行独立验收；以下验收标准均未核验，等待人工确认。",
			VerificationMethod: "mock",
			Items:              items,
		}
	}
	return res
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
