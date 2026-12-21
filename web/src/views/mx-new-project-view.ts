import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  deriveMountPath,
  type ProjectTemplate,
  type StylePreset,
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
import '../components/mx-ai-process-bar';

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
  @state() private stylePresets: StylePreset[] = [];
  @state() private selectedStylePreset = 'enterprise_clean';
  @state() private selectedBrandColor = '#2563EB';
  @state() private selectedTemplate = 'crm';
  @state() private managedDesc = '';
  @state() private detectingAI = false;
  @state() private detectedSummary = '';
  @state() private step: 1 | 2 | 3 = 1;

  // Step 1: 代码仓库（支持单项目多仓库，共享默认分支与认证凭据）
  @state() private repoProvider: 'github' | 'gitlab' | 'gitee' | 'gitea' = 'github';
  @state() private repoItems: Array<{ repo_url: string }> = [{ repo_url: '' }];
  @state() private repoAuth: 'public' | 'token' | 'ssh' = 'public';
  @state() private repoCredential = '';
  @state() private showCred = false;
  @state() private customName = '';
  @state() private defaultBranch = 'main';
  @state() private probing = false;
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

  override connectedCallback(): void {
    super.connectedCallback();
    void this.loadTemplates();
  }

  private async loadTemplates(): Promise<void> {
    try {
      const [tpls, presets] = await Promise.all([
        api.listProjectTemplates(),
        api.listStylePresets(),
      ]);
      this.templates = tpls;
      this.stylePresets = presets;
    } catch {
      // 忽略静默加载失败
    }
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
      const created = await api.createProject({
        name,
        description: this.managedDesc.trim(),
        managed_mode: true,
        template_id: this.selectedTemplate,
        tech_stack: tpl?.tech_stack ?? ['HTML5', 'TypeScript'],
        app_port: tpl?.app_port ?? 8080,
        health_path: tpl?.health_path ?? '/',
        deploy_provider: 'docker_local',
        style_preset_id: this.selectedStylePreset,
        style_brand_color: this.selectedBrandColor,
      });
      appState.projects = [...appState.projects, created];
      appState.showToast(`全托管项目「${created.name}」已创建，可直接提交需求`, 'success');
      appState.navigate(`/projects/${created.id}/overview`);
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
        branch: this.defaultBranch.trim() || 'main',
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
        color: #ffffff;
      }
      .step-btn.current .step-num {
        background: var(--mx-primary);
        border-color: var(--mx-primary);
        color: #ffffff;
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
        background: #a7f3d0;
      }
      .storage-row {
        border: 1px solid var(--mx-border);
        border-radius: 12px;
        padding: 16px;
        background: var(--mx-surface);
        transition: border-color 150ms ease, box-shadow 150ms ease;
      }
      .storage-row.enabled {
        border-color: #c7d2fe;
        box-shadow: 0 1px 3px rgba(79, 70, 229, 0.08);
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
        color: #4338ca;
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
        max-width: 1120px;
        margin: 0 auto;
        padding: 12px 32px;
        display: flex;
        align-items: center;
        gap: 10px;
      }
      @media (max-width: 900px) {
        .bottom-bar {
          left: 0;
        }
      }
    `,
  ];

  private derivedName(): string {
    if (this.customName.trim()) return this.customName.trim();
    const firstUrl = this.repoItems[0]?.repo_url.trim() ?? '';
    if (!firstUrl) return '';
    return deriveMountPath(firstUrl);
  }

  private async testRepo(targetUrl?: string): Promise<void> {
    const url = (targetUrl ?? this.repoItems[0]?.repo_url ?? '').trim();
    if (!url) {
      appState.showToast('请先输入 Git 仓库地址', 'warning');
      return;
    }
    this.probing = true;
    try {
      const res = await api.testRepo(
        url,
        this.repoAuth,
        this.repoAuth !== 'public' ? this.repoCredential.trim() : undefined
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
      if (res.connected && res.default_branch) {
        this.defaultBranch = res.default_branch;
      }
      appState.showToast(this.repoStatus.msg, res.connected ? 'success' : 'warning');
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : '仓库探测失败';
      this.repoStatus = { tested: true, ok: false, msg };
      appState.showToast(msg, 'danger');
    } finally {
      this.probing = false;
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
    if (this.deployProvider === 'docker_ssh' && !this.sshHost.trim()) {
      this.step = 2;
      appState.showToast('选择外部 SSH 部署时请填写目标服务器地址', 'warning');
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
        repo_provider: this.repoProvider,
        repositories: validRepos,
        repo_auth_type: this.repoAuth,
        repo_credential: this.repoAuth !== 'public' ? this.repoCredential.trim() : undefined,
        default_branch: this.defaultBranch,
        tech_stack: this.repoStatus.techStack,
        install_cmd: this.repoStatus.installCmd,
        build_cmd: this.repoStatus.buildCmd,
        test_cmd: this.repoStatus.testCmd,
        start_cmd: this.repoStatus.startCmd,
        app_port: this.repoStatus.appPort,
        health_path: this.repoStatus.healthPath,
        deploy_provider: this.deployProvider,
        deploy_config:
          this.deployProvider === 'docker_ssh'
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
    subtitle: string,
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
              <div class="muted" style="font-size:12px;margin-top:2px;">${subtitle}</div>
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
                        <span>无需手填连接串 — 平台将在预览与部署时自动创建隔离实例并注入 <code class="mono">${envKey}</code></span>
                      </div>
                    `
                  : html`
                      <input
                        class="input mono"
                        type="password"
                        placeholder="输入外部连接地址（如 postgres://user:pass@host:5432/db），AES-256-GCM 加密存储"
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
          <p class="page-subtitle">只需提供代码仓库、部署方式与存储选择（均支持一键使用本平台资源），构建与测试全部交由 AI 自动托管</p>
        </div>
      </div>

      <div style="margin-bottom:20px;">
        <div class="seg">
          <button
            type="button"
            class="${this.createMode === 'managed' ? 'active' : ''}"
            @click=${() => (this.createMode = 'managed')}
          >
            ${mxIcon('sparkles', 14)} 零配置从 0 全托管创建（推荐）
          </button>
          <button
            type="button"
            class="${this.createMode === 'external' ? 'active' : ''}"
            @click=${() => (this.createMode = 'external')}
          >
            ${mxIcon('git', 14)} 接入外部 Git 仓库（支持 AI 自动探测）
          </button>
        </div>
      </div>

      ${this.createMode === 'managed'
        ? html`
            <section class="card" style="padding:24px;max-width:860px;">
              <h2 style="margin:0 0 6px;font-size:17px;">零配置从 0 创建全托管应用</h2>
              <p class="muted" style="margin:0 0 18px;font-size:13px;">
                无需配置 Git、端口或 Dockerfile，平台自动初始化托管仓库与运行环境，创建后即可直接对话提需求。
              </p>
              <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(200px,1fr));gap:10px;margin-bottom:16px;">
                ${this.templates.map(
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
              ${this.stylePresets.length > 0
                ? html`
                    <div class="field" style="margin-bottom:18px;">
                      <label class="field-label">选择企业级产品风格（确保后续所有页面风格统一）</label>
                      <div style="display:grid;grid-template-columns:repeat(auto-fit,minmax(210px,1fr));gap:10px;margin-top:6px;">
                        ${this.stylePresets.map(
                          (sp) => html`
                            <button
                              type="button"
                              class="card"
                              style="text-align:left;padding:12px 14px;cursor:pointer;border:1.5px solid ${this.selectedStylePreset === sp.id
                                ? 'var(--mx-primary)'
                                : 'var(--mx-border)'};"
                              @click=${() => {
                                this.selectedStylePreset = sp.id;
                                this.selectedBrandColor = sp.default_color;
                              }}
                            >
                              <div style="display:flex;align-items:center;gap:8px;margin-bottom:4px;">
                                <span
                                  style="width:12px;height:12px;border-radius:9999px;background:${sp.default_color};display:inline-block;flex-shrink:0;"
                                ></span>
                                <span style="font-weight:600;font-size:13.5px;">${sp.name}</span>
                              </div>
                              <div class="muted" style="font-size:12px;line-height:1.5;">${sp.tagline}</div>
                            </button>
                          `
                        )}
                      </div>
                    </div>
                  `
                : null}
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
                  <div style="margin-bottom:14px;">
                    <mx-ai-process-bar
                      active
                      compact
                      title="AI 正在克隆并自动探测外部仓库"
                      .steps=${[
                        { label: '拉取仓库目录结构', status: 'done' },
                        { label: '识别技术栈与构建命令', status: 'active' },
                        { label: '自动填充运行配置', status: 'pending' },
                      ]}
                      detail="无需手动配置端口与构建脚本，AI 正在自动分析..."
                    ></mx-ai-process-bar>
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
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-zinc">${mxIcon('git', 16)}</span>
                      <div>
                        <h2 class="section-title">代码仓库</h2>
                        <div style="font-size:12px;color:var(--mx-text-muted);">
                          AI 将克隆此仓库并自动识别技术栈、构建命令、测试门禁与编码规范。
                        </div>
                      </div>
                    </div>
                  </div>
                  <div class="card-body">
                    <div class="field">
                      <span class="label">代码托管平台</span>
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
                        <label class="label" style="margin:0;">Git 仓库地址 *</label>
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          @click=${() => {
                            this.repoItems = [...this.repoItems, { repo_url: '' }];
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
                                placeholder=${idx === 0 ? 'https://github.com/acme/shop-web.git（主仓库）' : 'https://github.com/acme/shop-api.git'}
                                .value=${item.repo_url}
                                @input=${(e: Event) => {
                                  const val = (e.target as HTMLInputElement).value;
                                  const next = [...this.repoItems];
                                  next[idx] = { repo_url: val };
                                  this.repoItems = next;
                                }}
                              />
                              <button
                                type="button"
                                class="btn btn-outline btn-sm"
                                ?disabled=${this.probing}
                                @click=${() => void this.testRepo(item.repo_url)}
                              >
                                ${mxIcon('refresh', 13)} 探测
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
                      ${this.repoStatus.tested
                        ? html`
                            <div
                              class="hint"
                              style="color:${this.repoStatus.ok ? 'var(--mx-success)' : 'var(--mx-danger)'};"
                            >
                              ${this.repoStatus.ok ? '✓' : '✕'} ${this.repoStatus.msg}
                            </div>
                          `
                        : html`<div class="hint">支持添加一个或多个 Git 仓库，同一项目下所有仓库共享默认分支与访问认证。</div>`}
                    </div>

                    <div class="field">
                      <span class="label">访问认证</span>
                      <div class="grid-3" style="gap:10px;">
                        ${(
                          [
                            { id: 'public', title: '公开仓库', desc: '无需令牌，直接拉取' },
                            { id: 'token', title: 'Access Token', desc: '私有 HTTPS 仓库推荐' },
                            { id: 'ssh', title: 'SSH Key', desc: '适用于 git@ 地址' },
                          ] as const
                        ).map(
                          (a) => html`
                            <div
                              class="select-card ${this.repoAuth === a.id ? 'selected' : ''}"
                              style="padding:12px;"
                              @click=${() => {
                                this.repoAuth = a.id;
                              }}
                            >
                              <div style="font-weight:600;font-size:13px;">${a.title}</div>
                              <div style="font-size:11.5px;color:var(--mx-text-muted);margin-top:2px;">${a.desc}</div>
                            </div>
                          `
                        )}
                      </div>
                    </div>

                    ${this.repoAuth !== 'public'
                      ? html`
                          <div class="field">
                            <label class="label">${this.repoAuth === 'token' ? 'Access Token' : 'SSH 私钥'}</label>
                            <div style="display:flex;gap:8px;">
                              <input
                                class="input mono"
                                type=${this.showCred ? 'text' : 'password'}
                                placeholder=${this.repoAuth === 'token'
                                  ? 'ghp_...（AES-256-GCM 加密存储）'
                                  : '粘贴部署私钥内容...'}
                                .value=${this.repoCredential}
                                @input=${(e: Event) => {
                                  this.repoCredential = (e.target as HTMLInputElement).value;
                                }}
                              />
                              <button
                                type="button"
                                class="btn btn-outline"
                                @click=${() => {
                                  this.showCred = !this.showCred;
                                }}
                              >
                                ${mxIcon('eye', 14)}
                              </button>
                            </div>
                          </div>
                        `
                      : null}

                    <div class="field" style="margin-bottom:0;">
                      <label class="label">
                        <span>项目名称（可选）</span>
                        <span class="muted" style="font-weight:400;font-size:12px;">留空将自动使用仓库名</span>
                      </label>
                      <input
                        class="input"
                        placeholder=${resolvedName || '留空自动从仓库地址推导'}
                        .value=${this.customName}
                        @input=${(e: Event) => {
                          this.customName = (e.target as HTMLInputElement).value;
                        }}
                      />
                    </div>
                  </div>
                </section>
              `
            : null}

          <!-- Step 2: 部署平台 -->
          ${this.step === 2
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-emerald">${mxIcon('rocket', 16)}</span>
                      <div>
                        <h2 class="section-title">部署平台</h2>
                        <div style="font-size:12px;color:var(--mx-text-muted);">
                          推荐使用本平台内置算力一键托管，也可指向自有远程服务器。
                        </div>
                      </div>
                    </div>
                  </div>
                  <div class="card-body">
                    <div class="grid-2" style="gap:12px;">
                      ${(
                        [
                          {
                            id: 'docker_local' as const,
                            tile: 'tile-sky',
                            icon: 'box' as const,
                            badge: '使用本平台资源',
                            title: '本平台 Docker 容器',
                            desc: '直接使用本平台托管静态产物或 Docker 引擎构建运行独立应用容器。',
                          },
                          {
                            id: 'docker_ssh' as const,
                            tile: 'tile-indigo',
                            icon: 'server' as const,
                            badge: '外部自有服务器',
                            title: '远程服务器 SSH',
                            desc: '通过加密 SSH 将容器镜像发布至您指定的 Linux 主机。',
                          },
                        ] as const
                      ).map(
                        (dp) => html`
                          <div
                            class="select-card ${this.deployProvider === dp.id ? 'selected' : ''}"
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
                            <div style="font-weight:600;font-size:13.5px;margin-bottom:4px;">${dp.title}</div>
                            <div class="muted" style="font-size:12px;line-height:1.5;">${dp.desc}</div>
                          </div>
                        `
                      )}
                    </div>

                    ${this.deployProvider === 'docker_ssh'
                      ? html`
                          <div
                            style="margin-top:18px;padding:16px;border-radius:10px;background:var(--mx-surface-subtle);border:1px solid var(--mx-border);"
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
                              <label class="label">SSH 私钥 / 凭证（AES-256-GCM 加密）</label>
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
                      : html`
                          <div class="platform-chip" style="margin-top:16px;">
                            ${mxIcon('check', 14)}
                            <span>已启用本平台托管部署：构建镜像、端口映射与 Preview 预览均由平台自动完成，无需额外配置。</span>
                          </div>
                        `}
                  </div>
                </section>
              `
            : null}

          <!-- Step 3: 存储资源 -->
          ${this.step === 3
            ? html`
                <section class="card" style="margin-top:20px;">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:12px;">
                      <span class="tile tile-indigo">${mxIcon('database', 16)}</span>
                      <div>
                        <h2 class="section-title">存储与中间件资源</h2>
                        <div style="font-size:12px;color:var(--mx-text-muted);">
                          按需开启数据库、缓存或对象存储，默认使用本平台资源自动创建并注入环境变量。
                        </div>
                      </div>
                    </div>
                  </div>
                  <div class="card-body" style="display:flex;flex-direction:column;gap:12px;">
                    ${this.renderStorageCard(
                      'PostgreSQL 17 关系数据库',
                      '用于持久化业务数据，平台自动创建独立库并支持 AI 执行迁移',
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
                      '用于会话、队列与高频缓存，平台自动拉起独立 Sidecar 实例',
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
                      '用于文件上传、图片与静态产物存储，兼容标准 S3 协议',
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
              <span class="mono">${this.defaultBranch}</span>
            </div>
            <div class="ai-kv">
              <span class="muted">部署目标</span>
              <span class="badge ${this.deployProvider === 'docker_ssh' ? 'badge-neutral' : 'badge-primary'}">
                ${this.deployProvider === 'docker_local' ? '平台 Docker' : '远程 SSH'}
              </span>
            </div>
            <div class="ai-kv">
              <span class="muted">已选存储</span>
              <span class="tnum">${enabledStorageCount} 项</span>
            </div>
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
          </div>

          <div class="card card-pad" style="background:var(--mx-surface-subtle);">
            <div style="font-size:13px;font-weight:600;margin-bottom:6px;">为什么无需填写构建命令？</div>
            <p style="margin:0;font-size:12px;color:var(--mx-text-muted);line-height:1.65;">
              创建后，平台仅维护项目所需配置；构建、测试与具体部署操作均由 AI Agent 根据仓库与配置自动完成。
            </p>
          </div>
        </aside>
      </div>

      <div class="bottom-bar">
        <div class="bottom-inner">
          <div style="flex:1;display:flex;align-items:center;gap:10px;font-size:12.5px;color:var(--mx-text-muted);">
            <span class="tnum">第 ${this.step} 步，共 3 步</span>
            <div style="width:120px;height:4px;border-radius:9999px;background:var(--mx-surface-muted);overflow:hidden;">
              <div
                style="height:100%;width:${Math.round((this.step / 3) * 100)}%;background:linear-gradient(90deg,#6366f1,#8b5cf6);transition:width 200ms;"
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
