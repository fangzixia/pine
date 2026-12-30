import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';

/**
 * 统一行内状态提示条组件：
 * 承载系统提醒、阻塞原因、AI 诊断结论或只读状态，严禁在各视图内联手写不同色块的提示框。
 */
@customElement('pine-alert')
export class PineAlert extends LitElement {
  /** 语义色调 */
  @property({ type: String }) tone: 'info' | 'success' | 'warning' | 'danger' | 'ai' = 'info';

  /** 可选加粗标题 */
  @property({ type: String }) heading = '';

  /** 紧凑模式 */
  @property({ type: Boolean }) compact = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .alert {
      display: flex;
      align-items: flex-start;
      gap: 10px;
      padding: 11px 14px;
      border-radius: var(--pine-radius-md);
      border: 1px solid var(--pine-info-border);
      background: var(--pine-info-soft);
      color: var(--pine-text);
      font-size: 13px;
      line-height: 1.5;
    }

    .alert.compact {
      padding: 8px 12px;
      font-size: 12.5px;
      align-items: center;
    }

    .icon {
      display: inline-flex;
      margin-top: 2px;
      flex-shrink: 0;
    }

    .alert.compact .icon {
      margin-top: 0;
    }

    .alert.tone-info {
      border-color: var(--pine-info-border);
      background: var(--pine-info-soft);
    }
    .alert.tone-info .icon {
      color: var(--pine-info);
    }

    .alert.tone-success {
      border-color: var(--pine-success-border);
      background: var(--pine-success-soft);
    }
    .alert.tone-success .icon {
      color: var(--pine-success);
    }

    .alert.tone-warning {
      border-color: var(--pine-warning-border);
      background: var(--pine-warning-soft);
    }
    .alert.tone-warning .icon {
      color: var(--pine-warning);
    }

    .alert.tone-danger {
      border-color: var(--pine-danger-border);
      background: var(--pine-danger-soft);
    }
    .alert.tone-danger .icon {
      color: var(--pine-danger);
    }

    .alert.tone-ai {
      border-color: var(--pine-ai-border);
      background: var(--pine-ai-soft);
    }
    .alert.tone-ai .icon {
      color: var(--pine-ai);
    }

    .content {
      flex: 1;
      min-width: 0;
    }

    .heading {
      font-weight: 600;
      margin-bottom: 2px;
      color: var(--pine-text);
    }

    .actions {
      display: flex;
      align-items: center;
      gap: 6px;
      flex-shrink: 0;
    }
  `;

  private iconName(): PineIconName {
    switch (this.tone) {
      case 'success':
        return 'check';
      case 'warning':
        return 'warn';
      case 'danger':
        return 'error';
      case 'ai':
        return 'sparkles';
      default:
        return 'info';
    }
  }

  override render() {
    return html`
      <div class="alert tone-${this.tone} ${this.compact ? 'compact' : ''}" role=${this.tone === 'danger' ? 'alert' : 'status'}>
        <span class="icon">${pineIcon(this.iconName(), 15)}</span>
        <div class="content">
          ${this.heading ? html`<div class="heading">${this.heading}</div>` : null}
          <slot></slot>
        </div>
        <div class="actions">
          <slot name="actions"></slot>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-alert': PineAlert;
  }
}
