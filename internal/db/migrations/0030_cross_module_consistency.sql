-- 0030_cross_module_consistency.sql
-- 修复跨模块数据契约与约束冲突：
-- 1) 允许 org_llm_providers.secret_id 为空，支持 Ollama 等本地免 API Key 模型渠道；
-- 2) 扩展 secrets.kind 约束以支持 mcp_credential（MCP Server 认证凭据）；
-- 3) 将历史默认部署目标 provider = 'deployer_bluegreen' 原地迁移为 'docker_local' 并收紧枚举约束；
-- 4) 将 Matrix 更名 Pine 遗留的托管仓库路径 /var/lib/matrix/repositories/* 迁移为 /var/lib/pine/repositories/*；
-- 5) 清理重复的活跃 project_env_vars 记录并建立部分唯一索引，使环境变量保存严格按 upsert 语义覆盖。

-- 1. 允许本地免 Key 模型渠道（如 Ollama）不绑定密钥记录
ALTER TABLE org_llm_providers
    ALTER COLUMN secret_id DROP NOT NULL;

COMMENT ON COLUMN org_llm_providers.secret_id IS '关联 secrets 表密钥 ID；本地免鉴权端点（如 Ollama）可为空';

-- 2. 扩展 secrets.kind CHECK 约束，补齐 mcp_credential
DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'secrets'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%llm_byok%'
    LOOP
        EXECUTE format('ALTER TABLE secrets DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE secrets
    ADD CONSTRAINT secrets_kind_check
    CHECK (kind IN ('llm_byok', 'git_credential', 'resource_credential', 'deploy_credential', 'env_secret', 'mcp_credential'));

COMMENT ON COLUMN secrets.kind IS '密钥类型：llm_byok | git_credential | resource_credential | deploy_credential | env_secret | mcp_credential';

-- 3. 原地迁移历史默认部署目标 provider = 'deployer_bluegreen' -> 'docker_local' 并统一约束
UPDATE project_deploy_targets
SET provider = 'docker_local',
    name = CASE WHEN name = 'Blue-Green Deployer' THEN 'Docker 本地托管' ELSE name END,
    updated_at = NOW()
WHERE provider = 'deployer_bluegreen';

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'project_deploy_targets'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%docker_local%'
    LOOP
        EXECUTE format('ALTER TABLE project_deploy_targets DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE project_deploy_targets
    ADD CONSTRAINT project_deploy_targets_provider_check
    CHECK (provider IN ('docker_local', 'docker_ssh'));

COMMENT ON TABLE project_deploy_targets IS '项目部署目标配置表（支持 docker_local 平台托管与 docker_ssh 自有服务器部署）';

-- 4. 补齐存量托管仓库的 /var/lib/matrix/repositories/ -> /var/lib/pine/repositories/ 路径迁移
UPDATE projects
SET repo_url = '/var/lib/pine/repositories/' || substr(repo_url, length('/var/lib/matrix/repositories/') + 1),
    updated_at = NOW()
WHERE repo_url LIKE '/var/lib/matrix/repositories/%';

UPDATE project_repositories
SET repo_url = '/var/lib/pine/repositories/' || substr(repo_url, length('/var/lib/matrix/repositories/') + 1),
    updated_at = NOW()
WHERE repo_url LIKE '/var/lib/matrix/repositories/%';

-- 5. 去重活跃项目环境变量并建立部分唯一索引（仅保留同作用域同名变量的最新一条记录）
WITH ranked AS (
    SELECT id,
           ROW_NUMBER() OVER (
               PARTITION BY organization_id,
                            project_id,
                            COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid),
                            key
               ORDER BY updated_at DESC, created_at DESC, id DESC
           ) AS rn
    FROM project_env_vars
    WHERE deleted_at IS NULL
)
UPDATE project_env_vars pev
SET deleted_at = NOW(),
    updated_at = NOW()
FROM ranked r
WHERE pev.id = r.id
  AND r.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS uq_project_env_vars_active
    ON project_env_vars (
        organization_id,
        project_id,
        COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid),
        key
    )
    WHERE deleted_at IS NULL;
