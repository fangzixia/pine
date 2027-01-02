package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"pine/internal/llm"
)

const (
	// autoCompactBufferTokens 在模型有效上下文窗口前预留压缩缓冲。
	autoCompactBufferTokens int64 = 13_000
	// maxSummaryReservedOutput 预留给压缩输出的最大输出空间。
	maxSummaryReservedOutput int64 = 20_000
	// workingContextCapTokens 即使底层模型支持百万上下文，编程任务高质量且高性价比工作水位仍收敛在 ~180K 以内。
	workingContextCapTokens int64 = 180_000

	// coldCacheTTL 超过该间隔未交互时可确认服务端 Prompt Cache 已过 5 分钟 TTL 变冷，
	// 此时本地微压缩清理历史旧工具输出不会额外击穿任何热缓存，反而直接削减冷恢复重写成本。
	coldCacheTTL = 5 * time.Minute

	keepRecentMessagesMin            = 4
	keepRecentColdToolResults        = 4
	minCompactionMiddleMessages      = 6
	tailKeepTokenBudget              = 24_000
	maxHistoryImages                 = 8
	keepRecentHistoryImages          = 4
	estimatedTokensPerImage          = 1500
	coldClearToolMinBytes            = 1600
	compactionChunkMaxBytes          = 24_000
	compactionMaxChunks              = 4
	maxCompactPTLRetries             = 3
	maxConsecutiveCompactionFailures = 3

	coldClearedToolPrefix     = "[已清理过期历史工具输出："
	prunedHistoryImageComment = "[更早页面截图已折叠以控制多模态上下文体积，文字诊断记录已保留]"
)

var (
	compactSummaryTagRe  = regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	compactAnalysisTagRe = regexp.MustCompile(`(?s)<analysis>.*?</analysis>`)
)

// effectiveCompactionThreshold 计算模型感知的上下文自动压缩触发阈值：
// 先基于模型物理窗口扣除输出预留与压缩缓冲，再约束在高质量工作水位上限内。
func effectiveCompactionThreshold(windowTokens int64, model string) int64 {
	if windowTokens <= 0 {
		windowTokens = llm.ResolveContextWindowTokens(model)
	}
	reservedOut := min(int64(llm.DefaultMaxOutputTokens(model)), maxSummaryReservedOutput)
	effectiveWindow := max(windowTokens-reservedOut, 32_000)
	threshold := effectiveWindow - autoCompactBufferTokens
	if threshold > workingContextCapTokens {
		return workingContextCapTokens
	}
	return max(threshold, 24_000)
}

// shouldCompact 判断当前上下文是否已逼近有效工作水位且具备足够的早期可压缩消息，
// 避免在历史图片已独立裁剪或可压缩区间过短时反复触发空转语义压缩。
func shouldCompact(msgs []llm.Message, toolDefs []llm.ToolDef, lastInputTokens int64, windowTokens int64, model string) bool {
	if len(msgs) <= keepRecentMessagesMin+minCompactionMiddleMessages {
		return false
	}
	threshold := effectiveCompactionThreshold(windowTokens, model)
	overThreshold := lastInputTokens >= threshold || estimateRequestTokens(msgs, toolDefs) >= threshold
	if !overThreshold {
		return false
	}
	headEnd, tailStart := findCompactionWindow(msgs)
	return tailStart-headEnd >= minCompactionMiddleMessages
}

