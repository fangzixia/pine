// Package builtin 实现 Pine 自研内置系统 AI 引擎（Thin Harness + 沙箱编码工具 + 长期记忆），
// 与 codex / antigravity / codebuddy / cursor 四大外部引擎共同实现 engine.Driver 统一接口。
package builtin

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/mcp"
)

// Driver 为 Pine 自研内置 Thin Harness 引擎驱动。
type Driver struct{}

// New 创建 Pine 自研内置引擎驱动实例。
func New() *Driver { return &Driver{} }

// Name 返回规范引擎标识。
func (*Driver) Name() string { return domain.SystemEngineBuiltin }

// DisplayName 返回面向界面与日志的引擎名称。
func (*Driver) DisplayName() string { return "Pine 内置 Harness" }

// RunSpec 描述一次内置 Harness 引擎执行的白盒会话参数（工具裁剪、多模态消息、长期记忆、MCP 与子代理协作）。
type RunSpec struct {
	AgentID              string
	LLMRequest           llm.ChatRequest
	ReadOnlyLLMRequest   *llm.ChatRequest
	CompactionLLMRequest *llm.ChatRequest
	SystemPrompt         string
	Messages             []llm.Message
	PromptCacheKey       string
	LastActivityAt       time.Time
	MaxTotalTokens       int64
	SoftDeadlineLead     time.Duration
	RequireToolStop      bool
	DisableSandboxTools  bool
	ExcludeTools         []string
	RegisterExtraTools   func(reg *harness.Registry, state *CodingToolState)
	AllowCollab          bool
	CollabSystemHint     string
	MemoryStore          MemoryStore
	MemoryOrgID          string
	MemoryProjectID      string
	MemoryRequirementID  string
	MemoryReadOnly       bool
	CanUseTool           func(name string, args map[string]any) (allowed bool, reason string)
	MCPServers           []domain.MCPServer
	MCPCreds             map[string]mcp.Credentials
	ToolState            *CodingToolState
	EnableStatsEvent     bool
	CaptureMemoryFork    bool
	OnTurnComplete       func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
}

// RunMeta 保存内置 Harness 引擎返回的白盒扩展元数据。
type RunMeta struct {
	Messages           []llm.Message
	CompactedSummary   string
	MemoryForkSnapshot *harness.ForkSnapshot
	SuspendKind        string
	SuspendData        map[string]any
	Additions          int
	Deletions          int
}

