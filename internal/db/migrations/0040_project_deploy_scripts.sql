-- 0040_project_deploy_scripts.sql
-- 为每个项目及其部署目标持久化可复用的参数化 POSIX sh 部署脚本（部署经验载体）：
-- 常规发布优先确定性执行已验证脚本（0 Token），首次部署或脚本失败时由部署代理探索修复并固化更新。

CREATE TABLE IF NOT EXISTS project_deploy_scripts (
    id                UUID PRIMARY KEY,
    organization_id   UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id        UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    deploy_target_id  UUID NOT NULL REFERENCES project_deploy_targets(id) ON DELETE CASCADE,
    provider          TEXT NOT NULL CHECK (provider IN ('docker_local', 'docker_ssh')),
    script            TEXT NOT NULL,
    notes             TEXT NOT NULL DEFAULT '',
    last_verified_at  TIMESTAMPTZ,
    last_version_tag  TEXT NOT NULL DEFAULT '',
    updated_by        TEXT NOT NULL DEFAULT 'ai' CHECK (updated_by IN ('ai', 'user')),
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_project_deploy_scripts_target UNIQUE (organization_id, project_id, deploy_target_id, provider)
);

CREATE INDEX IF NOT EXISTS idx_project_deploy_scripts_project
    ON project_deploy_scripts (organization_id, project_id);

COMMENT ON TABLE project_deploy_scripts IS '项目级可复用部署脚本表（按项目、部署目标与目标类型隔离，记录经验证的部署脚本与环境注意事项）';
COMMENT ON COLUMN project_deploy_scripts.organization_id IS '所属组织 ID（租户隔离键）';
COMMENT ON COLUMN project_deploy_scripts.project_id IS '所属项目 ID';
COMMENT ON COLUMN project_deploy_scripts.deploy_target_id IS '关联的部署目标 ID';
COMMENT ON COLUMN project_deploy_scripts.provider IS '目标驱动类型（docker_local 本地托管 / docker_ssh 远程服务器）';
COMMENT ON COLUMN project_deploy_scripts.script IS '参数化 POSIX sh 部署脚本正文（引用 PINE_* 环境变量，不含明文密钥）';
COMMENT ON COLUMN project_deploy_scripts.notes IS '部署环境说明与踩坑注意事项';
COMMENT ON COLUMN project_deploy_scripts.last_verified_at IS '脚本最近一次真实部署并通过健康验证的时间';
COMMENT ON COLUMN project_deploy_scripts.last_version_tag IS '脚本最近一次验证通过的发布版本号';
COMMENT ON COLUMN project_deploy_scripts.updated_by IS '最近修改来源（ai 自动沉淀 / user 人工编辑）';

ALTER TABLE project_deploy_scripts ENABLE ROW LEVEL SECURITY;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_policies
        WHERE schemaname = 'public'
          AND tablename = 'project_deploy_scripts'
          AND policyname = 'pine_tenant_isolation_project_deploy_scripts'
    ) THEN
        CREATE POLICY pine_tenant_isolation_project_deploy_scripts ON project_deploy_scripts
            USING (
                COALESCE(current_setting('pine.organization_id', true), '') = ''
                OR organization_id::text = current_setting('pine.organization_id', true)
            )
            WITH CHECK (
                COALESCE(current_setting('pine.organization_id', true), '') = ''
                OR organization_id::text = current_setting('pine.organization_id', true)
            );
    END IF;
END $$;
