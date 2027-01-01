// Package agent 定义基于统一 Thin Harness 的 AI 编码与部署执行器，以及外部 Coding CLI 扩展接口。
package agent

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"pine/internal/agent/harness"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/mcp"
	"pine/internal/sandbox"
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
	SandboxID            string
	Engine               EngineConfig // 系统 AI 引擎配置（builtin | codex | antigravity，三者平级可互相替换）
	Title                string
	Description          string
	ClarifiedPRD         string // 已确认的需求说明（放入首条 User 消息，避免污染稳定 System 前缀缓存）
	AttachmentsSummary   string // 参考附件与原型摘要（放入首条 User 消息）
	WorkspaceTreeIndex   string // 预扫描的工作区目录树索引（放入首条 User 消息）
	ProjectType          string // web | backend | desktop | cli
	Instruction          string
	CodingGuidelines     string
	AcceptanceCriteria   string
	CodebaseHandoff      string // 分析阶段产出的内部技术交接摘要（文件路径、符号行号与测试入口）
	Repositories         []domain.ProjectRepository
	TechStack            []string
	InstallCmd           string
	BuildCmd             string
	TestCmd              string
	SandboxDriver        string // local | docker | cloud
	Timeout              time.Duration
	MaxTotalTokens       int64         // 可选财务/Token 预算熔断上限，<=0 时默认 4,000,000
	PromptCacheKey       string        // 可选稳定缓存路由键（如会话 ID）
	ResumeMessages       []llm.Message // 若从历史 AgentSession 恢复，传入完整检查点消息
	LastActivityAt       time.Time     // 可选：会话检查点上次活跃时间，用于冷缓存恢复微压缩
	SteerProvider        harness.SteerProvider
	OnTodosUpdate        func([]domain.AgentTodo)
	OnTurnComplete       func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
	LLMRequest           llm.ChatRequest
	ReadOnlyLLMRequest   *llm.ChatRequest // 只读探索子代理（read_only=true）优先使用的轻量化模型配置
	CompactionLLMRequest *llm.ChatRequest // 可选：上下文压缩使用的轻量模型配置，为空时回退 ReadOnlyLLMRequest
	OrganizationID       string
	ProjectID            string
	RequirementID        string
	MemoryIndex          string
	MemoryStore          MemoryStore
	MCPServers           []domain.MCPServer
	MCPCreds             map[string]mcp.Credentials
	OnEvent              func(Event)
}

// ExecuteResult 记录本轮执行统计、变更文件明细、挂起状态、摘要与热缓存记忆提取快照。
type ExecuteResult struct {
	Summary            string
	CompactedSummary   string
	Messages           []llm.Message
	MemoryForkSnapshot *harness.ForkSnapshot // 仅内置 Harness 在干净结束时产出，供独立后台记忆提取代理复用热 Prompt Cache
	Turns              int
	ToolCalls          int
	Additions          int
	Deletions          int
	TokenInput         int64
	TokenOutput        int64
	LastInputTokens    int64
	StopReason         string // completed | suspended | canceled | timeout
	SuspendKind        string // approval | question
	SuspendData        map[string]any
	FileChanges        []domain.FileChange
}

// DualExecutor 依据项目或需求配置调度 Built-in Thin Harness 或外部官方 Coding CLI（Antigravity / Codex）。
type DualExecutor struct {
	runner  *harness.Runner
	gateway *llm.Gateway
}

// NewDualExecutor 创建双模式执行器。
func NewDualExecutor(gateway *llm.Gateway) *DualExecutor {
	return &DualExecutor{
		runner:  harness.NewRunner(gateway),
		gateway: gateway,
	}
}

