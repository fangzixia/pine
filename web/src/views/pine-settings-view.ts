import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AIEnginesStatus,
  type OrgSettingsMap,
  type SecretMeta,
  type SystemAIEngine,
} from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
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

type SettingsSection = 'engine' | 'mcp' | 'runtime' | 'secrets' | 'notifications' | 'audit' | 'appearance';

function normalizeEngineKey(raw: unknown): SystemAIEngine {
  if (raw === 'codex' || raw === 'antigravity' || raw === 'codebuddy' || raw === 'cursor') return raw;
  return 'builtin';
}

function secretKindLabel(kind: string): string {
  switch (kind) {
    case 'llm_byok':
      return '内置模型渠道';
    case 'engine_codex_creds':
      return 'OpenAI Codex 引擎';
    case 'engine_antigravity_creds':
      return 'Google Antigravity 引擎';
    case 'engine_codebuddy_creds':
      return 'CodeBuddy Code 引擎';
    case 'engine_cursor_creds':
      return 'Grok Build 引擎';
    case 'mcp_credential':
      return 'MCP 外部工具';
    case 'git_credential':
      return 'Git 仓库凭据';
    case 'env_secret':
      return '组织共享密钥';
    default:
      return kind || '托管凭据';
  }
}

/**
 * 平台设置视图（左侧纵向菜单：AI 引擎 / MCP 外部工具 / 运行策略 / 密钥库 / 外部通知渠道 / 操作审计 / 外观）。
 * 模型渠道归属「AI 引擎 → Pine 内置 Harness」内联管理；MCP 外部工具作为平台级能力供全部五引擎共享。
 */
@customElement('pine-settings-view')
export class PineSettingsView extends LitElement {
  @state() private section: SettingsSection = 'engine';
  @state() private savedSettings: OrgSettingsMap = {};
  @state() private draftSettings: OrgSettingsMap = {};
  @state() private savingSettings = false;

  @state() private secrets: SecretMeta[] = [];
  @state() private mcpCount = 0;
  @state() private enginesStatus: AIEnginesStatus | null = null;

