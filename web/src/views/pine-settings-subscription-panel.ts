import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AntigravityAuthMode,
  type CLIEnginesStatus,
  type CodexDeviceStartResponse,
  type OrgLLMProvider,
  type OrgSettingsMap,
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

const ENGINE_OPTIONS: readonly PineOptionItem[] = [
  {
    value: 'builtin',
    label: 'Pine 内置引擎',
    meta: 'Thin Harness · 支持 API Key 与 Codex 订阅渠道',
    tag: '默认',
    tagTone: 'primary',
    icon: 'sparkles',
    iconTone: 'ai',
  },
  {
    value: 'antigravity',
    label: 'Google Antigravity',
    meta: 'agy 官方运行时 · 个人 Pro/Ultra / Team / ADC',
    tag: '订阅 CLI',
    tagTone: 'ok',
    icon: 'brand-gemini',
    iconTone: 'info',
  },
  {
    value: 'codex',
    label: 'OpenAI Codex CLI',
    meta: 'codex 官方运行时 · ChatGPT 订阅自主编码',
    tag: '订阅 CLI',
    tagTone: 'ok',
    icon: 'brand-openai',
    iconTone: 'primary',
  },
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

const CODEX_CONNECT_MODES: readonly PineSegmentedOption[] = [
  { value: 'device', label: '设备码一键授权' },
  { value: 'import', label: '导入 auth.json' },
];

const ANTIGRAVITY_MODELS = ['gemini-4-neon', 'gemini-4-carbon', 'gemini-4-hydrogen'];
const CODEX_MODELS = ['gpt-5.3-codex', 'gpt-5.2-codex', 'o3'];

const sharedGuideStyles = css`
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
`;

async function copyToClipboard(text: string, label: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(text);
    appState.showToast(`已复制${label}`, 'success');
  } catch {
    appState.showToast('复制失败，请手动选中复制', 'warning');
  }
}

/**
 * 平台设置「AI 引擎」面板：支持在 Pine 内置引擎、Google Antigravity CLI、OpenAI Codex CLI 之间切换，
 * 并提供分步配置引导与加密凭据托管。
 */
