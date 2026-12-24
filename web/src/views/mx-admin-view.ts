import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AdminOrg,
  type AdminOrgPatch,
  type AdminOverview,
  type AdminUser,
  type AdminUserPatch,
  type AuthzMatrix,
  type AuthzPermission,
  type AuthzRevision,
  type PlatformAuditLog,
} from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import '../components/mx-empty-state';

type AdminTab = 'overview' | 'orgs' | 'users' | 'authz' | 'audit';

const ADMIN_TABS: Array<{ key: AdminTab; label: string }> = [
  { key: 'overview', label: '平台概览' },
  { key: 'orgs', label: '组织管理' },
  { key: 'users', label: '管理员账号' },
  { key: 'authz', label: '角色与权限' },
  { key: 'audit', label: '平台审计' },
];

const PLAN_OPTIONS = [
  { code: 'trial', label: '体验套餐 (trial)' },
  { code: 'lite', label: '轻量套餐 (lite)' },
  { code: 'team', label: '团队套餐 (team)' },
  { code: 'enterprise', label: '企业套餐 (enterprise)' },
];

function cloneDirect(input: Record<string, string[]> | undefined): Record<string, string[]> {
  const out: Record<string, string[]> = {};
  for (const [role, codes] of Object.entries(input ?? {})) {
    out[role] = [...codes];
  }
  return out;
}

/**
 * 平台管理控制台（仅系统管理员可见）：
 * 平台概览、组织/用户增删改与组织停用/套餐治理、系统管理员任免、基于 Casbin 的角色权限矩阵编辑与版本回滚、平台审计日志。
 * 系统管理员与组织角色正交，本页面不展示任何租户项目、需求与密钥内容。
 */
@customElement('mx-admin-view')
export class MxAdminView extends LitElement {
  @property({ attribute: false }) adminTab: AdminTab = 'overview';

  @state() private tab: AdminTab = 'overview';
  @state() private loading = false;
  @state() private loadError = '';
  @state() private overview: AdminOverview | null = null;
  @state() private orgs: AdminOrg[] = [];
  @state() private orgQuery = '';
  @state() private users: AdminUser[] = [];
  @state() private userQuery = '';
  @state() private matrix: AuthzMatrix | null = null;
  @state() private draft: Record<string, string[]> = {};
  @state() private reason = '';
  @state() private rollbackReason = '';
  @state() private saving = false;
  @state() private revisions: AuthzRevision[] = [];
  @state() private auditLogs: PlatformAuditLog[] = [];
  @state() private busyId = '';

  // 组织新建内联面板状态
  @state() private orgCreating = false;
  @state() private newOrgName = '';
  @state() private newOrgSlug = '';
  @state() private newOrgOwnerEmail = '';
  @state() private newOrgPlan = 'trial';
  @state() private newOrgReason = '';

  // 组织编辑内联面板状态
  @state() private orgEditId = '';
  @state() private orgEditName = '';
  @state() private orgEditSlug = '';
  @state() private orgEditStatus: 'active' | 'suspended' = 'active';
  @state() private orgEditPlan = 'trial';
  @state() private orgEditReason = '';
  @state() private orgDeleteMode = false;
  @state() private orgDeleteReason = '';

  // 用户新建内联面板状态（平台端仅创建非系统管理员的组织所有者账号）
  @state() private userCreating = false;
  @state() private newUserEmail = '';
  @state() private newUserName = '';
  @state() private newUserOrgId = '';
  @state() private newUserReason = '';