// pruneOldHistoryImages 在历史多模态图片累计超过上限时执行零 LLM 成本滚动折叠：
// 仅保留最新 keepRecentHistoryImages 张原始图片，将更早消息的图片载荷替换为轻文本占位，
// 彻底消除多张截图反复触发整段 LLM 语义压缩死循环的问题。
func pruneOldHistoryImages(msgs []llm.Message) ([]llm.Message, int) {
	if countMessageImages(msgs) <= maxHistoryImages {
		return msgs, 0
	}
	out := slicesCloneMessages(msgs)
	kept := 0
	pruned := 0
	for i := len(out) - 1; i >= 0; i-- {
		imgCnt := len(out[i].Images)
		if imgCnt == 0 {
			continue
		}
		if kept < keepRecentHistoryImages {
			remain := keepRecentHistoryImages - kept
			if imgCnt <= remain {
				kept += imgCnt
				continue
			}
			// 单条消息携带多张图且跨越保留边界时，保留末尾最新图片。
			drop := imgCnt - remain
			out[i].Images = append([]llm.ImagePart(nil), out[i].Images[drop:]...)
			kept += remain
			pruned += drop
			if !strings.Contains(out[i].Content, prunedHistoryImageComment) {
				if strings.TrimSpace(out[i].Content) == "" {
					out[i].Content = prunedHistoryImageComment
				} else {
					out[i].Content += "\n" + prunedHistoryImageComment
				}
			}
			continue
		}
		out[i].Images = nil
		pruned += imgCnt
		if !strings.Contains(out[i].Content, prunedHistoryImageComment) {
			if strings.TrimSpace(out[i].Content) == "" {
				out[i].Content = prunedHistoryImageComment
			} else {
				out[i].Content += "\n" + prunedHistoryImageComment
			}
		}
	}
	return out, pruned
}

// maybeTimeBasedMicrocompact 仅在会话冷缓存恢复（距上轮活动超过 coldCacheTTL，确认服务端缓存已失效）时执行：
// 清理除最近 N 条之外的大体积历史工具结果，零 LLM 成本显著压缩冷重启首轮的缓存重写开销。
// 热缓存循环中绝不调用本函数，避免原地改写前缀击穿服务端 Prompt Cache。
func maybeTimeBasedMicrocompact(msgs []llm.Message, lastActivityAt time.Time, emit func(Event)) ([]llm.Message, int) {
	if lastActivityAt.IsZero() || time.Since(lastActivityAt) < coldCacheTTL {
		return msgs, 0
	}
	// 收集所有大体积历史工具输出索引，保留最后 keepRecentColdToolResults 条完整上下文。
	var toolIndices []int
	for i, m := range msgs {
		if m.Role == "tool" && len(m.Content) > coldClearToolMinBytes && !strings.HasPrefix(m.Content, coldClearedToolPrefix) {
			toolIndices = append(toolIndices, i)
		}
	}
	if len(toolIndices) <= keepRecentColdToolResults {
		return msgs, 0
	}
	clearUntil := len(toolIndices) - keepRecentColdToolResults
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	cleared := 0
	savedBytes := 0
	for _, idx := range toolIndices[:clearUntil] {
		m := out[idx]
		savedBytes += len(m.Content)
		label := m.ToolName
		if label == "" {
			label = "tool"
		}
		m.Content = fmt.Sprintf("%s%s，原长 %d 字节]", coldClearedToolPrefix, label, len(m.Content))
		out[idx] = m
		cleared++
	}
	if cleared > 0 && emit != nil {
		emit(Event{
			Kind: "compact",
			Text: fmt.Sprintf("✓ 冷恢复微压缩：距上次活动已超 %s（缓存已过期），已清理 %d 条早期工具输出（节省 ~%dK tokens）",
				time.Since(lastActivityAt).Round(time.Minute), cleared, savedBytes/3000),
		})
	}
	return out, cleared
}

// estimateMessagesTokens 对消息历史做保守 Token 估算（包含 ToolCall 参数体积与多模态图片）。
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

type compactionResult struct {
	messages            []llm.Message
	summary             string
	tokenInput          int64
	cachedInputTokens   int64
	tokenOutput         int64
	didSemantic         bool
	usedCacheFork       bool
	failed              bool
}

