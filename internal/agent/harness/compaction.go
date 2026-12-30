package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"pine/internal/llm"
)

const (
	// 即便底层模型支持百万上下文，编程 Agent 的高质量与高性价比工作区间仍集中在 ~112K 以内：
	// 0 → 112K 期间严格保持历史前缀字节级不可变，最大化命中 Prompt Caching；
	// 达到 160K × 70%（约 112K tokens）或历史多模态截图累计达上限时，执行两级检查点压缩：
	// Stage 1：先对早期超大工具输出做无 LLM 成本的观察折叠（Observation Masking）；
	// Stage 2：仍超水位时执行分块全覆盖语义摘要，并确定性注入结构化运行状态锚点防止“失忆”。
	defaultContextWindowTokens = 160000
	compactionTriggerRatio     = 70
	maskingReliefRatio         = 82 // Stage 1 折叠后低于阈值的 82% 则跳过 LLM 摘要
	keepRecentMessagesMin      = 4
	tailKeepTokenBudget        = 24000
	maxHistoryImages           = 12
	estimatedTokensPerImage    = 1500
	observationMaskMinBytes    = 2400
	compactionChunkMaxBytes    = 24000
	compactionMaxChunks        = 4
)

// shouldCompact 判断当前上下文是否已逼近物理窗口或历史图像上限（综合上次真实 input_tokens、含工具定义的估算与图片数）。
func shouldCompact(msgs []llm.Message, toolDefs []llm.ToolDef, lastInputTokens int64, windowTokens int64) bool {
	if len(msgs) <= keepRecentMessagesMin+2 {
		return false
	}
	if countMessageImages(msgs) >= maxHistoryImages {
		return true
	}
	threshold := compactionThreshold(windowTokens)
	if lastInputTokens >= threshold {
		return true
	}
	return estimateRequestTokens(msgs, toolDefs) >= threshold
}

func compactionThreshold(windowTokens int64) int64 {
	if windowTokens <= 0 {
		windowTokens = defaultContextWindowTokens
	}
	return windowTokens * compactionTriggerRatio / 100
}

// estimateMessagesTokens 对消息历史做 Token 估算（包含 ToolCall 实际参数体积与多模态图片，不再固定按 64 字节低估）。
func estimateMessagesTokens(msgs []llm.Message) int64 {
	var totalBytes int64
	var imageTokens int64
	for _, m := range msgs {
		totalBytes += int64(len(m.Content)) + 16
		for _, tc := range m.ToolCalls {
			totalBytes += int64(len(tc.Name)) + 32
			if len(tc.Arguments) > 0 {
				if b, err := json.Marshal(tc.Arguments); err == nil {
					totalBytes += int64(len(b))
				}
			}
		}
		imageTokens += int64(len(m.Images)) * estimatedTokensPerImage
	}
	return totalBytes/3 + imageTokens
}

// estimateRequestTokens 估算完整请求（历史消息 + 工具 Schema 定义）的 Token 体积。
func estimateRequestTokens(msgs []llm.Message, toolDefs []llm.ToolDef) int64 {
	tokens := estimateMessagesTokens(msgs)
	if len(toolDefs) > 0 {
		if b, err := json.Marshal(toolDefs); err == nil {
			tokens += int64(len(b)) / 3
		}
	}
	return tokens
}

// findCompactionWindow 定位头部固定区结束位置与尾部保留区起点：
// 尾部按 Token 预算（~24K tokens）动态保留，同时保证至少保留 keepRecentMessagesMin 条且绝不切开 assistant(ToolCalls) 与 tool 响应对。
func findCompactionWindow(msgs []llm.Message) (headEnd, tailStart int) {
	headEnd = 0
	if headEnd < len(msgs) && msgs[headEnd].Role == "system" {
		headEnd++
	}
	if headEnd < len(msgs) && msgs[headEnd].Role == "user" {
		headEnd++
	}
	if len(msgs)-headEnd <= keepRecentMessagesMin {
		return headEnd, headEnd
	}

	var accTokens int64
	kept := 0
	tailStart = len(msgs)
	for i := len(msgs) - 1; i >= headEnd; i-- {
		msgTok := estimateMessagesTokens(msgs[i : i+1])
		if kept >= keepRecentMessagesMin && accTokens+msgTok > tailKeepTokenBudget {
			break
		}
		accTokens += msgTok
		kept++
		tailStart = i
	}
	// 向前对齐，避免将 tool 消息与其前面的 assistant(ToolCalls) 切开。
	for tailStart > headEnd && msgs[tailStart].Role == "tool" {
		tailStart--
	}
	// 若起点恰好落在工具截图注入的 user 提示上且其前是 tool，再回退对齐完整一轮。
	for tailStart > headEnd && msgs[tailStart].Role == "user" && len(msgs[tailStart].Images) > 0 && msgs[tailStart-1].Role == "tool" {
		tailStart--
		for tailStart > headEnd && msgs[tailStart].Role == "tool" {
			tailStart--
		}
	}
	return headEnd, tailStart
}

