import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, type Job, type TokenSummary } from '../api/client';
import { appState, formatLocalTime, formatRelativeTime, formatTokens } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/pine-charts';
import '../components/pine-empty-state';

/**
 * 用量统计视图：集中呈现当前组织的 Token 消耗概览、近 7 天趋势、平均任务耗时、阶段分布与调用明细。
 */
@customElement('pine-stats-view')
export class PineStatsView extends LitElement {
  @state() private tokenSummary: TokenSummary | null = null;
  @state() private jobs: Job[] = [];
  @state() private loading = true;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .stats-stack {
        display: flex;
        flex-direction: column;
        gap: 20px;
        padding-bottom: 48px;
      }
      .kpi-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 16px;
      }
      .kpi-card {
        display: flex;
        flex-direction: column;
        justify-content: space-between;
        overflow: hidden;
      }
      .kpi-body {
        padding: 18px 20px 10px;
      }
      .kpi-head {
        display: flex;
        align-items: center;
        gap: 10px;
      }
      .kpi-title {
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-text-secondary);
      }
      .kpi-val {
        font-size: 26px;
        font-weight: 700;
        line-height: 1.15;
        letter-spacing: -0.02em;
        color: var(--pine-text);
        margin: 12px 0 4px;
      }
      .kpi-sub {
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .kpi-spark {
        padding: 0 12px 10px;
      }
      .num-col {
        text-align: right;
        white-space: nowrap;
      }
      table.pine-table th.num-col {
        text-align: right;
      }
      .bar-cell {
        min-width: 110px;
      }
      .bar-track {
        height: 6px;
        border-radius: 9999px;
        background: var(--pine-surface-muted);
        overflow: hidden;
      }
      .bar-fill {
        height: 100%;
        border-radius: 9999px;
        background: var(--pine-primary);
        transition: width 200ms ease;
      }
      .bar-fill.ai {
        background: var(--pine-ai);
      }
      .share-wrap {
        display: flex;
        align-items: center;
        gap: 8px;
      }
      .share-pct {
        font-size: 11.5px;
        color: var(--pine-text-muted);
        min-width: 38px;
        text-align: right;
      }
      .model-cell {
        display: flex;
        align-items: center;
        gap: 6px;
        min-width: 0;
      }
      .provider-tag {
        font-size: 11px;
        padding: 1px 6px;
        border-radius: 5px;
        background: var(--pine-surface-muted);
        color: var(--pine-text-muted);
        border: 1px solid var(--pine-border-subtle);
        flex-shrink: 0;
      }
      .model-name {
        font-size: 12.5px;
        color: var(--pine-text);
      }
      .header-meta {
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      @media (max-width: 900px) {
        .kpi-grid {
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
    void this.load();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  private async load(): Promise<void> {
    this.loading = true;
    await appState.ready;
    try {
      const canTokenStats = appState.can('tokens:read');
      const [summary, jobs] = await Promise.all([
        canTokenStats ? api.getTokenSummary().catch(() => null) : Promise.resolve(null),
        api.listJobs().catch(() => [] as Job[]),
      ]);
      this.tokenSummary = summary ?? null;
      appState.tokenSummary = this.tokenSummary;
      this.jobs = jobs ?? [];
    } catch {
      appState.showToast('加载用量统计失败', 'danger');
    } finally {
      this.loading = false;
    }
  }

  private phaseLabel(phase: string): string {
    const names: Record<string, string> = {
      analyze: '需求分析',
      develop: 'AI 编码',
      verify: '人工验收',
      deploy: '发布上线',
      clarify: '需求澄清',
      assistant: '智能助手',
      style: '风格分析',
      diagnose: '故障诊断',
      ui_review: '界面审查',
    };
    return names[phase] ?? (phase || '其他');
  }

  private formatDuration(sec: number): string {
    if (sec <= 0) return '—';
    if (sec < 60) return `${sec}s`;
    return `${Math.floor(sec / 60)}m ${sec % 60}s`;
  }

  override render() {
    const canTokenStats = appState.can('tokens:read');
    const summary = this.tokenSummary;
    const trend = summary?.daily_trend ?? [];
    const weekTokens = trend.reduce((sum, d) => sum + d.token_total, 0);
    const weekCalls = trend.reduce((sum, d) => sum + (d.calls ?? 0), 0);
    const maxDailyTokens = Math.max(...trend.map((d) => d.token_total), 1);

    const tokenSpark = trend.length > 0 ? trend.map((d) => d.token_total) : [0, 0, 0, 0, 0, 0, 0];
    const callSpark = trend.length > 0 ? trend.map((d) => d.calls ?? 0) : [0, 0, 0, 0, 0, 0, 0];

    const sevenDaysAgo = Date.now() - 7 * 24 * 3600 * 1000;
    const completedRecent = this.jobs.filter(
      (j) => j.started_at && j.finished_at && new Date(j.created_at).getTime() >= sevenDaysAgo
    );
    const recentDurs = completedRecent.map((j) =>
      Math.max(
        1,
        Math.round((new Date(j.finished_at!).getTime() - new Date(j.started_at!).getTime()) / 1000)
      )
    );
    const avgSec =
      recentDurs.length > 0
        ? Math.round(recentDurs.reduce((a, b) => a + b, 0) / recentDurs.length)
        : 0;
    const avgLabel = recentDurs.length === 0 ? '—' : this.formatDuration(avgSec);

    // 按近 7 天日期分桶计算每日平均耗时，确保耗时趋势与自然日严格对齐。
    const durByDay = new Map<string, { sum: number; count: number }>();
    for (const j of completedRecent) {
      const day = new Date(j.created_at).toISOString().slice(0, 10);
      const sec = Math.max(
        1,
        Math.round((new Date(j.finished_at!).getTime() - new Date(j.started_at!).getTime()) / 1000)
      );
      const cur = durByDay.get(day) ?? { sum: 0, count: 0 };
      cur.sum += sec;
      cur.count += 1;
      durByDay.set(day, cur);
    }
    const durSpark =
      trend.length > 0
        ? trend.map((d) => {
            const b = durByDay.get(d.date);
            return b && b.count > 0 ? Math.round(b.sum / b.count) : 0;
          })
        : [0, 0, 0, 0, 0, 0, 0];

    const phaseTotalTokens = (summary?.by_phase ?? []).reduce((s, p) => s + p.token_total, 0) || 1;

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">用量统计</h1>
        </div>
        <div style="display:flex;align-items:center;gap:10px;">
          ${summary
            ? html`<span class="badge st-info tnum">${summary.period_start} 至 ${summary.period_end}</span>`
            : null}
          <button class="btn btn-outline btn-sm" ?disabled=${this.loading} @click=${() => this.load()}>
            ${pineIcon('refresh', 14)} 刷新
          </button>
        </div>
      </div>

      ${!canTokenStats
        ? html`
            <div class="card card-pad">
              <pine-empty-state compact icon="trending-up" title="当前角色无权查看组织用量统计"></pine-empty-state>
            </div>
          `
        : this.loading && !summary
          ? html`<div class="card card-pad muted">正在加载用量统计...</div>`
          : html`
              <div class="stats-stack">
                <div class="kpi-grid">
                  <section class="card kpi-card">
                    <div class="kpi-body">
                      <div class="kpi-head">
                        <span class="tile tile-sm tile-indigo">${pineIcon('trending-up', 15)}</span>
                        <span class="kpi-title">累计 Token 总量</span>
                      </div>
                      <div class="kpi-val tnum">
                        ${summary ? formatTokens(summary.total_tokens) : '—'}
                      </div>
                      <div class="kpi-sub tnum">
                        ${summary
                          ? `输入 ${formatTokens(summary.total_input)} · 输出 ${formatTokens(summary.total_output)}`
                          : '—'}
                      </div>
                    </div>
                    <div class="kpi-spark">
                      <pine-sparkline .values=${tokenSpark} color="var(--pine-primary)" .height=${38}></pine-sparkline>
                    </div>
                  </section>

                  <section class="card kpi-card">
                    <div class="kpi-body">
                      <div class="kpi-head">
                        <span class="tile tile-sm tile-violet">${pineIcon('sparkles', 15)}</span>
                        <span class="kpi-title">累计 AI 调用次数</span>
                      </div>
                      <div class="kpi-val tnum">
                        ${summary ? `${summary.call_count.toLocaleString('zh-CN')} 次` : '—'}
                      </div>
                      <div class="kpi-sub tnum">
                        近 7 天 ${weekCalls.toLocaleString('zh-CN')} 次 · ${formatTokens(weekTokens)} Token
                      </div>
                    </div>
                    <div class="kpi-spark">
                      <pine-sparkline .values=${callSpark} color="var(--pine-ai)" .height=${38}></pine-sparkline>
                    </div>
                  </section>

                  <section class="card kpi-card">
                    <div class="kpi-body">
                      <div class="kpi-head">
                        <span class="tile tile-sm tile-emerald">${pineIcon('jobs', 15)}</span>
                        <span class="kpi-title">近 7 天平均耗时</span>
                      </div>
                      <div class="kpi-val tnum">${avgLabel}</div>
                      <div class="kpi-sub tnum">
                        近 7 天完成 ${recentDurs.length} 次任务
                      </div>
                    </div>
                    <div class="kpi-spark">
                      <pine-sparkline .values=${durSpark} color="var(--pine-success)" .height=${38}></pine-sparkline>
                    </div>
                  </section>
                </div>

                <div class="grid-2" style="align-items:start;">
                  <section class="card">
                    <div class="section-head">
                      <h2>近 7 天 Token 趋势</h2>
                      <span class="header-meta tnum">合计 ${formatTokens(weekTokens)}</span>
                    </div>
                    <div class="table-wrap">
                      <table class="pine-table">
                        <thead>
                          <tr>
                            <th>日期</th>
                            <th class="num-col">调用</th>
                            <th class="num-col">输入</th>
                            <th class="num-col">输出</th>
                            <th class="num-col">合计</th>
                            <th class="bar-cell">趋势</th>
                          </tr>
                        </thead>
                        <tbody>
                          ${trend.length === 0
                            ? html`<tr><td colspan="6" class="muted" style="text-align:center;padding:24px;">暂无趋势数据</td></tr>`
                            : trend.map((d) => {
                                const pct = d.token_total > 0 ? Math.max(4, Math.round((d.token_total / maxDailyTokens) * 100)) : 0;
                                return html`
                                  <tr>
                                    <td class="mono tnum" style="font-size:12.5px;">${d.date}</td>
                                    <td class="num-col tnum muted">${d.calls ?? 0}</td>
                                    <td class="num-col tnum muted">${formatTokens(d.token_input)}</td>
                                    <td class="num-col tnum muted">${formatTokens(d.token_output)}</td>
                                    <td class="num-col tnum" style="font-weight:600;">${formatTokens(d.token_total)}</td>
                                    <td class="bar-cell">
                                      <div class="bar-track">
                                        <div class="bar-fill" style="width:${pct}%;"></div>
                                      </div>
                                    </td>
                                  </tr>
                                `;
                              })}
                        </tbody>
                      </table>
                    </div>
                  </section>

                  <section class="card">
                    <div class="section-head">
                      <h2>按执行阶段分布</h2>
                      <span class="header-meta tnum">共 ${(summary?.by_phase ?? []).length} 个阶段</span>
                    </div>
                    <div class="table-wrap">
                      <table class="pine-table">
                        <thead>
                          <tr>
                            <th>阶段</th>
                            <th class="num-col">调用</th>
                            <th class="num-col">输入 / 输出</th>
                            <th class="num-col">合计</th>
                            <th class="bar-cell">占比</th>
                          </tr>
                        </thead>
                        <tbody>
                          ${(summary?.by_phase ?? []).length === 0
                            ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:24px;">暂无阶段统计</td></tr>`
                            : (summary?.by_phase ?? []).map((p) => {
                                const pct = Math.round((p.token_total / phaseTotalTokens) * 1000) / 10;
                                const barW = p.token_total > 0 ? Math.max(4, Math.round((p.token_total / phaseTotalTokens) * 100)) : 0;
                                return html`
                                  <tr>
                                    <td><span class="badge st-muted">${this.phaseLabel(p.phase)}</span></td>
                                    <td class="num-col tnum">${p.calls}</td>
                                    <td class="num-col tnum muted" style="font-size:12.5px;">
                                      ${formatTokens(p.token_input)} / ${formatTokens(p.token_output)}
                                    </td>
                                    <td class="num-col tnum" style="font-weight:600;">${formatTokens(p.token_total)}</td>
                                    <td class="bar-cell">
                                      <div class="share-wrap">
                                        <div class="bar-track" style="flex:1;">
                                          <div class="bar-fill ai" style="width:${barW}%;"></div>
                                        </div>
                                        <span class="share-pct tnum">${pct}%</span>
                                      </div>
                                    </td>
                                  </tr>
                                `;
                              })}
                        </tbody>
                      </table>
                    </div>
                  </section>
                </div>

                <section class="card">
                  <div class="section-head">
                    <h2>Token 统计明细</h2>
                    <span class="header-meta tnum">近 ${(summary?.events ?? []).length} 条</span>
                  </div>
                  <div class="table-wrap">
                    <table class="pine-table">
                      <thead>
                        <tr>
                          <th>时间</th>
                          <th>阶段</th>
                          <th>模型</th>
                          <th class="num-col">输入</th>
                          <th class="num-col">输出</th>
                          <th class="num-col">合计</th>
                          <th class="num-col">耗时</th>
                        </tr>
                      </thead>
                      <tbody>
                        ${(summary?.events ?? []).length === 0
                          ? html`<tr><td colspan="7" class="muted" style="text-align:center;padding:28px;">暂无 AI 调用记录</td></tr>`
                          : (summary?.events ?? []).map((ev) => {
                              const total = (ev.token_input ?? 0) + (ev.token_output ?? 0);
                              return html`
                                <tr>
                                  <td class="muted tnum" style="white-space:nowrap;" title=${formatLocalTime(ev.created_at)}>
                                    ${formatRelativeTime(ev.created_at)}
                                  </td>
                                  <td><span class="badge st-muted">${this.phaseLabel(ev.phase)}</span></td>
                                  <td>
                                    <div class="model-cell">
                                      ${ev.provider ? html`<span class="provider-tag mono">${ev.provider}</span>` : null}
                                      <span class="model-name mono truncate">${ev.model || '—'}</span>
                                    </div>
                                  </td>
                                  <td class="num-col tnum muted">${ev.token_input.toLocaleString('zh-CN')}</td>
                                  <td class="num-col tnum muted">${ev.token_output.toLocaleString('zh-CN')}</td>
                                  <td class="num-col tnum" style="font-weight:600;">${total.toLocaleString('zh-CN')}</td>
                                  <td class="num-col tnum muted">${ev.duration_ms > 0 ? `${(ev.duration_ms / 1000).toFixed(1)}s` : '—'}</td>
                                </tr>
                              `;
                            })}
                      </tbody>
                    </table>
                  </div>
                </section>
              </div>
            `}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-stats-view': PineStatsView;
  }
}
