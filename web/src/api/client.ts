/**
 * 前端 REST & SSE API 客户端（字段严格对齐 Go 后端 domain/store JSON 契约）。
 */

export interface ApiMeta {
  request_id: string;
}

export interface ApiErrorBody {
  code: string;
  message: string;
  details?: Record<string, string>;
  request_id?: string;
}

export interface ApiResponse<T> {
  data: T;
  meta: ApiMeta;
}

export interface OrgContext {
  user_id: string;
  email: string;
  display_name: string;
  organization_id: string;
  org_name: string;
  role: string;
  platform_role?: string;
  org_status?: string;
  /** 当前角色生效权限点（仅 /auth/me 返回），前端据此控制界面显隐。 */
  permissions?: string[];
  authz_version?: number;
}

export type PlatformRole = '' | 'system_admin';

export interface AuthzPermission {
  code: string;
  module: string;
  label: string;
  description?: string;
  risk: 'normal' | 'high' | string;
  lock_owner: boolean;
  sort_order: number;
}

export interface AuthzRole {
  code: string;
  name: string;
  description: string;
  rank: number;
  parent_code?: string;
  is_system: boolean;
}

export interface AuthzMatrix {
  roles: AuthzRole[];
  permissions: AuthzPermission[];
  direct: Record<string, string[]>;
  effective: Record<string, string[]>;
  locked_owner: string[];
  version: number;
  module_labels?: Record<string, string>;
}

export interface AuthzRevision {
  id: string;
  version: number;
  snapshot: Record<string, string[]>;
  reason: string;
  actor_user_id: string;
  actor_email: string;
  created_at: string;
}

export interface OrgRolesReadonly {
  roles: AuthzRole[];
  permissions: AuthzPermission[];
  effective: Record<string, string[]>;
  module_labels?: Record<string, string>;
  version: number;
}

export interface PlatformAuditLog {
  id: string;
  actor_user_id: string;
  actor_email: string;
  action: string;
  target_type: string;
  target_id: string;
  summary: string;
  metadata?: Record<string, unknown>;
  created_at: string;
}

export interface AdminOverview {
  organization_count: number;
  active_orgs: number;
  suspended_orgs: number;
  user_count: number;
  system_admin_count: number;
  project_count: number;
  plan_distribution: Array<{ plan_code: string; count: number }>;
}

export interface AdminOrg {
  id: string;
  slug: string;
  name: string;
  status: 'active' | 'suspended' | string;
  suspended_reason?: string;
  plan_code: string;
  subscription_status?: string;
  auto_overage: boolean;
  monthly_cap_micros: number;
  member_count: number;
  project_count: number;
  created_at: string;
  /** 仅创建组织的响应返回：未注册的所有者邮箱已自动创建待激活账号并发送激活邮件。 */
  owner_pending_activation?: boolean;
}

export interface AdminUser {
  id: string;
  email: string;
  display_name: string;
  platform_role: PlatformRole | string;
  org_count: number;
  /** 担任所有者/管理员的团队组织数量（不含个人工作区） */
  admin_org_count: number;
  /** 是否属于平台系统管理员可管理的“管理员账号” */
  admin_account: boolean;
  /** 账号尚未激活（密码由账号本人通过激活邮件设置） */
  pending_activation?: boolean;
  created_at: string;
}

export interface AdminOrgPatch {
  name?: string;
  slug?: string;
  status?: 'active' | 'suspended';
  reason?: string;
  plan_code?: string;
  auto_overage?: boolean;
  monthly_cap_micros?: number;
}

export interface CreateAdminOrgPayload {
  name: string;
  slug: string;
  owner_email?: string;
  plan_code?: string;
  reason?: string;
}

export interface CreateAdminUserPayload {
  email: string;
  display_name?: string;
  /** 平台端创建的账号固定为非系统管理员，并在所选组织中担任所有者（owner） */
  organization_id: string;
  reason?: string;
}

export interface AdminUserPatch {
  platform_role: PlatformRole;
  reason?: string;
}

export interface LoginOrgOption {
  id: string;
  slug: string;
  name: string;
}

export interface LoginOrgSelection {
  requires_org_selection: true;
  organizations: LoginOrgOption[];
}

export type LoginResult = OrgContext | LoginOrgSelection;

export interface AdminAuthzSavePayload {
  version: number;
  direct: Record<string, string[]>;
  reason: string;
  confirm?: boolean;
}

export type RequirementStatus =
  | 'draft'
  | 'planning'
  | 'plan_review'
  | 'developing'
  | 'testing'
  | 'reviewing'
  | 'accepted'
  | 'deploying'
  | 'deployed'
  | 'failed'
  | 'cancelled';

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
  const repos = p.repositories ?? [];
  const primary = repos.find((r) => r.is_primary) ?? repos[0];
  if (!primary) return p.slug;
  return repos.length > 1 ? `${primary.repo_url} (+${repos.length - 1})` : primary.repo_url;
}

export type ProjectType = 'web' | 'backend' | 'desktop' | 'cli' | 'general';

/** 项目类型选项列表（供新建项目与存量项目设置共用）。 */
export const PROJECT_TYPE_OPTIONS: ReadonlyArray<{ value: ProjectType; label: string }> = [
  { value: 'general', label: '通用软件' },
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
      return '通用软件';
  }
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
  plan_first_default?: boolean;
  agent_mode: 'builtin' | 'cli';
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

export interface Requirement {
  id: string;
  organization_id: string;
  project_id: string;
  seq_number: number;
  title: string;
  description: string;
  priority: 'P0' | 'P1' | 'P2';
  status: RequirementStatus;
  branch_name: string;
  base_commit_sha: string;
  pr_number?: number;
  pr_url?: string;
  plan_markdown: string;
  clarified_prd?: string;
  business_summary?: string;
  current_round: number;
  agent_mode_override?: string;
  active_sandbox_id?: string;
  latest_commit_sha: string;
  release_tag?: string;
  merged_commit_sha?: string;
  token_input?: number;
  token_output?: number;
  token_total?: number;
  accepted_at?: string;
  deployed_at?: string;
  created_at: string;
  updated_at: string;
}

