import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles, pineButtonStyles } from '../../styles/primitives';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级页面头部组件：
 * 固化左上角返回入口、页面标题、内联元信息/徽章槽与右侧行动区（最多 1 个主按钮）。
 */
@customElement('pine-page-header')
export class PinePageHeader extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回按钮文案，留空则不渲染返回入口 */
  @property({ type: String }) backLabel = '';

  /** 紧凑模式（减少底部外边距，适用于带紧贴导航条的页面） */
  @property({ type: Boolean }) compact = false;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    css`
      :host {
        display: block;
      }

      .back-row {
        display: flex;
        align-items: center;
        margin-bottom: var(--pine-space-2);
      }

      .header {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: var(--pine-space-4);
        padding-bottom: var(--pine-space-3);
        border-bottom: 1px solid var(--pine-border);
        margin-bottom: var(--pine-space-5);
        flex-wrap: wrap;
      }

      .header.compact {
        margin-bottom: var(--pine-space-4);
      }

      .left {
        display: flex;
        flex-direction: column;
        gap: var(--pine-space-1);
        min-width: 0;
      }

      .title-row {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }

      h1 {
        margin: 0;
        font-size: var(--pine-text-xl);
        font-weight: 600;
        letter-spacing: -0.02em;
        color: var(--pine-text);
        line-height: 1.25;
      }

      .actions {
        display: flex;
        align-items: center;
        gap: var(--pine-space-2);
        flex-wrap: wrap;
      }
    `,
  ];

  private onBack(): void {
    this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }));
  }

  override render() {
    return html`
      ${this.backLabel
        ? html`
            <div class="back-row">
              <button type="button" class="btn btn-ghost btn-sm" @click=${this.onBack}>
                ${pineIcon('arrow-left', 14)} ${this.backLabel}
              </button>
            </div>
          `
        : null}
      <header class="header ${this.compact ? 'compact' : ''}">
        <div class="left">
          <div class="title-row">
            <h1>${this.heading}</h1>
            <slot name="meta"></slot>
          </div>
          <slot name="sub"></slot>
        </div>
        <div class="actions">
          <slot name="actions"></slot>
        </div>
      </header>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-page-header': PinePageHeader;
  }
}
