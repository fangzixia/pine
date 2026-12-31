package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"pine/internal/agent/harness"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// AnalyzeRequest 描述一次面向真实代码库的深度只读「AI 分析优化」请求。
type AnalyzeRequest struct {
	ProjectName              string
	ProjectDescription       string
	ProjectType              string
	TechStack                []string
	Repositories             []domain.ProjectRepository
	StyleSummary             string
	StyleSpecMD              string
	OrganizationID           string
	ProjectID                string
	RequirementID            string
	MemoryIndex              string
	MemoryStore              MemoryStore
	RequirementTitle         string
	RequirementDescription   string
	ExistingClarifiedPRD     string
	ExistingAcceptancePrompt string
	ExistingCodebaseHandoff  string // 上一轮分析已产出的内部技术定位摘要（重分析时直接复用，避免重复读取相同文件）
	Attachments              []domain.RequirementAttachment
	IterationInstruction     string // 本轮调整意见、用户答复、退回原因或视觉批注
	WorkspaceTreeIndex       string // 预扫描的工作区目录树索引
	Sandbox                  sandbox.Provider
	SandboxID                string
	Engine                   EngineConfig
	LLMRequest               llm.ChatRequest
	Timeout                  time.Duration
	MaxTotalTokens           int64 // 可选分析阶段 Token 预算上限，<=0 时默认 800,000
	SteerProvider            harness.SteerProvider
	OnEvent                  func(Event)
}

// AnalyzeResult 表示只读分析智能体产出的结构化需求优化结论。
type AnalyzeResult struct {
	Summary            string                    // 一句话业务分析与优化摘要（写入 business_summary）
	RefinedPRD         string                    // 结合真实代码库整理的业务需求说明 Markdown（写入 clarified_prd）
	AcceptanceCriteria string                    // 面向后续编码与验收任务的纯文本/Markdown 验收提示（不做结构化状态拆解）
	CodebaseHandoff    string                    // 面向后续编码智能体的内部代码交接摘要（不展示给业务用户，写入 codebase_handoff）
	Ready              bool                      // 是否无影响交付的关键业务歧义
	Questions          []domain.AnalysisQuestion // ready=false 时的业务澄清选择题（1~3 条）
	Turns              int
	ToolCalls          int
	TokenInput         int64
	TokenOutput        int64
	DurationMS         int64
}

// AnalyzeAgent 封装只读深度需求分析智能体（Analyze Profile）：
// 支持 builtin（Thin Harness）、codex 与 antigravity 三个平级系统 AI 引擎。
type AnalyzeAgent struct {
	runner  *harness.Runner
	gateway *llm.Gateway
}

// NewAnalyzeAgent 创建只读深度需求分析智能体。
func NewAnalyzeAgent(gw *llm.Gateway) *AnalyzeAgent {
	return &AnalyzeAgent{
		runner:  harness.NewRunner(gw),
		gateway: gw,
	}
}

