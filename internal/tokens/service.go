// Package tokens 提供组织级 AI Token 统计：按自定义日期范围汇总用量、每日趋势、阶段分布与调用明细。
// 所有 AI 调用（含组织自有渠道与平台内置引擎）统一按平台本地时区（默认 UTC+8）自然日计入 Token 统计。
package tokens

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

const (
	// defaultRangeDays 是未指定查询日期范围时的默认统计天数（近 7 天，含今天）。
	defaultRangeDays = 7
	// maxRangeDays 是单次自定义查询允许的最大跨度天数，防止异常超大区间拖慢按天聚合。
	maxRangeDays = 366
)

// Store 定义 Token 统计服务所需的消费侧持久化接口。
type Store interface {
	ListTokenUsageEvents(ctx context.Context, orgID string, start, end time.Time, limit int) ([]domain.TokenUsageEvent, error)
	AggregateTokenStats(ctx context.Context, orgID string, start, end time.Time) (domain.TokenStatsAggregate, error)
}

// SummaryRange 描述用量统计的自定义自然日查询区间（YYYY-MM-DD，按平台本地时区解析，闭区间）。
type SummaryRange struct {
	StartDate string
	EndDate   string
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

// Summary 按指定自然日区间（为空时默认近 7 天）汇总组织 Token 统计、每日趋势、阶段分布与最近 50 条调用明细。
// 累计值与趋势由仓储对区间内全量事件按平台本地时区（默认 UTC+8）聚合得出，明细仅取最近 50 条。
func (s *Service) Summary(ctx context.Context, orgID string, r SummaryRange) (domain.TokenSummary, error) {
	firstDay, lastDay, days, err := s.resolveRange(r)
	if err != nil {
		return domain.TokenSummary{}, err
	}
	endExclusive := lastDay.AddDate(0, 0, 1)

	agg, err := s.store.AggregateTokenStats(ctx, orgID, firstDay, endExclusive)
	if err != nil {
		return domain.TokenSummary{}, err
	}
	events, err := s.store.ListTokenUsageEvents(ctx, orgID, firstDay, endExclusive, 50)
	if err != nil {
		return domain.TokenSummary{}, err
	}

	summary := domain.TokenSummary{
		PeriodStart: firstDay.Format("2006-01-02"),
		PeriodEnd:   lastDay.Format("2006-01-02"),
		TotalInput:  agg.TotalInput,
		TotalOutput: agg.TotalOutput,
		TotalTokens: agg.TotalInput + agg.TotalOutput,
		CallCount:   agg.CallCount,
		DailyTrend:  make([]domain.TokenDailyStat, days),
		ByPhase:     agg.ByPhase,
		Events:      events,
	}
	dayIdx := make(map[string]int, days)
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
	slices.SortFunc(summary.ByPhase, func(a, b domain.TokenPhaseStat) int {
		if c := cmp.Compare(b.TokenTotal, a.TokenTotal); c != 0 {
			return c
		}
		return cmp.Compare(a.Phase, b.Phase)
	})
	return summary, nil
}

func (s *Service) resolveRange(r SummaryRange) (time.Time, time.Time, int, error) {
	loc := timeutil.Location()
	today := timeutil.StartOfDay(s.now().In(loc))

	startRaw := strings.TrimSpace(r.StartDate)
	endRaw := strings.TrimSpace(r.EndDate)

	var firstDay, lastDay time.Time
	var err error
	if endRaw == "" {
		lastDay = today
	} else {
		lastDay, err = time.ParseInLocation("2006-01-02", endRaw, loc)
		if err != nil {
			return time.Time{}, time.Time{}, 0, apperr.Validation("结束日期格式无效，应为 YYYY-MM-DD", map[string]string{"end": "格式应为 YYYY-MM-DD"})
		}
	}

	if startRaw == "" {
		firstDay = lastDay.AddDate(0, 0, -(defaultRangeDays - 1))
	} else {
		firstDay, err = time.ParseInLocation("2006-01-02", startRaw, loc)
		if err != nil {
			return time.Time{}, time.Time{}, 0, apperr.Validation("开始日期格式无效，应为 YYYY-MM-DD", map[string]string{"start": "格式应为 YYYY-MM-DD"})
		}
	}

	if firstDay.After(lastDay) {
		return time.Time{}, time.Time{}, 0, apperr.Validation("开始日期不能晚于结束日期", map[string]string{"start": "不能晚于结束日期"})
	}

	days := int(lastDay.Sub(firstDay)/(24*time.Hour)) + 1
	if days > maxRangeDays {
		return time.Time{}, time.Time{}, 0, apperr.Validation("单次查询跨度不能超过 366 天", map[string]string{"end": "时间跨度不能超过 366 天"})
	}
	return firstDay, lastDay, days, nil
}
