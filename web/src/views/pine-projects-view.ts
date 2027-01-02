import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, formatTokens, primaryRepoDisplay, type Project } from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineCardStyles, pineFormStyles } from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import { projectAvatarClass } from '../components/pine-app-shell';
import '../components/pine-charts';
import '../components/pine-empty-state';
import '../components/ui';
import type { PineSegmentedOption } from '../components/ui';
import '../components/templates';

const VIEW_MODE_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'grid', label: '卡片', icon: 'dashboard' },
  { value: 'list', label: '列表', icon: 'list' },
];

/**
 * 1:1 对齐 design/projects.html 的项目管理视图：
 * 4 张汇总条 + 搜索/筛选/卡片列表切换工具栏 + 3 列丰富项目卡（头像、技术栈、仓库与柱状图、进度条）+ 虚线新建项目卡。
 */
@customElement('pine-projects-view')
export class PineProjectsView extends LitElement {
  @state() private projects: Project[] = [];
  @state() private keyword = '';
  @state() private viewMode: 'grid' | 'list' = 'grid';
  @state() private loading = true;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .dashed-new {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        border-radius: var(--pine-radius-lg);
        border: 1.5px dashed var(--pine-border-strong);
        background: var(--pine-surface-subtle);
        padding: 24px;
        text-align: center;
        cursor: pointer;
        transition:
          border-color var(--pine-dur-fast) var(--pine-ease),
          background var(--pine-dur-fast) var(--pine-ease);
      }

      .dashed-new:hover {
        border-color: var(--pine-primary-border);
        background: var(--pine-primary-soft);
      }

      button.project-card,
      button.dashed-new {
        font-family: inherit;
        font-size: inherit;
        color: inherit;
      }

      button.project-card {
        display: block;
        width: 100%;
        text-align: left;
      }

      button.dashed-new {
        width: 100%;
      }

