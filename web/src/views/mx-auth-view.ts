import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, ApiClientError } from '../api/client';
import { appState } from '../state/app-state';
import { mxBaseStyles, mxButtonStyles, mxCardStyles, mxFormStyles } from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

/**
 * 登录与注册视图（对齐后端 OrgContext 响应格式）。
 */
@customElement('mx-auth-view')
export class MxAuthView extends LitElement {
  @state() private mode: 'login' | 'register' = 'login';
  @state() private email = 'yaoji@acme.dev';
  @state() private password = 'matrix2026';
  @state() private displayName = '';
  @state() private loading = false;
  @state() private errorMsg = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxFormStyles,
    css`
      .auth-wrap {
        min-height: 100vh;
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 24px;
        background: var(--mx-bg);
      }

      .auth-card {
        width: 420px;
        max-width: 100%;
      }

      .brand-row {
        display: flex;
        align-items: center;
        gap: 10px;
        margin-bottom: 18px;
      }

      .err-box {
        padding: 10px 12px;
        border-radius: 8px;
        background: var(--mx-danger-soft);
        border: 1px solid var(--mx-danger-border);
        color: var(--mx-danger);
        font-size: 12.5px;
        margin-bottom: 14px;
      }
    `,
  ];

  private async submit(e: Event): Promise<void> {
    e.preventDefault();
    this.loading = true;
    this.errorMsg = '';
    try {
      const orgCtx =
        this.mode === 'login'
          ? await api.login(this.email, this.password)
          : await api.register(this.email, this.password, this.displayName || '新用户');
      appState.user = orgCtx;
      await Promise.all([appState.refreshProjects(), appState.refreshCredits()]);
      appState.showToast(`欢迎回来，${orgCtx.display_name}`, 'success');
      appState.navigate('/dashboard');
    } catch (err) {
      this.errorMsg = err instanceof ApiClientError ? err.message : '操作失败，请稍后重试';
    } finally {
      this.loading = false;
    }
  }

  override render() {
    return html`
      <div class="auth-wrap">
        <div class="card card-pad auth-card">
          <div class="brand-row">
            ${mxIcon('logo', 28)}
            <div>
              <div style="font-size:17px;font-weight:700;">Matrix 研发平台</div>
              <div style="font-size:12px;color:var(--mx-text-muted);">AI 驱动的全链路 Web 应用构建与交付</div>
            </div>
          </div>

          <div class="seg-tabs" style="width:100%;margin-bottom:18px;">
            <button
              type="button"
              class="seg-tab ${this.mode === 'login' ? 'active' : ''}"
              style="flex:1;justify-content:center;"
              @click=${() => {
                this.mode = 'login';
              }}
            >
              登录账号
            </button>
            <button
              type="button"
              class="seg-tab ${this.mode === 'register' ? 'active' : ''}"
              style="flex:1;justify-content:center;"
              @click=${() => {
                this.mode = 'register';
              }}
            >
              注册工作区
            </button>
          </div>

          ${this.errorMsg ? html`<div class="err-box">${this.errorMsg}</div>` : null}

          <form @submit=${this.submit}>
            ${this.mode === 'register'
              ? html`
                  <div class="field">
                    <label class="field-label">显示名称</label>
                    <input
                      class="input"
                      placeholder="例如：张工程师"
                      .value=${this.displayName}
                      @input=${(e: Event) => {
                        this.displayName = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </div>
                `
              : null}

            <div class="field">
              <label class="field-label">邮箱地址</label>
              <input
                class="input"
                type="email"
                required
                .value=${this.email}
                @input=${(e: Event) => {
                  this.email = (e.target as HTMLInputElement).value;
                }}
              />
            </div>

            <div class="field">
              <label class="field-label">密码</label>
              <input
                class="input"
                type="password"
                required
                .value=${this.password}
                @input=${(e: Event) => {
                  this.password = (e.target as HTMLInputElement).value;
                }}
              />
            </div>

            <button class="btn btn-primary btn-lg" style="width:100%;" ?disabled=${this.loading}>
              ${this.loading ? '正在处理...' : this.mode === 'login' ? '进入工作台' : '创建账号并进入'}
            </button>
          </form>

          <div style="margin-top:16px;padding-top:14px;border-top:1px solid var(--mx-border-subtle);display:flex;justify-content:space-between;align-items:center;font-size:12px;color:var(--mx-text-muted);">
            <span>演示账号已预填</span>
            <button
              type="button"
              class="btn btn-ghost btn-sm"
              @click=${() => appState.navigate('/dashboard')}
            >
              返回控制台 →
            </button>
          </div>
        </div>
      </div>
    `;
  }
}
