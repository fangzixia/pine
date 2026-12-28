import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles, pineCardStyles } from '../../styles/primitives';
import { pineIcon, type PineIconName } from '../pine-icons';
import './pine-repo-provider-picker';
import './pine-repo-url-list';
import './pine-repo-auth-field';
import './pine-repo-branch-picker';
import type { RepoAuthType, RepoProbeStatus, RepoProvider, RepoUrlItem } from './types';

/**
 * 代码仓库配置卡片组件（组合组件）：
 * 由「代码托管平台选择器」「Git 仓库地址列表」「访问认证字段」「默认分支选择器」四个独立子组件组合而成，
 * 严格遵循「平台 → 仓库地址 → 访问认证 → 默认分支」的依赖顺序，不直接调用 API。
 */
@customElement('pine-repo-card')
export class PineRepoCard extends LitElement {
  /** 卡片标题 */
  @property({ type: String }) heading = '代码仓库';

  /** 可选步骤序号（设置时在标题左侧显示编号圆标） */
  @property({ type: Number }) stepNumber = 0;

  /** 未设置 stepNumber 时显示的标题图标 */
  @property({ type: String }) icon: PineIconName = 'git';

  /** 代码托管平台 */
  @property({ type: String }) provider: RepoProvider = 'github';

  /** Git 仓库地址列表 */
  @property({ attribute: false }) items: RepoUrlItem[] = [{ repo_url: '', is_primary: true }];

  /** 访问认证方式 */
  @property({ type: String }) authType: RepoAuthType = 'none';

  /** 认证凭据输入值 */
  @property({ type: String }) credential = '';

  /** 是否已存在已保存的认证凭据（编辑场景） */
  @property({ type: Boolean }) hasExistingCredential = false;

  /** 默认分支 */
  @property({ type: String }) defaultBranch = '';

  /** 已拉取的远端分支列表 */
  @property({ attribute: false }) remoteBranches: string[] = [];

  /** 远端识别到的默认分支 */
  @property({ type: String }) detectedDefaultBranch = '';

  /** 是否已成功拉取分支 */
  @property({ type: Boolean }) branchesLoaded = false;

  /** 是否正在拉取分支 */
  @property({ type: Boolean }) fetchingBranches = false;

  /** 是否正在探测仓库连通性 */
  @property({ type: Boolean }) probing = false;

  /** 拉取分支错误信息 */
  @property({ type: String }) branchError = '';

  /** 仓库探测结果提示 */
  @property({ attribute: false }) probeStatus: RepoProbeStatus | null = null;

  /** 是否启用主仓库地址必填校验 */
  @property({ type: Boolean }) required = false;

  /** 是否整体禁用表单项 */
  @property({ type: Boolean }) disabled = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    css`
      :host {
        display: block;
      }

      .repo-card-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        padding: 14px 20px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .repo-card-title-wrap {
        display: flex;
        align-items: center;
        gap: 10px;
      }

      .step-badge {
        width: 24px;
        height: 24px;
        border-radius: 9999px;
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-size: 12px;
        font-weight: 700;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        flex-shrink: 0;
      }

      .repo-card-title {
        margin: 0;
        font-size: 15px;
        font-weight: 600;
        color: var(--pine-text);
        line-height: 1.35;
      }

      .repo-card-actions {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }

      .repo-card-body {
        padding: 20px;
        display: flex;
        flex-direction: column;
        gap: 18px;
      }

      .repo-divider {
        height: 1px;
        background: var(--pine-border-subtle);
        margin: 2px 0;
      }
    `,
  ];

  override render() {
    const primaryUrl = this.items[0]?.repo_url?.trim() ?? '';

    return html`
      <section class="card">
        <div class="repo-card-head">
          <div class="repo-card-title-wrap">
            ${this.stepNumber > 0
              ? html`<span class="step-badge tnum">${this.stepNumber}</span>`
              : html`<span class="tile tile-sm tile-zinc">${pineIcon(this.icon, 15)}</span>`}
            <h2 class="repo-card-title">${this.heading}</h2>
          </div>
          <div class="repo-card-actions">
            <slot name="header-actions"></slot>
          </div>
        </div>

        <div class="repo-card-body">
          <pine-repo-provider-picker
            .value=${this.provider}
            ?disabled=${this.disabled}
          ></pine-repo-provider-picker>

          <pine-repo-url-list
            .items=${this.items}
            ?probing=${this.probing}
            ?required=${this.required}
            ?disabled=${this.disabled}
            .probeStatus=${this.probeStatus}
          ></pine-repo-url-list>

          <pine-repo-auth-field
            .authType=${this.authType}
            .credential=${this.credential}
            ?hasExistingCredential=${this.hasExistingCredential}
            ?disabled=${this.disabled}
          ></pine-repo-auth-field>

          <div class="repo-divider"></div>

          <pine-repo-branch-picker
            .value=${this.defaultBranch}
            .branches=${this.remoteBranches}
            .detectedDefaultBranch=${this.detectedDefaultBranch}
            ?loaded=${this.branchesLoaded}
            ?loading=${this.fetchingBranches}
            .error=${this.branchError}
            ?canFetch=${Boolean(primaryUrl)}
            ?disabled=${this.disabled}
          ></pine-repo-branch-picker>

          <slot name="extra"></slot>
        </div>
      </section>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-card': PineRepoCard;
  }
}
