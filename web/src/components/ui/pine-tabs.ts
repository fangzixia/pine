import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';

/** 标签项定义 */
export interface PineTabItem {
  id: string;
  label: string;
  count?: number;
  icon?: PineIconName;
  disabled?: boolean;
}

/**
 * 统一企业级下划线标签栏组件：
 * 取代各视图自造的胶囊 Tab，支持计数徽章、图标与键盘左右方向键切换。
 */
@customElement('pine-tabs')
export class PineTabs extends LitElement {
  /** 标签项列表 */
  @property({ attribute: false }) items: readonly PineTabItem[] = [];

  /** 当前激活项 ID */
  @property({ type: String }) value = '';

  /** 尺寸档位 */
  @property({ type: String }) size: 'sm' | 'md' = 'md';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .tablist {
      display: flex;
      align-items: center;
      gap: 20px;
      border-bottom: 1px solid var(--pine-border);
      overflow-x: auto;
      scrollbar-width: none;
    }

    .tablist::-webkit-scrollbar {
      display: none;
    }

    .tab {
      position: relative;
      display: inline-flex;
      align-items: center;
      gap: 6px;
      height: 40px;
      padding: 0 2px;
      margin-bottom: -1px;
      border: none;
      border-bottom: 2px solid transparent;
      background: transparent;
      color: var(--pine-text-muted);
      font-family: var(--pine-font-sans);
      font-size: 13px;
      font-weight: 500;
      cursor: pointer;
      white-space: nowrap;
      transition: color var(--pine-dur-fast) var(--pine-ease), border-color var(--pine-dur-fast) var(--pine-ease);
    }

    .tablist.sm .tab {
      height: 34px;
      font-size: 12.5px;
    }

    .tab:hover:not(:disabled) {
      color: var(--pine-text);
    }

    .tab.active {
      color: var(--pine-primary);
      font-weight: 600;
      border-bottom-color: var(--pine-primary);
    }

    .tab:disabled {
      opacity: 0.45;
      cursor: not-allowed;
    }

    .tab:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: -2px;
      border-radius: 4px 4px 0 0;
    }

    .count {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-width: 18px;
      height: 18px;
      padding: 0 6px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-surface-muted);
      color: var(--pine-text-muted);
      font-size: var(--pine-text-xs);
      font-weight: 500;
      font-variant-numeric: tabular-nums;
    }

    .tab.active .count {
      background: var(--pine-primary-soft);
      color: var(--pine-primary);
    }
  `;

  private select(id: string, disabled?: boolean): void {
    if (disabled || id === this.value) return;
    this.dispatchEvent(
      new CustomEvent<{ value: string }>('change', {
        detail: { value: id },
        bubbles: true,
        composed: true,
      })
    );
  }

  private onKeyDown(e: KeyboardEvent, idx: number): void {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return;
    const enabled = this.items.filter((i) => !i.disabled);
    if (enabled.length === 0) return;
    e.preventDefault();
    const curItem = this.items[idx];
    const curPos = enabled.findIndex((i) => i.id === curItem?.id);
    const delta = e.key === 'ArrowRight' ? 1 : -1;
    const next = enabled[(curPos + delta + enabled.length) % enabled.length];
    if (next) this.select(next.id);
  }

  override render() {
    return html`
      <div class="tablist ${this.size}" role="tablist">
        ${this.items.map((item, idx) => {
          const active = item.id === this.value;
          return html`
            <button
              type="button"
              role="tab"
              aria-selected=${String(active)}
              class="tab ${active ? 'active' : ''}"
              ?disabled=${Boolean(item.disabled)}
              @click=${() => this.select(item.id, item.disabled)}
              @keydown=${(e: KeyboardEvent) => this.onKeyDown(e, idx)}
            >
              ${item.icon ? pineIcon(item.icon, 14) : null}
              <span>${item.label}</span>
              ${item.count !== undefined ? html`<span class="count">${item.count}</span>` : null}
            </button>
          `;
        })}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-tabs': PineTabs;
  }
}
