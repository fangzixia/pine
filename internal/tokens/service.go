// Package tokens 提供组织级 AI Token 统计：累计用量、近 7 天趋势、阶段分布与调用明细。
// 所有 AI 调用（含组织自有渠道与平台内置引擎）统一计入 Token 统计。
package tokens

import (
	"context"
	"sort"
	"time"

	"matrix/internal/domain"
)

// Store 定义 Token 统计服务所需的消费侧持久化接口。
type Store interface {
	ListTokenUsageEvents(ctx context.Context, orgID string, limit int) ([]domain.TokenUsageEvent, error)
	AggregateTokenStats(ctx context.Context, orgID string, since time.Time) (domain.TokenStatsAggregate, error)
}

// Service 封装组织 Token 统计聚合逻辑。
type Service struct {
	store Store
	now   func() time.Time
}

// NewService 创建 Token 统计服务实例。
func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

// Summary 汇总组织累计 Token 统计、近 7 天趋势、阶段分布与最近 50 条调用明细。
// 累计值与趋势由仓储对全量事件聚合得出，明细仅取最近 50 条，避免大数据量下统计失真。
func (s *Service) Summary(ctx context.Context, orgID string) (domain.TokenSummary, error) {
	now := s.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	firstDay := today.AddDate(0, 0, -6)
	agg, err := s.store.AggregateTokenStats(ctx, orgID, firstDay)
	if err != nil {
		return domain.TokenSummary{}, err
	}
	events, err := s.store.ListTokenUsageEvents(ctx, orgID, 50)
	if err != nil {
		return domain.TokenSummary{}, err
	}
	summary := domain.TokenSummary{
		PeriodStart: firstDay.Format("2006-01-02"),
		PeriodEnd:   today.Format("2006-01-02"),
		TotalInput:  agg.TotalInput,
		TotalOutput: agg.TotalOutput,
		TotalTokens: agg.TotalInput + agg.TotalOutput,
		CallCount:   agg.CallCount,
		DailyTrend:  make([]domain.TokenDailyStat, 7),
		ByPhase:     agg.ByPhase,
		Events:      events,
	}
	dayIdx := make(map[string]int, 7)
	for i := range summary.DailyTrend {
		date := firstDay.AddDate(0, 0, i).Format("2006-01-02")
		summary.DailyTrend[i].Date = date
		dayIdx[date] = i
	}
	for _, d := range agg.DailyTrend {
		if idx, ok := dayIdx[d.Date]; ok {
			summary.DailyTrend[idx].Calls += d.Calls
			summary.DailyTrend[idx].TokenInput += d.TokenInput
			summary.DailyTrend[idx].TokenOutput += d.TokenOutput
			summary.DailyTrend[idx].TokenTotal += d.TokenTotal
		}
	}
	sort.Slice(summary.ByPhase, func(i, j int) bool {
		if summary.ByPhase[i].TokenTotal != summary.ByPhase[j].TokenTotal {
			return summary.ByPhase[i].TokenTotal > summary.ByPhase[j].TokenTotal
		}
		return summary.ByPhase[i].Phase < summary.ByPhase[j].Phase
	})
	return summary, nil
}
