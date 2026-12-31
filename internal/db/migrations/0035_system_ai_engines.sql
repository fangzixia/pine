-- 前向迁移：将系统 AI 引擎统一升级为三引擎平级模型（builtin | codex | antigravity），
-- 扩展 projects.agent_mode、requirements.agent_mode_override 与 requirement_runs.agent_mode 约束。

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
    CHECK (agent_mode IN ('builtin', 'codex', 'antigravity', 'cli'));

UPDATE projects
SET agent_mode = CASE
    WHEN agent_mode = 'cli' AND agent_cli_driver IN ('codex', 'antigravity') THEN agent_cli_driver
    WHEN agent_mode = 'cli' THEN 'builtin'
    ELSE agent_mode
END
WHERE agent_mode = 'cli';

COMMENT ON COLUMN projects.agent_mode IS '项目级系统 AI 引擎覆盖：builtin（Pine 内置 Harness）| codex（OpenAI Codex）| antigravity（Google Antigravity）';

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
    CHECK (agent_mode_override IN ('builtin', 'codex', 'antigravity', 'cli'));

COMMENT ON COLUMN requirements.agent_mode_override IS '需求级系统 AI 引擎覆盖：builtin | codex | antigravity';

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
    CHECK (agent_mode IN ('builtin', 'codex', 'antigravity', 'cli'));

COMMENT ON COLUMN requirement_runs.agent_mode IS '本轮执行使用的系统 AI 引擎：builtin | codex | antigravity';
