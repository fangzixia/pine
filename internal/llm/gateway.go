// Package llm 实现统一大模型网关，支持 OpenAI 兼容协议、Anthropic、Gemini 与确定性 MockProvider，并支持组织自有渠道与平台内置引擎路由。
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	openai "github.com/sashabaranov/go-openai"
	"google.golang.org/genai"
	"pine/internal/netguard"
	"pine/internal/timeutil"
)

// ToolDef 描述提供给大模型调用的函数工具定义。
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ToolCall 表示模型发起的一次工具调用。
type ToolCall struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
}

// ImagePart 表示随对话消息发送的多模态图片载荷（支持 Data URL / Base64）。
type ImagePart struct {
	MimeType   string `json:"mime_type"`
	DataBase64 string `json:"data_base64"`
}

// Message 表示对话上下文中的一条消息。
type Message struct {
	Role       string      `json:"role"` // system | user | assistant | tool
	Content    string      `json:"content"`
	Images     []ImagePart `json:"images,omitempty"`
	ToolCallID string      `json:"tool_call_id,omitempty"`
	ToolName   string      `json:"tool_name,omitempty"`
	IsError    bool        `json:"is_error,omitempty"`
	ToolCalls  []ToolCall  `json:"tool_calls,omitempty"`
}

// ChatRequest 描述一次统一的 LLM 调用请求。
type ChatRequest struct {
	ProviderType    string
	BaseURL         string
	Model           string
	APIKey          string
	AccountID       string            // 可选订阅工作区/账号 ID（如 Codex 订阅的 ChatGPT-Account-Id）
	ExtraHeaders    map[string]string // 可选透传的协议扩展请求头
	EngineCode      string            // 平台内置引擎编码；组织自有渠道或 Mock 时为空
	PromptCacheKey  string            // 可选稳定缓存路由键（如会话 ID），用于提升 OpenAI Responses API Prompt Cache 命中率
	FallbackModel   string            // 可选备用模型：主模型连续遭遇 529 过载时自动切换重试
	Background      bool              // 后台非阻塞调用（摘要/整理等）：遇 529 过载快速放弃，避免雪崩放大
	EnableWebSearch bool              // 是否启用模型服务端内置联网搜索工具（按厂商协议定制兼容）
	Messages        []Message
	Tools           []ToolDef
	MaxTokens       int
}

// ChatResponse 返回模型输出文本、思考摘要、工具调用与 Token 用量（含 Prompt Cache 命中统计）。
type ChatResponse struct {
	Content           string     `json:"content"`
	Reasoning         string     `json:"reasoning,omitempty"`
	ToolCalls         []ToolCall `json:"tool_calls,omitempty"`
	TokenInput        int64      `json:"token_input"`
	CachedInputTokens int64      `json:"cached_input_tokens,omitempty"`
	TokenOutput       int64      `json:"token_output"`
	FinishReason      string     `json:"finish_reason"`
}

// Gateway 封装多厂商 LLM 协议适配、路由、统一 Token 遥测与瞬时错误退避重试。
type Gateway struct {
	httpClient    *http.Client
	maxRetries    int
	retryBaseDur  time.Duration
	usageObserver UsageObserver
}

// SetUsageObserver 注册全局 AI 用量遥测观察者（由控制面在启动时装配，与各业务阶段解耦）。
func (g *Gateway) SetUsageObserver(obs UsageObserver) {
	g.usageObserver = obs
}

func (g *Gateway) emitUsage(ctx context.Context, req ChatRequest, resp *ChatResponse, start time.Time) {
	if g.usageObserver == nil || resp == nil {
		return
	}
	if resp.TokenInput <= 0 && resp.TokenOutput <= 0 {
		return
	}
	scope, ok := UsageScopeFromContext(ctx)
	if !ok || strings.TrimSpace(scope.OrganizationID) == "" {
		return
	}
	g.usageObserver(ctx, UsageEvent{
		Scope:             scope,
		Provider:          req.ProviderType,
		Model:             req.Model,
		EngineCode:        req.EngineCode,
		TokenInput:        resp.TokenInput,
		CachedInputTokens: resp.CachedInputTokens,
		TokenOutput:       resp.TokenOutput,
		DurationMS:        time.Since(start).Milliseconds(),
		OccurredAt:        timeutil.Now(),
	})
}

