import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';

/**
 * 统一企业级复选框组件：
 * 彻底替代视图中裸写的浏览器原生 <input type="checkbox">，支持勾选、半选与禁用态。
 */
@customElement('pine-checkbox')
export class PineCheckbox extends LitElement {
  /** 是否选中 */
  @property({ type: Boolean, reflect: true }) checked = false;

  /** 半选态（用于表格全选栏） */
  @property({ type: Boolean }) indeterminate = false;

  /** 是否禁用 */
  @property({ type: Boolean, reflect: true }) disabled = false;

  /** 标签文案 */
  @property({ type: String }) label = '';

  /** 辅助说明 */
  @property({ type: String }) hint = '';

  /** 无障碍标签 */
  @property({ type: String }) ariaLabel = '';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: inline-flex;
      align-items: center;
    }

    .wrap {
      display: inline-flex;
      align-items: flex-start;
      gap: 8px;
      cursor: pointer;
      user-select: none;
    }

    .wrap.disabled {
      opacity: 0.55;
      cursor: not-allowed;
    }

    .box {
      display: grid;
      place-items: center;
      width: 16px;
      height: 16px;
      margin-top: 1px;
      border-radius: var(--pine-radius-xs);
      border: 1px solid var(--pine-border-strong);
      background: var(--pine-surface);
      color: var(--pine-on-primary);
      padding: 0;
      flex-shrink: 0;
      cursor: inherit;
      transition:
        background var(--pine-dur-fast) var(--pine-ease),
        border-color var(--pine-dur-fast) var(--pine-ease);
    }

    .wrap:hover:not(.disabled) .box:not(.checked):not(.indeterminate) {
      border-color: var(--pine-primary);
    }

    .box.checked,
    .box.indeterminate {
      background: var(--pine-primary);
      border-color: var(--pine-primary);
    }

    .box:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: 2px;
    }

    .dash {
      width: 8px;
      height: 2px;
      border-radius: 1px;
      background: var(--pine-on-primary);
    }

    .text {
      display: flex;
      flex-direction: column;
      gap: 1px;
    }

    .label {
      font-size: 13px;
      font-weight: 500;
      color: var(--pine-text);
      line-height: 1.35;
    }

    .hint {
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
      line-height: 1.35;
    }
  `;

  private toggle(): void {
    if (this.disabled) return;
    const next = !this.checked;
    this.checked = next;
    this.dispatchEvent(
      new CustomEvent<{ checked: boolean }>('change', {
        detail: { checked: next },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const ariaChecked = this.indeterminate ? 'mixed' : String(this.checked);
    return html`
      <span class="wrap ${this.disabled ? 'disabled' : ''}" @click=${this.toggle}>
        <button
          type="button"
          role="checkbox"
          aria-checked=${ariaChecked}
          aria-label=${this.ariaLabel || this.label || '复选框'}
          class="box ${this.checked ? 'checked' : ''} ${this.indeterminate ? 'indeterminate' : ''}"
          ?disabled=${this.disabled}
          @click=${(e: Event) => {
            e.stopPropagation();
            this.toggle();
          }}
        >
          ${this.indeterminate
            ? html`<span class="dash"></span>`
            : this.checked
              ? pineIcon('check', 11)
              : null}
        </button>
        ${this.label || this.hint
          ? html`
              <span class="text">
                ${this.label ? html`<span class="label">${this.label}</span>` : null}
                ${this.hint ? html`<span class="hint">${this.hint}</span>` : null}
              </span>
            `
          : null}
      </span>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-checkbox': PineCheckbox;
  }
}
