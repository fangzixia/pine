import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineFormStyles,
} from '../../styles/primitives';
import { pineIcon } from '../pine-icons';
import type { RepoProbeStatus, RepoUrlItem } from './types';

/**
 * Git 仓库地址列表编辑器：支持单项目多仓库、主仓库标记、单行连通性探测与增删。
 */
@customElement('pine-repo-url-list')
export class PineRepoUrlList extends LitElement {
  /** 仓库地址条目列表 */
  @property({ attribute: false }) items: RepoUrlItem[] = [{ repo_url: '', is_primary: true }];

  /** 是否正在探测连通性 */
  @property({ type: Boolean }) probing = false;

  /** 是否必填主仓库地址 */
  @property({ type: Boolean }) required = false;

  /** 是否禁用输入与操作 */
  @property({ type: Boolean }) disabled = false;

  /** 最近一次仓库探测结果 */
  @property({ attribute: false }) probeStatus: RepoProbeStatus | null = null;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
      }

      .url-section {
        display: flex;
        flex-direction: column;
        gap: 8px;
        max-width: 760px;
      }

      .url-header {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
      }

      .url-rows {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }

      .url-row {
        display: flex;
        align-items: center;
        gap: 8px;
      }

      .url-input-wrap {
        position: relative;
        display: flex;
        align-items: center;
        flex: 1 1 auto;
        min-width: 0;
      }

      .url-actions {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        flex-shrink: 0;
      }

      .url-input-wrap.has-primary .input {
        padding-right: 68px;
      }

      .primary-tag {
        position: absolute;
        right: 8px;
        pointer-events: none;
      }

      .probe-status {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        font-size: 12px;
        margin-top: 2px;
      }

      .probe-status.ok {
        color: var(--pine-success);
      }

      .probe-status.err {
        color: var(--pine-danger);
      }

      @media (max-width: 600px) {
        .url-row {
          flex-wrap: wrap;
        }

        .url-input-wrap {
          flex: 1 1 100%;
        }

        .url-actions {
          width: 100%;
          justify-content: flex-end;
        }
      }
    `,
  ];

  private emitItems(next: RepoUrlItem[], primaryChanged: boolean): void {
    this.dispatchEvent(
      new CustomEvent<{ items: RepoUrlItem[]; primaryChanged: boolean }>('items-change', {
        detail: { items: next, primaryChanged },
        bubbles: true,
        composed: true,
      })
    );
  }

  private handleInput(index: number, value: string): void {
    const next = this.items.map((item, i) => (i === index ? { ...item, repo_url: value } : item));
    this.emitItems(next, index === 0);
  }

  private handleAdd(): void {
    if (this.disabled) return;
    const next: RepoUrlItem[] = [
      ...this.items,
      { repo_url: '', mount_path: '', is_primary: false },
    ];
    this.emitItems(next, false);
  }

  private handleRemove(index: number): void {
    if (this.disabled || this.items.length <= 1) return;
    const next = this.items
      .filter((_, i) => i !== index)
      .map((item, i) => ({ ...item, is_primary: i === 0 }));
    this.emitItems(next, index === 0);
  }

  private handleProbe(index: number): void {
    if (this.disabled || this.probing) return;
    const url = this.items[index]?.repo_url ?? '';
    this.dispatchEvent(
      new CustomEvent<{ url: string; index: number }>('probe-repo', {
        detail: { url, index },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const list = this.items.length > 0 ? this.items : [{ repo_url: '', is_primary: true }];

    return html`
      <div class="url-section">
        <div class="url-header">
          <label class="field-label">Git 仓库地址 *</label>
          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.disabled}
            @click=${this.handleAdd}
          >
            ${pineIcon('plus', 12)} 添加仓库
          </button>
        </div>

        <div class="url-rows">
          ${list.map(
            (item, idx) => html`
              <div class="url-row">
                <div class="url-input-wrap ${idx === 0 ? 'has-primary' : ''}">
                  <input
                    class="input mono"
                    ?required=${this.required && idx === 0}
                    ?disabled=${this.disabled}
                    placeholder=${idx === 0
                      ? 'https://github.com/org/repo.git'
                      : 'https://github.com/org/repo-api.git'}
                    .value=${item.repo_url}
                    @input=${(e: Event) =>
                      this.handleInput(idx, (e.target as HTMLInputElement).value)}
                  />
                  ${idx === 0
                    ? html`<span class="badge badge-primary primary-tag">主仓库</span>`
                    : null}
                </div>

                <div class="url-actions">
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${this.disabled || this.probing || !item.repo_url.trim()}
                    @click=${() => this.handleProbe(idx)}
                  >
                    ${pineIcon('refresh', 13)} 探测
                  </button>

                  ${list.length > 1
                    ? html`
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          ?disabled=${this.disabled}
                          @click=${() => this.handleRemove(idx)}
                        >
                          移除
                        </button>
                      `
                    : null}
                </div>
              </div>
            `
          )}
        </div>

        ${this.probeStatus?.tested
          ? html`
              <div class="probe-status ${this.probeStatus.ok ? 'ok' : 'err'}">
                ${pineIcon(this.probeStatus.ok ? 'check' : 'warn', 13)}
                <span>${this.probeStatus.msg}</span>
              </div>
            `
          : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-url-list': PineRepoUrlList;
  }
}
