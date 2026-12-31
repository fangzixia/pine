package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"pine/internal/llm"
)

const (
	// singleToolResultPersistBytes 是单个非 read_file 工具触发落盘持久化的字节阈值。
	singleToolResultPersistBytes = 20 * 1024
	// readFileToolResultInlineBytes 允许 read_file 保留更大内联空间，避免落盘后模型又用 read_file 循环读取。
	readFileToolResultInlineBytes = 32 * 1024
	// turnAggregateToolResultBytes 是单轮全部工具输出合计的上下文体积上限。
	turnAggregateToolResultBytes = 80 * 1024
	// persistedOutputPreviewBytes 是落盘引用消息中附带的首部预览大小。
	persistedOutputPreviewBytes = 2 * 1024
)

// ToolResultPersister 将超大工具输出持久化到隔离工作区外临时目录（如 /tmp/pine-tool-results/），
// 返回可读路径，使模型能够按需精准查看任意行段而非因硬截断永久丢失中间信息。
type ToolResultPersister func(ctx context.Context, toolCallID, toolName, content string) (filePath string, err error)

// contentReplacementState 冻结会话内每个 tool_call_id 的最终输出文本映射，
// 确保同一工具结果在后续多轮历史中始终保持字节级一致以保护 Prompt Cache。
type contentReplacementState struct {
	replacements map[string]string
}

func newContentReplacementState() *contentReplacementState {
	return &contentReplacementState{
		replacements: make(map[string]string),
	}
}

func (s *contentReplacementState) set(toolCallID, text string) {
	if s == nil || toolCallID == "" {
		return
	}
	s.replacements[toolCallID] = text
}

// applyTurnToolResultBudget 对单轮全部工具执行结果实施：
// 1）空结果防护（避免部分模型把空 tool_result 误判为回合终止）；
// 2）单条超大输出优先持久化落盘并返回 <persisted-output> 路径与换行对齐预览；
// 3）单轮聚合预算控制（当同轮并发返回多个大输出时，按体积从大到小依次降级为落盘/摘要预览）。
func applyTurnToolResultBudget(
	ctx context.Context,
	calls []llm.ToolCall,
	results []ToolResult,
	persister ToolResultPersister,
	state *contentReplacementState,
) ([]string, int) {
	outputs := make([]string, len(calls))
	persistedCount := 0
	isPersisted := make([]bool, len(calls))

	for i, tc := range calls {
		tr := results[i]
		raw := tr.Output
		if strings.TrimSpace(raw) == "" && len(tr.Images) == 0 {
			outputs[i] = fmt.Sprintf("(%s completed with no output)", tc.Name)
			continue
		}

		limit := singleToolResultPersistBytes
		if tc.Name == "read_file" {
			limit = readFileToolResultInlineBytes
		}
		if len(raw) <= limit {
			outputs[i] = raw
			continue
		}

		if tc.Name != "read_file" && persister != nil {
			if msg, ok := persistAndBuildRef(ctx, persister, tc.ID, tc.Name, raw); ok {
				outputs[i] = msg
				isPersisted[i] = true
				persistedCount++
				state.set(tc.ID, msg)
				continue
			}
		}
		outputs[i] = TruncateHeadTail(raw, limit)
	}

	// 检查单轮聚合体积是否超出上限，超限时按体积降序对尚未落盘的大输出执行落盘或二次裁剪。
	totalBytes := 0
	for _, out := range outputs {
		totalBytes += len(out)
	}
	if totalBytes > turnAggregateToolResultBytes && len(outputs) > 1 {
		indices := make([]int, len(outputs))
		for i := range indices {
			indices[i] = i
		}
		slices.SortFunc(indices, func(a, b int) int {
			return len(outputs[b]) - len(outputs[a])
		})
		for _, idx := range indices {
			if totalBytes <= turnAggregateToolResultBytes {
				break
			}
			if isPersisted[idx] || len(outputs[idx]) <= persistedOutputPreviewBytes*2 {
				continue
			}
			tc := calls[idx]
			raw := results[idx].Output
			oldLen := len(outputs[idx])
			if persister != nil && tc.Name != "read_file" {
				if msg, ok := persistAndBuildRef(ctx, persister, tc.ID, tc.Name, raw); ok {
					outputs[idx] = msg
					isPersisted[idx] = true
					persistedCount++
					state.set(tc.ID, msg)
					totalBytes -= oldLen - len(msg)
					continue
				}
			}
			clipped := TruncateHeadTail(outputs[idx], max(4096, turnAggregateToolResultBytes/len(outputs)))
			outputs[idx] = clipped
			totalBytes -= oldLen - len(clipped)
		}
	}

	return outputs, persistedCount
}

func persistAndBuildRef(ctx context.Context, persister ToolResultPersister, toolCallID, toolName, raw string) (string, bool) {
	filePath, err := persister(ctx, toolCallID, toolName, raw)
	if err != nil || strings.TrimSpace(filePath) == "" {
		return "", false
	}
	preview, hasMore := buildNewlineAlignedPreview(raw, persistedOutputPreviewBytes)
	var sb strings.Builder
	sb.WriteString("<persisted-output>\n")
	fmt.Fprintf(&sb, "工具 %s 输出体积较大（%d 字节），完整内容已持久化至：%s\n", toolName, len(raw), filePath)
	sb.WriteString("如需查看其余部分，可调用 read_file(path, start_line, end_line) 或在 run_command 中使用 rg/sed 精准检索该文件。\n\n")
	fmt.Fprintf(&sb, "前部预览（约 %d 字节）：\n%s", len(preview), preview)
	if hasMore {
		sb.WriteString("\n...\n")
	} else {
		sb.WriteByte('\n')
	}
	sb.WriteString("</persisted-output>")
	return sb.String(), true
}

func buildNewlineAlignedPreview(content string, maxBytes int) (string, bool) {
	if len(content) <= maxBytes {
		return content, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(content[cut]) {
		cut--
	}
	if nl := strings.LastIndexByte(content[:cut], '\n'); nl > maxBytes/2 {
		cut = nl
	}
	return content[:cut], true
}
