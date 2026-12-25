import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type Requirement,
} from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import '../components/mx-empty-state';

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
    dotColor: 'var(--mx-text-faint)',
    match: (s) => s === 'draft' || s === 'planning' || s === 'plan_review',
  },
  {
    key: 'developing',
    label: '构建中',
    dotColor: 'var(--mx-ai)',
    match: (s) => s === 'developing',
  },
  {
    key: 'testing',
    label: '自动门禁',
    dotColor: 'var(--mx-info)',
    match: (s) => s === 'testing' || s === 'failed',
  },
  {
    key: 'reviewing',
    label: '待验收',
    dotColor: 'var(--mx-warning)',
    match: (s) => s === 'reviewing',
  },
  {
    key: 'accepted',
    label: '已通过',
    dotColor: 'var(--mx-primary)',
    match: (s) => s === 'accepted' || s === 'deploying',
  },
  {
    key: 'deployed',
    label: '发布上线',
    dotColor: 'var(--mx-success)',
    match: (s) => s === 'deployed',
  },
];

/**
 * 项目需求 6 列看板与列表双视图（1:1 对齐 design/requirements.html）。
 */
@customElement('mx-requirements-view')
export class MxRequirementsView extends LitElement {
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
  @state() private draftAttachments: Array<{
    name: string;
    mime_type: string;
    kind: string;
    size_bytes: number;
    content_base64: string;
    extracted_text: string;
    preview_url?: string;
  }> = [];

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
        grid-template-columns: repeat(6, minmax(175px, 1fr));
        gap: 12px;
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
      .k-card:focus-visible,
      .mx-table tbody tr:focus-visible {
        outline: 2px solid var(--mx-primary);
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
        background: var(--mx-overlay);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 620px;
        max-width: 100%;
        max-height: 88vh;
        overflow: auto;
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
    // 仅在路由意图首次生效（openNew 或 projectId 变化）时打开弹窗，
    // 避免关闭弹窗后路由尚未同步时被旧 openNew 值再次弹开
    if (this.openNew && (changed.has('openNew') || changed.has('projectId'))) {
      this.showModal = true;
    }
  }

  private async load(): Promise<void> {
    try {
      this.items = (await api.listRequirements(this.projectId)) ?? [];
    } catch {
      appState.showToast('加载需求列表失败', 'danger');
    }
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

  private async handleAttachDraftFiles(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const files = input.files;
    if (!files || files.length === 0) return;
    const remaining = Math.max(0, 5 - this.draftAttachments.length);
    if (remaining === 0) {
      appState.showToast('单条需求最多附带 5 个参考附件', 'warning');
      input.value = '';
      return;
    }
    const next = [...this.draftAttachments];
    for (let i = 0; i < Math.min(files.length, remaining); i++) {
      const file = files[i];
      if (!file) continue;
      if (file.size > 4 * 1024 * 1024) {
        appState.showToast(`「${file.name}」超过 4MB，请压缩后上传`, 'warning');
        continue;
      }
      const dataUrl = await new Promise<string>((resolve) => {
        const reader = new FileReader();
        reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
        reader.onerror = () => resolve('');
        reader.readAsDataURL(file);
      });
      const base64 = dataUrl.includes(',') ? (dataUrl.split(',')[1] ?? '') : '';
      const isImg = file.type.startsWith('image/');
      let extracted = '';
      if (!isImg && file.size < 200 * 1024) {
        extracted = await file.text().catch(() => '');
      }
      next.push({
        name: file.name,
        mime_type: file.type || 'application/octet-stream',
        kind: isImg ? 'image' : 'doc',
        size_bytes: file.size,
        content_base64: base64,
        extracted_text: extracted.slice(0, 3000),
        preview_url: isImg ? dataUrl : undefined,
      });
    }
    this.draftAttachments = next;
    input.value = '';
  }

  private async createReq(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.reqTitle.trim()) return;
    await this.submitCreateReq();
  }

