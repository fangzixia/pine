import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type LLMProviderType,
  type OrgLLMProvider,
  type OrgSettingsMap,
  type SecretMeta,
} from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import { pineIcon, type PineIconName } from '../components/pine-icons';
import '../components/ui';
import type { PineOptionItem, PineSegmentedOption } from '../components/ui';
import '../components/templates';
import type { PineSettingsNavItem } from '../components/templates';
import './pine-settings-integrations-panel';
import './pine-settings-engine-panel';

const CONCURRENCY_OPTIONS: readonly PineSegmentedOption[] = [
  { value: '1', label: '1 并发' },
  { value: '2', label: '2 并发' },
  { value: '3', label: '3 并发' },
  { value: '5', label: '5 并发' },
];

const THEME_OPTIONS: readonly PineOptionItem[] = [
  { value: 'light', label: '浅色模式', meta: '明亮清晰，适合日间办公', icon: 'sun', iconTone: 'warn' },
  { value: 'dark', label: '深色模式', meta: '沉稳深海蓝，低眩光护眼', icon: 'moon', iconTone: 'primary' },
];

type SettingsSection =
  | 'engine'
  | 'llm'
  | 'runtime'
  | 'secrets'
  | 'notifications'
  | 'mcp'
  | 'audit'
  | 'appearance';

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
    supported = /^(gpt-6|gpt-5|gpt-4\.1|gpt-4o|o4-mini)/.test(m) || m === 'o3' || (m.startsWith('o3-') && !m.startsWith('o3-mini'));
  }

  return { supported, defaultEnabled: supported, isLocal: false };
}

/**
 * 平台设置视图（左侧纵向菜单：AI 引擎/模型渠道/运行环境/密钥库/外部通知渠道/MCP 外部工具/操作审计/外观）。
 */
@customElement('pine-settings-view')
export class PineSettingsView extends LitElement {
  @state() private section: SettingsSection = 'engine';
  @state() private savedSettings: OrgSettingsMap = {};
  @state() private draftSettings: OrgSettingsMap = {};
  @state() private savingSettings = false;

  @state() private providers: OrgLLMProvider[] = [];
  @state() private secrets: SecretMeta[] = [];
  @state() private enginesStatus: AIEnginesStatus | null = null;

  @state() private llmPresetId = 'openai';
  @state() private llmType: LLMProviderType = 'openai_compat';
  @state() private llmName = 'OpenAI';
  @state() private llmBaseUrl = 'https://api.openai.com/v1';
  @state() private llmModel = 'gpt-6.3-astra';
  @state() private llmKey = '';
  @state() private llmDefault = true;
  @state() private llmWebSearch = true;
  @state() private llmWebSearchManual = false;
  @state() private llmTesting = false;
  @state() private llmTestResult: { ok: boolean; message: string; latencyMs: number } | null = null;
  @state() private rowTestingId = '';
  @state() private rowWebSearchUpdatingId = '';
  @state() private rowTestResults: Record<string, { ok: boolean; message: string; latencyMs: number }> = {};

