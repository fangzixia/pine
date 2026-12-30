import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';

/**
 * 统一企业级开关组件：
 * 适用于功能启停、状态开关等布尔切换，具备完整 role="switch" 语义与键盘支持。
 */
@customElement('pine-switch')
export class PineSwitch extends LitElement {
  /** 是否开启 */
  @property({ type: Boolean, reflect: true }) checked = false;

  /** 是否禁用 */
  @property({ type: Boolean, reflect: true }) disabled = false;

  /** 右侧标签文案 */
  @property({ type: String }) label = '';

  /** 辅助说明 */
  @property({ type: String }) hint = '';

  /** 无障碍标签（无 label 时必填） */
  @property({ type: String }) ariaLabel = '';

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: inline-flex;
      align-items: center;
    }

    .wrap {
      display: inline-flex;
      align-items: center;
      gap: 10px;
      cursor: pointer;
      user-select: none;
    }

    .wrap.disabled {
      opacity: 0.55;
      cursor: not-allowed;
    }

    .track {
      position: relative;
      width: 34px;
      height: 20px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-border-strong);
      border: none;
      padding: 0;
      flex-shrink: 0;
      cursor: inherit;
      transition: background var(--pine-dur-fast) var(--pine-ease);
    }

    .track::after {
      content: '';
      position: absolute;
      top: 2px;
      left: 2px;
      width: 16px;
      height: 16px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-on-primary);
      box-shadow: var(--pine-shadow-switch);
      transition: transform var(--pine-dur-fast) var(--pine-ease);
    }

    .track.on {
      background: var(--pine-primary);
    }

    .track.on::after {
      transform: translateX(14px);
    }

    .track:focus-visible {
      outline: 2px solid var(--pine-primary);
      outline-offset: 2px;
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
    return html`
      <span class="wrap ${this.disabled ? 'disabled' : ''}" @click=${this.toggle}>
        <button
          type="button"
          role="switch"
          aria-checked=${String(this.checked)}
          aria-label=${this.ariaLabel || this.label || '开关'}
          class="track ${this.checked ? 'on' : ''}"
          ?disabled=${this.disabled}
          @click=${(e: Event) => {
            e.stopPropagation();
            this.toggle();
          }}
        ></button>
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
    'pine-switch': PineSwitch;
  }
}
