package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"pine/internal/apperr"
	"pine/internal/db"
	"pine/internal/domain"
)

// AppendJobLogWithMeta 写入带结构化元数据的任务增量日志。
func (p *PGStore) AppendJobLogWithMeta(ctx context.Context, jobID, kind, text string, meta map[string]any) (domain.JobLog, error) {
	metaBytes := []byte("{}")
	if len(meta) > 0 {
		if b, err := json.Marshal(meta); err == nil {
			metaBytes = b
		}
	}
	var lg domain.JobLog
	var metaOut []byte
	err := p.pool.QueryRow(ctx, `
		INSERT INTO job_logs (job_id, organization_id, kind, text, meta)
		SELECT id, organization_id, $2, $3, $4::jsonb FROM jobs WHERE id = $1::uuid
		RETURNING id, job_id::text, ts, kind, text, meta
	`, jobID, kind, text, metaBytes).Scan(&lg.ID, &lg.JobID, &lg.TS, &lg.Kind, &lg.Text, &metaOut)
	if err == nil {
		if len(metaOut) > 0 {
			_ = json.Unmarshal(metaOut, &lg.Meta)
		}
		p.publishJobLog(ctx, lg)
	}
	return lg, err
}

// UpsertAgentSession 创建或更新通用 Agent Session 与检查点（按租户与业务域幂等更新）。
func (p *PGStore) UpsertAgentSession(ctx context.Context, sess domain.AgentSession) (domain.AgentSession, error) {
	if sess.ID == "" {
		sess.ID = db.NewUUIDv7()
	}
	if sess.Status == "" {
		sess.Status = "running"
	}
	interBytes := []byte("{}")
	if sess.PendingInteraction != nil {
		if b, err := json.Marshal(sess.PendingInteraction); err == nil {
			interBytes = b
		}
	}
	todosBytes := []byte("[]")
	if len(sess.Todos) > 0 {
		if b, err := json.Marshal(sess.Todos); err == nil {
			todosBytes = b
		}
	}
	msgsBytes := sess.MessagesJSON
	if len(msgsBytes) == 0 {
		msgsBytes = []byte("[]")
	}

	var outID string
	var createdAt, updatedAt time.Time
	err := p.pool.QueryRow(ctx, `
		INSERT INTO agent_sessions (
			id, organization_id, project_id, scope_type, scope_id, profile,
			sandbox_id, job_id, status, plan_markdown, pending_interaction,
			todos_json, messages_json, external_session_id, external_engine, summary_markdown,
			last_input_tokens, total_input_tokens, total_output_tokens
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4, $5::uuid, $6,
			$7, NULLIF($8, '')::uuid, $9, $10, $11::jsonb,
			$12::jsonb, $13::jsonb, $14, $15, $16,
			$17, $18, $19
		)
		ON CONFLICT (organization_id, scope_type, scope_id) DO UPDATE SET
			profile = EXCLUDED.profile,
			sandbox_id = CASE WHEN EXCLUDED.sandbox_id <> '' THEN EXCLUDED.sandbox_id ELSE agent_sessions.sandbox_id END,
			job_id = COALESCE(EXCLUDED.job_id, agent_sessions.job_id),
			status = EXCLUDED.status,
			plan_markdown = CASE WHEN EXCLUDED.plan_markdown <> '' THEN EXCLUDED.plan_markdown ELSE agent_sessions.plan_markdown END,
			pending_interaction = EXCLUDED.pending_interaction,
			todos_json = EXCLUDED.todos_json,
			messages_json = EXCLUDED.messages_json,
			external_session_id = CASE WHEN EXCLUDED.external_session_id <> '' THEN EXCLUDED.external_session_id ELSE agent_sessions.external_session_id END,
			external_engine = CASE WHEN EXCLUDED.external_engine <> '' THEN EXCLUDED.external_engine ELSE agent_sessions.external_engine END,
			summary_markdown = CASE WHEN EXCLUDED.summary_markdown <> '' THEN EXCLUDED.summary_markdown ELSE agent_sessions.summary_markdown END,
			last_input_tokens = EXCLUDED.last_input_tokens,
			total_input_tokens = EXCLUDED.total_input_tokens,
			total_output_tokens = EXCLUDED.total_output_tokens,
			updated_at = NOW()
		RETURNING id::text, created_at, updated_at
	`, sess.ID, sess.OrganizationID, sess.ProjectID, sess.ScopeType, sess.ScopeID, sess.Profile,
		sess.SandboxID, sess.JobID, sess.Status, sess.PlanMarkdown, interBytes,
		todosBytes, msgsBytes, sess.ExternalSessionID, sess.ExternalEngine, sess.SummaryMarkdown,
		sess.LastInputTokens, sess.TotalInputTokens, sess.TotalOutputTokens,
	).Scan(&outID, &createdAt, &updatedAt)
	if err != nil {
		return domain.AgentSession{}, err
	}
	sess.ID = outID
	sess.CreatedAt = createdAt
	sess.UpdatedAt = updatedAt

	// 同步反向绑定 active_session_id 到需求或部署表。
	switch sess.ScopeType {
	case "requirement":
		_, _ = p.pool.Exec(ctx, `
			UPDATE requirements
			SET active_session_id = $3::uuid,
				plan_markdown = CASE WHEN $4 <> '' THEN $4 ELSE plan_markdown END,
				updated_at = NOW()
			WHERE id = $1::uuid AND organization_id = $2::uuid
		`, sess.ScopeID, sess.OrganizationID, sess.ID, sess.PlanMarkdown)
	case "deployment":
		_, _ = p.pool.Exec(ctx, `
			UPDATE deployments
			SET active_session_id = $3::uuid
			WHERE id = $1::uuid AND organization_id = $2::uuid
		`, sess.ScopeID, sess.OrganizationID, sess.ID)
	}
	return sess, nil
}