  // 用户编辑内联面板状态
  @state() private userEditId = '';
  @state() private userEditPlatformRole: 'none' | 'system_admin' = 'none';
  @state() private userEditReason = '';
  @state() private userResetMode = false;
  @state() private userResetReason = '';
  @state() private userDeleteMode = false;
  @state() private userDeleteReason = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .admin-tabs {
        display: flex;
        gap: 6px;
        flex-wrap: wrap;
        margin-bottom: 18px;
        border-bottom: 1px solid var(--mx-border);
        padding-bottom: 10px;
      }
      .admin-tab {
        border: 1px solid transparent;
        background: transparent;
        color: var(--mx-text-muted);
        font-size: 13px;
        font-weight: 500;
        padding: 7px 14px;
        border-radius: 8px;
        cursor: pointer;
      }
      .admin-tab:hover {
        background: var(--mx-bg-subtle);
        color: var(--mx-text);
      }
      .admin-tab.active {
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        border-color: var(--mx-primary-border);
      }
      .stat-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
        gap: 12px;
        margin-bottom: 16px;
      }
      .stat-card {
        padding: 16px 18px;
      }
      .stat-label {
        font-size: 12px;
        color: var(--mx-text-muted);
      }
      .stat-value {
        font-size: 26px;
        font-weight: 700;
        letter-spacing: -0.02em;
        margin-top: 6px;
      }
      .toolbar {
        display: flex;
        gap: 8px;
        align-items: center;
        flex-wrap: wrap;
        margin-bottom: 14px;
      }
      .toolbar .input {
        max-width: 280px;
      }
      .edit-panel {
        padding: 18px;
        margin-bottom: 16px;
        border: 1px solid var(--mx-primary-border);
        background: var(--mx-bg-subtle);
      }
      .edit-panel .grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
        gap: 10px;
        margin-bottom: 10px;
      }
      .inline-row {
        display: flex;
        gap: 8px;
        align-items: center;
        flex-wrap: wrap;
      }
      .error-card {
        padding: 24px;
        text-align: center;
        color: var(--mx-text-muted);
      }
      .perm-cell {
        min-width: 130px;
      }
      .perm-code {
        font-family: var(--mx-font-mono, monospace);
        font-size: 11px;
        color: var(--mx-text-muted);
      }
      .check-label {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        font-size: 12px;
      }
      .check-label input {
        width: 15px;
        height: 15px;
        accent-color: var(--mx-primary);
      }
      .matrix-note {
        font-size: 12px;
        color: var(--mx-text-muted);
        line-height: 1.7;
        margin-bottom: 12px;
      }
      @media (max-width: 760px) {
        .toolbar .input {
          max-width: none;
          width: 100%;
        }
      }
    `,
  ];

  private readonly onStateChange = (): void => {
    if (appState.route.view === 'admin') {
      const next = (appState.route.adminTab ?? 'overview') as AdminTab;
      if (next !== this.tab) this.tab = next;
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    this.tab = this.adminTab;
    appState.addEventListener('change', this.onStateChange);
    void this.loadAll();
  }

  override disconnectedCallback(): void {
    appState.removeEventListener('change', this.onStateChange);
    super.disconnectedCallback();
  }

  private errMsg(err: unknown, fallback: string): string {
    return err instanceof ApiClientError ? err.message : fallback;
  }

  private selectTab(tab: AdminTab): void {
    this.tab = tab;
    appState.navigate(`/admin/${tab}`);
    if (tab === 'audit') {
      void this.refreshAudit();
    }
  }

  private async loadAll(): Promise<void> {
    this.loading = true;
    this.loadError = '';
    try {
      const [overview, orgs, users, matrix, revisions, audits] = await Promise.all([
        api.adminOverview(),
        api.adminListOrgs(),
        api.adminListUsers(),
        api.adminGetAuthz(),
        api.adminListAuthzRevisions(),
        api.adminListAudit(100),
      ]);
      this.overview = overview;
      this.orgs = orgs ?? [];
      this.users = users ?? [];
      this.applyMatrix(matrix);
      this.revisions = revisions ?? [];
      this.auditLogs = audits ?? [];
    } catch (err) {
      this.loadError = this.errMsg(err, '加载平台管理数据失败');
    } finally {
      this.loading = false;
    }
  }

  private applyMatrix(matrix: AuthzMatrix): void {
    this.matrix = matrix;
    this.draft = cloneDirect(matrix.direct);
  }

  private async refreshAudit(): Promise<void> {
    try {
      this.auditLogs = (await api.adminListAudit(100)) ?? [];
    } catch {
      // ignore
    }
  }

  private async refreshOverview(): Promise<void> {
    try {
      this.overview = await api.adminOverview();
    } catch {
      // ignore
    }
  }

  // --- 组织管理 ---

  private async searchOrgs(): Promise<void> {
    try {
      this.orgs = (await api.adminListOrgs(this.orgQuery.trim())) ?? [];
    } catch (err) {
      appState.showToast(this.errMsg(err, '搜索组织失败'), 'danger');
    }
  }

  private openOrgCreate(): void {
    this.orgEditId = '';
    this.orgCreating = true;
    this.newOrgName = '';
    this.newOrgSlug = '';
    this.newOrgOwnerEmail = '';
    this.newOrgPlan = 'trial';
    this.newOrgReason = '';
  }

  private async createOrg(): Promise<void> {
    const name = this.newOrgName.trim();
    const slug = this.newOrgSlug.trim();
    if (!name) {
      appState.showToast('请填写组织名称', 'warning');
      return;
    }
    if (!/^[A-Za-z0-9][A-Za-z0-9-]{0,38}[A-Za-z0-9]$/.test(slug)) {
      appState.showToast('组织标识 slug 仅支持字母、数字与连字符，长度 2-40，且首尾必须为字母或数字', 'warning');
      return;
    }
    const ownerEmail = this.newOrgOwnerEmail.trim();
    this.busyId = '__create__';
    try {
      const created = await api.adminCreateOrg({
        name,
        slug,
        owner_email: ownerEmail || undefined,
        plan_code: this.newOrgPlan || 'trial',
        reason: this.newOrgReason.trim() || undefined,
      });
      this.orgs = [created, ...this.orgs];
      this.orgCreating = false;
      const ownerNote = !ownerEmail
        ? ''
        : created.owner_pending_activation
          ? `，所有者 ${ownerEmail} 的账号已自动创建为待激活并发送激活邮件，由本人设置密码后即可登录`
          : `，所有者 ${ownerEmail}`;
      appState.showToast(`组织「${created.name}」已创建${ownerNote}`, 'success');
      await Promise.all([this.refreshOverview(), this.refreshAudit()]);
    } catch (err) {
      appState.showToast(this.errMsg(err, '创建组织失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private openOrgEdit(org: AdminOrg, nextStatus?: 'active' | 'suspended', deleteMode = false): void {
    this.orgCreating = false;
    this.orgEditId = org.id;
    this.orgEditName = org.name;
    this.orgEditSlug = org.slug;
    this.orgEditStatus = nextStatus ?? (org.status === 'suspended' ? 'suspended' : 'active');
    this.orgEditPlan = org.plan_code || 'trial';
    this.orgEditReason = '';
    this.orgDeleteMode = deleteMode;
    this.orgDeleteReason = '';
  }

  private async saveOrgEdit(org: AdminOrg): Promise<void> {
    const reason = this.orgEditReason.trim();
    if (!reason) {
      appState.showToast('请填写变更原因', 'warning');
      return;
    }
    const name = this.orgEditName.trim();
    const slug = this.orgEditSlug.trim();
    if (!name) {
      appState.showToast('组织名称不能为空', 'warning');
      return;
    }
    if (!/^[A-Za-z0-9][A-Za-z0-9-]{0,38}[A-Za-z0-9]$/.test(slug)) {
      appState.showToast('组织标识 slug 仅支持字母、数字与连字符，长度 2-40，且首尾必须为字母或数字', 'warning');
      return;
    }
    const patch: AdminOrgPatch = { reason };
    if (name !== org.name) {
      patch.name = name;
    }
    if (slug !== org.slug) {
      patch.slug = slug;
    }
    if (this.orgEditStatus !== org.status) {
      patch.status = this.orgEditStatus;
      if (this.orgEditStatus === 'suspended' && !reason) {
        appState.showToast('停用组织必须填写原因', 'warning');
        return;
      }
    }
    if (this.orgEditPlan && this.orgEditPlan !== org.plan_code) {
      patch.plan_code = this.orgEditPlan;
    }
    if (!patch.name && !patch.slug && !patch.status && !patch.plan_code) {
      appState.showToast('未检测到需要保存的变更', 'info');
      return;
    }
    const suspending = patch.status === 'suspended';
    const ok = await appState.confirm({
      title: suspending ? `停用组织「${org.name}」？` : `保存对组织「${org.name}」的调整？`,
      message: suspending
        ? `停用后该组织所有租户接口将返回 ORG_SUSPENDED（原因：${reason}），但成员仍可登录查看停用提示。`
        : `变更将立即生效，原因：${reason}`,
      confirmText: suspending ? '确认停用' : '确认保存',
      tone: suspending ? 'danger' : 'primary',
    });
    if (!ok) return;
    this.busyId = org.id;
    try {
      const updated = await api.adminUpdateOrg(org.id, patch);
      this.orgs = this.orgs.map((o) => (o.id === updated.id ? updated : o));
      this.orgEditId = '';
      appState.showToast(suspending ? '组织已停用' : '组织信息已更新', 'success');
      await Promise.all([this.refreshOverview(), this.refreshAudit()]);
    } catch (err) {
      appState.showToast(this.errMsg(err, '更新组织失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async deleteOrg(org: AdminOrg): Promise<void> {
    const reason = this.orgDeleteReason.trim();
    if (!reason) {
      appState.showToast('删除组织必须填写原因', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `删除组织「${org.name}」？`,
      message: `删除后该组织将从平台列表隐藏，${org.member_count} 名成员与 ${org.project_count} 个项目将无法继续通过租户端访问；slug「${org.slug}」可被重新使用。原因：${reason}`,
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    this.busyId = org.id;
    try {
      await api.adminDeleteOrg(org.id, reason);
      this.orgs = this.orgs.filter((o) => o.id !== org.id);
      this.orgEditId = '';
      this.orgDeleteMode = false;
      this.orgDeleteReason = '';
      appState.showToast(`组织「${org.name}」已删除`, 'success');
      await Promise.all([this.refreshOverview(), this.refreshAudit()]);
    } catch (err) {
      appState.showToast(this.errMsg(err, '删除组织失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  // --- 用户管理 ---

  private async searchUsers(): Promise<void> {
    try {
      this.users = (await api.adminListUsers(this.userQuery.trim())) ?? [];
    } catch (err) {
      appState.showToast(this.errMsg(err, '搜索管理员账号失败'), 'danger');
    }
  }

  private async refreshOrgs(): Promise<void> {
    try {
      this.orgs = (await api.adminListOrgs(this.orgQuery.trim())) ?? [];
    } catch {
      // ignore
    }
  }

  private openUserCreate(): void {
    this.userEditId = '';
    this.userCreating = true;
    this.newUserEmail = '';
    this.newUserName = '';
    this.newUserOrgId = '';
    this.newUserReason = '';
  }

  private async createUser(): Promise<void> {
    const email = this.newUserEmail.trim().toLowerCase();
    if (!email || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
      appState.showToast('请输入有效的邮箱地址', 'warning');
      return;
    }
    const orgId = this.newUserOrgId;
    if (!orgId) {
      appState.showToast('请选择要加入的组织：平台创建的账号将在该组织中担任所有者', 'warning');
      return;
    }
    this.busyId = '__create_user__';
    try {
      const created = await api.adminCreateUser({
        email,
        display_name: this.newUserName.trim() || undefined,
        organization_id: orgId,
        reason: this.newUserReason.trim() || undefined,
      });
      this.users = [created, ...this.users];
      this.userCreating = false;
      const org = this.orgs.find((o) => o.id === orgId);
      const orgLabel = org ? `${org.name}（${org.slug}）` : '所选组织';
      appState.showToast(
        `组织所有者账号「${created.email}」已创建并加入 ${orgLabel}；已发送激活邮件，由本人点击链接设置密码后方可登录`,
        'success'
      );
      await Promise.all([this.refreshOverview(), this.refreshAudit(), this.refreshOrgs()]);
    } catch (err) {
      appState.showToast(this.errMsg(err, '创建管理员账号失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private openUserEdit(u: AdminUser, deleteMode = false): void {
    this.userCreating = false;
    this.userEditId = u.id;
    this.userEditPlatformRole = u.platform_role === 'system_admin' ? 'system_admin' : 'none';
    this.userEditReason = '';
    this.userResetMode = false;
    this.userResetReason = '';
    this.userDeleteMode = deleteMode;
    this.userDeleteReason = '';
  }

  private async saveUserEdit(u: AdminUser): Promise<void> {
    const currentRole = u.platform_role === 'system_admin' ? 'system_admin' : '';
    const nextRole = this.userEditPlatformRole === 'system_admin' ? 'system_admin' : '';
    if (nextRole === currentRole) {
      appState.showToast('平台角色未发生变化；账号资料与密码只能由账号本人在账号中心维护', 'info');
      return;
    }
    const reason = this.userEditReason.trim();
    if (!reason) {
      appState.showToast('请填写变更原因', 'warning');
      return;
    }
    const patch: AdminUserPatch = { platform_role: nextRole, reason };
    const ok = await appState.confirm({
      title: `保存对管理员账号「${u.email}」的调整？`,
      message: `平台角色变更为「${nextRole === 'system_admin' ? '系统管理员' : '非系统管理员'}」。原因：${reason}`,
      confirmText: '确认保存',
      tone: nextRole === '' ? 'danger' : 'primary',
    });
    if (!ok) return;
    this.busyId = u.id;
    try {
      const updated = await api.adminUpdateUser(u.id, patch);
      this.users = updated.admin_account
        ? this.users.map((x) => (x.id === updated.id ? updated : x))
        : this.users.filter((x) => x.id !== updated.id);
      this.userEditId = '';
      appState.showToast(
        updated.admin_account ? '管理员账号信息已更新' : '已更新；该账号不再属于管理员账号，已移出本列表',
        'success'
      );
      await Promise.all([this.refreshOverview(), this.refreshAudit()]);
      if (updated.id === appState.user?.user_id) {
        void appState.bootstrap();
      }
    } catch (err) {
      appState.showToast(this.errMsg(err, '更新管理员账号失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async sendUserPasswordReset(u: AdminUser): Promise<void> {
    const reason = this.userResetReason.trim();
    if (!reason) {
      appState.showToast('发送重置密码邮件必须填写原因', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `向「${u.email}」发送重置密码邮件？`,
      message: `系统将向该账号邮箱发送一次性重置链接（30 分钟内有效）；密码只能由本人通过链接重设，平台管理员无法代改。原因：${reason}`,
      confirmText: '确认发送',
      tone: 'primary',
    });
    if (!ok) return;
    this.busyId = u.id;
    try {
      await api.adminSendUserPasswordReset(u.id, reason);
      this.userResetMode = false;
      this.userResetReason = '';
      appState.showToast(`重置密码邮件已发送至 ${u.email}`, 'success');
      await this.refreshAudit();
    } catch (err) {
      appState.showToast(this.errMsg(err, '发送重置密码邮件失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async deleteUser(u: AdminUser): Promise<void> {
    if (u.id === appState.user?.user_id) {
      appState.showToast('不能删除当前登录会话对应的用户', 'warning');
      return;
    }
    const reason = this.userDeleteReason.trim();
    if (!reason) {
      appState.showToast('删除账号必须填写原因', 'warning');
      return;
    }
    const orgless = !u.admin_account && u.org_count === 0;
    const ok = await appState.confirm({
      title: orgless ? `删除无组织账号「${u.email}」？` : `删除管理员账号「${u.email}」？`,
      message: orgless
        ? `该账号当前不属于任何组织。删除后将无法登录，所有登录会话立即失效，邮箱可被重新使用。原因：${reason}`
        : `删除后该管理员账号将无法登录，所有登录会话立即失效，并从其所属组织成员中移除；若其仅剩个人工作区（无其他成员），该工作区会一并从平台隐藏；若其是仍有其他成员组织的唯一所有者，需先在组织内指定其他所有者。普通成员账号请由组织管理员在组织设置中删除。原因：${reason}`,
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    this.busyId = u.id;
    try {
      await api.adminDeleteUser(u.id, reason);
      this.users = this.users.filter((x) => x.id !== u.id);
      this.userEditId = '';
      this.userDeleteMode = false;
      this.userDeleteReason = '';
      appState.showToast(orgless ? `账号「${u.email}」已删除` : `管理员账号「${u.email}」已删除`, 'success');
      await Promise.all([this.refreshOverview(), this.refreshAudit(), this.refreshOrgs()]);
    } catch (err) {
      appState.showToast(this.errMsg(err, orgless ? '删除账号失败' : '删除管理员账号失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  private async togglePlatformAdmin(u: AdminUser): Promise<void> {
    const grant = u.platform_role !== 'system_admin';
    const ok = await appState.confirm({
      title: grant ? `授予 ${u.email} 系统管理员权限？` : `回收 ${u.email} 的系统管理员权限？`,
      message: grant
        ? '系统管理员可进入平台管理端管理组织、管理员账号与权限矩阵，但不会自动获得任何租户项目、需求与密钥数据权限。'
        : '回收后该用户将立即失去平台管理入口与平台管理接口权限；若其未担任任何团队组织的所有者/管理员，将同时退出本页的管理员账号范围。',
      confirmText: grant ? '确认授予' : '确认回收',
      tone: grant ? 'primary' : 'danger',
    });
    if (!ok) return;
    this.busyId = u.id;
    try {
      const updated = await api.adminUpdateUser(u.id, {
        platform_role: grant ? 'system_admin' : '',
        reason: grant ? '平台管理端授予系统管理员' : '平台管理端回收系统管理员',
      });
      this.users = updated.admin_account
        ? this.users.map((x) => (x.id === updated.id ? updated : x))
        : this.users.filter((x) => x.id !== updated.id);
      appState.showToast(
        grant
          ? '已授予系统管理员权限'
          : updated.admin_account
            ? '已回收系统管理员权限（仍为组织管理员账号）'
            : '已回收系统管理员权限；该账号已退出管理员账号范围',
        'success'
      );
      await Promise.all([this.refreshOverview(), this.refreshAudit()]);
      if (updated.id === appState.user?.user_id) {
        void appState.bootstrap();
      }
    } catch (err) {
      appState.showToast(this.errMsg(err, '调整平台角色失败'), 'danger');
    } finally {
      this.busyId = '';
    }
  }

  // --- 角色与权限矩阵 ---

  private draftFor(role: string): string[] {
    return this.draft[role] ?? [];
  }

  private isDirect(role: string, code: string): boolean {
    return this.draftFor(role).includes(code);
  }

  private isEffective(role: string, code: string): boolean {
    return (this.matrix?.effective[role] ?? []).includes(code);
  }

  private togglePermission(role: string, code: string): void {
    const current = this.draftFor(role);
    const next = current.includes(code) ? current.filter((c) => c !== code) : [...current, code];
    this.draft = { ...this.draft, [role]: next };
  }

  private isDirtyAuthz(): boolean {
    if (!this.matrix) return false;
    const norm = (map: Record<string, string[]>) => {
      const out: Record<string, string> = {};
      for (const [role, codes] of Object.entries(map)) {
        out[role] = [...codes].sort().join(',');
      }
      return out;
    };
    return JSON.stringify(norm(this.draft)) !== JSON.stringify(norm(this.matrix.direct));
  }

  private async reloadAuthz(): Promise<void> {
    try {
      const [matrix, revisions] = await Promise.all([api.adminGetAuthz(), api.adminListAuthzRevisions()]);
      this.applyMatrix(matrix);
      this.revisions = revisions ?? [];
    } catch (err) {
      appState.showToast(this.errMsg(err, '刷新权限策略失败'), 'danger');
    }
  }

  private applySavedMatrix(saved: AuthzMatrix): void {
    this.applyMatrix(saved);
    this.reason = '';
    this.rollbackReason = '';
    appState.showToast(`权限策略已保存为 v${saved.version}，已即时生效`, 'success');
    void this.reloadRevisionsAndAudit();
    // 刷新当前登录用户的 permissions / authz_version，避免界面显隐滞后。
    void appState.bootstrap();
  }

  private async reloadRevisionsAndAudit(): Promise<void> {
    try {
      const [revisions, audits] = await Promise.all([api.adminListAuthzRevisions(), api.adminListAudit(100)]);
      this.revisions = revisions ?? [];
      this.auditLogs = audits ?? [];
    } catch {
      // ignore
    }
  }

  private async saveAuthz(): Promise<void> {
    if (!this.matrix || this.saving) return;
    const reason = this.reason.trim();
    if (!reason) {
      appState.showToast('请填写权限变更原因', 'warning');
      return;
    }
    if (!this.isDirtyAuthz()) {
      appState.showToast('权限矩阵没有实际变化', 'info');
      return;
    }
    this.saving = true;
    const version = this.matrix.version;
    try {
      try {
        const saved = await api.adminSaveAuthz({ version, direct: this.draft, reason });
        this.applySavedMatrix(saved);
      } catch (err) {
        if (err instanceof ApiClientError && err.code === 'HIGH_RISK_CHANGE_CONFIRM_REQUIRED') {
          const ok = await appState.confirm({
            title: '确认高风险权限变更？',
            message: '本次变更涉及验收上线、生产发布、密钥或成员管理等高风险权限，确认后将对全部组织立即生效。',
            confirmText: '确认保存',
            tone: 'danger',
          });
          if (!ok) return;
          const saved = await api.adminSaveAuthz({ version, direct: this.draft, reason, confirm: true });
          this.applySavedMatrix(saved);
        } else {
          throw err;
        }
      }
    } catch (err) {
      if (err instanceof ApiClientError && err.code === 'AUTHZ_VERSION_CONFLICT') {
        appState.showToast('权限策略已被其他管理员修改，已刷新为最新版本，请重新调整', 'warning');
        await this.reloadAuthz();
      } else {
        appState.showToast(this.errMsg(err, '保存权限矩阵失败'), 'danger');
      }
    } finally {
      this.saving = false;
    }
  }

  private async rollbackTo(rev: AuthzRevision): Promise<void> {
    const reason = this.rollbackReason.trim();
    if (!reason) {
      appState.showToast('请先填写回滚原因', 'warning');
      return;
    }
    if (this.saving) return;
    const ok = await appState.confirm({
      title: `恢复权限策略到 v${rev.version}？`,
      message: `回滚会生成一个新的策略版本并立即对所有组织生效。回滚原因：${reason}`,
      confirmText: '确认回滚',
      tone: 'danger',
    });
    if (!ok) return;
    this.saving = true;
    try {
      const saved = await api.adminRollbackAuthz(rev.id, reason);
      this.applySavedMatrix(saved);
    } catch (err) {
      appState.showToast(this.errMsg(err, '回滚权限策略失败'), 'danger');
    } finally {
      this.saving = false;
    }
  }

  // --- 渲染 ---

  private renderOverview() {
    const o = this.overview;
    if (!o) return html`<mx-empty-state compact icon="layers" title="暂无平台统计数据"></mx-empty-state>`;
    const stats: Array<{ label: string; value: number; tone?: string }> = [
      { label: '组织总数', value: o.organization_count },
      { label: '活跃组织', value: o.active_orgs },
      { label: '已停用组织', value: o.suspended_orgs },
      { label: '用户总数', value: o.user_count },
      { label: '系统管理员', value: o.system_admin_count },
      { label: '项目总数', value: o.project_count },
    ];
    return html`
      <div class="stat-grid">
        ${stats.map(
          (s) => html`
            <div class="card stat-card">
              <div class="stat-label">${s.label}</div>
              <div class="stat-value">${s.value}</div>
            </div>
          `
        )}
      </div>
      <div class="card card-pad">
        <div class="section-head">
          <h2>套餐分布</h2>
          <span class="badge st-info">按组织订阅统计</span>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>套餐编码</th>
                <th>组织数量</th>
              </tr>
            </thead>
            <tbody>
              ${o.plan_distribution.length === 0
                ? html`<tr><td colspan="2" class="muted" style="text-align:center;padding:20px;">暂无套餐数据</td></tr>`
                : o.plan_distribution.map(
                    (p) => html`
                      <tr>
                        <td class="mono">${p.plan_code === 'unassigned' ? '未分配套餐' : p.plan_code}</td>
                        <td>${p.count}</td>
                      </tr>
                    `
                  )}
            </tbody>
          </table>
        </div>
      </div>
    `;
  }

  private renderOrgCreatePanel() {
    if (!this.orgCreating) return null;
    const busy = this.busyId === '__create__';
    return html`
      <div class="card edit-panel">
        <div class="section-head" style="margin-bottom:10px;">
          <h2 style="font-size:15px;">新建组织</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.orgCreating = false)}>关闭</button>
        </div>
        <div class="grid">
          <div class="field">
            <label class="field-label">组织名称</label>
            <input
              class="input"
              placeholder="例如：星海科技"
              .value=${this.newOrgName}
              @input=${(e: Event) => {
                this.newOrgName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">组织标识 slug</label>
            <input
              class="input mono"
              placeholder="例如：xinghai-tech"
              .value=${this.newOrgSlug}
              @input=${(e: Event) => {
                this.newOrgSlug = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">所有者邮箱（可选）</label>
            <input
              class="input"
              type="email"
              placeholder="owner@example.com"
              .value=${this.newOrgOwnerEmail}
              @input=${(e: Event) => {
                this.newOrgOwnerEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">初始套餐</label>
            <select
              class="select"
              .value=${this.newOrgPlan}
              @change=${(e: Event) => {
                this.newOrgPlan = (e.target as HTMLSelectElement).value;
              }}
            >
              ${PLAN_OPTIONS.map(
                (p) => html`<option value=${p.code} ?selected=${p.code === this.newOrgPlan}>${p.label}</option>`
              )}
            </select>
          </div>
          <div class="field">
            <label class="field-label">创建原因（可选）</label>
            <input
              class="input"
              placeholder="例如：签约客户开通"
              .value=${this.newOrgReason}
              @input=${(e: Event) => {
                this.newOrgReason = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>
        <div class="inline-row">
          <button class="btn btn-primary btn-sm" ?disabled=${busy} @click=${() => this.createOrg()}>
            ${busy ? '创建中...' : '创建组织'}
          </button>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.orgCreating = false)}>取消</button>
        </div>
      </div>
    `;
  }

  private renderOrgEditPanel() {
    const org = this.orgs.find((o) => o.id === this.orgEditId);
    if (!org) return null;
    const suspending = this.orgEditStatus === 'suspended';
    return html`
      <div class="card edit-panel">
        <div class="section-head" style="margin-bottom:10px;">
          <h2 style="font-size:15px;">调整组织：${org.name}</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.orgEditId = '')}>关闭</button>
        </div>
        <div class="grid">
          <div class="field">
            <label class="field-label">组织名称</label>
            <input
              class="input"
              .value=${this.orgEditName}
              @input=${(e: Event) => {
                this.orgEditName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">组织标识 slug</label>
            <input
              class="input mono"
              .value=${this.orgEditSlug}
              @input=${(e: Event) => {
                this.orgEditSlug = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">组织状态</label>
            <select
              class="select"
              .value=${this.orgEditStatus}
              @change=${(e: Event) => {
                this.orgEditStatus = (e.target as HTMLSelectElement).value as 'active' | 'suspended';
              }}
            >
              <option value="active">正常 (active)</option>
              <option value="suspended">停用 (suspended)</option>
            </select>
          </div>
          <div class="field">
            <label class="field-label">订阅套餐</label>
            <select
              class="select"
              .value=${this.orgEditPlan}
              @change=${(e: Event) => {
                this.orgEditPlan = (e.target as HTMLSelectElement).value;
              }}
            >
              ${PLAN_OPTIONS.map(
                (p) => html`<option value=${p.code} ?selected=${p.code === this.orgEditPlan}>${p.label}</option>`
              )}
            </select>
          </div>
          <div class="field">
            <label class="field-label">变更原因（必填）</label>
            <input
              class="input"
              placeholder=${suspending ? '例如：欠费核查' : '例如：客户升级套餐'}
              .value=${this.orgEditReason}
              @input=${(e: Event) => {
                this.orgEditReason = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>
        <div class="inline-row">
          <button
            class="btn btn-primary btn-sm"
            ?disabled=${this.busyId === org.id || this.saving}
            @click=${() => this.saveOrgEdit(org)}
          >
            ${this.busyId === org.id ? '保存中...' : '保存变更'}
          </button>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.orgEditId = '')}>取消</button>
        </div>
        <div style="border-top:1px dashed var(--mx-border);margin-top:14px;padding-top:12px;">
          ${!this.orgDeleteMode
            ? html`
                <div class="inline-row" style="justify-content:space-between;">
                  <button
                    class="btn btn-danger btn-sm"
                    ?disabled=${this.busyId === org.id}
                    @click=${() => {
                      this.orgDeleteMode = true;
                      this.orgDeleteReason = '';
                    }}
                  >
                    删除组织
                  </button>
                </div>
              `
            : html`
                <div class="field" style="margin-bottom:10px;">
                  <label class="field-label" style="color:var(--mx-danger);">删除原因（必填）</label>
                  <input
                    class="input"
                    placeholder="例如：测试数据清理 / 客户退订归档"
                    .value=${this.orgDeleteReason}
                    @input=${(e: Event) => {
                      this.orgDeleteReason = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div class="inline-row">
                  <button
                    class="btn btn-danger btn-sm"
                    ?disabled=${this.busyId === org.id}
                    @click=${() => this.deleteOrg(org)}
                  >
                    ${this.busyId === org.id ? '删除中...' : '确认删除组织'}
                  </button>
                  <button
                    class="btn btn-ghost btn-sm"
                    @click=${() => {
                      this.orgDeleteMode = false;
                      this.orgDeleteReason = '';
                    }}
                  >
                    取消
                  </button>
                </div>
              `}
        </div>
      </div>
    `;
  }

  private renderOrgs() {
    return html`
      ${this.renderOrgCreatePanel()}
      ${this.renderOrgEditPanel()}
      <div class="card card-pad">
        <div class="section-head">
          <h2>组织管理</h2>
        </div>
        <div class="toolbar">
          <input
            class="input"
            placeholder="按组织名称或 slug 搜索..."
            .value=${this.orgQuery}
            @input=${(e: Event) => {
              this.orgQuery = (e.target as HTMLInputElement).value;
            }}
            @keydown=${(e: KeyboardEvent) => {
              if (e.key === 'Enter') void this.searchOrgs();
            }}
          />
          <button class="btn btn-outline btn-sm" @click=${() => this.searchOrgs()}>搜索</button>
          <button class="btn btn-ghost btn-sm" @click=${() => { this.orgQuery = ''; void this.searchOrgs(); }}>重置</button>
          <button class="btn btn-primary btn-sm" style="margin-left:auto;" @click=${() => this.openOrgCreate()}>
            + 新建组织
          </button>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>组织</th>
                <th>状态</th>
                <th>套餐</th>
                <th>成员</th>
                <th>项目</th>
                <th>创建时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${this.orgs.length === 0
                ? html`<tr><td colspan="7" class="muted" style="text-align:center;padding:24px;">未找到匹配的组织</td></tr>`
                : this.orgs.map(
                    (o) => html`
                      <tr>
                        <td>
                          <div style="font-weight:600;">${o.name}</div>
                          <div class="mono muted" style="font-size:11px;">${o.slug} · ${o.id}</div>
                        </td>
                        <td>
                          <span class="badge ${o.status === 'suspended' ? 'st-danger' : 'st-ok'}">
                            ${o.status === 'suspended' ? '已停用' : '正常'}
                          </span>
                          ${o.status === 'suspended' && o.suspended_reason
                            ? html`<div class="muted" style="font-size:11px;margin-top:2px;">${o.suspended_reason}</div>`
                            : null}
                        </td>
                        <td>
                          <span class="mono">${o.plan_code || '—'}</span>
                          ${o.subscription_status
                            ? html`<div class="muted" style="font-size:11px;">${o.subscription_status}</div>`
                            : null}
                        </td>
                        <td>${o.member_count}</td>
                        <td>${o.project_count}</td>
                        <td class="muted">${formatRelativeTime(o.created_at)}</td>
                        <td style="text-align:right;">
                          <div class="inline-row" style="justify-content:flex-end;">
                            ${o.status === 'suspended'
                              ? html`
                                  <button
                                    class="btn btn-outline btn-sm"
                                    ?disabled=${this.busyId === o.id}
                                    @click=${() => this.openOrgEdit(o, 'active')}
                                  >
                                    恢复
                                  </button>
                                `
                              : html`
                                  <button
                                    class="btn btn-ghost btn-sm"
                                    ?disabled=${this.busyId === o.id}
                                    @click=${() => this.openOrgEdit(o, 'suspended')}
                                  >
                                    停用
                                  </button>
                                `}
                            <button class="btn btn-outline btn-sm" @click=${() => this.openOrgEdit(o)}>编辑</button>
                            <button
                              class="btn btn-ghost btn-sm"
                              style="color:var(--mx-danger);"
                              @click=${() => this.openOrgEdit(o, undefined, true)}
                            >
                              删除
                            </button>
                          </div>
                        </td>
                      </tr>
                    `
                  )}
            </tbody>
          </table>
        </div>
      </div>
    `;
  }

  private renderUserCreatePanel() {
    if (!this.userCreating) return null;
    const busy = this.busyId === '__create_user__';
    const hasOrg = Boolean(this.newUserOrgId);
    return html`
      <div class="card edit-panel">
        <div class="section-head" style="margin-bottom:10px;">
          <h2 style="font-size:15px;">新建管理员账号</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.userCreating = false)}>关闭</button>
        </div>
        <div class="muted" style="font-size:12px;line-height:1.6;margin-bottom:10px;">
          平台创建的账号固定为「非系统管理员」，并在所选组织中担任所有者；如需系统管理员，可在创建后于列表中单独授予。普通管理员与成员账号请由组织所有者或管理员在组织设置中创建并分配角色。
        </div>
        <div class="grid">
          <div class="field">
            <label class="field-label">登录邮箱</label>
            <input
              class="input"
              type="email"
              placeholder="owner@example.com"
              .value=${this.newUserEmail}
              @input=${(e: Event) => {
                this.newUserEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">显示名（可选）</label>
            <input
              class="input"
              placeholder="例如：张三"
              .value=${this.newUserName}
              @input=${(e: Event) => {
                this.newUserName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">加入组织（必填，担任所有者）</label>
            <select
              class="select"
              .value=${this.newUserOrgId}
              @change=${(e: Event) => {
                this.newUserOrgId = (e.target as HTMLSelectElement).value;
              }}
            >
              <option value="" ?selected=${!hasOrg}>请选择组织</option>
              ${this.orgs.map(
                (o) => html`<option value=${o.id} ?selected=${o.id === this.newUserOrgId}>${o.name}（${o.slug}）</option>`
              )}
            </select>
          </div>
          <div class="field">
            <label class="field-label">创建原因（可选）</label>
            <input
              class="input"
              placeholder="例如：客户所有者开通"
              .value=${this.newUserReason}
              @input=${(e: Event) => {
                this.newUserReason = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>
        <div class="inline-row">
          <button class="btn btn-primary btn-sm" ?disabled=${busy} @click=${() => this.createUser()}>
            ${busy ? '创建中...' : '创建账号'}
          </button>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.userCreating = false)}>取消</button>
        </div>
      </div>
    `;
  }

  private renderUserEditPanel() {
    const u = this.users.find((x) => x.id === this.userEditId);
    if (!u) return null;
    const isSelf = u.id === appState.user?.user_id;
    const demoting = u.platform_role === 'system_admin' && this.userEditPlatformRole === 'none';
    const orgless = !u.admin_account;
    return html`
      <div class="card edit-panel">
        <div class="section-head" style="margin-bottom:10px;">
          <h2 style="font-size:15px;">${orgless ? `清理无组织账号：${u.email}` : `调整管理员账号：${u.email}`}</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => (this.userEditId = '')}>关闭</button>
        </div>
        ${orgless
          ? html`
            `
          : html`
              <div class="grid">
                <div class="field">
                  <label class="field-label">平台角色</label>
                  <select
                    class="select"
                    .value=${this.userEditPlatformRole}
                    @change=${(e: Event) => {
                      this.userEditPlatformRole = (e.target as HTMLSelectElement).value as 'none' | 'system_admin';
                    }}
                  >
                    <option value="none" ?selected=${this.userEditPlatformRole === 'none'}>非系统管理员</option>
                    <option value="system_admin" ?selected=${this.userEditPlatformRole === 'system_admin'}>系统管理员</option>
                  </select>
                </div>
                <div class="field">
                  <label class="field-label">变更原因（必填）</label>
                  <input
                    class="input"
                    placeholder=${demoting ? '回收系统管理员必须填写原因，例如：岗位调整' : '例如：岗位调整 / 客户管理员授权'}
                    .value=${this.userEditReason}
                    @input=${(e: Event) => {
                      this.userEditReason = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
              </div>
              <div class="inline-row">
                <button
                  class="btn btn-primary btn-sm"
                  ?disabled=${this.busyId === u.id || this.saving}
                  @click=${() => this.saveUserEdit(u)}
                >
                  ${this.busyId === u.id ? '保存中...' : '保存变更'}
                </button>
                <button class="btn btn-ghost btn-sm" @click=${() => (this.userEditId = '')}>取消</button>
              </div>
            `}
        ${orgless
          ? null
          : html`
              <div style="border-top:1px dashed var(--mx-border);margin-top:14px;padding-top:12px;">
                ${!this.userResetMode
                  ? html`
                      <div class="inline-row" style="justify-content:flex-end;">
                        <button
                          class="btn btn-outline btn-sm"
                          ?disabled=${this.busyId === u.id}
                          @click=${() => {
                            this.userResetMode = true;
                            this.userResetReason = '';
                          }}
                        >
                          发送重置密码邮件
                        </button>
                      </div>
                    `
                  : html`
                      <div class="field" style="margin-bottom:10px;">
                        <label class="field-label">发送重置密码邮件的原因（必填）</label>
                        <input
                          class="input"
                          placeholder="例如：用户遗忘密码 / 账号安全事件"
                          .value=${this.userResetReason}
                          @input=${(e: Event) => {
                            this.userResetReason = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                      <div class="inline-row">
                        <button
                          class="btn btn-primary btn-sm"
                          ?disabled=${this.busyId === u.id}
                          @click=${() => this.sendUserPasswordReset(u)}
                        >
                          ${this.busyId === u.id ? '发送中...' : '确认发送重置邮件'}
                        </button>
                        <button
                          class="btn btn-ghost btn-sm"
                          @click=${() => {
                            this.userResetMode = false;
                            this.userResetReason = '';
                          }}
                        >
                          取消
                        </button>
                      </div>
                    `}
              </div>
            `}
        <div style="border-top:1px dashed var(--mx-border);margin-top:14px;padding-top:12px;">
          ${!this.userDeleteMode
            ? html`
                <div class="inline-row" style="justify-content:flex-end;">
                  <button
                    class="btn btn-danger btn-sm"
                    ?disabled=${this.busyId === u.id || isSelf}
                    @click=${() => {
                      this.userDeleteMode = true;
                      this.userDeleteReason = '';
                    }}
                  >
                    ${orgless ? '删除无组织账号' : '删除管理员账号'}
                  </button>
                </div>
              `
            : html`
                <div class="field" style="margin-bottom:10px;">
                  <label class="field-label" style="color:var(--mx-danger);">删除原因（必填）</label>
                  <input
                    class="input"
                    placeholder="例如：员工离职 / 测试账号清理"
                    .value=${this.userDeleteReason}
                    @input=${(e: Event) => {
                      this.userDeleteReason = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div class="inline-row">
                  <button
                    class="btn btn-danger btn-sm"
                    ?disabled=${this.busyId === u.id || isSelf}
                    @click=${() => this.deleteUser(u)}
                  >
                    ${this.busyId === u.id ? '删除中...' : orgless ? '确认删除账号' : '确认删除管理员账号'}
                  </button>
                  <button
                    class="btn btn-ghost btn-sm"
                    @click=${() => {
                      this.userDeleteMode = false;
                      this.userDeleteReason = '';
                    }}
                  >
                    取消
                  </button>
                </div>
              `}
        </div>
      </div>
    `;
  }

  private renderUsers() {
    return html`
      ${this.renderUserCreatePanel()}
      ${this.renderUserEditPanel()}
      <div class="card card-pad">
        <div class="section-head">
          <h2>管理员账号管理</h2>
        </div>
        <div class="toolbar">
          <input
            class="input"
            placeholder="按邮箱或昵称搜索管理员账号或无组织账号..."
            .value=${this.userQuery}
            @input=${(e: Event) => {
              this.userQuery = (e.target as HTMLInputElement).value;
            }}
            @keydown=${(e: KeyboardEvent) => {
              if (e.key === 'Enter') void this.searchUsers();
            }}
          />
          <button class="btn btn-outline btn-sm" @click=${() => this.searchUsers()}>搜索</button>
          <button class="btn btn-ghost btn-sm" @click=${() => { this.userQuery = ''; void this.searchUsers(); }}>重置</button>
          <button class="btn btn-primary btn-sm" style="margin-left:auto;" @click=${() => this.openUserCreate()}>
            + 新建管理员账号
          </button>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>管理员</th>
                <th>邮箱</th>
                <th>管理员身份</th>
                <th>所属组织数</th>
                <th>注册时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${this.users.length === 0
                ? html`<tr><td colspan="6" class="muted" style="text-align:center;padding:24px;">
                    未找到匹配的账号
                  </td></tr>`
                : this.users.map((u) => {
                    const isAdmin = u.platform_role === 'system_admin';
                    const orgless = !u.admin_account && u.org_count === 0;
                    const isSelf = u.id === appState.user?.user_id;
                    const badge = isAdmin
                      ? '系统管理员'
                      : orgless
                        ? '无组织账号'
                        : `组织管理员 · ${u.admin_org_count} 个组织`;
                    return html`
                      <tr>
                        <td style="font-weight:600;">
                          ${u.display_name || '—'}
                          ${isSelf ? html`<span class="badge st-info" style="margin-left:4px;">当前登录</span>` : null}
                          ${u.pending_activation ? html`<span class="badge st-warn" style="margin-left:4px;">待激活</span>` : null}
                        </td>
                        <td class="mono">${u.email}</td>
                        <td>
                          <span class="badge ${isAdmin ? 'st-ai' : orgless ? 'st-warn' : 'st-info'}">${badge}</span>
                        </td>
                        <td>${u.org_count}</td>
                        <td class="muted">${formatRelativeTime(u.created_at)}</td>
                        <td style="text-align:right;">
                          <div class="inline-row" style="justify-content:flex-end;">
                            ${orgless
                              ? html`
                                  <button
                                    class="btn btn-ghost btn-sm"
                                    style="color:${isSelf ? 'var(--mx-text-muted)' : 'var(--mx-danger)'};"
                                    ?disabled=${isSelf}
                                    @click=${() => this.openUserEdit(u, true)}
                                  >
                                    删除
                                  </button>
                                `
                              : html`
                                  <button
                                    class="btn ${isAdmin ? 'btn-ghost' : 'btn-outline'} btn-sm"
                                    ?disabled=${this.busyId === u.id}
                                    @click=${() => this.togglePlatformAdmin(u)}
                                  >
                                    ${isAdmin ? '回收系统管理员' : '设为系统管理员'}
                                  </button>
                                  <button class="btn btn-outline btn-sm" @click=${() => this.openUserEdit(u)}>编辑</button>
                                  <button
                                    class="btn btn-ghost btn-sm"
                                    style="color:${isSelf ? 'var(--mx-text-muted)' : 'var(--mx-danger)'};"
                                    ?disabled=${isSelf}
                                    @click=${() => this.openUserEdit(u, true)}
                                  >
                                    删除
                                  </button>
                                `}
                          </div>
                        </td>
                      </tr>
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>
    `;
  }

  private renderAuthz() {
    const m = this.matrix;
    if (!m) {
      return html`<mx-empty-state compact icon="lock" title="暂无权限矩阵数据"></mx-empty-state>`;
    }
    const roleOrder = [...m.roles].sort((a, b) => a.rank - b.rank);
    const perms: AuthzPermission[] = [...m.permissions].sort((a, b) => a.sort_order - b.sort_order);
    const moduleLabels = m.module_labels ?? {};
    const dirty = this.isDirtyAuthz();
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>角色与权限矩阵</h2>
          <span class="badge st-info">策略版本 v${m.version}</span>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>权限点</th>
                ${roleOrder.map(
                  (r) => html`
                    <th>
                      ${r.name}
                      <div class="perm-code">${r.code}${r.parent_code ? ` ← ${r.parent_code}` : ''}</div>
                    </th>
                  `
                )}
              </tr>
            </thead>
            <tbody>
              ${perms.map((p) => html`
                <tr>
                  <td class="perm-cell">
                    <div style="font-weight:600;">
                      ${p.label}
                      ${p.risk === 'high' ? html`<span class="badge st-warn" style="margin-left:4px;">高风险</span>` : null}
                      ${p.lock_owner ? html`<span class="badge st-muted" style="margin-left:4px;">Owner 锁定</span>` : null}
                    </div>
                    <div class="perm-code">${p.code} · ${moduleLabels[p.module] ?? p.module}</div>
                    ${p.description
                      ? html`<div class="muted" style="font-size:12px;margin-top:2px;">${p.description}</div>`
                      : null}
                  </td>
                  ${roleOrder.map((r) => {
                    const direct = this.isDirect(r.code, p.code);
                    const effective = this.isEffective(r.code, p.code);
                    const locked = Boolean(p.lock_owner && r.code === 'owner');
                    return html`
                      <td>
                        <label class="check-label" style="cursor:${locked ? 'not-allowed' : 'pointer'};">
                          <input
                            type="checkbox"
                            .checked=${direct}
                            ?disabled=${locked || this.saving}
                            @change=${() => this.togglePermission(r.code, p.code)}
                          />
                          <span class="badge ${effective ? (direct ? 'st-ok' : 'st-info') : 'st-muted'}">
                            ${effective ? (direct ? '直接' : '继承') : '无'}
                          </span>
                        </label>
                      </td>
                    `;
                  })}
                </tr>
              `)}
            </tbody>
          </table>
        </div>

        <div class="edit-panel" style="margin-top:16px;margin-bottom:0;">
          <div class="toolbar" style="margin-bottom:0;">
            <input
              class="input"
              style="flex:1;max-width:none;min-width:240px;"
              placeholder="权限变更原因（必填）"
              .value=${this.reason}
              @input=${(e: Event) => {
                this.reason = (e.target as HTMLInputElement).value;
              }}
            />
            <button class="btn btn-ghost btn-sm" @click=${() => void this.reloadAuthz()}>重新加载</button>
            <button class="btn btn-ghost btn-sm" ?disabled=${this.saving || !dirty} @click=${() => {
              if (this.matrix) this.draft = cloneDirect(this.matrix.direct);
            }}>放弃修改</button>
            <button
              class="btn btn-primary btn-sm"
              ?disabled=${this.saving || !dirty || !this.reason.trim()}
              @click=${() => this.saveAuthz()}
            >
              ${this.saving ? '保存中...' : `保存并生效（当前基准 v${m.version}）`}
            </button>
          </div>
        </div>
      </div>

      <div class="card card-pad" style="margin-top:16px;">
        <div class="section-head">
          <h2>策略变更记录</h2>
          <span class="muted" style="font-size:12px;">近 ${this.revisions.length} 条修订</span>
        </div>
        <div class="toolbar">
          <input
            class="input"
            style="flex:1;max-width:none;min-width:240px;"
            placeholder="回滚原因（必填）"
            .value=${this.rollbackReason}
            @input=${(e: Event) => {
              this.rollbackReason = (e.target as HTMLInputElement).value;
            }}
          />
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>版本</th>
                <th>变更原因</th>
                <th>操作人</th>
                <th>时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${this.revisions.length === 0
                ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:20px;">暂无权限策略变更记录</td></tr>`
                : this.revisions.map(
                    (rev) => html`
                      <tr>
                        <td class="mono" style="font-weight:600;">v${rev.version}</td>
                        <td>${rev.reason}</td>
                        <td class="muted">${rev.actor_email}</td>
                        <td class="muted">${formatRelativeTime(rev.created_at)}</td>
                        <td style="text-align:right;">
                          <button
                            class="btn btn-outline btn-sm"
                            ?disabled=${this.saving || !this.rollbackReason.trim()}
                            @click=${() => this.rollbackTo(rev)}
                          >
                            回滚到此版本
                          </button>
                        </td>
                      </tr>
                    `
                  )}
            </tbody>
          </table>
        </div>
      </div>
    `;
  }

  private renderAudit() {
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>平台审计日志</h2>
          <button class="btn btn-outline btn-sm" @click=${() => void this.refreshAudit()}>刷新</button>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>时间</th>
                <th>操作人</th>
                <th>动作</th>
                <th>摘要</th>
              </tr>
            </thead>
            <tbody>
              ${this.auditLogs.length === 0
                ? html`<tr><td colspan="4" class="muted" style="text-align:center;padding:20px;">暂无平台审计记录</td></tr>`
                : this.auditLogs.map(
                    (log) => html`
                      <tr>
                        <td class="muted">${formatRelativeTime(log.created_at)}</td>
                        <td class="mono">${log.actor_email}</td>
                        <td><span class="badge st-muted">${log.action}</span></td>
                        <td>${log.summary}</td>
                      </tr>
                    `
                  )}
            </tbody>
          </table>
        </div>
      </div>
    `;
  }

  override render() {
    const user = appState.user;
    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">平台管理</h1>
        </div>
        <div class="inline-row">
          ${user
            ? html`<span class="badge st-info">${user.email} · 系统管理员</span>`
            : null}
          <button class="btn btn-outline btn-sm" ?disabled=${this.loading} @click=${() => void this.loadAll()}>
            ${this.loading ? '加载中...' : '刷新数据'}
          </button>
        </div>
      </div>

      <div class="admin-tabs">
        ${ADMIN_TABS.map(
          (t) => html`
            <button class="admin-tab ${this.tab === t.key ? 'active' : ''}" @click=${() => this.selectTab(t.key)}>
              ${t.label}
            </button>
          `
        )}
      </div>

      ${this.loadError && !this.matrix
        ? html`
            <div class="card error-card">
              <div style="font-weight:600;margin-bottom:6px;">无法加载平台管理数据</div>
              <div style="margin-bottom:12px;">${this.loadError}</div>
              <button class="btn btn-primary btn-sm" @click=${() => void this.loadAll()}>重试</button>
            </div>
          `
        : html`
            ${this.loading && !this.matrix ? html`<div class="card error-card">正在加载平台管理数据...</div>` : null}
            ${this.tab === 'overview' ? this.renderOverview() : null}
            ${this.tab === 'orgs' ? this.renderOrgs() : null}
            ${this.tab === 'users' ? this.renderUsers() : null}
            ${this.tab === 'authz' ? this.renderAuthz() : null}
            ${this.tab === 'audit' ? this.renderAudit() : null}
          `}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-admin-view': MxAdminView;
  }
}
