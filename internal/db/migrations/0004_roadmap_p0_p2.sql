-- Matrix Roadmap P0–P2 能力前向迁移（仅向前兼容）
-- 覆盖：双轨冷启动、需求多模态附件、可视化预览标注、免登录分享链接、站内与外部通知、
--       项目长期记忆与设计规范、域名与自动 HTTPS、团队邀请、操作审计日志与 MCP 外部工具接入。

ALTER TABLE projects
    ADD COLUMN IF NOT EXISTS managed_mode BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS template_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS detected_summary TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN projects.managed_mode IS '是否为平台零配置全托管模式（true=平台内置仓库与默认运行环境，false=外部 Git 仓库）';
COMMENT ON COLUMN projects.template_id IS '从 0 创建项目时选用的场景模板标识（如 crm / portal / landing / blank）';
COMMENT ON COLUMN projects.detected_summary IS '外部 Git 仓库经 AI 自动探测后生成的架构与核心功能摘要';

ALTER TABLE requirements
    ADD COLUMN IF NOT EXISTS clarified_prd TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS business_summary TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN requirements.clarified_prd IS '经 AI 需求澄清共创生成的结构化 PRD Markdown';
COMMENT ON COLUMN requirements.business_summary IS '面向业务人员的通俗变更解读摘要';

