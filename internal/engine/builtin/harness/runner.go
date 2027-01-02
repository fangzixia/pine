// Package harness 实现任务无关的统一 Thin Agent Harness 内核：
// 负责无固定轮次限制的自治推理循环、流式工具预执行与同批级联取消、物理与财务底线守卫、
// 冷热分离微压缩、同前缀缓存复用语义压缩、Prompt Cache 击穿监控、大工具输出落盘预算、
// max_tokens 阶梯升级与软信号注入。
// Coding、Analyze、Verify、Deploy 及未来任意 AI 任务均通过可插拔工具集与领域上下文运行在同一内核上。
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"pine/internal/llm"
)

const (
	defaultRunTimeout        = 30 * time.Minute
	maxBatchImages           = 4    // 单轮最多附带 4 张工具截图，超限时显式告知模型避免静默丢图
	streamFlushLineLength    = 1800 // 合并流式思考/正文输出，降低 job_logs 数据库写放大 70%+（工具调用前与回合结束立即落盘）
	streamFlushMinNewlineLen = 600
	maxTruncationContinues   = 3 // 输出被 max_tokens/incomplete 截断时自动续跑的最大连续次数
	maxToolStopNudges        = 2 // RequireToolStop 模式下模型忘记调用提交工具时的最大挽回次数
	softBudgetWarnRatio      = 85
)

var (
	errSigUUIDRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	errSigTimeRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	errSigNumRe  = regexp.MustCompile(`\b\d{2,}\b`)
)

// sharedTokenBudget 在主循环与全部嵌套子 Agent 之间实时共享累计 Token 消耗，
// 消除子 Agent 消耗脱离父会话 MaxTotalTokens 预算熔断监控的盲区。
type sharedTokenBudget struct {
	input  atomic.Int64
	output atomic.Int64
}

func (b *sharedTokenBudget) Add(in, out int64) {
	if b == nil {
		return
	}
	if in > 0 {
		b.input.Add(in)
	}
	if out > 0 {
		b.output.Add(out)
	}
}

func (b *sharedTokenBudget) Input() int64 {
	if b == nil {
		return 0
	}
	return b.input.Load()
}

func (b *sharedTokenBudget) Output() int64 {
	if b == nil {
		return 0
	}
	return b.output.Load()
}

func (b *sharedTokenBudget) Total() int64 {
	if b == nil {
		return 0
	}
	return b.input.Load() + b.output.Load()
}

type runRuntimeCtxKey struct{}

// runRuntimeContext 随 context.Context 透传给工具原语（如 spawn_subagent），
// 保证任意深度调用都能读取实时递归深度、父身份、共享预算、运行时权限拦截器与缓存共享 Fork 快照。
type runRuntimeContext struct {
	agentID             string
	depth               int
	isForkChild         bool
	forkReadOnly        bool
	canUseTool          func(name string, args map[string]any) (allowed bool, reason string)
	sharedBudget        *sharedTokenBudget
	toolResultPersister ToolResultPersister
	contextWindowTokens int64
	forkSnapshot        func() (sysPrompt string, msgs []llm.Message, reg *Registry)
}

func withRuntimeContext(ctx context.Context, rt *runRuntimeContext) context.Context {
	return context.WithValue(ctx, runRuntimeCtxKey{}, rt)
}

func runtimeContextFrom(ctx context.Context) *runRuntimeContext {
	if ctx == nil {
		return nil
	}
	rt, _ := ctx.Value(runRuntimeCtxKey{}).(*runRuntimeContext)
	return rt
}

// Event 表示 Agent Harness 执行过程中产生的一条结构化流式事件。
type Event struct {
	Kind          string         `json:"kind"`                      // ai | read | search | edit | create | cmd | ok | err | info | todo | plan | question | compact | steer | subagent_start | subagent_end | metrics
	Text          string         `json:"text"`                      // 面向用户展示的中文进度文本
	AgentID       string         `json:"agent_id,omitempty"`        // 产生事件的 Agent 标识（主循环或子 Agent）
	ParentAgentID string         `json:"parent_agent_id,omitempty"` // 父 Agent 标识（子 Agent 时非空）
	ToolName      string         `json:"tool_name,omitempty"`       // 关联的工具名
	Meta          map[string]any `json:"meta,omitempty"`            // 可选结构化扩展载荷
}

// ToolResult 表示单个工具原语的执行结果与循环控制信号。
type ToolResult struct {
	Output      string          // 返回给模型的观察结果文本
	Images      []llm.ImagePart // 可选多模态图片载荷（如无头浏览器页面截图或 MCP 图片）
	IsError     bool            // 是否为错误结果（用于软信号追踪与协议 is_error 标记）
	StopLoop    bool            // 工具主动结束循环（如 finish_deploy / submit_*）
	StopReason  string          // 结束原因标识
	Summary     string          // 若 StopLoop 为 true，可携带最终摘要
	Suspend     bool            // 工具请求挂起会话等待人工交互（如 ask_user / request_plan_review）
	SuspendKind string          // 挂起类型：approval | question
	SuspendData map[string]any  // 挂起载荷（方案 Markdown 或提问内容）
}

// SteerProvider 返回用户运行中注入的待处理纠偏指令列表（读取后清空）。
type SteerProvider func() []string

// ToolCallMetric 记录单个工具在本次运行中的调用次数、失败次数与累计耗时。
type ToolCallMetric struct {
	Calls      int   `json:"calls"`
	Errors     int   `json:"errors"`
	DurationMS int64 `json:"duration_ms"`
}

// RunMetrics 汇总单次 Harness 运行的可观测遥测画像。
type RunMetrics struct {
	CachedInputTokens    int64                     `json:"cached_input_tokens"`
	CacheHitRate         float64                   `json:"cache_hit_rate"`
	CacheBreaks          int                       `json:"cache_breaks,omitempty"`
	CompactionCount      int                       `json:"compaction_count"`
	CacheForkCompactions int                       `json:"cache_fork_compactions,omitempty"`
	ColdClearedOutputs   int                       `json:"cold_cleared_outputs,omitempty"`
	PersistedOutputs     int                       `json:"persisted_outputs,omitempty"`
	MaxTokensEscalations int                       `json:"max_tokens_escalations,omitempty"`
	TruncationContinues  int                       `json:"truncation_continues"`
	ToolStopNudges       int                       `json:"tool_stop_nudges"`
	StreamPreExecHits    int                       `json:"stream_pre_exec_hits,omitempty"`
	VisionFallback       bool                      `json:"vision_fallback,omitempty"`
	WebSearchFallback    bool                      `json:"web_search_fallback,omitempty"`
	ToolStats            map[string]ToolCallMetric `json:"tool_stats,omitempty"`
}

