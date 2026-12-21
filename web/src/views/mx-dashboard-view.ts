import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, type DashboardSummary, type Job, type Project } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import { mxBadgeStyles, mxBaseStyles, mxButtonStyles, mxCardStyles } from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import { projectAvatarClass } from '../components/mx-app-shell';
import '../components/mx-charts';

/**
 * 1:1 对齐 design/dashboard.html 的工作台视图：
 * 问候头 + 4 张带平滑曲线的 KPI 卡片 + 2:1 交付趋势/部署成功率图表行 + 2:1 待我验收/进行中需求/AI正在工作/最近部署。
 */
@customElement('mx-dashboard-view')
export class MxDashboardView extends LitElement {
  @state() private data: DashboardSummary | null = null;
  @state() private projects: Project[] = [];
  @state() private jobs: Job[] = [];
  @state() private loading = true;
  @state() private trendRange: '7d' | '14d' | '30d' = '14d';
  @state() private reqFilter: 'all' | 'developing' | 'testing' | 'failed' = 'all';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    css`
      .kpi-card {
        overflow: hidden;
      }
      .kpi-top {
        padding: 18px 20px 0;
      }
      .kpi-head {
        display: flex;
        align-items: center;
        gap: 12px;
        font-size: 13.5px;
        font-weight: 500;
        color: var(--mx-text-secondary);
      }
      .kpi-num-row {
        margin-top: 14px;
        display: flex;
        align-items: baseline;
        gap: 8px;
      }
      .kpi-num {
        font-size: 28px;
        font-weight: 600;
        letter-spacing: -0.025em;
        line-height: 1.1;
      }
      .kpi-sub {
        margin-top: 4px;
        font-size: 12px;
        color: var(--mx-text-muted);
        display: flex;
        align-items: center;
        gap: 6px;
      }
      .row-list {
        list-style: none;
        margin: 0;
        padding: 0;
      }
      .row-list > li {
        display: flex;
        align-items: center;
        gap: 14px;
        padding: 14px 20px;
        border-bottom: 1px solid var(--mx-border-subtle);
      }
      .row-list > li:last-child {
        border-bottom: none;
      }
      .row-list > li:hover {
        background: var(--mx-surface-subtle);
      }
      .stat-mini {
        background: var(--mx-surface-subtle);
        border-radius: 8px;
        padding: 8px 6px;
        text-align: center;
      }
      .ai-job-card {
        border-radius: 10px;
        border: 1px solid #ede9fe;
        background: rgba(245, 243, 255, 0.55);
        padding: 12px;
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  private async load(): Promise<void> {
    this.loading = true;
    try {
      const [sum, projects, jobs] = await Promise.all([
        api.dashboard(),
        api.listProjects(),
        api.listJobs().catch(() => [] as Job[]),
      ]);
      this.data = sum;
      this.projects = projects;
      this.jobs = jobs;
      appState.projects = projects;
      await appState.refreshCredits();
    } catch {
      appState.showToast('加载工作台数据失败', 'danger');
    } finally {
      this.loading = false;
    }
  }

  private greetingPrefix(): string {
    const h = new Date().getHours();
    if (h < 12) return '上午好';
    if (h < 18) return '下午好';
    return '晚上好';
  }

  private formatAvgDuration(ms: number): string {
    if (!ms || ms <= 0) return '—';
    const sec = Math.round(ms / 1000);
    if (sec < 60) return `${sec}s`;
    return `${Math.floor(sec / 60)}m ${sec % 60}s`;
  }

  private buildDailyBuckets(days: number): {
    labels: string[];
    devCounts: number[];
    deployCounts: number[];
  } {
    const now = new Date();
    const keys: string[] = [];
    const labels: string[] = [];
    for (let i = days - 1; i >= 0; i--) {
      const dt = new Date(now.getFullYear(), now.getMonth(), now.getDate() - i);
      const y = dt.getFullYear();
      const m = String(dt.getMonth() + 1).padStart(2, '0');
      const d = String(dt.getDate()).padStart(2, '0');
      keys.push(`${y}-${m}-${d}`);
      labels.push(`${m}/${d}`);
    }
    const devMap = new Map<string, number>();
    const depMap = new Map<string, number>();
    for (const j of this.jobs) {
      if (j.kind === 'develop' && j.status === 'succeeded' && j.created_at) {
        const k = j.created_at.slice(0, 10);
        devMap.set(k, (devMap.get(k) ?? 0) + 1);
      }
    }
    for (const dep of this.data?.recent_deployments ?? []) {
      if (dep.created_at) {
        const k = dep.created_at.slice(0, 10);
        depMap.set(k, (depMap.get(k) ?? 0) + 1);
      }
    }
    return {
      labels,
      devCounts: keys.map((k) => devMap.get(k) ?? 0),
      deployCounts: keys.map((k) => depMap.get(k) ?? 0),
    };
  }

  private projectById(id: string): Project | undefined {
    return this.projects.find((p) => p.id === id);
  }

  private greetingDate(): string {
    const now = new Date();
    const days = ['星期日', '星期一', '星期二', '星期三', '星期四', '星期五', '星期六'];
    return `${now.getFullYear()} 年 ${now.getMonth() + 1} 月 ${now.getDate()} 日 · ${days[now.getDay()] ?? ''}`;
  }

  override render() {
    const d = this.data;
    const pendingItems = d?.pending_review_items ?? [];
    const inProgress = (d?.in_progress_items ?? []).filter(
      (r) => this.reqFilter === 'all' || r.status === this.reqFilter
    );
    const activeJobs = d?.active_jobs ?? [];
    const recentDeploys = d?.recent_deployments ?? [];
    const deployOk = recentDeploys.filter((x) => x.status === 'active' || x.status === 'succeeded').length;
    const deployFail = recentDeploys.filter((x) => x.status === 'failed' || x.status === 'rolled_back').length;
    const deployTotal = deployOk + deployFail;
    const successRate = deployTotal > 0 ? Math.round((deployOk / deployTotal) * 1000) / 10 : 0;
    const durItems = recentDeploys.filter((x) => x.duration_ms > 0);
    const avgDurMS =
      durItems.length > 0
        ? durItems.reduce((acc, x) => acc + x.duration_ms, 0) / durItems.length
        : 0;

    const rangeDays = this.trendRange === '7d' ? 7 : this.trendRange === '30d' ? 30 : 14;
    const buckets = this.buildDailyBuckets(rangeDays);
    const trendSeries = [
      { color: '#6366F1', values: buckets.devCounts },
      { color: '#10B981', values: buckets.deployCounts },
    ];
    const trendLabels = buckets.labels;
    const weekBuckets = this.buildDailyBuckets(7);

    return html`
      <div class="page-header" style="margin-bottom:26px;">
        <div>
          <div style="font-size:13px;font-weight:500;color:var(--mx-primary);margin-bottom:4px;">
            ${this.greetingDate()}
          </div>
          <h1 class="page-title">${this.greetingPrefix()}，${appState.user?.display_name ?? 'yaoji'}</h1>
          <p class="page-subtitle">
            今天有 <b style="color:var(--mx-text);">${d?.pending_review_count ?? 0}</b> 个需求等待你验收，
            <b style="color:var(--mx-text);">${activeJobs.length}</b> 个 AI 任务正在运行。
          </p>
        </div>
        <div style="display:flex;gap:8px;">
          <button class="btn btn-outline" @click=${() => appState.navigate('/projects/new')}>
            ${mxIcon('projects', 15)} 新建项目
          </button>
          <button
            class="btn btn-primary"
            @click=${() => {
              const first = this.projects[0];
              appState.navigate(first ? `/projects/${first.id}/requirements` : '/projects/new');
            }}
          >
            ${mxIcon('plus', 15)} 新建需求
          </button>
        </div>
      </div>