      button.project-card:focus-visible,
      button.dashed-new:focus-visible,
      .pine-table tbody tr:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 2px;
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
      this.projects = (await api.listProjects()) ?? [];
      appState.setProjects(this.projects);
    } catch (err) {
      if (err instanceof Error && err.message.includes('401')) {
        appState.showToast('登录已过期，请重新登录', 'warning');
        appState.navigate('/auth');
      } else {
        appState.showToast('获取项目列表失败，请确认服务已启动', 'danger');
      }
    } finally {
      this.loading = false;
    }
  }

  override render() {
    const kw = this.keyword.trim().toLowerCase();
    const list = this.projects.filter(
      (p) =>
        !kw ||
        p.name.toLowerCase().includes(kw) ||
        p.slug.toLowerCase().includes(kw) ||
        (p.repositories ?? []).some((r) => r.repo_url.toLowerCase().includes(kw) || r.mount_path.toLowerCase().includes(kw))
    );

    const managedCount = this.projects.filter((p) => p.managed_mode || p.repo_provider === 'managed').length;
    const externalCount = this.projects.length - managedCount;
    const totalTokens = formatTokens(this.projects.reduce((acc, p) => acc + (p.token_total ?? 0), 0));

    return html`
      <pine-list-layout heading="项目">
        ${appState.can('project:write')
          ? html`
              <button slot="header-actions" type="button" class="btn btn-primary" @click=${() => appState.navigate('/projects/new')}>
                ${pineIcon('plus', 15)} 新建项目
              </button>
            `
          : null}

        <div slot="summary" class="grid-4">
          <pine-stat-card compact label="全部项目" value=${String(this.projects.length)} icon="projects" tone="primary"></pine-stat-card>
          <pine-stat-card compact label="平台托管源码" value=${String(managedCount)} icon="sparkles" tone="ok"></pine-stat-card>
          <pine-stat-card compact label="外部仓库接入" value=${String(externalCount)} icon="globe" tone="ai"></pine-stat-card>
          <pine-stat-card compact label="累计 AI 协作" value=${totalTokens} icon="check" tone="gold"></pine-stat-card>
        </div>

        <pine-filter-bar
          slot="toolbar"
          placeholder="搜索项目名称或仓库"
          .search=${this.keyword}
          @search-change=${(e: CustomEvent<{ value: string }>) => {
            this.keyword = e.detail.value;
          }}
        >
          <pine-segmented
            slot="actions"
            size="sm"
            ariaLabel="视图模式"
            .options=${VIEW_MODE_OPTIONS}
            .value=${this.viewMode}
            @change=${(e: CustomEvent<{ value: string }>) => {
              this.viewMode = e.detail.value as 'grid' | 'list';
            }}
          ></pine-segmented>
        </pine-filter-bar>

        ${this.viewMode === 'list'
          ? html`
              <pine-data-table
                ?loading=${this.loading && this.projects.length === 0}
                ?empty=${list.length === 0}
                emptyIcon="projects"
                emptyTitle=${this.keyword.trim() ? '没有匹配的项目' : '暂无项目'}
                emptyActionLabel=${this.keyword.trim() ? '' : '新建项目'}
                @empty-action=${() => appState.navigate('/projects/new')}
              >
                <table class="pine-table">
                  <thead>
                    <tr>
                      <th>项目</th>
                      <th>技术栈</th>
                      <th>仓库地址</th>
                      <th>Token 用量</th>
                      <th>AI 引擎</th>
                      <th style="text-align:right;">更新时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${list.map(
                      (p, idx) => html`
                        <tr
                          tabindex="0"
                          style="cursor:pointer;"
                          @click=${() => appState.navigate(`/projects/${p.id}/overview`)}
                          @keydown=${(e: KeyboardEvent) => {
                            if (e.key === 'Enter' || e.key === ' ') {
                              e.preventDefault();
                              appState.navigate(`/projects/${p.id}/overview`);
                            }
                          }}
                        >
                          <td>
                            <div class="row-gap">
                              <span class="avatar ${projectAvatarClass(p, idx)}" style="width:30px;height:30px;border-radius:8px;font-size:12.5px;">
                                ${p.name.slice(0, 1)}
                              </span>
                              <div>
                                <div style="font-weight:600;">${p.name}</div>
                                <div class="mono muted" style="font-size:11.5px;">${p.slug}</div>
                              </div>
                            </div>
                          </td>
                          <td>
                            <div class="row-gap" style="gap:4px;">
                              ${(p.tech_stack ?? []).map((t) => html`<span class="tag">${t}</span>`)}
                            </div>
                          </td>
                          <td class="mono muted" style="font-size:12px;">${primaryRepoDisplay(p)}</td>
                          <td
                            class="mono tnum muted"
                            style="font-size:12px;"
                            title=${`输入 ${formatTokens(p.token_input)} / 输出 ${formatTokens(p.token_output)}`}
                          >
                            ${formatTokens(p.token_total)}
                          </td>
                          <td>
                            <span class="badge badge-primary">
                              ${p.agent_mode === 'codex'
                                ? 'Codex'
                                : p.agent_mode === 'antigravity'
                                  ? 'Antigravity'
                                  : p.agent_mode === 'codebuddy'
                                    ? 'CodeBuddy'
                                    : p.agent_mode === 'cursor'
                                      ? 'Grok Build'
                                      : 'Pine 内置'}
                            </span>
                          </td>
                          <td class="muted tnum" style="text-align:right;">${formatRelativeTime(p.updated_at)}</td>
                        </tr>
                      `
                    )}
                  </tbody>
                </table>
              </pine-data-table>
            `
          : this.loading && this.projects.length === 0
            ? html`
                <div class="grid-3">
                  ${[1, 2, 3].map(() => html`<div class="card card-pad"><div class="skeleton" style="height:128px;"></div></div>`)}
                </div>
              `
            : list.length === 0
              ? html`
                  <pine-empty-state
                    icon="projects"
                    title=${this.keyword.trim() ? '没有匹配的项目' : '暂无项目'}
                    actionLabel=${this.keyword.trim() ? '' : '新建项目'}
                    @action=${() => appState.navigate('/projects/new')}
                  ></pine-empty-state>
                `
              : html`
                  <div class="grid-3">
                    ${list.map(
                      (p, idx) => html`
                        <button
                          type="button"
                          class="card card-hover project-card"
                          style="padding:18px 20px;"
                          @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                        >
                          <div style="display:flex;align-items:flex-start;gap:12px;">
                            <span
                              class="avatar ${projectAvatarClass(p, idx)}"
                              style="width:40px;height:40px;border-radius:10px;font-size:15px;"
                            >
                              ${p.name.slice(0, 1)}
                            </span>
                            <div style="min-width:0;flex:1;">
                              <div style="font-weight:600;font-size:14.5px;" class="truncate">${p.name}</div>
                              <div class="muted truncate" style="font-size:12px;margin-top:2px;">
                                ${p.managed_mode || p.repo_provider === 'managed'
                                  ? '平台托管仓库'
                                  : primaryRepoDisplay(p).replace(/^https?:\/\//, '')}
                              </div>
                            </div>
                            <span class="badge ${p.managed_mode || p.repo_provider === 'managed' ? 'st-ok' : 'st-info'}">
                              ${p.managed_mode || p.repo_provider === 'managed' ? '托管' : '外部'}
                            </span>
                          </div>

                          ${p.description
                            ? html`<p class="line-clamp-2" style="margin:12px 0 0;font-size:13px;color:var(--pine-text-secondary);min-height:38px;">
                                ${p.description}
                              </p>`
                            : html`<div style="min-height:38px;margin-top:12px;"></div>`}

                          <div
                            style="margin-top:12px;padding-top:10px;border-top:1px solid var(--pine-border-subtle);display:flex;align-items:center;justify-content:space-between;font-size:12px;"
                          >
                            <span style="color:var(--pine-text-faint);" class="tnum">更新于 ${formatRelativeTime(p.updated_at)}</span>
                            <span style="color:var(--pine-primary);font-weight:500;">需求与验收 →</span>
                          </div>
                        </button>
                      `
                    )}

                    <button type="button" class="dashed-new" @click=${() => appState.navigate('/projects/new')}>
                      <span class="tile tile-indigo">${pineIcon('plus', 18)}</span>
                      <div style="margin-top:12px;font-weight:600;font-size:14px;">新建项目</div>
                      <div style="margin-top:10px;display:flex;gap:8px;">
                        <span class="btn btn-outline btn-sm">${pineIcon('git', 13)} 接入仓库</span>
                        <span class="btn btn-outline btn-sm">${pineIcon('sparkles', 13)} AI 创建</span>
                      </div>
                    </button>
                  </div>
                `}
      </pine-list-layout>
    `;
  }
}
