package llm

import (
	"context"
	"testing"
)

func TestGatewayUsageObserver(t *testing.T) {
	gw := NewGateway()
	var got UsageEvent
	var called int
	gw.SetUsageObserver(func(_ context.Context, ev UsageEvent) {
		called++
		got = ev
	})

	ctx := WithUsageScope(context.Background(), UsageScope{
		OrganizationID: "org-1",
		ProjectID:      "proj-1",
		RequirementID:  "req-1",
		JobID:          "job-1",
		Phase:          "analyze",
	})

	resp, err := gw.Chat(ctx, ChatRequest{
		ProviderType: "mock",
		Model:        "mock-model",
		Messages:     []Message{{Role: "user", Content: "请分析需求"}},
	})
	if err != nil {
		t.Fatalf("Chat failed: %v", err)
	}
	if called != 1 {
		t.Fatalf("期望 UsageObserver 调用 1 次，实际 %d", called)
	}
	if got.Scope.ProjectID != "proj-1" || got.Scope.RequirementID != "req-1" || got.Scope.Phase != "analyze" {
		t.Fatalf("UsageScope 归属异常: %+v", got.Scope)
	}
	if got.TokenInput != resp.TokenInput || got.TokenOutput != resp.TokenOutput {
		t.Fatalf("Token 统计不一致: got=(%d,%d) want=(%d,%d)", got.TokenInput, got.TokenOutput, resp.TokenInput, resp.TokenOutput)
	}
}
