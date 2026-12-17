import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type LedgerResponse,
  type OrgLLMProvider,
  type OrgMember,
  type OrgSettingsMap,
  type SecretMeta,
} from '../api/client';
import { appState, formatCredits, formatRelativeTime } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';
import '../components/mx-charts';

type SettingsSection = 'engine' | 'llm' | 'runtime' | 'secrets' | 'team' | 'appearance';

/**
 * 平台设置视图（1:1 对齐 design/settings.html：左侧纵向菜单 + 引擎/策略/BYOK/密钥/团队额度/外观 + 底部悬浮保存栏）。
 */
@customElement('mx-settings-view')
export class MxSettingsView extends LitElement {
  @state() private section: SettingsSection = 'engine';
  @state() private savedSettings: OrgSettingsMap = {};
  @state() private draftSettings: OrgSettingsMap = {};
  @state() private savingSettings = false;

  @state() private providers: OrgLLMProvider[] = [];
  @state() private secrets: SecretMeta[] = [];
  @state() private members: OrgMember[] = [];
  @state() private ledger: LedgerResponse = { balance_micros: 0, entries: [] };

  @state() private llmType: 'openai_compat' | 'anthropic' | 'gemini' = 'openai_compat';
  @state() private llmName = '';
  @state() private llmBaseUrl = 'https://api.openai.com/v1';
  @state() private llmModel = 'gpt-4.1';
  @state() private llmKey = '';
  @state() private llmDefault = true;

