-- Matrix 任务类型约束前向迁移（仅向前兼容）
-- 放宽 jobs.kind 检查约束，纳入需求分析任务类型 analyze，与 Worker 调度及 PGStore 创建需求链路保持一致。

ALTER TABLE jobs DROP CONSTRAINT IF EXISTS jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('analyze', 'develop', 'test', 'preview', 'deploy', 'build'));

COMMENT ON COLUMN jobs.kind IS '任务类型（analyze 需求分析 / develop 开发 / test 测试 / preview 预览 / deploy 部署 / build 构建）';
