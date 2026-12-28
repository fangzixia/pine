-- Matrix 自主双循环 AI 记忆与后台整理（Auto-Dream）前向迁移（仅向前兼容）
-- 1. 新增统一双层记忆表 agent_memories（project 项目级 + org 组织级），支持渐进式索引披露与按需主题读取；
-- 2. 将历史 project_memories 有效记录无损迁入 agent_memories；
-- 3. 放宽 jobs.kind 约束纳入异步后台整理任务类型 learn。

CREATE TABLE IF NOT EXISTS agent_memories (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('project', 'org')),
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    topic_key TEXT NOT NULL,
    title TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    content_markdown TEXT NOT NULL DEFAULT '',
    scope_phases TEXT[] NOT NULL DEFAULT ARRAY[]::TEXT[],
    confidence DOUBLE PRECISION NOT NULL DEFAULT 0.8,
    hit_count INT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ,
    source_requirement_id UUID REFERENCES requirements(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (
        (scope_type = 'project' AND project_id IS NOT NULL) OR
        (scope_type = 'org' AND project_id IS NULL)
    )
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_agent_memories_scope_topic
    ON agent_memories (
        organization_id,
        scope_type,
        COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid),
        topic_key
    );

CREATE INDEX IF NOT EXISTS idx_agent_memories_lookup
    ON agent_memories (organization_id, scope_type, project_id, hit_count DESC, updated_at DESC);

COMMENT ON TABLE agent_memories IS 'AI 双层自主长期记忆表（项目级与组织级），以极简索引常驻 + 主题 Markdown 按需披露方式在后台自治运转';
COMMENT ON COLUMN agent_memories.scope_type IS '记忆层级：project（项目专属经验）| org（组织跨项目通用工程经验）';
COMMENT ON COLUMN agent_memories.topic_key IS '主题唯一标识（如 build_and_test / pitfalls / architecture / conventions / verification / general_engineering）';
COMMENT ON COLUMN agent_memories.summary IS '供生成极简 MEMORY 索引的一行客观摘要';
COMMENT ON COLUMN agent_memories.content_markdown IS '主题详细 Markdown 正文，由 AI 通过 memory_read 按需读取';
COMMENT ON COLUMN agent_memories.scope_phases IS '适用执行阶段数组（analyze / develop / verify / deploy；空数组表示全阶段适用）';
COMMENT ON COLUMN agent_memories.confidence IS '经验可信度（0.0-1.0），经多次验证提升、被新事实覆盖时淘汰';
COMMENT ON COLUMN agent_memories.hit_count IS '被智能体按需读取命中的累计次数，用于保活与淘汰排序';
COMMENT ON COLUMN agent_memories.source_requirement_id IS '最近写入或更新该记忆的来源需求 ID';

-- 无损迁移历史 project_memories 数据至 agent_memories（幂等可重入）
INSERT INTO agent_memories (
    id, organization_id, scope_type, project_id, topic_key, title, summary, content_markdown,
    scope_phases, confidence, hit_count, created_at, updated_at
)
SELECT
    pm.id,
    pm.organization_id,
    'project',
    pm.project_id,
    'migrated_' || substr(replace(pm.id::text, '-', ''), 1, 10),
    pm.title,
    left(regexp_replace(trim(pm.content), E'\\s+', ' ', 'g'), 160),
    pm.content,
    ARRAY[]::TEXT[],
    CASE WHEN pm.pinned THEN 0.95 ELSE 0.75 END,
    0,
    pm.created_at,
    pm.updated_at
FROM project_memories pm
ON CONFLICT DO NOTHING;

-- 放宽 jobs.kind 检查约束，纳入后台自动整理复盘任务类型 learn
ALTER TABLE jobs DROP CONSTRAINT IF EXISTS jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('analyze', 'develop', 'test', 'preview', 'deploy', 'build', 'learn'));
COMMENT ON COLUMN jobs.kind IS '任务类型（analyze 需求分析 / develop 开发 / test 测试 / preview 预览 / deploy 部署 / build 构建 / learn 自主记忆整理）';
