package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// WebSearchVendor 标识模型渠道所属的联网搜索协议适配厂商。
type WebSearchVendor string

const (
	WebSearchVendorOpenAI    WebSearchVendor = "openai"
	WebSearchVendorDeepSeek  WebSearchVendor = "deepseek"
	WebSearchVendorAnthropic WebSearchVendor = "anthropic"
	WebSearchVendorGemini    WebSearchVendor = "gemini"
	WebSearchVendorQwen      WebSearchVendor = "qwen"
	WebSearchVendorZhipu     WebSearchVendor = "zhipu"
	WebSearchVendorKimi      WebSearchVendor = "kimi"
	WebSearchVendorLocal     WebSearchVendor = "local"
	WebSearchVendorGeneric   WebSearchVendor = "generic"
)

// WebSearchCapability 描述指定「协议 + BaseURL + 模型」的服务端内置联网搜索能力与推荐默认值。
type WebSearchCapability struct {
	Vendor         WebSearchVendor `json:"vendor"`
	Supported      bool            `json:"supported"`
	DefaultEnabled bool            `json:"default_enabled"`
	IsLocal        bool            `json:"is_local"`
}

// DetectWebSearchVendor 根据协议类型与 BaseURL 识别服务端内置联网搜索协议归属。
func DetectWebSearchVendor(providerType, baseURL string) WebSearchVendor {
	pt := strings.ToLower(strings.TrimSpace(providerType))
	rawURL := strings.TrimSpace(baseURL)
	if IsLocalEndpoint(rawURL) {
		return WebSearchVendorLocal
	}
	host := extractURLHost(rawURL)

	switch {
	case strings.Contains(host, "deepseek.com"):
		return WebSearchVendorDeepSeek
	case strings.Contains(host, "dashscope") && strings.Contains(host, "aliyuncs.com"):
		return WebSearchVendorQwen
	case strings.Contains(host, "bigmodel.cn") || host == "api.z.ai" || strings.HasSuffix(host, ".z.ai"):
		return WebSearchVendorZhipu
	case strings.Contains(host, "moonshot.cn") || strings.Contains(host, "moonshot.ai"):
		return WebSearchVendorKimi
	case pt == "anthropic":
		if host == "" || strings.Contains(host, "anthropic.com") {
			return WebSearchVendorAnthropic
		}
		return WebSearchVendorGeneric
	case pt == "gemini":
		if host == "" || strings.Contains(host, "generativelanguage.googleapis.com") {
			return WebSearchVendorGemini
		}
		return WebSearchVendorGeneric
	case pt == "openai_compat" || pt == "openai" || pt == "openai_codex":
		if host == "" || strings.Contains(host, "api.openai.com") || strings.Contains(host, "chatgpt.com") {
			return WebSearchVendorOpenAI
		}
		return WebSearchVendorGeneric
	case pt == "openai_chat":
		if host == "" || strings.Contains(host, "api.openai.com") {
			return WebSearchVendorOpenAI
		}
		return WebSearchVendorGeneric
	default:
		return WebSearchVendorGeneric
	}
}

