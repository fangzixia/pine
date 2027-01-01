package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	"google.golang.org/genai"
)

// defaultAnthropicMaxTokens 为 Anthropic 协议必填的 max_tokens 选择模型原生安全输出上限（不人为卡死 4096）。
func defaultAnthropicMaxTokens(model string) int64 {
	return int64(DefaultMaxOutputTokens(model))
}

func appendAnthropicMessage(msgs []anthropic.MessageParam, role anthropic.MessageParamRole, blocks []anthropic.ContentBlockParamUnion) []anthropic.MessageParam {
	if len(blocks) == 0 {
		return msgs
	}
	// Anthropic Messages API 要求 user / assistant 严格交替；将相邻同角色消息（如多条并发 tool_result、
	// 紧跟的截图/系统提示/用户纠偏）合并进同一条消息，避免 400 错误并保护缓存断点位置。
	if len(msgs) > 0 && msgs[len(msgs)-1].Role == role {
		msgs[len(msgs)-1].Content = append(msgs[len(msgs)-1].Content, blocks...)
		return msgs
	}
	if role == anthropic.MessageParamRoleAssistant {
		return append(msgs, anthropic.NewAssistantMessage(blocks...))
	}
	return append(msgs, anthropic.NewUserMessage(blocks...))
}

func (g *Gateway) buildAnthropicParams(req ChatRequest) (anthropic.Client, anthropic.MessageNewParams) {
	opts := []anthropicopt.RequestOption{
		anthropicopt.WithoutEnvironmentDefaults(),
		anthropicopt.WithAPIKey(req.APIKey),
		anthropicopt.WithHTTPClient(g.httpClient),
	}
	if baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); baseURL != "" {
		opts = append(opts, anthropicopt.WithBaseURL(baseURL))
	}
	client := anthropic.NewClient(opts...)

	model := req.Model
	if model == "" {
		model = "claude-sonnet-4-20250514"
	}
	maxTok := int64(req.MaxTokens)
	if maxTok <= 0 {
		maxTok = defaultAnthropicMaxTokens(model)
	}

	var systemBlocks []anthropic.TextBlockParam
	var msgs []anthropic.MessageParam
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				systemBlocks = append(systemBlocks, anthropic.TextBlockParam{Text: m.Content})
			}
		case "tool":
			msgs = appendAnthropicMessage(msgs, anthropic.MessageParamRoleUser, []anthropic.ContentBlockParamUnion{
				anthropic.NewToolResultBlock(m.ToolCallID, m.Content, m.IsError),
			})
		case "assistant":
			blocks := make([]anthropic.ContentBlockParamUnion, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Content))
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, tc.Arguments, tc.Name))
			}
			msgs = appendAnthropicMessage(msgs, anthropic.MessageParamRoleAssistant, blocks)
		default: // user
			blocks := make([]anthropic.ContentBlockParamUnion, 0, len(m.Images)+1)
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Content))
			}
			for _, img := range m.Images {
				mime, rawB64 := normalizeBase64Image(img.MimeType, img.DataBase64)
				if rawB64 != "" {
					blocks = append(blocks, anthropic.NewImageBlockBase64(mime, rawB64))
				}
			}
			msgs = appendAnthropicMessage(msgs, anthropic.MessageParamRoleUser, blocks)
		}
	}

	// Prompt Caching 断点 1：在最后一条 system 块打 ephemeral 缓存标记。
	if len(systemBlocks) > 0 {
		systemBlocks[len(systemBlocks)-1].CacheControl = anthropic.NewCacheControlEphemeralParam()
	}

	var tools []anthropic.ToolUnionParam
	for _, t := range req.Tools {
		props, _ := t.Parameters["properties"]
		var required []string
		if reqRaw, ok := t.Parameters["required"].([]string); ok {
			required = reqRaw
		}
		tools = append(tools, anthropic.ToolUnionParam{
			OfTool: &anthropic.ToolParam{
				Name:        t.Name,
				Description: anthropic.String(t.Description),
				InputSchema: anthropic.ToolInputSchemaParam{
					Properties: props,
					Required:   required,
				},
			},
		})
	}
	if req.EnableWebSearch {
		tools = append(tools, anthropic.ToolUnionParam{
			OfWebSearchTool20250305: &anthropic.WebSearchTool20250305Param{},
		})
	}
	// Prompt Caching 断点 2：在最后一个 tool 定义打 ephemeral 缓存标记，缓存整个静态工具定义表。
	if len(tools) > 0 {
		lastTool := &tools[len(tools)-1]
		switch {
		case lastTool.OfTool != nil:
			lastTool.OfTool.CacheControl = anthropic.NewCacheControlEphemeralParam()
		case lastTool.OfWebSearchTool20250305 != nil:
			lastTool.OfWebSearchTool20250305.CacheControl = anthropic.NewCacheControlEphemeralParam()
		}
	}

	// Prompt Caching 断点 3：在末尾消息块打缓存断点，让多轮前缀增量复用。
	if len(msgs) > 0 {
		last := &msgs[len(msgs)-1]
		if len(last.Content) > 0 {
			lastBlk := &last.Content[len(last.Content)-1]
			switch {
			case lastBlk.OfText != nil:
				lastBlk.OfText.CacheControl = anthropic.NewCacheControlEphemeralParam()
			case lastBlk.OfToolResult != nil:
				lastBlk.OfToolResult.CacheControl = anthropic.NewCacheControlEphemeralParam()
			}
		}
	}

	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: maxTok,
		Messages:  msgs,
	}
	if len(systemBlocks) > 0 {
		params.System = systemBlocks
	}
	if len(tools) > 0 {
		params.Tools = tools
	}
	return client, params
}

