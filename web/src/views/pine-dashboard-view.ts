import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  projectTypeLabel,
  type DashboardSummary,
  type Job,
  type Project,
  type Requirement,
} from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import { liveEvents } from '../state/live-events';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineCardStyles } from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import { projectAvatarClass } from '../components/pine-app-shell';
import '../components/pine-charts';
import '../components/pine-empty-state';

type TrendRange = 7 | 14 | 30;
type ReqFilter = 'all' | 'confirm' | 'developing' | 'testing' | 'failed';

/**
 * 工作台视图：
 * 4 列迷你趋势 KPI 卡 + 交付趋势双序列面积图 + 主题色交付健康度环形图 +
 * 待我验收优先清单 + AI 实时流光运行卡 + 可筛选进行中需求表与项目速览。
 */
@customElement('pine-dashboard-view')
export class PineDashboardView extends LitElement {
  @state() private data: DashboardSummary | null = null;
  @state() private projects: Project[] = [];
  @state() private loading = true;
  @state() private pickerOpen = false;
  @state() private trendRange: TrendRange = 14;
  @state() private reqFilter: ReqFilter = 'all';
  @state() private tick = 0;
  @state() private liveVersion = 0;

  private clockTimer: number | null = null;
  private reloadTimer: number | null = null;

  private readonly onLiveActivity = (): void => {
    this.liveVersion += 1;
  };

