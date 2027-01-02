/**
 * 认证自服务、组织治理、通知渠道、审计日志与平台管理端接口模块。
 */

import { request } from './http';
import type {
  AIEnginesStatus,
  AdminAuthzSavePayload,
  AdminOrg,
  AdminOrgPatch,
  AdminOverview,
  AdminUser,
  AdminUserPatch,
  AntigravityAuthMode,
  AntigravityGCPLocation,
  AntigravityOAuthStartResponse,
  AuthzMatrix,
  AuthzRevision,
  CodeBuddyAuthMode,
  CodeBuddyInternetEnv,
  CodexAuthMode,
  CodexDevicePollResponse,
  CodexDeviceStartResponse,
  CursorAuthMode,
  CreateAdminOrgPayload,
  CreateAdminUserPayload,
  CreateOrgMemberAccountPayload,
  EngineModelOption,
  LoginResult,
  LLMProviderType,
  OrgContext,
  OrgInvitation,
  OrgLLMProvider,
  OrgMember,
  OrgRolesReadonly,
  OrgSettingsMap,
  PlatformAuditLog,
  SecretMeta,
  TokenSummary,
} from './types-admin';
import type { AuditLogItem, NotificationChannel, NotificationItem } from './types-project';

export const authAndAdminApi = {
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

  /** 获取当前用户归属的所有组织 */
  listUserOrgs: () => request<Array<{ id: string; slug: string; name: string }>>('/api/v1/auth/orgs'),
  /** 获取当前登录账号待确认的跨组织加入邀请 */
  listMyInvitations: () => request<OrgInvitation[]>('/api/v1/auth/invitations'),
  /** 接受组织加入邀请 */
  acceptOrgInvitation: (code: string) =>
    request<OrgInvitation>(`/api/v1/auth/invitations/${encodeURIComponent(code)}/accept`, {
      method: 'POST',
    }),
  /** 拒绝组织加入邀请 */
  declineOrgInvitation: (code: string) =>
    request<{ ok: boolean }>(`/api/v1/auth/invitations/${encodeURIComponent(code)}/decline`, {
      method: 'POST',
    }),
  /** 切换当前激活组织 */
  switchOrg: (organizationId: string) =>
    request<{ ok: boolean; organization_id: string }>('/api/v1/auth/switch-org', {
      method: 'POST',
      body: JSON.stringify({ organization_id: organizationId }),
    }),

  getOrgSettings: () => request<OrgSettingsMap>('/api/v1/org/settings'),
  updateOrgSettings: (patch: OrgSettingsMap) =>
    request<OrgSettingsMap>('/api/v1/org/settings', {
      method: 'PATCH',
      body: JSON.stringify(patch),
    }),
  listLLMProviders: () => request<OrgLLMProvider[]>('/api/v1/org/llm-providers'),
  createLLMProvider: (payload: {
    provider_type: LLMProviderType;
    display_name: string;
    base_url: string;
    default_model: string;
    api_key: string;
    is_default: boolean;
    enable_web_search: boolean;
  }) =>
    request<OrgLLMProvider>('/api/v1/org/llm-providers', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  updateLLMProvider: (id: string, payload: { enable_web_search: boolean }) =>
    request<OrgLLMProvider>(`/api/v1/org/llm-providers/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  deleteLLMProvider: (id: string) =>
    request<{ deleted: boolean }>(`/api/v1/org/llm-providers/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    }),
  testLLMProvider: (payload: {
    provider_id?: string;
    provider_type?: LLMProviderType;
    base_url?: string;
    default_model?: string;
    api_key?: string;
    enable_web_search?: boolean;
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
  /** 实时自动拉取指定模型渠道端点可用的对话/编程模型列表 */
  listLLMProviderModels: (payload: {
    provider_type: LLMProviderType;
    base_url?: string;
    api_key?: string;
  }) =>
    request<{ ok: boolean; models: EngineModelOption[]; error?: string }>('/api/v1/org/llm-providers/models', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 查询五个平级系统 AI 引擎（builtin / codex / antigravity / codebuddy / cursor）的激活态、CLI 版本与可选模型 */
  getAIEnginesStatus: (refresh = false) =>
    request<AIEnginesStatus>(`/api/v1/org/ai-engines/status${refresh ? '?refresh=1' : ''}`),
  /** 在组织共享缓存卷内一键预安装或升级指定外部系统引擎 CLI 至最新版本 */
  installAIEngineCLI: (engine: 'codex' | 'antigravity' | 'codebuddy' | 'cursor') =>
    request<AIEnginesStatus>(`/api/v1/org/ai-engines/${encodeURIComponent(engine)}/install`, {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  /** 启动 OpenAI Codex 系统引擎的设备码 OAuth 授权 */
  startCodexEngineDeviceAuth: () =>
    request<CodexDeviceStartResponse>('/api/v1/org/ai-engines/codex/device/start', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  /** 轮询 OpenAI Codex 设备码授权状态，确认后自动加密托管凭据 */
  pollCodexEngineDeviceAuth: (payload: {
    device_auth_id: string;
    user_code: string;
    model?: string;
    activate?: boolean;
  }) =>
    request<CodexDevicePollResponse>('/api/v1/org/ai-engines/codex/device/poll', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 加密保存 OpenAI Codex 系统引擎凭据（ChatGPT auth.json / OpenAI API Key / Azure OpenAI） */
  saveCodexEngineCredentials: (payload: {
    auth_mode: CodexAuthMode;
    credentials: string;
    model?: string;
    base_url?: string;
    openai_org?: string;
    openai_project?: string;
    azure_api_version?: string;
    activate?: boolean;
  }) =>
    request<AIEnginesStatus>('/api/v1/org/ai-engines/codex/credentials', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 启动 Google Antigravity 无头 OAuth 订阅授权，返回官方 Google 授权链接 */
  startAntigravityOAuth: () =>
    request<AntigravityOAuthStartResponse>('/api/v1/org/ai-engines/antigravity/oauth/start', {
      method: 'POST',
      body: JSON.stringify({}),
    }),
  /** 提交 Google OAuth 授权码（或完整回调 URL），自动校验并加密托管订阅凭据 */
  completeAntigravityOAuth: (payload: {
    session_id: string;
    code: string;
    model?: string;
    activate?: boolean;
  }) =>
    request<AIEnginesStatus>('/api/v1/org/ai-engines/antigravity/oauth/complete', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 取消进行中的 Google Antigravity 无头 OAuth 授权并销毁临时容器 */
  cancelAntigravityOAuth: (sessionId: string) =>
    request<{ canceled: boolean }>('/api/v1/org/ai-engines/antigravity/oauth/cancel', {
      method: 'POST',
      body: JSON.stringify({ session_id: sessionId }),
    }),
  /** 加密保存 Google Antigravity 系统引擎凭据（订阅凭据包 / GCP ADC / Gemini API Key） */
  saveAntigravityEngineCredentials: (payload: {
    auth_mode: AntigravityAuthMode;
    credentials: string;
    model?: string;
    gcp_project?: string;
    gcp_location?: AntigravityGCPLocation;
    activate?: boolean;
  }) =>
    request<AIEnginesStatus>('/api/v1/org/ai-engines/antigravity/credentials', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 加密保存 CodeBuddy Code 系统引擎凭据（API Key / OAuth Bearer Token） */
  saveCodeBuddyEngineCredentials: (payload: {
    auth_mode: CodeBuddyAuthMode;
    credentials: string;
    internet_env?: CodeBuddyInternetEnv;
    base_url?: string;
    model?: string;
    activate?: boolean;
  }) =>
    request<AIEnginesStatus>('/api/v1/org/ai-engines/codebuddy/credentials', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 加密保存 Cursor CLI 系统引擎凭据（CURSOR_API_KEY） */
  saveCursorEngineCredentials: (payload: {
    auth_mode?: CursorAuthMode;
    credentials: string;
    model?: string;
    activate?: boolean;
  }) =>
    request<AIEnginesStatus>('/api/v1/org/ai-engines/cursor/credentials', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 解绑并删除指定系统 AI 引擎（codex / antigravity / codebuddy / cursor）的托管凭据 */
  deleteAIEngineCredentials: (engine: 'codex' | 'antigravity' | 'codebuddy' | 'cursor') =>
    request<AIEnginesStatus>(`/api/v1/org/ai-engines/${encodeURIComponent(engine)}/credentials`, {
      method: 'DELETE',
    }),
  listSecrets: () => request<SecretMeta[]>('/api/v1/org/secrets'),
  /** 获取组织共享密钥池元数据（scope=org, kind=env_secret），供项目环境变量引用选择 */
  listSharedOrgSecrets: () => request<SecretMeta[]>('/api/v1/org/secrets/shared'),
  upsertSecret: (payload: { scope: string; kind?: string; name: string; value: string }) =>
    request<SecretMeta>('/api/v1/org/secrets', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  /** 删除组织共享密钥池中的通用密钥（kind=env_secret） */
  deleteSecret: (id: string) =>
    request<{ deleted: boolean }>(`/api/v1/org/secrets/${encodeURIComponent(id)}`, {
      method: 'DELETE',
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
  /** 调整组织成员角色 */
  updateOrgMemberRole: (userId: string, role: 'owner' | 'admin' | 'member') =>
    request<{ ok: boolean }>(`/api/v1/org/members/${encodeURIComponent(userId)}/role`, {
      method: 'PATCH',
      body: JSON.stringify({ role }),
    }),
  /** 将成员移出当前组织 */
  removeOrgMember: (userId: string) =>
    request<void>(`/api/v1/org/members/${encodeURIComponent(userId)}`, {
      method: 'DELETE',
    }),
  /** 获取组织操作审计日志 */
  listAuditLogs: () => request<AuditLogItem[]>('/api/v1/org/audit-logs'),
  /** 获取组织角色与权限矩阵说明（只读，所有成员可查看） */
  getOrgRoles: () => request<OrgRolesReadonly>('/api/v1/org/roles'),
  /** 获取组织指定自然日区间（YYYY-MM-DD，默认近 7 天）的 Token 统计汇总与调用明细 */
  getTokenSummary: (range?: { start?: string; end?: string }) => {
    const qs = new URLSearchParams();
    if (range?.start) qs.set('start', range.start);
    if (range?.end) qs.set('end', range.end);
    const suffix = qs.toString() ? `?${qs.toString()}` : '';
    return request<TokenSummary>(`/api/v1/tokens/summary${suffix}`);
  },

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
  adminDeleteOrg: (id: string, reason = '') =>
    request<void>(
      reason
        ? `/api/v1/admin/orgs/${encodeURIComponent(id)}?reason=${encodeURIComponent(reason)}`
        : `/api/v1/admin/orgs/${encodeURIComponent(id)}`,
      {
        method: 'DELETE',
      }
    ),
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
  adminDeleteUser: (id: string, reason = '') =>
    request<void>(
      reason
        ? `/api/v1/admin/users/${encodeURIComponent(id)}?reason=${encodeURIComponent(reason)}`
        : `/api/v1/admin/users/${encodeURIComponent(id)}`,
      {
        method: 'DELETE',
      }
    ),
  adminSendUserPasswordReset: (id: string, reason = '') =>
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
  adminRollbackAuthz: (revisionId: string, reason = '') =>
    request<AuthzMatrix>(`/api/v1/admin/authz/revisions/${encodeURIComponent(revisionId)}/rollback`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    }),
  adminListAudit: (limit = 100) => request<PlatformAuditLog[]>(`/api/v1/admin/audit?limit=${limit}`),
};
