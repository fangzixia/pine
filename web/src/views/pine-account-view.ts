import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type OrgMember,
  type OrgRolesReadonly,
} from '../api/client';
import { appState, formatRelativeTime, orgRoleLabel } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';

type AccountTab = 'profile' | 'members';

/**
 * 账号管理视图：整合「个人账号」（个人资料、密码、所属组织切换、退出登录）
 * 与「组织成员」（当前组织成员列表、按邮箱新建/添加成员账号、角色调整、重发激活）。
 */
@customElement('pine-account-view')
export class PineAccountView extends LitElement {
  /** 由路由传入的初始标签页（profile | members）。 */
  @property({ attribute: false }) accountTab: AccountTab = 'profile';

  @state() private tab: AccountTab = 'profile';

  // 个人账号状态
  @state() private displayName = '';
  @state() private email = '';
  @state() private profilePassword = '';
  @state() private savingProfile = false;

  @state() private currentPassword = '';
  @state() private newPassword = '';
  @state() private confirmPassword = '';
  @state() private savingPassword = false;
  @state() private switchingOrgId = '';
  /** 当前账号所属的全部组织 */
  @state() private orgs: Array<{ id: string; slug: string; name: string }> = [];

  // 组织成员状态
  @state() private members: OrgMember[] = [];
  @state() private membersLoaded = false;
  @state() private memberCreating = false;
  @state() private newMemberEmail = '';
  @state() private newMemberName = '';
  @state() private newMemberRole: 'admin' | 'member' = 'member';
  @state() private newMemberReason = '';
  @state() private memberBusy = false;
  /** 当前组织的角色权限矩阵（只读），用于新建成员时展示所选角色的权限范围。 */
  @state() private orgRoles: OrgRolesReadonly | null = null;

  private readonly onStateChange = (): void => {
    if (appState.route.view === 'account') {
      const next = (appState.route.accountTab ?? 'profile') as AccountTab;
      if (next !== this.tab) {
        this.tab = next;
        if (next === 'members' && !this.membersLoaded) {
          void this.loadMembers();
        }
      }
    }
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    this.tab = this.accountTab;
    this.displayName = appState.user?.display_name ?? '';
    this.email = appState.user?.email ?? '';
    appState.addEventListener('change', this.onStateChange);
    void this.loadOrgs();
    if (this.tab === 'members') {
      void this.loadMembers();
    }
  }

