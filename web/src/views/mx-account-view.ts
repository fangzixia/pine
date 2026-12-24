import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, ApiClientError } from '../api/client';
import { appState, orgRoleLabel } from '../state/app-state';
import { mxBaseStyles, mxButtonStyles, mxCardStyles, mxFormStyles } from '../styles/primitives';

/**
 * 账号中心：账号只属于用户本人（不归属任何组织），密码、资料与所属组织信息仅在此个人页面展示；
 * 支持切换当前组织与退出登录。
 */
@customElement('mx-account-view')
export class MxAccountView extends LitElement {
  @state() private displayName = '';
  @state() private email = '';
  @state() private profilePassword = '';
  @state() private savingProfile = false;

  @state() private currentPassword = '';
  @state() private newPassword = '';
  @state() private confirmPassword = '';
  @state() private savingPassword = false;
  @state() private switchingOrgId = '';
  /** 当前账号所属的全部组织：仅在个人账号中心加载与展示，不注入组织工作区 */
  @state() private orgs: Array<{ id: string; slug: string; name: string }> = [];

  override connectedCallback(): void {
    super.connectedCallback();
    this.displayName = appState.user?.display_name ?? '';
    this.email = appState.user?.email ?? '';
    void this.loadOrgs();
  }

  private async loadOrgs(): Promise<void> {
    this.orgs = (await api.listUserOrgs().catch(() => [])) ?? [];
  }

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxFormStyles,
    css`
      .account-wrap {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 20px;
        align-items: start;
        width: 100%;
        padding-bottom: 40px;
      }

      .account-wrap .span-full {
        grid-column: 1 / -1;
      }

      @media (max-width: 980px) {
        .account-wrap {
          grid-template-columns: 1fr;
        }
      }

      .section-title {
        font-size: 15px;
        font-weight: 600;
        margin-bottom: 4px;
      }

      .section-desc {
        font-size: 12.5px;
        color: var(--mx-text-muted);
        margin-bottom: 16px;
        line-height: 1.6;
      }

      .form-grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
        gap: 14px;
      }

      .org-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 14px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        margin-bottom: 10px;
        background: var(--mx-surface);
      }

      .org-row.current {
        border-color: var(--mx-primary);
        background: var(--mx-bg-subtle);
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

  override render() {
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
            ? html`<div style="font-size:13px;color:var(--mx-text-muted);">尚未加入任何组织</div>`
            : orgs.map(
                (o) => html`
                  <div class="org-row ${o.id === currentOrgId ? 'current' : ''}">
                    <div style="min-width:0;">
                      <div style="font-size:13.5px;font-weight:600;">
                        ${o.name}
                        ${o.id === currentOrgId ? html`<span style="font-size:11px;color:var(--mx-primary);margin-left:6px;">当前组织</span>` : null}
                      </div>
                      <div style="font-size:11.5px;color:var(--mx-text-muted);" class="mono">${o.slug}</div>
                    </div>
                    <div style="display:flex;align-items:center;gap:8px;">
                      ${o.id === currentOrgId
                        ? html`<span style="font-size:12px;color:var(--mx-text-muted);">${orgRoleLabel(appState.user?.role)}</span>`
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
}
