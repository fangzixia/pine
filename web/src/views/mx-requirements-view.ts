import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, ApiClientError, type Requirement } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

interface KanbanColumn {
  key: string;
  label: string;
  dotColor: string;
  match: (status: Requirement['status']) => boolean;
}

const KANBAN_COLS: KanbanColumn[] = [
  {
    key: 'draft',
    label: '草稿 / 规划',
    dotColor: '#94a3b8',
    match: (s) => s === 'draft' || s === 'planning' || s === 'plan_review',
  },
  {
    key: 'developing',
    label: 'AI 开发中',
    dotColor: '#7c3aed',
    match: (s) => s === 'developing',
  },
  {
    key: 'testing',
    label: '自动测试',
    dotColor: '#0ea5e9',
    match: (s) => s === 'testing' || s === 'failed',
  },
  {
    key: 'reviewing',
    label: '待验收',
    dotColor: '#f59e0b',
    match: (s) => s === 'reviewing',
  },
  {
    key: 'accepted',
    label: '已验收',
    dotColor: '#4f46e5',
    match: (s) => s === 'accepted' || s === 'deploying',
  },
  {
    key: 'deployed',
    label: '已部署',
    dotColor: '#10b981',
    match: (s) => s === 'deployed',
  },
];

/**
 * 项目需求 6 列看板与列表双视图（1:1 对齐 design/requirements.html）。
 */