// Run 通过内置 Thin Harness 执行任务，完整支持沙箱编码工具、MCP、长期记忆、子代理协作与实时 SteerProvider。
func (*Driver) Run(ctx context.Context, env *engine.ExecEnv, _ engine.Config, opts engine.RunOpts) (*engine.RunResult, error) {
	spec, ok := opts.Builtin.(*RunSpec)
	if !ok || spec == nil {
		return nil, errors.New("内置 Harness 引擎缺少执行规格（builtin.RunSpec）")
	}
	if env.Gateway == nil {
		return nil, errors.New("内置 Harness 引擎缺少 LLM Gateway")
	}

	runner := harness.NewRunner(env.Gateway)
	state := spec.ToolState
	if state == nil {
		state = NewCodingToolState()
	}

	tools := harness.NewRegistry()
	if !spec.DisableSandboxTools && env.Sandbox != nil && strings.TrimSpace(env.SandboxID) != "" {
		base := BuildCodingToolRegistry(env.Sandbox, env.SandboxID, state)
		if len(spec.ExcludeTools) > 0 {
			tools = base.CloneExcluding(spec.ExcludeTools...)
		} else if opts.ReadOnly {
			tools = base.CloneExcluding("edit_file", "write_file", "apply_patch", "run_command", "task_output", "task_stop")
		} else {
			tools = base
		}
	}
	if spec.RegisterExtraTools != nil {
		spec.RegisterExtraTools(tools, state)
	}
	if spec.MemoryStore != nil {
		RegisterMemoryTools(tools, spec.MemoryStore, MemoryToolOptions{
			OrganizationID: spec.MemoryOrgID,
			ProjectID:      spec.MemoryProjectID,
			RequirementID:  spec.MemoryRequirementID,
			ReadOnly:       spec.MemoryReadOnly,
			AllowOrgWrite:  false,
		})
	}
	if len(spec.MCPServers) > 0 {
		pool := mcp.NewClient().OpenPool(ctx, spec.MCPServers, spec.MCPCreds)
		defer pool.Close()
		pool.RegisterIntoHarness(tools)
	}

	mainLLM := spec.LLMRequest
	if strings.TrimSpace(spec.PromptCacheKey) != "" && strings.TrimSpace(mainLLM.PromptCacheKey) == "" {
		mainLLM.PromptCacheKey = strings.TrimSpace(spec.PromptCacheKey)
	}
	compactLLM := spec.CompactionLLMRequest
	if compactLLM == nil {
		compactLLM = spec.ReadOnlyLLMRequest
	}
	maxTokens := spec.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 4_000_000
	}
	agentID := strings.TrimSpace(spec.AgentID)
	if agentID == "" {
		agentID = "main"
	}

	var stateAnchorProvider func() string
	if spec.AllowCollab {
		var todosMu sync.Mutex
		var latestTodos []domain.AgentTodo
		harness.RegisterCollabTools(tools, harness.CollabOptions{
			Runner:               runner,
			ParentAgentID:        agentID,
			CurrentDepth:         0,
			BaseLLMRequest:       mainLLM,
			ReadOnlyLLMRequest:   spec.ReadOnlyLLMRequest,
			CompactionLLMRequest: compactLLM,
			ParentMaxTokens:      maxTokens,
			BaseSystemHint:       spec.CollabSystemHint,
			OnTodosUpdate: func(todos []domain.AgentTodo) {
				todosMu.Lock()
				latestTodos = append([]domain.AgentTodo(nil), todos...)
				todosMu.Unlock()
				if opts.OnTodosUpdate != nil {
					opts.OnTodosUpdate(todos)
				}
			},
		})
		stateAnchorProvider = func() string {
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
	}

	msgs := spec.Messages
	if len(msgs) == 0 && strings.TrimSpace(opts.Prompt) != "" {
		msgs = []llm.Message{{Role: "user", Content: opts.Prompt}}
	}

	var restoreFn func() string
	if !spec.DisableSandboxTools && env.Sandbox != nil && strings.TrimSpace(env.SandboxID) != "" {
		restoreFn = func() string {
			return state.BuildPostCompactRestore(ctx, env.Sandbox, env.SandboxID)
		}
	}
	var persister harness.ToolResultPersister
	if env.Sandbox != nil && strings.TrimSpace(env.SandboxID) != "" {
		persister = BuildSandboxToolResultPersister(env.Sandbox, env.SandboxID)
	}

	var steerFn harness.SteerProvider
	if opts.SteerProvider != nil {
		steerFn = harness.SteerProvider(opts.SteerProvider)
	}

	runRes, err := runner.Run(ctx, harness.RunRequest{
		AgentID:                    agentID,
		ContextWindowTokens:        llm.ResolveContextWindowTokens(mainLLM.Model),
		LLMRequest:                 mainLLM,
		CompactionLLMRequest:       compactLLM,
		SystemPrompt:               spec.SystemPrompt,
		Messages:                   msgs,
		LastActivityAt:             spec.LastActivityAt,
		Tools:                      tools,
		CanUseTool:                 spec.CanUseTool,
		Timeout:                    opts.Timeout,
		SoftDeadlineLead:           spec.SoftDeadlineLead,
		MaxTotalTokens:             maxTokens,
		RequireToolStop:            spec.RequireToolStop,
		SteerProvider:              steerFn,
		StateAnchorProvider:        stateAnchorProvider,
		PostCompactRestoreProvider: restoreFn,
		ToolResultPersister:        persister,
		OnTurnComplete: func(turn int, toolCalls int, turnMsgs []llm.Message, totalIn, totalOut, lastIn int64) {
			if spec.OnTurnComplete != nil {
				spec.OnTurnComplete(turn, toolCalls, turnMsgs, totalIn, totalOut, lastIn)
			}
			if spec.EnableStatsEvent && env.Emit != nil {
				snap := state.Snapshot()
				var curAdds, curDels int
				for _, fc := range snap {
					curAdds += fc.Additions
					curDels += fc.Deletions
				}
				env.Emit(engine.Event{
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
			if env.Emit != nil {
				env.Emit(engine.Event{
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

	changes := state.Snapshot()
	var adds, dels int
	for _, fc := range changes {
		adds += fc.Additions
		dels += fc.Deletions
	}
	if runRes == nil {
		return nil, err
	}

	var memForkSnap *harness.ForkSnapshot
	if spec.CaptureMemoryFork &&
		spec.MemoryStore != nil &&
		runRes.CacheSnapshot != nil &&
		runRes.StopReason != "suspended" &&
		runRes.StopReason != "canceled" &&
		(runRes.Turns >= 2 || runRes.ToolCalls > 0) {
		memForkSnap = runRes.CacheSnapshot
	}

	out := &engine.RunResult{
		Output:          runRes.Summary,
		Turns:           runRes.Turns,
		ToolCalls:       runRes.ToolCalls,
		TokenInput:      runRes.TokenInput,
		CachedTokens:    runRes.Metrics.CachedInputTokens,
		TokenOutput:     runRes.TokenOutput,
		LastInputTokens: runRes.LastInputTokens,
		StopReason:      runRes.StopReason,
		FileChanges:     changes,
		BuiltinMeta: &RunMeta{
			Messages:           runRes.Messages,
			CompactedSummary:   runRes.CompactedSummary,
			MemoryForkSnapshot: memForkSnap,
			SuspendKind:        runRes.SuspendKind,
			SuspendData:        runRes.SuspendData,
			Additions:          adds,
			Deletions:          dels,
		},
	}
	return out, err
}
