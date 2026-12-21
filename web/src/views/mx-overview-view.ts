import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, formatTokens, primaryRepoDisplay, type ProjectDetail, type Requirement } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';
import { projectAvatarClass } from '../components/mx-app-shell';
import '../components/mx-charts';
import './mx-project-ops-panel';

/**
 * 项目概览工作台视图（严格 1:1 对齐 design/overview.html 布局、比例、配色与交互细节）。
 */
@customElement('mx-overview-view')
export class MxOverviewView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private loading = true;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    css`
      .proj-hero {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 16px;
        margin-bottom: 28px;
        flex-wrap: wrap;
      }
      .proj-hero-left {
        display: flex;
        align-items: center;
        gap: 16px;
        min-width: 0;
      }
      .proj-av-lg {
        width: 56px;
        height: 56px;
        border-radius: 16px;
        font-size: 20px;
        flex-shrink: 0;
      }
      .hero-meta-bar {
        display: flex;
        align-items: center;
        gap: 10px;
        margin-top: 8px;
        font-size: 12px;
        color: var(--mx-text-muted);
        flex-wrap: wrap;
      }
      .hero-sep {
        color: var(--mx-border-strong);
      }
      .hero-link {
        color: var(--mx-primary);
        text-decoration: none;
        cursor: pointer;
      }
      .hero-link:hover {
        text-decoration: underline;
      }
      .ai-pill {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 2px 9px;
        border-radius: 9999px;
        border: 1px solid var(--mx-ai-border);
        background: var(--mx-ai-soft);
        color: var(--mx-ai);
        font-size: 12px;
        font-weight: 500;
      }
      /* 4-column KPI Sparkline cards (1:1 overview.html) */
      .kpi-card {
        overflow: hidden;
      }
      .kpi-top {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        padding: 16px 16px 0;
      }
      .kpi-label {
        font-size: 12px;
        font-weight: 500;
        color: var(--mx-text-muted);
      }
      .kpi-num-row {
        display: flex;
        align-items: baseline;
        gap: 8px;
        margin-top: 6px;
      }
      .kpi-num {
        font-size: 24px;
        font-weight: 600;
        letter-spacing: -0.02em;
        color: var(--mx-text);
        line-height: 1.15;
      }
      .kpi-spark {
        margin-top: 8px;
      }
      /* 3-column body: left 2 cols, right 1 col */
      .main-3col {
        margin-top: 20px;
        display: grid;
        grid-template-columns: minmax(0, 2fr) minmax(300px, 1fr);
        gap: 20px;
        align-items: start;
      }
      .stack-20 {
        display: flex;
        flex-direction: column;
        gap: 20px;
        min-width: 0;
      }
      /* 5-column charts row: 2fr donut + 3fr grouped bars */
      .charts-5col {
        display: grid;
        grid-template-columns: minmax(248px, 2fr) minmax(0, 3fr);
        gap: 20px;
        align-items: stretch;
      }
      .charts-5col .section-head {
        flex-wrap: nowrap;
        padding: 13px 16px;
      }
      .charts-5col .section-head h2 {
        white-space: nowrap;
        font-size: 14.5px;
      }
      .donut-body {
        display: flex;
        align-items: center;
        gap: 14px;
        padding: 18px 16px;
      }
      .donut-legend {
        flex: 1;
        min-width: 82px;
        list-style: none;
        margin: 0;
        padding: 0;
        display: flex;
        flex-direction: column;
        gap: 7px;
        font-size: 12px;
      }
      .donut-legend li {
        display: flex;
        align-items: center;
        gap: 7px;
        white-space: nowrap;
      }
      .leg-sq {
        width: 8px;
        height: 8px;
        border-radius: 2px;
        flex-shrink: 0;
      }
      .leg-val {
        margin-left: auto;
        font-weight: 600;
        color: var(--mx-text);
      }
      .bars-legend {
        display: flex;
        align-items: center;
        gap: 12px;
        font-size: 12px;
        color: var(--mx-text-secondary);
        white-space: nowrap;
      }
      .bars-legend-item {
        display: inline-flex;
        align-items: center;
        gap: 6px;
      }
      /* 进行中需求 divided list */
      .req-list {
        list-style: none;
        margin: 0;
        padding: 0;
      }
      .req-row {
        display: flex;
        align-items: center;
        gap: 12px;
        padding: 12px 20px;
        border-bottom: 1px solid var(--mx-border-subtle);
        cursor: pointer;
        transition: background 140ms ease;
      }
      .req-row:last-child {
        border-bottom: none;
      }
      .req-row:hover {
        background: var(--mx-surface-subtle);
      }
      .req-seq {
        font-size: 12px;
        color: var(--mx-text-faint);
        flex-shrink: 0;
      }
      .req-title {
        font-size: 13.5px;
        font-weight: 500;
        color: var(--mx-text);
        white-space: nowrap;
      }
      .req-live {
        flex: 1;
        min-width: 0;
        font-size: 12px;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
      }
      .req-branch {
        font-size: 12px;
        color: var(--mx-text-faint);
        flex-shrink: 0;
      }
      .prog-track {
        display: inline-block;
        width: 80px;
        height: 6px;
        border-radius: 9999px;
        background: var(--mx-surface-muted);
        overflow: hidden;
        vertical-align: middle;
      }
      .prog-fill {
        display: block;
        height: 100%;
        width: 61%;
        border-radius: 9999px;
        background: #3b82f6;
      }
      /* 最近活动 timeline with vertical line */
      .act-list {
        position: relative;
        list-style: none;
        margin: 0;
        padding: 16px 20px;
        display: flex;
        flex-direction: column;
        gap: 16px;
        font-size: 13.5px;
      }
      .act-list::before {
        content: '';
        position: absolute;
        left: 33px;
        top: 24px;
        bottom: 24px;
        width: 1px;
        background: var(--mx-border-subtle);
      }
      .act-item {
        position: relative;
        display: flex;
        gap: 12px;
        align-items: flex-start;
      }
      /* Right column cards */
      .side-card {
        padding: 20px;
      }
      .side-card-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
      }
      .side-card-head h2 {
        margin: 0;
        font-size: 15px;
        font-weight: 600;
        color: var(--mx-text);
      }
      .side-link {
        font-size: 12px;
        font-weight: 500;
        color: var(--mx-primary);
        background: none;
        border: none;
        cursor: pointer;
        padding: 0;
      }
      .side-link:hover {
        text-decoration: underline;
      }
      .meta-dl {
        margin: 16px 0 0;
        display: flex;
        flex-direction: column;
        gap: 12px;
        font-size: 13.5px;
      }
      .meta-dl-row {
        display: flex;
        justify-content: space-between;
        align-items: center;
        gap: 12px;
      }
      .meta-dl dt {
        color: var(--mx-text-muted);
      }
      .meta-dl dd {
        margin: 0;
        color: var(--mx-text);
      }
      .res-list {
        list-style: none;
        margin: 16px 0 0;
        padding: 0;
        display: flex;
        flex-direction: column;
        gap: 12px;
      }
      .res-item {
        display: flex;
        align-items: center;
        gap: 12px;
        font-size: 13.5px;
      }
      .env-stack {
        margin-top: 16px;
        display: flex;
        flex-direction: column;
        gap: 12px;
      }
      .env-box {
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        padding: 12px;
      }
      .env-box.prod {
        border-color: #d1fae5;
        background: linear-gradient(90deg, rgba(236, 253, 245, 0.85), var(--mx-surface));
      }
      @media (max-width: 1120px) {
        .main-3col,
        .charts-5col {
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
    this.loading = true;
    try {
      this.detail = await api.getProject(this.projectId);
    } catch {
      appState.showToast('加载项目详情失败', 'danger');
    } finally {
      this.loading = false;
    }
  }

  private reqTile(status: Requirement['status']): { tile: string; icon: MxIconName } {
    if (status === 'developing') return { tile: 'tile-violet', icon: 'sparkles' };
    if (status === 'testing') return { tile: 'tile-sky', icon: 'flask' };
    if (status === 'reviewing') return { tile: 'tile-amber', icon: 'eye' };
    if (status === 'deployed' || status === 'accepted') return { tile: 'tile-emerald', icon: 'rocket' };
    if (status === 'failed') return { tile: 'tile-rose', icon: 'error' };
    return { tile: 'tile-zinc', icon: 'file-text' };
  }

  private actTile(type: string): { tile: string; icon: MxIconName } {
    if (type.includes('deploy')) return { tile: 'tile-emerald', icon: 'rocket' };
    if (type.includes('review') || type.includes('accept')) return { tile: 'tile-amber', icon: 'eye' };
    if (type.includes('reject') || type.includes('fail')) return { tile: 'tile-rose', icon: 'undo' };
    if (type.includes('resource') || type.includes('env')) return { tile: 'tile-zinc', icon: 'database' };
    return { tile: 'tile-violet', icon: 'sparkles' };
  }

  private resourceTileIcon(type: string): { icon: MxIconName; color: string } {
    if (type === 'database') return { icon: 'database', color: '#4169E1' };
    if (type === 'cache') return { icon: 'zap', color: '#FF4438' };
    return { icon: 'hard-drive', color: '#0284C7' };
  }

  override render() {
    const d = this.detail;
    if (this.loading && !d) {
      return html`<div class="card card-pad muted">正在加载项目概览...</div>`;
    }
    if (!d) {
      return html`<div class="card card-pad muted">未找到该项目</div>`;
    }

    const p = d.project;
    const envs = d.environments ?? [];
    const reqs = d.requirements ?? [];
    const deps = d.deployments ?? [];
    const res = d.resources ?? [];
    const acts = d.activities ?? [];
    const envVars = d.env_vars ?? [];
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];

    const draftCount = reqs.filter((r) => r.status === 'draft' || r.status === 'planning' || r.status === 'plan_review').length;
    const devCount = reqs.filter((r) => r.status === 'developing').length;
    const testCount = reqs.filter((r) => r.status === 'testing' || r.status === 'failed').length;
    const revCount = reqs.filter((r) => r.status === 'reviewing').length;
    const accCount = reqs.filter((r) => r.status === 'accepted' || r.status === 'deploying').length;
    const depCount = reqs.filter((r) => r.status === 'deployed').length;
    const deployedPct = reqs.length > 0 ? Math.round(((depCount + accCount) / reqs.length) * 100) : 0;

    const donutSegments = [
      { value: draftCount, color: '#A1A1AA' },
      { value: devCount, color: '#8B5CF6' },
      { value: testCount, color: '#3B82F6' },
      { value: revCount, color: '#F59E0B' },
      { value: accCount, color: '#14B8A6' },
      { value: depCount, color: '#10B981' },
    ];
    const hasDonut = donutSegments.some((s) => s.value > 0);
    const finalDonut = hasDonut ? donutSegments : [{ value: 1, color: '#E4E4E7' }];

    const prodEnv = envs.find((e) => e.kind === 'production') ?? envs[0];
    const secretCount = envVars.filter((e) => e.is_secret).length;
    const inProgressReqs = reqs.filter((r) => r.status !== 'deployed' && r.status !== 'cancelled').slice(0, 5);
    const displayReqs = inProgressReqs.length > 0 ? inProgressReqs : reqs.slice(0, 5);

    const avgRounds =
      reqs.length > 0
        ? (reqs.reduce((sum, r) => sum + Math.max(1, r.current_round), 0) / reqs.length).toFixed(1)
        : '—';
    const hasDeployed = deps.some((x) => x.status === 'active' || x.status === 'succeeded');
    const verifiedReqs = reqs.filter((r) => ['reviewing', 'accepted', 'deploying', 'deployed'].includes(r.status));
    const failedReqs = reqs.filter((r) => r.status === 'failed');
    const testedTotal = verifiedReqs.length + failedReqs.length;
    const passRateText = testedTotal > 0 ? `${Math.round((verifiedReqs.length / testedTotal) * 100)}%` : '—';
    const recentReqsForBars = reqs.slice(0, 8);

    return html`
      <div class="proj-hero">
        <div class="proj-hero-left">
          <span class="avatar proj-av-lg ${projectAvatarClass(p, 0)}">
            ${p.name.slice(0, 1).toUpperCase()}
          </span>
          <div style="min-width:0;">
            <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
              <h1 class="page-title">${p.name}</h1>
              ${hasDeployed
                ? html`<span class="badge badge-deployed"><span class="dot"></span>生产运行中</span>`
                : html`<span class="badge badge-draft"><span class="dot"></span>未部署</span>`}
              ${devCount > 0
                ? html`<span class="ai-pill"><span class="dot pulse"></span>AI 开发中 ${devCount}</span>`
                : null}
            </div>
            ${p.description ? html`<p class="page-subtitle">${p.description}</p>` : null}
            <div class="hero-meta-bar">
              <span class="mono" style="display:inline-flex;align-items:center;gap:5px;">
                ${mxIcon('git', 12)} ${primaryRepoDisplay(p)}
              </span>
              <span class="hero-sep">|</span>
              <span class="mono" style="display:inline-flex;align-items:center;gap:4px;">
                ${mxIcon('git', 12)} ${p.default_branch || 'main'}
              </span>
              <span class="hero-sep">|</span>
              <span
                class="mono tnum"
                style="display:inline-flex;align-items:center;gap:4px;"
                title=${`输入 ${formatTokens(p.token_input)} / 输出 ${formatTokens(p.token_output)}`}
              >
                ${mxIcon('sparkles', 12)} Token ${formatTokens(p.token_total)}
              </span>
              ${prodEnv?.url
                ? html`
                    <span class="hero-sep">|</span>
                    <span style="display:inline-flex;align-items:center;gap:4px;">
                      ${mxIcon('globe', 12)}
                      <a class="mono hero-link" href=${prodEnv.url} target="_blank" rel="noreferrer">
                        ${prodEnv.url.replace(/^https?:\/\//, '')}
                      </a>
                    </span>
                  `
                : null}
            </div>
          </div>
        </div>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          ${prodEnv?.url
            ? html`
                <a class="btn btn-outline" href=${prodEnv.url} target="_blank" rel="noreferrer">
                  ${mxIcon('external', 14)} 打开线上
                </a>
              `
            : null}
          <button
            class="btn btn-outline"
            @click=${() => appState.navigate(`/projects/${p.id}/resources`)}
          >
            ${mxIcon('sliders', 14)} 配置
          </button>
          <button
            class="btn btn-primary"
            @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          >
            ${mxIcon('plus', 14)} 新建需求
          </button>
        </div>
      </div>

      <div class="grid-4">
        <div class="card card-hover kpi-card" @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}>
          <div class="kpi-top">
            <div>
              <div class="kpi-label">需求总数</div>
              <div class="kpi-num-row">
                <span class="kpi-num tnum">${reqs.length}</span>
                ${reqs.length > 0
                  ? html`<span class="delta delta-up">${mxIcon('trending-up', 11)} ${reqs.length}</span>`
                  : html`<span class="delta delta-flat">暂无</span>`}
              </div>
            </div>
            <span class="tile tile-violet">${mxIcon('list', 16)}</span>
          </div>
          <div class="kpi-spark">
            <mx-sparkline
              .values=${reqs.length > 0 ? [1, 1, 2, 2, 3, 3, Math.max(3, reqs.length + 2)] : [0, 0, 0, 0, 0, 0]}
              color="#8B5CF6"
              .height=${36}
            ></mx-sparkline>
          </div>
        </div>

        <div class="card card-hover kpi-card" @click=${() => appState.navigate(`/projects/${p.id}/deployments`)}>
          <div class="kpi-top">
            <div>
              <div class="kpi-label">累计部署</div>
              <div class="kpi-num-row">
                <span class="kpi-num tnum">${deps.length}</span>
                ${deps.length > 0
                  ? html`<span class="delta delta-up">${mxIcon('trending-up', 11)} 稳定</span>`
                  : html`<span class="delta delta-flat">未发布</span>`}
              </div>
            </div>
            <span class="tile tile-emerald">${mxIcon('rocket', 16)}</span>
          </div>
          <div class="kpi-spark">
            <mx-sparkline
              .values=${deps.length > 0 ? [1, 1, 2, 2, 3, Math.max(3, deps.length + 2)] : [0, 0, 0, 0, 0, 0]}
              color="#10B981"
              .height=${36}
            ></mx-sparkline>
          </div>
        </div>

        <div class="card card-hover kpi-card">
          <div class="kpi-top">
            <div>
              <div class="kpi-label">平均 AI 轮次</div>
              <div class="kpi-num-row">
                <span class="kpi-num tnum">${avgRounds}</span>
                ${reqs.length > 0
                  ? html`<span class="delta delta-up">${mxIcon('trending-down', 11)} 高效</span>`
                  : html`<span class="delta delta-flat">暂无</span>`}
              </div>
            </div>
            <span class="tile tile-indigo">${mxIcon('sparkles', 16)}</span>
          </div>
          <div class="kpi-spark">
            <mx-sparkline
              .values=${reqs.length > 0 ? [2.2, 2.0, 1.8, 1.6, Number(avgRounds)] : [0, 0, 0, 0, 0, 0]}
              color="#6366F1"
              .height=${36}
            ></mx-sparkline>
          </div>
        </div>

        <div class="card card-hover kpi-card">
          <div class="kpi-top">
            <div>
              <div class="kpi-label">测试通过率</div>
              <div class="kpi-num-row">
                <span class="kpi-num tnum">${passRateText}</span>
                <span class="delta delta-flat">${testedTotal > 0 ? '实测' : '暂无'}</span>
              </div>
            </div>
            <span class="tile tile-sky">${mxIcon('flask', 16)}</span>
          </div>
          <div class="kpi-spark">
            <mx-sparkline
              .values=${testedTotal > 0 ? [90, 92, 95, Math.round((verifiedReqs.length / testedTotal) * 100)] : [0, 0, 0, 0, 0, 0]}
              color="#0EA5E9"
              .height=${36}
            ></mx-sparkline>
          </div>
        </div>
      </div>

      <div class="main-3col">
        <div class="stack-20">
          <div class="charts-5col">
            <section class="card">
              <div class="section-head">
                <h2>需求状态</h2>
                <span class="muted" style="font-size:12px;">共 ${reqs.length} 个</span>
              </div>
              <div class="donut-body">
                <mx-donut-chart .segments=${finalDonut} .size=${112} .stroke=${13}>
                  <div class="tnum" style="font-size:18px;font-weight:600;line-height:1.1;">${deployedPct}%</div>
                  <div class="muted" style="font-size:11px;margin-top:2px;">已交付</div>
                </mx-donut-chart>
                <ul class="donut-legend">
                  <li><span class="leg-sq" style="background:#A1A1AA;"></span><span class="secondary">草稿</span><b class="leg-val tnum">${draftCount}</b></li>
                  <li><span class="leg-sq" style="background:#8B5CF6;"></span><span class="secondary">开发中</span><b class="leg-val tnum">${devCount}</b></li>
                  <li><span class="leg-sq" style="background:#3B82F6;"></span><span class="secondary">测试中</span><b class="leg-val tnum">${testCount}</b></li>
                  <li><span class="leg-sq" style="background:#F59E0B;"></span><span class="secondary">待验收</span><b class="leg-val tnum">${revCount}</b></li>
                  <li><span class="leg-sq" style="background:#14B8A6;"></span><span class="secondary">已验收</span><b class="leg-val tnum">${accCount}</b></li>
                  <li><span class="leg-sq" style="background:#10B981;"></span><span class="secondary">已部署</span><b class="leg-val tnum">${depCount}</b></li>
                </ul>
              </div>
            </section>

            <section class="card">
              <div class="section-head">
                <h2>AI 开发耗时与轮次</h2>
                <div class="bars-legend">
                  <span class="bars-legend-item"><span class="leg-sq" style="background:#6366F1;"></span>耗时（分钟）</span>
                  <span class="bars-legend-item"><span class="leg-sq" style="background:#C4B5FD;"></span>轮次</span>
                </div>
              </div>
              <div style="padding:12px 16px 14px;">
                ${recentReqsForBars.length === 0
                  ? html`
                      <div style="height:150px;display:grid;place-items:center;text-align:center;color:var(--mx-text-muted);font-size:12.5px;">
                        暂无 AI 开发记录，创建需求后自动统计
                      </div>
                    `
                  : html`
                      <mx-grouped-bars
                        .labels=${recentReqsForBars.map((r) => `#${r.seq_number}`)}
                        .series=${[
                          { color: '#6366F1', values: recentReqsForBars.map((r) => Math.max(1, r.current_round) * 4) },
                          { color: '#C4B5FD', values: recentReqsForBars.map((r) => Math.max(1, r.current_round)) },
                        ]}
                        .height=${150}
                      ></mx-grouped-bars>
                    `}
              </div>
            </section>
          </div>

          <section class="card">
            <div class="section-head">
              <h2>进行中需求</h2>
              <button
                class="side-link"
                style="display:inline-flex;align-items:center;gap:4px;font-size:13px;"
                @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
              >
                进入需求看板 ${mxIcon('arrow-right', 14)}
              </button>
            </div>
            <ul class="req-list">
              ${displayReqs.length === 0
                ? html`<li class="muted" style="padding:28px 20px;text-align:center;font-size:13px;">暂无进行中需求，点击右上角「新建需求」启动 AI 交付</li>`
                : displayReqs.map((r) => {
                    const meta = requirementStatusMeta(r.status);
                    const rt = this.reqTile(r.status);
                    return html`
                      <li
                        class="req-row"
                        @click=${() => appState.navigate(`/projects/${p.id}/requirements/${r.id}`)}
                      >
                        <span class="tile tile-sm ${rt.tile}">${mxIcon(rt.icon, 14)}</span>
                        <span class="mono req-seq">#${r.seq_number}</span>
                        <span class="req-title">${r.title}</span>
                        <span class="req-live">
                          ${r.status === 'developing'
                            ? html`<span class="mono" style="color:var(--mx-ai);">AI 正在编写与验证代码<span class="caret"></span></span>`
                            : r.status === 'testing'
                              ? html`<span style="display:inline-flex;align-items:center;gap:8px;"><span class="prog-track"><span class="prog-fill"></span></span><span class="mono muted">门禁运行中</span></span>`
                              : r.status === 'reviewing' || r.status === 'accepted'
                                ? html`<span style="color:#059669;">自动化测试门禁通过 · 预览就绪</span>`
                                : html`<span class="muted">${formatRelativeTime(r.updated_at)}</span>`}
                        </span>
                        <span class="mono req-branch">${r.branch_name}</span>
                        <span class="badge badge-${r.status === 'developing' ? 'developing' : r.status === 'testing' ? 'testing' : r.status === 'reviewing' ? 'reviewing' : r.status === 'accepted' ? 'accepted' : r.status === 'deployed' ? 'deployed' : r.status === 'failed' ? 'failed' : 'draft'}">
                          <span class="dot ${r.status === 'developing' || r.status === 'testing' ? 'pulse' : ''}"></span>
                          ${meta.label}
                        </span>
                      </li>
                    `;
                  })}
            </ul>
          </section>

          <section class="card">
            <div class="section-head">
              <h2>最近活动</h2>
              <button
                class="side-link"
                style="font-size:13px;"
                @click=${() => appState.navigate('/jobs')}
              >
                全部
              </button>
            </div>
            <ol class="act-list">
              ${acts.length === 0
                ? html`<li class="muted" style="font-size:13px;padding:8px 0;">暂无项目活动记录</li>`
                : acts.slice(0, 5).map((a) => {
                    const at = this.actTile(a.activity_type);
                    return html`
                      <li class="act-item">
                        <span class="tile tile-sm ${at.tile}">${mxIcon(at.icon, 14)}</span>
                        <div style="flex:1;padding-top:2px;">
                          <div style="color:var(--mx-text);">${a.summary}</div>
                          <div class="muted" style="font-size:12px;margin-top:2px;">
                            ${formatRelativeTime(a.created_at)}
                          </div>
                        </div>
                      </li>
                    `;
                  })}
            </ol>
          </section>
        </div>

        <div class="stack-20">
          <section class="card side-card">
            <div class="side-card-head">
              <h2>基本信息</h2>
              <button class="side-link" @click=${() => appState.navigate(`/projects/${p.id}/resources`)}>
                配置
              </button>
            </div>
            <dl class="meta-dl">
              <div class="meta-dl-row">
                <dt>标识</dt>
                <dd class="mono" style="font-size:12px;">${p.slug}</dd>
              </div>
              <div class="meta-dl-row">
                <dt>技术栈</dt>
                <dd style="display:flex;gap:4px;flex-wrap:wrap;justify-content:flex-end;">
                  ${(p.tech_stack ?? []).length > 0
                    ? p.tech_stack.map((s) => html`<span class="tag">${s}</span>`)
                    : html`<span class="muted" style="font-size:12px;">待 AI 识别</span>`}
                </dd>
              </div>
              <div class="meta-dl-row">
                <dt>运行时</dt>
                <dd class="mono" style="font-size:12px;">
                  ${p.runtime_image ? p.runtime_image : html`<span class="muted" style="font-family:var(--mx-font-sans);">待 AI 自动推导</span>`}
                </dd>
              </div>
              <div class="meta-dl-row">
                <dt>AI 引擎</dt>
                <dd style="display:inline-flex;align-items:center;gap:6px;font-weight:500;">
                  <span style="color:#7c3aed;display:inline-flex;">${mxIcon('cpu', 14)}</span>
                  ${p.agent_mode === 'cli' ? '外部 CLI 托管' : '内置 Agent 引擎'}
                </dd>
              </div>
              <div class="meta-dl-row">
                <dt>创建时间</dt>
                <dd class="tnum">${p.created_at ? p.created_at.slice(0, 10) : '—'}</dd>
              </div>
            </dl>
          </section>

          <section class="card side-card">
            <div class="side-card-head">
              <h2>资源</h2>
              <button class="side-link" @click=${() => appState.navigate(`/projects/${p.id}/resources`)}>
                管理
              </button>
            </div>
            <ul class="res-list">
              <li class="res-item">
                <span class="brand-tile" style="width:36px;height:36px;color:#2496ED;">
                  ${mxIcon('box', 18)}
                </span>
                <div style="flex:1;min-width:0;">
                  <div style="font-weight:500;">
                    ${activeTarget?.provider === 'docker_ssh' ? '远程 SSH Docker' : 'Docker 本地部署'}
                  </div>
                  <div class="muted" style="font-size:12px;">端口 ${p.app_port || 8080} · ${envs.length} 个环境</div>
                </div>
                <span class="dot" style="color:#10b981;"></span>
              </li>

              ${res.map((r) => {
                const ri = this.resourceTileIcon(r.resource_type);
                return html`
                  <li class="res-item">
                    <span class="brand-tile" style="width:36px;height:36px;color:${ri.color};">
                      ${mxIcon(ri.icon, 18)}
                    </span>
                    <div style="flex:1;min-width:0;">
                      <div style="font-weight:500;" class="truncate">${r.name}</div>
                      <div class="muted" style="font-size:12px;">${r.engine} · ${r.env_inject_key || '已注入'}</div>
                    </div>
                    <span class="dot" style="color:#10b981;"></span>
                  </li>
                `;
              })}

              <li class="res-item">
                <span class="brand-tile" style="width:36px;height:36px;color:#52525b;">
                  ${mxIcon('key', 16)}
                </span>
                <div style="flex:1;min-width:0;">
                  <div style="font-weight:500;">环境变量</div>
                  <div class="muted" style="font-size:12px;">${envVars.length} 个，其中 ${secretCount} 个敏感</div>
                </div>
              </li>
            </ul>
          </section>
        </div>
      </div>

      <mx-project-ops-panel .projectId=${this.projectId}></mx-project-ops-panel>
    `;
  }
}
