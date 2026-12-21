-- Matrix 通用 AI Agent Harness v2 前向迁移（仅向前兼容）
-- 引入通用 agent_sessions 会话检查点表，统一承载 Coding、Deploy 及未来任意 AI 任务的上下文持久化、TodoList 与挂起审批/提问。

CREATE TABLE IF NOT EXISTS agent_sessions (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    scope_type TEXT NOT NULL CHECK (scope_type IN ('requirement', 'deployment', 'custom')),
    scope_id UUID NOT NULL,
    profile TEXT NOT NULL CHECK (profile IN ('coding', 'deploy', 'custom')),
    sandbox_id TEXT NOT NULL DEFAULT '',
    job_id UUID,
    status TEXT NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'waiting_approval', 'waiting_answer', 'paused', 'completed', 'failed', 'stopped')),
    plan_markdown TEXT NOT NULL DEFAULT '',
    pending_interaction JSONB NOT NULL DEFAULT '{}'::jsonb,
    todos_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    messages_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    summary_markdown TEXT NOT NULL DEFAULT '',
    last_input_tokens BIGINT NOT NULL DEFAULT 0,
    total_input_tokens BIGINT NOT NULL DEFAULT 0,
    total_output_tokens BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_sessions_scope
    ON agent_sessions (organization_id, scope_type, scope_id);
CREATE INDEX IF NOT EXISTS idx_agent_sessions_org_status
    ON agent_sessions (organization_id, status, updated_at DESC);

COMMENT ON TABLE agent_sessions IS '通用 AI Agent 会话与检查点持久化表，按租户与业务域归属统一承载编码、部署等长周期任务';
COMMENT ON COLUMN agent_sessions.scope_type IS '关联业务域类型：requirement | deployment | custom';
COMMENT ON COLUMN agent_sessions.scope_id IS '关联业务实体 ID（需求 ID 或部署 ID）';
COMMENT ON COLUMN agent_sessions.profile IS '任务 Profile 标识：coding | deploy | custom';
COMMENT ON COLUMN agent_sessions.status IS '会话状态：running | waiting_approval | waiting_answer | paused | completed | failed | stopped';
COMMENT ON COLUMN agent_sessions.plan_markdown IS '模型提交等待确认或已确认的实施方案 Markdown';
COMMENT ON COLUMN agent_sessions.pending_interaction IS '当前挂起的人机交互载荷（ask_user 提问或 request_plan_review 审批上下文）';
COMMENT ON COLUMN agent_sessions.todos_json IS '结构化任务清单 JSON 数组（update_plan 实时维护）';
COMMENT ON COLUMN agent_sessions.messages_json IS '可恢复的完整/压缩后对话消息检查点 JSON';
COMMENT ON COLUMN agent_sessions.summary_markdown IS '最近一次上下文压缩或任务结束生成的结构化摘要';

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS plan_first_default BOOLEAN NOT NULL DEFAULT FALSE;
COMMENT ON COLUMN projects.plan_first_default IS '项目级默认偏好：是否提示模型在复杂任务前优先提交方案确认';

ALTER TABLE requirements
    ADD COLUMN IF NOT EXISTS plan_first BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS active_session_id UUID;
COMMENT ON COLUMN requirements.plan_first IS '需求级偏好：是否提示模型优先提交方案待人工确认后再编码';
COMMENT ON COLUMN requirements.active_session_id IS '当前绑定的通用 Agent Session ID';

ALTER TABLE deployments
    ADD COLUMN IF NOT EXISTS active_session_id UUID;
COMMENT ON COLUMN deployments.active_session_id IS '当前部署任务绑定的通用 Agent Session ID';

ALTER TABLE job_logs
    ADD COLUMN IF NOT EXISTS meta JSONB NOT NULL DEFAULT '{}'::jsonb;
COMMENT ON COLUMN job_logs.meta IS '结构化事件元数据（session_id、agent_id、parent_agent_id、tool_name、todo_snapshot 等）';
