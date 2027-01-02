import { LitElement, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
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
import type { PineOptionItem } from '../components/ui';
import { enginePanelSharedStyles, formatEngineVersion } from './engines/engine-panel-shared';
import { codebuddyEnvLabel } from './engines/pine-engine-codebuddy-panel';
import './engines/pine-engine-builtin-panel';
import './engines/pine-engine-codex-panel';
import './engines/pine-engine-antigravity-panel';
import './engines/pine-engine-codebuddy-panel';
import './engines/pine-engine-cursor-panel';

type ExternalEngineKey = 'codex' | 'antigravity' | 'codebuddy' | 'cursor';

const ENGINE_LABELS: Record<SystemAIEngine, string> = {
  builtin: 'Pine 内置 Harness',
  codex: 'OpenAI Codex',
  antigravity: 'Google Antigravity',
  codebuddy: 'CodeBuddy Code',
  cursor: 'Grok Build',
};

/**
 * 平台设置「AI 引擎」主面板：
 * 统一管理 Pine 内置 Harness、OpenAI Codex、Google Antigravity、CodeBuddy Code 与 Grok Build（原 Cursor）五个平级系统 AI 引擎，
 * 所有引擎（含内置 Harness）的配置均下沉至 views/engines/ 独立子组件并就地内联展开。
 */
@customElement('pine-settings-engine-panel')
export class PineSettingsEnginePanel extends LitElement {
  /** 当前草稿组织配置 */
  @property({ attribute: false }) draftSettings: OrgSettingsMap = {};
  /** 已保存生效的系统默认引擎 */
  @property({ type: String }) savedEngine: SystemAIEngine = 'builtin';
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;
  /** 五个平级系统 AI 引擎的实时就绪状态 */
  @property({ attribute: false }) enginesStatus: AIEnginesStatus | null = null;

  @state() private deletingEngine: ExternalEngineKey | '' = '';
  @state() private installingEngine: ExternalEngineKey | '' = '';
  @state() private probingVersions = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    enginePanelSharedStyles,
  ];

  private get selectedEngine(): SystemAIEngine {
    const raw = String(this.draftSettings['ai_engine'] ?? this.enginesStatus?.active_engine ?? 'builtin');
    if (raw === 'codex' || raw === 'antigravity' || raw === 'codebuddy' || raw === 'cursor') return raw;
    return 'builtin';
  }

  private emitPatch(patch: OrgSettingsMap): void {
    this.dispatchEvent(new CustomEvent<OrgSettingsMap>('draft-patch', { detail: patch, bubbles: true, composed: true }));
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(new CustomEvent<AIEnginesStatus>('engines-status-change', { detail: status, bubbles: true, composed: true }));
  }

  private buildEngineOptions(): PineOptionItem[] {
    const st = this.enginesStatus;
    const withVersion = (detail: string, installed?: boolean, version?: string): string => {
      const verText = formatEngineVersion(installed, version);
      return `${verText} · ${detail}`;
    };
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
        meta: withVersion(
          st?.codex.ready
            ? st.codex.auth_mode === 'azure'
              ? st.codex.model
                ? `Azure · ${st.codex.model}`
                : 'Azure OpenAI'
              : st.codex.auth_mode === 'api_key'
                ? st.codex.openai_project
                  ? `API Key · ${st.codex.openai_project}`
                  : st.codex.base_url
                    ? '兼容网关'
                    : 'API Key'
                : st.codex.account_email || 'ChatGPT 订阅'
            : '订阅 / Key / Azure',
          st?.codex.installed,
          st?.codex.cli_version
        ),
        tag: st?.codex.ready ? '已就绪' : '待配置',
        tagTone: st?.codex.ready ? 'ok' : 'neutral',
        icon: 'brand-openai',
        iconTone: 'primary',
      },
      {
        value: 'antigravity',
        label: 'Google Antigravity',
        meta: withVersion(
          st?.antigravity.ready
            ? st.antigravity.auth_mode === 'adc'
              ? st.antigravity.gcp_project
                ? `ADC · ${st.antigravity.gcp_project}`
                : 'GCP ADC'
              : st.antigravity.auth_mode === 'api_key'
                ? 'Gemini Key'
                : 'Google 订阅'
            : '订阅 / ADC / Key',
          st?.antigravity.installed,
          st?.antigravity.cli_version
        ),
        tag: st?.antigravity.ready ? '已就绪' : '待配置',
        tagTone: st?.antigravity.ready ? 'ok' : 'neutral',
        icon: 'brand-gemini',
        iconTone: 'info',
      },
      {
        value: 'codebuddy',
        label: 'CodeBuddy Code',
        meta: withVersion(
          st?.codebuddy?.ready
            ? `${codebuddyEnvLabel(st.codebuddy.internet_env)} · ${st.codebuddy.auth_mode === 'auth_token' ? 'Token' : 'Key'}`
            : '国内 / 海外 / 私有化',
          st?.codebuddy?.installed,
          st?.codebuddy?.cli_version
        ),
        tag: st?.codebuddy?.ready ? '已就绪' : '待配置',
        tagTone: st?.codebuddy?.ready ? 'ok' : 'neutral',
        icon: 'brand-codebuddy',
        iconTone: 'primary',
      },
      {
        value: 'cursor',
        label: 'Grok Build',
        meta: withVersion(
          st?.cursor?.ready ? (st.cursor.model ? `Key · ${st.cursor.model}` : 'API Key') : 'grok CLI · xAI / Cursor',
          st?.cursor?.installed,
          st?.cursor?.cli_version
        ),
        tag: st?.cursor?.ready ? '已就绪' : '待配置',
        tagTone: st?.cursor?.ready ? 'ok' : 'neutral',
        icon: 'brand-grok',
        iconTone: 'neutral',
      },
    ];
  }

  private async refreshEngineVersions(): Promise<void> {
    this.probingVersions = true;
    try {
      const next = await api.getAIEnginesStatus(true);
      this.emitStatus(next);
      appState.showToast('已刷新外部引擎 CLI 版本状态', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '探测引擎版本失败', 'danger');
    } finally {
      this.probingVersions = false;
    }
  }

  private async handleDeleteCredentials(engine: ExternalEngineKey): Promise<void> {
    if (!this.canManage) return;
    const label = ENGINE_LABELS[engine];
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

  private async handleInstallCLI(engine: ExternalEngineKey): Promise<void> {
    if (!this.canManage) return;
    const label = ENGINE_LABELS[engine];
    this.installingEngine = engine;
    try {
      const next = await api.installAIEngineCLI(engine);
      this.emitStatus(next);
      appState.showToast(`${label} CLI 已安装/升级并刷新版本`, 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : `${label} CLI 安装失败`, 'danger');
    } finally {
      this.installingEngine = '';
    }
  }

  override render() {
    const selected = this.selectedEngine;
    const isPendingSwitch = selected !== this.savedEngine;
    const onDelete = (e: CustomEvent<ExternalEngineKey>) => void this.handleDeleteCredentials(e.detail);
    const onInstall = (e: CustomEvent<ExternalEngineKey>) => void this.handleInstallCLI(e.detail);

    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>系统 AI 引擎</h2>
          <div class="row-gap">
            <button
              type="button"
              class="btn btn-outline btn-sm"
              ?disabled=${this.probingVersions}
              @click=${this.refreshEngineVersions}
            >
              ${pineIcon('refresh', 13)} ${this.probingVersions ? '检测中...' : '刷新版本'}
            </button>
            <span class="badge ${isPendingSwitch ? 'st-warn' : 'st-ai'}">
              ${isPendingSwitch ? `待保存切换 · ${ENGINE_LABELS[selected]}` : `当前默认 · ${ENGINE_LABELS[selected]}`}
            </span>
          </div>
        </div>

        <pine-option-group
          ariaLabel="系统 AI 引擎选择"
          .columns=${3}
          .options=${this.buildEngineOptions()}
          .value=${selected}
          ?disabled=${!this.canManage}
          @change=${(e: CustomEvent<{ value: string }>) => this.emitPatch({ ai_engine: e.detail.value })}
        ></pine-option-group>

        ${selected === 'builtin'
          ? html`
              <pine-engine-builtin-panel
                .status=${this.enginesStatus?.builtin ?? null}
                ?canManage=${this.canManage}
              ></pine-engine-builtin-panel>
            `
          : null}
        ${selected === 'codex'
          ? html`
              <pine-engine-codex-panel
                .draftSettings=${this.draftSettings}
                .status=${this.enginesStatus?.codex ?? null}
                ?canManage=${this.canManage}
                ?deleting=${this.deletingEngine === 'codex'}
                ?installing=${this.installingEngine === 'codex'}
                @delete-credentials=${onDelete}
                @install-cli=${onInstall}
              ></pine-engine-codex-panel>
            `
          : null}
        ${selected === 'antigravity'
          ? html`
              <pine-engine-antigravity-panel
                .draftSettings=${this.draftSettings}
                .status=${this.enginesStatus?.antigravity ?? null}
                ?canManage=${this.canManage}
                ?deleting=${this.deletingEngine === 'antigravity'}
                ?installing=${this.installingEngine === 'antigravity'}
                @delete-credentials=${onDelete}
                @install-cli=${onInstall}
              ></pine-engine-antigravity-panel>
            `
          : null}
        ${selected === 'codebuddy'
          ? html`
              <pine-engine-codebuddy-panel
                .draftSettings=${this.draftSettings}
                .status=${this.enginesStatus?.codebuddy ?? null}
                ?canManage=${this.canManage}
                ?deleting=${this.deletingEngine === 'codebuddy'}
                ?installing=${this.installingEngine === 'codebuddy'}
                @delete-credentials=${onDelete}
                @install-cli=${onInstall}
              ></pine-engine-codebuddy-panel>
            `
          : null}
        ${selected === 'cursor'
          ? html`
              <pine-engine-cursor-panel
                .draftSettings=${this.draftSettings}
                .status=${this.enginesStatus?.cursor ?? null}
                ?canManage=${this.canManage}
                ?deleting=${this.deletingEngine === 'cursor'}
                ?installing=${this.installingEngine === 'cursor'}
                @delete-credentials=${onDelete}
                @install-cli=${onInstall}
              ></pine-engine-cursor-panel>
            `
          : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-engine-panel': PineSettingsEnginePanel;
  }
}
