package agent

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"pine/internal/engine"
	"pine/internal/engine/builtin"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
)

// ProjectRuntimeFacts 表示复盘过程中确认的客观运行命令，仅在项目对应配置为空时允许回填。
type ProjectRuntimeFacts struct {
	InstallCmd string
	BuildCmd   string
	TestCmd    string
}

// LearnRequest 描述一次全自动后台记忆整理（Auto-Dream / Post-Run Consolidation）请求。
type LearnRequest struct {
	OrganizationID         string
	ProjectID              string
	RequirementID          string
	ProjectName            string
	ProjectType            string
	TechStack              []string
	CurrentInstallCmd      string
	CurrentBuildCmd        string
	CurrentTestCmd         string
	RequirementTitle       string
	TriggerReason          string // verify_completed | develop_failed | review_rejected
	ExecutionDigest        string // 由控制面从真实 jobs / job_logs / acceptance_reports / file_changes 提炼的客观事实摘要
	UserFeedback           string // 若由人工驳回/追改触发，携带原始反馈文本
	MemoryStore            builtin.MemoryStore
	OnBackfillRuntimeFacts func(ctx context.Context, facts ProjectRuntimeFacts) (applied []string, err error)
	LLMRequest             llm.ChatRequest
	Timeout                time.Duration
	OnEvent                func(Event)
}

// LearnResult 记录一次后台记忆整理的统计与结论摘要。
type LearnResult struct {
	Summary     string
	Turns       int
	ToolCalls   int
	TokenInput  int64
	TokenOutput int64
	DurationMS  int64
}

// LearnAgent 封装后台全自动反思与记忆整理智能体（Auto-Dream Profile）：
// 基于完整执行轨迹客观提炼可复用经验、合并去重、淘汰过时条目、提炼组织级通用经验并按需回填空白运行命令。
type LearnAgent struct {
	runner *harness.Runner
}

// NewLearnAgent 创建后台自主学习与记忆整理智能体。
func NewLearnAgent(gw *llm.Gateway) *LearnAgent {
	return &LearnAgent{
		runner: harness.NewRunner(gw),
	}
}

