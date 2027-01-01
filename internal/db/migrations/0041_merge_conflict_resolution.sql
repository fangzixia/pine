-- 0041_merge_conflict_resolution.sql
-- 前向迁移：支持多需求并发验收合并状态（merging）与 AI 冲突解决异步任务（jobs.kind = 'merge' / requirement_runs.phase = 'merge'）。

-- 1. 放宽 requirements.status 检查约束，纳入合并中状态 merging
ALTER TABLE requirements
    DROP CONSTRAINT IF EXISTS requirements_status_check;
ALTER TABLE requirements
    ADD CONSTRAINT requirements_status_check
    CHECK (status IN (
        'draft',
        'planning',
        'plan_review',
        'developing',
        'testing',
        'reviewing',
        'merging',
        'accepted',
        'deploying',
        'deployed',
        'failed',
        'cancelled'
    ));
COMMENT ON COLUMN requirements.status IS '需求当前状态（draft / planning / plan_review / developing / testing / reviewing / merging / accepted / deploying / deployed / failed / cancelled）';

-- 2. 放宽 jobs.kind 检查约束，纳入合并与 AI 冲突解决任务类型 merge
ALTER TABLE jobs
    DROP CONSTRAINT IF EXISTS jobs_kind_check;
ALTER TABLE jobs
    ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('analyze', 'develop', 'test', 'preview', 'merge', 'deploy', 'build', 'learn', 'export'));
COMMENT ON COLUMN jobs.kind IS '任务类型（analyze 需求分析 / develop 开发 / test 测试 / preview 预览 / merge 合并与冲突解决 / deploy 部署 / build 构建 / learn 自主记忆整理 / export 项目导出）';

-- 3. 放宽 requirement_runs.phase 检查约束，纳入合并冲突解决阶段 merge
ALTER TABLE requirement_runs
    DROP CONSTRAINT IF EXISTS requirement_runs_phase_check;
ALTER TABLE requirement_runs
    ADD CONSTRAINT requirement_runs_phase_check
    CHECK (phase IN ('analyze', 'plan', 'develop', 'test', 'refine', 'merge'));
COMMENT ON COLUMN requirement_runs.phase IS '需求执行阶段（analyze 需求分析优化 / plan 规划 / develop 编码 / test 测试 / refine 精修 / merge 合并冲突解决）';
