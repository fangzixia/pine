-- 预览路由持久化表：将反代目标、静态预览目录与托管发布目录从进程内存迁移至 PostgreSQL，重启与多副本仍可解析。
CREATE TABLE IF NOT EXISTS preview_routes (
    route_key TEXT PRIMARY KEY,
    organization_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('target', 'static', 'live')),
    target TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_preview_routes_org ON preview_routes (organization_id);

COMMENT ON TABLE preview_routes IS '预览路由表：保存预览键到实时服务端点或本地静态/托管发布目录的映射，供反向代理在重启与多副本下恢复路由';
COMMENT ON COLUMN preview_routes.route_key IS '预览路由键（需求 ID、沙箱 ID 或平台托管应用键 app:<orgID>:<slug>），全局唯一';
COMMENT ON COLUMN preview_routes.organization_id IS '路由归属组织 ID，用于租户隔离与按组织清理';
COMMENT ON COLUMN preview_routes.kind IS '路由类型：target（实时服务反代端点）/ static（需求静态预览目录）/ live（平台已发布托管应用目录）';
COMMENT ON COLUMN preview_routes.target IS '路由目标：target 为内部服务 URL，static/live 为本地持久化目录绝对路径';
COMMENT ON COLUMN preview_routes.updated_at IS '最近一次注册或更新该路由的时间';
