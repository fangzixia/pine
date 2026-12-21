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

	"matrix/internal/agent/harness"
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
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			_, _ = w.Write([]byte("event: response.reasoning_summary_text.delta\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"先写入 hello.txt 文件\"}\n\n" +
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_write_1\",\"name\":\"write_file\"}}\n\n" +
				"event: response.function_call_arguments.delta\ndata: {\"type\":\"response.function_call_arguments.delta\",\"item_id\":\"fc_1\",\"delta\":\"{\\\"path\\\":\\\"hello.txt\\\",\\\"content\\\":\\\"hello matrix tool loop\\\"}\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":50,\"output_tokens\":20}}}\n\n"))
		case 2:
			_, _ = w.Write([]byte("event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_2\",\"type\":\"function_call\",\"call_id\":\"call_read_1\",\"name\":\"read_file\"}}\n\n" +
				"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_2\",\"type\":\"function_call\",\"call_id\":\"call_read_1\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"hello.txt\\\"}\"}}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_2\",\"status\":\"completed\",\"usage\":{\"input_tokens\":70,\"output_tokens\":15}}}\n\n"))
		default:
			_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"已写入并验证 hello.txt\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_3\",\"status\":\"completed\",\"usage\":{\"input_tokens\":90,\"output_tokens\":10}}}\n\n"))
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

func TestCodingToolsEditSearchFindAndReadRange(t *testing.T) {
	baseDir := t.TempDir()
	sbx := local.NewDriver(baseDir)
	inst, err := sbx.Create(context.Background(), sandbox.CreateSpec{SandboxID: "sbx-coding-tools"})
	if err != nil {
		t.Fatalf("Create sandbox failed: %v", err)
	}
	defer func() { _ = sbx.Destroy(context.Background(), inst.ID) }()

	initial := "package main\n\nfunc hello() string {\n\treturn \"old\"\n}\n\nfunc world() string {\n\treturn \"world\"\n}\n"
	if err := sbx.WriteFile(context.Background(), inst.ID, "pkg/demo.go", []byte(initial)); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	if err := sbx.WriteFile(context.Background(), inst.ID, "node_modules/ignored.js", []byte("return \"old\"")); err != nil {
		t.Fatalf("WriteFile ignored failed: %v", err)
	}

	state := newCodingToolState()
	reg := buildCodingToolRegistry(sbx, inst.ID, state)

	// 1. find_files 自动忽略 node_modules 并支持 pattern。
	findTool, _ := reg.Get("find_files")
	findRes := findTool.Execute(context.Background(), map[string]any{"pattern": "*.go"}, func(ev harness.Event) {})
	if findRes.IsError || !strings.Contains(findRes.Output, "pkg/demo.go") || strings.Contains(findRes.Output, "node_modules") {
		t.Fatalf("unexpected find_files output: %+v", findRes)
	}

	// 2. grep_search 精准检索且跳过 node_modules。
	grepTool, _ := reg.Get("grep_search")
	grepRes := grepTool.Execute(context.Background(), map[string]any{"query": "return \"old\""}, func(ev harness.Event) {})
	if grepRes.IsError || !strings.Contains(grepRes.Output, "pkg/demo.go:4:") || strings.Contains(grepRes.Output, "node_modules") {
		t.Fatalf("unexpected grep_search output: %+v", grepRes)
	}

	// 3. read_file 分段行号读取。
	readTool, _ := reg.Get("read_file")
	readRes := readTool.Execute(context.Background(), map[string]any{"path": "pkg/demo.go", "start_line": 3, "end_line": 5}, func(ev harness.Event) {})
	if readRes.IsError || !strings.Contains(readRes.Output, "3: func hello()") || strings.Contains(readRes.Output, "7: func world()") {
		t.Fatalf("unexpected read_file range output: %+v", readRes)
	}

	// 4. edit_file 原子精确替换并生成行级 Unified Diff。
	editTool, _ := reg.Get("edit_file")
	editRes := editTool.Execute(context.Background(), map[string]any{
		"path":     "pkg/demo.go",
		"old_text": "\treturn \"old\"",
		"new_text": "\treturn \"new\"",
	}, func(ev harness.Event) {})
	if editRes.IsError {
		t.Fatalf("edit_file failed: %+v", editRes)
	}
	changes := state.snapshot()
	if len(changes) != 1 || changes[0].Additions != 1 || changes[0].Deletions != 1 {
		t.Fatalf("expected +1 -1 unified diff stats, got %+v", changes)
	}
	if !strings.Contains(changes[0].Patch, "-\treturn \"old\"") || !strings.Contains(changes[0].Patch, "+\treturn \"new\"") {
		t.Fatalf("unexpected unified diff patch:\n%s", changes[0].Patch)
	}

	// 5. edit_file 非唯一匹配应拒绝写入。
	badEdit := editTool.Execute(context.Background(), map[string]any{
		"path":     "pkg/demo.go",
		"old_text": "string {",
		"new_text": "int {",
	}, func(ev harness.Event) {})
	if !badEdit.IsError {
		t.Fatalf("expected error on non-unique old_text match")
	}
}

func TestDualExecutorCLIModeNotImplemented(t *testing.T) {
	baseDir := t.TempDir()
	sbx := local.NewDriver(baseDir)
	inst, err := sbx.Create(context.Background(), sandbox.CreateSpec{SandboxID: "sbx-cli-test"})
	if err != nil {
		t.Fatalf("Create sandbox failed: %v", err)
	}
	defer func() { _ = sbx.Destroy(context.Background(), inst.ID) }()

	exec := NewDualExecutor(llm.NewGateway())
	_, err = exec.Execute(context.Background(), sbx, ExecuteRequest{
		SandboxID: inst.ID,
		AgentMode: "cli",
		CLIDriver: "claude",
	})
	if err == nil || !strings.Contains(err.Error(), "CLI_DRIVER_NOT_IMPLEMENTED") {
		t.Fatalf("expected CLI_DRIVER_NOT_IMPLEMENTED error, got %v", err)
	}
}
