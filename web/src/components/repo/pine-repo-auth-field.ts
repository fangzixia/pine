import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineFormStyles,
} from '../../styles/primitives';
import { pineIcon } from '../pine-icons';
import type { RepoAuthType } from './types';

interface AuthOption {
  id: RepoAuthType;
  label: string;
}

const AUTH_OPTIONS: readonly AuthOption[] = [
  { id: 'none', label: '公开仓库' },
  { id: 'token', label: 'Access Token' },
  { id: 'ssh', label: 'SSH Key' },
];

/**
 * 代码仓库访问认证组件：分段切换认证方式，并与合适宽度的凭据输入区紧凑编排。
 */
@customElement('pine-repo-auth-field')
export class PineRepoAuthField extends LitElement {
  /** 当前认证方式 */
  @property({ type: String }) authType: RepoAuthType = 'none';

  /** 当前输入的凭据内容 */
  @property({ type: String }) credential = '';

  /** 编辑模式下是否已保存过凭据（留空表示沿用已存凭据） */
  @property({ type: Boolean }) hasExistingCredential = false;

  /** 是否禁用输入与切换 */
  @property({ type: Boolean }) disabled = false;

  @state() private showToken = false;

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      :host {
        display: block;
      }

      .auth-section {
        display: flex;
        flex-direction: column;
        gap: 10px;
        max-width: 760px;
      }

      .auth-header {
        display: flex;
        align-items: center;
        gap: 8px;
      }

      .auth-panel {
        display: flex;
        flex-direction: column;
        gap: 12px;
        padding: 12px 14px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border-subtle);
      }

      .auth-inline-row {
        display: flex;
        align-items: center;
        gap: 12px;
        flex-wrap: wrap;
      }

      .token-input-group {
        position: relative;
        display: flex;
        align-items: center;
        flex: 1 1 260px;
        min-width: 220px;
        max-width: 380px;
      }

      .token-input-group .input {
        padding-right: 36px;
      }

      .token-eye-btn {
        position: absolute;
        right: 4px;
        top: 50%;
        transform: translateY(-50%);
        width: 28px;
        height: 28px;
        border: none;
        border-radius: 6px;
        background: transparent;
        color: var(--pine-text-muted);
        display: inline-flex;
        align-items: center;
        justify-content: center;
        cursor: pointer;
        transition: background 120ms ease, color 120ms ease;
      }

      .token-eye-btn:hover {
        background: var(--pine-surface-muted);
        color: var(--pine-text);
      }

      .token-eye-btn.active {
        color: var(--pine-primary);
      }

      .ssh-input-wrap {
        width: 100%;
        max-width: 560px;
      }

      .ssh-textarea {
        min-height: 84px;
        font-size: 12.5px;
      }

      .auth-seg {
        flex-shrink: 0;
      }

      @media (max-width: 600px) {
        .auth-seg {
          display: grid;
          grid-template-columns: repeat(3, minmax(0, 1fr));
          width: 100%;
        }

        .auth-seg > button {
          padding: 0 6px;
          font-size: 12px;
          justify-content: center;
        }

        .token-input-group {
          max-width: 100%;
        }
      }
    `,
  ];

  private selectAuthType(next: RepoAuthType): void {
    if (this.disabled || next === this.authType) return;
    this.showToken = false;
    this.dispatchEvent(
      new CustomEvent<{ authType: RepoAuthType }>('auth-type-change', {
        detail: { authType: next },
        bubbles: true,
        composed: true,
      })
    );
  }

  private handleCredentialInput(value: string): void {
    this.dispatchEvent(
      new CustomEvent<{ credential: string }>('credential-change', {
        detail: { credential: value },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const showSavedBadge =
      this.hasExistingCredential && this.authType !== 'none' && !this.credential.trim();

    return html`
      <div class="auth-section">
        <div class="auth-header">
          <span class="field-label">访问认证</span>
          ${showSavedBadge
            ? html`<span class="badge st-ok">${pineIcon('lock', 11)} 已保存凭据</span>`
            : null}
        </div>

        <div class="auth-panel">
          <div class="auth-inline-row">
            <div class="seg auth-seg" role="radiogroup" aria-label="访问认证方式">
              ${AUTH_OPTIONS.map(
                (opt) => html`
                  <button
                    type="button"
                    role="radio"
                    aria-checked=${String(this.authType === opt.id)}
                    class="${this.authType === opt.id ? 'active' : ''}"
                    ?disabled=${this.disabled}
                    @click=${() => this.selectAuthType(opt.id)}
                  >
                    ${opt.label}
                  </button>
                `
              )}
            </div>

            ${this.authType === 'token'
              ? html`
                  <div class="token-input-group">
                    <input
                      class="input mono"
                      type=${this.showToken ? 'text' : 'password'}
                      autocomplete="new-password"
                      ?disabled=${this.disabled}
                      placeholder=${this.hasExistingCredential
                        ? '留空沿用已保存的 Token，或输入新 Token'
                        : '输入 Access Token（如 ghp_...）'}
                      .value=${this.credential}
                      @input=${(e: Event) =>
                        this.handleCredentialInput((e.target as HTMLInputElement).value)}
                    />
                    <button
                      type="button"
                      class="token-eye-btn ${this.showToken ? 'active' : ''}"
                      title=${this.showToken ? '隐藏 Token' : '显示 Token'}
                      aria-label=${this.showToken ? '隐藏 Token' : '显示 Token'}
                      ?disabled=${this.disabled}
                      @click=${() => {
                        this.showToken = !this.showToken;
                      }}
                    >
                      ${pineIcon('eye', 14)}
                    </button>
                  </div>
                `
              : null}
          </div>

          ${this.authType === 'ssh'
            ? html`
                <div class="ssh-input-wrap">
                  <textarea
                    class="textarea mono ssh-textarea"
                    rows="3"
                    ?disabled=${this.disabled}
                    placeholder=${this.hasExistingCredential
                      ? '留空沿用已保存的 SSH 私钥，或粘贴新私钥内容'
                      : '-----BEGIN OPENSSH PRIVATE KEY-----'}
                    .value=${this.credential}
                    @input=${(e: Event) =>
                      this.handleCredentialInput((e.target as HTMLTextAreaElement).value)}
                  ></textarea>
                </div>
              `
            : null}
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-repo-auth-field': PineRepoAuthField;
  }
}
