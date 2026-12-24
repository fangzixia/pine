-- 0010_plan_usage_engines.sql
-- 从 Credits 切换到 Plan + Usage：平台内置多 AI 引擎、引擎价格版本、客户套餐与月度用量计量。
-- 仅向前兼容：保留 usage_ledger / organizations.credits_balance_micros 作为历史账本，不再用于新计费。

CREATE TABLE IF NOT EXISTS ai_engines (
    id UUID PRIMARY KEY,
    code TEXT NOT NULL UNIQUE,
    display_name TEXT NOT NULL,
    tier TEXT NOT NULL DEFAULT 'standard',
    provider_type TEXT NOT NULL CHECK (provider_type IN ('openai_compat', 'anthropic', 'gemini')),
    base_url TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    api_key_env TEXT NOT NULL DEFAULT '',
    capabilities JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE ai_engines IS '平台内置 AI 引擎目录；API Key 通过 api_key_env 指向部署环境变量，不落业务库';
COMMENT ON COLUMN ai_engines.tier IS '对外不暴露的引擎档位：standard=日常任务，enhanced=复杂编码/规划';

CREATE TABLE IF NOT EXISTS engine_price_versions (
    id UUID PRIMARY KEY,
    engine_id UUID NOT NULL REFERENCES ai_engines(id) ON DELETE CASCADE,
    version INT NOT NULL,
    effective_from TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    input_price_micros_per_million BIGINT NOT NULL DEFAULT 0,
    output_price_micros_per_million BIGINT NOT NULL DEFAULT 0,
    cost_input_micros_per_million BIGINT NOT NULL DEFAULT 0,
    cost_output_micros_per_million BIGINT NOT NULL DEFAULT 0,
    currency TEXT NOT NULL DEFAULT 'CNY',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (engine_id, version)
);
CREATE INDEX IF NOT EXISTS idx_engine_price_effective ON engine_price_versions (engine_id, effective_from DESC);
COMMENT ON TABLE engine_price_versions IS '引擎价格版本表：客户售价与平台成本分别记录，用量发生时快照对应版本';

CREATE TABLE IF NOT EXISTS billing_plans (
    code TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    monthly_price_micros BIGINT NOT NULL DEFAULT 0,
    included_usage_micros BIGINT NOT NULL DEFAULT 0,
    max_apps INT NOT NULL DEFAULT 1,
    max_members INT NOT NULL DEFAULT 1,
    max_concurrency INT NOT NULL DEFAULT 1,
    trial_days INT NOT NULL DEFAULT 0,
    features JSONB NOT NULL DEFAULT '[]'::jsonb,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order INT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE billing_plans IS '对客户公开的套餐（Plan）定义：月度价格、包含用量与服务权益';

CREATE TABLE IF NOT EXISTS org_subscriptions (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL UNIQUE REFERENCES organizations(id) ON DELETE CASCADE,
    plan_code TEXT NOT NULL REFERENCES billing_plans(code),
    status TEXT NOT NULL DEFAULT 'trialing' CHECK (status IN ('trialing', 'active', 'past_due', 'canceled')),
    period_start TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    period_end TIMESTAMPTZ NOT NULL,
    auto_overage BOOLEAN NOT NULL DEFAULT FALSE,
    monthly_cap_micros BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
COMMENT ON TABLE org_subscriptions IS '组织当前套餐订阅；默认不允许自动后付，避免非技术用户账单惊吓';
COMMENT ON COLUMN org_subscriptions.monthly_cap_micros IS '自动后付开启时的月度硬上限（微元）；0 表示使用套餐默认保护';

CREATE TABLE IF NOT EXISTS usage_charges (
    id UUID PRIMARY KEY,
    organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    project_id UUID,
    requirement_id UUID,
    job_id UUID,
    engine_code TEXT NOT NULL DEFAULT '',
    engine_id UUID,
    phase TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    token_input BIGINT NOT NULL DEFAULT 0,
    token_output BIGINT NOT NULL DEFAULT 0,
    input_price_micros_per_million BIGINT NOT NULL DEFAULT 0,
    output_price_micros_per_million BIGINT NOT NULL DEFAULT 0,
    amount_micros BIGINT NOT NULL DEFAULT 0,
    platform_cost_micros BIGINT NOT NULL DEFAULT 0,
    idempotency_key TEXT UNIQUE NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_usage_charges_org_time ON usage_charges (organization_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_usage_charges_req ON usage_charges (requirement_id) WHERE requirement_id IS NOT NULL;
COMMENT ON TABLE usage_charges IS 'AI 执行用量计费明细：按调用记录客户售价与平台成本，支持从账单下钻到调用';
COMMENT ON COLUMN usage_charges.amount_micros IS '客户侧用量金额（微元，1 元 = 1,000,000 micros）';
COMMENT ON COLUMN usage_charges.platform_cost_micros IS '平台侧模型成本（微元），用于毛利核算，不向客户展示';

-- 套餐种子：价格、额度为结构示意，正式定价可由运营在库内调整
INSERT INTO billing_plans (code, name, description, monthly_price_micros, included_usage_micros, max_apps, max_members, max_concurrency, trial_days, features, sort_order) VALUES
    ('trial', '体验版', '首次注册或售前试用，含一次完整需求与人工验收体验', 0, 50000000, 1, 2, 1, 30,
     '["核心构建流程","模板起步","人工验收环境","预置分享链接","社区支持"]'::jsonb, 1),
    ('lite', '轻量版', '适合个体经营者、小微团队与单一业务部门', 399000000, 200000000, 3, 3, 2, 0,
     '["完整构建与验收","自定义域名与 HTTPS","月度用量账单","工单支持"]'::jsonb, 2),
    ('team', '团队版', '适合成长型企业与多业务线部门', 1299000000, 800000000, 10, 10, 5, 0,
     '["更高并发","成员角色与预算管理","验收记录归档","优先支持"]'::jsonb, 3),
    ('enterprise', '企业版', '适合中大型企业与受监管行业，按年签合同', 0, 0, 999, 999, 99, 0,
     '["SSO 与审计导出","专属交付与验收顾问","可选私有化或专属引擎","SLA 99.9%","对公转账与专票"]'::jsonb, 4)
ON CONFLICT (code) DO NOTHING;

-- 内置引擎种子：默认协议 OpenAI 兼容；部署时通过环境变量提供 Key，可用 MATRIX_ENGINE_<CODE>_BASE_URL / _MODEL 覆盖地址与模型
INSERT INTO ai_engines (id, code, display_name, tier, provider_type, base_url, model, api_key_env, capabilities, enabled, sort_order) VALUES
    ('01940000-0000-7000-8000-00000000e001', 'standard', '标准引擎', 'standard', 'openai_compat', 'https://api.openai.com/v1', 'gpt-4o-mini', 'MATRIX_ENGINE_STANDARD_API_KEY',
     '["requirement_understanding","code_generation","summarization","structured_output"]'::jsonb, TRUE, 1),
    ('01940000-0000-7000-8000-00000000e002', 'enhanced', '增强引擎', 'enhanced', 'openai_compat', 'https://api.openai.com/v1', 'gpt-4o', 'MATRIX_ENGINE_ENHANCED_API_KEY',
     '["code_generation","complex_planning","long_context","vision"]'::jsonb, TRUE, 2)
ON CONFLICT (code) DO NOTHING;

INSERT INTO engine_price_versions (id, engine_id, version, effective_from, input_price_micros_per_million, output_price_micros_per_million, cost_input_micros_per_million, cost_output_micros_per_million, currency) VALUES
    ('01940000-0000-7000-8000-00000000f001', '01940000-0000-7000-8000-00000000e001', 1, '2026-01-01T00:00:00Z', 1500000, 6000000, 750000, 3000000, 'CNY'),
    ('01940000-0000-7000-8000-00000000f002', '01940000-0000-7000-8000-00000000e002', 1, '2026-01-01T00:00:00Z', 15000000, 60000000, 8000000, 32000000, 'CNY')
ON CONFLICT (engine_id, version) DO NOTHING;

-- 存量组织平滑迁移为团队版一年（历史 Credits 保留只读，不再用于扣费）
INSERT INTO org_subscriptions (id, organization_id, plan_code, status, period_start, period_end, auto_overage, monthly_cap_micros)
SELECT
    md5('sub:' || o.id::text)::uuid,
    o.id,
    'team',
    'active',
    NOW(),
    NOW() + INTERVAL '365 days',
    FALSE,
    0
FROM organizations o
WHERE o.deleted_at IS NULL
ON CONFLICT (organization_id) DO NOTHING;