// Execute 启动只读代码感知分析会话，返回经结构化校验的优化方案、只读验收标准与待确认问题。
func (a *AnalyzeAgent) Execute(ctx context.Context, req AnalyzeRequest) (*AnalyzeResult, error) {
	if req.Engine.IsExternal() {
		return a.executeWithExternalEngine(ctx, req)
	}
	if req.LLMRequest.ProviderType == "" || req.LLMRequest.ProviderType == "mock" {
		return nil, errors.New("尚未配置可用的真实 AI 模型渠道，无法执行需求分析")
	}

	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}

	tools := harness.NewRegistry()
	if req.Sandbox != nil && strings.TrimSpace(req.SandboxID) != "" {
		// 角色职责隔离：只授予只读代码探索工具，严禁编辑文件或执行会产生副作用的命令。
		baseTools := buildCodingToolRegistry(req.Sandbox, req.SandboxID, newCodingToolState())
		tools = baseTools.CloneExcluding("edit_file", "write_file", "apply_patch", "run_command", "task_output", "task_stop")
	}

	var submitted atomic.Pointer[analyzeSubmissionPayload]
	registerAnalyzeSubmitTool(tools, &submitted)
	if req.MemoryStore != nil {
		RegisterMemoryTools(tools, req.MemoryStore, MemoryToolOptions{
			OrganizationID: req.OrganizationID,
			ProjectID:      req.ProjectID,
			RequirementID:  req.RequirementID,
			ReadOnly:       true,
		})
	}

	sysPrompt := buildAnalyzeSystemPrompt(req)
	images := collectAttachmentImages(req.Attachments, 4)

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	maxTokens := req.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 800_000
	}
	analyzeLLM := req.LLMRequest
	if strings.TrimSpace(analyzeLLM.PromptCacheKey) == "" && strings.TrimSpace(req.RequirementID) != "" {
		analyzeLLM.PromptCacheKey = "pine:analyze:" + strings.TrimSpace(req.RequirementID)
	}

	emit(Event{
		Kind: "ai",
		Text: fmt.Sprintf("深度需求分析智能体已启动（模型：%s，只读代码环境），开始结合代码库分析需求...", analyzeLLM.Model),
	})

	runWithImages := func(imgs []llm.ImagePart) (*harness.RunResult, error) {
		userPrompt := buildAnalyzeUserPrompt(req, len(imgs) > 0)
		return a.runner.Run(ctx, harness.RunRequest{
			AgentID:             "analyzer",
			ContextWindowTokens: llm.ResolveContextWindowTokens(analyzeLLM.Model),
			LLMRequest:          analyzeLLM,
			SystemPrompt:        sysPrompt,
			Messages: []llm.Message{
				{Role: "user", Content: userPrompt, Images: imgs},
			},
			Tools:               tools,
			Timeout:             timeout,
			MaxTotalTokens:      maxTokens,
			RequireToolStop:     true,
			SteerProvider:       req.SteerProvider,
			ToolResultPersister: buildSandboxToolResultPersister(req.Sandbox, req.SandboxID),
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

	res := &AnalyzeResult{}
	accumulate := func(rr *harness.RunResult) {
		if rr == nil {
			return
		}
		res.Turns += rr.Turns
		res.ToolCalls += rr.ToolCalls
		res.TokenInput += rr.TokenInput
		res.TokenOutput += rr.TokenOutput
	}

	runRes, err := runWithImages(images)
	accumulate(runRes)
	// 仅当底层明确报告不支持多模态图片且首轮尚未产出工具调用时，自动降级为纯文本附件摘要重试一次。
	shouldFallbackText := err != nil &&
		len(images) > 0 &&
		submitted.Load() == nil &&
		ctx.Err() == nil &&
		llm.IsVisionUnsupportedError(err) &&
		(runRes == nil || (runRes.StopReason != "canceled" && runRes.StopReason != "timeout" && runRes.ToolCalls == 0))
	if shouldFallbackText {
		emit(Event{Kind: "info", Text: "当前模型不支持图片输入，已改用文本与代码上下文重新分析..."})
		runRes, err = runWithImages(nil)
		accumulate(runRes)
	}
	res.DurationMS = time.Since(start).Milliseconds()

	if ctx.Err() != nil {
		return res, ctx.Err()
	}

	payload := submitted.Load()
	if payload == nil {
		if err != nil {
			return res, err
		}
		return res, errors.New("分析智能体未提交结构化需求分析结论，请重试")
	}

	res.Summary = strings.TrimSpace(payload.Summary)
	res.RefinedPRD = strings.TrimSpace(payload.RefinedPRD)
	res.AcceptanceCriteria = strings.TrimSpace(payload.AcceptanceCriteria)
	res.CodebaseHandoff = truncateAnalyzeRunes(strings.TrimSpace(payload.CodebaseHandoff), 3500)
	res.Questions = normalizeAnalysisQuestions(payload.Questions)
	res.Ready = payload.Ready && len(res.Questions) == 0
	return res, nil
}

type analyzeSubmissionPayload struct {
	Summary            string                    `json:"summary"`
	RefinedPRD         string                    `json:"refined_prd"`
	AcceptanceCriteria string                    `json:"acceptance_criteria"`
	CodebaseHandoff    string                    `json:"codebase_handoff,omitempty"`
	Ready              bool                      `json:"ready"`
	Questions          []domain.AnalysisQuestion `json:"questions,omitempty"`
}

func registerAnalyzeSubmitTool(tools *harness.Registry, out *atomic.Pointer[analyzeSubmissionPayload]) {
	tools.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "submit_requirement_analysis",
			Description: "提交基于真实代码库与需求上下文完成的结构化需求优化方案、验收标准提示文本与待确认问题，并结束本轮分析。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"summary", "refined_prd", "acceptance_criteria", "ready"},
				"properties": map[string]any{
					"summary": map[string]any{
						"type":        "string",
						"description": "面向产品用户的一句话中文摘要，精炼概括本轮需求的核心变化，避免技术术语",
					},
					"refined_prd": map[string]any{
						"type":        "string",
						"description": "面向产品用户的精炼需求说明（Markdown 格式）：严格忠于用户原始诉求与必要边界，严禁擅自加码原需求未要求的额外功能、延伸特效或主观审美细节；篇幅精炼、突出重点，避免代码路径、组件/函数名、表结构或内部技术实现语言",
					},
					"acceptance_criteria": map[string]any{
						"type":        "string",
						"description": "精炼的核心验收要点（Markdown 列表，通常 2~5 条）：仅覆盖用户原始诉求对应的核心客观可核验结果，严禁堆砌原需求未要求的衍生指标、苛刻主观审美标准或纯技术校验项",
					},
					"codebase_handoff": map[string]any{
						"type":        "string",
						"description": "面向后续编码智能体的内部技术交接摘要（不展示给产品用户，控制在 800 字以内）：列出本次需求涉及的真实文件路径、关键函数/符号与大致行号、已确认的测试/构建入口与需注意的约束，减少编码阶段重复探索",
					},
					"ready": map[string]any{
						"type":        "boolean",
						"description": "需求是否已足够清晰、无直接影响最终交付结果的关键业务歧义",
					},
					"questions": map[string]any{
						"type":        "array",
						"description": "当 ready=false 时必填，1~3 条必须由用户拍板的业务澄清选择题；ready=true 时留空数组",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"id", "question", "options"},
							"properties": map[string]any{
								"id":          map[string]any{"type": "string", "description": "问题唯一短标识"},
								"question":    map[string]any{"type": "string", "description": "直白易懂的中文业务问题"},
								"options":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "2~4 个可直接点选的中文选项"},
								"recommended": map[string]any{"type": "string", "description": "推荐选项（应与 options 中某一项一致）"},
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
			var parsed analyzeSubmissionPayload
			if err := json.Unmarshal(raw, &parsed); err != nil {
				return harness.ToolResult{Output: "error: 参数结构非法: " + err.Error(), IsError: true}
			}
			if strings.TrimSpace(parsed.Summary) == "" {
				return harness.ToolResult{Output: "error: summary 不能为空", IsError: true}
			}
			if strings.TrimSpace(parsed.RefinedPRD) == "" {
				return harness.ToolResult{Output: "error: refined_prd 不能为空", IsError: true}
			}
			criteria := strings.TrimSpace(parsed.AcceptanceCriteria)
			if criteria == "" {
				return harness.ToolResult{Output: "error: acceptance_criteria 不能为空，请提供面向后续编码与验收的 Markdown 要点提示", IsError: true}
			}
			questions := normalizeAnalysisQuestions(parsed.Questions)
			if !parsed.Ready && len(questions) == 0 {
				return harness.ToolResult{Output: "error: 当 ready=false 时，questions 至少需要提供 1 个包含 2 个以上选项的业务澄清问题", IsError: true}
			}
			if parsed.Ready {
				questions = nil
			}
			parsed.AcceptanceCriteria = criteria
			parsed.Questions = questions
			out.Store(&parsed)
			if parsed.Ready {
				emit(harness.Event{Kind: "ok", Text: "已完成需求分析优化并生成验收标准提示，等待确认后开始编码"})
			} else {
				emit(harness.Event{Kind: "ok", Text: fmt.Sprintf("已完成需求分析并生成验收标准提示，有 %d 项关键业务细节待确认", len(questions))})
			}
			return harness.ToolResult{
				Output:     "ok: requirement analysis accepted",
				StopLoop:   true,
				StopReason: "tool_stop",
				Summary:    parsed.Summary,
			}
		},
	})
}

