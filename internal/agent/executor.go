// Package agent 定义基于统一 Thin Harness 的 AI 编码与部署执行器，以及外部 Coding CLI 扩展接口。
package agent

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"matrix/internal/agent/harness"
	"matrix/internal/apperr"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/mcp"
	"matrix/internal/sandbox"
)

// Event 表示 Agent 执行过程中的一条流式事件。
type Event struct {
	Kind          string         `json:"kind"` // ai | read | search | edit | create | cmd | ok | err | info | todo | plan | question | compact | steer | subagent_start | subagent_end
	Text          string         `json:"text"`
	AgentID       string         `json:"agent_id,omitempty"`
	ParentAgentID string         `json:"parent_agent_id,omitempty"`
	ToolName      string         `json:"tool_name,omitempty"`
	Meta          map[string]any `json:"meta,omitempty"`
}

// ExecuteRequest 描述一次需求开发、追改或会话续跑请求。
type ExecuteRequest struct {
	SandboxID        string
	AgentMode        string // builtin | cli
	CLIDriver        string // claude | codex | opencode（预留 SDK 扩展口）
	Title            string
	Description      string
	Instruction      string
	CodingGuidelines string
	PlanFirst        bool // 偏好提示：为 true 时建议模型先提交方案审批
	Repositories     []domain.ProjectRepository
	TechStack        []string
	InstallCmd       string
	BuildCmd         string
	TestCmd          string
	E2ECmd           string
	StartCmd         string
	HealthPath       string
	SandboxDriver    string // local | docker | cloud
	Timeout          time.Duration
	ResumeMessages   []llm.Message // 若从历史 AgentSession 恢复，传入完整检查点消息
	BudgetGuard      harness.BudgetGuard
	SteerProvider    harness.SteerProvider
	OnTodosUpdate    func([]domain.AgentTodo)
	OnTurnComplete   func(turn int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
	LLMRequest       llm.ChatRequest
	MCPServers       []domain.MCPServer
	MCPCreds         map[string]mcp.Credentials
	OnEvent          func(Event)
}

// ExecuteResult 记录本轮执行统计、变更文件明细、挂起状态与摘要。
type ExecuteResult struct {
	Summary          string
	CompactedSummary string
	Messages         []llm.Message
	Turns            int
	ToolCalls        int
	Additions        int
	Deletions        int
	TokenInput       int64
	TokenOutput      int64
	LastInputTokens  int64
	StopReason       string // completed | suspended | canceled | timeout | budget_exceeded
	SuspendKind      string // approval | question
	SuspendData      map[string]any
	FileChanges      []domain.FileChange
}

// DualExecutor 依据项目或需求配置调度 Built-in Thin Harness 或预留外部 Coding CLI 驱动。
type DualExecutor struct {
	runner *harness.Runner
}

// NewDualExecutor 创建双模式执行器。
func NewDualExecutor(gateway *llm.Gateway) *DualExecutor {
	return &DualExecutor{
		runner: harness.NewRunner(gateway),
	}
}

// Execute 在隔离沙箱内执行编码与自主验证任务。
func (d *DualExecutor) Execute(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error) {
	if req.AgentMode == "cli" {
		driver := strings.TrimSpace(req.CLIDriver)
		if driver == "" {
			driver = "default"
		}
		return nil, apperr.New(
			http.StatusNotImplemented,
			"CLI_DRIVER_NOT_IMPLEMENTED",
			fmt.Sprintf("外部 Coding CLI SDK 驱动（%s）暂未实现，请切换使用内置编码引擎（builtin）", driver),
		)
	}

	state := newCodingToolState()
	tools := buildCodingToolRegistry(sbx, req.SandboxID, state)
	if len(req.MCPServers) > 0 {
		pool := mcp.NewClient().OpenPool(ctx, req.MCPServers, req.MCPCreds)
		defer pool.Close()
		pool.RegisterIntoHarness(tools)
	}

	sysPrompt := buildCodingSystemPrompt(req)
	var subTokIn, subTokOut atomic.Int64
	harness.RegisterCollabTools(tools, harness.CollabOptions{
		Runner:         d.runner,
		ParentAgentID:  "main",
		CurrentDepth:   0,
		BaseLLMRequest: req.LLMRequest,
		BaseSystemHint: buildCodingEnvSummary(req),
		BudgetGuard:    req.BudgetGuard,
		OnTodosUpdate:  req.OnTodosUpdate,
		OnSubagentUsage: func(inTok, outTok int64) {
			subTokIn.Add(inTok)
			subTokOut.Add(outTok)
		},
	})

	var initialMsgs []llm.Message
	if len(req.ResumeMessages) > 0 {
		initialMsgs = append(initialMsgs, req.ResumeMessages...)
		if ins := strings.TrimSpace(req.Instruction); ins != "" {
			initialMsgs = append(initialMsgs, llm.Message{Role: "user", Content: ins})
		}
	} else {
		initialMsgs = append([]llm.Message{
			{Role: "user", Content: buildCodingUserPrompt(req)},
		}, req.LLMRequest.Messages...)
	}

	var toolCallsCount atomic.Int64
	runRes, err := d.runner.Run(ctx, harness.RunRequest{
		AgentID:       "main",
		LLMRequest:    req.LLMRequest,
		SystemPrompt:  sysPrompt,
		Messages:      initialMsgs,
		Tools:         tools,
		Timeout:       req.Timeout,
		BudgetGuard:   req.BudgetGuard,
		SteerProvider: req.SteerProvider,
		OnTurnComplete: func(turn int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
			if req.OnTurnComplete != nil {
				req.OnTurnComplete(turn, msgs, totalIn, totalOut, lastIn)
			}
			if req.OnEvent != nil {
				snap := state.snapshot()
				var curAdds, curDels int
				for _, fc := range snap {
					curAdds += fc.Additions
					curDels += fc.Deletions
				}
				req.OnEvent(Event{
					Kind: "stats",
					Text: fmt.Sprintf("实时统计：第 %d 轮推理 · %d 次工具调用 · +%d / -%d 行", turn, toolCallsCount.Load(), curAdds, curDels),
					Meta: map[string]any{
						"turns":         turn,
						"tool_calls":    toolCallsCount.Load(),
						"additions":     curAdds,
						"deletions":     curDels,
						"files_changed": len(snap),
					},
				})
			}
		},
		OnEvent: func(ev harness.Event) {
			if ev.ToolName != "" {
				toolCallsCount.Add(1)
			}
			if req.OnEvent != nil {
				req.OnEvent(Event{
					Kind:          ev.Kind,
					Text:          ev.Text,
					AgentID:       ev.AgentID,
					ParentAgentID: ev.ParentAgentID,
					ToolName:      ev.ToolName,
					Meta:          ev.Meta,
				})
			}
		},
	})

	changes := state.snapshot()
	var adds, dels int
	for _, fc := range changes {
		adds += fc.Additions
		dels += fc.Deletions
	}
	if err != nil {
		if runRes != nil {
			return &ExecuteResult{
				Messages:         runRes.Messages,
				CompactedSummary: runRes.CompactedSummary,
				Turns:            runRes.Turns,
				ToolCalls:        runRes.ToolCalls,
				Additions:        adds,
				Deletions:        dels,
				TokenInput:       runRes.TokenInput + subTokIn.Load(),
				TokenOutput:      runRes.TokenOutput + subTokOut.Load(),
				LastInputTokens:  runRes.LastInputTokens,
				StopReason:       runRes.StopReason,
				FileChanges:      changes,
			}, err
		}
		return nil, err
	}

	summary := runRes.Summary
	if summary == "" {
		summary = fmt.Sprintf("已完成 %d 轮推理、%d 次工具调用，变更 %d 个文件", runRes.Turns, runRes.ToolCalls, len(changes))
	}

	return &ExecuteResult{
		Summary:          summary,
		CompactedSummary: runRes.CompactedSummary,
		Messages:         runRes.Messages,
		Turns:            runRes.Turns,
		ToolCalls:        runRes.ToolCalls,
		Additions:        adds,
		Deletions:        dels,
		TokenInput:       runRes.TokenInput + subTokIn.Load(),
		TokenOutput:      runRes.TokenOutput + subTokOut.Load(),
		LastInputTokens:  runRes.LastInputTokens,
		StopReason:       runRes.StopReason,
		SuspendKind:      runRes.SuspendKind,
		SuspendData:      runRes.SuspendData,
		FileChanges:      changes,
	}, nil
}

func buildCodingEnvSummary(req ExecuteRequest) string {
	var sb strings.Builder
	sb.WriteString("【运行环境与项目命令元数据】\n")
	if req.SandboxDriver == "docker" {
		sb.WriteString("- 沙箱环境：Linux Docker 容器（Shell: sh）\n")
	} else if runtime.GOOS == "windows" {
		sb.WriteString("- 沙箱环境：Windows 本地隔离沙箱（Shell: PowerShell，注意避免 bash 专有语法如 &&）\n")
	} else {
		sb.WriteString("- 沙箱环境：POSIX 隔离沙箱（Shell: sh）\n")
	}
	if len(req.TechStack) > 0 {
		sb.WriteString("- 技术栈：" + strings.Join(req.TechStack, ", ") + "\n")
	}
	if len(req.Repositories) > 0 {
		sb.WriteString("- 工作区多仓库挂载映射（所有仓库均挂载在工作区对应子目录下）：\n")
		for _, r := range req.Repositories {
			primaryTag := ""
			if r.IsPrimary {
				primaryTag = "（主仓库）"
			}
			fmt.Fprintf(&sb, "  - %s/ -> %s%s\n", r.MountPath, r.RepoURL, primaryTag)
		}
	}
	if s := strings.TrimSpace(req.InstallCmd); s != "" {
		sb.WriteString("- 依赖安装命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.BuildCmd); s != "" {
		sb.WriteString("- 构建命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.TestCmd); s != "" {
		sb.WriteString("- 测试命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.E2ECmd); s != "" {
		sb.WriteString("- E2E 命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.StartCmd); s != "" {
		sb.WriteString("- 启动命令：" + s + "\n")
	}
	if s := strings.TrimSpace(req.HealthPath); s != "" {
		sb.WriteString("- 健康检查路径：" + s + "\n")
	}
	return sb.String()
}

// buildCodingSystemPrompt 构造极简、去硬编码的冷启动系统提示，把探索、规划、并发子任务与验证决策交还给模型。
func buildCodingSystemPrompt(req ExecuteRequest) string {
	var sb strings.Builder
	sb.WriteString("你是 Matrix 平台内的自治软件工程师，工作在隔离的项目沙箱中，可通过工具探索代码库、精确编辑文件、派生子 Agent 协同并运行构建/测试命令。\n\n")
	sb.WriteString(buildCodingEnvSummary(req))

	sb.WriteString("\n【工作原则】\n")
	sb.WriteString("1. 先按需探索项目结构；若仓库存在 design-system.md、AGENTS.md、README.md 等规范或架构文档，请自主查阅并遵守。\n")
	sb.WriteString("2. 【高效批量并行原则】底层引擎支持单轮并发执行多个只读工具：请在每一轮尽量一次性并行发起所有独立的 find_files、grep_search 和 read_file 调用（避免一轮只查一个文件浪费往返耗时）；阅读大文件时使用 read_file 分段读取，先用 grep_search 精准定位行号再读。\n")
	sb.WriteString("3. 修改已有文件优先使用 edit_file 执行精确局部替换，可在一轮内批量编辑多个独立文件；仅在新建文件或极小文件时使用 write_file。\n")
	sb.WriteString("4. 多步骤任务请在开始时调用 update_plan 拆出 3~6 个清晰子任务（首项设为 in_progress），每完成一项必须立刻再次调用 update_plan 将该项标为 done 并把下一项标为 in_progress，严禁等到全部编码结束才一次性批量完成；必要时可使用 spawn_subagent 并行调研/拆分独立子模块。\n")
	if req.PlanFirst {
		sb.WriteString("5. 【项目/需求偏好】当前需求偏好先审批方案：请先调研代码库，然后调用 request_plan_review 提交清晰实施方案，待用户确认后再大规模修改代码。\n")
	} else {
		sb.WriteString("5. 【运行期非必要不打扰原则】需求核心信息已在创建阶段由用户确认，编码运行期间请保持高度自治，不要因常规实现细节、界面样式微调、文案措辞或可合理推断的业务边界调用 ask_user 或 request_plan_review 中断执行；遇到未细化的细节，请结合项目 design-system.md、现有代码风格与最佳实践自行做出稳妥的默认决策，并在最终交付总结中向用户说明。仅在遇到不可逆的破坏性数据变更、缺失必须由人工提供的外部密钥凭据、或需求存在彻底阻断的硬性矛盾时，才允许暂停向用户确认。\n")
	}
	sb.WriteString("6. 完成编码后，请尽量将构建、类型检查与单元测试合并为一条 run_command 执行以减少往返耗时；优先复用沙箱已预装工具链与缓存，切勿重复安装无关系统软件；遇到报错请定位并一次性修复所有已知错误后再重跑验证。\n")
	sb.WriteString("7. 每次发起工具调用前，用一两句简洁中文说明当前判断与下一步动作，方便用户实时了解进展。\n")

	if g := strings.TrimSpace(req.CodingGuidelines); g != "" {
		sb.WriteString("\n【项目编码规范与附加说明】\n")
		sb.WriteString(g)
		sb.WriteString("\n")
	}
	return sb.String()
}

func buildCodingUserPrompt(req ExecuteRequest) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "需求标题：%s\n", req.Title)
	if d := strings.TrimSpace(req.Description); d != "" {
		fmt.Fprintf(&sb, "需求描述：\n%s\n", d)
	}
	if ins := strings.TrimSpace(req.Instruction); ins != "" {
		fmt.Fprintf(&sb, "本轮指令：\n%s\n", ins)
	}
	return sb.String()
}
