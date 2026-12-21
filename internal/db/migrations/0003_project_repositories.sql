-- Matrix 单项目多仓库（Multi-Repo Workspace）前向迁移（仅向前兼容）
-- 引入独立 project_repositories 子表，所有项目仓库统一按 mount_path 子目录挂载，共享项目级默认分支与 Git 凭据。

CREATE TABLE IF NOT EXISTS project_repositories (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL DEFAULT '',
    repo_url TEXT NOT NULL,
    mount_path TEXT NOT NULL,
    is_primary BOOLEAN NOT NULL DEFAULT FALSE,
    last_commit_sha TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_project_repositories_mount
    ON project_repositories (project_id, mount_path);
CREATE INDEX IF NOT EXISTS idx_project_repositories_org_proj
    ON project_repositories (organization_id, project_id);

COMMENT ON TABLE project_repositories IS '项目多 Git 仓库映射表，每个仓库按 mount_path 作为独立子目录挂载到沙箱与部署工作区';
COMMENT ON COLUMN project_repositories.name IS '仓库展示名称（默认由仓库地址推导）';
COMMENT ON COLUMN project_repositories.repo_url IS 'Git 远程仓库地址（HTTPS / SSH）';
COMMENT ON COLUMN project_repositories.mount_path IS '沙箱与部署工作区内的相对挂载子目录（例如 frontend / backend）';
COMMENT ON COLUMN project_repositories.is_primary IS '是否为主仓库（用于展示与默认入口定位）';
COMMENT ON COLUMN project_repositories.last_commit_sha IS '该仓库最近一次同步或提交的 Commit SHA';

-- 废弃 projects.repo_url 主存储角色（保留列以满足仅向前兼容迁移约束，改为可空默认空串）。
ALTER TABLE projects
    ALTER COLUMN repo_url SET DEFAULT '',
    ALTER COLUMN repo_url DROP NOT NULL;

-- 自动将存量 projects.repo_url 迁移至 project_repositories 子表。
INSERT INTO project_repositories (id, organization_id, project_id, name, repo_url, mount_path, is_primary, last_commit_sha)
SELECT
    p.id,
    p.organization_id,
    p.id,
    COALESCE(NULLIF(regexp_replace(regexp_replace(TRIM(BOTH '/' FROM p.repo_url), '^.*/', ''), '\.git$', ''), ''), p.slug),
    p.repo_url,
    COALESCE(NULLIF(regexp_replace(regexp_replace(TRIM(BOTH '/' FROM p.repo_url), '^.*/', ''), '\.git$', ''), ''), p.slug),
    TRUE,
    p.last_commit_sha
FROM projects p
WHERE COALESCE(TRIM(p.repo_url), '') <> ''
  AND NOT EXISTS (
      SELECT 1 FROM project_repositories r WHERE r.project_id = p.id
  )
ON CONFLICT (project_id, mount_path) DO NOTHING;
