import { LitElement, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type CursorEngineStatus,
  type OrgSettingsMap,
} from '../../api/client';
import { appState } from '../../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../../styles/primitives';
import { pineIcon } from '../../components/pine-icons';
import '../../components/ui';
import type { PineSegmentedOption } from '../../components/ui';
import {
  enginePanelSharedStyles,
  renderEngineModelSelect,
  renderEngineVersionBadge,
  renderInstallCLIButton,
  renderModelsSourceBadge,
} from './engine-panel-shared';

const XAI_CONSOLE_URL = 'https://console.x.ai';
const CURSOR_DASHBOARD_URL = 'https://cursor.com/dashboard?tab=integrations';

const GROK_EFFORT_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '', label: '默认' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
  { value: 'xhigh', label: '极高' },
];

/**
 * Grok Build（原 Cursor）统一 CLI 系统引擎配置子面板：
 * 提供 xAI Console / Cursor API Key 获取引导、加密托管、思考深度与 CLI 安装/升级。
 */
@customElement('pine-engine-cursor-panel')
export class PineEngineCursorPanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** Grok Build 实时就绪状态 */
  @property({ attribute: false }) status: CursorEngineStatus | null = null;
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 是否正在解绑凭据 */
  @property({ type: Boolean }) deleting = false;
  /** 是否正在安装或升级 CLI */
  @property({ type: Boolean }) installing = false;

  @state() private credText = '';
  @state() private saving = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    enginePanelSharedStyles,
  ];

  private get model(): string {
    return String(this.draftSettings['cursor_model'] ?? this.status?.model ?? '');
  }

  private get effort(): string {
    return String(this.draftSettings['cursor_reasoning_effort'] ?? this.status?.reasoning_effort ?? '');
  }

  private emitPatch(patch: OrgSettingsMap): void {
    this.dispatchEvent(new CustomEvent<OrgSettingsMap>('draft-patch', { detail: patch, bubbles: true, composed: true }));
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(new CustomEvent<AIEnginesStatus>('engines-status-change', { detail: status, bubbles: true, composed: true }));
  }

  private async saveCreds(): Promise<void> {
    if (!this.canManage) return;
    if (!this.credText.trim()) {
      appState.showToast('请先填写 Grok Build API Key', 'warning');
      return;
    }
    this.saving = true;
    try {
      const next = await api.saveCursorEngineCredentials({
        auth_mode: 'api_key',
        credentials: this.credText.trim(),
        model: this.model.trim(),
        activate: false,
      });
      this.credText = '';
      this.emitStatus(next);
      appState.showToast('Grok Build 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  override render() {
    const st = this.status;

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">Grok Build 系统引擎</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '凭据已就绪' : '待配置凭据'}
            </span>
            ${renderEngineVersionBadge(st?.installed, st?.cli_version, st?.version_checked_at)}
          </div>
          <div class="row-gap">
            ${renderInstallCLIButton({
              installed: st?.installed,
              canManage: this.canManage,
              installing: this.installing,
              onClick: () =>
                this.dispatchEvent(new CustomEvent('install-cli', { detail: 'cursor', bubbles: true, composed: true })),
            })}
            ${st?.ready
              ? html`
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${!this.canManage || this.deleting}
                    @click=${() =>
                      this.dispatchEvent(new CustomEvent('delete-credentials', { detail: 'cursor', bubbles: true, composed: true }))}
                  >
                    解绑凭据
                  </button>
                `
              : null}
          </div>
        </div>

        ${st?.ready
          ? html`
              <pine-alert tone="success" compact>
                已绑定 <strong>Grok Build API Key</strong>
                ${st.model ? html` · 模型 <code class="mono">${st.model}</code>` : null}
              </pine-alert>
            `
          : null}

        <div class="setup-guide">
          <div class="setup-guide-steps">
            <span class="setup-guide-title">获取 Grok Build API Key</span>
            <span>1. 推荐前往 <strong>xAI Console</strong> 创建 <code class="mono">xai-...</code> API Key（也兼容原 Cursor Dashboard 的 <code class="mono">key_...</code> 密钥）</span>
            <span>2. 保存后系统将自动通过统一 <code class="mono">grok</code> CLI 同步当前账号可用模型（含 Grok / Composer 等）</span>
          </div>
          <div class="row-gap">
            <a
              class="btn btn-outline btn-sm"
              href=${XAI_CONSOLE_URL}
              target="_blank"
              rel="noopener noreferrer"
            >
              ${pineIcon('external', 13)} 打开 xAI Console
            </a>
            <a
              class="btn btn-ghost btn-sm"
              href=${CURSOR_DASHBOARD_URL}
              target="_blank"
              rel="noopener noreferrer"
            >
              ${pineIcon('external', 12)} Cursor 控制台
            </a>
          </div>
        </div>

        <div style="display:flex;flex-direction:column;gap:12px;">
          <div class="grid-2" style="gap:12px;">
            <pine-form-field label="指定模型" flush>
              ${renderModelsSourceBadge(st?.models_source)}
              ${renderEngineModelSelect({
                value: this.model,
                options: st?.available_models ?? [],
                defaultLabel: '默认（由 Grok Build 自动选择）',
                disabled: !this.canManage,
                onChange: (nextModel) => this.emitPatch({ cursor_model: nextModel }),
              })}
            </pine-form-field>

            <pine-form-field label="思考深度" flush>
              <pine-segmented
                ariaLabel="Grok Build 思考深度"
                .options=${GROK_EFFORT_OPTIONS}
                .value=${this.effort}
                ?disabled=${!this.canManage}
                @change=${(e: CustomEvent<{ value: string }>) =>
                  this.emitPatch({ cursor_reasoning_effort: e.detail.value })}
              ></pine-segmented>
            </pine-form-field>
          </div>

          <pine-form-field label="Grok Build API Key（XAI_API_KEY / CURSOR_API_KEY）" flush>
            <input
              class="input mono"
              type="password"
              placeholder="xai-... 或 key_..."
              ?disabled=${!this.canManage}
              .value=${this.credText}
              @input=${(e: Event) => {
                this.credText = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
        </div>

        <div class="row-between">
          <span class="muted" style="font-size:12px;">
            凭据经 AES-256-GCM 加密存库并自动按前缀注入 <code class="mono">XAI_API_KEY</code> / <code class="mono">CURSOR_API_KEY</code>；只读阶段启用 <code class="mono">--permission-mode plan</code>。
          </span>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            ?disabled=${!this.canManage || this.saving || !this.credText.trim()}
            @click=${this.saveCreds}
          >
            ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '加密保存 API Key'}
          </button>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-engine-cursor-panel': PineEngineCursorPanel;
  }
}
