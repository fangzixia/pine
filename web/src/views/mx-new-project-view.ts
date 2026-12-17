import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, ApiClientError } from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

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
  @state() private step: 1 | 2 | 3 = 1;

  // Step 1: 代码仓库（必填）
  @state() private repoProvider: 'github' | 'gitlab' | 'gitee' | 'generic' = 'github';
  @state() private repoUrl = '';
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
  @state() private deployProvider: 'deployer_bluegreen' | 'docker_local' | 'docker_ssh' = 'deployer_bluegreen';
  @state() private sshHost = '';
  @state() private sshPort = 22;
  @state() private sshUser = 'root';
  @state() private sshKey = '';

  // Step 3: 存储资源（支持使用本平台资源）
  @state() private pg: StorageOptionState = { enabled: true, mode: 'platform', externalUrl: '' };
  @state() private redis: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };
  @state() private minio: StorageOptionState = { enabled: false, mode: 'platform', externalUrl: '' };

  @state() private submitting = false;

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
    const trimmed = this.repoUrl.trim().replace(/\/+$/, '').replace(/\.git$/, '');
    const idx = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf(':'));
    if (idx >= 0 && idx + 1 < trimmed.length) {
      return trimmed.slice(idx + 1);
    }
    return '';
  }

  private async testRepo(): Promise<void> {
    if (!this.repoUrl.trim()) {
      appState.showToast('请先输入 Git 仓库地址', 'warning');
      return;
    }
    this.probing = true;
    try {
      const res = await api.testRepo(this.repoUrl);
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

  private async create(): Promise<void> {
    if (!this.repoUrl.trim()) {
      this.step = 1;
      appState.showToast('请先填写 Git 仓库地址', 'warning');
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
        repo_url: this.repoUrl.trim(),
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
      <div class="page-header">
        <div>
          <h1 class="page-title">新建项目</h1>
          <p class="page-subtitle">只需提供代码仓库、部署方式与存储选择（均支持一键使用本平台资源），构建与测试全部交由 AI 自动托管</p>
        </div>
        <button class="btn btn-outline" @click=${() => appState.navigate('/projects')}>
          ${mxIcon('arrow-left', 14)} 返回项目列表
        </button>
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
                            { id: 'generic', label: '自建 Git' },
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
                      <label class="label">仓库地址 *</label>
                      <div style="display:flex;gap:8px;">
                        <input
                          class="input mono"
                          placeholder="https://github.com/acme/shop-web.git"
                          .value=${this.repoUrl}
                          @input=${(e: Event) => {
                            this.repoUrl = (e.target as HTMLInputElement).value;
                          }}
                        />
                        <button
                          type="button"
                          class="btn btn-outline"
                          ?disabled=${this.probing}
                          @click=${this.testRepo}
                        >
                          ${mxIcon('refresh', 14)} ${this.probing ? '探测中...' : '测试连接'}
                        </button>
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
                        : html`<div class="hint">连接成功后，AI 会自动识别默认分支、语言框架与构建测试命令。</div>`}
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
                    <div class="grid-3" style="gap:12px;">
                      ${(
                        [
                          {
                            id: 'deployer_bluegreen' as const,
                            tile: 'tile-emerald',
                            icon: 'shield' as const,
                            badge: '使用本平台资源',
                            title: '本平台蓝绿零停机',
                            desc: '平台托管双槽位切换、自动健康探测与秒级回滚，无需运维配置。',
                          },
                          {
                            id: 'docker_local' as const,
                            tile: 'tile-sky',
                            icon: 'box' as const,
                            badge: '使用本平台资源',
                            title: '本平台 Docker 容器',
                            desc: '直接使用本平台 Docker 引擎构建并运行独立应用容器。',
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
                            <div class="field" style="margin-bottom:0;">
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
                          </div>
                        `
                      : html`
                          <div class="platform-chip" style="margin-top:16px;">
                            ${mxIcon('check', 14)}
                            <span>已启用本平台托管部署：构建镜像、端口映射、Preview 预览与蓝绿回滚均由平台自动完成，无需额外配置。</span>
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
                ${this.deployProvider === 'deployer_bluegreen'
                  ? '平台蓝绿托管'
                  : this.deployProvider === 'docker_local'
                    ? '平台 Docker'
                    : '远程 SSH'}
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
              创建后，AI Agent 会自动读取仓库内的依赖清单、脚本与规范文件，在隔离沙箱中自行验证构建与测试命令；如后续需要微调，可随时在「仓库与构建」中覆盖。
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
                    if (this.step === 1 && !this.repoUrl.trim()) {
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
    `;
  }
}