// compactMessages 执行生产级语义上下文压缩：
// 1）优先采用同前缀缓存共享 Fork 压缩（复用主循环完整 system + tools + messages 前缀，命中服务端 Prompt Cache 且无预截断信息损失）；
// 2）压缩请求自身若遇 413 上下文超限，按完整 API Round 自动丢弃最老历史并重试（最多 3 次）；
// 3）若同前缀 Fork 不可用或失败，自动降级为轻量模型分块摘要；
// 4）压缩后注入确定性状态锚点与 PostCompactRestoreProvider 提供的 Top-N 活跃最新文件内容。
func (r *Runner) compactMessages(
	ctx context.Context,
	baseReq llm.ChatRequest,
	compactLLM *llm.ChatRequest,
	toolDefs []llm.ToolDef,
	stateAnchor string,
	postCompactRestore func() string,
	msgs []llm.Message,
	emit func(Event),
) compactionResult {
	headEnd, tailStart := findCompactionWindow(msgs)
	if tailStart <= headEnd {
		return compactionResult{messages: msgs}
	}

	middle := msgs[headEnd:tailStart]
	emit(Event{
		Kind: "compact",
		Text: fmt.Sprintf("上下文逼近有效工作水位，正在将早期 %d 条历史消息压缩为结构化记忆（优先同前缀缓存复用）...", len(middle)),
	})

	// 优先策略：同前缀缓存共享 Fork 压缩（对标 Claude Code compact.ts promptCacheSharingEnabled）。
	// 直接沿用主循环的 system + toolDefs + 历史前缀，服务端缓存命中率通常 >90%，比冷启动独立小模型更快、更便宜且保真度高。
	summaryRaw, tokIn, cachedIn, tokOut, forkOK := r.compactViaCacheSharingFork(ctx, baseReq, toolDefs, msgs[:tailStart])

	usedCacheFork := forkOK
	if !forkOK {
		// 降级策略：按块摘要（优先使用轻量模型，标记 Background=true 避免 529 雪崩）。
		summaryRaw, tokIn, cachedIn, tokOut = r.compactViaChunksFallback(ctx, baseReq, compactLLM, middle)
	}
	if strings.TrimSpace(summaryRaw) == "" {
		return compactionResult{
			messages:          msgs,
			tokenInput:        tokIn,
			cachedInputTokens: cachedIn,
			tokenOutput:       tokOut,
			failed:            true,
		}
	}

	var memBody strings.Builder
	if anchor := strings.TrimSpace(stateAnchor); anchor != "" {
		memBody.WriteString("### 确定性运行状态锚点（系统自动同步）\n")
		memBody.WriteString(anchor)
		memBody.WriteString("\n\n")
	}
	memBody.WriteString("### 历史执行摘要\n")
	memBody.WriteString(strings.TrimSpace(summaryRaw))

	if postCompactRestore != nil {
		if restored := strings.TrimSpace(postCompactRestore()); restored != "" {
			memBody.WriteString("\n\n")
			memBody.WriteString(restored)
		}
	}
	summaryText := strings.TrimSpace(memBody.String())

	compacted := make([]llm.Message, 0, headEnd+1+len(msgs)-tailStart)
	compacted = append(compacted, msgs[:headEnd]...)
	compacted = append(compacted, llm.Message{
		Role:    "user",
		Content: "<compacted_memory>\n" + summaryText + "\n</compacted_memory>",
	})
	compacted = append(compacted, msgs[tailStart:]...)

	modeLabel := "分块摘要"
	if usedCacheFork {
		hitPct := 0.0
		if tokIn > 0 {
			hitPct = float64(cachedIn) * 100 / float64(tokIn)
		}
		modeLabel = fmt.Sprintf("同前缀缓存复用，缓存命中 %.0f%%", hitPct)
	}
	emit(Event{
		Kind: "compact",
		Text: fmt.Sprintf("✓ 上下文压缩完成（消息数 %d → %d，%s）", len(msgs), len(compacted), modeLabel),
	})
	return compactionResult{
		messages:          compacted,
		summary:           summaryText,
		tokenInput:        tokIn,
		cachedInputTokens: cachedIn,
		tokenOutput:       tokOut,
		didSemantic:       true,
		usedCacheFork:     usedCacheFork,
	}
}

