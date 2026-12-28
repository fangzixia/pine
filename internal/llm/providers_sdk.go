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
	low := strings.ToLower(strings.TrimSpace(model))
	if strings.Contains(low, "claude-3-5") || strings.Contains(low, "claude-3.5") || strings.Contains(low, "claude-3-opus") {
		return 8192
	}
	return 32768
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
			msgs = append(msgs, anthropic.NewUserMessage(
				anthropic.NewToolResultBlock(m.ToolCallID, m.Content, false),
			))
		case "assistant":
			blocks := make([]anthropic.ContentBlockParamUnion, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				blocks = append(blocks, anthropic.NewTextBlock(m.Content))
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, anthropic.NewToolUseBlock(tc.ID, tc.Arguments, tc.Name))
			}
			if len(blocks) > 0 {
				msgs = append(msgs, anthropic.NewAssistantMessage(blocks...))
			}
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
			if len(blocks) > 0 {
				msgs = append(msgs, anthropic.NewUserMessage(blocks...))
			}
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
	// Prompt Caching 断点 2：在最后一个 tool 定义打 ephemeral 缓存标记，缓存整个静态工具定义表。
	if len(tools) > 0 && tools[len(tools)-1].OfTool != nil {
		tools[len(tools)-1].OfTool.CacheControl = anthropic.NewCacheControlEphemeralParam()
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
// 支持 Prompt Caching、多模态图像输入与 429/5xx 指数退避重试。
func (g *Gateway) chatAnthropic(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	client, params := g.buildAnthropicParams(req)
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
		resp, err := client.Messages.New(ctx, params)
		if err == nil {
			return parseAnthropicMessage(resp), nil
		}
		lastErr = err
		if attempt+1 >= maxAttempts || !isRetryableOpenAIError(err) {
			break
		}
		if sleepErr := g.sleepRetry(ctx, attempt); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, fmt.Errorf("调用官方 Anthropic SDK 失败: %w", lastErr)
}

// chatAnthropicStream 使用官方 Anthropic SDK 流式接口实时推送文本与工具调用增量，内置瞬时错误重试。
func (g *Gateway) chatAnthropicStream(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (*ChatResponse, error) {
	client, params := g.buildAnthropicParams(req)
	maxAttempts := max(1, g.maxRetries+1)
	var lastErr error
	for attempt := range maxAttempts {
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
				if tu, ok := v.ContentBlock.AsAny().(anthropic.ToolUseBlock); ok && tu.Name != "" {
					onDelta(StreamDelta{Kind: "tool_call", ToolName: tu.Name})
				}
			}
		}
		err := stream.Err()
		_ = stream.Close()
		if err == nil {
			return parseAnthropicMessage(&acc), nil
		}
		lastErr = err
		if attempt+1 >= maxAttempts || !isRetryableOpenAIError(err) {
			break
		}
		onDelta(StreamDelta{
			Kind: "retry",
			Text: fmt.Sprintf("Anthropic 接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", err, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt); sleepErr != nil {
			return nil, sleepErr
		}
	}
	return nil, fmt.Errorf("调用官方 Anthropic 流式接口失败: %w", lastErr)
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

	var sysTexts []string
	contents := make([]*genai.Content, 0, len(req.Messages))
	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if strings.TrimSpace(m.Content) != "" {
				sysTexts = append(sysTexts, m.Content)
			}
		case "tool":
			contents = append(contents, &genai.Content{
				Role: genai.RoleUser,
				Parts: []*genai.Part{
					genai.NewPartFromFunctionResponse(m.ToolCallID, map[string]any{"output": m.Content}),
				},
			})
		case "assistant":
			parts := make([]*genai.Part, 0, len(m.ToolCalls)+1)
			if strings.TrimSpace(m.Content) != "" {
				parts = append(parts, genai.NewPartFromText(m.Content))
			}
			for _, tc := range m.ToolCalls {
				parts = append(parts, genai.NewPartFromFunctionCall(tc.Name, tc.Arguments))
			}
			if len(parts) > 0 {
				contents = append(contents, &genai.Content{Role: genai.RoleModel, Parts: parts})
			}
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
			if len(parts) > 0 {
				contents = append(contents, &genai.Content{Role: genai.RoleUser, Parts: parts})
			}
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
		cfg.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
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
		if attempt+1 >= maxAttempts || !isRetryableOpenAIError(err) {
			return nil, fmt.Errorf("调用官方 Gemini SDK 失败: %w", err)
		}
		if sleepErr := g.sleepRetry(ctx, attempt); sleepErr != nil {
			return nil, sleepErr
		}
	}

	var textParts []string
	var toolCalls []ToolCall
	if len(resp.Candidates) > 0 && resp.Candidates[0].Content != nil {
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
		FinishReason:      "stop",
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
		var textBuf strings.Builder
		var toolCalls []ToolCall
		var tokIn, cachedIn, tokOut int64
		var streamErr error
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
			if len(chunk.Candidates) > 0 && chunk.Candidates[0].Content != nil {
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
						toolCalls = append(toolCalls, ToolCall{
							ID:        callID,
							Name:      p.FunctionCall.Name,
							Arguments: p.FunctionCall.Args,
						})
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
				FinishReason:      "stop",
			}, nil
		}
		lastErr = streamErr
		if attempt+1 >= maxAttempts || !isRetryableOpenAIError(streamErr) {
			break
		}
		onDelta(StreamDelta{
			Kind: "retry",
			Text: fmt.Sprintf("Gemini 接口遇到瞬时异常（%v），正在进行第 %d/%d 次退避重试...", streamErr, attempt+1, g.maxRetries),
		})
		if sleepErr := g.sleepRetry(ctx, attempt); sleepErr != nil {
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
