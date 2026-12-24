// Package harness 实现任务无关的统一 Thin Agent Harness 内核：
// 负责无固定轮次限制的自治推理循环、并发只读工具调度、物理与财务底线守卫、软信号注入与流式事件输出。
// Coding、Deploy 及未来任意 AI 任务均通过可插拔工具集与领域上下文运行在同一内核上。
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"matrix/internal/llm"
)

const (
	defaultRunTimeout     = 30 * time.Minute
	maxToolOutputBytes    = 32 * 1024
	streamFlushLineLength = 220
)

// Event 表示 Agent Harness 执行过程中产生的一条结构化流式事件。
type Event struct {
	Kind          string         `json:"kind"`                      // ai | read | search | edit | create | cmd | ok | err | info | todo | plan | question | compact | steer | subagent_start | subagent_end
	Text          string         `json:"text"`                      // 面向用户展示的中文进度文本
	AgentID       string         `json:"agent_id,omitempty"`        // 产生事件的 Agent 标识（主循环或子 Agent）
	ParentAgentID string         `json:"parent_agent_id,omitempty"` // 父 Agent 标识（子 Agent 时非空）
	ToolName      string         `json:"tool_name,omitempty"`       // 关联的工具名
	Meta          map[string]any `json:"meta,omitempty"`            // 可选结构化扩展载荷
}

// ToolResult 表示单个工具原语的执行结果与循环控制信号。
type ToolResult struct {
	Output      string         // 返回给模型的观察结果文本
	IsError     bool           // 是否为错误结果（用于软信号追踪）
	StopLoop    bool           // 工具主动结束循环（如 finish_deploy）
	StopReason  string         // 结束原因标识
	Summary     string         // 若 StopLoop 为 true，可携带最终摘要
	Suspend     bool           // 工具请求挂起会话等待人工交互（如 ask_user / request_plan_review）
	SuspendKind string         // 挂起类型：approval | question
	SuspendData map[string]any // 挂起载荷（方案 Markdown 或提问内容）
}

