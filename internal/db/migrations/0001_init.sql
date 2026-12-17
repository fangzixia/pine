-- Matrix 核心多租户数据库初始化迁移（23 张表，仅向前兼容）
-- 主键统一使用应用层生成的时间有序 UUIDv7；金额与额度统一采用 BIGINT (*_micros)。

CREATE TABLE IF NOT EXISTS schema_migrations (
    version TEXT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- ============================================================================
-- A. 身份认证、多租户与统一密钥库（5 张表）
-- ============================================================================

CREATE TABLE IF NOT EXISTS users (
    id UUID PRIMARY KEY,
    email TEXT NOT NULL,
    password_hash TEXT,
    display_name TEXT NOT NULL,
    github_id BIGINT UNIQUE,
    avatar_url TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_users_email_active ON users (email) WHERE deleted_at IS NULL;
COMMENT ON TABLE users IS '平台用户表，支持邮箱密码（Argon2id）与 GitHub OAuth 登录';
COMMENT ON COLUMN users.password_hash IS 'Argon2id 密码哈希（OAuth 用户可为空）';

CREATE TABLE IF NOT EXISTS organizations (
    id UUID PRIMARY KEY,
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    credits_balance_micros BIGINT NOT NULL DEFAULT 0,
    settings JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_organizations_slug_active ON organizations (slug) WHERE deleted_at IS NULL;
COMMENT ON TABLE organizations IS '多租户组织表，所有业务数据的租户隔离边界';
COMMENT ON COLUMN organizations.credits_balance_micros IS '组织当前可用 Credits 余额（单位：微单位，1 Credit = 1,000,000 micros）';
COMMENT ON COLUMN organizations.settings IS '组织级全局运行配置 JSON（并发上限、队列暂停开关、自动修复次数等）';

CREATE TABLE IF NOT EXISTS sessions (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id),
    token_hash BYTEA UNIQUE NOT NULL,
    active_organization_id UUID NOT NULL REFERENCES organizations(id),
    user_agent TEXT,
    ip_address INET,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions (user_id);
COMMENT ON TABLE sessions IS '用户登录会话表，Cookie 持有明文令牌，库内仅存 SHA-256 摘要';

CREATE TABLE IF NOT EXISTS organization_members (
    organization_id UUID NOT NULL REFERENCES organizations(id),
    user_id UUID NOT NULL REFERENCES users(id),
    role TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (organization_id, user_id)
);
COMMENT ON TABLE organization_members IS '组织成员与 RBAC 角色关系表';
COMMENT ON COLUMN organization_members.role IS '组织角色：owner=拥有者，admin=管理员，member=普通成员';

CREATE TABLE IF NOT EXISTS secrets (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID,
    scope TEXT NOT NULL CHECK (scope IN ('org', 'project')),
    kind TEXT NOT NULL CHECK (kind IN ('llm_byok', 'git_credential', 'resource_credential', 'deploy_credential', 'env_secret')),
    name TEXT NOT NULL,
    ciphertext BYTEA NOT NULL,
    nonce BYTEA NOT NULL,
    key_version SMALLINT NOT NULL DEFAULT 1,
    expires_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_secrets_scope_name_active
    ON secrets (organization_id, COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid), kind, name)
    WHERE deleted_at IS NULL;
COMMENT ON TABLE secrets IS 'AES-256-GCM 统一加密密钥保管箱，承载 BYOK、Git 凭据、资源与部署密钥';
COMMENT ON COLUMN secrets.kind IS '密钥类型：llm_byok | git_credential | resource_credential | deploy_credential | env_secret';

-- ============================================================================
-- B. 组织 LLM 配置与幂等用量账本（2 张表）
-- ============================================================================

CREATE TABLE IF NOT EXISTS org_llm_providers (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    provider_type TEXT NOT NULL CHECK (provider_type IN ('openai_compat', 'anthropic', 'gemini')),
    display_name TEXT NOT NULL,
    base_url TEXT NOT NULL DEFAULT '',
    default_model TEXT NOT NULL,
    secret_id UUID NOT NULL REFERENCES secrets(id),
    is_default BOOLEAN NOT NULL DEFAULT FALSE,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
COMMENT ON TABLE org_llm_providers IS '组织级 BYOK 大模型渠道配置表';
COMMENT ON COLUMN org_llm_providers.provider_type IS '协议类型：openai_compat | anthropic | gemini';

CREATE TABLE IF NOT EXISTS usage_ledger (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID,
    requirement_id UUID,
    run_id UUID,
    sandbox_id UUID,
    entry_type TEXT NOT NULL CHECK (entry_type IN ('credit_grant', 'credit_topup', 'llm_usage', 'sandbox_usage', 'adjustment')),
    amount_micros BIGINT NOT NULL,
    balance_after_micros BIGINT NOT NULL,
    is_byok BOOLEAN NOT NULL DEFAULT FALSE,
    provider TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    quantity BIGINT NOT NULL DEFAULT 0,
    unit TEXT NOT NULL CHECK (unit IN ('tokens', 'seconds', 'credits')),
    idempotency_key TEXT UNIQUE NOT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_usage_ledger_org_time ON usage_ledger (organization_id, created_at DESC);
COMMENT ON TABLE usage_ledger IS '不可变幂等用量与 Credits 资金账本（正数入账、负数扣费）';

-- ============================================================================
-- C. 项目、仓库构建、环境与资源配置（6 张表）
-- ============================================================================

CREATE TABLE IF NOT EXISTS projects (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    slug TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    avatar_color TEXT NOT NULL DEFAULT 'indigo',
    tech_stack JSONB NOT NULL DEFAULT '[]'::jsonb,
    repo_provider TEXT NOT NULL DEFAULT 'github' CHECK (repo_provider IN ('github', 'gitlab', 'gitee', 'generic')),
    repo_url TEXT NOT NULL,
    default_branch TEXT NOT NULL DEFAULT 'main',
    branch_prefix TEXT NOT NULL DEFAULT 'matrix/req-',
    repo_auth_type TEXT NOT NULL DEFAULT 'none' CHECK (repo_auth_type IN ('token', 'ssh', 'none')),
    git_secret_id UUID REFERENCES secrets(id),
    last_commit_sha TEXT NOT NULL DEFAULT '',
    last_synced_at TIMESTAMPTZ,
    runtime_image TEXT NOT NULL DEFAULT 'golang:1.27-bookworm',
    install_cmd TEXT NOT NULL DEFAULT '',
    build_cmd TEXT NOT NULL DEFAULT '',
    test_cmd TEXT NOT NULL DEFAULT '',
    e2e_cmd TEXT NOT NULL DEFAULT '',
    start_cmd TEXT NOT NULL DEFAULT '',
    app_port INT NOT NULL DEFAULT 8080,
    health_path TEXT NOT NULL DEFAULT '/api/health',
    dockerfile_mode TEXT NOT NULL DEFAULT 'auto' CHECK (dockerfile_mode IN ('auto', 'repo')),
    coding_guidelines TEXT NOT NULL DEFAULT '',
    agent_mode TEXT NOT NULL DEFAULT 'builtin' CHECK (agent_mode IN ('builtin', 'cli')),
    agent_cli_driver TEXT NOT NULL DEFAULT '',
    llm_provider_id UUID REFERENCES org_llm_providers(id),
    llm_model_override TEXT NOT NULL DEFAULT '',
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_projects_org_slug_active ON projects (organization_id, slug) WHERE deleted_at IS NULL;
COMMENT ON TABLE projects IS '受管 Web 应用项目主表，包含仓库、构建运行契约与 AI 编码规范';

CREATE TABLE IF NOT EXISTS project_environments (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    name TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('preview', 'staging', 'production')),
    url TEXT NOT NULL DEFAULT '',
    port INT NOT NULL DEFAULT 8080,
    replicas INT NOT NULL DEFAULT 1,
    cpu TEXT NOT NULL DEFAULT '1 CPU',
    memory_mb INT NOT NULL DEFAULT 1024,
    status TEXT NOT NULL DEFAULT 'stopped' CHECK (status IN ('running', 'deploying', 'stopped', 'error')),
    current_deployment_id UUID,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_project_envs_name_active ON project_environments (project_id, name) WHERE deleted_at IS NULL;
COMMENT ON TABLE project_environments IS '项目运行环境表（preview / staging / production）';

CREATE TABLE IF NOT EXISTS project_resources (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    environment_id UUID REFERENCES project_environments(id),
    name TEXT NOT NULL,
    resource_type TEXT NOT NULL CHECK (resource_type IN ('database', 'object_storage', 'cache')),
    engine TEXT NOT NULL,
    purpose TEXT NOT NULL DEFAULT '',
    version TEXT NOT NULL DEFAULT '',
    provision_mode TEXT NOT NULL DEFAULT 'sandbox_sidecar' CHECK (provision_mode IN ('sandbox_sidecar', 'external_byo')),
    env_inject_key TEXT NOT NULL,
    migrate_cmd TEXT NOT NULL DEFAULT '',
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    secret_id UUID REFERENCES secrets(id),
    health TEXT NOT NULL DEFAULT 'healthy' CHECK (health IN ('healthy', 'degraded', 'stopped')),
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
COMMENT ON TABLE project_resources IS '项目存储与缓存资源清单（PostgreSQL/Redis/MinIO 等）';

CREATE TABLE IF NOT EXISTS project_deploy_targets (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    environment_id UUID NOT NULL REFERENCES project_environments(id),
    name TEXT NOT NULL,
    provider TEXT NOT NULL CHECK (provider IN ('deployer_bluegreen', 'docker_local', 'docker_ssh')),
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    secret_id UUID REFERENCES secrets(id),
    is_active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
COMMENT ON TABLE project_deploy_targets IS '项目部署目标配置表（仅支持 Blue-Green Deployer / Docker 本地 / Docker SSH）';

CREATE TABLE IF NOT EXISTS project_env_vars (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    environment_id UUID REFERENCES project_environments(id),
    key TEXT NOT NULL,
    is_secret BOOLEAN NOT NULL DEFAULT FALSE,
    plain_value TEXT,
    secret_id UUID REFERENCES secrets(id),
    source_resource_id UUID REFERENCES project_resources(id),
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
COMMENT ON TABLE project_env_vars IS '项目环境变量表，支持密文密钥引用与存储资源自动注入';

CREATE TABLE IF NOT EXISTS project_activities (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    activity_type TEXT NOT NULL,
    summary TEXT NOT NULL,
    ref_id UUID,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_project_activities_proj_time ON project_activities (project_id, created_at DESC);
COMMENT ON TABLE project_activities IS '项目最近活动时间线表';

-- ============================================================================
-- D. 需求看板、多轮开发、变更对比、测试与交互式验收（8 张表）
-- ============================================================================

CREATE TABLE IF NOT EXISTS requirements (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    seq_number INT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    priority TEXT NOT NULL DEFAULT 'P1' CHECK (priority IN ('P0', 'P1', 'P2')),
    status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'planning', 'plan_review', 'developing', 'testing', 'reviewing', 'accepted', 'deploying', 'deployed', 'failed', 'cancelled')),
    branch_name TEXT NOT NULL DEFAULT '',
    base_commit_sha TEXT NOT NULL DEFAULT '',
    pr_number INT,
    pr_url TEXT NOT NULL DEFAULT '',
    plan_markdown TEXT NOT NULL DEFAULT '',
    current_round INT NOT NULL DEFAULT 0,
    agent_mode_override TEXT CHECK (agent_mode_override IN ('builtin', 'cli')),
    active_sandbox_id UUID,
    latest_commit_sha TEXT NOT NULL DEFAULT '',
    accepted_at TIMESTAMPTZ,
    deployed_at TIMESTAMPTZ,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_requirements_proj_seq ON requirements (project_id, seq_number) WHERE deleted_at IS NULL;
COMMENT ON TABLE requirements IS '项目需求表，驱动 6 列看板与研发验收状态机';

CREATE TABLE IF NOT EXISTS requirement_runs (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id),
    sandbox_id UUID,
    round_no INT NOT NULL,
    phase TEXT NOT NULL CHECK (phase IN ('plan', 'develop', 'test', 'refine')),
    instruction TEXT NOT NULL DEFAULT '',
    current_action TEXT NOT NULL DEFAULT '',
    agent_mode TEXT NOT NULL DEFAULT 'builtin' CHECK (agent_mode IN ('builtin', 'cli')),
    llm_provider TEXT NOT NULL DEFAULT '',
    llm_model TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    commit_sha TEXT NOT NULL DEFAULT '',
    tool_calls INT NOT NULL DEFAULT 0,
    additions INT NOT NULL DEFAULT 0,
    deletions INT NOT NULL DEFAULT 0,
    token_input BIGINT NOT NULL DEFAULT 0,
    token_output BIGINT NOT NULL DEFAULT 0,
    cost_micros BIGINT NOT NULL DEFAULT 0,
    summary TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE requirement_runs IS '需求 AI 迭代轮次记录表，保存每轮指令、统计与成本归因';

CREATE TABLE IF NOT EXISTS requirement_messages (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id),
    run_id UUID REFERENCES requirement_runs(id),
    role TEXT NOT NULL CHECK (role IN ('user', 'assistant', 'system', 'tool')),
    kind TEXT NOT NULL CHECK (kind IN ('chat', 'plan', 'feedback', 'tool_call', 'tool_result', 'terminal_log')),
    content TEXT NOT NULL,
    tool_name TEXT NOT NULL DEFAULT '',
    tool_payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE requirement_messages IS '需求多轮对话、计划、驳回反馈与工具流消息表';

CREATE TABLE IF NOT EXISTS file_changes (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    run_id UUID NOT NULL REFERENCES requirement_runs(id),
    path TEXT NOT NULL,
    change_type TEXT NOT NULL CHECK (change_type IN ('added', 'modified', 'deleted')),
    additions INT NOT NULL DEFAULT 0,
    deletions INT NOT NULL DEFAULT 0,
    patch TEXT NOT NULL,
    is_core_path BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE file_changes IS '每轮代码变更明细与统一 Diff 表，is_core_path 标识核心高风险路径';

CREATE TABLE IF NOT EXISTS test_runs (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id),
    run_id UUID NOT NULL REFERENCES requirement_runs(id),
    attempt INT NOT NULL DEFAULT 1,
    status TEXT NOT NULL CHECK (status IN ('running', 'passed', 'failed')),
    passed INT NOT NULL DEFAULT 0,
    failed INT NOT NULL DEFAULT 0,
    total INT NOT NULL DEFAULT 0,
    suites JSONB NOT NULL DEFAULT '[]'::jsonb,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ
);
COMMENT ON TABLE test_runs IS '自动化门禁测试执行记录表';

CREATE TABLE IF NOT EXISTS acceptance_reports (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id),
    run_id UUID NOT NULL REFERENCES requirement_runs(id),
    sandbox_id UUID,
    round_no INT NOT NULL,
    git_commit_sha TEXT NOT NULL DEFAULT '',
    preview_url TEXT NOT NULL DEFAULT '',
    ai_change_summary TEXT NOT NULL DEFAULT '',
    gate_results JSONB NOT NULL DEFAULT '{}'::jsonb,
    decision TEXT NOT NULL DEFAULT 'pending' CHECK (decision IN ('pending', 'approved', 'rejected')),
    reviewer_id UUID REFERENCES users(id),
    review_note TEXT NOT NULL DEFAULT '',
    reviewed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE acceptance_reports IS '每轮验收不可变快照与人工审核结论表';

CREATE TABLE IF NOT EXISTS acceptance_check_items (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id),
    report_id UUID REFERENCES acceptance_reports(id),
    sort_order INT NOT NULL DEFAULT 0,
    title TEXT NOT NULL,
    ai_status TEXT NOT NULL DEFAULT 'pending' CHECK (ai_status IN ('pending', 'doing', 'done')),
    confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    fixed_in_round INT,
    checked_by UUID REFERENCES users(id),
    checked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE acceptance_check_items IS '需求验收标准清单表，支持 AI 自检状态与人工独立勾选确认';

CREATE TABLE IF NOT EXISTS acceptance_artifacts (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    report_id UUID NOT NULL REFERENCES acceptance_reports(id),
    kind TEXT NOT NULL CHECK (kind IN ('screenshot', 'e2e_report', 'console_log', 'build_log')),
    name TEXT NOT NULL,
    route_or_label TEXT NOT NULL DEFAULT '',
    mime_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    storage_path TEXT NOT NULL,
    sha256 TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE acceptance_artifacts IS 'Playwright 截图与测试日志产物索引表';

-- ============================================================================
-- E. 沙箱、蓝绿部署与任务中心（5 张表）
-- ============================================================================

CREATE TABLE IF NOT EXISTS sandboxes (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    environment_id UUID REFERENCES project_environments(id),
    requirement_id UUID REFERENCES requirements(id),
    driver TEXT NOT NULL CHECK (driver IN ('docker', 'local', 'cloud')),
    external_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('creating', 'running', 'idle', 'stopped', 'destroyed', 'failed')),
    internal_endpoint TEXT NOT NULL DEFAULT '',
    preview_host TEXT UNIQUE,
    billed_seconds BIGINT NOT NULL DEFAULT 0,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    started_at TIMESTAMPTZ,
    last_active_at TIMESTAMPTZ,
    stopped_at TIMESTAMPTZ,
    created_by UUID REFERENCES users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE sandboxes IS '隔离开发与预览沙箱实例表';

CREATE TABLE IF NOT EXISTS deployments (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id),
    environment_id UUID NOT NULL REFERENCES project_environments(id),
    deploy_target_id UUID NOT NULL REFERENCES project_deploy_targets(id),
    requirement_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    previous_deployment_id UUID REFERENCES deployments(id),
    commit_sha TEXT NOT NULL,
    version_tag TEXT NOT NULL,
    slot TEXT CHECK (slot IN ('blue', 'green')),
    status TEXT NOT NULL CHECK (status IN ('queued', 'building', 'deploying', 'health_checking', 'active', 'superseded', 'rolled_back', 'failed')),
    steps JSONB NOT NULL DEFAULT '[]'::jsonb,
    duration_ms BIGINT NOT NULL DEFAULT 0,
    health_check_summary JSONB NOT NULL DEFAULT '{}'::jsonb,
    job_id UUID,
    triggered_by UUID REFERENCES users(id),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE deployments IS '部署与自引用回滚链记录表';

CREATE TABLE IF NOT EXISTS deployment_events (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    deployment_id UUID NOT NULL REFERENCES deployments(id),
    stage TEXT NOT NULL,
    level TEXT NOT NULL DEFAULT 'info' CHECK (level IN ('info', 'warn', 'error')),
    message TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE deployment_events IS '部署与蓝绿切流分阶段事件日志表';

CREATE TABLE IF NOT EXISTS jobs (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID REFERENCES projects(id),
    requirement_id UUID REFERENCES requirements(id),
    queue_name TEXT NOT NULL DEFAULT 'default',
    kind TEXT NOT NULL CHECK (kind IN ('develop', 'test', 'preview', 'deploy', 'build')),
    title TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'canceled', 'dead')),
    progress INT NOT NULL DEFAULT 0,
    attempts INT NOT NULL DEFAULT 0,
    max_attempts INT NOT NULL DEFAULT 3,
    run_after TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_by TEXT NOT NULL DEFAULT '',
    lease_expires_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_jobs_poll ON jobs (queue_name, status, run_after) WHERE status = 'queued';
COMMENT ON TABLE jobs IS '基于 PostgreSQL SKIP LOCKED 的异步研发任务队列表';

CREATE TABLE IF NOT EXISTS job_logs (
    id BIGSERIAL PRIMARY KEY,
    job_id UUID NOT NULL REFERENCES jobs(id),
    ts TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    kind TEXT NOT NULL CHECK (kind IN ('ai', 'read', 'search', 'edit', 'create', 'cmd', 'ok', 'err', 'dim')),
    text TEXT NOT NULL,
    meta JSONB NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX IF NOT EXISTS idx_job_logs_job_id ON job_logs (job_id, id);
COMMENT ON TABLE job_logs IS '任务增量实时日志表，供 SSE 推送与游标补拉';
