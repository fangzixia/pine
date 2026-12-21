-- Matrix MCP SDK v2 前向迁移（仅向前兼容）
-- 升级 mcp_servers 表：支持 Streamable HTTP / SSE / Owner 受控 Stdio、AES-256-GCM 密钥库引用以及 Resources 缓存。

ALTER TABLE mcp_servers
    ADD COLUMN IF NOT EXISTS command TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS args JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS secret_id UUID REFERENCES secrets(id) ON DELETE SET NULL,
    ADD COLUMN IF NOT EXISTS cached_resources JSONB NOT NULL DEFAULT '[]'::jsonb;

COMMENT ON COLUMN mcp_servers.command IS 'Stdio 传输模式下的可执行命令（仅限 Owner 配置，如 npx / uvx）';
COMMENT ON COLUMN mcp_servers.args IS 'Stdio 传输模式下的命令行参数数组';
COMMENT ON COLUMN mcp_servers.secret_id IS '指向 secrets 表的 AES-256-GCM 加密凭证 ID（存储认证头或 Stdio 敏感环境变量）';
COMMENT ON COLUMN mcp_servers.cached_resources IS '最近一次探测自动发现的 MCP Resources 元信息列表';
