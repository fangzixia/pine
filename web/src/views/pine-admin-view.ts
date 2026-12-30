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
import { appState, formatRelativeTime, formatTokens } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import '../components/pine-empty-state';
import '../components/ui';
import type { PineKvItem, PineTabItem } from '../components/ui';
import '../components/templates';

type AdminTab = 'overview' | 'orgs' | 'users' | 'authz' | 'audit';

const ADMIN_TABS: readonly PineTabItem[] = [
  { id: 'overview', label: '平台概览' },
  { id: 'orgs', label: '组织管理' },
  { id: 'users', label: '管理员账号' },
  { id: 'authz', label: '角色与权限' },
  { id: 'audit', label: '平台审计' },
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
 * 平台概览、组织/用户增删改与组织停用治理、系统管理员任免、基于 Casbin 的角色权限矩阵编辑与版本回滚、平台审计日志。
 * 系统管理员与组织角色正交，本页面不展示任何租户项目、需求与密钥内容。
 */
@customElement('pine-admin-view')
export class PineAdminView extends LitElement {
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
  @state() private newOrgReason = '';

  // 组织编辑内联面板状态
  @state() private orgEditId = '';
  @state() private orgEditName = '';
  @state() private orgEditSlug = '';
  @state() private orgEditStatus: 'active' | 'suspended' = 'active';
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
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .stat-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(176px, 1fr));
        gap: 14px;
      }
      .inline-row {
        display: flex;
        gap: 8px;
        align-items: center;
        flex-wrap: wrap;
      }
      .drawer-section {
        margin-top: 18px;
        padding-top: 16px;
        border-top: 1px dashed var(--pine-border);
      }
      .perm-cell {
        min-width: 140px;
      }
      .perm-code {
        font-family: var(--pine-font-mono);
        font-size: 11px;
        color: var(--pine-text-muted);
      }
      .perm-check {
        display: inline-flex;
        align-items: center;
        gap: 8px;
      }
      .reason-bar {
        margin-top: 16px;
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        display: flex;
        flex-direction: column;
        gap: 10px;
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
    void appState.ready.then(() => {
      if (!this.isConnected) return;
      if (!appState.isSystemAdmin()) {
        this.loading = false;
        this.loadError = '需要系统管理员权限才能访问平台管理端';
        return;
      }
      void this.loadAll();
    });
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
    if (!patch.name && !patch.slug && !patch.status) {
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
      appState.showToast('平台角色未发生变化；账号资料与密码只能由账号本人在账号管理中维护', 'info');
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
    if (!o) return html`<pine-empty-state compact icon="layers" title="暂无平台统计数据"></pine-empty-state>`;
    const stats = [
      { label: '组织总数', value: String(o.organization_count), tone: 'primary' as const },
      { label: '活跃组织', value: String(o.active_orgs), tone: 'ok' as const },
      { label: '已停用组织', value: String(o.suspended_orgs), tone: o.suspended_orgs > 0 ? ('warn' as const) : ('neutral' as const) },
      { label: '用户总数', value: String(o.user_count), tone: 'info' as const },
      { label: '系统管理员', value: String(o.system_admin_count), tone: 'ai' as const },
      { label: '项目总数', value: String(o.project_count), tone: 'primary' as const },
      { label: '累计 Token', value: formatTokens(o.token_total), tone: 'gold' as const },
    ];
    return html`
      <div class="stat-grid">
        ${stats.map(
          (s) => html`<pine-stat-card label=${s.label} value=${s.value} tone=${s.tone}></pine-stat-card>`
        )}
      </div>
    `;
  }

  private renderOrgCreateModal() {
    const busy = this.busyId === '__create__';
    return html`
      <pine-modal
        ?open=${this.orgCreating}
        heading="新建组织"
        size="md"
        @close=${() => {
          this.orgCreating = false;
        }}
      >
        <div class="grid-2" style="gap:12px;">
          <pine-form-field label="组织名称" required flush>
            <input
              class="input"
              placeholder="例如：星海科技"
              .value=${this.newOrgName}
              @input=${(e: Event) => {
                this.newOrgName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
          <pine-form-field label="组织标识 slug" required flush>
            <input
              class="input mono"
              placeholder="例如：xinghai-tech"
              .value=${this.newOrgSlug}
              @input=${(e: Event) => {
                this.newOrgSlug = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
        </div>

        <pine-form-field label="所有者邮箱（可选）" width="md" style="margin-top:14px;">
          <input
            class="input"
            type="email"
            placeholder="owner@example.com"
            .value=${this.newOrgOwnerEmail}
            @input=${(e: Event) => {
              this.newOrgOwnerEmail = (e.target as HTMLInputElement).value;
            }}
          />
        </pine-form-field>

        <pine-form-field label="创建原因（可选）" flush>
          <textarea
            class="textarea"
            rows="2"
            placeholder="例如：签约客户开通"
            .value=${this.newOrgReason}
            @input=${(e: Event) => {
              this.newOrgReason = (e.target as HTMLTextAreaElement).value;
            }}
          ></textarea>
        </pine-form-field>

        <button slot="footer" type="button" class="btn btn-outline" @click=${() => (this.orgCreating = false)}>
          取消
        </button>
        <button slot="footer" type="button" class="btn btn-primary" ?disabled=${busy} @click=${() => this.createOrg()}>
          ${busy ? '创建中...' : '创建组织'}
        </button>
      </pine-modal>
    `;
  }

  private renderOrgEditDrawer() {
    const org = this.orgs.find((o) => o.id === this.orgEditId);
    const suspending = this.orgEditStatus === 'suspended';
    const kvItems: PineKvItem[] = org
      ? [
          { label: '组织 ID', value: org.id, mono: true },
          { label: '成员数', value: String(org.member_count) },
          { label: '项目数', value: String(org.project_count) },
          { label: '创建时间', value: formatRelativeTime(org.created_at), tone: 'muted' },
        ]
      : [];

    return html`
      <pine-drawer
        ?open=${Boolean(org)}
        heading=${org ? `调整组织 · ${org.name}` : '调整组织'}
        subheading=${org ? org.slug : ''}
        size="md"
        @close=${() => {
          this.orgEditId = '';
        }}
      >
        ${org
          ? html`
              <pine-kv-list compact .items=${kvItems} style="margin-bottom:18px;"></pine-kv-list>

              <pine-form-field label="组织名称" required>
                <input
                  class="input"
                  .value=${this.orgEditName}
                  @input=${(e: Event) => {
                    this.orgEditName = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>

              <pine-form-field label="组织标识 slug" required>
                <input
                  class="input mono"
                  .value=${this.orgEditSlug}
                  @input=${(e: Event) => {
                    this.orgEditSlug = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>

              <pine-form-field label="组织状态" width="md">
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
              </pine-form-field>

              <pine-form-field label="变更原因" required flush>
                <textarea
                  class="textarea"
                  rows="3"
                  placeholder=${suspending ? '例如：安全合规核查' : '例如：组织信息调整'}
                  .value=${this.orgEditReason}
                  @input=${(e: Event) => {
                    this.orgEditReason = (e.target as HTMLTextAreaElement).value;
                  }}
                ></textarea>
              </pine-form-field>

              ${this.orgDeleteMode
                ? html`
                    <div class="drawer-section">
                      <pine-alert tone="danger" compact style="margin-bottom:12px;">
                        删除组织不可恢复，请填写审计原因后确认。
                      </pine-alert>
                      <pine-form-field label="删除原因" required flush>
                        <textarea
                          class="textarea"
                          rows="2"
                          placeholder="例如：测试数据清理 / 客户退订归档"
                          .value=${this.orgDeleteReason}
                          @input=${(e: Event) => {
                            this.orgDeleteReason = (e.target as HTMLTextAreaElement).value;
                          }}
                        ></textarea>
                      </pine-form-field>
                      <div class="inline-row" style="margin-top:10px;">
                        <button
                          type="button"
                          class="btn btn-danger btn-sm"
                          ?disabled=${this.busyId === org.id}
                          @click=${() => this.deleteOrg(org)}
                        >
                          ${this.busyId === org.id ? '删除中...' : '确认删除组织'}
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          @click=${() => {
                            this.orgDeleteMode = false;
                            this.orgDeleteReason = '';
                          }}
                        >
                          取消删除
                        </button>
                      </div>
                    </div>
                  `
                : null}

              ${!this.orgDeleteMode
                ? html`
                    <button
                      slot="footer-left"
                      type="button"
                      class="btn btn-danger btn-sm"
                      ?disabled=${this.busyId === org.id}
                      @click=${() => {
                        this.orgDeleteMode = true;
                        this.orgDeleteReason = '';
                      }}
                    >
                      删除组织
                    </button>
                  `
                : null}
              <button slot="footer" type="button" class="btn btn-outline" @click=${() => (this.orgEditId = '')}>
                关闭
              </button>
              <button
                slot="footer"
                type="button"
                class="btn btn-primary"
                ?disabled=${this.busyId === org.id || this.saving}
                @click=${() => this.saveOrgEdit(org)}
              >
                ${this.busyId === org.id ? '保存中...' : '保存变更'}
              </button>
            `
          : null}
      </pine-drawer>
    `;
  }

  private renderOrgs() {
    return html`
      <div>
        <pine-filter-bar
          placeholder="按组织名称或 slug 搜索..."
          .search=${this.orgQuery}
          @search-change=${(e: CustomEvent<{ value: string }>) => {
            this.orgQuery = e.detail.value;
          }}
        >
          <button slot="filters" type="button" class="btn btn-outline btn-sm" @click=${() => this.searchOrgs()}>
            搜索
          </button>
          <button
            slot="filters"
            type="button"
            class="btn btn-ghost btn-sm"
            @click=${() => {
              this.orgQuery = '';
              void this.searchOrgs();
            }}
          >
            重置
          </button>
          <button slot="actions" type="button" class="btn btn-primary btn-sm" @click=${() => this.openOrgCreate()}>
            + 新建组织
          </button>
        </pine-filter-bar>

        <pine-data-table ?empty=${this.orgs.length === 0} emptyIcon="layers" emptyTitle="未找到匹配的组织">
          <table class="pine-table">
            <thead>
              <tr>
                <th>组织</th>
                <th>状态</th>
                <th>成员</th>
                <th>项目</th>
                <th>创建时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${this.orgs.map(
                (o) => html`
                  <tr>
                    <td>
                      <div style="font-weight:600;">${o.name}</div>
                      <div class="mono muted" style="font-size:11px;">${o.slug} · ${o.id}</div>
                    </td>
                    <td>
                      <span class="badge ${o.status === 'suspended' ? 'st-err' : 'st-ok'}">
                        ${o.status === 'suspended' ? '已停用' : '正常'}
                      </span>
                      ${o.status === 'suspended' && o.suspended_reason
                        ? html`<div class="muted" style="font-size:11px;margin-top:2px;">${o.suspended_reason}</div>`
                        : null}
                    </td>
                    <td class="tnum">${o.member_count}</td>
                    <td class="tnum">${o.project_count}</td>
                    <td class="muted tnum">${formatRelativeTime(o.created_at)}</td>
                    <td style="text-align:right;">
                      <div class="inline-row" style="justify-content:flex-end;">
                        ${o.status === 'suspended'
                          ? html`
                              <button
                                type="button"
                                class="btn btn-outline btn-sm"
                                ?disabled=${this.busyId === o.id}
                                @click=${() => this.openOrgEdit(o, 'active')}
                              >
                                恢复
                              </button>
                            `
                          : html`
                              <button
                                type="button"
                                class="btn btn-ghost btn-sm"
                                ?disabled=${this.busyId === o.id}
                                @click=${() => this.openOrgEdit(o, 'suspended')}
                              >
                                停用
                              </button>
                            `}
                        <button type="button" class="btn btn-outline btn-sm" @click=${() => this.openOrgEdit(o)}>
                          编辑
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          style="color:var(--pine-danger);"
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
        </pine-data-table>
      </div>
    `;
  }

  private renderUserCreateModal() {
    const busy = this.busyId === '__create_user__';
    const hasOrg = Boolean(this.newUserOrgId);
    return html`
      <pine-modal
        ?open=${this.userCreating}
        heading="新建管理员账号"
        size="md"
        @close=${() => {
          this.userCreating = false;
        }}
      >
        <div class="grid-2" style="gap:12px;">
          <pine-form-field label="登录邮箱" required flush>
            <input
              class="input"
              type="email"
              placeholder="owner@example.com"
              .value=${this.newUserEmail}
              @input=${(e: Event) => {
                this.newUserEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
          <pine-form-field label="显示名（可选）" flush>
            <input
              class="input"
              placeholder="例如：张三"
              .value=${this.newUserName}
              @input=${(e: Event) => {
                this.newUserName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
        </div>

        <pine-form-field label="加入组织（担任所有者）" required style="margin-top:14px;">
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
        </pine-form-field>

        <pine-form-field label="创建原因（可选）" flush>
          <textarea
            class="textarea"
            rows="2"
            placeholder="例如：客户所有者开通"
            .value=${this.newUserReason}
            @input=${(e: Event) => {
              this.newUserReason = (e.target as HTMLTextAreaElement).value;
            }}
          ></textarea>
        </pine-form-field>

        <button slot="footer" type="button" class="btn btn-outline" @click=${() => (this.userCreating = false)}>
          取消
        </button>
        <button slot="footer" type="button" class="btn btn-primary" ?disabled=${busy} @click=${() => this.createUser()}>
          ${busy ? '创建中...' : '创建账号'}
        </button>
      </pine-modal>
    `;
  }

  private renderUserEditDrawer() {
    const u = this.users.find((x) => x.id === this.userEditId);
    const isSelf = Boolean(u && u.id === appState.user?.user_id);
    const demoting = Boolean(u && u.platform_role === 'system_admin' && this.userEditPlatformRole === 'none');
    const orgless = Boolean(u && !u.admin_account);
    const kvItems: PineKvItem[] = u
      ? [
          { label: '邮箱', value: u.email, mono: true },
          { label: '显示名', value: u.display_name || '—' },
          { label: '所属组织数', value: String(u.org_count) },
          { label: '注册时间', value: formatRelativeTime(u.created_at), tone: 'muted' },
        ]
      : [];

    return html`
      <pine-drawer
        ?open=${Boolean(u)}
        heading=${u ? (orgless ? '清理无组织账号' : '调整管理员账号') : '调整账号'}
        subheading=${u ? u.email : ''}
        size="md"
        @close=${() => {
          this.userEditId = '';
        }}
      >
        ${u
          ? html`
              <pine-kv-list compact .items=${kvItems} style="margin-bottom:18px;"></pine-kv-list>

              ${!orgless
                ? html`
                    <pine-form-field label="平台角色" width="md">
                      <select
                        class="select"
                        .value=${this.userEditPlatformRole}
                        @change=${(e: Event) => {
                          this.userEditPlatformRole = (e.target as HTMLSelectElement).value as 'none' | 'system_admin';
                        }}
                      >
                        <option value="none" ?selected=${this.userEditPlatformRole === 'none'}>非系统管理员</option>
                        <option value="system_admin" ?selected=${this.userEditPlatformRole === 'system_admin'}>
                          系统管理员
                        </option>
                      </select>
                    </pine-form-field>

                    <pine-form-field label="变更原因" required flush>
                      <textarea
                        class="textarea"
                        rows="3"
                        placeholder=${demoting
                          ? '回收系统管理员必须填写原因，例如：岗位调整'
                          : '例如：岗位调整 / 客户管理员授权'}
                        .value=${this.userEditReason}
                        @input=${(e: Event) => {
                          this.userEditReason = (e.target as HTMLTextAreaElement).value;
                        }}
                      ></textarea>
                    </pine-form-field>

                    <div class="drawer-section">
                      ${!this.userResetMode
                        ? html`
                            <button
                              type="button"
                              class="btn btn-outline btn-sm"
                              ?disabled=${this.busyId === u.id}
                              @click=${() => {
                                this.userResetMode = true;
                                this.userResetReason = '';
                              }}
                            >
                              发送重置密码邮件
                            </button>
                          `
                        : html`
                            <pine-form-field label="发送重置密码邮件原因" required flush>
                              <textarea
                                class="textarea"
                                rows="2"
                                placeholder="例如：用户遗忘密码 / 账号安全事件"
                                .value=${this.userResetReason}
                                @input=${(e: Event) => {
                                  this.userResetReason = (e.target as HTMLTextAreaElement).value;
                                }}
                              ></textarea>
                            </pine-form-field>
                            <div class="inline-row" style="margin-top:10px;">
                              <button
                                type="button"
                                class="btn btn-primary btn-sm"
                                ?disabled=${this.busyId === u.id}
                                @click=${() => this.sendUserPasswordReset(u)}
                              >
                                ${this.busyId === u.id ? '发送中...' : '确认发送重置邮件'}
                              </button>
                              <button
                                type="button"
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
                  `
                : null}

              ${this.userDeleteMode
                ? html`
                    <div class="drawer-section">
                      <pine-alert tone="danger" compact style="margin-bottom:12px;">
                        删除账号不可恢复，请填写审计原因后确认。
                      </pine-alert>
                      <pine-form-field label="删除原因" required flush>
                        <textarea
                          class="textarea"
                          rows="2"
                          placeholder="例如：员工离职 / 测试账号清理"
                          .value=${this.userDeleteReason}
                          @input=${(e: Event) => {
                            this.userDeleteReason = (e.target as HTMLTextAreaElement).value;
                          }}
                        ></textarea>
                      </pine-form-field>
                      <div class="inline-row" style="margin-top:10px;">
                        <button
                          type="button"
                          class="btn btn-danger btn-sm"
                          ?disabled=${this.busyId === u.id || isSelf}
                          @click=${() => this.deleteUser(u)}
                        >
                          ${this.busyId === u.id ? '删除中...' : orgless ? '确认删除账号' : '确认删除管理员账号'}
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          @click=${() => {
                            this.userDeleteMode = false;
                            this.userDeleteReason = '';
                          }}
                        >
                          取消删除
                        </button>
                      </div>
                    </div>
                  `
                : null}

              ${!this.userDeleteMode
                ? html`
                    <button
                      slot="footer-left"
                      type="button"
                      class="btn btn-danger btn-sm"
                      ?disabled=${this.busyId === u.id || isSelf}
                      @click=${() => {
                        this.userDeleteMode = true;
                        this.userDeleteReason = '';
                      }}
                    >
                      ${orgless ? '删除无组织账号' : '删除账号'}
                    </button>
                  `
                : null}
              <button slot="footer" type="button" class="btn btn-outline" @click=${() => (this.userEditId = '')}>
                关闭
              </button>
              ${!orgless
                ? html`
                    <button
                      slot="footer"
                      type="button"
                      class="btn btn-primary"
                      ?disabled=${this.busyId === u.id || this.saving}
                      @click=${() => this.saveUserEdit(u)}
                    >
                      ${this.busyId === u.id ? '保存中...' : '保存变更'}
                    </button>
                  `
                : null}
            `
          : null}
      </pine-drawer>
    `;
  }

  private renderUsers() {
    return html`
      <div>
        <pine-filter-bar
          placeholder="按邮箱或昵称搜索管理员或无组织账号..."
          .search=${this.userQuery}
          @search-change=${(e: CustomEvent<{ value: string }>) => {
            this.userQuery = e.detail.value;
          }}
        >
          <button slot="filters" type="button" class="btn btn-outline btn-sm" @click=${() => this.searchUsers()}>
            搜索
          </button>
          <button
            slot="filters"
            type="button"
            class="btn btn-ghost btn-sm"
            @click=${() => {
              this.userQuery = '';
              void this.searchUsers();
            }}
          >
            重置
          </button>
          <button slot="actions" type="button" class="btn btn-primary btn-sm" @click=${() => this.openUserCreate()}>
            + 新建管理员账号
          </button>
        </pine-filter-bar>

        <pine-data-table ?empty=${this.users.length === 0} emptyIcon="users" emptyTitle="未找到匹配的账号">
          <table class="pine-table">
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
              ${this.users.map((u) => {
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
                    <td class="tnum">${u.org_count}</td>
                    <td class="muted tnum">${formatRelativeTime(u.created_at)}</td>
                    <td style="text-align:right;">
                      <div class="inline-row" style="justify-content:flex-end;">
                        ${orgless
                          ? html`
                              <button
                                type="button"
                                class="btn btn-ghost btn-sm"
                                style="color:${isSelf ? 'var(--pine-text-muted)' : 'var(--pine-danger)'};"
                                ?disabled=${isSelf}
                                @click=${() => this.openUserEdit(u, true)}
                              >
                                删除
                              </button>
                            `
                          : html`
                              <button
                                type="button"
                                class="btn ${isAdmin ? 'btn-ghost' : 'btn-outline'} btn-sm"
                                ?disabled=${this.busyId === u.id}
                                @click=${() => this.togglePlatformAdmin(u)}
                              >
                                ${isAdmin ? '回收系统管理员' : '设为系统管理员'}
                              </button>
                              <button type="button" class="btn btn-outline btn-sm" @click=${() => this.openUserEdit(u)}>
                                编辑
                              </button>
                              <button
                                type="button"
                                class="btn btn-ghost btn-sm"
                                style="color:${isSelf ? 'var(--pine-text-muted)' : 'var(--pine-danger)'};"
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
        </pine-data-table>
      </div>
    `;
  }

  private renderAuthz() {
    const m = this.matrix;
    if (!m) {
      return html`<pine-empty-state compact icon="lock" title="暂无权限矩阵数据"></pine-empty-state>`;
    }
    const roleOrder = [...m.roles].sort((a, b) => a.rank - b.rank);
    const perms: AuthzPermission[] = [...m.permissions].sort((a, b) => a.sort_order - b.sort_order);
    const moduleLabels = m.module_labels ?? {};
    const dirty = this.isDirtyAuthz();
    return html`
      <div class="stack-md">
        <div class="card card-pad">
          <div class="section-head">
            <h2>角色与权限矩阵</h2>
            <span class="badge st-info mono">策略版本 v${m.version}</span>
          </div>
          <div class="table-wrap">
            <table class="pine-table">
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
                ${perms.map(
                  (p) => html`
                    <tr>
                      <td class="perm-cell">
                        <div style="font-weight:600;">
                          ${p.label}
                          ${p.risk === 'high' ? html`<span class="badge st-warn" style="margin-left:4px;">高风险</span>` : null}
                          ${p.lock_owner ? html`<span class="badge st-neutral" style="margin-left:4px;">Owner 锁定</span>` : null}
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
                            <div class="perm-check">
                              <pine-checkbox
                                ariaLabel="${r.name}-${p.label}"
                                ?checked=${direct}
                                ?disabled=${locked || this.saving}
                                @change=${() => this.togglePermission(r.code, p.code)}
                              ></pine-checkbox>
                              <span class="badge ${effective ? (direct ? 'st-ok' : 'st-info') : 'st-neutral'}">
                                ${effective ? (direct ? '直接' : '继承') : '无'}
                              </span>
                            </div>
                          </td>
                        `;
                      })}
                    </tr>
                  `
                )}
              </tbody>
            </table>
          </div>

          <div class="reason-bar">
            <pine-form-field label="权限变更原因" required width="lg" flush>
              <textarea
                class="textarea"
                rows="2"
                placeholder="填写本次权限矩阵变更的审计原因"
                .value=${this.reason}
                @input=${(e: Event) => {
                  this.reason = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
            </pine-form-field>
            <div class="form-actions" style="margin-top:0;">
              <button type="button" class="btn btn-ghost btn-sm" @click=${() => void this.reloadAuthz()}>重新加载</button>
              <button
                type="button"
                class="btn btn-outline btn-sm"
                ?disabled=${this.saving || !dirty}
                @click=${() => {
                  if (this.matrix) this.draft = cloneDirect(this.matrix.direct);
                }}
              >
                放弃修改
              </button>
              <button
                type="button"
                class="btn btn-primary btn-sm"
                ?disabled=${this.saving || !dirty || !this.reason.trim()}
                @click=${() => this.saveAuthz()}
              >
                ${this.saving ? '保存中...' : `保存并生效（v${m.version}）`}
              </button>
            </div>
          </div>
        </div>

        <div class="card card-pad">
          <div class="section-head">
            <h2>策略变更记录</h2>
            <span class="muted tnum" style="font-size:12px;">近 ${this.revisions.length} 条修订</span>
          </div>
          <pine-form-field label="回滚原因（执行回滚前必填）" width="lg">
            <textarea
              class="textarea"
              rows="2"
              placeholder="填写策略回滚审计原因"
              .value=${this.rollbackReason}
              @input=${(e: Event) => {
                this.rollbackReason = (e.target as HTMLTextAreaElement).value;
              }}
            ></textarea>
          </pine-form-field>
          <pine-data-table borderless ?empty=${this.revisions.length === 0} emptyIcon="file-text" emptyTitle="暂无权限策略变更记录">
            <table class="pine-table">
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
                ${this.revisions.map(
                  (rev) => html`
                    <tr>
                      <td class="mono" style="font-weight:600;">v${rev.version}</td>
                      <td>${rev.reason}</td>
                      <td class="muted">${rev.actor_email}</td>
                      <td class="muted tnum">${formatRelativeTime(rev.created_at)}</td>
                      <td style="text-align:right;">
                        <button
                          type="button"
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
          </pine-data-table>
        </div>
      </div>
    `;
  }

  private renderAudit() {
    return html`
      <pine-data-table ?empty=${this.auditLogs.length === 0} emptyIcon="file-text" emptyTitle="暂无平台审计记录">
        <div slot="header" class="card-header">
          <span style="font-weight:600;">平台审计日志</span>
          <button type="button" class="btn btn-outline btn-sm" @click=${() => void this.refreshAudit()}>刷新</button>
        </div>
        <table class="pine-table">
          <thead>
            <tr>
              <th>时间</th>
              <th>操作人</th>
              <th>动作</th>
              <th>摘要</th>
            </tr>
          </thead>
          <tbody>
            ${this.auditLogs.map(
              (log) => html`
                <tr>
                  <td class="muted tnum">${formatRelativeTime(log.created_at)}</td>
                  <td class="mono">${log.actor_email}</td>
                  <td><span class="badge st-neutral">${log.action}</span></td>
                  <td>${log.summary}</td>
                </tr>
              `
            )}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  override render() {
    const user = appState.user;
    return html`
      <pine-list-layout heading="平台管理" compactHeader>
        ${user ? html`<span slot="header-meta" class="badge st-info">${user.email} · 系统管理员</span>` : null}
        <button
          slot="header-actions"
          type="button"
          class="btn btn-outline btn-sm"
          ?disabled=${this.loading}
          @click=${() => void this.loadAll()}
        >
          ${this.loading ? '加载中...' : '刷新数据'}
        </button>

        <pine-tabs
          slot="tabs"
          .items=${ADMIN_TABS}
          .value=${this.tab}
          @change=${(e: CustomEvent<{ value: string }>) => this.selectTab(e.detail.value as AdminTab)}
        ></pine-tabs>

        ${this.loadError && !this.matrix
          ? html`
              <pine-alert tone="danger" heading="无法加载平台管理数据">
                ${this.loadError}
                <button slot="actions" type="button" class="btn btn-primary btn-sm" @click=${() => void this.loadAll()}>
                  重试
                </button>
              </pine-alert>
            `
          : html`
              ${this.loading && !this.matrix
                ? html`
                    <div class="card card-pad stack-sm">
                      <div class="skeleton" style="height:20px;width:30%;"></div>
                      <div class="skeleton" style="height:48px;width:100%;"></div>
                    </div>
                  `
                : null}
              ${this.tab === 'overview' ? this.renderOverview() : null}
              ${this.tab === 'orgs' ? this.renderOrgs() : null}
              ${this.tab === 'users' ? this.renderUsers() : null}
              ${this.tab === 'authz' ? this.renderAuthz() : null}
              ${this.tab === 'audit' ? this.renderAudit() : null}
            `}

        <div slot="overlays">
          ${this.renderOrgCreateModal()}
          ${this.renderOrgEditDrawer()}
          ${this.renderUserCreateModal()}
          ${this.renderUserEditDrawer()}
        </div>
      </pine-list-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-admin-view': PineAdminView;
  }
}