// ResolveWebSearchCapability 基于当前各厂商在售主流模型判断内置联网搜索支持情况与默认开关。
// 规则：官方在售主流支持模型默认开启；老旧模型、不兼容工具混用的模型及未知第三方网关默认关闭；
// 本地模型默认关闭但允许用户手动开启。
func ResolveWebSearchCapability(providerType, baseURL, model string) WebSearchCapability {
	pt := strings.ToLower(strings.TrimSpace(providerType))
	m := strings.ToLower(strings.TrimSpace(model))
	vendor := DetectWebSearchVendor(pt, baseURL)
	if vendor == WebSearchVendorLocal {
		return WebSearchCapability{
			Vendor:         WebSearchVendorLocal,
			Supported:      false,
			DefaultEnabled: false,
			IsLocal:        true,
		}
	}

	supported := false
	switch vendor {
	case WebSearchVendorOpenAI:
		// OpenAI 仅 Responses API（openai_compat）支持通用 web_search 与自定义函数工具混用。
		if pt == "openai_compat" || pt == "openai" {
			supported = isOpenAIMainstreamWebSearchModel(m)
		}
	case WebSearchVendorDeepSeek:
		if pt == "openai_compat" || pt == "openai" || pt == "openai_chat" {
			supported = isDeepSeekMainstreamWebSearchModel(m)
		}
	case WebSearchVendorAnthropic:
		if pt == "anthropic" {
			supported = isAnthropicMainstreamWebSearchModel(m)
		}
	case WebSearchVendorGemini:
		// Gemini 仅 3.x / 4.x 支持在同一请求内将 google_search 与自定义 FunctionDeclarations 混用。
		if pt == "gemini" {
			supported = isGeminiMainstreamWebSearchModel(m)
		}
	case WebSearchVendorQwen:
		if pt == "openai_chat" {
			supported = isQwenMainstreamWebSearchModel(m)
		}
	case WebSearchVendorZhipu:
		if pt == "openai_chat" {
			supported = isZhipuMainstreamWebSearchModel(m)
		}
	case WebSearchVendorKimi:
		if pt == "openai_chat" {
			supported = isKimiMainstreamWebSearchModel(m)
		}
	}

	return WebSearchCapability{
		Vendor:         vendor,
		Supported:      supported,
		DefaultEnabled: supported,
	}
}

func isOpenAIMainstreamWebSearchModel(m string) bool {
	if m == "" {
		return false
	}
	return strings.HasPrefix(m, "gpt-6") ||
		strings.HasPrefix(m, "gpt-5") ||
		strings.HasPrefix(m, "gpt-4.1") ||
		strings.HasPrefix(m, "gpt-4o") ||
		m == "o3" || strings.HasPrefix(m, "o3-") && !strings.HasPrefix(m, "o3-mini") ||
		strings.HasPrefix(m, "o4-mini")
}

func isDeepSeekMainstreamWebSearchModel(m string) bool {
	return strings.HasPrefix(m, "deepseek-flash") ||
		strings.HasPrefix(m, "deepseek-v4-pro") ||
		strings.HasPrefix(m, "deepseek-chat") ||
		strings.HasPrefix(m, "deepseek-reasoner")
}

func isAnthropicMainstreamWebSearchModel(m string) bool {
	if !strings.HasPrefix(m, "claude-") {
		return false
	}
	// 现役 Claude 4 / Claude 5 系列（如 claude-opus-5.6 / claude-sonnet-4-20250514 / claude-4-*）。
	return hasMajorVersionToken(m, "4") || hasMajorVersionToken(m, "5")
}

func isGeminiMainstreamWebSearchModel(m string) bool {
	return strings.HasPrefix(m, "gemini-4") || strings.HasPrefix(m, "gemini-3")
}

func isQwenMainstreamWebSearchModel(m string) bool {
	if strings.Contains(m, "omni") || strings.Contains(m, "-vl") || strings.Contains(m, "audio") {
		return false
	}
	return strings.HasPrefix(m, "qwen4") ||
		strings.HasPrefix(m, "qwen3.9") ||
		strings.HasPrefix(m, "qwen3.8") ||
		strings.HasPrefix(m, "qwen3.7") ||
		strings.HasPrefix(m, "qwen3.6") ||
		strings.HasPrefix(m, "qwen3.5") ||
		strings.HasPrefix(m, "qwen-deep-research") ||
		strings.HasPrefix(m, "qwen-max") ||
		strings.HasPrefix(m, "qwen-plus") ||
		strings.HasPrefix(m, "qwen-flash") ||
		strings.HasPrefix(m, "qwen-coder-plus")
}

func isZhipuMainstreamWebSearchModel(m string) bool {
	if strings.HasPrefix(m, "glm-5v") || strings.HasPrefix(m, "glm-4v") {
		return false
	}
	return strings.HasPrefix(m, "glm-5") ||
		strings.HasPrefix(m, "glm-4.9") ||
		strings.HasPrefix(m, "glm-4.8") ||
		strings.HasPrefix(m, "glm-4.7") ||
		strings.HasPrefix(m, "glm-4.6") ||
		strings.HasPrefix(m, "glm-4.5") ||
		strings.HasPrefix(m, "glm-4-plus")
}

