import { LitElement, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type CodexAuthMode,
  type CodexDeviceStartResponse,
  type CodexEngineStatus,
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

const CODEX_AUTH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'oauth', label: 'ChatGPT 订阅' },
  { value: 'api_key', label: 'OpenAI API Key' },
  { value: 'azure', label: 'Azure OpenAI' },
];

const CODEX_EFFORT_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '', label: '默认' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
];

/**
 * OpenAI Codex 系统引擎配置子面板：支持 ChatGPT 设备码订阅授权、auth.json 导入、OpenAI API Key 与 Azure OpenAI。
 */
@customElement('pine-engine-codex-panel')
export class PineEngineCodexPanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** Codex 实时就绪状态 */
  @property({ attribute: false }) status: CodexEngineStatus | null = null;
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 是否正在解绑凭据 */
  @property({ type: Boolean }) deleting = false;
  /** 是否正在安装或升级 CLI */
  @property({ type: Boolean }) installing = false;

  @state() private credText = '';
  @state() private saving = false;
  @state() private customModelMode = false;
  @state() private deviceStarting = false;
  @state() private deviceSession: CodexDeviceStartResponse | null = null;
  @state() private deviceStatusMsg = '';
  @state() private deviceError = '';
  private pollTimer: number | null = null;
  private pollingInFlight = false;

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
    this.stopPolling();
  }

  private stopPolling(): void {
    if (this.pollTimer !== null) {
      window.clearInterval(this.pollTimer);
      this.pollTimer = null;
    }
    this.pollingInFlight = false;
  }

  private get authMode(): CodexAuthMode {
    const raw = String(this.draftSettings['codex_auth_mode'] ?? this.status?.auth_mode ?? 'oauth');
    if (raw === 'api_key' || raw === 'azure') return raw;
    return 'oauth';
  }

  private get model(): string {
    return String(this.draftSettings['codex_model'] ?? this.status?.model ?? '');
  }

  private get effort(): string {
    return String(this.draftSettings['codex_reasoning_effort'] ?? this.status?.reasoning_effort ?? '');
  }

  private get baseUrl(): string {
    return String(this.draftSettings['codex_base_url'] ?? this.status?.base_url ?? '');
  }

  private get openAIOrg(): string {
    return String(this.draftSettings['codex_openai_org'] ?? this.status?.openai_org ?? '');
  }

  private get openAIProject(): string {
    return String(this.draftSettings['codex_openai_project'] ?? this.status?.openai_project ?? '');
  }

  private get azureApiVersion(): string {
    return String(this.draftSettings['codex_azure_api_version'] ?? this.status?.azure_api_version ?? '');
  }

  private emitPatch(patch: OrgSettingsMap): void {
    this.dispatchEvent(new CustomEvent<OrgSettingsMap>('draft-patch', { detail: patch, bubbles: true, composed: true }));
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(new CustomEvent<AIEnginesStatus>('engines-status-change', { detail: status, bubbles: true, composed: true }));
  }

  private async startDeviceFlow(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权配置系统 AI 引擎', 'warning');
      return;
    }
    this.stopPolling();
    this.deviceStarting = true;
    this.deviceError = '';
    this.deviceStatusMsg = '';
    try {
      const res = await api.startCodexEngineDeviceAuth();
      this.deviceSession = res;
      this.deviceStatusMsg = '请在浏览器打开授权页输入上方验证码，页面将自动完成绑定...';
      const intervalMs = Math.max(3000, (res.interval_seconds || 5) * 1000);
      this.pollTimer = window.setInterval(() => {
        void this.pollDeviceOnce();
      }, intervalMs);
    } catch (err) {
      this.deviceError = err instanceof ApiClientError ? err.message : '申请设备码失败';
    } finally {
      this.deviceStarting = false;
    }
  }

  private async pollDeviceOnce(): Promise<void> {
    if (!this.deviceSession || this.pollingInFlight) return;
    this.pollingInFlight = true;
    try {
      const res = await api.pollCodexEngineDeviceAuth({
        device_auth_id: this.deviceSession.device_auth_id,
        user_code: this.deviceSession.user_code,
        model: this.model.trim(),
        activate: false,
      });
      if (res.status === 'authorized') {
        this.stopPolling();
        this.deviceSession = null;
        this.deviceStatusMsg = '';
        if (res.engines) {
          this.emitStatus(res.engines);
        }
        const msg = res.account_email
          ? `OpenAI Codex（${res.account_email}）授权成功并已加密托管`
          : 'OpenAI Codex 授权成功并已加密托管';
        appState.showToast(msg, 'success');
      } else {
        this.deviceStatusMsg = res.message || '等待在浏览器完成 ChatGPT 授权确认...';
      }
    } catch (err) {
      this.stopPolling();
      this.deviceError = err instanceof ApiClientError ? err.message : '授权轮询失败，请重试';
    } finally {
      this.pollingInFlight = false;
    }
  }

  private cancelDeviceFlow(): void {
    this.stopPolling();
    this.deviceSession = null;
    this.deviceStatusMsg = '';
    this.deviceError = '';
  }

  private async saveCreds(): Promise<void> {
    if (!this.canManage) return;
    if (!this.credText.trim()) {
      appState.showToast('请先填写或导入凭据内容', 'warning');
      return;
    }
    this.saving = true;
    try {
      const mode = this.authMode;
      const next = await api.saveCodexEngineCredentials({
        auth_mode: mode,
        credentials: this.credText.trim(),
        model: this.model.trim(),
        ...(mode === 'api_key'
          ? {
              base_url: this.baseUrl.trim(),
              openai_org: this.openAIOrg.trim(),
              openai_project: this.openAIProject.trim(),
            }
          : {}),
        ...(mode === 'azure'
          ? {
              base_url: this.baseUrl.trim(),
              azure_api_version: this.azureApiVersion.trim(),
            }
          : {}),
        activate: false,
      });
      this.credText = '';
      this.emitStatus(next);
      appState.showToast('OpenAI Codex 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private async pickFile(e: Event): Promise<void> {
    const picked = await readUploadedCredentialFile(e, false);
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
            <span style="font-weight:600;font-size:13.5px;">OpenAI Codex 系统引擎</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '凭据已就绪' : '待配置凭据'}
            </span>
            ${renderEngineVersionBadge(st?.installed, st?.cli_version, st?.version_checked_at)}
            ${st?.ready && st.auth_mode === 'oauth' && st.account_email
              ? html`<span class="badge st-neutral mono">${st.account_email}</span>`
              : null}
          </div>
          <div class="row-gap">
            ${renderInstallCLIButton({
              installed: st?.installed,
              canManage: this.canManage,
              installing: this.installing,
              onClick: () =>
                this.dispatchEvent(new CustomEvent('install-cli', { detail: 'codex', bubbles: true, composed: true })),
            })}
            ${st?.ready
              ? html`
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${!this.canManage || this.deleting}
                    @click=${() =>
                      this.dispatchEvent(new CustomEvent('delete-credentials', { detail: 'codex', bubbles: true, composed: true }))}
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
              ariaLabel="Codex 凭据方式"
              .options=${CODEX_AUTH_OPTIONS}
              .value=${mode}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.credText = '';
                this.emitPatch({ codex_auth_mode: e.detail.value });
              }}
            ></pine-segmented>
          </pine-form-field>

          <div class="grid-2" style="gap:12px;">
            <pine-form-field
              label=${mode === 'azure' ? '模型部署名（Deployment Name，必填）' : '指定模型'}
              flush
            >
              ${mode !== 'azure' ? renderModelsSourceBadge(st?.models_source) : null}
              ${mode === 'azure'
                ? html`
                    <input
                      class="input mono"
                      placeholder="例如：gpt-5.3-codex 或自定义 Azure 部署名"
                      ?disabled=${!this.canManage}
                      .value=${this.model}
                      @input=${(e: Event) => this.emitPatch({ codex_model: (e.target as HTMLInputElement).value })}
                    />
                  `
                : renderEngineModelSelect({
                    value: this.model,
                    options: st?.available_models ?? [],
                    defaultLabel: '默认（由 Codex 自动选择）',
                    disabled: !this.canManage,
                    allowCustom: mode === 'api_key',
                    customActive: this.customModelMode,
                    customPlaceholder: '输入自定义或兼容网关模型 ID',
                    onChange: (nextModel, enteringCustom) => {
                      this.customModelMode = enteringCustom;
                      this.emitPatch({ codex_model: nextModel });
                    },
                  })}
            </pine-form-field>

            <pine-form-field label="推理强度" flush>
              <pine-segmented
                ariaLabel="Codex 推理强度"
                .options=${CODEX_EFFORT_OPTIONS}
                .value=${this.effort}
                ?disabled=${!this.canManage}
                @change=${(e: CustomEvent<{ value: string }>) =>
                  this.emitPatch({ codex_reasoning_effort: e.detail.value })}
              ></pine-segmented>
            </pine-form-field>
          </div>
        </div>

        ${mode === 'oauth'
          ? html`
              <pine-alert tone="info" compact>
                若申请设备码提示未启用，先在 ChatGPT → Settings → Security 开启 <strong>Device Code Authorization</strong>，或在下方折叠栏手动导入 <code class="mono">auth.json</code>。
              </pine-alert>
              ${this.deviceError ? html`<pine-alert tone="danger" compact>${this.deviceError}</pine-alert>` : null}
              ${this.deviceSession
                ? html`
                    <div class="device-code-card">
                      <div class="row-between">
                        <span style="font-size:12.5px;font-weight:600;">一次性设备验证码</span>
                        <span class="badge st-ai">等待浏览器确认</span>
                      </div>
                      <div class="row-between" style="flex-wrap:wrap;gap:10px;">
                        <span class="device-code-value">${this.deviceSession.user_code}</span>
                        <div class="row-gap">
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            @click=${() => copyToClipboard(this.deviceSession?.user_code ?? '', '设备验证码')}
                          >
                            ${pineIcon('copy', 13)} 复制验证码
                          </button>
                          <a
                            class="btn btn-primary btn-sm"
                            href=${this.deviceSession.verification_url}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            ${pineIcon('external', 13)} 打开 OpenAI 授权页面
                          </a>
                          <button type="button" class="btn btn-outline btn-sm" @click=${this.cancelDeviceFlow}>
                            取消
                          </button>
                        </div>
                      </div>
                      <div class="muted" style="font-size:12px;">${this.deviceStatusMsg}</div>
                    </div>
                  `
                : html`
                    <div class="row-between">
                      <span class="muted" style="font-size:12px;">
                        令牌加密存库并自动刷新；各项目使用独立持久化实例卷（/opt/pine-codex-home）。
                      </span>
                      <button
                        type="button"
                        class="btn btn-primary btn-sm"
                        ?disabled=${!this.canManage || this.deviceStarting}
                        @click=${this.startDeviceFlow}
                      >
                        ${pineIcon('key', 13)} ${this.deviceStarting ? '正在申请设备码...' : '获取设备授权码'}
                      </button>
                    </div>
                  `}

              <details class="manual-fold">
                <summary>手动导入本地 Codex auth.json（~/.codex/auth.json）</summary>
                <div class="manual-fold-body">
                  <div class="cmd-line">
                    <code>npm i -g @openai/codex && codex login</code>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() => copyToClipboard('npm i -g @openai/codex && codex login', '登录命令')}
                    >
                      ${pineIcon('copy', 12)} 复制
                    </button>
                  </div>
                  <div class="file-row">
                    <span class="muted" style="font-size:12px;">
                      上传或粘贴 <code class="mono">~/.codex/auth.json</code>：
                    </span>
                    <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                      选择 auth.json
                      <input
                        type="file"
                        accept=".json"
                        style="display:none;"
                        ?disabled=${!this.canManage}
                        @change=${(e: Event) => this.pickFile(e)}
                      />
                    </label>
                  </div>
                  <textarea
                    class="textarea mono"
                    rows="3"
                    placeholder='{"auth_mode": "chatgpt", "tokens": {"access_token": "...", "refresh_token": "..."}}'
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
                      ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '校验并加密保存'}
                    </button>
                  </div>
                </div>
              </details>
            `
          : null}

        ${mode === 'api_key'
          ? html`
              ${st?.ready && st.auth_mode === 'api_key'
                ? html`
                    <pine-alert tone="success" compact>
                      已绑定 <strong>OpenAI API Key</strong>
                      · 端点 <code class="mono">${st.base_url || 'https://api.openai.com/v1'}</code>
                      ${st.openai_org ? html` · Org <code class="mono">${st.openai_org}</code>` : null}
                      ${st.openai_project ? html` · Project <code class="mono">${st.openai_project}</code>` : null}
                    </pine-alert>
                  `
                : null}

              <pine-form-field label="OpenAI API Key" flush>
                <input
                  class="input mono"
                  type="password"
                  placeholder="sk-..."
                  ?disabled=${!this.canManage}
                  .value=${this.credText}
                  @input=${(e: Event) => {
                    this.credText = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>

              <pine-form-field label="自定义 API 网关 Base URL（可选，留空直连 OpenAI 官方）" flush>
                <input
                  class="input mono"
                  placeholder="https://api.openai.com/v1 或企业兼容网关地址"
                  ?disabled=${!this.canManage}
                  .value=${this.baseUrl}
                  @input=${(e: Event) => this.emitPatch({ codex_base_url: (e.target as HTMLInputElement).value })}
                />
              </pine-form-field>

              <div class="grid-2" style="gap:12px;">
                <pine-form-field label="OpenAI Organization ID（可选）" flush>
                  <input
                    class="input mono"
                    placeholder="org-..."
                    ?disabled=${!this.canManage}
                    .value=${this.openAIOrg}
                    @input=${(e: Event) => this.emitPatch({ codex_openai_org: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>

                <pine-form-field label="OpenAI Project ID（可选）" flush>
                  <input
                    class="input mono"
                    placeholder="proj_..."
                    ?disabled=${!this.canManage}
                    .value=${this.openAIProject}
                    @input=${(e: Event) =>
                      this.emitPatch({ codex_openai_project: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>
              </div>

              <div class="row-between">
                <span class="muted" style="font-size:12px;">
                  API Key 仅经运行时环境变量注入不落盘，由组织下所有项目共用，按 OpenAI API 计费。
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
            `
          : null}

        ${mode === 'azure'
          ? html`
              ${st?.ready && st.auth_mode === 'azure'
                ? html`
                    <pine-alert tone="success" compact>
                      已绑定 <strong>Azure OpenAI</strong>
                      ${st.base_url ? html` · <code class="mono">${st.base_url}</code>` : null}
                      ${st.model ? html` · 部署 <code class="mono">${st.model}</code>` : null}
                      ${st.azure_api_version ? html` · api-version <code class="mono">${st.azure_api_version}</code>` : null}
                    </pine-alert>
                  `
                : null}

              <pine-form-field label="Azure OpenAI 端点 URL（必填）" flush>
                <input
                  class="input mono"
                  placeholder="https://your-resource.openai.azure.com/openai/v1"
                  ?disabled=${!this.canManage}
                  .value=${this.baseUrl}
                  @input=${(e: Event) => this.emitPatch({ codex_base_url: (e.target as HTMLInputElement).value })}
                />
              </pine-form-field>

              <div class="grid-2" style="gap:12px;">
                <pine-form-field label="Azure OpenAI API Key（必填）" flush>
                  <input
                    class="input mono"
                    type="password"
                    placeholder="Azure 资源密钥"
                    ?disabled=${!this.canManage}
                    .value=${this.credText}
                    @input=${(e: Event) => {
                      this.credText = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>

                <pine-form-field label="API Version（可选，/openai/v1 留空）" flush>
                  <input
                    class="input mono"
                    placeholder="例如：2025-04-01-preview"
                    ?disabled=${!this.canManage}
                    .value=${this.azureApiVersion}
                    @input=${(e: Event) =>
                      this.emitPatch({ codex_azure_api_version: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>
              </div>

              <div class="row-between">
                <span class="muted" style="font-size:12px;">
                  密钥经 AES-256-GCM 加密存库并通过 AZURE_OPENAI_API_KEY 运行时注入，走 Azure Responses API。
                </span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${!this.canManage ||
                  this.saving ||
                  !this.credText.trim() ||
                  !this.baseUrl.trim() ||
                  !this.model.trim()}
                  @click=${this.saveCreds}
                >
                  ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '加密保存 Azure 凭据'}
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
    'pine-engine-codex-panel': PineEngineCodexPanel;
  }
}