// RecordExternalUsage 上报由外部官方 Coding CLI（如 Antigravity / Codex CLI）返回的 Token 用量，
// 与内置网关共享同一套组织/项目/需求遥测统计管道。
func (g *Gateway) RecordExternalUsage(ctx context.Context, provider, model string, tokIn, cachedIn, tokOut, durationMS int64) {
	if g == nil || g.usageObserver == nil || (tokIn <= 0 && tokOut <= 0) {
		return
	}
	scope, ok := UsageScopeFromContext(ctx)
	if !ok || strings.TrimSpace(scope.OrganizationID) == "" {
		return
	}
	g.usageObserver(ctx, UsageEvent{
		Scope:             scope,
		Provider:          provider,
		Model:             model,
		TokenInput:        tokIn,
		CachedInputTokens: cachedIn,
		TokenOutput:       tokOut,
		DurationMS:        durationMS,
		OccurredAt:        timeutil.Now(),
	})
}

// NewGateway 创建统一 LLM 网关（默认对 429/5xx 瞬时异常最多指数退避重试 3 次）。
func NewGateway() *Gateway {
	return &Gateway{
		httpClient:   netguard.NewClient(5 * time.Minute),
		maxRetries:   3,
		retryBaseDur: 800 * time.Millisecond,
	}
}

// WithRetryPolicy 配置瞬时错误重试次数与基础退避时长（便于测试与精细调优）。
func (g *Gateway) WithRetryPolicy(maxRetries int, baseDelay time.Duration) *Gateway {
	if maxRetries >= 0 {
		g.maxRetries = maxRetries
	}
	if baseDelay > 0 {
		g.retryBaseDur = baseDelay
	}
	return g
}

// StreamDelta 表示流式模型输出的一段增量事件（思考摘要、正文文本、工具调用启动/就绪、服务端联网搜索、重试提示或流重置）。
type StreamDelta struct {
	Kind     string    // reasoning | text | tool_call | tool_call_ready | web_search | retry | stream_reset
	Text     string
	ToolName string
	ToolCall *ToolCall // Kind == "tool_call_ready" 时携带已完整解析的单条工具调用，供流式预执行使用
}

// IsContextLengthError 判断错误是否为模型物理上下文窗口超限，供上层 Harness 触发兜底压缩。
func IsContextLengthError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "context_length_exceeded") ||
		strings.Contains(msg, "maximum context length") ||
		strings.Contains(msg, "too many tokens") ||
		strings.Contains(msg, "context window") ||
		strings.Contains(msg, "prompt is too long") ||
		strings.Contains(msg, "input is too long") ||
		strings.Contains(msg, "exceed context limit") ||
		strings.Contains(msg, "exceeds the maximum number of tokens")
}

// IsVisionUnsupportedError 判断错误是否明确属于模型或协议拒绝多模态图像输入，
// 避免将 429 限流、5xx 抖动、鉴权失败等无关错误误判为“不支持视觉”而永久禁用截图能力。
func IsVisionUnsupportedError(err error) bool {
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
	visionHints := []string{
		"image_url",
		"input_image",
		"does not support image",
		"does not support vision",
		"not support image",
		"image input is not supported",
		"images are not supported",
		"multimodal",
		"unsupported content type",
		"invalid content type",
		"cannot read images",
		"vision is not",
	}
	for _, h := range visionHints {
		if strings.Contains(msg, h) {
			return true
		}
	}
	return false
}

