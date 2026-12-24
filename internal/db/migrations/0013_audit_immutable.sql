-- 0013 审计日志不可变：禁止对 audit_logs 执行 UPDATE / DELETE，保证操作审计可追溯、不可篡改。
CREATE OR REPLACE FUNCTION matrix_audit_logs_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'audit_logs 为不可变审计表，禁止 % 操作', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_logs_immutable ON audit_logs;
CREATE TRIGGER trg_audit_logs_immutable
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION matrix_audit_logs_immutable();

COMMENT ON TABLE audit_logs IS '不可变操作审计日志：仅允许追加写入，禁止更新与删除';
