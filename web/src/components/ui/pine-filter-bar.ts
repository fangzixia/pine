import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineButtonStyles, pineFormStyles } from '../../styles/primitives';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级列表筛选工具栏组件：
 * 收敛搜索输入框、筛选槽、右侧视图/刷新操作槽，以及多选态下的批量操作条。
 */
@customElement('pine-filter-bar')
export class PineFilterBar extends LitElement {
  /** 搜索关键字 */
  @property({ type: String }) search = '';

  /** 搜索占位符 */
  @property({ type: String }) placeholder = '搜索...';

  /** 是否隐藏搜索框 */
  @property({ type: Boolean }) hideSearch = false;

  /** 当前选中的条目数，大于 0 时展示批量操作栏 */
  @property({ type: Number }) selectedCount = 0;

  static override styles = [
    pineButtonStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
        margin-bottom: var(--pine-space-4);
      }

      .bar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
      }

      .left {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
        flex: 1;
        min-width: 0;
      }

      .right {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }

      .search-wrap {
        position: relative;
        width: 260px;
        max-width: 100%;
      }

      .search-icon {
        position: absolute;
        left: 10px;
        top: 50%;
        transform: translateY(-50%);
        color: var(--pine-text-faint);
        pointer-events: none;
        display: inline-flex;
      }

      .search-input {
        padding-left: 32px;
        padding-right: 28px;
      }

      .clear-btn {
        position: absolute;
        right: 6px;
        top: 50%;
        transform: translateY(-50%);
        width: 20px;
        height: 20px;
        border: none;
        border-radius: var(--pine-radius-full);
        background: transparent;
        color: var(--pine-text-faint);
        display: grid;
        place-items: center;
        cursor: pointer;
      }

      .clear-btn:hover {
        background: var(--pine-surface-muted);
        color: var(--pine-text);
      }

      .batch-bar {
        margin-top: 10px;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 8px 14px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-primary-soft);
        font-size: 13px;
        flex-wrap: wrap;
      }

      .batch-info {
        color: var(--pine-primary);
        font-weight: 500;
        font-variant-numeric: tabular-nums;
      }

      .batch-actions {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
    `,
  ];

  private emitSearch(val: string): void {
    this.search = val;
    this.dispatchEvent(
      new CustomEvent<{ value: string }>('search-change', {
        detail: { value: val },
        bubbles: true,
        composed: true,
      })
    );
  }

  private clearSelection(): void {
    this.dispatchEvent(new CustomEvent('clear-selection', { bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <div class="bar">
        <div class="left">
          ${this.hideSearch
            ? null
            : html`
                <div class="search-wrap">
                  <span class="search-icon">${pineIcon('search', 14)}</span>
                  <input
                    class="input search-input"
                    type="text"
                    placeholder=${this.placeholder}
                    .value=${this.search}
                    @input=${(e: Event) => this.emitSearch((e.target as HTMLInputElement).value)}
                  />
                  ${this.search
                    ? html`
                        <button
                          type="button"
                          class="clear-btn"
                          aria-label="清空搜索"
                          @click=${() => this.emitSearch('')}
                        >
                          ${pineIcon('x', 12)}
                        </button>
                      `
                    : null}
                </div>
              `}
          <slot name="filters"></slot>
        </div>
        <div class="right">
          <slot name="actions"></slot>
        </div>
      </div>

      ${this.selectedCount > 0
        ? html`
            <div class="batch-bar">
              <span class="batch-info">已选 ${this.selectedCount} 项</span>
              <div class="batch-actions">
                <slot name="batch"></slot>
                <button type="button" class="btn btn-ghost btn-sm" @click=${this.clearSelection}>
                  取消选择
                </button>
              </div>
            </div>
          `
        : null}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-filter-bar': PineFilterBar;
  }
}