export interface ActionDescriptor {
  action: string;
  label: string;
  style: 'primary' | 'outline' | 'danger';
}

export interface RequirementRun {
  id: string;
  organization_id: string;
  requirement_id: string;
  sandbox_id?: string;
  round_no: number;
  phase: string;
  instruction: string;
  current_action: string;
  agent_mode: string;
  llm_provider: string;
  llm_model: string;
  status: string;
  commit_sha: string;
  tool_calls: number;
  additions: number;
  deletions: number;
  token_input: number;
  token_output: number;
  cost_micros: number;
  summary: string;
  error_message?: string;
  started_at?: string;
  finished_at?: string;
  created_at: string;
}

export interface FileChange {
  id: string;
  run_id: string;
  path: string;
  change_type: 'added' | 'modified' | 'deleted';
  additions: number;
  deletions: number;
  patch: string;
  is_core_path: boolean;
  created_at: string;
}

export interface TestRun {
  id: string;
  requirement_id: string;
  run_id: string;
  attempt: number;
  status: 'running' | 'passed' | 'failed';
  passed: number;
  failed: number;
  total: number;
  suites?: Array<Record<string, unknown>>;
  duration_ms: number;
  created_at: string;
}

export interface AcceptanceReport {
  id: string;
  organization_id: string;
  requirement_id: string;
  run_id: string;
  sandbox_id?: string;
  round_no: number;
  git_commit_sha: string;
  preview_url: string;
  ai_change_summary: string;
  gate_results?: Record<string, unknown>;
  decision: string;
  review_note: string;
  reviewed_at?: string;
  created_at: string;
}

export interface AcceptanceCheckItem {
  id: string;
  requirement_id: string;
  report_id?: string;
  sort_order: number;
  title: string;
  ai_status: string;
  evidence?: string;
  /** 人工签核结论：pending 未签核 / passed 认可通过 / failed 不认可 */
  verdict: 'pending' | 'passed' | 'failed' | string;
  sign_note?: string;
  signed_by?: string;
  confirmed: boolean;
  fixed_in_round?: number;
  checked_at?: string;
}

export interface DeploymentStep {
  name: string;
  status: string;
  duration_ms: number;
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
  created_at: string;
}