  @state() private secretName = '';
  @state() private secretVal = '';
  @state() private rotatingSecret: SecretMeta | null = null;
  @state() private rotateSecretVal = '';
  @state() private rotatingBusy = false;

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
      input[type='range'] {
        accent-color: var(--pine-primary);
        width: 170px;
        cursor: pointer;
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
      const [settings, secrets, mcpServers, enginesStatus] = await Promise.all([
        api.getOrgSettings(),
        canSecret ? api.listSecrets().catch(() => [] as SecretMeta[]) : Promise.resolve([] as SecretMeta[]),
        api.listMCPServers().catch(() => []),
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
        codex_reasoning_effort: '',
        codex_base_url: '',
        codex_openai_org: '',
        codex_openai_project: '',
        codex_azure_api_version: '',
        antigravity_auth_mode: 'oauth_bundle',
        antigravity_model: '',
        antigravity_reasoning_effort: '',
        antigravity_gcp_project: '',
        antigravity_gcp_location: 'global',
        codebuddy_auth_mode: 'api_key',
        codebuddy_model: '',
        codebuddy_reasoning_effort: '',
        codebuddy_internet_env: 'internal',
        codebuddy_base_url: '',
        cursor_auth_mode: 'api_key',
        cursor_model: '',
        cursor_reasoning_effort: '',
        ...settings,
      };
      this.savedSettings = { ...base };
      this.draftSettings = { ...base };
      this.secrets = secrets ?? [];
      this.mcpCount = mcpServers?.length ?? 0;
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

  private async refreshSecrets(): Promise<void> {
    if (!appState.can('secret:manage')) return;
    this.secrets = await api.listSecrets().catch(() => this.secrets);
  }

  private async addSecret(e: Event): Promise<void> {
    e.preventDefault();
    if (!appState.can('secret:manage')) {
      appState.showToast('当前角色无权创建密钥', 'warning');
      return;
    }
    if (!this.secretName.trim() || !this.secretVal.trim()) return;
    try {
      await api.upsertSecret({ scope: 'org', kind: 'env_secret', name: this.secretName.trim(), value: this.secretVal });
      this.secretName = '';
      this.secretVal = '';
      await this.refreshSecrets();
      appState.showToast('组织共享密钥已加密保存', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存密钥失败', 'danger');
    }
  }

  private async confirmRotateSecret(): Promise<void> {
    if (!this.rotatingSecret || !this.rotateSecretVal.trim()) return;
    this.rotatingBusy = true;
    try {
      await api.upsertSecret({
        scope: 'org',
        kind: 'env_secret',
        name: this.rotatingSecret.name,
        value: this.rotateSecretVal,
      });
      this.rotatingSecret = null;
      this.rotateSecretVal = '';
      await this.refreshSecrets();
      appState.showToast('密钥已轮换更新，所有引用项目将在下次运行生效', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '轮换密钥失败', 'danger');
    } finally {
      this.rotatingBusy = false;
    }
  }

  private async removeSharedSecret(s: SecretMeta): Promise<void> {
    if (!appState.can('secret:manage')) {
      appState.showToast('当前角色无权删除密钥', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `删除组织共享密钥「${s.name}」？`,
      message: '删除后引用该密钥的项目在开发沙箱与部署运行时将无法继续读取该值，此操作不可恢复。',
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.deleteSecret(s.id);
      await this.refreshSecrets();
      appState.showToast('已删除组织共享密钥', 'info');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '删除密钥失败', 'danger');
    }
  }

  override render() {
    const autoFix = Boolean(this.draftSettings['auto_fix_tests']);
    const autoPreview = Boolean(this.draftSettings['auto_preview']);
    const timeoutMin = Number(this.draftSettings['task_timeout_min'] ?? 20);
    const maxConc = Number(this.draftSettings['max_concurrency'] ?? 3);
    const savedEngine = normalizeEngineKey(this.savedSettings['ai_engine'] ?? this.enginesStatus?.active_engine);
    const canOrgManage = appState.can('org:manage');
    const canSecretManage = appState.can('secret:manage');

    const navItems: PineSettingsNavItem[] = [
      { id: 'engine', label: 'AI 引擎', icon: 'cpu' },
      { id: 'mcp', label: 'MCP 外部工具', icon: 'globe', badge: this.mcpCount ? String(this.mcpCount) : undefined },
      { id: 'runtime', label: '运行策略', icon: 'box' },
      { id: 'secrets', label: '密钥库', icon: 'key', badge: this.secrets.length ? String(this.secrets.length) : undefined },
      { id: 'notifications', label: '外部通知渠道', icon: 'bell' },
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
                .savedEngine=${savedEngine}
                ?canManage=${canOrgManage}
                .enginesStatus=${this.enginesStatus}
                @draft-patch=${(e: CustomEvent<OrgSettingsMap>) => this.patchDraft(e.detail)}
                @engines-status-change=${(e: CustomEvent<AIEnginesStatus>) => {
                  const next = e.detail;
                  this.enginesStatus = next;
                  const ag = next.antigravity;
                  const cx = next.codex;
                  const cb = next.codebuddy;
                  const cur = next.cursor;
                  const syncedPatch: OrgSettingsMap = {
                    codex_auth_mode: cx.auth_mode,
                    ...(cx.base_url !== undefined ? { codex_base_url: cx.base_url } : {}),
                    ...(cx.openai_org !== undefined ? { codex_openai_org: cx.openai_org } : {}),
                    ...(cx.openai_project !== undefined ? { codex_openai_project: cx.openai_project } : {}),
                    ...(cx.azure_api_version !== undefined ? { codex_azure_api_version: cx.azure_api_version } : {}),
                    antigravity_auth_mode: ag.auth_mode,
                    ...(ag.gcp_project !== undefined ? { antigravity_gcp_project: ag.gcp_project } : {}),
                    ...(ag.gcp_location ? { antigravity_gcp_location: ag.gcp_location } : {}),
                    ...(cb
                      ? {
                          codebuddy_auth_mode: cb.auth_mode,
                          codebuddy_internet_env: cb.internet_env,
                          ...(cb.base_url !== undefined ? { codebuddy_base_url: cb.base_url } : {}),
                        }
                      : {}),
                    ...(cur ? { cursor_auth_mode: cur.auth_mode } : {}),
                  };
                  this.savedSettings = { ...this.savedSettings, ...syncedPatch };
                  this.draftSettings = { ...this.draftSettings, ...syncedPatch };
                  void this.refreshSecrets();
                }}
                @secrets-change=${() => {
                  void this.refreshSecrets();
                }}
              ></pine-settings-engine-panel>
            `
          : null}

        ${this.section === 'mcp'
          ? html`
              <pine-settings-integrations-panel
                mode="mcp"
                @mcp-count-change=${(e: CustomEvent<number>) => {
                  this.mcpCount = e.detail;
                }}
                @secrets-change=${() => {
                  void this.refreshSecrets();
                }}
              ></pine-settings-integrations-panel>
            `
          : null}

        ${this.section === 'runtime'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>沙箱与并发</h2>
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

              <div class="card card-pad">
                <div class="section-head">
                  <h2>开发与验收策略</h2>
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
              </div>
            `
          : null}

        ${this.section === 'secrets'
          ? (() => {
              const sharedSecrets = this.secrets.filter((s) => s.scope === 'org' && s.kind === 'env_secret');
              const managedSecrets = this.secrets.filter((s) => !(s.scope === 'org' && s.kind === 'env_secret'));
              return html`
                <div class="card card-pad">
                  <div class="section-head">
                    <div class="row-gap">
                      <h2>组织共享密钥池</h2>
                      <span class="badge st-ai tnum">${sharedSecrets.length} 项</span>
                    </div>
                    <span class="badge st-ok mono">AES-256-GCM</span>
                  </div>
                  ${canSecretManage
                    ? html`
                        <form @submit=${this.addSecret} class="row-gap" style="margin-bottom:16px;">
                          <input
                            class="input mono"
                            style="width:220px;"
                            placeholder="密钥标识（如 NPM_TOKEN）"
                            .value=${this.secretName}
                            @input=${(e: Event) => {
                              this.secretName = (e.target as HTMLInputElement).value;
                            }}
                          />
                          <input
                            class="input mono"
                            type="password"
                            style="flex:1;min-width:200px;"
                            placeholder="密钥明文（同名提交自动轮换覆盖）"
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
                          当前角色缺少 <code class="mono">secret:manage</code> 权限，无法查看或管理组织密钥。
                        </pine-alert>
                      `}
                  <pine-data-table
                    borderless
                    ?empty=${sharedSecrets.length === 0}
                    emptyIcon="key"
                    emptyTitle="暂无组织共享密钥"
                  >
                    <table class="pine-table">
                      <thead>
                        <tr>
                          <th>密钥标识</th>
                          <th>最近引用</th>
                          <th>创建时间</th>
                          <th style="text-align:right;">操作</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${sharedSecrets.map(
                          (s) => html`
                            <tr>
                              <td class="mono" style="font-weight:600;">${s.name}</td>
                              <td class="muted tnum">${s.last_used_at ? formatRelativeTime(s.last_used_at) : '尚未使用'}</td>
                              <td class="muted tnum">${formatRelativeTime(s.created_at)}</td>
                              <td style="text-align:right;">
                                <div class="row-gap" style="justify-content:flex-end;">
                                  <button
                                    type="button"
                                    class="btn btn-outline btn-sm"
                                    ?disabled=${!canSecretManage}
                                    @click=${() => {
                                      this.rotatingSecret = s;
                                      this.rotateSecretVal = '';
                                    }}
                                  >
                                    轮换
                                  </button>
                                  <button
                                    type="button"
                                    class="btn btn-ghost btn-sm"
                                    ?disabled=${!canSecretManage}
                                    @click=${() => this.removeSharedSecret(s)}
                                  >
                                    删除
                                  </button>
                                </div>
                              </td>
                            </tr>
                          `
                        )}
                      </tbody>
                    </table>
                  </pine-data-table>
                </div>

                <div class="card card-pad">
                  <div class="section-head">
                    <div class="row-gap">
                      <h2>模块托管凭据总览</h2>
                      <span class="badge st-neutral tnum">${managedSecrets.length} 项</span>
                    </div>
                  </div>
                  <pine-data-table
                    borderless
                    ?empty=${managedSecrets.length === 0}
                    emptyIcon="lock"
                    emptyTitle="暂无模块托管凭据"
                  >
                    <table class="pine-table">
                      <thead>
                        <tr>
                          <th>名称</th>
                          <th>归属模块</th>
                          <th>作用域</th>
                          <th>创建时间</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${managedSecrets.map(
                          (s) => html`
                            <tr>
                              <td class="mono" style="font-weight:600;">${s.name}</td>
                              <td><span class="badge st-info">${secretKindLabel(s.kind)}</span></td>
                              <td><span class="badge st-neutral">${s.scope}</span></td>
                              <td class="muted tnum">${formatRelativeTime(s.created_at)}</td>
                            </tr>
                          `
                        )}
                      </tbody>
                    </table>
                  </pine-data-table>
                </div>
              `;
            })()
          : null}

        ${this.section === 'notifications'
          ? html`<pine-settings-integrations-panel mode="notifications"></pine-settings-integrations-panel>`
          : null}

        ${this.section === 'audit'
          ? html`<pine-settings-integrations-panel mode="audit"></pine-settings-integrations-panel>`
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
        <div slot="overlays">
          <pine-modal
            ?open=${Boolean(this.rotatingSecret)}
            heading="轮换组织共享密钥"
            subheading=${this.rotatingSecret?.name ?? ''}
            size="sm"
            @close=${() => {
              this.rotatingSecret = null;
              this.rotateSecretVal = '';
            }}
          >
            <pine-form-field label="新密钥明文" required flush>
              <input
                class="input mono"
                type="password"
                placeholder="输入新的密钥值..."
                .value=${this.rotateSecretVal}
                @input=${(e: Event) => {
                  this.rotateSecretVal = (e.target as HTMLInputElement).value;
                }}
              />
            </pine-form-field>
            <button
              slot="footer"
              type="button"
              class="btn btn-outline"
              @click=${() => {
                this.rotatingSecret = null;
                this.rotateSecretVal = '';
              }}
            >
              取消
            </button>
            <button
              slot="footer"
              type="button"
              class="btn btn-primary"
              ?disabled=${this.rotatingBusy || !this.rotateSecretVal.trim()}
              @click=${this.confirmRotateSecret}
            >
              ${this.rotatingBusy ? '更新中...' : '确认轮换'}
            </button>
          </pine-modal>
        </div>
      </pine-settings-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-view': PineSettingsView;
  }
}