@customElement('mx-requirements-view')
export class MxRequirementsView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private items: Requirement[] = [];
  @state() private viewMode: 'kanban' | 'list' = 'kanban';
  @state() private priorityFilter: 'all' | 'P0' | 'P1' | 'P2' = 'all';
  @state() private search = '';
  @state() private showModal = false;

  @state() private reqTitle = '';
  @state() private description = '';
  @state() private priority: 'P0' | 'P1' | 'P2' = 'P1';
  @state() private criteriaText = '构建与单元测试全部通过\n隔离预览环境可正常访问交互';
  @state() private startNow = true;
  @state() private creating = false;
  @state() private aiDrafting = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .toolbar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        margin-bottom: 18px;
        flex-wrap: wrap;
      }
      .toolbar-left {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }
      .search-box {
        position: relative;
        width: 240px;
      }
      .search-box svg {
        position: absolute;
        left: 10px;
        top: 50%;
        transform: translateY(-50%);
        color: var(--mx-text-subtle);
      }
      .search-box .input {
        padding-left: 32px;
        height: 34px;
      }
      .kanban-board {
        display: grid;
        grid-template-columns: repeat(6, minmax(230px, 1fr));
        gap: 14px;
        overflow-x: auto;
        padding-bottom: 12px;
        align-items: start;
      }
      .kanban-col {
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-lg);
        padding: 12px;
        min-height: 420px;
      }
      .col-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        margin-bottom: 12px;
        padding: 0 2px;
      }
      .col-title {
        display: flex;
        align-items: center;
        gap: 7px;
        font-size: 13px;
        font-weight: 600;
        color: var(--mx-text);
      }
      .col-dot {
        width: 8px;
        height: 8px;
        border-radius: 50%;
      }
      .col-count {
        font-size: 11.5px;
        font-weight: 600;
        padding: 1px 7px;
        border-radius: 999px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        color: var(--mx-text-muted);
      }
      .k-card {
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-md);
        padding: 13px;
        margin-bottom: 10px;
        cursor: pointer;
        box-shadow: var(--mx-shadow-xs);
        transition: transform 0.14s ease, box-shadow 0.14s ease, border-color 0.14s ease;
      }
      .k-card:hover {
        transform: translateY(-1px);
        box-shadow: var(--mx-shadow-hover);
        border-color: var(--mx-line-strong);
      }
      .k-card-top {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 6px;
        margin-bottom: 7px;
      }
      .k-title {
        font-size: 13px;
        font-weight: 600;
        color: var(--mx-text);
        line-height: 1.4;
        margin-bottom: 8px;
      }
      .k-foot {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 6px;
        font-size: 11.5px;
        color: var(--mx-text-muted);
        margin-top: 8px;
      }
      .k-prog {
        height: 4px;
        border-radius: 999px;
        background: var(--mx-line);
        overflow: hidden;
        margin-top: 6px;
      }
      .k-prog-fill {
        height: 100%;
        width: 68%;
        background: linear-gradient(90deg, var(--mx-primary), var(--mx-ai));
        border-radius: 999px;
      }
      .k-mini-preview {
        padding: 7px 9px;
        border-radius: 7px;
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
        font-size: 11.5px;
        color: var(--mx-text-muted);
        display: flex;
        align-items: center;
        justify-content: space-between;
        margin-top: 6px;
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: rgba(15, 23, 42, 0.45);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 580px;
        max-width: 100%;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-xl);
        box-shadow: var(--mx-shadow-lg);
        padding: 24px;
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    try {
      this.items = (await api.listRequirements(this.projectId)) ?? [];
    } catch {
      appState.showToast('加载需求列表失败', 'danger');
    }
  }

  private async aiDecompose(): Promise<void> {
    this.showModal = true;
    if (!this.reqTitle.trim()) {
      this.reqTitle = '优化仪表盘数据加载与空状态引导';
    }
    this.aiDrafting = true;
    try {
      const res = await api.aiAssist({
        project_id: this.projectId,
        prompt: `请为需求「${this.reqTitle}」生成简洁的技术实现说明和 3 条可验证的验收标准（每条一行）。`,
      });
      this.description = res.reply.slice(0, 320);
      appState.showToast('AI 已生成需求说明建议', 'success');
    } catch {
      appState.showToast('AI 拆解暂时不可用，请手动补充', 'warning');
    } finally {
      this.aiDrafting = false;
    }
  }

  private async quickDeploy(e: Event, req: Requirement): Promise<void> {
    e.stopPropagation();
    try {
      await api.transitionRequirement(req.id, 'deployed', '看板一键部署到生产');
      appState.showToast(`需求 #${req.seq_number} 已进入生产部署`, 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '触发部署失败', 'danger');
    }
  }

  private async createReq(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.reqTitle.trim()) return;
    this.creating = true;
    try {
      const criteria = this.criteriaText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);
      const res = await api.createRequirement(this.projectId, {
        title: this.reqTitle.trim(),
        description: this.description.trim(),
        priority: this.priority,
        criteria,
        start_now: this.startNow,
      });
      this.showModal = false;
      this.reqTitle = '';
      this.description = '';
      appState.showToast(this.startNow ? '需求已创建并启动 AI 研发流水线' : '需求草稿已保存', 'success');
      appState.navigate(`/projects/${this.projectId}/requirements/${res.requirement.id}`);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '创建需求失败', 'danger');
    } finally {
      this.creating = false;
    }
  }

  private statusBadgeClass(tone: string): string {
    switch (tone) {
      case 'success':
        return 'st-ok';
      case 'ai':
        return 'st-ai';
      case 'warning':
        return 'st-warn';
      case 'danger':
        return 'st-err';
      case 'primary':
        return 'st-info';
      default:
        return 'st-muted';
    }
  }

  override render() {
    const q = this.search.trim().toLowerCase();
    const filtered = this.items.filter((r) => {
      if (this.priorityFilter !== 'all' && r.priority !== this.priorityFilter) return false;
      if (q && !`${r.title} ${r.description} #${r.seq_number} ${r.branch_name}`.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">需求看板</h1>
          <p class="page-subtitle">通过 6 阶段全生命周期看板追踪需求从 AI 编码、自动化测试到验收部署</p>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap;">
          <button class="btn btn-secondary" @click=${this.aiDecompose}>
            ${mxIcon('sparkles', 15)} AI 拆解需求
          </button>
          <button
            class="btn btn-primary"
            @click=${() => {
              this.showModal = true;
            }}
          >
            ${mxIcon('plus', 15)} 新建需求
          </button>
        </div>
      </div>

      <div class="toolbar">
        <div class="toolbar-left">
          <div class="search-box">
            ${mxIcon('search', 14)}
            <input
              class="input"
              placeholder="搜索需求标题、编号或分支..."
              .value=${this.search}
              @input=${(e: Event) => {
                this.search = (e.target as HTMLInputElement).value;
              }}
            />
          </div>
          <div class="seg">
            ${(['all', 'P0', 'P1', 'P2'] as const).map(
              (p) => html`
                <button
                  class="${this.priorityFilter === p ? 'active' : ''}"
                  @click=${() => {
                    this.priorityFilter = p;
                  }}
                >
                  ${p === 'all' ? '全部优先级' : p}
                </button>
              `
            )}
          </div>
        </div>

        <div style="display:flex;align-items:center;gap:12px;">
          <span class="muted" style="font-size:12.5px;">共 ${filtered.length} 条</span>
          <div class="seg">
            <button
              class="${this.viewMode === 'kanban' ? 'active' : ''}"
              @click=${() => {
                this.viewMode = 'kanban';
              }}
            >
              ${mxIcon('kanban', 13)} 看板
            </button>
            <button
              class="${this.viewMode === 'list' ? 'active' : ''}"
              @click=${() => {
                this.viewMode = 'list';
              }}
            >
              ${mxIcon('list', 13)} 列表
            </button>
          </div>
        </div>
      </div>

      ${this.viewMode === 'kanban'
        ? html`
            <div class="kanban-board">
              ${KANBAN_COLS.map((col) => {
                const colItems = filtered.filter((r) => col.match(r.status));
                return html`
                  <div class="kanban-col">
                    <div class="col-head">
                      <span class="col-title">
                        <span class="col-dot" style="background:${col.dotColor};"></span>
                        ${col.label}
                      </span>
                      <span class="col-count tnum">${colItems.length}</span>
                    </div>

                    ${colItems.length === 0
                      ? html`<div class="muted" style="font-size:12px;text-align:center;padding:24px 8px;">暂无需求</div>`
                      : colItems.map((r) => {
                          const isDev = r.status === 'developing';
                          return html`
                            <div
                              class="k-card ${isDev ? 'ai-flow' : ''}"
                              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`)}
                            >
                              <div class="k-card-top">
                                <span class="mono muted" style="font-size:11.5px;">#${r.seq_number}</span>
                                <span
                                  class="badge ${r.priority === 'P0'
                                    ? 'tag-p0'
                                    : r.priority === 'P1'
                                      ? 'tag-p1'
                                      : 'tag-p2'}"
                                >
                                  ${r.priority}
                                </span>
                              </div>
                              <div class="k-title">${r.title}</div>

                              ${isDev
                                ? html`
                                    <div style="font-size:11.5px;color:var(--mx-ai);display:flex;align-items:center;gap:4px;">
                                      ${mxIcon('sparkles', 12)} AI 正在编写代码<span class="caret"></span>
                                    </div>
                                  `
                                : null}

                              ${r.status === 'testing'
                                ? html`<div class="k-prog"><div class="k-prog-fill"></div></div>`
                                : null}

                              ${r.status === 'reviewing'
                                ? html`
                                    <div class="k-mini-preview">
                                      <span>${mxIcon('eye', 12)} 预览环境就绪</span>
                                      <span style="color:var(--mx-primary);font-weight:600;">去验收 →</span>
                                    </div>
                                  `
                                : null}

                              ${r.status === 'accepted'
                                ? html`
                                    <button
                                      class="btn btn-primary btn-sm"
                                      style="width:100%;margin-top:8px;"
                                      @click=${(e: Event) => this.quickDeploy(e, r)}
                                    >
                                      ${mxIcon('rocket', 12)} 部署到生产
                                    </button>
                                  `
                                : null}

                              <div class="k-foot">
                                <span class="mono truncate" style="max-width:130px;">${r.branch_name}</span>
                                <span>${formatRelativeTime(r.updated_at)}</span>
                              </div>
                            </div>
                          `;
                        })}
                  </div>
                `;
              })}
            </div>
          `
        : html`
            <div class="card">
              <div class="table-wrap">
                <table class="mx-table">
                  <thead>
                    <tr>
                      <th>编号</th>
                      <th>需求标题</th>
                      <th>优先级</th>
                      <th>状态</th>
                      <th>研发分支</th>
                      <th style="text-align:right;">更新时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${filtered.length === 0
                      ? html`<tr><td colspan="6" class="muted" style="text-align:center;padding:36px;">暂无需求记录</td></tr>`
                      : filtered.map((r) => {
                          const meta = requirementStatusMeta(r.status);
                          return html`
                            <tr
                              style="cursor:pointer;"
                              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`)}
                            >
                              <td class="mono muted">#${r.seq_number}</td>
                              <td>
                                <div style="font-weight:600;">${r.title}</div>
                                <div class="muted truncate" style="font-size:12px;max-width:420px;">
                                  ${r.description}
                                </div>
                              </td>
                              <td>
                                <span
                                  class="badge ${r.priority === 'P0'
                                    ? 'tag-p0'
                                    : r.priority === 'P1'
                                      ? 'tag-p1'
                                      : 'tag-p2'}"
                                >
                                  ${r.priority}
                                </span>
                              </td>
                              <td>
                                <span class="badge ${this.statusBadgeClass(meta.tone)}">
                                  <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
                                </span>
                              </td>
                              <td class="mono muted" style="font-size:12px;">${r.branch_name}</td>
                              <td class="muted" style="text-align:right;">${formatRelativeTime(r.updated_at)}</td>
                            </tr>
                          `;
                        })}
                  </tbody>
                </table>
              </div>
            </div>
          `}

      ${this.showModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showModal = false;
              }}
            >
              <form class="modal" @submit=${this.createReq}>
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:16px;">
                  <h2 style="margin:0;font-size:16px;font-weight:600;display:flex;align-items:center;gap:8px;">
                    ${mxIcon('sparkles', 16)} 创建新研发需求
                  </h2>
                  <button
                    type="button"
                    class="btn btn-ghost btn-sm"
                    ?disabled=${this.aiDrafting}
                    @click=${this.aiDecompose}
                  >
                    ${this.aiDrafting ? 'AI 生成中...' : '✨ AI 帮我补充'}
                  </button>
                </div>
                <div class="field">
                  <label class="field-label">需求标题 *</label>
                  <input
                    class="input"
                    required
                    placeholder="例如：新增用户操作审计日志导出功能"
                    .value=${this.reqTitle}
                    @input=${(e: Event) => {
                      this.reqTitle = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div class="field">
                  <label class="field-label">需求详细说明</label>
                  <textarea
                    class="textarea"
                    placeholder="描述功能范围、接口约定与交互预期..."
                    .value=${this.description}
                    @input=${(e: Event) => {
                      this.description = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
                <div class="grid-2">
                  <div class="field">
                    <label class="field-label">优先级</label>
                    <select
                      class="select"
                      .value=${this.priority}
                      @change=${(e: Event) => {
                        this.priority = (e.target as HTMLSelectElement).value as 'P0' | 'P1' | 'P2';
                      }}
                    >
                      <option value="P0">P0 紧急</option>
                      <option value="P1">P1 高优先级</option>
                      <option value="P2">P2 普通</option>
                    </select>
                  </div>
                  <div class="field">
                    <label class="field-label">执行方式</label>
                    <label style="display:flex;align-items:center;gap:8px;height:36px;cursor:pointer;font-size:13px;">
                      <input
                        type="checkbox"
                        .checked=${this.startNow}
                        @change=${(e: Event) => {
                          this.startNow = (e.target as HTMLInputElement).checked;
                        }}
                      />
                      <span>创建后立即启动 AI 研发流水线</span>
                    </label>
                  </div>
                </div>
                <div class="field">
                  <label class="field-label">验收标准（每行一条）</label>
                  <textarea
                    class="textarea"
                    .value=${this.criteriaText}
                    @input=${(e: Event) => {
                      this.criteriaText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
                <div style="display:flex;justify-content:flex-end;gap:10px;margin-top:12px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary" ?disabled=${this.creating}>
                    ${this.creating ? '提交中...' : '创建并交付 AI'}
                  </button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