// RunRequest 描述一次交由 Thin Harness 执行的自治任务请求。
type RunRequest struct {
	AgentID                    string
	ParentAgentID              string
	Depth                      int              // 当前递归深度（主循环为 0，用于防无限递归）
	MaxTurns                   int              // 可选最大推理轮次上限（<=0 表示无固定轮次上限，主要用于后台 Fork 子代理收敛）
	ContextWindowTokens        int64            // 可选模型物理上下文窗口大小，<=0 时按模型名称自动解析
	MaxTotalTokens             int64            // 可选财务/Token 预算熔断上限（含子 Agent 实时累计），<=0 表示不启用硬熔断
	RequireToolStop            bool             // 若为 true，模型必须通过 StopLoop=true 的提交工具收口，纯文本退出时自动挽回
	LLMRequest                 llm.ChatRequest  // 主推理模型配置
	CompactionLLMRequest       *llm.ChatRequest // 可选：同前缀压缩失败时的降级轻量模型配置
	SystemPrompt               string
	Messages                   []llm.Message // 初始用户消息或历史检查点恢复消息
	LastActivityAt             time.Time     // 可选：会话检查点上次活跃时间，超过缓存 TTL（5m）恢复时触发冷缓存微压缩
	Tools                      *Registry
	CanUseTool                 func(name string, args map[string]any) (allowed bool, reason string) // 可选运行时工具权限拦截器（保持工具 Schema 不变以保护 Prompt Cache）
	Timeout                    time.Duration                                                        // 单次运行绝对物理超时，<=0 时默认 30 分钟
	SoftDeadlineLead           time.Duration                                                        // 可选软截止提前量：距超时仅剩该时长时注入一次收口提示
	SteerProvider              SteerProvider
	StateAnchorProvider        func() string       // 可选：上下文压缩时注入的确定性运行状态锚点（Todos/关键状态）
	PostCompactRestoreProvider func() string       // 可选：上下文压缩后从沙箱自动恢复最近 Top-N 活跃文件内容
	ToolResultPersister        ToolResultPersister // 可选：超大工具输出落盘持久化回调
	OnEvent                    func(Event)
	OnTurnComplete             func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)

	// 以下为包内子 Agent 透传字段（外部调用方无需关心）。
	isForkChild  bool
	forkReadOnly bool
	sharedBudget *sharedTokenBudget
}

// ForkSnapshot 冻结父会话结束瞬间的字节级缓存安全前缀（SystemPrompt / Tools / Messages / Model / PromptCacheKey），
// 供后台独立代理（如热缓存记忆提取）通过 RunForked 复用服务端 Prompt Cache，同时完全隔离主会话历史。
type ForkSnapshot struct {
	SystemPrompt        string
	Messages            []llm.Message
	Tools               *Registry
	LLMRequest          llm.ChatRequest
	ContextWindowTokens int64
}

// ForkRunRequest 描述一次基于父会话 ForkSnapshot 的缓存共享独立子代理运行请求（对标 Claude Code runForkedAgent）。
type ForkRunRequest struct {
	AgentID        string
	ParentAgentID  string
	Snapshot       *ForkSnapshot
	Directive      string                                                               // 追加在父会话末尾的用户指令，不修改任何前置消息以保护 Prompt Cache
	CanUseTool     func(name string, args map[string]any) (allowed bool, reason string) // 运行时权限拦截器，在不改 Tool Schema 前提下收敛子代理能力边界
	MaxTurns       int                                                                  // 最大轮次上限，<=0 时默认 5
	Timeout        time.Duration                                                        // 超时上限，<=0 时默认 45 秒
	MaxTotalTokens int64                                                                // Token 预算上限，<=0 时默认 200,000
	OnEvent        func(Event)
}

// RunResult 汇总一次自治运行的输出、消息历史、Token 用量、遥测指标与终止状态。
type RunResult struct {
	Summary          string
	CompactedSummary string
	Messages         []llm.Message
	CacheSnapshot    *ForkSnapshot // 非 Fork 根运行结束时冻结的缓存共享快照，供紧随其后的后台提取代理复用热缓存
	Turns            int
	ToolCalls        int
	TokenInput       int64
	TokenOutput      int64
	LastInputTokens  int64
	StopReason       string // completed | tool_stop | suspended | canceled | timeout | budget_exceeded | max_turns
	SuspendKind      string
	SuspendData      map[string]any
	Metrics          RunMetrics
}

// Runner 是任务无关的统一 Thin Agent Harness 执行器。
type Runner struct {
	gateway *llm.Gateway
}

// NewRunner 创建统一 Harness 执行器。
func NewRunner(gateway *llm.Gateway) *Runner {
	return &Runner{gateway: gateway}
}

