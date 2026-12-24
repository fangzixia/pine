package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
	"matrix/internal/sandbox/local"
)

func TestVerifyAgentReadOnlyIsolationAndAutoFixSignal(t *testing.T) {
	var seenToolNames []string
	var callCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if tools, ok := body["tools"].([]any); ok {
			for _, rawTool := range tools {
				tm, _ := rawTool.(map[string]any)
				name, _ := tm["name"].(string)
				if name == "" {
					if fn, ok := tm["function"].(map[string]any); ok {
						name, _ = fn["name"].(string)
					}
				}
				if name != "" && !slices.Contains(seenToolNames, name) {
					seenToolNames = append(seenToolNames, name)
				}
			}
		}

		w.Header().Set("Content-Type", "text/event-stream")
		if callCount == 1 {
			// 第 1 轮：Verify Agent 调用只读 read_file 检查代码
			_, _ = fmt.Fprint(w,
				"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_read_1\",\"name\":\"read_file\"}}\n\n"+
					"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"fc_1\",\"type\":\"function_call\",\"call_id\":\"call_read_1\",\"name\":\"read_file\",\"arguments\":\"{\\\"path\\\":\\\"README.md\\\"}\"}}\n\n"+
					"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":120,\"output_tokens\":30}}}\n\n")
			return
		}

		// 第 2 轮：提交结构化核验报告（包含 1 条 failed 验收项和 1 条 high 视觉缺陷）
		reportArgs, _ := json.Marshal(map[string]any{
			"summary":             "发现 1 项验收标准未满足及 1 处严重视觉遮挡",
			"verification_method": "web_preview",
			"criteria_items": []any{
				map[string]any{
					"id":        "ci-1",
					"title":     "支持提交预约并展示预约编号",
					"ai_status": "failed",
					"evidence":  "README.md 中未见预约提交实现与编号回显逻辑",
				},
			},
			"ui_review": map[string]any{
				"score":   62,
				"verdict": "存在严重缺陷",
				"summary": "顶部导航遮挡主表单提交按钮",
				"issues": []any{
					map[string]any{
						"severity":   "high",
						"area":       "排版与留白",
						"title":      "提交按钮被底部遮挡",
						"suggestion": "调整表单底部留白避免按钮不可点击",
					},
				},
			},
		})
		itemPayload, _ := json.Marshal(map[string]any{
			"type": "response.output_item.done",
			"item": map[string]any{
				"id":        "fc_2",
				"type":      "function_call",
				"call_id":   "call_submit_1",
				"name":      "submit_verification_report",
				"arguments": string(reportArgs),
			},
		})
		_, _ = fmt.Fprintf(w,
			"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"item\":{\"id\":\"fc_2\",\"type\":\"function_call\",\"call_id\":\"call_submit_1\",\"name\":\"submit_verification_report\"}}\n\n"+
				"event: response.output_item.done\ndata: %s\n\n"+
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_2\",\"status\":\"completed\",\"usage\":{\"input_tokens\":180,\"output_tokens\":90}}}\n\n",
			string(itemPayload))
	}))
	defer srv.Close()

	sbx := local.NewDriver(t.TempDir())
	inst, err := sbx.Create(context.Background(), sandbox.CreateSpec{SandboxID: "verify-test"})
	if err != nil {
		t.Fatalf("create sandbox: %v", err)
	}
	if err := sbx.WriteFile(context.Background(), inst.ID, "README.md", []byte("# Demo\n")); err != nil {
		t.Fatalf("write readme: %v", err)
	}

	va := NewVerifyAgent(llm.NewGateway().WithRetryPolicy(1, 5*time.Millisecond))
	res, err := va.Execute(context.Background(), VerifyRequest{
		ProjectName:            "预约系统",
		ProjectType:            "web",
		RequirementTitle:       "客户在线预约",
		RequirementDescription: "访客可填写信息并获得预约编号",
		CheckItems: []domain.AcceptanceCheckItem{
			{ID: "ci-1", Title: "支持提交预约并展示预约编号"},
		},
		ChangedFiles:        []string{"README.md"},
		SupportsVisualCheck: true,
		Sandbox:             sbx,
		SandboxID:           inst.ID,
		LLMRequest: llm.ChatRequest{
			ProviderType: "openai_compat",
			BaseURL:      srv.URL,
			APIKey:       "test-key",
			Model:        "gpt-4.1",
		},
	})
	if err != nil {
		t.Fatalf("VerifyAgent.Execute failed: %v", err)
	}

	// 验证权限隔离：绝对不能暴露 edit_file 或 write_file
	if slices.Contains(seenToolNames, "edit_file") || slices.Contains(seenToolNames, "write_file") {
		t.Fatalf("verify agent must not expose write tools, got: %v", seenToolNames)
	}
	if !slices.Contains(seenToolNames, "read_file") || !slices.Contains(seenToolNames, "submit_verification_report") {
		t.Fatalf("verify agent missing expected tools, got: %v", seenToolNames)
	}
	if !res.HasFailedCriteria || !res.HasHighVisualIssue {
		t.Fatalf("expected HasFailedCriteria=true and HasHighVisualIssue=true, got %+v", res)
	}
	if !strings.Contains(res.FixInstruction, "验收标准未通过") || !strings.Contains(res.FixInstruction, "严重视觉缺陷") {
		t.Fatalf("unexpected FixInstruction: %s", res.FixInstruction)
	}
	if res.UIReview == nil || res.UIReview.Score != 62 {
		t.Fatalf("expected UIReview present with score=62, got %+v", res.UIReview)
	}
}

func TestMockVerifyNeverFakesPassedEvidence(t *testing.T) {
	va := NewVerifyAgent(nil)
	res, err := va.Execute(t.Context(), VerifyRequest{
		CheckItems: []domain.AcceptanceCheckItem{
			{ID: "ci-1", Title: "核心功能可用"},
			{ID: "ci-2", Title: "异常提示清晰"},
		},
		LLMRequest: llm.ChatRequest{ProviderType: "mock"},
	})
	if err != nil {
		t.Fatalf("Execute mock verify: %v", err)
	}
	if res.CriteriaReport == nil {
		t.Fatalf("expected criteria report")
	}
	if res.HasFailedCriteria || res.HasHighVisualIssue {
		t.Fatalf("mock verify must not trigger failed/visual signals")
	}
	if !strings.Contains(res.CriteriaReport.Summary, "未核验") && !strings.Contains(res.CriteriaReport.Summary, "未调用") {
		t.Fatalf("mock summary must clearly state unverified, got %q", res.CriteriaReport.Summary)
	}
	for _, item := range res.CriteriaReport.Items {
		if item.AIStatus == "passed" {
			t.Fatalf("mock verify must never mark criteria passed: %+v", item)
		}
	}
}
