import { LitElement, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type AntigravityAuthMode,
  type AntigravityEngineStatus,
  type AntigravityGCPLocation,
  type AntigravityOAuthStartResponse,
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
  copyToClipboard,
  enginePanelSharedStyles,
  readUploadedCredentialFile,
  renderEngineModelSelect,
  renderEngineVersionBadge,
  renderInstallCLIButton,
  renderModelsSourceBadge,
} from './engine-panel-shared';

const ANTIGRAVITY_AUTH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'oauth_bundle', label: 'Google 订阅授权' },
  { value: 'adc', label: 'Google Cloud ADC' },
  { value: 'api_key', label: 'Gemini API Key' },
];

const ANTIGRAVITY_GCP_LOCATION_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'global', label: 'Global（全球）' },
  { value: 'us', label: 'US（美国）' },
  { value: 'eu', label: 'EU（欧洲）' },
];

const ANTIGRAVITY_EFFORT_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '', label: '默认' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
  { value: 'max', label: '极高' },
];

/**
 * Google Antigravity 系统引擎配置子面板：支持无头 OAuth 订阅授权、凭据包导入、Google Cloud ADC 与 Gemini API Key。
 */
@customElement('pine-engine-antigravity-panel')
export class PineEngineAntigravityPanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** Antigravity 实时就绪状态 */
  @property({ attribute: false }) status: AntigravityEngineStatus | null = null;
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 是否正在解绑凭据 */
  @property({ type: Boolean }) deleting = false;
  /** 是否正在安装或升级 CLI */
  @property({ type: Boolean }) installing = false;

  @state() private credText = '';
  @state() private saving = false;
  @state() private oauthStarting = false;
  @state() private oauthCompleting = false;
  @state() private oauthSession: AntigravityOAuthStartResponse | null = null;
  @state() private oauthCode = '';
  @state() private oauthError = '';

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    enginePanelSharedStyles,
  ];

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    if (this.oauthSession) {
      const sid = this.oauthSession.session_id;
      this.oauthSession = null;
      void api.cancelAntigravityOAuth(sid).catch(() => {});
    }
  }

  private get authMode(): AntigravityAuthMode {
    const raw = String(this.draftSettings['antigravity_auth_mode'] ?? this.status?.auth_mode ?? 'oauth_bundle');
    if (raw === 'adc' || raw === 'api_key') return raw;
    return 'oauth_bundle';
  }

  private get model(): string {
    return String(this.draftSettings['antigravity_model'] ?? this.status?.model ?? '');
  }

  private get effort(): string {
    return String(this.draftSettings['antigravity_reasoning_effort'] ?? this.status?.reasoning_effort ?? '');
  }

  private get gcpProject(): string {
    return String(this.draftSettings['antigravity_gcp_project'] ?? this.status?.gcp_project ?? '');
  }

  private get gcpLocation(): AntigravityGCPLocation {
    const raw = String(this.draftSettings['antigravity_gcp_location'] ?? this.status?.gcp_location ?? 'global');
    if (raw === 'us' || raw === 'eu') return raw;
    return 'global';
  }

  private emitPatch(patch: OrgSettingsMap): void {
    this.dispatchEvent(new CustomEvent<OrgSettingsMap>('draft-patch', { detail: patch, bubbles: true, composed: true }));
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(new CustomEvent<AIEnginesStatus>('engines-status-change', { detail: status, bubbles: true, composed: true }));
  }

  private async startOAuthFlow(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权配置系统 AI 引擎', 'warning');
      return;
    }
    this.oauthStarting = true;
    this.oauthError = '';
    this.oauthCode = '';
    try {
      this.oauthSession = await api.startAntigravityOAuth();
    } catch (err) {
      this.oauthError = err instanceof ApiClientError ? err.message : '启动 Google 订阅授权失败';
    } finally {
      this.oauthStarting = false;
    }
  }

  private async completeOAuthFlow(): Promise<void> {
    if (!this.canManage || !this.oauthSession) return;
    const code = this.oauthCode.trim();
    if (!code) {
      appState.showToast('请先粘贴浏览器返回的授权码或回调 URL', 'warning');
      return;
    }
    this.oauthCompleting = true;
    this.oauthError = '';
    try {
      const next = await api.completeAntigravityOAuth({
        session_id: this.oauthSession.session_id,
        code,
        model: this.model.trim(),
        activate: false,
      });
      this.oauthSession = null;
      this.oauthCode = '';
      this.emitStatus(next);
      appState.showToast('Google Antigravity 订阅授权成功并已加密托管', 'success');
    } catch (err) {
      this.oauthSession = null;
      this.oauthCode = '';
      this.oauthError = err instanceof ApiClientError ? err.message : '完成订阅授权失败';
    } finally {
      this.oauthCompleting = false;
    }
  }

  private async cancelOAuthFlow(): Promise<void> {
    const sid = this.oauthSession?.session_id ?? '';
    this.oauthSession = null;
    this.oauthCode = '';
    this.oauthError = '';
    if (sid) {
      await api.cancelAntigravityOAuth(sid).catch(() => {});
    }
  }

  private async saveCreds(): Promise<void> {
    if (!this.canManage) return;
    if (!this.credText.trim()) {
      appState.showToast('请先粘贴或上传凭据内容', 'warning');
      return;
    }
    this.saving = true;
    try {
      const next = await api.saveAntigravityEngineCredentials({
        auth_mode: this.authMode,
        credentials: this.credText.trim(),
        model: this.model.trim(),
        ...(this.authMode === 'adc'
          ? {
              gcp_project: this.gcpProject.trim(),
              gcp_location: this.gcpLocation,
            }
          : {}),
        activate: false,
      });
      this.credText = '';
      this.emitStatus(next);
      appState.showToast('Google Antigravity 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private async pickFile(e: Event, asBase64Archive: boolean): Promise<void> {
    const picked = await readUploadedCredentialFile(e, asBase64Archive);
    if (picked) {
      this.credText = picked.content;
      appState.showToast(`已载入文件 ${picked.name}`, 'info');
    }
  }

  override render() {
    const st = this.status;
    const mode = this.authMode;

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">Google Antigravity 系统引擎</span>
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
                this.dispatchEvent(new CustomEvent('install-cli', { detail: 'antigravity', bubbles: true, composed: true })),
            })}
            ${st?.ready && st.source !== 'reused_gemini_provider'
              ? html`
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${!this.canManage || this.deleting}
                    @click=${() =>
                      this.dispatchEvent(new CustomEvent('delete-credentials', { detail: 'antigravity', bubbles: true, composed: true }))}
                  >
                    解绑凭据
                  </button>
                `
              : null}
          </div>
        </div>

        <div style="display:flex;flex-direction:column;gap:12px;">
          <pine-form-field label="凭据接入方式" flush>
            <pine-segmented
              ariaLabel="Antigravity 认证方式"
              .options=${ANTIGRAVITY_AUTH_OPTIONS}
              .value=${mode}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) =>
                this.emitPatch({ antigravity_auth_mode: e.detail.value })}
            ></pine-segmented>
          </pine-form-field>

          <div class="grid-2" style="gap:12px;">
            <pine-form-field label="指定模型" flush>
              ${renderModelsSourceBadge(st?.models_source)}
              ${renderEngineModelSelect({
                value: this.model,
                options: st?.available_models ?? [],
                defaultLabel: '默认（由 Antigravity 自动选择）',
                disabled: !this.canManage,
                onChange: (nextModel) => this.emitPatch({ antigravity_model: nextModel }),
              })}
            </pine-form-field>

            <pine-form-field label="思考深度" flush>
              <pine-segmented
                ariaLabel="Antigravity 思考深度"
                .options=${ANTIGRAVITY_EFFORT_OPTIONS}
                .value=${this.effort}
                ?disabled=${!this.canManage}
                @change=${(e: CustomEvent<{ value: string }>) =>
                  this.emitPatch({ antigravity_reasoning_effort: e.detail.value })}
              ></pine-segmented>
            </pine-form-field>
          </div>
        </div>

        ${mode === 'oauth_bundle'
          ? html`
              ${this.oauthError ? html`<pine-alert tone="danger" compact>${this.oauthError}</pine-alert>` : null}

              ${this.oauthSession
                ? html`
                    <div class="device-code-card">
                      <div class="row-between">
                        <span style="font-weight:600;font-size:13px;">步骤 1：打开官方 Google 授权页完成登录</span>
                        <div class="row-gap">
                          <a
                            class="btn btn-primary btn-sm"
                            href=${this.oauthSession.auth_url}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            ${pineIcon('external', 13)} 打开 Google 授权页
                          </a>
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            @click=${() => copyToClipboard(this.oauthSession?.auth_url ?? '', '授权链接')}
                          >
                            ${pineIcon('copy', 12)} 复制链接
                          </button>
                        </div>
                      </div>

                      <pine-form-field label="步骤 2：粘贴授权码或完整回调 URL" flush>
                        <input
                          class="input mono"
                          placeholder="粘贴授权码或 https://antigravity.google/oauth-callback?code=..."
                          ?disabled=${this.oauthCompleting}
                          .value=${this.oauthCode}
                          @input=${(e: Event) => {
                            this.oauthCode = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </pine-form-field>

                      <div class="row-between">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          ?disabled=${this.oauthCompleting}
                          @click=${this.cancelOAuthFlow}
                        >
                          取消
                        </button>
                        <button
                          type="button"
                          class="btn btn-primary btn-sm"
                          ?disabled=${this.oauthCompleting || !this.oauthCode.trim()}
                          @click=${this.completeOAuthFlow}
                        >
                          ${pineIcon('lock', 13)} ${this.oauthCompleting ? '校验并加密保存中...' : '完成绑定'}
                        </button>
                      </div>
                    </div>
                  `
                : html`
                    <div class="row-between">
                      <span class="muted" style="font-size:12px;">
                        加密存库后由组织下所有项目共用，各项目拥有独立持久化实例卷
                      </span>
                      <button
                        type="button"
                        class="btn btn-primary btn-sm"
                        ?disabled=${!this.canManage || this.oauthStarting}
                        @click=${this.startOAuthFlow}
                      >
                        ${pineIcon('sparkles', 13)}
                        ${this.oauthStarting ? '正在准备无头授权环境...' : st?.ready ? '重新授权 Google 订阅' : '开始 Google 订阅授权'}
                      </button>
                    </div>
                  `}

              <details class="manual-fold">
                <summary>手动导入已导出的订阅凭据包（Base64 / .tar.gz / JSON）</summary>
                <div class="manual-fold-body">
                  <div class="file-row">
                    <span class="muted" style="font-size:12px;">粘贴 Base64 凭据包或选择本地文件：</span>
                    <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                      选择文件
                      <input
                        type="file"
                        accept=".gz,.tgz,.json,.txt"
                        style="display:none;"
                        ?disabled=${!this.canManage}
                        @change=${(e: Event) => this.pickFile(e, true)}
                      />
                    </label>
                  </div>
                  <textarea
                    class="textarea mono"
                    rows="3"
                    placeholder="粘贴 Base64 凭据包或 OAuth JSON..."
                    ?disabled=${!this.canManage}
                    .value=${this.credText}
                    @input=${(e: Event) => {
                      this.credText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                  <div style="display:flex;justify-content:flex-end;">
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${!this.canManage || this.saving || !this.credText.trim()}
                      @click=${this.saveCreds}
                    >
                      ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '保存导入的凭据包'}
                    </button>
                  </div>
                </div>
              </details>
            `
          : null}

        ${mode === 'adc'
          ? html`
              ${st?.ready && st.auth_mode === 'adc'
                ? html`
                    <pine-alert tone="success" compact>
                      已绑定
                      <strong>${st.adc_type === 'service_account' ? 'Service Account' : st.adc_type || 'ADC'}</strong>
                      ${st.adc_account ? html`（<code class="mono">${st.adc_account}</code>）` : null}
                      ${st.gcp_project ? html` · 项目 <code class="mono">${st.gcp_project}</code>` : null}
                      · 区域 <code class="mono">${st.gcp_location || 'global'}</code>
                    </pine-alert>
                  `
                : null}

              <div class="grid-2" style="gap:12px;">
                <pine-form-field label="Google Cloud Project ID" flush>
                  <input
                    class="input mono"
                    placeholder="留空自动读取 JSON 中的 project_id"
                    ?disabled=${!this.canManage}
                    .value=${this.gcpProject}
                    @input=${(e: Event) =>
                      this.emitPatch({ antigravity_gcp_project: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>

                <pine-form-field label="Vertex AI 端点区域" flush>
                  <pine-segmented
                    ariaLabel="Vertex AI 端点区域"
                    .options=${ANTIGRAVITY_GCP_LOCATION_OPTIONS}
                    .value=${this.gcpLocation}
                    ?disabled=${!this.canManage}
                    @change=${(e: CustomEvent<{ value: string }>) =>
                      this.emitPatch({ antigravity_gcp_location: e.detail.value })}
                  ></pine-segmented>
                </pine-form-field>
              </div>

              <div>
                <div class="file-row">
                  <span style="font-size:12.5px;">
                    Service Account 密钥 JSON（需启用 <code class="mono">aiplatform.googleapis.com</code> 并授予 <code class="mono">roles/aiplatform.user</code>）或 ADC JSON
                  </span>
                  <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                    选择 JSON
                    <input
                      type="file"
                      accept=".json"
                      style="display:none;"
                      ?disabled=${!this.canManage}
                      @change=${(e: Event) => this.pickFile(e, false)}
                    />
                  </label>
                </div>
                <textarea
                  class="textarea mono"
                  rows="4"
                  placeholder='{"type": "service_account", "project_id": "...", "client_email": "...", "private_key": "..."}'
                  ?disabled=${!this.canManage}
                  .value=${this.credText}
                  @input=${(e: Event) => {
                    this.credText = (e.target as HTMLTextAreaElement).value;
                  }}
                ></textarea>
              </div>

              <details class="manual-fold">
                <summary>使用 gcloud CLI 生成本地 ADC JSON</summary>
                <div class="manual-fold-body">
                  <div class="cmd-line">
                    <code>gcloud auth application-default login --project=YOUR_PROJECT_ID</code>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() =>
                        copyToClipboard(
                          'gcloud auth application-default login --project=YOUR_PROJECT_ID',
                          'ADC 登录命令'
                        )}
                    >
                      ${pineIcon('copy', 12)} 复制
                    </button>
                  </div>
                </div>
              </details>
            `
          : null}

        ${mode === 'api_key'
          ? html`
              ${st?.has_gemini_api_key
                ? html`
                    <pine-alert tone="success" compact>
                      已检测到组织模型渠道中的 Gemini API Key，将自动复用；也可在下方填入专用 Key 覆盖。
                    </pine-alert>
                  `
                : null}
              <pine-form-field label="专用 Gemini API Key" flush>
                <input
                  class="input mono"
                  type="password"
                  placeholder="AIza..."
                  ?disabled=${!this.canManage}
                  .value=${this.credText}
                  @input=${(e: Event) => {
                    this.credText = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>
            `
          : null}

        ${mode !== 'oauth_bundle'
          ? html`
              <div class="row-between">
                <span class="muted" style="font-size:12px;">
                  ${mode === 'adc'
                    ? 'ADC 凭据经 AES-256-GCM 加密存储，任务执行时临时挂载并启用 AGY_ADC_AUTH。'
                    : 'API Key 经 AES-256-GCM 加密存储，按 Gemini Developer API 计费。'}
                </span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${!this.canManage || this.saving || !this.credText.trim()}
                  @click=${this.saveCreds}
                >
                  ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '加密保存凭据'}
                </button>
              </div>
            `
          : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-engine-antigravity-panel': PineEngineAntigravityPanel;
  }
}
