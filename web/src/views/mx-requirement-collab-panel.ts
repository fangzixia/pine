import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type PreviewAnnotation,
  type Requirement,
  type RequirementAttachment,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import '../components/mx-ai-process-bar';

/**
 * 需求详情协作增强面板（对齐 Studio Light/Dark 设计系统）：
 * - 监听上方 `<mx-device-preview>` 的「指哪改哪」`postMessage` 选中事件，自动回填元素定位与坐标；
 * - 集成 AI 需求澄清与 PRD 共创、多模态参考截图/PRD 附件上传、外部 Git PR 一键创建/合并。
 */
@customElement('mx-requirement-collab-panel')
export class MxRequirementCollabPanel extends LitElement {
  /** 当前需求实体 */
  @property({ type: Object }) requirement: Requirement | null = null;
  /** 已挂载附件列表 */
  @property({ type: Array }) attachments: RequirementAttachment[] = [];
  /** 预览标注列表 */
  @property({ type: Array }) annotations: PreviewAnnotation[] = [];

  @state() private tab: 'prd' | 'annotate' | 'pr' = 'prd';
  @state() private answers = '';
  @state() private questions: string[] = [];
  @state() private prdDraft = '';
  @state() private suggestedCriteria: string[] = [];

  @state() private annLabel = '';
  @state() private annSelector = '';
  @state() private annComment = '';
  @state() private annPosX = 50;
  @state() private annPosY = 50;
  @state() private busy = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .panel {
        margin-top: 20px;
        padding: 18px 20px;
      }
      .head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
        margin-bottom: 14px;
      }
      .row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 10px 12px;
        border: 1px solid var(--mx-border);
        border-radius: 9px;
        background: var(--mx-bg-subtle);
        margin-bottom: 8px;
        font-size: 13px;
      }
      .summary-banner {
        padding: 12px 14px;
        border-radius: 10px;
        background: var(--mx-accent-soft);
        border: 1px solid var(--mx-border);
        font-size: 13px;
        margin-bottom: 14px;
        line-height: 1.6;
        color: var(--mx-text);
      }
      .empty-box {
        padding: 24px 16px;
        text-align: center;
        border: 1px dashed var(--mx-border-strong, var(--mx-border));
        border-radius: 10px;
        color: var(--mx-text-muted);
        font-size: 12.5px;
      }
      .picked-pill {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 4px 10px;
        border-radius: 999px;
        background: var(--mx-accent-soft);
        color: var(--mx-accent);
        font-size: 12px;
        font-weight: 600;
        margin-bottom: 10px;
      }
    `,
  ];

  private readonly onInspectorMessage = (e: MessageEvent): void => {
    const data = e.data as {
      type?: string;
      selector?: string;
      element_label?: string;
      pos_x?: number;
      pos_y?: number;
    } | null;
    if (data?.type !== 'mx-inspect-select') return;
    this.tab = 'annotate';
    this.annLabel = data.element_label || '页面元素';
    this.annSelector = data.selector || '';
    this.annPosX = typeof data.pos_x === 'number' ? data.pos_x : 50;
    this.annPosY = typeof data.pos_y === 'number' ? data.pos_y : 50;
    appState.showToast(`已选中预览元素「${this.annLabel}」，请在下方填写修改意见`, 'info');
    this.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
  };

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener('message', this.onInspectorMessage);
  }

  override disconnectedCallback(): void {
    window.removeEventListener('message', this.onInspectorMessage);
    super.disconnectedCallback();
  }

  private emitRefresh(): void {
    this.dispatchEvent(new CustomEvent('refresh-detail', { bubbles: true, composed: true }));
  }

  private async handleFileUpload(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file || !this.requirement) return;
    this.busy = true;
    try {
      const b64 = await new Promise<string>((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result ?? ''));
        reader.onerror = () => reject(new Error('读取文件失败'));
        reader.readAsDataURL(file);
      });
      const kind = file.type.startsWith('image/') ? 'image' : 'prd';
      await api.createRequirementAttachment(this.requirement.id, {
        name: file.name,
        mime_type: file.type || 'application/octet-stream',
        kind,
        size_bytes: file.size,
        content_base64: b64,
        extracted_text: kind === 'image' ? `参考设计图：${file.name}` : `PRD 文档：${file.name}`,
      });
      appState.showToast(`已上传附件「${file.name}」，AI 澄清与开发时可直接参考`, 'success');
      this.emitRefresh();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
    } finally {
      this.busy = false;
      input.value = '';
    }
  }

  private async handleClarify(): Promise<void> {
    if (!this.requirement) return;
    this.busy = true;
    try {
      const res = await api.clarifyRequirement(this.requirement.id, this.answers);
      this.questions = res.clarifying_questions ?? [];
      this.prdDraft = res.clarified_prd;
      this.suggestedCriteria = res.suggested_criteria ?? [];
      appState.showToast('已生成结构化 PRD 草案与验收标准', 'success');
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : 'AI 需求澄清失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleConfirmPRD(startNow: boolean): Promise<void> {
    if (!this.requirement) return;
    const prd = this.prdDraft.trim() || this.requirement.clarified_prd || '';
    this.busy = true;
    try {
      await api.confirmRequirementPRD(this.requirement.id, {
        clarified_prd: prd,
        criteria: this.suggestedCriteria,
        start_develop: startNow,
      });
      appState.showToast(startNow ? 'PRD 已确认并启动 AI 开发' : '结构化 PRD 已保存', 'success');
      this.emitRefresh();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '确认 PRD 失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleAddAnnotation(): Promise<void> {
    if (!this.requirement || !this.annComment.trim()) {
      appState.showToast('请填写修改意见', 'warning');
      return;
    }
    this.busy = true;
    try {
      await api.createPreviewAnnotation(this.requirement.id, {
        element_label: this.annLabel.trim() || '页面区域',
        selector: this.annSelector.trim(),
        pos_x: this.annPosX,
        pos_y: this.annPosY,
        comment: this.annComment.trim(),
      });
      this.annLabel = '';
      this.annSelector = '';
      this.annComment = '';
      appState.showToast('已记录标注，可继续点选或一键提交给 AI 修改', 'success');
      this.emitRefresh();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '保存标注失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleApplyAnnotations(): Promise<void> {
    if (!this.requirement) return;
    this.busy = true;
    try {
      const res = await api.applyPreviewAnnotations(this.requirement.id);
      appState.showToast(`已将 ${res.applied_count} 条可视化标注打包提交给 AI 修改`, 'success');
      this.emitRefresh();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '提交标注失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleCreatePR(): Promise<void> {
    if (!this.requirement) return;
    this.busy = true;
    try {
      const res = await api.createRequirementPR(this.requirement.id);
      appState.showToast(`已创建 PR #${res.pr.pr_number}`, 'success');
      this.emitRefresh();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '创建 PR 失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleMergePR(): Promise<void> {
    if (!this.requirement) return;
    const ok = await appState.confirm({
      title: `合并 PR #${this.requirement.pr_number} 至主分支？`,
      message: '合并后该需求的全部代码变更将进入项目主分支。',
      confirmText: '确认合并',
      tone: 'primary',
    });
    if (!ok) return;
    this.busy = true;
    try {
      await api.mergeRequirementPR(this.requirement.id);
      appState.showToast('PR 已合并至主分支', 'success');
      this.emitRefresh();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '合并 PR 失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  protected override render() {
    if (!this.requirement) return html``;
    const openAnns = this.annotations.filter((a) => a.status === 'open').length;

    return html`
      <section class="card panel">
        ${this.requirement.business_summary
          ? html`
              <div class="summary-banner">
                <strong>${mxIcon('sparkles', 14)} 业务变更解读：</strong>${this.requirement.business_summary}
              </div>
            `
          : null}

        <div class="head">
          <div class="seg">
            <button
              type="button"
              class="${this.tab === 'prd' ? 'active' : ''}"
              @click=${() => (this.tab = 'prd')}
            >
              AI 需求澄清与附件 (${this.attachments.length})
            </button>
            <button
              type="button"
              class="${this.tab === 'annotate' ? 'active' : ''}"
              @click=${() => (this.tab = 'annotate')}
            >
              预览点选标注 (${this.annotations.length})
            </button>
            <button
              type="button"
              class="${this.tab === 'pr' ? 'active' : ''}"
              @click=${() => (this.tab = 'pr')}
            >
              Git PR 交付
            </button>
          </div>
          <label class="btn btn-outline btn-sm" style="cursor:pointer;">
            上传原型截图 / PRD
            <input type="file" style="display:none" @change=${this.handleFileUpload} />
          </label>
        </div>

        ${this.busy
          ? html`
              <div style="margin-bottom:12px;">
                <mx-ai-process-bar
                  active
                  compact
                  title="AI 正在分析需求上下文与协作记录"
                  .steps=${[
                    { label: '读取需求与附件', status: 'done' },
                    { label: '生成澄清建议 / 执行操作', status: 'active' },
                    { label: '更新协作结果', status: 'pending' },
                  ]}
                  detail="处理完成后将自动更新到下方..."
                ></mx-ai-process-bar>
              </div>
            `
          : null}

        ${this.tab === 'prd'
          ? html`
              ${this.attachments.length > 0
                ? html`
                    <div style="margin-bottom:12px;">
                      ${this.attachments.map(
                        (a) => html`
                          <div class="row">
                            <span>
                              <strong>${a.name}</strong>
                              <span class="badge st-info" style="margin-left:6px;">${a.kind === 'image' ? '原型截图' : 'PRD 文档'}</span>
                            </span>
                            <button
                              class="btn btn-ghost btn-sm"
                              @click=${async () => {
                                if (!this.requirement) return;
                                const ok = await appState.confirm({
                                  title: `移除附件「${a.name}」？`,
                                  message: '移除后该附件将不再作为 AI 需求开发的参考资料。',
                                  confirmText: '确认移除',
                                  tone: 'danger',
                                });
                                if (!ok) return;
                                await api.deleteRequirementAttachment(this.requirement.id, a.id);
                                this.emitRefresh();
                              }}
                            >
                              移除
                            </button>
                          </div>
                        `
                      )}
                    </div>
                  `
                : null}
              <textarea
                class="input"
                rows="2"
                placeholder="补充业务规则、目标用户或回答 AI 澄清问题（可选）..."
                .value=${this.answers}
                @input=${(e: Event) => {
                  this.answers = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
              <div style="display:flex; gap:8px; margin:10px 0; flex-wrap:wrap;">
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleClarify}>
                  ${mxIcon('sparkles', 13)} AI 梳理结构化 PRD
                </button>
                ${this.prdDraft || this.requirement.clarified_prd
                  ? html`
                      <button class="btn btn-outline btn-sm" ?disabled=${this.busy} @click=${() => this.handleConfirmPRD(false)}>
                        仅保存 PRD
                      </button>
                      <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${() => this.handleConfirmPRD(true)}>
                        确认 PRD 并启动开发
                      </button>
                    `
                  : null}
              </div>
              ${this.questions.length > 0
                ? html`
                    <div class="summary-banner">
                      <strong>AI 建议确认以下业务细节：</strong>
                      ${this.questions.map((q) => html`<div>• ${q}</div>`)}
                    </div>
                  `
                : null}
              ${this.prdDraft || this.requirement.clarified_prd
                ? html`
                    <textarea
                      class="input"
                      rows="6"
                      .value=${this.prdDraft || this.requirement.clarified_prd || ''}
                      @input=${(e: Event) => {
                        this.prdDraft = (e.target as HTMLTextAreaElement).value;
                      }}
                    ></textarea>
                  `
                : null}
            `
          : null}

        ${this.tab === 'annotate'
          ? html`
              <div class="muted" style="font-size:12.5px; margin-bottom:10px;">
                提示：在上方预览窗口工具栏开启「指哪改哪」后，直接点击页面任意按钮或区块，即可自动回填定位。
              </div>
              ${this.annLabel
                ? html`
                    <div class="picked-pill" title=${this.annSelector || '手动指定'}>
                      ${mxIcon('sparkles', 12)} 已选中：${this.annLabel}
                    </div>
                  `
                : null}
              <div style="display:grid; grid-template-columns: 1fr 2fr auto; gap:8px; margin-bottom:12px;">
                <input
                  class="input"
                  placeholder="页面元素（如：顶部提交按钮）"
                  .value=${this.annLabel}
                  @input=${(e: Event) => {
                    this.annLabel = (e.target as HTMLInputElement).value;
                  }}
                />
                <input
                  class="input"
                  placeholder="填写希望 AI 修改的视觉或交互意见..."
                  .value=${this.annComment}
                  @input=${(e: Event) => {
                    this.annComment = (e.target as HTMLInputElement).value;
                  }}
                />
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleAddAnnotation}>
                  添加标注
                </button>
              </div>
              ${openAnns > 0
                ? html`
                    <div style="margin-bottom:12px;">
                      <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleApplyAnnotations}>
                        将 ${openAnns} 条待处理标注一键交给 AI 修改
                      </button>
                    </div>
                  `
                : null}
              ${this.annotations.length === 0
                ? html`<div class="empty-box">暂无视觉标注。在预览页开启「指哪改哪」点击元素即可快速提意见。</div>`
                : this.annotations.map(
                    (a) => html`
                      <div class="row">
                        <div title=${a.selector || ''}>
                          <span class="badge ${a.status === 'open' ? 'st-warn' : 'st-ok'}">
                            ${a.status === 'open' ? '待修改' : '已提交 AI'}
                          </span>
                          <strong style="margin-left:6px;">${a.element_label || '页面元素'}</strong>：${a.comment}
                        </div>
                        <span class="muted" style="font-size:12px;">${a.created_by}</span>
                      </div>
                    `
                  )}
            `
          : null}

        ${this.tab === 'pr'
          ? html`
              <div style="display:flex; align-items:center; gap:10px; flex-wrap:wrap;">
                ${this.requirement.pr_number
                  ? html`
                      <a class="btn btn-outline btn-sm" href=${this.requirement.pr_url ?? '#'} target="_blank" rel="noopener">
                        ${mxIcon('external', 13)} 查看 PR #${this.requirement.pr_number}
                      </a>
                      <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleMergePR}>
                        验收通过后一键合并至主分支
                      </button>
                    `
                  : html`
                      <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleCreatePR}>
                        自动创建外部 Git Pull Request
                      </button>
                    `}
              </div>
            `
          : null}
      </section>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-requirement-collab-panel': MxRequirementCollabPanel;
  }
}
