import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type AntigravityAuthMode,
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
  { value: 'device', label: '设备码一键授权' },
  { value: 'import', label: '导入 auth.json' },
  { value: 'api_key', label: 'OpenAI API Key' },
];

const ANTIGRAVITY_AUTH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'oauth_bundle', label: 'Google 订阅凭据包' },
  { value: 'adc', label: 'Google Cloud ADC' },
  { value: 'api_key', label: 'Gemini API Key' },
];

const OS_GUIDE_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'unix', label: 'macOS / Linux' },
  { value: 'windows', label: 'Windows PowerShell' },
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

  @state() private codexSetupTab: 'device' | 'import' | 'api_key' = 'device';
  @state() private codexCredText = '';
  @state() private codexSaving = false;
  @state() private deviceStarting = false;
  @state() private deviceSession: CodexDeviceStartResponse | null = null;
  @state() private deviceStatusMsg = '';
  @state() private deviceError = '';
  private pollTimer: number | null = null;
  private pollingInFlight = false;

  @state() private guideOs: 'unix' | 'windows' = 'unix';
  @state() private agCredText = '';
  @state() private agSaving = false;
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
    `,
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

  private get selectedEngine(): SystemAIEngine {
    const raw = String(this.draftSettings['ai_engine'] ?? this.enginesStatus?.active_engine ?? 'builtin');
    if (raw === 'codex' || raw === 'antigravity') return raw;
    return 'builtin';
  }

  private get codexModel(): string {
    return String(this.draftSettings['codex_model'] ?? this.enginesStatus?.codex.model ?? '');
  }

  private get agAuthMode(): AntigravityAuthMode {
    const raw = String(this.draftSettings['antigravity_auth_mode'] ?? this.enginesStatus?.antigravity.auth_mode ?? 'oauth_bundle');
    if (raw === 'adc' || raw === 'api_key') return raw;
    return 'oauth_bundle';
  }

  private get agModel(): string {
    return String(this.draftSettings['antigravity_model'] ?? this.enginesStatus?.antigravity.model ?? '');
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
          ? st.codex.account_email || (st.codex.auth_mode === 'api_key' ? 'OpenAI API Key' : 'ChatGPT 订阅')
          : 'ChatGPT 订阅 / API Key',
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
            ? 'Google Cloud ADC'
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
      const authMode = this.codexSetupTab === 'api_key' ? 'api_key' : 'oauth';
      const next = await api.saveCodexEngineCredentials({
        auth_mode: authMode,
        credentials: this.codexCredText.trim(),
        model: this.codexModel.trim(),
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
    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">OpenAI Codex 系统引擎</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? '凭据已就绪' : '待配置凭据'}
            </span>
            ${st?.ready && st.account_email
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
              .value=${this.codexSetupTab}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.codexSetupTab = e.detail.value as 'device' | 'import' | 'api_key';
                this.emitPatch({ codex_auth_mode: this.codexSetupTab === 'api_key' ? 'api_key' : 'oauth' });
              }}
            ></pine-segmented>
          </pine-form-field>

          <pine-form-field label="指定模型（可选）" flush>
            <input
              class="input mono"
              placeholder="留空使用 Codex 默认模型"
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

        ${this.codexSetupTab === 'device'
          ? html`
              <pine-alert tone="info" compact>
                若申请设备码提示未启用，先在 ChatGPT → Settings → Security 开启 <strong>Device Code Authorization</strong>，或切换至「导入 auth.json」。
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
                        授权令牌加密存库并自动刷新；覆盖需求分析、编码、独立验收与部署全阶段。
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
            `
          : null}

        ${this.codexSetupTab === 'import'
          ? html`
              <div class="guide-step">
                <span class="step-num">1</span>
                <div class="step-body">
                  <div>在本机安装并登录 Codex CLI（将生成 <code class="mono">~/.codex/auth.json</code>）：</div>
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
                </div>
              </div>
              <div class="guide-step">
                <span class="step-num">2</span>
                <div class="step-body">
                  <div class="file-row">
                    <span>
                      上传或粘贴 <code class="mono">~/.codex/auth.json</code>（Windows：<code class="mono">%USERPROFILE%\\.codex\\auth.json</code>）：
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
                </div>
              </div>
              <div class="row-between">
                <span class="muted" style="font-size:12px;">令牌将经 AES-256-GCM 加密存储并自动轮换刷新。</span>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${!this.canManage || this.codexSaving || !this.codexCredText.trim()}
                  @click=${this.saveCodexCreds}
                >
                  ${pineIcon('lock', 13)} ${this.codexSaving ? '加密保存中...' : '校验并加密保存'}
                </button>
              </div>
            `
          : null}

        ${this.codexSetupTab === 'api_key'
          ? html`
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
              <div class="row-between">
                <span class="muted" style="font-size:12px;">使用 API Key 模式运行 Codex 引擎（按 OpenAI API 计费）。</span>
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
      </div>
    `;
  }

  private renderAntigravityPanel() {
    const st = this.enginesStatus?.antigravity;
    const authMode = this.agAuthMode;
    const installCmd =
      this.guideOs === 'unix'
        ? 'curl -fsSL https://antigravity.google/cli/install.sh | bash && agy'
        : 'irm https://antigravity.google/cli/install.ps1 | iex; agy';
    const exportCmd =
      this.guideOs === 'unix'
        ? 'tar -czf - -C "$HOME" .gemini | base64 | tr -d "\\n"'
        : 'tar -czf "$env:TEMP\\ag-creds.tar.gz" -C "$env:USERPROFILE" .gemini; [Convert]::ToBase64String([IO.File]::ReadAllBytes("$env:TEMP\\ag-creds.tar.gz")) | Set-Clipboard; Remove-Item "$env:TEMP\\ag-creds.tar.gz"';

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
              <div class="row-between">
                <span class="muted" style="font-size:12px;font-weight:500;">
                  凭据加密存库，执行需求分析、编码与验收时临时挂载到沙箱 /tmp 并在结束后立即销毁
                </span>
                <pine-segmented
                  ariaLabel="操作系统命令切换"
                  .options=${OS_GUIDE_OPTIONS}
                  .value=${this.guideOs}
                  @change=${(e: CustomEvent<{ value: string }>) => {
                    this.guideOs = e.detail.value as 'unix' | 'windows';
                  }}
                ></pine-segmented>
              </div>

              <div class="guide-step">
                <span class="step-num">1</span>
                <div class="step-body">
                  <div>在本机安装并启动 <code class="mono">agy</code>，完成 Google 订阅登录（Pro / Ultra / Workspace Team）：</div>
                  <div class="cmd-line">
                    <code>${installCmd}</code>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() => copyToClipboard(installCmd, '安装命令')}
                    >
                      ${pineIcon('copy', 12)} 复制
                    </button>
                  </div>
                </div>
              </div>

              <div class="guide-step">
                <span class="step-num">2</span>
                <div class="step-body">
                  <div>
                    打包导出 <code class="mono">~/.gemini</code> 凭据为 Base64${this.guideOs === 'windows' ? '（自动写入剪贴板）' : ''}：
                  </div>
                  <div class="cmd-line">
                    <code>${exportCmd}</code>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() => copyToClipboard(exportCmd, '导出命令')}
                    >
                      ${pineIcon('copy', 12)} 复制
                    </button>
                  </div>
                </div>
              </div>

              <div class="guide-step">
                <span class="step-num">3</span>
                <div class="step-body">
                  <div class="file-row">
                    <span>粘贴导出的 Base64 字符串或选择 <code class="mono">.tar.gz</code> / JSON 文件：</span>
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
                </div>
              </div>
            `
          : null}

        ${authMode === 'adc'
          ? html`
              <div class="guide-step">
                <span class="step-num">1</span>
                <div class="step-body">
                  <div>在本机使用 Google Cloud CLI 获取应用默认凭据（适用于 Vertex AI / Gemini Enterprise）：</div>
                  <div class="cmd-line">
                    <code>gcloud auth application-default login</code>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      @click=${() => copyToClipboard('gcloud auth application-default login', '登录命令')}
                    >
                      ${pineIcon('copy', 12)} 复制
                    </button>
                  </div>
                </div>
              </div>
              <div class="guide-step">
                <span class="step-num">2</span>
                <div class="step-body">
                  <div class="file-row">
                    <span>上传或粘贴 <code class="mono">application_default_credentials.json</code>：</span>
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
                    rows="3"
                    placeholder='{"type": "authorized_user", "client_id": "...", ...}'
                    ?disabled=${!this.canManage}
                    .value=${this.agCredText}
                    @input=${(e: Event) => {
                      this.agCredText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
              </div>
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

        <div class="row-between">
          <span class="muted" style="font-size:12px;">
            ${authMode === 'oauth_bundle'
              ? '注：Google Antigravity 订阅按个人/席位计额度，仅限本人或合规席位使用，请勿跨多人共享同一账号。'
              : authMode === 'adc'
                ? '注：ADC 凭据将经 AES-256-GCM 加密存储，任务执行时仅临时挂载并自动启用 AGY_ADC_AUTH。'
                : '注：API Key 将经 AES-256-GCM 加密存储，按 Gemini Developer API 计费。'}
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
