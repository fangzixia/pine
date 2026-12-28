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
import '../components/repo';
import type { RepoAuthType, RepoProvider, RepoUrlItem } from '../components/repo';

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

  // Step 3: 数据存储（PostgreSQL 默认开启并指向平台托管，Redis / MinIO 默认关闭）
  @state() private pg: StorageOptionState = { enabled: true, mode: 'platform', externalUrl: '' };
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
      appState.projects = [...appState.projects, created];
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
      .wizard-layout {
        display: grid;
        grid-template-columns: minmax(0, 1fr) 310px;
        gap: 24px;
        align-items: start;
        padding-bottom: 84px;
      }
      @media (max-width: 1020px) {
        .wizard-layout {
          grid-template-columns: 1fr;
        }
      }
      .stepper-bar {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 14px 20px;
        flex-wrap: wrap;
      }
      .step-btn {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        background: transparent;
        border: none;
        cursor: pointer;
        padding: 2px 4px;
        font-family: var(--pine-font-sans);
      }
      .step-num {
        width: 24px;
        height: 24px;
        border-radius: 9999px;
        display: grid;
        place-items: center;
        font-size: 12px;
        font-weight: 600;
        border: 1.5px solid var(--pine-border-strong);
        color: var(--pine-text-muted);
      }
      .step-btn.done .step-num {
        background: var(--pine-success);
        border-color: var(--pine-success);
        color: var(--pine-on-primary);
      }
      .step-btn.current .step-num {
        background: var(--pine-primary);
        border-color: var(--pine-primary);
        color: var(--pine-on-primary);
        box-shadow: 0 0 0 4px var(--pine-primary-soft);
      }
      .step-label {
        font-size: 13px;
        color: var(--pine-text-muted);
        font-weight: 500;
      }
      .step-btn.done .step-label {
        color: var(--pine-text);
      }
      .step-btn.current .step-label {
        color: var(--pine-primary);
        font-weight: 600;
      }
      .step-line {
        flex: 1;
        min-width: 20px;
        height: 1px;
        background: var(--pine-border);
      }
      .step-line.done {
        background: var(--pine-success-border);
      }
      .storage-row {
        border: 1px solid var(--pine-border);
        border-radius: 12px;
        padding: 16px;
        background: var(--pine-surface);
        transition: border-color 150ms ease, box-shadow 150ms ease;
      }
      .storage-row.enabled {
        border-color: var(--pine-primary-border);
        box-shadow: var(--pine-shadow-xs);
      }
      .storage-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
      }
      .storage-body {
        margin-top: 14px;
        padding-top: 14px;
        border-top: 1px solid var(--pine-border-subtle);
      }
      .platform-chip {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 8px 12px;
        border-radius: 8px;
        background: var(--pine-primary-soft);
        border: 1px solid var(--pine-primary-border);
        color: var(--pine-primary);
        font-size: 12.5px;
      }
      .side-sticky {
        position: sticky;
        top: 76px;
        display: flex;
        flex-direction: column;
        gap: 16px;
      }
      .ai-kv {
        display: flex;
        justify-content: space-between;
        align-items: center;
        gap: 10px;
        font-size: 12.5px;
        padding: 7px 0;
        border-bottom: 1px solid var(--pine-border-subtle);
      }
      .ai-kv:last-child {
        border-bottom: none;
      }
      .bottom-bar {
        position: fixed;
        bottom: 0;
        left: var(--pine-sidebar-w);
        right: 0;
        z-index: 25;
        border-top: 1px solid var(--pine-border);
        background: color-mix(in srgb, var(--pine-surface) 88%, transparent);
        backdrop-filter: blur(12px);
      }
      .bottom-inner {
        width: 100%;
        padding: 12px clamp(18px, 2.2vw, 36px);
        display: flex;
        align-items: center;
        gap: 10px;
      }
      button.select-card {
        display: block;
        width: 100%;
        font-family: inherit;
        font-size: inherit;
        color: inherit;
        text-align: left;
      }
      button.select-card:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 2px;
      }
      @media (max-width: 900px) {
        .bottom-bar {
          left: 0;
        }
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
          <div style="display:flex;align-items:center;gap:12px;">
            <span class="tile ${tileClass}">${pineIcon(iconName, 16)}</span>
            <div>
              <div style="display:flex;align-items:center;gap:8px;">
                <span style="font-weight:600;font-size:14px;">${title}</span>
                <span class="mono muted" style="font-size:11.5px;">${envKey}</span>
              </div>
            </div>
          </div>
          <button
            type="button"
            class="switch ${st.enabled ? 'on' : ''}"
            aria-label=${title}
            @click=${() => onChange({ ...st, enabled: !st.enabled })}
          ></button>
        </div>

        ${st.enabled
          ? html`
              <div class="storage-body">
                <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:10px;">
                  <span style="font-size:12.5px;font-weight:500;color:var(--pine-text-secondary);">资源来源</span>
                  <div class="seg">
                    <button
                      type="button"
                      class="${st.mode === 'platform' ? 'active' : ''}"
                      @click=${() => onChange({ ...st, mode: 'platform' })}
                    >
                      平台托管
                    </button>
                    <button
                      type="button"
                      class="${st.mode === 'external' ? 'active' : ''}"
                      @click=${() => onChange({ ...st, mode: 'external' })}
                    >
                      接入外部实例
                    </button>
                  </div>
                </div>

                ${st.mode === 'platform'
                  ? html`
                      <div class="platform-chip">
                        ${pineIcon('sparkles', 14)}
                        <span>平台托管 · 自动注入 <code class="mono">${envKey}</code></span>
                      </div>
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
    const stepIndex = Math.max(1, steps.findIndex((s) => s.n === this.step) + 1);
    const totalSteps = steps.length;
    const resolvedName = this.derivedName();
    const enabledStorageCount = [this.pg.enabled, this.redis.enabled, this.minio.enabled].filter(Boolean).length;

    return html`
      <div class="page-back">
        <button class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/projects')}>
          ${pineIcon('arrow-left', 14)} 返回项目列表
        </button>
      </div>
      <div class="page-header">
        <div>
          <h1 class="page-title">新建项目</h1>
        </div>
      </div>

      <div class="wizard-layout">
        <div>
          <div class="card stepper-bar">
            ${steps.map(
              (s, i) => html`
                <button
                  type="button"
                  class="step-btn ${this.step > s.n ? 'done' : this.step === s.n ? 'current' : ''}"
                  @click=${() => {
                    this.step = s.n;
                  }}
                >
                  <span class="step-num">${this.step > s.n ? pineIcon('check', 12) : i + 1}</span>
                  <span class="step-label">${s.label}</span>
                </button>
                ${i < steps.length - 1 ? html`<div class="step-line ${this.step > s.n ? 'done' : ''}"></div>` : null}
              `
            )}
          </div>

          <!-- Step 1: 基本信息 -->
          ${this.step === 1
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-indigo">${pineIcon('projects', 16)}</span>
                      <h2 class="section-title">基本信息</h2>
                    </div>
                    ${this.projectType
                      ? html`<span class="badge st-ok">${this.projectTypeLabel()}</span>`
                      : html`<span class="badge st-neutral">待选择类型</span>`}
                  </div>
                  <div class="card-body" style="display:flex;flex-direction:column;gap:16px;">
                    <div class="field" style="margin-bottom:0;">
                      <label class="label">项目类型 *</label>
                      <div class="seg" style="margin-top:6px;">
                        ${PROJECT_TYPE_OPTIONS.map(
                          (opt) => html`
                            <button
                              type="button"
                              class="${this.projectType === opt.value ? 'active' : ''}"
                              @click=${() => this.selectProjectType(opt.value)}
                            >
                              ${opt.label}
                            </button>
                          `
                        )}
                      </div>
                    </div>

                    <div class="field" style="margin-bottom:0;max-width:460px;">
                      <label class="label">
                        项目名称 ${this.sourceMode === 'platform' ? '*' : '（可选）'}
                      </label>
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
                    </div>

                    <div class="field" style="margin-bottom:0;">
                      <label class="label">项目描述（可选）</label>
                      <textarea
                        class="textarea"
                        rows="3"
                        placeholder="业务目标、核心功能或使用场景"
                        .value=${this.description}
                        @input=${(e: Event) => {
                          this.description = (e.target as HTMLTextAreaElement).value;
                        }}
                      ></textarea>
                    </div>

                    <div class="field" style="margin-bottom:0;">
                      <label class="label">项目约束与偏好（可选）</label>
                      <textarea
                        class="textarea"
                        rows="2"
                        placeholder="界面风格、必须遵循的业务规则或技术约束"
                        .value=${this.constraintNote}
                        @input=${(e: Event) => {
                          this.constraintNote = (e.target as HTMLTextAreaElement).value;
                        }}
                      ></textarea>
                    </div>
                  </div>
                </section>
              `
            : null}

          <!-- Step 2: 源码存储 -->
          ${this.step === 2
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-zinc">${pineIcon('git', 16)}</span>
                      <h2 class="section-title">源码存储</h2>
                    </div>
                    <span class="badge ${this.sourceMode === 'platform' ? 'st-ok' : 'st-info'}">${this.sourceTargetLabel()}</span>
                  </div>
                  <div class="card-body">
                    <div class="grid-2" style="gap:12px;">
                      ${(
                        [
                          {
                            id: 'platform' as const,
                            tile: 'tile-emerald',
                            icon: 'sparkles' as const,
                            badge: '平台托管',
                            title: '本平台托管 Git 仓库',
                          },
                          {
                            id: 'external' as const,
                            tile: 'tile-indigo',
                            icon: 'git' as const,
                            badge: '外部仓库',
                            title: '接入外部 Git 仓库',
                          },
                        ] as const
                      ).map(
                        (opt) => html`
                          <button
                            type="button"
                            class="select-card ${this.sourceMode === opt.id ? 'selected' : ''}"
                            aria-pressed=${this.sourceMode === opt.id}
                            @click=${() => {
                              this.sourceMode = opt.id;
                            }}
                          >
                            ${this.sourceMode === opt.id
                              ? html`<span class="check-mark">${pineIcon('check', 12)}</span>`
                              : null}
                            <div style="display:flex;align-items:center;gap:8px;margin-bottom:10px;">
                              <span class="tile tile-sm ${opt.tile}">${pineIcon(opt.icon, 14)}</span>
                              <span class="badge ${opt.id === 'platform' ? 'badge-primary' : 'badge-neutral'}">
                                ${opt.badge}
                              </span>
                            </div>
                            <div style="font-weight:600;font-size:13.5px;">${opt.title}</div>
                          </button>
                        `
                      )}
                    </div>

                    ${this.sourceMode === 'platform'
                      ? html`
                          <div class="platform-chip" style="margin-top:16px;">
                            ${pineIcon('check', 14)}
                            <span>平台自动初始化独立 Git 仓库 · 默认分支 <code class="mono">main</code></span>
                          </div>
                        `
                      : html`
                          <div style="margin-top:18px;">
                            <div style="margin-bottom:12px;display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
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

          <!-- Step 3: 数据存储 -->
          ${this.step === 3
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-indigo">${pineIcon('database', 16)}</span>
                      <h2 class="section-title">数据存储</h2>
                    </div>
                    <span class="badge ${this.storageTargetLabel() === '平台托管' ? 'st-ok' : this.storageTargetLabel() === '含外部实例' ? 'st-info' : 'st-neutral'}">${this.storageTargetLabel()}</span>
                  </div>
                  <div class="card-body" style="display:flex;flex-direction:column;gap:12px;">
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

          <!-- Step 4: 部署平台（仅 Web 与后端服务） -->
          ${this.step === 4 && this.isHostedType()
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-sky">${pineIcon('rocket', 16)}</span>
                      <h2 class="section-title">部署平台</h2>
                    </div>
                    <span class="badge ${this.deployProvider === 'docker_ssh' ? 'st-info' : 'st-ok'}">${this.deployTargetLabel()}</span>
                  </div>
                  <div class="card-body">
                    <div class="grid-2" style="gap:12px;">
                      ${(
                        [
                          {
                            id: 'docker_local' as const,
                            tile: 'tile-sky',
                            icon: 'box' as const,
                            badge: '平台托管',
                            title: '本平台 Docker 容器',
                          },
                          {
                            id: 'docker_ssh' as const,
                            tile: 'tile-indigo',
                            icon: 'server' as const,
                            badge: '外部自有服务器',
                            title: '远程服务器 SSH',
                          },
                        ] as const
                      ).map(
                        (dp) => html`
                          <button
                            type="button"
                            class="select-card ${this.deployProvider === dp.id ? 'selected' : ''}"
                            aria-pressed=${this.deployProvider === dp.id}
                            @click=${() => {
                              this.deployProvider = dp.id;
                            }}
                          >
                            ${this.deployProvider === dp.id
                              ? html`<span class="check-mark">${pineIcon('check', 12)}</span>`
                              : null}
                            <div style="display:flex;align-items:center;gap:8px;margin-bottom:10px;">
                              <span class="tile tile-sm ${dp.tile}">${pineIcon(dp.icon, 14)}</span>
                              <span class="badge ${dp.id === 'docker_ssh' ? 'badge-neutral' : 'badge-primary'}">
                                ${dp.badge}
                              </span>
                            </div>
                            <div style="font-weight:600;font-size:13.5px;">${dp.title}</div>
                          </button>
                        `
                      )}
                    </div>

                    ${this.deployProvider === 'docker_ssh'
                      ? html`
                          <div
                            style="margin-top:18px;padding:16px;border-radius:10px;background:var(--pine-surface-subtle);border:1px solid var(--pine-border);"
                          >
                            <div style="font-weight:600;font-size:13px;margin-bottom:12px;">远程主机连接信息</div>
                            <div class="grid-3">
                              <div class="field">
                                <label class="label">主机 IP / 域名 *</label>
                                <input
                                  class="input mono"
                                  placeholder="10.0.0.12"
                                  .value=${this.sshHost}
                                  @input=${(e: Event) => {
                                    this.sshHost = (e.target as HTMLInputElement).value;
                                  }}
                                />
                              </div>
                              <div class="field">
                                <label class="label">SSH 端口</label>
                                <input
                                  class="input mono"
                                  type="number"
                                  .value=${String(this.sshPort)}
                                  @input=${(e: Event) => {
                                    this.sshPort = Number((e.target as HTMLInputElement).value);
                                  }}
                                />
                              </div>
                              <div class="field">
                                <label class="label">用户名</label>
                                <input
                                  class="input mono"
                                  .value=${this.sshUser}
                                  @input=${(e: Event) => {
                                    this.sshUser = (e.target as HTMLInputElement).value;
                                  }}
                                />
                              </div>
                            </div>
                            <div class="field" style="margin-bottom:10px;">
                              <label class="label">SSH 私钥 / 凭证</label>
                              <textarea
                                class="textarea mono"
                                placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
                                .value=${this.sshKey}
                                @input=${(e: Event) => {
                                  this.sshKey = (e.target as HTMLTextAreaElement).value;
                                }}
                              ></textarea>
                            </div>
                            <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
                              <div style="font-size:12.5px;flex:1;min-width:0;">
                                ${this.sshTestResult
                                  ? html`
                                      <span style="color:${this.sshTestResult.ok ? 'var(--pine-success)' : 'var(--pine-danger)'};">
                                        ${this.sshTestResult.ok ? '✓' : '✕'} ${this.sshTestResult.msg}
                                      </span>
                                    `
                                  : null}
                              </div>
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
                          <div class="platform-chip" style="margin-top:16px;">
                            ${pineIcon('check', 14)}
                            <span>平台托管 · 自动部署到本平台容器</span>
                          </div>
                        `}
                  </div>
                </section>
              `
            : null}
        </div>

        <!-- 右侧：实时配置清单 -->
        <aside class="side-sticky">
          <div class="card card-pad">
            <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
              <div style="display:flex;align-items:center;gap:8px;font-weight:600;font-size:14px;">
                <span style="color:var(--pine-ai);">${pineIcon('sparkles', 15)}</span>
                创建配置清单
              </div>
              <span class="badge badge-ai">${stepIndex} / ${totalSteps}</span>
            </div>

            <div class="ai-kv">
              <span class="muted">项目类型</span>
              <span>${this.projectTypeLabel()}</span>
            </div>
            <div class="ai-kv">
              <span class="muted">项目名称</span>
              <strong class="truncate" style="max-width:160px;">${resolvedName || '待填写'}</strong>
            </div>
            <div class="ai-kv">
              <span class="muted">源码存储</span>
              <span class="badge ${this.sourceMode === 'platform' ? 'badge-primary' : 'badge-neutral'}">
                ${this.sourceTargetLabel()}
              </span>
            </div>
            <div class="ai-kv">
              <span class="muted">默认分支</span>
              <span class="mono">${this.sourceMode === 'platform' ? 'main' : this.defaultBranch || '待获取 / 选择'}</span>
            </div>
            <div class="ai-kv">
              <span class="muted">数据存储</span>
              <span class="tnum">${enabledStorageCount} 项 · ${this.storageTargetLabel()}</span>
            </div>
            ${this.isHostedType()
              ? html`
                  <div class="ai-kv">
                    <span class="muted">部署平台</span>
                    <span class="badge ${this.deployProvider === 'docker_local' ? 'badge-primary' : 'badge-neutral'}">
                      ${this.deployTargetLabel()}
                    </span>
                  </div>
                `
              : this.projectType
                ? html`
                    <div class="ai-kv">
                      <span class="muted">交付方式</span>
                      <span class="badge badge-neutral">构建产物下载</span>
                    </div>
                  `
                : null}
            ${this.sourceMode === 'external'
              ? html`
                  <div class="ai-kv">
                    <span class="muted">技术栈识别</span>
                    <span>
                      ${this.repoStatus.techStack?.length
                        ? this.repoStatus.techStack.join(' / ')
                        : html`<span style="color:var(--pine-ai);">AI 自动识别</span>`}
                    </span>
                  </div>
                `
              : null}
          </div>
        </aside>
      </div>

      <div class="bottom-bar">
        <div class="bottom-inner">
          <div style="flex:1;display:flex;align-items:center;gap:10px;font-size:12.5px;color:var(--pine-text-muted);">
            <span class="tnum">第 ${stepIndex} 步，共 ${totalSteps} 步</span>
            <div style="width:120px;height:4px;border-radius:9999px;background:var(--pine-surface-muted);overflow:hidden;">
              <div
                style="height:100%;width:${Math.round((stepIndex / totalSteps) * 100)}%;background:linear-gradient(90deg,var(--pine-primary),var(--pine-ai));transition:width 200ms;"
              ></div>
            </div>
          </div>
          ${this.step > 1
            ? html`
                <button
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
                <button
                  type="button"
                  class="btn btn-primary"
                  @click=${this.goNextStep}
                >
                  下一步 ${pineIcon('arrow-right', 14)}
                </button>
              `
            : html`
                <button
                  type="button"
                  class="btn btn-primary"
                  ?disabled=${this.submitting || this.projectType === ''}
                  @click=${this.create}
                >
                  ${pineIcon('sparkles', 14)} ${this.submitting ? '正在创建项目...' : '完成创建'}
                </button>
              `}
        </div>
      </div>
    `;
  }
}