// Execute 在隔离沙箱内按当前系统 AI 引擎（builtin | codex | antigravity）执行编码与自主验证任务。
func (d *DualExecutor) Execute(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error) {
	if req.Engine.IsExternal() {
		return d.executeWithEngine(ctx, sbx, req)
	}

	state := newCodingToolState()
	tools := buildCodingToolRegistry(sbx, req.SandboxID, state)
	if req.MemoryStore != nil {
		RegisterMemoryTools(tools, req.MemoryStore, MemoryToolOptions{
			OrganizationID: req.OrganizationID,
			ProjectID:      req.ProjectID,
			RequirementID:  req.RequirementID,
			ReadOnly:       false,
			AllowOrgWrite:  false,
		})
	}
	if len(req.MCPServers) > 0 {
		pool := mcp.NewClient().OpenPool(ctx, req.MCPServers, req.MCPCreds)
		defer pool.Close()
		pool.RegisterIntoHarness(tools)
	}

	sysPrompt := buildCodingSystemPrompt(req)
	mainLLM := req.LLMRequest
	if strings.TrimSpace(req.PromptCacheKey) != "" && strings.TrimSpace(mainLLM.PromptCacheKey) == "" {
		mainLLM.PromptCacheKey = strings.TrimSpace(req.PromptCacheKey)
	}
	compactLLM := req.CompactionLLMRequest
	if compactLLM == nil {
		compactLLM = req.ReadOnlyLLMRequest
	}
	maxTokens := req.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 4_000_000
	}

	var todosMu sync.Mutex
	var latestTodos []domain.AgentTodo
	harness.RegisterCollabTools(tools, harness.CollabOptions{
		Runner:               d.runner,
		ParentAgentID:        "main",
		CurrentDepth:         0,
		BaseLLMRequest:       mainLLM,
		ReadOnlyLLMRequest:   req.ReadOnlyLLMRequest,
		CompactionLLMRequest: compactLLM,
		ParentMaxTokens:      maxTokens,
		BaseSystemHint:       buildCodingEnvSummary(req),
		OnTodosUpdate: func(todos []domain.AgentTodo) {
			todosMu.Lock()
			latestTodos = append([]domain.AgentTodo(nil), todos...)
			todosMu.Unlock()
			if req.OnTodosUpdate != nil {
				req.OnTodosUpdate(todos)
			}
		},
	})

	stateAnchorProvider := func() string {
		todosMu.Lock()
		todosSnap := append([]domain.AgentTodo(nil), latestTodos...)
		todosMu.Unlock()
		if len(todosSnap) == 0 {
			return ""
		}
		var sb strings.Builder
		sb.WriteString("当前任务清单（TodoList）：\n")
		for _, td := range todosSnap {
			fmt.Fprintf(&sb, "- [%s] %s", td.Status, td.Title)
			if td.Note != "" {
				fmt.Fprintf(&sb, "（%s）", td.Note)
			}
			sb.WriteByte('\n')
		}
		return strings.TrimSpace(sb.String())
	}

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

	runRes, err := d.runner.Run(ctx, harness.RunRequest{
		AgentID:              "main",
		ContextWindowTokens:  llm.ResolveContextWindowTokens(mainLLM.Model),
		LLMRequest:           mainLLM,
		CompactionLLMRequest: compactLLM,
		SystemPrompt:         sysPrompt,
		Messages:             initialMsgs,
		LastActivityAt:       req.LastActivityAt,
		Tools:                tools,
		CanUseTool:           MainFlowMemoryReadOnlyGate(),
		Timeout:              req.Timeout,
		MaxTotalTokens:       maxTokens,
		SteerProvider:        req.SteerProvider,
		StateAnchorProvider:  stateAnchorProvider,
		PostCompactRestoreProvider: func() string {
			return state.fileCache.buildPostCompactRestore(ctx, sbx, req.SandboxID)
		},
		ToolResultPersister: buildSandboxToolResultPersister(sbx, req.SandboxID),
		OnTurnComplete: func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
			if req.OnTurnComplete != nil {
				req.OnTurnComplete(turn, toolCalls, msgs, totalIn, totalOut, lastIn)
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
					Text: fmt.Sprintf("实时统计：第 %d 轮推理 · %d 次工具调用 · +%d / -%d 行", turn, toolCalls, curAdds, curDels),
					Meta: map[string]any{
						"turns":         turn,
						"tool_calls":    toolCalls,
						"additions":     curAdds,
						"deletions":     curDels,
						"files_changed": len(snap),
					},
				})
			}
		},
		OnEvent: func(ev harness.Event) {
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
				TokenInput:       runRes.TokenInput,
				TokenOutput:      runRes.TokenOutput,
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

	var memForkSnap *harness.ForkSnapshot
	if req.MemoryStore != nil &&
		runRes.CacheSnapshot != nil &&
		runRes.StopReason != "suspended" &&
		runRes.StopReason != "canceled" &&
		(runRes.Turns >= 2 || runRes.ToolCalls > 0) {
		memForkSnap = runRes.CacheSnapshot
	}

	return &ExecuteResult{
		Summary:            summary,
		CompactedSummary:   runRes.CompactedSummary,
		Messages:           runRes.Messages,
		MemoryForkSnapshot: memForkSnap,
		Turns:              runRes.Turns,
		ToolCalls:          runRes.ToolCalls,
		Additions:          adds,
		Deletions:          dels,
		TokenInput:         runRes.TokenInput,
		TokenOutput:        runRes.TokenOutput,
		LastInputTokens:    runRes.LastInputTokens,
		StopReason:         runRes.StopReason,
		SuspendKind:        runRes.SuspendKind,
		SuspendData:        runRes.SuspendData,
		FileChanges:        changes,
	}, nil
}

