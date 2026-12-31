-- 前向迁移：扩展 org_llm_providers 与 ai_engines 的 provider_type 约束，
-- 新增 Codex 订阅（ChatGPT OAuth Responses API，openai_codex）协议支持。

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'org_llm_providers'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%provider_type%'
    LOOP
        EXECUTE format('ALTER TABLE org_llm_providers DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE org_llm_providers
    ADD CONSTRAINT org_llm_providers_provider_type_check
    CHECK (provider_type IN ('openai_compat', 'openai_chat', 'openai_codex', 'anthropic', 'gemini'));

COMMENT ON COLUMN org_llm_providers.provider_type IS '协议类型：openai_compat（Responses API）| openai_chat（Chat Completions API）| openai_codex（Codex 订阅 OAuth）| anthropic | gemini';

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname
        FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        WHERE t.relname = 'ai_engines'
          AND c.contype = 'c'
          AND pg_get_constraintdef(c.oid) LIKE '%provider_type%'
    LOOP
        EXECUTE format('ALTER TABLE ai_engines DROP CONSTRAINT %I', cname);
    END LOOP;
END $$;

ALTER TABLE ai_engines
    ADD CONSTRAINT ai_engines_provider_type_check
    CHECK (provider_type IN ('openai_compat', 'openai_chat', 'openai_codex', 'anthropic', 'gemini'));

COMMENT ON COLUMN ai_engines.provider_type IS '协议类型：openai_compat（Responses API）| openai_chat（Chat Completions API）| openai_codex（Codex 订阅 OAuth）| anthropic | gemini';
