package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// codexQuotaError 表示 ChatGPT/Codex 订阅窗口配额耗尽（需快速熔断而非短退避重试）。
type codexQuotaError struct {
	Message string
}

func (e *codexQuotaError) Error() string { return e.Message }

// buildCodexResponsesPayload 构造适配 ChatGPT/Codex 订阅后端（/backend-api/codex/responses）的请求体。
// 该端点强制要求 stream=true、store=false 与非空 instructions，并兼容标准 Responses API 工具调用与多模态图片块。
func buildCodexResponsesPayload(req ChatRequest) map[string]any {
	var instructions []string
	var inputItems []map[string]any
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				instructions = append(instructions, m.Content)
			}
		case "tool":
			inputItems = append(inputItems, map[string]any{
				"type":    "function_call_output",
				"call_id": m.ToolCallID,
				"output":  m.Content,
			})
		case "assistant":
			if len(m.ToolCalls) > 0 {
				if strings.TrimSpace(m.Content) != "" {
					inputItems = append(inputItems, map[string]any{
						"role":    "assistant",
						"content": m.Content,
					})
				}
				for _, tc := range m.ToolCalls {
					argBytes, _ := json.Marshal(tc.Arguments)
					argStr := string(argBytes)
					if argStr == "" || argStr == "null" {
						argStr = "{}"
					}
					inputItems = append(inputItems, map[string]any{
						"type":      "function_call",
						"call_id":   tc.ID,
						"name":      tc.Name,
						"arguments": argStr,
					})
				}
			} else {
				inputItems = append(inputItems, map[string]any{
					"role":    "assistant",
					"content": m.Content,
				})
			}
		default:
			role := strings.TrimSpace(m.Role)
			if role == "" {
				role = "user"
			}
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
			} else {
				inputItems = append(inputItems, map[string]any{
					"role":    role,
					"content": m.Content,
				})
			}
		}
	}

	instr := strings.TrimSpace(strings.Join(instructions, "\n\n"))
	if instr == "" {
		instr = "You are a helpful software engineering assistant."
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "gpt-5.3-codex"
	}

	payload := map[string]any{
		"model":        model,
		"instructions": instr,
		"input":        inputItems,
		"store":        false,
		"stream":       true,
	}
	if key := strings.TrimSpace(req.PromptCacheKey); key != "" {
		payload["prompt_cache_key"] = key
	}
	if len(req.Tools) > 0 || req.EnableWebSearch {
		tools := make([]map[string]any, 0, len(req.Tools)+1)
		for _, t := range req.Tools {
			tools = append(tools, map[string]any{
				"type":        "function",
				"name":        t.Name,
				"description": t.Description,
				"parameters":  t.Parameters,
			})
		}
		if req.EnableWebSearch {
			tools = append(tools, map[string]any{
				"type": "web_search",
			})
		}
		payload["tools"] = tools
	}
	return payload
}

