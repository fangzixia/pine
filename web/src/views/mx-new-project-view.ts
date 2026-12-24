import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  deriveMountPath,
  PROJECT_TYPE_OPTIONS,
  type ProjectTemplate,
  type ProjectType,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import '../components/repo';
import type { RepoAuthType, RepoProvider, RepoUrlItem } from '../components/repo';

type StorageProvisionMode = 'platform' | 'external';

interface StorageOptionState {
  enabled: boolean;
  mode: StorageProvisionMode;
  externalUrl: string;
}

/**
 * 新建项目向导视图（AI 托管模式）：
 * 仅需用户配置「① 代码仓库」「② 部署平台」「③ 存储资源」（部署与存储均支持一键使用本平台资源），
 * 其余技术栈、构建/测试/启动命令、端口、Dockerfile 与编码规范全部由 AI 自动探测与持续维护。
 */
@customElement('mx-new-project-view')
export class MxNewProjectView extends LitElement {
  @state() private createMode: 'managed' | 'external' = 'managed';
  @state() private templates: ProjectTemplate[] = [];
  @state() private projectType: ProjectType = 'general';
  @state() private constraintNote = '';
  @state() private selectedTemplate = '';
  @state() private managedDesc = '';
  @state() private detectingAI = false;
  @state() private detectedSummary = '';
  @state() private step: 1 | 2 | 3 = 1;

  // Step 1: 代码仓库（支持单项目多仓库，共享默认分支与认证凭据）
  @state() private repoProvider: RepoProvider = 'github';
  @state() private repoItems: RepoUrlItem[] = [{ repo_url: '', is_primary: true }];
  @state() private repoAuth: RepoAuthType = 'none';
  @state() private repoCredential = '';
  @state() private customName = '';
  @state() private defaultBranch = '';
  @state() private remoteBranches: string[] = [];
  @state() private detectedDefaultBranch = '';
  @state() private branchesLoaded = false;
  @state() private probing = false;
  @state() private fetchingBranches = false;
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

  // Step 2: 部署平台（支持使用本平台资源）
  @state() private deployProvider: 'docker_local' | 'docker_ssh' = 'docker_local';
  @state() private sshHost = '';
  @state() private sshPort = 22;
  @state() private sshUser = 'root';
  @state() private sshKey = '';
  @state() private testingSSH = false;
  @state() private sshTestResult: { ok: boolean; msg: string } | null = null;

