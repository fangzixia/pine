package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

// LiveActivity 表示需求或异步任务当前正在执行的最新一条可读动态消息。
type LiveActivity struct {
	JobID string    `json:"job_id,omitempty"`
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	TS    time.Time `json:"ts"`
}

const maxLiveActivityRunes = 120

// IsInternalLogKind 判断日志类型是否属于仅用于前端统计/结构化面板的内部事件，不适合作为单行动态展示。
func IsInternalLogKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "usage", "stats", "todo", "compact", "metrics":
		return true
	default:
		return false
	}
}

// ExtractLiveActivity 将原始任务日志清洗为单行可读的执行动态；
// 若日志属于内部指标、空白内容或纯代码围栏/分隔线，则返回 false。
func ExtractLiveActivity(jobID, kind, text string, ts time.Time) (LiveActivity, bool) {
	cleanKind := strings.TrimSpace(kind)
	if cleanKind == "" || IsInternalLogKind(cleanKind) {
		return LiveActivity{}, false
	}
	cleanText := sanitizeLiveActivityText(text)
	if cleanText == "" {
		return LiveActivity{}, false
	}
	return LiveActivity{
		JobID: jobID,
		Kind:  cleanKind,
		Text:  cleanText,
		TS:    ts,
	}, true
}

// sanitizeLiveActivityText 从多行原始日志中提取首条有效可读文本并清理常见 Markdown 噪音符号。
func sanitizeLiveActivityText(raw string) string {
	for line := range strings.SplitSeq(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		// 跳过纯代码围栏与水平分隔线，避免流式输出碎片在概览卡片闪现。
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") {
			continue
		}
		if isMarkdownDivider(s) {
			continue
		}

		// 保留有语义的前缀图标（思考/正文/工具调用），再清理正文内的 Markdown 标记。
		prefix := ""
		for _, p := range []string{"⚙ ", "✦ ", "💭 "} {
			if strings.HasPrefix(s, p) {
				prefix = p
				s = strings.TrimSpace(strings.TrimPrefix(s, p))
				break
			}
		}
		if strings.HasPrefix(s, "```") || strings.HasPrefix(s, "~~~") || isMarkdownDivider(s) {
			continue
		}

		s = strings.TrimLeft(s, "#>-*• ")
		s = strings.ReplaceAll(s, "**", "")
		s = strings.ReplaceAll(s, "__", "")
		s = strings.ReplaceAll(s, "`", "")
		s = strings.Join(strings.Fields(s), " ")
		if s == "" {
			continue
		}

		out := prefix + s
		if utf8.RuneCountInString(out) > maxLiveActivityRunes {
			runes := []rune(out)
			out = string(runes[:maxLiveActivityRunes-1]) + "…"
		}
		return out
	}
	return ""
}

func isMarkdownDivider(s string) bool {
	if len(s) < 3 {
		return false
	}
	for _, r := range s {
		if r != '-' && r != '*' && r != '_' && r != '=' && r != ' ' {
			return false
		}
	}
	return true
}
