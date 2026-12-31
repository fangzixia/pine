import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type AntigravityAuthMode,
  type AntigravityGCPLocation,
  type AntigravityOAuthStartResponse,
  type CodexAuthMode,
  type CodexDeviceStartResponse,
  type OrgSettingsMap,
  type SystemAIEngine,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/ui';
import type { PineOptionItem, PineSegmentedOption } from '../components/ui';

const CODEX_AUTH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'oauth', label: 'ChatGPT 订阅' },
  { value: 'api_key', label: 'OpenAI API Key' },
  { value: 'azure', label: 'Azure OpenAI' },
];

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

const CODEX_MODELS = ['gpt-5.3-codex', 'gpt-5.2-codex', 'o3'];
const ANTIGRAVITY_MODELS = ['gemini-4-neon', 'gemini-4-carbon', 'gemini-4-hydrogen'];

async function copyToClipboard(text: string, label: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    appState.showToast(`已复制${label}`, 'success');
  } catch {
    appState.showToast('复制失败，请手动选中复制', 'warning');
  }
}

/**
 * 平台设置「AI 引擎」面板：
 * 将 Pine 内置 Harness、OpenAI Codex 与 Google Antigravity 作为完全平级的系统 AI 引擎统一管理，
 * 支持一键互换，并为每个引擎提供自包含的站内配置引导与加密凭据托管。
 */