// Tool 定义注册到 Harness 的一个可执行工具原语。
type Tool struct {
	Def      llm.ToolDef
	ReadOnly bool // 只读工具支持同轮并发执行（sync.WaitGroup.Go）
	Execute  func(ctx context.Context, args map[string]any, emit func(Event)) ToolResult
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

// BudgetGuard 在每轮推理前检查组织 Credits 余额等财务底线，返回非 nil 错误时优雅暂停循环。
type BudgetGuard func(ctx context.Context, totalInput, totalOutput int64) error

// SteerProvider 返回用户运行中注入的待处理纠偏指令列表（读取后清空）。
type SteerProvider func() []string

// RunRequest 描述一次交由 Thin Harness 执行的自治任务请求。
type RunRequest struct {
	AgentID             string
	ParentAgentID       string
	Depth               int   // 当前递归深度（主循环为 0，用于防无限递归）
	ContextWindowTokens int64 // 可选模型物理上下文窗口大小，<=0 时默认 128000
	LLMRequest          llm.ChatRequest
	SystemPrompt        string
	Messages            []llm.Message // 初始用户消息或历史检查点恢复消息
	Tools               *Registry
	Timeout             time.Duration // 单次运行绝对物理超时，<=0 时默认 30 分钟
	BudgetGuard         BudgetGuard
	SteerProvider       SteerProvider
	OnEvent             func(Event)
	OnTurnComplete      func(turn int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
}

// RunResult 汇总一次自治运行的输出、消息历史、Token 用量与终止状态。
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
}

// Runner 是任务无关的统一 Thin Agent Harness 执行器。
type Runner struct {
	gateway *llm.Gateway
}

// NewRunner 创建统一 Harness 执行器。
func NewRunner(gateway *llm.Gateway) *Runner {
	return &Runner{gateway: gateway}
}

// Run 启动无固定轮次上限的自治工具调用循环，仅受物理与财务底线约束。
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
	if strings.TrimSpace(req.SystemPrompt) != "" {
		if len(req.Messages) == 0 || req.Messages[0].Role != "system" {
			messages = append(messages, llm.Message{
				Role:    "system",
				Content: req.SystemPrompt,
			})
		}
	}
	messages = append(messages, req.Messages...)

	var toolDefs []llm.ToolDef
	if req.Tools != nil {
		toolDefs = req.Tools.Defs()
	}

	result := &RunResult{StopReason: "completed"}
	var lastErrSig string
	repeatErrCount := 0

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

		// 财务底线检查（组织 Credits 余额等）。
		if req.BudgetGuard != nil {
			if err := req.BudgetGuard(runCtx, result.TokenInput, result.TokenOutput); err != nil {
				result.Messages = messages
				result.StopReason = "budget_exceeded"
				emit(Event{Kind: "err", Text: "触发额度底线保护，任务已暂停: " + err.Error()})
				return result, err
			}
		}

		// 注入运行中用户实时纠偏指令。
		if req.SteerProvider != nil {
			for _, steer := range req.SteerProvider() {
				steer = strings.TrimSpace(steer)
				if steer == "" {
					continue
				}
				emit(Event{Kind: "steer", Text: "收到用户实时纠偏指令：" + steer})
				messages = append(messages, llm.Message{
					Role:    "user",
					Content: "[用户运行中纠偏指令]\n" + steer,
				})
			}
		}

		result.Turns = turn

		// 逼近物理上下文窗口上限时执行自动兜底压缩。
		if shouldCompact(messages, result.LastInputTokens, req.ContextWindowTokens) {
			var sumText string
			var cIn, cOut int64
			messages, sumText, cIn, cOut = r.compactMessages(runCtx, req.LLMRequest, messages, emit)
			result.TokenInput += cIn
			result.TokenOutput += cOut
			result.LastInputTokens = estimateMessagesTokens(messages)
			if sumText != "" {
				result.CompactedSummary = sumText
			}
		}

		emit(Event{Kind: "ai", Text: fmt.Sprintf("✦ 第 %d 轮推理中（%s）...", turn, req.LLMRequest.Model)})

		chatReq := req.LLMRequest
		chatReq.Messages = messages
		chatReq.Tools = toolDefs

		resp, err := r.streamTurn(runCtx, chatReq, emit)
		if err != nil && llm.IsContextLengthError(err) && len(messages) > keepRecentMessagesMin+2 {
			// API 明确报告物理上下文超限时立即兜底压缩并重试本轮。
			var sumText string
			var cIn, cOut int64
			messages, sumText, cIn, cOut = r.compactMessages(runCtx, req.LLMRequest, messages, emit)
			result.TokenInput += cIn
			result.TokenOutput += cOut
			result.LastInputTokens = estimateMessagesTokens(messages)
			if sumText != "" {
				result.CompactedSummary = sumText
			}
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
			result.Summary = strings.TrimSpace(resp.Content)
			result.Messages = messages
			if req.OnTurnComplete != nil {
				req.OnTurnComplete(turn, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
			}
			break
		}

		messages = append(messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		toolResults := r.executeToolBatch(runCtx, req.Tools, resp.ToolCalls, emit)
		result.ToolCalls += len(resp.ToolCalls)

		var stopHit *ToolResult
		var suspendHit *ToolResult
		for i, tc := range resp.ToolCalls {
			tr := toolResults[i]
			outText := TruncateHeadTail(tr.Output, maxToolOutputBytes)
			messages = append(messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    outText,
			})

			if tr.IsError {
				sig := buildErrorSignature(tc.Name, tc.Arguments, outText)
				if sig == lastErrSig {
					repeatErrCount++
				} else {
					lastErrSig = sig
					repeatErrCount = 1
				}
			} else {
				lastErrSig = ""
				repeatErrCount = 0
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

		if req.OnTurnComplete != nil {
			req.OnTurnComplete(turn, messages, result.TokenInput, result.TokenOutput, result.LastInputTokens)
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

		// 软信号反馈：连续多次相同报错时仅提醒模型评估策略，绝不强杀循环。
		if repeatErrCount > 0 && repeatErrCount%3 == 0 {
			notice := fmt.Sprintf("<system_notice>你已连续 %d 次收到相同或高度相似的工具报错。请停下来重新审视根因，考虑换一种排查路径、读取更多相关上下文，或在确实缺少外部条件时向用户说明情况。</system_notice>", repeatErrCount)
			messages = append(messages, llm.Message{
				Role:    "user",
				Content: notice,
			})
			emit(Event{Kind: "info", Text: fmt.Sprintf("检测到连续 %d 次重复报错，已向模型注入策略复盘提示", repeatErrCount)})
		}
	}

	return result, nil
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
					flushBuf(&reasonLine, "💭 ")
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
					flushBuf(&textLine, "✦ ")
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

// executeToolBatch 执行单轮工具调用：连续只读工具组并发执行，有副作用工具按序执行以保证确定性。
func (r *Runner) executeToolBatch(ctx context.Context, reg *Registry, calls []llm.ToolCall, emit func(Event)) []ToolResult {
	results := make([]ToolResult, len(calls))
	if reg == nil {
		for i, tc := range calls {
			results[i] = ToolResult{Output: "error: unknown tool " + tc.Name, IsError: true}
		}
		return results
	}

	i := 0
	for i < len(calls) {
		t, ok := reg.Get(calls[i].Name)
		if !ok || !t.ReadOnly {
			results[i] = execSingleTool(ctx, reg, calls[i], emit)
			i++
			continue
		}
		// 收集连续只读工具片段，使用 Go 1.27 sync.WaitGroup.Go 并发执行。
		j := i
		for j < len(calls) {
			nextT, nextOK := reg.Get(calls[j].Name)
			if !nextOK || !nextT.ReadOnly {
				break
			}
			j++
		}
		if j-i == 1 {
			results[i] = execSingleTool(ctx, reg, calls[i], emit)
		} else {
			var wg sync.WaitGroup
			for idx := i; idx < j; idx++ {
				callIdx := idx
				tc := calls[idx]
				wg.Go(func() {
					results[callIdx] = execSingleTool(ctx, reg, tc, emit)
				})
			}
			wg.Wait()
		}
		i = j
	}
	return results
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

func buildErrorSignature(name string, args map[string]any, out string) string {
	argBytes, _ := json.Marshal(args)
	head := out
	if len(head) > 200 {
		head = head[:200]
	}
	return name + "|" + string(argBytes) + "|" + strings.TrimSpace(head)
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
