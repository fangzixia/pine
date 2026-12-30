-- 0032_multitenant_hardening.sql
-- 多租户数据库层深度加固（仅向前兼容）：
-- 1) 修复未验证自定义域名抢注：仅对已验证激活（status = 'active'）的域名强制全平台唯一，同组织内防重。
-- 2) 为核心租户表建立 (organization_id, id) 复合唯一约束与子表复合外键，从数据库层阻断跨租户关联污染。
-- 3) 为 job_logs 补齐 organization_id 列并回填历史数据。
-- 4) 新增 notification_reads 表，实现按用户独立的站内通知已读状态。
-- 5) 新增 org_role_permissions 表，支持按组织覆盖平台默认 RBAC 权限策略。
-- 6) 为 organizations 新增平台管控的租户配额字段（项目数、日 Token 限额、活跃沙箱数）。
-- 7) 为核心租户业务表启用 PostgreSQL Row-Level Security (RLS) 隔离策略。

-- ============================================================================
-- 1. 自定义域名唯一性收敛：仅已激活域名全平台唯一，杜绝 pending_dns 域名抢占
-- ============================================================================
DROP INDEX IF EXISTS uq_project_domains_hostname;

CREATE UNIQUE INDEX IF NOT EXISTS uq_project_domains_hostname_active
    ON project_domains (hostname)
    WHERE status = 'active';
COMMENT ON INDEX uq_project_domains_hostname_active IS '已验证生效的自定义域名全平台唯一，防止未验证 pending_dns 记录恶意抢占他人域名';

CREATE UNIQUE INDEX IF NOT EXISTS uq_project_domains_org_hostname
    ON project_domains (organization_id, hostname);
COMMENT ON INDEX uq_project_domains_org_hostname IS '同一组织内同一域名不可重复登记';