// maskOldToolOutputs 执行 Stage 1 轻量化观察折叠（Observation Masking）：
// 将中间历史区内超过阈值的大体积 tool 输出折叠为紧凑首尾摘要，不修改头部与尾部保留区。
func maskOldToolOutputs(msgs []llm.Message, headEnd, tailStart int) ([]llm.Message, int) {
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	masked := 0
	for i := headEnd; i < tailStart; i++ {
		m := out[i]
		if m.Role != "tool" || len(m.Content) <= observationMaskMinBytes {
			continue
		}
		if strings.HasPrefix(m.Content, "[已折叠历史工具输出") {
			continue
		}
		toolLabel := m.ToolName
		if toolLabel == "" {
			toolLabel = "tool"
		}
		preview := TruncateHeadTail(m.Content, 800)
		m.Content = fmt.Sprintf("[已折叠历史工具输出：%s，原长 %d 字节]\n%s", toolLabel, len(m.Content), preview)
		out[i] = m
		masked++
	}
	return out, masked
}

type compactionResult struct {
	messages      []llm.Message
	summary       string
	tokenInput    int64
	tokenOutput   int64
	maskedOutputs int
	didSemantic   bool
}

// compactMessages 执行两级上下文压缩：
// 1）若未超图片上限且仅由大工具输出导致膨胀，先执行 Stage 1 Observation Masking；
// 2）否则执行 Stage 2 分块语义摘要（优先轻量模型），并在摘要头部确定性注入运行状态锚点。
func (r *Runner) compactMessages(
	ctx context.Context,
	baseReq llm.ChatRequest,
	compactLLM *llm.ChatRequest,
	toolDefs []llm.ToolDef,
	windowTokens int64,
	forceSemantic bool,
	stateAnchor string,
	msgs []llm.Message,
	emit func(Event),
) compactionResult {
	headEnd, tailStart := findCompactionWindow(msgs)
	if tailStart <= headEnd {
		return compactionResult{messages: msgs}
	}

	threshold := compactionThreshold(windowTokens)
	// Stage 1：无 LLM 成本的观察折叠（仅在非强制语义压缩且未超图片上限时尝试）。
	if !forceSemantic && countMessageImages(msgs) < maxHistoryImages {
		maskedMsgs, maskedCount := maskOldToolOutputs(msgs, headEnd, tailStart)
		if maskedCount > 0 {
			estAfter := estimateRequestTokens(maskedMsgs, toolDefs)
			if estAfter < threshold*maskingReliefRatio/100 {
				emit(Event{
					Kind: "compact",
					Text: fmt.Sprintf("✓ 轻量化观察折叠完成：折叠早期 %d 条大体积工具输出，估算上下文降至 ~%dK tokens（免 LLM 摘要调用）", maskedCount, estAfter/1000),
				})
				return compactionResult{
					messages:      maskedMsgs,
					maskedOutputs: maskedCount,
				}
			}
		}
	}

	// Stage 2：分块全覆盖语义压缩，避免 112K 历史被单次 24KB 截断丢弃 90% 信息。
	middle := msgs[headEnd:tailStart]
	chunks := buildCompactionChunks(middle, compactionChunkMaxBytes, compactionMaxChunks)

	emit(Event{
		Kind: "compact",
		Text: fmt.Sprintf("上下文逼近工作水位，正在将早期 %d 条历史消息（分 %d 块）压缩为结构化记忆...", len(middle), len(chunks)),
	})

	sumBase := baseReq
	if compactLLM != nil && strings.TrimSpace(compactLLM.Model) != "" {
		sumBase = *compactLLM
	}
	sumBase.Tools = nil

	var tokIn, tokOut int64
	partSummaries := make([]string, 0, len(chunks))
	for idx, chunkText := range chunks {
		prompt := chunkText
		if len(chunks) > 1 {
			prompt = fmt.Sprintf("【历史片段 %d/%d】\n%s", idx+1, len(chunks), chunkText)
		}
		sumReq := sumBase
		sumReq.Messages = []llm.Message{
			{
				Role: "system",
				Content: "你是上下文压缩助手。请将以下软件工程或部署执行历史压缩为精炼的结构化中文摘要，务必保留：" +
					"1）已确认的代码/环境事实及关键文件路径与行号范围（减少后续重复读取）；" +
					"2）已修改或创建的文件及关键变更；" +
					"3）已执行的命令、报错根因与测试结果；" +
					"4）尚未解决的问题或下一步目标。严禁编造事实。",
			},
			{
				Role:    "user",
				Content: prompt,
			},
		}
		if resp, err := r.gateway.Chat(ctx, sumReq); err == nil && strings.TrimSpace(resp.Content) != "" {
			partSummaries = append(partSummaries, strings.TrimSpace(resp.Content))
			tokIn += resp.TokenInput
			tokOut += resp.TokenOutput
		} else {
			partSummaries = append(partSummaries, TruncateHeadTail(chunkText, 3000))
		}
	}

	var memBody strings.Builder
	if anchor := strings.TrimSpace(stateAnchor); anchor != "" {
		memBody.WriteString("### 确定性运行状态锚点（系统自动同步）\n")
		memBody.WriteString(anchor)
		memBody.WriteString("\n\n")
	}
	memBody.WriteString("### 历史执行摘要\n")
	memBody.WriteString(strings.Join(partSummaries, "\n\n---\n\n"))
	summaryText := strings.TrimSpace(memBody.String())

	compacted := make([]llm.Message, 0, headEnd+1+len(msgs)-tailStart)
	compacted = append(compacted, msgs[:headEnd]...)
	compacted = append(compacted, llm.Message{
		Role:    "user",
		Content: "<compacted_memory>\n" + summaryText + "\n</compacted_memory>",
	})
	compacted = append(compacted, msgs[tailStart:]...)

	emit(Event{
		Kind: "compact",
		Text: fmt.Sprintf("✓ 上下文压缩完成（消息数 %d → %d）", len(msgs), len(compacted)),
	})
	return compactionResult{
		messages:    compacted,
		summary:     summaryText,
		tokenInput:  tokIn,
		tokenOutput: tokOut,
		didSemantic: true,
	}
}

