-- 0023_token_stats_only.sql
-- 平台移除全部套餐与计费逻辑，仅保留基于 ai_usage_events 的 AI Token 统计。

DROP TABLE IF EXISTS usage_charges;
DROP TABLE IF EXISTS org_subscriptions;
DROP TABLE IF EXISTS billing_plans;
DROP TABLE IF EXISTS engine_price_versions;
DROP TABLE IF EXISTS usage_ledger;

ALTER TABLE organizations DROP COLUMN IF EXISTS credits_balance_micros;
ALTER TABLE requirement_runs DROP COLUMN IF EXISTS cost_micros;

UPDATE ai_engines SET display_name = '内置引擎（日常任务）' WHERE code = 'standard';
UPDATE ai_engines SET display_name = '内置引擎（复杂任务）' WHERE code = 'enhanced';

COMMENT ON TABLE ai_usage_events IS 'AI 调用 Token 统计明细表（自动归属组织/项目/需求/阶段，支撑组织 Token 汇总与趋势）';
COMMENT ON TABLE ai_engines IS '平台内置 AI 引擎路由目录；API Key 通过 api_key_env 指向部署环境变量，不落业务库';
COMMENT ON TABLE requirement_runs IS '需求 AI 迭代轮次记录表，保存每轮指令与 Token 统计';
COMMENT ON TABLE platform_audit_logs IS '平台管理端不可变审计日志：记录组织启停、系统管理员任免与权限矩阵变更';
