import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  deriveMountPath,
  PROJECT_TYPE_OPTIONS,
  type ProjectType,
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
import type { PineKvItem, PineOptionItem, PineSegmentedOption } from '../components/ui';
import '../components/templates';
import type { PineWizardStep } from '../components/templates';
import '../components/repo';
import type { RepoAuthType, RepoProvider, RepoUrlItem } from '../components/repo';

const WIZARD_SOURCE_OPTIONS: readonly PineOptionItem[] = [
  {
    value: 'platform',
    label: '平台托管仓库',
    meta: '自动初始化 · 默认 main',
    icon: 'sparkles',
    iconTone: 'ok',
    tag: '推荐',
    tagTone: 'primary',
  },
  {
    value: 'external',
    label: '接入外部仓库',
    meta: 'GitHub / GitLab / Gitee / Gitea',
    icon: 'git',
    iconTone: 'primary',
  },
];

const WIZARD_DEPLOY_OPTIONS: readonly PineOptionItem[] = [
  {
    value: 'docker_local',
    label: '本平台容器',
    meta: '平台自动托管运行',
    icon: 'box',
    iconTone: 'info',
    tag: '托管',
    tagTone: 'primary',
  },
  {
    value: 'docker_ssh',
    label: '远程 SSH 主机',
    meta: '部署至自有服务器',
    icon: 'server',
    iconTone: 'primary',
  },
];

const STORAGE_MODE_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'platform', label: '平台托管' },
  { value: 'external', label: '接入外部实例' },
];

type ResourceProvisionMode = 'platform' | 'external';
type WizardStep = 1 | 2 | 3 | 4;

interface StorageOptionState {
  enabled: boolean;
  mode: ResourceProvisionMode;
  externalUrl: string;
}

/**
 * 新建项目向导视图：
 * 统一按「① 基本信息 → ② 源码存储 → ③ 数据存储 → ④ 部署平台（仅 Web 与后端服务）」分步创建，
 * 源码存储、数据存储与部署平台均支持「平台托管」与「接入外部资源」透明切换。
 */
@customElement('pine-new-project-view')
export class PineNewProjectView extends LitElement {
  @state() private step: WizardStep = 1;

  // Step 1: 基本信息
  /** 项目类型必须由用户显式选择，不设默认兜底类型。 */
  @state() private projectType: ProjectType | '' = '';
  @state() private customName = '';
  @state() private description = '';
  @state() private constraintNote = '';

  // Step 2: 源码存储（默认使用平台托管仓库，可切换接入外部 Git 仓库）
  @state() private sourceMode: ResourceProvisionMode = 'platform';
  @state() private repoProvider: RepoProvider = 'github';
  @state() private repoItems: RepoUrlItem[] = [{ repo_url: '', is_primary: true }];
  @state() private repoAuth: RepoAuthType = 'none';
  @state() private repoCredential = '';
  @state() private defaultBranch = '';
  @state() private remoteBranches: string[] = [];
  @state() private detectedDefaultBranch = '';
  @state() private branchesLoaded = false;
  @state() private probing = false;
  @state() private fetchingBranches = false;
  @state() private detectingAI = false;
  @state() private detectedSummary = '';
  @state() private repoStatus: {
    tested: boolean;
    ok: boolean;
    msg: string;
    techStack?: string[];
    installCmd?: string;
    buildCmd?: string;
    testCmd?: string;
    startCmd?: string;
    appPort?: number;
    healthPath?: string;
  } = { tested: false, ok: false, msg: '' };

