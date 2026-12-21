import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, ApiClientError, deriveMountPath, type ProjectDetail, type ProjectRepository } from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';

const INTERNAL_DEPLOY_KEYS = new Set([
  'DEPLOY_SSH_HOST',
  'DEPLOY_SSH_PORT',
  'DEPLOY_SSH_USER',
  'DEPLOY_SSH_KEY',
  'DEPLOY_NOTES',
]);

/**
 * 项目三大核心资源统一配置视图：
 * 1. 代码仓库（地址、分支、凭据与连通性测试）
 * 2. 部署目标（本平台 Docker / 远程 SSH 主机信息与 AI 辅助部署说明）
 * 3. 存储资源与自定义环境变量（PostgreSQL / Redis / MinIO + 运行期密钥）
 */
@customElement('mx-resources-view')
export class MxResourcesView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;

  // ① 代码仓库表单状态
  @state() private repoProvider = 'gitea';
  @state() private repoItems: ProjectRepository[] = [];
  @state() private defaultBranch = 'main';
  @state() private repoAuthType: 'none' | 'token' | 'ssh' = 'none';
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
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .section-num {
        width: 24px;
        height: 24px;
        border-radius: 50%;
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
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
        border-radius: var(--mx-radius-md);
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
      }
      .notes-box {
        margin-top: 14px;
        padding-top: 14px;
        border-top: 1px solid var(--mx-line-soft);
      }
      .res-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
      }
      .res-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        border: 1px solid var(--mx-line);
        background: var(--mx-surface);
      }
      .res-add-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        border: 1.5px dashed var(--mx-line-strong);
        background: transparent;
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        gap: 8px;
        color: var(--mx-text-muted);
        cursor: pointer;
        min-height: 118px;
        transition: border-color 0.14s ease, color 0.14s ease, background 0.14s ease;
      }
      .res-add-card:hover {
        border-color: var(--mx-primary);
        color: var(--mx-primary);
        background: var(--mx-primary-soft);
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: rgba(15, 23, 42, 0.45);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 480px;
        max-width: 100%;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-xl);
        box-shadow: var(--mx-shadow-lg);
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
    `,
  ];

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
      this.repoProvider = !p.repo_provider || p.repo_provider === 'generic' ? 'gitea' : p.repo_provider;
      this.repoItems =
        (p.repositories ?? []).length > 0
          ? p.repositories.map((r) => ({ ...r }))
          : [{ repo_url: '', mount_path: '', is_primary: true }];
      this.defaultBranch = p.default_branch || 'main';
      this.repoAuthType =
        p.repo_auth_type === 'token' || p.repo_auth_type === 'ssh' ? p.repo_auth_type : 'none';
      this.repoCredential = '';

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

  private async testRepoConnection(targetUrl?: string): Promise<void> {
    const url = (targetUrl ?? this.repoItems[0]?.repo_url ?? '').trim();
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
    this.savingRepo = true;
    try {
      const payload: Record<string, unknown> = {
        repo_provider: this.repoProvider,
        repositories: cleaned,
        default_branch: this.defaultBranch.trim() || 'main',
        repo_auth_type: this.repoAuthType,
      };
      if (this.repoCredential.trim()) {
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

  private resourceVisual(type: string): { tile: string; icon: MxIconName; label: string } {
    if (type === 'database') return { tile: 'tile-indigo', icon: 'database', label: '关系数据库' };
    if (type === 'cache') return { tile: 'tile-rose', icon: 'zap', label: '内存缓存' };
    return { tile: 'tile-sky', icon: 'hard-drive', label: '对象存储' };
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载配置...</div>`;
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const activeProvider = activeTarget?.provider ?? 'docker_local';
    const customEnvVars = (d.env_vars ?? []).filter((ev) => !INTERNAL_DEPLOY_KEYS.has(ev.key));

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">配置</h1>
          <p class="page-subtitle">
            集中维护项目的三大核心资源（代码仓库、部署目标、存储与环境变量）；预览由本地 Docker 自动提供，具体构建与部署由 AI 自行处理
          </p>
        </div>
      </div>

      <!-- ① 代码仓库资源 -->
      <form class="card card-pad" style="margin-bottom:20px;" @submit=${this.saveRepoConfig}>
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">1</span>
            <h2>代码仓库</h2>
          </div>
          <div style="display:flex;gap:8px;align-items:center;">
            <button
              type="button"
              class="btn btn-secondary btn-sm"
              ?disabled=${this.testingRepo}
              @click=${() => void this.testRepoConnection()}
            >
              ${mxIcon('git', 13)} ${this.testingRepo ? '检测中...' : '测试仓库连接'}
            </button>
            <button type="submit" class="btn btn-primary btn-sm" ?disabled=${this.savingRepo}>
              ${this.savingRepo ? '保存中...' : '保存仓库配置'}
            </button>
          </div>
        </div>

        <div class="field">
          <label class="field-label">代码托管平台</label>
          <div class="grid-4" style="gap:10px;">
            ${(
              [
                { id: 'github', label: 'GitHub' },
                { id: 'gitlab', label: 'GitLab' },
                { id: 'gitee', label: 'Gitee' },
                { id: 'gitea', label: 'Gitea' },
              ] as const
            ).map(
              (gp) => html`
                <div
                  class="select-card ${this.repoProvider === gp.id ? 'selected' : ''}"
                  style="text-align:center;padding:12px;"
                  @click=${() => {
                    this.repoProvider = gp.id;
                  }}
                >
                  ${this.repoProvider === gp.id
                    ? html`<span class="check-mark">${mxIcon('check', 12)}</span>`
                    : null}
                  <div
                    style="display:flex;justify-content:center;margin-bottom:6px;color:${gp.id === 'github'
                      ? this.repoProvider === 'github'
                        ? '#4f46e5'
                        : '#18181b'
                      : 'var(--mx-text-secondary)'};"
                  >
                    ${mxIcon(
                      gp.id === 'github'
                        ? 'brand-github'
                        : gp.id === 'gitlab'
                          ? 'brand-gitlab'
                          : gp.id === 'gitee'
                            ? 'brand-gitee'
                            : 'server',
                      20
                    )}
                  </div>
                  <div style="font-size:13px;font-weight:500;">${gp.label}</div>
                </div>
              `
            )}
          </div>
        </div>

        <div class="field">
          <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:8px;">
            <label class="field-label" style="margin:0;">Git 仓库地址 *（支持多仓库，共享默认分支与认证凭据）</label>
            <button
              type="button"
              class="btn btn-outline btn-sm"
              @click=${() => {
                this.repoItems = [...this.repoItems, { repo_url: '', mount_path: '', is_primary: false }];
              }}
            >
              ${mxIcon('plus', 12)} 添加仓库
            </button>
          </div>
          <div style="display:flex;flex-direction:column;gap:8px;">
            ${this.repoItems.map(
              (item, idx) => html`
                <div style="display:grid;grid-template-columns:minmax(0,1fr) auto auto;gap:8px;align-items:center;">
                  <input
                    class="input mono"
                    required
                    placeholder="https://github.com/org/repo.git"
                    .value=${item.repo_url}
                    @input=${(e: Event) => {
                      const val = (e.target as HTMLInputElement).value;
                      const next = [...this.repoItems];
                      next[idx] = {
                        ...item,
                        repo_url: val,
                        mount_path: deriveMountPath(val),
                      };
                      this.repoItems = next;
                    }}
                  />
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${this.testingRepo}
                    @click=${() => void this.testRepoConnection(item.repo_url)}
                  >
                    探测
                  </button>
                  ${this.repoItems.length > 1
                    ? html`
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          @click=${() => {
                            this.repoItems = this.repoItems.filter((_, i) => i !== idx);
                          }}
                        >
                          移除
                        </button>
                      `
                    : html`<span class="badge badge-primary">主仓库</span>`}
                </div>
              `
            )}
          </div>
        </div>

        <div class="grid-3">
          <div class="field">
            <label class="field-label">默认分支</label>
            <input
              class="input mono"
              placeholder="main"
              .value=${this.defaultBranch}
              @input=${(e: Event) => {
                this.defaultBranch = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
        </div>

        <div class="field" style="margin-bottom:${this.repoAuthType === 'none' ? '0' : '12px'};">
          <label class="field-label">访问认证</label>
          <div class="grid-3" style="gap:10px;">
            ${(
              [
                { id: 'none', title: '公开仓库', desc: '无需令牌，直接拉取' },
                { id: 'token', title: 'Access Token', desc: '私有 HTTPS 仓库推荐' },
                { id: 'ssh', title: 'SSH Key', desc: '适用于 git@ 地址' },
              ] as const
            ).map(
              (a) => html`
                <div
                  class="select-card ${this.repoAuthType === a.id ? 'selected' : ''}"
                  style="padding:12px;"
                  @click=${() => {
                    this.repoAuthType = a.id;
                  }}
                >
                  ${this.repoAuthType === a.id
                    ? html`<span class="check-mark">${mxIcon('check', 12)}</span>`
                    : null}
                  <div style="font-weight:600;font-size:13px;">${a.title}</div>
                  <div class="muted" style="font-size:11.5px;margin-top:2px;">${a.desc}</div>
                </div>
              `
            )}
          </div>
        </div>

        ${this.repoAuthType !== 'none'
          ? html`
              <div class="field" style="margin-bottom:0;">
                <label class="field-label">
                  ${this.repoAuthType === 'token' ? '更新 Access Token' : '更新 SSH Key'}
                  <span class="muted" style="font-weight:400;margin-left:6px;">（留空保持原有凭据不变）</span>
                </label>
                <input
                  class="input mono"
                  type="password"
                  placeholder=${this.repoAuthType === 'token'
                    ? '输入新的 Personal Access Token 以覆盖'
                    : '输入新的 SSH 私钥以覆盖'}
                  .value=${this.repoCredential}
                  @input=${(e: Event) => {
                    this.repoCredential = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
            `
          : null}
      </form>

      <!-- ② 部署目标资源 -->
      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">2</span>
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
                icon: 'box' as MxIconName,
                badge: '使用本平台资源',
                title: 'Docker 本地容器',
                desc: '由本平台本地 Docker 或静态托管直接运行，预览与发布一体化。',
              },
              {
                id: 'docker_ssh' as const,
                tile: 'tile-indigo',
                icon: 'server' as MxIconName,
                badge: '外部自有服务器',
                title: '远程服务器 SSH',
                desc: '通过 SSH 连接您的 Linux 主机，由 AI 按部署说明构建并启动容器。',
              },
            ] as const
          ).map(
            (item) => html`
              <div
                class="select-card ${activeProvider === item.id ? 'selected' : ''}"
                @click=${() => {
                  if (activeProvider !== item.id) void this.setDeployTarget(item.id);
                }}
              >
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div style="display:flex;align-items:center;gap:8px;">
                    <div class="tile ${item.tile}">${mxIcon(item.icon, 16)}</div>
                    <span class="badge ${item.id === 'docker_ssh' ? 'badge-neutral' : 'badge-primary'}">
                      ${item.badge}
                    </span>
                  </div>
                  ${activeProvider === item.id
                    ? html`<span style="color:var(--mx-primary);">${mxIcon('check', 18)}</span>`
                    : null}
                </div>
                <div style="font-weight:600;font-size:13.5px;margin-bottom:4px;">${item.title}</div>
                <div class="muted" style="font-size:12px;line-height:1.5;">${item.desc}</div>
              </div>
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
                    SSH 认证凭据（私钥 PEM 或登录密码）
                    ${this.sshKeyConfigured
                      ? html`<span class="badge st-ok" style="margin-left:6px;">已加密保存</span>`
                      : html`<span class="badge st-warn" style="margin-left:6px;">未配置</span>`}
                  </label>
                  <textarea
                    class="textarea mono"
                    style="min-height:86px;"
                    placeholder=${this.sshKeyConfigured
                      ? '已保存 SSH 凭据；留空将保持原有凭据不变，填写新私钥或密码则覆盖'
                      : '粘贴 -----BEGIN OPENSSH PRIVATE KEY----- 私钥或输入 SSH 登录密码'}
                    .value=${this.sshKey}
                    @input=${(e: Event) => {
                      this.sshKey = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
              `
            : html`
                <div style="font-size:13px;color:var(--mx-text-muted);margin-bottom:4px;">
                  当前使用本平台 Docker 本地部署；需求预览直接在本地隔离容器中运行，无需额外配置运行环境。
                </div>
              `}

          <div class="notes-box">
            <div class="field" style="margin-bottom:12px;">
              <label class="field-label">部署说明（选填，AI 自动参考）</label>
              <textarea
                class="textarea"
                style="min-height:84px;"
                placeholder="用自然语言补充你的发布偏好即可（如访问域名、特殊注意事项等），端口分配与发布流程将由 AI 自主处理..."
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
                      <span style="color:${this.sshTestResult.ok ? 'var(--mx-ok)' : 'var(--mx-danger)'};">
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
                        ${mxIcon('refresh', 13)} ${this.testingSSH ? '测试中...' : '测试 SSH 连接'}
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

      <!-- ③ 存储与环境变量资源 -->
      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <div class="section-title-wrap">
            <span class="section-num">3</span>
            <h2>存储资源与中间件</h2>
          </div>
          <span class="muted" style="font-size:12px;">支持使用本平台资源或接入外部实例，AI 自动注入对应连接串</span>
        </div>
        <div class="res-grid">
          ${(d.resources ?? []).map((r) => {
            const vis = this.resourceVisual(r.resource_type);
            return html`
              <div class="res-card">
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div class="tile ${vis.tile}">${mxIcon(vis.icon, 16)}</div>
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
                  style="font-size:11.5px;margin-top:8px;padding-top:8px;border-top:1px solid var(--mx-line-soft);"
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
            ${mxIcon('plus', 20)}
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
          <button class="btn btn-primary btn-sm" type="submit">${mxIcon('plus', 13)} 保存</button>
        </form>

        <div class="table-wrap">
          <table class="mx-table">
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
                        暂无自定义环境变量（SSH 与部署说明已在上方「部署目标」集中管理）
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
                  <label class="field-label">粘贴 KEY=VALUE 格式（每行一条）</label>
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
