import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { mxBaseStyles, mxFormStyles } from '../../styles/primitives';
import { mxIcon, type MxIconName } from '../mx-icons';
import type { RepoProvider } from './types';

interface ProviderOption {
  id: RepoProvider;
  label: string;
  icon: MxIconName;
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
@customElement('mx-repo-provider-picker')
export class MxRepoProviderPicker extends LitElement {
  /** 当前选中的托管平台 */
  @property({ type: String }) value: RepoProvider = 'github';

  /** 是否禁用切换 */
  @property({ type: Boolean }) disabled = false;

  static override styles = [
    mxBaseStyles,
    mxFormStyles,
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
        border-radius: var(--mx-radius-md);
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        color: var(--mx-text-secondary);
        font-family: var(--mx-font-sans);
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
        border-color: var(--mx-border-strong);
        background: var(--mx-surface-subtle);
        color: var(--mx-text);
      }

      .provider-btn.selected {
        border-color: var(--mx-primary);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
        box-shadow: 0 0 0 1px var(--mx-primary-border);
      }

      .provider-btn:disabled {
        opacity: 0.55;
        cursor: not-allowed;
      }

      .provider-icon {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        color: var(--mx-text-secondary);
      }

      .provider-btn.selected .provider-icon {
        color: var(--mx-primary);
      }

      .provider-check {
        display: inline-flex;
        align-items: center;
        margin-left: auto;
        color: var(--mx-primary);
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
                <span class="provider-icon">${mxIcon(opt.icon, 16)}</span>
                <span>${opt.label}</span>
                ${selected ? html`<span class="provider-check">${mxIcon('check', 13)}</span>` : null}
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
    'mx-repo-provider-picker': MxRepoProviderPicker;
  }
}