  // Step 3: 数据存储（PostgreSQL / Redis / MinIO 均按需显式开启，避免不需要关系数据库的项目常驻空容器）
  @state() private pg: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };
  @state() private redis: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };
  @state() private minio: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };

  // Step 4: 部署平台（仅 Web 与后端服务，默认使用平台托管容器）
  @state() private deployProvider: 'docker_local' | 'docker_ssh' = 'docker_local';
  @state() private sshHost = '';
  @state() private sshPort = 22;
  @state() private sshUser = 'root';
  @state() private sshKey = '';
  @state() private testingSSH = false;
  @state() private sshTestResult: { ok: boolean; msg: string } | null = null;

  @state() private submitting = false;

  /** 仅 Web 与后端服务需要配置服务器部署平台；CLI 与桌面端直接交付构建产物。 */
  private isHostedType(): boolean {
    return this.projectType === 'web' || this.projectType === 'backend';
  }

  /** 切换项目类型；切到非部署形态时自动离开第 4 步。 */
  private selectProjectType(next: ProjectType): void {
    this.projectType = next;
    if (!this.isHostedType() && this.step === 4) {
      this.step = 3;
    }
  }

  /** 返回当前向导的步骤列表。 */
  private wizardSteps(): Array<{ n: WizardStep; label: string }> {
    return [
      { n: 1, label: '基本信息' },
      { n: 2, label: '源码存储' },
      { n: 3, label: '数据存储' },
      ...(this.isHostedType() ? [{ n: 4 as const, label: '部署平台' }] : []),
    ];
  }

  /** 当前项目类型展示标签。 */
  private projectTypeLabel(): string {
    return PROJECT_TYPE_OPTIONS.find((opt) => opt.value === this.projectType)?.label ?? '待选择';
  }

  /** 当前源码存储方式文案。 */
  private sourceTargetLabel(): string {
    return this.sourceMode === 'platform' ? '平台托管' : '外部仓库';
  }

  /** 当前数据存储方式文案。 */
  private storageTargetLabel(): string {
    const active = [this.pg, this.redis, this.minio].filter((s) => s.enabled);
    if (active.length === 0) return '未启用存储';
    return active.some((s) => s.mode === 'external') ? '含外部实例' : '平台托管';
  }

  /** 当前部署平台方式文案。 */
  private deployTargetLabel(): string {
    return this.deployProvider === 'docker_ssh' ? '远程 SSH' : '平台托管';
  }

  /** 推导展示用项目名称（外部仓库模式下支持从主仓库 URL 推导）。 */
  private derivedName(): string {
    if (this.customName.trim()) return this.customName.trim();
    if (this.sourceMode === 'external') {
      const firstUrl = this.repoItems[0]?.repo_url.trim() ?? '';
      if (firstUrl) return deriveMountPath(firstUrl);
    }
    return '';
  }

  /** 平台托管源码时按项目类型生成默认技术栈标签。 */
  private managedFallbackTechStack(projectType: ProjectType): string[] {
    if (projectType === 'cli' || projectType === 'backend') return ['Go'];
    if (projectType === 'desktop') return ['Electron', 'JavaScript'];
    return ['HTML5', 'CSS3', 'JavaScript'];
  }

  /** 触发外部 Git 仓库 AI 技术栈与运行配置探测。 */
  private async handleAIDetectRepo(): Promise<void> {
    const firstUrl = this.repoItems[0]?.repo_url?.trim() ?? '';
    if (!firstUrl) {
      appState.showToast('请先填写外部 Git 仓库地址', 'danger');
      return;
    }
    this.detectingAI = true;
    try {
      const res = await api.detectExternalRepo({
        repo_url: firstUrl,
        branch: this.defaultBranch.trim() || undefined,
        token: this.repoAuth === 'token' ? this.repoCredential.trim() : undefined,
      });
      this.detectedSummary = res.detected_summary;
      this.repoStatus = {
        tested: true,
        ok: true,
        msg: 'AI 自动探测完成，已填充技术栈与运行配置',
        techStack: res.tech_stack,
        installCmd: res.install_cmd,
        buildCmd: res.build_cmd,
        testCmd: res.test_cmd,
        startCmd: res.start_cmd,
        appPort: res.app_port,
        healthPath: res.health_path,
      };
      appState.showToast('AI 已完成外部仓库技术栈与功能探测', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : 'AI 探测失败', 'danger');
    } finally {
      this.detectingAI = false;
    }
  }

  /** 探测外部仓库连通性并获取远端分支列表。 */
  private async testRepo(targetUrl?: string): Promise<void> {
    const primaryUrl = (this.repoItems[0]?.repo_url ?? '').trim();
    const url = (targetUrl ?? primaryUrl).trim();
    if (!url) {
      appState.showToast('请先输入 Git 仓库地址', 'warning');
      return;
    }
    const isPrimary = url === primaryUrl;
    this.probing = true;
    if (isPrimary) {
      this.fetchingBranches = true;
    }
    try {
      const res = await api.testRepo(
        url,
        this.repoAuth,
        this.repoAuth !== 'none' ? this.repoCredential.trim() : undefined
      );
      this.repoStatus = {
        tested: true,
        ok: res.connected,
        msg: res.message ?? (res.connected ? `连通成功，检测到 ${res.branch_count} 个分支` : '仓库不可达'),
        techStack: res.tech_stack,
        installCmd: res.install_cmd,
        buildCmd: res.build_cmd,
        testCmd: res.test_cmd,
        startCmd: res.start_cmd,
        appPort: res.app_port,
        healthPath: res.health_path,
      };
      if (res.connected && url === primaryUrl) {
        const branches = res.branches ?? [];
        const detected = res.default_branch ?? '';
        this.remoteBranches = branches;
        this.detectedDefaultBranch = detected;
        this.branchesLoaded = true;
        if (branches.length > 0) {
          this.defaultBranch = detected && branches.includes(detected) ? detected : '';
        } else {
          this.defaultBranch = 'main';
        }
      }
      appState.showToast(this.repoStatus.msg, res.connected ? 'success' : 'warning');
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : '仓库探测失败';
      this.repoStatus = { tested: true, ok: false, msg };
      appState.showToast(msg, 'danger');
    } finally {
      this.probing = false;
      this.fetchingBranches = false;
    }
  }

  /** 测试远程 SSH 服务器连通性。 */
  private async testSSHConnection(): Promise<void> {
    if (!this.sshHost.trim()) {
      appState.showToast('请先填写 SSH 主机地址', 'warning');
      return;
    }
    this.testingSSH = true;
    this.sshTestResult = null;
    try {
      const res = await api.testSSH({
        host: this.sshHost.trim(),
        port: String(this.sshPort || 22),
        user: this.sshUser.trim() || 'root',
        credential: this.sshKey.trim() || undefined,
      });
      this.sshTestResult = { ok: res.connected, msg: res.message };
      appState.showToast(
        res.message,
        res.connected && res.docker_ready ? 'success' : res.connected ? 'warning' : 'danger'
      );
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : 'SSH 连接测试失败';
      this.sshTestResult = { ok: false, msg };
      appState.showToast(msg, 'danger');
    } finally {
      this.testingSSH = false;
    }
  }

  /** 校验数据存储步骤中已启用的外部实例连接地址。 */
  private validateExternalStorage(): string | null {
    if (this.pg.enabled && this.pg.mode === 'external' && !this.pg.externalUrl.trim()) {
      return '请填写外部 PostgreSQL 连接地址';
    }
    if (this.redis.enabled && this.redis.mode === 'external' && !this.redis.externalUrl.trim()) {
      return '请填写外部 Redis 连接地址';
    }
    if (this.minio.enabled && this.minio.mode === 'external' && !this.minio.externalUrl.trim()) {
      return '请填写外部 MinIO / S3 连接地址';
    }
    return null;
  }

  /** 校验当前步骤并前进到下一步。 */
  private goNextStep(): void {
    const steps = this.wizardSteps();
    if (this.step === 1 && !this.projectType) {
      appState.showToast('请先选择项目类型', 'warning');
      return;
    }
    if (this.step === 2) {
      if (this.sourceMode === 'platform') {
        if (!this.customName.trim()) {
          this.step = 1;
          appState.showToast('选择平台托管源码时，请先填写项目名称', 'warning');
          return;
        }
      } else {
        if (!this.repoItems.some((r) => r.repo_url.trim() !== '')) {
          appState.showToast('请先填写 Git 仓库地址', 'warning');
          return;
        }
        if (this.branchesLoaded && this.remoteBranches.length > 0 && !this.defaultBranch.trim()) {
          appState.showToast('请从仓库实际分支中选择默认分支', 'warning');
          return;
        }
      }
    }
    if (this.step === 3) {
      const storageErr = this.validateExternalStorage();
      if (storageErr) {
        appState.showToast(storageErr, 'warning');
        return;
      }
    }
    const idx = steps.findIndex((s) => s.n === this.step);
    const next = steps[idx + 1];
    if (next) {
      this.step = next.n;
    }
  }

  /** 提交统一创建项目请求。 */
  private async create(): Promise<void> {
    const projectType = this.projectType;
    if (!projectType) {
      this.step = 1;
      appState.showToast('请先选择项目类型', 'warning');
      return;
    }

    const isManagedSource = this.sourceMode === 'platform';
    const validRepos = isManagedSource
      ? []
      : this.repoItems
          .map((item, idx) => {
            const u = item.repo_url.trim();
            const mp = deriveMountPath(u);
            return { repo_url: u, mount_path: mp, name: mp, is_primary: idx === 0 };
          })
          .filter((r) => r.repo_url !== '');

    if (isManagedSource && !this.customName.trim()) {
      this.step = 1;
      appState.showToast('选择平台托管源码时请填写项目名称', 'warning');
      return;
    }
    if (!isManagedSource && validRepos.length === 0) {
      this.step = 2;
      appState.showToast('请至少填写一个 Git 仓库地址，或切换为平台托管仓库', 'warning');
      return;
    }
    if (!isManagedSource && this.branchesLoaded && this.remoteBranches.length > 0 && !this.defaultBranch.trim()) {
      this.step = 2;
      appState.showToast('请从仓库实际分支中选择默认分支', 'warning');
      return;
    }
    const storageErr = this.validateExternalStorage();
    if (storageErr) {
      this.step = 3;
      appState.showToast(storageErr, 'warning');
      return;
    }
    if (this.isHostedType() && this.deployProvider === 'docker_ssh' && !this.sshHost.trim()) {
      this.step = 4;
      appState.showToast('选择远程服务器部署时请填写目标主机地址', 'warning');
      return;
    }

    this.submitting = true;
    try {
      const resources: Array<{
        resource_type: 'database' | 'object_storage' | 'cache';
        name: string;
        engine: string;
        provision_mode: 'platform' | 'external';
        env_inject_key: string;
        external_url?: string;
      }> = [];
      if (this.pg.enabled) {
        resources.push({
          resource_type: 'database',
          name: this.pg.mode === 'platform' ? '平台托管 PostgreSQL' : '外部 PostgreSQL',
          engine: 'postgres',
          provision_mode: this.pg.mode,
          env_inject_key: 'DATABASE_URL',
          external_url: this.pg.mode === 'external' ? this.pg.externalUrl.trim() : undefined,
        });
      }
      if (this.redis.enabled) {
        resources.push({
          resource_type: 'cache',
          name: this.redis.mode === 'platform' ? '平台托管 Redis' : '外部 Redis',
          engine: 'redis',
          provision_mode: this.redis.mode,
          env_inject_key: 'REDIS_URL',
          external_url: this.redis.mode === 'external' ? this.redis.externalUrl.trim() : undefined,
        });
      }
      if (this.minio.enabled) {
        resources.push({
          resource_type: 'object_storage',
          name: this.minio.mode === 'platform' ? '平台托管对象存储 (MinIO)' : '外部 S3 / 对象存储',
          engine: 'minio',
          provision_mode: this.minio.mode,
          env_inject_key: 'S3_ENDPOINT',
          external_url: this.minio.mode === 'external' ? this.minio.externalUrl.trim() : undefined,
        });
      }

      const created = await api.createProject({
        name: this.customName.trim() || undefined,
        description: this.description.trim() || undefined,
        project_type: projectType,
        managed_mode: isManagedSource,
        repo_provider: isManagedSource ? 'managed' : this.repoProvider,
        repositories: isManagedSource ? undefined : validRepos,
        repo_auth_type: isManagedSource ? 'none' : this.repoAuth,
        repo_credential: !isManagedSource && this.repoAuth !== 'none' ? this.repoCredential.trim() : undefined,
        default_branch: isManagedSource ? 'main' : this.defaultBranch.trim() || 'main',
        detected_summary: !isManagedSource && this.detectedSummary.trim() ? this.detectedSummary.trim() : undefined,
        tech_stack: isManagedSource ? this.managedFallbackTechStack(projectType) : this.repoStatus.techStack,
        install_cmd: isManagedSource ? undefined : this.repoStatus.installCmd,
        build_cmd: isManagedSource ? undefined : this.repoStatus.buildCmd,
        test_cmd: isManagedSource ? undefined : this.repoStatus.testCmd,
        deploy_provider: this.isHostedType() ? this.deployProvider : undefined,
        style_preference_note: this.constraintNote.trim() || undefined,
        deploy_config:
          this.isHostedType() && this.deployProvider === 'docker_ssh'
            ? {
                host: this.sshHost.trim(),
                port: Number(this.sshPort) || 22,
                user: this.sshUser.trim() || 'root',
                credential: this.sshKey.trim(),
              }
            : undefined,
        resources,
      });
      appState.setProjects([...appState.projects, created]);
      appState.showToast(`项目「${created.name}」已创建`, 'success');
      appState.navigate(`/projects/${created.id}/overview`);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '创建项目失败', 'danger');
    } finally {
      this.submitting = false;
    }
  }

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .storage-row {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        padding: 14px 16px;
        background: var(--pine-surface);
        transition: border-color var(--pine-dur-fast) var(--pine-ease);
      }
      .storage-row.enabled {
        border-color: var(--pine-primary-border);
      }
      .storage-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
      }
      .storage-body {
        margin-top: 12px;
        padding-top: 12px;
        border-top: 1px solid var(--pine-border-subtle);
      }
      .ssh-box {
        margin-top: 16px;
        padding: 16px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border);
        display: flex;
        flex-direction: column;
        gap: 12px;
      }
    `,
  ];

  private renderStorageCard(
    title: string,
    envKey: string,
    iconName: 'database' | 'zap' | 'hard-drive',
    tileClass: string,
    st: StorageOptionState,
    onChange: (next: StorageOptionState) => void
  ) {
    return html`
      <div class="storage-row ${st.enabled ? 'enabled' : ''}">
        <div class="storage-head">
          <div class="row-gap">
            <span class="tile tile-sm ${tileClass}">${pineIcon(iconName, 15)}</span>
            <span style="font-weight:600;font-size:13.5px;">${title}</span>
            <span class="mono muted" style="font-size:11.5px;">${envKey}</span>
          </div>
          <pine-switch
            ariaLabel=${title}
            ?checked=${st.enabled}
            @change=${(e: CustomEvent<{ checked: boolean }>) => onChange({ ...st, enabled: e.detail.checked })}
          ></pine-switch>
        </div>

        ${st.enabled
          ? html`
              <div class="storage-body stack-sm">
                <div class="row-between">
                  <span style="font-size:12.5px;font-weight:500;color:var(--pine-text-secondary);">资源来源</span>
                  <pine-segmented
                    size="sm"
                    ariaLabel="资源来源"
                    .options=${STORAGE_MODE_OPTIONS}
                    .value=${st.mode}
                    @change=${(e: CustomEvent<{ value: string }>) =>
                      onChange({ ...st, mode: e.detail.value as ResourceProvisionMode })}
                  ></pine-segmented>
                </div>

                ${st.mode === 'platform'
                  ? html`
                      <pine-alert tone="info" compact>
                        平台托管 · 自动注入 <code class="mono">${envKey}</code>
                      </pine-alert>
                    `
                  : html`
                      <input
                        class="input mono"
                        type="password"
                        placeholder="外部连接地址"
                        .value=${st.externalUrl}
                        @input=${(e: Event) =>
                          onChange({ ...st, externalUrl: (e.target as HTMLInputElement).value })}
                      />
                    `}
              </div>
            `
          : null}
      </div>
    `;
  }

  override render() {
    const steps = this.wizardSteps();
    const wizardSteps: PineWizardStep[] = steps.map((s) => ({ id: s.n, label: s.label }));
    const stepIndex = Math.max(1, steps.findIndex((s) => s.n === this.step) + 1);
    const totalSteps = steps.length;
    const resolvedName = this.derivedName();
    const enabledStorageCount = [this.pg.enabled, this.redis.enabled, this.minio.enabled].filter(Boolean).length;

    const typeSegOptions: PineSegmentedOption[] = PROJECT_TYPE_OPTIONS.map((opt) => ({
      value: opt.value,
      label: opt.label,
    }));

    const summaryItems: PineKvItem[] = [
      { label: '项目类型', value: this.projectTypeLabel() },
      { label: '项目名称', value: resolvedName || '待填写' },
      { label: '源码存储', value: this.sourceTargetLabel(), tone: this.sourceMode === 'platform' ? 'primary' : 'default' },
      {
        label: '默认分支',
        value: this.sourceMode === 'platform' ? 'main' : this.defaultBranch || '待获取',
        mono: true,
      },
      { label: '数据存储', value: `${enabledStorageCount} 项 · ${this.storageTargetLabel()}` },
      ...(this.isHostedType()
        ? [
            {
              label: '部署平台',
              value: this.deployTargetLabel(),
              tone: (this.deployProvider === 'docker_local' ? 'primary' : 'default') as PineKvItem['tone'],
            },
          ]
        : this.projectType
          ? [{ label: '交付方式', value: '构建产物下载' }]
          : []),
      ...(this.sourceMode === 'external'
        ? [
            {
              label: '技术栈识别',
              value: this.repoStatus.techStack?.length ? this.repoStatus.techStack.join(' / ') : 'AI 自动识别',
              tone: (this.repoStatus.techStack?.length ? 'default' : 'ai') as PineKvItem['tone'],
            },
          ]
        : []),
    ];

    return html`
      <pine-wizard-layout
        heading="新建项目"
        backLabel="返回项目列表"
        .steps=${wizardSteps}
        .currentStep=${this.step}
        @back=${() => appState.navigate('/projects')}
        @step-select=${(e: CustomEvent<{ id: number }>) => {
          this.step = e.detail.id as WizardStep;
        }}
      >
        ${this.step === 1
          ? html`
              <section class="card">
                <div class="section-head">
                  <div class="row-gap">
                    <span class="tile tile-sm tile-indigo">${pineIcon('projects', 15)}</span>
                    <h2 class="section-title">基本信息</h2>
                  </div>
                  <span class="badge ${this.projectType ? 'st-ok' : 'st-neutral'}">
                    ${this.projectType ? this.projectTypeLabel() : '待选择类型'}
                  </span>
                </div>
                <div class="card-body stack-md">
                  <pine-form-field label="项目类型" required flush>
                    <pine-segmented
                      ariaLabel="项目类型"
                      .options=${typeSegOptions}
                      .value=${this.projectType}
                      @change=${(e: CustomEvent<{ value: string }>) =>
                        this.selectProjectType(e.detail.value as ProjectType)}
                    ></pine-segmented>
                  </pine-form-field>

                  <pine-form-field
                    label=${this.sourceMode === 'platform' ? '项目名称' : '项目名称（可选）'}
                    ?required=${this.sourceMode === 'platform'}
                    width="md"
                    flush
                  >
                    <input
                      class="input"
                      placeholder=${this.sourceMode === 'platform'
                        ? '例如：华东区客户跟进看板'
                        : resolvedName || '留空使用仓库名'}
                      .value=${this.customName}
                      @input=${(e: Event) => {
                        this.customName = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </pine-form-field>

                  <pine-form-field label="项目描述（可选）" width="lg" flush>
                    <textarea
                      class="textarea"
                      rows="3"
                      placeholder="业务目标、核心功能或使用场景"
                      .value=${this.description}
                      @input=${(e: Event) => {
                        this.description = (e.target as HTMLTextAreaElement).value;
                      }}
                    ></textarea>
                  </pine-form-field>

                  <pine-form-field label="项目约束与偏好（可选）" width="lg" flush>
                    <textarea
                      class="textarea"
                      rows="2"
                      placeholder="界面风格、必须遵循的业务规则或技术约束"
                      .value=${this.constraintNote}
                      @input=${(e: Event) => {
                        this.constraintNote = (e.target as HTMLTextAreaElement).value;
                      }}
                    ></textarea>
                  </pine-form-field>
                </div>
              </section>
            `
          : null}

        ${this.step === 2
          ? html`
              <section class="card">
                <div class="section-head">
                  <div class="row-gap">
                    <span class="tile tile-sm tile-zinc">${pineIcon('git', 15)}</span>
                    <h2 class="section-title">源码存储</h2>
                  </div>
                  <span class="badge ${this.sourceMode === 'platform' ? 'st-ok' : 'st-info'}">
                    ${this.sourceTargetLabel()}
                  </span>
                </div>
                <div class="card-body stack-md">
                  <pine-form-field label="源码托管方式" flush>
                    <pine-option-group
                      ariaLabel="源码托管方式"
                      .options=${WIZARD_SOURCE_OPTIONS}
                      .value=${this.sourceMode}
                      @change=${(e: CustomEvent<{ value: string }>) => {
                        this.sourceMode = e.detail.value as ResourceProvisionMode;
                      }}
                    ></pine-option-group>
                  </pine-form-field>

                  ${this.sourceMode === 'platform'
                    ? html`
                        <pine-alert tone="info" compact>
                          平台自动初始化独立 Git 仓库 · 默认分支 <code class="mono">main</code>
                        </pine-alert>
                      `
                    : html`
                        <div class="stack-sm">
                          <div class="row-gap">
                            <button
                              type="button"
                              class="btn btn-outline btn-sm"
                              ?disabled=${this.detectingAI}
                              @click=${this.handleAIDetectRepo}
                            >
                              ${pineIcon('sparkles', 14)}
                              ${this.detectingAI ? 'AI 正在探测仓库...' : 'AI 自动探测外部仓库技术栈'}
                            </button>
                            ${this.detectedSummary
                              ? html`<span class="muted" style="font-size:12.5px;">${this.detectedSummary}</span>`
                              : null}
                          </div>
                          <pine-repo-card
                            heading="外部 Git 仓库配置"
                            icon="git"
                            .provider=${this.repoProvider}
                            .items=${this.repoItems}
                            .authType=${this.repoAuth}
                            .credential=${this.repoCredential}
                            .defaultBranch=${this.defaultBranch}
                            .remoteBranches=${this.remoteBranches}
                            .detectedDefaultBranch=${this.detectedDefaultBranch}
                            ?branchesLoaded=${this.branchesLoaded}
                            ?fetchingBranches=${this.fetchingBranches}
                            ?probing=${this.probing}
                            .probeStatus=${this.repoStatus}
                            @provider-change=${(e: CustomEvent<{ value: RepoProvider }>) => {
                              this.repoProvider = e.detail.value;
                            }}
                            @items-change=${(
                              e: CustomEvent<{ items: RepoUrlItem[]; primaryChanged: boolean }>
                            ) => {
                              this.repoItems = e.detail.items;
                              if (e.detail.primaryChanged) {
                                this.remoteBranches = [];
                                this.detectedDefaultBranch = '';
                                this.branchesLoaded = false;
                                this.defaultBranch = '';
                                this.repoStatus = { tested: false, ok: false, msg: '' };
                              }
                            }}
                            @probe-repo=${(e: CustomEvent<{ url: string }>) => {
                              void this.testRepo(e.detail.url);
                            }}
                            @auth-type-change=${(e: CustomEvent<{ authType: RepoAuthType }>) => {
                              this.repoAuth = e.detail.authType;
                              this.repoCredential = '';
                            }}
                            @credential-change=${(e: CustomEvent<{ credential: string }>) => {
                              this.repoCredential = e.detail.credential;
                            }}
                            @branch-change=${(e: CustomEvent<{ branch: string }>) => {
                              this.defaultBranch = e.detail.branch;
                            }}
                            @fetch-branches=${() => {
                              void this.testRepo();
                            }}
                          ></pine-repo-card>
                        </div>
                      `}
                </div>
              </section>
            `
          : null}

        ${this.step === 3
          ? html`
              <section class="card">
                <div class="section-head">
                  <div class="row-gap">
                    <span class="tile tile-sm tile-indigo">${pineIcon('database', 15)}</span>
                    <h2 class="section-title">数据存储</h2>
                  </div>
                  <span
                    class="badge ${this.storageTargetLabel() === '平台托管'
                      ? 'st-ok'
                      : this.storageTargetLabel() === '含外部实例'
                        ? 'st-info'
                        : 'st-neutral'}"
                  >
                    ${this.storageTargetLabel()}
                  </span>
                </div>
                <div class="card-body stack-sm">
                  ${this.renderStorageCard(
                    'PostgreSQL 17 关系数据库',
                    'DATABASE_URL',
                    'database',
                    'tile-indigo',
                    this.pg,
                    (next) => {
                      this.pg = next;
                    }
                  )}
                  ${this.renderStorageCard(
                    'Redis 7 内存缓存',
                    'REDIS_URL',
                    'zap',
                    'tile-rose',
                    this.redis,
                    (next) => {
                      this.redis = next;
                    }
                  )}
                  ${this.renderStorageCard(
                    'MinIO / S3 对象存储',
                    'S3_ENDPOINT',
                    'hard-drive',
                    'tile-sky',
                    this.minio,
                    (next) => {
                      this.minio = next;
                    }
                  )}
                </div>
              </section>
            `
          : null}

        ${this.step === 4 && this.isHostedType()
          ? html`
              <section class="card">
                <div class="section-head">
                  <div class="row-gap">
                    <span class="tile tile-sm tile-sky">${pineIcon('rocket', 15)}</span>
                    <h2 class="section-title">部署平台</h2>
                  </div>
                  <span class="badge ${this.deployProvider === 'docker_ssh' ? 'st-info' : 'st-ok'}">
                    ${this.deployTargetLabel()}
                  </span>
                </div>
                <div class="card-body stack-md">
                  <pine-form-field label="目标运行环境" flush>
                    <pine-option-group
                      ariaLabel="部署平台"
                      .options=${WIZARD_DEPLOY_OPTIONS}
                      .value=${this.deployProvider}
                      @change=${(e: CustomEvent<{ value: string }>) => {
                        this.deployProvider = e.detail.value as 'docker_local' | 'docker_ssh';
                      }}
                    ></pine-option-group>
                  </pine-form-field>

                  ${this.deployProvider === 'docker_ssh'
                    ? html`
                        <div class="ssh-box">
                          <div style="font-weight:600;font-size:13px;">远程主机连接信息</div>
                          <div class="grid-3">
                            <pine-form-field label="主机 IP / 域名" required flush>
                              <input
                                class="input mono"
                                placeholder="10.0.0.12"
                                .value=${this.sshHost}
                                @input=${(e: Event) => {
                                  this.sshHost = (e.target as HTMLInputElement).value;
                                }}
                              />
                            </pine-form-field>
                            <pine-form-field label="SSH 端口" flush>
                              <input
                                class="input mono"
                                type="number"
                                .value=${String(this.sshPort)}
                                @input=${(e: Event) => {
                                  this.sshPort = Number((e.target as HTMLInputElement).value);
                                }}
                              />
                            </pine-form-field>
                            <pine-form-field label="用户名" flush>
                              <input
                                class="input mono"
                                .value=${this.sshUser}
                                @input=${(e: Event) => {
                                  this.sshUser = (e.target as HTMLInputElement).value;
                                }}
                              />
                            </pine-form-field>
                          </div>
                          <pine-form-field label="SSH 私钥 / 凭证" flush>
                            <textarea
                              class="textarea mono"
                              rows="3"
                              placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                              .value=${this.sshKey}
                              @input=${(e: Event) => {
                                this.sshKey = (e.target as HTMLTextAreaElement).value;
                              }}
                            ></textarea>
                          </pine-form-field>
                          ${this.sshTestResult
                            ? html`
                                <pine-alert tone=${this.sshTestResult.ok ? 'success' : 'danger'} compact>
                                  ${this.sshTestResult.msg}
                                </pine-alert>
                              `
                            : null}
                          <div class="row-between">
                            <span></span>
                            <button
                              type="button"
                              class="btn btn-outline btn-sm"
                              ?disabled=${this.testingSSH}
                              @click=${this.testSSHConnection}
                            >
                              ${pineIcon('refresh', 13)} ${this.testingSSH ? '测试中...' : '测试 SSH 连接'}
                            </button>
                          </div>
                        </div>
                      `
                    : html`
                        <pine-alert tone="info" compact>平台托管 · 自动部署到本平台容器</pine-alert>
                      `}
                </div>
              </section>
            `
          : null}

        <div slot="summary" class="card card-pad">
          <div class="row-between" style="margin-bottom:10px;">
            <div class="row-gap" style="font-weight:600;font-size:13.5px;">
              <span style="color:var(--pine-ai);">${pineIcon('sparkles', 15)}</span>
              创建配置清单
            </div>
            <span class="badge st-ai tnum">${stepIndex} / ${totalSteps}</span>
          </div>
          <pine-kv-list compact .items=${summaryItems}></pine-kv-list>
        </div>

        ${this.step > 1
          ? html`
              <button
                slot="footer-actions"
                type="button"
                class="btn btn-outline"
                @click=${() => {
                  const idx = steps.findIndex((s) => s.n === this.step);
                  this.step = (steps[Math.max(0, idx - 1)]?.n ?? 1) as WizardStep;
                }}
              >
                上一步
              </button>
            `
          : null}
        ${stepIndex < totalSteps
          ? html`
              <button slot="footer-actions" type="button" class="btn btn-primary" @click=${this.goNextStep}>
                下一步 ${pineIcon('arrow-right', 14)}
              </button>
            `
          : html`
              <button
                slot="footer-actions"
                type="button"
                class="btn btn-primary"
                ?disabled=${this.submitting || this.projectType === ''}
                @click=${this.create}
              >
                ${pineIcon('sparkles', 14)} ${this.submitting ? '正在创建项目...' : '完成创建'}
              </button>
            `}
      </pine-wizard-layout>
    `;
  }
}
