import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineFormStyles,
} from '../../styles/primitives';
import { pineIcon } from '../pine-icons';

/**
 * 默认分支选择组件：位于仓库地址与访问认证之后，支持按当前地址与凭据实时拉取远端分支。
 */
@customElement('pine-repo-branch-picker')
export class PineRepoBranchPicker extends LitElement {
  /** 当前选中的默认分支 */
  @property({ type: String }) value = '';

  /** 远端已拉取的分支列表 */
  @property({ attribute: false }) branches: string[] = [];

  /** 远端自动识别出的仓库默认分支 */
  @property({ type: String }) detectedDefaultBranch = '';

  /** 是否已成功拉取过分支列表 */
  @property({ type: Boolean }) loaded = false;

  /** 是否正在拉取分支 */
  @property({ type: Boolean }) loading = false;

  /** 拉取分支时的错误信息 */
  @property({ type: String }) error = '';

  /** 当前是否具备拉取条件（例如主仓库地址已填写） */
  @property({ type: Boolean }) canFetch = false;

  /** 是否禁用控件 */
  @property({ type: Boolean }) disabled = false;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
      }

      .branch-section {
        display: flex;
        flex-direction: column;
        gap: 8px;
        max-width: 760px;
      }

      .branch-header {
        display: flex;
        align-items: center;
        gap: 8px;
      }

      .branch-row {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }

      .branch-select {
        flex: 1 1 240px;
        max-width: 340px;
      }

      .branch-feedback {
        font-size: 12px;
        display: inline-flex;
        align-items: center;
        gap: 5px;
      }

      .branch-feedback.err {
        color: var(--pine-danger);
      }

      .branch-feedback.warn {
        color: var(--pine-warning);
      }

      @media (max-width: 560px) {
        .branch-select {
          max-width: 100%;
        }
      }
    `,
  ];

  private handleChange(e: Event): void {
    const branch = (e.target as HTMLSelectElement).value;
    this.dispatchEvent(
      new CustomEvent<{ branch: string }>('branch-change', {
        detail: { branch },
        bubbles: true,
        composed: true,
      })
    );
  }

  private handleFetch(): void {
    if (this.disabled || this.loading || !this.canFetch) return;
    this.dispatchEvent(
      new CustomEvent<void>('fetch-branches', {
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const selectDisabled =
      this.disabled || this.loading || (!this.loaded && !this.value);
    const missingAutoDefault =
      this.loaded && this.branches.length > 0 && !this.detectedDefaultBranch && !this.value;

    return html`
      <div class="branch-section">
        <div class="branch-header">
          <label class="field-label">默认分支</label>
          ${this.loaded && this.branches.length > 0
            ? html`<span class="badge st-neutral tnum">${this.branches.length} 个分支</span>`
            : null}
        </div>

        <div class="branch-row">
          <select
            class="select mono branch-select"
            ?disabled=${selectDisabled}
            .value=${this.value}
            @change=${this.handleChange}
          >
            ${this.loading
              ? html`<option value=${this.value}>正在获取仓库分支...</option>`
              : this.loaded && this.branches.length > 0
                ? html`
                    ${!this.value ? html`<option value="">请选择默认分支</option>` : null}
                    ${this.branches.map(
                      (b) => html`
                        <option value=${b} ?selected=${this.value === b}>
                          ${b === this.detectedDefaultBranch ? `${b}（仓库默认）` : b}
                        </option>
                      `
                    )}
                  `
                : this.loaded && this.branches.length === 0
                  ? html`
                      <option value="main" ?selected=${!this.value || this.value === 'main'}>
                        main（空仓库初始化默认）
                      </option>
                      <option value="master" ?selected=${this.value === 'master'}>master</option>
                    `
                  : this.value
                    ? html`<option value=${this.value} selected>${this.value}</option>`
                    : html`<option value="">完成仓库地址与认证后获取分支</option>`}
          </select>

          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.disabled || this.loading || !this.canFetch}
            @click=${this.handleFetch}
          >
            ${pineIcon('refresh', 13)} ${this.loading ? '获取中...' : '获取分支'}
          </button>
        </div>

        ${this.error
          ? html`
              <div class="branch-feedback err">
                ${pineIcon('warn', 13)}
                <span>${this.error}</span>
              </div>
            `
          : missingAutoDefault
            ? html`
                <div class="branch-feedback warn">
                  ${pineIcon('warn', 13)}
                  <span>未检测到仓库默认分支，请从下拉列表选取</span>
                </div>
              `
            : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-branch-picker': PineRepoBranchPicker;
  }
}
