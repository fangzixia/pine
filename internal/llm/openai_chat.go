package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	openai "github.com/sashabaranov/go-openai"
)

// buildOpenAIChatCompletionReq 构造标准 OpenAI Chat Completions API（/v1/chat/completions）请求载荷，
// 完整支持多轮工具调用、多模态图片输入、ReasoningContent 与流式 Usage 统计。
func (g *Gateway) buildOpenAIChatCompletionReq(req ChatRequest, stream bool) (*openai.Client, openai.ChatCompletionRequest) {
	cfg := openai.DefaultConfig(req.APIKey)
	cfg.HTTPClient = g.httpClient
	if baseURL := strings.TrimRight(req.BaseURL, "/"); baseURL != "" {
		cfg.BaseURL = baseURL
	}
	client := openai.NewClientWithConfig(cfg)

	msgs := make([]openai.ChatCompletionMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = openai.ChatMessageRoleUser
		}
		switch role {
		case "tool":
			msgs = append(msgs, openai.ChatCompletionMessage{
				Role:       openai.ChatMessageRoleTool,
				Content:    m.Content,
				ToolCallID: m.ToolCallID,
				Name:       m.ToolName,
			})
		case "assistant":
			cm := openai.ChatCompletionMessage{
				Role:    openai.ChatMessageRoleAssistant,
				Content: m.Content,
			}
			if len(m.ToolCalls) > 0 {
				cm.ToolCalls = make([]openai.ToolCall, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					argBytes, _ := json.Marshal(tc.Arguments)
					argStr := string(argBytes)
					if argStr == "" || argStr == "null" {
						argStr = "{}"
					}
					cm.ToolCalls = append(cm.ToolCalls, openai.ToolCall{
						ID:   tc.ID,
						Type: openai.ToolTypeFunction,
						Function: openai.FunctionCall{
							Name:      tc.Name,
							Arguments: argStr,
						},
					})
				}
			}
			msgs = append(msgs, cm)
		case "user":
			if len(m.Images) > 0 {
				parts := make([]openai.ChatMessagePart, 0, len(m.Images)+1)
				if strings.TrimSpace(m.Content) != "" {
					parts = append(parts, openai.ChatMessagePart{
						Type: openai.ChatMessagePartTypeText,
						Text: m.Content,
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
					parts = append(parts, openai.ChatMessagePart{
						Type: openai.ChatMessagePartTypeImageURL,
						ImageURL: &openai.ChatMessageImageURL{
							URL: fmt.Sprintf("data:%s;base64,%s", mimeType, b64),
						},
					})
				}
				msgs = append(msgs, openai.ChatCompletionMessage{
					Role:         openai.ChatMessageRoleUser,
					MultiContent: parts,
				})
			} else {
				msgs = append(msgs, openai.ChatCompletionMessage{
					Role:    openai.ChatMessageRoleUser,
					Content: m.Content,
				})
			}
		default:
			msgs = append(msgs, openai.ChatCompletionMessage{
				Role:    role,
				Content: m.Content,
			})
		}
	}

	var tools []openai.Tool
	if len(req.Tools) > 0 {
		tools = make([]openai.Tool, 0, len(req.Tools))
		for _, t := range req.Tools {
			tools = append(tools, openai.Tool{
				Type: openai.ToolTypeFunction,
				Function: &openai.FunctionDefinition{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.Parameters,
				},
			})
		}
	}

	chatReq := openai.ChatCompletionRequest{
		Model:    req.Model,
		Messages: msgs,
		Tools:    tools,
		Stream:   stream,
	}
	if stream {
		chatReq.StreamOptions = &openai.StreamOptions{IncludeUsage: true}
	}
	if req.MaxTokens > 0 {
		chatReq.MaxCompletionTokens = req.MaxTokens
	}
	return client, chatReq
}

// chatOpenAIChatCompletions 使用标准 OpenAI Chat Completions API（非流式）发起调用，内置 429/5xx 指数退避重试。
func (g *Gateway) chatOpenAIChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	client, chatReq := g.buildOpenAIChatCompletionReq(req, false)

	maxAttempts := max(1, g.maxRetries+1)
	var resp openai.ChatCompletionResponse
	var err error
	for attempt := range maxAttempts {
		resp, err = client.CreateChatCompletion(ctx, chatReq)
		if err == nil {
			break
		}
		if req.Background && isOverloaded529Error(err) {
			return nil, fmt.Errorf("调用 OpenAI Chat Completions API 失败: %w", err)
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			return nil, fmt.Errorf("调用 OpenAI Chat Completions API 失败: %w", err)
		}
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}

	var content, reasoning string
	var toolCalls []ToolCall
	finish := "stop"
	if len(resp.Choices) > 0 {
		ch := resp.Choices[0]
		content = ch.Message.Content
		reasoning = ch.Message.ReasoningContent
		if fr := string(ch.FinishReason); fr != "" {
			finish = fr
		}
		for _, tc := range ch.Message.ToolCalls {
			if tc.Function.Name == "" {
				continue
			}
			args := make(map[string]any)
			if raw := strings.TrimSpace(tc.Function.Arguments); raw != "" {
				if uerr := json.Unmarshal([]byte(raw), &args); uerr != nil {
					args["_raw_arguments"] = raw
					args["_parse_error"] = uerr.Error()
				}
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:        tc.ID,
				Name:      tc.Function.Name,
				Arguments: args,
			})
		}
	}

	var cachedIn int64
	if resp.Usage.PromptTokensDetails != nil {
		cachedIn = int64(resp.Usage.PromptTokensDetails.CachedTokens)
	}
	return &ChatResponse{
		Content:           content,
		Reasoning:         reasoning,
		ToolCalls:         toolCalls,
		TokenInput:        int64(resp.Usage.PromptTokens),
		CachedInputTokens: cachedIn,
		TokenOutput:       int64(resp.Usage.CompletionTokens),
		FinishReason:      finish,
	}, nil
}