  // Step 3: 存储资源（支持使用本平台资源）
  @state() private pg: StorageOptionState = { enabled: true, mode: 'platform', externalUrl: '' };
  @state() private redis: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };
  @state() private minio: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };

  @state() private submitting = false;
  /** 外部项目向导中的高级配置（部署平台/存储中间件）是否展开，需开启研发模式。 */
  @state() private advancedOpen = false;

  private readonly onAppStateChange = (): void => {
    if (!appState.devMode && this.advancedOpen) {
      this.advancedOpen = false;
    }
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onAppStateChange);
    void this.loadTemplates();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  private async loadTemplates(): Promise<void> {
    try {
      this.templates = await api.listProjectTemplates();
      this.ensureTemplateForType();
    } catch {
      // 忽略静默加载失败
    }
  }

  private filteredTemplates(): ProjectTemplate[] {
    return this.templates.filter((t) => (t.project_type || 'web') === this.projectType);
  }

  private ensureTemplateForType(): void {
    const list = this.filteredTemplates();
    if (!list.some((t) => t.id === this.selectedTemplate)) {
      this.selectedTemplate = list[0]?.id ?? '';
    }
  }

  private selectProjectType(next: ProjectType): void {
    this.projectType = next;
    this.ensureTemplateForType();
  }

  private async handleCreateManaged(): Promise<void> {
    const name = this.customName.trim();
    if (!name) {
      appState.showToast('请输入应用名称', 'danger');
      return;
    }
    this.submitting = true;
    try {
      const tpl = this.templates.find((t) => t.id === this.selectedTemplate);
      const fallbackStack =
        this.projectType === 'cli' || this.projectType === 'backend'
          ? ['Go']
          : this.projectType === 'desktop'
            ? ['Electron', 'JavaScript']
            : this.projectType === 'general'
              ? ['Python']
              : ['HTML5', 'CSS3', 'JavaScript'];
      const created = await api.createProject({
        name,
        description: this.managedDesc.trim(),
        project_type: this.projectType,
        managed_mode: true,
        template_id: this.selectedTemplate,
        tech_stack: tpl?.tech_stack ?? fallbackStack,
        deploy_provider: 'docker_local',
        style_preference_note: this.constraintNote.trim() || undefined,
      });
      appState.projects = [...appState.projects, created];
      appState.showToast(`全托管项目「${created.name}」已创建，现在可以直接描述第一个需求`, 'success');
      appState.navigate(`/projects/${created.id}/requirements`);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '创建失败', 'danger');
    } finally {
      this.submitting = false;
    }
  }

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

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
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
      }
      .step-btn {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        background: transparent;
        border: none;
        cursor: pointer;
        padding: 2px 4px;
        font-family: var(--mx-font-sans);
      }
      .step-num {
        width: 24px;
        height: 24px;
        border-radius: 9999px;
        display: grid;
        place-items: center;
        font-size: 12px;
        font-weight: 600;
        border: 1.5px solid var(--mx-border-strong);
        color: var(--mx-text-muted);
      }
      .step-btn.done .step-num {
        background: var(--mx-success);
        border-color: var(--mx-success);
        color: var(--mx-on-primary);
      }
      .step-btn.current .step-num {
        background: var(--mx-primary);
        border-color: var(--mx-primary);
        color: var(--mx-on-primary);
        box-shadow: 0 0 0 4px var(--mx-primary-soft);
      }
      .step-label {
        font-size: 13px;
        color: var(--mx-text-muted);
        font-weight: 500;
      }
      .step-btn.done .step-label {
        color: var(--mx-text);
      }
      .step-btn.current .step-label {
        color: var(--mx-primary);
        font-weight: 600;
      }
      .step-line {
        flex: 1;
        height: 1px;
        background: var(--mx-border);
      }
      .step-line.done {
        background: var(--mx-success-border);
      }
      .storage-row {
        border: 1px solid var(--mx-border);
        border-radius: 12px;
        padding: 16px;
        background: var(--mx-surface);
        transition: border-color 150ms ease, box-shadow 150ms ease;
      }
      .storage-row.enabled {
        border-color: var(--mx-primary-border);
        box-shadow: var(--mx-shadow-xs);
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
        border-top: 1px solid var(--mx-border-subtle);
      }
      .platform-chip {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 8px 12px;
        border-radius: 8px;
        background: var(--mx-primary-soft);
        border: 1px solid var(--mx-primary-border);
        color: var(--mx-primary);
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
        border-bottom: 1px solid var(--mx-border-subtle);
      }
      .ai-kv:last-child {
        border-bottom: none;
      }
      .bottom-bar {
        position: fixed;
        bottom: 0;
        left: var(--mx-sidebar-w);
        right: 0;
        z-index: 25;
        border-top: 1px solid var(--mx-border);
        background: color-mix(in srgb, var(--mx-surface) 88%, transparent);
        backdrop-filter: blur(12px);
      }
      .bottom-inner {
        width: 100%;
        padding: 12px clamp(18px, 2.2vw, 36px);
        display: flex;
        align-items: center;
        gap: 10px;
      }
      .advanced-config {
        margin-top: 16px;
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-lg);
        background: var(--mx-surface-subtle);
        overflow: hidden;
      }
      .advanced-config > summary {
        padding: 10px 14px;
        cursor: pointer;
        font-size: 12.5px;
        font-weight: 600;
        color: var(--mx-text-secondary);
        user-select: none;
      }
      .advanced-config > summary:hover {
        color: var(--mx-text);
      }
      .advanced-config .advanced-body {
        padding: 14px;
        border-top: 1px solid var(--mx-border-subtle);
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
        outline: 2px solid var(--mx-primary);
        outline-offset: 2px;
      }
      @media (max-width: 900px) {
        .bottom-bar {
          left: 0;
        }
      }
    `,
  ];

  /** 当前有效部署方式文案：非研发模式固定平台托管。 */
  private deployTargetLabel(): string {
    return appState.devMode && this.deployProvider === 'docker_ssh' ? '远程 SSH' : '平台托管';
  }

  /** 当前有效存储资源文案：非研发模式固定平台托管数据库，研发模式下随外部实例选择变化。 */
  private storageTargetLabel(): string {
    if (!appState.devMode) return '平台托管';
    const active = [this.pg, this.redis, this.minio].filter((s) => s.enabled);
    return active.some((s) => s.mode === 'external') ? '含外部实例' : '平台托管';
  }

  private derivedName(): string {
    if (this.customName.trim()) return this.customName.trim();
    const firstUrl = this.repoItems[0]?.repo_url.trim() ?? '';
    if (!firstUrl) return '';
    return deriveMountPath(firstUrl);
  }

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

  private async create(): Promise<void> {
    const validRepos = this.repoItems
      .map((item, idx) => {
        const u = item.repo_url.trim();
        const mp = deriveMountPath(u);
        return { repo_url: u, mount_path: mp, name: mp, is_primary: idx === 0 };
      })
      .filter((r) => r.repo_url !== '');

    if (validRepos.length === 0) {
      this.step = 1;
      appState.showToast('请至少填写一个 Git 仓库地址', 'warning');
      return;
    }
    if (this.branchesLoaded && this.remoteBranches.length > 0 && !this.defaultBranch.trim()) {
      this.step = 1;
      appState.showToast('请从仓库实际分支中选择默认分支', 'warning');
      return;
    }
    const devMode = appState.devMode;
    if (devMode && this.deployProvider === 'docker_ssh' && !this.sshHost.trim()) {
      this.step = 2;
      appState.showToast('选择外部 SSH 部署时请填写目标服务器地址', 'warning');
      return;
    }

    this.submitting = true;
    try {
      // 未开启研发模式时固定使用平台托管部署与平台 PostgreSQL，不读取高级配置中的任何残留状态。
      let effectiveResources: Array<{
        resource_type: 'database' | 'object_storage' | 'cache';
        name: string;
        engine: string;
        provision_mode: 'platform' | 'external';
        env_inject_key: string;
        external_url?: string;
      }> = [
        {
          resource_type: 'database',
          name: '平台托管 PostgreSQL',
          engine: 'postgres',
          provision_mode: 'platform',
          env_inject_key: 'DATABASE_URL',
        },
      ];
      if (devMode) {
        effectiveResources = [];
        if (this.pg.enabled) {
          effectiveResources.push({
            resource_type: 'database',
            name: this.pg.mode === 'platform' ? '平台托管 PostgreSQL' : '外部 PostgreSQL',
            engine: 'postgres',
            provision_mode: this.pg.mode,
            env_inject_key: 'DATABASE_URL',
            external_url: this.pg.mode === 'external' ? this.pg.externalUrl.trim() : undefined,
          });
        }
        if (this.redis.enabled) {
          effectiveResources.push({
            resource_type: 'cache',
            name: this.redis.mode === 'platform' ? '平台托管 Redis' : '外部 Redis',
            engine: 'redis',
            provision_mode: this.redis.mode,
            env_inject_key: 'REDIS_URL',
            external_url: this.redis.mode === 'external' ? this.redis.externalUrl.trim() : undefined,
          });
        }
        if (this.minio.enabled) {
          effectiveResources.push({
            resource_type: 'object_storage',
            name: this.minio.mode === 'platform' ? '平台托管对象存储 (MinIO)' : '外部 S3 / 对象存储',
            engine: 'minio',
            provision_mode: this.minio.mode,
            env_inject_key: 'S3_ENDPOINT',
            external_url: this.minio.mode === 'external' ? this.minio.externalUrl.trim() : undefined,
          });
        }
      }

      const effectiveDeployProvider = devMode ? this.deployProvider : 'docker_local';
      const created = await api.createProject({
        name: this.customName.trim() || undefined,
        project_type: this.projectType,
        repo_provider: this.repoProvider,
        repositories: validRepos,
        repo_auth_type: this.repoAuth,
        repo_credential: this.repoAuth !== 'none' ? this.repoCredential.trim() : undefined,
        default_branch: this.defaultBranch.trim() || 'main',
        tech_stack: this.repoStatus.techStack,
        install_cmd: this.repoStatus.installCmd,
        build_cmd: this.repoStatus.buildCmd,
        test_cmd: this.repoStatus.testCmd,
        deploy_provider: effectiveDeployProvider,
        style_preference_note: this.constraintNote.trim() || undefined,
        deploy_config:
          devMode && this.deployProvider === 'docker_ssh'
            ? {
                host: this.sshHost.trim(),
                port: Number(this.sshPort) || 22,
                user: this.sshUser.trim() || 'root',
                credential: this.sshKey.trim(),
              }
            : undefined,
        resources: effectiveResources,
      });
      appState.projects = [...appState.projects, created];
      appState.showToast(`项目「${created.name}」已创建，AI 已接管构建与运行配置`, 'success');
      appState.navigate(`/projects/${created.id}/overview`);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '创建项目失败', 'danger');
    } finally {
      this.submitting = false;
    }
  }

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
            <span class="tile ${tileClass}">${mxIcon(iconName, 16)}</span>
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
                  <span style="font-size:12.5px;font-weight:500;color:var(--mx-text-secondary);">资源来源</span>
                  <div class="seg">
                    <button
                      type="button"
                      class="${st.mode === 'platform' ? 'active' : ''}"
                      @click=${() => onChange({ ...st, mode: 'platform' })}
                    >
                      使用本平台资源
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
                        ${mxIcon('sparkles', 14)}
                        <span>自动注入 <code class="mono">${envKey}</code></span>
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
    const steps: Array<{ n: 1 | 2 | 3; label: string }> = [
      { n: 1, label: '代码仓库' },
      { n: 2, label: '部署平台' },
      { n: 3, label: '存储资源' },
    ];
    const resolvedName = this.derivedName();
    const enabledStorageCount = [this.pg.enabled, this.redis.enabled, this.minio.enabled].filter(Boolean).length;

    return html`
      <div class="page-back">
        <button class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/projects')}>
          ${mxIcon('arrow-left', 14)} 返回项目列表
        </button>
      </div>
      <div class="page-header">
        <div>
          <h1 class="page-title">新建项目</h1>
        </div>
      </div>

      <div style="margin-bottom:20px;">
        <div class="seg">
          <button
            type="button"
            class="${this.createMode === 'managed' ? 'active' : ''}"
            @click=${() => (this.createMode = 'managed')}
          >
            ${mxIcon('sparkles', 14)} 零配置全托管创建（推荐）
          </button>
          <button
            type="button"
            class="${this.createMode === 'external' ? 'active' : ''}"
            @click=${() => (this.createMode = 'external')}
          >
            ${mxIcon('git', 14)} 接入外部 Git 仓库
          </button>
        </div>
      </div>

      ${this.createMode === 'managed'
        ? html`
            <section class="card" style="padding:24px 28px;">
              <h2 style="margin:0 0 16px;font-size:17px;">零配置从 0 创建全托管应用</h2>
              <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:10px;margin-bottom:16px;">
                ${this.filteredTemplates().map(
                  (t) => html`
                    <button
                      type="button"
                      class="card"
                      style="text-align:left;padding:12px 14px;cursor:pointer;border:1.5px solid ${this.selectedTemplate === t.id
                        ? 'var(--mx-accent)'
                        : 'var(--mx-border)'};"
                      @click=${() => (this.selectedTemplate = t.id)}
                    >
                      <div style="font-weight:600;font-size:13.5px;margin-bottom:4px;">${t.name}</div>
                      <div class="muted" style="font-size:12px;line-height:1.5;">${t.description}</div>
                    </button>
                  `
                )}
              </div>
              <div class="field" style="margin-bottom:12px;">
                <label class="field-label">应用名称 *</label>
                <input
                  class="input"
                  placeholder="例如：华东区客户跟进看板"
                  .value=${this.customName}
                  @input=${(e: Event) => (this.customName = (e.target as HTMLInputElement).value)}
                />
              </div>
              <div class="field" style="margin-bottom:16px;">
                <label class="field-label">一句话描述业务目标（可选）</label>
                <textarea
                  class="input"
                  rows="3"
                  placeholder="例如：供销售团队记录客户线索、跟进阶段与成交预期，支持按负责人筛选..."
                  .value=${this.managedDesc}
                  @input=${(e: Event) => (this.managedDesc = (e.target as HTMLTextAreaElement).value)}
                ></textarea>
              </div>
              <div class="field" style="margin-bottom:16px;">
                <label class="field-label">项目类型</label>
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
              <div class="field" style="margin-bottom:18px;">
                <label class="field-label">项目约束与偏好（可选）</label>
                <textarea
                  class="textarea"
                  rows="2"
                  placeholder="例如：界面风格偏好、必须保留的操作习惯、需要优先考虑的业务规则等"
                  .value=${this.constraintNote}
                  @input=${(e: Event) => (this.constraintNote = (e.target as HTMLTextAreaElement).value)}
                ></textarea>
              </div>
              <div class="form-actions">
                <button
                  type="button"
                  class="btn btn-outline"
                  @click=${() => appState.navigate('/projects')}
                >
                  取消
                </button>
                <button
                  type="button"
                  class="btn btn-primary"
                  ?disabled=${this.submitting}
                  @click=${this.handleCreateManaged}
                >
                  ${this.submitting ? '初始化托管环境中...' : '一键创建全托管项目'}
                </button>
              </div>
            </section>
          `
        : html`
            <div style="margin-bottom:12px;display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
              <button
                type="button"
                class="btn btn-outline btn-sm"
                ?disabled=${this.detectingAI}
                @click=${this.handleAIDetectRepo}
              >
                ${mxIcon('sparkles', 14)} ${this.detectingAI ? 'AI 正在克隆并探测仓库...' : 'AI 自动探测外部仓库技术栈与功能'}
              </button>
              ${this.detectedSummary
                ? html`<span class="muted" style="font-size:12.5px;">${this.detectedSummary}</span>`
                : null}
            </div>
            ${this.detectingAI
              ? html`
                  <div class="muted" style="display:flex;align-items:center;gap:8px;font-size:12.5px;margin-bottom:14px;">
                    <span class="dot pulse" style="background:var(--mx-ai);"></span>
                    <span>AI 正在拉取仓库并探测技术栈与运行方式...</span>
                  </div>
                `
              : null}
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
                  <span class="step-num">${this.step > s.n ? mxIcon('check', 12) : s.n}</span>
                  <span class="step-label">${s.label}</span>
                </button>
                ${i < steps.length - 1 ? html`<div class="step-line ${this.step > s.n ? 'done' : ''}"></div>` : null}
              `
            )}
          </div>

          <!-- Step 1: 代码仓库 -->
          ${this.step === 1
            ? html`
                <div style="margin-top:20px;">
                  <mx-repo-card
                    heading="代码仓库"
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
                  >
                    <div
                      slot="extra"
                      style="border-top:1px solid var(--mx-border-subtle);padding-top:16px;display:flex;flex-direction:column;gap:16px;max-width:760px;"
                    >
                      <div class="field" style="margin-bottom:0;">
                        <label class="label">项目类型</label>
                        <div class="seg" style="margin-top:4px;">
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

                      <div class="field" style="margin-bottom:0;max-width:420px;">
                        <label class="label">
                          <span>项目名称（可选）</span>
                        </label>
                        <input
                          class="input"
                          placeholder=${resolvedName || '留空使用仓库名'}
                          .value=${this.customName}
                          @input=${(e: Event) => {
                            this.customName = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                    </div>
                  </mx-repo-card>
                </div>
              `
            : null}

          <!-- Step 2: 部署方式（默认平台托管，技术配置收纳进研发模式） -->
          ${this.step === 2
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-sky">${mxIcon('rocket', 16)}</span>
                      <h2 class="section-title">部署方式</h2>
                    </div>
                    <span class="badge ${this.deployTargetLabel() === '平台托管' ? 'st-ok' : 'st-info'}">${this.deployTargetLabel()}</span>
                  </div>
                  <div class="card-body">
                    <div class="platform-chip">
                      ${mxIcon('check', 14)}
                      <span>${this.deployTargetLabel() === '平台托管' ? '本平台托管运行与发布' : '远程服务器 SSH 部署'}</span>
                    </div>
                    <details
                      class="advanced-config"
                      ?open=${this.advancedOpen && appState.devMode}
                      @toggle=${(e: Event) => {
                        this.advancedOpen = (e.target as HTMLDetailsElement).open && appState.devMode;
                      }}
                    >
                      <summary
                        @click=${(e: Event) => {
                          if (!appState.devMode) {
                            e.preventDefault();
                            appState.showToast('开启研发模式后可配置部署平台与远程服务器', 'info');
                          }
                        }}
                      >
                        高级配置（需研发模式）
                      </summary>
                      <div class="advanced-body">
                        ${appState.devMode
                          ? html`
                              <div class="grid-2" style="gap:12px;">
                                ${(
                                  [
                                    {
                                      id: 'docker_local' as const,
                                      tile: 'tile-sky',
                                      icon: 'box' as const,
                                      badge: '使用本平台资源',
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
                                        ? html`<span class="check-mark">${mxIcon('check', 12)}</span>`
                                        : null}
                                      <div style="display:flex;align-items:center;gap:8px;margin-bottom:10px;">
                                        <span class="tile tile-sm ${dp.tile}">${mxIcon(dp.icon, 14)}</span>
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
                                      style="margin-top:14px;padding:14px;border-radius:10px;background:var(--mx-surface);border:1px solid var(--mx-border);"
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
                                                <span style="color:${this.sshTestResult.ok ? 'var(--mx-success)' : 'var(--mx-danger)'};">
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
                                          ${mxIcon('refresh', 13)} ${this.testingSSH ? '测试中...' : '测试 SSH 连接'}
                                        </button>
                                      </div>
                                    </div>
                                  `
                                : null}
                            `
                          : null}
                      </div>
                    </details>
                  </div>
                </section>
              `
            : null}

          <!-- Step 3: 存储资源（默认平台托管，中间件配置收纳进研发模式） -->
          ${this.step === 3
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-emerald">${mxIcon('database', 16)}</span>
                      <h2 class="section-title">数据存储</h2>
                    </div>
                    <span class="badge ${this.storageTargetLabel() === '平台托管' ? 'st-ok' : 'st-info'}">${this.storageTargetLabel()}</span>
                  </div>
                  <div class="card-body">
                    <div class="platform-chip">
                      ${mxIcon('check', 14)}
                      <span>${this.storageTargetLabel() === '平台托管' ? '平台托管数据库' : '含外部存储实例'}</span>
                    </div>
                    <details
                      class="advanced-config"
                      ?open=${this.advancedOpen && appState.devMode}
                      @toggle=${(e: Event) => {
                        this.advancedOpen = (e.target as HTMLDetailsElement).open && appState.devMode;
                      }}
                    >
                      <summary
                        @click=${(e: Event) => {
                          if (!appState.devMode) {
                            e.preventDefault();
                            appState.showToast('开启研发模式后可配置存储与中间件', 'info');
                          }
                        }}
                      >
                        高级配置（需研发模式）
                      </summary>
                      <div class="advanced-body" style="display:flex;flex-direction:column;gap:12px;">
                        ${appState.devMode
                          ? html`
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
                            `
                          : null}
                      </div>
                    </details>
                  </div>
                </section>
              `
            : null}
        </div>

        <!-- 右侧：AI 自动托管实时面板 -->
        <aside class="side-sticky">
          <div class="card card-pad">
            <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
              <div style="display:flex;align-items:center;gap:8px;font-weight:600;font-size:14px;">
                <span style="color:var(--mx-ai);">${mxIcon('sparkles', 15)}</span>
                AI 自动托管清单
              </div>
              <span class="badge badge-ai">免手填</span>
            </div>

            <div class="ai-kv">
              <span class="muted">项目名称</span>
              <strong class="truncate" style="max-width:160px;">${resolvedName || '等待输入仓库'}</strong>
            </div>
            <div class="ai-kv">
              <span class="muted">默认分支</span>
              <span class="mono">${this.defaultBranch || '待获取 / 选择'}</span>
            </div>
            <div class="ai-kv">
              <span class="muted">部署目标</span>
              <span class="badge ${this.deployTargetLabel() === '平台托管' ? 'badge-primary' : 'badge-neutral'}">
                ${this.deployTargetLabel()}
              </span>
            </div>
            <div class="ai-kv">
              <span class="muted">已选存储</span>
              <span class="tnum">${appState.devMode ? enabledStorageCount : 1} 项</span>
            </div>
            ${appState.devMode
              ? html`
                  <div class="ai-kv">
                    <span class="muted">技术栈识别</span>
                    <span>
                      ${this.repoStatus.techStack?.length
                        ? this.repoStatus.techStack.join(' / ')
                        : html`<span style="color:var(--mx-ai);">AI 自动识别</span>`}
                    </span>
                  </div>
                  <div class="ai-kv">
                    <span class="muted">构建 / 测试 / 启动</span>
                    <span style="color:var(--mx-ai);">${this.repoStatus.tested && this.repoStatus.ok ? '已探测' : 'AI 自动推导'}</span>
                  </div>
                  <div class="ai-kv">
                    <span class="muted">Dockerfile / 端口</span>
                    <span style="color:var(--mx-ai);">AI 自动维护</span>
                  </div>
                `
              : null}
          </div>

        </aside>
      </div>

      <div class="bottom-bar">
        <div class="bottom-inner">
          <div style="flex:1;display:flex;align-items:center;gap:10px;font-size:12.5px;color:var(--mx-text-muted);">
            <span class="tnum">第 ${this.step} 步，共 3 步</span>
            <div style="width:120px;height:4px;border-radius:9999px;background:var(--mx-surface-muted);overflow:hidden;">
              <div
                style="height:100%;width:${Math.round((this.step / 3) * 100)}%;background:linear-gradient(90deg,var(--mx-primary),var(--mx-ai));transition:width 200ms;"
              ></div>
            </div>
          </div>
          ${this.step > 1
            ? html`
                <button
                  type="button"
                  class="btn btn-outline"
                  @click=${() => {
                    this.step = (this.step - 1) as 1 | 2 | 3;
                  }}
                >
                  上一步
                </button>
              `
            : null}
          ${this.step < 3
            ? html`
                <button
                  type="button"
                  class="btn btn-primary"
                  @click=${() => {
                    if (this.step === 1 && !this.repoItems.some((r) => r.repo_url.trim() !== '')) {
                      appState.showToast('请先填写 Git 仓库地址', 'warning');
                      return;
                    }
                    if (this.step === 1 && this.branchesLoaded && this.remoteBranches.length > 0 && !this.defaultBranch.trim()) {
                      appState.showToast('请从仓库实际分支中选择默认分支', 'warning');
                      return;
                    }
                    this.step = (this.step + 1) as 1 | 2 | 3;
                  }}
                >
                  下一步 ${mxIcon('arrow-right', 14)}
                </button>
              `
            : html`
                <button type="button" class="btn btn-primary" ?disabled=${this.submitting} @click=${this.create}>
                  ${mxIcon('sparkles', 14)} ${this.submitting ? '正在接入并初始化...' : '完成接入并交由 AI 托管'}
                </button>
              `}
        </div>
      </div>
          `}
    `;
  }
}