// buildCompactionChunks 将早期对话历史渲染为带工具名与截图标记的文本，并按块上限切分为最多 maxChunks 块，
// 既保证全部关键历史参与摘要，又控制摘要调用次数与成本。
func buildCompactionChunks(middle []llm.Message, chunkMaxBytes, maxChunks int) []string {
	entries := make([]string, 0, len(middle))
	for _, m := range middle {
		limit := 1600
		if m.Role == "tool" {
			limit = 1200
		}
		content := TruncateHeadTail(m.Content, limit)
		imgNote := ""
		if len(m.Images) > 0 {
			imgNote = fmt.Sprintf(" [附带 %d 张页面截图]", len(m.Images))
		}
		var line string
		if len(m.ToolCalls) > 0 {
			names := make([]string, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Name)
			}
			line = fmt.Sprintf("[%s] tools=%s %s%s\n", m.Role, strings.Join(names, ","), content, imgNote)
		} else if m.Role == "tool" && m.ToolName != "" {
			errTag := ""
			if m.IsError {
				errTag = " [ERROR]"
			}
			line = fmt.Sprintf("[tool:%s%s] %s%s\n", m.ToolName, errTag, content, imgNote)
		} else {
			line = fmt.Sprintf("[%s] %s%s\n", m.Role, content, imgNote)
		}
		entries = append(entries, line)
	}

	var chunks []string
	var cur strings.Builder
	for _, e := range entries {
		if cur.Len() > 0 && cur.Len()+len(e) > chunkMaxBytes {
			chunks = append(chunks, cur.String())
			cur.Reset()
		}
		cur.WriteString(e)
	}
	if cur.Len() > 0 {
		chunks = append(chunks, cur.String())
	}
	if len(chunks) <= maxChunks {
		return chunks
	}
	// 超出最大块数时保留首块（早期关键发现）与最后 (maxChunks-1) 块（近期变更），并合并中间块首尾。
	out := make([]string, 0, maxChunks)
	out = append(out, chunks[0])
	midJoined := strings.Join(chunks[1:len(chunks)-(maxChunks-2)], "\n")
	if maxChunks >= 3 {
		out = append(out, TruncateHeadTail(midJoined, chunkMaxBytes))
		out = append(out, chunks[len(chunks)-(maxChunks-2):]...)
	} else {
		out = append(out, TruncateHeadTail(strings.Join(chunks[1:], "\n"), chunkMaxBytes))
	}
	return out
}