// Run 启动无固定轮次上限的自治工具调用循环，受物理超时与可选财务 Token 预算底线约束。
func (r *Runner) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if r.gateway == nil {
		return nil, errors.New("agent harness 缺少 LLM Gateway")
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	emit := func(ev Event) {
		if req.OnEvent == nil {
			return
		}
		if ev.AgentID == "" {
			ev.AgentID = req.AgentID
		}
		if ev.ParentAgentID == "" {
			ev.ParentAgentID = req.ParentAgentID
		}
		req.OnEvent(ev)
	}

	// 构建系统提示：若挂载了延迟扩展工具，在系统提示末尾一次性附加紧凑目录，整个循环期间保持前缀不可变以保护 Prompt Cache。
	sysPrompt := strings.TrimSpace(req.SystemPrompt)
	if !req.isForkChild && req.Tools != nil && req.Tools.HasDeferred() {
		if catalog := req.Tools.DeferredCatalog(); len(catalog) > 0 {
			var sb strings.Builder
			if sysPrompt != "" {
				sb.WriteString(sysPrompt)
				sb.WriteString("\n\n")
			}
			sb.WriteString("【按需加载扩展工具目录（Deferred Tools）】\n")
			sb.WriteString("以下外部/MCP 工具默认未展开完整参数定义以节省上下文，需要时请先调用 tool_search(query) 检索并激活：\n")
			sb.WriteString(strings.Join(catalog, "\n"))
			sysPrompt = sb.String()
		}
	}

	messages := make([]llm.Message, 0, len(req.Messages)+1)
	if sysPrompt != "" {
		if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
			messages = append(messages, llm.Message{
				Role:    "system",
				Content: sysPrompt,
			})
			messages = append(messages, req.Messages...)
		} else {
			// 会话恢复入口同步刷新首条 system 提示，避免更新后的验收标准、记忆索引与项目规范被历史检查点冻结；
			// 进入单次 Run 循环后前缀保持严格 Append-Only 不可变以保护 Prompt Cache。
			messages = append(messages, req.Messages...)
			messages[0].Content = sysPrompt
		}
	} else {
		messages = append(messages, req.Messages...)
	}

	isRootRun := req.sharedBudget == nil
	budget := req.sharedBudget
	if budget == nil {
		budget = &sharedTokenBudget{}
	}

	cacheMon := newPromptCacheMonitor()
	contentReplaceState := newContentReplacementState()

	// 冷缓存恢复微压缩：若会话暂停恢复时间超过 5 分钟 TTL，服务端缓存必然已过期，
	// 此时在首轮发送前零成本清理早期大工具输出可显著减少冷启动缓存重写成本。
	coldCleared := 0
	if !req.isForkChild && len(messages) > keepRecentMessagesMin+2 && !req.LastActivityAt.IsZero() {
		messages, coldCleared = maybeTimeBasedMicrocompact(messages, req.LastActivityAt, emit)
		if coldCleared > 0 {
			cacheMon.notifyExpectedDrop()
		}
	}

	hasWriteTools := false
	if req.Tools != nil && !req.forkReadOnly {
		_, hasEdit := req.Tools.Get("edit_file")
		_, hasWrite := req.Tools.Get("write_file")
		_, hasPatch := req.Tools.Get("apply_patch")
		hasWriteTools = hasEdit || hasWrite || hasPatch
	}

	result := &RunResult{
		StopReason: "completed",
		Metrics: RunMetrics{
			ColdClearedOutputs: coldCleared,
			ToolStats:          make(map[string]ToolCallMetric),
		},
	}

	// ownTokenIn / ownTokenOut 追踪当前 Run 自身（不含子 Agent）的直接消耗；
	// 根 Run 对外汇总返回 budget（自身 + 全部子 Agent），子 Agent 返回自身消耗，彻底避免重复累计。
	var ownTokenIn, ownTokenOut int64
	syncResultTokens := func() {
		if isRootRun {
			result.TokenInput = budget.Input()
			result.TokenOutput = budget.Output()
		} else {
			result.TokenInput = ownTokenIn
			result.TokenOutput = ownTokenOut
		}
	}

	emitMetrics := func() {
		syncResultTokens()
		result.Metrics.CacheBreaks = cacheMon.breakCount
		if ownTokenIn > 0 {
			result.Metrics.CacheHitRate = float64(result.Metrics.CachedInputTokens) / float64(ownTokenIn)
		}
		emit(Event{
			Kind: "metrics",
			Text: fmt.Sprintf("Harness 运行画像：%d 轮 · %d 次工具 · 缓存命中 %.0f%% · 压缩 %d 次 · 落盘 %d 次",
				result.Turns, result.ToolCalls, result.Metrics.CacheHitRate*100, result.Metrics.CompactionCount, result.Metrics.PersistedOutputs),
			Meta: map[string]any{
				"turns":                  result.Turns,
				"tool_calls":             result.ToolCalls,
				"token_input":            result.TokenInput,
				"cached_input_tokens":    result.Metrics.CachedInputTokens,
				"cache_hit_rate":         result.Metrics.CacheHitRate,
				"cache_breaks":           result.Metrics.CacheBreaks,
				"token_output":           result.TokenOutput,
				"compaction_count":       result.Metrics.CompactionCount,
				"cache_fork_compactions": result.Metrics.CacheForkCompactions,
				"cold_cleared_outputs":   result.Metrics.ColdClearedOutputs,
				"persisted_outputs":      result.Metrics.PersistedOutputs,
				"max_tokens_escalations": result.Metrics.MaxTokensEscalations,
				"truncation_continues":   result.Metrics.TruncationContinues,
				"tool_stop_nudges":       result.Metrics.ToolStopNudges,
				"stream_pre_exec_hits":   result.Metrics.StreamPreExecHits,
				"vision_fallback":        result.Metrics.VisionFallback,
				"web_search_fallback":    result.Metrics.WebSearchFallback,
				"stop_reason":            result.StopReason,
				"tool_stats":             result.Metrics.ToolStats,
			},
		})
	}
	defer emitMetrics()

	startedAt := time.Now()
	deadline := startedAt.Add(timeout)
	softLead := req.SoftDeadlineLead
	if softLead <= 0 && timeout >= 2*time.Minute {
		softLead = min(45*time.Second, timeout/4)
	}
	softDeadlineWarned := false
	softBudgetWarned := false
	var lastErrSig string
	var lastErrText string
	repeatErrCount := 0
	anyErrStreak := 0
	noEditStreak := 0
	hasEditedAnyFile := false
	fileEditCount := make(map[string]int)
	var steerHistory []string
	totalEdits := 0
	totalCmds := 0
	totalScreenshots := 0
	visionDisabled := false
	webSearchDisabled := false
	readRepeatCount := make(map[string]int)
	readThrashWarned := false
	truncationStreak := 0
	toolStopNudgeCount := 0
	consecutiveCompactionFailures := 0
	maxTokensOverride := req.LLMRequest.MaxTokens

	buildStateAnchor := func() string {
		var parts []string
		if req.StateAnchorProvider != nil {
			if ext := strings.TrimSpace(req.StateAnchorProvider()); ext != "" {
				parts = append(parts, ext)
			}
		}
		if req.Tools != nil {
			if activated := req.Tools.ActivatedDeferredNames(); len(activated) > 0 {
				parts = append(parts, "已激活的扩展工具："+strings.Join(activated, "、"))
			}
		}
		if len(fileEditCount) > 0 {
			paths := make([]string, 0, len(fileEditCount))
			for p := range fileEditCount {
				paths = append(paths, p)
			}
			slices.Sort(paths)
			var sb strings.Builder
			sb.WriteString("本会话已改动文件：")
			for idx, p := range paths {
				if idx > 0 {
					sb.WriteString("、")
				}
				fmt.Fprintf(&sb, "%s(%d次)", p, fileEditCount[p])
			}
			parts = append(parts, sb.String())
		}
		if len(steerHistory) > 0 {
			parts = append(parts, "用户运行中纠偏指令：\n- "+strings.Join(steerHistory, "\n- "))
		}
		if lastErrText != "" {
			parts = append(parts, "最近未解决报错："+TruncateHeadTail(lastErrText, 400))
		}
		return strings.Join(parts, "\n")
	}

	applyCompaction := func(toolDefs []llm.ToolDef, force bool) bool {
		if !force && consecutiveCompactionFailures >= maxConsecutiveCompactionFailures {
			return false
		}
		baseCompactReq := req.LLMRequest
		if webSearchDisabled {
			baseCompactReq.EnableWebSearch = false
		}
		cr := r.compactMessages(
			runCtx,
			baseCompactReq,
			req.CompactionLLMRequest,
			toolDefs,
			buildStateAnchor(),
			req.PostCompactRestoreProvider,
			messages,
			emit,
		)
		ownTokenIn += cr.tokenInput
		ownTokenOut += cr.tokenOutput
		budget.Add(cr.tokenInput, cr.tokenOutput)
		result.Metrics.CachedInputTokens += cr.cachedInputTokens
		if cr.failed {
			consecutiveCompactionFailures++
			if consecutiveCompactionFailures >= maxConsecutiveCompactionFailures {
				emit(Event{
					Kind: "info",
					Text: fmt.Sprintf("上下文压缩连续失败 %d 次，已触发压缩熔断跳过后续自动压缩尝试", consecutiveCompactionFailures),
				})
			}
			return false
		}
		consecutiveCompactionFailures = 0
		messages = cr.messages
		result.LastInputTokens = estimateRequestTokens(messages, toolDefs)
		if cr.didSemantic {
			result.Metrics.CompactionCount++
			if cr.usedCacheFork {
				result.Metrics.CacheForkCompactions++
			}
			cacheMon.notifyExpectedDrop()
		}
		if cr.summary != "" {
			result.CompactedSummary = cr.summary
		}
		return cr.didSemantic
	}

	// 将运行期上下文绑定到 toolCtx，供子 Agent 派生与运行时权限拦截动态读取。
	toolCtx := withRuntimeContext(runCtx, &runRuntimeContext{
		agentID:             req.AgentID,
		depth:               req.Depth,
		isForkChild:         req.isForkChild,
		forkReadOnly:        req.forkReadOnly,
		canUseTool:          req.CanUseTool,
		sharedBudget:        budget,
		toolResultPersister: req.ToolResultPersister,
		contextWindowTokens: req.ContextWindowTokens,
		forkSnapshot: func() (string, []llm.Message, *Registry) {
			return sysPrompt, slicesCloneMessages(messages), req.Tools
		},
	})

	captureCacheSnapshot := func() {
		if req.isForkChild || len(messages) == 0 {
			return
		}
		// 仅在消息序列闭合（不以未返回结果的 assistant.ToolCalls 结尾）时冻结快照，确保后续 Fork 可直接追加用户指令。
		last := messages[len(messages)-1]
		if last.Role == "assistant" && len(last.ToolCalls) > 0 {
			return
		}
		snapLLM := req.LLMRequest
		snapLLM.Messages = nil
		snapLLM.Tools = nil
		if webSearchDisabled {
			snapLLM.EnableWebSearch = false
		}
		if maxTokensOverride > 0 {
			snapLLM.MaxTokens = maxTokensOverride
		}
		var toolsClone *Registry
		if req.Tools != nil {
			toolsClone = req.Tools.Clone()
		}
		result.CacheSnapshot = &ForkSnapshot{
			SystemPrompt:        sysPrompt,
			Messages:            slicesCloneMessages(messages),
			Tools:               toolsClone,
			LLMRequest:          snapLLM,
			ContextWindowTokens: req.ContextWindowTokens,
		}
	}

	for turn := 1; ; turn++ {
		if req.MaxTurns > 0 && turn > req.MaxTurns {
			result.Messages = messages
			result.StopReason = "max_turns"
			break
		}
		if err := runCtx.Err(); err != nil {
			result.Messages = messages
			if errors.Is(err, context.DeadlineExceeded) {
				result.StopReason = "timeout"
				emit(Event{Kind: "err", Text: fmt.Sprintf("任务达到单次绝对超时上限（%s），已安全停止", timeout)})
			} else {
				result.StopReason = "canceled"
				emit(Event{Kind: "info", Text: "任务已收到停止信号，正在保存当前进度并退出"})
			}
			return result, err
		}

		// 财务/Token 预算熔断检查：根 Run 读取含所有子 Agent 的实时共享总消耗，子 Agent 校验自身配额。
		currentBudgetUsed := ownTokenIn + ownTokenOut
		if isRootRun {
			currentBudgetUsed = budget.Total()
		}
		if req.MaxTotalTokens > 0 && currentBudgetUsed >= req.MaxTotalTokens {
			result.Messages = messages
			result.StopReason = "budget_exceeded"
			emit(Event{
				Kind: "err",
				Text: fmt.Sprintf("任务累计 Token 消耗已达到单次预算上限（%d / %d），已自动熔断停止",
					currentBudgetUsed, req.MaxTotalTokens),
			})
			return result, fmt.Errorf("任务累计 Token 消耗达到预算上限（%d）", req.MaxTotalTokens)
		}

		// 注入运行中用户实时纠偏指令。
		if req.SteerProvider != nil {
			for _, steer := range req.SteerProvider() {
				steer = strings.TrimSpace(steer)
				if steer == "" {
					continue
				}
				steerHistory = append(steerHistory, steer)
				emit(Event{Kind: "steer", Text: "收到用户实时纠偏指令：" + steer})
				messages = append(messages, llm.Message{
					Role:    "user",
					Content: "[用户运行中纠偏指令]\n" + steer,
				})
			}
		}

		result.Turns = turn

		// 动态获取当前工具 Schema（未调用 tool_search 激活新工具时严格稳定不变）。
		var toolDefs []llm.ToolDef
		if req.Tools != nil {
			toolDefs = req.Tools.Defs()
		}

		// 1）历史多模态图片独立执行零 LLM 成本滚动折叠，避免多张截图反复触发整段 LLM 语义压缩死循环；
		if prunedMsgs, prunedCnt := pruneOldHistoryImages(messages); prunedCnt > 0 {
			messages = prunedMsgs
			cacheMon.notifyExpectedDrop()
			emit(Event{
				Kind: "info",
				Text: fmt.Sprintf("历史页面截图已达上限，已自动折叠更早的 %d 张截图原图（保留最新 %d 张及全部文字诊断）", prunedCnt, keepRecentHistoryImages),
			})
		}

		// 2）热缓存循环中绝不原地破坏文本前缀；仅在逼近模型有效工作水位且具备足够早期历史时执行同前缀语义压缩。
		if shouldCompact(messages, toolDefs, result.LastInputTokens, req.ContextWindowTokens, req.LLMRequest.Model) {
			applyCompaction(toolDefs, false)
		}

		emit(Event{Kind: "ai", Text: fmt.Sprintf("✦ 第 %d 轮推理中（%s）...", turn, req.LLMRequest.Model)})

		chatReq := req.LLMRequest
		if webSearchDisabled {
			chatReq.EnableWebSearch = false
		}
		chatReq.Messages = messages
		chatReq.Tools = toolDefs
		if maxTokensOverride > 0 {
			chatReq.MaxTokens = maxTokensOverride
		}

		cacheMon.recordBeforeCall(chatReq.Model, chatReq.Messages, chatReq.Tools)
		streamExec := newStreamingToolExecutor(toolCtx, req.Tools, emit)

		resp, err := r.streamTurn(runCtx, chatReq, streamExec, emit)
		if err != nil && chatReq.EnableWebSearch && !webSearchDisabled && llm.IsWebSearchUnsupportedError(err) && runCtx.Err() == nil {
			// 可恢复错误：上游模型或网关明确拒绝内置联网搜索参数时，自动关闭联网搜索并重试本轮。
			webSearchDisabled = true
			result.Metrics.WebSearchFallback = true
			chatReq.EnableWebSearch = false
			cacheMon.notifyExpectedDrop()
			streamExec.Reset()
			emit(Event{Kind: "info", Text: "当前模型渠道不支持内置联网搜索工具，已自动降级关闭联网搜索继续执行..."})
			resp, err = r.streamTurn(runCtx, chatReq, streamExec, emit)
		}
		if err != nil && !visionDisabled && llm.IsVisionUnsupportedError(err) && runCtx.Err() == nil && hasMessageImages(messages) {
			// 可恢复错误：明确不支持多模态图片时静默降级纯文本重试，不对外误发 err 事件。
			visionDisabled = true
			result.Metrics.VisionFallback = true
			stripMessageImages(messages)
			cacheMon.notifyExpectedDrop()
			streamExec.Reset()
			emit(Event{Kind: "info", Text: "当前模型不支持图片输入，已自动降级为纯文本 DOM 与控制台诊断信息继续执行..."})
			chatReq.Messages = messages
			resp, err = r.streamTurn(runCtx, chatReq, streamExec, emit)
		}
		if err != nil && llm.IsContextLengthError(err) && len(messages) > keepRecentMessagesMin+2 {
			// 可恢复错误：API 明确报告物理上下文超限时立即执行语义压缩并重试本轮。
			if applyCompaction(toolDefs, true) {
				streamExec.Reset()
				chatReq.Messages = messages
				resp, err = r.streamTurn(runCtx, chatReq, streamExec, emit)
			}
		}
		if err != nil {
			streamExec.Discard()
			result.Messages = messages
			if errors.Is(err, context.Canceled) {
				result.StopReason = "canceled"
			} else if errors.Is(err, context.DeadlineExceeded) {
				result.StopReason = "timeout"
			}
			emit(Event{Kind: "err", Text: "调用大模型失败: " + err.Error()})
			return result, err
		}

		ownTokenIn += resp.TokenInput
		ownTokenOut += resp.TokenOutput
		budget.Add(resp.TokenInput, resp.TokenOutput)
		result.Metrics.CachedInputTokens += resp.CachedInputTokens
		if resp.TokenInput > 0 {
			result.LastInputTokens = resp.TokenInput
		}

		if broke, diag := cacheMon.recordAfterCall(resp.CachedInputTokens); broke {
			emit(Event{Kind: "info", Text: "⚠ " + diag})
		}

		if len(resp.ToolCalls) == 0 {
			streamExec.Discard()

			// 1）若响应因 max_tokens / incomplete 被截断：
			// 先尝试一次无额外轮次的 max_tokens 原地阶梯升级重试（例如 16K/32K → 64K）；
			// 若仍截断再进入最多 3 次多轮续接，绝不误判为 completed。
			if isTruncatedFinishReason(resp.FinishReason) {
				escalatedCap := llm.EscalatedMaxOutputTokens(chatReq.Model)
				curCap := maxTokensOverride
				if curCap <= 0 {
					curCap = llm.DefaultMaxOutputTokens(chatReq.Model)
				}
				if escalatedCap > curCap && truncationStreak == 0 {
					maxTokensOverride = escalatedCap
					result.Metrics.MaxTokensEscalations++
					emit(Event{
						Kind: "info",
						Text: fmt.Sprintf("检测到本轮输出触及长度上限（finish_reason=%s），已自动阶梯提升单次输出上限至 %d tokens 原地重试...", resp.FinishReason, escalatedCap),
					})
					continue
				}
				if truncationStreak < maxTruncationContinues {
					if strings.TrimSpace(resp.Content) != "" {
						messages = append(messages, llm.Message{
							Role:    "assistant",
							Content: resp.Content,
						})
					}
					truncationStreak++
					result.Metrics.TruncationContinues++
					emit(Event{Kind: "info", Text: fmt.Sprintf("检测到本轮输出被长度上限截断（finish_reason=%s），正在自动续接（第 %d/%d 次）...", resp.FinishReason, truncationStreak, maxTruncationContinues)})
					messages = append(messages, llm.Message{
						Role:    "user",
						Content: "<system_notice>你的上一轮输出因单次回复长度上限被截断，尚未完成工具调用或交付总结。请紧接上一轮进度直接继续推进，无需道歉或复述（如需写入大文件请分块写入或改用 edit_file 局部修改）。</system_notice>",
					})
					syncResultTokens()
					if req.OnTurnComplete != nil {
						req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
					}
					continue
				}
			}

			if strings.TrimSpace(resp.Content) != "" {
				messages = append(messages, llm.Message{
					Role:    "assistant",
					Content: resp.Content,
				})
			}

			// 2）若调用方要求必须通过提交工具收口（如 analyze / verify），模型仅输出纯文本时自动挽回最多 2 次。
			if req.RequireToolStop && toolStopNudgeCount < maxToolStopNudges {
				toolStopNudgeCount++
				result.Metrics.ToolStopNudges++
				emit(Event{Kind: "info", Text: fmt.Sprintf("模型尚未调用结构化提交工具，正在引导收口（第 %d/%d 次）...", toolStopNudgeCount, maxToolStopNudges)})
				messages = append(messages, llm.Message{
					Role:    "user",
					Content: "<system_notice>你尚未调用结构化提交工具结束本阶段。请基于已掌握的客观事实立即调用对应提交工具提交最终结论。</system_notice>",
				})
				syncResultTokens()
				if req.OnTurnComplete != nil {
					req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
				}
				continue
			}

			result.Summary = strings.TrimSpace(resp.Content)
			result.Messages = messages
			syncResultTokens()
			if req.OnTurnComplete != nil {
				req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
			}
			break
		}

		truncationStreak = 0
		messages = append(messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		toolResults, toolDurations := streamExec.ResolveBatch(resp.ToolCalls)
		result.Metrics.StreamPreExecHits += streamExec.PreExecHits()
		result.ToolCalls += len(resp.ToolCalls)

		// 统一实施空结果防护、大输出沙箱落盘引用（<persisted-output>）与单轮聚合预算（80KB）。
		formattedOutputs, persistedCnt := applyTurnToolResultBudget(
			runCtx,
			resp.ToolCalls,
			toolResults,
			req.ToolResultPersister,
			contentReplaceState,
		)
		result.Metrics.PersistedOutputs += persistedCnt

		var stopHit *ToolResult
		var suspendHit *ToolResult
		var batchImages []llm.ImagePart
		var batchImageLabels []string
		turnHasFileEdit := false
		turnHasErr := false
		var turnEditedPaths []string
		for i, tc := range resp.ToolCalls {
			tr := toolResults[i]
			tm := result.Metrics.ToolStats[tc.Name]
			tm.Calls++
			if tr.IsError {
				tm.Errors++
			}
			tm.DurationMS += toolDurations[i].Milliseconds()
			result.Metrics.ToolStats[tc.Name] = tm

			outText := formattedOutputs[i]
			messages = append(messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				ToolName:   tc.Name,
				IsError:    tr.IsError,
				Content:    outText,
			})
			if !visionDisabled && len(tr.Images) > 0 {
				label := formatToolImageLabel(tc)
				for range tr.Images {
					batchImageLabels = append(batchImageLabels, label)
				}
				batchImages = append(batchImages, tr.Images...)
			}

			if tr.IsError {
				turnHasErr = true
				anyErrStreak++
				lastErrText = outText
				sig := buildErrorSignature(tc.Name, tc.Arguments, outText)
				if sig == lastErrSig {
					repeatErrCount++
				} else {
					lastErrSig = sig
					repeatErrCount = 1
				}
			} else {
				anyErrStreak = 0
				lastErrSig = ""
				lastErrText = ""
				repeatErrCount = 0
				switch tc.Name {
				case "edit_file", "write_file", "apply_patch":
					turnHasFileEdit = true
					clear(readRepeatCount)
					readThrashWarned = false
					for _, ep := range extractEditedPaths(tc.Name, tc.Arguments) {
						fileEditCount[ep]++
						totalEdits++
						turnEditedPaths = append(turnEditedPaths, ep)
					}
				case "run_command":
					totalCmds++
				case "capture_screenshot":
					totalScreenshots++
				case "read_file":
					if p, ok := tc.Arguments["path"].(string); ok && strings.TrimSpace(p) != "" {
						readRepeatCount[strings.TrimSpace(p)]++
					}
				}
			}

			if tr.StopLoop && stopHit == nil {
				trCopy := tr
				stopHit = &trCopy
			}
			if tr.Suspend && suspendHit == nil {
				trCopy := tr
				suspendHit = &trCopy
			}
		}
		if hasWriteTools {
			if turnHasFileEdit {
				hasEditedAnyFile = true
				noEditStreak = 0
			} else if turnHasErr {
				noEditStreak = 0
			} else {
				noEditStreak++
			}
		}
		if len(batchImages) > 0 {
			totalCaptured := len(batchImages)
			attachedLabels := batchImageLabels
			omitted := 0
			if totalCaptured > maxBatchImages {
				batchImages = batchImages[:maxBatchImages]
				attachedLabels = batchImageLabels[:maxBatchImages]
				omitted = totalCaptured - maxBatchImages
			}
			var imgNote string
			if omitted > 0 {
				imgNote = fmt.Sprintf("[工具采集的真实页面渲染截图：本轮共产出 %d 张，已附带前 %d 张（%s），其余 %d 张因单轮上限未附带；如需查看其余画面请分批采集]",
					totalCaptured, len(batchImages), strings.Join(attachedLabels, "、"), omitted)
			} else {
				imgNote = fmt.Sprintf("[工具采集的真实页面渲染截图（共 %d 张：%s），请结合画面细节、排版与控制台诊断进行客观核验]",
					len(batchImages), strings.Join(attachedLabels, "、"))
			}
			messages = append(messages, llm.Message{
				Role:    "user",
				Content: imgNote,
				Images:  batchImages,
			})
		}

		syncResultTokens()
		if req.OnTurnComplete != nil {
			req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
		}

		if stopHit != nil {
			result.Messages = messages
			result.StopReason = stopHit.StopReason
			if result.StopReason == "" {
				result.StopReason = "tool_stop"
			}
			if stopHit.Summary != "" {
				result.Summary = stopHit.Summary
			}
			captureCacheSnapshot()
			return result, nil
		}

		if suspendHit != nil {
			result.Messages = messages
			result.StopReason = "suspended"
			result.SuspendKind = suspendHit.SuspendKind
			result.SuspendData = suspendHit.SuspendData
			return result, nil
		}

		// Append-Only 客观状态反馈（单轮最多注入 1 条，优先附着在当轮末尾 tool/user 消息内，
		// 绝不在连续工具调用链中插入独立 Role:"user" 消息切开用户回合边界导致 Prompt Cache 整段失效）：
		// 0) 软截止/预算收口提示（最高优先级）；1) 重复/连续报错复盘；2) 单文件高频返工提醒；3) 连续无编辑空转提醒；4) 全局进度脉冲；5) 重复读文件提醒。
		elapsed := time.Since(startedAt).Round(time.Second)
		remaining := time.Until(deadline).Round(time.Second)
		totalTok := ownTokenIn + ownTokenOut
		if isRootRun {
			totalTok = budget.Total()
		}
		churnPath, churnCount := detectFileEditChurn(turnEditedPaths, fileEditCount)
		noEditInterval := 7
		if !hasEditedAnyFile {
			// 初期代码探索与冲突侦查允许更宽裕轮次，减少过早打断。
			noEditInterval = 10
		}
		if !softDeadlineWarned && softLead > 0 && remaining > 0 && remaining <= softLead {
			softDeadlineWarned = true
			var notice string
			if hasWriteTools {
				notice = fmt.Sprintf("<system_notice>状态同步：本轮运行距离时间上限仅剩约 %s（当前第 %d 轮，已耗时 %s）。请基于已完成改动尽快收尾验证、清理临时文件并输出最终交付总结。</system_notice>", remaining, turn, elapsed)
			} else {
				notice = fmt.Sprintf("<system_notice>状态同步：本轮只读分析/核验距离时间上限仅剩约 %s（当前第 %d 轮，已耗时 %s）。请停止继续探索，立即基于已掌握的客观证据调用提交工具输出最终结论。</system_notice>", remaining, turn, elapsed)
			}
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("接近运行时间上限（剩余约 %s），已注入收口提示", remaining)})
		} else if !softBudgetWarned && req.MaxTotalTokens > 0 && totalTok >= req.MaxTotalTokens*softBudgetWarnRatio/100 {
			softBudgetWarned = true
			notice := fmt.Sprintf("<system_notice>状态同步：本轮累计 Token 用量已达单次预算的 %d%%（%d / %d）。请尽快完成收尾验证并输出结果，避免触及预算上限而中断。</system_notice>",
				totalTok*100/req.MaxTotalTokens, totalTok, req.MaxTotalTokens)
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("接近 Token 预算上限（%d / %d），已注入收口提示", totalTok, req.MaxTotalTokens)})
		} else if repeatErrCount > 0 && repeatErrCount%3 == 0 {
			notice := fmt.Sprintf("<system_notice>你已连续 %d 次收到相同或高度相似的工具报错。请停下来重新审视根因，考虑换一种排查路径、读取更多相关上下文，或在确实缺少外部条件时向用户说明情况。</system_notice>", repeatErrCount)
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 次重复报错，已向模型注入策略复盘提示", repeatErrCount)})
		} else if anyErrStreak > 0 && anyErrStreak%4 == 0 {
			notice := fmt.Sprintf("<system_notice>你已连续 %d 次工具调用报错。请先核实当前环境条件、源码或脚本现状，避免在局部修补中反复试错；优先使用更直接可靠的验证手段。</system_notice>", anyErrStreak)
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 次工具报错，已向模型注入策略复盘提示", anyErrStreak)})
		} else if hasWriteTools && churnPath != "" {
			notice := fmt.Sprintf("<system_notice>状态同步：文件 %s 在本会话已累计修改 %d 次（当前第 %d 轮，已耗时 %s）。若全部验收标准与自动化测试已通过，请清理临时文件并完成交付总结；若仍有真实缺陷未解决，请直击根因一次改到位，避免反复局部微调。</system_notice>", churnPath, churnCount, turn, elapsed)
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到 %s 累计修改 %d 次，已注入客观收敛状态同步", churnPath, churnCount)})
		} else if hasWriteTools && noEditStreak > 0 && noEditStreak%noEditInterval == 0 {
			var notice string
			if !hasEditedAnyFile {
				notice = fmt.Sprintf("<system_notice>状态同步：当前已连续 %d 轮探索/执行命令且尚未落地代码改动（第 %d 轮，已耗时 %s）。如已掌握足够事实，可直接落地代码修改，避免过度前置推演或反复编写试探脚本。</system_notice>", noEditStreak, turn, elapsed)
			} else {
				notice = fmt.Sprintf("<system_notice>状态同步：距上次代码修改已连续 %d 轮未产生新改动（第 %d 轮，已耗时 %s）。如全部验收标准与测试已通过，请清理临时文件并完成交付总结；若仍有待修缺陷，请直接落地修改。</system_notice>", noEditStreak, turn, elapsed)
			}
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 轮无新代码改动，已注入收敛状态同步提示", noEditStreak)})
		} else if isProgressPulseTurn(hasWriteTools, turn) {
			var notice string
			if hasWriteTools {
				notice = fmt.Sprintf("<system_notice>进度同步：当前第 %d 轮（已耗时 %s · 已改动 %d 个文件共 %d 次编辑 · 命令 %d 次 · 截图 %d 次）。请对照各条验收标准确认当前是否已全部通过；如已通过请直接清理临时文件并完成交付。</system_notice>", turn, elapsed, len(fileEditCount), totalEdits, totalCmds, totalScreenshots)
			} else {
				notice = fmt.Sprintf("<system_notice>进度同步：当前只读分析/核验已进行第 %d 轮（已耗时 %s · 命令 %d 次 · 截图 %d 次）。如已掌握足以得出客观结论的事实依据，请直接提交结构化结论。</system_notice>", turn, elapsed, totalCmds, totalScreenshots)
			}
			messages = appendSystemNoticePreservingTurn(messages, notice)
			emit(Event{Kind: "info", Text: fmt.Sprintf("进度同步：第 %d 轮（已耗时 %s）", turn, elapsed)})
		} else if !readThrashWarned {
			for p, cnt := range readRepeatCount {
				if cnt >= 6 {
					readThrashWarned = true
					notice := fmt.Sprintf("<system_notice>你已连续多次重复读取 %s（%d 次）而尚未开始改动。文件内容已在当前对话历史中，请直接基于已掌握的上下文推进修改与验证，避免继续重复读取。</system_notice>", p, cnt)
					messages = appendSystemNoticePreservingTurn(messages, notice)
					emit(Event{Kind: "info", Text: fmt.Sprintf("检测到重复读取 %s（%d 次），已提醒模型直接推进执行", p, cnt)})
					break
				}
			}
		}
	}

	captureCacheSnapshot()
	return result, nil
}

