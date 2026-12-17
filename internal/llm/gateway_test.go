package llm

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGatewayOpenAIResponsesAPI(t *testing.T) {
	var seenPath string
	var seenAuth string
	var seenModel string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenAuth = r.Header.Get("Authorization")
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if m, ok := payload["model"].(string); ok {
			seenModel = m
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "resp_123",
			"object": "response",
			"status": "completed",
			"model": "gpt-4.1",
			"output_text": "已通过 Responses API 生成方案",
			"usage": {
				"input_tokens": 120,
				"output_tokens": 45,
				"total_tokens": 165
			}
		}`))
	}))
	defer srv.Close()

	gw := NewGateway()
	resp, err := gw.Chat(context.Background(), ChatRequest{
		ProviderType: "openai_compat",
		BaseURL:      srv.URL,
		Model:        "gpt-4.1",
		APIKey:       "sk-test-key",
		Messages: []Message{
			{Role: "system", Content: "你是资深 Go 架构师"},
			{Role: "user", Content: "生成路由"},
		},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("Chat() error = %v", err)
	}
	if seenPath != "/responses" {
		t.Fatalf("expected /responses path, got %q", seenPath)
	}
	if seenAuth != "Bearer sk-test-key" {
		t.Fatalf("unexpected auth header %q", seenAuth)
	}
	if seenModel != "gpt-4.1" {
		t.Fatalf("unexpected model %q", seenModel)
	}
	if resp.Content != "已通过 Responses API 生成方案" {
		t.Fatalf("unexpected content %q", resp.Content)
	}
	if resp.TokenInput != 120 || resp.TokenOutput != 45 {
		t.Fatalf("unexpected token usage: in=%d out=%d", resp.TokenInput, resp.TokenOutput)
	}
}
