import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { mxBaseStyles, mxButtonStyles } from '../styles/primitives';
import { mxIcon } from './mx-icons';

/**
 * 全局统一二次确认弹窗组件：
 * 替代浏览器原生 window.confirm，用于删除、撤销、回滚等高风险操作保护。
 */
@customElement('mx-confirm-dialog')
export class MxConfirmDialog extends LitElement {
  /** 是否打开弹窗 */
  @property({ type: Boolean }) open = false;
  /** 弹窗标题 */
  @property({ type: String }) title = '确认执行此操作？';
  /** 风险与影响范围说明 */
  @property({ type: String }) message = '';
  /** 确认按钮文案 */
  @property({ type: String }) confirmText = '确认';
  /** 取消按钮文案 */
  @property({ type: String }) cancelText = '取消';
  /** 语义级别：danger（删除/回滚）| primary（常规确认） */
  @property({ type: String }) tone: 'danger' | 'primary' = 'danger';

  static override styles = [
    mxBaseStyles,
    mxButtonStyles,
    css`
      .backdrop {
        position: fixed;
        inset: 0;
        z-index: 200;
        background: rgba(15, 23, 42, 0.56);
        backdrop-filter: blur(2px);
        display: grid;
        place-items: center;
        padding: 20px;
        animation: mxFadeIn 120ms ease;
      }
      @keyframes mxFadeIn {
        from {
          opacity: 0;
        }
        to {
          opacity: 1;
        }
      }
      .dialog {
        width: 100%;
        max-width: 420px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-xl);
        box-shadow: var(--mx-shadow-lg);
        padding: 22px 24px 20px;
      }
      .head {
        display: flex;
        align-items: flex-start;
        gap: 12px;
      }
      .icon-box {
        width: 38px;
        height: 38px;
        border-radius: 10px;
        display: grid;
        place-items: center;
        flex-shrink: 0;
      }
      .icon-box.danger {
        background: var(--mx-danger-soft);
        border: 1px solid var(--mx-danger-border);
        color: var(--mx-danger);
      }
      .icon-box.primary {
        background: var(--mx-primary-soft);
        border: 1px solid var(--mx-primary-border);
        color: var(--mx-primary);
      }
      .title {
        margin: 0;
        font-size: 15.5px;
        font-weight: 600;
        color: var(--mx-text);
        line-height: 1.35;
      }
      .msg {
        margin: 6px 0 0;
        font-size: 13px;
        color: var(--mx-text-secondary);
        line-height: 1.6;
      }
      .foot {
        display: flex;
        justify-content: flex-end;
        gap: 10px;
        margin-top: 20px;
      }
    `,
  ];

  private onKeyDown = (e: KeyboardEvent): void => {
    if (!this.open) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      this.cancel();
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener('keydown', this.onKeyDown);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('keydown', this.onKeyDown);
  }

  private cancel(): void {
    this.dispatchEvent(new CustomEvent('cancel', { bubbles: true, composed: true }));
  }

  private confirm(): void {
    this.dispatchEvent(new CustomEvent('confirm', { bubbles: true, composed: true }));
  }

  protected override render() {
    if (!this.open) return html``;
    return html`
      <div class="backdrop" @click=${this.cancel}>
        <div
          class="dialog"
          role="alertdialog"
          aria-modal="true"
          @click=${(e: Event) => e.stopPropagation()}
        >
          <div class="head">
            <div class="icon-box ${this.tone}">
              ${mxIcon(this.tone === 'danger' ? 'warn' : 'sparkles', 18)}
            </div>
            <div style="min-width:0;flex:1;">
              <h3 class="title">${this.title}</h3>
              ${this.message ? html`<p class="msg">${this.message}</p>` : null}
            </div>
          </div>
          <div class="foot">
            <button type="button" class="btn btn-outline btn-sm" @click=${this.cancel}>
              ${this.cancelText}
            </button>
            <button
              type="button"
              class="btn ${this.tone === 'danger' ? 'btn-danger' : 'btn-primary'} btn-sm"
              @click=${this.confirm}
            >
              ${this.confirmText}
            </button>
          </div>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-confirm-dialog': MxConfirmDialog;
  }
}