// isOverloaded529Error 判断错误是否为服务端 529 过载（Anthropic 等高频瞬时过载）。
func isOverloaded529Error(err error) bool {
	if err == nil {
		return false
	}
	if aErr, ok := errors.AsType[*anthropic.Error](err); ok && aErr.StatusCode == 529 {
		return true
	}
	if apiErr, ok := errors.AsType[*openai.APIError](err); ok && apiErr.HTTPStatusCode == 529 {
		return true
	}
	if reqErr, ok := errors.AsType[*openai.RequestError](err); ok && reqErr.HTTPStatusCode == 529 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "529") && (strings.Contains(msg, "overloaded") || strings.Contains(msg, "status code: 529"))
}

// isRetryableError 判断多厂商 LLM 错误是否属于可退避重试的瞬时故障（429/408/5xx/529 或临时断连）。
func isRetryableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if IsContextLengthError(err) {
		return false
	}
	if apiErr, ok := errors.AsType[*openai.APIError](err); ok {
		return isRetryableHTTPStatus(apiErr.HTTPStatusCode)
	}
	if reqErr, ok := errors.AsType[*openai.RequestError](err); ok {
		return isRetryableHTTPStatus(reqErr.HTTPStatusCode)
	}
	if aErr, ok := errors.AsType[*anthropic.Error](err); ok {
		return isRetryableHTTPStatus(aErr.StatusCode)
	}
	if gErr, ok := errors.AsType[*genai.APIError](err); ok {
		if isRetryableHTTPStatus(gErr.Code) {
			return true
		}
		st := strings.ToUpper(strings.TrimSpace(gErr.Status))
		return st == "UNAVAILABLE" || st == "RESOURCE_EXHAUSTED" || st == "INTERNAL" || st == "DEADLINE_EXCEEDED"
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "status code: 429") ||
		strings.Contains(msg, "status code: 500") ||
		strings.Contains(msg, "status code: 502") ||
		strings.Contains(msg, "status code: 503") ||
		strings.Contains(msg, "status code: 504") ||
		strings.Contains(msg, "status code: 529") ||
		strings.Contains(msg, "overloaded_error") ||
		strings.Contains(msg, "rate_limit_error") ||
		strings.Contains(msg, "resource_exhausted") ||
		strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "unexpected eof") ||
		strings.Contains(msg, "timeout")
}

func isRetryableHTTPStatus(code int) bool {
	return code == http.StatusTooManyRequests ||
		code == http.StatusRequestTimeout ||
		code == http.StatusInternalServerError ||
		code == http.StatusBadGateway ||
		code == http.StatusServiceUnavailable ||
		code == http.StatusGatewayTimeout ||
		code == 529
}

// extractRetryAfter 从底层 HTTP 响应头（如 Anthropic 429/529）提取服务端建议的等待时长。
func extractRetryAfter(err error) time.Duration {
	if err == nil {
		return 0
	}
	var hdr string
	if aErr, ok := errors.AsType[*anthropic.Error](err); ok && aErr.Response != nil {
		hdr = strings.TrimSpace(aErr.Response.Header.Get("Retry-After"))
	}
	if hdr == "" {
		return 0
	}
	if secs, perr := strconv.Atoi(hdr); perr == nil && secs > 0 {
		return min(time.Duration(secs)*time.Second, 30*time.Second)
	}
	if ts, perr := http.ParseTime(hdr); perr == nil {
		if d := time.Until(ts); d > 0 {
			return min(d, 30*time.Second)
		}
	}
	return 0
}

