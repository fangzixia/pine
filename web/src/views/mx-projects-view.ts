import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { api, formatTokens, primaryRepoDisplay, type Project } from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import { mxBadgeStyles, mxBaseStyles, mxButtonStyles, mxCardStyles, mxFormStyles } from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import { projectAvatarClass } from '../components/mx-app-shell';
import '../components/mx-charts';

/**
 * 1:1 对齐 design/projects.html 的项目管理视图：
 * 4 张汇总条 + 搜索/筛选/卡片列表切换工具栏 + 3 列丰富项目卡（头像、技术栈、仓库与柱状图、进度条）+ 虚线新建项目卡。
 */
@customElement('mx-projects-view')
export class MxProjectsView extends LitElement {
  @state() private projects: Project[] = [];
  @state() private keyword = '';
  @state() private viewMode: 'grid' | 'list' = 'grid';
  @state() private loading = true;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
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
        color: var(--mx-text-faint);
        pointer-events: none;
      }

      .repo-strip {
        margin-top: 14px;
        display: flex;
        align-items: flex-end;
        justify-content: space-between;
        gap: 12px;
        border-radius: 8px;
        background: var(--mx-surface-subtle);
        padding: 10px 12px;
      }

      .dashed-new {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        border-radius: 12px;
        border: 2px dashed var(--mx-border-strong);
        background: var(--mx-surface-subtle);
        padding: 24px;
        text-align: center;
        cursor: pointer;
        transition: border-color 150ms, background 150ms;
      }

      .dashed-new:hover {
        border-color: var(--mx-primary-border);
        background: var(--mx-primary-soft);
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
          <p class="page-subtitle">管理目标 Web 应用的基本信息、仓库与配置。</p>
        </div>
        <button class="btn btn-primary" @click=${() => appState.navigate('/projects/new')}>
          ${mxIcon('plus', 15)} 新建项目
        </button>
      </div>

      <!-- 4 张汇总条 -->
      <div class="grid-4" style="margin-bottom:20px;">
        <div class="card summary-tile">
          <span class="tile tile-indigo">${mxIcon('projects', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--mx-text-muted);">全部项目</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">${this.projects.length}</div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-emerald">${mxIcon('globe', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--mx-text-muted);">已接入</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">${this.projects.length}</div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-violet">${mxIcon('sparkles', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--mx-text-muted);">内置 Agent</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">
              ${this.projects.filter((p) => p.agent_mode !== 'cli').length}
            </div>
          </div>
        </div>
        <div class="card summary-tile">
          <span class="tile tile-amber">${mxIcon('terminal', 16)}</span>
          <div>
            <div style="font-size:12px;color:var(--mx-text-muted);">CLI 托管</div>
            <div style="font-size:18px;font-weight:600;" class="tnum">
              ${this.projects.filter((p) => p.agent_mode === 'cli').length}
            </div>
          </div>
        </div>
      </div>

      <!-- 筛选与视图切换栏 -->
      <div class="toolbar">
        <div class="search-box">
          <span class="search-ic">${mxIcon('search', 15)}</span>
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
              ${mxIcon('dashboard', 14)} 卡片
            </button>
            <button
              class=${this.viewMode === 'list' ? 'on' : ''}
              @click=${() => {
                this.viewMode = 'list';
              }}
            >
              ${mxIcon('list', 14)} 列表
            </button>
          </div>
        </div>
      </div>

      ${this.loading && this.projects.length === 0
        ? html`<div class="card card-pad muted">正在加载项目...</div>`
        : this.viewMode === 'list'
          ? html`
              <div class="card">
                <div class="table-wrap">
                  <table class="mx-table">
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
                            style="cursor:pointer;"
                            @click=${() => appState.navigate(`/projects/${p.id}/overview`)}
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
                    <div
                      class="card card-hover"
                      style="padding:20px;"
                      @click=${() => appState.navigate(`/projects/${p.id}/overview`)}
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
                          <div class="mono muted" style="font-size:12px;">${p.slug}</div>
                        </div>
                        <span class="badge ${p.agent_mode === 'cli' ? 'badge-developing' : 'badge-primary'}">
                          ${p.agent_mode === 'cli' ? 'CLI Agent' : '内置 Agent'}
                        </span>
                      </div>

                      ${p.description
                        ? html`<p class="line-clamp-2" style="margin:12px 0 0;font-size:13.5px;color:var(--mx-text-secondary);min-height:40px;">
                            ${p.description}
                          </p>`
                        : null}

                      <div style="margin-top:12px;display:flex;flex-wrap:wrap;gap:6px;">
                        ${(p.tech_stack ?? []).map((t) => html`<span class="tag">${t}</span>`)}
                      </div>

                      <div class="repo-strip">
                        <div style="min-width:0;flex:1;">
                          <div class="mono truncate" style="font-size:12px;color:var(--mx-text-secondary);display:flex;align-items:center;gap:6px;">
                            ${mxIcon('git', 13)} ${primaryRepoDisplay(p).replace(/^https?:\/\//, '')}
                          </div>
                          <div
                            style="margin-top:4px;font-size:11px;color:var(--mx-text-faint);"
                            title=${`输入 ${formatTokens(p.token_input)} / 输出 ${formatTokens(p.token_output)}`}
                          >
                            分支 ${p.default_branch} · Token ${formatTokens(p.token_total)}
                          </div>
                        </div>
                        <div style="width:76px;flex-shrink:0;">
                          <mx-mini-bars
                            .values=${p.commit_spark?.length ? p.commit_spark : [2, 4, 3, 5, 2, 4, 6]}
                            color=${idx % 3 === 1 ? '#10B981' : idx % 3 === 2 ? '#F59E0B' : '#6366F1'}
                            height=${26}
                          ></mx-mini-bars>
                        </div>
                      </div>

                      <div style="margin-top:14px;padding-top:12px;border-top:1px solid var(--mx-border-subtle);display:flex;align-items:center;justify-content:space-between;font-size:12px;">
                        <span style="display:inline-flex;align-items:center;gap:6px;color:var(--mx-text-secondary);">
                          <span class="dot" style="color:#10b981;"></span>${p.repo_provider || 'git'}
                        </span>
                        <span style="color:var(--mx-text-faint);">更新于 ${formatRelativeTime(p.updated_at)}</span>
                      </div>
                    </div>
                  `
                )}

                <!-- 1:1 虚线新建项目卡 -->
                <div class="dashed-new" @click=${() => appState.navigate('/projects/new')}>
                  <span class="tile tile-indigo tile-lg">${mxIcon('plus', 20)}</span>
                  <div style="margin-top:14px;font-weight:600;font-size:15px;">新建项目</div>
                  <div style="margin-top:4px;max-width:220px;font-size:12px;color:var(--mx-text-muted);line-height:1.5;">
                    接入一个已有的 Git 仓库，或配置部署与存储资源启动 AI 研发
                  </div>
                  <div style="margin-top:14px;display:flex;gap:8px;">
                    <span class="btn btn-outline btn-sm">${mxIcon('git', 13)} 接入仓库</span>
                    <span class="btn btn-outline btn-sm">${mxIcon('sparkles', 13)} AI 创建</span>
                  </div>
                </div>
              </div>
            `}
    `;
  }
}
