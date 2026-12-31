import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, ApiClientError, type Job, type TokenSummary } from '../api/client';
import {
  appState,
  formatLocalDate,
  formatLocalDateTime,
  formatRelativeTime,
  formatTokens,
} from '../state/app-state';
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
import '../components/ui';
import type { PineSegmentedOption } from '../components/ui';
import '../components/templates';

type StatsRangePreset = 'today' | '7d' | '30d' | 'custom';

const RANGE_PRESET_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'today', label: '今天' },
  { value: '7d', label: '近 7 天' },
  { value: '30d', label: '近 30 天' },
];

const MAX_RANGE_DAYS = 366;

/** 基于 YYYY-MM-DD 字符串向前或向后偏移指定天数，返回 YYYY-MM-DD */
function shiftDateString(dateStr: string, offsetDays: number): string {
  const [y, m, d] = dateStr.split('-').map(Number);
  if (!y || !m || !d) return dateStr;
  const dt = new Date(Date.UTC(y, m - 1, d + offsetDays));
  const yy = dt.getUTCFullYear();
  const mm = String(dt.getUTCMonth() + 1).padStart(2, '0');
  const dd = String(dt.getUTCDate()).padStart(2, '0');
  return `${yy}-${mm}-${dd}`;
}

/** 计算两个 YYYY-MM-DD 自然日（闭区间）包含的天数 */
function diffDaysInclusive(startStr: string, endStr: string): number {
  const [sy, sm, sd] = startStr.split('-').map(Number);
  const [ey, em, ed] = endStr.split('-').map(Number);
  if (!sy || !sm || !sd || !ey || !em || !ed) return 0;
  const startMs = Date.UTC(sy, sm - 1, sd);
  const endMs = Date.UTC(ey, em - 1, ed);
  return Math.floor((endMs - startMs) / (24 * 3600 * 1000)) + 1;
}

/**
 * 用量统计视图：按平台基准时区（UTC+8）自然日呈现当前组织的 Token 消耗概览、趋势、平均任务耗时、阶段分布与调用明细，
 * 支持快捷时间范围切换与自定义起止日期查询。
 */
