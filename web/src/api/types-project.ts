/**
 * 项目、仓库、资源、部署、自定义域名、风格配置、MCP、通知、审计与导出相关类型与辅助函数。
 */

import type { Requirement, RequirementStatus } from './types-requirement';

/** 项目绑定的单个 Git 仓库及沙箱挂载子目录 */
export interface ProjectRepository {
  id?: string;
  organization_id?: string;
  project_id?: string;
  name?: string;
  repo_url: string;
  mount_path: string;
  is_primary?: boolean;
  last_commit_sha?: string;
  created_at?: string;
  updated_at?: string;
}

/** 从 Git 仓库地址推导默认挂载子目录名 */
export function deriveMountPath(repoUrl: string): string {
  const cleaned = repoUrl.trim().replace(/\/+$/, '').replace(/\.git$/i, '');
  const idx = Math.max(cleaned.lastIndexOf('/'), cleaned.lastIndexOf(':'));
  const base = idx >= 0 ? cleaned.slice(idx + 1) : cleaned;
  return base.replace(/[^a-zA-Z0-9._-]/g, '-') || 'repo';
}

/** 格式化 Token 数量为易读展示（如 850 / 12.4K / 1.25M） */
export function formatTokens(n?: number): string {
  const val = Math.max(0, Math.floor(n ?? 0));
  if (val >= 1_000_000) return `${(val / 1_000_000).toFixed(2)}M`;
  if (val >= 1_000) return `${(val / 1_000).toFixed(1)}K`;
  return String(val);
}

/** 获取项目主仓库展示地址 */
export function primaryRepoDisplay(p: Project): string {
  if (p.managed_mode || p.repo_provider === 'managed') return '平台托管仓库';
  const repos = p.repositories ?? [];
  const primary = repos.find((r) => r.is_primary) ?? repos[0];
  if (!primary) return p.slug;
  return repos.length > 1 ? `${primary.repo_url} (+${repos.length - 1})` : primary.repo_url;
}

export type ProjectType = 'web' | 'backend' | 'desktop' | 'cli';

/** 项目类型选项列表（供新建项目与存量项目设置共用）；项目类型必须显式选择，无兜底类型。 */
export const PROJECT_TYPE_OPTIONS: ReadonlyArray<{ value: ProjectType; label: string }> = [
  { value: 'web', label: 'Web 应用' },
  { value: 'backend', label: '后端服务 / API' },
  { value: 'desktop', label: '桌面端应用' },
  { value: 'cli', label: 'CLI 工具' },
];

/** 将项目类型枚举转换为中文展示标签。 */
export function projectTypeLabel(pt?: string): string {
  switch (pt) {
    case 'web':
      return 'Web 应用';
    case 'backend':
      return '后端服务 / API';
    case 'desktop':
      return '桌面端应用';
    case 'cli':
      return 'CLI 工具';
    default:
      return '未设置项目类型';
  }
}

/** 判断指定项目类型是否支持服务器部署通道（仅 Web 与后端服务支持）。 */
export function projectSupportsDeployment(projectType?: string): boolean {
  return projectType === 'web' || projectType === 'backend';
}

export interface Project {
  id: string;
  organization_id: string;
  slug: string;
  name: string;
  description: string;
  project_type?: ProjectType;
  avatar_color: string;
  tech_stack: string[];
  repo_provider: string;
  repositories: ProjectRepository[];
  default_branch: string;
  branch_prefix: string;
  repo_auth_type: string;
  git_secret_id?: string;
  last_commit_sha: string;
  last_synced_at?: string;
  runtime_image: string;
  install_cmd: string;
  build_cmd: string;
  test_cmd: string;
  dockerfile_mode: string;
  coding_guidelines: string;
  managed_mode?: boolean;
  template_id?: string;
  detected_summary?: string;
  agent_mode: 'builtin' | 'codex' | 'antigravity' | 'codebuddy' | 'cursor' | 'cli';
  agent_cli_driver?: string;
  llm_provider_id?: string;
  llm_model_override?: string;
  commit_spark?: number[];
  token_input?: number;
  token_output?: number;
  token_total?: number;
  created_at: string;
  updated_at: string;
}

export interface ProjectEnvironment {
  id: string;
  organization_id: string;
  project_id: string;
  name: string;
  kind: 'preview' | 'staging' | 'production';
  url: string;
  port: number;
  replicas: number;
  cpu: string;
  memory_mb: number;
  status: string;
  current_deployment_id?: string;
  created_at: string;
}

export interface ProjectResource {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id?: string;
  name: string;
  resource_type: 'database' | 'object_storage' | 'cache';
  engine: string;
  purpose: string;
  version: string;
  provision_mode: string;
  env_inject_key: string;
  migrate_cmd: string;
  config?: Record<string, unknown>;
  secret_id?: string;
  health: string;
  created_at: string;
}