func (g *Gateway) sleepRetry(ctx context.Context, attempt int, retryAfter time.Duration) error {
	var delay time.Duration
	if retryAfter > 0 {
		delay = retryAfter
	} else {
		base := g.retryBaseDur
		if base <= 0 {
			base = 800 * time.Millisecond
		}
		raw := min(base<<min(attempt, 4), 15*time.Second)
		// 引入 ±25% 随机抖动（Jitter），避免多并发任务同时撞上 429/529 形成重试惊群。
		jitter := 0.75 + rand.Float64()*0.5
		delay = time.Duration(float64(raw) * jitter)
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// IsLocalEndpoint 判断给定 BaseURL 是否指向本机回环或容器宿主机网关（如 Ollama），
// 此类端点允许在不配置 API Key 的情况下直接发起请求。
func IsLocalEndpoint(baseURL string) bool {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "host.docker.internal"
}

// RewriteLocalEndpointForContainer 当控制面运行在 Docker 容器中时，将指向本机回环的本地模型地址
// 自动改写为 host.docker.internal，便于访问宿主机 Ollama 或本地兼容网关。
func RewriteLocalEndpointForContainer(baseURL string) string {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return raw
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return raw
	}
	if port := u.Port(); port != "" {
		u.Host = "host.docker.internal:" + port
	} else {
		u.Host = "host.docker.internal"
	}
	return u.String()
}

// shouldUseMock 判断当前请求是否应走内置 MockProvider：
// 显式指定 mock，或未配置 API Key 且目标并非本地免鉴权端点（如 Ollama）时回退 mock。
func shouldUseMock(req ChatRequest) bool {
	if strings.EqualFold(req.ProviderType, "mock") {
		return true
	}
	return strings.TrimSpace(req.APIKey) == "" && !IsLocalEndpoint(req.BaseURL)
}

// Chat 根据 ProviderType 路由到对应的非流式大模型接口（适用于压缩、摘要、测活等一次性调用）。
func (g *Gateway) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	start := time.Now()
	if shouldUseMock(req) {
		resp := g.chatMock(req)
		g.emitUsage(ctx, req, resp, start)
		return resp, nil
	}
	var (
		resp *ChatResponse
		err  error
	)
	switch strings.ToLower(req.ProviderType) {
	case "openai_compat", "openai":
		resp, err = g.chatOpenAICompat(ctx, req)
	case "openai_chat":
		resp, err = g.chatOpenAIChatCompletions(ctx, req)
	case "openai_codex":
		resp, err = g.chatOpenAICodexStream(ctx, req, nil)
	case "anthropic":
		resp, err = g.chatAnthropic(ctx, req)
	case "gemini":
		resp, err = g.chatGemini(ctx, req)
	default:
		return nil, fmt.Errorf("不支持的 LLM 协议类型: %s", req.ProviderType)
	}
	if err == nil {
		g.emitUsage(ctx, req, resp, start)
	}
	return resp, err
}

// ChatStream 使用流式 API 调用大模型并实时回调增量事件（适用于编码 Agent 与 AI 助手等可交互场景）。
func (g *Gateway) ChatStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	start := time.Now()
	if onDelta == nil {
		onDelta = func(StreamDelta) {}
	}
	if shouldUseMock(req) {
		resp := g.chatMock(req)
		if resp.Content != "" {
			onDelta(StreamDelta{Kind: "text", Text: resp.Content})
		}
		g.emitUsage(ctx, req, resp, start)
		return resp, nil
	}
	switch strings.ToLower(req.ProviderType) {
	case "openai_compat", "openai":
		resp, err := g.chatOpenAICompatStream(ctx, req, onDelta)
		if err == nil {
			g.emitUsage(ctx, req, resp, start)
		}
		return resp, err
	case "openai_chat":
		resp, err := g.chatOpenAIChatCompletionsStream(ctx, req, onDelta)
		if err == nil {
			g.emitUsage(ctx, req, resp, start)
		}
		return resp, err
	case "openai_codex":
		resp, err := g.chatOpenAICodexStream(ctx, req, onDelta)
		if err == nil {
			g.emitUsage(ctx, req, resp, start)
		}
		return resp, err
	case "anthropic":
		resp, err := g.chatAnthropicStream(ctx, req, onDelta)
		if err == nil {
			g.emitUsage(ctx, req, resp, start)
		}
		return resp, err
	case "gemini":
		resp, err := g.chatGeminiStream(ctx, req, onDelta)
		if err == nil {
			g.emitUsage(ctx, req, resp, start)
		}
		return resp, err
	default:
		// Chat 内部已统一触发 emitUsage，此处不重复上报。
		resp, err := g.Chat(ctx, req)
		if err != nil {
			return nil, err
		}
		if resp.Reasoning != "" {
			onDelta(StreamDelta{Kind: "reasoning", Text: resp.Reasoning})
		}
		if resp.Content != "" {
			onDelta(StreamDelta{Kind: "text", Text: resp.Content})
		}
		return resp, nil
	}
}

