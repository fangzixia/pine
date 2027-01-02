import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  deriveMountPath,
  PROJECT_TYPE_OPTIONS,
  type ProjectDetail,
  type ProjectEnvVar,
  type ProjectRepository,
  type ProjectType,
  type SecretMeta,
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
import '../components/ui';
import type { PineOptionItem, PineSegmentedOption } from '../components/ui';
import '../components/templates';
import type { PineSettingsNavItem } from '../components/templates';
import '../components/repo';
import type { RepoAuthType, RepoProvider, RepoUrlItem } from '../components/repo';
import './pine-project-export-panel';
import type { PineProjectExportPanel } from './pine-project-export-panel';

type ResourceSection = 'basic' | 'repo' | 'deploy' | 'storage' | 'env' | 'export';

const SOURCE_MODE_OPTIONS: readonly PineOptionItem[] = [
  {
    value: 'platform',
    label: '平台托管仓库',
    meta: '平台内置 Git · 自动管理',
    icon: 'sparkles',
    iconTone: 'ok',
    tag: '托管',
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

const DEPLOY_TARGET_OPTIONS: readonly PineOptionItem[] = [
  {
    value: 'docker_local',
    label: '本平台容器',
    meta: '托管 Docker 运行环境',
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

const PROVISION_MODE_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'platform', label: '使用本平台资源' },
  { value: 'external', label: '接入外部实例' },
];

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
 * 5. 项目导出（按平台托管归属导出源码、需求列表与托管存储数据）
 */
@customElement('pine-resources-view')
export class PineResourcesView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private activeSection: ResourceSection = 'basic';

  // ① 项目基本信息表单状态
  @state() private projectName = '';
  @state() private projectDesc = '';
  @state() private projectType: ProjectType | '' = '';
  @state() private savingBasic = false;

  // ② 代码仓库表单状态
  @state() private sourceMode: 'platform' | 'external' = 'platform';
  @state() private repoProvider: RepoProvider = 'github';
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

  @state() private envSource: 'custom' | 'org_secret' = 'custom';
  @state() private envKey = '';
  @state() private envValue = '';
  @state() private envSecret = true;
  @state() private envSecretId = '';
  @state() private sharedOrgSecrets: SecretMeta[] = [];
  @state() private showBulkModal = false;
  @state() private bulkEnvText = '';
  private loadSeq = 0;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .ssh-panel,
      .repo-panel {
        margin-top: 16px;
        padding: 16px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border);
        display: flex;
        flex-direction: column;
        gap: 14px;
      }
      .repo-divider {
        height: 1px;
        background: var(--pine-border-subtle);
      }
      .notes-box {
        margin-top: 4px;
        padding-top: 14px;
        border-top: 1px solid var(--pine-border-subtle);
      }
      .res-grid {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 12px;
      }
      .res-card {
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
      }
      .res-add-card {
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1.5px dashed var(--pine-border-strong);
        background: transparent;
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        gap: 6px;
        color: var(--pine-text-muted);
        cursor: pointer;
        min-height: 108px;
        font-family: inherit;
        transition:
          border-color var(--pine-dur-fast) var(--pine-ease),
          color var(--pine-dur-fast) var(--pine-ease),
          background var(--pine-dur-fast) var(--pine-ease);
      }
      .res-add-card:hover {
        border-color: var(--pine-primary);
        color: var(--pine-primary);
        background: var(--pine-primary-soft);
      }
      .env-add-row {
        display: flex;
        gap: 8px;
        margin-bottom: 14px;
        flex-wrap: wrap;
        align-items: center;
      }
      @media (max-width: 640px) {
        .res-grid {
          grid-template-columns: 1fr;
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
    const seq = ++this.loadSeq;
    const targetProjectId = this.projectId;
    try {
      const d = await api.getProject(targetProjectId);
      if (!this.isConnected || seq !== this.loadSeq || this.projectId !== targetProjectId) return;
      this.detail = d;
      const p = d.project;
      this.projectName = p.name || '';
      this.projectDesc = p.description || '';
      this.projectType = p.project_type || '';
      const isManaged = Boolean(p.managed_mode || p.repo_provider === 'managed');
      this.sourceMode = isManaged ? 'platform' : 'external';
      this.repoProvider =
        p.repo_provider === 'github' ||
        p.repo_provider === 'gitlab' ||
        p.repo_provider === 'gitee' ||
        p.repo_provider === 'gitea'
          ? p.repo_provider
          : 'github';
      // 平台托管项目不暴露服务器本地仓库路径，也不对其执行远端 Git 连通探测。
      this.repoItems =
        !isManaged && (p.repositories ?? []).length > 0
          ? p.repositories.map((r) => ({ ...r }))
          : [{ repo_url: '', mount_path: '', is_primary: true }];
      this.defaultBranch = p.default_branch || (isManaged ? 'main' : '');
      this.remoteBranches = [];
      this.detectedDefaultBranch = '';
      this.branchesLoaded = false;
      this.branchLoadError = '';
      this.repoAuthType =
        !isManaged && (p.repo_auth_type === 'token' || p.repo_auth_type === 'ssh')
          ? p.repo_auth_type
          : 'none';
      this.repoCredential = '';

      if (!isManaged) {
        const primaryUrl = this.repoItems[0]?.repo_url?.trim() ?? '';
        if (primaryUrl) {
          void this.fetchRepoBranches(primaryUrl, true);
        }
      }

      const envMap = new Map((d.env_vars ?? []).map((ev) => [ev.key, ev]));
      this.sshHost = envMap.get('DEPLOY_SSH_HOST')?.value ?? '';
      this.sshPort = envMap.get('DEPLOY_SSH_PORT')?.value || '22';
      this.sshUser = envMap.get('DEPLOY_SSH_USER')?.value || 'root';
      this.sshKeyConfigured = envMap.has('DEPLOY_SSH_KEY');
      if (appState.can('project:manage')) {
        this.sharedOrgSecrets = (await api.listSharedOrgSecrets().catch(() => [] as SecretMeta[])) ?? [];
      }
      if (window.location.hash === '#export') {
        this.activeSection = 'export';
      }
      await this.updateComplete;
      const exportPanel = this.renderRoot.querySelector<PineProjectExportPanel>('#project-export');
      void exportPanel?.refresh();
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
      appState.setProjects(appState.projects.map((p) => (p.id === updated.id ? updated : p)));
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
    if (this.sourceMode === 'platform') {
      this.savingRepo = true;
      try {
        const updated = await api.updateProject(this.projectId, {
          managed_mode: true,
          repo_provider: 'managed',
          repo_auth_type: 'none',
          default_branch: this.defaultBranch.trim() || 'main',
        });
        appState.setProjects(appState.projects.map((p) => (p.id === updated.id ? updated : p)));
        appState.showToast('已保存为平台托管 Git 仓库', 'success');
        await this.load();
      } catch (err) {
        appState.showToast(err instanceof ApiClientError ? err.message : '保存仓库配置失败', 'danger');
      } finally {
        this.savingRepo = false;
      }
      return;
    }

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
        managed_mode: false,
        repo_provider: this.repoProvider,
        repositories: cleaned,
        default_branch: this.defaultBranch.trim() || 'main',
        repo_auth_type: this.repoAuthType,
      };
      if (this.repoAuthType !== 'none' && this.repoCredential.trim()) {
        payload['repo_credential'] = this.repoCredential.trim();
      }
      const updated = await api.updateProject(this.projectId, payload);
      appState.setProjects(appState.projects.map((p) => (p.id === updated.id ? updated : p)));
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
    if (this.envSource === 'org_secret' && !this.envSecretId) {
      appState.showToast('请先选择要引用的组织共享密钥', 'warning');
      return;
    }
    try {
      if (this.envSource === 'org_secret') {
        await api.upsertEnvVar(this.projectId, {
          key: this.envKey.trim(),
          secret_id: this.envSecretId,
          is_secret: true,
        });
      } else {
        await api.upsertEnvVar(this.projectId, {
          key: this.envKey.trim(),
          value: this.envValue,
          is_secret: this.envSecret,
        });
      }
      this.envKey = '';
      this.envValue = '';
      this.envSecretId = '';
      appState.showToast('环境变量已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存环境变量失败', 'danger');
    }
  }

  private async removeEnvVar(ev: ProjectEnvVar): Promise<void> {
    const ok = await appState.confirm({
      title: `删除环境变量「${ev.key}」？`,
      message: '删除后开发沙箱与后续部署将不再注入该变量。',
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.deleteEnvVar(this.projectId, ev.id);
      appState.showToast('已删除环境变量', 'info');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '删除环境变量失败', 'danger');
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
    if (!d) {
      return html`
        <pine-settings-layout heading="高级设置">
          <div class="card card-pad stack-sm">
            <div class="skeleton" style="height:20px;width:30%;"></div>
            <div class="skeleton" style="height:34px;width:60%;"></div>
            <div class="skeleton" style="height:84px;width:85%;"></div>
          </div>
        </pine-settings-layout>
      `;
    }
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const activeProvider = activeTarget?.provider ?? 'docker_local';
    const customEnvVars = (d.env_vars ?? []).filter((ev) => !INTERNAL_DEPLOY_KEYS.has(ev.key));
    const isHostedType = this.projectType === 'web' || this.projectType === 'backend';
    const currentSection: ResourceSection =
      !isHostedType && this.activeSection === 'deploy' ? 'basic' : this.activeSection;

    const navItems: PineSettingsNavItem[] = [
      { id: 'basic', label: '基本信息', icon: 'projects' },
      { id: 'repo', label: '代码仓库', icon: 'git' },
      ...(isHostedType ? [{ id: 'deploy', label: '部署目标', icon: 'rocket' as PineIconName }] : []),
      { id: 'storage', label: '存储与中间件', icon: 'database', badge: String((d.resources ?? []).length) },
      { id: 'env', label: '环境变量', icon: 'key', badge: String(customEnvVars.length) },
      { id: 'export', label: '项目导出', icon: 'download' },
    ];

    const projectTypeSeg: PineSegmentedOption[] = PROJECT_TYPE_OPTIONS.map((opt) => ({
      value: opt.value,
      label: opt.label,
    }));

    return html`
      <pine-settings-layout
        heading="高级设置"
        .navItems=${navItems}
        .activeId=${currentSection}
        @nav-change=${(e: CustomEvent<{ id: string }>) => {
          this.activeSection = e.detail.id as ResourceSection;
          if (this.activeSection === 'export') {
            void this.updateComplete.then(() => {
              const panel = this.renderRoot.querySelector<PineProjectExportPanel>('#project-export');
              void panel?.refresh();
            });
          }
        }}
      >
        ${currentSection === 'basic'
          ? html`
              <form class="card card-pad" @submit=${this.saveBasicConfig}>
                <div class="section-head">
                  <h2>项目基本信息</h2>
                </div>

                <pine-form-field label="项目名称" required width="md">
                  <input
                    class="input"
                    required
                    .value=${this.projectName}
                    @input=${(e: Event) => {
                      this.projectName = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>

                <pine-form-field label="项目类型" required>
                  <pine-segmented
                    ariaLabel="项目类型"
                    .options=${projectTypeSeg}
                    .value=${this.projectType}
                    @change=${(e: CustomEvent<{ value: string }>) => {
                      this.projectType = e.detail.value as ProjectType;
                    }}
                  ></pine-segmented>
                </pine-form-field>

                <pine-form-field label="项目描述" width="lg" flush>
                  <textarea
                    class="textarea"
                    rows="3"
                    placeholder="业务目标、核心功能或使用场景（选填）"
                    .value=${this.projectDesc}
                    @input=${(e: Event) => {
                      this.projectDesc = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </pine-form-field>

                <div class="form-actions">
                  <button type="submit" class="btn btn-primary" ?disabled=${this.savingBasic}>
                    ${this.savingBasic ? '保存中...' : '保存基本信息'}
                  </button>
                </div>
              </form>
            `
          : null}

        ${currentSection === 'repo'
          ? html`
              <form class="card card-pad" @submit=${this.saveRepoConfig}>
                <div class="section-head">
                  <h2>代码仓库</h2>
                  <span class="badge ${this.sourceMode === 'platform' ? 'st-ok' : 'st-info'}">
                    ${this.sourceMode === 'platform' ? '平台托管' : '外部仓库'}
                  </span>
                </div>

                <pine-form-field label="源码托管方式" flush>
                  <pine-option-group
                    ariaLabel="源码托管方式"
                    .options=${SOURCE_MODE_OPTIONS}
                    .value=${this.sourceMode}
                    @change=${(e: CustomEvent<{ value: string }>) => {
                      const next = e.detail.value as 'platform' | 'external';
                      if (this.sourceMode !== next) {
                        this.sourceMode = next;
                        this.branchLoadError = '';
                        if (next === 'platform' && !this.defaultBranch.trim()) {
                          this.defaultBranch = 'main';
                        }
                      }
                    }}
                  ></pine-option-group>
                </pine-form-field>

                ${this.sourceMode === 'platform'
                  ? html`
                      <pine-alert tone="info" compact style="margin-top:16px;">
                        平台托管仓库 · 标识 <code class="mono">${d.project.slug}</code> · 默认分支
                        <code class="mono">${this.defaultBranch || 'main'}</code>
                      </pine-alert>
                    `
                  : html`
                      <div class="repo-panel">
                        <pine-repo-provider-picker
                          .value=${this.repoProvider}
                          @provider-change=${(e: CustomEvent<{ value: RepoProvider }>) => {
                            this.repoProvider = e.detail.value;
                          }}
                        ></pine-repo-provider-picker>

                        <pine-repo-url-list
                          .items=${this.repoItems}
                          ?probing=${this.testingRepo}
                          ?required=${true}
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
                        ></pine-repo-url-list>

                        <pine-repo-auth-field
                          .authType=${this.repoAuthType}
                          .credential=${this.repoCredential}
                          ?hasExistingCredential=${Boolean(d.project.git_secret_id) &&
                            this.repoAuthType === d.project.repo_auth_type}
                          @auth-type-change=${(e: CustomEvent<{ authType: RepoAuthType }>) => {
                            this.repoAuthType = e.detail.authType;
                            this.repoCredential = '';
                            this.branchLoadError = '';
                          }}
                          @credential-change=${(e: CustomEvent<{ credential: string }>) => {
                            this.repoCredential = e.detail.credential;
                            this.branchLoadError = '';
                          }}
                        ></pine-repo-auth-field>

                        <div class="repo-divider"></div>

                        <pine-repo-branch-picker
                          .value=${this.defaultBranch}
                          .branches=${this.remoteBranches}
                          .detectedDefaultBranch=${this.detectedDefaultBranch}
                          ?loaded=${this.branchesLoaded}
                          ?loading=${this.fetchingBranches}
                          .error=${this.branchLoadError}
                          ?canFetch=${Boolean(this.repoItems[0]?.repo_url?.trim())}
                          @branch-change=${(e: CustomEvent<{ branch: string }>) => {
                            this.defaultBranch = e.detail.branch;
                          }}
                          @fetch-branches=${() => {
                            void this.fetchRepoBranches();
                          }}
                        ></pine-repo-branch-picker>
                      </div>
                    `}

                <div class="form-actions">
                  ${this.sourceMode === 'external'
                    ? html`
                        <button
                          type="button"
                          class="btn btn-outline"
                          ?disabled=${this.testingRepo}
                          @click=${() => void this.testRepoConnection()}
                        >
                          ${pineIcon('git', 14)} ${this.testingRepo ? '检测中...' : '测试仓库连接'}
                        </button>
                      `
                    : null}
                  <button type="submit" class="btn btn-primary" ?disabled=${this.savingRepo}>
                    ${this.savingRepo ? '保存中...' : '保存仓库配置'}
                  </button>
                </div>
              </form>
            `
          : null}

        ${currentSection === 'deploy' && isHostedType
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>部署目标</h2>
                  <span class="badge st-info">
                    ${activeProvider === 'docker_ssh' ? '远程 SSH 主机' : '本平台容器'}
                  </span>
                </div>

                <pine-form-field label="目标运行环境" flush>
                  <pine-option-group
                    ariaLabel="部署目标"
                    .options=${DEPLOY_TARGET_OPTIONS}
                    .value=${activeProvider}
                    @change=${(e: CustomEvent<{ value: string }>) => {
                      const next = e.detail.value as 'docker_local' | 'docker_ssh';
                      if (activeProvider !== next) void this.setDeployTarget(next);
                    }}
                  ></pine-option-group>
                </pine-form-field>

                <form class="ssh-panel" @submit=${this.saveDeployConfig}>
                  ${activeProvider === 'docker_ssh'
                    ? html`
                        <div class="row-between">
                          <span style="font-weight:600;font-size:13.5px;">远程 SSH 连接信息</span>
                          <span class="badge ${this.sshHost ? 'st-ok' : 'st-warn'}">
                            ${this.sshHost
                              ? `${this.sshUser || 'root'}@${this.sshHost}:${this.sshPort || '22'}`
                              : '未配置主机'}
                          </span>
                        </div>
                        <div class="grid-3">
                          <pine-form-field label="SSH 主机地址" required flush>
                            <input
                              class="input mono"
                              required
                              placeholder="8.153.98.134"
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
                              placeholder="22"
                              .value=${this.sshPort}
                              @input=${(e: Event) => {
                                this.sshPort = (e.target as HTMLInputElement).value;
                              }}
                            />
                          </pine-form-field>
                          <pine-form-field label="SSH 用户名" flush>
                            <input
                              class="input mono"
                              placeholder="root"
                              .value=${this.sshUser}
                              @input=${(e: Event) => {
                                this.sshUser = (e.target as HTMLInputElement).value;
                              }}
                            />
                          </pine-form-field>
                        </div>
                        <pine-form-field label="SSH 认证凭据" flush>
                          <span
                            slot="extra"
                            class="badge ${this.sshKeyConfigured ? 'st-ok' : 'st-warn'}"
                          >
                            ${this.sshKeyConfigured ? '已加密保存' : '未配置'}
                          </span>
                          <textarea
                            class="textarea mono"
                            rows="3"
                            placeholder="SSH 私钥或登录密码"
                            .value=${this.sshKey}
                            @input=${(e: Event) => {
                              this.sshKey = (e.target as HTMLTextAreaElement).value;
                            }}
                          ></textarea>
                        </pine-form-field>
                      `
                    : null}

                  <div class=${activeProvider === 'docker_ssh' ? 'notes-box' : ''}>
                    <pine-form-field label="部署说明（选填）" flush>
                      <textarea
                        class="textarea"
                        rows="3"
                        placeholder="发布偏好或注意事项..."
                        .value=${this.deployNotes}
                        @input=${(e: Event) => {
                          this.deployNotes = (e.target as HTMLTextAreaElement).value;
                        }}
                      ></textarea>
                    </pine-form-field>

                    ${this.sshTestResult
                      ? html`
                          <pine-alert
                            tone=${this.sshTestResult.ok ? 'success' : 'danger'}
                            compact
                            style="margin-top:12px;"
                          >
                            ${this.sshTestResult.msg}
                          </pine-alert>
                        `
                      : null}

                    <div class="form-actions">
                      ${activeProvider === 'docker_ssh'
                        ? html`
                            <button
                              type="button"
                              class="btn btn-outline"
                              ?disabled=${this.testingSSH}
                              @click=${this.testSSHConnection}
                            >
                              ${pineIcon('refresh', 14)} ${this.testingSSH ? '测试中...' : '测试 SSH 连接'}
                            </button>
                          `
                        : null}
                      <button type="submit" class="btn btn-primary" ?disabled=${this.savingDeploy}>
                        ${this.savingDeploy
                          ? '保存中...'
                          : activeProvider === 'docker_ssh'
                            ? '保存 SSH 与部署说明'
                            : '保存部署说明'}
                      </button>
                    </div>
                  </div>
                </form>
              </div>
            `
          : null}

        ${currentSection === 'storage'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <h2>存储资源与中间件</h2>
                  <button
                    type="button"
                    class="btn btn-primary btn-sm"
                    @click=${() => {
                      this.showResModal = true;
                    }}
                  >
                    ${pineIcon('plus', 13)} 添加存储资源
                  </button>
                </div>
                <div class="res-grid">
                  ${(d.resources ?? []).map((r) => {
                    const vis = this.resourceVisual(r.resource_type);
                    const isExt = r.provision_mode === 'external' || r.provision_mode === 'external_byo';
                    return html`
                      <div class="res-card">
                        <div class="row-between" style="margin-bottom:10px;">
                          <div class="tile tile-sm ${vis.tile}">${pineIcon(vis.icon, 15)}</div>
                          <span class="badge st-ok"><span class="dot"></span>${r.health || 'healthy'}</span>
                        </div>
                        <div style="font-weight:600;font-size:13.5px;">${r.name}</div>
                        <div class="row-gap" style="margin-top:4px;">
                          <span class="muted" style="font-size:12px;">${vis.label} · ${r.engine}</span>
                          <span class="badge ${isExt ? 'badge-neutral' : 'badge-primary'}">
                            ${isExt ? '外部接入' : '本平台资源'}
                          </span>
                        </div>
                        <div
                          class="mono muted"
                          style="font-size:11.5px;margin-top:8px;padding-top:8px;border-top:1px solid var(--pine-border-subtle);"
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
                    ${pineIcon('plus', 18)}
                    <span style="font-weight:600;font-size:13px;">添加存储资源</span>
                    <span style="font-size:11.5px;">PostgreSQL / Redis / MinIO</span>
                  </button>
                </div>
              </div>
            `
          : null}

        ${currentSection === 'env'
          ? html`
              <div class="card card-pad">
                <div class="section-head">
                  <div class="row-gap">
                    <h2>自定义环境变量与密钥</h2>
                    <pine-segmented
                      size="sm"
                      ariaLabel="环境变量来源"
                      .options=${[
                        { value: 'custom', label: '自定义值' },
                        { value: 'org_secret', label: '引用组织密钥' },
                      ]}
                      .value=${this.envSource}
                      @change=${(e: CustomEvent<{ value: string }>) => {
                        this.envSource = e.detail.value === 'org_secret' ? 'org_secret' : 'custom';
                      }}
                    ></pine-segmented>
                  </div>
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    @click=${() => {
                      this.showBulkModal = true;
                    }}
                  >
                    批量导入 .env
                  </button>
                </div>

                ${this.envSource === 'org_secret'
                  ? this.sharedOrgSecrets.length === 0
                    ? html`
                        <pine-alert tone="info" compact style="margin-bottom:14px;">
                          当前组织共享密钥池为空，请先前往
                          <button
                            type="button"
                            class="btn btn-ghost btn-sm"
                            style="padding:0 4px;height:auto;"
                            @click=${() => appState.navigate('/settings')}
                          >
                            平台设置 → 密钥库
                          </button>
                          添加共享密钥。
                        </pine-alert>
                      `
                    : html`
                        <form @submit=${this.saveEnvVar} class="env-add-row">
                          <select
                            class="select mono"
                            style="width:220px;"
                            .value=${this.envSecretId}
                            @change=${(e: Event) => {
                              const sid = (e.target as HTMLSelectElement).value;
                              this.envSecretId = sid;
                              const picked = this.sharedOrgSecrets.find((s) => s.id === sid);
                              if (picked && !this.envKey.trim()) {
                                this.envKey = picked.name;
                              }
                            }}
                          >
                            <option value="">选择组织共享密钥...</option>
                            ${this.sharedOrgSecrets.map(
                              (s) => html`<option value=${s.id}>${s.name}</option>`
                            )}
                          </select>
                          <input
                            class="input mono"
                            style="flex:1;min-width:180px;"
                            placeholder="注入项目时的变量名（如 NPM_TOKEN）"
                            .value=${this.envKey}
                            @input=${(e: Event) => {
                              this.envKey = (e.target as HTMLInputElement).value;
                            }}
                          />
                          <button class="btn btn-primary btn-sm" type="submit" ?disabled=${!this.envSecretId || !this.envKey.trim()}>
                            ${pineIcon('plus', 13)} 绑定密钥
                          </button>
                        </form>
                      `
                  : html`
                      <form @submit=${this.saveEnvVar} class="env-add-row">
                        <input
                          class="input mono"
                          style="width:200px;"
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
                        <pine-checkbox
                          label="敏感密文"
                          ?checked=${this.envSecret}
                          @change=${(e: CustomEvent<{ checked: boolean }>) => {
                            this.envSecret = e.detail.checked;
                          }}
                        ></pine-checkbox>
                        <button class="btn btn-primary btn-sm" type="submit">${pineIcon('plus', 13)} 保存</button>
                      </form>
                    `}

                <pine-data-table
                  borderless
                  ?empty=${customEnvVars.length === 0}
                  emptyIcon="key"
                  emptyTitle="暂无自定义环境变量"
                >
                  <table class="pine-table">
                    <thead>
                      <tr>
                        <th>变量名</th>
                        <th>值 / 来源</th>
                        <th>类型</th>
                        <th style="text-align:right;">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      ${customEnvVars.map(
                        (ev) => html`
                          <tr>
                            <td class="mono" style="font-weight:600;">${ev.key}</td>
                            <td class="mono muted">
                              ${ev.secret_id
                                ? ev.secret_name
                                  ? html`组织密钥库：<strong style="color:var(--pine-text);">${ev.secret_name}</strong>`
                                  : html`<span style="color:var(--pine-danger);">引用的组织密钥已删除</span>`
                                : ev.is_secret
                                  ? '已加密保存（同名覆盖可更新）'
                                  : ev.value}
                            </td>
                            <td>
                              ${ev.secret_id
                                ? html`<span class="badge st-ai">组织密钥</span>`
                                : html`
                                    <span class="badge ${ev.is_secret ? 'st-warn' : 'st-neutral'}">
                                      ${ev.is_secret ? '项目密文' : '明文'}
                                    </span>
                                  `}
                            </td>
                            <td style="text-align:right;">
                              <button
                                type="button"
                                class="btn btn-ghost btn-sm"
                                @click=${() => this.removeEnvVar(ev)}
                              >
                                删除
                              </button>
                            </td>
                          </tr>
                        `
                      )}
                    </tbody>
                  </table>
                </pine-data-table>
              </div>
            `
          : null}

        ${currentSection === 'export'
          ? html`
              <pine-project-export-panel
                id="project-export"
                .projectId=${this.projectId}
              ></pine-project-export-panel>
            `
          : null}

        <div slot="overlays">
          <pine-modal
            ?open=${this.showResModal}
            heading="添加存储资源"
            size="sm"
            @close=${() => {
              this.showResModal = false;
            }}
          >
            <form id="add-res-form" @submit=${this.addResource}>
              <pine-form-field label="资源类型">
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
              </pine-form-field>

              <pine-form-field label="实例名称" required>
                <input
                  class="input"
                  required
                  placeholder="如 主业务库 / 会话缓存"
                  .value=${this.resName}
                  @input=${(e: Event) => {
                    this.resName = (e.target as HTMLInputElement).value;
                  }}
                />
              </pine-form-field>

              <pine-form-field label="资源来源" ?flush=${this.resProvisionMode === 'platform'}>
                <pine-segmented
                  ariaLabel="资源来源"
                  .options=${PROVISION_MODE_OPTIONS}
                  .value=${this.resProvisionMode}
                  @change=${(e: CustomEvent<{ value: string }>) => {
                    this.resProvisionMode = e.detail.value as 'platform' | 'external';
                  }}
                ></pine-segmented>
              </pine-form-field>

              ${this.resProvisionMode === 'external'
                ? html`
                    <pine-form-field label="外部连接串" required flush>
                      <input
                        class="input mono"
                        type="password"
                        placeholder="postgres://user:pass@host:5432/db"
                        .value=${this.resExternalUrl}
                        @input=${(e: Event) => {
                          this.resExternalUrl = (e.target as HTMLInputElement).value;
                        }}
                      />
                    </pine-form-field>
                  `
                : null}
            </form>
            <button
              slot="footer"
              type="button"
              class="btn btn-outline"
              @click=${() => {
                this.showResModal = false;
              }}
            >
              取消
            </button>
            <button slot="footer" type="submit" form="add-res-form" class="btn btn-primary">
              确认添加
            </button>
          </pine-modal>

          <pine-modal
            ?open=${this.showBulkModal}
            heading="批量导入 .env"
            size="md"
            @close=${() => {
              this.showBulkModal = false;
            }}
          >
            <form id="bulk-env-form" @submit=${this.importBulkEnv}>
              <pine-form-field label="KEY=VALUE（每行一条）" flush>
                <textarea
                  class="textarea mono"
                  rows="6"
                  placeholder="API_BASE_URL=https://api.example.com&#10;JWT_SECRET=your_secret"
                  .value=${this.bulkEnvText}
                  @input=${(e: Event) => {
                    this.bulkEnvText = (e.target as HTMLTextAreaElement).value;
                  }}
                ></textarea>
              </pine-form-field>
            </form>
            <button
              slot="footer"
              type="button"
              class="btn btn-outline"
              @click=${() => {
                this.showBulkModal = false;
              }}
            >
              取消
            </button>
            <button slot="footer" type="submit" form="bulk-env-form" class="btn btn-primary">
              确认导入
            </button>
          </pine-modal>
        </div>
      </pine-settings-layout>
    `;
  }
}
