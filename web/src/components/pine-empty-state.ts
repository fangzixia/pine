import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles, pineButtonStyles } from '../styles/primitives';
import { pineIcon, type PineIconName } from './pine-icons';

/**
 * 统一企业级空状态引导组件：
 * 用于所有空列表、暂无数据与冷启动引导场景，严禁在各视图散落手写虚线框或纯文字占位。
 */
@customElement('pine-empty-state')
export class PineEmptyState extends LitElement {
  /** 展示图标名 */
  @property({ type: String }) icon: PineIconName = 'layers';
  /** 主标题 */
  @property({ type: String }) title = '暂无数据';
  /** 业务化引导说明 */
  @property({ type: String }) description = '';
  /** 可选主行动按钮文案 */
  @property({ type: String }) actionLabel = '';
  /** 紧凑模式（用于卡片内部次级列表） */
  @property({ type: Boolean }) compact = false;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    css`
      :host {
        display: block;
      }
      .empty-wrap {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        text-align: center;
        padding: 36px 20px;
        border: 1px dashed var(--pine-border-strong);
        border-radius: var(--pine-radius-lg);
        background: var(--pine-surface-subtle);
      }
      .empty-wrap.compact {
        padding: 22px 16px;
      }
      .empty-icon {
        width: 42px;
        height: 42px;
        border-radius: 12px;
        display: grid;
        place-items: center;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        color: var(--pine-text-muted);
        margin-bottom: 12px;
        box-shadow: var(--pine-shadow-xs);
      }
      .empty-wrap.compact .empty-icon {
        width: 34px;
        height: 34px;
        border-radius: 10px;
        margin-bottom: 8px;
      }
      .empty-title {
        font-size: 14px;
        font-weight: 600;
        color: var(--pine-text);
      }
      .empty-desc {
        margin-top: 4px;
        font-size: 12.5px;
        color: var(--pine-text-muted);
        max-width: 420px;
        line-height: 1.6;
      }
      .empty-action {
        margin-top: 14px;
      }
    `,
  ];

  private onAction(): void {
    this.dispatchEvent(new CustomEvent('action', { bubbles: true, composed: true }));
  }

  protected override render() {
    return html`
      <div class="empty-wrap ${this.compact ? 'compact' : ''}">
        <div class="empty-icon">${pineIcon(this.icon, this.compact ? 16 : 20)}</div>
        <div class="empty-title">${this.title}</div>
        ${this.description ? html`<div class="empty-desc">${this.description}</div>` : null}
        ${this.actionLabel
          ? html`
              <div class="empty-action">
                <button type="button" class="btn btn-primary btn-sm" @click=${this.onAction}>
                  ${this.actionLabel}
                </button>
              </div>
            `
          : html`<slot></slot>`}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-empty-state': PineEmptyState;
  }
}