// RunForked 基于父会话冻结的 ForkSnapshot 启动一次隔离的缓存共享后台子代理（对标 Claude Code runForkedAgent）：
// 严格保持父会话的 SystemPrompt、Tool Schema、Model、PromptCacheKey 与历史前缀字节级一致，
// 仅在末尾追加本次子任务指令，并通过 CanUseTool 在运行时收敛工具权限边界，且绝不污染父会话消息记录。
func (r *Runner) RunForked(ctx context.Context, req ForkRunRequest) (*RunResult, error) {
	if req.Snapshot == nil || len(req.Snapshot.Messages) == 0 {
		return nil, errors.New("RunForked 缺少有效的父会话缓存快照")
	}
	directive := strings.TrimSpace(req.Directive)
	if directive == "" {
		return nil, errors.New("RunForked 缺少子代理任务指令")
	}
	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 5
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	maxTokens := req.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 200_000
	}
	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = "fork-worker"
	}

	forkLLM := req.Snapshot.LLMRequest
	forkLLM.Background = true

	forkMsgs := make([]llm.Message, 0, len(req.Snapshot.Messages)+1)
	forkMsgs = append(forkMsgs, slicesCloneMessages(req.Snapshot.Messages)...)
	forkMsgs = append(forkMsgs, llm.Message{
		Role:    "user",
		Content: directive,
	})

	var toolsClone *Registry
	if req.Snapshot.Tools != nil {
		toolsClone = req.Snapshot.Tools.Clone()
	}

	return r.Run(ctx, RunRequest{
		AgentID:             agentID,
		ParentAgentID:       req.ParentAgentID,
		Depth:               1,
		MaxTurns:            maxTurns,
		ContextWindowTokens: req.Snapshot.ContextWindowTokens,
		MaxTotalTokens:      maxTokens,
		LLMRequest:          forkLLM,
		SystemPrompt:        req.Snapshot.SystemPrompt,
		Messages:            forkMsgs,
		Tools:               toolsClone,
		CanUseTool:          req.CanUseTool,
		Timeout:             timeout,
		OnEvent:             req.OnEvent,
		isForkChild:         true,
	})
}

