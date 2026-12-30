import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级居中弹窗组件：
 * 适用于短新建表单（≤5 字段）、批量导入与轻量配置；支持 Esc 关闭、遮罩点击关闭与右对齐底栏操作槽。
 */
@customElement('pine-modal')
export class PineModal extends LitElement {
  /** 是否打开 */
  @property({ type: Boolean, reflect: true }) open = false;

  /** 弹窗标题 */
  @property({ type: String }) heading = '';

  /** 宽度档位：sm(440px) / md(540px) / lg(680px) */
  @property({ type: String }) size: 'sm' | 'md' | 'lg' = 'md';

  /** 点击遮罩层是否允许关闭 */
  @property({ type: Boolean }) closeOnBackdrop = true;

  /** 隐藏底部操作栏容器 */
  @property({ type: Boolean }) hideFooter = false;

  private readonly onKeyDown = (e: KeyboardEvent): void => {
    if (this.open && e.key === 'Escape') {
      e.stopPropagation();
      this.requestClose();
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

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: contents;
    }

    .backdrop {
      position: fixed;
      inset: 0;
      z-index: var(--pine-z-modal);
      background: var(--pine-overlay);
      backdrop-filter: blur(3px);
      display: grid;
      place-items: center;
      padding: var(--pine-space-4);
      animation: pineFadeIn var(--pine-dur-fast) var(--pine-ease);
    }

    .dialog {
      width: 100%;
      max-height: calc(100vh - 48px);
      background: var(--pine-surface);
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-lg);
      box-shadow: var(--pine-shadow-lg);
      display: flex;
      flex-direction: column;
      overflow: hidden;
      animation: pinePopIn var(--pine-dur-base) var(--pine-ease);
    }

    .dialog.sm {
      max-width: 440px;
    }

    .dialog.md {
      max-width: 540px;
    }

    .dialog.lg {
      max-width: 680px;
    }

    .head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      padding: 14px 20px;
      border-bottom: 1px solid var(--pine-border-subtle);
      flex-shrink: 0;
    }

    .head-left {
      display: flex;
      align-items: center;
      gap: 8px;
      min-width: 0;
    }

    h2 {
      margin: 0;
      font-size: var(--pine-text-lg);
      font-weight: 600;
      color: var(--pine-text);
      line-height: 1.35;
    }

    .close-btn {
      width: 28px;
      height: 28px;
      border-radius: var(--pine-radius-sm);
      border: none;
      background: transparent;
      color: var(--pine-text-muted);
      display: grid;
      place-items: center;
      cursor: pointer;
      flex-shrink: 0;
      transition: background var(--pine-dur-fast) var(--pine-ease), color var(--pine-dur-fast) var(--pine-ease);
    }

    .close-btn:hover {
      background: var(--pine-surface-muted);
      color: var(--pine-text);
    }

    .body {
      padding: 20px;
      overflow-y: auto;
      flex: 1;
    }

    .foot {
      display: flex;
      align-items: center;
      justify-content: flex-end;
      gap: 8px;
      padding: 12px 20px;
      border-top: 1px solid var(--pine-border-subtle);
      background: var(--pine-surface-subtle);
      flex-shrink: 0;
    }

    @keyframes pineFadeIn {
      from {
        opacity: 0;
      }
      to {
        opacity: 1;
      }
    }

    @keyframes pinePopIn {
      from {
        opacity: 0;
        transform: translateY(6px) scale(0.985);
      }
      to {
        opacity: 1;
        transform: translateY(0) scale(1);
      }
    }
  `;

  private requestClose(): void {
    this.dispatchEvent(new CustomEvent('close', { bubbles: true, composed: true }));
  }

  private onBackdropClick(e: Event): void {
    if (this.closeOnBackdrop && e.target === e.currentTarget) {
      this.requestClose();
    }
  }

  override render() {
    if (!this.open) return null;
    return html`
      <div class="backdrop" role="dialog" aria-modal="true" aria-label=${this.heading || '弹窗'} @click=${this.onBackdropClick}>
        <div class="dialog ${this.size}">
          <div class="head">
            <div class="head-left">
              <h2>${this.heading}</h2>
              <slot name="header-extra"></slot>
            </div>
            <button type="button" class="close-btn" aria-label="关闭" @click=${this.requestClose}>
              ${pineIcon('x', 16)}
            </button>
          </div>
          <div class="body">
            <slot></slot>
          </div>
          ${this.hideFooter
            ? null
            : html`
                <div class="foot">
                  <slot name="footer"></slot>
                </div>
              `}
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-modal': PineModal;
  }
}
