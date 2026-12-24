import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, primaryRepoDisplay, projectTypeLabel, type ProjectDetail, type Requirement } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';
import { projectAvatarClass } from '../components/mx-app-shell';
import '../components/mx-empty-state';
import './mx-project-ops-panel';

/**
 * 面向非技术用户的项目产品总览视图：
 * 聚焦「需求与验收进度」「待体验交付物」「产品风格与偏好」「最近动态」，
 * 将代码仓库、分支、容器环境、数据库与线上运维诊断收敛在可折叠的「研发与运维信息」区域中。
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
        margin-bottom: 24px;
        flex-wrap: wrap;
      }
      .proj-hero-left {
        display: flex;
        align-items: center;
        gap: 16px;
        min-width: 0;
      }
      .proj-av-lg {
        width: 54px;
        height: 54px;
        border-radius: 15px;
        font-size: 20px;
        flex-shrink: 0;
      }
      .stat-card {
        padding: 16px 18px;
        display: flex;
        align-items: center;
        gap: 14px;
        cursor: pointer;
      }
      .stat-card:focus-visible,
      .row-list > li:focus-visible {
        outline: 2px solid var(--mx-primary);
        outline-offset: 2px;
      }
      .stat-val {
        font-size: 24px;
        font-weight: 600;
        line-height: 1.15;
        color: var(--mx-text);
      }
      .stat-label {
        font-size: 12.5px;
        color: var(--mx-text-muted);
        margin-top: 2px;
      }
      .main-grid {
        margin-top: 20px;
        display: grid;
        grid-template-columns: minmax(0, 1.8fr) minmax(300px, 1fr);
        gap: 20px;
        align-items: start;
      }
      @media (max-width: 980px) {
        .main-grid {
          grid-template-columns: 1fr;
        }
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
        border-bottom: 1px solid var(--mx-border-subtle);
        cursor: pointer;
        transition: background-color 140ms ease;
      }
      .row-list > li:last-child {
        border-bottom: none;
      }
      .row-list > li:hover {
        background: var(--mx-surface-subtle);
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
        margin-top: 22px;
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-lg);
        background: var(--mx-surface);
        overflow: hidden;
      }
      .tech-fold > summary {
        padding: 14px 18px;
        cursor: pointer;
        font-size: 13.5px;
        font-weight: 600;
        color: var(--mx-text-secondary);
        user-select: none;
        display: flex;
        align-items: center;
        justify-content: space-between;
      }
      .tech-fold > summary:hover {
        background: var(--mx-surface-subtle);
      }
      .tech-fold-body {
        padding: 16px 18px 18px;
        border-top: 1px solid var(--mx-border-subtle);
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
        border-bottom: 1px solid var(--mx-border-subtle);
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
    this.loading = true;
    try {
      this.detail = await api.getProject(this.projectId);
    } catch {
      appState.showToast('加载项目总览失败', 'danger');
    } finally {
      this.loading = false;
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
        return 'st-warn';
      case 'danger':
        return 'st-err';
      default:
        return 'st-info';
    }
  }

  private actIcon(kind: string): { icon: MxIconName; tile: string } {
    if (kind.includes('deploy')) return { icon: 'rocket', tile: 'tile-emerald' };
    if (kind.includes('accept') || kind.includes('review')) return { icon: 'check', tile: 'tile-amber' };
    return { icon: 'sparkles', tile: 'tile-violet' };
  }

  override render() {
    if (this.loading && !this.detail) {
      return html`<div class="card card-pad muted">正在加载项目总览...</div>`;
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
    const hasDeployed = deps.some((x) => x.status === 'active' || x.status === 'succeeded');
    const liveUrl = prodEnv?.url || (hasDeployed && p.slug ? `/apps/${p.slug}/` : '');

    const alignCount = reqs.filter((r) => ['draft', 'planning', 'plan_review'].includes(r.status)).length;
    const activeCount = reqs.filter((r) => ['developing', 'testing'].includes(r.status)).length;
    const reviewCount = reqs.filter((r) => r.status === 'reviewing').length;
    const doneCount = reqs.filter((r) => ['accepted', 'deployed'].includes(r.status)).length;

    const focusReqs = [
      ...reqs.filter((r) => r.status === 'reviewing'),
      ...reqs.filter((r) => ['developing', 'testing', 'plan_review', 'planning', 'draft'].includes(r.status)),
    ].slice(0, 8);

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
                ? html`<span class="badge st-ok"><span class="dot"></span>已上线运行</span>`
                : html`<span class="badge st-neutral"><span class="dot"></span>持续制作中</span>`}
              ${reviewCount > 0
                ? html`<span class="badge st-warn">${reviewCount} 项待验收</span>`
                : null}
            </div>
            ${p.description ? html`<p class="page-subtitle">${p.description}</p>` : null}
          </div>
        </div>

        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          ${liveUrl
            ? html`
                <a class="btn btn-outline" href=${liveUrl} target="_blank" rel="noopener noreferrer">
                  ${mxIcon('external', 14)} 打开已上线应用
                </a>
              `
            : null}
          <button
            class="btn btn-primary"
            @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          >
            ${mxIcon('plus', 14)} 进入需求与验收
          </button>
        </div>
      </div>

      <div class="grid-4">
        <div
          class="card card-hover stat-card"
          role="button"
          tabindex="0"
          @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              appState.navigate(`/projects/${p.id}/requirements`);
            }
          }}
        >
          <span class="tile tile-amber">${mxIcon('eye', 16)}</span>
          <div>
            <div class="stat-val tnum">${reviewCount}</div>
            <div class="stat-label">待我体验验收</div>
          </div>
        </div>
        <div
          class="card card-hover stat-card"
          role="button"
          tabindex="0"
          @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              appState.navigate(`/projects/${p.id}/requirements`);
            }
          }}
        >
          <span class="tile tile-violet">${mxIcon('sparkles', 16)}</span>
          <div>
            <div class="stat-val tnum">${activeCount}</div>
            <div class="stat-label">AI 制作与自测中</div>
          </div>
        </div>
        <div
          class="card card-hover stat-card"
          role="button"
          tabindex="0"
          @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              appState.navigate(`/projects/${p.id}/requirements`);
            }
          }}
        >
          <span class="tile tile-indigo">${mxIcon('list', 16)}</span>
          <div>
            <div class="stat-val tnum">${alignCount}</div>
            <div class="stat-label">需求对齐中</div>
          </div>
        </div>
        <div
          class="card card-hover stat-card"
          role="button"
          tabindex="0"
          @click=${() => appState.navigate(`/projects/${p.id}/deployments`)}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' || e.key === ' ') {
              e.preventDefault();
              appState.navigate(`/projects/${p.id}/deployments`);
            }
          }}
        >
          <span class="tile tile-emerald">${mxIcon('check', 16)}</span>
          <div>
            <div class="stat-val tnum">${doneCount}</div>
            <div class="stat-label">已验收与上线</div>
          </div>
        </div>
      </div>

      <div class="main-grid">
        <section class="card">
          <div class="section-head">
            <h2>当前重点需求与验收</h2>
            <button
              class="btn btn-ghost btn-sm"
              @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
            >
              全部需求 (${reqs.length}) ${mxIcon('arrow-right', 13)}
            </button>
          </div>
          ${focusReqs.length === 0
            ? html`
                <mx-empty-state
                  icon="sparkles"
                  title="暂无进行中需求"
                  actionLabel="新建需求"
                  @action=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                ></mx-empty-state>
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
                        @keydown=${(e: KeyboardEvent) => {
                          if (e.key === 'Enter') {
                            appState.navigate(`/projects/${p.id}/requirements/${r.id}`);
                          }
                        }}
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
                class="btn btn-ghost btn-sm"
                @click=${() => appState.navigate(`/projects/${p.id}/resources`)}
              >
                调整
              </button>
            </div>
            <div style="font-size:13px;line-height:1.65;color:var(--mx-text-secondary);">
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
                      <mx-empty-state compact icon="file-text" title="暂无动态记录"></mx-empty-state>
                    </li>
                  `
                : acts.slice(0, 6).map((a) => {
                    const at = this.actIcon(a.activity_type);
                    return html`
                      <li class="act-item">
                        <span class="tile tile-sm ${at.tile}">${mxIcon(at.icon, 13)}</span>
                        <div style="flex:1;min-width:0;">
                          <div style="color:var(--mx-text);line-height:1.45;">${a.summary}</div>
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

      <details class="tech-fold">
        <summary>
          <span>研发与运维信息</span>
        </summary>
        <div class="tech-fold-body">
          <div class="grid-2">
            <div>
              <div class="kv-row">
                <span class="muted">代码来源</span>
                <span class="mono">${p.managed_mode ? '平台全托管仓库' : primaryRepoDisplay(p)}</span>
              </div>
              <div class="kv-row">
                <span class="muted">默认分支</span>
                <span class="mono">${p.default_branch || 'main'}</span>
              </div>
              <div class="kv-row">
                <span class="muted">项目类型</span>
                <span>${projectTypeLabel(p.project_type)}</span>
              </div>
            </div>
            <div>
              <div class="kv-row">
                <span class="muted">托管环境</span>
                <span>${envs.length} 个环境 · ${res.length} 项存储资源</span>
              </div>
              <div class="kv-row">
                <span class="muted">累计发布次数</span>
                <span class="tnum">${deps.length} 次</span>
              </div>
              <div class="kv-row">
                <span class="muted">创建时间</span>
                <span class="tnum">${p.created_at ? p.created_at.slice(0, 10) : '—'}</span>
              </div>
            </div>
          </div>
          <mx-project-ops-panel .projectId=${this.projectId}></mx-project-ops-panel>
        </div>
      </details>
    `;
  }
}
