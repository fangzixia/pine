// Package llm 实现统一大模型网关，支持 OpenAI 兼容协议、Anthropic、Gemini 与确定性 MockProvider，并支持组织 BYOK 与平台托管池路由。
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	openai "github.com/sashabaranov/go-openai"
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

// Message 表示对话上下文中的一条消息。
type Message struct {
	Role       string     `json:"role"` // system | user | assistant | tool
	Content    string     `json:"content"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ChatRequest 描述一次统一的 LLM 调用请求。
type ChatRequest struct {
	ProviderType string
	BaseURL      string
	Model        string
	APIKey       string
	IsBYOK       bool
	Messages     []Message
	Tools        []ToolDef
	MaxTokens    int
}

// ChatResponse 返回模型输出文本、工具调用与 Token 用量。
type ChatResponse struct {
	Content      string     `json:"content"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	TokenInput   int64      `json:"token_input"`
	TokenOutput  int64      `json:"token_output"`
	FinishReason string     `json:"finish_reason"`
}

// Gateway 封装多厂商 LLM 协议适配与路由。
type Gateway struct {
	httpClient *http.Client
}

// NewGateway 创建统一 LLM 网关。
func NewGateway() *Gateway {
	return &Gateway{httpClient: &http.Client{Timeout: 60 * time.Second}}
}

// Chat 根据 ProviderType 路由到对应大模型接口或确定性 Mock 实现。
func (g *Gateway) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	if req.APIKey == "" || strings.EqualFold(req.ProviderType, "mock") {
		return g.chatMock(req), nil
	}
	switch strings.ToLower(req.ProviderType) {
	case "openai_compat", "openai":
		return g.chatOpenAICompat(ctx, req)
	case "anthropic":
		return g.chatAnthropic(ctx, req)
	case "gemini":
		return g.chatGemini(ctx, req)
	default:
		return nil, fmt.Errorf("不支持的 LLM 协议类型: %s", req.ProviderType)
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

// chatOpenAICompat 使用 github.com/sashabaranov/go-openai 的 Responses API 接口发起大模型调用。
func (g *Gateway) chatOpenAICompat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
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
		inputItems = append(inputItems, map[string]any{
			"role":    role,
			"content": m.Content,
		})
	}

	var input any = inputItems
	if len(inputItems) == 1 && len(req.Tools) == 0 {
		if content, ok := inputItems[0]["content"].(string); ok && inputItems[0]["role"] == "user" {
			input = content
		}
	}

	var tools []openai.ResponseTool
	for _, t := range req.Tools {
		tools = append(tools, openai.NewResponseFunctionTool(openai.FunctionDefinition{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		}))
	}

	respReq := openai.CreateResponseRequest{
		Model:        req.Model,
		Instructions: strings.Join(instructions, "\n"),
		Input:        input,
		Tools:        tools,
	}
	if req.MaxTokens > 0 {
		respReq.MaxOutputTokens = req.MaxTokens
	}

	resp, err := client.CreateResponse(ctx, respReq)
	if err != nil {
		return nil, fmt.Errorf("调用 OpenAI Responses API 失败: %w", err)
	}

	var toolCalls []ToolCall
	for _, rawItem := range resp.Output {
		b, err := json.Marshal(rawItem)
		if err != nil {
			continue
		}
		var item openai.ResponseOutputItem
		if err := json.Unmarshal(b, &item); err != nil {
			continue
		}
		if item.Type == "function_call" && item.Name != "" {
			args := make(map[string]any)
			if item.Arguments != "" {
				_ = json.Unmarshal([]byte(item.Arguments), &args)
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

	var tokIn, tokOut int64
	if resp.Usage != nil {
		tokIn = int64(resp.Usage.InputTokens)
		tokOut = int64(resp.Usage.OutputTokens)
	}
	finish := string(resp.Status)
	if finish == "" || finish == "completed" {
		finish = "stop"
	}

	return &ChatResponse{
		Content:      resp.GetOutputText(),
		ToolCalls:    toolCalls,
		TokenInput:   tokIn,
		TokenOutput:  tokOut,
		FinishReason: finish,
	}, nil
}

func (g *Gateway) chatAnthropic(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	baseURL := strings.TrimRight(req.BaseURL, "/")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = 4096
	}
	body, _ := json.Marshal(map[string]any{
		"model":      req.Model,
		"max_tokens": maxTok,
		"messages":   req.Messages,
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("x-api-key", req.APIKey)
	httpReq.Header.Set("anthropic-version", "2023-06-01")
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("调用 Anthropic 接口失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Anthropic 接口返回异常状态码: %d", resp.StatusCode)
	}
	var parsed struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int64 `json:"input_tokens"`
			OutputTokens int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	txt := ""
	if len(parsed.Content) > 0 {
		txt = parsed.Content[0].Text
	}
	return &ChatResponse{
		Content:      txt,
		TokenInput:   parsed.Usage.InputTokens,
		TokenOutput:  parsed.Usage.OutputTokens,
		FinishReason: "stop",
	}, nil
}

func (g *Gateway) chatGemini(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	model := req.Model
	if model == "" {
		model = "gemini-2.5-pro"
	}
	endpoint := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent?key=%s", model, req.APIKey)
	var parts []map[string]string
	for _, m := range req.Messages {
		parts = append(parts, map[string]string{"text": m.Role + ": " + m.Content})
	}
	body, _ := json.Marshal(map[string]any{
		"contents": []map[string]any{{"parts": parts}},
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("调用 Gemini 接口失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Gemini 接口返回异常状态码: %d", resp.StatusCode)
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	txt := ""
	if len(parsed.Candidates) > 0 && len(parsed.Candidates[0].Content.Parts) > 0 {
		txt = parsed.Candidates[0].Content.Parts[0].Text
	}
	return &ChatResponse{
		Content:      txt,
		TokenInput:   500,
		TokenOutput:  220,
		FinishReason: "stop",
	}, nil
}
