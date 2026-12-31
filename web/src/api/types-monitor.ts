/**
 * 系统管理员资源监控领域类型定义（字段严格对齐 Go internal/domain/monitor.go，收敛至平台自身与受管容器边界）。
 */

export type MonitorHistoryRange = '1h' | '6h' | '24h' | '7d';

export type ContainerCategory = 'sandbox' | 'managed_storage' | 'deployed_app' | 'platform';

export type ContainerLifecycleState =
  | 'core'
  | 'busy'
  | 'preview_lease'
  | 'waiting_review'
  | 'persistent'
  | 'serving'
  | 'idle_orphan'
  | 'exited';

export type AlertMetricKey =
  | 'cpu_percent'
  | 'memory_percent'
  | 'disk_percent'
  | 'sandboxes_running'
  | 'containers_running';

export type AlertSeverity = 'warning' | 'critical';

export interface ServerMetricSample {
  id?: number;
  collected_at: string;
  cpu_percent: number;
  memory_used_bytes: number;
  memory_total_bytes: number;
  memory_percent: number;
  disk_used_bytes: number;
  disk_total_bytes: number;
  disk_percent: number;
  containers_running: number;
  containers_total: number;
  sandboxes_running: number;
  go_goroutines: number;
  go_heap_bytes: number;
  self_cpu_percent: number;
  self_memory_bytes: number;
  db_size_bytes: number;
  db_connections: number;
}

export interface DataDirUsage {
  name: string;
  label: string;
  path: string;
  size_bytes: number;
  file_count: number;
}

export interface ProcessRuntimeSnapshot {
  version: string;
  mode: string;
  in_container: boolean;
  container_id?: string;
  container_name?: string;
  go_version: string;
  goroutines: number;
  self_cpu_percent: number;
  self_memory_bytes: number;
  self_memory_limit_bytes: number;
  heap_alloc_bytes: number;
  heap_sys_bytes: number;
  num_gc: number;
  process_uptime_seconds: number;
  data_dir: string;
}

export interface DatabaseRuntimeSnapshot {
  size_bytes: number;
  active_connections: number;
  total_connections: number;
  max_connections: number;
}

export interface DockerSummarySnapshot {
  available: boolean;
  error?: string;
  server_version?: string;
  storage_driver?: string;
  engine_cpus: number;
  engine_mem_total_bytes: number;
  containers_total: number;
  containers_running: number;
  containers_stopped: number;
  platform_running: number;
  sandboxes_running: number;
  sandboxes_stopped: number;
  managed_storage_running: number;
  deployed_apps_running: number;
  workload_cpu_percent: number;
  workload_memory_bytes: number;
  workload_memory_percent: number;
  managed_images_count: number;
  managed_images_bytes: number;
  dangling_images_count: number;
  managed_volumes_count: number;
}

export interface ServerMonitorOverview {
  collected_at: string;
  disk_used_bytes: number;
  disk_total_bytes: number;
  disk_free_bytes: number;
  disk_percent: number;
  data_dirs: DataDirUsage[];
  runtime: ProcessRuntimeSnapshot;
  database: DatabaseRuntimeSnapshot;
  docker: DockerSummarySnapshot;
  firing_alerts: number;
}

export interface ContainerMetric {
  id: string;
  short_id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  category: ContainerCategory;
  managed: boolean;
  organization_id?: string;
  organization_name?: string;
  organization_slug?: string;
  engine?: string;
  role_title: string;
  role_description: string;
  lifecycle_state: ContainerLifecycleState;
  lease_expires_at?: string;
  cpu_percent: number;
  memory_used_bytes: number;
  memory_limit_bytes: number;
  memory_percent: number;
  net_rx_bytes: number;
  net_tx_bytes: number;
  block_read_bytes: number;
  block_write_bytes: number;
  pids: number;
  created_at: string;
  can_stop: boolean;
  can_remove: boolean;
}

export interface OrgResourceSummary {
  organization_id: string;
  organization_name: string;
  organization_slug: string;
  organization_status: string;
  max_active_sandboxes: number;
  running_sandboxes: number;
  stopped_sandboxes: number;
  managed_storage_count: number;
  deployed_app_count: number;
  total_containers: number;
  volume_count: number;
  total_cpu_percent: number;
  total_memory_used_bytes: number;
  total_memory_limit_bytes: number;
}

export interface ServerContainersReport {
  collected_at: string;
  docker: DockerSummarySnapshot;
  containers: ContainerMetric[];
  org_summaries: OrgResourceSummary[];
}

export interface ServerAlertRule {
  id: string;
  name: string;
  metric: AlertMetricKey;
  threshold: number;
  duration_seconds: number;
  severity: AlertSeverity;
  enabled: boolean;
  notify_email: boolean;
  has_webhook: boolean;
  webhook_masked?: string;
  cooldown_minutes: number;
  created_at: string;
  updated_at: string;
}

export interface UpsertServerAlertRulePayload {
  name: string;
  metric: AlertMetricKey;
  threshold: number;
  duration_seconds: number;
  severity: AlertSeverity;
  enabled: boolean;
  notify_email: boolean;
  webhook_url?: string;
  clear_webhook?: boolean;
  cooldown_minutes: number;
  reason?: string;
}

export interface ServerAlertEvent {
  id: string;
  rule_id?: string;
  rule_name: string;
  metric: AlertMetricKey;
  severity: AlertSeverity;
  status: 'firing' | 'resolved';
  current_value: number;
  threshold: number;
  summary: string;
  fired_at: string;
  resolved_at?: string;
  notified_at?: string;
}

export interface ServerAlertsPayload {
  rules: ServerAlertRule[];
  events: ServerAlertEvent[];
  firing_count: number;
}

export interface ServerCleanupResult {
  action: 'exited_sandboxes' | 'dangling_images';
  removed_count: number;
  reclaimed_bytes: number;
  removed_resources?: string[];
}
