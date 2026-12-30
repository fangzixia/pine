import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';

/**
 * 统一表单字段容器：
 * 提供标准标签、必填红星、右侧辅助插槽、语义宽度约束（sm/md/lg/full）以及校验错误与帮助提示。
 */
@customElement('pine-form-field')
export class PineFormField extends LitElement {
  /** 字段标签文案 */
  @property({ type: String }) label = '';

  /** 是否必填 */
  @property({ type: Boolean }) required = false;

  /** 帮助说明（有错误时优先展示 error） */
  @property({ type: String }) hint = '';

  /** 校验报错文案 */
  @property({ type: String }) error = '';

  /** 语义宽度档位：sm(200px) / md(420px) / lg(640px) / full(100%) */
  @property({ type: String }) width: 'sm' | 'md' | 'lg' | 'full' = 'full';

  /** 去除底部外边距（由外层 flex/grid gap 控制间距时使用） */
  @property({ type: Boolean }) flush = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
      width: 100%;
    }

    .wrap {
      display: flex;
      flex-direction: column;
      gap: 6px;
      margin-bottom: var(--pine-space-4);
      width: 100%;
    }

    .wrap.flush {
      margin-bottom: 0;
    }

    .wrap.w-sm {
      max-width: var(--pine-field-sm);
    }

    .wrap.w-md {
      max-width: var(--pine-field-md);
    }

    .wrap.w-lg {
      max-width: var(--pine-field-lg);
    }

    .label-row {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      min-height: 20px;
    }

    .label-text {
      display: inline-flex;
      align-items: center;
      gap: 4px;
      font-size: 13px;
      font-weight: 500;
      color: var(--pine-text);
    }

    .req {
      color: var(--pine-danger);
      font-weight: 600;
    }

    .hint {
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
      line-height: 1.45;
    }

    .error {
      font-size: var(--pine-text-sm);
      color: var(--pine-danger);
      line-height: 1.45;
    }
  `;

  override render() {
    return html`
      <div class="wrap w-${this.width} ${this.flush ? 'flush' : ''}">
        ${this.label
          ? html`
              <div class="label-row">
                <span class="label-text">
                  ${this.label}
                  ${this.required ? html`<span class="req" aria-hidden="true">*</span>` : null}
                </span>
                <slot name="extra"></slot>
              </div>
            `
          : null}
        <slot></slot>
        ${this.error
          ? html`<div class="error" role="alert">${this.error}</div>`
          : this.hint
            ? html`<div class="hint">${this.hint}</div>`
            : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-form-field': PineFormField;
  }
}
