import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AuthzPermissionNode,
  type OrgInvitation,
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
import '../components/ui';
import '../components/templates';
import type { PineSettingsNavItem } from '../components/templates';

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
  /** 当前账号收到的待确认组织加入邀请 */
  @state() private invitations: OrgInvitation[] = [];
  @state() private inviteBusyCode = '';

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
    const [orgs, invites] = await Promise.all([
      api.listUserOrgs().catch(() => []),
      api.listMyInvitations().catch(() => [] as OrgInvitation[]),
    ]);
    this.orgs = orgs ?? [];
    this.invitations = invites ?? [];
  }

  private async acceptInvitation(inv: OrgInvitation): Promise<void> {
    this.inviteBusyCode = inv.invite_code;
    try {
      await api.acceptOrgInvitation(inv.invite_code);
      appState.showToast(`已加入组织「${inv.organization_name || inv.organization_slug || ''}」`, 'success');
      await this.loadOrgs();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '接受邀请失败', 'danger');
    } finally {
      this.inviteBusyCode = '';
    }
  }

  private async declineInvitation(inv: OrgInvitation): Promise<void> {
    this.inviteBusyCode = inv.invite_code;
    try {
      await api.declineOrgInvitation(inv.invite_code);
      appState.showToast('已拒绝该组织邀请', 'info');
      await this.loadOrgs();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '拒绝邀请失败', 'danger');
    } finally {
      this.inviteBusyCode = '';
    }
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
      .section-title {
        font-size: var(--pine-text-lg);
        font-weight: 600;
        margin-bottom: 14px;
      }

      .org-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 11px 14px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        margin-bottom: 8px;
        background: var(--pine-surface);
        font-size: 13px;
      }

      .org-row:last-child {
        margin-bottom: 0;
      }

      .org-row.current {
        border-color: var(--pine-primary-border);
        background: var(--pine-primary-soft);
      }

      .perm-tree {
        display: flex;
        flex-direction: column;
        gap: 10px;
        padding: 10px 12px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
      }

      .perm-tree-group {
        display: flex;
        flex-direction: column;
        gap: 6px;
      }

      .perm-tree-title {
        font-size: var(--pine-text-sm);
        font-weight: 600;
        color: var(--pine-text);
      }

      .perm-tree-branch {
        padding-left: 12px;
        border-left: 1px solid var(--pine-border-strong);
        display: flex;
        flex-direction: column;
        gap: 6px;
      }

      .perm-tree-sub {
        display: flex;
        flex-direction: column;
        gap: 4px;
      }

      .perm-tree-subtitle {
        font-size: var(--pine-text-xs);
        font-weight: 500;
        color: var(--pine-text-muted);
      }

      .perm-tags {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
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
    this.orgs = [];
    await appState.logout();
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

  private rolePermissionTree(role: string): AuthzPermissionNode[] {
    const matrix = this.orgRoles;
    if (!matrix) return [];
    const effSet = new Set(matrix.effective[role] ?? []);
    if (effSet.size === 0) return [];
    const labelByCode = new Map(matrix.permissions.map((p) => [p.code, p.label]));

    const prune = (nodes: readonly AuthzPermissionNode[]): AuthzPermissionNode[] => {
      const out: AuthzPermissionNode[] = [];
      for (const node of nodes) {
        if (node.kind === 'permission') {
          const code = node.permission_code ?? node.key;
          if (effSet.has(code)) {
            out.push({ ...node, label: labelByCode.get(code) ?? node.label });
          }
          continue;
        }
        const children = prune(node.children ?? []);
        if (children.length > 0) {
          out.push({ ...node, children });
        }
      }
      return out;
    };
    return prune(matrix.permission_tree ?? []);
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
        created.invitation_pending
          ? `已向已有账号「${created.email}」发送组织加入邀请，待对方确认后生效`
          : created.pending_activation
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

  private async removeMember(m: OrgMember): Promise<void> {
    if (!appState.can('member:manage')) {
      appState.showToast('当前角色无权移除组织成员', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `移除成员「${m.display_name || m.email}」？`,
      message: '移除后该成员将立即失去本组织的访问权限，可由管理员后续重新加入。',
      confirmText: '确认移除',
      tone: 'danger',
    });
    if (!ok) return;
    this.memberBusy = true;
    try {
      await api.removeOrgMember(m.user_id);
      appState.showToast(`已将 ${m.display_name || m.email} 移出当前组织`, 'success');
      await this.refreshMembers();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '移除成员失败', 'danger');
    } finally {
      this.memberBusy = false;
    }
  }

  private renderMemberCreateModal() {
    const busy = this.memberBusy;
    const roleOptions = this.memberRoleOptions();
    const activeRole = roleOptions.includes(this.newMemberRole) ? this.newMemberRole : (roleOptions[0] ?? 'member');
    const permTree = this.rolePermissionTree(activeRole);
    return html`
      <pine-modal
        ?open=${this.memberCreating}
        heading="新建成员账号"
        size="md"
        @close=${() => this.resetMemberForms()}
      >
        <div class="grid-2" style="gap:12px;">
          <pine-form-field label="登录邮箱" required flush>
            <input
              class="input"
              type="email"
              placeholder="member@example.com"
              .value=${this.newMemberEmail}
              @input=${(e: Event) => {
                this.newMemberEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
          <pine-form-field label="显示名（可选）" flush>
            <input
              class="input"
              placeholder="例如：李四"
              .value=${this.newMemberName}
              @input=${(e: Event) => {
                this.newMemberName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
        </div>

        <pine-form-field label="组织角色" width="md" style="margin-top:14px;">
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
        </pine-form-field>

        <pine-form-field label="创建原因（可选）" flush>
          <textarea
            class="textarea"
            rows="2"
            placeholder="例如：新员工入职"
            .value=${this.newMemberReason}
            @input=${(e: Event) => {
              this.newMemberReason = (e.target as HTMLTextAreaElement).value;
            }}
          ></textarea>
        </pine-form-field>

        ${permTree.length > 0
          ? html`
              <pine-form-field label="角色权限范围" style="margin-top:14px;" flush>
                <div class="perm-tree">
                  ${permTree.map(
                    (root) => html`
                      <div class="perm-tree-group">
                        <div class="perm-tree-title">${root.label}</div>
                        <div class="perm-tree-branch">
                          ${(root.children ?? []).some((c) => c.kind === 'group')
                            ? (root.children ?? []).map((child) =>
                                child.kind === 'group'
                                  ? html`
                                      <div class="perm-tree-sub">
                                        <div class="perm-tree-subtitle">${child.label}</div>
                                        <div class="perm-tags">
                                          ${(child.children ?? []).map(
                                            (leaf) => html`<span class="badge st-info">${leaf.label}</span>`
                                          )}
                                        </div>
                                      </div>
                                    `
                                  : html`<span class="badge st-info">${child.label}</span>`
                              )
                            : html`
                                <div class="perm-tags">
                                  ${(root.children ?? []).map(
                                    (leaf) => html`<span class="badge st-info">${leaf.label}</span>`
                                  )}
                                </div>
                              `}
                        </div>
                      </div>
                    `
                  )}
                </div>
              </pine-form-field>
            `
          : null}

        <button slot="footer" type="button" class="btn btn-outline" @click=${() => this.resetMemberForms()}>
          取消
        </button>
        <button
          slot="footer"
          type="button"
          class="btn btn-primary"
          ?disabled=${busy}
          @click=${() => this.createMemberAccount()}
        >
          ${busy ? '创建中...' : '创建账号'}
        </button>
      </pine-modal>
    `;
  }

  private renderProfileTab() {
    const currentOrgId = appState.user?.organization_id ?? '';
    const orgs = this.orgs;
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>账号信息</h2>
        </div>
        <form @submit=${this.saveProfile}>
          <div class="grid-2" style="gap:14px;">
            <pine-form-field label="显示名称" required flush>
              <input
                class="input"
                .value=${this.displayName}
                @input=${(e: Event) => {
                  this.displayName = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
            <pine-form-field label="登录邮箱" required flush>
              <input
                class="input"
                type="email"
                .value=${this.email}
                @input=${(e: Event) => {
                  this.email = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
          </div>
          ${this.email.trim().toLowerCase() !== (appState.user?.email ?? '')
            ? html`
                <pine-form-field label="当前密码（修改邮箱需校验）" required width="md" style="margin-top:14px;" flush>
                  <input
                    class="input"
                    type="password"
                    autocomplete="current-password"
                    .value=${this.profilePassword}
                    @input=${(e: Event) => {
                      this.profilePassword = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>
              `
            : null}
          <div class="form-actions">
            <button type="submit" class="btn btn-primary" ?disabled=${this.savingProfile}>
              ${this.savingProfile ? '正在保存...' : '保存账号信息'}
            </button>
          </div>
        </form>
      </div>

      <div class="card card-pad">
        <div class="section-head">
          <h2>修改密码</h2>
        </div>
        <form @submit=${this.savePassword}>
          <div class="grid-3" style="gap:14px;">
            <pine-form-field label="当前密码" required flush>
              <input
                class="input"
                type="password"
                autocomplete="current-password"
                .value=${this.currentPassword}
                @input=${(e: Event) => {
                  this.currentPassword = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
            <pine-form-field label="新密码（至少 8 位）" required flush>
              <input
                class="input"
                type="password"
                autocomplete="new-password"
                .value=${this.newPassword}
                @input=${(e: Event) => {
                  this.newPassword = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
            <pine-form-field label="确认新密码" required flush>
              <input
                class="input"
                type="password"
                autocomplete="new-password"
                .value=${this.confirmPassword}
                @input=${(e: Event) => {
                  this.confirmPassword = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
          </div>
          <div class="form-actions">
            <button type="submit" class="btn btn-primary" ?disabled=${this.savingPassword}>
              ${this.savingPassword ? '正在保存...' : '更新密码'}
            </button>
          </div>
        </form>
      </div>

      <div class="card card-pad">
        <div class="section-head">
          <h2>所属组织</h2>
        </div>
        ${orgs.length === 0
          ? html`<div class="muted" style="font-size:13px;">尚未加入任何组织</div>`
          : orgs.map(
              (o) => html`
                <div class="org-row ${o.id === currentOrgId ? 'current' : ''}">
                  <div style="min-width:0;">
                    <div class="row-gap">
                      <span style="font-weight:600;">${o.name}</span>
                      ${o.id === currentOrgId ? html`<span class="badge st-info">当前组织</span>` : null}
                    </div>
                    <div class="mono muted" style="font-size:11.5px;margin-top:2px;">${o.slug}</div>
                  </div>
                  <div class="row-gap">
                    ${o.id === currentOrgId
                      ? html`<span class="muted" style="font-size:12px;">${orgRoleLabel(appState.user?.role)}</span>`
                      : html`<button
                          type="button"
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

      ${this.invitations.length > 0
        ? html`
            <div class="card card-pad">
              <div class="section-head">
                <h2>待确认组织邀请</h2>
              </div>
              ${this.invitations.map(
                (inv) => html`
                  <div class="org-row">
                    <div style="min-width:0;">
                      <div class="row-gap">
                        <span style="font-weight:600;">${inv.organization_name || inv.organization_slug}</span>
                        <span class="badge st-warn">${this.roleLabel(inv.role)}</span>
                      </div>
                      <div class="mono muted" style="font-size:11.5px;margin-top:2px;">
                        ${inv.organization_slug || inv.organization_id}
                      </div>
                    </div>
                    <div class="row-gap">
                      <button
                        type="button"
                        class="btn btn-outline btn-sm"
                        ?disabled=${this.inviteBusyCode === inv.invite_code}
                        @click=${() => void this.declineInvitation(inv)}
                      >
                        拒绝
                      </button>
                      <button
                        type="button"
                        class="btn btn-primary btn-sm"
                        ?disabled=${this.inviteBusyCode === inv.invite_code}
                        @click=${() => void this.acceptInvitation(inv)}
                      >
                        ${this.inviteBusyCode === inv.invite_code ? '处理中...' : '接受加入'}
                      </button>
                    </div>
                  </div>
                `
              )}
            </div>
          `
        : null}

      <div class="card card-pad row-between">
        <span style="font-size:13.5px;font-weight:600;">退出当前账号</span>
        <button type="button" class="btn btn-outline btn-sm" @click=${() => this.logout()}>退出登录</button>
      </div>
    `;
  }

  private renderMembersTab() {
    const canMemberManage = appState.can('member:manage');
    const canMemberAccount = appState.can('member:account');

    return html`
      <pine-data-table
        ?empty=${this.members.length === 0}
        emptyIcon="users"
        emptyTitle="暂无组织成员"
      >
        <div slot="header" class="card-header">
          <div class="row-gap">
            <span style="font-weight:600;">组织成员</span>
            <span class="badge st-neutral tnum">${this.members.length} 名</span>
          </div>
          ${canMemberAccount
            ? html`
                <button type="button" class="btn btn-primary btn-sm" @click=${() => this.openMemberCreate()}>
                  + 新建成员账号
                </button>
              `
            : null}
        </div>
        <table class="pine-table">
          <thead>
            <tr>
              <th>成员</th>
              <th>邮箱</th>
              <th>角色</th>
              <th>加入时间</th>
              ${canMemberAccount || canMemberManage ? html`<th style="text-align:right;">操作</th>` : null}
            </tr>
          </thead>
          <tbody>
            ${this.members.map((m, idx) => {
              const avatarPalette = ['av-indigo', 'av-emerald', 'av-amber', 'av-zinc', 'av-sky'] as const;
              const avatarCls = avatarPalette[idx % avatarPalette.length] ?? 'av-indigo';
              const actorRole = appState.user?.role ?? '';
              const canRemoveThis =
                canMemberManage &&
                m.user_id !== appState.user?.user_id &&
                (actorRole === 'owner' ? m.role !== 'owner' : actorRole === 'admin' && m.role === 'member');
              return html`
                <tr>
                  <td>
                    <div class="row-gap">
                      <span class="avatar ${avatarCls}" style="width:28px;height:28px;font-size:12px;">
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
                  <td class="muted tnum">${formatRelativeTime(m.joined_at)}</td>
                  ${canMemberAccount || canMemberManage
                    ? html`
                        <td style="text-align:right;">
                          <div class="row-gap" style="justify-content:flex-end;">
                            ${canMemberAccount && m.pending_activation
                              ? html`
                                  <span class="badge st-warn">待激活</span>
                                  <button
                                    type="button"
                                    class="btn btn-outline btn-sm"
                                    ?disabled=${this.memberBusy}
                                    @click=${() => this.resendMemberActivation(m)}
                                  >
                                    重发激活
                                  </button>
                                `
                              : null}
                            ${canRemoveThis
                              ? html`
                                  <button
                                    type="button"
                                    class="btn btn-ghost btn-sm"
                                    style="color:var(--pine-danger);"
                                    ?disabled=${this.memberBusy}
                                    @click=${() => void this.removeMember(m)}
                                  >
                                    移除
                                  </button>
                                `
                              : null}
                          </div>
                        </td>
                      `
                    : null}
                </tr>
              `;
            })}
          </tbody>
        </table>
      </pine-data-table>
    `;
  }

  override render() {
    const navItems: PineSettingsNavItem[] = [
      { id: 'profile', label: '个人账号', icon: 'shield' },
      { id: 'members', label: '组织成员', icon: 'users', badge: this.membersLoaded ? String(this.members.length) : undefined },
    ];

    return html`
      <pine-settings-layout
        heading="账号管理"
        .navItems=${navItems}
        .activeId=${this.tab}
        @nav-change=${(e: CustomEvent<{ id: string }>) => this.selectTab(e.detail.id as AccountTab)}
      >
        ${this.tab === 'profile' ? this.renderProfileTab() : this.renderMembersTab()}
        <div slot="overlays">${this.renderMemberCreateModal()}</div>
      </pine-settings-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-account-view': PineAccountView;
  }
}