// chatOpenAIChatCompletionsStream 使用标准 OpenAI Chat Completions 流式 SSE 接口发起调用，
// 遇到不支持流式的兼容网关自动降级非流式，遇到 429/5xx 瞬时异常自动指数退避重试。
func (g *Gateway) chatOpenAIChatCompletionsStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			onDelta(StreamDelta{Kind: "stream_reset"})
		}
		resp, fallbackNonStream, err := g.chatOpenAIChatCompletionsStreamOnce(ctx, req, onDelta)
		if err == nil {
			return resp, nil
		}
		if fallbackNonStream {
			onDelta(StreamDelta{Kind: "stream_reset"})
			fallbackResp, fallbackErr := g.chatOpenAIChatCompletions(ctx, req)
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

func (g *Gateway) chatOpenAIChatCompletionsStreamOnce(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, bool, error) {
	client, chatReq := g.buildOpenAIChatCompletionReq(req, true)
	stream, err := client.CreateChatCompletionStream(ctx, chatReq)
	if err != nil {
		if isRetryableError(err) {
			return nil, false, fmt.Errorf("调用 OpenAI Chat Completions Stream 失败: %w", err)
		}
		// 部分兼容网关不支持 stream_options 或流式 SSE，回退非流式保证可用性。
		return nil, true, fmt.Errorf("调用 OpenAI Chat Completions Stream 失败: %w", err)
	}
	defer func() { _ = stream.Close() }()

	if ct := strings.ToLower(stream.Header().Get("Content-Type")); ct != "" && !strings.Contains(ct, "text/event-stream") {
		return nil, true, errors.New("响应非 text/event-stream，回退非流式")
	}

	type pendingCall struct {
		id       string
		name     string
		notified bool
		args     strings.Builder
	}
	pending := make(map[int]*pendingCall)
	var contentBuf, reasonBuf strings.Builder
	var tokIn, cachedIn, tokOut int64
	finish := "stop"

	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, fmt.Errorf("读取 OpenAI Chat Completions 流失败: %w", err)
		}
		if chunk.Usage != nil {
			tokIn = int64(chunk.Usage.PromptTokens)
			tokOut = int64(chunk.Usage.CompletionTokens)
			if chunk.Usage.PromptTokensDetails != nil {
				cachedIn = int64(chunk.Usage.PromptTokensDetails.CachedTokens)
			}
		}
		for _, ch := range chunk.Choices {
			if fr := string(ch.FinishReason); fr != "" {
				finish = fr
			}
			if ch.Delta.ReasoningContent != "" {
				reasonBuf.WriteString(ch.Delta.ReasoningContent)
				onDelta(StreamDelta{Kind: "reasoning", Text: ch.Delta.ReasoningContent})
			}
			if ch.Delta.Content != "" {
				contentBuf.WriteString(ch.Delta.Content)
				onDelta(StreamDelta{Kind: "text", Text: ch.Delta.Content})
			}
			for pos, tc := range ch.Delta.ToolCalls {
				idx := pos
				if tc.Index != nil {
					idx = *tc.Index
				}
				pc, exists := pending[idx]
				if !exists {
					pc = &pendingCall{}
					pending[idx] = pc
				}
				if tc.ID != "" {
					pc.id = tc.ID
				}
				if tc.Function.Name != "" {
					pc.name += tc.Function.Name
					if !pc.notified {
						pc.notified = true
						onDelta(StreamDelta{Kind: "tool_call", ToolName: pc.name})
					}
				}
				if tc.Function.Arguments != "" {
					pc.args.WriteString(tc.Function.Arguments)
				}
			}
		}
	}

	indices := make([]int, 0, len(pending))
	for idx := range pending {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	toolCalls := make([]ToolCall, 0, len(indices))
	for _, idx := range indices {
		pc := pending[idx]
		if pc == nil || pc.name == "" {
			continue
		}
		callID := pc.id
		if callID == "" {
			callID = fmt.Sprintf("call_%d", idx)
		}
		args := make(map[string]any)
		if raw := strings.TrimSpace(pc.args.String()); raw != "" {
			if uerr := json.Unmarshal([]byte(raw), &args); uerr != nil {
				args["_raw_arguments"] = raw
				args["_parse_error"] = uerr.Error()
			}
		}
		toolCalls = append(toolCalls, ToolCall{
			ID:        callID,
			Name:      pc.name,
			Arguments: args,
		})
	}

	if tokIn == 0 && tokOut == 0 {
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
