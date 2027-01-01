import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { live } from 'lit/directives/live.js';
import {
  api,
  ApiClientError,
  projectSupportsDeployment,
  type AgentSession,
  type Deployment,
  type Job,
  type JobLog,
  type ProjectDetail,
  type Requirement,
} from '../api/client';
import { appState, formatLocalTime, formatRelativeTime, resolveHostedAppUrl } from '../state/app-state';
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
import '../components/ui';
import '../components/templates';
import './pine-project-ops-panel';

interface ReleaseTagOption {
  tag: string;
  req: Requirement | null;
  isLatest: boolean;
  isActive: boolean;
}

const DATE_RELEASE_TAG_RE = /^v\d{8}-\d{6}$/;

function isDateReleaseTag(tag: string): boolean {
  return DATE_RELEASE_TAG_RE.test(tag.trim());
}

function reqAcceptedTs(req: Requirement): number {
  const raw = req.accepted_at || req.updated_at || '';
  const ts = Date.parse(raw);
  return Number.isFinite(ts) ? ts : 0;
}

/**
 * 按验收版本标签从新到旧排序（与后端 domain.CompareReleaseTagRequirements 一致）。
 */
function compareReleaseTagRequirements(a: Requirement, b: Requirement): number {
  const aTag = (a.release_tag ?? '').trim();
  const bTag = (b.release_tag ?? '').trim();
  const aDate = isDateReleaseTag(aTag);
  const bDate = isDateReleaseTag(bTag);
  if (aDate && bDate) {
    if (aTag !== bTag) return bTag.localeCompare(aTag);
  } else if (aDate !== bDate) {
    return aDate ? -1 : 1;
  }
  const tsDiff = reqAcceptedTs(b) - reqAcceptedTs(a);
  if (tsDiff !== 0) return tsDiff;
  if (aTag !== bTag) return bTag.localeCompare(aTag);
  return b.seq_number - a.seq_number;
}

/**
 * 判断需求是否已包含在目标验收标签对应的代码快照中。
 */