  private async submitCreateReq(): Promise<void> {
    if (!this.reqTitle.trim()) return;
    this.creating = true;
    try {
      const res = await api.createRequirement(this.projectId, {
        title: this.reqTitle.trim(),
        description: this.description.trim(),
        start_now: this.startNow,
        attachments: this.draftAttachments.map((a) => ({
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
                      ? html`<mx-empty-state compact icon="layers" title="暂无需求"></mx-empty-state>`
                      : colItems.map((r) => {
                          const isDev = r.status === 'developing';
                          return html`
                            <div
                              class="k-card ${isDev ? 'ai-flow' : ''}"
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

                              ${r.status === 'planning'
                                ? html`
                                    <div style="font-size:11.5px;color:var(--mx-ai);display:flex;align-items:center;gap:4px;">
                                      ${mxIcon('sparkles', 12)} AI 分析中<span class="caret"></span>
                                    </div>
                                  `
                                : null}

                              ${r.status === 'plan_review'
                                ? html`
                                    <div class="k-mini-preview" style="gap:6px;">
                                      <span style="display:inline-flex;align-items:center;gap:4px;white-space:nowrap;">${mxIcon('sparkles', 12)} 待确认</span>
                                      <span style="color:var(--mx-primary);font-weight:600;white-space:nowrap;">确认 →</span>
                                    </div>
                                  `
                                : null}

                              ${isDev
                                ? html`
                                    <div style="font-size:11.5px;color:var(--mx-ai);display:flex;align-items:center;gap:4px;">
                                      ${mxIcon('sparkles', 12)} 构建中<span class="caret"></span>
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
                <table class="mx-table">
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
                              <mx-empty-state compact icon="list" title="暂无需求记录"></mx-empty-state>
                            </td>
                          </tr>
                        `
                      : filtered.map((r) => {
                          const meta = requirementStatusMeta(r.status);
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
                                <div class="muted truncate" style="font-size:12px;max-width:460px;">
                                  ${r.description}
                                </div>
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
                if (e.target === e.currentTarget) this.resetModal();
              }}
            >
              <form class="modal" @submit=${this.createReq}>
                <div class="row-between" style="margin-bottom:16px;">
                  <h2 style="margin:0;font-size:16px;font-weight:600;display:flex;align-items:center;gap:8px;">
                    ${mxIcon('sparkles', 16)} 创建新研发需求
                  </h2>
                </div>

                <div class="field">
                  <label class="field-label">需求标题 *</label>
                  <input
                    class="input"
                    required
                    placeholder="输入需求标题"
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
                    placeholder="描述期望效果、范围与交互..."
                    .value=${this.description}
                    @input=${(e: Event) => {
                      this.description = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
                <div class="field">
                  <div class="row-between" style="margin-bottom:6px;">
                    <label class="field-label" style="margin:0;">参考附件（可选）</label>
                    <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                      📎 添加附件（${this.draftAttachments.length}/5）
                      <input
                        type="file"
                        multiple
                        style="display:none;"
                        @change=${this.handleAttachDraftFiles}
                      />
                    </label>
                  </div>
                  ${this.draftAttachments.length > 0
                    ? html`
                        <div class="row-gap" style="margin-top:6px;">
                          ${this.draftAttachments.map(
                            (att, idx) => html`
                              <div
                                style="display:inline-flex;align-items:center;gap:6px;padding:4px 8px;border-radius:8px;border:1px solid var(--mx-border);background:var(--mx-surface-subtle);font-size:12px;"
                              >
                                ${att.preview_url
                                  ? html`<img src=${att.preview_url} alt=${att.name} style="width:20px;height:20px;object-fit:cover;border-radius:4px;" />`
                                  : html`<span>📄</span>`}
                                <span class="truncate" style="max-width:140px;">${att.name}</span>
                                <button
                                  type="button"
                                  class="btn btn-ghost btn-sm"
                                  style="height:20px;padding:0 4px;"
                                  @click=${() => {
                                    this.draftAttachments = this.draftAttachments.filter((_, i) => i !== idx);
                                  }}
                                >
                                  ×
                                </button>
                              </div>
                            `
                          )}
                        </div>
                      `
                    : null}
                </div>
                <div class="field">
                  <label style="display:flex;align-items:center;gap:8px;cursor:pointer;font-size:13px;">
                    <input
                      type="checkbox"
                      .checked=${this.startNow}
                      @change=${(e: Event) => {
                        this.startNow = (e.target as HTMLInputElement).checked;
                      }}
                    />
                    <span>创建后立即开始 AI 分析优化</span>
                  </label>
                </div>
                <div class="form-actions">
                  <button
                    type="button"
                    class="btn btn-outline"
                    ?disabled=${this.creating}
                    @click=${this.resetModal}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary" ?disabled=${this.creating}>
                    ${this.creating ? '提交中...' : this.startNow ? '创建并开始分析' : '保存草稿'}
                  </button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
