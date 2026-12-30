import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级右侧抽屉组件：
 * 适用于列表项详情查看与复杂编辑，保留左侧列表上下文；支持 sm/md/lg 宽度档位、Esc 关闭与吸底操作栏。
 */
@customElement('pine-drawer')
export class PineDrawer extends LitElement {
  /** 是否打开 */
  @property({ type: Boolean, reflect: true }) open = false;

  /** 抽屉标题 */
  @property({ type: String }) heading = '';

  /** 副标题或对象标识 */
  @property({ type: String }) subheading = '';

  /** 宽度档位：sm(420px) / md(520px) / lg(660px) */
  @property({ type: String }) size: 'sm' | 'md' | 'lg' = 'md';

  /** 点击遮罩层是否允许关闭 */
  @property({ type: Boolean }) closeOnBackdrop = true;

  /** 隐藏底栏容器 */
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
      z-index: var(--pine-z-drawer);
      background: var(--pine-overlay);
      backdrop-filter: blur(2px);
      display: flex;
      justify-content: flex-end;
      animation: pineFadeIn var(--pine-dur-fast) var(--pine-ease);
    }

    .panel {
      width: 100%;
      height: 100vh;
      background: var(--pine-surface);
      border-left: 1px solid var(--pine-border);
      box-shadow: var(--pine-shadow-lg);
      display: flex;
      flex-direction: column;
      overflow: hidden;
      animation: pineSlideLeft var(--pine-dur-base) var(--pine-ease);
    }

    .panel.sm {
      max-width: 420px;
    }

    .panel.md {
      max-width: 520px;
    }

    .panel.lg {
      max-width: 660px;
    }

    .head {
      display: flex;
      align-items: flex-start;
      justify-content: space-between;
      gap: 12px;
      padding: 16px 20px;
      border-bottom: 1px solid var(--pine-border-subtle);
      flex-shrink: 0;
    }

    .head-main {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: 3px;
    }

    .title-row {
      display: flex;
      align-items: center;
      gap: 8px;
      flex-wrap: wrap;
    }

    h2 {
      margin: 0;
      font-size: 16px;
      font-weight: 600;
      color: var(--pine-text);
      line-height: 1.3;
    }

    .sub {
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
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
      justify-content: space-between;
      gap: 10px;
      padding: 12px 20px;
      border-top: 1px solid var(--pine-border-subtle);
      background: var(--pine-surface-subtle);
      flex-shrink: 0;
    }

    .foot-left {
      display: flex;
      align-items: center;
      gap: 8px;
    }

    .foot-right {
      display: flex;
      align-items: center;
      gap: 8px;
      margin-left: auto;
    }

    @keyframes pineFadeIn {
      from {
        opacity: 0;
      }
      to {
        opacity: 1;
      }
    }

    @keyframes pineSlideLeft {
      from {
        transform: translateX(24px);
        opacity: 0.7;
      }
      to {
        transform: translateX(0);
        opacity: 1;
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
      <div class="backdrop" role="dialog" aria-modal="true" aria-label=${this.heading || '详情抽屉'} @click=${this.onBackdropClick}>
        <aside class="panel ${this.size}">
          <div class="head">
            <div class="head-main">
              <div class="title-row">
                <h2>${this.heading}</h2>
                <slot name="header-extra"></slot>
              </div>
              ${this.subheading ? html`<div class="sub">${this.subheading}</div>` : null}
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
                  <div class="foot-left"><slot name="footer-left"></slot></div>
                  <div class="foot-right"><slot name="footer"></slot></div>
                </div>
              `}
        </aside>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-drawer': PineDrawer;
  }
}