export interface Job {
  id: string;
  organization_id: string;
  project_id?: string;
  requirement_id?: string;
  kind: 'develop' | 'test' | 'preview' | 'deploy' | 'build';
  title: string;
  status: 'queued' | 'running' | 'succeeded' | 'failed' | 'canceled' | 'dead';
  progress: number;
  payload?: Record<string, unknown>;
  last_error?: string;
  started_at?: string;
  finished_at?: string;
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

/** 结构化子任务进度条目（由 Agent update_plan 实时维护） */
export interface AgentTodo {
  id: string;
  title: string;
  status: 'pending' | 'in_progress' | 'done' | 'failed' | 'skipped';
  note?: string;
}

/** 模型挂起会话等待人工响应的交互载荷 */
export interface AgentInteraction {
  kind?: 'approval' | 'question';
  question?: string;
  options?: string[];
  plan_title?: string;
  context?: string;
}

/** 通用 AI Agent 会话与持久化检查点（Coding / Deploy 共用） */
export interface AgentSession {
  id: string;
  organization_id: string;
  project_id: string;
  scope_type: 'requirement' | 'deployment' | 'custom';
  scope_id: string;
  profile: 'coding' | 'deploy' | 'custom';
  sandbox_id?: string;
  job_id?: string;
  status: 'running' | 'waiting_approval' | 'waiting_answer' | 'paused' | 'completed' | 'failed' | 'stopped';
  plan_markdown?: string;
  pending_interaction?: AgentInteraction | null;
  todos?: AgentTodo[];
  summary_markdown?: string;
  last_input_tokens: number;
  total_input_tokens: number;
  total_output_tokens: number;
  created_at: string;
  updated_at: string;
}

export interface AgentSessionResponse {
  session: AgentSession | null;
  running: boolean;
}

export interface DashboardSummary {
  project_count: number;
  active_req_count: number;
  pending_review_count: number;
  today_deploy_count: number;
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

export interface UIReviewIssue {
  severity: 'high' | 'medium' | 'low';
  area: string;
  title: string;
  suggestion: string;
}

export interface UIReviewReport {
  score: number;
  verdict: string;
  summary: string;
  highlights: string[];
  issues: UIReviewIssue[];
  evaluated_at?: string;
}

export interface ProjectDetail {
  project: Project;
  environments: ProjectEnvironment[];
  resources: ProjectResource[];
  deploy_targets: ProjectDeployTarget[];
  env_vars: ProjectEnvVar[];
  activities: ProjectActivity[];
  requirements: Requirement[];
  deployments: Deployment[];
  memories?: ProjectMemory[];
  domains?: ProjectDomain[];
  style?: ProjectStyle;
}

export interface ProjectTemplate {
  id: string;
  name: string;
  project_type: ProjectType | string;
  description: string;
  tech_stack: string[];
  app_port: number;
  health_path: string;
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

export interface RequirementAttachment {
  id: string;
  organization_id: string;
  requirement_id: string;
  name: string;
  mime_type: string;
  kind: 'image' | 'mockup' | 'prd' | 'doc';
  size_bytes: number;
  content_base64?: string;
  extracted_text?: string;
  created_at: string;
}

export interface ClarifyPRDResponse {
  clarifying_questions: string[];
  clarified_prd: string;
  suggested_criteria: string[];
}

export interface PreviewAnnotation {
  id: string;
  organization_id: string;
  project_id: string;
  requirement_id: string;
  selector: string;
  element_label: string;
  page_url: string;
  pos_x: number;
  pos_y: number;
  comment: string;
  status: 'open' | 'applied' | 'resolved';
  created_by: string;
  created_at: string;
}

export interface PreviewShareLink {
  id: string;
  organization_id: string;
  project_id: string;
  requirement_id?: string;
  sandbox_id?: string;
  token: string;
  label: string;
  expires_at: string;
  created_by: string;
  created_at: string;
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

export interface ProjectMemory {
  id: string;
  organization_id: string;
  project_id: string;
  category: 'design_system' | 'business_rule' | 'architecture' | 'decision';
  title: string;
  content: string;
  pinned: boolean;
  created_at: string;
  updated_at: string;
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
  created_at: string;
}

export interface OrgInvitation {
  id: string;
  organization_id: string;
  email: string;
  role: 'owner' | 'admin' | 'member';
  invite_code: string;
  status: 'pending' | 'accepted' | 'revoked';
  invited_by: string;
  expires_at: string;
  created_at: string;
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

export interface RequirementDraftQuestion {
  id: string;
  question: string;
  options: string[];
  recommended: string;
}

export interface AcceptanceTrialResult {
  command: string;
  exit_code: number;
  stdout: string;
  stderr: string;
  duration_ms: number;
  passed: boolean;
}

export interface SelfTestCheck {
  id?: string;
  title?: string;
  name?: string;
  category?: string;
  status?: string;
  summary?: string;
  duration_ms?: number;
  command?: string;
  output?: string;
  error?: string;
}

export interface RequirementDraftClarifyResult {
  ready: boolean;
  summary: string;
  questions: RequirementDraftQuestion[];
  refined_description: string;
  suggested_criteria: string[];
}

export interface RequirementDetail {
  requirement: Requirement;
  actions: ActionDescriptor[];
  runs: RequirementRun[];
  file_changes: FileChange[];
  test_runs: TestRun[];
  reports: AcceptanceReport[];
  check_items: AcceptanceCheckItem[];
  artifacts: Array<Record<string, unknown>>;
  attachments?: RequirementAttachment[];
  annotations?: PreviewAnnotation[];
  deployments: Deployment[];
  active_job_id?: string;
}

export type OrgSettingsMap = Record<string, unknown>;

export interface OrgLLMProvider {
  id: string;
  organization_id: string;
  provider_type: 'openai_compat' | 'anthropic' | 'gemini';
  display_name: string;
  base_url: string;
  default_model: string;
  secret_id: string;
  is_default: boolean;
  enabled: boolean;
  created_at: string;
}

export interface SecretMeta {
  id: string;
  organization_id: string;
  project_id?: string;
  scope: string;
  kind: string;
  name: string;
  expires_at?: string;
  last_used_at?: string;
  created_at: string;
}

export interface OrgMember {
  user_id: string;
  email: string;
  display_name: string;
  role: 'owner' | 'admin' | 'member';
  /** 账号待激活（尚未通过激活邮件设置密码） */
  pending_activation?: boolean;
  joined_at: string;
}

export interface CreateOrgMemberAccountPayload {
  email: string;
  display_name?: string;
  /** 开户时分配的组织角色（管理员/成员，默认成员；权限随角色自动生效） */
  role?: 'admin' | 'member';
  reason?: string;
}

export interface BillingPlan {
  code: string;
  name: string;
  description: string;
  monthly_price_micros: number;
  included_usage_micros: number;
  max_apps: number;
  max_members: number;
  max_concurrency: number;
  trial_days: number;
  features: string[];
  sort_order: number;
}

export interface OrgSubscription {
  id: string;
  organization_id: string;
  plan_code: string;
  status: 'trialing' | 'active' | 'past_due' | 'canceled' | string;
  period_start: string;
  period_end: string;
  auto_overage: boolean;
  monthly_cap_micros: number;
  created_at: string;
  updated_at: string;
}

export interface UsageCharge {
  id: string;
  organization_id: string;
  project_id?: string;
  requirement_id?: string;
  job_id?: string;
  engine_code: string;
  engine_id?: string;
  phase: string;
  model: string;
  token_input: number;
  token_output: number;
  input_price_micros_per_million: number;
  output_price_micros_per_million: number;
  amount_micros: number;
  platform_cost_micros: number;
  idempotency_key: string;
  created_at: string;
}

export interface BillingSummary {
  plan: BillingPlan;
  subscription: OrgSubscription;
  period_start: string;
  period_end: string;
  used_micros: number;
  included_micros: number;
  overage_micros: number;
  remaining_micros: number;
  usage_percent: number;
  auto_overage: boolean;
  monthly_cap_micros: number;
  charges: UsageCharge[];
}

export interface PlatformEngineView {
  code: string;
  display_name: string;
  tier: string;
  enabled: boolean;
  configured: boolean;
  capabilities: string[];
}

export interface BillingCatalog {
  plans: BillingPlan[];
  engines: PlatformEngineView[];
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

export class ApiClientError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(code: string, message: string, status: number) {
    super(message);
    this.code = code;
    this.status = status;
  }
}

let unauthorizedHandler: (() => void) | null = null;

/**
 * 注册全局 401 未登录拦截回调（用于自动跳转登录页）。
 */
export function setUnauthorizedHandler(fn: () => void): void {
  unauthorizedHandler = fn;
}

/** 读取 CSRF 双提交 Cookie，并在写请求中回传 X-CSRF-Token 请求头。 */
function applyCSRFHeader(headers: Headers, method: string | undefined): void {
  const upper = (method ?? 'GET').toUpperCase();
  if (upper === 'GET' || upper === 'HEAD' || upper === 'OPTIONS') return;
  const match = document.cookie.split('; ').find((item) => item.startsWith('matrix_csrf='));
  const token = match ? decodeURIComponent(match.slice('matrix_csrf='.length)) : '';
  if (token && !headers.has('X-CSRF-Token')) {
    headers.set('X-CSRF-Token', token);
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  if (init?.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  applyCSRFHeader(headers, init?.method);
  const resp = await fetch(path, {
    credentials: 'include',
    ...init,
    headers,
  });
  const text = await resp.text();
  let parsed: unknown = null;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      throw new ApiClientError('INVALID_JSON', `响应解析失败 (${resp.status})`, resp.status);
    }
  }
  if (!resp.ok) {
    if (resp.status === 401 && !path.startsWith('/api/v1/auth/')) {
      unauthorizedHandler?.();
    }
    const errObj = (parsed as { error?: ApiErrorBody } | null)?.error;
    throw new ApiClientError(
      errObj?.code ?? `HTTP_${resp.status}`,
      errObj?.message ?? `请求失败 (${resp.status})`,
      resp.status
    );
  }
  // 204 No Content 等空响应体场景下 parsed 为 null，统一返回 undefined as T。
  const envelope = parsed as ApiResponse<T> | null;
  return envelope?.data as T;
}

export const api = {
  me: () => request<OrgContext>('/api/v1/auth/me'),
  /** 登录：账号属于多个组织且未指定组织时返回 requires_org_selection 与可选组织列表，不创建会话 */
  login: (email: string, password: string, organizationId?: string) =>
    request<LoginResult>('/api/v1/auth/login', {
      method: 'POST',
      body: JSON.stringify({
        email,
        password,
        ...(organizationId ? { organization_id: organizationId } : {}),
      }),
    }),
  logout: () =>
    request<{ ok: boolean }>('/api/v1/auth/logout', {
      method: 'POST',
    }),
  /** 忘记密码：发送一次性重置密码邮件（无论邮箱是否存在均返回成功） */
  forgotPassword: (email: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password/forgot', {
      method: 'POST',
      body: JSON.stringify({ email }),
    }),
  /** 使用激活/重置密码令牌设置新密码（账号本人操作，令牌一次性） */
  resetPassword: (token: string, password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password/reset', {
      method: 'POST',
      body: JSON.stringify({ token, password }),
    }),
  /** 账号本人修改密码（需校验当前密码，成功后吊销其他会话） */
  changePassword: (current_password: string, new_password: string) =>
    request<{ ok: boolean }>('/api/v1/auth/password/change', {
      method: 'POST',
      body: JSON.stringify({ current_password, new_password }),
    }),
  /** 账号本人修改显示名或登录邮箱（修改邮箱需校验当前密码） */
  updateProfile: (payload: { display_name?: string; email?: string; current_password?: string }) =>
    request<{ user_id: string; email: string; display_name: string }>('/api/v1/auth/profile', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  dashboard: () => request<DashboardSummary>('/api/v1/dashboard'),

  listProjects: () => request<Project[]>('/api/v1/projects'),
  createProject: (payload: {
    name?: string;
    slug?: string;
    description?: string;
    project_type?: 'web' | 'backend' | 'desktop' | 'cli' | 'general';
    managed_mode?: boolean;
    template_id?: string;
    detected_summary?: string;
    repo_provider?: string;
    repositories?: Array<{ name?: string; repo_url: string; mount_path: string; is_primary?: boolean }>;
    repo_auth_type?: string;
    repo_credential?: string;
    default_branch?: string;
    tech_stack?: string[];
    install_cmd?: string;
    build_cmd?: string;
    test_cmd?: string;
    deploy_provider?: 'docker_local' | 'docker_ssh';
    deploy_config?: {
      host?: string;
      port?: number;
      user?: string;
      credential?: string;
    };
    resources?: Array<{
      resource_type: 'database' | 'object_storage' | 'cache';
      name: string;
      engine: string;
      provision_mode: 'platform' | 'external';
      env_inject_key: string;
      external_url?: string;
    }>;
    style_preset_id?: string;
    style_brand_color?: string;
    style_density?: 'compact' | 'balanced' | 'spacious';
    style_preference_note?: string;
    style_source_project_id?: string;
  }) =>
    request<Project>('/api/v1/projects', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  testRepo: (
    repo_url: string,
    repo_auth_type?: string,
    repo_credential?: string,
    project_id?: string
  ) =>
    request<RepoTestResult>('/api/v1/projects/test-repo', {
      method: 'POST',
      body: JSON.stringify({ repo_url, repo_auth_type, repo_credential, project_id }),
    }),
  testSSH: (payload: {
    project_id?: string;
    host: string;
    port?: string;
    user?: string;
    credential?: string;
  }) =>
    request<SSHTestResult>('/api/v1/projects/test-ssh', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getProject: (id: string) => request<ProjectDetail>(`/api/v1/projects/${encodeURIComponent(id)}`),
  updateProject: (id: string, patch: Record<string, unknown>) =>
    request<Project>(`/api/v1/projects/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),

  addResource: (
    projectId: string,
    payload: {
      resource_type: string;
      name: string;
      engine: string;
      purpose?: string;
      provision_mode?: 'platform' | 'external';
      env_inject_key?: string;
    }
  ) =>
    request<ProjectResource>(`/api/v1/projects/${encodeURIComponent(projectId)}/resources`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  upsertEnvVar: (
    projectId: string,
    payload: { environment_id?: string; key: string; value: string; is_secret: boolean }
  ) =>
    request<ProjectEnvVar>(`/api/v1/projects/${encodeURIComponent(projectId)}/env-vars`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  setDeployTarget: (
    projectId: string,
    provider: 'docker_local' | 'docker_ssh'
  ) =>
    request<{ provider: string }>(`/api/v1/projects/${encodeURIComponent(projectId)}/deploy-target`, {
      method: 'PUT',
      body: JSON.stringify({ provider }),
    }),

  listRequirements: (projectId: string) =>
    request<Requirement[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/requirements`),
  clarifyRequirementDraft: (
    projectId: string,
    payload: { title: string; description: string; previous_answers?: Record<string, string> }
  ) =>
    request<RequirementDraftClarifyResult>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/requirements/clarify-draft`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      }
    ),
  retestRequirement: (reqId: string) =>
    request<{ job_id: string; status: string }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/retest`,
      { method: 'POST', body: '{}' }
    ),
  tryAcceptRequirement: (
    reqId: string,
    payload: { mode?: 'command' | 'http'; command?: string; method?: string; path?: string; body?: string }
  ) =>
    request<AcceptanceTrialResult>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/try-accept`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),
  createRequirement: (
    projectId: string,
    payload: {
      title: string;
      description: string;
      priority: 'P0' | 'P1' | 'P2';
      criteria: string[];
      start_now: boolean;
      attachments?: Array<{
        name: string;
        mime_type: string;
        kind: string;
        size_bytes: number;
        content_base64: string;
        extracted_text?: string;
      }>;
    }
  ) =>
    request<{ requirement: Requirement; job_id?: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/requirements`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      }
    ),
  getRequirement: (id: string) =>
    request<RequirementDetail>(`/api/v1/requirements/${encodeURIComponent(id)}`),
  transitionRequirement: (id: string, target_status: RequirementStatus, note = '') =>
    request<{ requirement: Requirement; job_id?: string }>(
      `/api/v1/requirements/${encodeURIComponent(id)}/transition`,
      {
        method: 'POST',
        body: JSON.stringify({ target_status, note }),
      }
    ),

