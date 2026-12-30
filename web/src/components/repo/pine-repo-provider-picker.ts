import { LitElement, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import '../ui/pine-form-field';
import '../ui/pine-option-group';
import type { PineOptionItem } from '../ui/pine-option-group';
import type { RepoProvider } from './types';

const PROVIDER_OPTIONS: readonly PineOptionItem[] = [
  { value: 'github', label: 'GitHub', icon: 'brand-github' },
  { value: 'gitlab', label: 'GitLab', icon: 'brand-gitlab' },
  { value: 'gitee', label: 'Gitee', icon: 'brand-gitee' },
  { value: 'gitea', label: 'Gitea', icon: 'server' },
];

/**
 * 代码托管平台选择器：复用统一 <pine-option-group size="sm"> 紧凑横向选项块。
 */
@customElement('pine-repo-provider-picker')
export class PineRepoProviderPicker extends LitElement {
  /** 当前选中的托管平台 */
  @property({ type: String }) value: RepoProvider = 'github';

  /** 是否禁用切换 */
  @property({ type: Boolean }) disabled = false;

  override render() {
    return html`
      <pine-form-field label="代码托管平台" flush>
        <pine-option-group
          size="sm"
          ariaLabel="代码托管平台"
          .options=${PROVIDER_OPTIONS}
          .value=${this.value}
          ?disabled=${this.disabled}
          @change=${(e: CustomEvent<{ value: string }>) => {
            this.dispatchEvent(
              new CustomEvent<{ value: RepoProvider }>('provider-change', {
                detail: { value: e.detail.value as RepoProvider },
                bubbles: true,
                composed: true,
              })
            );
          }}
        ></pine-option-group>
      </pine-form-field>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-provider-picker': PineRepoProviderPicker;
  }
}
