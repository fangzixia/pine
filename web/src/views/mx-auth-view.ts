import { LitElement, css, html, type TemplateResult } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, ApiClientError, type LoginOrgOption, type LoginResult, type LoginOrgSelection } from '../api/client';
import { appState } from '../state/app-state';
import { mxBaseStyles, mxButtonStyles, mxFormStyles } from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

type AuthPage = 'login' | 'forgot' | 'reset';

function isOrgSelection(res: LoginResult): res is LoginOrgSelection {
  return (res as LoginOrgSelection).requires_org_selection === true;
}

/** 登录页左侧展示的平台能力要点（与 docs/roadmap.md 中的产品能力对应）。 */
const AUTH_HIGHLIGHTS = [
  'AI 需求澄清与验收标准对齐',
  '多形态实测与点选标注验收',
  '零配置自动化自测与体检报告',
  '企业级三级权限与操作审计',
  '外部 Git 协作与完整源码导出',
  '全托管发布与一键版本回退',
] as const;

/**
 * 登录 / 忘记密码 / 重置密码 / 邀请加入视图。
 * 平台不开放自助注册：账号由组织所有者/管理员开户或平台管理员创建，受邀用户登录后自动接受邀请。
 * 账号属于多个组织时，密码校验通过后先展示组织选择列表，再按所选组织创建会话。
 */
@customElement('mx-auth-view')
export class MxAuthView extends LitElement {
  @state() private page: AuthPage = 'login';
  @state() private email = '';
  @state() private password = '';
  @state() private showPassword = false;
  @state() private loading = false;
  @state() private errorMsg = '';
  @state() private infoMsg = '';
  @state() private inviteCode = '';
  /** 多组织账号登录时待选择的组织列表 */
  @state() private orgOptions: LoginOrgOption[] = [];
  /** 重置密码/激活页面：令牌、新密码与确认 */
  @state() private resetToken = '';
  @state() private newPassword = '';
  @state() private confirmPassword = '';
  @state() private resetDone = false;