// compactViaCacheSharingFork 复用主循环 byte-identical 前缀（system + toolDefs + 历史消息）
// 在末尾追加严格禁调工具的结构化 9 段式压缩指令，提取 <summary> 并剥离 <analysis> 草稿。
func (r *Runner) compactViaCacheSharingFork(
	ctx context.Context,
	baseReq llm.ChatRequest,
	toolDefs []llm.ToolDef,
	prefixMsgs []llm.Message,
) (summary string, tokIn, cachedIn, tokOut int64, ok bool) {
	// 剥离历史图片块并保留文本占位，避免多模态图片导致压缩请求自身 413。
	apiMsgs := stripImagesForCompaction(prefixMsgs)
	compactInstruction := llm.Message{
		Role:    "user",
		Content: buildStructuredCompactPrompt(),
	}

	for attempt := 0; attempt <= maxCompactPTLRetries; attempt++ {
		req := baseReq
		req.Tools = toolDefs
		req.Background = true
		req.Messages = append(slicesCloneMessages(apiMsgs), compactInstruction)
		if req.MaxTokens <= 0 || req.MaxTokens > int(maxSummaryReservedOutput) {
			req.MaxTokens = min(llm.DefaultMaxOutputTokens(req.Model), int(maxSummaryReservedOutput))
		}

		resp, err := r.gateway.Chat(ctx, req)
		if err != nil {
			if llm.IsContextLengthError(err) && attempt < maxCompactPTLRetries {
				trimmed := truncateHeadForPTLRetry(apiMsgs)
				if trimmed == nil {
					return "", tokIn, cachedIn, tokOut, false
				}
				apiMsgs = trimmed
				continue
			}
			return "", tokIn, cachedIn, tokOut, false
		}
		tokIn += resp.TokenInput
		cachedIn += resp.CachedInputTokens
		tokOut += resp.TokenOutput

		extracted := extractCompactSummaryBody(resp.Content)
		if extracted != "" {
			return extracted, tokIn, cachedIn, tokOut, true
		}
		// 若模型无视禁令只发了 tool_calls 没输出文本，结束 Fork 尝试并交由分块降级兜底。
		return "", tokIn, cachedIn, tokOut, false
	}
	return "", tokIn, cachedIn, tokOut, false
}

func (r *Runner) compactViaChunksFallback(
	ctx context.Context,
	baseReq llm.ChatRequest,
	compactLLM *llm.ChatRequest,
	middle []llm.Message,
) (summary string, tokIn, cachedIn, tokOut int64) {
	chunks := buildCompactionChunks(middle, compactionChunkMaxBytes, compactionMaxChunks)
	sumBase := baseReq
	if compactLLM != nil && strings.TrimSpace(compactLLM.Model) != "" {
		sumBase = *compactLLM
	}
	sumBase.Tools = nil
	sumBase.EnableWebSearch = false
	sumBase.Background = true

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
					"1）用户原始诉求与全部纠偏指令；" +
					"2）已确认的代码/环境事实及关键文件路径、符号与行号范围；" +
					"3）已修改或创建的文件及关键变更片段；" +
					"4）已执行的命令、报错根因与修复结果；" +
					"5）尚未解决的问题与下一步目标。严禁编造事实。",
			},
			{
				Role:    "user",
				Content: prompt,
			},
		}
		if resp, err := r.gateway.Chat(ctx, sumReq); err == nil && strings.TrimSpace(resp.Content) != "" {
			partSummaries = append(partSummaries, strings.TrimSpace(resp.Content))
			tokIn += resp.TokenInput
			cachedIn += resp.CachedInputTokens
			tokOut += resp.TokenOutput
		} else {
			partSummaries = append(partSummaries, TruncateHeadTail(chunkText, 3000))
		}
	}
	return strings.Join(partSummaries, "\n\n---\n\n"), tokIn, cachedIn, tokOut
}

