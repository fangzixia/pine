import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, type Job, type JobLog, type Project } from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
  pineLogStyles,
} from '../styles/primitives';
import { pineIcon, type PineIconName } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/ui';
import type { PineTabItem } from '../components/ui';
import '../components/templates';

type JobFilter = 'all' | 'running' | 'queued' | 'failed';

/**
 * 全局 AI 任务队列与实时日志监控视图（1:1 对齐 design/jobs.html）。
 */
@customElement('pine-jobs-view')
export class PineJobsView extends LitElement {
  @state() private jobs: Job[] = [];
  @state() private projects: Project[] = [];
  @state() private selectedJob: Job | null = null;
  @state() private logs: JobLog[] = [];
  @state() private filter: JobFilter = 'all';
  @state() private search = '';
  @state() private queuePaused = false;
  @state() private togglingPause = false;

  private stopSSE: (() => void) | null = null;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    pineLogStyles,
    css`
      .jobs-split {
        display: grid;
        grid-template-columns: minmax(0, 1fr) 520px;
        gap: 20px;
        align-items: start;
      }
      .list-toolbar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 0 18px;
        border-bottom: 1px solid var(--pine-border);
        flex-wrap: wrap;
      }
      .list-toolbar .tabs {
        border-bottom: none;
      }
      .search-wrap {
        position: relative;
        width: 210px;
        margin: 8px 0;
      }
      .search-wrap svg {
        position: absolute;
        left: 10px;
        top: 50%;
        transform: translateY(-50%);
        color: var(--pine-text-faint);
        pointer-events: none;
      }
      .search-wrap .input {
        height: 30px;
        padding-left: 30px;
        font-size: 12.5px;
      }
      .job-row {
        display: flex;
        align-items: center;
        gap: 12px;
        padding: 13px 18px;
        border-bottom: 1px solid var(--pine-border-subtle);
        cursor: pointer;
        transition: background 0.14s ease;
      }
      .job-row:last-child {
        border-bottom: none;
      }
      .job-row:hover {
        background: var(--pine-surface-subtle);
      }
      .job-row:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: -2px;
      }
      .job-row.active {
        background: var(--pine-primary-soft);
        box-shadow: inset 3px 0 0 var(--pine-primary);
      }
      .job-main {
        flex: 1;
        min-width: 0;
      }
      .job-title {
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-text);
        white-space: nowrap;
        overflow: hidden;
        text-overflow: ellipsis;
      }
      .job-meta {
        display: flex;
        align-items: center;
        gap: 8px;
        margin-top: 3px;
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .job-prog-bar {
        height: 4px;
        border-radius: 999px;
        background: var(--pine-border);
        overflow: hidden;
        margin-top: 6px;
        max-width: 220px;
      }
      .job-prog-fill {
        height: 100%;
        background: linear-gradient(90deg, var(--pine-primary), var(--pine-ai));
        border-radius: 999px;
        transition: width 0.3s ease;
      }
      .detail-card {
        position: sticky;
        top: 76px;
      }
      .detail-metrics {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        border-bottom: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
      }
      .detail-metric {
        padding: 12px 16px;
        border-right: 1px solid var(--pine-border);
      }
      .detail-metric:last-child {
        border-right: none;
      }
      .detail-metric-label {
        font-size: 11.5px;
        color: var(--pine-text-muted);
      }
      .detail-metric-val {
        font-size: 16px;
        font-weight: 700;
        color: var(--pine-text);
        margin-top: 2px;
      }
      .log-box {
        border-radius: 0;
        min-height: 360px;
        max-height: 480px;
      }
      .detail-footer {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 12px 16px;
        border-top: 1px solid var(--pine-border);
        background: var(--pine-surface);
        border-radius: 0 0 var(--pine-radius-lg) var(--pine-radius-lg);
      }
      .worker-pill {
        display: inline-flex;
        align-items: center;
        gap: 7px;
        padding: 5px 11px;
        border-radius: 999px;
        font-size: 12.5px;
        font-weight: 500;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        color: var(--pine-text);
      }
      @media (max-width: 1120px) {
        .jobs-split {
          grid-template-columns: 1fr;
        }
        .detail-card {
          position: static;
        }
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.stopSSE?.();
    this.stopSSE = null;
  }

  private async load(): Promise<void> {
    try {
      const [jobs, projects, settings] = await Promise.all([
        api.listJobs(),
        api.listProjects(),
        api.getOrgSettings(),
      ]);
      this.jobs = jobs ?? [];
      this.projects = projects ?? [];
      this.queuePaused = Boolean(settings['queue_paused']);
      if (this.selectedJob) {
        const refreshed = this.jobs.find((j) => j.id === this.selectedJob?.id);
        if (refreshed) {
          this.selectedJob = refreshed;
        }
      } else if (this.jobs[0]) {
        await this.selectJob(this.jobs[0]);
      }
    } catch {
      appState.showToast('获取任务列表失败', 'danger');
    }
  }

  private async togglePauseQueue(): Promise<void> {
    this.togglingPause = true;
    try {
      const next = !this.queuePaused;
      await api.updateOrgSettings({ queue_paused: next });
      this.queuePaused = next;
      appState.showToast(next ? '已暂停新任务调度' : '已恢复任务队列调度', next ? 'warning' : 'success');
    } catch {
      appState.showToast('切换队列状态失败', 'danger');
    } finally {
      this.togglingPause = false;
    }
  }

  private async selectJob(job: Job): Promise<void> {
    this.selectedJob = job;
    this.stopSSE?.();
    this.stopSSE = null;
    try {
      const detail = await api.getJob(job.id, 0);
      this.selectedJob = detail.job;
      this.logs = detail.logs ?? [];
      if (detail.job.status === 'running' || detail.job.status === 'queued') {
        this.stopSSE = api.subscribeJobEvents(
          detail.job.id,
          (log) => {
            if (!this.logs.some((x) => x.id === log.id)) {
              this.logs = [...this.logs, log];
            }
          },
          (doneJob) => {
            this.selectedJob = doneJob;
            void this.load();
          }
        );
      }
    } catch {
      appState.showToast('加载任务日志失败', 'danger');
    }
  }

  private async cancel(job: Job): Promise<void> {
    const ok = await appState.confirm({
      title: `确认中止任务「${job.title || job.kind}」？`,
      message: '中止后当前任务将立即停止执行，已产生的日志与产物会保留。',
      confirmText: '确认中止',
      cancelText: '取消',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.cancelJob(job.id);
      appState.showToast('任务已中止', 'warning');
      await this.load();
    } catch {
      appState.showToast('取消任务失败', 'danger');
    }
  }

  private downloadLogs(): void {
    if (!this.selectedJob) return;
    const content = this.logs
      .map((l) => `[${l.ts}] [${l.kind.toUpperCase()}] ${l.text}`)
      .join('\n');
    const blob = new Blob([content || '# 暂无日志输出\n'], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `pine-job-${this.selectedJob.id.slice(0, 8)}.log`;
    a.click();
    URL.revokeObjectURL(url);
  }

  private projectName(projectId?: string): string {
    if (!projectId) return '全局任务';
    return this.projects.find((p) => p.id === projectId)?.name ?? '项目任务';
  }

  private kindMeta(kind: Job['kind']): { label: string; tile: string; icon: PineIconName } {
    switch (kind) {
      case 'analyze':
        return { label: 'AI 分析优化', tile: 'tile-indigo', icon: 'sparkles' };
      case 'develop':
        return { label: 'AI 开发', tile: 'tile-violet', icon: 'sparkles' };
      case 'test':
        return { label: '自动化测试', tile: 'tile-amber', icon: 'check' };
      case 'preview':
        return { label: '预览环境', tile: 'tile-sky', icon: 'eye' };
      case 'deploy':
        return { label: '构建部署', tile: 'tile-emerald', icon: 'rocket' };
      case 'learn':
        return { label: '后台经验整理', tile: 'tile-indigo', icon: 'sparkles' };
      case 'export':
        return { label: '项目导出', tile: 'tile-sky', icon: 'download' };
      default:
        return { label: '镜像构建', tile: 'tile-indigo', icon: 'box' };
    }
  }

  private statusBadge(status: Job['status']) {
    switch (status) {
      case 'running':
        return html`<span class="badge st-ai"><span class="dot pulse"></span>运行中</span>`;
      case 'queued':
        return html`<span class="badge st-info"><span class="dot"></span>排队中</span>`;
      case 'succeeded':
        return html`<span class="badge st-ok"><span class="dot"></span>已完成</span>`;
      case 'failed':
      case 'dead':
        return html`<span class="badge st-err"><span class="dot"></span>失败</span>`;
      default:
        return html`<span class="badge st-muted"><span class="dot"></span>已取消</span>`;
    }
  }

  private formatDuration(job: Job): string {
    if (!job.started_at) return '排队中';
    const start = new Date(job.started_at).getTime();
    const end = job.finished_at ? new Date(job.finished_at).getTime() : Date.now();
    const sec = Math.max(0, Math.round((end - start) / 1000));
    if (sec < 60) return `${sec}s`;
    return `${Math.floor(sec / 60)}m ${sec % 60}s`;
  }

  private formatLogTime(ts: string): string {
    const d = new Date(ts);
    if (Number.isNaN(d.getTime())) return '--:--:--';
    return d.toTimeString().slice(0, 8);
  }

  override render() {
    const counts = {
      all: this.jobs.length,
      running: this.jobs.filter((j) => j.status === 'running').length,
      queued: this.jobs.filter((j) => j.status === 'queued').length,
      failed: this.jobs.filter((j) => j.status === 'failed' || j.status === 'dead').length,
    };

    const q = this.search.trim().toLowerCase();
    const filtered = this.jobs.filter((j) => {
      if (this.filter === 'running' && j.status !== 'running') return false;
      if (this.filter === 'queued' && j.status !== 'queued') return false;
      if (this.filter === 'failed' && j.status !== 'failed' && j.status !== 'dead') return false;
      if (q) {
        const hay = `${j.title} ${j.kind} ${this.projectName(j.project_id)}`.toLowerCase();
        return hay.includes(q);
      }
      return true;
    });

    const job = this.selectedJob;
    const isActive = job?.status === 'running' || job?.status === 'queued';

    const jobTabs: PineTabItem[] = [
      { id: 'all', label: '全部', count: counts.all },
      { id: 'running', label: '运行中', count: counts.running },
      { id: 'queued', label: '排队', count: counts.queued },
      { id: 'failed', label: '失败', count: counts.failed },
    ];

    return html`
      <pine-list-layout heading="任务队列">
        <span slot="header-meta" class="worker-pill">
          <span
            class="dot ${this.queuePaused ? '' : 'pulse'}"
            style="width:7px;height:7px;border-radius:50%;background:${this.queuePaused
              ? 'var(--pine-warning)'
              : 'var(--pine-success)'};"
          ></span>
          ${this.queuePaused ? '队列已暂停' : `Worker 在线 · ${counts.running} 运行中`}
        </span>
        <button
          slot="header-actions"
          type="button"
          class="btn btn-outline btn-sm"
          ?disabled=${this.togglingPause}
          @click=${this.togglePauseQueue}
        >
          ${pineIcon(this.queuePaused ? 'play' : 'pause', 14)}
          ${this.queuePaused ? '恢复队列' : '暂停队列'}
        </button>
        <button slot="header-actions" type="button" class="btn btn-outline btn-sm" @click=${this.load}>
          ${pineIcon('refresh', 14)} 刷新
        </button>

        <div class="jobs-split">
          <div class="card">
            <div class="list-toolbar">
              <pine-tabs
                size="sm"
                .items=${jobTabs}
                .value=${this.filter}
                @change=${(e: CustomEvent<{ value: string }>) => {
                  this.filter = e.detail.value as JobFilter;
                }}
              ></pine-tabs>
              <div class="search-wrap">
                ${pineIcon('search', 14)}
                <input
                  class="input"
                  placeholder="筛选任务标题或项目..."
                  .value=${this.search}
                  @input=${(e: Event) => {
                    this.search = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
            </div>

          ${filtered.length === 0
            ? html`
                <div style="padding:16px;">
                  <pine-empty-state compact icon="terminal" title="当前筛选条件下暂无任务记录"></pine-empty-state>
                </div>
              `
            : filtered.map((j) => {
                const km = this.kindMeta(j.kind);
                return html`
                  <div
                    class="job-row ${job?.id === j.id ? 'active' : ''}"
                    role="button"
                    tabindex="0"
                    @click=${() => this.selectJob(j)}
                    @keydown=${(e: KeyboardEvent) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        this.selectJob(j);
                      }
                    }}
                  >
                    <div class="tile ${km.tile}">${pineIcon(km.icon, 16)}</div>
                    <div class="job-main">
                      <div class="job-title">${j.title || km.label}</div>
                      <div class="job-meta">
                        <span>${this.projectName(j.project_id)}</span>
                        <span>·</span>
                        <span>${km.label}</span>
                        <span>·</span>
                        <span class="mono">#${j.id.slice(0, 8)}</span>
                      </div>
                      ${j.status === 'running'
                        ? html`
                            <div class="job-prog-bar">
                              <div class="job-prog-fill" style="width:${Math.max(8, j.progress)}%;"></div>
                            </div>
                          `
                        : null}
                    </div>
                    <div style="text-align:right;flex-shrink:0;">
                      <div>${this.statusBadge(j.status)}</div>
                      <div class="muted tnum" style="font-size:11.5px;margin-top:4px;">
                        ${formatRelativeTime(j.created_at)}
                      </div>
                    </div>
                  </div>
                `;
              })}
        </div>

        <div class="card detail-card ${isActive ? 'ai-flow' : ''}">
          ${job
            ? html`
                <div class="card-header">
                  <div style="min-width:0;flex:1;">
                    <div style="font-size:14.5px;font-weight:600;color:var(--pine-text);" class="truncate">
                      ${job.title}
                    </div>
                    <div class="muted mono" style="font-size:11.5px;margin-top:2px;">
                      ${job.id.slice(0, 8)} · ${this.projectName(job.project_id)}
                    </div>
                  </div>
                  <div style="display:flex;align-items:center;gap:8px;flex-shrink:0;">
                    ${this.statusBadge(job.status)}
                    ${isActive
                      ? html`
                          <button class="btn btn-danger btn-sm" @click=${() => this.cancel(job)}>
                            ${pineIcon('square', 13)} 停止
                          </button>
                        `
                      : null}
                  </div>
                </div>

                <div class="detail-metrics">
                  <div class="detail-metric">
                    <div class="detail-metric-label">执行耗时</div>
                    <div class="detail-metric-val tnum">${this.formatDuration(job)}</div>
                  </div>
                  <div class="detail-metric">
                    <div class="detail-metric-label">日志条数</div>
                    <div class="detail-metric-val tnum">${this.logs.length}</div>
                  </div>
                  <div class="detail-metric">
                    <div class="detail-metric-label">完成进度</div>
                    <div class="detail-metric-val tnum">${job.progress}%</div>
                  </div>
                </div>

                <div class="log log-box">
                  ${this.logs.length === 0
                    ? html`<div class="log-line"><span class="log-dim">等待任务日志输出...</span></div>`
                    : this.logs.map(
                        (l) => html`
                          <div class="log-line">
                            <span class="log-ts">${this.formatLogTime(l.ts)}</span>
                            <span
                              class="${l.kind === 'error'
                                ? 'log-err'
                                : l.kind === 'tool'
                                  ? 'log-tool'
                                  : l.kind === 'cmd'
                                    ? 'log-cmd'
                                    : l.kind === 'success' || l.kind === 'ok'
                                      ? 'log-ok'
                                      : ''}"
                              >${l.text}</span
                            >
                          </div>
                        `
                      )}
                  ${isActive
                    ? html`<div class="log-line"><span class="log-dim">执行中</span><span class="caret"></span></div>`
                    : null}
                </div>

                <div class="detail-footer">
                  <div class="muted" style="font-size:12px;">
                    ${job.last_error ? html`<span style="color:var(--pine-danger);">${job.last_error}</span>` : 'SSE 实时日志流已连接'}
                  </div>
                  <div style="display:flex;gap:8px;">
                    ${job.project_id && job.requirement_id
                      ? html`
                          <button
                            class="btn btn-secondary btn-sm"
                            @click=${() =>
                              appState.navigate(`/projects/${job.project_id}/requirements/${job.requirement_id}`)}
                          >
                            ${pineIcon('external', 13)} 打开需求
                          </button>
                        `
                      : null}
                    <button class="btn btn-secondary btn-sm" @click=${this.downloadLogs}>
                      ${pineIcon('download', 13)} 下载日志
                    </button>
                  </div>
                </div>
              `
            : html`
                <div style="padding:64px 24px;text-align:center;color:var(--pine-text-muted);font-size:13px;">
                  请选择左侧任务查看实时执行日志
                </div>
              `}
        </div>
      </div>
      </pine-list-layout>
    `;
  }
}