func parseAnthropicMessage(resp *anthropic.Message) *ChatResponse {
	var textParts []string
	var toolCalls []ToolCall
	for _, blk := range resp.Content {
		switch v := blk.AsAny().(type) {
		case anthropic.TextBlock:
			if v.Text != "" {
				textParts = append(textParts, v.Text)
			}
		case anthropic.ToolUseBlock:
			args := make(map[string]any)
			if len(v.Input) > 0 {
				_ = json.Unmarshal(v.Input, &args)
			}
			toolCalls = append(toolCalls, ToolCall{
				ID:        v.ID,
				Name:      v.Name,
				Arguments: args,
			})
		}
	}
	finish := string(resp.StopReason)
	if finish == "" || finish == "end_turn" {
		finish = "stop"
	}
	totalIn := resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens
	return &ChatResponse{
		Content:           strings.Join(textParts, "\n"),
		ToolCalls:         toolCalls,
		TokenInput:        totalIn,
		CachedInputTokens: resp.Usage.CacheReadInputTokens,
		TokenOutput:       resp.Usage.OutputTokens,
		FinishReason:      finish,
	}
}

// chatAnthropic 使用官方 github.com/anthropics/anthropic-sdk-go 调用 Claude Messages API，
// 支持 Prompt Caching、多模态图像输入、529 过载退避与备用模型自动降级。
func (g *Gateway) chatAnthropic(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	curReq := req
	client, params := g.buildAnthropicParams(curReq)
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	consecutive529 := 0
	fallbackUsed := false
	for attempt := range maxAttempts {
		resp, err := client.Messages.New(ctx, params)
		if err == nil {
			return parseAnthropicMessage(resp), nil
		}
		lastErr = err
		if isOverloaded529Error(err) {
			if curReq.Background {
				break
			}
			consecutive529++
			if !fallbackUsed && consecutive529 >= 2 && strings.TrimSpace(curReq.FallbackModel) != "" && curReq.FallbackModel != curReq.Model {
				fallbackUsed = true
				curReq.Model = strings.TrimSpace(curReq.FallbackModel)
				client, params = g.buildAnthropicParams(curReq)
				continue
			}
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			break
		}
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, fmt.Errorf("调用官方 Anthropic SDK 失败: %w", lastErr)
}

// chatAnthropicStream 使用官方 Anthropic SDK 流式接口实时推送文本与工具调用增量，
// 支持工具块流结束即时通知（tool_call_ready）、529 过载退避与备用模型切换。
func (g *Gateway) chatAnthropicStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	curReq := req
	client, params := g.buildAnthropicParams(curReq)
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	consecutive529 := 0
	fallbackUsed := false
	for attempt := range maxAttempts {
		if attempt > 0 {
			onDelta(StreamDelta{Kind: "stream_reset"})
		}
		stream := client.Messages.NewStreaming(ctx, params)
		var acc anthropic.Message
		for stream.Next() {
			ev := stream.Current()
			_ = acc.Accumulate(ev)
			switch v := ev.AsAny().(type) {
			case anthropic.ContentBlockDeltaEvent:
				if td, ok := v.Delta.AsAny().(anthropic.TextDelta); ok && td.Text != "" {
					onDelta(StreamDelta{Kind: "text", Text: td.Text})
				}
			case anthropic.ContentBlockStartEvent:
				switch cb := v.ContentBlock.AsAny().(type) {
				case anthropic.ToolUseBlock:
					if cb.Name != "" {
						onDelta(StreamDelta{Kind: "tool_call", ToolName: cb.Name})
					}
				case anthropic.ServerToolUseBlock:
					name := string(cb.Name)
					if strings.Contains(strings.ToLower(name), "web_search") || strings.Contains(strings.ToLower(name), "web_fetch") {
						onDelta(StreamDelta{Kind: "web_search", ToolName: name, Text: "🌐 模型正在联网搜索..."})
					}
				}
			case anthropic.ContentBlockStopEvent:
				idx := int(v.Index)
				if idx >= 0 && idx < len(acc.Content) {
					if tu, ok := acc.Content[idx].AsAny().(anthropic.ToolUseBlock); ok && tu.Name != "" {
						args := make(map[string]any)
						if len(tu.Input) > 0 {
							if uerr := json.Unmarshal(tu.Input, &args); uerr != nil {
								args["_raw_arguments"] = string(tu.Input)
								args["_parse_error"] = uerr.Error()
							}
						}
						readyCall := ToolCall{
							ID:        tu.ID,
							Name:      tu.Name,
							Arguments: args,
						}
						onDelta(StreamDelta{Kind: "tool_call_ready", ToolName: readyCall.Name, ToolCall: &readyCall})
					}
				}
			}
		}
		err := stream.Err()
		_ = stream.Close()
		if err == nil {
			return parseAnthropicMessage(&acc), nil
		}
		lastErr = err
		if isOverloaded529Error(err) {
			if curReq.Background {
				break
			}
			consecutive529++
			if !fallbackUsed && consecutive529 >= 2 && strings.TrimSpace(curReq.FallbackModel) != "" && curReq.FallbackModel != curReq.Model {
				fallbackUsed = true
				orig := curReq.Model
				curReq.Model = strings.TrimSpace(curReq.FallbackModel)
				client, params = g.buildAnthropicParams(curReq)
				onDelta(StreamDelta{
					Kind: "retry",
					Text: fmt.Sprintf("Anthropic 模型 %s 持续过载（529），已自动切换备用模型 %s 重试...", orig, curReq.Model),
				})
				continue
			}
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			break
		}
		onDelta(StreamDelta{
			Kind: "retry",
			Text: fmt.Sprintf("Anthropic 接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", err, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, fmt.Errorf("调用官方 Anthropic 流式接口失败: %w", lastErr)
}

func appendGeminiContent(contents []*genai.Content, role genai.Role, parts []*genai.Part) []*genai.Content {
	if len(parts) == 0 {
		return contents
	}
	roleStr := string(role)
	if len(contents) > 0 && contents[len(contents)-1].Role == roleStr {
		contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, parts...)
		return contents
	}
	return append(contents, &genai.Content{Role: roleStr, Parts: parts})
}

func mapGeminiFinishReason(r genai.FinishReason) string {
	switch r {
	case genai.FinishReasonMaxTokens, genai.FinishReasonContinuation:
		return "max_tokens"
	case genai.FinishReasonStop, genai.FinishReasonUnspecified, "":
		return "stop"
	default:
		return strings.ToLower(string(r))
	}
}

func (g *Gateway) buildGeminiRequest(ctx context.Context, req ChatRequest) (*genai.Client, string, []*genai.Content, *genai.GenerateContentConfig, error) {
	cc := &genai.ClientConfig{
		APIKey:     req.APIKey,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: g.httpClient,
	}
	if baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); baseURL != "" && !strings.Contains(baseURL, "generativelanguage.googleapis.com") {
		cc.HTTPOptions = genai.HTTPOptions{BaseURL: baseURL}
	}
	client, err := genai.NewClient(ctx, cc)
	if err != nil {
		return nil, "", nil, nil, fmt.Errorf("初始化官方 Gemini SDK 客户端失败: %w", err)
	}

	model := req.Model
	if model == "" {
		model = "gemini-2.5-pro"
	}

	// 建立 callID -> toolName 索引，避免历史检查点中缺失 ToolName 时无法匹配 FunctionDeclaration.name。
	callIDToName := make(map[string]string)
	for _, m := range req.Messages {
		for _, tc := range m.ToolCalls {
			if tc.ID != "" && tc.Name != "" {
				callIDToName[tc.ID] = tc.Name
			}
		}
	}

	var sysTexts []string
	contents := make([]*genai.Content, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				sysTexts = append(sysTexts, m.Content)
			}
		case "tool":
			fnName := strings.TrimSpace(m.ToolName)
			if fnName == "" {
				fnName = callIDToName[m.ToolCallID]
			}
			if fnName == "" {
				fnName = m.ToolCallID
			}
			respPayload := map[string]any{"output": m.Content}
			if m.IsError {
				respPayload = map[string]any{"error": m.Content}
			}
			part := genai.NewPartFromFunctionResponse(fnName, respPayload)
			if part.FunctionResponse != nil && m.ToolCallID != "" {
				part.FunctionResponse.ID = m.ToolCallID
			}
			contents = appendGeminiContent(contents, genai.RoleUser, []*genai.Part{part})
		case "assistant":
			parts := make([]*genai.Part, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, genai.NewPartFromText(m.Content))
			}
			for _, tc := range m.ToolCalls {
				fcPart := genai.NewPartFromFunctionCall(tc.Name, tc.Arguments)
				if fcPart.FunctionCall != nil && tc.ID != "" {
					fcPart.FunctionCall.ID = tc.ID
				}
				parts = append(parts, fcPart)
			}
			contents = appendGeminiContent(contents, genai.RoleModel, parts)
		default: // user
			parts := make([]*genai.Part, 0, len(m.Images)+1)
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, genai.NewPartFromText(m.Content))
			}
			for _, img := range m.Images {
				mime, rawB64 := normalizeBase64Image(img.MimeType, img.DataBase64)
				if rawBytes, derr := base64.StdEncoding.DecodeString(rawB64); derr == nil && len(rawBytes) > 0 {
					parts = append(parts, genai.NewPartFromBytes(rawBytes, mime))
				}
			}
			contents = appendGeminiContent(contents, genai.RoleUser, parts)
		}
	}

	cfg := &genai.GenerateContentConfig{}
	if len(sysTexts) > 0 {
		cfg.SystemInstruction = &genai.Content{
			Parts: []*genai.Part{genai.NewPartFromText(strings.Join(sysTexts, "\n\n"))},
		}
	}
	if req.MaxTokens > 0 {
		cfg.MaxOutputTokens = int32(req.MaxTokens)
	}
	if len(req.Tools) > 0 {
		decls := make([]*genai.FunctionDeclaration, 0, len(req.Tools))
		for _, t := range req.Tools {
			decls = append(decls, &genai.FunctionDeclaration{
				Name:                 t.Name,
				Description:          t.Description,
				ParametersJsonSchema: t.Parameters,
			})
		}
		cfg.Tools = append(cfg.Tools, &genai.Tool{FunctionDeclarations: decls})
	}
	if req.EnableWebSearch {
		cfg.Tools = append(cfg.Tools, &genai.Tool{GoogleSearch: &genai.GoogleSearch{}})
	}
	return client, model, contents, cfg, nil
}

