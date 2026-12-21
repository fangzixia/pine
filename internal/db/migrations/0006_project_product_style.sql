-- Matrix 项目产品风格与企业级 UI 设计系统前向迁移（仅向前兼容）

CREATE TABLE IF NOT EXISTS project_styles (
    project_id UUID PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    preset_id TEXT NOT NULL DEFAULT 'enterprise_clean',
    brand_color TEXT NOT NULL DEFAULT '#2563EB',
    density TEXT NOT NULL DEFAULT 'balanced',
    preference_note TEXT NOT NULL DEFAULT '',
    reference_images JSONB NOT NULL DEFAULT '[]'::jsonb,
    source_project_id UUID REFERENCES projects(id) ON DELETE SET NULL,
    style_summary TEXT NOT NULL DEFAULT '',
    compiled_spec_md TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_project_styles_org ON project_styles(organization_id);

COMMENT ON TABLE project_styles IS '项目级产品风格与企业级 UI 设计规范（面向业务用户的极简选择与底层 AI 编译后的工程契约）';
COMMENT ON COLUMN project_styles.project_id IS '所属项目 ID';
COMMENT ON COLUMN project_styles.organization_id IS '所属多租户组织 ID';
COMMENT ON COLUMN project_styles.preset_id IS '选用的企业级风格样板 ID（enterprise_clean / modern_workspace / pro_analytics_dark / custom）';
COMMENT ON COLUMN project_styles.brand_color IS '企业品牌主色十六进制色值';
COMMENT ON COLUMN project_styles.density IS '页面信息松紧度（compact 紧凑高效 / balanced 标准均衡 / spacious 清爽舒展）';
COMMENT ON COLUMN project_styles.preference_note IS '业务用户使用自然语言填写的界面偏好与微调要求';
COMMENT ON COLUMN project_styles.reference_images IS '用户上传的参考截图与视觉提取摘要 JSON 数组';
COMMENT ON COLUMN project_styles.source_project_id IS '从同组织其他项目复制风格时的来源项目 ID';
COMMENT ON COLUMN project_styles.style_summary IS '面向非技术用户的业务化风格名片摘要';
COMMENT ON COLUMN project_styles.compiled_spec_md IS '由 AI 编译生成的 4 层企业级 UI 工程设计规范 Markdown（自动同步至项目根目录 design-system.md）';
COMMENT ON COLUMN project_styles.updated_at IS '最近更新时间';
