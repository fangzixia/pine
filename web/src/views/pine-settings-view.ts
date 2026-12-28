import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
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
import './pine-settings-integrations-panel';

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
  providerType: 'openai_compat' | 'anthropic' | 'gemini';
  baseUrl: string;
  models: string[];
}

const LLM_PRESETS: LLMPreset[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    icon: 'brand-openai',
    providerType: 'openai_compat',
    baseUrl: 'https://api.openai.com/v1',
    models: ['gpt-4.1', 'gpt-4.1-mini', 'o4-mini', 'gpt-5'],
  },
  {
    id: 'anthropic',
    label: 'Claude',
    icon: 'brand-anthropic',
    providerType: 'anthropic',
    baseUrl: 'https://api.anthropic.com',
    models: ['claude-sonnet-4-20250514', 'claude-3-7-sonnet-latest', 'claude-3-5-haiku-latest'],
  },
  {
    id: 'gemini',
    label: 'Gemini',
    icon: 'brand-gemini',
    providerType: 'gemini',
    baseUrl: 'https://generativelanguage.googleapis.com',
    models: ['gemini-2.5-pro', 'gemini-2.5-flash', 'gemini-2.0-flash'],
  },
  {
    id: 'deepseek',
    label: 'DeepSeek',
    icon: 'brand-deepseek',
    providerType: 'openai_compat',
    baseUrl: 'https://api.deepseek.com/v1',
    models: ['deepseek-chat', 'deepseek-reasoner'],
  },
  {
    id: 'qwen',
    label: '通义千问',
    icon: 'brand-qwen',
    providerType: 'openai_compat',
    baseUrl: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    models: ['qwen-coder-plus', 'qwen-max', 'qwen-plus'],
  },
  {
    id: 'zhipu',
    label: '智谱 GLM',
    icon: 'brand-zhipu',
    providerType: 'openai_compat',
    baseUrl: 'https://open.bigmodel.cn/api/paas/v4',
    models: ['glm-4.5', 'glm-4-plus', 'glm-4-air'],
  },
  {
    id: 'moonshot',
    label: 'Kimi',
    icon: 'brand-moonshot',
    providerType: 'openai_compat',
    baseUrl: 'https://api.moonshot.cn/v1',
    models: ['kimi-k2-0711-preview', 'moonshot-v1-128k', 'moonshot-v1-32k'],
  },
  {
    id: 'ollama',
    label: 'Ollama / 本地',
    icon: 'brand-ollama',
    providerType: 'openai_compat',
    baseUrl: 'http://localhost:11434/v1',
    models: ['qwen2.5-coder:32b', 'deepseek-r1:14b', 'llama3.3'],
  },
];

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

  @state() private llmPresetId = 'openai';
  @state() private llmType: 'openai_compat' | 'anthropic' | 'gemini' = 'openai_compat';
  @state() private llmName = 'OpenAI';
  @state() private llmBaseUrl = 'https://api.openai.com/v1';
  @state() private llmModel = 'gpt-4.1';
  @state() private llmKey = '';
  @state() private llmDefault = true;
  @state() private llmTesting = false;
  @state() private llmTestResult: { ok: boolean; message: string; latencyMs: number } | null = null;
  @state() private rowTestingId = '';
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
      .settings-layout {
        display: grid;
        grid-template-columns: 204px minmax(0, 1fr);
        gap: 24px;
        align-items: start;
        padding-bottom: 64px;
      }
      .side-menu {
        position: sticky;
        top: 76px;
        display: flex;
        flex-direction: column;
        gap: 3px;
      }
      .side-item {
        display: flex;
        align-items: center;
        gap: 10px;
        padding: 9px 12px;
        border-radius: var(--pine-radius-md);
        font-size: 13.5px;
        font-weight: 500;
        color: var(--pine-text-muted);
        background: transparent;
        border: none;
        cursor: pointer;
        text-align: left;
        transition: background 0.14s ease, color 0.14s ease;
      }
      .side-item:hover {
        background: var(--pine-surface);
        color: var(--pine-text);
      }
      .side-item.active {
        background: var(--pine-surface);
        color: var(--pine-primary);
        font-weight: 600;
        box-shadow: var(--pine-shadow-xs);
        border: 1px solid var(--pine-line);
      }
      .content-stack {
        display: flex;
        flex-direction: column;
        gap: 20px;
        min-width: 0;
      }
      .setting-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        padding: 14px 0;
        border-bottom: 1px solid var(--pine-line-soft);
      }
      .setting-row:last-child {
        border-bottom: none;
        padding-bottom: 0;
      }
      .setting-row:first-of-type {
        padding-top: 4px;
      }
      button.select-card {
        width: 100%;
        font-family: inherit;
        font-size: inherit;
        color: inherit;
        text-align: left;
      }
      .range-wrap {
        display: flex;
        align-items: center;
        gap: 12px;
      }
      .preset-grid {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 10px;
        margin-bottom: 18px;
      }
      .preset-card {
        position: relative;
        display: flex;
        align-items: center;
        gap: 10px;
        padding: 10px 12px;
        border-radius: 10px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        cursor: pointer;
        text-align: left;
        font-family: var(--pine-font-sans);
        transition: border-color 150ms ease, box-shadow 150ms ease;
      }
      .preset-card:hover {
        border-color: var(--pine-primary-border);
      }
      .preset-card.selected {
        border: 2px solid var(--pine-primary);
        background: var(--pine-primary-soft);
      }
      .model-chips {
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
        margin-top: 8px;
      }
      .model-chip {
        padding: 3px 9px;
        border-radius: 9999px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        color: var(--pine-text-secondary);
        font-family: var(--pine-font-mono);
        font-size: 11.5px;
        cursor: pointer;
      }
      .model-chip.active {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 600;
      }
      @media (max-width: 900px) {
        .preset-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
      input[type='range'] {
        accent-color: var(--pine-primary);
        width: 180px;
        cursor: pointer;
      }
      @media (max-width: 900px) {
        .settings-layout {
          grid-template-columns: 1fr;
        }
        .side-menu {
          position: static;
          flex-direction: row;
          flex-wrap: wrap;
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
      const [settings, providers, secrets] = await Promise.all([
        api.getOrgSettings(),
        api.listLLMProviders(),
        canSecret ? api.listSecrets().catch(() => [] as SecretMeta[]) : Promise.resolve([] as SecretMeta[]),
      ]);
      const base: OrgSettingsMap = {
        ai_engine: 'builtin',
        auto_fix_tests: true,
        auto_preview: true,
        task_timeout_min: 20,
        max_concurrency: 3,
        ...settings,
      };
      this.savedSettings = { ...base };
      this.draftSettings = { ...base };
      this.providers = providers ?? [];
      this.secrets = secrets ?? [];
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
      appState.showToast('平台配置已保存生效', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.savingSettings = false;
    }
  }

  private selectPreset(preset: LLMPreset): void {
    this.llmPresetId = preset.id;
    this.llmType = preset.providerType;
    this.llmName = preset.label;
    this.llmBaseUrl = preset.baseUrl;
    this.llmModel = preset.models[0] ?? '';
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
      });
      this.llmName = '';
      this.llmKey = '';
      this.providers = await api.listLLMProviders();
      if (appState.can('secret:manage')) {
        this.secrets = await api.listSecrets().catch(() => []);
      }
      appState.showToast('模型渠道已添加', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '添加模型渠道失败', 'danger');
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
      this.providers = await api.listLLMProviders();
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
    const aiEngine = String(this.draftSettings['ai_engine'] ?? 'builtin');
    const autoFix = Boolean(this.draftSettings['auto_fix_tests']);
    const autoPreview = Boolean(this.draftSettings['auto_preview']);
    const timeoutMin = Number(this.draftSettings['task_timeout_min'] ?? 20);
    const maxConc = Number(this.draftSettings['max_concurrency'] ?? 3);
    const canOrgManage = appState.can('org:manage');
    const canSecretManage = appState.can('secret:manage');

    const navItems: Array<{ k: SettingsSection; l: string; icon: PineIconName }> = [
      { k: 'engine', l: 'AI 引擎', icon: 'cpu' },
      { k: 'llm', l: '模型渠道', icon: 'sparkles' },
      { k: 'runtime', l: '运行环境', icon: 'box' },
      { k: 'secrets', l: '密钥库', icon: 'key' },
      { k: 'notifications', l: '外部通知渠道', icon: 'bell' },
      { k: 'mcp', l: 'MCP 外部工具', icon: 'globe' },
      { k: 'audit', l: '操作审计', icon: 'file-text' },
      { k: 'appearance', l: '外观', icon: 'sun' },
    ];

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">平台设置</h1>
        </div>
      </div>

      <div class="settings-layout">
        <nav class="side-menu" aria-label="设置分类">
          ${navItems.map(
            (n) => html`
              <button
                class="side-item ${this.section === n.k ? 'active' : ''}"
                @click=${() => {
                  this.section = n.k;
                }}
              >
                ${pineIcon(n.icon, 16)}
                <span>${n.l}</span>
              </button>
            `
          )}
        </nav>

        <div class="content-stack">
          ${this.section === 'engine'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>AI 编码引擎</h2>
                    <span class="badge st-ai">${aiEngine === 'builtin' ? 'Responses API' : aiEngine === 'cli' ? 'CLI 托管' : '混合模式'}</span>
                  </div>
                  <div class="grid-3">
                    ${(
                      [
                        {
                          id: 'builtin',
                          tile: 'tile-violet',
                          icon: 'sparkles' as PineIconName,
                          title: '内置 Agent 引擎',
                        },
                        {
                          id: 'cli',
                          tile: 'tile-indigo',
                          icon: 'terminal' as PineIconName,
                          title: '外部 CLI 托管',
                        },
                        {
                          id: 'hybrid',
                          tile: 'tile-sky',
                          icon: 'layers' as PineIconName,
                          title: '混合路由策略',
                        },
                      ] as const
                    ).map(
                      (eng) => html`
                        <button
                          type="button"
                          class="select-card ${aiEngine === eng.id ? 'selected' : ''}"
                          aria-pressed=${aiEngine === eng.id}
                          @click=${() => this.patchDraft({ ai_engine: eng.id })}
                        >
                          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                            <div class="tile ${eng.tile}">${pineIcon(eng.icon, 16)}</div>
                            ${aiEngine === eng.id
                              ? html`<span style="color:var(--pine-primary);">${pineIcon('check', 18)}</span>`
                              : null}
                          </div>
                          <div style="font-weight:600;font-size:14px;">${eng.title}</div>
                        </button>
                      `
                    )}
                  </div>
                </div>

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>开发与测试策略</h2>
                  </div>
                  <div class="setting-row">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">测试失败自动修复</div>
                    </div>
                    <button
                      type="button"
                      class="switch ${autoFix ? 'on' : ''}"
                      aria-label="测试失败自动修复"
                      @click=${() => this.patchDraft({ auto_fix_tests: !autoFix })}
                    ></button>
                  </div>
                  <div class="setting-row">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">验收阶段自动拉起预览环境</div>
                    </div>
                    <button
                      type="button"
                      class="switch ${autoPreview ? 'on' : ''}"
                      aria-label="自动拉起预览环境"
                      @click=${() => this.patchDraft({ auto_preview: !autoPreview })}
                    ></button>
                  </div>
                  <div class="setting-row">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">单轮任务超时时间</div>
                    </div>
                    <div class="range-wrap">
                      <input
                        type="range"
                        min="5"
                        max="60"
                        step="5"
                        .value=${String(timeoutMin)}
                        @input=${(e: Event) =>
                          this.patchDraft({ task_timeout_min: Number((e.target as HTMLInputElement).value) })}
                      />
                      <span class="mono tnum" style="font-weight:600;min-width:54px;text-align:right;"
                        >${timeoutMin} 分钟</span
                      >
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
                          <span class="brand-tile" style="width:32px;height:32px;border-radius:8px;">
                            ${pineIcon(preset.icon, 17)}
                          </span>
                          <div style="min-width:0;flex:1;">
                            <div style="font-size:13px;font-weight:600;color:var(--pine-text);">${preset.label}</div>
                            <div class="mono muted truncate" style="font-size:11px;">${preset.models[0]}</div>
                          </div>
                        </button>
                      `
                    )}
                  </div>

                  <form @submit=${this.addLLMProvider}>
                    <div class="grid-3">
                      <div class="field">
                        <label class="field-label">协议类型</label>
                        <select
                          class="select"
                          .value=${this.llmType}
                          @change=${(e: Event) => {
                            this.llmType = (e.target as HTMLSelectElement).value as
                              | 'openai_compat'
                              | 'anthropic'
                              | 'gemini';
                          }}
                        >
                          <option value="openai_compat">OpenAI Responses API / 兼容</option>
                          <option value="anthropic">Anthropic Messages</option>
                          <option value="gemini">Google Gemini</option>
                        </select>
                      </div>
                      <div class="field">
                        <label class="field-label">渠道名称 *</label>
                        <input
                          class="input"
                          required
                          placeholder="例如：OpenAI 主力渠道"
                          .value=${this.llmName}
                          @input=${(e: Event) => {
                            this.llmName = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                      <div class="field">
                        <label class="field-label">默认模型 *</label>
                        <input
                          class="input mono"
                          required
                          .value=${this.llmModel}
                          @input=${(e: Event) => {
                            this.llmModel = (e.target as HTMLInputElement).value;
                          }}
                        />
                        <div class="model-chips">
                          ${(LLM_PRESETS.find((x) => x.id === this.llmPresetId)?.models ?? []).map(
                            (m) => html`
                              <button
                                type="button"
                                class="model-chip ${this.llmModel === m ? 'active' : ''}"
                                @click=${() => {
                                  this.llmModel = m;
                                }}
                              >
                                ${m}
                              </button>
                            `
                          )}
                        </div>
                      </div>
                    </div>

                    <div class="grid-2" style="margin-top:4px;">
                      <div class="field">
                        <label class="field-label">Base URL</label>
                        <input
                          class="input mono"
                          .value=${this.llmBaseUrl}
                          @input=${(e: Event) => {
                            this.llmBaseUrl = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                      <div class="field">
                        <label class="field-label">API Key</label>
                        <input
                          class="input mono"
                          type="password"
                          placeholder="sk-..."
                          .value=${this.llmKey}
                          @input=${(e: Event) => {
                            this.llmKey = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                    </div>

                    ${this.llmTestResult
                      ? html`
                          <div
                            style="margin-bottom:14px;padding:10px 12px;border-radius:8px;font-size:12.5px;border:1px solid ${this.llmTestResult.ok
                              ? 'var(--pine-success-border)'
                              : 'var(--pine-danger-border)'};background:${this.llmTestResult.ok
                              ? 'var(--pine-success-soft)'
                              : 'var(--pine-danger-soft)'};color:${this.llmTestResult.ok ? 'var(--pine-success)' : 'var(--pine-danger)'};"
                          >
                            ${this.llmTestResult.ok ? '✓' : '✕'} ${this.llmTestResult.message}
                          </div>
                        `
                      : null}

                    <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;">
                      <label style="display:flex;align-items:center;gap:6px;font-size:12.5px;cursor:pointer;">
                        <input
                          type="checkbox"
                          .checked=${this.llmDefault}
                          @change=${(e: Event) => {
                            this.llmDefault = (e.target as HTMLInputElement).checked;
                          }}
                        />
                        设为组织默认 AI 编码渠道
                      </label>
                      <div style="display:flex;gap:8px;">
                        <button
                          type="button"
                          class="btn btn-outline"
                          ?disabled=${this.llmTesting || !canOrgManage}
                          @click=${this.testDraftLLM}
                        >
                          ${pineIcon('refresh', 14)} ${this.llmTesting ? '测试中...' : '测试连接'}
                        </button>
                        <button class="btn btn-primary" ?disabled=${!canOrgManage}>${pineIcon('plus', 14)} 添加渠道</button>
                      </div>
                    </div>
                  </form>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">已配置模型渠道</span>
                    <span class="muted" style="font-size:12px;">共 ${this.providers.length} 个</span>
                  </div>
                  <div class="table-wrap">
                    <table class="pine-table">
                      <thead>
                        <tr>
                          <th>渠道名称</th>
                          <th>默认模型</th>
                          <th>Endpoint</th>
                          <th>连通状态</th>
                          <th style="text-align:right;">操作</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${this.providers.length === 0
                          ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:28px;">暂无自定义模型渠道</td></tr>`
                          : this.providers.map((p) => {
                              const tr = this.rowTestResults[p.id];
                              return html`
                                <tr>
                                  <td>
                                    <div style="display:flex;align-items:center;gap:10px;">
                                      <span class="brand-tile" style="width:30px;height:30px;border-radius:8px;">
                                        ${pineIcon(this.inferBrandIcon(p), 16)}
                                      </span>
                                      <div>
                                        <span style="font-weight:600;">${p.display_name}</span>
                                        ${p.is_default
                                          ? html`<span class="badge st-info" style="margin-left:6px;">默认</span>`
                                          : null}
                                      </div>
                                    </div>
                                  </td>
                                  <td class="mono">${p.default_model}</td>
                                  <td class="mono muted" style="font-size:12px;">${p.base_url || '默认官方端点'}</td>
                                  <td>
                                    ${tr
                                      ? html`
                                          <span class="badge ${tr.ok ? 'st-ok' : 'st-err'}" title=${tr.message}>
                                            ${tr.ok ? `连通 · ${tr.latencyMs}ms` : '失败'}
                                          </span>
                                        `
                                      : html`<span class="badge st-muted">未测试</span>`}
                                  </td>
                                  <td style="text-align:right;">
                                    <div style="display:inline-flex;gap:6px;">
                                      <button
                                        class="btn btn-outline btn-sm"
                                        ?disabled=${this.rowTestingId === p.id || !canOrgManage}
                                        @click=${() => this.testSavedLLM(p)}
                                      >
                                        ${this.rowTestingId === p.id ? '测试中...' : '测试'}
                                      </button>
                                      <button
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
                  </div>
                </div>
              `
            : null}

          ${this.section === 'runtime'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>沙箱隔离策略</h2>
                    <span class="badge st-ok">平台统一管控</span>
                  </div>
                  <div class="setting-row" style="margin-top:16px;">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">最大并发 Worker 数</div>
                    </div>
                    <div class="seg">
                      ${[1, 2, 3, 5].map(
                        (n) => html`
                          <button
                            type="button"
                            class="${maxConc === n ? 'active' : ''}"
                            ?disabled=${!canOrgManage}
                            @click=${() => this.patchDraft({ max_concurrency: n })}
                          >
                            ${n} 并发
                          </button>
                        `
                      )}
                    </div>
                  </div>
                </div>
              `
            : null}

          ${this.section === 'secrets'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>组织级加密密钥库</h2>
                    <span class="badge st-ok">AES-256-GCM</span>
                  </div>
                  ${canSecretManage
                    ? html`
                        <form @submit=${this.addSecret} style="display:flex;gap:10px;margin-bottom:18px;flex-wrap:wrap;">
                          <input
                            class="input mono"
                            style="width:240px;"
                            placeholder="密钥标识（如 GITHUB_TOKEN）"
                            .value=${this.secretName}
                            @input=${(e: Event) => {
                              this.secretName = (e.target as HTMLInputElement).value;
                            }}
                          />
                          <input
                            class="input mono"
                            type="password"
                            style="flex:1;min-width:220px;"
                            placeholder="密钥明文"
                            .value=${this.secretVal}
                            @input=${(e: Event) => {
                              this.secretVal = (e.target as HTMLInputElement).value;
                            }}
                          />
                          <button class="btn btn-primary">${pineIcon('plus', 14)} 保存密钥</button>
                        </form>
                      `
                    : html`
                        <div class="muted" style="font-size:12.5px;margin-bottom:16px;">
                          当前角色缺少 <code>secret:manage</code> 权限，无法查看或创建组织密钥。
                        </div>
                      `}
                  <div class="table-wrap">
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
                        ${this.secrets.length === 0
                          ? html`<tr><td colspan="4" class="muted" style="text-align:center;padding:24px;">暂无已保存密钥</td></tr>`
                          : this.secrets.map(
                              (s) => html`
                                <tr>
                                  <td class="mono" style="font-weight:600;">${s.name}</td>
                                  <td><span class="badge st-muted">${s.scope}</span></td>
                                  <td class="mono muted">${s.kind}</td>
                                  <td class="muted">${formatRelativeTime(s.created_at)}</td>
                                </tr>
                              `
                            )}
                      </tbody>
                    </table>
                  </div>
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
                  <div class="grid-2">
                    <button
                      type="button"
                      class="select-card ${appState.theme === 'light' ? 'selected' : ''}"
                      aria-pressed=${appState.theme === 'light'}
                      @click=${() => {
                        if (appState.theme !== 'light') appState.toggleTheme();
                        this.requestUpdate();
                      }}
                    >
                      <div style="display:flex;align-items:center;gap:12px;">
                        <div class="tile tile-amber">${pineIcon('sun', 18)}</div>
                        <div>
                          <div style="font-weight:600;">浅色模式</div>
                        </div>
                      </div>
                    </button>
                    <button
                      type="button"
                      class="select-card ${appState.theme === 'dark' ? 'selected' : ''}"
                      aria-pressed=${appState.theme === 'dark'}
                      @click=${() => {
                        if (appState.theme !== 'dark') appState.toggleTheme();
                        this.requestUpdate();
                      }}
                    >
                      <div style="display:flex;align-items:center;gap:12px;">
                        <div class="tile tile-slate">${pineIcon('moon', 18)}</div>
                        <div>
                          <div style="font-weight:600;">深色模式</div>
                        </div>
                      </div>
                    </button>
                  </div>
                </div>
              `
            : null}
        </div>
      </div>

      ${this.isDirty && canOrgManage
        ? html`
            <div class="sticky-save-bar">
              <span>您有未保存的平台配置更改</span>
              <div style="display:flex;gap:8px;">
                <button class="btn btn-ghost btn-sm" @click=${this.discardDraft}>放弃</button>
                <button class="btn btn-primary btn-sm" ?disabled=${this.savingSettings} @click=${this.saveDraft}>
                  ${this.savingSettings ? '保存中...' : '保存更改'}
                </button>
              </div>
            </div>
          `
        : null}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-view': PineSettingsView;
  }
}