export interface ProjectDeployTarget {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id: string;
  name: string;
  provider: 'docker_local' | 'docker_ssh';
  config?: Record<string, unknown>;
  secret_id?: string;
  is_active: boolean;
  created_at: string;
}

export interface ProjectEnvVar {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id?: string;
  key: string;
  is_secret: boolean;
  value: string;
  secret_id?: string;
  secret_name?: string;
  source_resource_id?: string;
  created_at: string;
}

export interface ProjectActivity {
  id: string;
  organization_id: string;
  project_id: string;
  activity_type: string;
  summary: string;
  ref_id?: string;
  created_at: string;
}

/** 需求或异步任务正在执行的最新一条可读动态消息 */
export interface LiveActivity {
  job_id?: string;
  kind: string;
  text: string;
  ts: string;
}

/** 组织级实时流推送的单条执行活动事件 */
export interface LiveActivityEvent {
  project_id?: string;
  requirement_id?: string;
  job_id?: string;
  kind: string;
  text: string;
  ts: string;
}

/** 组织级实时流推送的需求状态流转事件 */
export interface LiveRequirementStateEvent {
  id: string;
  project_id: string;
  status: RequirementStatus;
  current_round: number;
  updated_at: string;
}

/** 组织级实时流推送的任务状态变更事件 */
export interface LiveJobStateEvent {
  id: string;
  project_id?: string;
  requirement_id?: string;
  kind: string;
  title?: string;
  status: string;
  progress: number;
  last_error?: string;
}

export interface DeploymentStep {
  name: string;
  status: string;
  duration_ms: number;
}

/** 归属于项目与部署目标的可复用 POSIX sh 部署脚本（项目部署经验）。 */
export interface ProjectDeployScript {
  id: string;
  organization_id: string;
  project_id: string;
  deploy_target_id: string;
  provider: 'docker_local' | 'docker_ssh';
  script: string;
  notes: string;
  last_verified_at?: string;
  last_version_tag?: string;
  updated_by: 'ai' | 'user';
  created_at: string;
  updated_at: string;
}

/** 查询项目当前活跃部署目标的部署脚本返回结构。 */
export interface ProjectDeployScriptResponse {
  deploy_target_id: string;
  provider: 'docker_local' | 'docker_ssh';
  script: ProjectDeployScript | null;
}

export interface Deployment {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id: string;
  deploy_target_id: string;
  requirement_ids?: string[];
  previous_deployment_id?: string;
  commit_sha: string;
  version_tag: string;
  slot?: string;
  status: string;
  steps?: DeploymentStep[];
  duration_ms: number;
  job_id?: string;
  started_at?: string;
  finished_at?: string;
  latest_activity?: LiveActivity;
  created_at: string;
}

export interface Job {
  id: string;
  organization_id: string;
  project_id?: string;
  requirement_id?: string;
  kind: 'analyze' | 'develop' | 'test' | 'preview' | 'merge' | 'deploy' | 'build' | 'learn' | 'export';
  title: string;
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled' | 'dead';
  progress: number;
  payload?: Record<string, unknown>;
  last_error?: string;
  started_at?: string;
  finished_at?: string;
  latest_activity?: LiveActivity;
  created_at: string;
}

export interface JobLog {
  id: number;
  job_id: string;
  ts: string;
  kind: string;
  text: string;
  meta?: Record<string, unknown>;
}

export interface DashboardTrendPoint {
  date: string;
  completed_count: number;
  delivery_count: number;
}

export interface DashboardSummary {
  project_count: number;
  active_req_count: number;
  pending_review_count: number;
  today_deploy_count: number;
  delivery_success_count?: number;
  delivery_failed_count?: number;
  avg_delivery_seconds?: number;
  daily_trend?: DashboardTrendPoint[];
  pending_review_items: Requirement[];
  in_progress_items: Requirement[];
  recent_deployments: Deployment[];
  active_jobs: Job[];
}

export interface StylePreset {
  id: string;
  name: string;
  tagline: string;
  audience: string;
  default_color: string;
  surface_color: string;
  sidebar_color: string;
  text_color: string;
  accent_color: string;
  is_dark: boolean;
  default_density: 'compact' | 'balanced' | 'spacious';
  highlights: string[];
}

export interface StyleReferenceImage {
  id: string;
  name: string;
  mime_type: string;
  data_url: string;
  summary?: string;
}

export interface ProjectStyle {
  project_id: string;
  organization_id: string;
  preset_id: string;
  brand_color: string;
  density: 'compact' | 'balanced' | 'spacious';
  preference_note: string;
  reference_images: StyleReferenceImage[];
  source_project_id?: string;
  style_summary: string;
  compiled_spec_md: string;
  updated_at?: string;
}

