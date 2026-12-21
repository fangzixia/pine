package harness

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"matrix/internal/domain"
	"matrix/internal/llm"
)

func TestCollabToolsPlanQuestionAndSubagent(t *testing.T) {
	var subCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		subCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"子任务调研结论：认证模块位于 internal/auth\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_sub\",\"status\":\"completed\",\"usage\":{\"input_tokens\":40,\"output_tokens\":15}}}\n\n"))
	}))
	defer srv.Close()

	runner := NewRunner(llm.NewGateway().WithRetryPolicy(1, 5*time.Millisecond))
	reg := NewRegistry()
	reg.Register(Tool{
		ReadOnly: true,
		Def:      llm.ToolDef{Name: "dummy_read", Description: "只读", Parameters: map[string]any{"type": "object"}},
		Execute:  func(_ context.Context, _ map[string]any, _ func(Event)) ToolResult { return ToolResult{Output: "ok"} },
	})

	var savedTodos []domain.AgentTodo
	var subIn, subOut int64
	RegisterCollabTools(reg, CollabOptions{
		Runner:        runner,
		ParentAgentID: "main",
		CurrentDepth:  0,
		BaseLLMRequest: llm.ChatRequest{
			ProviderType: "openai_compat",
			BaseURL:      srv.URL,
			Model:        "gpt-4.1",
			APIKey:       "sk-test",
		},
		OnTodosUpdate: func(todos []domain.AgentTodo) { savedTodos = todos },
		OnSubagentUsage: func(inTok, outTok int64) {
			subIn += inTok
			subOut += outTok
		},
	})

	// 1. update_plan
	upTool, _ := reg.Get("update_plan")
	upRes := upTool.Execute(context.Background(), map[string]any{
		"todos": []any{
			map[string]any{"title": "调研模块", "status": "done"},
			map[string]any{"title": "编写代码", "status": "in_progress"},
		},
	}, func(Event) {})
	if upRes.IsError || len(savedTodos) != 2 || savedTodos[0].Status != "done" {
		t.Fatalf("unexpected update_plan result: %+v todos=%+v", upRes, savedTodos)
	}

	// 2. ask_user 触发 question 挂起
	askTool, _ := reg.Get("ask_user")
	askRes := askTool.Execute(context.Background(), map[string]any{
		"question": "是否允许重建生产数据库索引？",
		"options":  []any{"允许", "仅在线创建"},
	}, func(Event) {})
	if !askRes.Suspend || askRes.SuspendKind != "question" {
		t.Fatalf("expected question suspend, got %+v", askRes)
	}

	// 3. request_plan_review 触发 approval 挂起
	planTool, _ := reg.Get("request_plan_review")
	planRes := planTool.Execute(context.Background(), map[string]any{
		"plan_title":    "认证模块重构方案",
		"plan_markdown": "## 方案\n1. 抽离服务层",
	}, func(Event) {})
	if !planRes.Suspend || planRes.SuspendKind != "approval" {
		t.Fatalf("expected approval suspend, got %+v", planRes)
	}

	// 4. spawn_subagent 派生并统计子 Agent 用量
	subTool, _ := reg.Get("spawn_subagent")
	var subEvents []Event
	subRes := subTool.Execute(context.Background(), map[string]any{
		"role":      "认证调研员",
		"task":      "定位认证模块位置",
		"read_only": true,
	}, func(ev Event) { subEvents = append(subEvents, ev) })
	if subRes.IsError || !strings.Contains(subRes.Output, "internal/auth") {
		t.Fatalf("unexpected subagent output: %+v", subRes)
	}
	if subIn != 40 || subOut != 15 {
		t.Fatalf("expected subagent tokens 40/15, got %d/%d", subIn, subOut)
	}
	if len(subEvents) < 2 {
		t.Fatalf("expected subagent start/end events, got %d", len(subEvents))
	}
}

func TestControlHubSteerAndStop(t *testing.T) {
	hub := NewControlHub()
	ctx, cleanup := hub.Register(context.Background(), "sess-1")
	defer cleanup()

	if !hub.IsRunning("sess-1") {
		t.Fatalf("expected sess-1 running")
	}
	if !hub.Steer("sess-1", "改用标准库实现") {
		t.Fatalf("expected steer accepted")
	}
	drained := hub.DrainSteers("sess-1")
	if len(drained) != 1 || drained[0] != "改用标准库实现" {
		t.Fatalf("unexpected drained steers: %+v", drained)
	}
	if !hub.Stop("sess-1") {
		t.Fatalf("expected stop accepted")
	}
	if ctx.Err() == nil {
		t.Fatalf("expected context canceled after Stop")
	}
}