func (g *Gateway) chatMock(req ChatRequest) *ChatResponse {
	last := ""
	if len(req.Messages) > 0 {
		last = req.Messages[len(req.Messages)-1].Content
	}
	return &ChatResponse{
		Content:      fmt.Sprintf("[MockLLM:%s] 已完成分析与代码方案制定（基于输入长度 %d）", req.Model, len(last)),
		TokenInput:   420,
		TokenOutput:  180,
		FinishReason: "stop",
	}
}

func (g *Gateway) buildOpenAIResponseReq(req ChatRequest) (*openai.Client, openai.CreateResponseRequest) {
	cfg := openai.DefaultConfig(req.APIKey)
	cfg.HTTPClient = g.httpClient
	if baseURL := strings.TrimRight(req.BaseURL, "/"); baseURL != "" {
		cfg.BaseURL = baseURL
	}
	client := openai.NewClientWithConfig(cfg)

	var instructions []string
	var inputItems []map[string]any
	for _, m := range req.Messages {
		if m.Role == "system" {
			instructions = append(instructions, m.Content)
			continue
		}
		if m.Role == "tool" {
			inputItems = append(inputItems, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  m.Content,
			})
			continue
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			if m.Content != "" {
				inputItems = append(inputItems, map[string]any{
					"role":    "assistant",
					"content": m.Content,
				})
			}
			for _, tc := range m.ToolCalls {
				argBytes, _ := json.Marshal(tc.Arguments)
				inputItems = append(inputItems, map[string]any{
					"type":      "function_call",
					"call_id":   tc.ID,
					"name":      tc.Name,
					"arguments": string(argBytes),
				})
			}
			continue
		}
		role := m.Role
		if role == "" {
			role = "user"
		}
		// 若用户消息附带多模态图片，按 OpenAI Responses API 标准内容块数组编码，避免静默丢弃参考图。
		if role == "user" && len(m.Images) > 0 {
			parts := make([]map[string]any, 0, len(m.Images)+1)
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, map[string]any{
					"type": "input_text",
					"text": m.Content,
				})
			}
			for _, img := range m.Images {
				b64 := strings.TrimSpace(img.DataBase64)
				if b64 == "" {
					continue
				}
				mimeType := strings.TrimSpace(img.MimeType)
				if mimeType == "" {
					mimeType = "image/png"
				}
				parts = append(parts, map[string]any{
					"type":      "input_image",
					"image_url": fmt.Sprintf("data:%s;base64,%s", mimeType, b64),
				})
			}
			inputItems = append(inputItems, map[string]any{
				"role":    role,
				"content": parts,
			})
			continue
		}
		inputItems = append(inputItems, map[string]any{
			"role":    role,
			"content": m.Content,
		})
	}

	var tools []openai.ResponseTool
	for _, t := range req.Tools {
		tools = append(tools, openai.NewResponseFunctionTool(openai.FunctionDefinition{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		}))
	}
	if req.EnableWebSearch {
		if DetectWebSearchVendor(req.ProviderType, req.BaseURL) == WebSearchVendorDeepSeek {
			// DeepSeek 官方要求使用专属服务端工具 deepseek_web_search + deepseek_read_url，且禁止与通用 web_search 混传。
			tools = append(tools,
				openai.ResponseTool{
					Type:       openai.ToolType("deepseek_web_search"),
					Parameters: map[string]any{"name": "deepseek_web_search"},
				},
				openai.ResponseTool{
					Type:       openai.ToolType("deepseek_read_url"),
					Parameters: map[string]any{"name": "deepseek_read_url"},
				},
			)
		} else {
			tools = append(tools, openai.ResponseTool{
				Type: openai.ToolType("web_search"),
			})
		}
	}

	var input any = inputItems
	if len(inputItems) == 1 && len(tools) == 0 {
		if content, ok := inputItems[0]["content"].(string); ok && inputItems[0]["role"] == "user" {
			input = content
		}
	}

	respReq := openai.CreateResponseRequest{
		Model:          req.Model,
		Instructions:   strings.Join(instructions, "\n"),
		Input:          input,
		Tools:          tools,
		PromptCacheKey: strings.TrimSpace(req.PromptCacheKey),
	}
	if req.MaxTokens > 0 {
		respReq.MaxOutputTokens = req.MaxTokens
	}
	return client, respReq
}