export interface ProjectDetail {
  project: Project;
  environments: ProjectEnvironment[];
  resources: ProjectResource[];
  deploy_targets: ProjectDeployTarget[];
  env_vars: ProjectEnvVar[];
  activities: ProjectActivity[];
  requirements: Requirement[];
  pending_release_requirements?: Requirement[];
  deployments: Deployment[];
  domains?: ProjectDomain[];
  style?: ProjectStyle;
}

export interface RepoDetectResult {
  tech_stack: string[];
  install_cmd: string;
  build_cmd: string;
  test_cmd: string;
  start_cmd: string;
  app_port: number;
  health_path: string;
  detected_summary: string;
  key_features?: string[];
  top_files?: string[];
}

export interface NotificationItem {
  id: string;
  organization_id: string;
  kind: string;
  title: string;
  body: string;
  ref_type?: string;
  ref_id?: string;
  is_read: boolean;
  created_at: string;
}

export interface NotificationChannel {
  id: string;
  organization_id: string;
  channel_type: 'feishu' | 'dingtalk' | 'wecom' | 'slack' | 'webhook';
  name: string;
  webhook_url: string;
  events: string[];
  enabled: boolean;
  last_delivery_status?: string;
  last_delivery_at?: string;
  last_delivery_error?: string;
  created_at: string;
}

export interface ProjectDomain {
  id: string;
  organization_id: string;
  project_id: string;
  environment_id?: string;
  hostname: string;
  tls_mode: 'auto_https' | 'manual' | 'http';
  status: string;
  target_upstream: string;
  verification_token?: string;
  verified_at?: string | null;
  created_at: string;
}

export interface DomainDNSInstructions {
  verify_txt_name: string;
  verify_txt_value: string;
  cname_name: string;
  cname_target: string;
  steps: string;
}

export interface AuditLogItem {
  id: string;
  organization_id: string;
  actor_user_id: string;
  actor_email: string;
  action: string;
  resource_type: string;
  resource_id: string;
  summary: string;
  metadata?: Record<string, unknown>;
  created_at: string;
}

export interface MCPToolMeta {
  name: string;
  description: string;
  input_schema?: Record<string, unknown>;
}

export interface MCPResourceMeta {
  uri: string;
  name: string;
  description?: string;
  mime_type?: string;
}

export interface MCPServer {
  id: string;
  organization_id: string;
  project_id?: string;
  name: string;
  transport: 'streamable_http' | 'sse' | 'stdio';
  endpoint_url?: string;
  command?: string;
  args?: string[];
  secret_id?: string;
  has_secret?: boolean;
  enabled: boolean;
  cached_tools?: MCPToolMeta[];
  cached_resources?: MCPResourceMeta[];
  last_checked_at?: string;
  created_at: string;
}

export interface ExportResourceSummary {
  id: string;
  name: string;
  engine: string;
  provision_mode: string;
}

export interface ProjectExportCapabilities {
  source_managed: boolean;
  external_repo_count: number;
  requirement_count: number;
  managed_resources: ExportResourceSummary[];
  external_resources: ExportResourceSummary[];
}

export interface ProjectExportOptions {
  include_source: boolean;
  include_requirements: boolean;
  include_data: boolean;
}

export interface ProjectExportItemStatus {
  requested: boolean;
  status: 'included' | 'skipped' | 'failed';
  reason?: string;
  details?: Record<string, unknown>;
}

export interface ProjectExportDataResult {
  resource_id: string;
  name: string;
  engine: string;
  provision_mode: string;
  status: 'included' | 'skipped' | 'failed';
  reason?: string;
  archive_path?: string;
  file_count?: number;
  size_bytes?: number;
}

export interface ProjectExportManifest {
  schema_version?: string;
  exported_at?: string;
  source?: ProjectExportItemStatus;
  requirements?: ProjectExportItemStatus;
  data?: ProjectExportDataResult[];
}

export interface ProjectExport {
  id: string;
  organization_id: string;
  project_id: string;
  job_id?: string;
  created_by?: string;
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'expired';
  options: ProjectExportOptions;
  manifest?: ProjectExportManifest;
  filename?: string;
  size_bytes: number;
  error_message?: string;
  expires_at?: string;
  created_at: string;
  finished_at?: string;
}

export interface ProjectExportsResponse {
  exports: ProjectExport[];
  capabilities: ProjectExportCapabilities;
}

export interface SSHTestResult {
  connected: boolean;
  docker_ready: boolean;
  docker_version?: string;
  message: string;
}

export interface RepoTestResult {
  connected: boolean;
  default_branch?: string;
  branches?: string[];
  message?: string;
  tech_stack?: string[];
  install_cmd?: string;
  build_cmd?: string;
  test_cmd?: string;
  start_cmd?: string;
  app_port?: number;
  health_path?: string;
  branch_count: number;
}