  override disconnectedCallback(): void {
    appState.removeEventListener('change', this.onStateChange);
    super.disconnectedCallback();
  }

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('accountTab') && this.accountTab !== this.tab) {
      this.tab = this.accountTab;
      if (this.tab === 'members' && !this.membersLoaded) {
        void this.loadMembers();
      }
    }
  }

  private selectTab(next: AccountTab): void {
    this.tab = next;
    appState.navigate(next === 'members' ? '/account/members' : '/account');
    if (next === 'members' && !this.membersLoaded) {
      void this.loadMembers();
    }
  }

  private async loadOrgs(): Promise<void> {
    await appState.ready;
    this.displayName = appState.user?.display_name ?? this.displayName;
    this.email = appState.user?.email ?? this.email;
    this.orgs = (await api.listUserOrgs().catch(() => [])) ?? [];
  }

  private async loadMembers(): Promise<void> {
    await appState.ready;
    const canMemberAccount = appState.can('member:account');
    try {
      const [members, roles] = await Promise.all([
        api.listMembers().catch(() => [] as OrgMember[]),
        canMemberAccount ? api.getOrgRoles().catch(() => null) : Promise.resolve(null),
      ]);
      this.members = members ?? [];
      this.orgRoles = roles ?? null;
      this.membersLoaded = true;
    } catch {
      appState.showToast('加载组织成员失败', 'danger');
    }
  }

  private async refreshMembers(): Promise<void> {
    try {
      this.members = (await api.listMembers()) ?? [];
    } catch {
      // 刷新失败时保留现有列表
    }
  }

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .account-tabs {
        margin-bottom: 20px;
      }

      .account-wrap {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 20px;
        align-items: start;
        width: 100%;
        padding-bottom: 48px;
      }

      .account-wrap .span-full {
        grid-column: 1 / -1;
      }

      .members-stack {
        display: flex;
        flex-direction: column;
        gap: 16px;
        padding-bottom: 48px;
      }

      @media (max-width: 980px) {
        .account-wrap {
          grid-template-columns: 1fr;
        }
      }

      .section-title {
        font-size: 15px;
        font-weight: 600;
        margin-bottom: 14px;
      }

      .form-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
        gap: 14px;
      }

      .edit-panel {
        padding: 18px;
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-bg-subtle);
      }

      .edit-panel .grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
        gap: 12px;
        margin-bottom: 12px;
      }

      .inline-row {
        display: flex;
        gap: 8px;
        align-items: center;
        flex-wrap: wrap;
      }

      .org-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 14px;
        border: 1px solid var(--pine-border);
        border-radius: 10px;
        margin-bottom: 10px;
        background: var(--pine-surface);
        font-size: 13px;
      }

      .org-row.current {
        border-color: var(--pine-primary);
        background: var(--pine-bg-subtle);
      }
    `,
  ];

  private async saveProfile(e: Event): Promise<void> {
    e.preventDefault();
    const name = this.displayName.trim();
    const mail = this.email.trim().toLowerCase();
    if (!name) {
      appState.showToast('显示名不能为空', 'warning');
      return;
    }
    if (!mail) {
      appState.showToast('邮箱不能为空', 'warning');
      return;
    }
    const payload: { display_name?: string; email?: string; current_password?: string } = {};
    if (name !== (appState.user?.display_name ?? '')) payload.display_name = name;
    const emailChanged = mail !== (appState.user?.email ?? '');
    if (emailChanged) {
      if (!this.profilePassword) {
        appState.showToast('修改登录邮箱需要输入当前密码', 'warning');
        return;
      }
      payload.email = mail;
      payload.current_password = this.profilePassword;
    }
    if (!payload.display_name && !payload.email) {
      appState.showToast('资料没有变化', 'info');
      return;
    }
    this.savingProfile = true;
    try {
      await api.updateProfile(payload);
      this.profilePassword = '';
      await appState.bootstrap();
      this.displayName = appState.user?.display_name ?? name;
      this.email = appState.user?.email ?? mail;
      appState.showToast('账号资料已更新', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存资料失败', 'danger');
    } finally {
      this.savingProfile = false;
    }
  }

  private async savePassword(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.currentPassword) {
      appState.showToast('请输入当前密码', 'warning');
      return;
    }
    if (this.newPassword.length < 8) {
      appState.showToast('新密码长度不能少于 8 位', 'warning');
      return;
    }
    if (this.newPassword !== this.confirmPassword) {
      appState.showToast('两次输入的新密码不一致', 'warning');
      return;
    }
    this.savingPassword = true;
    try {
      await api.changePassword(this.currentPassword, this.newPassword);
      this.currentPassword = '';
      this.newPassword = '';
      this.confirmPassword = '';
      appState.showToast('密码已更新，其他设备的登录会话已失效', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '修改密码失败', 'danger');
    } finally {
      this.savingPassword = false;
    }
  }

  private async switchOrg(orgId: string): Promise<void> {
    if (orgId === appState.user?.organization_id) return;
    this.switchingOrgId = orgId;
    try {
      await api.switchOrg(orgId);
      appState.showToast('已切换当前组织，正在刷新数据', 'success');
      window.location.reload();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '切换组织失败', 'danger');
      this.switchingOrgId = '';
    }
  }

  private async logout(): Promise<void> {
    try {
      await api.logout();
    } catch {
      // 会话可能已失效，仍清理本地状态
    }
    appState.user = null;
    this.orgs = [];
    appState.navigate('/auth');
  }

  private resetMemberForms(): void {
    this.memberCreating = false;
    this.newMemberEmail = '';
    this.newMemberName = '';
    this.newMemberRole = 'member';
    this.newMemberReason = '';
  }

  /** 当前操作者可分配的开户角色（与后端 domain.CanCreateMemberRole 保持一致）。 */
  private memberRoleOptions(): Array<'admin' | 'member'> {
    const actor = appState.user?.role ?? '';
    if (actor === 'owner') return ['admin', 'member'];
    if (actor === 'admin') return ['member'];
    return [];
  }

  /** 根据操作者角色计算可授予的目标角色（与后端 domain.CanAssignRole 保持一致）。 */
  private assignableRoles(targetRole: string): Array<'owner' | 'admin' | 'member'> {
    const actor = appState.user?.role ?? '';
    if (actor === 'owner') return ['owner', 'admin', 'member'];
    if (actor === 'admin' && targetRole === 'member') return ['member'];
    return [];
  }

  private roleLabel(role: string): string {
    if (role === 'owner') return '所有者';
    if (role === 'admin') return '管理员';
    return '成员';
  }

  private rolePermissionLabels(role: string): string[] {
    const matrix = this.orgRoles;
    if (!matrix) return [];
    const labelByCode = new Map(matrix.permissions.map((p) => [p.code, p.label]));
    return (matrix.effective[role] ?? []).map((code) => labelByCode.get(code) ?? code);
  }

  private async openMemberCreate(): Promise<void> {
    this.resetMemberForms();
    this.memberCreating = true;
    if (!this.orgRoles) {
      try {
        this.orgRoles = await api.getOrgRoles();
      } catch {
        // 权限矩阵加载失败时仍可开户，仅不展示角色权限预览
      }
    }
  }

  private async createMemberAccount(): Promise<void> {
    if (!appState.can('member:account')) {
      appState.showToast('当前角色缺少 member:account 权限，无法新建成员账号', 'warning');
      return;
    }
    const email = this.newMemberEmail.trim().toLowerCase();
    if (!email || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
      appState.showToast('请输入有效的邮箱地址', 'warning');
      return;
    }
    const role = this.newMemberRole;
    if (!this.memberRoleOptions().includes(role)) {
      appState.showToast('当前角色无权创建该角色成员', 'warning');
      return;
    }
    this.memberBusy = true;
    try {
      const created = await api.createOrgMemberAccount({
        email,
        display_name: this.newMemberName.trim() || undefined,
        role,
        reason: this.newMemberReason.trim() || undefined,
      });
      this.resetMemberForms();
      appState.showToast(
        created.pending_activation
          ? `${this.roleLabel(created.role)}「${created.email}」已开户并加入本组织，激活邮件已发送`
          : `${this.roleLabel(created.role)}「${created.email}」已加入本组织`,
        'success'
      );
      await this.refreshMembers();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '新建成员账号失败', 'danger');
    } finally {
      this.memberBusy = false;
    }
  }

  private async resendMemberActivation(m: OrgMember): Promise<void> {
    if (!appState.can('member:account')) {
      appState.showToast('当前角色缺少 member:account 权限，无法重发激活', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `向「${m.email}」重发激活邮件？`,
      message: '系统将向该邮箱发送新的激活链接（7 天内有效），此前未使用的激活链接将立即失效。',
      confirmText: '确认发送',
      tone: 'primary',
    });
    if (!ok) return;
    this.memberBusy = true;
    try {
      await api.resendOrgMemberActivation(m.user_id);
      appState.showToast(`激活邮件已重新发送至 ${m.email}`, 'success');
      await this.refreshMembers();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '重发激活邮件失败', 'danger');
    } finally {
      this.memberBusy = false;
    }
  }

  private renderMemberCreatePanel() {
    if (!this.memberCreating) return null;
    const busy = this.memberBusy;
    const roleOptions = this.memberRoleOptions();
    const activeRole = roleOptions.includes(this.newMemberRole) ? this.newMemberRole : (roleOptions[0] ?? 'member');
    const permLabels = this.rolePermissionLabels(activeRole);
    return html`
      <div class="card edit-panel">
        <div class="section-head" style="margin-bottom:12px;">
          <h2 style="font-size:15px;">新建成员账号</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => this.resetMemberForms()}>关闭</button>
        </div>
        <div class="grid">
          <div class="field">
            <label class="field-label">登录邮箱</label>
            <input
              class="input"
              type="email"
              placeholder="member@example.com"
              .value=${this.newMemberEmail}
              @input=${(e: Event) => {
                this.newMemberEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">显示名（可选）</label>
            <input
              class="input"
              placeholder="例如：李四"
              .value=${this.newMemberName}
              @input=${(e: Event) => {
                this.newMemberName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">组织角色</label>
            <select
              class="select"
              .value=${activeRole}
              @change=${(e: Event) => {
                this.newMemberRole = (e.target as HTMLSelectElement).value as 'admin' | 'member';
              }}
            >
              ${roleOptions.map(
                (r) => html`<option value=${r} ?selected=${r === activeRole}>
                  ${r === 'admin' ? '管理员 (admin)' : '成员 (member)'}
                </option>`
              )}
            </select>
          </div>
          <div class="field">
            <label class="field-label">创建原因（可选）</label>
            <input
              class="input"
              placeholder="例如：新员工入职"
              .value=${this.newMemberReason}
              @input=${(e: Event) => {
                this.newMemberReason = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>
        ${permLabels.length > 0
          ? html`
              <div class="field" style="margin-bottom:12px;">
                <label class="field-label">角色权限</label>
                <div style="display:flex;flex-wrap:wrap;gap:6px;">
                  ${permLabels.map((label) => html`<span class="badge st-info">${label}</span>`)}
                </div>
              </div>
            `
          : null}
        <div class="inline-row">
          <button class="btn btn-primary btn-sm" ?disabled=${busy} @click=${() => this.createMemberAccount()}>
            ${busy ? '创建中...' : '创建账号'}
          </button>
          <button class="btn btn-ghost btn-sm" @click=${() => this.resetMemberForms()}>取消</button>
        </div>
      </div>
    `;
  }

  private renderProfileTab() {
    const currentOrgId = appState.user?.organization_id ?? '';
    const orgs = this.orgs;
    return html`
      <div class="account-wrap">
        <div class="card card-pad">
          <div class="section-title">账号信息</div>
          <form @submit=${this.saveProfile}>
            <div class="form-grid">
              <div class="field">
                <label class="field-label">显示名称</label>
                <input
                  class="input"
                  .value=${this.displayName}
                  @input=${(e: Event) => {
                    this.displayName = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <div class="field">
                <label class="field-label">登录邮箱</label>
                <input
                  class="input"
                  type="email"
                  .value=${this.email}
                  @input=${(e: Event) => {
                    this.email = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
            </div>
            ${this.email.trim().toLowerCase() !== (appState.user?.email ?? '')
              ? html`
                  <div class="field" style="margin-top:12px;max-width:320px;">
                    <label class="field-label">当前密码</label>
                    <input
                      class="input"
                      type="password"
                      autocomplete="current-password"
                      .value=${this.profilePassword}
                      @input=${(e: Event) => {
                        this.profilePassword = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </div>
                `
              : null}
            <div style="margin-top:14px;">
              <button class="btn btn-primary" ?disabled=${this.savingProfile}>
                ${this.savingProfile ? '正在保存...' : '保存账号信息'}
              </button>
            </div>
          </form>
        </div>

        <div class="card card-pad">
          <div class="section-title">修改密码</div>
          <form @submit=${this.savePassword}>
            <div class="form-grid">
              <div class="field">
                <label class="field-label">当前密码</label>
                <input
                  class="input"
                  type="password"
                  autocomplete="current-password"
                  .value=${this.currentPassword}
                  @input=${(e: Event) => {
                    this.currentPassword = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <div class="field">
                <label class="field-label">新密码（至少 8 位）</label>
                <input
                  class="input"
                  type="password"
                  autocomplete="new-password"
                  .value=${this.newPassword}
                  @input=${(e: Event) => {
                    this.newPassword = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <div class="field">
                <label class="field-label">确认新密码</label>
                <input
                  class="input"
                  type="password"
                  autocomplete="new-password"
                  .value=${this.confirmPassword}
                  @input=${(e: Event) => {
                    this.confirmPassword = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
            </div>
            <div style="margin-top:14px;">
              <button class="btn btn-primary" ?disabled=${this.savingPassword}>
                ${this.savingPassword ? '正在保存...' : '更新密码'}
              </button>
            </div>
          </form>
        </div>

        <div class="card card-pad span-full">
          <div class="section-title">所属组织</div>
          ${orgs.length === 0
            ? html`<div style="font-size:13px;color:var(--pine-text-muted);">尚未加入任何组织</div>`
            : orgs.map(
                (o) => html`
                  <div class="org-row ${o.id === currentOrgId ? 'current' : ''}">
                    <div style="min-width:0;">
                      <div style="font-size:13.5px;font-weight:600;">
                        ${o.name}
                        ${o.id === currentOrgId
                          ? html`<span style="font-size:11px;color:var(--pine-primary);margin-left:6px;">当前组织</span>`
                          : null}
                      </div>
                      <div style="font-size:11.5px;color:var(--pine-text-muted);" class="mono">${o.slug}</div>
                    </div>
                    <div style="display:flex;align-items:center;gap:8px;">
                      ${o.id === currentOrgId
                        ? html`<span style="font-size:12px;color:var(--pine-text-muted);">${orgRoleLabel(appState.user?.role)}</span>`
                        : html`<button
                            class="btn btn-outline btn-sm"
                            ?disabled=${this.switchingOrgId === o.id}
                            @click=${() => this.switchOrg(o.id)}
                          >
                            ${this.switchingOrgId === o.id ? '切换中...' : '切换到此组织'}
                          </button>`}
                    </div>
                  </div>
                `
              )}
        </div>

        <div
          class="card card-pad span-full"
          style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;"
        >
          <div>
            <div style="font-size:13.5px;font-weight:600;">退出当前账号</div>
          </div>
          <button class="btn btn-outline" @click=${() => this.logout()}>退出登录</button>
        </div>
      </div>
    `;
  }

  private renderMembersTab() {
    const canMemberManage = appState.can('member:manage');
    const canMemberAccount = appState.can('member:account');

    return html`
      <div class="members-stack">
        ${this.renderMemberCreatePanel()}

        <div class="card">
          <div class="card-header">
            <div style="display:flex;align-items:center;gap:10px;">
              <span style="font-weight:600;">组织成员</span>
              <span class="muted" style="font-size:12px;">${this.members.length} 名成员</span>
            </div>
            ${canMemberAccount
              ? html`
                  <button class="btn btn-primary btn-sm" @click=${() => this.openMemberCreate()}>
                    + 新建成员账号
                  </button>
                `
              : null}
          </div>
          <div class="table-wrap">
            <table class="pine-table">
              <thead>
                <tr>
                  <th>成员</th>
                  <th>邮箱</th>
                  <th>角色</th>
                  <th>加入时间</th>
                  ${canMemberAccount ? html`<th style="text-align:right;">状态</th>` : null}
                </tr>
              </thead>
              <tbody>
                ${this.members.length === 0
                  ? html`<tr><td colspan=${canMemberAccount ? 5 : 4} class="muted" style="text-align:center;padding:24px;">暂无成员</td></tr>`
                  : this.members.map(
                      (m, idx) => html`
                        <tr>
                          <td>
                            <div style="display:flex;align-items:center;gap:10px;">
                              <span class="avatar av-${(idx % 5) + 1}" style="width:28px;height:28px;font-size:12px;">
                                ${(m.display_name || m.email).slice(0, 1).toUpperCase()}
                              </span>
                              <span style="font-weight:600;">${m.display_name}</span>
                            </div>
                          </td>
                          <td class="mono">${m.email}</td>
                          <td>
                            ${canMemberManage &&
                            m.user_id !== appState.user?.user_id &&
                            this.assignableRoles(m.role).length > 0
                              ? html`
                                  <select
                                    class="select"
                                    style="height:28px;padding:0 8px;font-size:12px;width:auto;"
                                    .value=${m.role}
                                    @change=${async (e: Event) => {
                                      const nextRole = (e.target as HTMLSelectElement).value as
                                        | 'owner'
                                        | 'admin'
                                        | 'member';
                                      try {
                                        await api.updateOrgMemberRole(m.user_id, nextRole);
                                        appState.showToast(`已将 ${m.display_name || m.email} 调整为 ${nextRole}`, 'success');
                                        await this.refreshMembers();
                                      } catch (err) {
                                        appState.showToast(
                                          err instanceof ApiClientError ? err.message : '调整角色失败',
                                          'danger'
                                        );
                                        await this.refreshMembers();
                                      }
                                    }}
                                  >
                                    ${this.assignableRoles(m.role).map(
                                      (r) => html`<option value=${r} ?selected=${r === m.role}>${r}</option>`
                                    )}
                                  </select>
                                `
                              : html`<span class="badge st-info">${m.role}</span>`}
                          </td>
                          <td class="muted">${formatRelativeTime(m.joined_at)}</td>
                          ${canMemberAccount
                            ? html`
                                <td style="text-align:right;">
                                  ${m.pending_activation
                                    ? html`
                                        <div style="display:flex;gap:6px;justify-content:flex-end;align-items:center;">
                                          <span class="badge st-warn">待激活</span>
                                          <button
                                            class="btn btn-outline btn-sm"
                                            ?disabled=${this.memberBusy}
                                            @click=${() => this.resendMemberActivation(m)}
                                          >
                                            重发激活
                                          </button>
                                        </div>
                                      `
                                    : null}
                                </td>
                              `
                            : null}
                        </tr>
                      `
                    )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    `;
  }

  override render() {
    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">账号管理</h1>
        </div>
      </div>

      <div class="tabs account-tabs" role="tablist" aria-label="账号管理分类">
        <button
          type="button"
          role="tab"
          aria-selected=${this.tab === 'profile'}
          class="tab ${this.tab === 'profile' ? 'active' : ''}"
          @click=${() => this.selectTab('profile')}
        >
          个人账号
        </button>
        <button
          type="button"
          role="tab"
          aria-selected=${this.tab === 'members'}
          class="tab ${this.tab === 'members' ? 'active' : ''}"
          @click=${() => this.selectTab('members')}
        >
          组织成员
        </button>
      </div>

      ${this.tab === 'profile' ? this.renderProfileTab() : this.renderMembersTab()}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-account-view': PineAccountView;
  }
}