// chatOpenAICodexStream 使用 ChatGPT/Codex 订阅 OAuth 凭据发起 SSE 流式 Responses API 调用，
// 对瞬时 5xx/网络抖动自动退避重试，对订阅配额窗口耗尽则快速熔断并给出明确提示。
func (g *Gateway) chatOpenAICodexStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	if onDelta == nil {
		onDelta = func(StreamDelta) {}
	}
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			onDelta(StreamDelta{Kind: "stream_reset"})
		}
		resp, err := g.chatOpenAICodexStreamOnce(ctx, req, onDelta)
		if err == nil {
			return resp, nil
		}
		var qErr *codexQuotaError
		if errors.As(err, &qErr) {
			return nil, err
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
			Text: fmt.Sprintf("Codex 订阅接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", err, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, lastErr
}

func (g *Gateway) chatOpenAICodexStreamOnce(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	// 支持直接传入原始 Bearer Token 或完整的 JSON 托管凭据，自动提取 access_token 与 account_id。
	token := strings.TrimSpace(req.APIKey)
	accountID := strings.TrimSpace(req.AccountID)
	if strings.HasPrefix(token, "{") {
		if parsed, err := ParseCodexCredential(token); err == nil {
			token = parsed.AccessToken
			if accountID == "" {
				accountID = parsed.AccountID
			}
		}
	} else if accountID == "" {
		if parsed, err := ParseCodexCredential(token); err == nil {
			accountID = parsed.AccountID
		}
	}
	if token == "" {
		return nil, errors.New("Codex 订阅访问令牌为空，请先完成授权或导入凭据")
	}

	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if baseURL == "" {
		baseURL = CodexDefaultBaseURL
	}
	endpoint := baseURL
	if !strings.HasSuffix(endpoint, "/responses") {
		endpoint += "/responses"
	}

	bodyBytes, err := json.Marshal(buildCodexResponsesPayload(req))
	if err != nil {
		return nil, fmt.Errorf("编码 Codex 请求载荷失败: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("originator", "codex_cli_rs")
	httpReq.Header.Set("User-Agent", "codex_cli_rs/0.1 (pine)")
	if accountID != "" {
		httpReq.Header.Set("ChatGPT-Account-Id", accountID)
	}
	for k, v := range req.ExtraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			httpReq.Header.Set(k, v)
		}
	}

	httpResp, err := g.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("调用 Codex 订阅接口失败: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		rawErr, _ := io.ReadAll(io.LimitReader(httpResp.Body, 32*1024))
		errMsg := strings.TrimSpace(string(rawErr))
		if httpResp.StatusCode == http.StatusUnauthorized {
			return nil, fmt.Errorf("Codex 订阅凭据已失效或未通过鉴权（HTTP 401），请在「平台设置 → 模型渠道」重新授权: %s", truncateString(errMsg, 220))
		}
		if httpResp.StatusCode == http.StatusTooManyRequests {
			// 订阅窗口限额通常长达数十分钟，超过 30 秒的 Retry-After 或配额耗尽提示应快速熔断。
			retryAfter, _ := strconv.Atoi(strings.TrimSpace(httpResp.Header.Get("Retry-After")))
			low := strings.ToLower(errMsg)
			if retryAfter > 30 || strings.Contains(low, "usage_limit") || strings.Contains(low, "quota") || strings.Contains(low, "resets") {
				return nil, &codexQuotaError{
					Message: fmt.Sprintf("Codex 订阅额度已触发窗口限流（HTTP 429），请稍后重试或切换备用 API Key 渠道: %s", truncateString(errMsg, 220)),
				}
			}
		}
		return nil, fmt.Errorf("Codex 订阅接口返回错误（status code: %d）: %s", httpResp.StatusCode, truncateString(errMsg, 260))
	}

	return parseCodexResponsesSSE(httpResp.Body, req.Messages, onDelta)
}

// parseCodexResponsesSSE 解析 Codex Responses API 的 SSE 增量流（文本、思考摘要、工具调用与 Token 统计）。
func parseCodexResponsesSSE(r io.Reader, origMsgs []Message, onDelta func(StreamDelta)) (*ChatResponse, error) {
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

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}

		var ev struct {
			Type    string `json:"type"`
			Delta   string `json:"delta"`
			ItemID  string `json:"item_id"`
			Message string `json:"message"`
			Error   *struct {
				Message string `json:"message"`
			} `json:"error"`
			Item *struct {
				ID        string `json:"id"`
				CallID    string `json:"call_id"`
				Type      string `json:"type"`
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"item"`
			Response *struct {
				Status string `json:"status"`
				Usage  *struct {
					InputTokens        int `json:"input_tokens"`
					OutputTokens       int `json:"output_tokens"`
					InputTokensDetails *struct {
						CachedTokens int `json:"cached_tokens"`
					} `json:"input_tokens_details"`
				} `json:"usage"`
			} `json:"response"`
		}
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			continue
		}

		switch ev.Type {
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
					onDelta(StreamDelta{Kind: "web_search", ToolName: "web_search", Text: "🌐 模型正在联网搜索..."})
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
				if st := ev.Response.Status; st != "" && st != "completed" {
					finish = st
				}
			}
		case "error", "response.failed":
			msg := ev.Message
			if msg == "" && ev.Error != nil {
				msg = ev.Error.Message
			}
			if msg == "" {
				msg = "Codex 流式响应失败"
			}
			return nil, fmt.Errorf("Codex Responses Stream 错误: %s", msg)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取 Codex Responses SSE 流失败: %w", err)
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
		var inChars, outChars int
		for _, m := range origMsgs {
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
	}, nil
}