  private readonly onLiveStateChange = (): void => {
    this.scheduleSilentReload();
  };

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    css`
      .hero-head {
        display: flex;
        align-items: flex-end;
        justify-content: space-between;
        gap: 16px;
        margin-bottom: 20px;
        flex-wrap: wrap;
      }

      .hero-date {
        font-size: 12px;
        font-weight: 500;
        color: var(--pine-primary);
        margin-bottom: 4px;
      }

      .hero-title {
        margin: 0;
        font-size: 24px;
        font-weight: 700;
        letter-spacing: -0.025em;
        line-height: 1.2;
        color: var(--pine-text);
      }

      .kpi-grid {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 16px;
        margin-bottom: 18px;
      }

      @media (max-width: 1120px) {
        .kpi-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }

      @media (max-width: 640px) {
        .kpi-grid {
          grid-template-columns: 1fr;
        }
      }

      .kpi-card {
        padding: 16px 18px 0;
        display: flex;
        flex-direction: column;
        overflow: hidden;
        text-align: left;
      }

      .kpi-top {
        display: flex;
        align-items: center;
        justify-content: space-between;
        margin-bottom: 10px;
      }

      .kpi-name {
        font-size: 12.5px;
        font-weight: 500;
        color: var(--pine-text-muted);
      }

      .kpi-num-row {
        display: flex;
        align-items: baseline;
        gap: 9px;
      }

      .kpi-val {
        font-size: 26px;
        font-weight: 700;
        letter-spacing: -0.03em;
        line-height: 1.1;
        color: var(--pine-text);
      }

      .kpi-sub {
        font-size: 11.5px;
        color: var(--pine-text-faint);
        margin: 5px 0 10px;
      }

      .spark-wrap {
        margin: 0 -18px;
        height: 40px;
      }

      .charts-grid {
        display: grid;
        grid-template-columns: minmax(0, 2fr) minmax(290px, 1fr);
        gap: 18px;
        margin-bottom: 18px;
      }

      .mid-grid {
        display: grid;
        grid-template-columns: minmax(0, 1.85fr) minmax(300px, 1fr);
        gap: 18px;
        margin-bottom: 18px;
        align-items: start;
      }

      @media (max-width: 1080px) {
        .charts-grid,
        .mid-grid {
          grid-template-columns: 1fr;
        }
      }

      .seg {
        display: inline-flex;
        padding: 3px;
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border-subtle);
        border-radius: 8px;
        gap: 2px;
      }

      .seg-btn {
        border: none;
        background: transparent;
        padding: 4px 10px;
        border-radius: 6px;
        font-family: inherit;
        font-size: 12px;
        font-weight: 500;
        color: var(--pine-text-muted);
        cursor: pointer;
      }

      .seg-btn.active {
        background: var(--pine-surface);
        color: var(--pine-text);
        box-shadow: var(--pine-shadow-xs);
      }

      .legend {
        display: flex;
        align-items: center;
        gap: 14px;
        font-size: 12px;
        color: var(--pine-text-muted);
      }

      .legend-item {
        display: inline-flex;
        align-items: center;
        gap: 6px;
      }

      .legend-dot {
        width: 8px;
        height: 8px;
        border-radius: 999px;
      }

      .chart-stage {
        padding: 14px 18px 14px;
      }

      .donut-wrap {
        padding: 18px;
        display: flex;
        flex-direction: column;
        align-items: center;
        gap: 16px;
      }

      .donut-pct {
        font-size: 25px;
        font-weight: 700;
        letter-spacing: -0.03em;
        line-height: 1.1;
        color: var(--pine-text);
      }

      .donut-lbl {
        font-size: 11.5px;
        color: var(--pine-text-muted);
        margin-top: 2px;
      }

      .donut-stats {
        width: 100%;
        display: grid;
        grid-template-columns: repeat(3, 1fr);
        gap: 8px;
      }

      .mini-stat {
        padding: 10px 8px;
        border-radius: 9px;
        background: var(--pine-surface-subtle);
        text-align: center;
      }

      .mini-stat-v {
        font-size: 15px;
        font-weight: 700;
        line-height: 1.2;
        color: var(--pine-text);
      }

      .mini-stat-k {
        font-size: 11px;
        color: var(--pine-text-faint);
        margin-top: 2px;
      }

      .row-list {
        list-style: none;
        margin: 0;
        padding: 0;
      }

      .row-list > li {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 14px;
        padding: 13px 18px;
        border-bottom: 1px solid var(--pine-border-subtle);
        cursor: pointer;
        transition: background-color 140ms ease;
      }

      .row-list > li:last-child {
        border-bottom: none;
      }

      .row-list > li:hover {
        background: var(--pine-surface-hover);
      }

      .ai-task-list {
        padding: 12px 14px;
        display: flex;
        flex-direction: column;
        gap: 10px;
      }

      .ai-task {
        padding: 12px 13px;
        border-radius: 10px;
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border-subtle);
        cursor: pointer;
        transition: border-color 140ms ease;
      }

      .ai-task:hover {
        border-color: var(--pine-primary-border);
      }

      .ai-task-pending {
        border-color: var(--pine-gold-border);
      }

      .ai-task-pending:hover {
        border-color: var(--pine-gold-vivid);
      }

      .ai-task-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        margin-bottom: 6px;
      }

      .ai-task-cmd {
        font-size: 12px;
        color: var(--pine-ai);
        margin-bottom: 6px;
        min-height: 18px;
        display: flex;
        align-items: center;
        min-width: 0;
      }

      .ai-task-confirm {
        color: var(--pine-gold);
      }

      .req-prog-cell {
        max-width: 240px;
      }

      .req-prog-live {
        font-size: 12px;
        color: var(--pine-ai);
        display: flex;
        align-items: center;
        min-width: 0;
      }

      .ai-task-foot {
        display: flex;
        align-items: center;
        justify-content: space-between;
        font-size: 11.5px;
        color: var(--pine-text-faint);
      }

      .req-table {
        width: 100%;
        border-collapse: collapse;
      }

      .req-table th {
        text-align: left;
        padding: 10px 18px;
        font-size: 11.5px;
        font-weight: 500;
        color: var(--pine-text-faint);
        background: var(--pine-surface-subtle);
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .req-table td {
        padding: 12px 18px;
        border-bottom: 1px solid var(--pine-border-subtle);
        font-size: 13px;
      }

      .req-table tr:last-child td {
        border-bottom: none;
      }

      .req-table tbody tr {
        cursor: pointer;
        transition: background-color 120ms ease;
      }

      .req-table tbody tr:hover {
        background: var(--pine-surface-hover);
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
        width: 460px;
        max-width: 100%;
        max-height: 80vh;
        overflow: auto;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-lg);
        padding: 18px 20px 10px;
      }

      .picker-list > li {
        padding: 12px 6px;
      }

      .kpi-card:focus-visible,
      .row-list > li:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: -2px;
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
    liveEvents.addEventListener('activity', this.onLiveActivity);
    liveEvents.addEventListener('requirement-state', this.onLiveStateChange);
    liveEvents.addEventListener('job-state', this.onLiveStateChange);
    liveEvents.addEventListener('reconnected', this.onLiveStateChange);
    this.clockTimer = window.setInterval(() => {
      const d = this.data;
      const hasActive =
        Boolean(d?.active_jobs?.length) ||
        Boolean(
          d?.in_progress_items?.some(
            (r) => r.status === 'planning' || r.status === 'developing' || r.status === 'testing' || r.status === 'deploying'
          )
        );
      if (hasActive) {
        this.tick += 1;
      }
    }, 1000);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    liveEvents.removeEventListener('activity', this.onLiveActivity);
    liveEvents.removeEventListener('requirement-state', this.onLiveStateChange);
    liveEvents.removeEventListener('job-state', this.onLiveStateChange);
    liveEvents.removeEventListener('reconnected', this.onLiveStateChange);
    if (this.clockTimer !== null) {
      window.clearInterval(this.clockTimer);
      this.clockTimer = null;
    }
    if (this.reloadTimer !== null) {
      window.clearTimeout(this.reloadTimer);
      this.reloadTimer = null;
    }
  }

  private scheduleSilentReload(): void {
    if (this.reloadTimer !== null) {
      window.clearTimeout(this.reloadTimer);
    }
    this.reloadTimer = window.setTimeout(() => {
      this.reloadTimer = null;
      void this.load(true);
    }, 350);
  }

  private async load(silent = false): Promise<void> {
    if (!silent) {
      this.loading = true;
    }
    try {
      const [sum, projects] = await Promise.all([api.dashboard(), api.listProjects()]);
      this.data = sum;
      this.projects = projects ?? [];
      appState.setProjects(this.projects);
      liveEvents.seedFromRequirements(sum.in_progress_items ?? []);
      liveEvents.seedFromJobs(sum.active_jobs ?? []);
    } catch {
      if (!silent) {
        appState.showToast('加载工作台数据失败', 'danger');
      }
    } finally {
      if (!silent) {
        this.loading = false;
      }
    }
  }

  private liveReqMessage(req: Requirement, fallback: string): string {
    void this.liveVersion;
    return liveEvents.getRequirementActivity(req.id)?.text ?? req.latest_activity?.text ?? fallback;
  }

  private liveJobMessage(job: Job): string {
    void this.liveVersion;
    return liveEvents.getJobActivity(job.id)?.text ?? job.latest_activity?.text ?? (job.title || job.status);
  }

  private greetingPrefix(): string {
    const h = new Date().getHours();
    if (h < 12) return '上午好';
    if (h < 18) return '下午好';
    return '晚上好';
  }

  private formattedDate(): string {
    const now = new Date();
    const weekdays = ['星期日', '星期一', '星期二', '星期三', '星期四', '星期五', '星期六'];
    return `${now.getFullYear()} 年 ${now.getMonth() + 1} 月 ${now.getDate()} 日 · ${weekdays[now.getDay()] ?? ''}`;
  }

  private projectById(id: string): Project | undefined {
    return this.projects.find((p) => p.id === id);
  }

  private handleNewRequirement(): void {
    if (this.projects.length === 0) {
      appState.navigate('/projects/new');
      return;
    }
    const only = this.projects[0];
    if (this.projects.length === 1 && only) {
      appState.navigate(`/projects/${only.id}/requirements/new`);
      return;
    }
    this.pickerOpen = true;
  }

  private openNewRequirement(projectId: string): void {
    this.pickerOpen = false;
    appState.navigate(`/projects/${projectId}/requirements/new`);
  }

  private formatDuration(sec: number): string {
    if (sec <= 0) return '—';
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return m > 0 ? `${m}m ${s}s` : `${s}s`;
  }

  private formatElapsed(iso?: string): string {
    void this.tick;
    if (!iso) return '00:00';
    const diffSec = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
    const m = Math.floor(diffSec / 60);
    const s = diffSec % 60;
    return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  }

  private badgeTone(status: Requirement['status']): string {
    const tone = requirementStatusMeta(status).tone;
    switch (tone) {
      case 'ai':
        return 'st-ai';
      case 'success':
        return 'st-ok';
      case 'warning':
        return 'st-gold';
      case 'danger':
        return 'st-err';
      default:
        return 'st-info';
    }
  }

  override render() {
    const d = this.data;
    const pendingItems = d?.pending_review_items ?? [];
    const inProgress = d?.in_progress_items ?? [];
    const activeJobs = d?.active_jobs ?? [];
    const recentDeploys = d?.recent_deployments ?? [];

    const fullTrend = d?.daily_trend ?? [];
    const slicedTrend = fullTrend.slice(-this.trendRange);
    const trendLabels = slicedTrend.length > 0 ? slicedTrend.map((p) => p.date) : ['暂无数据'];
    const completedVals = slicedTrend.length > 0 ? slicedTrend.map((p) => p.completed_count) : [0];
    const deliveryVals = slicedTrend.length > 0 ? slicedTrend.map((p) => p.delivery_count) : [0];

    const okCount = d?.delivery_success_count ?? 0;
    const failCount = d?.delivery_failed_count ?? 0;
    const totalDeliveries = okCount + failCount;
    const healthPct = totalDeliveries > 0 ? Math.round((okCount / totalDeliveries) * 1000) / 10 : null;
    // 交付健康度环形图使用贴合主题的深海蓝/松青与暖金色板
    const healthSegments =
      totalDeliveries > 0
        ? [
            { value: okCount, color: 'var(--pine-ai-vivid)' },
            ...(failCount > 0 ? [{ value: failCount, color: 'var(--pine-gold-vivid)' }] : []),
          ]
        : [{ value: 1, color: 'var(--pine-surface-muted)' }];

    const filteredInProgress = inProgress.filter((r) => {
      if (this.reqFilter === 'all') return true;
      if (this.reqFilter === 'confirm') return r.status === 'plan_review';
      if (this.reqFilter === 'developing') return r.status === 'planning' || r.status === 'developing';
      if (this.reqFilter === 'testing') return r.status === 'testing' || r.status === 'deploying';
      if (this.reqFilter === 'failed') return r.status === 'failed';
      return true;
    });

    const aiRunningReqs = inProgress.filter(
      (r) => r.status === 'planning' || r.status === 'developing' || r.status === 'testing' || r.status === 'deploying'
    );
    const aiConfirmReqs = inProgress.filter((r) => r.status === 'plan_review');
    const aiWorkReqs = inProgress.filter(
      (r) =>
        r.status === 'planning' ||
        r.status === 'plan_review' ||
        r.status === 'developing' ||
        r.status === 'testing' ||
        r.status === 'deploying'
    );
    const hasAiRunning = activeJobs.length > 0 || aiRunningReqs.length > 0;
    const hasAiPanel = hasAiRunning || aiConfirmReqs.length > 0;

    return html`
      <div class="hero-head">
        <div>
          <div class="hero-date">${this.formattedDate()}</div>
          <h1 class="hero-title">${this.greetingPrefix()}，${appState.user?.display_name ?? '团队成员'}</h1>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap;">
          <button type="button" class="btn btn-outline" @click=${() => appState.navigate('/projects/new')}>
            ${pineIcon('plus', 15)} 新建项目
          </button>
          <button type="button" class="btn btn-primary" @click=${this.handleNewRequirement}>
            ${pineIcon('plus', 15)} 新建需求
          </button>
        </div>
      </div>