// appendSystemNoticePreservingTurn 将运行期系统状态同步提示附着在本轮末尾 tool/user 消息的文本后，
// 避免在连续工具调用链中插入新的 Role:"user" 消息切开用户回合边界而击穿服务端 Prompt Cache。
// 注意：由于本轮最后一条消息尚未发送给模型，原地追加到其末尾对下一轮请求仍保持严格 Append-Only。
func appendSystemNoticePreservingTurn(messages []llm.Message, notice string) []llm.Message {
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return messages
	}
	if n := len(messages); n > 0 {
		last := messages[n-1]
		if last.Role == "tool" || last.Role == "user" {
			if strings.TrimSpace(last.Content) == "" {
				last.Content = notice
			} else {
				last.Content = last.Content + "\n\n" + notice
			}
			messages[n-1] = last
			return messages
		}
	}
	return append(messages, llm.Message{Role: "user", Content: notice})
}

func isTruncatedFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "incomplete", "length", "max_tokens":
		return true
	default:
		return false
	}
}

func extractEditedPaths(toolName string, args map[string]any) []string {
	if args == nil {
		return nil
	}
	if toolName == "apply_patch" {
		rawFiles, ok := args["files"].([]any)
		if !ok {
			return nil
		}
		out := make([]string, 0, len(rawFiles))
		for _, item := range rawFiles {
			if m, ok := item.(map[string]any); ok {
				if p, ok := m["path"].(string); ok && strings.TrimSpace(p) != "" {
					out = append(out, strings.TrimSpace(p))
				}
			}
		}
		return out
	}
	if p, ok := args["path"].(string); ok && strings.TrimSpace(p) != "" {
		return []string{strings.TrimSpace(p)}
	}
	return nil
}

