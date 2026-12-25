-- 允许 projects.repo_provider 存储平台托管仓库（managed）与 Gitea（gitea）。
ALTER TABLE projects
    DROP CONSTRAINT IF EXISTS projects_repo_provider_check;

ALTER TABLE projects
    ADD CONSTRAINT projects_repo_provider_check
    CHECK (repo_provider IN ('managed', 'github', 'gitlab', 'gitee', 'gitea', 'generic'));

COMMENT ON COLUMN projects.repo_provider IS '源码托管平台（managed=平台托管仓库，github/gitlab/gitee/gitea/generic=外部仓库）';
