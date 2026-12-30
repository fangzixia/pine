import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import type { NotificationItem } from '../api/client';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/**
 * 顶栏异步通知中心下拉面板（纯展示组件，严格通过属性与 CustomEvent 通信）。
 */
@customElement('pine-notifications-popover')
export class PineNotificationsPopover extends LitElement {
  /** 通知列表 */
  @property({ type: Array }) items: NotificationItem[] = [];
  /** 未读数量 */
  @property({ type: Number }) unreadCount = 0;
  /** 是否展开显示 */
  @property({ type: Boolean }) open = false;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    pineBadgeStyles,
    css`
      :host {
        position: relative;
        display: inline-block;
      }
      .popover {
        position: absolute;
        top: 42px;
        right: 0;
        width: 368px;
        max-height: 440px;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: 12px;
        box-shadow: var(--pine-shadow-lg);
        display: flex;
        flex-direction: column;
        overflow: hidden;
        z-index: 60;
      }
      .pop-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        padding: 12px 14px;
        border-bottom: 1px solid var(--pine-border);
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
      }
      .pop-list {
        overflow-y: auto;
        max-height: 360px;
      }
      .pop-item {
        padding: 11px 14px;
        border-bottom: 1px solid var(--pine-border-subtle, var(--pine-border));
        cursor: pointer;
        transition: background 0.12s ease;
      }
      .pop-item:hover {
        background: var(--pine-surface-subtle);
      }
      .pop-item:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: -2px;
      }
      .pop-item.unread {
        background: var(--pine-primary-soft);
      }
      .pop-title {
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
        margin-bottom: 4px;
      }
      .pop-body {
        font-size: 12px;
        color: var(--pine-text-muted);
        line-height: 1.5;
      }
      .pop-empty {
        padding: 36px 20px;
        text-align: center;
        color: var(--pine-text-muted);
        font-size: 12.5px;
        display: flex;
        flex-direction: column;
        align-items: center;
        gap: 8px;
      }
    `,
  ];

  private handleMarkAllRead(): void {
    this.dispatchEvent(new CustomEvent('mark-all-read', { bubbles: true, composed: true }));
  }

  private handleItemClick(item: NotificationItem): void {
    this.dispatchEvent(
      new CustomEvent('select-notification', {
        detail: item,
        bubbles: true,
        composed: true,
      })
    );
  }

  protected override render() {
    if (!this.open) return html``;
    return html`
      <div class="popover" role="dialog" aria-label="站内通知中心" @click=${(e: Event) => e.stopPropagation()}>
        <div class="pop-head">
          <span>通知中心 ${this.unreadCount > 0 ? `(${this.unreadCount} 条未读)` : ''}</span>
          ${this.unreadCount > 0
            ? html`<button class="btn btn-ghost btn-sm" @click=${this.handleMarkAllRead}>全部已读</button>`
            : null}
        </div>
        <div class="pop-list">
          ${this.items.length === 0
            ? html`
                <div class="pop-empty">
                  ${pineIcon('bell', 24)}
                  <div style="font-weight:600;color:var(--pine-text);">暂无新通知</div>
                </div>
              `
            : this.items.map(
                (item) => html`
                  <div
                    class="pop-item ${item.is_read ? '' : 'unread'}"
                    role="button"
                    tabindex="0"
                    @click=${() => this.handleItemClick(item)}
                    @keydown=${(e: KeyboardEvent) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        this.handleItemClick(item);
                      }
                    }}
                  >
                    <div class="pop-title">${item.title}</div>
                    <div class="pop-body">${item.body}</div>
                  </div>
                `
              )}
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-notifications-popover': PineNotificationsPopover;
  }
}
