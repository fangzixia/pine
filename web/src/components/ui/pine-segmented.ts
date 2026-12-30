import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';

/** 分段选项定义 */
export interface PineSegmentedOption {
  value: string;
  label: string;
  icon?: PineIconName;
  count?: number;
  disabled?: boolean;
}

/**
 * 紧凑分段控制器（三级选择体系第 1 级）：
 * 适用于 2~4 个简短互斥项（项目类型、资源来源、视图模式、时间范围），宽度自适应不拉满整行。
 */
@customElement('pine-segmented')
export class PineSegmented extends LitElement {
  /** 选项列表 */
  @property({ attribute: false }) options: readonly PineSegmentedOption[] = [];

  /** 当前选中值 */
  @property({ type: String }) value = '';

  /** 尺寸档位：md(34px) / sm(28px) */
  @property({ type: String }) size: 'sm' | 'md' = 'md';

  /** 是否禁用全部选项 */
  @property({ type: Boolean }) disabled = false;

  /** 无障碍组标签 */
  @property({ type: String }) ariaLabel = '选项切换';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: inline-block;
      max-width: 100%;
    }

    .track {
      display: inline-flex;
      align-items: center;
      gap: 2px;
      padding: 3px;
      border-radius: var(--pine-radius-md);
      background: var(--pine-surface-muted);
      border: 1px solid var(--pine-border-subtle);
      flex-wrap: wrap;
    }

    .item {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      gap: 6px;
      height: 28px;
      padding: 0 12px;
      border: none;
      border-radius: var(--pine-radius-sm);
      background: transparent;
      color: var(--pine-text-muted);
      font-family: var(--pine-font-sans);
      font-size: 12.5px;
      font-weight: 500;
      cursor: pointer;
      white-space: nowrap;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        color var(--pine-dur-fast) var(--pine-ease),
        box-shadow var(--pine-dur-fast) var(--pine-ease);
    }

    .track.sm .item {
      height: 22px;
      padding: 0 9px;
      font-size: var(--pine-text-sm);
    }

    .item:hover:not(:disabled) {
      color: var(--pine-text);
    }

    .item.active {
      background: var(--pine-surface);
      color: var(--pine-text);
      font-weight: 600;
      box-shadow: var(--pine-shadow-seg-active);
    }

    .item:disabled {
      opacity: 0.45;
      cursor: not-allowed;
    }

    .item:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: 1px;
    }

    .count {
      font-size: var(--pine-text-xs);
      color: var(--pine-text-faint);
      font-variant-numeric: tabular-nums;
    }

    .item.active .count {
      color: var(--pine-primary);
    }
  `;

  private select(val: string, itemDisabled?: boolean): void {
    if (this.disabled || itemDisabled || val === this.value) return;
    this.dispatchEvent(
      new CustomEvent<{ value: string }>('change', {
        detail: { value: val },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    return html`
      <div class="track ${this.size}" role="radiogroup" aria-label=${this.ariaLabel}>
        ${this.options.map((opt) => {
          const active = opt.value === this.value;
          return html`
            <button
              type="button"
              role="radio"
              aria-checked=${String(active)}
              class="item ${active ? 'active' : ''}"
              ?disabled=${this.disabled || Boolean(opt.disabled)}
              @click=${() => this.select(opt.value, opt.disabled)}
            >
              ${opt.icon ? pineIcon(opt.icon, this.size === 'sm' ? 12 : 14) : null}
              <span>${opt.label}</span>
              ${opt.count !== undefined ? html`<span class="count">${opt.count}</span>` : null}
            </button>
          `;
        })}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-segmented': PineSegmented;
  }
}