// chatGemini 使用官方 google.golang.org/genai SDK 调用 Gemini API，支持缓存 Token 统计与 429/5xx 退避重试。
func (g *Gateway) chatGemini(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	client, model, contents, cfg, err := g.buildGeminiRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	maxAttempts := max(1, g.maxRetries+1)
	var resp *genai.GenerateContentResponse
	for attempt := range maxAttempts {
		resp, err = client.Models.GenerateContent(ctx, model, contents, cfg)
		if err == nil {
			break
		}
		if req.Background && isOverloaded529Error(err) {
			return nil, fmt.Errorf("调用官方 Gemini SDK 失败: %w", err)
		}
		if attempt+1 >= maxAttempts || !isRetryableError(err) {
			return nil, fmt.Errorf("调用官方 Gemini SDK 失败: %w", err)
		}
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(err)); sleepErr != nil {
			return nil, sleepErr
		}
	}

	var textParts []string
	var toolCalls []ToolCall
	finish := "stop"
	if len(resp.Candidates) > 0 {
		if resp.Candidates[0].FinishReason != "" {
			finish = mapGeminiFinishReason(resp.Candidates[0].FinishReason)
		}
		if resp.Candidates[0].Content != nil {
			for idx, p := range resp.Candidates[0].Content.Parts {
				if p.Text != "" {
					textParts = append(textParts, p.Text)
				}
				if p.FunctionCall != nil {
					callID := p.FunctionCall.ID
					if callID == "" {
						callID = fmt.Sprintf("gemini_call_%d", idx+1)
					}
					toolCalls = append(toolCalls, ToolCall{
						ID:        callID,
						Name:      p.FunctionCall.Name,
						Arguments: p.FunctionCall.Args,
					})
				}
			}
		}
	}

	var tokIn, cachedIn, tokOut int64
	if resp.UsageMetadata != nil {
		tokIn = int64(resp.UsageMetadata.PromptTokenCount)
		cachedIn = int64(resp.UsageMetadata.CachedContentTokenCount)
		tokOut = int64(resp.UsageMetadata.CandidatesTokenCount)
	}
	return &ChatResponse{
		Content:           strings.Join(textParts, "\n"),
		ToolCalls:         toolCalls,
		TokenInput:        tokIn,
		CachedInputTokens: cachedIn,
		TokenOutput:       tokOut,
		FinishReason:      finish,
	}, nil
}

