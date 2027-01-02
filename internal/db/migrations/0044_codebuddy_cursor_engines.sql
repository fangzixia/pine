-- 前向迁移：将系统 AI 引擎扩展为五引擎平级模型（builtin | codex | antigravity | codebuddy | cursor），
-- 同步扩展 projects.agent_mode、requirements.agent_mode_override、requirement_runs.agent_mode 与 secrets.kind 检查约束。

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'projects'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%agent_mode%'
    LOOP
        EXECUTE format('ALTER TABLE projects DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE projects
    ADD CONSTRAINT projects_agent_mode_check
    CHECK (agent_mode IN ('builtin', 'codex', 'antigravity', 'codebuddy', 'cursor', 'cli'));

COMMENT ON COLUMN projects.agent_mode IS '项目级系统 AI 引擎覆盖：builtin（Pine 内置 Harness）| codex（OpenAI Codex）| antigravity（Google Antigravity）| codebuddy（CodeBuddy Code）| cursor（Cursor）';

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'requirements'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%agent_mode_override%'
    LOOP
        EXECUTE format('ALTER TABLE requirements DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE requirements
    ADD CONSTRAINT requirements_agent_mode_override_check
    CHECK (agent_mode_override IN ('builtin', 'codex', 'antigravity', 'codebuddy', 'cursor', 'cli'));

COMMENT ON COLUMN requirements.agent_mode_override IS '需求级系统 AI 引擎覆盖：builtin | codex | antigravity | codebuddy | cursor';

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'requirement_runs'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%agent_mode%'
    LOOP
        EXECUTE format('ALTER TABLE requirement_runs DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE requirement_runs
    ADD CONSTRAINT requirement_runs_agent_mode_check
    CHECK (agent_mode IN ('builtin', 'codex', 'antigravity', 'codebuddy', 'cursor', 'cli'));

COMMENT ON COLUMN requirement_runs.agent_mode IS '本轮执行使用的系统 AI 引擎：builtin | codex | antigravity | codebuddy | cursor';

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
          AND pg_get_constraintdef(c.oid) LIKE '%kind%'
    LOOP
        EXECUTE format('ALTER TABLE secrets DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE secrets
    ADD CONSTRAINT secrets_kind_check
    CHECK (kind IN (
        'llm_byok',
        'git_credential',
        'resource_credential',
        'deploy_credential',
        'env_secret',
        'mcp_credential',
        'engine_codex_creds',
        'engine_antigravity_creds',
        'engine_codebuddy_creds',
        'engine_cursor_creds'
    ));

COMMENT ON COLUMN secrets.kind IS '密钥类型：llm_byok | git_credential | resource_credential | deploy_credential | env_secret | mcp_credential | engine_codex_creds | engine_antigravity_creds | engine_codebuddy_creds | engine_cursor_creds';