  listJobs: () => request<Job[]>('/api/v1/jobs'),
  getJob: (id: string, since = 0) =>
    request<{ job: Job; logs: JobLog[] }>(`/api/v1/jobs/${encodeURIComponent(id)}?since=${since}`),
  cancelJob: (id: string) =>
    request<{ canceled: boolean }>(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' }),

  subscribeJobEvents: (
    jobId: string,
    onLog: (log: JobLog) => void,
    onDone: (job: Job) => void,
    onError?: () => void
  ): (() => void) => {
    const es = new EventSource(`/api/v1/jobs/${encodeURIComponent(jobId)}/events`, {
      withCredentials: true,
    });
    es.addEventListener('log', (evt) => {
      try {
        const log = JSON.parse((evt as MessageEvent<string>).data) as JobLog;
        onLog(log);
      } catch {
        // ignore malformed chunk
      }
    });
    es.addEventListener('done', (evt) => {
      try {
        const job = JSON.parse((evt as MessageEvent<string>).data) as Job;
        onDone(job);
      } finally {
        es.close();
      }
    });
    es.onerror = () => {
      es.close();
      onError?.();
    };
    return () => es.close();
  },

  triggerDeployment: (
    projectId: string,
    payload: {
      environment_id: string;
      version_tag: string;
      requirement_ids?: string[];
      rollback_of?: string;
    }
  ) =>
    request<Deployment>(`/api/v1/projects/${encodeURIComponent(projectId)}/deployments`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  getOrgSettings: () => request<OrgSettingsMap>('/api/v1/org/settings'),
  updateOrgSettings: (patch: OrgSettingsMap) =>
    request<OrgSettingsMap>('/api/v1/org/settings', {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  listLLMProviders: () => request<OrgLLMProvider[]>('/api/v1/org/llm-providers'),
  createLLMProvider: (payload: {
    provider_type: 'openai_compat' | 'anthropic' | 'gemini';
    display_name: string;
    base_url: string;
    default_model: string;
    api_key: string;
    is_default: boolean;
  }) =>
    request<OrgLLMProvider>('/api/v1/org/llm-providers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  deleteLLMProvider: (id: string) =>
    request<{ deleted: boolean }>(`/api/v1/org/llm-providers/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  testLLMProvider: (payload: {
    provider_id?: string;
    provider_type?: 'openai_compat' | 'anthropic' | 'gemini';
    base_url?: string;
    default_model?: string;
    api_key?: string;
  }) =>
    request<{
      ok: boolean;
      latency_ms: number;
      model: string;
      reply?: string;
      message: string;
    }>('/api/v1/org/llm-providers/test', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listSecrets: () => request<SecretMeta[]>('/api/v1/org/secrets'),
  upsertSecret: (payload: { scope: string; kind?: string; name: string; value: string }) =>
    request<SecretMeta>('/api/v1/org/secrets', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  listMembers: () => request<OrgMember[]>('/api/v1/org/members'),
  /** 组织管理员为未注册邮箱开户并建立成员关系（账号待激活，密码由本人在激活邮件中设置） */
  createOrgMemberAccount: (payload: CreateOrgMemberAccountPayload) =>
    request<OrgMember>('/api/v1/org/members', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 为仍处于待激活状态的成员重新发送激活邮件 */
  resendOrgMemberActivation: (userId: string) =>
    request<{ ok: boolean }>(`/api/v1/org/members/${encodeURIComponent(userId)}/activation`, {
      method: 'POST',
    }),
  getBillingCatalog: () => request<BillingCatalog>('/api/v1/billing/plans'),
  getBillingSummary: () => request<BillingSummary>('/api/v1/billing/summary'),
  changeSubscription: (payload: { plan_code?: string; auto_overage?: boolean; monthly_cap_micros?: number }) =>
    request<BillingSummary>('/api/v1/billing/subscription', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  aiAssist: (payload: {
    prompt: string;
    project_id?: string;
    history?: Array<{ role: 'user' | 'assistant'; content: string }>;
  }) =>
    request<{
      reply: string;
      provider: string;
      model: string;
      token_input: number;
      token_output: number;
    }>('/api/v1/ai/assist', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 按业务域（requirement / deployment）查询绑定的通用 Agent Session */
  getAgentSessionByScope: (scopeType: 'requirement' | 'deployment', scopeId: string) =>
    request<AgentSessionResponse>(
      `/api/v1/agent-sessions/by-scope?scope_type=${encodeURIComponent(scopeType)}&scope_id=${encodeURIComponent(scopeId)}`
    ),

  /** 按会话 ID 查询通用 Agent Session */
  getAgentSession: (sessionId: string) =>
    request<AgentSessionResponse>(`/api/v1/agent-sessions/${encodeURIComponent(sessionId)}`),

  /** 确认实施方案并唤醒挂起的 Agent Session 继续执行 */
  approveAgentPlan: (sessionId: string, note = '') =>
    request<{ session: AgentSession; job_id: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/approve-plan`,
      { method: 'POST', body: JSON.stringify({ note }) }
    ),

  /** 对实施方案提出调整意见并让 Agent 修订 */
  reviseAgentPlan: (sessionId: string, feedback: string) =>
    request<{ session: AgentSession; job_id: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/revise-plan`,
      { method: 'POST', body: JSON.stringify({ feedback }) }
    ),

  /** 回答 Agent ask_user 提出的澄清问题并恢复执行 */
  answerAgentQuestion: (sessionId: string, answer: string) =>
    request<{ session: AgentSession; job_id: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/answer`,
      { method: 'POST', body: JSON.stringify({ answer }) }
    ),

  /** 向运行中的 Agent Session 实时注入纠偏指令 */
  steerAgentSession: (sessionId: string, instruction: string) =>
    request<{ injected?: boolean; session?: AgentSession; job_id?: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/steer`,
      { method: 'POST', body: JSON.stringify({ instruction }) }
    ),

  /** 停止会话并保存检查点 */
  stopAgentSession: (sessionId: string) =>
    request<{ stopped: boolean; session_id: string }>(
      `/api/v1/agent-sessions/${encodeURIComponent(sessionId)}/stop`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  // --- 需求协作、通知、项目记忆/域名、团队治理、Git PR 与 MCP API ---

  /** 获取零配置全托管项目内置模板列表 */
  listProjectTemplates: () => request<ProjectTemplate[]>('/api/v1/project-templates'),

  /** 探测外部 Git 仓库的技术栈、构建命令与核心功能摘要 */
  detectExternalRepo: (payload: { repo_url: string; branch?: string; token?: string }) =>
    request<RepoDetectResult>('/api/v1/projects/detect-repo', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 获取需求多模态附件列表 */
  listRequirementAttachments: (reqId: string) =>
    request<RequirementAttachment[]>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments`),

  /** 上传需求多模态附件（参考截图/原型/PRD） */
  createRequirementAttachment: (
    reqId: string,
    payload: {
      name: string;
      mime_type: string;
      kind: 'image' | 'mockup' | 'prd' | 'doc';
      size_bytes: number;
      content_base64?: string;
      extracted_text?: string;
    }
  ) =>
    request<RequirementAttachment>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 删除需求附件 */
  deleteRequirementAttachment: (reqId: string, attId: string) =>
    request<void>(`/api/v1/requirements/${encodeURIComponent(reqId)}/attachments/${encodeURIComponent(attId)}`, {
      method: 'DELETE',
    }),

  /** 触发 AI 需求澄清并生成结构化 PRD 与验收标准草案 */
  clarifyRequirement: (reqId: string, answers?: string) =>
    request<ClarifyPRDResponse>(`/api/v1/requirements/${encodeURIComponent(reqId)}/clarify`, {
      method: 'POST',
      body: JSON.stringify({ answers: answers ?? '' }),
    }),

  /** 确认结构化 PRD 并可选直接启动 AI 开发 */
  confirmRequirementPRD: (
    reqId: string,
    payload: { clarified_prd: string; criteria: string[]; start_develop: boolean }
  ) =>
    request<{ requirement: Requirement; job_id: string }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/confirm-prd`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 整表保存用户编辑后的验收标准（新增 / 修改 / 删除 / 排序） */
  replaceAcceptanceItems: (reqId: string, items: Array<{ id?: string; title: string }>) =>
    request<{ check_items: AcceptanceCheckItem[] }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/acceptance-items`,
      { method: 'PUT', body: JSON.stringify({ items }) }
    ),

  /** 对单条验收标准做人工签核（通过 / 不通过 / 撤销签核） */
  signOffAcceptanceItem: (
    reqId: string,
    itemId: string,
    payload: { verdict: 'pending' | 'passed' | 'failed'; note?: string }
  ) =>
    request<{ item: AcceptanceCheckItem }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/acceptance-items/${encodeURIComponent(itemId)}/signoff`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 获取预览页可视化标注列表 */
  listPreviewAnnotations: (reqId: string) =>
    request<PreviewAnnotation[]>(`/api/v1/requirements/${encodeURIComponent(reqId)}/annotations`),

  /** 在预览页新增一条可视化点选标注 */
  createPreviewAnnotation: (
    reqId: string,
    payload: {
      selector?: string;
      element_label?: string;
      page_url?: string;
      pos_x: number;
      pos_y: number;
      comment: string;
    }
  ) =>
    request<PreviewAnnotation>(`/api/v1/requirements/${encodeURIComponent(reqId)}/annotations`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 将所有未处理的预览标注打包交给 AI 执行下一轮修改 */
  applyPreviewAnnotations: (reqId: string) =>
    request<{ requirement: Requirement; job_id: string; applied_count: number }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/annotations/apply`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  /** 获取项目的外部免登录预览分享链接 */
  listPreviewShareLinks: (projectId: string) =>
    request<PreviewShareLink[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/share-links`),

  /** 生成带有效期的外部免登录预览分享链接 */
  createPreviewShareLink: (
    projectId: string,
    payload: { requirement_id?: string; sandbox_id?: string; label?: string; expires_hours?: number }
  ) =>
    request<{ link: PreviewShareLink; share_url: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/share-links`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 撤销外部预览分享链接 */
  deletePreviewShareLink: (linkId: string) =>
    request<void>(`/api/v1/share-links/${encodeURIComponent(linkId)}`, { method: 'DELETE' }),

  /** 获取站内异步通知列表与未读数 */
  listNotifications: () => request<{ items: NotificationItem[]; unread_count: number }>('/api/v1/notifications'),

  /** 标记单条或全部站内通知为已读 */
  markNotificationsRead: (notificationId?: string) =>
    request<{ ok: boolean }>('/api/v1/notifications/read', {
      method: 'POST',
      body: JSON.stringify({ notification_id: notificationId ?? '' }),
    }),

  /** 获取组织外部通知渠道列表 */
  listNotificationChannels: () => request<NotificationChannel[]>('/api/v1/org/notification-channels'),

  /** 新增外部通知渠道（飞书/钉钉/企微/Slack/Webhook） */
  createNotificationChannel: (payload: {
    channel_type: 'feishu' | 'dingtalk' | 'wecom' | 'slack' | 'webhook';
    name: string;
    webhook_url: string;
    events?: string[];
  }) =>
    request<NotificationChannel>('/api/v1/org/notification-channels', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 测试外部通知渠道连通性 */
  testNotificationChannel: (channelId: string) =>
    request<{ ok: boolean }>(`/api/v1/org/notification-channels/${encodeURIComponent(channelId)}/test`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /** 删除外部通知渠道 */
  deleteNotificationChannel: (channelId: string) =>
    request<void>(`/api/v1/org/notification-channels/${encodeURIComponent(channelId)}`, { method: 'DELETE' }),

  /** 获取项目长期记忆与设计规范列表 */
  listProjectMemories: (projectId: string) =>
    request<ProjectMemory[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/memories`),

  /** 新增项目长期记忆或设计规范 */
  createProjectMemory: (
    projectId: string,
    payload: { category: ProjectMemory['category']; title: string; content: string; pinned?: boolean }
  ) =>
    request<ProjectMemory>(`/api/v1/projects/${encodeURIComponent(projectId)}/memories`, {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 删除项目长期记忆 */
  deleteProjectMemory: (projectId: string, memId: string) =>
    request<void>(`/api/v1/projects/${encodeURIComponent(projectId)}/memories/${encodeURIComponent(memId)}`, {
      method: 'DELETE',
    }),

  /** 获取项目自定义域名列表 */
  listProjectDomains: (projectId: string) =>
    request<ProjectDomain[]>(`/api/v1/projects/${encodeURIComponent(projectId)}/domains`),

  /** 绑定项目自定义域名并生成自动 HTTPS 配置 */
  createProjectDomain: (
    projectId: string,
    payload: { hostname: string; tls_mode?: 'auto_https' | 'manual' | 'http'; target_upstream?: string }
  ) =>
    request<{ domain: ProjectDomain; caddy_snippet: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/domains`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 解绑项目自定义域名 */
  deleteProjectDomain: (projectId: string, domainId: string) =>
    request<void>(`/api/v1/projects/${encodeURIComponent(projectId)}/domains/${encodeURIComponent(domainId)}`, {
      method: 'DELETE',
    }),

  /** 获取已发布应用的实时运行日志 */
  getRuntimeLogs: (projectId: string) =>
    request<{ container: string; source: string; logs: string }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/runtime-logs`
    ),

  /** 触发 AI 诊断线上报错并可选自动创建修复需求 */
  diagnoseRuntimeError: (projectId: string, payload: { error_log: string; create_requirement: boolean }) =>
    request<{ diagnosis: string; requirement?: Requirement | null }>(
      `/api/v1/projects/${encodeURIComponent(projectId)}/diagnose`,
      { method: 'POST', body: JSON.stringify(payload) }
    ),

  /** 获取当前用户归属的所有组织 */
  listUserOrgs: () => request<Array<{ id: string; slug: string; name: string }>>('/api/v1/auth/orgs'),

  /** 切换当前激活组织 */
  switchOrg: (organizationId: string) =>
    request<{ ok: boolean; organization_id: string }>('/api/v1/auth/switch-org', {
      method: 'POST',
      body: JSON.stringify({ organization_id: organizationId }),
    }),

  /** 获取组织成员邀请列表 */
  listOrgInvitations: () => request<OrgInvitation[]>('/api/v1/org/invitations'),

  /** 创建组织成员邀请 */
  createOrgInvitation: (payload: { email: string; role: 'admin' | 'member' }) =>
    request<OrgInvitation>('/api/v1/org/invitations', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 通过邀请码加入组织 */
  acceptOrgInvitation: (inviteCode: string) =>
    request<OrgInvitation>('/api/v1/org/invitations/accept', {
      method: 'POST',
      body: JSON.stringify({ invite_code: inviteCode }),
    }),

  /** 撤销组织邀请 */
  revokeOrgInvitation: (inviteId: string) =>
    request<void>(`/api/v1/org/invitations/${encodeURIComponent(inviteId)}`, { method: 'DELETE' }),

  /** 调整组织成员角色 */
  updateOrgMemberRole: (userId: string, role: 'owner' | 'admin' | 'member') =>
    request<{ ok: boolean }>(`/api/v1/org/members/${encodeURIComponent(userId)}/role`, {
      method: 'PATCH',
      body: JSON.stringify({ role }),
    }),

  /** 获取组织操作审计日志 */
  listAuditLogs: () => request<AuditLogItem[]>('/api/v1/org/audit-logs'),

  /** 获取组织角色与权限矩阵说明（只读，所有成员可查看） */
  getOrgRoles: () => request<OrgRolesReadonly>('/api/v1/org/roles'),

  // --- 平台管理端（系统管理员） ---
  adminOverview: () => request<AdminOverview>('/api/v1/admin/overview'),
  adminListOrgs: (q = '') =>
    request<AdminOrg[]>(q ? `/api/v1/admin/orgs?q=${encodeURIComponent(q)}` : '/api/v1/admin/orgs'),
  adminGetOrg: (id: string) => request<AdminOrg>(`/api/v1/admin/orgs/${encodeURIComponent(id)}`),
  adminCreateOrg: (payload: CreateAdminOrgPayload) =>
    request<AdminOrg>('/api/v1/admin/orgs', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  adminUpdateOrg: (id: string, payload: AdminOrgPatch) =>
    request<AdminOrg>(`/api/v1/admin/orgs/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  adminDeleteOrg: (id: string, reason: string) =>
    request<void>(`/api/v1/admin/orgs/${encodeURIComponent(id)}?reason=${encodeURIComponent(reason)}`, {
      method: 'DELETE',
    }),
  adminListUsers: (q = '') =>
    request<AdminUser[]>(q ? `/api/v1/admin/users?q=${encodeURIComponent(q)}` : '/api/v1/admin/users'),
  adminCreateUser: (payload: CreateAdminUserPayload) =>
    request<AdminUser>('/api/v1/admin/users', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  adminUpdateUser: (id: string, payload: AdminUserPatch) =>
    request<AdminUser>(`/api/v1/admin/users/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  adminDeleteUser: (id: string, reason: string) =>
    request<void>(`/api/v1/admin/users/${encodeURIComponent(id)}?reason=${encodeURIComponent(reason)}`, {
      method: 'DELETE',
    }),
  adminSendUserPasswordReset: (id: string, reason: string) =>
    request<{ ok: boolean }>(`/api/v1/admin/users/${encodeURIComponent(id)}/password-reset`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    }),
  adminGetAuthz: () => request<AuthzMatrix>('/api/v1/admin/authz'),
  adminSaveAuthz: (payload: AdminAuthzSavePayload) =>
    request<AuthzMatrix>('/api/v1/admin/authz', {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),
  adminListAuthzRevisions: () => request<AuthzRevision[]>('/api/v1/admin/authz/revisions'),
  adminRollbackAuthz: (revisionId: string, reason: string) =>
    request<AuthzMatrix>(`/api/v1/admin/authz/revisions/${encodeURIComponent(revisionId)}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    }),
  adminListAudit: (limit = 100) => request<PlatformAuditLog[]>(`/api/v1/admin/audit?limit=${limit}`),

  /** 为外部 Git 需求自动创建 Pull Request */
  createRequirementPR: (reqId: string) =>
    request<{ pr: { pr_number: number; pr_url: string; state: string }; requirement: Requirement }>(
      `/api/v1/requirements/${encodeURIComponent(reqId)}/pr`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  /** 将验收通过的需求 PR 合并至主分支 */
  mergeRequirementPR: (reqId: string) =>
    request<{ merged: boolean }>(`/api/v1/requirements/${encodeURIComponent(reqId)}/pr/merge`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  /** 获取已配置的 MCP 外部工具服务列表 */
  listMCPServers: (projectId?: string) =>
    request<MCPServer[]>(
      projectId ? `/api/v1/mcp-servers?project_id=${encodeURIComponent(projectId)}` : '/api/v1/mcp-servers'
    ),

  /** 新增 MCP 外部工具服务（支持 Streamable HTTP / SSE / Owner Stdio，凭据自动 AES-256-GCM 加密） */
  createMCPServer: (payload: {
    project_id?: string;
    name: string;
    transport?: 'streamable_http' | 'sse' | 'stdio';
    endpoint_url?: string;
    command?: string;
    args?: string[];
    auth_header?: string;
    env?: Record<string, string>;
  }) =>
    request<MCPServer>('/api/v1/mcp-servers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),

  /** 探测 MCP Server 并刷新远端 Tools 与 Resources 目录 */
  discoverMCPServer: (serverId: string) =>
    request<{ tools: MCPToolMeta[]; resources?: MCPResourceMeta[]; checked_at: string }>(
      `/api/v1/mcp-servers/${encodeURIComponent(serverId)}/discover`,
      { method: 'POST', body: JSON.stringify({}) }
    ),

  /** 删除 MCP 外部工具服务 */
  deleteMCPServer: (serverId: string) =>
    request<void>(`/api/v1/mcp-servers/${encodeURIComponent(serverId)}`, { method: 'DELETE' }),

  /** 获取平台预置的企业级可视化产品风格样板 */
  listStylePresets: () => request<StylePreset[]>('/api/v1/style-presets'),

  /** 查询项目当前产品风格配置 */
  getProjectStyle: (projectId: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style`),

  /** 保存项目产品风格（支持选用样板、微调品牌色/松紧度/参考图或一键复制已有项目） */
  updateProjectStyle: (
    projectId: string,
    payload: {
      preset_id?: string;
      brand_color?: string;
      density?: 'compact' | 'balanced' | 'spacious';
      preference_note?: string;
      reference_images?: StyleReferenceImage[];
      source_project_id?: string;
      compiled_spec_md?: string;
      skip_ai_compile?: boolean;
    }
  ) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    }),

  /** 用自然语言大白话微调项目产品风格，由 AI 自动更新底层规范 */
  refineProjectStyle: (projectId: string, feedback: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style/refine`, {
      method: 'POST',
      body: JSON.stringify({ feedback }),
    }),

  /** 从已有代码仓库自动识别并提炼当前项目的企业级产品风格 */
  extractProjectStyle: (projectId: string) =>
    request<ProjectStyle>(`/api/v1/projects/${encodeURIComponent(projectId)}/style/extract`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),

  aiAssistStream: async (
    payload: {
      prompt: string;
      project_id?: string;
      history?: Array<{ role: 'user' | 'assistant'; content: string }>;
    },
    onDelta: (delta: { kind: string; text: string }) => void,
    onDone?: (info: { mutated?: boolean }) => void
  ): Promise<void> => {
    const streamHeaders = new Headers({ 'Content-Type': 'application/json' });
    applyCSRFHeader(streamHeaders, 'POST');
    const resp = await fetch('/api/v1/ai/assist/stream', {
      method: 'POST',
      credentials: 'include',
      headers: streamHeaders,
      body: JSON.stringify(payload),
    });
    if (!resp.ok || !resp.body) {
      throw new ApiClientError(`HTTP_${resp.status}`, `流式请求失败 (${resp.status})`, resp.status);
    }
    const reader = resp.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '';
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buffer += decoder.decode(value, { stream: true });
      const blocks = buffer.split('\n\n');
      buffer = blocks.pop() ?? '';
      for (const block of blocks) {
        let evName = 'message';
        let dataStr = '';
        for (const line of block.split('\n')) {
          if (line.startsWith('event:')) evName = line.slice(6).trim();
          else if (line.startsWith('data:')) dataStr += line.slice(5).trim();
        }
        if (!dataStr) continue;
        const parsed = JSON.parse(dataStr) as { kind?: string; text?: string; message?: string; mutated?: boolean };
        if (evName === 'delta' && parsed.text) {
          onDelta({ kind: parsed.kind ?? 'text', text: parsed.text });
        } else if (evName === 'done') {
          onDone?.({ mutated: Boolean(parsed.mutated) });
        } else if (evName === 'error') {
          throw new Error(parsed.message || '流式对话失败');
        }
      }
    }
  },
};