// chatGeminiStream 使用官方 Gemini SDK 流式接口实时推送文本与工具调用增量，内置瞬时错误退避重试。
func (g *Gateway) chatGeminiStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	client, model, contents, cfg, err := g.buildGeminiRequest(ctx, req)
	if err != nil {
		return nil, err
	}
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
		if attempt > 0 {
			onDelta(StreamDelta{Kind: "stream_reset"})
		}
		var textBuf strings.Builder
		var toolCalls []ToolCall
		var tokIn, cachedIn, tokOut int64
		var streamErr error
		finish := "stop"
		callSeq := 0
		for chunk, cerr := range client.Models.GenerateContentStream(ctx, model, contents, cfg) {
			if cerr != nil {
				streamErr = cerr
				break
			}
			if chunk == nil {
				continue
			}
			if chunk.UsageMetadata != nil {
				tokIn = int64(chunk.UsageMetadata.PromptTokenCount)
				cachedIn = int64(chunk.UsageMetadata.CachedContentTokenCount)
				tokOut = int64(chunk.UsageMetadata.CandidatesTokenCount)
			}
			if len(chunk.Candidates) > 0 {
				if chunk.Candidates[0].FinishReason != "" {
					finish = mapGeminiFinishReason(chunk.Candidates[0].FinishReason)
				}
				if chunk.Candidates[0].Content != nil {
					for _, p := range chunk.Candidates[0].Content.Parts {
						if p.Text != "" {
							textBuf.WriteString(p.Text)
							onDelta(StreamDelta{Kind: "text", Text: p.Text})
						}
						if p.FunctionCall != nil {
							callSeq++
							callID := p.FunctionCall.ID
							if callID == "" {
								callID = fmt.Sprintf("gemini_call_%d", callSeq)
							}
							onDelta(StreamDelta{Kind: "tool_call", ToolName: p.FunctionCall.Name})
							tc := ToolCall{
								ID:        callID,
								Name:      p.FunctionCall.Name,
								Arguments: p.FunctionCall.Args,
							}
							toolCalls = append(toolCalls, tc)
							onDelta(StreamDelta{Kind: "tool_call_ready", ToolName: tc.Name, ToolCall: &tc})
						}
					}
				}
			}
		}
		if streamErr == nil {
			return &ChatResponse{
				Content:           textBuf.String(),
				ToolCalls:         toolCalls,
				TokenInput:        tokIn,
				CachedInputTokens: cachedIn,
				TokenOutput:       tokOut,
				FinishReason:      finish,
			}, nil
		}
		lastErr = streamErr
		if req.Background && isOverloaded529Error(streamErr) {
			break
		}
		if attempt+1 >= maxAttempts || !isRetryableError(streamErr) {
			break
		}
		onDelta(StreamDelta{
			Kind: "retry",
			Text: fmt.Sprintf("Gemini 接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", streamErr, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt, extractRetryAfter(streamErr)); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, fmt.Errorf("调用官方 Gemini 流式接口失败: %w", lastErr)
}

func normalizeBase64Image(mimeType, data string) (string, string) {
	raw := strings.TrimSpace(data)
	mime := strings.TrimSpace(mimeType)
	if strings.HasPrefix(raw, "data:") {
		if header, payload, ok := strings.Cut(raw, ","); ok {
			raw = payload
			if mime == "" {
				header = strings.TrimPrefix(header, "data:")
				mime, _, _ = strings.Cut(header, ";")
			}
		}
	}
	if mime == "" {
		mime = "image/png"
	}
	return mime, raw
}