@customElement('pine-engine-config-panel')
export class PineEngineConfigPanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 服务端返回的 CLI 引擎凭据就绪状态 */
  @property({ attribute: false }) cliStatus: CLIEnginesStatus | null = null;

  @state() private guideOs: 'unix' | 'windows' = 'unix';
  @state() private agCredText = '';
  @state() private agSaving = false;
  @state() private deletingDriver = '';

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    sharedGuideStyles,
  ];

  private get selectedEngine(): 'builtin' | 'antigravity' | 'codex' {
    const mode = String(this.draftSettings['agent_mode'] ?? 'builtin');
    const drv = String(this.draftSettings['agent_cli_driver'] ?? '');
    if (mode === 'cli' && (drv === 'antigravity' || drv === 'codex')) {
      return drv;
    }
    return 'builtin';
  }

  private get agAuthMode(): AntigravityAuthMode {
    const raw = String(this.draftSettings['antigravity_auth_mode'] ?? this.cliStatus?.antigravity.auth_mode ?? 'oauth_bundle');
    if (raw === 'adc' || raw === 'api_key') return raw;
    return 'oauth_bundle';
  }

  private get agModel(): string {
    return String(this.draftSettings['antigravity_model'] ?? this.cliStatus?.antigravity.model ?? '');
  }

  private get codexModel(): string {
    return String(this.draftSettings['codex_cli_model'] ?? this.cliStatus?.codex.model ?? '');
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

  private handleEngineChange(val: string): void {
    if (val === 'antigravity') {
      this.emitPatch({ agent_mode: 'cli', agent_cli_driver: 'antigravity' });
    } else if (val === 'codex') {
      this.emitPatch({ agent_mode: 'cli', agent_cli_driver: 'codex' });
    } else {
      this.emitPatch({ agent_mode: 'builtin', agent_cli_driver: '' });
    }
  }

  private async handleFilePick(e: Event, asBase64Archive: boolean): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    try {
      if (asBase64Archive && !file.name.toLowerCase().endsWith('.json')) {
        const buf = await file.arrayBuffer();
        const bytes = new Uint8Array(buf);
        let bin = '';
        for (let i = 0; i < bytes.length; i += 0x8000) {
          bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
        }
        this.agCredText = btoa(bin);
      } else {
        this.agCredText = await file.text();
      }
      appState.showToast(`已载入文件 ${file.name}`, 'info');
    } catch {
      appState.showToast('读取文件失败', 'danger');
    } finally {
      input.value = '';
    }
  }

  private async saveAntigravityCreds(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权配置 AI 引擎凭据', 'warning');
      return;
    }
    if (!this.agCredText.trim()) {
      appState.showToast('请先粘贴或上传凭据内容', 'warning');
      return;
    }
    this.agSaving = true;
    try {
      const next = await api.saveAntigravityCredentials({
        auth_mode: this.agAuthMode,
        credentials: this.agCredText.trim(),
        model: this.agModel.trim(),
      });
      this.agCredText = '';
      this.dispatchEvent(
        new CustomEvent<CLIEnginesStatus>('cli-status-change', {
          detail: next,
          bubbles: true,
          composed: true,
        })
      );
      appState.showToast('Antigravity 凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存凭据失败', 'danger');
    } finally {
      this.agSaving = false;
    }
  }

  private async deleteCreds(driver: 'antigravity' | 'codex'): Promise<void> {
    if (!this.canManage) return;
    const ok = await appState.confirm({
      title: `解绑 ${driver === 'antigravity' ? 'Antigravity' : 'Codex CLI'} 托管凭据？`,
      message: '解绑后将从密钥库移除已加密凭据，需重新导入后才可使用该 CLI 引擎。',
      confirmText: '确认解绑',
      tone: 'danger',
    });
    if (!ok) return;
    this.deletingDriver = driver;
    try {
      const next = await api.deleteCLIEngineCredentials(driver);
      this.dispatchEvent(
        new CustomEvent<CLIEnginesStatus>('cli-status-change', {
          detail: next,
          bubbles: true,
          composed: true,
        })
      );
      appState.showToast('已解绑托管凭据', 'info');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '解绑失败', 'danger');
    } finally {
      this.deletingDriver = '';
    }
  }

  private renderAntigravityGuide() {
    const st = this.cliStatus?.antigravity;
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
            <span style="font-weight:600;font-size:13.5px;">Google Antigravity CLI 配置</span>
            <span class="badge ${st?.configured ? 'st-ok' : 'st-warn'}">
              ${st?.configured ? '凭据已就绪' : '待配置凭据'}
            </span>
          </div>
          ${st?.configured && st.source !== 'reused_gemini_provider'
            ? html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  ?disabled=${!this.canManage || this.deletingDriver === 'antigravity'}
                  @click=${() => this.deleteCreds('antigravity')}
                >
                  解绑凭据
                </button>
              `
            : null}
        </div>

        <div class="grid-2" style="gap:12px;">
          <pine-form-field label="认证方式" flush>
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
                <span class="muted" style="font-size:12px;font-weight:500;">本机导出步骤（凭据加密存库，执行时仅临时挂载到沙箱 /tmp 并在结束后销毁）</span>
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
                  <div>在本机安装并启动 <code class="mono">agy</code>，按提示完成 Google 账号订阅登录（Pro / Ultra / Workspace Team）。</div>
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
                    打包导出 <code class="mono">~/.gemini</code> 凭据为 Base64${this.guideOs === 'windows' ? '（命令会自动写入剪贴板）' : ''}：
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
                    <span>粘贴导出的 Base64 字符串或直接选择 <code class="mono">.tar.gz</code> / JSON 文件：</span>
                    <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                      选择文件
                      <input
                        type="file"
                        accept=".gz,.tgz,.json,.txt"
                        style="display:none;"
                        ?disabled=${!this.canManage}
                        @change=${(e: Event) => this.handleFilePick(e, true)}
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
                  <div>在本机使用 Google Cloud CLI 获取应用默认凭据（适用于 GCP Vertex AI / Gemini Enterprise）：</div>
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
                        @change=${(e: Event) => this.handleFilePick(e, false)}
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
                      已检测到组织模型渠道中的 Gemini API Key，保存引擎设置后将自动复用；也可在下方填入专用 Key 覆盖。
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
            注：Google Antigravity 订阅按个人/席位计额度，仅限本人或合规席位使用，请勿跨多人共享同一账号。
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

  private renderCodexCLIGuide() {
    const st = this.cliStatus?.codex;
    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">OpenAI Codex CLI 配置</span>
            <span class="badge ${st?.configured ? 'st-ok' : 'st-warn'}">
              ${st?.configured ? '订阅凭据已就绪' : '待绑定 Codex 订阅'}
            </span>
          </div>
          <button
            type="button"
            class="btn btn-outline btn-sm"
            @click=${() =>
              this.dispatchEvent(new CustomEvent('open-codex-channel', { bubbles: true, composed: true }))}
          >
            ${pineIcon('external', 13)} ${st?.configured ? '管理 Codex 订阅渠道' : '前往绑定 Codex 订阅'}
          </button>
        </div>

        ${st?.configured
          ? html`
              <pine-alert tone="success" compact>
                已自动关联渠道「${st.provider_name || 'Codex 订阅'}」${st.account_email ? `（${st.account_email}）` : ''}，任务执行时将自动刷新令牌并安全挂载临时 auth.json。
              </pine-alert>
            `
          : html`
              <pine-alert tone="warning" compact>
                请点击右上角「前往绑定 Codex 订阅」，通过设备码一键授权或导入 <code class="mono">~/.codex/auth.json</code> 后即可启用。
              </pine-alert>
            `}

        <pine-form-field label="Codex CLI 模型（可选）" flush>
          <input
            class="input mono"
            placeholder="留空复用 Codex 订阅渠道默认模型"
            ?disabled=${!this.canManage}
            .value=${this.codexModel}
            @input=${(e: Event) => this.emitPatch({ codex_cli_model: (e.target as HTMLInputElement).value })}
          />
          <div class="model-chips">
            ${CODEX_MODELS.map(
              (m) => html`
                <button
                  type="button"
                  class="model-chip ${this.codexModel === m ? 'active' : ''}"
                  ?disabled=${!this.canManage}
                  @click=${() => this.emitPatch({ codex_cli_model: m })}
                >
                  ${m}
                </button>
              `
            )}
          </div>
        </pine-form-field>
      </div>
    `;
  }

  override render() {
    const selected = this.selectedEngine;
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>AI 编码引擎</h2>
          <span class="badge st-ai">
            ${selected === 'builtin'
              ? '内置 Thin Harness'
              : selected === 'antigravity'
                ? 'Antigravity CLI'
                : 'Codex CLI'}
          </span>
        </div>

        <pine-option-group
          ariaLabel="默认编码引擎选择"
          .options=${ENGINE_OPTIONS}
          .value=${selected}
          ?disabled=${!this.canManage}
          @change=${(e: CustomEvent<{ value: string }>) => this.handleEngineChange(e.detail.value)}
        ></pine-option-group>

        ${selected === 'antigravity' ? this.renderAntigravityGuide() : null}
        ${selected === 'codex' ? this.renderCodexCLIGuide() : null}
      </div>
    `;
  }
}

/**
 * 平台设置「模型渠道」中的 Codex 订阅绑定面板：支持 OAuth 设备码一键授权与导入本机 ~/.codex/auth.json。
 */
@customElement('pine-codex-connect-panel')
export class PineCodexConnectPanel extends LitElement {
  /** 是否具备 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;

  @state() private mode: 'device' | 'import' = 'device';
  @state() private displayName = 'OpenAI Codex 订阅';
  @state() private defaultModel = 'gpt-5.3-codex';
  @state() private isDefault = true;

  @state() private deviceStarting = false;
  @state() private deviceSession: CodexDeviceStartResponse | null = null;
  @state() private deviceStatusMsg = '';
  @state() private deviceError = '';
  private pollTimer: number | null = null;
  private pollingInFlight = false;

  @state() private authJsonText = '';
  @state() private importing = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    sharedGuideStyles,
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

  private async startDeviceFlow(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权绑定模型渠道', 'warning');
      return;
    }
    this.stopPolling();
    this.deviceStarting = true;
    this.deviceError = '';
    this.deviceStatusMsg = '';
    try {
      const res = await api.startCodexDeviceAuth();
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
      const res = await api.pollCodexDeviceAuth({
        device_auth_id: this.deviceSession.device_auth_id,
        user_code: this.deviceSession.user_code,
        display_name: this.displayName.trim(),
        default_model: this.defaultModel.trim(),
        is_default: this.isDefault,
      });
      if (res.status === 'authorized' && res.provider) {
        this.stopPolling();
        this.deviceSession = null;
        this.deviceStatusMsg = '';
        const msg = res.account_email
          ? `Codex 订阅（${res.account_email}）授权成功并已加密托管`
          : 'Codex 订阅授权成功并已加密托管';
        appState.showToast(msg, 'success');
        this.dispatchEvent(
          new CustomEvent<{ provider: OrgLLMProvider; message: string }>('codex-connected', {
            detail: { provider: res.provider, message: msg },
            bubbles: true,
            composed: true,
          })
        );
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

  private async handleAuthFilePick(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file) return;
    try {
      this.authJsonText = await file.text();
      appState.showToast(`已载入 ${file.name}`, 'info');
    } catch {
      appState.showToast('读取文件失败', 'danger');
    } finally {
      input.value = '';
    }
  }

  private async handleImportSubmit(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.canManage) {
      appState.showToast('当前角色无权绑定模型渠道', 'warning');
      return;
    }
    if (!this.authJsonText.trim()) {
      appState.showToast('请先粘贴或选择 ~/.codex/auth.json', 'warning');
      return;
    }
    this.importing = true;
    try {
      const res = await api.importCodexAuthJson({
        auth_json: this.authJsonText.trim(),
        display_name: this.displayName.trim(),
        default_model: this.defaultModel.trim(),
        is_default: this.isDefault,
      });
      this.authJsonText = '';
      const msg = res.account_email
        ? `已导入 Codex 订阅（${res.account_email}）`
        : '已加密导入 Codex 订阅凭据';
      appState.showToast(msg, 'success');
      this.dispatchEvent(
        new CustomEvent<{ provider: OrgLLMProvider; message: string }>('codex-connected', {
          detail: { provider: res.provider, message: msg },
          bubbles: true,
          composed: true,
        })
      );
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '导入失败', 'danger');
    } finally {
      this.importing = false;
    }
  }

  override render() {
    return html`
      <div class="guide-box" style="margin-top:0;">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">绑定 ChatGPT / Codex 订阅（免 API Key）</span>
            <span class="badge st-ok">自动刷新令牌</span>
          </div>
          <pine-segmented
            ariaLabel="Codex 绑定方式"
            .options=${CODEX_CONNECT_MODES}
            .value=${this.mode}
            @change=${(e: CustomEvent<{ value: string }>) => {
              this.mode = e.detail.value as 'device' | 'import';
            }}
          ></pine-segmented>
        </div>

        <div class="grid-2" style="gap:12px;">
          <pine-form-field label="渠道名称" required flush>
            <input
              class="input"
              placeholder="例如：OpenAI Codex 订阅"
              ?disabled=${!this.canManage}
              .value=${this.displayName}
              @input=${(e: Event) => {
                this.displayName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
          <pine-form-field label="默认模型" required flush>
            <input
              class="input mono"
              ?disabled=${!this.canManage}
              .value=${this.defaultModel}
              @input=${(e: Event) => {
                this.defaultModel = (e.target as HTMLInputElement).value;
              }}
            />
            <div class="model-chips">
              ${CODEX_MODELS.map(
                (m) => html`
                  <button
                    type="button"
                    class="model-chip ${this.defaultModel === m ? 'active' : ''}"
                    ?disabled=${!this.canManage}
                    @click=${() => {
                      this.defaultModel = m;
                    }}
                  >
                    ${m}
                  </button>
                `
              )}
            </div>
          </pine-form-field>
        </div>

        ${this.mode === 'device'
          ? html`
              <pine-alert tone="info" compact>
                若申请设备码提示未启用，请先在 ChatGPT → Settings → Security 开启 <strong>Device Code Authorization</strong>，或切到右侧「导入 auth.json」。
              </pine-alert>

              ${this.deviceError
                ? html`<pine-alert tone="danger" compact>${this.deviceError}</pine-alert>`
                : null}

              ${this.deviceSession
                ? html`
                    <div class="device-code-card">
                      <div class="row-between">
                        <span style="font-size:12.5px;font-weight:600;">一次性设备验证码</span>
                        <span class="badge st-ai">轮询检测中</span>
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
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            @click=${this.cancelDeviceFlow}
                          >
                            取消
                          </button>
                        </div>
                      </div>
                      <div class="muted" style="font-size:12px;">${this.deviceStatusMsg}</div>
                    </div>
                  `
                : html`
                    <div class="row-between">
                      <pine-checkbox
                        label="设为组织默认 AI 编码渠道"
                        ?checked=${this.isDefault}
                        @change=${(e: CustomEvent<{ checked: boolean }>) => {
                          this.isDefault = e.detail.checked;
                        }}
                      ></pine-checkbox>
                      <button
                        type="button"
                        class="btn btn-primary"
                        ?disabled=${!this.canManage || this.deviceStarting}
                        @click=${this.startDeviceFlow}
                      >
                        ${pineIcon('key', 14)} ${this.deviceStarting ? '正在申请设备码...' : '获取设备授权码'}
                      </button>
                    </div>
                  `}
            `
          : html`
              <form @submit=${this.handleImportSubmit} style="display:flex;flex-direction:column;gap:12px;">
                <div class="guide-step">
                  <span class="step-num">1</span>
                  <div class="step-body">
                    <div>在本机安装 Codex CLI 后执行登录命令（会自动生成 <code class="mono">~/.codex/auth.json</code>）：</div>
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
                        选择文件或粘贴 <code class="mono">~/.codex/auth.json</code>（Windows：<code class="mono">%USERPROFILE%\\.codex\\auth.json</code>）：
                      </span>
                      <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                        选择 auth.json
                        <input
                          type="file"
                          accept=".json"
                          style="display:none;"
                          ?disabled=${!this.canManage}
                          @change=${this.handleAuthFilePick}
                        />
                      </label>
                    </div>
                    <textarea
                      class="textarea mono"
                      rows="4"
                      placeholder='{"auth_mode": "chatgpt", "tokens": {"access_token": "...", "refresh_token": "..."}}'
                      ?disabled=${!this.canManage}
                      .value=${this.authJsonText}
                      @input=${(e: Event) => {
                        this.authJsonText = (e.target as HTMLTextAreaElement).value;
                      }}
                    ></textarea>
                  </div>
                </div>

                <div class="row-between">
                  <pine-checkbox
                    label="设为组织默认 AI 编码渠道"
                    ?checked=${this.isDefault}
                    @change=${(e: CustomEvent<{ checked: boolean }>) => {
                      this.isDefault = e.detail.checked;
                    }}
                  ></pine-checkbox>
                  <button
                    type="submit"
                    class="btn btn-primary"
                    ?disabled=${!this.canManage || this.importing || !this.authJsonText.trim()}
                  >
                    ${pineIcon('lock', 14)} ${this.importing ? '校验导入中...' : '校验并加密导入'}
                  </button>
                </div>
              </form>
            `}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-engine-config-panel': PineEngineConfigPanel;
    'pine-codex-connect-panel': PineCodexConnectPanel;
  }
}
