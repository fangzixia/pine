package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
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

func TestGatewayOpenAIResponsesStreamRetryOn429(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := attempts.Add(1)
		if n <= 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded","type":"rate_limit_error"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"重试成功\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ok\",\"status\":\"completed\",\"usage\":{\"input_tokens\":30,\"output_tokens\":10}}}\n\n"))
	}))
	defer srv.Close()

	gw := NewGateway().WithRetryPolicy(3, 5*time.Millisecond)
	var retryEvents int
	resp, err := gw.ChatStream(context.Background(), ChatRequest{
		ProviderType: "openai_compat",
		BaseURL:      srv.URL,
		Model:        "gpt-4.1",
		APIKey:       "sk-test",
		Messages:     []Message{{Role: "user", Content: "hello"}},
	}, func(d StreamDelta) {
		if d.Kind == "retry" {
			retryEvents++
		}
	})
	if err != nil {
		t.Fatalf("ChatStream() error = %v", err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
	if retryEvents != 2 {
		t.Fatalf("expected 2 retry delta events, got %d", retryEvents)
	}
	if resp.Content != "重试成功" {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
}

func TestIsContextLengthError(t *testing.T) {
	if !IsContextLengthError(errors.New("error: maximum context length exceeded")) {
		t.Fatalf("expected true for context length error")
	}
	if IsContextLengthError(errors.New("status code: 429 rate limit")) {
		t.Fatalf("expected false for rate limit error")
	}
}