  private readonly onAppStateChange = (): void => {
    this.syncPageFromLocation();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    this.syncPageFromLocation();
    const invite = new URLSearchParams(window.location.search).get('invite') ?? '';
    if (invite.trim()) {
      this.inviteCode = invite.trim();
    }
    appState.addEventListener('change', this.onAppStateChange);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  /**
   * 根据当前地址同步子页面。
   * 根组件在 /auth、/forgot-password、/reset-password 之间复用同一个视图实例，不会重新触发 connectedCallback，
   * 因此需要监听全局状态变化手动切换，否则点击“忘记密码”后卡片内容不会刷新。
   */
  private syncPageFromLocation(): void {
    const path = window.location.pathname.replace(/\/+$/, '') || '/';
    const next: AuthPage = path === '/forgot-password' ? 'forgot' : path === '/reset-password' ? 'reset' : 'login';
    if (next === this.page) {
      return;
    }
    this.page = next;
    this.errorMsg = '';
    this.infoMsg = '';
    if (next === 'reset') {
      this.resetToken = new URLSearchParams(window.location.search).get('token') ?? '';
      this.resetDone = false;
    }
  }

  static override styles = [
    mxBaseStyles,
    mxButtonStyles,
    mxFormStyles,
    css`
      /* 登录容器固定浅色作用域：将语义 Token 重映射到固定浅色色板（tokens.css 中的 --mx-light-*），
         暗色主题下登录卡片、输入框边界与文字仍保持可读的浅色表面，不随全局主题反转 */
      :host {
        display: block;
        --mx-surface: var(--mx-light-surface);
        --mx-surface-subtle: var(--mx-light-surface-subtle);
        --mx-surface-muted: var(--mx-light-surface-muted);
        --mx-bg-subtle: var(--mx-light-bg-subtle);
        --mx-border: var(--mx-light-border);
        --mx-border-strong: var(--mx-light-border-strong);
        --mx-border-subtle: var(--mx-light-border-subtle);
        --mx-text: var(--mx-light-text);
        --mx-text-secondary: var(--mx-light-text-secondary);
        --mx-text-muted: var(--mx-light-text-muted);
        --mx-text-faint: var(--mx-light-text-faint);
        --mx-primary: var(--mx-light-primary);
        --mx-primary-solid: var(--mx-light-primary-solid);
        --mx-primary-solid-hover: var(--mx-light-primary-solid-hover);
        --mx-primary-soft: var(--mx-light-primary-soft);
        --mx-primary-border: var(--mx-light-primary-border);
        --mx-focus-ring: var(--mx-light-focus-ring);
        --mx-success: var(--mx-light-success);
        --mx-success-soft: var(--mx-light-success-soft);
        --mx-success-border: var(--mx-light-success-border);
        --mx-info: var(--mx-light-info);
        --mx-info-soft: var(--mx-light-info-soft);
        --mx-info-border: var(--mx-light-info-border);
        --mx-warning: var(--mx-light-warning);
        --mx-warning-soft: var(--mx-light-warning-soft);
        --mx-warning-border: var(--mx-light-warning-border);
        --mx-danger: var(--mx-light-danger);
        --mx-danger-soft: var(--mx-light-danger-soft);
        --mx-danger-border: var(--mx-light-danger-border);
        --mx-shadow-xs: var(--mx-light-shadow-xs);
        --mx-shadow-card: var(--mx-light-shadow-card);
        --mx-shadow-hover: var(--mx-light-shadow-hover);
        --mx-shadow-md: var(--mx-light-shadow-md);
      }

      /* 登录页固定为深海蓝建筑网格品牌画面 + 白色卡片，不随全局明暗主题反转，保证品牌视觉一致 */
      .auth-page {
        position: relative;
        min-height: 100vh;
        display: flex;
        flex-direction: column;
        overflow-x: hidden;
        color: var(--mx-auth-text);
        background:
          radial-gradient(1100px 760px at 86% 4%, var(--mx-auth-gold-glow), transparent 58%),
          radial-gradient(1000px 760px at 4% 100%, var(--mx-auth-sage-glow), transparent 62%),
          linear-gradient(136deg, var(--mx-auth-bg-start) 0%, var(--mx-auth-bg-mid) 44%, var(--mx-auth-bg-end) 100%);
      }

      /* 背景细网格：只在画面中部清晰，向四周渐隐 */
      .auth-page::before {
        content: '';
        position: absolute;
        inset: 0;
        background-image:
          linear-gradient(var(--mx-auth-grid-line) 1px, transparent 1px),
          linear-gradient(90deg, var(--mx-auth-grid-line) 1px, transparent 1px);
        background-size: 56px 56px;
        -webkit-mask-image: radial-gradient(ellipse 95% 85% at 50% 38%, black 24%, transparent 80%);
        mask-image: radial-gradient(ellipse 95% 85% at 50% 38%, black 24%, transparent 80%);
        pointer-events: none;
      }

      .auth-top {
        position: relative;
        z-index: 1;
        display: flex;
        align-items: center;
        height: 68px;
        padding: 0 44px;
      }

      .auth-brand {
        display: flex;
        align-items: center;
        gap: 10px;
      }

      .auth-logo {
        display: inline-flex;
        border-radius: 8px;
        box-shadow: var(--mx-auth-logo-ring);
      }

      .auth-brand-name {
        font-size: 15px;
        font-weight: 600;
        letter-spacing: 0.02em;
        color: var(--mx-on-primary);
      }

      .auth-tag {
        padding: 4px 7px;
        border-radius: 4px;
        border: 1px solid var(--mx-auth-tag-border);
        background: var(--mx-auth-tag-bg);
        color: var(--mx-auth-gold);
        font-size: 11px;
        line-height: 1;
      }

      .auth-main {
        position: relative;
        z-index: 1;
        flex: 1;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 72px;
        width: 100%;
        max-width: 1200px;
        margin: 0 auto;
        padding: 20px 44px 8px;
      }

      .auth-hero {
        max-width: 540px;
      }

      .auth-kicker {
        font-size: 12px;
        font-weight: 500;
        letter-spacing: 0.2em;
        color: var(--mx-brand-gold);
      }

      .auth-hero h1 {
        margin: 18px 0 0;
        font-size: 42px;
        font-weight: 600;
        line-height: 1.24;
        letter-spacing: 0.01em;
        color: var(--mx-on-primary);
      }

      .auth-hero p {
        margin: 20px 0 0;
        max-width: 470px;
        font-size: 15px;
        line-height: 1.8;
        color: var(--mx-auth-text-muted);
      }

      .auth-points {
        display: flex;
        flex-direction: column;
        gap: 14px;
        margin: 34px 0 0;
        padding: 0;
        list-style: none;
      }

      .auth-points li {
        display: flex;
        align-items: center;
        gap: 10px;
        font-size: 14px;
        color: var(--mx-auth-text-soft);
      }

      .auth-mark {
        display: inline-grid;
        place-items: center;
        flex: none;
        width: 16px;
        height: 16px;
        border-radius: 50%;
        border: 1px solid var(--mx-auth-mark-border);
        color: var(--mx-brand-gold);
      }

      /* 卡片表面、输入框与文字继承 :host 上的固定浅色 Token 作用域，不随全局暗色主题反转 */
      .auth-card {
        flex: none;
        width: 420px;
        max-width: 100%;
        padding: 36px 36px 30px;
        border-radius: 14px;
        background: var(--mx-surface);
        color: var(--mx-text);
        box-shadow: var(--mx-auth-shadow);
      }

      .auth-card-title {
        margin: 0;
        font-size: 22px;
        font-weight: 600;
        letter-spacing: 0.01em;
        color: var(--mx-text);
      }

      .auth-card-sub {
        margin: 8px 0 0;
        font-size: 13px;
        line-height: 1.5;
        color: var(--mx-text-muted);
      }

      .auth-form {
        margin-top: 26px;
      }

      .auth-card .field {
        gap: 7px;
      }

      .auth-card .field-label {
        font-size: 13px;
        font-weight: 500;
        color: var(--mx-text-secondary);
      }

      .auth-card .input {
        height: 42px;
        padding: 0 12px;
        border-radius: 6px;
        font-size: 14px;
        box-shadow: none;
      }

      .auth-card .input:focus {
        border-color: var(--mx-brand);
        box-shadow: var(--mx-auth-focus-ring);
      }

      .auth-label-row {
        display: flex;
        align-items: baseline;
        justify-content: space-between;
      }

      .auth-input-wrap {
        position: relative;
      }

      .auth-input-wrap .input {
        padding-right: 44px;
      }

      .auth-eye {
        position: absolute;
        top: 50%;
        right: 4px;
        display: grid;
        place-items: center;
        width: 34px;
        height: 34px;
        padding: 0;
        border: 0;
        border-radius: 6px;
        background: transparent;
        color: var(--mx-text-muted);
        cursor: pointer;
        transform: translateY(-50%);
      }

      .auth-eye:hover {
        background: var(--mx-auth-eye-hover);
        color: var(--mx-text-secondary);
      }

      .auth-link {
        padding: 0;
        border: 0;
        background: transparent;
        color: var(--mx-brand);
        font-family: inherit;
        font-size: 13px;
        cursor: pointer;
      }

      .auth-link:hover {
        text-decoration: underline;
      }

      .auth-card .btn-primary {
        width: 100%;
        height: 42px;
        border-radius: 6px;
        background: var(--mx-brand);
        font-size: 15px;
        font-weight: 500;
        letter-spacing: 0.04em;
        box-shadow: var(--mx-auth-btn-shadow);
      }

      .auth-card .btn-primary:hover:not(:disabled) {
        background: var(--mx-brand-hover);
      }

      .auth-card .btn-primary:focus-visible {
        outline: 2px solid var(--mx-auth-outline);
        outline-offset: 2px;
      }

      .auth-alert {
        margin-bottom: 14px;
        padding: 10px 12px;
        border-radius: 8px;
        font-size: 12.5px;
        line-height: 1.6;
      }

      .auth-alert.error {
        border: 1px solid var(--mx-danger-border);
        background: var(--mx-danger-soft);
        color: var(--mx-danger);
      }

      .auth-alert.info {
        border: 1px solid var(--mx-auth-info-border);
        background: var(--mx-bg-subtle);
        color: var(--mx-auth-info-text);
      }

      .auth-note {
        display: flex;
        gap: 8px;
        margin-top: 22px;
        padding-top: 16px;
        border-top: 1px solid var(--mx-border-subtle);
        font-size: 12px;
        line-height: 1.6;
        color: var(--mx-text-muted);
      }

      .auth-note svg {
        flex: none;
        margin-top: 2px;
        color: var(--mx-text-faint);
      }

      .auth-foot-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        margin-top: 16px;
        padding-top: 14px;
        border-top: 1px solid var(--mx-border-subtle);
      }

      .auth-org {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        width: 100%;
        margin-bottom: 10px;
        padding: 12px 14px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        background: var(--mx-surface);
        color: var(--mx-text);
        font-family: inherit;
        font-size: 14px;
        text-align: left;
        cursor: pointer;
      }

      .auth-org:hover:not(:disabled) {
        border-color: var(--mx-brand);
        background: var(--mx-bg-subtle);
      }

      .auth-org:disabled {
        opacity: 0.6;
        cursor: not-allowed;
      }

      .auth-org-name {
        display: block;
        font-weight: 600;
      }

      .auth-org-slug {
        display: block;
        font-size: 11.5px;
        color: var(--mx-text-muted);
      }

      .auth-foot {
        position: relative;
        z-index: 1;
        padding: 14px 24px 20px;
        text-align: center;
        font-size: 12px;
        letter-spacing: 0.02em;
        color: var(--mx-auth-text-faint);
      }

      @media (max-width: 980px) {
        .auth-main {
          flex-direction: column;
          justify-content: center;
          gap: 36px;
          padding: 16px 24px 8px;
        }

        .auth-hero {
          max-width: 100%;
        }

        .auth-hero h1 {
          font-size: 30px;
        }

        .auth-points {
          display: none;
        }

        .auth-card {
          width: 100%;
          max-width: 420px;
        }
      }

      @media (max-width: 640px) {
        .auth-top {
          padding: 0 20px;
        }

        .auth-card {
          padding: 28px 22px 24px;
        }
      }
    `,
  ];

  /** 登录并接受邀请后的收尾：接受邀请并切换到邀请组织，然后加载权限与数据。 */
  private async finishAuth(orgCtx: { display_name: string }): Promise<void> {
    let joinedOrg = false;
    if (this.inviteCode) {
      try {
        const inv = await api.acceptOrgInvitation(this.inviteCode);
        joinedOrg = true;
        if (inv.organization_id) {
          await api.switchOrg(inv.organization_id);
        }
      } catch {
        // 邀请码可能已过期或已加入，不阻断主流程
      }
    }
    // 登录响应不含 permissions 与策略版本，统一经 /auth/me 重新加载，供界面权限显隐使用。
    await appState.bootstrap();
    appState.showToast(
      joinedOrg ? `欢迎回来，${orgCtx.display_name}，已通过邀请加入组织` : `欢迎回来，${orgCtx.display_name}`,
      'success'
    );
    appState.navigate('/dashboard');
  }

  private async submit(e: Event): Promise<void> {
    e.preventDefault();
    this.loading = true;
    this.errorMsg = '';
    this.infoMsg = '';
    try {
      const res = await api.login(this.email, this.password);
      if (isOrgSelection(res)) {
        // 多组织账号：密码已验证，等待用户选择本次进入的组织
        this.orgOptions = res.organizations;
        return;
      }
      appState.user = res;
      await this.finishAuth(res);
    } catch (err) {
      this.errorMsg = err instanceof ApiClientError ? err.message : '操作失败，请稍后重试';
    } finally {
      this.loading = false;
    }
  }

  /** 多组织登录：使用用户选择的组织重新登录并创建会话。 */
  private async selectOrg(org: LoginOrgOption): Promise<void> {
    this.loading = true;
    this.errorMsg = '';
    try {
      const res = await api.login(this.email, this.password, org.id);
      if (isOrgSelection(res)) {
        this.orgOptions = res.organizations;
        return;
      }
      this.orgOptions = [];
      appState.user = res;
      await this.finishAuth(res);
    } catch (err) {
      this.errorMsg = err instanceof ApiClientError ? err.message : '登录失败，请稍后重试';
    } finally {
      this.loading = false;
    }
  }

  private async submitForgot(e: Event): Promise<void> {
    e.preventDefault();
    this.loading = true;
    this.errorMsg = '';
    this.infoMsg = '';
    try {
      await api.forgotPassword(this.email.trim());
      this.infoMsg = '如果该邮箱已注册账号，我们已向其发送重置密码邮件（30 分钟内有效）。请查收邮件并点击链接设置新密码。';
    } catch (err) {
      this.errorMsg = err instanceof ApiClientError ? err.message : '发送失败，请稍后重试';
    } finally {
      this.loading = false;
    }
  }

  private async submitReset(e: Event): Promise<void> {
    e.preventDefault();
    this.errorMsg = '';
    if (!this.resetToken.trim()) {
      this.errorMsg = '重置链接缺少有效令牌，请重新通过邮件获取链接';
      return;
    }
    if (this.newPassword.length < 8) {
      this.errorMsg = '新密码长度不能少于 8 位';
      return;
    }
    if (this.newPassword !== this.confirmPassword) {
      this.errorMsg = '两次输入的新密码不一致';
      return;
    }
    this.loading = true;
    try {
      await api.resetPassword(this.resetToken.trim(), this.newPassword);
      this.resetDone = true;
      this.newPassword = '';
      this.confirmPassword = '';
    } catch (err) {
      this.errorMsg = err instanceof ApiClientError ? err.message : '设置密码失败，链接可能已过期';
    } finally {
      this.loading = false;
    }
  }

  /** 错误与提示横幅（各子页面共用）。 */
  private renderAlerts(): TemplateResult | null {
    if (!this.errorMsg && !this.infoMsg) {
      return null;
    }
    return html`
      ${this.errorMsg ? html`<div class="auth-alert error" role="alert">${this.errorMsg}</div>` : null}
      ${this.infoMsg ? html`<div class="auth-alert info" role="status">${this.infoMsg}</div>` : null}
    `;
  }

  private renderLoginCard(): TemplateResult {
    return html`
      <h2 class="auth-card-title">账号登录</h2>
      <p class="auth-card-sub">使用组织管理员为你开通的邮箱登录</p>
      ${this.renderAlerts()}
      ${this.inviteCode
        ? html`<div class="auth-alert info">
            已识别邀请码 <strong>${this.inviteCode}</strong>，登录后将自动接受邀请并加入对应组织。
          </div>`
        : null}
      <form class="auth-form" @submit=${this.submit}>
        <div class="field">
          <label class="field-label" for="auth-email">邮箱地址</label>
          <input
            id="auth-email"
            class="input"
            type="email"
            required
            placeholder="name@company.com"
            autocomplete="username"
            .value=${this.email}
            @input=${(e: Event) => {
              this.email = (e.target as HTMLInputElement).value;
            }}
          />
        </div>

        <div class="field">
          <div class="auth-label-row">
            <label class="field-label" for="auth-password">密码</label>
            <button type="button" class="auth-link" @click=${() => appState.navigate('/forgot-password')}>
              忘记密码？
            </button>
          </div>
          <div class="auth-input-wrap">
            <input
              id="auth-password"
              class="input"
              type=${this.showPassword ? 'text' : 'password'}
              required
              autocomplete="current-password"
              .value=${this.password}
              @input=${(e: Event) => {
                this.password = (e.target as HTMLInputElement).value;
              }}
            />
            <button
              type="button"
              class="auth-eye"
              aria-label=${this.showPassword ? '隐藏密码' : '显示密码'}
              aria-pressed=${this.showPassword}
              @click=${() => {
                this.showPassword = !this.showPassword;
              }}
            >
              ${mxIcon('eye', 17)}
            </button>
          </div>
        </div>

        <button class="btn btn-primary btn-lg" type="submit" ?disabled=${this.loading}>
          ${this.loading ? '正在登录...' : '登录'}
        </button>
      </form>
      <div class="auth-note">
        ${mxIcon('lock', 14)}
        <span>账号由组织管理员统一开户，暂不支持自助注册。</span>
      </div>
    `;
  }

  private renderForgotCard(): TemplateResult {
    return html`
      <h2 class="auth-card-title">找回账号密码</h2>
      <p class="auth-card-sub">输入注册邮箱，我们会发送重置密码链接（30 分钟内有效）</p>
      ${this.renderAlerts()}
      <form class="auth-form" @submit=${this.submitForgot}>
        <div class="field">
          <label class="field-label" for="auth-forgot-email">注册邮箱</label>
          <input
            id="auth-forgot-email"
            class="input"
            type="email"
            required
            placeholder="name@company.com"
            autocomplete="username"
            .value=${this.email}
            @input=${(e: Event) => {
              this.email = (e.target as HTMLInputElement).value;
            }}
          />
        </div>
        <button class="btn btn-primary btn-lg" type="submit" ?disabled=${this.loading}>
          ${this.loading ? '正在发送...' : '发送重置密码邮件'}
        </button>
      </form>
      <div class="auth-foot-row">
        <button type="button" class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/auth')}>
          ← 返回登录
        </button>
      </div>
    `;
  }

  private renderResetCard(): TemplateResult {
    return html`
      <h2 class="auth-card-title">设置账号密码</h2>
      <p class="auth-card-sub">通过邮件中的一次性链接设置新的登录密码（至少 8 位）</p>
      ${this.renderAlerts()}
      ${this.resetDone
        ? html`
            <div class="auth-form">
              <div class="auth-alert info">密码已设置成功，现在可以使用新密码登录账号。</div>
              <button class="btn btn-primary btn-lg" type="button" @click=${() => appState.navigate('/auth')}>
                前往登录
              </button>
            </div>
          `
        : html`
            <form class="auth-form" @submit=${this.submitReset}>
              <div class="field">
                <label class="field-label" for="auth-new-password">新密码（至少 8 位）</label>
                <input
                  id="auth-new-password"
                  class="input"
                  type="password"
                  required
                  autocomplete="new-password"
                  .value=${this.newPassword}
                  @input=${(e: Event) => {
                    this.newPassword = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <div class="field">
                <label class="field-label" for="auth-confirm-password">确认新密码</label>
                <input
                  id="auth-confirm-password"
                  class="input"
                  type="password"
                  required
                  autocomplete="new-password"
                  .value=${this.confirmPassword}
                  @input=${(e: Event) => {
                    this.confirmPassword = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <button class="btn btn-primary btn-lg" type="submit" ?disabled=${this.loading}>
                ${this.loading ? '正在保存...' : '设置新密码'}
              </button>
            </form>
          `}
      <div class="auth-foot-row">
        <button type="button" class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/auth')}>
          ← 返回登录
        </button>
        <button type="button" class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/forgot-password')}>
          重新获取链接
        </button>
      </div>
    `;
  }

  private renderOrgCard(): TemplateResult {
    return html`
      <h2 class="auth-card-title">选择要进入的组织</h2>
      <p class="auth-card-sub">该邮箱加入了多个组织，请选择本次进入的组织</p>
      ${this.renderAlerts()}
      <div class="auth-form">
        ${this.orgOptions.map(
          (org) => html`
            <button class="auth-org" ?disabled=${this.loading} @click=${() => this.selectOrg(org)}>
              <span>
                <span class="auth-org-name">${org.name}</span>
                <span class="auth-org-slug mono">${org.slug}</span>
              </span>
              <span style="color:var(--mx-text-faint);">${mxIcon('chevron-right', 16)}</span>
            </button>
          `
        )}
      </div>
      <div class="auth-foot-row" style="justify-content:flex-start;">
        <button
          type="button"
          class="btn btn-ghost btn-sm"
          @click=${() => {
            this.orgOptions = [];
            this.errorMsg = '';
          }}
        >
          ← 使用其他账号登录
        </button>
      </div>
    `;
  }

  private renderCard(): TemplateResult {
    if (this.page === 'forgot') return this.renderForgotCard();
    if (this.page === 'reset') return this.renderResetCard();
    if (this.orgOptions.length > 0) return this.renderOrgCard();
    return this.renderLoginCard();
  }

  override render() {
    return html`
      <div class="auth-page">
        <header class="auth-top">
          <div class="auth-brand">
            <span class="auth-logo">${mxIcon('logo', 30)}</span>
            <span class="auth-brand-name">AI 研发平台</span>
            <span class="auth-tag">交付平台</span>
          </div>
        </header>

        <main class="auth-main">
          <section class="auth-hero">
            <div class="auth-kicker">MATRIX · DELIVERY PLATFORM</div>
            <h1>企业级 AI 软件<br />研发与验收平台</h1>
            <p>从一句话想法到正式交付：AI 需求对齐、自动化自测、多形态真实验收与全托管发布，操作全程审计留痕。</p>
            <ul class="auth-points">
              ${AUTH_HIGHLIGHTS.map(
                (item) => html`<li><span class="auth-mark">${mxIcon('check', 10)}</span>${item}</li>`
              )}
            </ul>
          </section>

          <section class="auth-card">${this.renderCard()}</section>
        </main>

        <footer class="auth-foot">© 2026 AI 研发平台 · 仅限授权成员访问</footer>
      </div>
    `;
  }
}
