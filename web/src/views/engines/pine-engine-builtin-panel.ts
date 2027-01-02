import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type BuiltinEngineStatus,
  type EngineModelOption,
  type LLMProviderType,
  type OrgLLMProvider,
} from '../../api/client';
import { appState } from '../../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../../styles/primitives';
import { pineIcon, type PineIconName } from '../../components/pine-icons';
import '../../components/ui';
import '../../components/pine-empty-state';
import { enginePanelSharedStyles, renderEngineModelSelect } from './engine-panel-shared';

interface LLMPreset {
  id: string;
  label: string;
  icon: PineIconName;
  providerType: LLMProviderType;
  baseUrl: string;
  models: string[];
}

const PROVIDER_TYPE_LABELS: Record<LLMProviderType, string> = {
  openai_compat: 'Responses API',
  openai_chat: 'Chat Completions',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
};

const LLM_PRESETS: LLMPreset[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    icon: 'brand-openai',
    providerType: 'openai_compat',
    baseUrl: 'https://api.openai.com/v1',
    models: ['gpt-6.3-astra', 'gpt-6.2-sol', 'gpt-6.1-terra', 'gpt-6-luna'],
  },
  {
    id: 'anthropic',
    label: 'Claude',
    icon: 'brand-anthropic',
    providerType: 'anthropic',
    baseUrl: 'https://api.anthropic.com',
    models: ['claude-opus-5.6', 'claude-sonnet-5.6', 'claude-fable-5.2', 'claude-haiku-5.5'],
  },
  {
    id: 'gemini',
    label: 'Gemini',
    icon: 'brand-gemini',
    providerType: 'gemini',
    baseUrl: 'https://generativelanguage.googleapis.com',
    models: ['gemini-4-carbon', 'gemini-4-neon', 'gemini-4-hydrogen', 'gemini-3.8-flash'],
  },
  {
    id: 'deepseek',
    label: 'DeepSeek',
    icon: 'brand-deepseek',
    providerType: 'openai_compat',
    baseUrl: 'https://api.deepseek.com/v1',
    models: ['deepseek-flash', 'deepseek-v4-pro', 'deepseek-chat', 'deepseek-reasoner'],
  },
  {
    id: 'qwen',
    label: '通义千问',
    icon: 'brand-qwen',
    providerType: 'openai_chat',
    baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    models: ['qwen3.8-max', 'qwen3.6-plus', 'qwen3.6-flash', 'qwen-deep-research'],
  },
  {
    id: 'zhipu',
    label: '智谱 GLM',
    icon: 'brand-zhipu',
    providerType: 'openai_chat',
    baseUrl: 'https://open.bigmodel.cn/api/paas/v4',
    models: ['glm-5.3', 'glm-5.3-flash', 'glm-5.3-flashx', 'glm-5v-turbo'],
  },
  {
    id: 'moonshot',
    label: 'Kimi',
    icon: 'brand-moonshot',
    providerType: 'openai_chat',
    baseUrl: 'https://api.moonshot.cn/v1',
    models: ['kimi-k3.1-pro', 'kimi-k3.1-pro-highspeed', 'kimi-k3.2-flash', 'kimi-k3'],
  },
  {
    id: 'ollama',
    label: 'Ollama / 本地',
    icon: 'brand-ollama',
    providerType: 'openai_chat',
    baseUrl: 'http://localhost:11434/v1',
    models: ['qwen3:32b', 'deepseek-r1:14b', 'llama4'],
  },
];

interface WebSearchCapabilityHint {
  supported: boolean;
  defaultEnabled: boolean;
  isLocal: boolean;
}

/** 判断 Base URL 是否指向本机回环或容器宿主机地址（Ollama 等本地模型）。 */
function isLocalEndpointUrl(rawUrl: string): boolean {
  const trimmed = rawUrl.trim();
  if (!trimmed) return false;
  try {
    const host = new URL(trimmed).hostname.toLowerCase();
    return host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === 'host.docker.internal';
  } catch {
    return false;
  }
}

