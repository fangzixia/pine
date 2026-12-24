-- 沙箱保活租约表：持久化验收期保活沙箱及截止时间，避免进程重启或多副本部署后保活状态丢失。
CREATE TABLE IF NOT EXISTS sandbox_leases (
    sandbox_id TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL,
    requirement_id TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_sandbox_leases_expires_at ON sandbox_leases (expires_at);

COMMENT ON TABLE sandbox_leases IS '沙箱保活租约表：记录验收期需保留的沙箱及保活截止时间，由 Worker 在启动与 GC 巡检时恢复与清理';
COMMENT ON COLUMN sandbox_leases.sandbox_id IS '沙箱实例 ID（主键）';
COMMENT ON COLUMN sandbox_leases.organization_id IS '沙箱归属组织 ID，用于租户隔离与沙箱回收时清理预览路由';
COMMENT ON COLUMN sandbox_leases.requirement_id IS '触发保活的需求 ID，便于追溯保活来源';
COMMENT ON COLUMN sandbox_leases.expires_at IS '保活截止时间，到期后由 Worker GC 在数据库中删除';
COMMENT ON COLUMN sandbox_leases.created_at IS '租约首次写入时间';
