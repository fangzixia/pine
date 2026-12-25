-- 前向迁移：在 requirements 表新增纯文本验收标准提示字段，作为后续编码与独立验收任务的上下文提示，不再维护结构化验收条目与状态。

ALTER TABLE requirements
    ADD COLUMN IF NOT EXISTS acceptance_criteria TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN requirements.acceptance_criteria IS '由 AI 分析优化生成的纯文本/Markdown 验收标准提示，供后续编码与独立验收参考，不维护结构化状态';
