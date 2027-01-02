import { LitElement, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type CodeBuddyAuthMode,
  type CodeBuddyEngineStatus,
  type CodeBuddyInternetEnv,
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

const CODEBUDDY_AUTH_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'api_key', label: 'API Key' },
  { value: 'auth_token', label: 'Auth Token' },
];

const CODEBUDDY_ENV_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'internal', label: '国内版' },
  { value: 'global', label: '海外版' },
  { value: 'cloudhosted', label: '企业专属' },
  { value: 'selfhosted', label: '私有化' },
  { value: 'ioa', label: 'iOA' },
];

const CODEBUDDY_EFFORT_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '', label: '默认' },
  { value: 'low', label: '低' },
  { value: 'medium', label: '中' },
  { value: 'high', label: '高' },
];

/** 返回 CodeBuddy 运行环境的中文展示标签。 */
export function codebuddyEnvLabel(env: CodeBuddyInternetEnv): string {
  switch (env) {
    case 'global':
      return '海外版';
    case 'cloudhosted':
      return '企业专属';
    case 'selfhosted':
      return '私有化';
    case 'ioa':
      return 'iOA';
    default:
      return '国内版';
  }
}

function resolveCodeBuddyGuide(env: CodeBuddyInternetEnv, mode: CodeBuddyAuthMode): {
  title: string;
  steps: string[];
  linkUrl?: string;
  linkLabel?: string;
} {
  const credLabel = mode === 'auth_token' ? 'Auth Token（CODEBUDDY_AUTH_TOKEN）' : 'API Key（CODEBUDDY_API_KEY）';
  switch (env) {
    case 'global':
      return {
        title: '获取 CodeBuddy 国际版凭据',
        steps: [
          `1. 登录 CodeBuddy 国际版控制台 → 账号中心 / 开发者设置生成 ${credLabel}`,
          '2. 复制凭据粘贴至下方加密保存，支持路由 Claude / GPT / Gemini 等海外模型',
        ],
        linkUrl: 'https://www.codebuddy.ai',
        linkLabel: '打开 CodeBuddy.ai',
      };
    case 'cloudhosted':
    case 'selfhosted':
      return {
        title: `获取${codebuddyEnvLabel(env)}凭据`,
        steps: [
          '1. 向企业管理员或私有化控制台获取专属服务端点 URL（https://...）',
          `2. 在企业控制台个人令牌页面生成 ${credLabel} 并粘贴至下方加密保存`,
        ],
      };
    case 'ioa':
      return {
        title: '获取企业 iOA 版凭据',
        steps: [
          `1. 通过企业 iOA 认证体系获取 ${credLabel}`,
          '2. 确认运行沙箱所在网络可直达企业内网网关后再保存凭据',
        ],
      };
    default:
      return {
        title: '获取 CodeBuddy 国内版凭据',
        steps: [
          `1. 登录 CodeBuddy 国内版控制台 → 账号中心 / 个人访问令牌创建 ${credLabel}`,
          '2. 复制凭据粘贴至下方加密保存（也支持在企业 Token 方案页创建团队令牌）',
        ],
        linkUrl: 'https://www.codebuddy.cn',
        linkLabel: '打开 CodeBuddy.cn',
      };
  }
}

/**
 * CodeBuddy Code（WorkBuddy Code）系统引擎配置子面板：支持凭据引导、环境切换、推理深度与 CLI 安装/升级。
 */