// Execute 运行单次后台整理，零人工介入自动演进项目级与组织级长期记忆。
func (l *LearnAgent) Execute(ctx context.Context, req LearnRequest) (*LearnResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}
	if req.MemoryStore == nil || strings.TrimSpace(req.OrganizationID) == "" || strings.TrimSpace(req.ProjectID) == "" {
		return &LearnResult{Summary: "缺少记忆存储或租户上下文，跳过整理", DurationMS: time.Since(start).Milliseconds()}, nil
	}
	if req.LLMRequest.ProviderType == "" || req.LLMRequest.ProviderType == "mock" {
		return &LearnResult{Summary: "未配置真实模型渠道，跳过自主整理", DurationMS: time.Since(start).Milliseconds()}, nil
	}

	tools := harness.NewRegistry()
	builtin.RegisterMemoryTools(tools, req.MemoryStore, builtin.MemoryToolOptions{
		OrganizationID: req.OrganizationID,
		ProjectID:      req.ProjectID,
		RequirementID:  req.RequirementID,
		ReadOnly:       false,
		AllowOrgWrite:  true,
	})

	if req.OnBackfillRuntimeFacts != nil {
		tools.Register(harness.Tool{
			ReadOnly: false,
			Def: llm.ToolDef{
				Name:        "backfill_project_runtime_facts",
				Description: "当项目尚未手动配置 install_cmd / build_cmd / test_cmd，且本次执行日志中已通过真实零退出码命令证实有效命令时，将其回填为项目运行事实（已有配置绝不会被覆盖）。",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"install_cmd": map[string]any{"type": "string", "description": "经实测验证的依赖安装命令（可选）"},
						"build_cmd":   map[string]any{"type": "string", "description": "经实测验证的构建命令（可选）"},
						"test_cmd":    map[string]any{"type": "string", "description": "经实测验证的测试命令（可选）"},
					},
				},
			},
			Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
				facts := ProjectRuntimeFacts{
					InstallCmd: strings.TrimSpace(strArg(args, "install_cmd")),
					BuildCmd:   strings.TrimSpace(strArg(args, "build_cmd")),
					TestCmd:    strings.TrimSpace(strArg(args, "test_cmd")),
				}
				applied, err := req.OnBackfillRuntimeFacts(ctx, facts)
				if err != nil {
					return harness.ToolResult{Output: "回填项目运行配置失败: " + err.Error(), IsError: true}
				}
				if len(applied) == 0 {
					return harness.ToolResult{Output: "项目对应配置均已有值或未提供新命令，无需回填"}
				}
				msg := "已自动回填经实测确认的项目运行命令：" + strings.Join(applied, ", ")
				emit(harness.Event{Kind: "ok", ToolName: "backfill_project_runtime_facts", Text: msg})
				return harness.ToolResult{Output: "ok: " + msg}
			},
		})
	}

	var doneSummary atomic.Value
	tools.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "finish_consolidation",
			Description: "结束本次后台记忆整理并汇报本轮新增、合并、淘汰的摘要（若无高价值新经验也可直接调用结束）。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"summary"},
				"properties": map[string]any{
					"summary": map[string]any{"type": "string", "description": "本次整理结论的简明中文摘要"},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			s := strings.TrimSpace(strArg(args, "summary"))
			if s == "" {
				s = "完成本次执行复盘整理"
			}
			doneSummary.Store(s)
			emit(harness.Event{Kind: "ok", ToolName: "finish_consolidation", Text: s})
			return harness.ToolResult{
				Output:     "ok: consolidation finished",
				StopLoop:   true,
				StopReason: "tool_stop",
				Summary:    s,
			}
		},
	})

	existingIndex := builtin.BuildMemoryIndex(ctx, req.MemoryStore, req.OrganizationID, req.ProjectID, "")
	currentDate := time.Now().Format("2006-01-02")
	sysPrompt := buildLearnSystemPrompt(currentDate)
	userPrompt := buildLearnUserPrompt(req, existingIndex, currentDate)

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 90 * time.Second
	}

	learnLLM := req.LLMRequest
	learnLLM.Background = true

	runRes, err := l.runner.Run(ctx, harness.RunRequest{
		AgentID:             "learner",
		ContextWindowTokens: llm.ResolveContextWindowTokens(learnLLM.Model),
		LLMRequest:          learnLLM,
		SystemPrompt:        sysPrompt,
		Messages: []llm.Message{
			{Role: "user", Content: userPrompt},
		},
		Tools:   tools,
		Timeout: timeout,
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

	res := &LearnResult{DurationMS: time.Since(start).Milliseconds()}
	if runRes != nil {
		res.Turns = runRes.Turns
		res.ToolCalls = runRes.ToolCalls
		res.TokenInput = runRes.TokenInput
		res.TokenOutput = runRes.TokenOutput
		res.Summary = runRes.Summary
	}
	if s, ok := doneSummary.Load().(string); ok && s != "" {
		res.Summary = s
	}
	return res, err
}

func buildLearnSystemPrompt(currentDate string) string {
	return fmt.Sprintf(`你是研发平台后台的自主工程记忆巩固智能体（Auto-Dream，当前日期：%s），负责基于既有记忆与近期真实执行、验收及人工反馈事实，跨会话整理并演进项目级（project）与组织级（org）长期记忆。

【现实状态】
- 内置引擎在单次开发与深度验收结束时已通过独立记忆提取代理做过即时项目经验沉淀；你的核心职责是跨会话做全局整理、去重合并、冲突消解、过时淘汰与跨项目经验升华，以及消化人工验收驳回/失败复盘反馈。

【期望目标】
- 保持记忆库极简、高信噪比、零冗余且与当前真实工程状态一致。
- 仅保留经真实运行、验收或人工明确确认且对后续需求具有长期复用价值的客观经验；整理已有主题前先调用 memory_read 核对旧正文，原地合并去重，消除矛盾条目，将相对时间表述统一转为绝对日期（%s），对已过时或失效主题调用 memory_delete 及时淘汰。
- 仅将脱离具体业务代码、适用于同组织多个项目的共性工程规律沉淀到 org 层级；项目专属事实严格保留在 project 层级。
- 若本次执行日志中存在经零退出码实测通过的构建/测试/启动命令且项目当前配置为空，可通过 backfill_project_runtime_facts 回填客观运行事实。
- 运行时的思考、推理过程与记忆内容统一使用中文（代码标识符、路径与命令除外）。
- 若检查后认为当前记忆库已足够准确精炼且无新增高价值规律，无需强行写入，直接调用 finish_consolidation 结束即可。`, currentDate, currentDate)
}

func buildLearnUserPrompt(req LearnRequest, existingIndex, currentDate string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "当前日期：%s\n", currentDate)
	fmt.Fprintf(&sb, "触发时机：%s\n", req.TriggerReason)
	fmt.Fprintf(&sb, "项目：%s（形态：%s", req.ProjectName, req.ProjectType)
	if len(req.TechStack) > 0 {
		fmt.Fprintf(&sb, "，技术栈：%s", strings.Join(req.TechStack, ", "))
	}
	sb.WriteString("）\n")
	fmt.Fprintf(&sb, "项目当前命令配置：install=%q | build=%q | test=%q\n",
		req.CurrentInstallCmd, req.CurrentBuildCmd, req.CurrentTestCmd)
	fmt.Fprintf(&sb, "需求标题：%s\n\n", req.RequirementTitle)

	sb.WriteString("【当前已有长期记忆索引（整理前）】\n")
	if strings.TrimSpace(existingIndex) == "" {
		sb.WriteString("（暂无既有记忆主题）\n\n")
	} else {
		sb.WriteString(existingIndex + "\n\n")
	}

	if fb := strings.TrimSpace(req.UserFeedback); fb != "" {
		fmt.Fprintf(&sb, "【用户验收退回/追改反馈】\n%s\n\n", engine.TruncateText(fb, 2000))
	}

	sb.WriteString("【本次执行过程客观摘要】\n")
	sb.WriteString(engine.TruncateText(strings.TrimSpace(req.ExecutionDigest), 12000))
	sb.WriteByte('\n')
	return sb.String()
}
