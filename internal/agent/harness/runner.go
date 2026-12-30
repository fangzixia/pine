// Package harness 实现任务无关的统一 Thin Agent Harness 内核：
// 负责无固定轮次限制的自治推理循环、并发只读/无冲突写入调度、物理与财务底线守卫、
// 两级上下文压缩、截断续跑、软信号注入与结构化运行遥测输出。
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
	"sync"
	"time"
	"unicode/utf8"

	"pine/internal/llm"
)

const (
	defaultRunTimeout        = 30 * time.Minute
	maxToolOutputBytes       = 16 * 1024
	maxBatchImages           = 4   // 单轮最多附带 4 张工具截图，超限时显式告知模型避免静默丢图
	streamFlushLineLength    = 600 // 合并流式思考/正文输出，降低 job_logs 数据库写放大 60%-80%
	streamFlushMinNewlineLen = 180
	maxTruncationContinues   = 3 // 输出被 max_tokens/incomplete 截断时自动续跑的最大连续次数
	maxToolStopNudges        = 2 // RequireToolStop 模式下模型忘记调用提交工具时的最大挽回次数
	softBudgetWarnRatio      = 85
)

var (
	errSigUUIDRe = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)
	errSigTimeRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?`)
	errSigNumRe  = regexp.MustCompile(`\b\d{2,}\b`)
)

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
	Images      []llm.ImagePart // 可选多模态图片载荷（如无头浏览器页面截图）
	IsError     bool            // 是否为错误结果（用于软信号追踪）
	StopLoop    bool            // 工具主动结束循环（如 finish_deploy / submit_*）
	StopReason  string          // 结束原因标识
	Summary     string          // 若 StopLoop 为 true，可携带最终摘要
	Suspend     bool            // 工具请求挂起会话等待人工交互（如 ask_user / request_plan_review）
	SuspendKind string          // 挂起类型：approval | question
	SuspendData map[string]any  // 挂起载荷（方案 Markdown 或提问内容）
}

// Tool 定义注册到 Harness 的一个可执行工具原语。
type Tool struct {
	Def         llm.ToolDef
	ReadOnly    bool                           // 只读工具支持同轮并发执行（sync.WaitGroup.Go）
	CanParallel func(args map[string]any) bool // 可选动态并发判定（设置后优先于 ReadOnly 决定同轮并发性）
	Execute     func(ctx context.Context, args map[string]any, emit func(Event)) ToolResult
}

// Registry 维护单次运行可用的工具原语集合，保持注册顺序以生成稳定的 Prompt 工具定义。
type Registry struct {
	order []string
	tools map[string]Tool
}

// NewRegistry 创建空工具注册表。
func NewRegistry() *Registry {
	return &Registry{tools: make(map[string]Tool)}
}

// Register 注册或覆盖一个工具原语。
func (r *Registry) Register(t Tool) {
	if t.Def.Name == "" {
		return
	}
	if _, exists := r.tools[t.Def.Name]; !exists {
		r.order = append(r.order, t.Def.Name)
	}
	r.tools[t.Def.Name] = t
}

// Get 按名称查找工具。
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Defs 按注册顺序返回全部工具的 LLM Schema 定义。
func (r *Registry) Defs() []llm.ToolDef {
	defs := make([]llm.ToolDef, 0, len(r.order))
	for _, name := range r.order {
		defs = append(defs, r.tools[name].Def)
	}
	return defs
}

// FilterReadOnly 返回仅包含只读工具的新注册表（供只读 Subagent 使用）。
func (r *Registry) FilterReadOnly() *Registry {
	out := NewRegistry()
	for _, name := range r.order {
		if t := r.tools[name]; t.ReadOnly {
			out.Register(t)
		}
	}
	return out
}

// CloneExcluding 复制注册表并排除指定工具名（供 Subagent 继承领域工具但屏蔽人工挂起原语）。
func (r *Registry) CloneExcluding(exclude ...string) *Registry {
	out := NewRegistry()
	for _, name := range r.order {
		if slices.Contains(exclude, name) {
			continue
		}
		out.Register(r.tools[name])
	}
	return out
}

// SteerProvider 返回用户运行中注入的待处理纠偏指令列表（读取后清空）。
type SteerProvider func() []string

// ToolCallMetric 记录单个工具在本次运行中的调用次数、失败次数与累计耗时。
type ToolCallMetric struct {
	Calls      int   `json:"calls"`
	Errors     int   `json:"errors"`
	DurationMS int64 `json:"duration_ms"`
}

// RunMetrics 汇总单次 Harness 运行的可观测遥测画像（缓存命中率、压缩、截断续跑与工具画像）。
type RunMetrics struct {
	CachedInputTokens   int64                     `json:"cached_input_tokens"`
	CacheHitRate        float64                   `json:"cache_hit_rate"`
	CompactionCount     int                       `json:"compaction_count"`
	MaskedOutputs       int                       `json:"masked_outputs"`
	TruncationContinues int                       `json:"truncation_continues"`
	ToolStopNudges      int                       `json:"tool_stop_nudges"`
	VisionFallback      bool                      `json:"vision_fallback,omitempty"`
	ToolStats           map[string]ToolCallMetric `json:"tool_stats,omitempty"`
}

// RunRequest 描述一次交由 Thin Harness 执行的自治任务请求。
type RunRequest struct {
	AgentID              string
	ParentAgentID        string
	Depth                int              // 当前递归深度（主循环为 0，用于防无限递归）
	ContextWindowTokens  int64            // 可选模型物理上下文窗口大小，<=0 时默认 160000
	MaxTotalTokens       int64            // 可选财务/Token 预算熔断上限（input+output），<=0 表示不启用硬熔断
	RequireToolStop      bool             // 若为 true，模型必须通过 StopLoop=true 的提交工具收口，纯文本退出时自动挽回
	LLMRequest           llm.ChatRequest  // 主推理模型配置
	CompactionLLMRequest *llm.ChatRequest // 可选：上下文压缩使用的轻量模型配置，为空时回退 LLMRequest
	SystemPrompt         string
	Messages             []llm.Message // 初始用户消息或历史检查点恢复消息
	Tools                *Registry
	Timeout              time.Duration // 单次运行绝对物理超时，<=0 时默认 30 分钟
	SoftDeadlineLead     time.Duration // 可选软截止提前量：距超时仅剩该时长时注入一次收口提示，<=0 且 Timeout>=2m 时自动按 min(45s, Timeout/4) 计算
	SteerProvider        SteerProvider
	StateAnchorProvider  func() string // 可选：上下文压缩时注入的确定性运行状态锚点（Todos/变更文件/关键状态）
	OnEvent              func(Event)
	OnTurnComplete       func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
}

// RunResult 汇总一次自治运行的输出、消息历史、Token 用量、遥测指标与终止状态。
type RunResult struct {
	Summary          string
	CompactedSummary string
	Messages         []llm.Message
	Turns            int
	ToolCalls        int
	TokenInput       int64
	TokenOutput      int64
	LastInputTokens  int64
	StopReason       string // completed | tool_stop | suspended | canceled | timeout | budget_exceeded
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

	messages := make([]llm.Message, 0, len(req.Messages)+1)
	if trimmedSys := strings.TrimSpace(req.SystemPrompt); trimmedSys != "" {
		if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
			messages = append(messages, llm.Message{
				Role:    "system",
				Content: trimmedSys,
			})
			messages = append(messages, req.Messages...)
		} else {
			// 会话恢复入口同步刷新首条 system 提示，避免更新后的验收标准、记忆索引与项目规范被历史检查点冻结；
			// 进入单次 Run 循环后前缀保持严格 Append-Only 不可变以保护 Prompt Cache。
			messages = append(messages, req.Messages...)
			messages[0].Content = trimmedSys
		}
	} else {
		messages = append(messages, req.Messages...)
	}

	var toolDefs []llm.ToolDef
	hasWriteTools := false
	if req.Tools != nil {
		toolDefs = req.Tools.Defs()
		_, hasEdit := req.Tools.Get("edit_file")
		_, hasWrite := req.Tools.Get("write_file")
		_, hasPatch := req.Tools.Get("apply_patch")
		hasWriteTools = hasEdit || hasWrite || hasPatch
	}

	result := &RunResult{
		StopReason: "completed",
		Metrics: RunMetrics{
			ToolStats: make(map[string]ToolCallMetric),
		},
	}
	emitMetrics := func() {
		if result.TokenInput > 0 {
			result.Metrics.CacheHitRate = float64(result.Metrics.CachedInputTokens) / float64(result.TokenInput)
		}
		emit(Event{
			Kind: "metrics",
			Text: fmt.Sprintf("Harness 运行画像：%d 轮 · %d 次工具 · 缓存命中 %.0f%% · 压缩 %d 次",
				result.Turns, result.ToolCalls, result.Metrics.CacheHitRate*100, result.Metrics.CompactionCount),
			Meta: map[string]any{
				"turns":                result.Turns,
				"tool_calls":           result.ToolCalls,
				"token_input":          result.TokenInput,
				"cached_input_tokens":  result.Metrics.CachedInputTokens,
				"cache_hit_rate":       result.Metrics.CacheHitRate,
				"token_output":         result.TokenOutput,
				"compaction_count":     result.Metrics.CompactionCount,
				"masked_outputs":       result.Metrics.MaskedOutputs,
				"truncation_continues": result.Metrics.TruncationContinues,
				"tool_stop_nudges":     result.Metrics.ToolStopNudges,
				"vision_fallback":      result.Metrics.VisionFallback,
				"stop_reason":          result.StopReason,
				"tool_stats":           result.Metrics.ToolStats,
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
	readRepeatCount := make(map[string]int)
	readThrashWarned := false
	truncationStreak := 0
	toolStopNudgeCount := 0

	buildStateAnchor := func() string {
		var parts []string
		if req.StateAnchorProvider != nil {
			if ext := strings.TrimSpace(req.StateAnchorProvider()); ext != "" {
				parts = append(parts, ext)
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

	applyCompaction := func(forceSemantic bool) {
		cr := r.compactMessages(
			runCtx,
			req.LLMRequest,
			req.CompactionLLMRequest,
			toolDefs,
			req.ContextWindowTokens,
			forceSemantic,
			buildStateAnchor(),
			messages,
			emit,
		)
		messages = cr.messages
		result.TokenInput += cr.tokenInput
		result.TokenOutput += cr.tokenOutput
		result.LastInputTokens = estimateRequestTokens(messages, toolDefs)
		if cr.maskedOutputs > 0 {
			result.Metrics.MaskedOutputs += cr.maskedOutputs
		}
		if cr.didSemantic || cr.maskedOutputs > 0 {
			result.Metrics.CompactionCount++
		}
		if cr.summary != "" {
			result.CompactedSummary = cr.summary
		}
	}

	for turn := 1; ; turn++ {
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

		// 财务/Token 预算熔断检查。
		if req.MaxTotalTokens > 0 && result.TokenInput+result.TokenOutput >= req.MaxTotalTokens {
			result.Messages = messages
			result.StopReason = "budget_exceeded"
			emit(Event{
				Kind: "err",
				Text: fmt.Sprintf("任务累计 Token 消耗已达到单次预算上限（%d / %d），已自动熔断停止",
					result.TokenInput+result.TokenOutput, req.MaxTotalTokens),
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

		// 保持历史前缀字节级不可变以最大化命中 Prompt Caching；仅在逼近工作水位（~112K tokens）或图像上限时执行两级压缩。
		if shouldCompact(messages, toolDefs, result.LastInputTokens, req.ContextWindowTokens) {
			applyCompaction(false)
		}

		emit(Event{Kind: "ai", Text: fmt.Sprintf("✦ 第 %d 轮推理中（%s）...", turn, req.LLMRequest.Model)})

		chatReq := req.LLMRequest
		chatReq.Messages = messages
		chatReq.Tools = toolDefs

		resp, err := r.streamTurn(runCtx, chatReq, emit)
		if err != nil && !visionDisabled && llm.IsVisionUnsupportedError(err) && runCtx.Err() == nil && hasMessageImages(messages) {
			// 仅当底层明确返回不支持多模态图片类错误时，才剥离历史图片并降级纯文本重试，避免 429/5xx 误关视觉能力。
			visionDisabled = true
			result.Metrics.VisionFallback = true
			stripMessageImages(messages)
			emit(Event{Kind: "info", Text: "当前模型不支持图片输入，已自动降级为纯文本 DOM 与控制台诊断信息继续执行..."})
			chatReq.Messages = messages
			resp, err = r.streamTurn(runCtx, chatReq, emit)
		}
		if err != nil && llm.IsContextLengthError(err) && len(messages) > keepRecentMessagesMin+2 {
			// API 明确报告物理上下文超限时立即执行语义压缩并重试本轮。
			applyCompaction(true)
			chatReq.Messages = messages
			resp, err = r.streamTurn(runCtx, chatReq, emit)
		}
		if err != nil {
			result.Messages = messages
			if errors.Is(err, context.Canceled) {
				result.StopReason = "canceled"
			} else if errors.Is(err, context.DeadlineExceeded) {
				result.StopReason = "timeout"
			}
			emit(Event{Kind: "err", Text: "调用大模型失败: " + err.Error()})
			return result, err
		}

		result.TokenInput += resp.TokenInput
		result.TokenOutput += resp.TokenOutput
		result.Metrics.CachedInputTokens += resp.CachedInputTokens
		if resp.TokenInput > 0 {
			result.LastInputTokens = resp.TokenInput
		}

		if len(resp.ToolCalls) == 0 {
			if strings.TrimSpace(resp.Content) != "" {
				messages = append(messages, llm.Message{
					Role:    "assistant",
					Content: resp.Content,
				})
			}

			// 1）若响应因 max_tokens / incomplete 被截断，绝不误判为 completed，自动续跑最多 3 次。
			if isTruncatedFinishReason(resp.FinishReason) && truncationStreak < maxTruncationContinues {
				truncationStreak++
				result.Metrics.TruncationContinues++
				emit(Event{Kind: "info", Text: fmt.Sprintf("检测到本轮输出被长度上限截断（finish_reason=%s），正在自动续接（第 %d/%d 次）...", resp.FinishReason, truncationStreak, maxTruncationContinues)})
				messages = append(messages, llm.Message{
					Role:    "user",
					Content: "<system_notice>你的上一轮输出因单次回复长度上限被截断，尚未完成工具调用或交付总结。请紧接上一轮进度继续推进（如需写入大文件请分块写入或改用 edit_file 局部修改）。</system_notice>",
				})
				if req.OnTurnComplete != nil {
					req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
				}
				continue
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
				if req.OnTurnComplete != nil {
					req.OnTurnComplete(turn, result.ToolCalls, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
				}
				continue
			}

			result.Summary = strings.TrimSpace(resp.Content)
			result.Messages = messages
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

		toolResults, toolDurations := r.executeToolBatch(runCtx, req.Tools, resp.ToolCalls, emit)
		result.ToolCalls += len(resp.ToolCalls)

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

			outText := TruncateHeadTail(tr.Output, maxToolOutputBytes)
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
			return result, nil
		}

		if suspendHit != nil {
			result.Messages = messages
			result.StopReason = "suspended"
			result.SuspendKind = suspendHit.SuspendKind
			result.SuspendData = suspendHit.SuspendData
			return result, nil
		}

		// Append-Only 客观状态反馈（单轮最多注入 1 条，绝不修改历史消息，绝不强杀循环）：
		// 0) 软截止/预算收口提示（最高优先级）；1) 重复/连续报错复盘；2) 单文件高频返工提醒；3) 连续无编辑空转提醒；4) 全局进度脉冲；5) 重复读文件提醒。
		elapsed := time.Since(startedAt).Round(time.Second)
		remaining := time.Until(deadline).Round(time.Second)
		totalTok := result.TokenInput + result.TokenOutput
		churnPath, churnCount := detectFileEditChurn(turnEditedPaths, fileEditCount)
		if !softDeadlineWarned && softLead > 0 && remaining > 0 && remaining <= softLead {
			softDeadlineWarned = true
			var notice string
			if hasWriteTools {
				notice = fmt.Sprintf("<system_notice>状态同步：本轮运行距离时间上限仅剩约 %s（当前第 %d 轮，已耗时 %s）。请基于已完成改动尽快收尾验证、清理临时文件并输出最终交付总结。</system_notice>", remaining, turn, elapsed)
			} else {
				notice = fmt.Sprintf("<system_notice>状态同步：本轮只读分析/核验距离时间上限仅剩约 %s（当前第 %d 轮，已耗时 %s）。请停止继续探索，立即基于已掌握的客观证据调用提交工具输出最终结论。</system_notice>", remaining, turn, elapsed)
			}
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("接近运行时间上限（剩余约 %s），已注入收口提示", remaining)})
		} else if !softBudgetWarned && req.MaxTotalTokens > 0 && totalTok >= req.MaxTotalTokens*softBudgetWarnRatio/100 {
			softBudgetWarned = true
			notice := fmt.Sprintf("<system_notice>状态同步：本轮累计 Token 用量已达单次预算的 %d%%（%d / %d）。请尽快完成收尾验证并输出结果，避免触及预算上限而中断。</system_notice>",
				totalTok*100/req.MaxTotalTokens, totalTok, req.MaxTotalTokens)
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("接近 Token 预算上限（%d / %d），已注入收口提示", totalTok, req.MaxTotalTokens)})
		} else if repeatErrCount > 0 && repeatErrCount%3 == 0 {
			notice := fmt.Sprintf("<system_notice>你已连续 %d 次收到相同或高度相似的工具报错。请停下来重新审视根因，考虑换一种排查路径、读取更多相关上下文，或在确实缺少外部条件时向用户说明情况。</system_notice>", repeatErrCount)
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 次重复报错，已向模型注入策略复盘提示", repeatErrCount)})
		} else if anyErrStreak > 0 && anyErrStreak%4 == 0 {
			notice := fmt.Sprintf("<system_notice>你已连续 %d 次工具调用报错。请先核实当前环境条件、源码或脚本现状，避免在局部修补中反复试错；优先使用更直接可靠的验证手段。</system_notice>", anyErrStreak)
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 次工具报错，已向模型注入策略复盘提示", anyErrStreak)})
		} else if hasWriteTools && churnPath != "" {
			notice := fmt.Sprintf("<system_notice>状态同步：文件 %s 在本会话已累计修改 %d 次（当前第 %d 轮，已耗时 %s）。若全部验收标准与自动化测试已通过，请清理临时文件并完成交付总结；若仍有真实缺陷未解决，请直击根因一次改到位，避免反复局部微调。</system_notice>", churnPath, churnCount, turn, elapsed)
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到 %s 累计修改 %d 次，已注入客观收敛状态同步", churnPath, churnCount)})
		} else if hasWriteTools && noEditStreak > 0 && noEditStreak%7 == 0 {
			var notice string
			if !hasEditedAnyFile {
				notice = fmt.Sprintf("<system_notice>状态同步：当前已连续 %d 轮探索/执行命令且尚未落地代码改动（第 %d 轮，已耗时 %s）。如已掌握足够事实，可直接落地代码修改，避免过度前置推演或反复编写试探脚本。</system_notice>", noEditStreak, turn, elapsed)
			} else {
				notice = fmt.Sprintf("<system_notice>状态同步：距上次代码修改已连续 %d 轮未产生新改动（第 %d 轮，已耗时 %s）。如全部验收标准与测试已通过，请清理临时文件并完成交付总结；若仍有待修缺陷，请直接落地修改。</system_notice>", noEditStreak, turn, elapsed)
			}
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 轮无新代码改动，已注入收敛状态同步提示", noEditStreak)})
		} else if isProgressPulseTurn(hasWriteTools, turn) {
			var notice string
			if hasWriteTools {
				notice = fmt.Sprintf("<system_notice>进度同步：当前第 %d 轮（已耗时 %s · 已改动 %d 个文件共 %d 次编辑 · 命令 %d 次 · 截图 %d 次）。请对照各条验收标准确认当前是否已全部通过；如已通过请直接清理临时文件并完成交付。</system_notice>", turn, elapsed, len(fileEditCount), totalEdits, totalCmds, totalScreenshots)
			} else {
				notice = fmt.Sprintf("<system_notice>进度同步：当前只读分析/核验已进行第 %d 轮（已耗时 %s · 命令 %d 次 · 截图 %d 次）。如已掌握足以得出客观结论的事实依据，请直接提交结构化结论。</system_notice>", turn, elapsed, totalCmds, totalScreenshots)
			}
			messages = append(messages, llm.Message{Role: "user", Content: notice})
			emit(Event{Kind: "info", Text: fmt.Sprintf("进度同步：第 %d 轮（已耗时 %s）", turn, elapsed)})
		} else if !readThrashWarned {
			for p, cnt := range readRepeatCount {
				if cnt >= 6 {
					readThrashWarned = true
					notice := fmt.Sprintf("<system_notice>你已连续多次重复读取 %s（%d 次）而尚未开始改动。文件内容已在当前对话历史中，请直接基于已掌握的上下文推进修改与验证，避免继续重复读取。</system_notice>", p, cnt)
					messages = append(messages, llm.Message{Role: "user", Content: notice})
					emit(Event{Kind: "info", Text: fmt.Sprintf("检测到重复读取 %s（%d 次），已提醒模型直接推进执行", p, cnt)})
					break
				}
			}
		}
	}

	return result, nil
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

func (r *Runner) streamTurn(ctx context.Context, chatReq llm.ChatRequest, emit func(Event)) (*llm.ChatResponse, error) {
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

// executeToolBatch 执行单轮工具调用：
// 1）连续支持并发的只读工具（及 read_only=true 子 Agent）并发执行；
// 2）连续指向互不冲突文件路径的 edit_file / write_file 同样并发落盘；
// 3）同路径写操作、写权限子 Agent 或 run_command 等有副作用工具严格按序执行以保证确定性。
func (r *Runner) executeToolBatch(ctx context.Context, reg *Registry, calls []llm.ToolCall, emit func(Event)) ([]ToolResult, []time.Duration) {
	results := make([]ToolResult, len(calls))
	durations := make([]time.Duration, len(calls))
	if reg == nil {
		for i, tc := range calls {
			results[i] = ToolResult{Output: "error: unknown tool " + tc.Name, IsError: true}
		}
		return results, durations
	}

	runOne := func(idx int, tc llm.ToolCall) {
		start := time.Now()
		results[idx] = execSingleTool(ctx, reg, tc, emit)
		durations[idx] = time.Since(start)
	}

	i := 0
	for i < len(calls) {
		t, ok := reg.Get(calls[i].Name)
		if !ok {
			runOne(i, calls[i])
			i++
			continue
		}
		if canExecuteInParallel(t, calls[i].Arguments) {
			j := i
			for j < len(calls) {
				nextT, nextOK := reg.Get(calls[j].Name)
				if !nextOK || !canExecuteInParallel(nextT, calls[j].Arguments) {
					break
				}
				j++
			}
			if j-i == 1 {
				runOne(i, calls[i])
			} else {
				var wg sync.WaitGroup
				for idx := i; idx < j; idx++ {
					callIdx := idx
					tc := calls[idx]
					wg.Go(func() {
						runOne(callIdx, tc)
					})
				}
				wg.Wait()
			}
			i = j
			continue
		}
		if pathKey, canParallel := parallelWriteTargetPath(calls[i]); canParallel {
			seenPaths := map[string]bool{pathKey: true}
			j := i + 1
			for j < len(calls) {
				nextPath, okNext := parallelWriteTargetPath(calls[j])
				if !okNext || seenPaths[nextPath] {
					break
				}
				seenPaths[nextPath] = true
				j++
			}
			if j-i == 1 {
				runOne(i, calls[i])
			} else {
				var wg sync.WaitGroup
				for idx := i; idx < j; idx++ {
					callIdx := idx
					tc := calls[idx]
					wg.Go(func() {
						runOne(callIdx, tc)
					})
				}
				wg.Wait()
			}
			i = j
			continue
		}
		runOne(i, calls[i])
		i++
	}
	return results, durations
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
