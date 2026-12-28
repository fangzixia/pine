import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles, pineFormStyles } from '../../styles/primitives';
import { pineIcon, type PineIconName } from '../pine-icons';
import type { RepoProvider } from './types';

interface ProviderOption {
  id: RepoProvider;
  label: string;
  icon: PineIconName;
}

const PROVIDER_OPTIONS: readonly ProviderOption[] = [
  { id: 'github', label: 'GitHub', icon: 'brand-github' },
  { id: 'gitlab', label: 'GitLab', icon: 'brand-gitlab' },
  { id: 'gitee', label: 'Gitee', icon: 'brand-gitee' },
  { id: 'gitea', label: 'Gitea', icon: 'server' },
];

/**
 * 代码托管平台选择器：紧凑横向四选项，带品牌图标与选中反馈。
 */
@customElement('pine-repo-provider-picker')
export class PineRepoProviderPicker extends LitElement {
  /** 当前选中的托管平台 */
  @property({ type: String }) value: RepoProvider = 'github';

  /** 是否禁用切换 */
  @property({ type: Boolean }) disabled = false;

  static override styles = [
    pineBaseStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
      }

      .field-group {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }

      .provider-list {
        display: flex;
        flex-wrap: wrap;
        gap: 8px;
      }

      .provider-btn {
        position: relative;
        display: inline-flex;
        align-items: center;
        gap: 8px;
        height: 38px;
        min-width: 112px;
        padding: 0 14px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        color: var(--pine-text-secondary);
        font-family: var(--pine-font-sans);
        font-size: 13px;
        font-weight: 500;
        cursor: pointer;
        transition:
          border-color 140ms ease,
          background 140ms ease,
          color 140ms ease,
          box-shadow 140ms ease;
      }

      .provider-btn:hover:not(:disabled) {
        border-color: var(--pine-border-strong);
        background: var(--pine-surface-subtle);
        color: var(--pine-text);
      }

      .provider-btn.selected {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 600;
        box-shadow: 0 0 0 1px var(--pine-primary-border);
      }

      .provider-btn:disabled {
        opacity: 0.55;
        cursor: not-allowed;
      }

      .provider-icon {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        color: var(--pine-text-secondary);
      }

      .provider-btn.selected .provider-icon {
        color: var(--pine-primary);
      }

      .provider-check {
        display: inline-flex;
        align-items: center;
        margin-left: auto;
        color: var(--pine-primary);
      }

      @media (max-width: 560px) {
        .provider-list {
          display: grid;
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }

        .provider-btn {
          min-width: 0;
        }
      }
    `,
  ];

  private selectProvider(id: RepoProvider): void {
    if (this.disabled || id === this.value) return;
    this.dispatchEvent(
      new CustomEvent<{ value: RepoProvider }>('provider-change', {
        detail: { value: id },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    return html`
      <div class="field-group">
        <span class="field-label">代码托管平台</span>
        <div class="provider-list" role="radiogroup" aria-label="代码托管平台">
          ${PROVIDER_OPTIONS.map((opt) => {
            const selected = this.value === opt.id;
            return html`
              <button
                type="button"
                role="radio"
                aria-checked=${String(selected)}
                class="provider-btn ${selected ? 'selected' : ''}"
                ?disabled=${this.disabled}
                @click=${() => this.selectProvider(opt.id)}
              >
                <span class="provider-icon">${pineIcon(opt.icon, 16)}</span>
                <span>${opt.label}</span>
                ${selected ? html`<span class="provider-check">${pineIcon('check', 13)}</span>` : null}
              </button>
            `;
          })}
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-provider-picker': PineRepoProviderPicker;
  }
}
