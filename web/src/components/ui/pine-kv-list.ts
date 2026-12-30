import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';

/** 键值对条目定义 */
export interface PineKvItem {
  label: string;
  value: string;
  mono?: boolean;
  tone?: 'default' | 'muted' | 'primary' | 'ok' | 'warn' | 'err' | 'ai';
}

/**
 * 统一键值对元信息列表组件：
 * 用于抽屉详情摘要、向导配置清单与资源元信息展示，避免各处手写 .ai-kv / .meta-row。
 */
@customElement('pine-kv-list')
export class PineKvList extends LitElement {
  /** 键值对条目列表 */
  @property({ attribute: false }) items: readonly PineKvItem[] = [];

  /** 列数：1 列列表或 2 列网格 */
  @property({ type: Number }) columns: 1 | 2 = 1;

  /** 紧凑行间距 */
  @property({ type: Boolean }) compact = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .list {
      display: grid;
      grid-template-columns: 1fr;
    }

    .list.cols-2 {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      gap: 10px 20px;
    }

    .row {
      display: flex;
      align-items: baseline;
      justify-content: space-between;
      gap: 12px;
      padding: 8px 0;
      border-bottom: 1px solid var(--pine-border-subtle);
      font-size: 13px;
    }

    .list.compact .row {
      padding: 6px 0;
      font-size: 12.5px;
    }

    .list:not(.cols-2) .row:last-child {
      border-bottom: none;
    }

    .list.cols-2 .row {
      flex-direction: column;
      gap: 2px;
      padding: 0 0 8px;
    }

    .k {
      color: var(--pine-text-muted);
      font-size: var(--pine-text-sm);
      flex-shrink: 0;
    }

    .v {
      color: var(--pine-text);
      font-weight: 500;
      text-align: right;
      min-width: 0;
      word-break: break-word;
      font-variant-numeric: tabular-nums;
    }

    .list.cols-2 .v {
      text-align: left;
    }

    .v.mono {
      font-family: var(--pine-font-mono);
      font-size: var(--pine-text-sm);
    }

    .tone-muted {
      color: var(--pine-text-muted);
      font-weight: 400;
    }
    .tone-primary {
      color: var(--pine-primary);
    }
    .tone-ok {
      color: var(--pine-success);
    }
    .tone-warn {
      color: var(--pine-warning);
    }
    .tone-err {
      color: var(--pine-danger);
    }
    .tone-ai {
      color: var(--pine-ai);
    }

    @media (max-width: 600px) {
      .list.cols-2 {
        grid-template-columns: 1fr;
      }
    }
  `;

  override render() {
    return html`
      <div class="list ${this.columns === 2 ? 'cols-2' : ''} ${this.compact ? 'compact' : ''}">
        ${this.items.map(
          (item) => html`
            <div class="row">
              <span class="k">${item.label}</span>
              <span class="v ${item.mono ? 'mono' : ''} tone-${item.tone ?? 'default'}">${item.value}</span>
            </div>
          `
        )}
        <slot></slot>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-kv-list': PineKvList;
  }
}
