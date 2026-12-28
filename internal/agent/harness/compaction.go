package harness

import (
	"context"
	"fmt"
	"strings"

	"matrix/internal/llm"
)

const (
	// 即便底层模型支持百万上下文，编程 Agent 的高质量与高性价比工作区间仍集中在 ~112K 以内：
	// 0 → 112K 期间严格保持历史前缀字节级不可变，最大化命中各厂商 Prompt Caching；
	// 达到 160K × 70%（约 112K tokens）或历史多模态截图累计达上限时执行一次性检查点压缩，
	// 既规避长上下文注意力衰减与图像 Token 膨胀，又避免中途原地修改历史消息击穿缓存。
	defaultContextWindowTokens = 160000
	compactionTriggerRatio     = 70
	keepRecentMessagesMin      = 8
	maxHistoryImages           = 12
	estimatedTokensPerImage    = 1500
)

// shouldCompact 判断当前上下文是否已逼近物理窗口或历史图像上限（按上次真实 input_tokens、字符估算与图片数综合判断）。
func shouldCompact(msgs []llm.Message, lastInputTokens int64, windowTokens int64) bool {
	if len(msgs) <= keepRecentMessagesMin+2 {
		return false
	}
	if countMessageImages(msgs) >= maxHistoryImages {
		return true
	}
	if windowTokens <= 0 {
		windowTokens = defaultContextWindowTokens
	}
	threshold := windowTokens * compactionTriggerRatio / 100
	if lastInputTokens >= threshold {
		return true
	}
	return estimateMessagesTokens(msgs) >= threshold
}

// estimateMessagesTokens 对消息历史做粗略 Token 估算（约 3 字节/token，叠加图片估算 Token）。
func estimateMessagesTokens(msgs []llm.Message) int64 {
	var totalBytes int64
	var imageTokens int64
	for _, m := range msgs {
		totalBytes += int64(len(m.Content))
		for _, tc := range m.ToolCalls {
			totalBytes += int64(len(tc.Name)) + 64
		}
		imageTokens += int64(len(m.Images)) * estimatedTokensPerImage
	}
	return totalBytes/3 + imageTokens
}

// compactMessages 将早期对话历史压缩为结构化 <compacted_memory>，严格保持 system、原始目标及最近完整工具调用对。
func (r *Runner) compactMessages(
	ctx context.Context,
	baseReq llm.ChatRequest,
	msgs []llm.Message,
	emit func(Event),
) ([]llm.Message, string, int64, int64) {
	if len(msgs) <= keepRecentMessagesMin+2 {
		return msgs, "", 0, 0
	}

	// 定位头部固定区（system + 首条 user 目标）。
	headEnd := 0
	if headEnd < len(msgs) && msgs[headEnd].Role == "system" {
		headEnd++
	}
	if headEnd < len(msgs) && msgs[headEnd].Role == "user" {
		headEnd++
	}

	// 定位尾部保留区起点，确保不会把 tool 消息与对应的 assistant(ToolCalls) 切开。
	tailStart := max(headEnd, len(msgs)-keepRecentMessagesMin)
	for tailStart > headEnd && msgs[tailStart].Role == "tool" {
		tailStart--
	}
	if tailStart <= headEnd {
		return msgs, "", 0, 0
	}

	middle := msgs[headEnd:tailStart]
	var transcript strings.Builder
	for _, m := range middle {
		content := TruncateHeadTail(m.Content, 1200)
		imgNote := ""
		if len(m.Images) > 0 {
			imgNote = fmt.Sprintf(" [附带 %d 张页面截图]", len(m.Images))
		}
		if len(m.ToolCalls) > 0 {
			names := make([]string, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				names = append(names, tc.Name)
			}
			fmt.Fprintf(&transcript, "[%s] tools=%s %s%s\n", m.Role, strings.Join(names, ","), content, imgNote)
		} else {
			fmt.Fprintf(&transcript, "[%s] %s%s\n", m.Role, content, imgNote)
		}
	}

	emit(Event{
		Kind: "compact",
		Text: fmt.Sprintf("上下文逼近物理窗口上限，正在将早期 %d 条历史消息压缩为结构化记忆...", len(middle)),
	})

	summaryText := ""
	var tokIn, tokOut int64
	sumReq := baseReq
	sumReq.Tools = nil
	sumReq.Messages = []llm.Message{
		{
			Role:    "system",
			Content: "你是上下文压缩助手。请将以下软件工程或部署执行历史压缩为精炼的结构化中文摘要，务必保留：1）已确认的代码/环境事实及关键文件路径与行号范围（减少后续重复读取）；2）已修改或创建的文件及关键变更；3）已执行的命令、报错根因与测试结果；4）尚未解决的问题或下一步目标。严禁编造事实。",
		},
		{
			Role:    "user",
			Content: TruncateHeadTail(transcript.String(), 24000),
		},
	}
	if resp, err := r.gateway.Chat(ctx, sumReq); err == nil && strings.TrimSpace(resp.Content) != "" {
		summaryText = strings.TrimSpace(resp.Content)
		tokIn = resp.TokenInput
		tokOut = resp.TokenOutput
	} else {
		// 若压缩调用失败，降级为保底截断摘要，确保主循环不中断。
		summaryText = TruncateHeadTail(transcript.String(), 4000)
	}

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
	return compacted, summaryText, tokIn, tokOut
}
