import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  deriveMountPath,
  PROJECT_TYPE_OPTIONS,
  type ProjectDetail,
  type ProjectRepository,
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
import { pineIcon, type PineIconName } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/repo';
import type { RepoAuthType, RepoProvider, RepoUrlItem } from '../components/repo';

const INTERNAL_DEPLOY_KEYS = new Set([
  'DEPLOY_SSH_HOST',
  'DEPLOY_SSH_PORT',
  'DEPLOY_SSH_USER',
  'DEPLOY_SSH_KEY',
  'DEPLOY_NOTES',
]);

/**
 * 项目核心资源配置视图：
 * 1. 项目基本信息（名称、描述与必填项目类型）
 * 2. 代码仓库（地址、分支、凭据与连通性测试）
 * 3. 部署目标（仅 Web 与后端服务：本平台 Docker / 远程 SSH 主机信息与 AI 辅助部署说明）
 * 4. 存储资源与自定义环境变量（PostgreSQL / Redis / MinIO + 运行期密钥）
 */
@customElement('pine-resources-view')
export class PineResourcesView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;

  // ① 项目基本信息表单状态
  @state() private projectName = '';
  @state() private projectDesc = '';
  @state() private projectType: ProjectType | '' = '';
  @state() private savingBasic = false;

  // ② 代码仓库表单状态
  @state() private repoProvider: RepoProvider = 'gitea';
  @state() private repoItems: ProjectRepository[] = [];
  @state() private defaultBranch = '';
  @state() private remoteBranches: string[] = [];
  @state() private detectedDefaultBranch = '';
  @state() private branchesLoaded = false;
  @state() private fetchingBranches = false;
  @state() private branchLoadError = '';
  @state() private repoAuthType: RepoAuthType = 'none';
  @state() private repoCredential = '';
  @state() private savingRepo = false;
  @state() private testingRepo = false;

  // ② 部署目标与 SSH / 部署说明表单状态
  @state() private sshHost = '';
  @state() private sshPort = '22';
  @state() private sshUser = 'root';
  @state() private sshKey = '';
  @state() private sshKeyConfigured = false;
  @state() private deployNotes = '';
  @state() private savingDeploy = false;
  @state() private testingSSH = false;
  @state() private sshTestResult: { ok: boolean; msg: string } | null = null;

  // ③ 存储资源与自定义环境变量状态
  @state() private showResModal = false;
  @state() private resType: 'database' | 'object_storage' | 'cache' = 'database';
  @state() private resName = '';
  @state() private resEngine = 'postgres';
  @state() private resProvisionMode: 'platform' | 'external' = 'platform';
  @state() private resExternalUrl = '';

  @state() private envKey = '';
  @state() private envValue = '';
  @state() private envSecret = true;
  @state() private revealedIds = new Set<string>();
  @state() private showBulkModal = false;
  @state() private bulkEnvText = '';

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .section-num {
        width: 24px;
        height: 24px;
        border-radius: 50%;
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-size: 12px;
        font-weight: 700;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        flex-shrink: 0;
      }
      .section-title-wrap {
        display: flex;
        align-items: center;
        gap: 10px;
      }
      .deploy-grid {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 14px;
      }
      .ssh-panel {
        margin-top: 16px;
        padding: 18px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-bg-subtle);
        border: 1px solid var(--pine-line);
      }
      .notes-box {
        margin-top: 14px;
        padding-top: 14px;
        border-top: 1px solid var(--pine-line-soft);
      }
      .res-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
      }
      .res-card {
        padding: 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-line);
        background: var(--pine-surface);
      }
      .res-add-card {
        padding: 16px;
        border-radius: var(--pine-radius-md);
        border: 1.5px dashed var(--pine-line-strong);
        background: transparent;
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        gap: 8px;
        color: var(--pine-text-muted);
        cursor: pointer;
        min-height: 118px;
        transition: border-color 0.14s ease, color 0.14s ease, background 0.14s ease;
      }
      .res-add-card:hover {
        border-color: var(--pine-primary);
        color: var(--pine-primary);
        background: var(--pine-primary-soft);
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: var(--pine-overlay);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 480px;
        max-width: 100%;
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-lg);
        padding: 24px;
      }
      @media (max-width: 960px) {
        .res-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
      @media (max-width: 640px) {
        .deploy-grid,
        .res-grid {
          grid-template-columns: 1fr;
        }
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
    `,
  ];

  private readonly onAppStateChange = (): void => {
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onAppStateChange);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    try {
      const d = await api.getProject(this.projectId);
      this.detail = d;
      const p = d.project;
      this.projectName = p.name || '';
      this.projectDesc = p.description || '';
      this.projectType = p.project_type || '';
      this.repoProvider =
        p.repo_provider === 'github' ||
        p.repo_provider === 'gitlab' ||
        p.repo_provider === 'gitee' ||
        p.repo_provider === 'gitea'
          ? p.repo_provider
          : 'gitea';
      this.repoItems =
        (p.repositories ?? []).length > 0
          ? p.repositories.map((r) => ({ ...r }))
          : [{ repo_url: '', mount_path: '', is_primary: true }];
      this.defaultBranch = p.default_branch || '';
      this.remoteBranches = [];
      this.detectedDefaultBranch = '';
      this.branchesLoaded = false;
      this.branchLoadError = '';
      this.repoAuthType =
        p.repo_auth_type === 'token' || p.repo_auth_type === 'ssh' ? p.repo_auth_type : 'none';
      this.repoCredential = '';

      const primaryUrl = this.repoItems[0]?.repo_url?.trim() ?? '';
      if (primaryUrl) {
        void this.fetchRepoBranches(primaryUrl, true);
      }

      const envMap = new Map((d.env_vars ?? []).map((ev) => [ev.key, ev]));
      this.sshHost = envMap.get('DEPLOY_SSH_HOST')?.value ?? '';
      this.sshPort = envMap.get('DEPLOY_SSH_PORT')?.value || '22';
      this.sshUser = envMap.get('DEPLOY_SSH_USER')?.value || 'root';
      this.sshKeyConfigured = envMap.has('DEPLOY_SSH_KEY');
      this.sshKey = '';
      this.deployNotes = envMap.get('DEPLOY_NOTES')?.value ?? '';
    } catch {
      appState.showToast('加载项目资源失败', 'danger');
    }
  }

  private async saveBasicConfig(e: Event): Promise<void> {
    e.preventDefault();
    const name = this.projectName.trim();
    if (!name) {
      appState.showToast('项目名称不能为空', 'warning');
      return;
    }
    if (!this.projectType) {
      appState.showToast('请先选择项目类型', 'warning');
      return;
    }
    this.savingBasic = true;
    try {
      const updated = await api.updateProject(this.projectId, {
        name,
        description: this.projectDesc.trim(),
        project_type: this.projectType,
      });
      appState.projects = appState.projects.map((p) => (p.id === updated.id ? updated : p));
      appState.showToast('项目基本信息已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存项目信息失败', 'danger');
    } finally {
      this.savingBasic = false;
    }
  }

  private async fetchRepoBranches(targetUrl?: string, silent = false): Promise<void> {
    const url = (targetUrl ?? this.repoItems[0]?.repo_url ?? '').trim();
    if (!url) {
      if (!silent) appState.showToast('请先填写代码仓库地址', 'warning');
      return;
    }
    this.fetchingBranches = true;
    this.branchLoadError = '';
    try {
      const res = await api.testRepo(
        url,
        this.repoAuthType,
        this.repoCredential.trim() || undefined,
        this.projectId
      );
      if (res.connected) {
        const branches = res.branches ?? [];
        const detected = res.default_branch ?? '';
        this.remoteBranches = branches;
        this.detectedDefaultBranch = detected;
        this.branchesLoaded = true;
        if (branches.length > 0) {
          if (!this.defaultBranch || !branches.includes(this.defaultBranch)) {
            this.defaultBranch = detected && branches.includes(detected) ? detected : '';
          }
        } else if (!this.defaultBranch) {
          this.defaultBranch = 'main';
        }
        if (!silent) {
          appState.showToast(res.message ?? '已刷新仓库分支列表', 'success');
        }
      } else {
        this.branchLoadError = res.message ?? '仓库连接失败';
        if (!silent) {
          appState.showToast(this.branchLoadError, 'warning');
        }
      }
    } catch (err) {
      this.branchLoadError = err instanceof ApiClientError ? err.message : '获取仓库分支失败';
      if (!silent) {
        appState.showToast(this.branchLoadError, 'danger');
      }
    } finally {
      this.fetchingBranches = false;
    }
  }

  private async testRepoConnection(targetUrl?: string): Promise<void> {
    const primaryUrl = (this.repoItems[0]?.repo_url ?? '').trim();
    const url = (targetUrl ?? primaryUrl).trim();
    if (!url) {
      appState.showToast('请先填写代码仓库地址', 'warning');
      return;
    }
    this.testingRepo = true;
    try {
      const res = await api.testRepo(
        url,
        this.repoAuthType,
        this.repoCredential.trim() || undefined,
        this.projectId
      );
      if (res.connected && url === primaryUrl) {
        const branches = res.branches ?? [];
        const detected = res.default_branch ?? '';
        this.remoteBranches = branches;
        this.detectedDefaultBranch = detected;
        this.branchesLoaded = true;
        this.branchLoadError = '';
        if (branches.length > 0) {
          if (!this.defaultBranch || !branches.includes(this.defaultBranch)) {
            this.defaultBranch = detected && branches.includes(detected) ? detected : '';
          }
        } else if (!this.defaultBranch) {
          this.defaultBranch = 'main';
        }
      }
      appState.showToast(
        res.message ?? (res.connected ? '仓库连通性验证成功' : '仓库连接失败'),
        res.connected ? 'success' : 'warning'
      );
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '测试仓库连接失败', 'danger');
    } finally {
      this.testingRepo = false;
    }
  }

  private async saveRepoConfig(e: Event): Promise<void> {
    e.preventDefault();
    const cleaned = this.repoItems
      .map((r, idx) => {
        const u = r.repo_url.trim();
        const mp = deriveMountPath(u);
        return { ...r, repo_url: u, mount_path: mp, name: mp, is_primary: idx === 0 };
      })
      .filter((r) => r.repo_url !== '');
    if (cleaned.length === 0) {
      appState.showToast('请至少保留一个有效 Git 仓库地址', 'warning');
      return;
    }
    if (this.branchesLoaded && this.remoteBranches.length > 0 && !this.defaultBranch.trim()) {
      appState.showToast('请从仓库实际分支中选择默认分支', 'warning');
      return;
    }
    this.savingRepo = true;
    try {
      const payload: Record<string, unknown> = {
        repo_provider: this.repoProvider,
        repositories: cleaned,
        default_branch: this.defaultBranch.trim() || 'main',
        repo_auth_type: this.repoAuthType,
      };
      if (this.repoAuthType !== 'none' && this.repoCredential.trim()) {
        payload['repo_credential'] = this.repoCredential.trim();
      }
      await api.updateProject(this.projectId, payload);
      this.repoCredential = '';
      appState.showToast('代码仓库配置已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存仓库配置失败', 'danger');
    } finally {
      this.savingRepo = false;
    }
  }

  private async setDeployTarget(provider: 'docker_local' | 'docker_ssh'): Promise<void> {
    try {
      await api.setDeployTarget(this.projectId, provider);
      appState.showToast(
        provider === 'docker_ssh' ? '已切换至远程服务器 SSH 部署' : '已切换至本平台 Docker 本地部署',
        'success'
      );
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '切换失败', 'danger');
    }
  }

  private async testSSHConnection(): Promise<void> {
    if (!this.sshHost.trim()) {
      appState.showToast('请先填写远程 SSH 主机地址', 'warning');
      return;
    }
    this.testingSSH = true;
    this.sshTestResult = null;
    try {
      const res = await api.testSSH({
        project_id: this.projectId,
        host: this.sshHost.trim(),
        port: this.sshPort.trim() || '22',
        user: this.sshUser.trim() || 'root',
        credential: this.sshKey.trim() || undefined,
      });
      const ok = res.connected && res.docker_ready;
      this.sshTestResult = { ok: res.connected, msg: res.message };
      appState.showToast(res.message, ok ? 'success' : res.connected ? 'warning' : 'danger');
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : 'SSH 连接测试失败';
      this.sshTestResult = { ok: false, msg };
      appState.showToast(msg, 'danger');
    } finally {
      this.testingSSH = false;
    }
  }

  private async saveDeployConfig(e: Event): Promise<void> {
    e.preventDefault();
    const activeProvider =
      this.detail?.deploy_targets?.find((t) => t.is_active)?.provider ?? 'docker_local';
    this.savingDeploy = true;
    try {
      if (activeProvider === 'docker_ssh') {
        if (!this.sshHost.trim()) {
          appState.showToast('请填写远程 SSH 主机地址', 'warning');
          this.savingDeploy = false;
          return;
        }
        await api.upsertEnvVar(this.projectId, {
          key: 'DEPLOY_SSH_HOST',
          value: this.sshHost.trim(),
          is_secret: false,
        });
        await api.upsertEnvVar(this.projectId, {
          key: 'DEPLOY_SSH_PORT',
          value: this.sshPort.trim() || '22',
          is_secret: false,
        });
        await api.upsertEnvVar(this.projectId, {
          key: 'DEPLOY_SSH_USER',
          value: this.sshUser.trim() || 'root',
          is_secret: false,
        });
        if (this.sshKey.trim()) {
          await api.upsertEnvVar(this.projectId, {
            key: 'DEPLOY_SSH_KEY',
            value: this.sshKey.trim(),
            is_secret: true,
          });
        }
      }
      await api.upsertEnvVar(this.projectId, {
        key: 'DEPLOY_NOTES',
        value: this.deployNotes.trim(),
        is_secret: false,
      });
      this.sshKey = '';
      appState.showToast('部署目标配置与 AI 部署说明已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存部署配置失败', 'danger');
    } finally {
      this.savingDeploy = false;
    }
  }

  private async addResource(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.resName.trim()) return;
    const defaultEnvKey =
      this.resType === 'database' ? 'DATABASE_URL' : this.resType === 'cache' ? 'REDIS_URL' : 'S3_ENDPOINT';
    try {
      await api.addResource(this.projectId, {
        resource_type: this.resType,
        name: this.resName.trim(),
        engine: this.resEngine,
        provision_mode: this.resProvisionMode,
        env_inject_key: defaultEnvKey,
      });
      if (this.resProvisionMode === 'external' && this.resExternalUrl.trim()) {
        await api.upsertEnvVar(this.projectId, {
          key: defaultEnvKey,
          value: this.resExternalUrl.trim(),
          is_secret: true,
        });
      }
      this.resName = '';
      this.resExternalUrl = '';
      this.showResModal = false;
      appState.showToast('存储资源已添加', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '添加资源失败', 'danger');
    }
  }

  private async saveEnvVar(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.envKey.trim()) return;
    try {
      await api.upsertEnvVar(this.projectId, {
        key: this.envKey.trim(),
        value: this.envValue,
        is_secret: this.envSecret,
      });
      this.envKey = '';
      this.envValue = '';
      appState.showToast('环境变量已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存环境变量失败', 'danger');
    }
  }

  private async importBulkEnv(e: Event): Promise<void> {
    e.preventDefault();
    const lines = this.bulkEnvText
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith('#') && l.includes('='));
    if (lines.length === 0) return;
    let ok = 0;
    for (const line of lines) {
      const idx = line.indexOf('=');
      const k = line.slice(0, idx).trim();
      const v = line.slice(idx + 1).trim();
      if (!k) continue;
      try {
        await api.upsertEnvVar(this.projectId, {
          key: k,
          value: v,
          is_secret: /KEY|SECRET|TOKEN|PASS/i.test(k),
        });
        ok++;
      } catch {
        // continue importing remaining lines
      }
    }
    this.bulkEnvText = '';
    this.showBulkModal = false;
    appState.showToast(`已导入 ${ok} 条环境变量`, 'success');
    await this.load();
  }

  private toggleReveal(id: string): void {
    const next = new Set(this.revealedIds);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    this.revealedIds = next;
  }

  private resourceVisual(type: string): { tile: string; icon: PineIconName; label: string } {
    if (type === 'database') return { tile: 'tile-indigo', icon: 'database', label: '关系数据库' };
    if (type === 'cache') return { tile: 'tile-rose', icon: 'zap', label: '内存缓存' };
    return { tile: 'tile-sky', icon: 'hard-drive', label: '对象存储' };
  }

  override render() {
    // 高级设置涉及仓库、部署目标、存储与环境变量，由资源管理权限控制可读性。
    if (!appState.can('project:manage')) {
      return html`
        <div class="page-header">
          <div>
            <h1 class="page-title">高级设置</h1>
          </div>
        </div>
        <pine-empty-state
          icon="lock"
          title="当前角色无权管理高级设置"
          description="需要组织管理员或所有者授予「管理资源与交付配置」权限"
        ></pine-empty-state>
      `;
    }
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载配置...</div>`;
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const activeProvider = activeTarget?.provider ?? 'docker_local';
    const customEnvVars = (d.env_vars ?? []).filter((ev) => !INTERNAL_DEPLOY_KEYS.has(ev.key));
    // 部署目标仅对 Web 与后端服务开放；CLI 与桌面端直接把构建产物交付给用户下载。
    const isHostedType = this.projectType === 'web' || this.projectType === 'backend';
    const storageSectionNo = isHostedType ? 4 : 3;

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">高级设置</h1>
        </div>
      </div>

      <!-- ① 项目基本信息与项目类型 -->
      <form class="card card-pad" style="margin-bottom:20px;" @submit=${this.saveBasicConfig}>
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">1</span>
            <h2>项目基本信息</h2>
          </div>
          <button type="submit" class="btn btn-primary btn-sm" ?disabled=${this.savingBasic}>
            ${this.savingBasic ? '保存中...' : '保存基本信息'}
          </button>
        </div>

        <div class="grid-2" style="gap:14px;">
          <div class="field">
            <label class="field-label">项目名称 *</label>
            <input
              class="input"
              required
              .value=${this.projectName}
              @input=${(e: Event) => {
                this.projectName = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="field">
            <label class="field-label">项目描述</label>
            <input
              class="input"
              placeholder="简短描述项目用途（选填）"
              .value=${this.projectDesc}
              @input=${(e: Event) => {
                this.projectDesc = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>

        <div class="field" style="margin-bottom:0;">
          <label class="field-label">项目类型 *</label>
          <div class="seg" style="margin-top:6px;">
            ${PROJECT_TYPE_OPTIONS.map(
              (opt) => html`
                <button
                  type="button"
                  class="${this.projectType === opt.value ? 'active' : ''}"
                  @click=${() => {
                    this.projectType = opt.value;
                  }}
                >
                  ${opt.label}
                </button>
              `
            )}
          </div>
        </div>
      </form>

      <!-- ② 代码仓库资源 -->
      <form style="margin-bottom:20px;" @submit=${this.saveRepoConfig}>
        <pine-repo-card
          heading="代码仓库"
          .stepNumber=${2}
          .provider=${this.repoProvider}
          .items=${this.repoItems}
          .authType=${this.repoAuthType}
          .credential=${this.repoCredential}
          ?hasExistingCredential=${Boolean(d.project.git_secret_id) &&
            this.repoAuthType === d.project.repo_auth_type}
          .defaultBranch=${this.defaultBranch}
          .remoteBranches=${this.remoteBranches}
          .detectedDefaultBranch=${this.detectedDefaultBranch}
          ?branchesLoaded=${this.branchesLoaded}
          ?fetchingBranches=${this.fetchingBranches}
          ?probing=${this.testingRepo}
          .branchError=${this.branchLoadError}
          ?required=${true}
          @provider-change=${(e: CustomEvent<{ value: RepoProvider }>) => {
            this.repoProvider = e.detail.value;
          }}
          @items-change=${(e: CustomEvent<{ items: RepoUrlItem[]; primaryChanged: boolean }>) => {
            this.repoItems = e.detail.items.map((item, idx) => ({
              repo_url: item.repo_url,
              mount_path: deriveMountPath(item.repo_url),
              name: item.name,
              is_primary: idx === 0,
            }));
            if (e.detail.primaryChanged) {
              this.remoteBranches = [];
              this.detectedDefaultBranch = '';
              this.branchesLoaded = false;
              this.branchLoadError = '';
              this.defaultBranch = '';
            }
          }}
          @probe-repo=${(e: CustomEvent<{ url: string }>) => {
            void this.testRepoConnection(e.detail.url);
          }}
          @auth-type-change=${(e: CustomEvent<{ authType: RepoAuthType }>) => {
            this.repoAuthType = e.detail.authType;
            this.repoCredential = '';
            this.branchLoadError = '';
          }}
          @credential-change=${(e: CustomEvent<{ credential: string }>) => {
            this.repoCredential = e.detail.credential;
            this.branchLoadError = '';
          }}
          @branch-change=${(e: CustomEvent<{ branch: string }>) => {
            this.defaultBranch = e.detail.branch;
          }}
          @fetch-branches=${() => {
            void this.fetchRepoBranches();
          }}
        >
          <button
            slot="header-actions"
            type="button"
            class="btn btn-secondary btn-sm"
            ?disabled=${this.testingRepo}
            @click=${() => void this.testRepoConnection()}
          >
            ${pineIcon('git', 13)} ${this.testingRepo ? '检测中...' : '测试仓库连接'}
          </button>
          <button
            slot="header-actions"
            type="submit"
            class="btn btn-primary btn-sm"
            ?disabled=${this.savingRepo}
          >
            ${this.savingRepo ? '保存中...' : '保存仓库配置'}
          </button>
        </pine-repo-card>
      </form>

      ${isHostedType
        ? html`
      <!-- ③ 部署目标资源 -->
      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">3</span>
            <h2>部署目标</h2>
          </div>
          <span class="badge st-info">
            ${activeProvider === 'docker_ssh' ? '远程服务器 SSH' : '本平台 Docker'}
          </span>
        </div>

        <div class="deploy-grid">
          ${(
            [
              {
                id: 'docker_local' as const,
                tile: 'tile-sky',
                icon: 'box' as PineIconName,
                badge: '使用本平台资源',
                title: 'Docker 本地容器',
              },
              {
                id: 'docker_ssh' as const,
                tile: 'tile-indigo',
                icon: 'server' as PineIconName,
                badge: '外部自有服务器',
                title: '远程服务器 SSH',
              },
            ] as const
          ).map(
            (item) => html`
              <button
                type="button"
                class="select-card ${activeProvider === item.id ? 'selected' : ''}"
                aria-pressed=${activeProvider === item.id}
                @click=${() => {
                  if (activeProvider !== item.id) void this.setDeployTarget(item.id);
                }}
              >
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div style="display:flex;align-items:center;gap:8px;">
                    <div class="tile ${item.tile}">${pineIcon(item.icon, 16)}</div>
                    <span class="badge ${item.id === 'docker_ssh' ? 'badge-neutral' : 'badge-primary'}">
                      ${item.badge}
                    </span>
                  </div>
                  ${activeProvider === item.id
                    ? html`<span style="color:var(--pine-primary);">${pineIcon('check', 18)}</span>`
                    : null}
                </div>
                <div style="font-weight:600;font-size:13.5px;">${item.title}</div>
              </button>
            `
          )}
        </div>

        <form class="ssh-panel" @submit=${this.saveDeployConfig}>
          ${activeProvider === 'docker_ssh'
            ? html`
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:12px;">
                  <span style="font-weight:600;font-size:13.5px;">远程 SSH 连接信息</span>
                  <span class="badge ${this.sshHost ? 'st-ok' : 'st-warn'}">
                    ${this.sshHost ? `${this.sshUser || 'root'}@${this.sshHost}:${this.sshPort || '22'}` : '未配置主机'}
                  </span>
                </div>
                <div class="grid-3">
                  <div class="field">
                    <label class="field-label">SSH 主机地址 *</label>
                    <input
                      class="input mono"
                      required
                      placeholder="例如 8.153.98.134 或 deploy.example.com"
                      .value=${this.sshHost}
                      @input=${(e: Event) => {
                        this.sshHost = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </div>
                  <div class="field">
                    <label class="field-label">SSH 端口</label>
                    <input
                      class="input mono"
                      type="number"
                      placeholder="22"
                      .value=${this.sshPort}
                      @input=${(e: Event) => {
                        this.sshPort = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </div>
                  <div class="field">
                    <label class="field-label">SSH 用户名</label>
                    <input
                      class="input mono"
                      placeholder="root"
                      .value=${this.sshUser}
                      @input=${(e: Event) => {
                        this.sshUser = (e.target as HTMLInputElement).value;
                      }}
                    />
                  </div>
                </div>
                <div class="field" style="margin-bottom:0;">
                  <label class="field-label">
                    SSH 认证凭据
                    ${this.sshKeyConfigured
                      ? html`<span class="badge st-ok" style="margin-left:6px;">已加密保存</span>`
                      : html`<span class="badge st-warn" style="margin-left:6px;">未配置</span>`}
                  </label>
                  <textarea
                    class="textarea mono"
                    style="min-height:86px;"
                    placeholder="SSH 私钥或登录密码"
                    .value=${this.sshKey}
                    @input=${(e: Event) => {
                      this.sshKey = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
              `
            : null}

          <div class="notes-box">
            <div class="field" style="margin-bottom:12px;">
              <label class="field-label">部署说明（选填）</label>
              <textarea
                class="textarea"
                style="min-height:84px;"
                placeholder="发布偏好或注意事项..."
                .value=${this.deployNotes}
                @input=${(e: Event) => {
                  this.deployNotes = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
            </div>
            <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;">
              <div style="font-size:12.5px;min-width:0;flex:1;">
                ${this.sshTestResult
                  ? html`
                      <span style="color:${this.sshTestResult.ok ? 'var(--pine-ok)' : 'var(--pine-danger)'};">
                        ${this.sshTestResult.ok ? '✓' : '✕'} ${this.sshTestResult.msg}
                      </span>
                    `
                  : null}
              </div>
              <div style="display:flex;gap:8px;align-items:center;">
                ${activeProvider === 'docker_ssh'
                  ? html`
                      <button
                        type="button"
                        class="btn btn-secondary btn-sm"
                        ?disabled=${this.testingSSH}
                        @click=${this.testSSHConnection}
                      >
                        ${pineIcon('refresh', 13)} ${this.testingSSH ? '测试中...' : '测试 SSH 连接'}
                      </button>
                    `
                  : null}
                <button type="submit" class="btn btn-primary btn-sm" ?disabled=${this.savingDeploy}>
                  ${this.savingDeploy
                    ? '保存中...'
                    : activeProvider === 'docker_ssh'
                      ? '保存 SSH 与部署说明'
                      : '保存部署说明'}
                </button>
              </div>
            </div>
          </div>
        </form>
      </div>
          `
        : null}

      <!-- 存储与环境变量资源 -->
      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">${storageSectionNo}</span>
            <h2>存储资源与中间件</h2>
          </div>
        </div>
        <div class="res-grid">
          ${(d.resources ?? []).map((r) => {
            const vis = this.resourceVisual(r.resource_type);
            return html`
              <div class="res-card">
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div class="tile ${vis.tile}">${pineIcon(vis.icon, 16)}</div>
                  <span class="badge st-ok"><span class="dot"></span>${r.health || 'healthy'}</span>
                </div>
                <div style="font-weight:600;font-size:14px;">${r.name}</div>
                <div style="display:flex;align-items:center;gap:6px;margin-top:4px;flex-wrap:wrap;">
                  <span class="muted" style="font-size:12px;">${vis.label} · ${r.engine}</span>
                  <span
                    class="badge ${r.provision_mode === 'external' || r.provision_mode === 'external_byo'
                      ? 'badge-neutral'
                      : 'badge-primary'}"
                  >
                    ${r.provision_mode === 'external' || r.provision_mode === 'external_byo'
                      ? '外部接入'
                      : '本平台资源'}
                  </span>
                </div>
                <div
                  class="mono muted"
                  style="font-size:11.5px;margin-top:8px;padding-top:8px;border-top:1px solid var(--pine-line-soft);"
                >
                  ENV: ${r.env_inject_key || 'DATABASE_URL'}
                </div>
              </div>
            `;
          })}
          <button
            type="button"
            class="res-add-card"
            @click=${() => {
              this.showResModal = true;
            }}
          >
            ${pineIcon('plus', 20)}
            <span style="font-weight:600;font-size:13px;">添加存储资源</span>
            <span style="font-size:11.5px;">PostgreSQL / Redis / MinIO</span>
          </button>
        </div>
      </div>

      <div class="card card-pad">
        <div class="section-head">
          <h2>自定义环境变量与密钥</h2>
          <button
            class="btn btn-secondary btn-sm"
            @click=${() => {
              this.showBulkModal = true;
            }}
          >
            导入 .env
          </button>
        </div>

        <form
          @submit=${this.saveEnvVar}
          style="display:flex;gap:8px;margin-bottom:16px;flex-wrap:wrap;align-items:center;"
        >
          <input
            class="input mono"
            style="width:220px;"
            placeholder="KEY_NAME"
            .value=${this.envKey}
            @input=${(e: Event) => {
              this.envKey = (e.target as HTMLInputElement).value;
            }}
          />
          <input
            class="input mono"
            style="flex:1;min-width:200px;"
            type=${this.envSecret ? 'password' : 'text'}
            placeholder="变量值"
            .value=${this.envValue}
            @input=${(e: Event) => {
              this.envValue = (e.target as HTMLInputElement).value;
            }}
          />
          <label style="display:flex;align-items:center;gap:5px;font-size:12.5px;cursor:pointer;">
            <input
              type="checkbox"
              .checked=${this.envSecret}
              @change=${(e: Event) => {
                this.envSecret = (e.target as HTMLInputElement).checked;
              }}
            />
            敏感密文
          </label>
          <button class="btn btn-primary btn-sm" type="submit">${pineIcon('plus', 13)} 保存</button>
        </form>

        <div class="table-wrap">
          <table class="pine-table">
            <thead>
              <tr>
                <th>变量名</th>
                <th>值</th>
                <th>类型</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${customEnvVars.length === 0
                ? html`
                    <tr>
                      <td colspan="4" class="muted" style="text-align:center;padding:24px;">
                        暂无自定义环境变量
                      </td>
                    </tr>
                  `
                : customEnvVars.map((ev) => {
                    const revealed = this.revealedIds.has(ev.id);
                    return html`
                      <tr>
                        <td class="mono" style="font-weight:600;">${ev.key}</td>
                        <td class="mono muted">${ev.is_secret && !revealed ? '••••••••••••' : ev.value}</td>
                        <td>
                          <span class="badge ${ev.is_secret ? 'st-warn' : 'st-muted'}">
                            ${ev.is_secret ? '密文' : '明文'}
                          </span>
                        </td>
                        <td style="text-align:right;">
                          ${ev.is_secret
                            ? html`
                                <button
                                  class="btn btn-ghost btn-sm"
                                  @click=${() => this.toggleReveal(ev.id)}
                                >
                                  ${revealed ? '隐藏' : '显示'}
                                </button>
                              `
                            : html`<span class="muted" style="font-size:12px;">—</span>`}
                        </td>
                      </tr>
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>

      ${this.showResModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showResModal = false;
              }}
            >
              <form class="modal" @submit=${this.addResource}>
                <h2 style="margin:0 0 16px;font-size:16px;">添加存储资源</h2>
                <div class="field">
                  <label class="field-label">资源类型</label>
                  <select
                    class="select"
                    .value=${this.resType}
                    @change=${(e: Event) => {
                      const val = (e.target as HTMLSelectElement).value as
                        | 'database'
                        | 'object_storage'
                        | 'cache';
                      this.resType = val;
                      this.resEngine = val === 'database' ? 'postgres' : val === 'cache' ? 'redis' : 'minio';
                    }}
                  >
                    <option value="database">关系数据库（PostgreSQL / MySQL）</option>
                    <option value="cache">内存缓存（Redis）</option>
                    <option value="object_storage">对象存储（MinIO / S3）</option>
                  </select>
                </div>
                <div class="field">
                  <label class="field-label">实例名称 *</label>
                  <input
                    class="input"
                    required
                    placeholder="如 主业务库 / 会话缓存"
                    .value=${this.resName}
                    @input=${(e: Event) => {
                      this.resName = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div class="field">
                  <label class="field-label">资源来源</label>
                  <div style="display:flex;gap:8px;">
                    <button
                      type="button"
                      class="btn ${this.resProvisionMode === 'platform' ? 'btn-primary' : 'btn-secondary'} btn-sm"
                      @click=${() => {
                        this.resProvisionMode = 'platform';
                      }}
                    >
                      使用本平台资源
                    </button>
                    <button
                      type="button"
                      class="btn ${this.resProvisionMode === 'external' ? 'btn-primary' : 'btn-secondary'} btn-sm"
                      @click=${() => {
                        this.resProvisionMode = 'external';
                      }}
                    >
                      接入外部实例
                    </button>
                  </div>
                </div>
                ${this.resProvisionMode === 'external'
                  ? html`
                      <div class="field">
                        <label class="field-label">外部连接串</label>
                        <input
                          class="input mono"
                          type="password"
                          placeholder="postgres://user:pass@host:5432/db"
                          .value=${this.resExternalUrl}
                          @input=${(e: Event) => {
                            this.resExternalUrl = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                    `
                  : null}
                <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:16px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showResModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button type="submit" class="btn btn-primary">确认添加</button>
                </div>
              </form>
            </div>
          `
        : null}

      ${this.showBulkModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showBulkModal = false;
              }}
            >
              <form class="modal" @submit=${this.importBulkEnv}>
                <h2 style="margin:0 0 12px;font-size:16px;">批量导入 .env</h2>
                <div class="field">
                  <label class="field-label">KEY=VALUE（每行一条）</label>
                  <textarea
                    class="textarea mono"
                    style="min-height:140px;"
                    placeholder="API_BASE_URL=https://api.example.com&#10;JWT_SECRET=your_secret"
                    .value=${this.bulkEnvText}
                    @input=${(e: Event) => {
                      this.bulkEnvText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
                <div style="display:flex;justify-content:flex-end;gap:8px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showBulkModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button type="submit" class="btn btn-primary">导入</button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
