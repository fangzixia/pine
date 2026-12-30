-- 0031_project_exports.sql
-- 新增项目异步导出记录表 project_exports，并放宽 jobs.kind 约束以支持 export 导出任务类型。

CREATE TABLE IF NOT EXISTS project_exports (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    job_id UUID REFERENCES jobs(id) ON DELETE SET NULL,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'expired')),
    options JSONB NOT NULL DEFAULT '{}'::jsonb,
    manifest JSONB NOT NULL DEFAULT '{}'::jsonb,
    filename TEXT NOT NULL DEFAULT '',
    storage_path TEXT NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    error_message TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_project_exports_proj_created
    ON project_exports (organization_id, project_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_project_exports_expires
    ON project_exports (status, expires_at)
    WHERE status = 'succeeded';

COMMENT ON TABLE project_exports IS '项目异步导出任务与临时归档元数据表（归档默认保留 24 小时后自动清理）';
COMMENT ON COLUMN project_exports.organization_id IS '所属多租户组织 ID';
COMMENT ON COLUMN project_exports.project_id IS '导出目标项目 ID';
COMMENT ON COLUMN project_exports.job_id IS '关联的异步队列任务 ID（jobs.kind = export）';
COMMENT ON COLUMN project_exports.created_by IS '发起导出的操作人用户 ID';
COMMENT ON COLUMN project_exports.status IS '导出状态：queued 排队中 / running 打包中 / succeeded 已完成 / failed 失败 / expired 已过期清理';
COMMENT ON COLUMN project_exports.options IS '用户勾选的导出选项 JSON（include_source / include_requirements / include_data）';
COMMENT ON COLUMN project_exports.manifest IS '导出清单摘要 JSON（记录各模块包含、跳过原因与统计信息）';
COMMENT ON COLUMN project_exports.filename IS '用户下载时展示的 ZIP 文件名';
COMMENT ON COLUMN project_exports.storage_path IS '持久化数据目录下 exports/<orgID>/ 内的归档文件名';
COMMENT ON COLUMN project_exports.size_bytes IS '导出 ZIP 压缩包字节大小';
COMMENT ON COLUMN project_exports.error_message IS '导出失败时的错误摘要';
COMMENT ON COLUMN project_exports.expires_at IS '临时归档过期时间（超过后由后台定时任务清理磁盘文件并置为 expired）';

-- 放宽 jobs.kind 检查约束，纳入项目导出任务类型 export
ALTER TABLE jobs DROP CONSTRAINT IF EXISTS jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('analyze', 'develop', 'test', 'preview', 'deploy', 'build', 'learn', 'export'));

COMMENT ON COLUMN jobs.kind IS '任务类型（analyze 需求分析 / develop 开发 / test 测试 / preview 预览 / deploy 部署 / build 构建 / learn 自主记忆整理 / export 项目导出）';
