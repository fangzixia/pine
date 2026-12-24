-- 0009_general_project_and_criteria.sql
-- 平台升级为通用软件研发平台：新增项目形态标签与验收标准逐条举证字段。

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS project_type TEXT NOT NULL DEFAULT 'general';

COMMENT ON COLUMN projects.project_type IS '项目形态标签：web/backend/desktop/cli/general，仅作为 AI 上下文提示';

ALTER TABLE acceptance_check_items
    ADD COLUMN IF NOT EXISTS evidence TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN acceptance_check_items.evidence IS 'AI 或人工针对该条验收标准产出的核验依据与证据摘要';
