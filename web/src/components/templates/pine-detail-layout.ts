import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import '../ui/pine-page-header';

/**
 * 企业级详情工作区模板：
 * 固化「左上角返回 + 标题与状态操作抬头 + 状态条/步骤条 + 主工作区（可选右侧辅助信息轨）」。
 */
@customElement('pine-detail-layout')
export class PineDetailLayout extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回文案 */
  @property({ type: String }) backLabel = '';

  /** 是否启用双栏工作区（主内容 + 340px 右侧辅助轨） */
  @property({ type: Boolean }) hasAside = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .banner {
      margin-bottom: var(--pine-space-4);
    }

    .tabs {
      margin-bottom: var(--pine-space-4);
    }

    .banner:empty,
    .tabs:empty {
      display: none;
    }

    .workspace {
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-4);
    }

    .workspace.split {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 340px;
      gap: 20px;
      align-items: start;
    }

    .main {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-4);
    }

    .aside {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-4);
    }

    @media (max-width: 1120px) {
      .workspace.split {
        grid-template-columns: 1fr;
      }
    }
  `;

  override render() {
    return html`
      <pine-page-header
        heading=${this.heading}
        backLabel=${this.backLabel}
        compact
        @back=${() => this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }))}
      >
        <slot name="header-meta" slot="meta"></slot>
        <slot name="header-sub" slot="sub"></slot>
        <slot name="header-actions" slot="actions"></slot>
      </pine-page-header>

      <div class="banner"><slot name="banner"></slot></div>
      <div class="tabs"><slot name="tabs"></slot></div>

      ${this.hasAside
        ? html`
            <div class="workspace split">
              <div class="main"><slot></slot></div>
              <aside class="aside"><slot name="aside"></slot></aside>
            </div>
          `
        : html`
            <div class="workspace">
              <slot></slot>
            </div>
          `}

      <slot name="overlays"></slot>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-detail-layout': PineDetailLayout;
  }
}
