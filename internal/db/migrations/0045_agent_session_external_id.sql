-- 为通用 Agent 会话表补充外部系统引擎会话标识，支撑 Codex / Antigravity / CodeBuddy / Cursor 跨轮次追改与自动修复无缝续跑。
ALTER TABLE agent_sessions
    ADD COLUMN IF NOT EXISTS external_session_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS external_engine TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN agent_sessions.external_session_id IS '外部系统 AI 引擎（Codex/Antigravity/CodeBuddy/Cursor）原生会话或线程标识，用于跨轮次续跑恢复上下文';
COMMENT ON COLUMN agent_sessions.external_engine IS '与 external_session_id 对应的外部系统引擎标识，切换引擎后自动避免误复用不兼容会话 ID';
