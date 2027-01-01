import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, primaryRepoDisplay, projectTypeLabel, type ProjectDetail, type Requirement } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta, resolveHostedAppUrl } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
} from '../styles/primitives';
import { pineIcon, type PineIconName } from '../components/pine-icons';
import '../components/pine-charts';
import '../components/pine-empty-state';
import '../components/ui';
import type { PineKvItem } from '../components/ui';
import '../components/templates';
import './pine-project-ops-panel';

/**
 * 面向非技术用户的项目产品总览视图：
 * 4 列 KPI 卡 + 主题色需求状态环形图 + 近期需求交付分布柱状图 + 重点需求与动态 + 可折叠研发运维信息。
 */
@customElement('pine-overview-view')
export class PineOverviewView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private loading = true;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    css`
      .proj-hero {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 16px;
        margin-bottom: 20px;
        flex-wrap: wrap;
      }

      .proj-hero-left {
        display: flex;
        align-items: center;
        gap: 14px;
        min-width: 0;
      }

      .proj-av-lg {
        width: 48px;
        height: 48px;
        border-radius: 13px;
        font-size: 18px;
        flex-shrink: 0;
      }

      .stat-card {
        padding: 16px 18px;
        display: flex;
        align-items: center;
        gap: 14px;
        cursor: pointer;
      }

      .stat-val {
        font-size: 24px;
        font-weight: 700;
        line-height: 1.15;
        color: var(--pine-text);
      }

      .stat-label {
        font-size: 12.5px;
        color: var(--pine-text-muted);
        margin-top: 2px;
      }

      .charts-row {
        margin-top: 18px;
        display: grid;
        grid-template-columns: minmax(0, 1fr) minmax(0, 1.35fr);
        gap: 18px;
      }

      .main-grid {
        margin-top: 18px;
        display: grid;
        grid-template-columns: minmax(0, 1.8fr) minmax(300px, 1fr);
        gap: 18px;
        align-items: start;
      }

      @media (max-width: 980px) {
        .charts-row,
        .main-grid {
          grid-template-columns: 1fr;
        }
      }

      .donut-body {
        padding: 18px 20px;
        display: flex;
        align-items: center;
        justify-content: center;
        gap: 28px;
        flex-wrap: wrap;
      }

      .donut-legend {
        display: flex;
        flex-direction: column;
        gap: 9px;
        min-width: 140px;
        font-size: 12.5px;
      }

      .legend-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 14px;
      }

      .legend-lbl {
        display: inline-flex;
        align-items: center;
        gap: 7px;
        color: var(--pine-text-secondary);
      }

      .legend-dot {
        width: 8px;
        height: 8px;
        border-radius: 999px;
      }

      .row-list {
        list-style: none;
        margin: 0;
        padding: 0;
      }

      .row-list > li {
        display: flex;
        align-items: center;
        gap: 12px;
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

      .act-list {
        list-style: none;
        margin: 0;
        padding: 12px 18px 16px;
        display: flex;
        flex-direction: column;
        gap: 12px;
      }

      .act-item {
        display: flex;
        align-items: flex-start;
        gap: 10px;
        font-size: 13px;
      }

      .tech-fold {
        margin-top: 20px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-lg);
        background: var(--pine-surface);
        overflow: hidden;
      }

      .tech-fold > summary {
        padding: 14px 18px;
        cursor: pointer;
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-text-secondary);
        user-select: none;
        display: flex;
        align-items: center;
        justify-content: space-between;
      }

      .tech-fold > summary:hover {
        background: var(--pine-surface-subtle);
      }

      .tech-fold-body {
        padding: 16px 18px 18px;
        border-top: 1px solid var(--pine-border-subtle);
        display: flex;
        flex-direction: column;
        gap: 16px;
      }

      .kv-row {
        display: flex;
        justify-content: space-between;
        align-items: center;
        gap: 12px;
        padding: 8px 0;
        border-bottom: 1px solid var(--pine-border-subtle);
        font-size: 12.5px;
      }

      .kv-row:last-child {
        border-bottom: none;
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    const targetId = this.projectId;
    this.loading = true;
    try {
      const result = await api.getProject(targetId);
      if (this.projectId !== targetId) return;
      this.detail = result;
    } catch {
      if (this.projectId !== targetId) return;
      appState.showToast('加载项目总览失败', 'danger');
    } finally {
      if (this.projectId === targetId) {
        this.loading = false;
      }
    }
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

  private actIcon(kind: string): { icon: PineIconName; tile: string } {
    if (kind.includes('deploy')) return { icon: 'rocket', tile: 'tile-emerald' };
    if (kind.includes('accept') || kind.includes('review')) return { icon: 'check', tile: 'tile-amber' };
    return { icon: 'sparkles', tile: 'tile-violet' };
  }

  override render() {
    if (this.loading && !this.detail) {
      return html`<div class="card card-pad"><div class="skeleton" style="height:180px;"></div></div>`;
    }
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">项目不存在</div>`;

    const p = d.project;
    const reqs = d.requirements ?? [];
    const deps = d.deployments ?? [];
    const envs = d.environments ?? [];
    const res = d.resources ?? [];
    const acts = d.activities ?? [];
    const prodEnv = envs.find((e) => e.kind === 'production') ?? envs[0];
    const isHostedProject = p.project_type === 'web' || p.project_type === 'backend';
    const hasDeployed = isHostedProject && deps.some((x) => x.status === 'active' || x.status === 'succeeded');
    const rawLiveUrl = isHostedProject ? prodEnv?.url || (hasDeployed && p.slug ? `/apps/${p.slug}/` : '') : '';
    const liveUrl = rawLiveUrl ? resolveHostedAppUrl(rawLiveUrl, p.project_type) : '';

    const alignCount = reqs.filter((r) => ['draft', 'planning', 'plan_review'].includes(r.status)).length;
    const activeCount = reqs.filter((r) => ['developing', 'testing', 'merging'].includes(r.status)).length;
    const reviewCount = reqs.filter((r) => r.status === 'reviewing').length;
    const doneCount = reqs.filter((r) => r.status === 'accepted').length;
    const totalReqs = reqs.length;
    const donePct = totalReqs > 0 ? Math.round((doneCount / totalReqs) * 100) : 0;

    // 主题协调色板：松青(已交付) / 暖金(待验收) / 深海蓝(AI 构建) / 淡蓝(需求对齐)
    const statusSegments =
      totalReqs > 0
        ? [
            ...(doneCount > 0 ? [{ value: doneCount, color: 'var(--pine-ai-vivid)' }] : []),
            ...(reviewCount > 0 ? [{ value: reviewCount, color: 'var(--pine-gold-vivid)' }] : []),
            ...(activeCount > 0 ? [{ value: activeCount, color: 'var(--pine-primary-bright)' }] : []),
            ...(alignCount > 0 ? [{ value: alignCount, color: 'var(--pine-border-strong)' }] : []),
          ]
        : [{ value: 1, color: 'var(--pine-surface-muted)' }];

    const recentReqs = reqs.slice(0, 6).reverse();
    const barLabels = recentReqs.length > 0 ? recentReqs.map((_, idx) => `#${idx + 1}`) : ['暂无'];
    const barInputK = recentReqs.length > 0 ? recentReqs.map((r) => Math.round((r.token_input ?? 0) / 1000)) : [0];
    const barOutputK = recentReqs.length > 0 ? recentReqs.map((r) => Math.round((r.token_output ?? 0) / 1000)) : [0];

    const focusReqs = [
      ...reqs.filter((r) => r.status === 'reviewing' || r.status === 'merging'),
      ...reqs.filter((r) => ['developing', 'testing', 'plan_review', 'planning', 'draft'].includes(r.status)),
    ].slice(0, 8);

    const techKv: PineKvItem[] = [
      {
        label: '代码来源',
        value: p.managed_mode || p.repo_provider === 'managed' ? '平台托管仓库' : primaryRepoDisplay(p),
        mono: true,
      },
      { label: '默认分支', value: p.default_branch || 'main', mono: true },
      { label: '项目类型', value: projectTypeLabel(p.project_type) },
      { label: '托管环境', value: `${envs.length} 个环境 · ${res.length} 项存储资源` },
      { label: '累计发布次数', value: `${deps.length} 次` },
      { label: '创建时间', value: p.created_at ? p.created_at.slice(0, 10) : '—', tone: 'muted' },
    ];

    return html`
      <pine-dashboard-layout heading=${p.name}>
        <span slot="header-meta" class="badge ${hasDeployed ? 'st-ai' : 'st-neutral'}">
          <span class="dot"></span>${hasDeployed ? '已上线运行' : '构建中'}
        </span>
        ${reviewCount > 0 ? html`<span slot="header-meta" class="badge st-gold">${reviewCount} 项待验收</span>` : null}
        ${p.description ? html`<p slot="header-sub" class="page-subtitle">${p.description}</p>` : null}
        ${liveUrl
          ? html`
              <a slot="header-actions" class="btn btn-outline" href=${liveUrl} target="_blank" rel="noopener noreferrer">
                ${pineIcon('external', 14)} 打开已上线应用
              </a>
            `
          : null}
        <button
          slot="header-actions"
          type="button"
          class="btn btn-primary"
          @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
        >
          ${pineIcon('plus', 14)} 进入需求与验收
        </button>

        <div slot="kpis" class="grid-4">
          <pine-stat-card
            compact
            interactive
            ?accent=${reviewCount > 0}
            label="待验收"
            value=${String(reviewCount)}
            icon="eye"
            tone="gold"
            @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          ></pine-stat-card>
          <pine-stat-card
            compact
            interactive
            label="构建中"
            value=${String(activeCount)}
            icon="sparkles"
            tone="ai"
            @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          ></pine-stat-card>
          <pine-stat-card
            compact
            interactive
            label="需求对齐"
            value=${String(alignCount)}
            icon="list"
            tone="primary"
            @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          ></pine-stat-card>
          <pine-stat-card
            compact
            interactive
            label=${isHostedProject ? '已验收与上线' : '已验收交付'}
            value=${String(doneCount)}
            icon="check"
            tone="ok"
            @click=${() =>
              appState.navigate(isHostedProject ? `/projects/${p.id}/deployments` : `/projects/${p.id}/requirements`)}
          ></pine-stat-card>
        </div>

        <div class="charts-row" style="margin-top:0;">
        <section class="card">
          <div class="section-head">
            <h2>需求状态分布</h2>
            <span class="muted tnum" style="font-size:12px;">共 ${totalReqs} 项</span>
          </div>
          <div class="donut-body">
            <pine-donut-chart .segments=${statusSegments} .size=${142} .stroke=${13}>
              <div>
                <div style="font-size:22px;font-weight:700;line-height:1.1;" class="tnum">${donePct}%</div>
                <div class="muted" style="font-size:11.5px;margin-top:2px;">已交付</div>
              </div>
            </pine-donut-chart>
            <div class="donut-legend">
              <div class="legend-row">
                <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-ai-vivid);"></span>已交付</span>
                <strong class="tnum">${doneCount}</strong>
              </div>
              <div class="legend-row">
                <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-gold-vivid);"></span>待验收</span>
                <strong class="tnum">${reviewCount}</strong>
              </div>
              <div class="legend-row">
                <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-primary-bright);"></span>构建中</span>
                <strong class="tnum">${activeCount}</strong>
              </div>
              <div class="legend-row">
                <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-border-strong);"></span>需求对齐</span>
                <strong class="tnum">${alignCount}</strong>
              </div>
            </div>
          </div>
        </section>

        <section class="card">
          <div class="section-head">
            <h2>近期需求 Token 消耗（千 Token）</h2>
            <div style="display:flex;gap:12px;font-size:12px;" class="muted">
              <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-primary-bright);"></span>输入 (K)</span>
              <span class="legend-lbl"><span class="legend-dot" style="background:var(--pine-gold-vivid);"></span>输出 (K)</span>
            </div>
          </div>
          <div style="padding:14px 18px;">
            <pine-grouped-bars
              .labels=${barLabels}
              .series=${[
                { color: 'var(--pine-primary-bright)', values: barInputK },
                { color: 'var(--pine-gold-vivid)', values: barOutputK },
              ]}
              .height=${156}
            ></pine-grouped-bars>
          </div>
        </section>
      </div>

      <div class="main-grid">
        <section class="card">
          <div class="section-head">
            <h2>当前重点需求与验收</h2>
            <button
              type="button"
              class="btn btn-ghost btn-sm"
              @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
            >
              全部需求 (${reqs.length}) ${pineIcon('arrow-right', 13)}
            </button>
          </div>
          ${focusReqs.length === 0
            ? html`
                <pine-empty-state
                  icon="sparkles"
                  title="暂无进行中需求"
                  actionLabel="新建需求"
                  @action=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                ></pine-empty-state>
              `
            : html`
                <ul class="row-list">
                  ${focusReqs.map((r) => {
                    const meta = requirementStatusMeta(r.status);
                    return html`
                      <li
                        role="link"
                        tabindex="0"
                        @click=${() => appState.navigate(`/projects/${p.id}/requirements/${r.id}`)}
                      >
                        <div style="min-width:0;flex:1;">
                          <div style="font-weight:600;font-size:13.5px;" class="truncate">${r.title}</div>
                          <div class="muted truncate" style="font-size:12px;margin-top:2px;">
                            ${r.business_summary || r.description || `更新于 ${formatRelativeTime(r.updated_at)}`}
                          </div>
                        </div>
                        <span class="badge ${this.badgeTone(r.status)}">
                          <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
                        </span>
                      </li>
                    `;
                  })}
                </ul>
              `}
        </section>

        <div class="stack-md">
          <section class="card card-pad">
            <div class="section-head">
              <h2>产品风格与约束</h2>
              <button
                type="button"
                class="btn btn-ghost btn-sm"
                @click=${() => appState.navigate(`/projects/${p.id}/resources`)}
              >
                调整
              </button>
            </div>
            <div style="font-size:13px;line-height:1.65;color:var(--pine-text-secondary);">
              ${d.style?.style_summary || '未设置自定义风格'}
            </div>
          </section>

          <section class="card">
            <div class="section-head">
              <h2>最近项目动态</h2>
            </div>
            <ol class="act-list">
              ${acts.length === 0
                ? html`
                    <li style="list-style:none;">
                      <pine-empty-state compact icon="file-text" title="暂无动态记录"></pine-empty-state>
                    </li>
                  `
                : acts.slice(0, 6).map((a) => {
                    const at = this.actIcon(a.activity_type);
                    return html`
                      <li class="act-item">
                        <span class="tile tile-sm ${at.tile}">${pineIcon(at.icon, 13)}</span>
                        <div style="flex:1;min-width:0;">
                          <div style="color:var(--pine-text);line-height:1.45;">${a.summary}</div>
                          <div class="muted" style="font-size:11.5px;margin-top:2px;">
                            ${formatRelativeTime(a.created_at)}
                          </div>
                        </div>
                      </li>
                    `;
                  })}
            </ol>
          </section>
        </div>
      </div>

      <details class="tech-fold" style="margin-top:0;">
        <summary>
          <span>研发与运维信息</span>
        </summary>
        <div class="tech-fold-body">
          <pine-kv-list .columns=${2} .items=${techKv}></pine-kv-list>
          <pine-project-ops-panel .projectId=${this.projectId}></pine-project-ops-panel>
        </div>
      </details>
      </pine-dashboard-layout>
    `;
  }
}
