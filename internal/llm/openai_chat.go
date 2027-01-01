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

const (
	moonshotBuiltinWebSearchTool = "$web_search"
	maxMoonshotWebSearchRounds   = 5
)

// buildOpenAIChatCompletionReq 构造标准 OpenAI Chat Completions API（/v1/chat/completions）请求载荷，
// 完整支持多轮工具调用、多模态图片输入、ReasoningContent、流式 Usage 统计与各厂商内置联网搜索协议定制兼容。
func (g *Gateway) buildOpenAIChatCompletionReq(req ChatRequest, stream bool) (*openai.Client, openai.ChatCompletionRequest) {
	cfg := openai.DefaultConfig(req.APIKey)
	cfg.HTTPClient = g.httpClient
	if baseURL := strings.TrimRight(req.BaseURL, "/"); baseURL != "" {
		cfg.BaseURL = baseURL
	}

	vendor := DetectWebSearchVendor(req.ProviderType, req.BaseURL)
	if req.EnableWebSearch && vendor == WebSearchVendorQwen {
		// 通义千问 DashScope compatible-mode 通过请求体顶层字段启用联网搜索，不走 tools 数组。
		cfg.HTTPClient = g.httpClientWithJSONFields(map[string]any{
			"enable_search": true,
			"search_options": map[string]any{
				"search_strategy": "agent",
				"enable_source":   true,
			},
		})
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
		tools = make([]openai.Tool, 0, len(req.Tools)+2)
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
	if req.EnableWebSearch {
		switch vendor {
		case WebSearchVendorDeepSeek:
			// DeepSeek 官方内置工具：deepseek_web_search + deepseek_read_url（禁止与通用 web_search 混传）。
			tools = append(tools,
				openai.Tool{
					Type:       openai.ToolType("deepseek_web_search"),
					Parameters: map[string]any{"name": "deepseek_web_search"},
				},
				openai.Tool{
					Type:       openai.ToolType("deepseek_read_url"),
					Parameters: map[string]any{"name": "deepseek_read_url"},
				},
			)
		case WebSearchVendorZhipu:
			// 智谱 BigModel 专属 web_search 工具结构。
			tools = append(tools, openai.Tool{
				Type: openai.ToolType("web_search"),
				Parameters: map[string]any{
					"web_search": map[string]any{
						"enable":        true,
						"search_result": true,
					},
				},
			})
		case WebSearchVendorKimi:
			// Moonshot Kimi 内置 $web_search（需在收到 tool_call 后原样回传 arguments）。
			tools = append(tools, openai.Tool{
				Type: openai.ToolType("builtin_function"),
				Function: &openai.FunctionDefinition{
					Name: moonshotBuiltinWebSearchTool,
				},
			})
		case WebSearchVendorQwen:
			// 已通过顶层 enable_search / search_options 注入，无需追加 tools。
		default:
			tools = append(tools, openai.Tool{
				Type: openai.ToolType("web_search"),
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

// chatOpenAIChatCompletions 使用标准 OpenAI Chat Completions API（非流式）发起调用，
// 内置 429/5xx 指数退避重试与 Moonshot Kimi $web_search 透明原样回传闭环。
func (g *Gateway) chatOpenAIChatCompletions(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	client, chatReq := g.buildOpenAIChatCompletionReq(req, false)

	var totalIn, totalCached, totalOut int64
	var contentBuf, reasonBuf strings.Builder
	finish := "stop"

	for round := 0; round <= maxMoonshotWebSearchRounds; round++ {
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

		totalIn += int64(resp.Usage.PromptTokens)
		totalOut += int64(resp.Usage.CompletionTokens)
		if resp.Usage.PromptTokensDetails != nil {
			totalCached += int64(resp.Usage.PromptTokensDetails.CachedTokens)
		}

		var toolCalls []ToolCall
		var moonshotCalls []openai.ToolCall
		if len(resp.Choices) > 0 {
			ch := resp.Choices[0]
			if ch.Message.Content != "" {
				contentBuf.WriteString(ch.Message.Content)
			}
			if ch.Message.ReasoningContent != "" {
				reasonBuf.WriteString(ch.Message.ReasoningContent)
			}
			if fr := string(ch.FinishReason); fr != "" {
				finish = fr
			}
			for _, tc := range ch.Message.ToolCalls {
				if tc.Function.Name == "" {
					continue
				}
				if tc.Function.Name == moonshotBuiltinWebSearchTool {
					moonshotCalls = append(moonshotCalls, tc)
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

			// Kimi $web_search 需要客户端把模型生成的 arguments 原始字符串原样作为 role=tool 回传，服务端再完成搜索与回答。
			if len(moonshotCalls) > 0 && len(toolCalls) == 0 && round < maxMoonshotWebSearchRounds {
				chatReq.Messages = append(chatReq.Messages, openai.ChatCompletionMessage{
					Role:      openai.ChatMessageRoleAssistant,
					Content:   ch.Message.Content,
					ToolCalls: moonshotCalls,
				})
				for _, mc := range moonshotCalls {
					chatReq.Messages = append(chatReq.Messages, openai.ChatCompletionMessage{
						Role:       openai.ChatMessageRoleTool,
						ToolCallID: mc.ID,
						Name:       mc.Function.Name,
						Content:    mc.Function.Arguments,
					})
				}
				continue
			}
		}

		return &ChatResponse{
			Content:           contentBuf.String(),
			Reasoning:         reasonBuf.String(),
			ToolCalls:         toolCalls,
			TokenInput:        totalIn,
			CachedInputTokens: totalCached,
			TokenOutput:       totalOut,
			FinishReason:      finish,
		}, nil
	}

	return &ChatResponse{
		Content:           contentBuf.String(),
		Reasoning:         reasonBuf.String(),
		TokenInput:        totalIn,
		CachedInputTokens: totalCached,
		TokenOutput:       totalOut,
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

	var contentBuf, reasonBuf strings.Builder
	var totalIn, totalCached, totalOut int64
	finish := "stop"

	for round := 0; round <= maxMoonshotWebSearchRounds; round++ {
		stream, err := client.CreateChatCompletionStream(ctx, chatReq)
		if err != nil {
			if isRetryableError(err) {
				return nil, false, fmt.Errorf("调用 OpenAI Chat Completions Stream 失败: %w", err)
			}
			// 部分兼容网关不支持 stream_options 或流式 SSE，仅首轮回退非流式保证可用性。
			return nil, round == 0, fmt.Errorf("调用 OpenAI Chat Completions Stream 失败: %w", err)
		}

		if ct := strings.ToLower(stream.Header().Get("Content-Type")); ct != "" && !strings.Contains(ct, "text/event-stream") {
			_ = stream.Close()
			return nil, round == 0, errors.New("响应非 text/event-stream，回退非流式")
		}

		type pendingCall struct {
			id       string
			name     string
			notified bool
			args     strings.Builder
		}
		pending := make(map[int]*pendingCall)
		var roundContent strings.Builder
		var tokIn, cachedIn, tokOut int64
		var recvErr error

		for {
			chunk, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				recvErr = fmt.Errorf("读取 OpenAI Chat Completions 流失败: %w", err)
				break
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
					roundContent.WriteString(ch.Delta.Content)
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
							if pc.name == moonshotBuiltinWebSearchTool {
								onDelta(StreamDelta{Kind: "web_search", ToolName: moonshotBuiltinWebSearchTool, Text: "🌐 模型正在联网搜索..."})
							} else {
								onDelta(StreamDelta{Kind: "tool_call", ToolName: pc.name})
							}
						}
					}
					if tc.Function.Arguments != "" {
						pc.args.WriteString(tc.Function.Arguments)
					}
				}
			}
		}
		_ = stream.Close()
		if recvErr != nil {
			return nil, false, recvErr
		}

		totalIn += tokIn
		totalCached += cachedIn
		totalOut += tokOut

		indices := make([]int, 0, len(pending))
		for idx := range pending {
			indices = append(indices, idx)
		}
		sort.Ints(indices)

		toolCalls := make([]ToolCall, 0, len(indices))
		var moonshotCalls []openai.ToolCall
		for _, idx := range indices {
			pc := pending[idx]
			if pc == nil || pc.name == "" {
				continue
			}
			callID := pc.id
			if callID == "" {
				callID = fmt.Sprintf("call_%d", idx)
			}
			rawArgs := pc.args.String()
			if pc.name == moonshotBuiltinWebSearchTool {
				moonshotCalls = append(moonshotCalls, openai.ToolCall{
					ID:   callID,
					Type: openai.ToolTypeFunction,
					Function: openai.FunctionCall{
						Name:      pc.name,
						Arguments: rawArgs,
					},
				})
				continue
			}
			args := make(map[string]any)
			if trimmed := strings.TrimSpace(rawArgs); trimmed != "" {
				if uerr := json.Unmarshal([]byte(trimmed), &args); uerr != nil {
					args["_raw_arguments"] = trimmed
					args["_parse_error"] = uerr.Error()
				}
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:        callID,
				Name:      pc.name,
				Arguments: args,
			})
		}

		if len(moonshotCalls) > 0 && len(toolCalls) == 0 && round < maxMoonshotWebSearchRounds {
			chatReq.Messages = append(chatReq.Messages, openai.ChatCompletionMessage{
				Role:      openai.ChatMessageRoleAssistant,
				Content:   roundContent.String(),
				ToolCalls: moonshotCalls,
			})
			for _, mc := range moonshotCalls {
				chatReq.Messages = append(chatReq.Messages, openai.ChatCompletionMessage{
					Role:       openai.ChatMessageRoleTool,
					ToolCallID: mc.ID,
					Name:       mc.Function.Name,
					Content:    mc.Function.Arguments,
				})
			}
			continue
		}

		if totalIn == 0 && totalOut == 0 {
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
				totalIn = int64(max(1, inChars/2))
			}
			if outChars > 0 {
				totalOut = int64(max(1, outChars/2))
			}
		}

		return &ChatResponse{
			Content:           contentBuf.String(),
			Reasoning:         reasonBuf.String(),
			ToolCalls:         toolCalls,
			TokenInput:        totalIn,
			CachedInputTokens: totalCached,
			TokenOutput:       totalOut,
			FinishReason:      finish,
		}, false, nil
	}

	return &ChatResponse{
		Content:           contentBuf.String(),
		Reasoning:         reasonBuf.String(),
		TokenInput:        totalIn,
		CachedInputTokens: totalCached,
		TokenOutput:       totalOut,
		FinishReason:      finish,
	}, false, nil
}
