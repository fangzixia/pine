import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';

/** 紧凑横向选项块条目定义 */
export interface PineOptionItem {
  value: string;
  label: string;
  meta?: string;
  tag?: string;
  tagTone?: 'primary' | 'neutral' | 'ai' | 'gold' | 'ok';
  icon?: PineIconName;
  iconTone?: 'primary' | 'ok' | 'info' | 'ai' | 'warn' | 'neutral';
  disabled?: boolean;
}

/**
 * 紧凑横向选项卡组（三级选择体系第 2 级）：
 * 取代通栏巨型 .select-card，专为「代码仓库接入方式 / 部署目标 / 代码托管平台 / 主题外观」等
 * 带图标与精简元标签的 2~4 选 1 场景设计：严格限宽、低高度、单行信息紧凑、克制选中描边。
 */
@customElement('pine-option-group')
export class PineOptionGroup extends LitElement {
  /** 选项列表 */
  @property({ attribute: false }) options: readonly PineOptionItem[] = [];

  /** 当前选中值 */
  @property({ type: String }) value = '';

  /** 尺寸档位：md(宽 216~264px / 高 54px) / sm(宽 116~160px / 高 38px) */
  @property({ type: String }) size: 'sm' | 'md' = 'md';

  /** 可选固定列数网格布局（0 表示保持紧凑 flex 自适应换行，>0 时按等宽列对齐） */
  @property({ type: Number }) columns = 0;

  /** 是否禁用 */
  @property({ type: Boolean }) disabled = false;

  /** 无障碍标签 */
  @property({ type: String }) ariaLabel = '模式选择';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .group {
      display: flex;
      flex-wrap: wrap;
      gap: 10px;
    }

    .group.grid-layout {
      display: grid;
      grid-template-columns: repeat(var(--pine-option-cols, 3), minmax(0, 1fr));
      gap: 10px;
    }

    .group.grid-layout .option {
      min-width: 0;
      max-width: none;
      width: 100%;
      padding: 9px 10px;
      gap: 8px;
    }

    .option {
      position: relative;
      display: inline-flex;
      align-items: center;
      gap: 10px;
      min-width: 216px;
      max-width: 272px;
      min-height: 54px;
      padding: 9px 12px;
      border-radius: var(--pine-radius-md);
      border: 1px solid var(--pine-border);
      background: var(--pine-surface);
      color: var(--pine-text);
      font-family: var(--pine-font-sans);
      text-align: left;
      cursor: pointer;
      transition:
        border-color var(--pine-dur-fast) var(--pine-ease),
        background var(--pine-dur-fast) var(--pine-ease),
        box-shadow var(--pine-dur-fast) var(--pine-ease);
    }

    .group.sm .option {
      min-width: 116px;
      max-width: 168px;
      min-height: 38px;
      padding: 0 12px;
      gap: 8px;
    }

    .option:hover:not(:disabled) {
      border-color: var(--pine-border-strong);
      background: var(--pine-surface-subtle);
    }

    .option.selected {
      border-color: var(--pine-primary);
      background: var(--pine-primary-soft);
      box-shadow: inset 0 0 0 0.5px var(--pine-primary);
    }

    .option:disabled {
      opacity: 0.5;
      cursor: not-allowed;
    }