@customElement('pine-settings-engine-panel')
export class PineSettingsEnginePanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 三个平级系统 AI 引擎的实时就绪状态 */
  @property({ attribute: false }) enginesStatus: AIEnginesStatus | null = null;

  @state() private codexCredText = '';
  @state() private codexSaving = false;
  @state() private deviceStarting = false;
  @state() private deviceSession: CodexDeviceStartResponse | null = null;
  @state() private deviceStatusMsg = '';
  @state() private deviceError = '';
  private pollTimer: number | null = null;
  private pollingInFlight = false;

  @state() private agCredText = '';
  @state() private agSaving = false;
  @state() private agOAuthStarting = false;
  @state() private agOAuthCompleting = false;
  @state() private agOAuthSession: AntigravityOAuthStartResponse | null = null;
  @state() private agOAuthCode = '';
  @state() private agOAuthError = '';
  @state() private deletingEngine = '';

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .guide-box {
        margin-top: 14px;
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        display: flex;
        flex-direction: column;
        gap: 12px;
      }
      .guide-step {
        display: flex;
        align-items: flex-start;
        gap: 10px;
      }
      .step-num {
        width: 20px;
        height: 20px;
        border-radius: var(--pine-radius-full);
        background: var(--pine-primary-soft);
        border: 1px solid var(--pine-primary-border);
        color: var(--pine-primary);
        font-size: 11px;
        font-weight: 700;
        display: grid;
        place-items: center;
        flex-shrink: 0;
        margin-top: 1px;
      }
      .step-body {
        flex: 1;
        min-width: 0;
        font-size: 12.5px;
        color: var(--pine-text);
        line-height: 1.5;
      }
      .cmd-line {
        margin-top: 6px;
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 8px 10px;
        border-radius: var(--pine-radius-sm);
        background: var(--pine-terminal-bg);
        border: 1px solid var(--pine-terminal-border);
        color: var(--pine-terminal-text);
        font-family: var(--pine-font-mono);
        font-size: 11.5px;
        overflow-x: auto;
      }
      .cmd-line code {
        flex: 1;
        min-width: 0;
        white-space: pre-wrap;
        word-break: break-all;
      }
      .model-chips {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
        margin-top: 6px;
      }
      .model-chip {
        padding: 2px 8px;
        border-radius: var(--pine-radius-full);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        color: var(--pine-text-secondary);
        font-family: var(--pine-font-mono);
        font-size: 11px;
        cursor: pointer;
      }
      .model-chip.active {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 600;
      }
      .device-code-card {
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-primary-soft);
        display: flex;
        flex-direction: column;
        gap: 10px;
      }
      .device-code-value {
        font-family: var(--pine-font-mono);
        font-size: 22px;
        font-weight: 700;
        letter-spacing: 0.14em;
        color: var(--pine-primary);
      }
      .file-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        margin-bottom: 6px;
      }
      .manual-fold {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-sm);
        background: var(--pine-surface);
        padding: 10px 12px;
      }
      .manual-fold > summary {
        cursor: pointer;
        font-size: 12px;
        font-weight: 500;
        color: var(--pine-text-secondary);
        user-select: none;
      }
      .manual-fold-body {
        margin-top: 10px;
        display: flex;
        flex-direction: column;
        gap: 10px;
      }
    `,
  ];

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.stopPolling();
    if (this.agOAuthSession) {
      const sid = this.agOAuthSession.session_id;
      this.agOAuthSession = null;
      void api.cancelAntigravityOAuth(sid).catch(() => {});
    }
  }

  private stopPolling(): void {
    if (this.pollTimer !== null) {
      window.clearInterval(this.pollTimer);
      this.pollTimer = null;
    }
    this.pollingInFlight = false;
  }

  private get selectedEngine(): SystemAIEngine {
    const raw = String(this.draftSettings['ai_engine'] ?? this.enginesStatus?.active_engine ?? 'builtin');
    if (raw === 'codex' || raw === 'antigravity') return raw;
    return 'builtin';
  }

  private get codexAuthMode(): CodexAuthMode {
    const raw = String(this.draftSettings['codex_auth_mode'] ?? this.enginesStatus?.codex.auth_mode ?? 'oauth');
    if (raw === 'api_key' || raw === 'azure') return raw;
    return 'oauth';
  }

  private get codexModel(): string {
    return String(this.draftSettings['codex_model'] ?? this.enginesStatus?.codex.model ?? '');
  }

  private get codexBaseUrl(): string {
    return String(this.draftSettings['codex_base_url'] ?? this.enginesStatus?.codex.base_url ?? '');
  }

  private get codexOpenAIOrg(): string {
    return String(this.draftSettings['codex_openai_org'] ?? this.enginesStatus?.codex.openai_org ?? '');
  }

  private get codexOpenAIProject(): string {
    return String(this.draftSettings['codex_openai_project'] ?? this.enginesStatus?.codex.openai_project ?? '');
  }

  private get codexAzureApiVersion(): string {
    return String(this.draftSettings['codex_azure_api_version'] ?? this.enginesStatus?.codex.azure_api_version ?? '');
  }

  private get agAuthMode(): AntigravityAuthMode {
    const raw = String(this.draftSettings['antigravity_auth_mode'] ?? this.enginesStatus?.antigravity.auth_mode ?? 'oauth_bundle');
    if (raw === 'adc' || raw === 'api_key') return raw;
    return 'oauth_bundle';
  }

  private get agModel(): string {
    return String(this.draftSettings['antigravity_model'] ?? this.enginesStatus?.antigravity.model ?? '');
  }

  private get agGcpProject(): string {
    return String(this.draftSettings['antigravity_gcp_project'] ?? this.enginesStatus?.antigravity.gcp_project ?? '');
  }

  private get agGcpLocation(): AntigravityGCPLocation {
    const raw = String(
      this.draftSettings['antigravity_gcp_location'] ?? this.enginesStatus?.antigravity.gcp_location ?? 'global'
    );
    if (raw === 'us' || raw === 'eu') return raw;
    return 'global';
  }

  private emitPatch(patch: OrgSettingsMap): void {
    this.dispatchEvent(
      new CustomEvent<OrgSettingsMap>('draft-patch', {
        detail: patch,
        bubbles: true,
        composed: true,
      })
    );
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(
      new CustomEvent<AIEnginesStatus>('engines-status-change', {
        detail: status,
        bubbles: true,
        composed: true,
      })
    );
  }

  private buildEngineOptions(): PineOptionItem[] {
    const st = this.enginesStatus;
    return [
      {
        value: 'builtin',
        label: 'Pine 内置 Harness',
        meta: st?.builtin.ready ? `${st.builtin.provider_name} · ${st.builtin.model}` : '自有模型渠道 / API Key',
        tag: st?.builtin.ready ? '已就绪' : '待配置',
        tagTone: st?.builtin.ready ? 'ok' : 'neutral',
        icon: 'sparkles',
        iconTone: 'ai',
      },
      {
        value: 'codex',
        label: 'OpenAI Codex',
        meta: st?.codex.ready
          ? st.codex.auth_mode === 'azure'
            ? st.codex.model
              ? `Azure OpenAI · ${st.codex.model}`
              : 'Azure OpenAI'
            : st.codex.auth_mode === 'api_key'
              ? st.codex.openai_project
                ? `API Key · ${st.codex.openai_project}`
                : st.codex.base_url
                  ? 'OpenAI 兼容网关'
                  : 'OpenAI API Key'
              : st.codex.account_email || 'ChatGPT 订阅'
          : 'ChatGPT 订阅 / API Key / Azure',
        tag: st?.codex.ready ? '已就绪' : '待配置',
        tagTone: st?.codex.ready ? 'ok' : 'neutral',
        icon: 'brand-openai',
        iconTone: 'primary',
      },
      {
        value: 'antigravity',
        label: 'Google Antigravity',
        meta: st?.antigravity.ready
          ? st.antigravity.auth_mode === 'adc'
            ? st.antigravity.gcp_project
              ? `GCP ADC · ${st.antigravity.gcp_project} · ${st.antigravity.gcp_location || 'global'}`
              : 'Google Cloud ADC'
            : st.antigravity.auth_mode === 'api_key'
              ? 'Gemini API Key'
              : 'Google 订阅凭据包'
          : 'Google 订阅 / ADC / Key',
        tag: st?.antigravity.ready ? '已就绪' : '待配置',
        tagTone: st?.antigravity.ready ? 'ok' : 'neutral',
        icon: 'brand-gemini',
        iconTone: 'info',
      },
    ];
  }

  private async startCodexDeviceFlow(): Promise<void> {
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
        void this.pollCodexDeviceOnce();
      }, intervalMs);
    } catch (err) {
      this.deviceError = err instanceof ApiClientError ? err.message : '申请设备码失败';
    } finally {
      this.deviceStarting = false;
    }
  }

  private async pollCodexDeviceOnce(): Promise<void> {
    if (!this.deviceSession || this.pollingInFlight) return;
    this.pollingInFlight = true;
    try {
      const res = await api.pollCodexEngineDeviceAuth({
        device_auth_id: this.deviceSession.device_auth_id,
        user_code: this.deviceSession.user_code,
        model: this.codexModel.trim(),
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

  private cancelCodexDeviceFlow(): void {
    this.stopPolling();
    this.deviceSession = null;
    this.deviceStatusMsg = '';
    this.deviceError = '';
  }

  private async saveCodexCreds(): Promise<void> {
    if (!this.canManage) return;
    if (!this.codexCredText.trim()) {
      appState.showToast('请先填写或导入凭据内容', 'warning');
      return;
    }
    this.codexSaving = true;
    try {
      const authMode = this.codexAuthMode;
      const next = await api.saveCodexEngineCredentials({
        auth_mode: authMode,
        credentials: this.codexCredText.trim(),
        model: this.codexModel.trim(),
        ...(authMode === 'api_key'
          ? {
              base_url: this.codexBaseUrl.trim(),
              openai_org: this.codexOpenAIOrg.trim(),
              openai_project: this.codexOpenAIProject.trim(),
            }
          : {}),
        ...(authMode === 'azure'
          ? {
              base_url: this.codexBaseUrl.trim(),
              azure_api_version: this.codexAzureApiVersion.trim(),
            }
          : {}),
        activate: false,
      });
      this.codexCredText = '';
      this.emitStatus(next);
      appState.showToast('OpenAI Codex 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.codexSaving = false;
    }
  }

  private async startAntigravityOAuthFlow(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权配置系统 AI 引擎', 'warning');
      return;
    }
    this.agOAuthStarting = true;
    this.agOAuthError = '';
    this.agOAuthCode = '';
    try {
      this.agOAuthSession = await api.startAntigravityOAuth();
    } catch (err) {
      this.agOAuthError = err instanceof ApiClientError ? err.message : '启动 Google 订阅授权失败';
    } finally {
      this.agOAuthStarting = false;
    }
  }

  private async completeAntigravityOAuthFlow(): Promise<void> {
    if (!this.canManage || !this.agOAuthSession) return;
    const code = this.agOAuthCode.trim();
    if (!code) {
      appState.showToast('请先粘贴浏览器返回的授权码或回调 URL', 'warning');
      return;
    }
    this.agOAuthCompleting = true;
    this.agOAuthError = '';
    try {
      const next = await api.completeAntigravityOAuth({
        session_id: this.agOAuthSession.session_id,
        code,
        model: this.agModel.trim(),
        activate: false,
      });
      this.agOAuthSession = null;
      this.agOAuthCode = '';
      this.emitStatus(next);
      appState.showToast('Google Antigravity 订阅授权成功并已加密托管', 'success');
    } catch (err) {
      // 后端一次性授权容器在 Complete 失败后已被销毁，重置会话以便用户直接重新发起授权。
      this.agOAuthSession = null;
      this.agOAuthCode = '';
      this.agOAuthError = err instanceof ApiClientError ? err.message : '完成订阅授权失败';
    } finally {
      this.agOAuthCompleting = false;
    }
  }

  private async cancelAntigravityOAuthFlow(): Promise<void> {
    const sid = this.agOAuthSession?.session_id ?? '';
    this.agOAuthSession = null;
    this.agOAuthCode = '';
    this.agOAuthError = '';
    if (sid) {
      await api.cancelAntigravityOAuth(sid).catch(() => {});
    }
  }

  private async saveAntigravityCreds(): Promise<void> {
    if (!this.canManage) return;
    if (!this.agCredText.trim()) {
      appState.showToast('请先粘贴或上传凭据内容', 'warning');
      return;
    }
    this.agSaving = true;
    try {
      const next = await api.saveAntigravityEngineCredentials({
        auth_mode: this.agAuthMode,
        credentials: this.agCredText.trim(),
        model: this.agModel.trim(),
        ...(this.agAuthMode === 'adc'
          ? {
              gcp_project: this.agGcpProject.trim(),
              gcp_location: this.agGcpLocation,
            }
          : {}),
        activate: false,
      });
      this.agCredText = '';
      this.emitStatus(next);
      appState.showToast('Google Antigravity 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.agSaving = false;
    }
  }

  private async deleteEngineCreds(engine: 'codex' | 'antigravity'): Promise<void> {
    if (!this.canManage) return;
    const label = engine === 'codex' ? 'OpenAI Codex' : 'Google Antigravity';
    const ok = await appState.confirm({
      title: `解绑 ${label} 托管凭据？`,
      message: '解绑后将从密钥库移除已加密凭据，需重新授权或导入后才可使用该系统引擎。',
      confirmText: '确认解绑',
      tone: 'danger',
    });
    if (!ok) return;
    this.deletingEngine = engine;
    try {
      const next = await api.deleteAIEngineCredentials(engine);
      this.emitStatus(next);
      appState.showToast(`已解绑 ${label} 托管凭据`, 'info');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '解绑失败', 'danger');
    } finally {
      this.deletingEngine = '';
    }
  }

  private async handleTextFilePick(e: Event, target: 'codex' | 'ag', asBase64Archive = false): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    try {
      let text: string;
      if (asBase64Archive && !file.name.toLowerCase().endsWith('.json')) {
        const buf = await file.arrayBuffer();
        const bytes = new Uint8Array(buf);
        let bin = '';
        for (let i = 0; i < bytes.length; i += 0x8000) {
          bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
        }
        text = btoa(bin);
      } else {
        text = await file.text();
      }
      if (target === 'codex') {
        this.codexCredText = text;
      } else {
        this.agCredText = text;
      }
      appState.showToast(`已载入文件 ${file.name}`, 'info');
    } catch {
      appState.showToast('读取文件失败', 'danger');
    } finally {
      input.value = '';
    }
  }

  private renderBuiltinPanel() {
    const st = this.enginesStatus?.builtin;
    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">Pine 内置 Thin Harness</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '模型渠道已就绪' : '待配置模型渠道'}
            </span>
          </div>
          <button
            type="button"
            class="btn btn-outline btn-sm"
            @click=${() =>
              this.dispatchEvent(new CustomEvent('open-llm-channels', { bubbles: true, composed: true }))}
          >
            ${pineIcon('external', 13)} 管理模型渠道
          </button>
        </div>
        ${st?.ready
          ? html`
              <pine-alert tone="success" compact>
                当前默认驱动：<strong>${st.provider_name}</strong>（模型 <code class="mono">${st.model}</code>），覆盖需求分析、编码、验收、部署与记忆整理全流程。
              </pine-alert>
            `
          : html`
              <pine-alert tone="warning" compact>
                尚未配置可用模型渠道，请点击右上角「管理模型渠道」添加 OpenAI / Claude / Gemini / DeepSeek 或本地 Ollama。
              </pine-alert>
            `}
      </div>
    `;
  }

  private renderCodexPanel() {
    const st = this.enginesStatus?.codex;
    const authMode = this.codexAuthMode;

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">OpenAI Codex 系统引擎</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '凭据已就绪' : '待配置凭据'}
            </span>
            ${st?.ready && st.auth_mode === 'oauth' && st.account_email
              ? html`<span class="badge st-neutral mono">${st.account_email}</span>`
              : null}
          </div>
          ${st?.ready
            ? html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  ?disabled=${!this.canManage || this.deletingEngine === 'codex'}
                  @click=${() => this.deleteEngineCreds('codex')}
                >
                  解绑凭据
                </button>
              `
            : null}
        </div>

        <div style="display:flex;flex-direction:column;gap:12px;">
          <pine-form-field label="凭据接入方式" flush>
            <pine-segmented
              ariaLabel="Codex 凭据方式"
              .options=${CODEX_AUTH_OPTIONS}
              .value=${authMode}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.codexCredText = '';
                this.emitPatch({ codex_auth_mode: e.detail.value });
              }}
            ></pine-segmented>
          </pine-form-field>

          <pine-form-field
            label=${authMode === 'azure' ? '模型部署名（Deployment Name，必填）' : '指定模型（可选）'}
            flush
          >
            <input
              class="input mono"
              placeholder=${authMode === 'azure' ? '例如：gpt-5.3-codex 或自定义部署名' : '留空使用 Codex 默认模型'}
              ?disabled=${!this.canManage}
              .value=${this.codexModel}
              @input=${(e: Event) => this.emitPatch({ codex_model: (e.target as HTMLInputElement).value })}
            />
            <div class="model-chips">
              ${CODEX_MODELS.map(
                (m) => html`
                  <button
                    type="button"
                    class="model-chip ${this.codexModel === m ? 'active' : ''}"
                    ?disabled=${!this.canManage}
                    @click=${() => this.emitPatch({ codex_model: m })}
                  >
                    ${m}
                  </button>
                `
              )}
            </div>
          </pine-form-field>
        </div>

        ${authMode === 'oauth'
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
                          <button type="button" class="btn btn-outline btn-sm" @click=${this.cancelCodexDeviceFlow}>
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
                        @click=${this.startCodexDeviceFlow}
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
                        @change=${(e: Event) => this.handleTextFilePick(e, 'codex', false)}
                      />
                    </label>
                  </div>
                  <textarea
                    class="textarea mono"
                    rows="3"
                    placeholder='{"auth_mode": "chatgpt", "tokens": {"access_token": "...", "refresh_token": "..."}}'
                    ?disabled=${!this.canManage}
                    .value=${this.codexCredText}
                    @input=${(e: Event) => {
                      this.codexCredText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                  <div style="display:flex;justify-content:flex-end;">
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${!this.canManage || this.codexSaving || !this.codexCredText.trim()}
                      @click=${this.saveCodexCreds}
                    >
                      ${pineIcon('lock', 13)} ${this.codexSaving ? '加密保存中...' : '校验并加密保存'}
                    </button>
                  </div>
                </div>
              </details>
            `
          : null}

        ${authMode === 'api_key'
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
                  .value=${this.codexCredText}
                  @input=${(e: Event) => {
                    this.codexCredText = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>

              <pine-form-field label="自定义 API 网关 Base URL（可选，留空直连 OpenAI 官方）" flush>
                <input
                  class="input mono"
                  placeholder="https://api.openai.com/v1 或企业兼容网关地址"
                  ?disabled=${!this.canManage}
                  .value=${this.codexBaseUrl}
                  @input=${(e: Event) => this.emitPatch({ codex_base_url: (e.target as HTMLInputElement).value })}
                />
              </pine-form-field>

              <div class="grid-2" style="gap:12px;">
                <pine-form-field label="OpenAI Organization ID（可选）" flush>
                  <input
                    class="input mono"
                    placeholder="org-..."
                    ?disabled=${!this.canManage}
                    .value=${this.codexOpenAIOrg}
                    @input=${(e: Event) => this.emitPatch({ codex_openai_org: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>

                <pine-form-field label="OpenAI Project ID（可选）" flush>
                  <input
                    class="input mono"
                    placeholder="proj_..."
                    ?disabled=${!this.canManage}
                    .value=${this.codexOpenAIProject}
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
                  ?disabled=${!this.canManage || this.codexSaving || !this.codexCredText.trim()}
                  @click=${this.saveCodexCreds}
                >
                  ${pineIcon('lock', 13)} ${this.codexSaving ? '加密保存中...' : '加密保存 API Key'}
                </button>
              </div>
            `
          : null}

        ${authMode === 'azure'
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
                  .value=${this.codexBaseUrl}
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
                    .value=${this.codexCredText}
                    @input=${(e: Event) => {
                      this.codexCredText = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>

                <pine-form-field label="API Version（可选，/openai/v1 留空）" flush>
                  <input
                    class="input mono"
                    placeholder="例如：2025-04-01-preview"
                    ?disabled=${!this.canManage}
                    .value=${this.codexAzureApiVersion}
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
                  this.codexSaving ||
                  !this.codexCredText.trim() ||
                  !this.codexBaseUrl.trim() ||
                  !this.codexModel.trim()}
                  @click=${this.saveCodexCreds}
                >
                  ${pineIcon('lock', 13)} ${this.codexSaving ? '加密保存中...' : '加密保存 Azure 凭据'}
                </button>
              </div>
            `
          : null}
      </div>
    `;
  }

  private renderAntigravityPanel() {
    const st = this.enginesStatus?.antigravity;
    const authMode = this.agAuthMode;

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">Google Antigravity 系统引擎</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '凭据已就绪' : '待配置凭据'}
            </span>
          </div>
          ${st?.ready && st.source !== 'reused_gemini_provider'
            ? html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  ?disabled=${!this.canManage || this.deletingEngine === 'antigravity'}
                  @click=${() => this.deleteEngineCreds('antigravity')}
                >
                  解绑凭据
                </button>
              `
            : null}
        </div>

        <div style="display:flex;flex-direction:column;gap:12px;">
          <pine-form-field label="凭据接入方式" flush>
            <pine-segmented
              ariaLabel="Antigravity 认证方式"
              .options=${ANTIGRAVITY_AUTH_OPTIONS}
              .value=${authMode}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) =>
                this.emitPatch({ antigravity_auth_mode: e.detail.value })}
            ></pine-segmented>
          </pine-form-field>

          <pine-form-field label="指定模型（可选）" flush>
            <input
              class="input mono"
              placeholder="留空使用订阅默认模型"
              ?disabled=${!this.canManage}
              .value=${this.agModel}
              @input=${(e: Event) => this.emitPatch({ antigravity_model: (e.target as HTMLInputElement).value })}
            />
            <div class="model-chips">
              ${ANTIGRAVITY_MODELS.map(
                (m) => html`
                  <button
                    type="button"
                    class="model-chip ${this.agModel === m ? 'active' : ''}"
                    ?disabled=${!this.canManage}
                    @click=${() => this.emitPatch({ antigravity_model: m })}
                  >
                    ${m}
                  </button>
                `
              )}
            </div>
          </pine-form-field>
        </div>

        ${authMode === 'oauth_bundle'
          ? html`
              ${this.agOAuthError
                ? html`<pine-alert tone="danger" compact>${this.agOAuthError}</pine-alert>`
                : null}

              ${this.agOAuthSession
                ? html`
                    <div class="device-code-card">
                      <div class="row-between">
                        <span style="font-weight:600;font-size:13px;">步骤 1：打开官方 Google 授权页完成登录</span>
                        <div class="row-gap">
                          <a
                            class="btn btn-primary btn-sm"
                            href=${this.agOAuthSession.auth_url}
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            打开 Google 授权页
                          </a>
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            @click=${() => copyToClipboard(this.agOAuthSession?.auth_url ?? '', '授权链接')}
                          >
                            ${pineIcon('copy', 12)} 复制链接
                          </button>
                        </div>
                      </div>

                      <pine-form-field label="步骤 2：粘贴授权码或完整回调 URL" flush>
                        <input
                          class="input mono"
                          placeholder="粘贴授权码或 https://antigravity.google/oauth-callback?code=..."
                          ?disabled=${this.agOAuthCompleting}
                          .value=${this.agOAuthCode}
                          @input=${(e: Event) => {
                            this.agOAuthCode = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </pine-form-field>

                      <div class="row-between">
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          ?disabled=${this.agOAuthCompleting}
                          @click=${this.cancelAntigravityOAuthFlow}
                        >
                          取消
                        </button>
                        <button
                          type="button"
                          class="btn btn-primary btn-sm"
                          ?disabled=${this.agOAuthCompleting || !this.agOAuthCode.trim()}
                          @click=${this.completeAntigravityOAuthFlow}
                        >
                          ${pineIcon('lock', 13)} ${this.agOAuthCompleting ? '校验并加密保存中...' : '完成绑定'}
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
                        ?disabled=${!this.canManage || this.agOAuthStarting}
                        @click=${this.startAntigravityOAuthFlow}
                      >
                        ${pineIcon('sparkles', 13)}
                        ${this.agOAuthStarting ? '正在准备无头授权环境...' : st?.ready ? '重新授权 Google 订阅' : '开始 Google 订阅授权'}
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
                        @change=${(e: Event) => this.handleTextFilePick(e, 'ag', true)}
                      />
                    </label>
                  </div>
                  <textarea
                    class="textarea mono"
                    rows="3"
                    placeholder="粘贴 Base64 凭据包或 OAuth JSON..."
                    ?disabled=${!this.canManage}
                    .value=${this.agCredText}
                    @input=${(e: Event) => {
                      this.agCredText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                  <div style="display:flex;justify-content:flex-end;">
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${!this.canManage || this.agSaving || !this.agCredText.trim()}
                      @click=${this.saveAntigravityCreds}
                    >
                      ${pineIcon('lock', 13)} ${this.agSaving ? '加密保存中...' : '保存导入的凭据包'}
                    </button>
                  </div>
                </div>
              </details>
            `
          : null}

        ${authMode === 'adc'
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
                    .value=${this.agGcpProject}
                    @input=${(e: Event) =>
                      this.emitPatch({ antigravity_gcp_project: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>

                <pine-form-field label="Vertex AI 端点区域" flush>
                  <pine-segmented
                    ariaLabel="Vertex AI 端点区域"
                    .options=${ANTIGRAVITY_GCP_LOCATION_OPTIONS}
                    .value=${this.agGcpLocation}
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
                      @change=${(e: Event) => this.handleTextFilePick(e, 'ag', false)}
                    />
                  </label>
                </div>
                <textarea
                  class="textarea mono"
                  rows="4"
                  placeholder='{"type": "service_account", "project_id": "...", "client_email": "...", "private_key": "..."}'
                  ?disabled=${!this.canManage}
                  .value=${this.agCredText}
                  @input=${(e: Event) => {
                    this.agCredText = (e.target as HTMLTextAreaElement).value;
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

        ${authMode === 'api_key'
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
                  .value=${this.agCredText}
                  @input=${(e: Event) => {
                    this.agCredText = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>
            `
          : null}

        ${authMode !== 'oauth_bundle'
          ? html`
              <div class="row-between">
                <span class="muted" style="font-size:12px;">
                  ${authMode === 'adc'
                    ? 'ADC 凭据经 AES-256-GCM 加密存储，任务执行时临时挂载并启用 AGY_ADC_AUTH。'
                    : 'API Key 经 AES-256-GCM 加密存储，按 Gemini Developer API 计费。'}
                </span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${!this.canManage || this.agSaving || !this.agCredText.trim()}
                  @click=${this.saveAntigravityCreds}
                >
                  ${pineIcon('lock', 13)} ${this.agSaving ? '加密保存中...' : '加密保存凭据'}
                </button>
              </div>
            `
          : null}
      </div>
    `;
  }

  override render() {
    const selected = this.selectedEngine;
    const activeLabel =
      selected === 'codex'
        ? 'OpenAI Codex'
        : selected === 'antigravity'
          ? 'Google Antigravity'
          : 'Pine 内置 Harness';

    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>系统 AI 引擎</h2>
          <span class="badge st-ai">${activeLabel}</span>
        </div>

        <pine-option-group
          ariaLabel="系统 AI 引擎选择"
          .options=${this.buildEngineOptions()}
          .value=${selected}
          ?disabled=${!this.canManage}
          @change=${(e: CustomEvent<{ value: string }>) => this.emitPatch({ ai_engine: e.detail.value })}
        ></pine-option-group>

        ${selected === 'builtin' ? this.renderBuiltinPanel() : null}
        ${selected === 'codex' ? this.renderCodexPanel() : null}
        ${selected === 'antigravity' ? this.renderAntigravityPanel() : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-engine-panel': PineSettingsEnginePanel;
  }
}