func detectFileEditChurn(turnEditedPaths []string, counts map[string]int) (string, int) {
	for _, p := range turnEditedPaths {
		if cnt := counts[p]; cnt >= 6 && (cnt-6)%4 == 0 {
			return p, cnt
		}
	}
	return "", 0
}

func isProgressPulseTurn(hasWriteTools bool, turn int) bool {
	if hasWriteTools {
		if turn == 20 || turn == 35 || turn == 50 {
			return true
		}
		return turn >= 70 && (turn-70)%20 == 0
	}
	if turn == 8 || turn == 14 {
		return true
	}
	return turn >= 20 && (turn-20)%10 == 0
}

func formatToolImageLabel(tc llm.ToolCall) string {
	if tc.Arguments != nil {
		if p, ok := tc.Arguments["path"].(string); ok && strings.TrimSpace(p) != "" {
			return strings.TrimSpace(p)
		}
	}
	if strings.TrimSpace(tc.Name) != "" {
		return tc.Name
	}
	return "screenshot"
}

func countMessageImages(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		total += len(m.Images)
	}
	return total
}

func hasMessageImages(msgs []llm.Message) bool {
	for _, m := range msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

func stripMessageImages(msgs []llm.Message) {
	for i := range msgs {
		if len(msgs[i].Images) > 0 {
			msgs[i].Images = nil
		}
	}
}

func (r *Runner) streamTurn(ctx context.Context, chatReq llm.ChatRequest, streamExec *streamingToolExecutor, emit func(Event)) (*llm.ChatResponse, error) {
	var reasonLine, textLine strings.Builder
	flushBuf := func(buf *strings.Builder, prefix string) {
		if s := strings.TrimSpace(buf.String()); s != "" {
			emit(Event{Kind: "ai", Text: prefix + s})
		}
		buf.Reset()
	}

	resp, err := r.gateway.ChatStream(ctx, chatReq, func(delta llm.StreamDelta) {
		switch delta.Kind {
		case "reasoning":
			for _, ch := range delta.Text {
				if ch == '\n' {
					if reasonLine.Len() >= streamFlushMinNewlineLen {
						flushBuf(&reasonLine, "💭 ")
					} else if reasonLine.Len() > 0 {
						reasonLine.WriteByte(' ')
					}
				} else {
					reasonLine.WriteRune(ch)
					if reasonLine.Len() >= streamFlushLineLength {
						flushBuf(&reasonLine, "💭 ")
					}
				}
			}
		case "text":
			for _, ch := range delta.Text {
				if ch == '\n' {
					if textLine.Len() >= streamFlushMinNewlineLen {
						flushBuf(&textLine, "✦ ")
					} else if textLine.Len() > 0 {
						textLine.WriteByte('\n')
					}
				} else {
					textLine.WriteRune(ch)
					if textLine.Len() >= streamFlushLineLength {
						flushBuf(&textLine, "✦ ")
					}
				}
			}
		case "tool_call":
			flushBuf(&reasonLine, "💭 ")
			flushBuf(&textLine, "✦ ")
			emit(Event{Kind: "ai", Text: "⚙ 正在调用工具：" + delta.ToolName, ToolName: delta.ToolName})
		case "web_search":
			flushBuf(&reasonLine, "💭 ")
			flushBuf(&textLine, "✦ ")
			msg := strings.TrimSpace(delta.Text)
			if msg == "" {
				msg = "🌐 模型正在联网搜索..."
			}
			toolName := strings.TrimSpace(delta.ToolName)
			if toolName == "" {
				toolName = "web_search"
			}
			emit(Event{Kind: "search", Text: msg, ToolName: toolName})
		case "tool_call_ready":
			if streamExec != nil && delta.ToolCall != nil {
				streamExec.OnToolCallReady(*delta.ToolCall)
			}
		case "stream_reset":
			reasonLine.Reset()
			textLine.Reset()
			if streamExec != nil {
				streamExec.Reset()
			}
		case "retry":
			flushBuf(&reasonLine, "💭 ")
			flushBuf(&textLine, "✦ ")
			emit(Event{Kind: "info", Text: delta.Text})
		}
	})
	flushBuf(&reasonLine, "💭 ")
	flushBuf(&textLine, "✦ ")
	return resp, err
}

func canExecuteInParallel(t Tool, args map[string]any) bool {
	if t.CanParallel != nil {
		return t.CanParallel(args)
	}
	return t.ReadOnly
}

func parallelWriteTargetPath(tc llm.ToolCall) (string, bool) {
	if tc.Name != "edit_file" && tc.Name != "write_file" {
		return "", false
	}
	if tc.Arguments == nil {
		return "", false
	}
	raw, _ := tc.Arguments["path"].(string)
	norm := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "./")
	if norm == "" {
		return "", false
	}
	return norm, true
}

