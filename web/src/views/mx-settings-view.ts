import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type BillingCatalog,
  type BillingSummary,
  type Job,
  type OrgLLMProvider,
  type OrgMember,
  type OrgRolesReadonly,
  type OrgSettingsMap,
  type SecretMeta,
} from '../api/client';
import { appState, formatRelativeTime, formatYuan } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';
import '../components/mx-charts';
import './mx-settings-integrations-panel';

type SettingsSection =
  | 'engine'
  | 'llm'
  | 'runtime'
  | 'secrets'
  | 'team'
  | 'notifications'
  | 'governance'
  | 'mcp'
  | 'appearance';

interface LLMPreset {
  id: string;
  label: string;
  icon: MxIconName;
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
 * 平台设置视图（1:1 对齐 design/settings.html：左侧纵向菜单 + 内置引擎与 BYOK/策略/密钥/套餐与用量/外观 + 底部悬浮保存栏）。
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
  // 成员开户（组织所有者/管理员为未注册邮箱开户并分配角色，账号密码由本人通过激活邮件设置）
  @state() private memberCreating = false;
  @state() private newMemberEmail = '';
  @state() private newMemberName = '';
  @state() private newMemberRole: 'admin' | 'member' = 'member';
  @state() private newMemberReason = '';
  @state() private memberBusy = false;
  /** 当前组织的角色权限矩阵（只读），用于开户时展示所选角色的权限范围。 */
  @state() private orgRoles: OrgRolesReadonly | null = null;
  @state() private billing: BillingSummary | null = null;
  @state() private catalog: BillingCatalog = { plans: [], engines: [] };
  @state() private billingBusy = false;
  @state() private capYuan = 0;
  @state() private jobs: Job[] = [];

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
      .biz-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
      }
      .biz-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
        min-width: 0;
      }
      .biz-label {
        font-size: 12.5px;
        color: var(--mx-text-muted);
      }
      .biz-value {
        font-size: 20px;
        font-weight: 700;
        margin: 6px 0 4px;
        color: var(--mx-text);
        overflow-wrap: anywhere;
      }
      .biz-sub {
        font-size: 12.5px;
        color: var(--mx-text-secondary);
        overflow-wrap: anywhere;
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
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        cursor: pointer;
        text-align: left;
        font-family: var(--mx-font-sans);
        transition: border-color 150ms ease, box-shadow 150ms ease;
      }
      .preset-card:hover {
        border-color: var(--mx-primary-border);
      }
      .preset-card.selected {
        border: 2px solid var(--mx-primary);
        background: var(--mx-primary-soft);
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
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        color: var(--mx-text-secondary);
        font-family: var(--mx-font-mono);
        font-size: 11.5px;
        cursor: pointer;
      }
      .model-chip.active {
        border-color: var(--mx-primary);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
      }
      @media (max-width: 900px) {
        .preset-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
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
        .usage-grid,
        .biz-grid {
          grid-template-columns: 1fr;
        }
      }
    `,
  ];

  private readonly onAppStateChange = (): void => {
    // 关闭研发模式时退出仅研发模式可见的分类，避免停留在已隐藏的设置页。
    if (!appState.devMode && this.section !== 'engine' && this.section !== 'appearance') {
      this.section = 'engine';
    }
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

  /**
   * 非研发模式下的业务化 AI 服务概览：仅展示组织、AI 可用性与本期用量，
   * 具体引擎、模型渠道、运行环境与权限矩阵统一收纳进研发模式。
   */
  private renderBusinessOverview(aiReady: boolean, aiKnown: boolean, readyCount: number) {
    const statusText = aiReady ? '可使用' : aiKnown ? '尚未就绪' : '平台托管';
    const statusTone = aiReady ? 'st-ok' : aiKnown ? 'st-warn' : 'st-info';
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>AI 服务</h2>
          <span class="badge ${statusTone}">${statusText}</span>
        </div>
        <div class="biz-grid">
          <div class="biz-card">
            <div class="biz-label">当前组织</div>
            <div class="biz-value">${appState.user?.org_name || '—'}</div>
            <div class="biz-sub">
              ${appState.user?.display_name ?? ''}${appState.user?.display_name ? ' · ' : ''}${this.roleLabel(appState.user?.role ?? '')}
            </div>
          </div>
          <div class="biz-card">
            <div class="biz-label">AI 生成与验收</div>
            <div class="biz-value">${aiReady ? 'AI 服务可用' : 'AI 服务暂不可用'}</div>
            <div class="biz-sub">
              ${aiReady ? `已启用 ${readyCount} 项 AI 能力` : aiKnown ? '请联系组织管理员开通' : '由平台统一提供'}
            </div>
          </div>
          <div class="biz-card">
            <div class="biz-label">本期 AI 用量</div>
            <div class="biz-value tnum">${this.billing ? formatYuan(this.billing.used_micros) : '—'}</div>
            <div class="biz-sub">
              ${this.billing ? `包含额度 ${formatYuan(this.billing.included_micros)}` : '暂无用量数据'}
            </div>
          </div>
        </div>
      </div>
    `;
  }

  private async load(): Promise<void> {
    try {
      const canSecret = appState.can('secret:manage');
      const canBilling = appState.can('billing:read');
      const canMemberAccount = appState.can('member:account');
      const emptyCatalog: BillingCatalog = { plans: [], engines: [] };
      const [settings, providers, secrets, members, billing, catalog, jobs, roles] = await Promise.all([
        api.getOrgSettings(),
        api.listLLMProviders(),
        canSecret ? api.listSecrets().catch(() => [] as SecretMeta[]) : Promise.resolve([] as SecretMeta[]),
        api.listMembers(),
        canBilling ? api.getBillingSummary().catch(() => null) : Promise.resolve(null),
        canBilling ? api.getBillingCatalog().catch(() => emptyCatalog) : Promise.resolve(emptyCatalog),
        api.listJobs().catch(() => [] as Job[]),
        canMemberAccount ? api.getOrgRoles().catch(() => null) : Promise.resolve(null),
      ]);
      const base: OrgSettingsMap = {
        ai_engine: 'builtin',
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
      this.jobs = jobs ?? [];
      this.orgRoles = roles ?? null;
      this.catalog = catalog ?? { plans: [], engines: [] };
      this.applyBilling(billing ?? null);
    } catch {
      appState.showToast('加载平台设置失败', 'danger');
    }
  }

  private applyBilling(billing: BillingSummary | null): void {
    this.billing = billing;
    appState.billing = billing;
    if (billing) {
      const fallbackCap = Math.ceil(billing.included_micros / 1_000_000) + 100;
      const currentCap = billing.monthly_cap_micros > 0 ? Math.ceil(billing.monthly_cap_micros / 1_000_000) : 0;
      this.capYuan = currentCap > 0 ? currentCap : fallbackCap;
    }
  }

  private statusLabel(status: string): string {
    switch (status) {
      case 'trialing':
        return '体验期';
      case 'active':
        return '生效中';
      case 'past_due':
        return '已欠费';
      case 'canceled':
        return '已取消';
      default:
        return status;
    }
  }

  private phaseLabel(phase: string): string {
    const names: Record<string, string> = {
      analyze: '需求分析',
      develop: '编码开发',
      verify: '验收核验',
      deploy: '发布部署',
      clarify: '需求澄清',
      assistant: '智能助手',
      style: '风格分析',
      diagnose: '故障诊断',
      ui_review: '界面审查',
    };
    return names[phase] ?? (phase || '其他');
  }

  private fmtDate(iso: string): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return '—';
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
  }

  /** 重新加载组织成员列表（开户、重发激活或移除成员后刷新展示）。 */
  private async refreshMembers(): Promise<void> {
    try {
      this.members = (await api.listMembers()) ?? [];
    } catch {
      // 刷新失败时保留现有列表
    }
  }

  private resetMemberForms(): void {
    this.memberCreating = false;
    this.newMemberEmail = '';
    this.newMemberName = '';
    this.newMemberRole = 'member';
    this.newMemberReason = '';
  }

  /** 当前操作者可分配的开户角色（与后端 domain.CanInviteRole 保持一致）：所有者可选管理员/成员，管理员仅可为成员开户。 */
  private memberRoleOptions(): Array<'admin' | 'member'> {
    const actor = appState.user?.role ?? '';
    if (actor === 'owner') return ['admin', 'member'];
    if (actor === 'admin') return ['member'];
    return [];
  }

  private roleLabel(role: string): string {
    if (role === 'owner') return '所有者';
    if (role === 'admin') return '管理员';
    return '成员';
  }

  /** 查询所选角色生效权限的中文名称（来自只读组织角色矩阵），用于开户时直观展示“角色即权限”。 */
  private rolePermissionLabels(role: string): string[] {
    const matrix = this.orgRoles;
    if (!matrix) return [];
    const labelByCode = new Map(matrix.permissions.map((p) => [p.code, p.label]));
    return (matrix.effective[role] ?? []).map((code) => labelByCode.get(code) ?? code);
  }

  private async openMemberCreate(): Promise<void> {
    this.resetMemberForms();
    this.memberCreating = true;
    if (!this.orgRoles) {
      try {
        this.orgRoles = await api.getOrgRoles();
      } catch {
        // 权限矩阵加载失败时仍可开户，仅不展示角色权限预览
      }
    }
  }

  /** 为未注册邮箱开户并加入当前组织并分配角色：账号不归属组织，密码由本人在激活邮件中设置。 */
  private async createMemberAccount(): Promise<void> {
    if (!appState.can('member:account')) {
      appState.showToast('当前角色缺少 member:account 权限，无法为成员开户', 'warning');
      return;
    }
    const email = this.newMemberEmail.trim().toLowerCase();
    if (!email || !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email)) {
      appState.showToast('请输入有效的邮箱地址', 'warning');
      return;
    }
    const role = this.newMemberRole;
    if (!this.memberRoleOptions().includes(role)) {
      appState.showToast('当前角色无权创建该角色成员', 'warning');
      return;
    }
    this.memberBusy = true;
    try {
      const created = await api.createOrgMemberAccount({
        email,
        display_name: this.newMemberName.trim() || undefined,
        role,
        reason: this.newMemberReason.trim() || undefined,
      });
      this.resetMemberForms();
      appState.showToast(
        `${this.roleLabel(created.role)}「${created.email}」已开户并加入本组织，已按角色分配权限；激活邮件已发送，由本人点击链接设置密码后即可登录`,
        'success'
      );
      await this.refreshMembers();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '成员开户失败', 'danger');
    } finally {
      this.memberBusy = false;
    }
  }

  /** 对待激活成员重发激活邮件（签发新令牌并使旧令牌失效）。 */
  private async resendMemberActivation(m: OrgMember): Promise<void> {
    if (!appState.can('member:account')) {
      appState.showToast('当前角色缺少 member:account 权限，无法重发激活', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `向「${m.email}」重发激活邮件？`,
      message: '系统将向该邮箱发送新的激活链接（7 天内有效），此前未使用的激活链接将立即失效。',
      confirmText: '确认发送',
      tone: 'primary',
    });
    if (!ok) return;
    this.memberBusy = true;
    try {
      await api.resendOrgMemberActivation(m.user_id);
      appState.showToast(`激活邮件已重新发送至 ${m.email}`, 'success');
      await this.refreshMembers();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '重发激活邮件失败', 'danger');
    } finally {
      this.memberBusy = false;
    }
  }

  private renderMemberCreatePanel() {
    if (!this.memberCreating) return null;
    const busy = this.memberBusy;
    const roleOptions = this.memberRoleOptions();
    const activeRole = roleOptions.includes(this.newMemberRole) ? this.newMemberRole : (roleOptions[0] ?? 'member');
    const permLabels = this.rolePermissionLabels(activeRole);
    const roleDesc = this.orgRoles?.roles.find((r) => r.code === activeRole)?.description ?? '';
    return html`
      <div class="card card-pad" style="margin-bottom:16px;border:1px solid var(--mx-border);">
        <div class="section-head" style="margin-bottom:10px;">
          <h2 style="font-size:15px;">成员开户</h2>
          <button class="btn btn-ghost btn-sm" @click=${() => this.resetMemberForms()}>关闭</button>
        </div>
        <div class="grid-2">
          <div class="field">
            <label class="field-label">登录邮箱</label>
            <input
              class="input"
              type="email"
              placeholder="member@example.com"
              .value=${this.newMemberEmail}
              @input=${(e: Event) => {
                this.newMemberEmail = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">显示名（可选）</label>
            <input
              class="input"
              placeholder="例如：李四"
              .value=${this.newMemberName}
              @input=${(e: Event) => {
                this.newMemberName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">组织角色</label>
            <select
              class="select"
              .value=${activeRole}
              @change=${(e: Event) => {
                this.newMemberRole = (e.target as HTMLSelectElement).value as 'admin' | 'member';
              }}
            >
              ${roleOptions.map(
                (r) => html`<option value=${r} ?selected=${r === activeRole}>
                  ${r === 'admin' ? '管理员 (admin)' : '成员 (member)'}
                </option>`
              )}
            </select>
            ${roleOptions.length <= 1
              ? html`<div class="muted" style="font-size:12px;margin-top:4px;">当前角色仅可为普通成员开户，管理员账号需由组织所有者创建</div>`
              : roleDesc
                ? html`<div class="muted" style="font-size:12px;margin-top:4px;">${roleDesc}</div>`
                : null}
          </div>
          <div class="field">
            <label class="field-label">开户原因（可选）</label>
            <input
              class="input"
              placeholder="例如：新员工入职"
              .value=${this.newMemberReason}
              @input=${(e: Event) => {
                this.newMemberReason = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>
        <div class="field" style="margin-top:12px;">
          <label class="field-label">角色权限（选择角色后自动分配）</label>
          <div style="display:flex;flex-wrap:wrap;gap:6px;">
            ${permLabels.length > 0
              ? permLabels.map((label) => html`<span class="badge st-info">${label}</span>`)
              : html`<span class="muted" style="font-size:12px;">所选角色将按组织权限矩阵自动获得对应权限</span>`}
          </div>
        </div>
        <div style="display:flex;gap:8px;align-items:center;margin-top:12px;">
          <button class="btn btn-primary btn-sm" ?disabled=${busy} @click=${() => this.createMemberAccount()}>
            ${busy ? '开户中...' : '开户并发送激活邮件'}
          </button>
          <button class="btn btn-ghost btn-sm" @click=${() => this.resetMemberForms()}>取消</button>
        </div>
      </div>
    `;
  }

  /** 根据操作者角色计算可授予的目标角色（与后端 domain.CanAssignRole 保持一致）。 */
  private assignableRoles(targetRole: string): Array<'owner' | 'admin' | 'member'> {
    const actor = appState.user?.role ?? '';
    if (actor === 'owner') return ['owner', 'admin', 'member'];
    if (actor === 'admin' && targetRole === 'member') return ['member'];
    return [];
  }

  /** 切换套餐：切换后开启新的计费周期，预算护栏恢复默认关闭。 */
  private async changePlan(planCode: string): Promise<void> {
    if (!appState.can('billing:manage')) {
      appState.showToast('当前角色无权修改套餐与预算', 'warning');
      return;
    }
    const plan = this.catalog.plans.find((p) => p.code === planCode);
    const ok = await appState.confirm({
      title: `切换至「${plan?.name ?? planCode}」套餐？`,
      message: '切换后将开启新的计费周期，本期用量重新累计，超量后付默认关闭。',
      confirmText: '确认切换',
      tone: 'primary',
    });
    if (!ok) return;
    this.billingBusy = true;
    try {
      const summary = await api.changeSubscription({ plan_code: planCode });
      this.applyBilling(summary);
      appState.showToast(`已切换至${summary.plan.name}`, 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '切换套餐失败', 'danger');
    } finally {
      this.billingBusy = false;
    }
  }

  /** 开启/关闭超量后付；开启时必须设置高于套餐包含额度的月度硬上限。 */
  private async toggleAutoOverage(): Promise<void> {
    if (!this.billing) return;
    if (!appState.can('billing:manage')) {
      appState.showToast('当前角色无权修改套餐与预算', 'warning');
      return;
    }
    const next = !this.billing.auto_overage;
    if (next) {
      const includedYuan = this.billing.included_micros / 1_000_000;
      if (this.capYuan <= includedYuan) {
        this.capYuan = Math.ceil(includedYuan) + 100;
      }
      const ok = await appState.confirm({
        title: '开启超量后付？',
        message: `开启后，本期用量超过包含额度（${formatYuan(this.billing.included_micros)}）的部分将按实际用量计费，且不超过月度上限 ${this.capYuan.toLocaleString('zh-CN')} 元。`,
        confirmText: '开启',
        tone: 'primary',
      });
      if (!ok) return;
    }
    this.billingBusy = true;
    try {
      const summary = next
        ? await api.changeSubscription({ auto_overage: true, monthly_cap_micros: Math.round(this.capYuan * 1_000_000) })
        : await api.changeSubscription({ auto_overage: false });
      this.applyBilling(summary);
      appState.showToast(next ? '已开启超量后付并设置月度上限' : '已关闭超量后付，用量用尽后暂停新任务', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '更新预算保护失败', 'danger');
    } finally {
      this.billingBusy = false;
    }
  }

  private async saveCap(): Promise<void> {
    if (!this.billing || !this.billing.auto_overage) return;
    if (!appState.can('billing:manage')) {
      appState.showToast('当前角色无权修改套餐与预算', 'warning');
      return;
    }
    this.billingBusy = true;
    try {
      const summary = await api.changeSubscription({ monthly_cap_micros: Math.round(this.capYuan * 1_000_000) });
      this.applyBilling(summary);
      appState.showToast('月度上限已更新', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存月度上限失败', 'danger');
    } finally {
      this.billingBusy = false;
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

  private inferBrandIcon(p: OrgLLMProvider): MxIconName {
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
      appState.showToast('BYOK 模型渠道已添加', 'success');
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
    const requirePlan = Boolean(this.draftSettings['require_plan_review']);
    const autoPreview = Boolean(this.draftSettings['auto_preview']);
    const timeoutMin = Number(this.draftSettings['task_timeout_min'] ?? 20);
    const maxConc = Number(this.draftSettings['max_concurrency'] ?? 3);
    const canOrgManage = appState.can('org:manage');
    const canSecretManage = appState.can('secret:manage');
    const canBillingRead = appState.can('billing:read');
    const canBillingManage = appState.can('billing:manage');
    const canMemberManage = appState.can('member:manage');
    const canMemberAccount = appState.can('member:account');
    const devMode = appState.devMode;

    // AI 引擎可用性：平台引擎目录仅具备计费查看权限时可见，普通成员按自有渠道推断。
    const engines = this.catalog.engines ?? [];
    const readyCount = engines.filter((e) => e.enabled && e.configured).length + this.providers.length;
    const aiKnown = engines.length > 0 || this.providers.length > 0;
    const aiReady = readyCount > 0;

    const allNavItems: Array<{ k: SettingsSection; l: string; icon: MxIconName }> = [
      { k: 'engine', l: devMode ? 'AI 引擎' : 'AI 服务', icon: 'cpu' },
      { k: 'llm', l: '内置引擎与 BYOK', icon: 'sparkles' },
      { k: 'runtime', l: '运行环境', icon: 'box' },
      { k: 'secrets', l: '密钥库', icon: 'key' },
      { k: 'team', l: '套餐与用量', icon: 'users' },
      { k: 'notifications', l: '外部通知渠道', icon: 'bell' },
      { k: 'governance', l: '邀请与审计日志', icon: 'key' },
      { k: 'mcp', l: 'MCP 外部工具', icon: 'globe' },
      { k: 'appearance', l: '外观', icon: 'sun' },
    ];
    // 默认仅保留业务化 AI 服务与外观；模型渠道、密钥、通知、MCP、成员与审计仅在研发模式可见。
    const navItems = devMode
      ? allNavItems
      : allNavItems.filter((n) => n.k === 'engine' || n.k === 'appearance');
    const active: SettingsSection =
      devMode || this.section === 'engine' || this.section === 'appearance' ? this.section : 'engine';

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
                class="side-item ${active === n.k ? 'active' : ''}"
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
          ${active === 'engine'
            ? devMode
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
                        },
                        {
                          id: 'cli',
                          tile: 'tile-indigo',
                          icon: 'terminal' as MxIconName,
                          title: '外部 CLI 托管',
                        },
                        {
                          id: 'hybrid',
                          tile: 'tile-sky',
                          icon: 'layers' as MxIconName,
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
                            <div class="tile ${eng.tile}">${mxIcon(eng.icon, 16)}</div>
                            ${aiEngine === eng.id
                              ? html`<span style="color:var(--mx-primary);">${mxIcon('check', 18)}</span>`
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
                      <div style="font-weight:600;font-size:13.5px;">开发前生成实现计划</div>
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

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>本周 AI 用量趋势</h2>
                    <button
                      class="btn btn-ghost btn-sm"
                      @click=${() => {
                        this.section = 'team';
                      }}
                    >
                      查看本期用量明细 ${mxIcon('chevron-right', 14)}
                    </button>
                  </div>
                  <div class="usage-grid">
                    ${(() => {
                      const charges = this.billing?.charges ?? [];
                      const todayStart = new Date();
                      todayStart.setHours(0, 0, 0, 0);
                      const dayTotals = Array.from({ length: 7 }, () => 0);
                      for (const c of charges) {
                        const ts = new Date(c.created_at).getTime();
                        if (Number.isNaN(ts)) continue;
                        const idx = 6 - Math.floor((todayStart.getTime() + 86_400_000 - ts) / 86_400_000);
                        if (idx >= 0 && idx < 7) dayTotals[idx] = (dayTotals[idx] ?? 0) + c.amount_micros;
                      }
                      const rawSpark = dayTotals.map((v) => Math.round((v / 1_000_000) * 100) / 100);
                      const costSpark = rawSpark.some((v) => v > 0) ? rawSpark : [0, 0, 0, 0, 0, 0];

                      const sevenDaysAgo = Date.now() - 7 * 24 * 3600 * 1000;
                      const recentDurs = this.jobs
                        .filter((j) => j.started_at && j.finished_at && new Date(j.created_at).getTime() >= sevenDaysAgo)
                        .map((j) =>
                          Math.max(
                            1,
                            Math.round((new Date(j.finished_at!).getTime() - new Date(j.started_at!).getTime()) / 1000)
                          )
                        );
                      const avgSec =
                        recentDurs.length > 0
                          ? Math.round(recentDurs.reduce((a, b) => a + b, 0) / recentDurs.length)
                          : 0;
                      const avgLabel =
                        recentDurs.length === 0
                          ? '—'
                          : avgSec < 60
                            ? `${avgSec}s`
                            : `${Math.floor(avgSec / 60)}m ${avgSec % 60}s`;
                      const durSpark = recentDurs.length >= 2 ? recentDurs.slice(-7) : [0, 0, 0, 0, 0, 0];
                      const provSpark =
                        this.providers.length > 0
                          ? Array.from({ length: 6 }, (_, i) => (i === 5 ? this.providers.length : this.providers.length))
                          : [0, 0, 0, 0, 0, 0];

                      return html`
                        <div class="usage-card">
                          <div class="muted" style="font-size:12px;">本期已用 / 包含用量</div>
                          <div class="tnum" style="font-size:20px;font-weight:700;margin:4px 0 8px;">
                            ${this.billing
                              ? html`${formatYuan(this.billing.used_micros)}
                                  <span class="muted" style="font-size:12px;font-weight:500;">
                                    / ${formatYuan(this.billing.included_micros)}
                                  </span>`
                              : '—'}
                          </div>
                          <mx-sparkline .values=${costSpark} color="var(--mx-primary)"></mx-sparkline>
                        </div>
                        <div class="usage-card">
                          <div class="muted" style="font-size:12px;">当前套餐</div>
                          <div class="tnum" style="font-size:20px;font-weight:700;margin:4px 0 8px;">
                            ${this.billing ? this.billing.plan.name : '—'}
                          </div>
                          <mx-sparkline .values=${provSpark} color="var(--mx-ai)"></mx-sparkline>
                        </div>
                        <div class="usage-card">
                          <div class="muted" style="font-size:12px;">近 7 天平均耗时（${recentDurs.length} 次任务）</div>
                          <div class="tnum" style="font-size:22px;font-weight:700;margin:4px 0 8px;">${avgLabel}</div>
                          <mx-sparkline .values=${durSpark} color="var(--mx-success)"></mx-sparkline>
                        </div>
                      `;
                    })()}
                  </div>
                </div>
              `
              : this.renderBusinessOverview(aiReady, aiKnown, readyCount)
            : null}

          ${active === 'llm'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>平台内置 AI 引擎</h2>
                    <span class="badge st-ai">默认使用 · 按套餐用量计费</span>
                  </div>
                  <div class="grid-3">
                    ${(this.catalog.engines ?? []).map(
                      (e) => html`
                        <div class="usage-card" style="cursor:default;">
                          <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;">
                            <div style="font-weight:600;font-size:13.5px;">${e.display_name}</div>
                            <span class="badge ${e.enabled && e.configured ? 'st-ok' : 'st-muted'}">
                              ${!e.enabled ? '已停用' : e.configured ? '已就绪' : '未配置密钥'}
                            </span>
                          </div>
                        </div>
                      `
                    )}
                  </div>
                </div>

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>自有模型渠道（BYOK）</h2>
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
                            ${mxIcon(preset.icon, 17)}
                          </span>
                          <div style="min-width:0;flex:1;">
                            <div style="font-size:13px;font-weight:600;color:var(--mx-text);">${preset.label}</div>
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
                              ? 'var(--mx-success-border)'
                              : 'var(--mx-danger-border)'};background:${this.llmTestResult.ok
                              ? 'var(--mx-success-soft)'
                              : 'var(--mx-danger-soft)'};color:${this.llmTestResult.ok ? 'var(--mx-success)' : 'var(--mx-danger)'};"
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
                          ${mxIcon('refresh', 14)} ${this.llmTesting ? '测试中...' : '测试连接'}
                        </button>
                        <button class="btn btn-primary" ?disabled=${!canOrgManage}>${mxIcon('plus', 14)} 添加渠道</button>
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
                    <table class="mx-table">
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
                                        ${mxIcon(this.inferBrandIcon(p), 16)}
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

          ${active === 'runtime'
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

          ${active === 'secrets'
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
                          <button class="btn btn-primary">${mxIcon('plus', 14)} 保存密钥</button>
                        </form>
                      `
                    : html`
                        <div class="muted" style="font-size:12.5px;margin-bottom:16px;">
                          当前角色缺少 <code>secret:manage</code> 权限，无法查看或创建组织密钥。
                        </div>
                      `}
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

          ${active === 'team'
            ? html`
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>当前套餐与本期用量</h2>
                    ${this.billing
                      ? html`<span class="badge ${this.billing.subscription.status === 'active' ? 'st-ok' : 'st-info'}">
                          ${this.statusLabel(this.billing.subscription.status)}
                        </span>`
                      : null}
                  </div>
                  ${this.billing
                    ? html`
                        <div style="display:flex;justify-content:space-between;flex-wrap:wrap;gap:16px;align-items:flex-end;">
                          <div>
                            <div class="muted" style="font-size:12.5px;">当前套餐</div>
                            <div style="font-size:26px;font-weight:700;margin-top:2px;">${this.billing.plan.name}</div>
                            <div class="muted" style="font-size:12px;margin-top:4px;">
                              ${this.billing.plan.monthly_price_micros > 0
                                ? `${formatYuan(this.billing.plan.monthly_price_micros)} / 月`
                                : this.billing.plan.code === 'enterprise'
                                  ? '按合同定价'
                                  : '免费'} · 本期 ${this.fmtDate(this.billing.period_start)} 至
                              ${this.fmtDate(this.billing.period_end)}
                            </div>
                          </div>
                          <div style="text-align:right;">
                            <div class="muted" style="font-size:12.5px;">本期已用 / 包含用量</div>
                            <div class="tnum" style="font-size:26px;font-weight:700;margin-top:2px;">
                              ${formatYuan(this.billing.used_micros)}
                              <span class="muted" style="font-size:14px;font-weight:500;">
                                / ${formatYuan(this.billing.included_micros)}
                              </span>
                            </div>
                            <div class="muted" style="font-size:12px;margin-top:4px;">
                              剩余 ${formatYuan(this.billing.remaining_micros)}${this.billing.overage_micros > 0
                                ? ` · 超量 ${formatYuan(this.billing.overage_micros)}`
                                : ''}
                            </div>
                          </div>
                        </div>
                        <div style="margin-top:14px;height:8px;border-radius:9999px;background:var(--mx-surface-muted);overflow:hidden;">
                          <div
                            style="height:100%;width:${Math.min(100, Math.max(1, Math.round(this.billing.usage_percent)))}%;border-radius:9999px;background:${this.billing.usage_percent >= 90
                              ? 'linear-gradient(90deg,var(--mx-warning),var(--mx-danger))'
                              : 'linear-gradient(90deg,var(--mx-primary),var(--mx-ai))'};"
                          ></div>
                        </div>
                      `
                    : html`
                        <div class="muted" style="font-size:13px;">
                          ${canBillingRead
                            ? '暂无套餐信息'
                            : '当前角色缺少 billing:read 权限，无法查看套餐与用量。'}
                        </div>
                      `}
                </div>

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>用量预算保护</h2>
                  </div>
                  ${this.billing
                    ? html`
                        <div class="setting-row">
                          <div>
                            <div style="font-weight:600;font-size:13.5px;">允许超量后付</div>
                          </div>
                          <button
                            type="button"
                            class="switch ${this.billing.auto_overage ? 'on' : ''}"
                            aria-label="允许超量后付"
                            ?disabled=${this.billingBusy || !canBillingManage}
                            @click=${() => this.toggleAutoOverage()}
                          ></button>
                        </div>
                        ${this.billing.auto_overage
                          ? html`
                              <div class="setting-row">
                                <div>
                                  <div style="font-weight:600;font-size:13.5px;">月度硬上限</div>
                                </div>
                                <div style="display:flex;gap:8px;align-items:center;">
                                  <input
                                    class="input"
                                    type="number"
                                    min="1"
                                    step="100"
                                    style="width:140px;"
                                    .value=${String(this.capYuan)}
                                    @input=${(e: Event) => {
                                      this.capYuan = Number((e.target as HTMLInputElement).value) || 0;
                                    }}
                                  />
                                  <span class="muted" style="font-size:12px;">元</span>
                                  <button
                                    class="btn btn-secondary btn-sm"
                                    ?disabled=${this.billingBusy || !canBillingManage}
                                    @click=${() => this.saveCap()}
                                  >
                                    保存上限
                                  </button>
                                </div>
                              </div>
                            `
                          : null}
                      `
                    : null}
                </div>

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>套餐目录</h2>
                    <span class="badge st-info">Plan + Usage</span>
                  </div>
                  <div class="grid-3">
                    ${(this.catalog.plans ?? []).map(
                      (plan) => html`
                        <div
                          class="select-card ${this.billing?.plan.code === plan.code ? 'selected' : ''}"
                          style="cursor:default;display:flex;flex-direction:column;"
                        >
                          <div style="display:flex;justify-content:space-between;align-items:center;margin-bottom:6px;">
                            <div style="font-weight:600;font-size:14px;">${plan.name}</div>
                            ${this.billing?.plan.code === plan.code
                              ? html`<span class="badge st-ok">当前套餐</span>`
                              : null}
                          </div>
                          <div class="tnum" style="font-size:18px;font-weight:700;margin-bottom:4px;">
                            ${plan.code === 'enterprise'
                              ? '按合同定价'
                              : plan.monthly_price_micros > 0
                                ? `${formatYuan(plan.monthly_price_micros)}/月`
                                : '免费'}
                          </div>
                          <div class="muted" style="font-size:12px;line-height:1.5;margin-bottom:8px;">
                            ${plan.description}
                          </div>
                          <div class="muted" style="font-size:12px;line-height:1.6;flex:1;">
                            包含用量：${plan.included_usage_micros > 0
                              ? `${formatYuan(plan.included_usage_micros)} / 月`
                              : '按合同约定'}<br />
                            应用 ${plan.max_apps} 个 · 成员 ${plan.max_members} 人 · 并发 ${plan.max_concurrency}
                          </div>
                          ${this.billing?.plan.code !== plan.code && plan.code !== 'trial' && canBillingManage
                            ? html`
                                <button
                                  class="btn btn-secondary btn-sm"
                                  style="margin-top:10px;"
                                  ?disabled=${this.billingBusy}
                                  @click=${() => this.changePlan(plan.code)}
                                >
                                  切换到此套餐
                                </button>
                              `
                            : null}
                        </div>
                      `
                    )}
                  </div>
                </div>

                ${this.renderMemberCreatePanel()}
                <div class="card">
                  <div class="card-header">
                    <div style="display:flex;align-items:center;gap:10px;">
                      <span style="font-weight:600;">组织成员</span>
                      <span class="muted" style="font-size:12px;">${this.members.length} 名成员</span>
                    </div>
                    ${canMemberAccount
                      ? html`
                          <button class="btn btn-primary btn-sm" @click=${() => this.openMemberCreate()}>
                            + 成员开户
                          </button>
                        `
                      : null}
                  </div>
                  <div class="table-wrap">
                    <table class="mx-table">
                      <thead>
                        <tr>
                          <th>成员</th>
                          <th>邮箱</th>
                          <th>角色</th>
                          <th>加入时间</th>
                          ${canMemberAccount ? html`<th style="text-align:right;">账号管理</th>` : null}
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
                              <td>
                                ${canMemberManage &&
                                m.user_id !== appState.user?.user_id &&
                                this.assignableRoles(m.role).length > 0
                                  ? html`
                                      <select
                                        class="select"
                                        style="height:28px;padding:0 8px;font-size:12px;width:auto;"
                                        .value=${m.role}
                                        @change=${async (e: Event) => {
                                          const nextRole = (e.target as HTMLSelectElement).value as
                                            | 'owner'
                                            | 'admin'
                                            | 'member';
                                          try {
                                            await api.updateOrgMemberRole(m.user_id, nextRole);
                                            appState.showToast(`已将 ${m.display_name || m.email} 调整为 ${nextRole}`, 'success');
                                            await this.refreshMembers();
                                          } catch (err) {
                                            appState.showToast(
                                              err instanceof ApiClientError ? err.message : '调整角色失败',
                                              'danger'
                                            );
                                            await this.refreshMembers();
                                          }
                                        }}
                                      >
                                        ${this.assignableRoles(m.role).map(
                                          (r) => html`<option value=${r} ?selected=${r === m.role}>${r}</option>`
                                        )}
                                      </select>
                                    `
                                  : html`<span class="badge st-info">${m.role}</span>`}
                              </td>
                              <td class="muted">${formatRelativeTime(m.joined_at)}</td>
                              ${canMemberAccount
                                ? html`
                                    <td style="text-align:right;">
                                      ${m.pending_activation
                                        ? html`
                                            <div style="display:flex;gap:6px;justify-content:flex-end;align-items:center;">
                                              <span class="badge st-warn">待激活</span>
                                              <button
                                                class="btn btn-outline btn-sm"
                                                ?disabled=${this.memberBusy}
                                                @click=${() => this.resendMemberActivation(m)}
                                              >
                                                重发激活
                                              </button>
                                            </div>
                                          `
                                        : null}
                                    </td>
                                  `
                                : null}
                            </tr>
                          `
                        )}
                      </tbody>
                    </table>
                  </div>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">本期用量明细</span>
                    <span class="muted" style="font-size:12px;">
                      近 ${(this.billing?.charges ?? []).length} 条
                    </span>
                  </div>
                  <div class="table-wrap">
                    <table class="mx-table">
                      <thead>
                        <tr>
                          <th>时间</th>
                          <th>阶段</th>
                          <th>引擎 / 模型</th>
                          <th>Token（输入 / 输出）</th>
                          <th>费用</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${(this.billing?.charges ?? []).length === 0
                          ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:24px;">本期暂无 AI 用量记录</td></tr>`
                          : (this.billing?.charges ?? []).map(
                              (c) => html`
                                <tr>
                                  <td class="muted">${formatRelativeTime(c.created_at)}</td>
                                  <td><span class="badge st-muted">${this.phaseLabel(c.phase)}</span></td>
                                  <td class="mono">${c.engine_code} · ${c.model || '—'}</td>
                                  <td class="tnum">${c.token_input.toLocaleString()} / ${c.token_output.toLocaleString()}</td>
                                  <td class="tnum" style="font-weight:600;">${formatYuan(c.amount_micros, 4)}</td>
                                </tr>
                              `
                            )}
                      </tbody>
                    </table>
                  </div>
                </div>
              `
            : null}

          ${active === 'notifications'
            ? html`<mx-settings-integrations-panel mode="notifications"></mx-settings-integrations-panel>`
            : null}

          ${active === 'governance'
            ? html`<mx-settings-integrations-panel mode="governance"></mx-settings-integrations-panel>`
            : null}

          ${active === 'mcp'
            ? html`<mx-settings-integrations-panel mode="mcp"></mx-settings-integrations-panel>`
            : null}

          ${active === 'appearance'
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
                        <div class="tile tile-amber">${mxIcon('sun', 18)}</div>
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
                        <div class="tile tile-slate">${mxIcon('moon', 18)}</div>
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
    'mx-settings-view': MxSettingsView;
  }
}
