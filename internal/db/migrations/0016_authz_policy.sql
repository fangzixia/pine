-- 0016 可配置 RBAC 权限目录、角色直接授权、策略版本与修订快照。
-- 权限目录由代码声明并同步到 authz_permissions；role_permissions 仅存“直接授予”，
-- 生效权限按 authz_roles.parent_code 继承（owner -> admin -> member）。

CREATE TABLE IF NOT EXISTS authz_permissions (
    code TEXT PRIMARY KEY,
    module TEXT NOT NULL,
    label TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    risk TEXT NOT NULL DEFAULT 'normal' CHECK (risk IN ('normal', 'high')),
    lock_owner BOOLEAN NOT NULL DEFAULT FALSE,
    sort_order INT NOT NULL DEFAULT 0
);
COMMENT ON TABLE authz_permissions IS '权限点目录：由代码声明并启动同步，管理端仅能授予目录内权限';

CREATE TABLE IF NOT EXISTS authz_roles (
    code TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    rank INT NOT NULL,
    parent_code TEXT REFERENCES authz_roles(code),
    is_system BOOLEAN NOT NULL DEFAULT TRUE
);
COMMENT ON TABLE authz_roles IS '系统内置组织角色：owner / admin / member，层级由 parent_code 定义';

INSERT INTO authz_roles (code, name, description, rank, parent_code, is_system) VALUES
    ('member', '成员', '基础协作与验收', 1, NULL, TRUE),
    ('admin', '管理员', '日常运营，继承成员权限', 2, 'member', TRUE),
    ('owner', '所有者', '最终责任人，含锁定核心权限', 3, 'admin', TRUE)
ON CONFLICT (code) DO NOTHING;

CREATE TABLE IF NOT EXISTS role_permissions (
    role_code TEXT NOT NULL REFERENCES authz_roles(code) ON DELETE CASCADE,
    permission_code TEXT NOT NULL REFERENCES authz_permissions(code) ON DELETE CASCADE,
    updated_by UUID REFERENCES users(id),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (role_code, permission_code)
);
COMMENT ON TABLE role_permissions IS '角色直接授予的权限点；生效权限还需叠加父角色继承';

CREATE TABLE IF NOT EXISTS authz_meta (
    id SMALLINT PRIMARY KEY DEFAULT 1,
    version INT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO authz_meta (id, version) VALUES (1, 1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS authz_policy_revisions (
    id UUID PRIMARY KEY,
    version INT NOT NULL,
    snapshot JSONB NOT NULL,
    reason TEXT NOT NULL,
    actor_user_id UUID REFERENCES users(id),
    actor_email TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_authz_revisions_created ON authz_policy_revisions (created_at DESC);
COMMENT ON TABLE authz_policy_revisions IS '权限策略修订快照，用于变更追溯与回滚';
