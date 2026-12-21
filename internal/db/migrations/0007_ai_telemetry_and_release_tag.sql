-- Matrix AI 用量统一遥测与需求验收发布标签前向迁移（仅向前兼容）

CREATE TABLE IF NOT EXISTS ai_usage_events (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id UUID REFERENCES projects(id) ON DELETE SET NULL,
    requirement_id UUID REFERENCES requirements(id) ON DELETE SET NULL,
    job_id UUID REFERENCES jobs(id) ON DELETE SET NULL,
    phase TEXT NOT NULL DEFAULT 'general',
    provider TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    token_input BIGINT NOT NULL DEFAULT 0,
    token_output BIGINT NOT NULL DEFAULT 0,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ai_usage_events_org ON ai_usage_events(organization_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ai_usage_events_req ON ai_usage_events(requirement_id) WHERE requirement_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_ai_usage_events_proj ON ai_usage_events(project_id) WHERE project_id IS NOT NULL;

COMMENT ON TABLE ai_usage_events IS 'AI 执行器统一 Token 遥测明细表（与具体业务阶段解耦，自动归属组织/项目/需求/阶段）';
COMMENT ON COLUMN ai_usage_events.phase IS '执行阶段（analyze / develop / ui_review / style / deploy / assistant / clarify 等）';
COMMENT ON COLUMN ai_usage_events.token_input IS '本次大模型调用输入 Token 数';
COMMENT ON COLUMN ai_usage_events.token_output IS '本次大模型调用输出 Token 数';
COMMENT ON COLUMN ai_usage_events.duration_ms IS '本次大模型调用耗时（毫秒）';

ALTER TABLE requirements
    ADD COLUMN IF NOT EXISTS release_tag TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS merged_commit_sha TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN requirements.release_tag IS '人工验收通过时在主分支创建的不可变发布版本标签（如 v1.0.3-r1）';
COMMENT ON COLUMN requirements.merged_commit_sha IS '人工验收通过时合并至项目主分支的 Commit SHA';