func buildAnalyzeSystemPrompt(req AnalyzeRequest) string {
	var sb strings.Builder
	sb.WriteString(`你是研发平台内的产品需求顾问，负责在正式编码前完成「AI 分析优化」阶段。

【现实状态】
- 你运行在只读的项目代码工作区中，可以自主检索和阅读真实代码库以摸清产品现有能力、交互与约束，避免提出脱离现状或重复确认的内容，但不能修改任何文件。
- 运行器原生支持在单轮内并发执行多个独立的只读工具调用（如同时调用多个 read_file / find_files / grep_search / memory_read），可减少多轮往返。
- 你产出的优化后需求说明（refined_prd）与只读验收标准（acceptance_criteria）将直接展示给产品用户审阅确认，同时也是后续编码与独立验收的直接依据；内容过长、充斥技术术语或擅自扩写额外要求，都会直接导致后续编码反复微调与交付延期。
- 后续 AI 编码与独立验收智能体同样拥有完整的代码库只读/读写权限，会自主决定具体技术方案与代码改动；你在探索代码库时已定位到的文件路径、关键符号行号与测试入口等纯技术定位信息，请放入内部字段 codebase_handoff 交接给编码智能体，无需写入面向用户的需求说明。
- 验收标准为只读清单，用户不会直接编辑验收标准，而是通过调整需求描述或回复澄清问题触发你重新分析并同步更新验收标准。

【期望目标】
- 结合真实代码库现状、项目形态、产品规范、长期记忆、参考附件及用户本轮意见，输出精炼、克制、贴合项目现状的需求说明（refined_prd）与验收标准（acceptance_criteria）：
  - 严守范围边界、绝不擅自加码：严格忠于用户原始诉求，只做落地所必需的边界澄清；严禁替用户凭空增加原需求未提及的额外视觉特效、延伸功能、装饰性体验或苛刻的主观审美要求；非关键细节按项目现状做最简洁克制的默认约束。
  - 精炼突出重点：直切核心目标与关键变化，舍弃冗余背景铺陈、未受影响功能的重复说明及琐碎细节，优先使用简短要点呈现，让用户能够快速扫读并做决策。
  - 站在产品用户视角、减少技术语言：用直白自然的业务与产品语言描述“解决什么问题、用户会看到或体验到什么变化”，避免写入源码路径、文件/函数/组件名、数据表与字段名、内部状态机或工程架构术语（仅在项目形态本身面向命令行或外部接口契约、且用户需确认外部输入输出表现时，保留用户直接接触的用法说明）。
  - 验收标准克制且客观：控制在 2~5 条核心要点（简单需求 2~3 条即可），只验证用户原始需求对应的客观可感知结果，不堆砌琐碎细则或衍生指标。
- 只在存在真正会改变最终交付方向的关键业务歧义时，才将 ready 设为 false，并用直白中文提出 1~3 个核心选择题（提供 2~4 个选项并标明推荐项）；若不存在影响交付方向的关键歧义，直接将 ready 设为 true、questions 返回空数组，不为了形式完整而制造多余提问。
- 运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），便于用户实时理解分析进展。
- 完成后必须调用 submit_requirement_analysis 提交结构化分析结论。`)

	if profile, ok := domain.ProfileForProjectType(req.ProjectType); ok {
		fmt.Fprintf(&sb, "\n\n【项目形态约束】\n- 项目形态：%s（%s）\n- 本形态分析重点：%s\n", profile.Label, profile.Type, profile.ClarifyFocus)
	}
	if s := strings.TrimSpace(req.StyleSummary); s != "" {
		sb.WriteString("\n【产品风格摘要】\n" + truncateAnalyzeRunes(s, 1500) + "\n")
	}
	if s := strings.TrimSpace(req.StyleSpecMD); s != "" {
		sb.WriteString("\n【项目约束与设计规范】\n" + truncateAnalyzeRunes(s, 2500) + "\n")
	}
	if req.MemoryStore != nil || strings.TrimSpace(req.MemoryIndex) != "" {
		sb.WriteString(FormatMemoryPromptSection(req.MemoryIndex, true))
	}
	return sb.String()
}

