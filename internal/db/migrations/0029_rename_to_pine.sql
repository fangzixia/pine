-- Pine 品牌重命名（Matrix -> Pine）前向迁移：更新默认分支前缀、内置引擎密钥环境变量名、审计触发器函数与字段注释。

-- 1. 项目默认需求分支前缀：matrix/req- -> pine/req-
ALTER TABLE projects
    ALTER COLUMN branch_prefix SET DEFAULT 'pine/req-';

UPDATE projects
SET branch_prefix = 'pine/req-'
WHERE branch_prefix = 'matrix/req-';

-- 2. 内置 AI 引擎种子密钥环境变量：MATRIX_ENGINE_* -> PINE_ENGINE_*
UPDATE ai_engines
SET api_key_env = 'PINE_ENGINE_' || substr(api_key_env, length('MATRIX_ENGINE_') + 1)
WHERE api_key_env LIKE 'MATRIX_ENGINE_%';

-- 3. 域名归属校验字段注释更新
COMMENT ON COLUMN project_domains.verification_token IS '域名归属验证令牌：需在 _pine-verify.<hostname> 添加 TXT 记录 pine-verify=<token>';

-- 4. 不可变审计日志触发器函数重命名为 pine_*
CREATE OR REPLACE FUNCTION pine_audit_logs_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'audit_logs 为不可变审计表，禁止 % 操作', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_logs_immutable ON audit_logs;
CREATE TRIGGER trg_audit_logs_immutable
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION pine_audit_logs_immutable();

DROP FUNCTION IF EXISTS matrix_audit_logs_immutable();

CREATE OR REPLACE FUNCTION pine_platform_audit_logs_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'platform_audit_logs 为不可变审计表，禁止 % 操作', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_platform_audit_logs_immutable ON platform_audit_logs;
CREATE TRIGGER trg_platform_audit_logs_immutable
    BEFORE UPDATE OR DELETE ON platform_audit_logs
    FOR EACH ROW EXECUTE FUNCTION pine_platform_audit_logs_immutable();

DROP FUNCTION IF EXISTS matrix_platform_audit_logs_immutable();
