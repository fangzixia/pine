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

// chatAnthropic 使用官方 github.com/anthropics/anthropic-sdk-go 调用 Claude Messages API，
// 原生支持系统提示、Tool Calling 与 Base64 多模态图像输入。
func (g *Gateway) chatAnthropic(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	opts := []anthropicopt.RequestOption{
		anthropicopt.WithoutEnvironmentDefaults(),
		anthropicopt.WithAPIKey(req.APIKey),
		anthropicopt.WithHTTPClient(g.httpClient),
	}
	if baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/"); baseURL != "" {
		opts = append(opts, anthropicopt.WithBaseURL(baseURL))
	}
	client := anthropic.NewClient(opts...)

	maxTok := int64(req.MaxTokens)
	if maxTok <= 0 {
		maxTok = 4096
	}
	model := req.Model
	if model == "" {
		model = "claude-sonnet-4-20250514"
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

	resp, err := client.Messages.New(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("调用官方 Anthropic SDK 失败: %w", err)
	}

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
	return &ChatResponse{
		Content:      strings.Join(textParts, "\n"),
		ToolCalls:    toolCalls,
		TokenInput:   resp.Usage.InputTokens,
		TokenOutput:  resp.Usage.OutputTokens,
		FinishReason: finish,
	}, nil
}

// chatGemini 使用官方 google.golang.org/genai SDK 调用 Gemini API，
// 原生支持系统指令、Function Calling、真实 Token 统计与多模态图像输入。
func (g *Gateway) chatGemini(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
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
		return nil, fmt.Errorf("初始化官方 Gemini SDK 客户端失败: %w", err)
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

	resp, err := client.Models.GenerateContent(ctx, model, contents, cfg)
	if err != nil {
		return nil, fmt.Errorf("调用官方 Gemini SDK 失败: %w", err)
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

	var tokIn, tokOut int64
	if resp.UsageMetadata != nil {
		tokIn = int64(resp.UsageMetadata.PromptTokenCount)
		tokOut = int64(resp.UsageMetadata.CandidatesTokenCount)
	}
	return &ChatResponse{
		Content:      strings.Join(textParts, "\n"),
		ToolCalls:    toolCalls,
		TokenInput:   tokIn,
		TokenOutput:  tokOut,
		FinishReason: "stop",
	}, nil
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
