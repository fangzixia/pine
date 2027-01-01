-- 前向迁移：为组织自有模型渠道 org_llm_providers 增加内置联网搜索开关 enable_web_search。
-- 对存量官方直连且在售主流支持的渠道自动回填启用，老旧模型、本地模型与第三方代理默认关闭。

ALTER TABLE org_llm_providers
    ADD COLUMN IF NOT EXISTS enable_web_search BOOLEAN NOT NULL DEFAULT FALSE;

COMMENT ON COLUMN org_llm_providers.enable_web_search IS '是否开启模型服务端内置联网搜索工具（按厂商协议定制兼容，支持手动覆盖与运行时自动降级）';

UPDATE org_llm_providers
SET enable_web_search = TRUE
WHERE deleted_at IS NULL
  AND COALESCE(base_url, '') !~* '://(localhost|127\.0\.0\.1|\[::1\]|host\.docker\.internal)(:|/|$)'
  AND (
    -- OpenAI 官方 Responses API 主力模型
    (
        provider_type = 'openai_compat'
        AND (COALESCE(TRIM(base_url), '') = '' OR base_url ~* 'api\.openai\.com')
        AND default_model ~* '^(gpt-6|gpt-5|gpt-4\.1|gpt-4o|o3($|-)|o4-mini)'
    )
    OR
    -- DeepSeek 官方直连在售主力模型（Responses API / Chat Completions 均支持 deepseek_web_search + deepseek_read_url）
    (
        provider_type IN ('openai_compat', 'openai_chat')
        AND base_url ~* 'api\.deepseek\.com'
        AND default_model ~* '^(deepseek-flash|deepseek-v4-pro|deepseek-chat|deepseek-reasoner)'
    )
    OR
    -- Anthropic 官方 Claude 4 / 5 系列
    (
        provider_type = 'anthropic'
        AND (COALESCE(TRIM(base_url), '') = '' OR base_url ~* 'api\.anthropic\.com')
        AND default_model ~* '^claude-.*-(4|5)($|[.-])'
    )
    OR
    -- Google Gemini 官方 3.x / 4.x 系列（支持 google_search 与自定义函数工具混用）
    (
        provider_type = 'gemini'
        AND (COALESCE(TRIM(base_url), '') = '' OR base_url ~* 'generativelanguage\.googleapis\.com')
        AND default_model ~* '^gemini-(3|4)($|[.-])'
    )
    OR
    -- 通义千问 DashScope 官方主力模型
    (
        provider_type = 'openai_chat'
        AND base_url ~* 'dashscope[^/]*\.aliyuncs\.com'
        AND default_model ~* '^(qwen4|qwen3\.[5-9]|qwen-deep-research|qwen-max|qwen-plus|qwen-flash|qwen-coder-plus)'
        AND default_model !~* '(omni|vl|audio)'
    )
    OR
    -- 智谱 GLM 官方 GLM-4.5+ / GLM-5 非纯视觉主力模型
    (
        provider_type = 'openai_chat'
        AND base_url ~* '(open\.bigmodel\.cn|api\.z\.ai)'
        AND default_model ~* '^(glm-5($|[.-])|glm-4\.[5-9]|glm-4-plus)'
        AND default_model !~* '^glm-[0-9]+v'
    )
    OR
    -- Kimi / Moonshot 官方 K2 / K3 系列
    (
        provider_type = 'openai_chat'
        AND base_url ~* 'api\.moonshot\.(cn|ai)'
        AND default_model ~* '^kimi-k[23]'
    )
  );
