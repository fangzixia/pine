package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

// RecordAIUsage 持久化单次 AI 执行器调用的 Token 遥测明细，自动归属组织/项目/需求/阶段。
func (p *PGStore) RecordAIUsage(ctx context.Context, ev domain.AIUsageEvent) error {
	if strings.TrimSpace(ev.OrganizationID) == "" {
		return nil
	}
	if ev.ID == "" {
		ev.ID = db.NewUUIDv7()
	}
	if strings.TrimSpace(ev.Phase) == "" {
		ev.Phase = "general"
	}
	var projPtr, reqPtr, jobPtr *string
	if s := strings.TrimSpace(ev.ProjectID); s != "" {
		projPtr = &s
	}
	if s := strings.TrimSpace(ev.RequirementID); s != "" {
		reqPtr = &s
	}
	if s := strings.TrimSpace(ev.JobID); s != "" {
		jobPtr = &s
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO ai_usage_events (
			id, organization_id, project_id, requirement_id, job_id,
			phase, provider, model, token_input, cached_input_tokens, token_output, duration_ms
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid,
			$6, $7, $8, $9, $10, $11, $12
		)
	`, ev.ID, ev.OrganizationID, projPtr, reqPtr, jobPtr,
		ev.Phase, ev.Provider, ev.Model, ev.TokenInput, ev.CachedInputTokens, ev.TokenOutput, ev.DurationMS)
	if err != nil {
		return fmt.Errorf("记录 AI 用量事件失败: %w", err)
	}
	return nil
}

// GetRequirementTokenTotal 返回指定需求当前最新的累计输入/输出 Token（合并统一遥测表与历史运行记录）。
func (p *PGStore) GetRequirementTokenTotal(ctx context.Context, orgID, reqID string) (int64, int64, error) {
	stats, err := p.queryRequirementTokenStats(ctx, orgID, "")
	if err != nil {
		return 0, 0, err
	}
	t := stats[reqID]
	return t.input, t.output, nil
}

// AggregateTokenStats 在数据库侧对指定时间区间 [start, end) 内的组织 AI 调用事件聚合总量、每日趋势与阶段分布。
func (p *PGStore) AggregateTokenStats(ctx context.Context, orgID string, start, end time.Time) (domain.TokenStatsAggregate, error) {
	out := domain.TokenStatsAggregate{DailyTrend: make([]domain.TokenDailyStat, 0), ByPhase: make([]domain.TokenPhaseStat, 0)}
	if err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(token_input), 0), COALESCE(SUM(token_output), 0), COUNT(*)::int
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND created_at >= $2 AND created_at < $3
	`, orgID, start, end).Scan(&out.TotalInput, &out.TotalOutput, &out.CallCount); err != nil {
		return domain.TokenStatsAggregate{}, fmt.Errorf("聚合组织 Token 区间累计值失败: %w", err)
	}
	rows, err := p.pool.Query(ctx, `
		SELECT to_char(created_at AT TIME ZONE $4, 'YYYY-MM-DD') AS day,
		       COUNT(*)::int, SUM(token_input), SUM(token_output)
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND created_at >= $2 AND created_at < $3
		GROUP BY day ORDER BY day
	`, orgID, start, end, timeutil.TimezoneName())
	if err != nil {
		return domain.TokenStatsAggregate{}, fmt.Errorf("聚合 Token 每日趋势失败: %w", err)
	}
	for rows.Next() {
		var d domain.TokenDailyStat
		if err := rows.Scan(&d.Date, &d.Calls, &d.TokenInput, &d.TokenOutput); err != nil {
			rows.Close()
			return domain.TokenStatsAggregate{}, fmt.Errorf("扫描 Token 每日趋势失败: %w", err)
		}
		d.TokenTotal = d.TokenInput + d.TokenOutput
		out.DailyTrend = append(out.DailyTrend, d)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return domain.TokenStatsAggregate{}, fmt.Errorf("遍历 Token 每日趋势失败: %w", err)
	}
	rows.Close()

	phaseRows, err := p.pool.Query(ctx, `
		SELECT phase, COUNT(*)::int, SUM(token_input), SUM(token_output)
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND created_at >= $2 AND created_at < $3
		GROUP BY phase
	`, orgID, start, end)
	if err != nil {
		return domain.TokenStatsAggregate{}, fmt.Errorf("聚合 Token 阶段分布失败: %w", err)
	}
	defer phaseRows.Close()
	for phaseRows.Next() {
		var ps domain.TokenPhaseStat
		if err := phaseRows.Scan(&ps.Phase, &ps.Calls, &ps.TokenInput, &ps.TokenOutput); err != nil {
			return domain.TokenStatsAggregate{}, fmt.Errorf("扫描 Token 阶段分布失败: %w", err)
		}
		ps.TokenTotal = ps.TokenInput + ps.TokenOutput
		out.ByPhase = append(out.ByPhase, ps)
	}
	if err := phaseRows.Err(); err != nil {
		return domain.TokenStatsAggregate{}, fmt.Errorf("遍历 Token 阶段分布失败: %w", err)
	}
	return out, nil
}

