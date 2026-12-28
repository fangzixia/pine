import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AgentSession,
  type Deployment,
  type Job,
  type JobLog,
  type ProjectDetail,
} from '../api/client';
import { appState, formatLocalTime, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
  pineLogStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/pine-agent-panel';
import '../components/pine-empty-state';
import './pine-project-ops-panel';

/**
 * 项目真实部署与发布记录视图：展示真实部署目标、实时部署任务日志流与历史发布记录。
 */
@customElement('pine-deployments-view')
export class PineDeploymentsView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private deployJobs: Job[] = [];
  @state() private logsByDepId: Record<string, JobLog[]> = {};
  @state() private sessionByDepId: Record<string, { session: AgentSession | null; running: boolean }> = {};
  @state() private busySession = false;
  @state() private loadingLogsFor = '';
  @state() private versionTag = '';
  @state() private deploying = false;
  @state() private showDeployModal = false;
  @state() private expandedDepId = '';
  private stopSSE: (() => void) | null = null;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    pineLogStyles,
    css`
      .summary-card {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        flex-wrap: wrap;
        margin-bottom: 20px;
      }
      .summary-meta {
        display: flex;
        align-items: center;
        gap: 14px;
        min-width: 0;
      }
      .summary-stats {
        display: flex;
        align-items: center;
        gap: 24px;
        flex-wrap: wrap;
      }
      .stat-item {
        display: flex;
        flex-direction: column;
        gap: 2px;
      }
      .stat-label {
        font-size: 11.5px;
        color: var(--pine-text-muted);
      }
      .stat-val {
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-text);
      }
      .expand-row td {
        padding: 0 !important;
        background: var(--pine-bg-subtle);
      }
      .expand-inner {
        display: grid;
        grid-template-columns: 280px minmax(0, 1fr);
        gap: 16px;
        padding: 16px 20px;
      }
      .pipe-step {
        display: flex;
        align-items: center;
        justify-content: space-between;
        padding: 7px 10px;
        border-radius: 7px;
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        font-size: 12.5px;
        margin-bottom: 6px;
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
        width: 440px;
        max-width: 100%;
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-lg);
        padding: 24px;
      }
      @media (max-width: 900px) {
        .expand-inner {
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
    this.stopSSE?.();
    this.stopSSE = null;
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      this.stopSSE?.();
      this.stopSSE = null;
      void this.load();
    }
  }

  private findJobForDeployment(dep: Deployment): Job | undefined {
    if (dep.job_id) {
      const direct = this.deployJobs.find((j) => j.id === dep.job_id);
      if (direct) return direct;
    }
    return this.deployJobs.find(
      (j) =>
        j.kind === 'deploy' &&
        j.project_id === this.projectId &&
        j.payload?.['deployment_id'] === dep.id
    );
  }

  private async load(): Promise<void> {
    try {
      const [d, jobs] = await Promise.all([api.getProject(this.projectId), api.listJobs()]);
      this.detail = d;
      this.deployJobs = (jobs ?? []).filter(
        (j) => j.kind === 'deploy' && j.project_id === this.projectId
      );
      if (!this.versionTag) {
        this.versionTag = `v1.0.${(d.deployments?.length ?? 0) + 1}`;
      }
      if (!this.expandedDepId && d.deployments?.[0]) {
        this.expandedDepId = d.deployments[0].id;
      }
      if (this.expandedDepId) {
        const target = d.deployments?.find((x) => x.id === this.expandedDepId);
        if (target) {
          void this.loadLogsFor(target);
        }
      }
    } catch {
      appState.showToast('加载部署记录失败', 'danger');
    }
  }

  private async loadLogsFor(dep: Deployment): Promise<void> {
    const job = this.findJobForDeployment(dep);
    if (!job) {
      this.logsByDepId = { ...this.logsByDepId, [dep.id]: [] };
      return;
    }
    this.loadingLogsFor = dep.id;
    void this.refreshDeploySession(dep.id);
    try {
      const jr = await api.getJob(job.id, 0);
      this.logsByDepId = { ...this.logsByDepId, [dep.id]: jr.logs ?? [] };
      if (jr.job.status === 'running' || jr.job.status === 'queued') {
        this.stopSSE?.();
        this.stopSSE = api.subscribeJobEvents(
          job.id,
          (log) => {
            const cur = this.logsByDepId[dep.id] ?? [];
            if (!cur.some((x) => x.id === log.id)) {
              this.logsByDepId = { ...this.logsByDepId, [dep.id]: [...cur, log] };
            }
            if (log.kind === 'plan' || log.kind === 'question' || log.kind === 'todo') {
              void this.refreshDeploySession(dep.id);
            }
          },
          () => {
            void this.load();
          }
        );
      }
    } catch {
      this.logsByDepId = { ...this.logsByDepId, [dep.id]: [] };
    } finally {
      if (this.loadingLogsFor === dep.id) {
        this.loadingLogsFor = '';
      }
    }
  }

  private async refreshDeploySession(depId: string): Promise<void> {
    try {
      const sr = await api.getAgentSessionByScope('deployment', depId);
      this.sessionByDepId = { ...this.sessionByDepId, [depId]: sr };
    } catch {
      // 静默忽略未建部署会话场景
    }
  }

  private async handleDeploySessionAction(
    dep: Deployment,
    action: 'approve' | 'revise' | 'answer' | 'steer' | 'stop',
    payload = ''
  ): Promise<void> {
    const sess = this.sessionByDepId[dep.id]?.session;
    if (!sess) return;
    this.busySession = true;
    try {
      if (action === 'approve') {
        await api.approveAgentPlan(sess.id, payload);
        appState.showToast('已确认部署方案，AI 部署代理继续执行', 'success');
      } else if (action === 'revise') {
        await api.reviseAgentPlan(sess.id, payload);
        appState.showToast('已提交部署方案调整意见', 'success');
      } else if (action === 'answer') {
        await api.answerAgentQuestion(sess.id, payload);
        appState.showToast('已回复部署确认问题，代理继续执行', 'success');
      } else if (action === 'steer') {
        const res = await api.steerAgentSession(sess.id, payload);
        appState.showToast(res.injected ? '纠偏指令已注入部署会话' : '已唤醒部署会话继续执行', 'success');
      } else {
        await api.stopAgentSession(sess.id);
        appState.showToast('已停止部署会话', 'info');
      }
      await this.load();
      await this.loadLogsFor(dep);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '操作部署会话失败', 'danger');
    } finally {
      this.busySession = false;
    }
  }

  private defaultEnvId(): string {
    const envs = this.detail?.environments ?? [];
    const prod = envs.find((e) => e.kind === 'production');
    return prod?.id ?? envs[0]?.id ?? '';
  }

  private async deploy(e: Event): Promise<void> {
    e.preventDefault();
    const envId = this.defaultEnvId();
    if (!this.versionTag.trim()) return;
    const ok = await appState.confirm({
      title: `确认发布版本 ${this.versionTag.trim()}？`,
      message: '提交后将立即构建并部署到生产环境，请确认当前线上业务可接受本次更新。',
      confirmText: '确认发布',
      cancelText: '取消',
      tone: 'danger',
    });
    if (!ok) return;
    this.deploying = true;
    try {
      const dep = await api.triggerDeployment(this.projectId, {
        environment_id: envId,
        version_tag: this.versionTag.trim(),
      });
      this.showDeployModal = false;
      this.expandedDepId = dep.id;
      this.versionTag = `v1.0.${(this.detail?.deployments?.length ?? 0) + 2}`;
      appState.showToast(`已提交版本 ${dep.version_tag} 的真实部署任务`, 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '发起部署失败', 'danger');
    } finally {
      this.deploying = false;
    }
  }

  private async rollback(e: Event, dep: Deployment): Promise<void> {
    e.stopPropagation();
    const ok = await appState.confirm({
      title: `回滚线上版本至 ${dep.version_tag}？`,
      message: '将立即切换目标环境流量至该历史版本镜像，请确认当前业务无正在进行的数据迁移。',
      confirmText: '确认回滚',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      const rb = await api.triggerDeployment(this.projectId, {
        environment_id: dep.environment_id || this.defaultEnvId(),
        version_tag: `${dep.version_tag}-rb`,
        rollback_of: dep.id,
      });
      this.expandedDepId = rb.id;
      appState.showToast(`已触发回滚发布 ${rb.version_tag}`, 'warning');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '回滚失败', 'danger');
    }
  }

  private statusBadge(status: string): { cls: string; label: string } {
    switch (status) {
      case 'active':
      case 'succeeded':
        return { cls: 'st-ok', label: '已上线' };
      case 'failed':
        return { cls: 'st-err', label: '失败' };
      case 'deploying':
      case 'running':
      case 'pending':
        return { cls: 'st-ai', label: '部署中' };
      case 'rolled_back':
        return { cls: 'st-warn', label: '已回滚' };
      default:
        return { cls: 'st-muted', label: status };
    }
  }

  private formatDuration(ms: number): string {
    if (!ms || ms <= 0) return '—';
    return ms >= 1000 ? `${(ms / 1000).toFixed(1)}s` : `${ms}ms`;
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载部署记录...</div>`;
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const provider = activeTarget?.provider ?? 'docker_local';
    const deps = d.deployments ?? [];
    const latestActive = deps.find((x) => x.status === 'active' || x.status === 'succeeded');
    const envMap = new Map((d.env_vars ?? []).map((ev) => [ev.key, ev.value]));
    const sshHost = envMap.get('DEPLOY_SSH_HOST') ?? '';
    const sshUser = envMap.get('DEPLOY_SSH_USER') || 'root';
    const liveUrl =
      provider === 'docker_ssh'
        ? sshHost
          ? `http://${sshHost}:8080`
          : ''
        : `/apps/${d.project.slug}/`;

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">上线发布</h1>
        </div>
        <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
          ${appState.can('project:manage')
            ? html`
                <button
                  class="btn btn-outline"
                  @click=${() => appState.navigate(`/projects/${this.projectId}/resources`)}
                >
                  ${pineIcon('sliders', 14)} 高级设置
                </button>
              `
            : null}
          <button
            class="btn btn-primary"
            @click=${() => {
              this.showDeployModal = true;
            }}
          >
            ${pineIcon('rocket', 15)} 发布新版本
          </button>
        </div>
      </div>

      <div class="card card-pad summary-card">
        <div class="summary-meta">
          <div class="tile ${provider === 'docker_ssh' ? 'tile-indigo' : 'tile-sky'}">
            ${pineIcon(provider === 'docker_ssh' ? 'server' : 'box', 18)}
          </div>
          <div>
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
              <span style="font-weight:600;font-size:15px;">
                ${provider === 'docker_ssh' ? '自定义服务器托管' : '平台全托管运行'}
              </span>
              <span class="badge ${latestActive ? 'st-ok' : 'st-neutral'}">
                <span class="dot ${latestActive ? 'pulse' : ''}"></span>
                ${latestActive ? `线上版本 ${latestActive.version_tag}` : '尚未发布'}
              </span>
            </div>
            ${provider === 'docker_ssh' && sshHost
              ? html`<div class="muted" style="font-size:12.5px;margin-top:4px;">${sshHost}</div>`
              : null}
          </div>
        </div>

        <div class="summary-stats">
          <div class="stat-item">
            <span class="stat-label">累计发布</span>
            <span class="stat-val tnum">${deps.length} 次</span>
          </div>
          <div class="stat-item">
            <span class="stat-label">最近成功耗时</span>
            <span class="stat-val mono tnum">
              ${latestActive ? this.formatDuration(latestActive.duration_ms) : '—'}
            </span>
          </div>
          ${latestActive && liveUrl
            ? html`
                <a
                  class="btn btn-secondary btn-sm"
                  href=${liveUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  ${pineIcon('external', 13)} 打开已发布应用
                </a>
              `
            : null}
        </div>
      </div>

      <div class="card">
        <div class="card-header">
          <span style="font-weight:600;">历史发布版本</span>
        </div>
        <div class="table-wrap">
          <table class="pine-table">
            <thead>
              <tr>
                <th>版本号</th>
                <th>运行方式</th>
                <th>状态</th>
                <th>耗时</th>
                <th>发布时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${deps.length === 0
                ? html`
                    <tr>
                      <td colspan="6" style="padding:16px;">
                        <pine-empty-state compact icon="rocket" title="暂无发布记录"></pine-empty-state>
                      </td>
                    </tr>
                  `
                : deps.map((dep) => {
                    const isExpanded = this.expandedDepId === dep.id;
                    const badge = this.statusBadge(dep.status);
                    const job = this.findJobForDeployment(dep);
                    const logs = this.logsByDepId[dep.id] ?? [];
                    const steps = dep.steps ?? [];
                    const rawProv = String(job?.payload?.['provider'] ?? provider);
                    const provLabel = rawProv === 'docker_ssh' ? '自定义服务器' : '平台全托管';
                    return html`
                      <tr
                        tabindex="0"
                        style="cursor:pointer;"
                        @click=${() => {
                          this.expandedDepId = isExpanded ? '' : dep.id;
                          if (!isExpanded) {
                            void this.loadLogsFor(dep);
                          }
                        }}
                        @keydown=${(e: KeyboardEvent) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault();
                            (e.currentTarget as HTMLElement).click();
                          }
                        }}
                      >
                        <td class="mono" style="font-weight:600;">
                          ${pineIcon(isExpanded ? 'chevron-down' : 'chevron-right', 13)} ${dep.version_tag}
                        </td>
                        <td class="muted">${provLabel}</td>
                        <td>
                          <span class="badge ${badge.cls}">
                            <span class="dot ${dep.status === 'deploying' ? 'pulse' : ''}"></span>${badge.label}
                          </span>
                        </td>
                        <td class="mono muted tnum">${this.formatDuration(dep.duration_ms)}</td>
                        <td class="muted">${formatRelativeTime(dep.created_at)}</td>
                        <td style="text-align:right;">
                          <button
                            class="btn btn-secondary btn-sm"
                            ?disabled=${this.deploying}
                            @click=${async (e: Event) => {
                              e.stopPropagation();
                              const ok = await appState.confirm({
                                title: `确认回退至 ${dep.version_tag}？`,
                                message: '当前线上应用将切换回该历史版本，切换过程约需数秒。',
                                confirmText: '确认回退',
                                tone: 'danger',
                              });
                              if (ok) {
                                await this.rollback(e, dep);
                              }
                            }}
                          >
                            回退到此版本
                          </button>
                        </td>
                      </tr>
                      ${isExpanded
                        ? html`
                            <tr class="expand-row">
                              <td colspan="6">
                                <div class="expand-inner">
                                  <div>
                                    <div
                                      style="font-size:12px;font-weight:600;color:var(--pine-text-muted);margin-bottom:8px;"
                                    >
                                      执行步骤（${steps.length} 步）
                                    </div>
                                    ${steps.length === 0
                                      ? html`
                                          <div class="muted" style="font-size:12.5px;padding:8px 0;">
                                            ${dep.status === 'deploying'
                                              ? '部署任务正在执行中...'
                                              : '暂无步骤记录'}
                                          </div>
                                        `
                                      : steps.map(
                                          (st) => html`
                                            <div class="pipe-step">
                                              <span style="display:flex;align-items:center;gap:6px;">
                                                <span
                                                  style="color:${st.status === 'succeeded'
                                                    ? 'var(--pine-ok)'
                                                    : st.status === 'failed'
                                                      ? 'var(--pine-danger)'
                                                      : 'var(--pine-text-subtle)'};"
                                                >
                                                  ${st.status === 'succeeded'
                                                    ? '✓'
                                                    : st.status === 'failed'
                                                      ? '✕'
                                                      : '○'}
                                                </span>
                                                ${st.name}
                                              </span>
                                              <span class="mono muted tnum" style="font-size:11px;">
                                                ${this.formatDuration(st.duration_ms)}
                                              </span>
                                            </div>
                                          `
                                        )}
                                  </div>
                                  <div style="display:flex;flex-direction:column;gap:12px;min-width:0;">
                                    <pine-agent-session-panel
                                      .session=${this.sessionByDepId[dep.id]?.session ?? null}
                                      .logs=${this.logsByDepId[dep.id] ?? []}
                                      .running=${this.sessionByDepId[dep.id]?.running ?? false}
                                      .busy=${this.busySession}
                                      @approve-plan=${(e: CustomEvent<{ note?: string }>) =>
                                        void this.handleDeploySessionAction(dep, 'approve', e.detail?.note ?? '')}
                                      @revise-plan=${(e: CustomEvent<{ feedback: string }>) =>
                                        void this.handleDeploySessionAction(dep, 'revise', e.detail.feedback)}
                                      @answer-question=${(e: CustomEvent<{ answer: string }>) =>
                                        void this.handleDeploySessionAction(dep, 'answer', e.detail.answer)}
                                      @steer-agent=${(e: CustomEvent<{ instruction: string }>) =>
                                        void this.handleDeploySessionAction(dep, 'steer', e.detail.instruction)}
                                      @stop-agent=${() => void this.handleDeploySessionAction(dep, 'stop')}
                                    ></pine-agent-session-panel>
                                    <div class="log" style="min-height:180px;max-height:300px;">
                                    ${this.loadingLogsFor === dep.id
                                      ? html`<div class="log-line"><span class="log-dim">正在加载真实执行日志...</span></div>`
                                      : logs.length === 0
                                        ? html`
                                            <div class="log-line">
                                              <span class="log-dim">
                                                ${job?.last_error
                                                  ? `失败原因：${job.last_error}`
                                                  : '该次部署暂无关联的任务日志'}
                                              </span>
                                            </div>
                                          `
                                        : logs.map(
                                            (l) => html`
                                              <div class="log-line">
                                                <span class="log-ts">${formatLocalTime(l.ts)}</span>
                                                <span
                                                  class="${l.kind === 'error' || l.kind === 'err'
                                                    ? 'log-err'
                                                    : l.kind === 'ok' || l.kind === 'success'
                                                      ? 'log-ok'
                                                      : l.kind === 'cmd'
                                                        ? 'log-cmd'
                                                        : ''}"
                                                  >${l.text}</span
                                                >
                                              </div>
                                            `
                                          )}
                                    </div>
                                  </div>
                                </div>
                              </td>
                            </tr>
                          `
                        : null}
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>

      <details style="margin-top:20px;border:1px solid var(--pine-border);border-radius:12px;background:var(--pine-surface);overflow:hidden;">
        <summary style="padding:14px 18px;cursor:pointer;font-size:13.5px;font-weight:600;color:var(--pine-text-secondary);user-select:none;">
          域名与运维
        </summary>
        <div style="padding:0 18px 18px;border-top:1px solid var(--pine-border-subtle);">
          <pine-project-ops-panel mode="deploy" .projectId=${this.projectId}></pine-project-ops-panel>
        </div>
      </details>

      ${this.showDeployModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showDeployModal = false;
              }}
            >
              <form class="modal" @submit=${this.deploy}>
                <h2 style="margin:0 0 14px;font-size:16px;display:flex;align-items:center;gap:8px;">
                  ${pineIcon('rocket', 16)} 发起新版本部署
                </h2>
                <div class="muted" style="font-size:12.5px;margin-bottom:14px;">
                  目标：${provider === 'docker_ssh' ? `远程 SSH (${sshUser}@${sshHost || '未配置'})` : '本平台 Docker 本地托管'}
                </div>
                <div class="field">
                  <label class="field-label">发布版本标签 *</label>
                  <input
                    class="input mono"
                    required
                    .value=${this.versionTag}
                    @input=${(e: Event) => {
                      this.versionTag = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:16px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showDeployModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary" ?disabled=${this.deploying}>
                    ${this.deploying ? '正在提交...' : '确认发布'}
                  </button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