  @state() private secretName = '';
  @state() private secretVal = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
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
        border-radius: var(--mx-radius-md);
        font-size: 13.5px;
        font-weight: 500;
        color: var(--mx-text-muted);
        background: transparent;
        border: none;
        cursor: pointer;
        text-align: left;
        transition: background 0.14s ease, color 0.14s ease;
      }
      .side-item:hover {
        background: var(--mx-surface);
        color: var(--mx-text);
      }
      .side-item.active {
        background: var(--mx-surface);
        color: var(--mx-primary);
        font-weight: 600;
        box-shadow: var(--mx-shadow-xs);
        border: 1px solid var(--mx-line);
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
        border-bottom: 1px solid var(--mx-line-soft);
      }
      .setting-row:last-child {
        border-bottom: none;
        padding-bottom: 0;
      }
      .setting-row:first-of-type {
        padding-top: 4px;
      }
      .usage-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
      }
      .usage-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
      }
      .range-wrap {
        display: flex;
        align-items: center;
        gap: 12px;
      }
      input[type='range'] {
        accent-color: var(--mx-primary);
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
        .usage-grid {
          grid-template-columns: 1fr;
        }
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  private async load(): Promise<void> {
    try {
      const [settings, providers, secrets, members, ledger] = await Promise.all([
        api.getOrgSettings(),
        api.listLLMProviders(),
        api.listSecrets(),
        api.listMembers(),
        api.listLedger(),
      ]);
      const base: OrgSettingsMap = {
        ai_engine: 'builtin',
        sandbox_mode: 'local',
        auto_fix_tests: true,
        require_plan_review: true,
        auto_preview: true,
        task_timeout_min: 20,
        max_concurrency: 3,
        ...settings,
      };
      this.savedSettings = { ...base };
      this.draftSettings = { ...base };
      this.providers = providers ?? [];
      this.secrets = secrets ?? [];
      this.members = members ?? [];
      this.ledger = ledger ?? { balance_micros: 0, entries: [] };
      appState.creditsMicros = this.ledger.balance_micros;
    } catch {
      appState.showToast('加载平台设置失败', 'danger');
    }
  }

  private get isDirty(): boolean {
    return JSON.stringify(this.savedSettings) !== JSON.stringify(this.draftSettings);
  }

  private patchDraft(patch: OrgSettingsMap): void {
    this.draftSettings = { ...this.draftSettings, ...patch };
  }

  private discardDraft(): void {
    this.draftSettings = { ...this.savedSettings };
  }

  private async saveDraft(): Promise<void> {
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

  private async addLLMProvider(e: Event): Promise<void> {
    e.preventDefault();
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
      this.secrets = await api.listSecrets();
      appState.showToast('BYOK 模型渠道已添加', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '添加模型渠道失败', 'danger');
    }
  }

  private async removeLLMProvider(id: string): Promise<void> {
    try {
      await api.deleteLLMProvider(id);
      this.providers = await api.listLLMProviders();
      appState.showToast('已删除模型渠道', 'info');
    } catch {
      appState.showToast('删除失败', 'danger');
    }
  }

  private async topUp(credits: number): Promise<void> {
    try {
      await api.topUpCredits(credits);
      this.ledger = await api.listLedger();
      appState.creditsMicros = this.ledger.balance_micros;
      appState.showToast(`已成功充值 ${credits} Credits`, 'success');
    } catch {
      appState.showToast('充值失败', 'danger');
    }
  }

  private async addSecret(e: Event): Promise<void> {
    e.preventDefault();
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
    const sandboxMode = String(this.draftSettings['sandbox_mode'] ?? 'local');
    const autoFix = Boolean(this.draftSettings['auto_fix_tests']);
    const requirePlan = Boolean(this.draftSettings['require_plan_review']);
    const autoPreview = Boolean(this.draftSettings['auto_preview']);
    const timeoutMin = Number(this.draftSettings['task_timeout_min'] ?? 20);
    const maxConc = Number(this.draftSettings['max_concurrency'] ?? 3);

    const navItems: Array<{ k: SettingsSection; l: string; icon: MxIconName }> = [
      { k: 'engine', l: 'AI 引擎', icon: 'cpu' },
      { k: 'llm', l: 'LLM 渠道 (BYOK)', icon: 'sparkles' },
      { k: 'runtime', l: '运行环境', icon: 'box' },
      { k: 'secrets', l: '密钥库', icon: 'key' },
      { k: 'team', l: '团队与额度', icon: 'users' },
      { k: 'appearance', l: '外观', icon: 'sun' },
    ];

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">平台设置</h1>
          <p class="page-subtitle">配置 AI 编码引擎、模型路由、沙箱运行环境、加密密钥库与团队额度</p>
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
                ${mxIcon(n.icon, 16)}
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
                          icon: 'sparkles' as MxIconName,
                          title: '内置 Agent 引擎',
                          desc: '基于 go-openai Responses API 驱动多轮工具调用、补丁生成与测试闭环。',
                        },
                        {
                          id: 'cli',
                          tile: 'tile-indigo',
                          icon: 'terminal' as MxIconName,
                          title: '外部 CLI 托管',
                          desc: '在隔离沙箱中调度本地编程 CLI 完成复杂仓库重构与终端流式输出。',
                        },
                        {
                          id: 'hybrid',
                          tile: 'tile-sky',
                          icon: 'layers' as MxIconName,
                          title: '混合路由策略',
                          desc: '小型需求走内置引擎低延迟交付，跨模块重构自动路由至 CLI 沙箱。',
                        },
                      ] as const
                    ).map(
                      (eng) => html`
                        <div
                          class="select-card ${aiEngine === eng.id ? 'selected' : ''}"
                          @click=${() => this.patchDraft({ ai_engine: eng.id })}
                        >
                          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                            <div class="tile ${eng.tile}">${mxIcon(eng.icon, 16)}</div>
                            ${aiEngine === eng.id
                              ? html`<span style="color:var(--mx-primary);">${mxIcon('check', 18)}</span>`
                              : null}
                          </div>
                          <div style="font-weight:600;font-size:14px;margin-bottom:4px;">${eng.title}</div>
                          <div class="muted" style="font-size:12.5px;line-height:1.5;">${eng.desc}</div>
                        </div>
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
                      <div class="muted" style="font-size:12.5px;margin-top:2px;">
                        单测或构建门禁失败时，自动将 stderr 日志回灌 AI 进行最多 3 轮自愈修复
                      </div>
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
                      <div style="font-weight:600;font-size:13.5px;">开发前生成实现计划</div>
                      <div class="muted" style="font-size:12.5px;margin-top:2px;">
                        开始写代码前先产出 Markdown 架构计划，确认后再进入沙箱编码
                      </div>
                    </div>
                    <button
                      type="button"
                      class="switch ${requirePlan ? 'on' : ''}"
                      aria-label="开发前生成实现计划"
                      @click=${() => this.patchDraft({ require_plan_review: !requirePlan })}
                    ></button>
                  </div>
                  <div class="setting-row">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">验收阶段自动拉起预览环境</div>
                      <div class="muted" style="font-size:12.5px;margin-top:2px;">
                        测试通过后自动构建隔离 Preview 容器并生成可交互设备预览链接
                      </div>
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
                      <div class="muted" style="font-size:12.5px;margin-top:2px;">
                        超过阈值后自动中止沙箱进程并回收资源
                      </div>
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

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>本周 AI 用量趋势</h2>
                    <button
                      class="btn btn-ghost btn-sm"
                      @click=${() => {
                        this.section = 'team';
                      }}
                    >
                      查看完整账单 ${mxIcon('chevron-right', 14)}
                    </button>
                  </div>
                  <div class="usage-grid">
                    <div class="usage-card">
                      <div class="muted" style="font-size:12px;">可用 Credits 余额</div>
                      <div class="tnum" style="font-size:22px;font-weight:700;margin:4px 0 8px;">
                        ${formatCredits(this.ledger.balance_micros)}
                      </div>
                      <mx-sparkline .values=${[48, 52, 49, 61, 58, 72, 68]} color="#4f46e5"></mx-sparkline>
                    </div>
                    <div class="usage-card">
                      <div class="muted" style="font-size:12px;">已配置 BYOK 渠道</div>
                      <div class="tnum" style="font-size:22px;font-weight:700;margin:4px 0 8px;">
                        ${this.providers.length} 个
                      </div>
                      <mx-sparkline .values=${[1, 1, 2, 2, 2, 3, Math.max(1, this.providers.length)]} color="#7c3aed"></mx-sparkline>
                    </div>
                    <div class="usage-card">
                      <div class="muted" style="font-size:12px;">近 7 天平均耗时</div>
                      <div class="tnum" style="font-size:22px;font-weight:700;margin:4px 0 8px;">2m 18s</div>
                      <mx-sparkline .values=${[180, 165, 152, 148, 142, 139, 138]} color="#10b981"></mx-sparkline>
                    </div>
                  </div>
                </div>
              `
            : null}

          ${this.section === 'llm'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>新增组织 BYOK 模型渠道</h2>
                    <span class="badge st-info">OpenAI Responses API</span>
                  </div>
                  <form @submit=${this.addLLMProvider} class="grid-3">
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
                    </div>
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
                      <label class="field-label">API Key（AES-256-GCM 加密）</label>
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
                    <div class="field" style="justify-content:flex-end;">
                      <label style="display:flex;align-items:center;gap:6px;margin-bottom:8px;font-size:12.5px;">
                        <input
                          type="checkbox"
                          .checked=${this.llmDefault}
                          @change=${(e: Event) => {
                            this.llmDefault = (e.target as HTMLInputElement).checked;
                          }}
                        />
                        设为默认渠道
                      </label>
                      <button class="btn btn-primary">${mxIcon('plus', 14)} 添加渠道</button>
                    </div>
                  </form>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">已配置模型渠道</span>
                    <span class="muted" style="font-size:12px;">共 ${this.providers.length} 个</span>
                  </div>
                  <div class="table-wrap">
                    <table class="mx-table">
                      <thead>
                        <tr>
                          <th>渠道名称</th>
                          <th>协议类型</th>
                          <th>Endpoint</th>
                          <th>默认模型</th>
                          <th style="text-align:right;">操作</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${this.providers.length === 0
                          ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:28px;">暂无自定义模型渠道，默认使用平台内置网关</td></tr>`
                          : this.providers.map(
                              (p) => html`
                                <tr>
                                  <td style="font-weight:600;">
                                    ${p.display_name}
                                    ${p.is_default ? html`<span class="badge st-info" style="margin-left:6px;">默认</span>` : null}
                                  </td>
                                  <td class="mono">${p.provider_type}</td>
                                  <td class="mono muted">${p.base_url || '默认官方端点'}</td>
                                  <td class="mono">${p.default_model}</td>
                                  <td style="text-align:right;">
                                    <button class="btn btn-danger btn-sm" @click=${() => this.removeLLMProvider(p.id)}>
                                      删除
                                    </button>
                                  </td>
                                </tr>
                              `
                            )}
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
                    <h2>默认沙箱隔离级别</h2>
                  </div>
                  <div class="grid-3">
                    ${(
                      [
                        {
                          id: 'local',
                          tile: 'tile-amber',
                          icon: 'terminal' as MxIconName,
                          title: '本地目录沙箱',
                          desc: '轻量极速，直接在受控工作目录执行构建与测试命令。',
                        },
                        {
                          id: 'docker',
                          tile: 'tile-sky',
                          icon: 'box' as MxIconName,
                          title: 'Docker 容器 + Sidecar',
                          desc: '独立 Bridge 网络并按需自动拉起 PostgreSQL / Redis / MinIO。',
                        },
                        {
                          id: 'cloud',
                          tile: 'tile-indigo',
                          icon: 'globe' as MxIconName,
                          title: '云端沙箱网关',
                          desc: '通过 HTTP API 调度远程弹性容器集群执行高并发任务。',
                        },
                      ] as const
                    ).map(
                      (s) => html`
                        <div
                          class="select-card ${sandboxMode === s.id ? 'selected' : ''}"
                          @click=${() => this.patchDraft({ sandbox_mode: s.id })}
                        >
                          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                            <div class="tile ${s.tile}">${mxIcon(s.icon, 16)}</div>
                            ${sandboxMode === s.id
                              ? html`<span style="color:var(--mx-primary);">${mxIcon('check', 18)}</span>`
                              : null}
                          </div>
                          <div style="font-weight:600;font-size:14px;margin-bottom:4px;">${s.title}</div>
                          <div class="muted" style="font-size:12.5px;line-height:1.5;">${s.desc}</div>
                        </div>
                      `
                    )}
                  </div>

                  <div class="setting-row" style="margin-top:16px;">
                    <div>
                      <div style="font-weight:600;font-size:13.5px;">最大并发 Worker 数</div>
                      <div class="muted" style="font-size:12.5px;margin-top:2px;">同时运行的 AI 开发与测试沙箱上限</div>
                    </div>
                    <div class="seg">
                      ${[1, 2, 3, 5].map(
                        (n) => html`
                          <button
                            type="button"
                            class="${maxConc === n ? 'active' : ''}"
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
                      placeholder="密钥明文（提交后服务端加密保存，永不回显）"
                      .value=${this.secretVal}
                      @input=${(e: Event) => {
                        this.secretVal = (e.target as HTMLInputElement).value;
                      }}
                    />
                    <button class="btn btn-primary">${mxIcon('plus', 14)} 保存密钥</button>
                  </form>
                  <div class="table-wrap">
                    <table class="mx-table">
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

          ${this.section === 'team'
            ? html`
                <div class="card card-pad" style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:16px;">
                  <div>
                    <div class="muted" style="font-size:12.5px;">当前组织可用 Credits 余额</div>
                    <div class="tnum" style="font-size:30px;font-weight:700;margin-top:2px;">
                      ${formatCredits(this.ledger.balance_micros)}
                    </div>
                  </div>
                  <div style="display:flex;gap:10px;">
                    <button class="btn btn-secondary" @click=${() => this.topUp(1000)}>充值 1,000 Credits</button>
                    <button class="btn btn-primary" @click=${() => this.topUp(5000)}>充值 5,000 Credits</button>
                  </div>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">组织成员</span>
                    <span class="muted" style="font-size:12px;">${this.members.length} 名成员</span>
                  </div>
                  <div class="table-wrap">
                    <table class="mx-table">
                      <thead>
                        <tr>
                          <th>成员</th>
                          <th>邮箱</th>
                          <th>角色</th>
                          <th>加入时间</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${this.members.map(
                          (m, idx) => html`
                            <tr>
                              <td>
                                <div style="display:flex;align-items:center;gap:10px;">
                                  <span class="avatar av-${(idx % 5) + 1}" style="width:28px;height:28px;font-size:12px;">
                                    ${(m.display_name || m.email).slice(0, 1).toUpperCase()}
                                  </span>
                                  <span style="font-weight:600;">${m.display_name}</span>
                                </div>
                              </td>
                              <td class="mono">${m.email}</td>
                              <td><span class="badge st-info">${m.role}</span></td>
                              <td class="muted">${formatRelativeTime(m.joined_at)}</td>
                            </tr>
                          `
                        )}
                      </tbody>
                    </table>
                  </div>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">不可变幂等账本流水</span>
                  </div>
                  <div class="table-wrap">
                    <table class="mx-table">
                      <thead>
                        <tr>
                          <th>类型</th>
                          <th>模型 / 渠道</th>
                          <th>数量</th>
                          <th>变动额度</th>
                          <th>时间</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${(this.ledger.entries ?? []).length === 0
                          ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:24px;">暂无账本流水</td></tr>`
                          : (this.ledger.entries ?? []).map(
                              (l) => html`
                                <tr>
                                  <td>
                                    <span class="badge ${l.amount_micros >= 0 ? 'st-ok' : 'st-muted'}">
                                      ${l.entry_type}
                                    </span>
                                  </td>
                                  <td class="mono">${l.model || l.provider || '—'}</td>
                                  <td class="tnum">${l.quantity} ${l.unit}</td>
                                  <td class="tnum" style="font-weight:600;">
                                    ${l.amount_micros >= 0 ? '+' : ''}${formatCredits(l.amount_micros)}
                                  </td>
                                  <td class="muted">${formatRelativeTime(l.created_at)}</td>
                                </tr>
                              `
                            )}
                      </tbody>
                    </table>
                  </div>
                </div>
              `
            : null}

          ${this.section === 'appearance'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>界面主题外观</h2>
                  </div>
                  <div class="grid-2">
                    <div
                      class="select-card ${appState.theme === 'light' ? 'selected' : ''}"
                      @click=${() => {
                        if (appState.theme !== 'light') appState.toggleTheme();
                        this.requestUpdate();
                      }}
                    >
                      <div style="display:flex;align-items:center;gap:12px;">
                        <div class="tile tile-amber">${mxIcon('sun', 18)}</div>
                        <div>
                          <div style="font-weight:600;">浅色精致模式（Light）</div>
                          <div class="muted" style="font-size:12.5px;">#F7F7FA 画布与纯白卡片，适合日间高频研发</div>
                        </div>
                      </div>
                    </div>
                    <div
                      class="select-card ${appState.theme === 'dark' ? 'selected' : ''}"
                      @click=${() => {
                        if (appState.theme !== 'dark') appState.toggleTheme();
                        this.requestUpdate();
                      }}
                    >
                      <div style="display:flex;align-items:center;gap:12px;">
                        <div class="tile tile-slate">${mxIcon('moon', 18)}</div>
                        <div>
                          <div style="font-weight:600;">深色专注模式（Dark）</div>
                          <div class="muted" style="font-size:12.5px;">柔和深灰层次与高对比度日志流，减轻夜间视疲劳</div>
                        </div>
                      </div>
                    </div>
                  </div>
                </div>
              `
            : null}
        </div>
      </div>

      ${this.isDirty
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
