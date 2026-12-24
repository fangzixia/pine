import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type Requirement,
  type RequirementDraftClarifyResult,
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
    label: '需求对齐',
    dotColor: 'var(--mx-text-faint)',
    match: (s) => s === 'draft' || s === 'planning' || s === 'plan_review',
  },
  {
    key: 'developing',
    label: 'AI 制作中',
    dotColor: 'var(--mx-ai)',
    match: (s) => s === 'developing',
  },
  {
    key: 'testing',
    label: '自动自测',
    dotColor: 'var(--mx-info)',
    match: (s) => s === 'testing' || s === 'failed',
  },
  {
    key: 'reviewing',
    label: '待我验收',
    dotColor: 'var(--mx-warning)',
    match: (s) => s === 'reviewing',
  },
  {
    key: 'accepted',
    label: '已通过验收',
    dotColor: 'var(--mx-primary)',
    match: (s) => s === 'accepted' || s === 'deploying',
  },
  {
    key: 'deployed',
    label: '已上线',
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
  @state() private items: Requirement[] = [];
  @state() private viewMode: 'kanban' | 'list' = 'kanban';
  @state() private priorityFilter: 'all' | 'P0' | 'P1' | 'P2' = 'all';
  @state() private search = '';
  @state() private showModal = false;

  @state() private reqTitle = '';
  @state() private description = '';
  @state() private priority: 'P0' | 'P1' | 'P2' = 'P1';
  @state() private criteriaText = '';
  @state() private startNow = true;
  @state() private creating = false;
  @state() private aiDrafting = false;
  @state() private modalStep: 'input' | 'confirm' = 'input';
  @state() private clarifyingDraft = false;
  @state() private draftClarify: RequirementDraftClarifyResult | null = null;
  @state() private draftAnswers: Record<string, string> = {};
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
      .q-card {
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        min-width: 0;
      }
      .q-opt {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 6px 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        color: var(--mx-text-secondary);
        font-size: 12.5px;
        cursor: pointer;
        font-family: var(--mx-font-sans);
        max-width: 100%;
        white-space: normal;
        text-align: left;
        line-height: 1.45;
        overflow-wrap: anywhere;
        word-break: break-word;
      }
      .q-opt.selected {
        border-color: var(--mx-primary);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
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
    const wasOpen = this.showModal;
    this.showModal = true;
    const title = this.reqTitle.trim();
    const desc = this.description.trim();
    if (!title || desc.length < 2) {
      if (wasOpen) {
        appState.showToast('请先填写需求标题和期望效果，再让 AI 帮你补充与澄清', 'warning');
      }
      return;
    }
    this.aiDrafting = true;
    this.clarifyingDraft = true;
    try {
      const res = await api.clarifyRequirementDraft(this.projectId, { title, description: desc });
      this.draftClarify = res;
      const nextAnswers: Record<string, string> = {};
      for (const q of res.questions ?? []) {
        const preferred = q.recommended && q.options.includes(q.recommended) ? q.recommended : (q.options[0] ?? '');
        if (preferred) nextAnswers[q.id] = preferred;
      }
      this.draftAnswers = nextAnswers;
      if (res.refined_description && res.refined_description.trim()) {
        this.description = res.refined_description.trim();
      }
      const suggested = (res.suggested_criteria ?? []).map((s) => s.trim()).filter(Boolean);
      if (suggested.length > 0) {
        this.criteriaText = suggested.join('\n');
      }
      this.modalStep = 'confirm';
      if (res.ready && (res.questions ?? []).length === 0) {
        appState.showToast('需求描述已足够清晰，请确认后交付 AI', 'success');
      } else {
        appState.showToast('AI 已整理需求说明与待确认细节，请逐项确认', 'success');
      }
    } catch (err) {
      appState.showToast(
        err instanceof ApiClientError ? err.message : 'AI 需求澄清暂时不可用，请手动补充',
        'warning'
      );
    } finally {
      this.aiDrafting = false;
      this.clarifyingDraft = false;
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

  private resetModal(): void {
    this.showModal = false;
    this.modalStep = 'input';
    this.draftClarify = null;
    this.draftAnswers = {};
    this.draftAttachments = [];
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
      const criteria = this.criteriaText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);
      let finalDesc = this.description.trim();
      const qs = this.draftClarify?.questions ?? [];
      if (qs.length > 0) {
        const lines = qs
          .map((q) => {
            const ans = (this.draftAnswers[q.id] ?? '').trim();
            return ans ? `- ${q.question}：${ans}` : '';
          })
          .filter(Boolean);
        if (lines.length > 0) {
          finalDesc = `${finalDesc}\n\n【立项前已确认细节】\n${lines.join('\n')}`.trim();
        }
      }
      const res = await api.createRequirement(this.projectId, {
        title: this.reqTitle.trim(),
        description: finalDesc,
        priority: this.priority,
        criteria,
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
      this.resetModal();
      this.reqTitle = '';
      this.description = '';
      appState.showToast(
        this.startNow ? '需求已创建，AI 正在异步分析需求并准备开发' : '需求草稿已保存',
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
        </div>
        <div style="display:flex;gap:10px;flex-wrap:wrap;">
          <button class="btn btn-outline" @click=${this.aiDecompose}>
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
              placeholder="搜索需求标题、编号或描述..."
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
                                      ${mxIcon('sparkles', 12)} AI 制作中<span class="caret"></span>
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
                      <th>优先级</th>
                      <th>当前阶段</th>
                      <th>验收轮次</th>
                      <th style="text-align:right;">更新时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${filtered.length === 0
                      ? html`
                          <tr>
                            <td colspan="6" style="padding:16px;">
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
                  <div>
                    <h2 style="margin:0;font-size:16px;font-weight:600;display:flex;align-items:center;gap:8px;">
                      ${mxIcon('sparkles', 16)} ${this.modalStep === 'input' ? '创建新研发需求' : '需求分析 · 请确认以下细节'}
                    </h2>
                  </div>
                  ${this.modalStep === 'input'
                    ? html`
                        <button
                          type="button"
                          class="btn btn-ghost btn-sm"
                          ?disabled=${this.aiDrafting || this.clarifyingDraft}
                          @click=${this.aiDecompose}
                        >
                          ${this.aiDrafting ? 'AI 生成中...' : '✨ AI 帮我补充'}
                        </button>
                      `
                    : null}
                </div>

                ${this.aiDrafting
                  ? html`
                      <div class="muted" style="display:flex;align-items:center;gap:8px;font-size:12.5px;margin-bottom:14px;">
                        <span class="dot pulse" style="background:var(--mx-ai);"></span>
                        <span>AI 正在分析需求并识别待确认细节...</span>
                      </div>
                    `
                  : null}

                ${this.modalStep === 'input'
                  ? html`
                      <div class="field">
                        <label class="field-label">需求标题 *</label>
                        <input
                          class="input"
                          required
                          placeholder="例如：把天气换成雨天，或新增客户跟进记录导出"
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
                          placeholder="用业务语言描述期望效果、范围与交互..."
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
                            <span>创建后立即启动 AI 开发</span>
                          </label>
                        </div>
                      </div>
                      <div class="form-actions">
                        <button
                          type="button"
                          class="btn btn-outline"
                          ?disabled=${this.clarifyingDraft || this.creating}
                          @click=${this.resetModal}
                        >
                          取消
                        </button>
                        <button class="btn btn-primary" ?disabled=${this.clarifyingDraft || this.creating}>
                          ${this.clarifyingDraft
                            ? 'AI 正在分析需求...'
                            : this.creating
                              ? '提交中...'
                              : '创建并交付 AI'}
                        </button>
                      </div>
                    `
                  : html`
                      ${this.draftClarify?.summary
                        ? html`
                            <div
                              style="padding:10px 12px;border-radius:10px;background:var(--mx-primary-soft);border:1px solid var(--mx-primary-border);font-size:12.5px;color:var(--mx-text);margin-bottom:14px;line-height:1.55;"
                            >
                              ${this.draftClarify.summary}
                            </div>
                          `
                        : null}

                      ${(this.draftClarify?.questions ?? []).length > 0
                        ? html`
                            <div class="stack-sm" style="margin-bottom:14px;">
                              ${(this.draftClarify?.questions ?? []).map(
                                (q, idx) => html`
                                  <div class="q-card">
                                    <div style="font-size:13px;font-weight:600;margin-bottom:8px;">
                                      ${idx + 1}. ${q.question}
                                    </div>
                                    <div class="row-gap">
                                      ${q.options.map(
                                        (opt) => html`
                                          <button
                                            type="button"
                                            class="q-opt ${this.draftAnswers[q.id] === opt ? 'selected' : ''}"
                                            @click=${() => {
                                              this.draftAnswers = { ...this.draftAnswers, [q.id]: opt };
                                            }}
                                          >
                                            ${opt}${q.recommended === opt && !opt.includes('推荐') ? '（推荐）' : ''}
                                          </button>
                                        `
                                      )}
                                    </div>
                                  </div>
                                `
                              )}
                            </div>
                          `
                        : null}

                      <div class="field">
                        <label class="field-label">需求说明</label>
                        <textarea
                          class="textarea"
                          .value=${this.description}
                          @input=${(e: Event) => {
                            this.description = (e.target as HTMLTextAreaElement).value;
                          }}
                        ></textarea>
                      </div>
                      <div class="field">
                        <label class="field-label">验收标准</label>
                        <textarea
                          class="textarea"
                          placeholder="每行一条；留空则由系统按项目类型生成建议验收标准"
                          .value=${this.criteriaText}
                          @input=${(e: Event) => {
                            this.criteriaText = (e.target as HTMLTextAreaElement).value;
                          }}
                        ></textarea>
                      </div>
                      <div class="form-actions">
                        <button
                          type="button"
                          class="btn btn-outline"
                          @click=${() => {
                            this.modalStep = 'input';
                          }}
                        >
                          返回修改想法
                        </button>
                        <button
                          type="button"
                          class="btn btn-secondary"
                          ?disabled=${this.clarifyingDraft || this.creating}
                          @click=${async () => {
                            this.clarifyingDraft = true;
                            try {
                              const res = await api.clarifyRequirementDraft(this.projectId, {
                                title: this.reqTitle.trim(),
                                description: this.description.trim(),
                                previous_answers: this.draftAnswers,
                              });
                              this.draftClarify = res;
                              this.description = res.refined_description || this.description;
                              if (res.suggested_criteria?.length) {
                                this.criteriaText = res.suggested_criteria.join('\n');
                              }
                              const nextAns: Record<string, string> = {};
                              for (const q of res.questions ?? []) {
                                nextAns[q.id] = q.recommended || q.options?.[0] || '';
                              }
                              this.draftAnswers = nextAns;
                              appState.showToast('已按您的选择更新需求说明与验收标准', 'success');
                            } catch (err) {
                              appState.showToast(
                                err instanceof ApiClientError ? err.message : '重新细化失败，请稍后重试',
                                'danger'
                              );
                            } finally {
                              this.clarifyingDraft = false;
                            }
                          }}
                        >
                          ${this.clarifyingDraft ? '细化中...' : '按我的选择再细化'}
                        </button>
                        <button class="btn btn-primary" ?disabled=${this.creating || this.clarifyingDraft}>
                          ${this.creating ? '创建中...' : '确认需求并开始制作'}
                        </button>
                      </div>
                    `}
              </form>
            </div>
          `
        : null}
    `;
  }
}
