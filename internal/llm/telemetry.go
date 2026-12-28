package llm

import (
	"context"
	"time"
)

// UsageScope 描述一次大模型调用的业务归属上下文（组织、项目、需求、任务与阶段），
// 由上层通过 WithUsageScope 注入 context，使 Token 遥测与推送与具体阶段实现完全解耦。
type UsageScope struct {
	OrganizationID string
	ProjectID      string
	RequirementID  string
	JobID          string
	Phase          string // analyze | develop | verify | style | deploy | assistant | clarify | diagnose
}

// UsageEvent 表示单次大模型调用结束后由 Gateway 统一产出的遥测事件。
type UsageEvent struct {
	Scope             UsageScope
	Provider          string
	Model             string
	EngineCode        string
	TokenInput        int64
	CachedInputTokens int64
	TokenOutput       int64
	DurationMS        int64
	OccurredAt        time.Time
}

// UsageObserver 定义 AI 执行器/网关的统一用量观察者回调函数。
type UsageObserver func(ctx context.Context, ev UsageEvent)

type usageScopeKey struct{}

// WithUsageScope 将业务归属上下文注入 ctx，供 llm.Gateway 在每次调用后自动记录与推送 Token 统计。
func WithUsageScope(ctx context.Context, scope UsageScope) context.Context {
	return context.WithValue(ctx, usageScopeKey{}, scope)
}

// UsageScopeFromContext 从 ctx 中提取当前大模型调用的业务归属上下文。
func UsageScopeFromContext(ctx context.Context) (UsageScope, bool) {
	if ctx == nil {
		return UsageScope{}, false
	}
	s, ok := ctx.Value(usageScopeKey{}).(UsageScope)
	return s, ok
}
