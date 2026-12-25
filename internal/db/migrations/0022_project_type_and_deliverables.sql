-- 0022_project_type_and_deliverables.sql
-- 1) 项目类型必须显式声明为 web / backend / desktop / cli，取消 general 兜底类型与默认值；
--    历史 general 项目按原内置起步工程（命令行脚本工具）归为 cli，避免存量数据违反新约束。
-- 2) 验收产物表新增 deliverable 类型，承载 CLI / 桌面端可直接下载的构建产物。

UPDATE projects SET project_type = 'backend' WHERE project_type IN ('api', 'service');

UPDATE projects SET project_type = 'cli'
WHERE project_type IS NULL OR project_type NOT IN ('web', 'backend', 'desktop', 'cli');

ALTER TABLE projects ALTER COLUMN project_type DROP DEFAULT;

ALTER TABLE projects DROP CONSTRAINT IF EXISTS projects_project_type_check;
ALTER TABLE projects ADD CONSTRAINT projects_project_type_check
    CHECK (project_type IN ('web', 'backend', 'desktop', 'cli'));

COMMENT ON COLUMN projects.project_type IS '项目形态（必填）：web/backend/desktop/cli，决定验收通道与部署交付方式';

ALTER TABLE acceptance_artifacts DROP CONSTRAINT IF EXISTS acceptance_artifacts_kind_check;
ALTER TABLE acceptance_artifacts ADD CONSTRAINT acceptance_artifacts_kind_check
    CHECK (kind IN ('screenshot', 'e2e_report', 'console_log', 'build_log', 'deliverable'));

COMMENT ON COLUMN acceptance_artifacts.kind IS '产物类型：screenshot/e2e_report/console_log/build_log/deliverable（CLI 与桌面端可下载构建产物）';
COMMENT ON TABLE acceptance_artifacts IS '验收产物索引表：截图、日志与 CLI/桌面端可下载构建产物';
