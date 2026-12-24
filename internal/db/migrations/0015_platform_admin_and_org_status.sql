-- 0015 平台管理员、组织停用状态与平台级审计日志。
-- 系统管理员属于平台层，与组织内 owner/admin/member 正交；平台审计与组织审计分表存储。

ALTER TABLE users ADD COLUMN platform_role TEXT NOT NULL DEFAULT ''
    CHECK (platform_role IN ('', 'system_admin'));
CREATE INDEX idx_users_platform_role ON users (platform_role) WHERE platform_role <> '';

ALTER TABLE organizations ADD COLUMN status TEXT NOT NULL DEFAULT 'active'
    CHECK (status IN ('active', 'suspended'));
ALTER TABLE organizations ADD COLUMN suspended_reason TEXT NOT NULL DEFAULT '';
COMMENT ON COLUMN organizations.status IS '组织状态：active=正常，suspended=被平台管理员停用';
COMMENT ON COLUMN organizations.suspended_reason IS '平台管理员停用组织时填写的原因';

CREATE TABLE IF NOT EXISTS platform_audit_logs (
    id UUID PRIMARY KEY,
    actor_user_id UUID NOT NULL REFERENCES users(id),
    actor_email TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    target_type TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_platform_audit_created ON platform_audit_logs (created_at DESC);
COMMENT ON TABLE platform_audit_logs IS '平台管理端不可变审计日志：记录组织启停、套餐调整、系统管理员任免与权限矩阵变更';

CREATE OR REPLACE FUNCTION matrix_platform_audit_logs_immutable() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'platform_audit_logs 为不可变审计表，禁止 % 操作', TG_OP;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_platform_audit_logs_immutable ON platform_audit_logs;
CREATE TRIGGER trg_platform_audit_logs_immutable
    BEFORE UPDATE OR DELETE ON platform_audit_logs
    FOR EACH ROW EXECUTE FUNCTION matrix_platform_audit_logs_immutable();