func (g *Gateway) chatOpenAICompatStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			onDelta(StreamDelta{Kind: "stream_reset"})
		}
		resp, fallbackNonStream, err := g.chatOpenAICompatStreamOnce(ctx, req, onDelta)
		if err == nil {
			return resp, nil
		}
		if fallbackNonStream {
			onDelta(StreamDelta{Kind: "stream_reset"})
			// 部分兼容代理不支持流式 Responses SSE（或直接返回 application/json）时自动回退非流式。
			fallbackResp, fallbackErr := g.chatOpenAICompat(ctx, req)
			if fallbackErr != nil {
				return nil, fallbackErr
			}
			if fallbackResp.Reasoning != "" {
				onDelta(StreamDelta{Kind: "reasoning", Text: fallbackResp.Reasoning})
			}
			if fallbackResp.Content != "" {
				onDelta(StreamDelta{Kind: "text", Text: fallbackResp.Content})
			}
			return fallbackResp, nil
		}
		lastErr = err
		if req.Background && isOverloaded529Error(err) {
			break
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			break
		}
		onDelta(StreamDelta{
			Kind: "retry",
			Text: fmt.Sprintf("模型接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", err, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, lastErr
}

func (g *Gateway) chatOpenAICompatStreamOnce(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, bool, error) {
	client, respReq := g.buildOpenAIResponseReq(req)
	stream, err := client.CreateResponseStream(ctx, respReq)
	if err != nil {
		if isRetryableError(err) {
			return nil, false, fmt.Errorf("调用 OpenAI Responses Stream 失败: %w", err)
		}
		return nil, true, fmt.Errorf("调用 OpenAI Responses Stream 失败: %w", err)
	}
	if !strings.Contains(strings.ToLower(stream.Header().Get("Content-Type")), "text/event-stream") {
		_ = stream.Close()
		return nil, true, errors.New("响应非 text/event-stream，回退非流式")
	}
	defer func() { _ = stream.Close() }()

	type pendingCall struct {
		callID string
		name   string
		args   strings.Builder
	}
	pending := make(map[string]*pendingCall)
	var callOrder []string
	var contentBuf, reasonBuf strings.Builder
	var tokIn, cachedIn, tokOut int64
	finish := "stop"

	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, fmt.Errorf("读取 OpenAI Responses 流失败: %w", err)
		}
		switch string(ev.Type) {
		case "response.output_text.delta":
			if ev.Delta != "" {
				contentBuf.WriteString(ev.Delta)
				onDelta(StreamDelta{Kind: "text", Text: ev.Delta})
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
			if ev.Delta != "" {
				reasonBuf.WriteString(ev.Delta)
				onDelta(StreamDelta{Kind: "reasoning", Text: ev.Delta})
			}
		case "response.output_item.added":
			if ev.Item != nil {
				switch {
				case ev.Item.Type == "function_call":
					key := ev.Item.ID
					if key == "" {
						key = ev.Item.CallID
					}
					callID := ev.Item.CallID
					if callID == "" {
						callID = key
					}
					if _, exists := pending[key]; !exists {
						pending[key] = &pendingCall{callID: callID, name: ev.Item.Name}
						callOrder = append(callOrder, key)
					}
					if ev.Item.Name != "" {
						onDelta(StreamDelta{Kind: "tool_call", ToolName: ev.Item.Name})
					}
				case isResponsesWebSearchItem(ev.Item.Type, ev.Item.Name):
					toolLabel := strings.TrimSpace(ev.Item.Name)
					if toolLabel == "" {
						toolLabel = ev.Item.Type
					}
					msg := "🌐 模型正在联网搜索..."
					if strings.Contains(strings.ToLower(toolLabel), "read_url") {
						msg = "🌐 模型正在读取网页正文..."
					}
					onDelta(StreamDelta{Kind: "web_search", ToolName: toolLabel, Text: msg})
				}
			}
		case "response.web_search_call.searching":
			onDelta(StreamDelta{Kind: "web_search", ToolName: "web_search", Text: "🌐 模型正在联网搜索..."})
		case "response.function_call_arguments.delta":
			if pc, ok := pending[ev.ItemID]; ok && ev.Delta != "" {
				pc.args.WriteString(ev.Delta)
			}
		case "response.output_item.done":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				key := ev.Item.ID
				if key == "" {
					key = ev.Item.CallID
				}
				callID := ev.Item.CallID
				if callID == "" {
					callID = key
				}
				pc, exists := pending[key]
				if !exists {
					pc = &pendingCall{callID: callID, name: ev.Item.Name}
					pending[key] = pc
					callOrder = append(callOrder, key)
				}
				if ev.Item.Name != "" {
					pc.name = ev.Item.Name
				}
				if ev.Item.Arguments != "" {
					pc.args.Reset()
					pc.args.WriteString(ev.Item.Arguments)
				}
				if pc.name != "" {
					args := make(map[string]any)
					if raw := strings.TrimSpace(pc.args.String()); raw != "" {
						if uerr := json.Unmarshal([]byte(raw), &args); uerr != nil {
							args["_raw_arguments"] = raw
							args["_parse_error"] = uerr.Error()
						}
					}
					readyCall := ToolCall{
						ID:        pc.callID,
						Name:      pc.name,
						Arguments: args,
					}
					onDelta(StreamDelta{Kind: "tool_call_ready", ToolName: readyCall.Name, ToolCall: &readyCall})
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				if ev.Response.Usage != nil {
					tokIn = int64(ev.Response.Usage.InputTokens)
					tokOut = int64(ev.Response.Usage.OutputTokens)
					if ev.Response.Usage.InputTokensDetails != nil {
						cachedIn = int64(ev.Response.Usage.InputTokensDetails.CachedTokens)
					}
				}
				if st := string(ev.Response.Status); st != "" && st != "completed" {
					finish = st
				}
			}
		case "error", "response.failed":
			msg := ev.Message
			if msg == "" && ev.Error != nil {
				msg = ev.Error.Message
			}
			if msg == "" {
				msg = "流式响应失败"
			}
			return nil, false, fmt.Errorf("OpenAI Responses Stream 错误: %s", msg)
		}
	}

	toolCalls := make([]ToolCall, 0, len(callOrder))
	for _, key := range callOrder {
		pc := pending[key]
		if pc == nil || pc.name == "" {
			continue
		}
		args := make(map[string]any)
		if raw := strings.TrimSpace(pc.args.String()); raw != "" {
			if uerr := json.Unmarshal([]byte(raw), &args); uerr != nil {
				args["_raw_arguments"] = raw
				args["_parse_error"] = uerr.Error()
			}
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        pc.callID,
			Name:      pc.name,
			Arguments: args,
		})
	}

	if tokIn == 0 && tokOut == 0 {
		// 部分第三方 OpenAI 兼容网关在流式模式下不返回 usage 字段，仅此时按字符长度提供保守估算兜底。
		var inChars, outChars int
		for _, m := range req.Messages {
			inChars += len([]rune(m.Content))
		}
		outChars = len([]rune(contentBuf.String())) + len([]rune(reasonBuf.String()))
		for _, tc := range toolCalls {
			if b, err := json.Marshal(tc.Arguments); err == nil {
				outChars += len([]rune(string(b)))
			}
		}
		if inChars > 0 {
			tokIn = int64(max(1, inChars/2))
		}
		if outChars > 0 {
			tokOut = int64(max(1, outChars/2))
		}
	}

	return &ChatResponse{
		Content:           contentBuf.String(),
		Reasoning:         reasonBuf.String(),
		ToolCalls:         toolCalls,
		TokenInput:        tokIn,
		CachedInputTokens: cachedIn,
		TokenOutput:       tokOut,
		FinishReason:      finish,
	}, false, nil
}