/**
 * 与后端 ResolveWebSearchCapability 保持一致的在售主流模型内置联网搜索默认判定：
 * 支持的官方主流模型默认开启，不支持的及本地模型默认关闭（均可手动覆盖）。
 */
function resolveWebSearchHint(
  providerType: LLMProviderType,
  baseUrl: string,
  model: string
): WebSearchCapabilityHint {
  if (isLocalEndpointUrl(baseUrl)) {
    return { supported: false, defaultEnabled: false, isLocal: true };
  }
  const m = model.trim().toLowerCase();
  let host = '';
  if (baseUrl.trim()) {
    try {
      host = new URL(baseUrl.trim()).hostname.toLowerCase();
    } catch {
      host = baseUrl.trim().toLowerCase();
    }
  }

  let supported = false;
  if (host.includes('deepseek.com')) {
    supported =
      (providerType === 'openai_compat' || providerType === 'openai_chat') &&
      /^(deepseek-flash|deepseek-v4-pro|deepseek-chat|deepseek-reasoner)/.test(m);
  } else if (host.includes('dashscope') && host.includes('aliyuncs.com')) {
    supported =
      providerType === 'openai_chat' &&
      !/omni|-vl|audio/.test(m) &&
      /^(qwen4|qwen3\.[5-9]|qwen-deep-research|qwen-max|qwen-plus|qwen-flash|qwen-coder-plus)/.test(m);
  } else if (host.includes('bigmodel.cn') || host === 'api.z.ai' || host.endsWith('.z.ai')) {
    supported =
      providerType === 'openai_chat' &&
      !/^glm-[0-9]+v/.test(m) &&
      /^(glm-5($|[.-])|glm-4\.[5-9]|glm-4-plus)/.test(m);
  } else if (host.includes('moonshot.cn') || host.includes('moonshot.ai')) {
    supported = providerType === 'openai_chat' && /^kimi-k[23]/.test(m);
  } else if (providerType === 'anthropic' && (!host || host.includes('anthropic.com'))) {
    supported = /^claude-/.test(m) && /(?:^|-)(4|5)(?:$|[.-])/.test(m);
  } else if (providerType === 'gemini' && (!host || host.includes('generativelanguage.googleapis.com'))) {
    supported = /^gemini-[34]/.test(m);
  } else if (providerType === 'openai_compat' && (!host || host.includes('api.openai.com'))) {
    supported =
      /^(gpt-6|gpt-5|gpt-4\.1|gpt-4o|o4-mini)/.test(m) ||
      m === 'o3' ||
      (m.startsWith('o3-') && !m.startsWith('o3-mini'));
  }

  return { supported, defaultEnabled: supported, isLocal: false };
}

/**
 * Pine 内置 Harness 系统引擎配置子面板：
 * 管理内置 Harness 自有的模型渠道（LLM Providers）。
 */
@customElement('pine-engine-builtin-panel')
export class PineEngineBuiltinPanel extends LitElement {
  /** 内置引擎实时就绪状态 */
  @property({ attribute: false }) status: BuiltinEngineStatus | null = null;
  /** 是否具有 org:manage 权限 */
  @property({ type: Boolean }) canManage = false;

  @state() private providers: OrgLLMProvider[] = [];
  @state() private showLLMModal = false;
  @state() private llmPresetId = 'openai';
  @state() private llmType: LLMProviderType = 'openai_compat';
  @state() private llmName = 'OpenAI';
  @state() private llmBaseUrl = 'https://api.openai.com/v1';
  @state() private llmModel = 'gpt-6.3-astra';
  @state() private llmKey = '';
  @state() private llmDefault = true;
  @state() private llmWebSearch = true;
  @state() private llmWebSearchManual = false;
  @state() private llmSaving = false;
  @state() private llmTesting = false;
  @state() private llmTestResult: { ok: boolean; message: string; latencyMs: number } | null = null;
  @state() private discoveredModels: EngineModelOption[] = [];
  @state() private discoveringModels = false;
  @state() private customModelMode = false;
  @state() private rowTestingId = '';
  @state() private rowWebSearchUpdatingId = '';
  @state() private rowTestResults: Record<string, { ok: boolean; message: string; latencyMs: number }> = {};

