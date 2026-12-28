import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type LiveActivityEvent,
  type LiveRequirementStateEvent,
  type Requirement,
} from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import { liveEvents } from '../state/live-events';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/pine-ai-composer';
import type { AIComposerAttachment, AIComposerSubmitDetail } from '../components/pine-ai-composer';

interface KanbanColumn {
  key: string;
  label: string;
  dotColor: string;
  match: (status: Requirement['status']) => boolean;
}

const KANBAN_COLS: KanbanColumn[] = [
  {
    key: 'draft',
    label: '需求草稿',
    dotColor: 'var(--pine-text-faint)',
    match: (s) => s === 'draft' || s === 'planning' || s === 'plan_review',
  },
  {
    key: 'developing',
    label: '构建中',
    dotColor: 'var(--pine-ai)',
    match: (s) => s === 'developing',
  },
  {
    key: 'testing',
    label: '自动门禁',
    dotColor: 'var(--pine-info)',
    match: (s) => s === 'testing' || s === 'failed',
  },
  {
    key: 'reviewing',
    label: '待验收',
    dotColor: 'var(--pine-warning)',
    match: (s) => s === 'reviewing',
  },
  {
    key: 'accepted',
    label: '已通过',
    dotColor: 'var(--pine-primary)',
    match: (s) => s === 'accepted' || s === 'deploying',
  },
  {
    key: 'deployed',
    label: '发布上线',
    dotColor: 'var(--pine-success)',
    match: (s) => s === 'deployed',
  },
];

/**
 * 项目需求 6 列看板与列表双视图（1:1 对齐 design/requirements.html）。
 */
@customElement('pine-requirements-view')
export class PineRequirementsView extends LitElement {
  @property({ type: String }) projectId = '';
  /** 为 true 时进入页面即打开新建需求弹窗（工作台等外部入口直达） */
  @property({ type: Boolean }) openNew = false;
  @state() private items: Requirement[] = [];
  @state() private viewMode: 'kanban' | 'list' = 'kanban';
  @state() private search = '';
  @state() private showModal = false;

  @state() private reqTitle = '';
  @state() private description = '';
  @state() private startNow = true;
  @state() private creating = false;
  @state() private draftAttachments: AIComposerAttachment[] = [];
  @state() private liveVersion = 0;

  private reloadTimer: number | null = null;

  private readonly onLiveActivity = (evt: Event): void => {
    const detail = (evt as CustomEvent<LiveActivityEvent>).detail;
    if (!detail || (detail.project_id && detail.project_id !== this.projectId)) return;
    this.liveVersion += 1;
  };

  private readonly onLiveRequirementState = (evt: Event): void => {
    const detail = (evt as CustomEvent<LiveRequirementStateEvent>).detail;
    if (!detail || detail.project_id !== this.projectId) return;
    const idx = this.items.findIndex((r) => r.id === detail.id);
    if (idx >= 0) {
      const target = this.items[idx];
      if (!target) return;
      const next = [...this.items];
      next[idx] = {
        ...target,
        status: detail.status,
        current_round: detail.current_round,
        updated_at: detail.updated_at,
      };
      this.items = next;
      return;
    }
    this.scheduleSilentReload();
  };

