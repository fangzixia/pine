import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles } from '../../styles/primitives';
import type { PineIconName } from '../pine-icons';
import '../pine-empty-state';

/**
 * 统一企业级数据表格容器组件：
 * 内置卡片外壳、表头工具栏槽、骨架加载态、空状态引导与底部页脚（分页）槽。
 */
@customElement('pine-data-table')
export class PineDataTable extends LitElement {
  /** 是否处于加载态 */
  @property({ type: Boolean }) loading = false;

  /** 是否为空列表 */
  @property({ type: Boolean }) empty = false;

  /** 骨架行数 */
  @property({ type: Number }) skeletonRows = 5;

  /** 空态图标 */
  @property({ type: String }) emptyIcon: PineIconName = 'box';

  /** 空态标题 */
  @property({ type: String }) emptyTitle = '暂无数据';

  /** 空态补充说明 */
  @property({ type: String }) emptyDescription = '';

  /** 空态主行动按钮文案 */
  @property({ type: String }) emptyActionLabel = '';

  /** 无外层卡片边框模式（嵌套在已有卡片内时使用） */
  @property({ type: Boolean }) borderless = false;

  static override styles = [
    pineBaseStyles,
    css`
      :host {
        display: block;
      }

      .wrap {
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-lg);
        box-shadow: var(--pine-shadow-card);
        overflow: hidden;
      }

      .wrap.borderless {
        background: transparent;
        border: none;
        border-radius: 0;
        box-shadow: none;
      }

      .table-scroll {
        width: 100%;
        overflow-x: auto;
      }

      .skel-body {
        padding: 16px;
        display: flex;
        flex-direction: column;
        gap: 10px;
      }

      .skel-row {
        display: grid;
        grid-template-columns: 2fr 1.2fr 1fr 0.8fr;
        gap: 16px;
        align-items: center;
      }

      .empty-wrap {
        padding: 20px;
      }

      .footer:empty {
        display: none;
      }
    `,
  ];

  private onEmptyAction(): void {
    this.dispatchEvent(new CustomEvent('empty-action', { bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <div class="wrap ${this.borderless ? 'borderless' : ''}">
        <slot name="header"></slot>
        ${this.loading
          ? html`
              <div class="skel-body" aria-busy="true">
                ${Array.from({ length: Math.max(2, this.skeletonRows) }).map(
                  () => html`
                    <div class="skel-row">
                      <div class="skeleton" style="height:14px;width:82%;"></div>
                      <div class="skeleton" style="height:14px;width:68%;"></div>
                      <div class="skeleton" style="height:18px;width:64px;border-radius:9999px;"></div>
                      <div class="skeleton" style="height:14px;width:54%;justify-self:end;"></div>
                    </div>
                  `
                )}
              </div>
            `
          : this.empty
            ? html`
                <div class="empty-wrap">
                  <pine-empty-state
                    compact
                    icon=${this.emptyIcon}
                    title=${this.emptyTitle}
                    description=${this.emptyDescription}
                    actionLabel=${this.emptyActionLabel}
                    @action=${this.onEmptyAction}
                  ></pine-empty-state>
                </div>
              `
            : html`
                <div class="table-scroll">
                  <slot></slot>
                </div>
              `}
        <div class="footer">
          <slot name="footer"></slot>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-data-table': PineDataTable;
  }
}
