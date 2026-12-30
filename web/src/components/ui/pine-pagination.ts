import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级分页器组件：
 * 展示区间范围、总条数与页码导航，所有数字强制 tabular-nums。
 */
@customElement('pine-pagination')
export class PinePagination extends LitElement {
  /** 当前页码（1-indexed） */
  @property({ type: Number }) page = 1;

  /** 每页条数 */
  @property({ type: Number }) pageSize = 20;

  /** 数据总条数 */
  @property({ type: Number }) total = 0;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      padding: 10px 16px;
      border-top: 1px solid var(--pine-border-subtle);
      background: var(--pine-surface);
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
      font-variant-numeric: tabular-nums;
      flex-wrap: wrap;
    }

    .pages {
      display: inline-flex;
      align-items: center;
      gap: 4px;
    }

    .pg-btn {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      min-width: 28px;
      height: 28px;
      padding: 0 7px;
      border-radius: var(--pine-radius-sm);
      border: 1px solid var(--pine-border);
      background: var(--pine-surface);
      color: var(--pine-text-secondary);
      font-family: var(--pine-font-sans);
      font-size: var(--pine-text-sm);
      font-weight: 500;
      cursor: pointer;
      transition: background var(--pine-dur-fast) var(--pine-ease), border-color var(--pine-dur-fast) var(--pine-ease);
    }

    .pg-btn:hover:not(:disabled) {
      background: var(--pine-surface-subtle);
      border-color: var(--pine-border-strong);
      color: var(--pine-text);
    }

    .pg-btn.active {
      background: var(--pine-primary-solid);
      border-color: var(--pine-primary-solid);
      color: var(--pine-on-primary);
    }

    .pg-btn:disabled {
      opacity: 0.4;
      cursor: not-allowed;
    }

    .ellipsis {
      padding: 0 4px;
      color: var(--pine-text-faint);
    }
  `;

  private emitPage(next: number): void {
    const totalPages = Math.max(1, Math.ceil(this.total / Math.max(1, this.pageSize)));
    const clamped = Math.min(totalPages, Math.max(1, next));
    if (clamped === this.page) return;
    this.dispatchEvent(
      new CustomEvent<{ page: number }>('page-change', {
        detail: { page: clamped },
        bubbles: true,
        composed: true,
      })
    );
  }

  private visiblePages(totalPages: number): Array<number | 'ellipsis'> {
    if (totalPages <= 7) {
      return Array.from({ length: totalPages }, (_, i) => i + 1);
    }
    const pages: Array<number | 'ellipsis'> = [1];
    const start = Math.max(2, this.page - 1);
    const end = Math.min(totalPages - 1, this.page + 1);
    if (start > 2) pages.push('ellipsis');
    for (let p = start; p <= end; p++) pages.push(p);
    if (end < totalPages - 1) pages.push('ellipsis');
    pages.push(totalPages);
    return pages;
  }

  override render() {
    if (this.total <= 0) return null;
    const size = Math.max(1, this.pageSize);
    const totalPages = Math.max(1, Math.ceil(this.total / size));
    const current = Math.min(totalPages, Math.max(1, this.page));
    const from = (current - 1) * size + 1;
    const to = Math.min(this.total, current * size);

    return html`
      <div class="bar">
        <span>第 ${from}–${to} 条，共 ${this.total} 条</span>
        ${totalPages > 1
          ? html`
              <div class="pages">
                <button
                  type="button"
                  class="pg-btn"
                  aria-label="上一页"
                  ?disabled=${current <= 1}
                  @click=${() => this.emitPage(current - 1)}
                >
                  ${pineIcon('chevron-left', 13)}
                </button>
                ${this.visiblePages(totalPages).map((item) =>
                  item === 'ellipsis'
                    ? html`<span class="ellipsis">…</span>`
                    : html`
                        <button
                          type="button"
                          class="pg-btn ${item === current ? 'active' : ''}"
                          @click=${() => this.emitPage(item)}
                        >
                          ${item}
                        </button>
                      `
                )}
                <button
                  type="button"
                  class="pg-btn"
                  aria-label="下一页"
                  ?disabled=${current >= totalPages}
                  @click=${() => this.emitPage(current + 1)}
                >
                  ${pineIcon('chevron-right', 13)}
                </button>
              </div>
            `
          : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-pagination': PinePagination;
  }
}
