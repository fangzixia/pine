-- 0037_server_resource_monitor.sql
-- 系统管理员服务器与容器资源监控：历史指标采样、资源告警规则（Webhook 密文存储）与告警事件表。

CREATE TABLE IF NOT EXISTS server_metric_samples (
    id                     BIGSERIAL PRIMARY KEY,
    collected_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    cpu_percent            DOUBLE PRECISION NOT NULL DEFAULT 0,
    memory_used_bytes      BIGINT NOT NULL DEFAULT 0,
    memory_total_bytes     BIGINT NOT NULL DEFAULT 0,
    memory_percent         DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_used_bytes        BIGINT NOT NULL DEFAULT 0,
    disk_total_bytes       BIGINT NOT NULL DEFAULT 0,
    disk_percent           DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_1                 DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_5                 DOUBLE PRECISION NOT NULL DEFAULT 0,
    load_15                DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_rx_bytes_per_sec   DOUBLE PRECISION NOT NULL DEFAULT 0,
    net_tx_bytes_per_sec   DOUBLE PRECISION NOT NULL DEFAULT 0,
    containers_running     INTEGER NOT NULL DEFAULT 0,
    containers_total       INTEGER NOT NULL DEFAULT 0,
    sandboxes_running      INTEGER NOT NULL DEFAULT 0,
    go_goroutines          INTEGER NOT NULL DEFAULT 0,
    go_heap_bytes          BIGINT NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_server_metric_samples_collected_at
    ON server_metric_samples (collected_at DESC);

COMMENT ON TABLE server_metric_samples IS '宿主机与容器资源定时采样时序表（用于管理员控制台历史趋势曲线）';
COMMENT ON COLUMN server_metric_samples.collected_at IS '采样时间';
COMMENT ON COLUMN server_metric_samples.cpu_percent IS '宿主机 CPU 总利用率百分比（0-100）';
COMMENT ON COLUMN server_metric_samples.memory_used_bytes IS '宿主机已用内存字节数';
COMMENT ON COLUMN server_metric_samples.memory_total_bytes IS '宿主机总内存字节数';
COMMENT ON COLUMN server_metric_samples.memory_percent IS '宿主机内存使用率百分比（0-100）';
COMMENT ON COLUMN server_metric_samples.disk_used_bytes IS '宿主机数据根分区已用磁盘字节数';
COMMENT ON COLUMN server_metric_samples.disk_total_bytes IS '宿主机数据根分区总磁盘字节数';
COMMENT ON COLUMN server_metric_samples.disk_percent IS '宿主机数据根分区磁盘使用率百分比（0-100）';
COMMENT ON COLUMN server_metric_samples.load_1 IS '1 分钟系统平均负载';
COMMENT ON COLUMN server_metric_samples.load_5 IS '5 分钟系统平均负载';
COMMENT ON COLUMN server_metric_samples.load_15 IS '15 分钟系统平均负载';
COMMENT ON COLUMN server_metric_samples.net_rx_bytes_per_sec IS '宿主机网卡入站速率（字节/秒）';
COMMENT ON COLUMN server_metric_samples.net_tx_bytes_per_sec IS '宿主机网卡出站速率（字节/秒）';
COMMENT ON COLUMN server_metric_samples.containers_running IS '运行中 Docker 容器总数';
COMMENT ON COLUMN server_metric_samples.containers_total IS 'Docker 容器总数（含已停止）';
COMMENT ON COLUMN server_metric_samples.sandboxes_running IS '运行中 AI 研发沙箱容器数';
COMMENT ON COLUMN server_metric_samples.go_goroutines IS '控制面进程当前 Goroutine 数量';
COMMENT ON COLUMN server_metric_samples.go_heap_bytes IS '控制面进程堆内存占用字节数';

CREATE TABLE IF NOT EXISTS server_alert_rules (
    id                 UUID PRIMARY KEY,
    name               TEXT NOT NULL,
    metric             TEXT NOT NULL CHECK (metric IN ('cpu_percent', 'memory_percent', 'disk_percent', 'sandboxes_running', 'containers_running')),
    threshold          DOUBLE PRECISION NOT NULL CHECK (threshold >= 0),
    duration_seconds   INTEGER NOT NULL DEFAULT 60 CHECK (duration_seconds >= 0),
    severity           TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('warning', 'critical')),
    enabled            BOOLEAN NOT NULL DEFAULT TRUE,
    notify_email       BOOLEAN NOT NULL DEFAULT TRUE,
    webhook_ciphertext BYTEA,
    webhook_nonce      BYTEA,
    webhook_masked     TEXT NOT NULL DEFAULT '',
    cooldown_minutes   INTEGER NOT NULL DEFAULT 15 CHECK (cooldown_minutes >= 1),
    updated_by         UUID REFERENCES users(id) ON DELETE SET NULL,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMENT ON TABLE server_alert_rules IS '平台级服务器资源告警规则表（仅系统管理员可维护）';
COMMENT ON COLUMN server_alert_rules.name IS '告警规则名称';
COMMENT ON COLUMN server_alert_rules.metric IS '监控指标键（cpu_percent / memory_percent / disk_percent / sandboxes_running / containers_running）';
COMMENT ON COLUMN server_alert_rules.threshold IS '触发阈值';
COMMENT ON COLUMN server_alert_rules.duration_seconds IS '连续超阈值持续时长（秒）';
COMMENT ON COLUMN server_alert_rules.severity IS '告警级别（warning / critical）';
COMMENT ON COLUMN server_alert_rules.enabled IS '是否启用该规则';
COMMENT ON COLUMN server_alert_rules.notify_email IS '触发或恢复时是否向系统管理员发送邮件';
COMMENT ON COLUMN server_alert_rules.webhook_ciphertext IS '可选告警 Webhook 地址的 AES-256-GCM 密文';
COMMENT ON COLUMN server_alert_rules.webhook_nonce IS '告警 Webhook 密文对应的加密随机数';
COMMENT ON COLUMN server_alert_rules.webhook_masked IS '告警 Webhook 的脱敏展示地址（不暴露令牌参数）';
COMMENT ON COLUMN server_alert_rules.cooldown_minutes IS '告警重复通知冷却时长（分钟）';

CREATE TABLE IF NOT EXISTS server_alert_events (
    id            UUID PRIMARY KEY,
    rule_id       UUID REFERENCES server_alert_rules(id) ON DELETE SET NULL,
    rule_name     TEXT NOT NULL,
    metric        TEXT NOT NULL,
    severity      TEXT NOT NULL DEFAULT 'warning' CHECK (severity IN ('warning', 'critical')),
    status        TEXT NOT NULL DEFAULT 'firing' CHECK (status IN ('firing', 'resolved')),
    current_value DOUBLE PRECISION NOT NULL DEFAULT 0,
    threshold     DOUBLE PRECISION NOT NULL DEFAULT 0,
    summary       TEXT NOT NULL,
    fired_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at   TIMESTAMPTZ,
    notified_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_server_alert_events_status_fired
    ON server_alert_events (status, fired_at DESC);

CREATE INDEX IF NOT EXISTS idx_server_alert_events_rule_status
    ON server_alert_events (rule_id, status);

COMMENT ON TABLE server_alert_events IS '平台服务器资源告警触发与恢复事件历史表';
COMMENT ON COLUMN server_alert_events.rule_id IS '关联告警规则 ID';
COMMENT ON COLUMN server_alert_events.rule_name IS '触发时规则名称快照';
COMMENT ON COLUMN server_alert_events.metric IS '触发的监控指标键';
COMMENT ON COLUMN server_alert_events.severity IS '告警级别（warning / critical）';
COMMENT ON COLUMN server_alert_events.status IS '事件状态（firing 告警中 / resolved 已恢复）';
COMMENT ON COLUMN server_alert_events.current_value IS '触发或最近评估时的指标实测值';
COMMENT ON COLUMN server_alert_events.threshold IS '触发时的阈值快照';
COMMENT ON COLUMN server_alert_events.summary IS '告警摘要说明';
COMMENT ON COLUMN server_alert_events.fired_at IS '告警触发时间';
COMMENT ON COLUMN server_alert_events.resolved_at IS '告警恢复时间';
COMMENT ON COLUMN server_alert_events.notified_at IS '最近一次外发通知时间';

-- 初始化默认系统资源告警规则（幂等写入，不覆盖管理员已有规则）
INSERT INTO server_alert_rules (id, name, metric, threshold, duration_seconds, severity, enabled, notify_email, cooldown_minutes)
SELECT '01950000-0000-7000-8000-000000000001'::uuid, '宿主机 CPU 高负载告警', 'cpu_percent', 85, 60, 'warning', TRUE, TRUE, 15
WHERE NOT EXISTS (SELECT 1 FROM server_alert_rules WHERE metric = 'cpu_percent');

INSERT INTO server_alert_rules (id, name, metric, threshold, duration_seconds, severity, enabled, notify_email, cooldown_minutes)
SELECT '01950000-0000-7000-8000-000000000002'::uuid, '宿主机内存高占用告警', 'memory_percent', 85, 60, 'critical', TRUE, TRUE, 15
WHERE NOT EXISTS (SELECT 1 FROM server_alert_rules WHERE metric = 'memory_percent');

INSERT INTO server_alert_rules (id, name, metric, threshold, duration_seconds, severity, enabled, notify_email, cooldown_minutes)
SELECT '01950000-0000-7000-8000-000000000003'::uuid, '宿主机磁盘空间不足告警', 'disk_percent', 85, 120, 'critical', TRUE, TRUE, 30
WHERE NOT EXISTS (SELECT 1 FROM server_alert_rules WHERE metric = 'disk_percent');

INSERT INTO server_alert_rules (id, name, metric, threshold, duration_seconds, severity, enabled, notify_email, cooldown_minutes)
SELECT '01950000-0000-7000-8000-000000000004'::uuid, '运行中 AI 沙箱数量偏高告警', 'sandboxes_running', 20, 60, 'warning', TRUE, TRUE, 15
WHERE NOT EXISTS (SELECT 1 FROM server_alert_rules WHERE metric = 'sandboxes_running');
