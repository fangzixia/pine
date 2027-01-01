-- 0043_decouple_project_deployments.sql
-- 前向迁移：彻底解耦「需求验收合入」与「项目级版本发布」：
-- 1. 历史处于 deployed / deploying 状态的需求统一收口为 accepted（已合入主分支），并回填 accepted_at；
-- 2. 收紧 requirements.status 检查约束为 10 态纯需求研发与验收状态机（不再包含 deploying / deployed）。

UPDATE requirements
SET accepted_at = COALESCE(accepted_at, deployed_at, updated_at),
    status = 'accepted',
    updated_at = NOW()
WHERE status IN ('deployed', 'deploying');

UPDATE requirements
SET accepted_at = COALESCE(accepted_at, updated_at)
WHERE status = 'accepted' AND accepted_at IS NULL;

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
        'failed',
        'cancelled'
    ));

COMMENT ON COLUMN requirements.status IS '需求当前状态（draft / planning / plan_review / developing / testing / reviewing / merging / accepted / failed / cancelled；发布上线独立归属项目级 deployments）';
