-- 前向迁移：放宽 requirement_runs.phase 与 job_logs.kind 检查约束，完整支持深度代码感知的 AI 分析优化阶段及结构化运行日志。

ALTER TABLE requirement_runs
    DROP CONSTRAINT IF EXISTS requirement_runs_phase_check;
ALTER TABLE requirement_runs
    ADD CONSTRAINT requirement_runs_phase_check
    CHECK (phase IN ('analyze', 'plan', 'develop', 'test', 'refine'));
COMMENT ON COLUMN requirement_runs.phase IS '需求执行阶段（analyze 需求分析优化 / plan 规划 / develop 编码 / test 测试 / refine 精修）';

ALTER TABLE job_logs
    DROP CONSTRAINT IF EXISTS job_logs_kind_check;
ALTER TABLE job_logs
    ADD CONSTRAINT job_logs_kind_check
    CHECK (kind IN ('ai', 'read', 'search', 'edit', 'create', 'cmd', 'ok', 'err', 'dim', 'info', 'usage', 'stats', 'todo', 'plan', 'question', 'compact', 'steer', 'subagent_start', 'subagent_end'));
COMMENT ON COLUMN job_logs.kind IS '日志事件类型（含只读分析、工具调用、实时用量统计与协作事件）';