@customElement('pine-engine-codebuddy-panel')
export class PineEngineCodeBuddyPanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** CodeBuddy 实时就绪状态 */
  @property({ attribute: false }) status: CodeBuddyEngineStatus | null = null;
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 是否正在解绑凭据 */
  @property({ type: Boolean }) deleting = false;
  /** 是否正在安装或升级 CLI */
  @property({ type: Boolean }) installing = false;

  @state() private credText = '';
  @state() private saving = false;
  @state() private customModelMode = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    enginePanelSharedStyles,
  ];

  private get authMode(): CodeBuddyAuthMode {
    const raw = String(this.draftSettings['codebuddy_auth_mode'] ?? this.status?.auth_mode ?? 'api_key');
    return raw === 'auth_token' ? 'auth_token' : 'api_key';
  }

  private get internetEnv(): CodeBuddyInternetEnv {
    const raw = String(this.draftSettings['codebuddy_internet_env'] ?? this.status?.internet_env ?? 'internal');
    if (raw === 'global' || raw === 'cloudhosted' || raw === 'selfhosted' || raw === 'ioa') return raw;
    return 'internal';
  }

  private get model(): string {
    return String(this.draftSettings['codebuddy_model'] ?? this.status?.model ?? '');
  }

  private get effort(): string {
    return String(this.draftSettings['codebuddy_reasoning_effort'] ?? this.status?.reasoning_effort ?? '');
  }

  private get baseUrl(): string {
    return String(this.draftSettings['codebuddy_base_url'] ?? this.status?.base_url ?? '');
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
      appState.showToast('请先填写 CodeBuddy Code 凭据', 'warning');
      return;
    }
    const env = this.internetEnv;
    if ((env === 'cloudhosted' || env === 'selfhosted') && !this.baseUrl.trim()) {
      appState.showToast('企业专属版或私有化部署必须填写服务端点地址', 'warning');
      return;
    }
    this.saving = true;
    try {
      const next = await api.saveCodeBuddyEngineCredentials({
        auth_mode: this.authMode,
        credentials: this.credText.trim(),
        internet_env: env,
        ...(env === 'cloudhosted' || env === 'selfhosted' ? { base_url: this.baseUrl.trim() } : {}),
        model: this.model.trim(),
        activate: false,
      });
      this.credText = '';
      this.emitStatus(next);
      appState.showToast('CodeBuddy Code 引擎凭据已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  override render() {
    const st = this.status;
    const mode = this.authMode;
    const env = this.internetEnv;
    const needEndpoint = env === 'cloudhosted' || env === 'selfhosted';
    const guide = resolveCodeBuddyGuide(env, mode);

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">CodeBuddy Code 系统引擎</span>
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
                this.dispatchEvent(new CustomEvent('install-cli', { detail: 'codebuddy', bubbles: true, composed: true })),
            })}
            ${st?.ready
              ? html`
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${!this.canManage || this.deleting}
                    @click=${() =>
                      this.dispatchEvent(new CustomEvent('delete-credentials', { detail: 'codebuddy', bubbles: true, composed: true }))}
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
                已绑定 <strong>${st.auth_mode === 'auth_token' ? 'Auth Token' : 'API Key'}</strong>
                · 环境 <code class="mono">${codebuddyEnvLabel(st.internet_env)}</code>
                ${st.base_url ? html` · <code class="mono">${st.base_url}</code>` : null}
                ${st.model ? html` · 模型 <code class="mono">${st.model}</code>` : null}
              </pine-alert>
            `
          : null}

        <div class="setup-guide">
          <div class="setup-guide-steps">
            <span class="setup-guide-title">${guide.title}</span>
            ${guide.steps.map((s) => html`<span>${s}</span>`)}
          </div>
          ${guide.linkUrl
            ? html`
                <a
                  class="btn btn-outline btn-sm"
                  href=${guide.linkUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  ${pineIcon('external', 13)} ${guide.linkLabel}
                </a>
              `
            : null}
        </div>

        <div style="display:flex;flex-direction:column;gap:12px;">
          <pine-form-field label="服务区域与部署版本" flush>
            <pine-segmented
              ariaLabel="CodeBuddy 运行环境"
              .options=${CODEBUDDY_ENV_OPTIONS}
              .value=${env}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) =>
                this.emitPatch({ codebuddy_internet_env: e.detail.value })}
            ></pine-segmented>
          </pine-form-field>

          <pine-form-field label="凭据接入方式" flush>
            <pine-segmented
              ariaLabel="CodeBuddy 认证方式"
              .options=${CODEBUDDY_AUTH_OPTIONS}
              .value=${mode}
              ?disabled=${!this.canManage}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.credText = '';
                this.emitPatch({ codebuddy_auth_mode: e.detail.value });
              }}
            ></pine-segmented>
          </pine-form-field>

          ${needEndpoint
            ? html`
                <pine-form-field label="企业服务端点 URL（必填）" flush>
                  <input
                    class="input mono"
                    placeholder="https://your-company.copilot.qq.com"
                    ?disabled=${!this.canManage}
                    .value=${this.baseUrl}
                    @input=${(e: Event) =>
                      this.emitPatch({ codebuddy_base_url: (e.target as HTMLInputElement).value })}
                  />
                </pine-form-field>
              `
            : null}

          <div class="grid-2" style="gap:12px;">
            <pine-form-field label="指定模型" flush>
              ${renderModelsSourceBadge(st?.models_source)}
              ${renderEngineModelSelect({
                value: this.model,
                options:
                  st?.available_models_by_env?.[env === 'global' ? 'global' : 'internal'] ??
                  st?.available_models ??
                  [],
                defaultLabel: '默认（由 CodeBuddy 自动选择）',
                disabled: !this.canManage,
                allowCustom: needEndpoint,
                customActive: this.customModelMode,
                customPlaceholder: '输入企业 models.json 中的模型 ID',
                onChange: (nextModel, enteringCustom) => {
                  this.customModelMode = enteringCustom;
                  this.emitPatch({ codebuddy_model: nextModel });
                },
              })}
            </pine-form-field>

            <pine-form-field label="推理强度" flush>
              <pine-segmented
                ariaLabel="CodeBuddy 推理强度"
                .options=${CODEBUDDY_EFFORT_OPTIONS}
                .value=${this.effort}
                ?disabled=${!this.canManage}
                @change=${(e: CustomEvent<{ value: string }>) =>
                  this.emitPatch({ codebuddy_reasoning_effort: e.detail.value })}
              ></pine-segmented>
            </pine-form-field>
          </div>

          <pine-form-field
            label=${mode === 'auth_token' ? 'CodeBuddy OAuth Bearer Token（CODEBUDDY_AUTH_TOKEN）' : 'CodeBuddy API Key（CODEBUDDY_API_KEY）'}
            flush
          >
            <input
              class="input mono"
              type="password"
              placeholder=${mode === 'auth_token' ? 'Bearer Token...' : 'CodeBuddy API Key...'}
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
            凭据经 AES-256-GCM 加密存库并仅经环境变量注入；只读阶段启用 <code class="mono">--permission-mode plan</code>。
          </span>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            ?disabled=${!this.canManage ||
            this.saving ||
            !this.credText.trim() ||
            (needEndpoint && !this.baseUrl.trim())}
            @click=${this.saveCreds}
          >
            ${pineIcon('lock', 13)} ${this.saving ? '加密保存中...' : '加密保存凭据'}
          </button>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-engine-codebuddy-panel': PineEngineCodeBuddyPanel;
  }
}
