package store

import (
	"context"
	"fmt"
	"strings"

	"matrix/internal/db"
	"matrix/internal/domain"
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
			phase, provider, model, token_input, token_output, duration_ms
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::uuid,
			$6, $7, $8, $9, $10, $11
		)
	`, ev.ID, ev.OrganizationID, projPtr, reqPtr, jobPtr,
		ev.Phase, ev.Provider, ev.Model, ev.TokenInput, ev.TokenOutput, ev.DurationMS)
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
