import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, formatTokens, primaryRepoDisplay, type Project } from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineCardStyles, pineFormStyles } from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import { projectAvatarClass } from '../components/pine-app-shell';
import '../components/pine-charts';
import '../components/pine-empty-state';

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
      .summary-tile {
        display: flex;
        align-items: center;
        gap: 12px;
        padding: 12px 16px;
      }

      .toolbar {
        display: flex;
        align-items: center;
        gap: 10px;
        margin-bottom: 20px;
        flex-wrap: wrap;
      }

      .search-box {
        position: relative;
        width: 280px;
      }

      .search-box .search-ic {
        position: absolute;
        left: 11px;
        top: 50%;
        transform: translateY(-50%);
        color: var(--pine-text-faint);
        pointer-events: none;
      }

      .repo-strip {
        margin-top: 14px;
        display: flex;
        align-items: flex-end;
        justify-content: space-between;
        gap: 12px;
        border-radius: 8px;
        background: var(--pine-surface-subtle);
        padding: 10px 12px;
      }

      .dashed-new {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        border-radius: 12px;
        border: 2px dashed var(--pine-border-strong);
        background: var(--pine-surface-subtle);
        padding: 24px;
        text-align: center;
        cursor: pointer;
        transition: border-color 150ms, background 150ms;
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
      appState.projects = this.projects;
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

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">项目</h1>
        </div>
        <button class="btn btn-primary" @click=${() => appState.navigate('/projects/new')}>
          ${pineIcon('plus', 15)} 新建项目
        </button>
      </div>

      <!-- 4 张产品视角汇总条 -->
      <div class="grid-4" style="margin-bottom:20px;">
        <div class="card summary-tile">
          <span class="tile tile-indigo">${pineIcon('projects', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--pine-text-muted);">全部项目</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">${this.projects.length}</div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-emerald">${pineIcon('sparkles', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--pine-text-muted);">平台托管源码</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">
              ${this.projects.filter((p) => p.managed_mode || p.repo_provider === 'managed').length}
            </div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-violet">${pineIcon('globe', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--pine-text-muted);">外部仓库接入</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">
              ${this.projects.filter((p) => !p.managed_mode && p.repo_provider !== 'managed').length}
            </div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-amber">${pineIcon('check', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--pine-text-muted);">累计 AI 协作</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">
              ${formatTokens(this.projects.reduce((acc, p) => acc + (p.token_total ?? 0), 0))}
            </div>
          </div>
        </div>
      </div>

      <!-- 筛选与视图切换栏 -->
      <div class="toolbar">
        <div class="search-box">
          <span class="search-ic">${pineIcon('search', 15)}</span>
          <input
            class="input"
            style="padding-left:34px;"
            placeholder="搜索项目名称或仓库"
            .value=${this.keyword}
            @input=${(e: Event) => {
              this.keyword = (e.target as HTMLInputElement).value;
            }}
          />
        </div>
        <div style="margin-left:auto;display:flex;align-items:center;gap:10px;">
          <div class="seg">
            <button
              class=${this.viewMode === 'grid' ? 'on' : ''}
              @click=${() => {
                this.viewMode = 'grid';
              }}
            >
              ${pineIcon('dashboard', 14)} 卡片
            </button>
            <button
              class=${this.viewMode === 'list' ? 'on' : ''}
              @click=${() => {
                this.viewMode = 'list';
              }}
            >
              ${pineIcon('list', 14)} 列表
            </button>
          </div>
        </div>
      </div>

      ${this.loading && this.projects.length === 0
        ? html`<div class="card card-pad muted">正在加载项目...</div>`
        : list.length === 0
          ? html`
              <pine-empty-state
                icon="projects"
                title=${this.keyword.trim() ? '没有匹配的项目' : '暂无项目'}
                actionLabel=${this.keyword.trim() ? '' : '新建项目'}
                @action=${() => appState.navigate('/projects/new')}
              ></pine-empty-state>
            `
          : this.viewMode === 'list'
          ? html`
              <div class="card">
                <div class="table-wrap">
                  <table class="pine-table">
                    <thead>
                      <tr>
                        <th>项目</th>
                        <th>技术栈</th>
                        <th>仓库地址</th>
                        <th>Token 用量</th>
                        <th>AI 引擎</th>
                        <th>更新时间</th>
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
                              <div style="display:flex;align-items:center;gap:10px;">
                                <span class="avatar ${projectAvatarClass(p, idx)}" style="width:32px;height:32px;border-radius:8px;font-size:13px;">
                                  ${p.name.slice(0, 1)}
                                </span>
                                <div>
                                  <div style="font-weight:600;">${p.name}</div>
                                  <div class="mono muted" style="font-size:11.5px;">${p.slug}</div>
                                </div>
                              </div>
                            </td>
                            <td>
                              <div style="display:flex;gap:4px;flex-wrap:wrap;">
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
                            <td><span class="badge badge-primary">${p.agent_mode}</span></td>
                            <td class="muted">${formatRelativeTime(p.updated_at)}</td>
                          </tr>
                        `
                      )}
                    </tbody>
                  </table>
                </div>
              </div>
            `
          : html`
              <div class="grid-3">
                ${list.map(
                  (p, idx) => html`
                    <button
                      type="button"
                      class="card card-hover project-card"
                      style="padding:20px;"
                      @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                    >
                      <div style="display:flex;align-items:flex-start;gap:12px;">
                        <span
                          class="avatar ${projectAvatarClass(p, idx)}"
                          style="width:44px;height:44px;border-radius:12px;font-size:16px;"
                        >
                          ${p.name.slice(0, 1)}
                        </span>
                        <div style="min-width:0;flex:1;">
                          <div style="font-weight:600;font-size:15px;" class="truncate">${p.name}</div>
                          <div class="muted" style="font-size:12px;margin-top:2px;">
                            ${p.managed_mode || p.repo_provider === 'managed' ? '平台托管仓库' : primaryRepoDisplay(p).replace(/^https?:\/\//, '')}
                          </div>
                        </div>
                        <span class="badge ${p.managed_mode || p.repo_provider === 'managed' ? 'st-ok' : 'st-info'}">
                          ${p.managed_mode || p.repo_provider === 'managed' ? '平台托管仓库' : '外部仓库'}
                        </span>
                      </div>

                      ${p.description
                        ? html`<p class="line-clamp-2" style="margin:12px 0 0;font-size:13.5px;color:var(--pine-text-secondary);min-height:40px;">
                            ${p.description}
                          </p>`
                        : html`<div style="min-height:40px;margin-top:12px;"></div>`}

                      <div style="margin-top:14px;padding-top:12px;border-top:1px solid var(--pine-border-subtle);display:flex;align-items:center;justify-content:space-between;font-size:12px;">
                        <span style="color:var(--pine-text-faint);">更新于 ${formatRelativeTime(p.updated_at)}</span>
                        <span style="color:var(--pine-primary);font-weight:500;">需求与验收 →</span>
                      </div>
                    </button>
                  `
                )}

                <!-- 1:1 虚线新建项目卡 -->
                <button type="button" class="dashed-new" @click=${() => appState.navigate('/projects/new')}>
                  <span class="tile tile-indigo tile-lg">${pineIcon('plus', 20)}</span>
                  <div style="margin-top:14px;font-weight:600;font-size:15px;">新建项目</div>
                  <div style="margin-top:14px;display:flex;gap:8px;">
                    <span class="btn btn-outline btn-sm">${pineIcon('git', 13)} 接入仓库</span>
                    <span class="btn btn-outline btn-sm">${pineIcon('sparkles', 13)} AI 创建</span>
                  </div>
                </button>
              </div>
            `}
    `;
  }
}