@customElement('pine-stats-view')
export class PineStatsView extends LitElement {
  @state() private tokenSummary: TokenSummary | null = null;
  @state() private jobs: Job[] = [];
  @state() private loading = true;
  @state() private preset: StatsRangePreset = '7d';
  @state() private startDate = '';
  @state() private endDate = '';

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
      .range-toolbar {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
        justify-content: flex-end;
      }
      .date-range-group {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 3px 6px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
      }
      .date-input {
        height: 26px;
        padding: 0 6px;
        border: none;
        background: transparent;
        color: var(--pine-text);
        font-family: var(--pine-font-mono);
        font-size: 12px;
        outline: none;
      }
      .date-input:focus {
        color: var(--pine-primary);
      }
      .date-sep {
        font-size: 12px;
        color: var(--pine-text-faint);
        user-select: none;
      }
      .kpi-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 16px;
      }
      .num-col {
        text-align: right;
        white-space: nowrap;
      }
      table.pine-table th.num-col {
        text-align: right;
      }
      .trend-scroll {
        max-height: 440px;
        overflow-y: auto;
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
        .range-toolbar {
          justify-content: flex-start;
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
    this.initDefaultRange();
    void this.load();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onAppStateChange);
  }

  private todayDate(): string {
    return formatLocalDate(new Date().toISOString());
  }

  private initDefaultRange(): void {
    if (this.startDate && this.endDate) return;
    const today = this.todayDate();
    this.preset = '7d';
    this.startDate = shiftDateString(today, -6);
    this.endDate = today;
  }

  private applyPreset(preset: StatsRangePreset): void {
    if (preset === 'custom') return;
    const today = this.todayDate();
    const offset = preset === 'today' ? 0 : preset === '30d' ? -29 : -6;
    this.preset = preset;
    this.startDate = shiftDateString(today, offset);
    this.endDate = today;
    void this.load();
  }

  private onDateInput(kind: 'start' | 'end', value: string): void {
    if (kind === 'start') {
      this.startDate = value;
    } else {
      this.endDate = value;
    }
    this.preset = this.detectPreset(this.startDate, this.endDate);
  }

  private detectPreset(start: string, end: string): StatsRangePreset {
    const today = this.todayDate();
    if (end === today) {
      if (start === today) return 'today';
      if (start === shiftDateString(today, -6)) return '7d';
      if (start === shiftDateString(today, -29)) return '30d';
    }
    return 'custom';
  }

  private handleCustomQuery(): void {
    if (!this.startDate || !this.endDate) {
      appState.showToast('请选择完整的开始日期与结束日期', 'warning');
      return;
    }
    if (this.startDate > this.endDate) {
      appState.showToast('开始日期不能晚于结束日期', 'warning');
      return;
    }
    const span = diffDaysInclusive(this.startDate, this.endDate);
    if (span > MAX_RANGE_DAYS) {
      appState.showToast(`单次查询跨度不能超过 ${MAX_RANGE_DAYS} 天`, 'warning');
      return;
    }
    this.preset = this.detectPreset(this.startDate, this.endDate);
    void this.load();
  }

  private async load(): Promise<void> {
    this.loading = true;
    await appState.ready;
    try {
      const canTokenStats = appState.can('tokens:read');
      const range = this.startDate && this.endDate ? { start: this.startDate, end: this.endDate } : undefined;
      const [summary, jobs] = await Promise.all([
        canTokenStats ? api.getTokenSummary(range) : Promise.resolve(null),
        api.listJobs().catch(() => [] as Job[]),
      ]);
      this.tokenSummary = summary ?? null;
      if (this.preset === '7d' && this.tokenSummary) {
        appState.tokenSummary = this.tokenSummary;
      }
      this.jobs = jobs ?? [];
    } catch (err) {
      const msg = err instanceof ApiClientError ? err.message : '加载用量统计失败';
      appState.showToast(msg, 'danger');
    } finally {
      this.loading = false;
    }
  }

  private rangeLabel(days: number): string {
    if (this.preset === 'today' || days <= 1) return '今日';
    if (this.preset === '7d') return '近 7 天';
    if (this.preset === '30d') return '近 30 天';
    return `${days} 天内`;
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
      learn: '经验沉淀',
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
    const periodStart = summary?.period_start || this.startDate;
    const periodEnd = summary?.period_end || this.endDate;
    const rangeDays = Math.max(trend.length, 1);
    const rangeLabel = this.rangeLabel(rangeDays);
    const periodBadge =
      periodStart && periodEnd
        ? periodStart === periodEnd
          ? periodStart
          : `${periodStart} 至 ${periodEnd}`
        : '';

    const rangeTokens = summary?.total_tokens ?? 0;
    const rangeCalls = summary?.call_count ?? 0;
    const avgDailyTokens = Math.round(rangeTokens / rangeDays);
    const maxDailyTokens = Math.max(...trend.map((d) => d.token_total), 1);

    const tokenSpark = trend.length > 1 ? trend.map((d) => d.token_total) : [0, rangeTokens];
    const callSpark = trend.length > 1 ? trend.map((d) => d.calls ?? 0) : [0, rangeCalls];

    // 按当前查询区间（UTC+8 自然日闭区间）过滤已完成任务并按自然日分桶，确保平均耗时与统计范围严格一致。
    const completedInRange = this.jobs.filter((j) => {
      if (!j.started_at || !j.finished_at) return false;
      const day = formatLocalDate(j.created_at);
      if (!day) return false;
      if (periodStart && day < periodStart) return false;
      if (periodEnd && day > periodEnd) return false;
      return true;
    });
    const recentDurs = completedInRange.map((j) =>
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

    const durByDay = new Map<string, { sum: number; count: number }>();
    for (const j of completedInRange) {
      const day = formatLocalDate(j.created_at);
      if (!day) continue;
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
      trend.length > 1
        ? trend.map((d) => {
            const b = durByDay.get(d.date);
            return b && b.count > 0 ? Math.round(b.sum / b.count) : 0;
          })
        : [0, avgSec];

    const phaseTotalTokens = (summary?.by_phase ?? []).reduce((s, p) => s + p.token_total, 0) || 1;
    const isDirty = Boolean(
      summary && (this.startDate !== summary.period_start || this.endDate !== summary.period_end)
    );
    const todayMax = this.todayDate();
    const eventsCount = (summary?.events ?? []).length;

    return html`
      <pine-dashboard-layout heading="用量统计">
        ${periodBadge
          ? html`<span slot="header-meta" class="badge st-info tnum">${periodBadge}</span>`
          : null}

        <div slot="header-actions" class="range-toolbar">
          <pine-segmented
            size="sm"
            ariaLabel="统计时间范围快捷切换"
            .options=${RANGE_PRESET_OPTIONS}
            .value=${this.preset === 'custom' ? '' : this.preset}
            ?disabled=${this.loading}
            @change=${(e: CustomEvent<{ value: string }>) =>
              this.applyPreset(e.detail.value as StatsRangePreset)}
          ></pine-segmented>

          <div class="date-range-group">
            <input
              type="date"
              class="date-input"
              aria-label="开始日期"
              .value=${this.startDate}
              max=${this.endDate || todayMax}
              ?disabled=${this.loading}
              @input=${(e: Event) => this.onDateInput('start', (e.target as HTMLInputElement).value)}
              @keydown=${(e: KeyboardEvent) => {
                if (e.key === 'Enter') this.handleCustomQuery();
              }}
            />
            <span class="date-sep">至</span>
            <input
              type="date"
              class="date-input"
              aria-label="结束日期"
              .value=${this.endDate}
              min=${this.startDate || ''}
              max=${todayMax}
              ?disabled=${this.loading}
              @input=${(e: Event) => this.onDateInput('end', (e.target as HTMLInputElement).value)}
              @keydown=${(e: KeyboardEvent) => {
                if (e.key === 'Enter') this.handleCustomQuery();
              }}
            />
            <button
              type="button"
              class=${isDirty ? 'btn btn-primary btn-xs' : 'btn btn-outline btn-xs'}
              ?disabled=${this.loading}
              @click=${() => this.handleCustomQuery()}
            >
              查询
            </button>
          </div>

          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.loading}
            @click=${() => this.load()}
          >
            ${pineIcon('refresh', 14)} 刷新
          </button>
        </div>

        ${!canTokenStats
          ? html`
              <div class="card card-pad">
                <pine-empty-state compact icon="trending-up" title="当前角色无权查看组织用量统计"></pine-empty-state>
              </div>
            `
          : this.loading && !summary
            ? html`
                <div class="kpi-grid">
                  ${[1, 2, 3].map(() => html`<div class="card card-pad"><div class="skeleton" style="height:96px;"></div></div>`)}
                </div>
              `
            : html`
                <div slot="kpis" class="kpi-grid">
                  <pine-stat-card
                    label=${`${rangeLabel} Token 总量`}
                    value=${summary ? formatTokens(rangeTokens) : '—'}
                    sub=${summary
                      ? `输入 ${formatTokens(summary.total_input)} · 输出 ${formatTokens(summary.total_output)}`
                      : '—'}
                    icon="trending-up"
                    tone="primary"
                  >
                    <pine-sparkline .values=${tokenSpark} color="var(--pine-primary)" .height=${34}></pine-sparkline>
                  </pine-stat-card>

                  <pine-stat-card
                    label=${`${rangeLabel} AI 调用次数`}
                    value=${summary ? `${rangeCalls.toLocaleString('zh-CN')} 次` : '—'}
                    sub=${rangeDays > 1
                      ? `日均 ${formatTokens(avgDailyTokens)} Token · 共 ${rangeDays} 天`
                      : `当日合计 ${formatTokens(rangeTokens)} Token`}
                    icon="sparkles"
                    tone="ai"
                  >
                    <pine-sparkline .values=${callSpark} color="var(--pine-ai)" .height=${34}></pine-sparkline>
                  </pine-stat-card>

                  <pine-stat-card
                    label=${`${rangeLabel}平均耗时`}
                    value=${avgLabel}
                    sub=${`${rangeLabel}完成 ${recentDurs.length} 次任务`}
                    icon="jobs"
                    tone="ok"
                  >
                    <pine-sparkline .values=${durSpark} color="var(--pine-success)" .height=${34}></pine-sparkline>
                  </pine-stat-card>
                </div>

                <div class="grid-2" style="align-items:start;">
                  <pine-data-table ?empty=${trend.length === 0} emptyIcon="trending-up" emptyTitle="暂无趋势数据">
                    <div slot="header" class="section-head">
                      <h2>${rangeDays > 1 ? `${rangeLabel} Token 趋势` : '当日 Token 统计'}</h2>
                      <span class="header-meta tnum">合计 ${formatTokens(rangeTokens)}</span>
                    </div>
                    <div class="trend-scroll">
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
                          ${trend.map((d) => {
                            const pct =
                              d.token_total > 0 ? Math.max(4, Math.round((d.token_total / maxDailyTokens) * 100)) : 0;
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
                  </pine-data-table>

                  <pine-data-table
                    ?empty=${(summary?.by_phase ?? []).length === 0}
                    emptyIcon="layers"
                    emptyTitle="所选时间范围内暂无阶段统计"
                  >
                    <div slot="header" class="section-head">
                      <h2>按执行阶段分布</h2>
                      <span class="header-meta tnum">共 ${(summary?.by_phase ?? []).length} 个阶段</span>
                    </div>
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
                        ${(summary?.by_phase ?? []).map((p) => {
                          const pct = Math.round((p.token_total / phaseTotalTokens) * 1000) / 10;
                          const barW =
                            p.token_total > 0 ? Math.max(4, Math.round((p.token_total / phaseTotalTokens) * 100)) : 0;
                          return html`
                            <tr>
                              <td><span class="badge st-neutral">${this.phaseLabel(p.phase)}</span></td>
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
                  </pine-data-table>
                </div>

                <pine-data-table
                  ?empty=${eventsCount === 0}
                  emptyIcon="file-text"
                  emptyTitle="所选时间范围内暂无 AI 调用记录"
                >
                  <div slot="header" class="section-head">
                    <h2>Token 统计明细</h2>
                    <span class="header-meta tnum">${eventsCount >= 50 ? '最新 50 条' : `共 ${eventsCount} 条`}</span>
                  </div>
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
                      ${(summary?.events ?? []).map((ev) => {
                        const total = (ev.token_input ?? 0) + (ev.token_output ?? 0);
                        return html`
                          <tr>
                            <td class="muted tnum" style="white-space:nowrap;" title=${formatLocalDateTime(ev.created_at)}>
                              ${formatRelativeTime(ev.created_at)}
                            </td>
                            <td><span class="badge st-neutral">${this.phaseLabel(ev.phase)}</span></td>
                            <td>
                              <div class="model-cell">
                                ${ev.provider ? html`<span class="provider-tag mono">${ev.provider}</span>` : null}
                                <span class="model-name mono truncate">${ev.model || '—'}</span>
                              </div>
                            </td>
                            <td class="num-col tnum muted">${ev.token_input.toLocaleString('zh-CN')}</td>
                            <td class="num-col tnum muted">${ev.token_output.toLocaleString('zh-CN')}</td>
                            <td class="num-col tnum" style="font-weight:600;">${total.toLocaleString('zh-CN')}</td>
                            <td class="num-col tnum muted">
                              ${ev.duration_ms > 0 ? `${(ev.duration_ms / 1000).toFixed(1)}s` : '—'}
                            </td>
                          </tr>
                        `;
                      })}
                    </tbody>
                  </table>
                </pine-data-table>
              `}
      </pine-dashboard-layout>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-stats-view': PineStatsView;
  }
}