      ${this.loading && !d
        ? html`
            <div class="kpi-grid">
              <div class="card card-pad"><div class="skeleton" style="height:88px;"></div></div>
              <div class="card card-pad"><div class="skeleton" style="height:88px;"></div></div>
              <div class="card card-pad"><div class="skeleton" style="height:88px;"></div></div>
              <div class="card card-pad"><div class="skeleton" style="height:88px;"></div></div>
            </div>
          `
        : d
          ? html`
              <!-- Row 1: 4 列迷你趋势 KPI 卡 -->
              <section class="kpi-grid">
                <div
                  class="card card-hover kpi-card"
                  role="button"
                  tabindex="0"
                  @click=${() => {
                    const first = pendingItems[0];
                    if (first) {
                      appState.navigate(`/projects/${first.project_id}/requirements/${first.id}`);
                    } else {
                      appState.navigate('/projects');
                    }
                  }}
                >
                  <div class="kpi-top">
                    <span class="kpi-name">待我验收</span>
                    <span class="tile tile-sm tile-amber">${pineIcon('eye', 14)}</span>
                  </div>
                  <div class="kpi-num-row">
                    <span class="kpi-val tnum">${d.pending_review_count}</span>
                    ${d.pending_review_count > 0 ? html`<span class="badge st-gold">优先</span>` : null}
                  </div>
                  <div class="kpi-sub">
                    ${pendingItems[0] ? `最近更新 ${formatRelativeTime(pendingItems[0].updated_at)}` : '当前无待验收项'}
                  </div>
                  <div class="spark-wrap">
                    <pine-sparkline
                      .values=${completedVals.slice(-7)}
                      color="var(--pine-gold-vivid)"
                      .height=${40}
                    ></pine-sparkline>
                  </div>
                </div>

                <div
                  class="card card-hover kpi-card"
                  role="button"
                  tabindex="0"
                  @click=${() => appState.navigate('/projects')}
                >
                  <div class="kpi-top">
                    <span class="kpi-name">进行中需求</span>
                    <span class="tile tile-sm tile-violet">${pineIcon('sparkles', 14)}</span>
                  </div>
                  <div class="kpi-num-row">
                    <span class="kpi-val tnum">${d.active_req_count}</span>
                    ${hasAiRunning
                      ? html`<span class="badge st-ai"><span class="dot pulse"></span>运行中</span>`
                      : aiConfirmReqs.length > 0
                        ? html`<span class="badge st-gold">待确认</span>`
                        : null}
                  </div>
                  <div class="kpi-sub">
                    ${aiRunningReqs.length} 项运行中${aiConfirmReqs.length > 0 ? ` · ${aiConfirmReqs.length} 项待确认` : ''}
                  </div>
                  <div class="spark-wrap">
                    <pine-sparkline
                      .values=${completedVals.slice(-7).map((v, idx) => v + (idx === 6 ? d.active_req_count : 0))}
                      color="var(--pine-ai-vivid)"
                      .height=${40}
                    ></pine-sparkline>
                  </div>
                </div>

                <div
                  class="card card-hover kpi-card"
                  role="button"
                  tabindex="0"
                  @click=${() => appState.navigate('/projects')}
                >
                  <div class="kpi-top">
                    <span class="kpi-name">我的项目</span>
                    <span class="tile tile-sm tile-indigo">${pineIcon('projects', 14)}</span>
                  </div>
                  <div class="kpi-num-row">
                    <span class="kpi-val tnum">${d.project_count}</span>
                  </div>
                  <div class="kpi-sub">Web · 后端 · 桌面 · CLI</div>
                  <div class="spark-wrap">
                    <pine-sparkline
                      .values=${[0, 0, Math.max(0, d.project_count - 2), Math.max(0, d.project_count - 1), d.project_count]}
                      color="var(--pine-primary-bright)"
                      .height=${40}
                    ></pine-sparkline>
                  </div>
                </div>

                <div
                  class="card card-hover kpi-card"
                  role="button"
                  tabindex="0"
                  @click=${() => appState.navigate('/projects')}
                >
                  <div class="kpi-top">
                    <span class="kpi-name">今日交付与上线</span>
                    <span class="tile tile-sm tile-emerald">${pineIcon('rocket', 14)}</span>
                  </div>
                  <div class="kpi-num-row">
                    <span class="kpi-val tnum">${d.today_deploy_count}</span>
                  </div>
                  <div class="kpi-sub">
                    ${healthPct !== null ? `近 30 天成功率 ${healthPct}%` : '近 30 天暂无发布记录'}
                  </div>
                  <div class="spark-wrap">
                    <pine-sparkline
                      .values=${deliveryVals.slice(-7)}
                      color="var(--pine-ai)"
                      .height=${40}
                    ></pine-sparkline>
                  </div>
                </div>
              </section>

              <!-- Row 2: 交付趋势面积图 + 主题色交付健康度环形图 -->
              <section class="charts-grid">
                <div class="card">
                  <div class="section-head" style="flex-wrap:wrap;">
                    <div>
                      <h2>交付趋势</h2>
                      <div class="muted" style="font-size:12px;margin-top:2px;">
                        近 ${this.trendRange} 天需求验收完成与发布交付次数
                      </div>
                    </div>
                    <div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap;">
                      <div class="legend">
                        <span class="legend-item">
                          <span class="legend-dot" style="background:var(--pine-primary-bright);"></span>需求验收完成
                        </span>
                        <span class="legend-item">
                          <span class="legend-dot" style="background:var(--pine-gold-vivid);"></span>发布交付
                        </span>
                      </div>
                      <div class="seg">
                        ${([7, 14, 30] as const).map(
                          (days) => html`
                            <button
                              type="button"
                              class="seg-btn ${this.trendRange === days ? 'active' : ''}"
                              @click=${() => {
                                this.trendRange = days;
                              }}
                            >
                              ${days} 天
                            </button>
                          `
                        )}
                      </div>
                    </div>
                  </div>
                  <div class="chart-stage">
                    <pine-area-trend
                      .labels=${trendLabels}
                      .series=${[
                        { name: '需求验收完成', color: 'var(--pine-primary-bright)', values: completedVals },
                        { name: '发布交付', color: 'var(--pine-gold-vivid)', values: deliveryVals },
                      ]}
                      .height=${210}
                    ></pine-area-trend>
                  </div>
                </div>

                <div class="card">
                  <div class="section-head">
                    <div>
                      <h2>交付健康度</h2>
                      <div class="muted" style="font-size:12px;margin-top:2px;">
                        近 30 天 · ${totalDeliveries} 次交付
                      </div>
                    </div>
                  </div>
                  <div class="donut-wrap">
                    <pine-donut-chart .segments=${healthSegments} .size=${150} .stroke=${14}>
                      <div>
                        <div class="donut-pct tnum">${healthPct !== null ? `${healthPct}%` : '—'}</div>
                        <div class="donut-lbl">交付成功率</div>
                      </div>
                    </pine-donut-chart>
                    <div class="donut-stats">
                      <div class="mini-stat">
                        <div class="mini-stat-v tnum" style="color:var(--pine-ai-vivid);">${okCount}</div>
                        <div class="mini-stat-k">成功</div>
                      </div>
                      <div class="mini-stat">
                        <div class="mini-stat-v tnum" style="color:var(--pine-gold-vivid);">${failCount}</div>
                        <div class="mini-stat-k">异常</div>
                      </div>
                      <div class="mini-stat">
                        <div class="mini-stat-v tnum">${this.formatDuration(d.avg_delivery_seconds ?? 0)}</div>
                        <div class="mini-stat-k">平均耗时</div>
                      </div>
                    </div>
                  </div>
                </div>
              </section>

              <!-- Row 3: 待我验收 + AI 正在工作（流光旋转描边） -->
              <section class="mid-grid">
                <div class="card">
                  <div class="section-head">
                    <div style="display:flex;align-items:center;gap:8px;">
                      <h2>待我验收</h2>
                      <span class="badge st-gold tnum">${pendingItems.length}</span>
                    </div>
                    <button type="button" class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/projects')}>
                      全部项目 ${pineIcon('arrow-right', 13)}
                    </button>
                  </div>
                  ${pendingItems.length === 0
                    ? html`<pine-empty-state icon="check" title="暂无待验收需求"></pine-empty-state>`
                    : html`
                        <ul class="row-list">
                          ${pendingItems.map((r) => {
                            const proj = this.projectById(r.project_id);
                            return html`
                              <li
                                tabindex="0"
                                @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                              >
                                <div style="display:flex;align-items:center;gap:12px;min-width:0;flex:1;">
                                  <span class="tile tile-sm tile-amber">${pineIcon('eye', 14)}</span>
                                  <div style="min-width:0;flex:1;">
                                    <div style="font-weight:600;margin-bottom:2px;" class="truncate">${r.title}</div>
                                    <div class="muted" style="font-size:12px;display:flex;gap:8px;flex-wrap:wrap;">
                                      <span>${proj?.name ?? '项目'}</span>
                                      ${proj ? html`<span>· ${projectTypeLabel(proj.project_type)}</span>` : null}
                                      <span>${formatRelativeTime(r.updated_at)}</span>
                                    </div>
                                  </div>
                                </div>
                                <button
                                  type="button"
                                  class="btn btn-primary btn-sm"
                                  @click=${(e: Event) => {
                                    e.stopPropagation();
                                    appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`);
                                  }}
                                >
                                  去验收
                                </button>
                              </li>
                            `;
                          })}
                        </ul>
                      `}
                </div>