  private readonly onLiveReconnected = (): void => {
    this.scheduleSilentReload();
  };

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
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
        color: var(--pine-text-subtle);
      }
      .search-box .input {
        padding-left: 32px;
        height: 34px;
      }
      .kanban-board {
        display: grid;
        grid-template-columns: repeat(6, minmax(175px, 1fr));
        gap: 12px;
        overflow-x: auto;
        padding-bottom: 12px;
        align-items: start;
      }
      .kanban-col {
        background: var(--pine-bg-subtle);
        border: 1px solid var(--pine-line);
        border-radius: var(--pine-radius-lg);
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
        color: var(--pine-text);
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
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        color: var(--pine-text-muted);
      }
      .k-card {
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        border-radius: var(--pine-radius-md);
        padding: 13px;
        margin-bottom: 10px;
        cursor: pointer;
        box-shadow: var(--pine-shadow-xs);
        transition: transform 0.14s ease, box-shadow 0.14s ease, border-color 0.14s ease;
      }
      .k-card:hover {
        transform: translateY(-1px);
        box-shadow: var(--pine-shadow-hover);
        border-color: var(--pine-line-strong);
      }
      .k-card:focus-visible,
      .pine-table tbody tr:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 2px;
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
        color: var(--pine-text);
        line-height: 1.4;
        margin-bottom: 8px;
      }
      .k-foot {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 6px;
        font-size: 11.5px;
        color: var(--pine-text-muted);
        margin-top: 8px;
      }
      .k-live-row {
        display: flex;
        align-items: center;
        gap: 4px;
        min-width: 0;
        min-height: 17px;
        font-size: 11.5px;
        color: var(--pine-ai);
      }
      .k-live-icon {
        flex-shrink: 0;
        display: inline-flex;
        align-items: center;
      }
      .k-mini-preview {
        padding: 7px 9px;
        border-radius: 7px;
        background: var(--pine-bg-subtle);
        border: 1px solid var(--pine-line);
        font-size: 11.5px;
        color: var(--pine-text-muted);
        display: flex;
        align-items: center;
        justify-content: space-between;
        margin-top: 6px;
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: var(--pine-overlay);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 660px;
        max-width: 100%;
        max-height: 88vh;
        overflow: auto;
        background: var(--pine-surface);
        border: 1px solid var(--pine-line);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-lg);
        padding: 20px 22px 22px;
      }
      .composer-title-row {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 12px 14px 8px;
      }
      .composer-title-input {
        width: 100%;
        border: none;
        outline: none;
        background: transparent;
        color: var(--pine-text);
        font-size: 15px;
        font-weight: 600;
        font-family: var(--pine-font-sans);
      }
      .composer-title-input::placeholder {
        color: var(--pine-text-faint);
        font-weight: 500;
      }
      .mode-pill-group {
        display: inline-flex;
        align-items: center;
        padding: 2px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border);
      }
      .mode-pill {
        height: 24px;
        padding: 0 9px;
        border: none;
        border-radius: 6px;
        background: transparent;
        color: var(--pine-text-muted);
        font-size: 12px;
        font-weight: 500;
        font-family: var(--pine-font-sans);
        cursor: pointer;
        transition: background 140ms ease, color 140ms ease;
      }
      .mode-pill.active {
        background: var(--pine-surface);
        color: var(--pine-text);
        box-shadow: var(--pine-shadow-seg-active);
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    liveEvents.addEventListener('activity', this.onLiveActivity);
    liveEvents.addEventListener('requirement-state', this.onLiveRequirementState);
    liveEvents.addEventListener('reconnected', this.onLiveReconnected);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    liveEvents.removeEventListener('activity', this.onLiveActivity);
    liveEvents.removeEventListener('requirement-state', this.onLiveRequirementState);
    liveEvents.removeEventListener('reconnected', this.onLiveReconnected);
    if (this.reloadTimer !== null) {
      window.clearTimeout(this.reloadTimer);
      this.reloadTimer = null;
    }
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
    // 仅在路由意图首次生效（openNew 或 projectId 变化）时打开弹窗，
    // 避免关闭弹窗后路由尚未同步时被旧 openNew 值再次弹开
    if (this.openNew && (changed.has('openNew') || changed.has('projectId'))) {
      this.showModal = true;
    }
  }

  private scheduleSilentReload(): void {
    if (!this.projectId) return;
    if (this.reloadTimer !== null) {
      window.clearTimeout(this.reloadTimer);
    }
    this.reloadTimer = window.setTimeout(() => {
      this.reloadTimer = null;
      void this.load(true);
    }, 300);
  }

  private async load(silent = false): Promise<void> {
    try {
      const list = (await api.listRequirements(this.projectId)) ?? [];
      this.items = list;
      liveEvents.seedFromRequirements(list);
    } catch {
      if (!silent) {
        appState.showToast('加载需求列表失败', 'danger');
      }
    }
  }

  private liveMessage(req: Requirement, fallback: string): string {
    void this.liveVersion;
    return liveEvents.getRequirementActivity(req.id)?.text ?? req.latest_activity?.text ?? fallback;
  }

  private async quickDeploy(e: Event, req: Requirement): Promise<void> {
    e.stopPropagation();
    const ok = await appState.confirm({
      title: `确认发布需求 #${req.seq_number} 到生产环境？`,
      message: `「${req.title}」将通过上线发布流程部署到生产环境。`,
      confirmText: '确认发布',
      cancelText: '取消',
      tone: 'primary',
    });
    if (!ok) return;
    try {
      await api.transitionRequirement(req.id, 'deploying', '看板一键部署到生产');
      appState.showToast(`需求 #${req.seq_number} 已进入生产部署`, 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '触发部署失败', 'danger');
    }
  }

  private resetModal(syncRoute = true): void {
    this.showModal = false;
    this.draftAttachments = [];
    if (syncRoute && this.openNew) {
      appState.navigate(`/projects/${this.projectId}/requirements`);
    }
  }

  private async submitCreateReq(detail?: AIComposerSubmitDetail): Promise<void> {
    const desc = (detail?.text ?? this.description).trim();
    const attachments = detail?.attachments ?? this.draftAttachments;
    const title = this.reqTitle.trim();
    if (!title && !desc && attachments.length === 0) {
      appState.showToast('请输入需求描述或标题', 'warning');
      return;
    }
    this.creating = true;
    try {
      const res = await api.createRequirement(this.projectId, {
        title,
        description: desc,
        start_now: this.startNow,
        attachments: attachments.map((a) => ({
          name: a.name,
          mime_type: a.mime_type,
          kind: a.kind,
          size_bytes: a.size_bytes,
          content_base64: a.content_base64,
          extracted_text: a.extracted_text,
        })),
      });
      this.resetModal(false);
      this.reqTitle = '';
      this.description = '';
      appState.showToast(
        this.startNow ? '需求已创建，AI 正在结合代码库分析优化' : '需求草稿已保存',
        'success'
      );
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
      if (q && !`${r.title} ${r.description} #${r.seq_number} ${r.branch_name}`.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">需求看板</h1>
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap;">
          <button
            class="btn btn-primary"
            @click=${() => {
              this.showModal = true;
            }}
          >
            ${pineIcon('plus', 15)} 新建需求
          </button>
        </div>
      </div>

      <div class="toolbar">
        <div class="toolbar-left">
          <div class="search-box">
            ${pineIcon('search', 14)}
            <input
              class="input"
              placeholder="搜索需求标题、编号或描述..."
              .value=${this.search}
              @input=${(e: Event) => {
                this.search = (e.target as HTMLInputElement).value;
              }}
            />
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
              ${pineIcon('kanban', 13)} 看板
            </button>
            <button
              class="${this.viewMode === 'list' ? 'active' : ''}"
              @click=${() => {
                this.viewMode = 'list';
              }}
            >
              ${pineIcon('list', 13)} 列表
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
                      ? html`<pine-empty-state compact icon="layers" title="暂无需求"></pine-empty-state>`
                      : colItems.map((r) => {
                          const isAiRunning =
                            r.status === 'planning' ||
                            r.status === 'developing' ||
                            r.status === 'testing' ||
                            r.status === 'deploying';
                          const fallbackLive =
                            r.status === 'planning'
                              ? 'AI 分析中'
                              : r.status === 'developing'
                                ? '构建中'
                                : r.status === 'testing'
                                  ? '自动门禁检查中'
                                  : '部署发布中';
                          const liveText = isAiRunning ? this.liveMessage(r, fallbackLive) : '';
                          return html`
                            <div
                              class="k-card ${isAiRunning ? 'ai-flow' : ''}"
                              role="link"
                              tabindex="0"
                              aria-label=${`查看需求：${r.title}`}
                              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`)}
                              @keydown=${(e: KeyboardEvent) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault();
                                  appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`);
                                }
                              }}
                            >
                              <div class="k-card-top">
                                <span class="mono muted" style="font-size:11.5px;">#${r.seq_number}</span>
                              </div>
                              <div class="k-title">${r.title}</div>

                              ${isAiRunning
                                ? html`
                                    <div class="k-live-row" title=${liveText}>
                                      <span class="k-live-icon">${pineIcon('sparkles', 12)}</span>
                                      <span class="live-msg-line">
                                        <span class="live-msg-text">${liveText}</span>
                                        <span class="live-caret" aria-hidden="true"></span>
                                      </span>
                                    </div>
                                  `
                                : null}

                              ${r.status === 'plan_review'
                                ? html`
                                    <div class="k-mini-preview" style="gap:6px;">
                                      <span style="display:inline-flex;align-items:center;gap:4px;white-space:nowrap;">${pineIcon('sparkles', 12)} 待确认</span>
                                      <span style="color:var(--pine-primary);font-weight:600;white-space:nowrap;">确认 →</span>
                                    </div>
                                  `
                                : null}

                              ${r.status === 'reviewing'
                                ? html`
                                    <div class="k-mini-preview">
                                      <span>${pineIcon('eye', 12)} 预览环境就绪</span>
                                      <span style="color:var(--pine-primary);font-weight:600;">去验收 →</span>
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
                                      ${pineIcon('rocket', 12)} 部署到生产
                                    </button>
                                  `
                                : null}

                              <div class="k-foot">
                                <span class="tnum">第 ${Math.max(1, r.current_round)} 轮</span>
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
                <table class="pine-table">
                  <thead>
                    <tr>
                      <th>编号</th>
                      <th>需求标题</th>
                      <th>当前阶段</th>
                      <th>验收轮次</th>
                      <th style="text-align:right;">更新时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${filtered.length === 0
                      ? html`
                          <tr>
                            <td colspan="5" style="padding:16px;">
                              <pine-empty-state compact icon="list" title="暂无需求记录"></pine-empty-state>
                            </td>
                          </tr>
                        `
                      : filtered.map((r) => {
                          const meta = requirementStatusMeta(r.status);
                          const isAiRunning =
                            r.status === 'planning' ||
                            r.status === 'developing' ||
                            r.status === 'testing' ||
                            r.status === 'deploying';
                          const liveText = isAiRunning ? this.liveMessage(r, meta.label) : '';
                          return html`
                            <tr
                              tabindex="0"
                              style="cursor:pointer;"
                              aria-label=${`查看需求：${r.title}`}
                              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`)}
                              @keydown=${(e: KeyboardEvent) => {
                                if (e.key === 'Enter' || e.key === ' ') {
                                  e.preventDefault();
                                  appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`);
                                }
                              }}
                            >
                              <td class="mono muted">#${r.seq_number}</td>
                              <td>
                                <div style="font-weight:600;">${r.title}</div>
                                ${isAiRunning
                                  ? html`
                                      <div class="k-live-row mono" style="max-width:460px;margin-top:2px;" title=${liveText}>
                                        <span class="live-msg-line">
                                          <span class="live-msg-text">${liveText}</span>
                                          <span class="live-caret" aria-hidden="true"></span>
                                        </span>
                                      </div>
                                    `
                                  : html`
                                      <div class="muted truncate" style="font-size:12px;max-width:460px;">
                                        ${r.description}
                                      </div>
                                    `}
                              </td>
                              <td>
                                <span class="badge ${this.statusBadgeClass(meta.tone)}">
                                  <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
                                </span>
                              </td>
                              <td class="tnum muted" style="font-size:12.5px;">
                                第 ${Math.max(1, r.current_round)} 轮
                              </td>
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
                if (e.target === e.currentTarget && !this.creating) this.resetModal();
              }}
            >
              <div class="modal" role="dialog" aria-modal="true" aria-label="新建研发需求">
                <div class="row-between" style="margin-bottom:14px;">
                  <h2 style="margin:0;font-size:15.5px;font-weight:600;display:flex;align-items:center;gap:8px;">
                    ${pineIcon('sparkles', 16)} 新建研发需求
                  </h2>
                  <button
                    type="button"
                    class="btn btn-ghost btn-sm"
                    aria-label="关闭弹窗"
                    ?disabled=${this.creating}
                    @click=${() => this.resetModal()}
                  >
                    ×
                  </button>
                </div>

                <pine-ai-composer
                  size="hero"
                  .value=${this.description}
                  .attachments=${this.draftAttachments}
                  .busy=${this.creating}
                  .allowEmptySubmit=${Boolean(this.reqTitle.trim())}
                  placeholder="描述期望效果、业务范围或排查目标，可直接拖入文件或 Ctrl+V 粘贴截图..."
                  attachLabel="附件"
                  hint="Enter 提交 · Shift+Enter 换行"
                  submitLabel=${this.creating ? '提交中...' : this.startNow ? '创建并分析' : '保存草稿'}
                  @value-change=${(e: CustomEvent<{ value: string }>) => {
                    this.description = e.detail.value;
                  }}
                  @attachments-change=${(e: CustomEvent<{ attachments: AIComposerAttachment[] }>) => {
                    this.draftAttachments = e.detail.attachments;
                  }}
                  @composer-warning=${(e: CustomEvent<{ message: string }>) => {
                    appState.showToast(e.detail.message, 'warning');
                  }}
                  @composer-submit=${(e: CustomEvent<AIComposerSubmitDetail>) => {
                    void this.submitCreateReq(e.detail);
                  }}
                >
                  <div slot="top" class="composer-title-row">
                    <input
                      class="composer-title-input"
                      placeholder="需求标题（可选，留空自动从首句提炼）"
                      .value=${this.reqTitle}
                      ?disabled=${this.creating}
                      @input=${(e: Event) => {
                        this.reqTitle = (e.target as HTMLInputElement).value;
                      }}
                      @keydown=${(e: KeyboardEvent) => {
                        if (e.key === 'Enter' && !e.isComposing && e.keyCode !== 229) {
                          e.preventDefault();
                          void this.submitCreateReq();
                        }
                      }}
                    />
                  </div>
                  <div slot="toolbar-left" class="mode-pill-group" role="group" aria-label="创建后处理方式">
                    <button
                      type="button"
                      class="mode-pill ${this.startNow ? 'active' : ''}"
                      ?disabled=${this.creating}
                      @click=${() => {
                        this.startNow = true;
                      }}
                    >
                      立即 AI 分析
                    </button>
                    <button
                      type="button"
                      class="mode-pill ${!this.startNow ? 'active' : ''}"
                      ?disabled=${this.creating}
                      @click=${() => {
                        this.startNow = false;
                      }}
                    >
                      仅存草稿
                    </button>
                  </div>
                </pine-ai-composer>
              </div>
            </div>
          `
        : null}
    `;
  }
}