func isKimiMainstreamWebSearchModel(m string) bool {
	return strings.HasPrefix(m, "kimi-k3") || strings.HasPrefix(m, "kimi-k2")
}

func hasMajorVersionToken(model, major string) bool {
	for tok := range strings.SplitSeq(model, "-") {
		if tok == major || strings.HasPrefix(tok, major+".") {
			return true
		}
	}
	return false
}

func extractURLHost(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return strings.ToLower(rawURL)
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}

// IsWebSearchUnsupportedError 判断错误是否明确属于上游模型/协议拒绝服务端内置联网搜索工具，
// 避免将 429 限流、5xx 抖动、鉴权失败或上下文超限误判为“不支持联网搜索”。
func IsWebSearchUnsupportedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if IsContextLengthError(err) || isRetryableError(err) {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Gemini 旧模型将 google_search 与 FunctionDeclarations 混用时的明确错误。
	if strings.Contains(msg, "tool use with function calling is unsupported") ||
		strings.Contains(msg, "google_search") && (strings.Contains(msg, "unsupported") || strings.Contains(msg, "not supported") || strings.Contains(msg, "invalid")) {
		return true
	}
	// 各厂商内置搜索关键字 + 参数/工具拒绝特征。
	searchTokens := []string{
		"web_search",
		"deepseek_web_search",
		"deepseek_read_url",
		"enable_search",
		"search_options",
		"builtin_function",
		"$web_search",
	}
	rejectHints := []string{
		"not supported",
		"unsupported",
		"invalid",
		"unknown",
		"unrecognized",
		"not allowed",
		"not available",
		"does not support",
		"invalid_request_error",
		"invalidparameter",
		"expected 'function'",
		"must be 'function'",
		"only 'function'",
	}
	hasToken := false
	for _, tok := range searchTokens {
		if strings.Contains(msg, tok) {
			hasToken = true
			break
		}
	}
	if !hasToken {
		return false
	}
	for _, hint := range rejectHints {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

// jsonBodyMergeTransport 在不修改全局 http.Client 的前提下，为单个请求向 JSON 载荷顶层安全注入厂商扩展字段
// （如通义千问 DashScope 的 enable_search / search_options），并原样透传流式或非流式响应。
type jsonBodyMergeTransport struct {
	base   http.RoundTripper
	fields map[string]any
}

func (t *jsonBodyMergeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	if req.Body == nil || len(t.fields) == 0 {
		return base.RoundTrip(req)
	}
	raw, err := io.ReadAll(req.Body)
	_ = req.Body.Close()
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if uerr := json.Unmarshal(raw, &payload); uerr != nil || payload == nil {
		cloned := req.Clone(req.Context())
		cloned.Body = io.NopCloser(bytes.NewReader(raw))
		cloned.ContentLength = int64(len(raw))
		cloned.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(raw)), nil
		}
		return base.RoundTrip(cloned)
	}
	for k, v := range t.fields {
		if _, exists := payload[k]; !exists {
			payload[k] = v
		}
	}
	merged, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	cloned := req.Clone(req.Context())
	cloned.Body = io.NopCloser(bytes.NewReader(merged))
	cloned.ContentLength = int64(len(merged))
	cloned.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(merged)), nil
	}
	return base.RoundTrip(cloned)
}

func (g *Gateway) httpClientWithJSONFields(fields map[string]any) *http.Client {
	if len(fields) == 0 {
		return g.httpClient
	}
	cp := *g.httpClient
	cp.Transport = &jsonBodyMergeTransport{
		base:   g.httpClient.Transport,
		fields: fields,
	}
	return &cp
}

// isResponsesWebSearchItem 判断 Responses API 输出项是否属于服务端托管的联网搜索或网页读取工具。
func isResponsesWebSearchItem(itemType, itemName string) bool {
	t := strings.ToLower(strings.TrimSpace(itemType))
	n := strings.ToLower(strings.TrimSpace(itemName))
	if t == "web_search_call" || strings.Contains(t, "web_search") || strings.Contains(t, "read_url") {
		return true
	}
	return n == "deepseek_web_search" || n == "deepseek_read_url" || n == "web_search"
}