func buildStructuredCompactPrompt() string {
	return `CRITICAL: 仅输出纯文本摘要，严禁调用任何工具！
- 严禁调用 read_file、edit_file、run_command、grep_search 或其他任何工具；工具调用会被直接拒绝并导致本次压缩失败。
- 你已拥有上方全部完整对话历史，请直接输出 <analysis> 思考草稿，随后输出 <summary> 结构化中文摘要（<analysis> 仅用于你自查遗漏，系统注入上下文时会自动剥离）。

请在 <summary> 中按以下 9 个小节精炼、准确地总结当前为止的执行历史（严禁编造未验证事实）：
1. 核心需求与目标：用户原始需求及关键验收边界
2. 关键技术概念与环境约束：项目架构、技术栈、命令入口与环境特征
3. 已查阅与改动的文件及代码要点：精确文件路径、关键函数/行号、变更要点与必要代码片段
4. 报错与修复记录：遇到过的真实报错根因、已生效的修复方式与验证结果
5. 已解决问题与进行中排查：已闭环事项与尚未定位的疑点
6. 全部用户指令与纠偏：逐条保留所有非工具结果的真实用户消息与纠偏要求
7. 待办任务清单：尚未完成的明确子任务
8. 压缩前即时工作现场：最近几轮正在处理的具体文件与动作
9. 下一步直接衔接动作：紧接当前进度应立即执行的下一步（不得偏离原需求）`
}

// extractCompactSummaryBody 提取 <summary>...</summary> 正式内容并剔除 <analysis> 草稿。
func extractCompactSummaryBody(raw string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	if m := compactSummaryTagRe.FindStringSubmatch(text); len(m) == 2 {
		if body := strings.TrimSpace(m[1]); body != "" {
			return body
		}
	}
	stripped := strings.TrimSpace(compactAnalysisTagRe.ReplaceAllString(text, ""))
	return stripped
}

// stripImagesForCompaction 复制消息序列并剥离所有图片二进制载荷，保留文本占位避免压缩请求 413。
func stripImagesForCompaction(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, len(msgs))
	for i, m := range msgs {
		if len(m.Images) > 0 {
			m.Images = nil
			if strings.TrimSpace(m.Content) == "" {
				m.Content = "[历史图片已省略]"
			} else {
				m.Content += "\n[历史图片已省略]"
			}
		}
		out[i] = m
	}
	return out
}

func slicesCloneMessages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, len(msgs))
	copy(out, msgs)
	return out
}

// truncateHeadForPTLRetry 在压缩请求自身触发 context_length_exceeded 时，
// 按完整 API Round（绝不拆散 assistant(ToolCalls) 与后续 tool 响应）丢弃头部约 20% 历史并重试。
func truncateHeadForPTLRetry(msgs []llm.Message) []llm.Message {
	headEnd := 0
	if headEnd < len(msgs) && msgs[headEnd].Role == "system" {
		headEnd++
	}
	body := msgs[headEnd:]
	if len(body) < 4 {
		return nil
	}
	// 将消息按完整轮次切分为 groups（每遇到非 tool 的 assistant 或独立 user 开启新组）。
	var groups [][]llm.Message
	var cur []llm.Message
	for _, m := range body {
		if len(cur) > 0 && m.Role == "assistant" {
			groups = append(groups, cur)
			cur = nil
		}
		cur = append(cur, m)
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	if len(groups) < 2 {
		return nil
	}
	dropCount := max(1, len(groups)/5)
	if dropCount >= len(groups) {
		dropCount = len(groups) - 1
	}
	out := make([]llm.Message, 0, len(msgs))
	out = append(out, msgs[:headEnd]...)
	// 若剩余首条为 assistant，补一条轻量 user 锚点满足交替协议。
	remaining := groups[dropCount:]
	if len(remaining) > 0 && len(remaining[0]) > 0 && remaining[0][0].Role == "assistant" {
		out = append(out, llm.Message{
			Role:    "user",
			Content: "[较早对话已因上下文超限截断，以下为后续历史]",
		})
	}
	for _, g := range remaining {
		out = append(out, g...)
	}
	return out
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