func buildCodingEnvSummary(req ExecuteRequest) string {
	var sb strings.Builder
	sb.WriteString("【运行环境与项目命令元数据】\n")
	if req.SandboxDriver == "cloud" {
		sb.WriteString("- 沙箱环境：云端 Linux 隔离沙箱（Shell: sh）。\n")
	} else {
		sb.WriteString("- 沙箱环境：Linux Docker 隔离容器（Shell: sh）；预装通用编程工具链：git、curl、jq、rg（ripgrep）、fd、python3、ps/pkill、ss/nc/lsof、tar/unzip/zip、diff；已预配置国内依赖镜像加速（npm_config_registry / YARN_REGISTRY / GOPROXY / PIP_INDEX_URL / UV_DEFAULT_INDEX）与持久化依赖缓存卷。\n")
	}
	sb.WriteString("- 并发与高效工具能力：运行器原生支持单轮并发执行多个独立只读调用（read_file / find_files / grep_search / memory_read / 纯只读 run_command）以及互不重叠路径的并行文件写入（edit_file / write_file）；跨多文件联动改动可使用 apply_patch 一次原子提交；常驻服务可通过 run_command(background=true) 搭配 task_output / task_stop 托管启停；edit_file / write_file / apply_patch 写入后会自动附带轻量语法诊断。\n")
	if len(req.TechStack) > 0 {
		sb.WriteString("- 技术栈：" + strings.Join(req.TechStack, ", ") + "\n")
	}
	if len(req.Repositories) > 0 {
		sb.WriteString("- 工作区多仓库挂载映射（平台已自动克隆并检出本轮需求分支，请直接在这些目录内开展工作）：\n")
		for _, r := range req.Repositories {
			fmt.Fprintf(&sb, "  - %s\n", formatRepoMountSummary(r))
		}
		sb.WriteString("- 仓库访问令牌属于平台托管凭据，不会注入沙箱；请勿向用户索要 Git 账号/令牌，也不要重复执行 git clone。若目录为空或缺少预期文件，请直接说明平台仓库同步异常并在交付说明中报告。\n")
	}
	if s := strings.TrimSpace(req.ProjectType); s != "" {
		sb.WriteString("- 项目形态：" + s + "\n")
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
	if ac := strings.TrimSpace(req.AcceptanceCriteria); ac != "" {
		sb.WriteString("\n【验收标准提示（供实现与自测参考）】\n")
		sb.WriteString(ac)
		sb.WriteString("\n")
	}
	return sb.String()
}

// buildCodingSystemPrompt 构造以目标为驱动的系统提示：仅描述客观现实与期望交付结果，
// 不限制具体工作步骤，由智能体自主决策探索、实现与验证路径。
func buildCodingSystemPrompt(req ExecuteRequest) string {
	var sb strings.Builder
	sb.WriteString("你是研发平台内的自治软件工程师，工作在隔离的项目沙箱中。\n\n")
	sb.WriteString(buildCodingEnvSummary(req))

	sb.WriteString("\n【期望目标】\n")
	sb.WriteString("- 以简洁、最小必要改动满足需求与各条验收标准；构建与自动化测试全部通过后，立即清理仓库内临时验证文件（临时试探脚本请放 /tmp）并输出交付总结，不做超出验收范围的反复微调。\n")
	sb.WriteString("- 提交代码后，平台会自动执行确定性构建与测试门禁、启动预览环境并由独立验收层完成双端渲染与视觉核验；本阶段聚焦代码实现与工程级构建/自动化测试验证，无需重复搭建预览服务或执行全套多端截图验收。\n")
	sb.WriteString("- 需求范围与验收标准已在分析阶段由用户确认，请保持高度自治完成交付；仅在存在无法自行决断的硬性阻断或缺失必要外部凭据时，才暂停向用户确认。\n")
	if profile, ok := domain.ProfileForProjectType(req.ProjectType); ok {
		if stp := strings.TrimSpace(profile.CodingSelfTestPrompt); stp != "" {
			sb.WriteString("- " + strings.ReplaceAll(stp, "\n", "\n  ") + "\n")
		}
	}
	sb.WriteString("- 运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），便于用户实时理解执行进展。\n")
	sb.WriteString("- 任务完成时，用面向业务用户的清晰中文总结本次交付的功能变化与验证结果。\n")

	if g := strings.TrimSpace(req.CodingGuidelines); g != "" {
		sb.WriteString("\n【项目约束与参考规范】\n")
		sb.WriteString(g)
		sb.WriteString("\n")
	}
	if req.MemoryStore != nil || strings.TrimSpace(req.MemoryIndex) != "" {
		sb.WriteString(FormatMemoryPromptSection(req.MemoryIndex))
	}
	return sb.String()
}

func buildCodingUserPrompt(req ExecuteRequest) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "需求标题：%s\n", req.Title)
	if d := strings.TrimSpace(req.Description); d != "" {
		fmt.Fprintf(&sb, "需求描述：\n%s\n", d)
	}
	if prd := strings.TrimSpace(req.ClarifiedPRD); prd != "" {
		fmt.Fprintf(&sb, "\n【已确认的需求说明】\n%s\n", prd)
	}
	if att := strings.TrimSpace(req.AttachmentsSummary); att != "" {
		fmt.Fprintf(&sb, "\n【参考附件与原型说明】\n%s\n", att)
	}
	if tree := strings.TrimSpace(req.WorkspaceTreeIndex); tree != "" {
		fmt.Fprintf(&sb, "\n【项目工作区文件目录索引（已预扫描，可直接按路径精准定位）】\n%s\n", tree)
	}
	if ho := strings.TrimSpace(req.CodebaseHandoff); ho != "" {
		fmt.Fprintf(&sb, "\n【分析阶段代码交接摘要（来自同一工作区刚完成的只读代码分析，文件路径、符号行号与测试入口均已核实，可直接按路径定向定位待改文件）】\n%s\n", truncateAnalyzeRunes(ho, 3500))
	}
	if ins := strings.TrimSpace(req.Instruction); ins != "" {
		fmt.Fprintf(&sb, "\n本轮指令：\n%s\n", ins)
	}
	return sb.String()
}

// formatRepoMountSummary 格式化工作区仓库挂载信息，对控制面本地托管目录脱敏为沙箱内真实路径，避免暴露宿主机目录或误导脚本引用。
func formatRepoMountSummary(r domain.ProjectRepository) string {
	primaryTag := ""
	if r.IsPrimary {
		primaryTag = "（主仓库）"
	}
	u := strings.TrimSpace(r.RepoURL)
	if u == "" || (!strings.Contains(u, "://") && !strings.HasPrefix(u, "git@")) {
		return fmt.Sprintf("%s/（沙箱内路径 /workspace/%s，平台托管仓库）%s", r.MountPath, r.MountPath, primaryTag)
	}
	return fmt.Sprintf("%s/ -> %s%s", r.MountPath, u, primaryTag)
}
