-- Matrix Harness 效率优化前向迁移（仅向前兼容）
-- 1. ai_usage_events 新增 cached_input_tokens，观测各厂商 Prompt Caching 真实命中率；
-- 2. requirements 新增内部技术交接字段 codebase_handoff（不向业务前端回显），用于 analyze → develop 无缝传递文件、符号与行号定位。

ALTER TABLE ai_usage_events
    ADD COLUMN IF NOT EXISTS cached_input_tokens BIGINT NOT NULL DEFAULT 0;

COMMENT ON COLUMN ai_usage_events.cached_input_tokens IS '本次大模型调用命中 Prompt Cache 的输入 Token 数（用于评估前缀缓存命中率）';

ALTER TABLE requirements
    ADD COLUMN IF NOT EXISTS codebase_handoff TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN requirements.codebase_handoff IS '分析阶段产出的内部代码定位交接摘要（文件路径、符号行号与测试入口，仅内部供编码阶段复用，不对业务界面展示）';