    .option:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: 2px;
    }

    .icon-box {
      display: grid;
      place-items: center;
      width: 30px;
      height: 30px;
      border-radius: 7px;
      flex-shrink: 0;
      border: 1px solid var(--pine-border-subtle);
      background: var(--pine-surface-subtle);
      color: var(--pine-text-secondary);
    }

    .group.sm .icon-box {
      width: auto;
      height: auto;
      border: none;
      background: transparent;
      border-radius: 0;
    }

    .icon-box.tone-primary {
      background: var(--pine-primary-soft);
      border-color: var(--pine-primary-border);
      color: var(--pine-primary);
    }

    .icon-box.tone-ok {
      background: var(--pine-success-soft);
      border-color: var(--pine-success-border);
      color: var(--pine-success);
    }

    .icon-box.tone-info {
      background: var(--pine-info-soft);
      border-color: var(--pine-info-border);
      color: var(--pine-info);
    }

    .icon-box.tone-ai {
      background: var(--pine-ai-soft);
      border-color: var(--pine-ai-border);
      color: var(--pine-ai);
    }

    .icon-box.tone-warn {
      background: var(--pine-warning-soft);
      border-color: var(--pine-warning-border);
      color: var(--pine-warning);
    }

    .option.selected .icon-box.tone-neutral {
      color: var(--pine-primary);
    }

    .body {
      min-width: 0;
      flex: 1;
      display: flex;
      flex-direction: column;
      gap: 2px;
    }

    .title-row {
      display: flex;
      align-items: center;
      gap: 6px;
      min-width: 0;
    }

    .title {
      font-size: 13px;
      font-weight: 600;
      color: var(--pine-text);
      line-height: 1.3;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .option.selected .title {
      color: var(--pine-primary);
    }

    .meta {
      font-size: 11.5px;
      color: var(--pine-text-muted);
      line-height: 1.3;
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .tag {
      display: inline-flex;
      align-items: center;
      height: 18px;
      padding: 0 6px;
      border-radius: var(--pine-radius-full);
      font-size: 10.5px;
      font-weight: 500;
      flex-shrink: 0;
      border: 1px solid var(--pine-border);
      background: var(--pine-surface-muted);
      color: var(--pine-text-secondary);
    }

    .tag.tone-primary {
      background: var(--pine-primary-soft);
      border-color: var(--pine-primary-border);
      color: var(--pine-primary);
    }

    .tag.tone-ok {
      background: var(--pine-success-soft);
      border-color: var(--pine-success-border);
      color: var(--pine-success);
    }

    .tag.tone-ai {
      background: var(--pine-ai-soft);
      border-color: var(--pine-ai-border);
      color: var(--pine-ai);
    }

    .tag.tone-gold {
      background: var(--pine-gold-soft);
      border-color: var(--pine-gold-border);
      color: var(--pine-gold);
    }

    .check {
      display: grid;
      place-items: center;
      width: 18px;
      height: 18px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-primary);
      color: var(--pine-on-primary);
      flex-shrink: 0;
    }

    .group.sm .check {
      width: auto;
      height: auto;
      background: transparent;
      color: var(--pine-primary);
    }

    .check-placeholder {
      width: 18px;
      height: 18px;
      border-radius: var(--pine-radius-full);
      border: 1.5px solid var(--pine-border-strong);
      flex-shrink: 0;
    }

    .group.sm .check-placeholder {
      display: none;
    }

    @media (max-width: 720px) {
      .group.grid-layout {
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
    }

    @media (max-width: 560px) {
      .group.grid-layout {
        grid-template-columns: 1fr;
      }
      .option {
        max-width: none;
        flex: 1 1 200px;
      }
      .group.sm {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
      }
      .group.sm .option {
        min-width: 0;
        max-width: none;
      }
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
    const useGrid = this.columns > 0;
    return html`
      <div
        class="group ${this.size} ${useGrid ? 'grid-layout' : ''}"
        style=${useGrid ? `--pine-option-cols:${this.columns}` : ''}
        role="radiogroup"
        aria-label=${this.ariaLabel}
      >
        ${this.options.map((opt) => {
          const selected = opt.value === this.value;
          return html`
            <button
              type="button"
              role="radio"
              aria-checked=${String(selected)}
              class="option ${selected ? 'selected' : ''}"
              ?disabled=${this.disabled || Boolean(opt.disabled)}
              @click=${() => this.select(opt.value, opt.disabled)}
            >
              ${opt.icon
                ? html`
                    <span class="icon-box tone-${opt.iconTone ?? 'neutral'}">
                      ${pineIcon(opt.icon, this.size === 'sm' ? 16 : 15)}
                    </span>
                  `
                : null}
              <span class="body">
                <span class="title-row">
                  <span class="title">${opt.label}</span>
                  ${opt.tag
                    ? html`<span class="tag tone-${opt.tagTone ?? 'neutral'}">${opt.tag}</span>`
                    : null}
                </span>
                ${opt.meta ? html`<span class="meta">${opt.meta}</span>` : null}
              </span>
              ${selected
                ? html`<span class="check">${pineIcon('check', this.size === 'sm' ? 13 : 11)}</span>`
                : html`<span class="check-placeholder"></span>`}
            </button>
          `;
        })}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-option-group': PineOptionGroup;
  }
}