  private discoverTimer: number | null = null;
  private discoverSeq = 0;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    enginePanelSharedStyles,
    css`
      .sub-list {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .item-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 11px 14px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface);
        font-size: 13px;
      }
      .item-main {
        display: flex;
        align-items: center;
        gap: 10px;
        min-width: 0;
        flex: 1;
      }
      .item-body {
        min-width: 0;
        flex: 1;
        display: flex;
        flex-direction: column;
        gap: 3px;
      }
      .item-title {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
      }
      .item-meta {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .item-actions {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-shrink: 0;
      }
      .ws-inline {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding-right: 4px;
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .preset-grid {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 8px;
        margin-bottom: 16px;
      }
      .preset-card {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 8px 10px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        cursor: pointer;
        text-align: left;
        font-family: var(--pine-font-sans);
        transition:
          border-color var(--pine-dur-fast) var(--pine-ease),
          background var(--pine-dur-fast) var(--pine-ease);
      }
      .preset-card:hover {
        border-color: var(--pine-border-strong);
        background: var(--pine-surface-subtle);
      }
      .preset-card.selected {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
        box-shadow: inset 0 0 0 0.5px var(--pine-primary);
      }
      .modal-setting-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 10px 12px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border-subtle);
        background: var(--pine-surface-subtle);
        margin-bottom: 12px;
      }
      @media (max-width: 720px) {
        .preset-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
        .item-row {
          flex-direction: column;
          align-items: stretch;
        }
        .item-actions {
          justify-content: flex-end;
        }
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.loadProviders();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    if (this.discoverTimer !== null) {
      window.clearTimeout(this.discoverTimer);
      this.discoverTimer = null;
    }
  }

  private async loadProviders(): Promise<void> {
    await appState.ready;
    this.providers = (await api.listLLMProviders().catch(() => [] as OrgLLMProvider[])) ?? [];
  }

  private emitStatus(status: AIEnginesStatus): void {
    this.dispatchEvent(
      new CustomEvent<AIEnginesStatus>('engines-status-change', { detail: status, bubbles: true, composed: true })
    );
  }

  private emitSecretsChange(): void {
    this.dispatchEvent(new CustomEvent('secrets-change', { bubbles: true, composed: true }));
  }

  private syncDraftWebSearchDefault(force = false): void {
    if (!force && this.llmWebSearchManual) return;
    const hint = resolveWebSearchHint(this.llmType, this.llmBaseUrl, this.llmModel);
    this.llmWebSearch = hint.defaultEnabled;
  }

  private openAddLLMModal(): void {
    const preset = LLM_PRESETS[0];
    if (preset) {
      this.selectPreset(preset);
    }
    this.llmKey = '';
    this.llmDefault = this.providers.length === 0;
    this.llmTestResult = null;
    this.discoveredModels = [];
    this.customModelMode = false;
    this.showLLMModal = true;
    this.scheduleAutoDiscoverModels();
  }

  private selectPreset(preset: LLMPreset): void {
    this.llmPresetId = preset.id;
    this.llmType = preset.providerType;
    this.llmName = preset.label;
    this.llmBaseUrl = preset.baseUrl;
    this.llmModel = preset.models[0] ?? '';
    this.llmWebSearchManual = false;
    this.discoveredModels = [];
    this.customModelMode = false;
    this.syncDraftWebSearchDefault(true);
    this.llmTestResult = null;
    this.scheduleAutoDiscoverModels();
  }

  /**
   * 凭据或端点变更时静默防抖自动拉取真实可用模型列表（无需手动点击拉取按钮）；
   * 远端端点需填写 Key 后自动触发，本机 Ollama 等回环端点无需 Key 直接触发。
   */
  private scheduleAutoDiscoverModels(): void {
    if (this.discoverTimer !== null) {
      window.clearTimeout(this.discoverTimer);
      this.discoverTimer = null;
    }
    if (!this.showLLMModal) return;
    const local = isLocalEndpointUrl(this.llmBaseUrl);
    if (!local && this.llmKey.trim().length < 8) {
      this.discoveredModels = [];
      this.discoveringModels = false;
      return;
    }
    const seq = ++this.discoverSeq;
    const reqType = this.llmType;
    const reqBase = this.llmBaseUrl.trim();
    const reqKey = this.llmKey.trim();
    this.discoverTimer = window.setTimeout(() => {
      this.discoverTimer = null;
      this.discoveringModels = true;
      void api
        .listLLMProviderModels({
          provider_type: reqType,
          base_url: reqBase,
          api_key: reqKey,
        })
        .then((res) => {
          if (seq !== this.discoverSeq) return;
          if (res.ok && res.models?.length) {
            this.discoveredModels = res.models;
            if (!res.models.some((m) => m.id === this.llmModel) && !this.customModelMode) {
              this.llmModel = res.models[0]?.id ?? this.llmModel;
              this.syncDraftWebSearchDefault();
            }
          } else {
            this.discoveredModels = [];
          }
        })
        .catch(() => {
          if (seq === this.discoverSeq) {
            this.discoveredModels = [];
          }
        })
        .finally(() => {
          if (seq === this.discoverSeq) {
            this.discoveringModels = false;
          }
        });
    }, 450);
  }

  private inferBrandIcon(p: OrgLLMProvider): PineIconName {
    const hay = `${p.display_name} ${p.base_url} ${p.default_model} ${p.provider_type}`.toLowerCase();
    if (hay.includes('anthropic') || hay.includes('claude')) return 'brand-anthropic';
    if (hay.includes('gemini') || hay.includes('googleapis')) return 'brand-gemini';
    if (hay.includes('deepseek')) return 'brand-deepseek';
    if (hay.includes('qwen') || hay.includes('dashscope') || hay.includes('千问')) return 'brand-qwen';
    if (hay.includes('glm') || hay.includes('bigmodel') || hay.includes('智谱')) return 'brand-zhipu';
    if (hay.includes('kimi') || hay.includes('moonshot')) return 'brand-moonshot';
    if (hay.includes('ollama') || hay.includes('11434')) return 'brand-ollama';
    return 'brand-openai';
  }

  private async refreshProvidersAndEngines(): Promise<void> {
    const [providers, enginesStatus] = await Promise.all([
      api.listLLMProviders().catch(() => this.providers),
      api.getAIEnginesStatus().catch(() => null),
    ]);
    this.providers = providers ?? [];
    if (enginesStatus) {
      this.emitStatus(enginesStatus);
    }
    this.emitSecretsChange();
  }

  private async testDraftLLM(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权测试或配置模型渠道', 'warning');
      return;
    }
    if (!this.llmModel.trim()) {
      appState.showToast('请先选择或填写默认模型', 'warning');
      return;
    }
    this.llmTesting = true;
    this.llmTestResult = null;
    try {
      const res = await api.testLLMProvider({
        provider_type: this.llmType,
        base_url: this.llmBaseUrl.trim(),
        default_model: this.llmModel.trim(),
        api_key: this.llmKey.trim(),
        enable_web_search: this.llmWebSearch,
      });
      this.llmTestResult = { ok: res.ok, message: res.message, latencyMs: res.latency_ms };
      appState.showToast(res.message, res.ok ? 'success' : 'danger');
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : '测试连接失败';
      this.llmTestResult = { ok: false, message: msg, latencyMs: 0 };
      appState.showToast(msg, 'danger');
    } finally {
      this.llmTesting = false;
    }
  }

  private async testSavedLLM(p: OrgLLMProvider): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权测试或配置模型渠道', 'warning');
      return;
    }
    this.rowTestingId = p.id;
    try {
      const res = await api.testLLMProvider({ provider_id: p.id });
      this.rowTestResults = {
        ...this.rowTestResults,
        [p.id]: { ok: res.ok, message: res.message, latencyMs: res.latency_ms },
      };
      appState.showToast(res.message, res.ok ? 'success' : 'danger');
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : '测试失败';
      this.rowTestResults = {
        ...this.rowTestResults,
        [p.id]: { ok: false, message: msg, latencyMs: 0 },
      };
      appState.showToast(msg, 'danger');
    } finally {
      this.rowTestingId = '';
    }
  }

  private async toggleProviderWebSearch(p: OrgLLMProvider, checked: boolean): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权修改模型渠道', 'warning');
      return;
    }
    this.rowWebSearchUpdatingId = p.id;
    try {
      const updated = await api.updateLLMProvider(p.id, { enable_web_search: checked });
      this.providers = this.providers.map((item) => (item.id === p.id ? updated : item));
      appState.showToast(checked ? '已开启内置联网搜索' : '已关闭内置联网搜索', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '更新联网搜索开关失败', 'danger');
    } finally {
      this.rowWebSearchUpdatingId = '';
    }
  }

  private async addLLMProvider(): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权添加模型渠道', 'warning');
      return;
    }
    if (!this.llmName.trim() || !this.llmModel.trim()) {
      appState.showToast('请填写渠道名称与默认模型', 'warning');
      return;
    }
    this.llmSaving = true;
    try {
      await api.createLLMProvider({
        provider_type: this.llmType,
        display_name: this.llmName.trim(),
        base_url: this.llmBaseUrl.trim(),
        default_model: this.llmModel.trim(),
        api_key: this.llmKey.trim(),
        is_default: this.llmDefault,
        enable_web_search: this.llmWebSearch,
      });
      this.showLLMModal = false;
      this.llmKey = '';
      this.llmWebSearchManual = false;
      await this.refreshProvidersAndEngines();
      appState.showToast('模型渠道已保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存模型渠道失败', 'danger');
    } finally {
      this.llmSaving = false;
    }
  }

  private async removeLLMProvider(id: string): Promise<void> {
    if (!this.canManage) {
      appState.showToast('当前角色无权删除模型渠道', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: '删除该 AI 模型渠道？',
      message: '删除后依赖此渠道的项目将回退到组织默认渠道，此操作不可恢复。',
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.deleteLLMProvider(id);
      await this.refreshProvidersAndEngines();
      appState.showToast('已删除模型渠道', 'info');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '删除失败', 'danger');
    }
  }

  private renderAddLLMModal() {
    const wsHint = resolveWebSearchHint(this.llmType, this.llmBaseUrl, this.llmModel);
    const wsBadgeLabel = wsHint.supported ? '原生支持' : wsHint.isLocal ? '本地默认关闭' : '默认关闭';
    const wsBadgeCls = wsHint.supported ? 'st-ok' : 'st-neutral';
    const presetModels: EngineModelOption[] = (
      LLM_PRESETS.find((x) => x.id === this.llmPresetId)?.models ?? []
    ).map((m) => ({ id: m, label: m }));
    const effectiveModelOptions = this.discoveredModels.length > 0 ? this.discoveredModels : presetModels;

    return html`
      <pine-modal
        ?open=${this.showLLMModal}
        heading="添加模型渠道"
        size="lg"
        @close=${() => {
          this.showLLMModal = false;
        }}
      >
        <div class="preset-grid">
          ${LLM_PRESETS.map(
            (preset) => html`
              <button
                type="button"
                class="preset-card ${this.llmPresetId === preset.id ? 'selected' : ''}"
                @click=${() => this.selectPreset(preset)}
              >
                <span class="brand-tile" style="width:28px;height:28px;border-radius:7px;">
                  ${pineIcon(preset.icon, 15)}
                </span>
                <div style="min-width:0;flex:1;">
                  <div style="font-size:12.5px;font-weight:600;color:var(--pine-text);">${preset.label}</div>
                  <div class="mono muted truncate" style="font-size:10.5px;">${preset.models[0]}</div>
                </div>
              </button>
            `
          )}
        </div>