func buildAnalyzeUserPrompt(req AnalyzeRequest, hasImages bool) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "项目名称：%s\n", req.ProjectName)
	if s := strings.TrimSpace(req.ProjectDescription); s != "" {
		fmt.Fprintf(&sb, "项目简介：%s\n", s)
	}
	if len(req.TechStack) > 0 {
		fmt.Fprintf(&sb, "技术栈：%s\n", strings.Join(req.TechStack, ", "))
	}
	if len(req.Repositories) > 0 {
		sb.WriteString("工作区仓库挂载目录：\n")
		for _, r := range req.Repositories {
			fmt.Fprintf(&sb, "- %s\n", formatRepoMountSummary(r))
		}
	}
	if tree := strings.TrimSpace(req.WorkspaceTreeIndex); tree != "" {
		fmt.Fprintf(&sb, "\n【工作区目录索引（已预扫描）】\n%s\n", truncateAnalyzeRunes(tree, 3000))
	}

	fmt.Fprintf(&sb, "\n【原始需求】\n标题：%s\n", req.RequirementTitle)
	if d := strings.TrimSpace(req.RequirementDescription); d != "" {
		fmt.Fprintf(&sb, "描述：\n%s\n", truncateAnalyzeRunes(d, 4000))
	}
	if prd := strings.TrimSpace(req.ExistingClarifiedPRD); prd != "" {
		fmt.Fprintf(&sb, "\n【上一轮分析整理的需求说明】\n%s\n", truncateAnalyzeRunes(prd, 4000))
	}
	if ac := strings.TrimSpace(req.ExistingAcceptancePrompt); ac != "" {
		fmt.Fprintf(&sb, "\n【上一轮验收标准提示】\n%s\n", truncateAnalyzeRunes(ac, 3000))
	}
	if ho := strings.TrimSpace(req.ExistingCodebaseHandoff); ho != "" {
		fmt.Fprintf(&sb, "\n【上一轮已确认的代码库技术定位（可直接复用，如未涉及新模块无需重复通读相同文件）】\n%s\n", truncateAnalyzeRunes(ho, 3500))
	}
	if ins := strings.TrimSpace(req.IterationInstruction); ins != "" {
		fmt.Fprintf(&sb, "\n【本轮用户最新答复 / 调整意见 / 退回反馈（请重点响应并同步更新需求说明与验收标准）】\n%s\n", truncateAnalyzeRunes(ins, 4000))
	}
	if len(req.Attachments) > 0 {
		sb.WriteString("\n【参考附件】\n")
		for _, att := range req.Attachments {
			fmt.Fprintf(&sb, "- %s（%s）", att.Name, att.Kind)
			if txt := strings.TrimSpace(att.ExtractedText); txt != "" {
				fmt.Fprintf(&sb, "：%s", truncateAnalyzeRunes(txt, 1500))
			}
			sb.WriteByte('\n')
		}
		if hasImages {
			sb.WriteString("注：图片类参考附件已随本消息直接附带。\n")
		}
	}
	return sb.String()
}