                <div class="card ${hasAiRunning ? 'ai-flow' : ''}">
                  <div class="section-head">
                    <h2>AI 正在工作</h2>
                    <div style="display:flex;align-items:center;gap:6px;">
                      ${hasAiRunning
                        ? html`<span class="badge st-ai"><span class="dot pulse"></span>${aiRunningReqs.length || activeJobs.length} 运行中</span>`
                        : null}
                      ${aiConfirmReqs.length > 0
                        ? html`<span class="badge st-gold">${aiConfirmReqs.length} 待确认</span>`
                        : null}
                      ${!hasAiPanel ? html`<span class="badge st-neutral">空闲</span>` : null}
                    </div>
                  </div>
                  ${!hasAiPanel
                    ? html`<pine-empty-state compact icon="sparkles" title="当前无运行中或待确认 AI 任务"></pine-empty-state>`
                    : html`
                        <div class="ai-task-list">
                          ${aiWorkReqs.slice(0, 5).map((r) => {
                            const proj = this.projectById(r.project_id);
                            const meta = requirementStatusMeta(r.status);
                            const isPendingConfirm = r.status === 'plan_review';
                            const liveText = this.liveReqMessage(r, meta.label);
                            return html`
                              <div
                                class="ai-task ${isPendingConfirm ? 'ai-task-pending' : ''}"
                                @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                              >
                                <div class="ai-task-head">
                                  <strong style="font-size:13px;" class="truncate">${r.title}</strong>
                                  ${isPendingConfirm
                                    ? html`<span class="badge st-gold">待确认</span>`
                                    : html`
                                        <span class="mono tnum" style="font-size:11.5px;color:var(--pine-text-faint);">
                                          ${this.formatElapsed(r.updated_at)}
                                        </span>
                                      `}
                                </div>
                                ${isPendingConfirm
                                  ? html`
                                      <div class="ai-task-cmd ai-task-confirm" title=${liveText}>
                                        <span class="live-msg-line">
                                          <span class="live-msg-text">${liveText}</span>
                                        </span>
                                      </div>
                                    `
                                  : html`
                                      <div class="ai-task-cmd mono" title=${liveText}>
                                        <span class="live-msg-line">
                                          <span class="live-msg-text">${liveText}</span>
                                          <span class="live-caret" aria-hidden="true"></span>
                                        </span>
                                      </div>
                                    `}
                                <div class="ai-task-foot">
                                  <span>
                                    ${proj?.name ?? '项目'}${proj ? ` · ${projectTypeLabel(proj.project_type)}` : ''}
                                  </span>
                                  ${isPendingConfirm
                                    ? html`<span style="color:var(--pine-primary);font-weight:600;">去确认 →</span>`
                                    : html`<span>${meta.label}</span>`}
                                </div>
                              </div>
                            `;
                          })}
                          ${aiWorkReqs.length === 0
                            ? activeJobs.slice(0, 3).map((j) => {
                                const liveText = this.liveJobMessage(j);
                                return html`
                                  <div class="ai-task" @click=${() => appState.navigate('/jobs')}>
                                    <div class="ai-task-head">
                                      <strong style="font-size:13px;" class="truncate">${j.title || j.kind}</strong>
                                      <span class="mono tnum" style="font-size:11.5px;color:var(--pine-text-faint);">
                                        ${this.formatElapsed(j.created_at)}
                                      </span>
                                    </div>
                                    <div class="ai-task-cmd mono" title=${liveText}>
                                      <span class="live-msg-line">
                                        <span class="live-msg-text">${liveText}</span>
                                        <span class="live-caret" aria-hidden="true"></span>
                                      </span>
                                    </div>
                                  </div>
                                `;
                              })
                            : null}
                        </div>
                      `}
                </div>
              </section>

