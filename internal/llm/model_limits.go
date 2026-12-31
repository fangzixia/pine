package llm

import "strings"

const (
	// DefaultContextWindowTokens 是未知模型时的保守物理上下文窗口默认值。
	DefaultContextWindowTokens int64 = 160_000
	// DefaultEscalatedMaxOutputTokens 是触发 max_tokens 截断时原地阶梯升级的目标输出上限。
	DefaultEscalatedMaxOutputTokens = 64_000
)

// ResolveContextWindowTokens 根据模型名称解析其物理上下文窗口大小（tokens）。
// 仅用于推导安全压缩水位，遇到未知模型时返回保守默认值 160,000。
func ResolveContextWindowTokens(model string) int64 {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return DefaultContextWindowTokens
	}
	switch {
	// Google Gemini 2.x / 3.x：1M 上下文窗口
	case strings.Contains(m, "gemini-2."), strings.Contains(m, "gemini-3"), strings.Contains(m, "gemini-1.5-pro"):
		return 1_000_000
	// OpenAI GPT-4.1 系列：1M 上下文窗口
	case strings.Contains(m, "gpt-4.1"):
		return 1_000_000
	// OpenAI GPT-5 / Codex 系列：400K 上下文窗口
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "codex"):
		return 400_000
	// Anthropic Claude 3.5 / 3.7 / 4.x 系列：200K（显式 1m 变体按 1M）
	case strings.Contains(m, "claude"):
		if strings.Contains(m, "1m") {
			return 1_000_000
		}
		return 200_000
	// OpenAI o1 / o3 / o4 推理系列：200K
	case strings.HasPrefix(m, "o1"), strings.HasPrefix(m, "o3"), strings.HasPrefix(m, "o4"),
		strings.Contains(m, "/o1"), strings.Contains(m, "/o3"), strings.Contains(m, "/o4"):
		return 200_000
	// OpenAI GPT-4o / DeepSeek / Qwen / GLM / Kimi / Llama 常见 128K~256K 窗口
	case strings.Contains(m, "qwen3"), strings.Contains(m, "kimi-k2"):
		return 256_000
	case strings.Contains(m, "gpt-4o"), strings.Contains(m, "deepseek"), strings.Contains(m, "qwen"), strings.Contains(m, "glm-4"), strings.Contains(m, "llama-3"):
		return 128_000
	default:
		return DefaultContextWindowTokens
	}
}

// DefaultMaxOutputTokens 返回指定模型默认的安全单次输出 Token 上限。
func DefaultMaxOutputTokens(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude-3-5"), strings.Contains(m, "claude-3.5"), strings.Contains(m, "claude-3-opus"):
		return 8192
	case strings.Contains(m, "claude"):
		return 32768
	case strings.Contains(m, "gemini-2.5"), strings.Contains(m, "gemini-3"):
		return 32768
	case strings.Contains(m, "gpt-5"), strings.Contains(m, "codex"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return 32768
	default:
		return 16384
	}
}

// EscalatedMaxOutputTokens 返回触发 max_tokens 截断后允许原地阶梯升级的最大单次输出上限。
func EscalatedMaxOutputTokens(model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude-3-5"), strings.Contains(m, "claude-3.5"), strings.Contains(m, "claude-3-opus"):
		return 8192
	case strings.Contains(m, "claude"), strings.Contains(m, "gemini-2.5"), strings.Contains(m, "gemini-3"),
		strings.Contains(m, "gpt-5"), strings.Contains(m, "codex"), strings.Contains(m, "o3"), strings.Contains(m, "o4"):
		return DefaultEscalatedMaxOutputTokens
	default:
		return 32768
	}
}