-- 1. 需求多模态附件表（截图、原型图、PRD 文档）
CREATE TABLE IF NOT EXISTS requirement_attachments (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    requirement_id UUID NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    mime_type TEXT NOT NULL DEFAULT 'application/octet-stream',
    kind TEXT NOT NULL DEFAULT 'image',
    size_bytes BIGINT NOT NULL DEFAULT 0,
    content_base64 TEXT NOT NULL DEFAULT '',
    extracted_text TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_req_attachments_org_req ON requirement_attachments (organization_id, requirement_id);
COMMENT ON TABLE requirement_attachments IS '需求多模态附件表（存储参考截图、原型图与 PRD 文档上下文）';
COMMENT ON COLUMN requirement_attachments.kind IS '附件类型：image | mockup | prd | doc';

-- 2. 预览页面可视化元素标注表
CREATE TABLE IF NOT EXISTS preview_annotations (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    requirement_id UUID NOT NULL REFERENCES requirements(id) ON DELETE CASCADE,
    selector TEXT NOT NULL DEFAULT '',
    element_label TEXT NOT NULL DEFAULT '',
    page_url TEXT NOT NULL DEFAULT '',
    pos_x DOUBLE PRECISION NOT NULL DEFAULT 0,
    pos_y DOUBLE PRECISION NOT NULL DEFAULT 0,
    comment TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'open',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_preview_annotations_org_req ON preview_annotations (organization_id, requirement_id);
COMMENT ON TABLE preview_annotations IS '预览页面点选/圈选标注表，记录业务人员直接在预览界面提交的视觉修改意见';
COMMENT ON COLUMN preview_annotations.status IS '标注处理状态：open（待处理）| applied（已提交给 AI）| resolved（已解决）';

-- 3. 免登录外部预览分享链接表
CREATE TABLE IF NOT EXISTS preview_share_links (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    requirement_id UUID REFERENCES requirements(id) ON DELETE CASCADE,
    sandbox_id TEXT NOT NULL DEFAULT '',
    token TEXT NOT NULL UNIQUE,
    label TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_preview_share_links_org_proj ON preview_share_links (organization_id, project_id);
COMMENT ON TABLE preview_share_links IS '免登录外部只读预览分享链接表，支持带有效期的令牌访问';

-- 4. 站内异步通知表
CREATE TABLE IF NOT EXISTS notifications (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    user_id UUID REFERENCES users(id) ON DELETE SET NULL,
    kind TEXT NOT NULL DEFAULT 'system',
    title TEXT NOT NULL,
    body TEXT NOT NULL DEFAULT '',
    ref_type TEXT NOT NULL DEFAULT '',
    ref_id TEXT NOT NULL DEFAULT '',
    is_read BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_notifications_org_created ON notifications (organization_id, created_at DESC);
COMMENT ON TABLE notifications IS '组织级站内异步通知消息表';
COMMENT ON COLUMN notifications.kind IS '通知类型：ai_waiting | review_ready | deploy_succeeded | deploy_failed | system';

-- 5. 外部通知渠道配置表（飞书/钉钉/企微/Slack/Webhook）
CREATE TABLE IF NOT EXISTS notification_channels (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    channel_type TEXT NOT NULL,
    name TEXT NOT NULL,
    webhook_url TEXT NOT NULL,
    events JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_notification_channels_org ON notification_channels (organization_id);
COMMENT ON TABLE notification_channels IS '外部消息推送渠道表（支持飞书、钉钉、企业微信、Slack 与自定义 Webhook）';
COMMENT ON COLUMN notification_channels.channel_type IS '渠道类型：feishu | dingtalk | wecom | slack | webhook';

-- 6. 项目级长期记忆与设计规范资产表
CREATE TABLE IF NOT EXISTS project_memories (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    category TEXT NOT NULL DEFAULT 'business_rule',
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    pinned BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_project_memories_org_proj ON project_memories (organization_id, project_id);
COMMENT ON TABLE project_memories IS '项目级长期记忆与设计规范资产表，自动注入 Agent 上下文防止多轮需求风格与规则漂移';
COMMENT ON COLUMN project_memories.category IS '记忆分类：design_system | business_rule | architecture | decision';

-- 7. 项目自定义域名与自动 HTTPS 配置表
CREATE TABLE IF NOT EXISTS project_domains (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    environment_id UUID REFERENCES project_environments(id) ON DELETE SET NULL,
    hostname TEXT NOT NULL,
    tls_mode TEXT NOT NULL DEFAULT 'auto_https',
    status TEXT NOT NULL DEFAULT 'active',
    target_upstream TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_project_domains_hostname ON project_domains (hostname);
CREATE INDEX IF NOT EXISTS idx_project_domains_org_proj ON project_domains (organization_id, project_id);
COMMENT ON TABLE project_domains IS '项目子域名/自定义域名与自动 HTTPS 托管配置表';
COMMENT ON COLUMN project_domains.tls_mode IS '证书模式：auto_https | manual | http';

-- 8. 组织成员邀请表
CREATE TABLE IF NOT EXISTS org_invitations (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    email TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'member',
    invite_code TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'pending',
    invited_by TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_org_invitations_org ON org_invitations (organization_id);
COMMENT ON TABLE org_invitations IS '多租户组织成员邀请记录表';
COMMENT ON COLUMN org_invitations.status IS '邀请状态：pending | accepted | revoked';

-- 9. 组织操作审计日志表
CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    actor_user_id TEXT NOT NULL DEFAULT '',
    actor_email TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    resource_type TEXT NOT NULL DEFAULT '',
    resource_id TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_org_created ON audit_logs (organization_id, created_at DESC);
COMMENT ON TABLE audit_logs IS '组织级不可变操作审计日志表，记录发布、回滚、密钥变更、成员权限与配置修改';

-- 10. MCP 外部上下文与工具服务器配置表
CREATE TABLE IF NOT EXISTS mcp_servers (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id),
    project_id UUID REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    transport TEXT NOT NULL DEFAULT 'http_jsonrpc',
    endpoint_url TEXT NOT NULL,
    auth_header TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    cached_tools JSONB NOT NULL DEFAULT '[]'::jsonb,
    last_checked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_mcp_servers_org ON mcp_servers (organization_id);
COMMENT ON TABLE mcp_servers IS 'MCP（Model Context Protocol）外部工具与数据源连接配置表';
COMMENT ON COLUMN mcp_servers.transport IS '传输协议：http_jsonrpc | sse';