function isReqAtOrBeforeTag(r: Requirement, tagReq: Requirement): boolean {
  if (r.id === tagReq.id) return true;
  const rTag = (r.release_tag ?? '').trim();
  const tTag = (tagReq.release_tag ?? '').trim();
  const rDate = isDateReleaseTag(rTag);
  const tDate = isDateReleaseTag(tTag);
  if (tDate && rDate) return rTag <= tTag;
  if (!tDate && rDate) return false;
  return reqAcceptedTs(r) <= reqAcceptedTs(tagReq);
}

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
        background: var(--pine-surface-subtle);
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
        border: 1px solid var(--pine-border);
        font-size: 12.5px;
        margin-bottom: 6px;
      }
      .rel-req-list {
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .rel-req-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 8px 12px;
        border-radius: 8px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        font-size: 13px;
        cursor: pointer;
        transition: border-color 140ms ease, background 140ms ease;
      }
      .rel-req-row:hover {
        border-color: var(--pine-primary-border);
        background: var(--pine-surface-subtle);
      }
      .rel-req-left {
        display: flex;
        align-items: center;
        gap: 8px;
        min-width: 0;
        flex: 1;
      }
      .modal-req-box {
        max-height: 200px;
        overflow-y: auto;
        border: 1px solid var(--pine-border);
        border-radius: 8px;
        background: var(--pine-surface-subtle);
        padding: 8px 10px;
        margin-bottom: 14px;
      }
      .modal-req-item {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 12.5px;
        padding: 4px 2px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }
      .modal-req-item:last-child {
        border-bottom: none;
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

  private loadSeq = 0;
  private logsSeq = 0;

  private async load(): Promise<void> {
    const seq = ++this.loadSeq;
    const targetProjectId = this.projectId;
    try {
      const [d, jobs] = await Promise.all([api.getProject(targetProjectId), api.listJobs()]);
      if (!this.isConnected || seq !== this.loadSeq || this.projectId !== targetProjectId) return;
      this.detail = d;
      this.deployJobs = (jobs ?? []).filter(
        (j) => j.kind === 'deploy' && j.project_id === targetProjectId
      );
      const options = this.buildReleaseTagOptions(d);
      if (!this.versionTag || !options.some((o) => o.tag === this.versionTag)) {
        this.versionTag = options[0]?.tag ?? '';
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
      if (this.isConnected && seq === this.loadSeq) {
        appState.showToast('加载部署记录失败', 'danger');
      }
    }
  }

  private async loadLogsFor(dep: Deployment): Promise<void> {
    const job = this.findJobForDeployment(dep);
    if (!job) {
      this.logsByDepId = { ...this.logsByDepId, [dep.id]: [] };
      return;
    }
    const seq = ++this.logsSeq;
    this.loadingLogsFor = dep.id;
    void this.refreshDeploySession(dep.id);
    try {
      const jr = await api.getJob(job.id, 0);
      if (!this.isConnected || seq !== this.logsSeq) return;
      const initialLogs = jr.logs ?? [];
      this.logsByDepId = { ...this.logsByDepId, [dep.id]: initialLogs };
      if (jr.job.status === 'running' || jr.job.status === 'queued') {
        this.stopSSE?.();
        const lastLogId = initialLogs.length > 0 ? initialLogs[initialLogs.length - 1]?.id ?? 0 : 0;
        this.stopSSE = api.subscribeJobEvents(
          job.id,
          (log) => {
            if (!this.isConnected || seq !== this.logsSeq) return;
            const cur = this.logsByDepId[dep.id] ?? [];
            if (!cur.some((x) => x.id === log.id)) {
              this.logsByDepId = { ...this.logsByDepId, [dep.id]: [...cur, log] };
            }
            if (log.kind === 'plan' || log.kind === 'question' || log.kind === 'todo') {
              void this.refreshDeploySession(dep.id);
            }
          },
          () => {
            if (this.isConnected && seq === this.logsSeq) void this.load();
          },
          () => {
            if (this.isConnected && seq === this.logsSeq) void this.load();
          },
          lastLogId
        );
      }
    } catch {
      if (this.isConnected && seq === this.logsSeq) {
        this.logsByDepId = { ...this.logsByDepId, [dep.id]: [] };
      }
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

  /**
   * 汇总项目所有已完成验收打标的版本标签（最新标签排在首位），无验收标签时回退默认主分支。
   */
  private buildReleaseTagOptions(d: ProjectDetail): ReleaseTagOption[] {
    const defBranch = d.project.default_branch || 'main';
    const latestActiveTag =
      (d.deployments ?? []).find((x) => x.status === 'active' || x.status === 'succeeded')?.version_tag?.trim() ?? '';
    const accepted = (d.requirements ?? [])
      .filter((r) => r.status === 'accepted' && Boolean(r.release_tag?.trim()))
      .sort(compareReleaseTagRequirements);

    const seen = new Set<string>();
    const options: ReleaseTagOption[] = [];
    for (const req of accepted) {
      const tag = (req.release_tag ?? '').trim();
      if (!tag || seen.has(tag)) continue;
      seen.add(tag);
      options.push({
        tag,
        req,
        isLatest: options.length === 0,
        isActive: tag === latestActiveTag,
      });
    }
    if (options.length === 0) {
      options.push({
        tag: defBranch,
        req: null,
        isLatest: true,
        isActive: defBranch === latestActiveTag,
      });
    }
    return options;
  }

  private formatTagOptionLabel(opt: ReleaseTagOption): string {
    if (!opt.req) {
      return `${opt.tag}（最新主分支）`;
    }
    const marks: string[] = [];
    if (opt.isLatest) marks.push('最新');
    if (opt.isActive) marks.push('当前线上');
    const title = opt.req.title.length > 26 ? `${opt.req.title.slice(0, 26)}…` : opt.req.title;
    const prefix = marks.length > 0 ? `${marks.join(' · ')} · ` : '';
    return `${opt.tag}（${prefix}#${opt.req.seq_number} ${title}）`;
  }

  private openDeployModal(): void {
    if (this.detail) {
      const options = this.buildReleaseTagOptions(this.detail);
      this.versionTag = options[0]?.tag ?? '';
    }
    this.showDeployModal = true;
  }

  private defaultEnvId(): string {
    const envs = this.detail?.environments ?? [];
    const prod = envs.find((e) => e.kind === 'production');
    return prod?.id ?? envs[0]?.id ?? '';
  }

  private async deploy(e: Event): Promise<void> {
    e.preventDefault();
    const envId = this.defaultEnvId();
    const tag = this.versionTag.trim();
    if (!tag) return;
    this.deploying = true;
    try {
      const dep = await api.triggerDeployment(this.projectId, {
        environment_id: envId,
        version_tag: tag,
      });
      this.showDeployModal = false;
      this.expandedDepId = dep.id;
      appState.showToast(`已提交版本 ${dep.version_tag} 的项目发布任务`, 'success');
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
      case 'superseded':
        return { cls: 'st-muted', label: '已替换' };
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
    if (!projectSupportsDeployment(d.project.project_type)) {
      return html`
        <pine-list-layout heading="上线发布">
          <div class="card card-pad">
            <pine-empty-state
              icon="box"
              title="该项目类型无需服务器部署"
              actionLabel="前往需求与验收"
              @action=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
            ></pine-empty-state>
          </div>
        </pine-list-layout>
      `;
    }
    const canDeploy = appState.can('project:deploy');
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const provider = activeTarget?.provider ?? 'docker_local';
    const deps = d.deployments ?? [];
    const reqById = new Map<string, Requirement>((d.requirements ?? []).map((r) => [r.id, r]));
    const pendingReqs = d.pending_release_requirements ?? [];
    const defBranch = d.project.default_branch || 'main';
    const releaseTagOptions = this.buildReleaseTagOptions(d);
    const selectedTagOption =
      releaseTagOptions.find((o) => o.tag === this.versionTag) ?? releaseTagOptions[0] ?? null;
    const selectedTag = selectedTagOption?.tag ?? defBranch;
    const modalPendingReqs = selectedTagOption?.req
      ? pendingReqs.filter((r) => isReqAtOrBeforeTag(r, selectedTagOption.req!))
      : pendingReqs;
    const hasRunningDeploy = deps.some((x) =>
      ['queued', 'building', 'deploying', 'health_checking'].includes(x.status)
    );
    const latestActive = deps.find((x) => x.status === 'active' || x.status === 'succeeded');
    const envMap = new Map((d.env_vars ?? []).map((ev) => [ev.key, ev.value]));
    const sshHost = envMap.get('DEPLOY_SSH_HOST') ?? '';
    const sshUser = envMap.get('DEPLOY_SSH_USER') || 'root';
    const activeDomain = (d.domains ?? []).find((dom) => dom.status === 'active');
    const prodEnvUrl =
      (d.environments ?? []).find((env) => env.kind === 'production' && env.url)?.url ||
      (d.environments ?? []).find((env) => env.url)?.url ||
      '';
    const rawLiveUrl = activeDomain?.hostname
      ? `${activeDomain.tls_mode === 'http' ? 'http' : 'https'}://${activeDomain.hostname}`
      : prodEnvUrl ||
        (provider === 'docker_ssh'
          ? sshHost
            ? `http://${sshHost}:8080`
            : ''
          : `/apps/${d.project.slug}/`);
    const liveUrl = resolveHostedAppUrl(rawLiveUrl, d.project.project_type);

    return html`
      <pine-list-layout heading="上线发布">
        ${appState.can('project:manage')
          ? html`
              <button
                slot="header-actions"
                type="button"
                class="btn btn-outline"
                @click=${() => appState.navigate(`/projects/${this.projectId}/resources`)}
              >
                ${pineIcon('sliders', 14)} 高级设置
              </button>
            `
          : null}
        ${canDeploy
          ? html`
              <button
                slot="header-actions"
                type="button"
                class="btn btn-primary"
                ?disabled=${hasRunningDeploy || this.deploying}
                @click=${() => this.openDeployModal()}
              >
                ${pineIcon('rocket', 15)}
                ${hasRunningDeploy
                  ? '发布执行中...'
                  : pendingReqs.length > 0
                    ? `发布新版本（${pendingReqs.length} 个需求）`
                    : '发布新版本'}
              </button>
            `
          : null}

        <div slot="summary" class="card card-pad summary-card" style="margin-bottom:0;">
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
            ${latestActive && liveUrl
              ? html`
                  <div style="margin-top:4px;display:flex;align-items:center;gap:6px;flex-wrap:wrap;">
                    <span class="muted" style="font-size:12px;">访问地址：</span>
                    <a
                      class="mono"
                      style="font-size:12px;color:var(--pine-primary);text-decoration:none;"
                      href=${liveUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                    >
                      ${liveUrl}
                    </a>
                  </div>
                `
              : provider === 'docker_ssh' && sshHost
                ? html`<div class="muted" style="font-size:12.5px;margin-top:4px;">${sshHost}</div>`
                : null}
          </div>
        </div>

        <div class="summary-stats">
          <div class="stat-item">
            <span class="stat-label">待发布需求</span>
            <span class="stat-val tnum">${pendingReqs.length} 个</span>
          </div>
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
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <span style="font-weight:600;">待发布需求</span>
            <span class="badge st-neutral mono">${defBranch}</span>
            <span class="badge ${pendingReqs.length > 0 ? 'st-info' : 'st-ok'} tnum">
              ${pendingReqs.length > 0 ? `${pendingReqs.length} 个已合入待发布` : '与线上版本一致'}
            </span>
          </div>
          ${canDeploy && pendingReqs.length > 0
            ? html`
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${hasRunningDeploy || this.deploying}
                  @click=${() => this.openDeployModal()}
                >
                  ${pineIcon('rocket', 13)} 统一发布全部 ${pendingReqs.length} 个需求
                </button>
              `
            : null}
        </div>
        <div class="card-pad">
          ${pendingReqs.length === 0
            ? html`
                <pine-empty-state
                  compact
                  icon="check"
                  title="当前无待发布需求"
                  actionLabel="查看需求看板"
                  @action=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
                ></pine-empty-state>
              `
            : html`
                <div class="rel-req-list">
                  ${pendingReqs.map(
                    (req) => html`
                      <div
                        class="rel-req-row"
                        role="link"
                        tabindex="0"
                        @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${req.id}`)}
                        @keydown=${(e: KeyboardEvent) => {
                          if (e.key === 'Enter' || e.key === ' ') {
                            e.preventDefault();
                            appState.navigate(`/projects/${this.projectId}/requirements/${req.id}`);
                          }
                        }}
                      >
                        <div class="rel-req-left">
                          <span class="mono muted" style="font-size:12px;flex-shrink:0;">#${req.seq_number}</span>
                          <span class="truncate" style="font-weight:500;">${req.title}</span>
                        </div>
                        <div style="display:flex;align-items:center;gap:8px;flex-shrink:0;">
                          ${req.release_tag
                            ? html`<span class="badge st-neutral mono">${req.release_tag}</span>`
                            : null}
                          <span class="muted" style="font-size:12px;">
                            ${formatRelativeTime(req.accepted_at || req.updated_at)}
                          </span>
                        </div>
                      </div>
                    `
                  )}
                </div>
              `}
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
                <th>包含需求</th>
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
                      <td colspan="7" style="padding:16px;">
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
                    const depReqIds = dep.requirement_ids ?? [];
                    const depReqs = depReqIds
                      .map((rid) => reqById.get(rid))
                      .filter((x): x is Requirement => Boolean(x));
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
                        <td>
                          ${dep.previous_deployment_id
                            ? html`<span class="badge st-warn">回滚版本</span>`
                            : depReqIds.length > 0
                              ? html`<span class="badge st-neutral tnum">${depReqIds.length} 个需求</span>`
                              : html`<span class="muted" style="font-size:12px;">主分支重部署</span>`}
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
                          ${canDeploy
                            ? html`
                                <button
                                  class="btn btn-secondary btn-sm"
                                  ?disabled=${hasRunningDeploy || this.deploying}
                                  @click=${(e: Event) => void this.rollback(e, dep)}
                                >
                                  回退到此版本
                                </button>
                              `
                            : null}
                        </td>
                      </tr>
                      ${isExpanded
                        ? html`
                            <tr class="expand-row">
                              <td colspan="7">
                                <div class="expand-inner">
                                  <div>
                                    ${depReqs.length > 0
                                      ? html`
                                          <div
                                            style="font-size:12px;font-weight:600;color:var(--pine-text-muted);margin-bottom:8px;"
                                          >
                                            本版本包含需求（${depReqs.length} 个）
                                          </div>
                                          <div style="display:flex;flex-direction:column;gap:5px;margin-bottom:14px;">
                                            ${depReqs.map(
                                              (req) => html`
                                                <div
                                                  class="pipe-step"
                                                  style="cursor:pointer;margin-bottom:0;"
                                                  @click=${(e: Event) => {
                                                    e.stopPropagation();
                                                    appState.navigate(
                                                      `/projects/${this.projectId}/requirements/${req.id}`
                                                    );
                                                  }}
                                                >
                                                  <span class="truncate" style="display:flex;align-items:center;gap:6px;min-width:0;">
                                                    <span class="mono muted">#${req.seq_number}</span>
                                                    <span class="truncate">${req.title}</span>
                                                  </span>
                                                </div>
                                              `
                                            )}
                                          </div>
                                        `
                                      : null}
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
                                                  style="color:${st.status === 'succeeded' || st.status === 'done'
                                                    ? 'var(--pine-success)'
                                                    : st.status === 'failed'
                                                      ? 'var(--pine-danger)'
                                                      : 'var(--pine-text-faint)'};"
                                                >
                                                  ${st.status === 'succeeded' || st.status === 'done'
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

      <details style="border:1px solid var(--pine-border);border-radius:var(--pine-radius-lg);background:var(--pine-surface);overflow:hidden;">
        <summary style="padding:14px 18px;cursor:pointer;font-size:13.5px;font-weight:600;color:var(--pine-text-secondary);user-select:none;">
          部署脚本与运维
        </summary>
        <div style="padding:0 18px 18px;border-top:1px solid var(--pine-border-subtle);">
          <pine-project-ops-panel mode="deploy" .projectId=${this.projectId}></pine-project-ops-panel>
        </div>
      </details>

      <pine-modal
        slot="overlays"
        ?open=${this.showDeployModal}
        heading="发起新版本部署"
        size="sm"
        @close=${() => {
          this.showDeployModal = false;
        }}
      >
        <pine-alert tone="info" compact style="margin-bottom:14px;">
          发布版本：<span class="mono">${selectedTag}</span> · 目标：${provider === 'docker_ssh'
            ? `远程 SSH (${sshUser}@${sshHost || '未配置'})`
            : '本平台 Docker 本地托管'}
        </pine-alert>
        <div style="font-size:12.5px;font-weight:600;margin-bottom:6px;">
          ${selectedTagOption && !selectedTagOption.isLatest && selectedTagOption.req
            ? `将检出历史验收标签 ${selectedTagOption.tag}（#${selectedTagOption.req.seq_number} ${selectedTagOption.req.title}）对应代码构建并部署`
            : modalPendingReqs.length > 0
              ? `本次发布将包含 ${modalPendingReqs.length} 个待发布需求`
              : `主分支 ${defBranch} 暂无新增待发布需求，将重新构建并部署当前最新代码`}
        </div>
        ${modalPendingReqs.length > 0
          ? html`
              <div class="modal-req-box">
                ${modalPendingReqs.map(
                  (req) => html`
                    <div class="modal-req-item">
                      <span class="mono muted">#${req.seq_number}</span>
                      <span class="truncate">${req.title}</span>
                    </div>
                  `
                )}
              </div>
            `
          : null}
        <form id="deploy-submit-form" @submit=${this.deploy}>
          <pine-form-field label="发布版本标签" required flush>
            <select
              class="select mono"
              required
              .value=${live(selectedTag)}
              @change=${(e: Event) => {
                this.versionTag = (e.target as HTMLSelectElement).value;
              }}
            >
              ${releaseTagOptions.map(
                (opt) => html`
                  <option value=${opt.tag} ?selected=${opt.tag === selectedTag}>
                    ${this.formatTagOptionLabel(opt)}
                  </option>
                `
              )}
            </select>
          </pine-form-field>
        </form>
        <button
          slot="footer"
          type="button"
          class="btn btn-outline"
          @click=${() => {
            this.showDeployModal = false;
          }}
        >
          取消
        </button>
        <button
          slot="footer"
          type="submit"
          form="deploy-submit-form"
          class="btn btn-primary"
          ?disabled=${this.deploying || hasRunningDeploy}
        >
          ${this.deploying ? '正在提交...' : '确认发布'}
        </button>
      </pine-modal>
      </pine-list-layout>
    `;
  }
}