// ListTokenUsageEvents 返回组织指定时间区间 [start, end) 内的近期 Token 统计明细（limit<=0 时最多返回 5000 条，按时间倒序）。
func (p *PGStore) ListTokenUsageEvents(ctx context.Context, orgID string, start, end time.Time, limit int) ([]domain.TokenUsageEvent, error) {
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		       COALESCE(job_id::text, ''), phase, provider, model, token_input, token_output, duration_ms, created_at
		FROM ai_usage_events
		WHERE organization_id = $1::uuid AND created_at >= $2 AND created_at < $3
		ORDER BY created_at DESC
		LIMIT $4
	`, orgID, start, end, limit)
	if err != nil {
		return nil, fmt.Errorf("查询 Token 统计明细失败: %w", err)
	}
	defer rows.Close()
	out := make([]domain.TokenUsageEvent, 0)
	for rows.Next() {
		var ev domain.TokenUsageEvent
		if err := rows.Scan(&ev.ID, &ev.OrganizationID, &ev.ProjectID, &ev.RequirementID, &ev.JobID,
			&ev.Phase, &ev.Provider, &ev.Model, &ev.TokenInput, &ev.TokenOutput, &ev.DurationMS, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("扫描 Token 统计明细失败: %w", err)
		}
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历 Token 统计明细失败: %w", err)
	}
	return out, nil
}

// GetOrgTodayTokens 返回指定组织今日（平台本地时区当日，默认 UTC+8）累计 AI 调用 Token 总量，用于平台级租户配额校验。
func (p *PGStore) GetOrgTodayTokens(ctx context.Context, orgID string) (int64, error) {
	var total int64
	todayStart := timeutil.StartOfDay(timeutil.Now())
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(token_input + token_output), 0)
		FROM ai_usage_events
		WHERE organization_id = $1::uuid
		  AND created_at >= $2
	`, orgID, todayStart).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("查询组织今日 Token 用量失败: %w", err)
	}
	return total, nil
}

// ListAIEngines 返回平台内置 AI 引擎目录。
func (p *PGStore) ListAIEngines(ctx context.Context) ([]domain.AIEngine, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, code, display_name, tier, provider_type, base_url, model, api_key_env,
		       capabilities, enabled, sort_order, created_at
		FROM ai_engines
		ORDER BY sort_order ASC, code ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("查询平台内置引擎目录失败: %w", err)
	}
	defer rows.Close()
	out := make([]domain.AIEngine, 0)
	for rows.Next() {
		var eng domain.AIEngine
		var caps []byte
		if err := rows.Scan(&eng.ID, &eng.Code, &eng.DisplayName, &eng.Tier, &eng.ProviderType,
			&eng.BaseURL, &eng.Model, &eng.ApiKeyEnv, &caps, &eng.Enabled, &eng.SortOrder, &eng.CreatedAt); err != nil {
			return nil, fmt.Errorf("扫描平台内置引擎目录失败: %w", err)
		}
		if len(caps) > 0 {
			if err := json.Unmarshal(caps, &eng.Capabilities); err != nil {
				eng.Capabilities = []string{}
			}
		}
		out = append(out, eng)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历平台内置引擎目录失败: %w", err)
	}
	return out, nil
}