func execSingleTool(ctx context.Context, reg *Registry, tc llm.ToolCall, emit func(Event)) ToolResult {
	tool, ok := reg.Get(tc.Name)
	if !ok || tool.Execute == nil {
		return ToolResult{Output: "error: unknown tool " + tc.Name, IsError: true}
	}
	// 运行时权限门禁（CanUseTool）与 Fork 子代理守卫：
	// 在不改动 Tool Schema（保护 Prompt Cache）的前提下强制收敛当前阶段允许执行的工具集合。
	if rt := runtimeContextFrom(ctx); rt != nil {
		if rt.canUseTool != nil {
			if allowed, reason := rt.canUseTool(tc.Name, tc.Arguments); !allowed {
				if strings.TrimSpace(reason) == "" {
					reason = fmt.Sprintf("当前运行阶段禁止调用工具 %s", tc.Name)
				}
				return ToolResult{
					Output:  "error: " + reason,
					IsError: true,
				}
			}
		}
		if rt.isForkChild {
			switch tc.Name {
			case "spawn_subagent", "ask_user", "request_plan_review", "update_plan":
				return ToolResult{
					Output:  fmt.Sprintf("error: Fork 子 Agent 禁止调用 %s，请专注直接完成分配的子任务。", tc.Name),
					IsError: true,
				}
			}
			if rt.forkReadOnly && !canExecuteInParallel(tool, tc.Arguments) {
				return ToolResult{
					Output:  fmt.Sprintf("error: 当前只读 Fork 子 Agent 禁止调用带副作用的工具 %s。", tc.Name),
					IsError: true,
				}
			}
		}
	}
	args := tc.Arguments
	if args == nil {
		args = map[string]any{}
	}
	if parseErr, hasErr := args["_parse_error"].(string); hasErr && parseErr != "" {
		return ToolResult{
			Output:  fmt.Sprintf("error: 工具 %s 的 JSON 参数解析失败: %s，请修正参数格式后重试。", tc.Name, parseErr),
			IsError: true,
		}
	}
	toolEmit := func(ev Event) {
		if ev.ToolName == "" {
			ev.ToolName = tc.Name
		}
		emit(ev)
	}
	return tool.Execute(ctx, args, toolEmit)
}

