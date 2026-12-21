package domain_test

import (
	"testing"

	"matrix/internal/domain"
)

func TestRequirementTransitions(t *testing.T) {
	cases := []struct {
		name string
		from domain.RequirementStatus
		to   domain.RequirementStatus
		want bool
	}{
		{name: "草稿直接开始开发", from: domain.StatusDraft, to: domain.StatusDeveloping, want: true},
		{name: "禁止草稿直接部署", from: domain.StatusDraft, to: domain.StatusDeploying, want: false},
		{name: "禁止跳过验收直接部署", from: domain.StatusDeveloping, to: domain.StatusDeploying, want: false},
		{name: "测试通过进入待验收", from: domain.StatusTesting, to: domain.StatusReviewing, want: true},
		{name: "测试失败回流开发", from: domain.StatusTesting, to: domain.StatusDeveloping, want: true},
		{name: "待验收驳回回流开发", from: domain.StatusReviewing, to: domain.StatusDeveloping, want: true},
		{name: "验收通过进入已验收", from: domain.StatusReviewing, to: domain.StatusAccepted, want: true},
		{name: "部署失败回退已验收", from: domain.StatusDeploying, to: domain.StatusAccepted, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.CanTransition(tc.from, tc.to); got != tc.want {
				t.Fatalf("CanTransition(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
			}
		})
	}
}

func TestIsCorePath(t *testing.T) {
	if !domain.IsCorePath("internal/crypto/crypto.go") {
		t.Fatal("expected internal/crypto/crypto.go to be core path")
	}
	if !domain.IsCorePath("internal/agent/executor.go") {
		t.Fatal("expected internal/agent/executor.go to be core path")
	}
	if domain.IsCorePath("web/src/views/dashboard-view.ts") {
		t.Fatal("did not expect dashboard view to be core path")
	}
}
