package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"matrix/internal/llm"
)

func TestRunnerNoFixedTurnLimitAndSoftErrorNotice(t *testing.T) {
	var turn atomic.Int32
	var sawSoftNotice atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rawBody, _ := json.Marshal(body)
		if strings.Contains(string(rawBody), "system_notice") {
			sawSoftNotice.Store(true)
		}

		n := turn.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		// 连续运行 15 轮（远超旧版 12 轮硬上限），其中前 3 轮触发同一失败工具验证软信号注入。
		if n <= 3 {
			_, _ = fmt.Fprintf(w,
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_%d\",\"type\":\"function_call\",\"call_id\":\"call_%d\",\"name\":\"fail_tool\"}}\n\n"+
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_%d\",\"type\":\"function_call\",\"call_id\":\"call_%d\",\"name\":\"fail_tool\",\"arguments\":\"{\\\"k\\\":\\\"same\\\"}\"}}\n\n"+
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n",
				n, n, n, n, n)
			return
		}
		if n <= 14 {
			_, _ = fmt.Fprintf(w,
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_%d\",\"type\":\"function_call\",\"call_id\":\"call_%d\",\"name\":\"ok_tool\"}}\n\n"+
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_%d\",\"type\":\"function_call\",\"call_id\":\"call_%d\",\"name\":\"ok_tool\",\"arguments\":\"{}\"}}\n\n"+
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_%d\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n",
				n, n, n, n, n)
			return
		}
		_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"15轮全部完成\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_15\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"))
	}))
	defer srv.Close()

	reg := NewRegistry()
	reg.Register(Tool{
		Def: llm.ToolDef{Name: "fail_tool", Description: "模拟失败工具", Parameters: map[string]any{"type": "object"}},
		Execute: func(_ context.Context, _ map[string]any, _ func(Event)) ToolResult {
			return ToolResult{Output: "error: same failure", IsError: true}
		},
	})
	reg.Register(Tool{
		ReadOnly: true,
		Def:      llm.ToolDef{Name: "ok_tool", Description: "模拟成功工具", Parameters: map[string]any{"type": "object"}},
		Execute: func(_ context.Context, _ map[string]any, _ func(Event)) ToolResult {
			return ToolResult{Output: "ok"}
		},
	})

	runner := NewRunner(llm.NewGateway().WithRetryPolicy(1, 5*time.Millisecond))
	res, err := runner.Run(context.Background(), RunRequest{
		AgentID: "main",
		LLMRequest: llm.ChatRequest{
			ProviderType: "openai_compat",
			BaseURL:      srv.URL,
			Model:        "gpt-4.1",
			APIKey:       "sk-test",
		},
		Messages: []llm.Message{{Role: "user", Content: "执行长任务"}},
		Tools:    reg,
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if res.Turns != 15 {
		t.Fatalf("expected 15 turns without artificial 12-turn cap, got %d", res.Turns)
	}
	if !sawSoftNotice.Load() {
		t.Fatalf("expected soft <system_notice> after 3 repeated identical errors")
	}
	if res.Summary != "15轮全部完成" {
		t.Fatalf("unexpected summary: %q", res.Summary)
	}
}

func TestRunnerParallelReadOnlyToolsAndSteer(t *testing.T) {
	var turn atomic.Int32
	var sawSteer atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rawBody, _ := json.Marshal(body)
		if strings.Contains(string(rawBody), "请优先修复边界条件") {
			sawSteer.Store(true)
		}

		n := turn.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = w.Write([]byte(
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_a\",\"type\":\"function_call\",\"call_id\":\"call_a\",\"name\":\"slow_read\"}}\n\n" +
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_a\",\"type\":\"function_call\",\"call_id\":\"call_a\",\"name\":\"slow_read\",\"arguments\":\"{\\\"id\\\":\\\"a\\\"}\"}}\n\n" +
					"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_b\",\"type\":\"function_call\",\"call_id\":\"call_b\",\"name\":\"slow_read\"}}\n\n" +
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_b\",\"type\":\"function_call\",\"call_id\":\"call_b\",\"name\":\"slow_read\",\"arguments\":\"{\\\"id\\\":\\\"b\\\"}\"}}\n\n" +
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":20,\"output_tokens\":10}}}\n\n"))
			return
		}
		_, _ = w.Write([]byte("event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_2\",\"status\":\"completed\",\"usage\":{\"input_tokens\":25,\"output_tokens\":5}}}\n\n"))
	}))
	defer srv.Close()

	var inflight atomic.Int32
	var maxInflight atomic.Int32
	reg := NewRegistry()
	reg.Register(Tool{
		ReadOnly: true,
		Def:      llm.ToolDef{Name: "slow_read", Description: "并发只读测试", Parameters: map[string]any{"type": "object"}},
		Execute: func(_ context.Context, args map[string]any, _ func(Event)) ToolResult {
			cur := inflight.Add(1)
			for {
				prev := maxInflight.Load()
				if cur <= prev || maxInflight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			inflight.Add(-1)
			return ToolResult{Output: "ok:" + fmt.Sprint(args["id"])}
		},
	})

	steerSent := false
	runner := NewRunner(llm.NewGateway().WithRetryPolicy(1, 5*time.Millisecond))
	res, err := runner.Run(context.Background(), RunRequest{
		AgentID: "main",
		LLMRequest: llm.ChatRequest{
			ProviderType: "openai_compat",
			BaseURL:      srv.URL,
			Model:        "gpt-4.1",
			APIKey:       "sk-test",
		},
		Messages: []llm.Message{{Role: "user", Content: "并发测试"}},
		Tools:    reg,
		SteerProvider: func() []string {
			if !steerSent {
				steerSent = true
				return []string{"请优先修复边界条件"}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if maxInflight.Load() < 2 {
		t.Fatalf("expected concurrent execution of read-only tools, maxInflight=%d", maxInflight.Load())
	}
	if !sawSteer.Load() {
		t.Fatalf("expected steer instruction injected into model context")
	}
	if res.ToolCalls != 2 {
		t.Fatalf("expected 2 tool calls, got %d", res.ToolCalls)
	}
}

func TestRunnerBudgetGuardAndSuspend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_s\",\"type\":\"function_call\",\"call_id\":\"call_s\",\"name\":\"ask_user\"}}\n\n" +
				"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_s\",\"type\":\"function_call\",\"call_id\":\"call_s\",\"name\":\"ask_user\",\"arguments\":\"{\\\"q\\\":\\\"选哪个端口?\\\"}\"}}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n"))
	}))
	defer srv.Close()

	reg := NewRegistry()
	reg.Register(Tool{
		Def: llm.ToolDef{Name: "ask_user", Description: "提问挂起", Parameters: map[string]any{"type": "object"}},
		Execute: func(_ context.Context, args map[string]any, _ func(Event)) ToolResult {
			return ToolResult{
				Output:      "waiting user answer",
				Suspend:     true,
				SuspendKind: "question",
				SuspendData: args,
			}
		},
	})

	runner := NewRunner(llm.NewGateway().WithRetryPolicy(1, 5*time.Millisecond))
	// 1. 验证 Suspend 挂起。
	res, err := runner.Run(context.Background(), RunRequest{
		LLMRequest: llm.ChatRequest{ProviderType: "openai_compat", BaseURL: srv.URL, Model: "gpt-4.1", APIKey: "sk-test"},
		Messages:   []llm.Message{{Role: "user", Content: "hi"}},
		Tools:      reg,
	})
	if err != nil {
		t.Fatalf("expected clean suspend, got err=%v", err)
	}
	if res.StopReason != "suspended" || res.SuspendKind != "question" {
		t.Fatalf("unexpected suspend result: %+v", res)
	}

	// 2. 验证 BudgetGuard 底线触发。
	res2, err2 := runner.Run(context.Background(), RunRequest{
		LLMRequest: llm.ChatRequest{ProviderType: "openai_compat", BaseURL: srv.URL, Model: "gpt-4.1", APIKey: "sk-test"},
		Messages:   []llm.Message{{Role: "user", Content: "hi"}},
		Tools:      reg,
		BudgetGuard: func(_ context.Context, _, _ int64) error {
			return errors.New("组织 Credits 余额不足")
		},
	})
	if err2 == nil || res2.StopReason != "budget_exceeded" {
		t.Fatalf("expected budget_exceeded stop, got res=%+v err=%v", res2, err2)
	}
}