        <div class="grid-2" style="gap:12px;margin-bottom:12px;">
          <pine-form-field label="协议类型" flush>
            <select
              class="select"
              .value=${this.llmType}
              @change=${(e: Event) => {
                this.llmType = (e.target as HTMLSelectElement).value as LLMProviderType;
                this.syncDraftWebSearchDefault();
                this.scheduleAutoDiscoverModels();
              }}
            >
              <option value="openai_compat">OpenAI Responses API / 兼容</option>
              <option value="openai_chat">OpenAI Chat Completions API / 兼容</option>
              <option value="anthropic">Anthropic Messages</option>
              <option value="gemini">Google Gemini</option>
            </select>
          </pine-form-field>
          <pine-form-field label="渠道名称" required flush>
            <input
              class="input"
              required
              placeholder="例如：OpenAI 主力渠道"
              .value=${this.llmName}
              @input=${(e: Event) => {
                this.llmName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>
        </div>

        <div class="grid-2" style="gap:12px;margin-bottom:12px;">
          <pine-form-field label="Base URL" flush>
            <input
              class="input mono"
              .value=${this.llmBaseUrl}
              @input=${(e: Event) => {
                this.llmBaseUrl = (e.target as HTMLInputElement).value;
                this.syncDraftWebSearchDefault();
                this.scheduleAutoDiscoverModels();
              }}
            />
          </pine-form-field>
          <pine-form-field label="API Key" flush>
            <input
              class="input mono"
              type="password"
              placeholder="sk-..."
              .value=${this.llmKey}
              @input=${(e: Event) => {
                this.llmKey = (e.target as HTMLInputElement).value;
                this.scheduleAutoDiscoverModels();
              }}
            />
          </pine-form-field>
        </div>

        <div style="margin-bottom:14px;">
          <pine-form-field label="默认模型" required flush>
            ${this.discoveringModels
              ? html`<span slot="extra" class="muted" style="font-size:11.5px;">正在自动同步可用模型...</span>`
              : this.discoveredModels.length > 0
                ? html`<span slot="extra" class="badge st-ok tnum">已自动同步 ${this.discoveredModels.length} 个模型</span>`
                : null}
            ${renderEngineModelSelect({
              value: this.llmModel,
              options: effectiveModelOptions,
              defaultLabel: '请选择默认模型',
              disabled: !this.canManage,
              allowCustom: true,
              customActive: this.customModelMode,
              customPlaceholder: '输入自定义模型标识',
              onChange: (nextModel, enteringCustom) => {
                this.customModelMode = enteringCustom;
                this.llmModel = nextModel;
                this.syncDraftWebSearchDefault();
              },
            })}
          </pine-form-field>
        </div>

        <div class="modal-setting-row">
          <div class="row-gap">
            <span style="font-weight:500;font-size:13px;">模型内置联网搜索</span>
            <span class="badge ${wsBadgeCls}">${wsBadgeLabel}</span>
          </div>
          <pine-switch
            ariaLabel="模型内置联网搜索"
            ?checked=${this.llmWebSearch}
            ?disabled=${!this.canManage}
            @change=${(e: CustomEvent<{ checked: boolean }>) => {
              this.llmWebSearch = e.detail.checked;
              this.llmWebSearchManual = true;
            }}
          ></pine-switch>
        </div>

        ${this.llmTestResult
          ? html`
              <pine-alert tone=${this.llmTestResult.ok ? 'success' : 'danger'} compact>
                ${this.llmTestResult.message}
              </pine-alert>
            `
          : null}

        <pine-checkbox
          slot="footer-left"
          label="设为默认模型渠道"
          ?checked=${this.llmDefault}
          @change=${(e: CustomEvent<{ checked: boolean }>) => {
            this.llmDefault = e.detail.checked;
          }}
        ></pine-checkbox>

        <button
          slot="footer"
          type="button"
          class="btn btn-outline"
          ?disabled=${this.llmTesting || !this.canManage}
          @click=${this.testDraftLLM}
        >
          ${pineIcon('refresh', 14)} ${this.llmTesting ? '测试中...' : '测试连接'}
        </button>
        <button
          slot="footer"
          type="button"
          class="btn btn-primary"
          ?disabled=${this.llmSaving || !this.canManage}
          @click=${this.addLLMProvider}
        >
          ${pineIcon('check', 14)} ${this.llmSaving ? '保存中...' : '保存渠道'}
        </button>
      </pine-modal>
    `;
  }

  override render() {
    const st = this.status;

    return html`
      <div class="guide-box">
        <div class="row-between">
          <div class="row-gap">
            <span style="font-weight:600;font-size:13.5px;">Pine 内置 Harness · 模型渠道</span>
            <span class="badge ${st?.ready ? 'st-ok' : 'st-warn'}">
              ${st?.ready ? `${st.provider_name} · ${st.model}` : '待配置模型渠道'}
            </span>
            <span class="badge st-neutral tnum">${this.providers.length} 个渠道</span>
          </div>
          ${this.canManage
            ? html`
                <button type="button" class="btn btn-primary btn-sm" @click=${this.openAddLLMModal}>
                  ${pineIcon('plus', 13)} 添加模型渠道
                </button>
              `
            : null}
        </div>

        ${this.providers.length === 0
          ? html`
              <pine-empty-state compact icon="sparkles" title="尚未配置模型渠道">
                ${this.canManage
                  ? html`
                      <button
                        slot="action"
                        type="button"
                        class="btn btn-primary btn-sm"
                        @click=${this.openAddLLMModal}
                      >
                        ${pineIcon('plus', 13)} 添加模型渠道
                      </button>
                    `
                  : null}
              </pine-empty-state>
            `
          : html`
              <div class="sub-list">
                ${this.providers.map((p) => {
                  const tr = this.rowTestResults[p.id];
                  return html`
                    <div class="item-row">
                      <div class="item-main">
                        <span class="brand-tile" style="width:30px;height:30px;border-radius:7px;flex-shrink:0;">
                          ${pineIcon(this.inferBrandIcon(p), 15)}
                        </span>
                        <div class="item-body">
                          <div class="item-title">
                            <span style="font-weight:600;">${p.display_name}</span>
                            ${p.is_default ? html`<span class="badge st-info">默认</span>` : null}
                            <span class="badge st-neutral">${PROVIDER_TYPE_LABELS[p.provider_type] ?? p.provider_type}</span>
                            ${tr
                              ? html`
                                  <span class="badge ${tr.ok ? 'st-ok' : 'st-err'} tnum" title=${tr.message}>
                                    ${tr.ok ? `连通 · ${tr.latencyMs}ms` : '连接失败'}
                                  </span>
                                `
                              : null}
                          </div>
                          <div class="item-meta">
                            <code class="mono">${p.default_model}</code>
                            <span>·</span>
                            <span class="mono truncate">${p.base_url || '默认官方端点'}</span>
                          </div>
                        </div>
                      </div>
                      <div class="item-actions">
                        <span class="ws-inline">
                          <span>联网</span>
                          <pine-switch
                            ariaLabel="内置联网搜索"
                            ?checked=${p.enable_web_search}
                            ?disabled=${!this.canManage || this.rowWebSearchUpdatingId === p.id}
                            @change=${(e: CustomEvent<{ checked: boolean }>) =>
                              this.toggleProviderWebSearch(p, e.detail.checked)}
                          ></pine-switch>
                        </span>
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          ?disabled=${this.rowTestingId === p.id || !this.canManage}
                          @click=${() => this.testSavedLLM(p)}
                        >
                          ${this.rowTestingId === p.id ? '测试中...' : '测试'}
                        </button>
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          ?disabled=${!this.canManage}
                          @click=${() => this.removeLLMProvider(p.id)}
                        >
                          删除
                        </button>
                      </div>
                    </div>
                  `;
                })}
              </div>
            `}
      </div>

      ${this.renderAddLLMModal()}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-engine-builtin-panel': PineEngineBuiltinPanel;
  }
}
