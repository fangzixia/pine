-- 0011_service_hardening.sql
-- 套餐验收环境保留期、通知渠道送达状态与审计/需求基线补充字段。

ALTER TABLE billing_plans
    ADD COLUMN IF NOT EXISTS acceptance_retention_days INT NOT NULL DEFAULT 7;
UPDATE billing_plans SET acceptance_retention_days = 3 WHERE code = 'trial';
UPDATE billing_plans SET acceptance_retention_days = 7 WHERE code = 'lite';
UPDATE billing_plans SET acceptance_retention_days = 14 WHERE code = 'team';
UPDATE billing_plans SET acceptance_retention_days = 30 WHERE code = 'enterprise';
COMMENT ON COLUMN billing_plans.acceptance_retention_days IS '人工验收环境最短保活天数：验收期内不得因空闲回收';

ALTER TABLE notification_channels
    ADD COLUMN IF NOT EXISTS last_delivery_status TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_delivery_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS last_delivery_error TEXT NOT NULL DEFAULT '';
COMMENT ON COLUMN notification_channels.last_delivery_status IS '最近一次外部推送结果：succeeded / failed，用于管理员确认渠道是否真实送达';