              <!-- Row 4: 可筛选进行中需求表 + 项目速览/最近交付 -->
              <section class="mid-grid" style="margin-bottom:0;">
                <div class="card">
                  <div class="section-head" style="flex-wrap:wrap;">
                    <h2>进行中需求</h2>
                    <div class="seg">
                      ${([
                        ['all', '全部'],
                        ['confirm', '待确认'],
                        ['developing', '开发中'],
                        ['testing', '自测中'],
                        ['failed', '需修复'],
                      ] as const).map(
                        ([key, label]) => html`
                          <button
                            type="button"
                            class="seg-btn ${this.reqFilter === key ? 'active' : ''}"
                            @click=${() => {
                              this.reqFilter = key;
                            }}
                          >
                            ${label}
                          </button>
                        `
                      )}
                    </div>
                  </div>
                  ${filteredInProgress.length === 0
                    ? html`<pine-empty-state compact icon="list" title="暂无匹配的需求"></pine-empty-state>`
                    : html`
                        <table class="req-table">
                          <thead>
                            <tr>
                              <th>需求</th>
                              <th>项目</th>
                              <th>状态</th>
                              <th>进展</th>
                              <th style="text-align:right;">更新</th>
                            </tr>
                          </thead>
                          <tbody>
                            ${filteredInProgress.slice(0, 6).map((r) => {
                              const proj = this.projectById(r.project_id);
                              const meta = requirementStatusMeta(r.status);
                              const isRunning =
                                r.status === 'planning' ||
                                r.status === 'developing' ||
                                r.status === 'testing' ||
                                r.status === 'deploying';
                              const liveText = isRunning ? this.liveReqMessage(r, meta.label) : meta.label;
                              return html`
                                <tr @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}>
                                  <td><strong>${r.title}</strong></td>
                                  <td class="muted">${proj?.name ?? '—'}</td>
                                  <td>
                                    <span class="badge ${this.badgeTone(r.status)}">
                                      <span class="dot ${isRunning ? 'pulse' : ''}"></span>${meta.label}
                                    </span>
                                  </td>
                                  <td class="req-prog-cell">
                                    ${isRunning
                                      ? html`
                                          <div class="req-prog-live mono" title=${liveText}>
                                            <span class="live-msg-line">
                                              <span class="live-msg-text">${liveText}</span>
                                              <span class="live-caret" aria-hidden="true"></span>
                                            </span>
                                          </div>
                                        `
                                      : html`<span class="muted" style="font-size:12px;">${meta.label}</span>`}
                                  </td>
                                  <td class="muted tnum" style="text-align:right;font-size:12px;">
                                    ${formatRelativeTime(r.updated_at)}
                                  </td>
                                </tr>
                              `;
                            })}
                          </tbody>
                        </table>
                      `}
                </div>

                <div class="card">
                  <div class="section-head">
                    <h2>${recentDeploys.length > 0 ? '最近上线与交付' : '我的项目'}</h2>
                    <button type="button" class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/projects')}>
                      全部
                    </button>
                  </div>
                  ${recentDeploys.length > 0
                    ? html`
                        <ul class="row-list">
                          ${recentDeploys.slice(0, 5).map((dep) => {
                            const proj = this.projectById(dep.project_id);
                            const ok = dep.status === 'active' || dep.status === 'succeeded';
                            return html`
                              <li @click=${() => appState.navigate(`/projects/${dep.project_id}/deployments`)}>
                                <div style="min-width:0;flex:1;">
                                  <div style="font-weight:600;font-size:13px;" class="truncate">
                                    ${proj?.name ?? '项目'}
                                    <span class="mono muted" style="font-weight:400;margin-left:6px;">
                                      ${dep.version_tag || dep.commit_sha?.slice(0, 7) || ''}
                                    </span>
                                  </div>
                                  <div class="muted" style="font-size:11.5px;margin-top:2px;">
                                    ${formatRelativeTime(dep.created_at)}
                                    ${dep.duration_ms > 0 ? ` · ${this.formatDuration(Math.round(dep.duration_ms / 1000))}` : ''}
                                  </div>
                                </div>
                                <span class="badge ${ok ? 'st-ai' : 'st-gold'}">${ok ? '成功' : dep.status}</span>
                              </li>
                            `;
                          })}
                        </ul>
                      `
                    : this.projects.length === 0
                      ? html`
                          <pine-empty-state
                            compact
                            icon="projects"
                            title="还没有项目"
                            actionLabel="新建项目"
                            @action=${() => appState.navigate('/projects/new')}
                          ></pine-empty-state>
                        `
                      : html`
                          <ul class="row-list">
                            ${this.projects.slice(0, 5).map(
                              (p, idx) => html`
                                <li @click=${() => appState.navigate(`/projects/${p.id}/overview`)}>
                                  <div style="display:flex;align-items:center;gap:10px;min-width:0;flex:1;">
                                    <span
                                      class="avatar ${projectAvatarClass(p, idx)}"
                                      style="width:28px;height:28px;border-radius:7px;font-size:12px;"
                                    >
                                      ${p.name.slice(0, 1).toUpperCase()}
                                    </span>
                                    <div style="min-width:0;flex:1;">
                                      <div style="font-weight:600;font-size:13px;" class="truncate">${p.name}</div>
                                      <div class="muted" style="font-size:11.5px;">${projectTypeLabel(p.project_type)}</div>
                                    </div>
                                  </div>
                                  <button
                                    type="button"
                                    class="btn btn-ghost btn-sm"
                                    @click=${(e: Event) => {
                                      e.stopPropagation();
                                      this.openNewRequirement(p.id);
                                    }}
                                  >
                                    + 需求
                                  </button>
                                </li>
                              `
                            )}
                          </ul>
                        `}
                </div>
              </section>
            `
          : null}

      ${this.pickerOpen
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.pickerOpen = false;
              }}
            >
              <div class="modal">
                <div class="row-between" style="margin-bottom:10px;">
                  <strong style="font-size:15px;">选择要提需求的项目</strong>
                  <button type="button" class="btn btn-ghost btn-sm" @click=${() => (this.pickerOpen = false)}>
                    取消
                  </button>
                </div>
                <ul class="row-list picker-list">
                  ${this.projects.map(
                    (p, idx) => html`
                      <li @click=${() => this.openNewRequirement(p.id)}>
                        <div style="display:flex;align-items:center;gap:10px;min-width:0;">
                          <span
                            class="avatar ${projectAvatarClass(p, idx)}"
                            style="width:30px;height:30px;border-radius:8px;font-size:12px;"
                          >
                            ${p.name.slice(0, 1).toUpperCase()}
                          </span>
                          <div style="min-width:0;">
                            <div style="font-weight:600;font-size:13.5px;" class="truncate">${p.name}</div>
                            <div class="muted" style="font-size:12px;">${projectTypeLabel(p.project_type)}</div>
                          </div>
                        </div>
                        ${pineIcon('chevron-right', 15)}
                      </li>
                    `
                  )}
                </ul>
              </div>
            </div>
          `
        : null}
    `;
  }
}
