import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import '../ui/pine-page-header';

/**
 * 企业级总览仪表盘模板：
 * 固化「页头 → KPI 指标行 → 主次可视化与动态工作区」标准垂直节奏，通栏自适应。
 */
@customElement('pine-dashboard-layout')
export class PineDashboardLayout extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回文案（可选） */
  @property({ type: String }) backLabel = '';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .sections {
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-5);
    }
  `;

  override render() {
    return html`
      <pine-page-header
        heading=${this.heading}
        backLabel=${this.backLabel}
        @back=${() => this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }))}
      >
        <slot name="header-meta" slot="meta"></slot>
        <slot name="header-sub" slot="sub"></slot>
        <slot name="header-actions" slot="actions"></slot>
      </pine-page-header>

      <div class="sections">
        <slot name="kpis"></slot>
        <slot></slot>
      </div>
      <slot name="overlays"></slot>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-dashboard-layout': PineDashboardLayout;
  }
}
