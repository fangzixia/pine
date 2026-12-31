-- 0039_managed_repo_logical_ref.sql
-- 将平台托管项目的仓库地址统一规范为跨平台逻辑标识 managed://<organization_id>/<slug>，
-- 消除数据库中残留的宿主机操作系统绝对路径（如 C:\ProgramData\Pine\... 或 /var/lib/pine/...），
-- 确保切换 PINE_DATA_DIR 或在宿主机与容器间迁移时托管项目路径始终按当前存储根目录动态解析。

UPDATE projects
SET managed_mode = TRUE,
    repo_provider = 'managed',
    repo_url = 'managed://' || organization_id::text || '/' || slug,
    updated_at = NOW()
WHERE (managed_mode = TRUE OR repo_provider = 'managed')
  AND (
      managed_mode IS DISTINCT FROM TRUE
      OR repo_provider IS DISTINCT FROM 'managed'
      OR repo_url IS DISTINCT FROM ('managed://' || organization_id::text || '/' || slug)
  );

UPDATE project_repositories pr
SET repo_url = 'managed://' || p.organization_id::text || '/' || p.slug,
    updated_at = NOW()
FROM projects p
WHERE pr.project_id = p.id
  AND pr.organization_id = p.organization_id
  AND (p.managed_mode = TRUE OR p.repo_provider = 'managed')
  AND pr.repo_url IS DISTINCT FROM ('managed://' || p.organization_id::text || '/' || p.slug);

COMMENT ON COLUMN project_repositories.repo_url IS 'Git 仓库地址（外部仓库为 HTTPS/SSH URL；平台托管仓库为逻辑标识 managed://<org_id>/<slug>）';