  @state() private secretName = '';
  @state() private secretVal = '';

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .setting-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        padding: 13px 0;
        border-bottom: 1px solid var(--pine-border-subtle);
      }
      .setting-row:last-child {
        border-bottom: none;
        padding-bottom: 0;
      }
      .setting-row:first-of-type {
        padding-top: 2px;
      }
      .range-wrap {
        display: flex;
        align-items: center;
        gap: 12px;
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
        background: var(--pine-surface-subtle);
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
      input[type='range'] {
        accent-color: var(--pine-primary);
        width: 170px;
        cursor: pointer;
      }
      @media (max-width: 720px) {
        .preset-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
    `,
  ];

  private readonly onAppStateChange = (): void => {
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onAppStateChange);
    void this.load();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  private async load(): Promise<void> {
    // 权限点来自 /auth/me，必须等首次认证引导完成再判定，避免视图挂载早于登录态就绪。
    await appState.ready;
    try {
      const canSecret = appState.can('secret:manage');
      const [settings, providers, secrets, enginesStatus] = await Promise.all([
        api.getOrgSettings(),
        api.listLLMProviders(),
        canSecret ? api.listSecrets().catch(() => [] as SecretMeta[]) : Promise.resolve([] as SecretMeta[]),
        api.getAIEnginesStatus().catch(() => null),
      ]);
      const base: OrgSettingsMap = {
        auto_fix_tests: true,
        auto_preview: true,
        task_timeout_min: 20,
        max_concurrency: 3,
        ai_engine: 'builtin',
        codex_auth_mode: 'oauth',
        codex_model: '',
        codex_base_url: '',
        codex_openai_org: '',
        codex_openai_project: '',
        codex_azure_api_version: '',
        antigravity_auth_mode: 'oauth_bundle',
        antigravity_model: '',
        antigravity_gcp_project: '',
        antigravity_gcp_location: 'global',
        ...settings,
      };
      this.savedSettings = { ...base };
      this.draftSettings = { ...base };
      this.providers = providers ?? [];
      this.secrets = secrets ?? [];
      this.enginesStatus = enginesStatus;
    } catch {
      appState.showToast('加载平台设置失败', 'danger');
    }
  }

  private get isDirty(): boolean {
    return JSON.stringify(this.savedSettings) !== JSON.stringify(this.draftSettings);
  }

  private patchDraft(patch: OrgSettingsMap): void {
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权修改平台设置', 'warning');
      return;
    }
    this.draftSettings = { ...this.draftSettings, ...patch };
  }

  private discardDraft(): void {
    this.draftSettings = { ...this.savedSettings };
  }

  private async saveDraft(): Promise<void> {
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权修改平台设置', 'warning');
      return;
    }
    this.savingSettings = true;
    try {
      await api.updateOrgSettings(this.draftSettings);
      this.savedSettings = { ...this.draftSettings };
      this.enginesStatus = await api.getAIEnginesStatus().catch(() => this.enginesStatus);
      appState.showToast('平台配置已保存生效', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.savingSettings = false;
    }
  }

  private syncDraftWebSearchDefault(force = false): void {
    if (!force && this.llmWebSearchManual) return;
    const hint = resolveWebSearchHint(this.llmType, this.llmBaseUrl, this.llmModel);
    this.llmWebSearch = hint.defaultEnabled;
  }

  private selectPreset(preset: LLMPreset): void {
    this.llmPresetId = preset.id;
    this.llmType = preset.providerType;
    this.llmName = preset.label;
    this.llmBaseUrl = preset.baseUrl;
    this.llmModel = preset.models[0] ?? '';
    this.llmWebSearchManual = false;
    this.syncDraftWebSearchDefault(true);
    this.llmTestResult = null;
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

  private async testDraftLLM(): Promise<void> {
    if (!appState.can('org:manage')) {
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
    if (!appState.can('org:manage')) {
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

  private async refreshProvidersAndEngines(): Promise<void> {
    const [providers, enginesStatus] = await Promise.all([
      api.listLLMProviders().catch(() => this.providers),
      api.getAIEnginesStatus().catch(() => this.enginesStatus),
    ]);
    this.providers = providers ?? [];
    this.enginesStatus = enginesStatus;
    if (appState.can('secret:manage')) {
      this.secrets = await api.listSecrets().catch(() => this.secrets);
    }
  }

  private async toggleProviderWebSearch(p: OrgLLMProvider, checked: boolean): Promise<void> {
    if (!appState.can('org:manage')) {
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

  private async addLLMProvider(e: Event): Promise<void> {
    e.preventDefault();
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权添加模型渠道', 'warning');
      return;
    }
    if (!this.llmName.trim() || !this.llmModel.trim()) return;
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
      this.llmName = '';
      this.llmKey = '';
      this.llmWebSearchManual = false;
      await this.refreshProvidersAndEngines();
      appState.showToast('模型渠道已保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存模型渠道失败', 'danger');
    }
  }

  private async removeLLMProvider(id: string): Promise<void> {
    if (!appState.can('org:manage')) {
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
    } catch {
      appState.showToast('删除失败', 'danger');
    }
  }

  private async addSecret(e: Event): Promise<void> {
    e.preventDefault();
    if (!appState.can('secret:manage')) {
      appState.showToast('当前角色无权创建密钥', 'warning');
      return;
    }
    if (!this.secretName.trim() || !this.secretVal.trim()) return;
    try {
      await api.upsertSecret({ scope: 'org', name: this.secretName.trim(), value: this.secretVal });
      this.secretName = '';
      this.secretVal = '';
      this.secrets = await api.listSecrets();
      appState.showToast('密钥已加密存储', 'success');
    } catch {
      appState.showToast('保存密钥失败', 'danger');
    }
  }

  override render() {
    const autoFix = Boolean(this.draftSettings['auto_fix_tests']);
    const autoPreview = Boolean(this.draftSettings['auto_preview']);
    const timeoutMin = Number(this.draftSettings['task_timeout_min'] ?? 20);
    const maxConc = Number(this.draftSettings['max_concurrency'] ?? 3);
    const canOrgManage = appState.can('org:manage');
    const canSecretManage = appState.can('secret:manage');

    const navItems: PineSettingsNavItem[] = [
      { id: 'engine', label: 'AI 引擎', icon: 'cpu' },
      { id: 'llm', label: '模型渠道', icon: 'sparkles', badge: this.providers.length ? String(this.providers.length) : undefined },
      { id: 'runtime', label: '运行环境', icon: 'box' },
      { id: 'secrets', label: '密钥库', icon: 'key', badge: this.secrets.length ? String(this.secrets.length) : undefined },
      { id: 'notifications', label: '外部通知渠道', icon: 'bell' },
      { id: 'mcp', label: 'MCP 外部工具', icon: 'globe' },
      { id: 'audit', label: '操作审计', icon: 'file-text' },
      { id: 'appearance', label: '外观', icon: 'sun' },
    ];

    return html`
      <pine-settings-layout
        heading="平台设置"
        .navItems=${navItems}
        .activeId=${this.section}
        @nav-change=${(e: CustomEvent<{ id: string }>) => {
          this.section = e.detail.id as SettingsSection;
        }}
      >
        ${this.section === 'engine'
          ? html`
              <pine-settings-engine-panel
                .draftSettings=${this.draftSettings}
                ?canManage=${canOrgManage}
                .enginesStatus=${this.enginesStatus}
                @draft-patch=${(e: CustomEvent<OrgSettingsMap>) => this.patchDraft(e.detail)}
                @engines-status-change=${(e: CustomEvent<AIEnginesStatus>) => {
                  const next = e.detail;
                  this.enginesStatus = next;
                  const ag = next.antigravity;
                  const cx = next.codex;
                  const syncedPatch: OrgSettingsMap = {
                    codex_auth_mode: cx.auth_mode,
                    ...(cx.base_url !== undefined ? { codex_base_url: cx.base_url } : {}),
                    ...(cx.openai_org !== undefined ? { codex_openai_org: cx.openai_org } : {}),
                    ...(cx.openai_project !== undefined ? { codex_openai_project: cx.openai_project } : {}),
                    ...(cx.azure_api_version !== undefined ? { codex_azure_api_version: cx.azure_api_version } : {}),
                    antigravity_auth_mode: ag.auth_mode,
                    ...(ag.gcp_project !== undefined ? { antigravity_gcp_project: ag.gcp_project } : {}),
                    ...(ag.gcp_location ? { antigravity_gcp_location: ag.gcp_location } : {}),
                  };
                  this.savedSettings = { ...this.savedSettings, ...syncedPatch };
                  this.draftSettings = { ...this.draftSettings, ...syncedPatch };
                  if (canSecretManage) {
                    void api.listSecrets().then((s) => {
                      this.secrets = s ?? [];
                    });
                  }
                }}
                @open-llm-channels=${() => {
                  this.section = 'llm';
                }}
              ></pine-settings-engine-panel>

              <div class="card card-pad">
                <div class="section-head">
                  <h2>开发与测试策略</h2>
                </div>
                <div class="setting-row">
                  <span style="font-weight:500;font-size:13.5px;">测试失败自动修复</span>
                  <pine-switch
                    ariaLabel="测试失败自动修复"
                    ?checked=${autoFix}
                    ?disabled=${!canOrgManage}
                    @change=${(e: CustomEvent<{ checked: boolean }>) =>
                      this.patchDraft({ auto_fix_tests: e.detail.checked })}
                  ></pine-switch>
                </div>
                <div class="setting-row">
                  <span style="font-weight:500;font-size:13.5px;">验收阶段自动拉起预览环境</span>
                  <pine-switch
                    ariaLabel="自动拉起预览环境"
                    ?checked=${autoPreview}
                    ?disabled=${!canOrgManage}
                    @change=${(e: CustomEvent<{ checked: boolean }>) =>
                      this.patchDraft({ auto_preview: e.detail.checked })}
                  ></pine-switch>
                </div>
                <div class="setting-row">
                  <span style="font-weight:500;font-size:13.5px;">单轮任务超时时间</span>
                  <div class="range-wrap">
                    <input
                      type="range"
                      min="5"
                      max="60"
                      step="5"
                      ?disabled=${!canOrgManage}
                      .value=${String(timeoutMin)}
                      @input=${(e: Event) =>
                        this.patchDraft({ task_timeout_min: Number((e.target as HTMLInputElement).value) })}
                    />
                    <span class="mono tnum" style="font-weight:600;min-width:54px;text-align:right;">
                      ${timeoutMin} 分钟
                    </span>
                  </div>
                </div>
              </div>
            `
          : null}

        ${this.section === 'llm'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>自有模型渠道</h2>
                </div>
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

                <form @submit=${this.addLLMProvider}>
                  <div class="grid-3" style="gap:12px;">
                    <pine-form-field label="协议类型" flush>
                      <select
                        class="select"
                        .value=${this.llmType}
                        @change=${(e: Event) => {
                          this.llmType = (e.target as HTMLSelectElement).value as LLMProviderType;
                          this.syncDraftWebSearchDefault();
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
                    <pine-form-field label="默认模型" required flush>
                      <input
                        class="input mono"
                        required
                        .value=${this.llmModel}
                        @input=${(e: Event) => {
                          this.llmModel = (e.target as HTMLInputElement).value;
                          this.syncDraftWebSearchDefault();
                        }}
                      />
                    </pine-form-field>
                  </div>

                  <div class="model-chips" style="margin-bottom:14px;">
                    ${(LLM_PRESETS.find((x) => x.id === this.llmPresetId)?.models ?? []).map(
                      (m) => html`
                        <button
                          type="button"
                          class="model-chip ${this.llmModel === m ? 'active' : ''}"
                          @click=${() => {
                            this.llmModel = m;
                            this.syncDraftWebSearchDefault();
                          }}
                        >
                          ${m}
                        </button>
                      `
                    )}
                  </div>

                  <div class="grid-2" style="gap:12px;margin-bottom:14px;">
                    <pine-form-field label="Base URL" flush>
                      <input
                        class="input mono"
                        .value=${this.llmBaseUrl}
                        @input=${(e: Event) => {
                          this.llmBaseUrl = (e.target as HTMLInputElement).value;
                          this.syncDraftWebSearchDefault();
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
                        }}
                      />
                    </pine-form-field>
                  </div>

                  ${(() => {
                    const wsHint = resolveWebSearchHint(this.llmType, this.llmBaseUrl, this.llmModel);
                    const badgeLabel = wsHint.supported
                      ? '原生支持'
                      : wsHint.isLocal
                        ? '本地默认关闭'
                        : '默认关闭';
                    const badgeCls = wsHint.supported ? 'st-ok' : 'st-neutral';
                    return html`
                      <div class="setting-row" style="padding:10px 0 14px;margin-bottom:14px;">
                        <div class="row-gap">
                          <span style="font-weight:500;font-size:13.5px;">模型内置联网搜索</span>
                          <span class="badge ${badgeCls}">${badgeLabel}</span>
                        </div>
                        <pine-switch
                          ariaLabel="模型内置联网搜索"
                          ?checked=${this.llmWebSearch}
                          ?disabled=${!canOrgManage}
                          @change=${(e: CustomEvent<{ checked: boolean }>) => {
                            this.llmWebSearch = e.detail.checked;
                            this.llmWebSearchManual = true;
                          }}
                        ></pine-switch>
                      </div>
                    `;
                  })()}

                  ${this.llmTestResult
                    ? html`
                        <pine-alert
                          tone=${this.llmTestResult.ok ? 'success' : 'danger'}
                          compact
                          style="margin-bottom:14px;"
                        >
                          ${this.llmTestResult.message}
                        </pine-alert>
                      `
                    : null}

                  <div class="row-between">
                    <pine-checkbox
                      label="设为组织默认 AI 编码渠道"
                      ?checked=${this.llmDefault}
                      @change=${(e: CustomEvent<{ checked: boolean }>) => {
                        this.llmDefault = e.detail.checked;
                      }}
                    ></pine-checkbox>
                    <div class="row-gap">
                      <button
                        type="button"
                        class="btn btn-outline"
                        ?disabled=${this.llmTesting || !canOrgManage}
                        @click=${this.testDraftLLM}
                      >
                        ${pineIcon('refresh', 14)} ${this.llmTesting ? '测试中...' : '测试连接'}
                      </button>
                      <button type="submit" class="btn btn-primary" ?disabled=${!canOrgManage}>
                        ${pineIcon('check', 14)} 保存渠道
                      </button>
                    </div>
                  </div>
                </form>
              </div>

              <pine-data-table
                ?empty=${this.providers.length === 0}
                emptyIcon="sparkles"
                emptyTitle="暂无自定义模型渠道"
              >
                <div slot="header" class="card-header">
                  <span style="font-weight:600;">已配置模型渠道</span>
                  <span class="badge st-neutral tnum">${this.providers.length} 个</span>
                </div>
                <table class="pine-table">
                  <thead>
                    <tr>
                      <th>渠道名称</th>
                      <th>协议</th>
                      <th>默认模型</th>
                      <th>联网搜索</th>
                      <th>Endpoint</th>
                      <th>连通状态</th>
                      <th style="text-align:right;">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${this.providers.map((p) => {
                      const tr = this.rowTestResults[p.id];
                      return html`
                        <tr>
                          <td>
                            <div class="row-gap">
                              <span class="brand-tile" style="width:28px;height:28px;border-radius:7px;">
                                ${pineIcon(this.inferBrandIcon(p), 15)}
                              </span>
                              <span style="font-weight:600;">${p.display_name}</span>
                              ${p.is_default ? html`<span class="badge st-info">默认</span>` : null}
                            </div>
                          </td>
                          <td>
                            <span class="badge st-neutral">${PROVIDER_TYPE_LABELS[p.provider_type] ?? p.provider_type}</span>
                          </td>
                          <td class="mono">${p.default_model}</td>
                          <td>
                            <pine-switch
                              ariaLabel="内置联网搜索"
                              ?checked=${p.enable_web_search}
                              ?disabled=${!canOrgManage || this.rowWebSearchUpdatingId === p.id}
                              @change=${(e: CustomEvent<{ checked: boolean }>) =>
                                this.toggleProviderWebSearch(p, e.detail.checked)}
                            ></pine-switch>
                          </td>
                          <td class="mono muted" style="font-size:12px;">${p.base_url || '默认官方端点'}</td>
                          <td>
                            ${tr
                              ? html`
                                  <span class="badge ${tr.ok ? 'st-ok' : 'st-err'} tnum" title=${tr.message}>
                                    ${tr.ok ? `连通 · ${tr.latencyMs}ms` : '失败'}
                                  </span>
                                `
                              : html`<span class="badge st-neutral">未测试</span>`}
                          </td>
                          <td style="text-align:right;">
                            <div class="row-gap" style="justify-content:flex-end;">
                              <button
                                type="button"
                                class="btn btn-outline btn-sm"
                                ?disabled=${this.rowTestingId === p.id || !canOrgManage}
                                @click=${() => this.testSavedLLM(p)}
                              >
                                ${this.rowTestingId === p.id ? '测试中...' : '测试'}
                              </button>
                              <button
                                type="button"
                                class="btn btn-danger btn-sm"
                                ?disabled=${!canOrgManage}
                                @click=${() => this.removeLLMProvider(p.id)}
                              >
                                删除
                              </button>
                            </div>
                          </td>
                        </tr>
                      `;
                    })}
                  </tbody>
                </table>
              </pine-data-table>
            `
          : null}

        ${this.section === 'runtime'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>沙箱隔离策略</h2>
                  <span class="badge st-ok">平台统一管控</span>
                </div>
                <div class="setting-row">
                  <span style="font-weight:500;font-size:13.5px;">最大并发 Worker 数</span>
                  <pine-segmented
                    ariaLabel="最大并发 Worker 数"
                    .options=${CONCURRENCY_OPTIONS}
                    .value=${String(maxConc)}
                    ?disabled=${!canOrgManage}
                    @change=${(e: CustomEvent<{ value: string }>) =>
                      this.patchDraft({ max_concurrency: Number(e.detail.value) })}
                  ></pine-segmented>
                </div>
              </div>
            `
          : null}

        ${this.section === 'secrets'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>组织级加密密钥库</h2>
                  <span class="badge st-ok mono">AES-256-GCM</span>
                </div>
                ${canSecretManage
                  ? html`
                      <form @submit=${this.addSecret} class="row-gap" style="margin-bottom:16px;">
                        <input
                          class="input mono"
                          style="width:220px;"
                          placeholder="密钥标识（如 GITHUB_TOKEN）"
                          .value=${this.secretName}
                          @input=${(e: Event) => {
                            this.secretName = (e.target as HTMLInputElement).value;
                          }}
                        />
                        <input
                          class="input mono"
                          type="password"
                          style="flex:1;min-width:200px;"
                          placeholder="密钥明文"
                          .value=${this.secretVal}
                          @input=${(e: Event) => {
                            this.secretVal = (e.target as HTMLInputElement).value;
                          }}
                        />
                        <button type="submit" class="btn btn-primary btn-sm">${pineIcon('plus', 13)} 保存密钥</button>
                      </form>
                    `
                  : html`
                      <pine-alert tone="warning" compact style="margin-bottom:14px;">
                        当前角色缺少 <code class="mono">secret:manage</code> 权限，无法查看或创建组织密钥。
                      </pine-alert>
                    `}
                <pine-data-table borderless ?empty=${this.secrets.length === 0} emptyIcon="key" emptyTitle="暂无已保存密钥">
                  <table class="pine-table">
                    <thead>
                      <tr>
                        <th>名称</th>
                        <th>作用域</th>
                        <th>类型</th>
                        <th>创建时间</th>
                      </tr>
                    </thead>
                    <tbody>
                      ${this.secrets.map(
                        (s) => html`
                          <tr>
                            <td class="mono" style="font-weight:600;">${s.name}</td>
                            <td><span class="badge st-neutral">${s.scope}</span></td>
                            <td class="mono muted">${s.kind}</td>
                            <td class="muted tnum">${formatRelativeTime(s.created_at)}</td>
                          </tr>
                        `
                      )}
                    </tbody>
                  </table>
                </pine-data-table>
              </div>
            `
          : null}

        ${this.section === 'notifications'
          ? html`<pine-settings-integrations-panel mode="notifications"></pine-settings-integrations-panel>`
          : null}

        ${this.section === 'audit'
          ? html`<pine-settings-integrations-panel mode="audit"></pine-settings-integrations-panel>`
          : null}

        ${this.section === 'mcp'
          ? html`<pine-settings-integrations-panel mode="mcp"></pine-settings-integrations-panel>`
          : null}

        ${this.section === 'appearance'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>界面主题外观</h2>
                </div>
                <pine-form-field label="主题模式" flush>
                  <pine-option-group
                    ariaLabel="界面主题外观"
                    .options=${THEME_OPTIONS}
                    .value=${appState.theme}
                    @change=${(e: CustomEvent<{ value: string }>) => {
                      if (appState.theme !== e.detail.value) {
                        appState.toggleTheme();
                        this.requestUpdate();
                      }
                    }}
                  ></pine-option-group>
                </pine-form-field>
              </div>
            `
          : null}

        ${this.isDirty && canOrgManage
          ? html`
              <div slot="sticky-bar" class="sticky-save-bar">
                <span>有未保存的平台配置更改</span>
                <div class="row-gap">
                  <button type="button" class="btn btn-ghost btn-sm" @click=${this.discardDraft}>放弃</button>
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    ?disabled=${this.savingSettings}
                    @click=${this.saveDraft}
                  >
                    ${this.savingSettings ? '保存中...' : '保存更改'}
                  </button>
                </div>
              </div>
            `
          : null}
      </pine-settings-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-view': PineSettingsView;
  }
}