// GetAgentSessionByID 按租户与会话 ID 查询 Agent Session。
func (p *PGStore) GetAgentSessionByID(ctx context.Context, orgID, sessionID string) (domain.AgentSession, error) {
	return p.queryAgentSession(ctx, `
		SELECT id::text, organization_id::text, project_id::text, scope_type, scope_id::text, profile,
		       sandbox_id, COALESCE(job_id::text, ''), status, plan_markdown, pending_interaction,
		       todos_json, messages_json, external_session_id, external_engine, summary_markdown,
		       last_input_tokens, total_input_tokens, total_output_tokens, created_at, updated_at
		FROM agent_sessions
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, sessionID, orgID)
}

// GetAgentSessionByScope 按租户与业务域查询 Agent Session。
func (p *PGStore) GetAgentSessionByScope(ctx context.Context, orgID, scopeType, scopeID string) (domain.AgentSession, error) {
	return p.queryAgentSession(ctx, `
		SELECT id::text, organization_id::text, project_id::text, scope_type, scope_id::text, profile,
		       sandbox_id, COALESCE(job_id::text, ''), status, plan_markdown, pending_interaction,
		       todos_json, messages_json, external_session_id, external_engine, summary_markdown,
		       last_input_tokens, total_input_tokens, total_output_tokens, created_at, updated_at
		FROM agent_sessions
		WHERE organization_id = $1::uuid AND scope_type = $2 AND scope_id = $3::uuid
	`, orgID, scopeType, scopeID)
}

func (p *PGStore) queryAgentSession(ctx context.Context, sql string, args ...any) (domain.AgentSession, error) {
	var sess domain.AgentSession
	var interRaw, todosRaw, msgsRaw []byte
	err := p.pool.QueryRow(ctx, sql, args...).Scan(
		&sess.ID, &sess.OrganizationID, &sess.ProjectID, &sess.ScopeType, &sess.ScopeID, &sess.Profile,
		&sess.SandboxID, &sess.JobID, &sess.Status, &sess.PlanMarkdown, &interRaw,
		&todosRaw, &msgsRaw, &sess.ExternalSessionID, &sess.ExternalEngine, &sess.SummaryMarkdown,
		&sess.LastInputTokens, &sess.TotalInputTokens, &sess.TotalOutputTokens, &sess.CreatedAt, &sess.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.AgentSession{}, apperr.NotFound("Agent 会话不存在")
	}
	if err != nil {
		return domain.AgentSession{}, err
	}
	if len(interRaw) > 0 && string(interRaw) != "{}" {
		var inter domain.AgentInteraction
		if json.Unmarshal(interRaw, &inter) == nil && inter.Kind != "" {
			sess.PendingInteraction = &inter
		}
	}
	if len(todosRaw) > 0 {
		_ = json.Unmarshal(todosRaw, &sess.Todos)
	}
	sess.MessagesJSON = msgsRaw
	return sess, nil
}