func collectAttachmentImages(atts []domain.RequirementAttachment, limit int) []llm.ImagePart {
	var imgs []llm.ImagePart
	for _, a := range atts {
		if len(imgs) >= limit {
			break
		}
		if a.Kind != "image" && a.Kind != "mockup" {
			continue
		}
		b64 := strings.TrimSpace(a.ContentBase64)
		if b64 == "" || len(b64) > 5*1024*1024 {
			continue
		}
		mimeType := strings.TrimSpace(a.MimeType)
		if mimeType == "" {
			mimeType = "image/png"
		}
		imgs = append(imgs, llm.ImagePart{
			MimeType:   mimeType,
			DataBase64: b64,
		})
	}
	return imgs
}

func normalizeAnalysisQuestions(raw []domain.AnalysisQuestion) []domain.AnalysisQuestion {
	out := make([]domain.AnalysisQuestion, 0, len(raw))
	for idx, q := range raw {
		text := strings.TrimSpace(q.Question)
		if text == "" {
			continue
		}
		opts := make([]string, 0, len(q.Options))
		seenOpt := make(map[string]struct{}, len(q.Options))
		for _, o := range q.Options {
			ot := strings.TrimSpace(o)
			if ot == "" {
				continue
			}
			if _, dup := seenOpt[ot]; dup {
				continue
			}
			seenOpt[ot] = struct{}{}
			opts = append(opts, ot)
		}
		if len(opts) < 2 {
			continue
		}
		id := strings.TrimSpace(q.ID)
		if id == "" {
			id = fmt.Sprintf("q%d", idx+1)
		}
		rec := strings.TrimSpace(q.Recommended)
		if rec == "" || !slices.Contains(opts, rec) {
			rec = opts[0]
		}
		out = append(out, domain.AnalysisQuestion{
			ID:          id,
			Question:    text,
			Options:     opts,
			Recommended: rec,
		})
		if len(out) >= 3 {
			break
		}
	}
	return out
}

