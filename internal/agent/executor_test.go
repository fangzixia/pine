package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"matrix/internal/llm"
	"matrix/internal/sandbox"
	"matrix/internal/sandbox/local"
)

func TestDualExecutorMultiTurnToolLoop(t *testing.T) {
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{
				"id": "resp_1",
				"status": "completed",
				"output": [
					{
						"id": "fc_1",
						"type": "function_call",
						"call_id": "call_write_1",
						"name": "write_file",
						"arguments": "{\"path\":\"hello.txt\",\"content\":\"hello matrix tool loop\"}"
					}
				],
				"usage": {"input_tokens": 50, "output_tokens": 20}
			}`))
		case 2:
			_, _ = w.Write([]byte(`{
				"id": "resp_2",
				"status": "completed",
				"output": [
					{
						"id": "fc_2",
						"type": "function_call",
						"call_id": "call_read_1",
						"name": "read_file",
						"arguments": "{\"path\":\"hello.txt\"}"
					}
				],
				"usage": {"input_tokens": 70, "output_tokens": 15}
			}`))
		default:
			_, _ = w.Write([]byte(`{
				"id": "resp_3",
				"status": "completed",
				"output_text": "已写入并验证 hello.txt",
				"usage": {"input_tokens": 90, "output_tokens": 10}
			}`))
		}
	}))
	defer srv.Close()

	baseDir := t.TempDir()
	sbx := local.NewDriver(baseDir)
	inst, err := sbx.Create(context.Background(), sandbox.CreateSpec{SandboxID: "sbx-tool-test"})
	if err != nil {
		t.Fatalf("Create sandbox failed: %v", err)
	}
	defer func() { _ = sbx.Destroy(context.Background(), inst.ID) }()

	exec := NewDualExecutor(llm.NewGateway())
	var events []Event
	res, err := exec.Execute(context.Background(), sbx, ExecuteRequest{
		SandboxID: inst.ID,
		AgentMode: "builtin",
		Title:     "写入文件验证",
		LLMRequest: llm.ChatRequest{
			ProviderType: "openai_compat",
			BaseURL:      srv.URL,
			Model:        "gpt-4.1",
			APIKey:       "sk-test",
		},
		OnEvent: func(ev Event) {
			events = append(events, ev)
		},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.ToolCalls != 2 {
		t.Fatalf("expected 2 tool calls, got %d", res.ToolCalls)
	}
	if len(res.FileChanges) != 1 || res.FileChanges[0].Path != "hello.txt" {
		t.Fatalf("expected FileChanges for hello.txt, got %+v", res.FileChanges)
	}
	if res.TokenInput != 210 || res.TokenOutput != 45 {
		t.Fatalf("unexpected accumulated tokens: in=%d out=%d", res.TokenInput, res.TokenOutput)
	}
	raw, err := os.ReadFile(filepath.Join(inst.WorkDir, "hello.txt"))
	if err != nil || !strings.Contains(string(raw), "hello matrix tool loop") {
		t.Fatalf("expected file written in sandbox, got %q, err=%v", string(raw), err)
	}
	if len(events) == 0 {
		t.Fatalf("expected emitted events")
	}
}
