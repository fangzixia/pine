/**
 * 认证会话、权限矩阵、组织治理、密钥库、Token 统计与平台管理端领域类型定义。
 */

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
  /** 托管应用独立泛域名基础域（可选，配置 PINE_APP_BASE_DOMAIN 时返回）。 */
  app_base_domain?: string;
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

export interface AuthzPermissionNode {
  key: string;
  kind: 'group' | 'permission' | string;
  label: string;
  permission_code?: string;
  children?: AuthzPermissionNode[];
}

export interface AuthzMatrix {
  roles: AuthzRole[];
  permissions: AuthzPermission[];
  permission_tree: AuthzPermissionNode[];
  direct: Record<string, string[]>;
  effective: Record<string, string[]>;
  locked_owner: string[];
  version: number;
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
  permission_tree: AuthzPermissionNode[];
  effective: Record<string, string[]>;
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
  token_total: number;
}

export interface AdminOrg {
  id: string;
  slug: string;
  name: string;
  status: 'active' | 'suspended' | string;
  suspended_reason?: string;
  member_count: number;
  project_count: number;
  max_projects?: number;
  daily_token_limit?: number;
  max_active_sandboxes?: number;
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
  max_projects?: number;
  daily_token_limit?: number;
  max_active_sandboxes?: number;
  reason?: string;
}

export interface CreateAdminOrgPayload {
  name: string;
  slug: string;
  owner_email?: string;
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
  reason?: string;
  confirm?: boolean;
}

export type OrgSettingsMap = Record<string, unknown>;

export type LLMProviderType = 'openai_compat' | 'openai_chat' | 'anthropic' | 'gemini';

/** 系统级 AI 引擎类型（五者平级，可互相替换） */
export type SystemAIEngine = 'builtin' | 'codex' | 'antigravity' | 'codebuddy' | 'cursor';

export type CodexAuthMode = 'oauth' | 'api_key' | 'azure';
export type AntigravityAuthMode = 'oauth_bundle' | 'adc' | 'api_key';
export type AntigravityGCPLocation = 'global' | 'us' | 'eu';
export type CodeBuddyAuthMode = 'api_key' | 'auth_token';
export type CodeBuddyInternetEnv = 'internal' | 'global' | 'cloudhosted' | 'selfhosted' | 'ioa';
export type CursorAuthMode = 'api_key';

export interface CodexDeviceStartResponse {
  device_auth_id: string;
  user_code: string;
  verification_url: string;
  interval_seconds: number;
  expires_in: number;
}

export interface AntigravityOAuthStartResponse {
  session_id: string;
  auth_url: string;
  expires_in: number;
}

export interface EngineModelOption {
  id: string;
  label: string;
  description?: string;
}

export interface BuiltinEngineStatus {
  ready: boolean;
  provider_name: string;
  model: string;
  provider_count: number;
}

export interface CodexEngineStatus {
  ready: boolean;
  auth_mode: CodexAuthMode;
  account_email: string;
  expires_at: string;
  updated_at: string;
  model: string;
  reasoning_effort?: string;
  base_url?: string;
  openai_org?: string;
  openai_project?: string;
  azure_api_version?: string;
  installed?: boolean;
  cli_version?: string;
  version_checked_at?: string;
  available_models?: EngineModelOption[];
  models_source?: 'live' | 'catalog';
}

export interface AntigravityEngineStatus {
  ready: boolean;
  auth_mode: AntigravityAuthMode;
  source: string;
  model: string;
  reasoning_effort?: string;
  updated_at: string;
  has_gemini_api_key: boolean;
  gcp_project?: string;
  gcp_location?: AntigravityGCPLocation;
  adc_type?: string;
  adc_account?: string;
  installed?: boolean;
  cli_version?: string;
  version_checked_at?: string;
  available_models?: EngineModelOption[];
  models_source?: 'live' | 'catalog';
}

export interface CodeBuddyEngineStatus {
  ready: boolean;
  auth_mode: CodeBuddyAuthMode;
  internet_env: CodeBuddyInternetEnv;
  base_url?: string;
  model: string;
  reasoning_effort?: string;
  updated_at: string;
  installed?: boolean;
  cli_version?: string;
  version_checked_at?: string;
  available_models?: EngineModelOption[];
  models_source?: 'live' | 'catalog';
  available_models_by_env?: Record<string, EngineModelOption[]>;
}

export interface CursorEngineStatus {
  ready: boolean;
  auth_mode: CursorAuthMode;
  model: string;
  reasoning_effort?: string;
  updated_at: string;
  installed?: boolean;
  cli_version?: string;
  version_checked_at?: string;
  available_models?: EngineModelOption[];
  models_source?: 'live' | 'catalog';
}

export interface AIEnginesStatus {
  active_engine: SystemAIEngine;
  builtin: BuiltinEngineStatus;
  codex: CodexEngineStatus;
  antigravity: AntigravityEngineStatus;
  codebuddy: CodeBuddyEngineStatus;
  cursor: CursorEngineStatus;
}

export interface CodexDevicePollResponse {
  status: 'pending' | 'authorized';
  message: string;
  account_email?: string;
  engines?: AIEnginesStatus;
}

export interface OrgLLMProvider {
  id: string;
  organization_id: string;
  provider_type: LLMProviderType;
  display_name: string;
  base_url: string;
  default_model: string;
  secret_id: string;
  is_default: boolean;
  enable_web_search: boolean;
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
  /** 已有平台账号，已发出组织加入邀请待对方本人同意 */
  invitation_pending?: boolean;
  joined_at: string;
}

export interface OrgInvitation {
  id: string;
  organization_id: string;
  organization_name?: string;
  organization_slug?: string;
  email: string;
  role: 'admin' | 'member' | string;
  invite_code: string;
  status: string;
  expires_at: string;
  created_at: string;
}

export interface CreateOrgMemberAccountPayload {
  email: string;
  display_name?: string;
  /** 开户时分配的组织角色（管理员/成员，默认成员；权限随角色自动生效） */
  role?: 'admin' | 'member';
  reason?: string;
}

export interface TokenUsageEvent {
  id: string;
  organization_id: string;
  project_id?: string;
  requirement_id?: string;
  job_id?: string;
  phase: string;
  provider: string;
  model: string;
  token_input: number;
  token_output: number;
  duration_ms: number;
  created_at: string;
}

export interface TokenPhaseStat {
  phase: string;
  calls: number;
  token_input: number;
  token_output: number;
  token_total: number;
}

export interface TokenDailyStat {
  date: string;
  calls: number;
  token_input: number;
  token_output: number;
  token_total: number;
}

export interface TokenSummary {
  period_start: string;
  period_end: string;
  total_input: number;
  total_output: number;
  total_tokens: number;
  call_count: number;
  daily_trend: TokenDailyStat[];
  by_phase: TokenPhaseStat[];
  events: TokenUsageEvent[];
}