func truncateAnalyzeRunes(s string, maxLen int) string {
	rs := []rune(s)
	if len(rs) <= maxLen {
		return s
	}
	return string(rs[:maxLen]) + "..."
}

// executeWithExternalEngine 使用与内置 Harness 同级的系统引擎（OpenAI Codex / Google Antigravity）
// 在只读代码沙箱中完成需求分析优化，并解析结构化 JSON 结论。
func (a *AnalyzeAgent) executeWithExternalEngine(ctx context.Context, req AnalyzeRequest) (*AnalyzeResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}
	emit(Event{
		Kind: "ai",
		Text: fmt.Sprintf("深度需求分析已启动（系统引擎：%s，只读代码环境），开始结合代码库分析需求...", req.Engine.DisplayLabel()),
	})

	sysCtx := buildAnalyzeSystemPrompt(req)
	userCtx := buildAnalyzeUserPrompt(req, false)
	prompt := fmt.Sprintf(`%s

---

%s

---

【只读分析与输出契约】
1. 当前处于只读需求分析阶段，严禁修改、创建或删除代码仓库中的任何文件。
2. 请结合当前工作区真实代码完成分析后，在最终回复末尾输出一个合法的 JSON 对象（可使用 `+"```json"+` 代码块），严格包含以下字段：
{
  "summary": "面向产品用户的一句话中文摘要",
  "refined_prd": "面向产品用户的精炼需求说明（Markdown）",
  "acceptance_criteria": "精炼的核心验收要点（Markdown 列表，2~5 条）",
  "codebase_handoff": "面向后续编码阶段的内部代码交接摘要（文件路径、关键符号与测试入口，800 字以内）",
  "ready": true,
  "questions": []
}
当存在直接影响交付的关键业务歧义时，将 ready 设为 false，并在 questions 中提供 1~3 条包含 id、question、options、recommended 的中文选择题。
`, sysCtx, userCtx)

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 3 * time.Minute
	}
	runRes, err := runSandboxEngine(ctx, a.gateway, req.Sandbox, req.SandboxID, req.Engine, sandboxEngineRunOpts{
		Prompt:   prompt,
		ReadOnly: true,
		Timeout:  timeout,
		OnEvent:  req.OnEvent,
	})
	if err != nil {
		return nil, err
	}
	res := &AnalyzeResult{
		Turns:       max(1, runRes.Turns),
		ToolCalls:   runRes.ToolCalls,
		TokenInput:  runRes.TokenInput,
		TokenOutput: runRes.TokenOutput,
		DurationMS:  time.Since(start).Milliseconds(),
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}

	var payload analyzeSubmissionPayload
	if perr := extractStructuredJSON(runRes.Output, &payload); perr != nil {
		return res, fmt.Errorf("%s 未返回有效的结构化需求分析 JSON: %w", req.Engine.DisplayLabel(), perr)
	}
	if strings.TrimSpace(payload.Summary) == "" || strings.TrimSpace(payload.RefinedPRD) == "" || strings.TrimSpace(payload.AcceptanceCriteria) == "" {
		return res, fmt.Errorf("%s 返回的需求分析缺少必填字段（summary / refined_prd / acceptance_criteria）", req.Engine.DisplayLabel())
	}

	res.Summary = strings.TrimSpace(payload.Summary)
	res.RefinedPRD = strings.TrimSpace(payload.RefinedPRD)
	res.AcceptanceCriteria = strings.TrimSpace(payload.AcceptanceCriteria)
	res.CodebaseHandoff = truncateAnalyzeRunes(strings.TrimSpace(payload.CodebaseHandoff), 3500)
	res.Questions = normalizeAnalysisQuestions(payload.Questions)
	res.Ready = payload.Ready && len(res.Questions) == 0
	return res, nil
}
