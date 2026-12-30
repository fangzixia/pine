import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';
import '../ui/pine-page-header';

/** 配置页左侧分组导航项定义 */
export interface PineSettingsNavItem {
  id: string;
  label: string;
  icon?: PineIconName;
  badge?: string;
}

/**
 * 企业级配置与表单中心模板：
 * 左侧固定 184px 分组目录导航 + 右侧限宽 840px 单模块表单工作区，彻底杜绝超长滚动与宽屏表单失控。
 */
@customElement('pine-settings-layout')
export class PineSettingsLayout extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回文案（可选） */
  @property({ type: String }) backLabel = '';

  /** 左侧分组导航项 */
  @property({ attribute: false }) navItems: readonly PineSettingsNavItem[] = [];

  /** 当前激活分组 ID */
  @property({ type: String }) activeId = '';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .body {
      display: grid;
      grid-template-columns: 184px minmax(0, var(--pine-content-narrow));
      gap: 24px;
      align-items: start;
    }

    .body.no-nav {
      grid-template-columns: minmax(0, var(--pine-content-narrow));
    }

    .side-nav {
      position: sticky;
      top: 72px;
      display: flex;
      flex-direction: column;
      gap: 2px;
    }

    .nav-btn {
      display: flex;
      align-items: center;
      gap: 8px;
      width: 100%;
      height: 34px;
      padding: 0 10px;
      border: 1px solid transparent;
      border-radius: var(--pine-radius-md);
      background: transparent;
      color: var(--pine-text-secondary);
      font-family: var(--pine-font-sans);
      font-size: 13px;
      font-weight: 500;
      text-align: left;
      cursor: pointer;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        color var(--pine-dur-fast) var(--pine-ease),
        border-color var(--pine-dur-fast) var(--pine-ease);
    }

    .nav-btn:hover {
      background: var(--pine-surface-hover);
      color: var(--pine-text);
    }

    .nav-btn.active {
      background: var(--pine-primary-soft);
      color: var(--pine-primary);
      border-color: var(--pine-primary-border);
      font-weight: 600;
    }

    .nav-btn:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: 1px;
    }

    .nav-badge {
      margin-left: auto;
      font-size: var(--pine-text-xs);
      color: var(--pine-text-muted);
      background: var(--pine-surface-muted);
      padding: 1px 6px;
      border-radius: var(--pine-radius-full);
      font-variant-numeric: tabular-nums;
    }

    .nav-btn.active .nav-badge {
      background: var(--pine-surface);
      color: var(--pine-primary);
    }

    .main {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-5);
      padding-bottom: 56px;
    }

    @media (max-width: 860px) {
      .body {
        grid-template-columns: 1fr;
        gap: 16px;
      }

      .side-nav {
        position: static;
        flex-direction: row;
        flex-wrap: wrap;
        gap: 6px;
        padding-bottom: 12px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .nav-btn {
        width: auto;
        height: 32px;
        padding: 0 12px;
      }
    }
  `;

  private selectNav(id: string): void {
    if (id === this.activeId) return;
    this.dispatchEvent(
      new CustomEvent<{ id: string }>('nav-change', {
        detail: { id },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const hasNav = this.navItems.length > 0;
    return html`
      <pine-page-header
        heading=${this.heading}
        backLabel=${this.backLabel}
        @back=${() => this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }))}
      >
        <slot name="header-meta" slot="meta"></slot>
        <slot name="header-actions" slot="actions"></slot>
      </pine-page-header>

      <div class="body ${hasNav ? '' : 'no-nav'}">
        ${hasNav
          ? html`
              <nav class="side-nav" aria-label="设置分区">
                ${this.navItems.map(
                  (item) => html`
                    <button
                      type="button"
                      class="nav-btn ${item.id === this.activeId ? 'active' : ''}"
                      aria-current=${item.id === this.activeId ? 'page' : 'false'}
                      @click=${() => this.selectNav(item.id)}
                    >
                      ${item.icon ? pineIcon(item.icon, 14) : null}
                      <span>${item.label}</span>
                      ${item.badge ? html`<span class="nav-badge">${item.badge}</span>` : null}
                    </button>
                  `
                )}
              </nav>
            `
          : null}
        <div class="main">
          <slot></slot>
        </div>
      </div>

      <slot name="sticky-bar"></slot>
      <slot name="overlays"></slot>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-layout': PineSettingsLayout;
  }
}
