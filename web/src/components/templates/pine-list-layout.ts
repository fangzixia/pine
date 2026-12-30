import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import '../ui/pine-page-header';

/**
 * 企业级标准列表管理模板：
 * 固化「页头 → 可选分栏 Tab → 可选 KPI 汇总条 → 筛选工具栏 → 数据主体（表格/卡片）→ 抽屉/弹窗浮层」纵向节奏。
 */
@customElement('pine-list-layout')
export class PineListLayout extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回文案（可选） */
  @property({ type: String }) backLabel = '';

  /** 是否紧凑页头（紧跟 Tab 栏时启用） */
  @property({ type: Boolean }) compactHeader = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .tabs-slot {
      margin-bottom: var(--pine-space-4);
    }

    .summary-slot {
      margin-bottom: var(--pine-space-4);
    }

    .tabs-slot:empty,
    .summary-slot:empty,
    .toolbar-slot:empty {
      display: none;
    }

    .content {
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-4);
    }
  `;

  override render() {
    return html`
      <pine-page-header
        heading=${this.heading}
        backLabel=${this.backLabel}
        ?compact=${this.compactHeader}
        @back=${() => this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }))}
      >
        <slot name="header-meta" slot="meta"></slot>
        <slot name="header-sub" slot="sub"></slot>
        <slot name="header-actions" slot="actions"></slot>
      </pine-page-header>

      <div class="tabs-slot"><slot name="tabs"></slot></div>
      <div class="summary-slot"><slot name="summary"></slot></div>
      <div class="toolbar-slot"><slot name="toolbar"></slot></div>
      <div class="content"><slot></slot></div>
      <slot name="overlays"></slot>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-list-layout': PineListLayout;
  }
}