// chatOpenAICompat 使用 github.com/sashabaranov/go-openai 的 Responses API（非流式）发起大模型调用，内置 429/5xx 退避重试。
func (g *Gateway) chatOpenAICompat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	client, respReq := g.buildOpenAIResponseReq(req)

	maxAttempts := max(1, g.maxRetries+1)
	var resp openai.CreateResponseResponse
	var err error
	for attempt := range maxAttempts {
		resp, err = client.CreateResponse(ctx, respReq)
		if err == nil {
			break
		}
		if req.Background && isOverloaded529Error(err) {
			return nil, fmt.Errorf("调用 OpenAI Responses API 失败: %w", err)
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			return nil, fmt.Errorf("调用 OpenAI Responses API 失败: %w", err)
		}
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}

	var toolCalls []ToolCall
	var reasoningParts []string
	for _, rawItem := range resp.Output {
		b, err := json.Marshal(rawItem)
		if err != nil {
			continue
		}
		var item openai.ResponseOutputItem
		if err := json.Unmarshal(b, &item); err != nil {
			continue
		}
		if item.Type == "reasoning" {
			var rItem struct {
				Summary []struct {
					Text string `json:"text"`
				} `json:"summary"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(b, &rItem) == nil {
				for _, s := range rItem.Summary {
					if t := strings.TrimSpace(s.Text); t != "" {
						reasoningParts = append(reasoningParts, t)
					}
				}
				for _, c := range rItem.Content {
					if t := strings.TrimSpace(c.Text); t != "" {
						reasoningParts = append(reasoningParts, t)
					}
				}
			}
		}
		if item.Type == "function_call" && item.Name != "" {
			args := make(map[string]any)
			if raw := strings.TrimSpace(item.Arguments); raw != "" {
				if uerr := json.Unmarshal([]byte(raw), &args); uerr != nil {
					args["_raw_arguments"] = raw
					args["_parse_error"] = uerr.Error()
				}
			}
			callID := item.CallID
			if callID == "" {
				callID = item.ID
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:        callID,
				Name:      item.Name,
				Arguments: args,
			})
		}
	}

	var tokIn, cachedIn, tokOut int64
	if resp.Usage != nil {
		tokIn = int64(resp.Usage.InputTokens)
		tokOut = int64(resp.Usage.OutputTokens)
		if resp.Usage.InputTokensDetails != nil {
			cachedIn = int64(resp.Usage.InputTokensDetails.CachedTokens)
		}
	}
	finish := string(resp.Status)
	if finish == "" || finish == "completed" {
		finish = "stop"
	}

	return &ChatResponse{
		Content:           resp.GetOutputText(),
		Reasoning:         strings.Join(reasoningParts, "\n"),
		ToolCalls:         toolCalls,
		TokenInput:        tokIn,
		CachedInputTokens: cachedIn,
		TokenOutput:       tokOut,
		FinishReason:      finish,
	}, nil
}
