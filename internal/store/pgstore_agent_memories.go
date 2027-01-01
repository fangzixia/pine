package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/db"
	"pine/internal/domain"
)

// ListAgentMemories 按租户与层级（project / org）列出全部 AI 自主长期记忆，按命中数与最近更新时间排序。
func (p *PGStore) ListAgentMemories(ctx context.Context, orgID, scopeType, projectID string) ([]domain.AgentMemory, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if scopeType == "org" {
		rows, err = p.pool.Query(ctx, `
			SELECT id::text, organization_id::text, scope_type, COALESCE(project_id::text, ''),
			       topic_key, title, summary, content_markdown, scope_phases, confidence,
			       hit_count, last_used_at, COALESCE(source_requirement_id::text, ''), created_at, updated_at
			FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'org' AND project_id IS NULL
			ORDER BY hit_count DESC, confidence DESC, updated_at DESC
		`, orgID)
	} else {
		rows, err = p.pool.Query(ctx, `
			SELECT id::text, organization_id::text, scope_type, COALESCE(project_id::text, ''),
			       topic_key, title, summary, content_markdown, scope_phases, confidence,
			       hit_count, last_used_at, COALESCE(source_requirement_id::text, ''), created_at, updated_at
			FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'project' AND project_id = $2::uuid
			ORDER BY hit_count DESC, confidence DESC, updated_at DESC
		`, orgID, projectID)
	}
	if err != nil {
		return nil, fmt.Errorf("查询自主长期记忆失败: %w", err)
	}
	defer rows.Close()
	out := make([]domain.AgentMemory, 0)
	for rows.Next() {
		var m domain.AgentMemory
		if err := rows.Scan(
			&m.ID, &m.OrganizationID, &m.ScopeType, &m.ProjectID,
			&m.TopicKey, &m.Title, &m.Summary, &m.ContentMarkdown, &m.ScopePhases, &m.Confidence,
			&m.HitCount, &m.LastUsedAt, &m.SourceRequirementID, &m.CreatedAt, &m.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("读取自主长期记忆行失败: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetAgentMemoryByTopic 按租户、层级与 topic_key 精确读取单条记忆主题全文。
func (p *PGStore) GetAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (*domain.AgentMemory, error) {
	var (
		row pgx.Row
		m   domain.AgentMemory
	)
	if scopeType == "org" {
		row = p.pool.QueryRow(ctx, `
			SELECT id::text, organization_id::text, scope_type, COALESCE(project_id::text, ''),
			       topic_key, title, summary, content_markdown, scope_phases, confidence,
			       hit_count, last_used_at, COALESCE(source_requirement_id::text, ''), created_at, updated_at
			FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'org' AND project_id IS NULL AND topic_key = $2
		`, orgID, topicKey)
	} else {
		row = p.pool.QueryRow(ctx, `
			SELECT id::text, organization_id::text, scope_type, COALESCE(project_id::text, ''),
			       topic_key, title, summary, content_markdown, scope_phases, confidence,
			       hit_count, last_used_at, COALESCE(source_requirement_id::text, ''), created_at, updated_at
			FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'project' AND project_id = $2::uuid AND topic_key = $3
		`, orgID, projectID, topicKey)
	}
	if err := row.Scan(
		&m.ID, &m.OrganizationID, &m.ScopeType, &m.ProjectID,
		&m.TopicKey, &m.Title, &m.Summary, &m.ContentMarkdown, &m.ScopePhases, &m.Confidence,
		&m.HitCount, &m.LastUsedAt, &m.SourceRequirementID, &m.CreatedAt, &m.UpdatedAt,
	); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("按主题读取自主长期记忆失败: %w", err)
	}
	return &m, nil
}

// UpsertAgentMemory 按 (organization_id, scope_type, project_id, topic_key) 原子新建或合并更新记忆主题。
func (p *PGStore) UpsertAgentMemory(ctx context.Context, mem domain.AgentMemory) (domain.AgentMemory, error) {
	if mem.ID == "" {
		mem.ID = db.NewUUIDv7()
	}
	if mem.ScopeType != "org" {
		mem.ScopeType = "project"
	} else {
		mem.ProjectID = ""
	}
	if mem.ScopePhases == nil {
		mem.ScopePhases = []string{}
	}
	if mem.Confidence <= 0 {
		mem.Confidence = 0.8
	}
	if mem.Confidence > 1 {
		mem.Confidence = 1
	}
	now := time.Now()
	mem.CreatedAt = now
	mem.UpdatedAt = now

	var out domain.AgentMemory
	err := p.pool.QueryRow(ctx, `
		INSERT INTO agent_memories (
			id, organization_id, scope_type, project_id, topic_key, title, summary, content_markdown,
			scope_phases, confidence, hit_count, source_requirement_id, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3, NULLIF($4, '')::uuid, $5, $6, $7, $8,
			$9, $10, 0, NULLIF($11, '')::uuid, $12, $13
		)
		ON CONFLICT (
			organization_id,
			scope_type,
			COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid),
			topic_key
		) DO UPDATE SET
			title = EXCLUDED.title,
			summary = EXCLUDED.summary,
			content_markdown = EXCLUDED.content_markdown,
			scope_phases = EXCLUDED.scope_phases,
			confidence = GREATEST(agent_memories.confidence, EXCLUDED.confidence),
			source_requirement_id = COALESCE(EXCLUDED.source_requirement_id, agent_memories.source_requirement_id),
			updated_at = NOW()
		RETURNING id::text, organization_id::text, scope_type, COALESCE(project_id::text, ''),
		          topic_key, title, summary, content_markdown, scope_phases, confidence,
		          hit_count, last_used_at, COALESCE(source_requirement_id::text, ''), created_at, updated_at
	`,
		mem.ID, mem.OrganizationID, mem.ScopeType, mem.ProjectID, mem.TopicKey,
		mem.Title, mem.Summary, mem.ContentMarkdown, mem.ScopePhases, mem.Confidence,
		mem.SourceRequirementID, mem.CreatedAt, mem.UpdatedAt,
	).Scan(
		&out.ID, &out.OrganizationID, &out.ScopeType, &out.ProjectID,
		&out.TopicKey, &out.Title, &out.Summary, &out.ContentMarkdown, &out.ScopePhases, &out.Confidence,
		&out.HitCount, &out.LastUsedAt, &out.SourceRequirementID, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.AgentMemory{}, fmt.Errorf("写入自主长期记忆失败: %w", err)
	}
	return out, nil
}

// DeleteAgentMemoryByTopic 按租户、层级与 topic_key 删除过时或被证伪的记忆主题。
func (p *PGStore) DeleteAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (bool, error) {
	if scopeType == "org" {
		ct, err := p.pool.Exec(ctx, `
			DELETE FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'org' AND project_id IS NULL AND topic_key = $2
		`, orgID, topicKey)
		if err != nil {
			return false, fmt.Errorf("删除组织级记忆失败: %w", err)
		}
		return ct.RowsAffected() > 0, nil
	}
	ct, err := p.pool.Exec(ctx, `
		DELETE FROM agent_memories
		WHERE organization_id = $1::uuid AND scope_type = 'project' AND project_id = $2::uuid AND topic_key = $3
	`, orgID, projectID, topicKey)
	if err != nil {
		return false, fmt.Errorf("删除项目级记忆失败: %w", err)
	}
	return ct.RowsAffected() > 0, nil
}

// TouchAgentMemoryHit 在智能体按需读取记忆主题时递增命中次数并刷新最近使用时间，形成“常用保活”反馈。
func (p *PGStore) TouchAgentMemoryHit(ctx context.Context, orgID, memID string) error {
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(memID) == "" {
		return nil
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE agent_memories
		SET hit_count = hit_count + 1, last_used_at = NOW()
		WHERE organization_id = $1::uuid AND id = $2::uuid
	`, orgID, memID)
	return err
}

// PruneAgentMemories 限制单个项目或组织的活跃记忆主题总数，超出上限时自动淘汰命中最低且最久未更新的陈旧主题。
func (p *PGStore) PruneAgentMemories(ctx context.Context, orgID, scopeType, projectID string, maxTopics int) (int64, error) {
	if maxTopics <= 0 {
		return 0, nil
	}
	if scopeType == "org" {
		ct, err := p.pool.Exec(ctx, `
			DELETE FROM agent_memories
			WHERE id IN (
				SELECT id FROM agent_memories
				WHERE organization_id = $1::uuid AND scope_type = 'org' AND project_id IS NULL
				ORDER BY hit_count DESC, confidence DESC, updated_at DESC
				OFFSET $2
			)
		`, orgID, maxTopics)
		if err != nil {
			return 0, err
		}
		return ct.RowsAffected(), nil
	}
	ct, err := p.pool.Exec(ctx, `
		DELETE FROM agent_memories
		WHERE id IN (
			SELECT id FROM agent_memories
			WHERE organization_id = $1::uuid AND scope_type = 'project' AND project_id = $2::uuid
			ORDER BY hit_count DESC, confidence DESC, updated_at DESC
			OFFSET $3
		)
	`, orgID, projectID, maxTopics)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

// GetAutoDreamGateStats 按租户与项目汇总后台 Auto-Dream 记忆巩固的三道门禁指标：
// 1）是否已有排队/执行中的 learn 任务；2）最近一次成功巩固时间；3）自上次巩固以来完成的不同需求执行会话数。
func (p *PGStore) GetAutoDreamGateStats(ctx context.Context, orgID, projectID string) (AutoDreamGateStats, error) {
	var stats AutoDreamGateStats
	if strings.TrimSpace(orgID) == "" || strings.TrimSpace(projectID) == "" {
		return stats, nil
	}
	err := p.pool.QueryRow(ctx, `
		WITH last_learn AS (
			SELECT MAX(COALESCE(finished_at, created_at)) AS ts
			FROM jobs
			WHERE organization_id = $1::uuid
			  AND project_id = $2::uuid
			  AND kind = 'learn'
			  AND status = 'succeeded'
		)
		SELECT
			EXISTS (
				SELECT 1 FROM jobs
				WHERE organization_id = $1::uuid
				  AND project_id = $2::uuid
				  AND kind = 'learn'
				  AND status IN ('queued', 'running')
			),
			(SELECT ts FROM last_learn),
			(
				SELECT COUNT(DISTINCT requirement_id)::int
				FROM jobs
				WHERE organization_id = $1::uuid
				  AND project_id = $2::uuid
				  AND requirement_id IS NOT NULL
				  AND kind IN ('develop', 'test')
				  AND status = 'succeeded'
				  AND ((SELECT ts FROM last_learn) IS NULL OR COALESCE(finished_at, created_at) > (SELECT ts FROM last_learn))
			)
	`, orgID, projectID).Scan(&stats.HasActiveLearnJob, &stats.LastConsolidatedAt, &stats.CompletedSessionsSince)
	if err != nil {
		return AutoDreamGateStats{}, fmt.Errorf("查询 Auto-Dream 门禁指标失败: %w", err)
	}
	return stats, nil
}