      ${this.loading && !d
        ? html`<div class="card card-pad muted">正在加载工作台数据...</div>`
        : d
          ? html`
              <!-- 4 张 KPI 卡片 -->
              <div class="grid-4">
                <div class="card card-hover kpi-card" @click=${() => appState.navigate('/projects')}>
                  <div class="kpi-top">
                    <div class="kpi-head">
                      <span class="tile tile-indigo">${mxIcon('projects', 16)}</span>
                      <span>项目</span>
                    </div>
                    <div class="kpi-num-row">
                      <span class="kpi-num tnum">${d.project_count}</span>
                      <span class="delta delta-flat">受管中</span>
                    </div>
                    <div class="kpi-sub">已接入全部受管应用</div>
                  </div>
                  <div style="margin-top:10px;">
                    <mx-sparkline .values=${[0, 0, 0, 0, 0, d.project_count]} color="#6366F1" height=${40}></mx-sparkline>
                  </div>
                </div>

                <div class="card card-hover kpi-card">
                  <div class="kpi-top">
                    <div class="kpi-head">
                      <span class="tile tile-violet">${mxIcon('sparkles', 16)}</span>
                      <span>进行中需求</span>
                    </div>
                    <div class="kpi-num-row">
                      <span class="kpi-num tnum">${d.active_req_count}</span>
                      <span class="delta delta-flat">${activeJobs.length > 0 ? '执行中' : '空闲'}</span>
                    </div>
                    <div class="kpi-sub">
                      <span class="dot ${activeJobs.length > 0 ? 'pulse' : ''}" style="color:#8b5cf6;"></span>${activeJobs.length} 个 AI 任务运行中
                    </div>
                  </div>
                  <div style="margin-top:10px;">
                    <mx-sparkline .values=${weekBuckets.devCounts} color="#8B5CF6" height=${40}></mx-sparkline>
                  </div>
                </div>

                <div class="card card-hover kpi-card">
                  <div class="kpi-top">
                    <div class="kpi-head">
                      <span class="tile tile-amber">${mxIcon('check', 16)}</span>
                      <span>待验收</span>
                    </div>
                    <div class="kpi-num-row">
                      <span class="kpi-num tnum">${d.pending_review_count}</span>
                      <span class="delta delta-flat">${d.pending_review_count > 0 ? '待确认' : '已清零'}</span>
                    </div>
                    <div class="kpi-sub">等待人工预览验收确认</div>
                  </div>
                  <div style="margin-top:10px;">
                    <mx-sparkline .values=${[0, 0, 0, 0, 0, d.pending_review_count]} color="#F59E0B" height=${40}></mx-sparkline>
                  </div>
                </div>

                <div class="card card-hover kpi-card">
                  <div class="kpi-top">
                    <div class="kpi-head">
                      <span class="tile tile-emerald">${mxIcon('rocket', 16)}</span>
                      <span>今日部署</span>
                    </div>
                    <div class="kpi-num-row">
                      <span class="kpi-num tnum">${d.today_deploy_count}</span>
                      <span class="delta ${deployOk > 0 ? 'delta-up' : 'delta-flat'}">成功 ${deployOk}</span>
                    </div>
                    <div class="kpi-sub">${deployTotal > 0 ? `成功率 ${successRate}%` : '暂无完成记录'}</div>
                  </div>
                  <div style="margin-top:10px;">
                    <mx-sparkline .values=${weekBuckets.deployCounts} color="#10B981" height=${40}></mx-sparkline>
                  </div>
                </div>
              </div>

              <!-- 图表行（2:1） -->
              <div class="grid-2-1" style="margin-top:20px;">
                <section class="card">
                  <div class="section-head">
                    <div>
                      <h2 class="section-title">交付趋势</h2>
                      <div style="font-size:12px;color:var(--mx-text-muted);margin-top:2px;">
                        近 ${this.trendRange === '7d' ? '7' : this.trendRange === '30d' ? '30' : '14'} 天需求完成数与部署次数
                      </div>
                    </div>
                    <div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap;">
                      <span style="display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--mx-text-secondary);">
                        <span style="width:8px;height:8px;border-radius:9999px;background:#6366f1;"></span>需求完成
                      </span>
                      <span style="display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--mx-text-secondary);">
                        <span style="width:8px;height:8px;border-radius:9999px;background:#10b981;"></span>部署次数
                      </span>
                      <div class="seg">
                        ${(['7d', '14d', '30d'] as const).map(
                          (rng) => html`
                            <button
                              class=${this.trendRange === rng ? 'on' : ''}
                              @click=${() => {
                                this.trendRange = rng;
                              }}
                            >
                              ${rng === '7d' ? '7 天' : rng === '14d' ? '14 天' : '30 天'}
                            </button>
                          `
                        )}
                      </div>
                    </div>
                  </div>
                  <div style="padding:16px 20px;">
                    <mx-area-trend .series=${trendSeries} .labels=${trendLabels} height=${220}></mx-area-trend>
                  </div>
                </section>

                <section class="card">
                  <div class="section-head">
                    <div>
                      <h2 class="section-title">部署成功率</h2>
                      <div style="font-size:12px;color:var(--mx-text-muted);margin-top:2px;">
                        近期共 ${deployTotal} 次受控部署
                      </div>
                    </div>
                    <span style="color:var(--mx-text-faint);">${mxIcon('more-horizontal', 16)}</span>
                  </div>
                  <div style="padding:20px;display:flex;flex-direction:column;align-items:center;">
                    <mx-donut-chart
                      .segments=${deployTotal === 0
                        ? [{ value: 1, color: '#E4E4E7' }]
                        : [
                            ...(deployOk > 0 ? [{ value: deployOk, color: '#10B981' }] : []),
                            ...(deployFail > 0 ? [{ value: deployFail, color: '#EF4444' }] : []),
                          ]}
                      size=${148}
                      stroke=${14}
                    >
                      <div>
                        <div style="font-size:24px;font-weight:600;letter-spacing:-0.02em;">
                          ${deployTotal > 0 ? `${successRate}%` : '—'}
                        </div>
                        <div style="font-size:12px;color:var(--mx-text-muted);">成功率</div>
                      </div>
                    </mx-donut-chart>
                    <div class="grid-3" style="width:100%;margin-top:20px;gap:8px;">
                      <div class="stat-mini">
                        <div style="font-size:15px;font-weight:600;">${deployOk}</div>
                        <div style="font-size:11px;color:var(--mx-text-muted);">成功</div>
                      </div>
                      <div class="stat-mini">
                        <div style="font-size:15px;font-weight:600;color:#dc2626;">${deployFail}</div>
                        <div style="font-size:11px;color:var(--mx-text-muted);">失败</div>
                      </div>
                      <div class="stat-mini">
                        <div style="font-size:15px;font-weight:600;">${this.formatAvgDuration(avgDurMS)}</div>
                        <div style="font-size:11px;color:var(--mx-text-muted);">平均耗时</div>
                      </div>
                    </div>
                  </div>
                </section>
              </div>

              <!-- 列表行（2:1） -->
              <div class="grid-2-1" style="margin-top:20px;align-items:start;">
                <div style="display:flex;flex-direction:column;gap:20px;">
                  <!-- 待我验收 -->
                  <section class="card">
                    <div class="section-head">
                      <div style="display:flex;align-items:center;gap:8px;">
                        <h2 class="section-title">待我验收</h2>
                        <span style="border-radius:9999px;background:#fef3c7;color:#b45309;padding:1px 8px;font-size:12px;font-weight:600;">
                          ${pendingItems.length}
                        </span>
                      </div>
                      <button
                        class="btn btn-ghost btn-sm"
                        style="color:var(--mx-primary);"
                        @click=${() => appState.navigate('/projects')}
                      >
                        查看全部 ${mxIcon('arrow-right', 14)}
                      </button>
                    </div>
                    ${pendingItems.length === 0
                      ? html`<div style="padding:28px 20px;text-align:center;color:var(--mx-text-muted);font-size:13px;">
                          当前没有等待验收的需求，发起一个新需求让 AI 开始工作吧。
                        </div>`
                      : html`
                          <ul class="row-list">
                            ${pendingItems.map((r) => {
                              const proj = this.projectById(r.project_id);
                              return html`
                                <li>
                                  <span class="tile tile-amber">${mxIcon('eye', 16)}</span>
                                  <div style="min-width:0;flex:1;">
                                    <div style="display:flex;align-items:center;gap:8px;">
                                      <span class="mono" style="font-size:12px;color:var(--mx-text-faint);">#${r.seq_number}</span>
                                      <span style="font-weight:500;" class="truncate">${r.title}</span>
                                      <span class="tag tag-${r.priority.toLowerCase()}">${r.priority}</span>
                                    </div>
                                    <div style="margin-top:3px;font-size:12px;color:var(--mx-text-muted);display:flex;align-items:center;gap:6px;">
                                      <span class="avatar ${projectAvatarClass(proj)}" style="width:16px;height:16px;border-radius:4px;font-size:9px;">
                                        ${(proj?.name ?? '项').slice(0, 1)}
                                      </span>
                                      ${proj?.name ?? '项目'} · 第 ${Math.max(1, r.current_round)} 轮 · ${formatRelativeTime(r.updated_at)}
                                    </div>
                                  </div>
                                  <button
                                    class="btn btn-outline btn-sm"
                                    @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                                  >
                                    ${mxIcon('eye', 14)} 预览
                                  </button>
                                  <button
                                    class="btn btn-primary btn-sm"
                                    @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                                  >
                                    去验收
                                  </button>
                                </li>
                              `;
                            })}
                          </ul>
                        `}
                  </section>

                  <!-- 进行中需求 -->
                  <section class="card">
                    <div class="section-head">
                      <h2 class="section-title">进行中需求</h2>
                      <div class="seg">
                        ${(
                          [
                            { k: 'all', l: '全部' },
                            { k: 'developing', l: '开发中' },
                            { k: 'testing', l: '测试中' },
                            { k: 'failed', l: '失败' },
                          ] as const
                        ).map(
                          (f) => html`
                            <button
                              class=${this.reqFilter === f.k ? 'on' : ''}
                              @click=${() => {
                                this.reqFilter = f.k;
                              }}
                            >
                              ${f.l}
                            </button>
                          `
                        )}
                      </div>
                    </div>
                    <div class="table-wrap">
                      <table class="mx-table">
                        <thead>
                          <tr>
                            <th>需求</th>
                            <th>项目</th>
                            <th>状态</th>
                            <th>当前进展</th>
                            <th style="text-align:right;">更新</th>
                          </tr>
                        </thead>
                        <tbody>
                          ${inProgress.length === 0
                            ? html`<tr>
                                <td colspan="5" style="text-align:center;padding:28px;color:var(--mx-text-muted);">
                                  暂无进行中的需求
                                </td>
                              </tr>`
                            : inProgress.map((r) => {
                                const proj = this.projectById(r.project_id);
                                const meta = requirementStatusMeta(r.status);
                                return html`
                                  <tr
                                    style="cursor:pointer;"
                                    @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                                  >
                                    <td>
                                      <span class="mono" style="font-size:12px;color:var(--mx-text-faint);margin-right:6px;">#${r.seq_number}</span>
                                      <span style="font-weight:500;">${r.title}</span>
                                    </td>
                                    <td class="secondary">${proj?.name ?? '项目'}</td>
                                    <td>
                                      <span class="badge badge-${r.status}">
                                        <span class="dot ${r.status === 'developing' || r.status === 'testing' ? 'pulse' : ''}"></span>
                                        ${meta.label}
                                      </span>
                                    </td>
                                    <td class="mono" style="font-size:12px;color:${r.status === 'developing' ? 'var(--mx-ai)' : 'var(--mx-text-muted)'};">
                                      ${r.status === 'developing'
                                        ? html`<span class="caret">${r.branch_name} 编码中</span>`
                                        : r.branch_name}
                                    </td>
                                    <td style="text-align:right;font-size:12px;" class="muted">
                                      ${formatRelativeTime(r.updated_at)}
                                    </td>
                                  </tr>
                                `;
                              })}
                        </tbody>
                      </table>
                    </div>
                  </section>
                </div>

                <!-- 右列：AI 正在工作 (.ai-flow) + 最近部署 -->
                <div style="display:flex;flex-direction:column;gap:20px;">
                  <section class="card ${activeJobs.length > 0 ? 'ai-flow' : ''}">
                    <div class="section-head">
                      <div style="display:flex;align-items:center;gap:8px;">
                        <span class="tile tile-violet tile-sm">${mxIcon('sparkles', 14)}</span>
                        <h2 class="section-title">AI 正在工作</h2>
                      </div>
                      <span style="display:inline-flex;align-items:center;gap:6px;font-size:12px;font-weight:500;color:#7c3aed;">
                        ${activeJobs.length > 0 ? html`<span class="dot pulse"></span>` : null}
                        ${activeJobs.length} 个运行中
                      </span>
                    </div>
                    <div style="padding:14px;display:flex;flex-direction:column;gap:10px;">
                      ${activeJobs.length === 0
                        ? html`<div style="padding:16px 8px;text-align:center;font-size:12.5px;color:var(--mx-text-muted);">
                            AI Worker 空闲待命中
                          </div>`
                        : activeJobs.slice(0, 4).map(
                            (j) => html`
                              <div class="ai-job-card" style="cursor:pointer;" @click=${() => appState.navigate('/jobs')}>
                                <div style="display:flex;justify-content:space-between;font-size:13px;">
                                  <span style="font-weight:500;" class="truncate">${j.title}</span>
                                  <span class="mono muted" style="font-size:12px;">${j.progress}%</span>
                                </div>
                                <div class="mono" style="margin-top:6px;font-size:12px;color:var(--mx-ai);">
                                  <span class="caret">${j.kind.toUpperCase()} 流水线执行中</span>
                                </div>
                              </div>
                            `
                          )}
                    </div>
                  </section>

                  <section class="card">
                    <div class="section-head">
                      <h2 class="section-title">最近部署</h2>
                      <button class="btn btn-ghost btn-sm" style="color:var(--mx-primary);" @click=${() => appState.navigate('/projects')}>
                        全部
                      </button>
                    </div>
                    ${recentDeploys.length === 0
                      ? html`<div style="padding:24px;text-align:center;font-size:13px;color:var(--mx-text-muted);">暂无部署记录</div>`
                      : html`
                          <ul class="row-list">
                            ${recentDeploys.slice(0, 5).map((dep) => {
                              const proj = this.projectById(dep.project_id);
                              const ok = dep.status === 'active';
                              return html`
                                <li
                                  style="cursor:pointer;padding:12px 18px;"
                                  @click=${() => appState.navigate(`/projects/${dep.project_id}/deployments`)}
                                >
                                  <span class="tile ${ok ? 'tile-emerald' : 'tile-rose'} tile-sm">
                                    ${mxIcon(ok ? 'check' : 'warn', 14)}
                                  </span>
                                  <div style="min-width:0;flex:1;">
                                    <div style="font-size:13.5px;font-weight:500;">
                                      ${proj?.name ?? '项目'}
                                      <span class="mono muted" style="font-size:12px;font-weight:400;margin-left:4px;">${dep.version_tag}</span>
                                    </div>
                                    <div style="font-size:12px;color:var(--mx-text-muted);">
                                      槽位 ${dep.slot || 'blue'} · ${formatRelativeTime(dep.created_at)}
                                    </div>
                                  </div>
                                  <span style="color:var(--mx-text-faint);">${mxIcon('external', 14)}</span>
                                </li>
                              `;
                            })}
                          </ul>
                        `}
                  </section>
                </div>
              </div>
            `
          : null}
    `;
  }
}
