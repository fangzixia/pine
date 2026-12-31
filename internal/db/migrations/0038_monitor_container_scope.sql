-- 0038_monitor_container_scope.sql
-- 将服务器资源监控收敛至「Pine 控制面自身 + 受管容器工作负载 + 平台数据卷 + 数据库运行态」边界，
-- 避免过度采集宿主机无关硬件与外部容器信息。

ALTER TABLE server_metric_samples
    ADD COLUMN IF NOT EXISTS self_cpu_percent  DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS self_memory_bytes BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS db_size_bytes     BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS db_connections    INTEGER NOT NULL DEFAULT 0;

COMMENT ON COLUMN server_metric_samples.cpu_percent IS 'Pine 受管容器与控制面合计 CPU 占比（按容器引擎总核数归一化，0-100）';
COMMENT ON COLUMN server_metric_samples.memory_used_bytes IS 'Pine 受管容器与控制面合计内存占用字节数';
COMMENT ON COLUMN server_metric_samples.memory_total_bytes IS '容器引擎可用总内存参考字节数';
COMMENT ON COLUMN server_metric_samples.memory_percent IS 'Pine 受管工作负载内存占引擎总内存百分比（0-100）';
COMMENT ON COLUMN server_metric_samples.disk_used_bytes IS 'Pine 持久化数据卷（PINE_DATA_DIR）所在分区已用字节数';
COMMENT ON COLUMN server_metric_samples.disk_total_bytes IS 'Pine 持久化数据卷（PINE_DATA_DIR）所在分区总字节数';
COMMENT ON COLUMN server_metric_samples.disk_percent IS 'Pine 持久化数据卷使用率百分比（0-100）';
COMMENT ON COLUMN server_metric_samples.containers_running IS '运行中 Pine 受管容器数（含平台组件）';
COMMENT ON COLUMN server_metric_samples.containers_total IS 'Pine 受管容器总数（含已退出）';
COMMENT ON COLUMN server_metric_samples.self_cpu_percent IS 'Pine 控制面自身进程/容器 CPU 使用率百分比';
COMMENT ON COLUMN server_metric_samples.self_memory_bytes IS 'Pine 控制面自身进程/容器内存占用字节数';
COMMENT ON COLUMN server_metric_samples.db_size_bytes IS 'Pine PostgreSQL 业务库当前占用字节数';
COMMENT ON COLUMN server_metric_samples.db_connections IS 'Pine PostgreSQL 当前活跃连接数';

-- 同步更新默认告警规则名称（仅当仍是 0037 初始化默认文案时更新，不覆盖管理员自定义名称）
UPDATE server_alert_rules SET name = '受管工作负载 CPU 高占用告警'
WHERE id = '01950000-0000-7000-8000-000000000001'::uuid AND name = '宿主机 CPU 高负载告警';

UPDATE server_alert_rules SET name = '受管工作负载内存高占用告警'
WHERE id = '01950000-0000-7000-8000-000000000002'::uuid AND name = '宿主机内存高占用告警';

UPDATE server_alert_rules SET name = '平台数据卷磁盘空间不足告警'
WHERE id = '01950000-0000-7000-8000-000000000003'::uuid AND name = '宿主机磁盘空间不足告警';
