-- 前向迁移：扩展 secrets.kind 检查约束，纳入系统 AI 引擎托管凭据（engine_codex_creds / engine_antigravity_creds）与 MCP 凭证（mcp_credential）。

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
        'engine_antigravity_creds'
    ));

COMMENT ON COLUMN secrets.kind IS '密钥类型：llm_byok | git_credential | resource_credential | deploy_credential | env_secret | mcp_credential | engine_codex_creds | engine_antigravity_creds';