-- ============================================================================
-- 2. 租户复合唯一约束与复合外键：数据库层兜底防跨租户 IDOR 关联
-- ============================================================================
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_projects_org_id') THEN
        ALTER TABLE projects ADD CONSTRAINT uq_projects_org_id UNIQUE (organization_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_project_envs_org_id') THEN
        ALTER TABLE project_environments ADD CONSTRAINT uq_project_envs_org_id UNIQUE (organization_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_requirements_org_id') THEN
        ALTER TABLE requirements ADD CONSTRAINT uq_requirements_org_id UNIQUE (organization_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_deployments_org_id') THEN
        ALTER TABLE deployments ADD CONSTRAINT uq_deployments_org_id UNIQUE (organization_id, id);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'uq_secrets_org_id') THEN
        ALTER TABLE secrets ADD CONSTRAINT uq_secrets_org_id UNIQUE (organization_id, id);
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_repos_org_project') THEN
        ALTER TABLE project_repositories
            ADD CONSTRAINT fk_project_repos_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_resources_org_project') THEN
        ALTER TABLE project_resources
            ADD CONSTRAINT fk_project_resources_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_resources_org_env') THEN
        ALTER TABLE project_resources
            ADD CONSTRAINT fk_project_resources_org_env
            FOREIGN KEY (organization_id, environment_id) REFERENCES project_environments (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_env_vars_org_project') THEN
        ALTER TABLE project_env_vars
            ADD CONSTRAINT fk_project_env_vars_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_env_vars_org_env') THEN
        ALTER TABLE project_env_vars
            ADD CONSTRAINT fk_project_env_vars_org_env
            FOREIGN KEY (organization_id, environment_id) REFERENCES project_environments (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_domains_org_project') THEN
        ALTER TABLE project_domains
            ADD CONSTRAINT fk_project_domains_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_domains_org_env') THEN
        ALTER TABLE project_domains
            ADD CONSTRAINT fk_project_domains_org_env
            FOREIGN KEY (organization_id, environment_id) REFERENCES project_environments (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_deployments_org_project') THEN
        ALTER TABLE deployments
            ADD CONSTRAINT fk_deployments_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_deployments_org_env') THEN
        ALTER TABLE deployments
            ADD CONSTRAINT fk_deployments_org_env
            FOREIGN KEY (organization_id, environment_id) REFERENCES project_environments (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_deployments_org_prev') THEN
        ALTER TABLE deployments
            ADD CONSTRAINT fk_deployments_org_prev
            FOREIGN KEY (organization_id, previous_deployment_id) REFERENCES deployments (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_mcp_servers_org_project') THEN
        ALTER TABLE mcp_servers
            ADD CONSTRAINT fk_mcp_servers_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_projects_org_git_secret') THEN
        ALTER TABLE projects
            ADD CONSTRAINT fk_projects_org_git_secret
            FOREIGN KEY (organization_id, git_secret_id) REFERENCES secrets (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_styles_org_project') THEN
        ALTER TABLE project_styles
            ADD CONSTRAINT fk_project_styles_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_req_attachments_org_req') THEN
        ALTER TABLE requirement_attachments
            ADD CONSTRAINT fk_req_attachments_org_req
            FOREIGN KEY (organization_id, requirement_id) REFERENCES requirements (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_preview_annotations_org_req') THEN
        ALTER TABLE preview_annotations
            ADD CONSTRAINT fk_preview_annotations_org_req
            FOREIGN KEY (organization_id, requirement_id) REFERENCES requirements (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_preview_share_links_org_project') THEN
        ALTER TABLE preview_share_links
            ADD CONSTRAINT fk_preview_share_links_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_project_exports_org_project') THEN
        ALTER TABLE project_exports
            ADD CONSTRAINT fk_project_exports_org_project
            FOREIGN KEY (organization_id, project_id) REFERENCES projects (organization_id, id) NOT VALID;
    END IF;
END $$;

-- ============================================================================
-- 3. job_logs 补充 organization_id 列并回填
-- ============================================================================
ALTER TABLE job_logs
    ADD COLUMN IF NOT EXISTS organization_id UUID REFERENCES organizations(id);

UPDATE job_logs jl
SET organization_id = j.organization_id
FROM jobs j
WHERE jl.job_id = j.id
  AND jl.organization_id IS NULL;

CREATE INDEX IF NOT EXISTS idx_job_logs_org_job ON job_logs (organization_id, job_id, id);
COMMENT ON COLUMN job_logs.organization_id IS '任务所属多租户组织 ID，用于日志表租户隔离与 RLS 校验';

-- ============================================================================
-- 4. 站内通知按用户独立已读表
-- ============================================================================
CREATE TABLE IF NOT EXISTS notification_reads (
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    notification_id UUID NOT NULL REFERENCES notifications(id) ON DELETE CASCADE,
    read_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, notification_id)
);
CREATE INDEX IF NOT EXISTS idx_notification_reads_org_user ON notification_reads (organization_id, user_id);
COMMENT ON TABLE notification_reads IS '用户级站内通知已读回执表：避免组织内任一成员标为已读影响其他成员的未读状态';
COMMENT ON COLUMN notification_reads.organization_id IS '通知所属组织 ID';
COMMENT ON COLUMN notification_reads.user_id IS '已读该通知的用户 ID';
COMMENT ON COLUMN notification_reads.notification_id IS '关联的站内通知 ID';

-- ============================================================================
-- 5. 组织级 RBAC 权限覆写表（未配置时继承平台默认 role_permissions）
-- ============================================================================
CREATE TABLE IF NOT EXISTS org_role_permissions (
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    role_code TEXT NOT NULL REFERENCES authz_roles(code) ON DELETE CASCADE,
    permission_code TEXT NOT NULL REFERENCES authz_permissions(code) ON DELETE CASCADE,
    updated_by UUID REFERENCES users(id) ON DELETE SET NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (organization_id, role_code, permission_code)
);
CREATE INDEX IF NOT EXISTS idx_org_role_permissions_org ON org_role_permissions (organization_id);
COMMENT ON TABLE org_role_permissions IS '组织级自定义角色权限覆写表；某组织存在记录时覆盖平台默认角色权限矩阵';
COMMENT ON COLUMN org_role_permissions.organization_id IS '目标多租户组织 ID';
COMMENT ON COLUMN org_role_permissions.role_code IS '角色编码（owner / admin / member）';
COMMENT ON COLUMN org_role_permissions.permission_code IS '直接授予该组织对应角色的权限点编码';

-- ============================================================================
-- 6. 平台级租户资源与 Token 配额字段（仅平台管理员可调整）
-- ============================================================================
ALTER TABLE organizations
    ADD COLUMN IF NOT EXISTS max_projects INT NOT NULL DEFAULT 0 CHECK (max_projects >= 0),
    ADD COLUMN IF NOT EXISTS daily_token_limit BIGINT NOT NULL DEFAULT 0 CHECK (daily_token_limit >= 0),
    ADD COLUMN IF NOT EXISTS max_active_sandboxes INT NOT NULL DEFAULT 0 CHECK (max_active_sandboxes >= 0);

COMMENT ON COLUMN organizations.max_projects IS '组织最大活跃项目数上限（0 表示不限，仅平台管理员可配置）';
COMMENT ON COLUMN organizations.daily_token_limit IS '组织每日使用平台内置 AI 引擎的 Token 上限（0 表示不限，自有 BYOK 不受此限）';
COMMENT ON COLUMN organizations.max_active_sandboxes IS '组织最大同时活跃/保活沙箱数上限（0 表示不限，仅平台管理员可配置）';

-- ============================================================================
-- 7. 核心多租户表启用 PostgreSQL Row-Level Security (RLS) 隔离策略
-- 说明：当数据库会话设置了 pine.organization_id 时强制按租户过滤；未设置（如平台管理/后台调度）放行。
-- ============================================================================
DO $$
DECLARE
    tbl TEXT;
    pol_name TEXT;
    tenant_tables TEXT[] := ARRAY[
        'projects', 'project_repositories', 'project_environments', 'project_resources',
        'project_deploy_targets', 'project_env_vars', 'project_activities', 'project_styles',
        'project_domains', 'project_exports', 'requirements', 'requirement_runs',
        'requirement_messages', 'requirement_attachments', 'file_changes', 'test_runs',
        'acceptance_reports', 'acceptance_check_items', 'acceptance_artifacts',
        'preview_annotations', 'preview_share_links', 'deployments', 'deployment_events',
        'jobs', 'job_logs', 'secrets', 'org_llm_providers', 'agent_sessions',
        'agent_memories', 'mcp_servers', 'audit_logs', 'notifications',
        'notification_reads', 'notification_channels', 'org_invitations', 'ai_usage_events'
    ];
BEGIN
    FOREACH tbl IN ARRAY tenant_tables LOOP
        IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'public' AND tablename = tbl) THEN
            EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', tbl);
            pol_name := 'pine_tenant_isolation_' || tbl;
            IF NOT EXISTS (
                SELECT 1 FROM pg_policies WHERE schemaname = 'public' AND tablename = tbl AND policyname = pol_name
            ) THEN
                EXECUTE format(
                    'CREATE POLICY %I ON %I USING (COALESCE(current_setting(''pine.organization_id'', true), '''') = '''' OR organization_id::text = current_setting(''pine.organization_id'', true)) WITH CHECK (COALESCE(current_setting(''pine.organization_id'', true), '''') = '''' OR organization_id::text = current_setting(''pine.organization_id'', true))',
                    pol_name, tbl
                );
            END IF;
        END IF;
    END LOOP;
END $$;