// buildErrorSignature 对工具报错生成归一化签名，剥离时间戳、UUID 与动态数字，避免同类报错因轻微噪声绕过重复检测。
func buildErrorSignature(name string, args map[string]any, out string) string {
	argBytes, _ := json.Marshal(args)
	head := out
	if len(head) > 240 {
		head = head[:240]
	}
	norm := errSigUUIDRe.ReplaceAllString(strings.TrimSpace(head), "<uuid>")
	norm = errSigTimeRe.ReplaceAllString(norm, "<ts>")
	norm = errSigNumRe.ReplaceAllString(norm, "<n>")
	return name + "|" + string(argBytes) + "|" + norm
}

// TruncateHeadTail 对超长工具输出执行头尾智能截断，保留开头上下文与结尾报错信息。
// 截断边界按 UTF-8 字符边界回退，避免把中文或多字节字符切碎成乱码。
func TruncateHeadTail(text string, maxBytes int) string {
	if maxBytes <= 0 || len(text) <= maxBytes {
		return text
	}
	headBytes := min(maxBytes/3, len(text))
	for headBytes > 0 && !utf8.RuneStart(text[headBytes]) {
		headBytes--
	}
	tailStart := max(len(text)-(maxBytes-maxBytes/3), 0)
	for tailStart < len(text) && !utf8.RuneStart(text[tailStart]) {
		tailStart++
	}
	omitted := max(tailStart-headBytes, 0)
	return text[:headBytes] + fmt.Sprintf("\n\n... [输出过长，已智能省略中间 %d 字节] ...\n\n", omitted) + text[tailStart:]
}

// TruncateLinesHeadTail 按行数对命令或文件输出执行头尾截断，保留前 headLines 行与后 tailLines 行。
func TruncateLinesHeadTail(text string, headLines, tailLines int) string {
	lines := slices.Collect(strings.SplitSeq(text, "\n"))
	if len(lines) <= headLines+tailLines {
		return text
	}
	omitted := len(lines) - headLines - tailLines
	var sb strings.Builder
	sb.WriteString(strings.Join(lines[:headLines], "\n"))
	fmt.Fprintf(&sb, "\n\n... [输出共 %d 行，已智能省略中间 %d 行] ...\n\n", len(lines), omitted)
	sb.WriteString(strings.Join(lines[len(lines)-tailLines:], "\n"))
	return sb.String()
}
