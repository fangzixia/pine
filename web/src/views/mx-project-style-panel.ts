import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type ProjectStyle,
  type StyleReferenceImage,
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
import '../components/mx-markdown';
import '../components/mx-ai-process-bar';

/**
 * 通用「项目约束与参考」配置面板（适用于 Web、后端服务、桌面端、CLI 与任意软件项目）：
 * - 不硬编码任何 UI 风格预设或配色表单，把规范落地方式交由 AI 按项目形态自主决策；
 * - 用户只需用自然语言补充项目约束、业务规则或架构偏好，并可选上传参考截图/架构图；
 * - 支持一键从现有代码库自动提炼项目约定，或复用同组织已有项目的约束配置。
 */
@customElement('mx-project-style-panel')
export class MxProjectStylePanel extends LitElement {
  /** 当前项目 ID */
  @property({ type: String }) projectId = '';

  @state() private styleData: ProjectStyle | null = null;
  @state() private preferenceNote = '';
  @state() private referenceImages: StyleReferenceImage[] = [];
  @state() private refineFeedback = '';
  @state() private copySourceId = '';
  @state() private saving = false;
  @state() private refining = false;
  @state() private extracting = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .summary-banner {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        flex-wrap: wrap;
        padding: 14px 16px;
        border-radius: 12px;
        border: 1px solid var(--mx-border);
        background: var(--mx-bg-subtle);
        margin-bottom: 18px;
      }
      .summary-left {
        display: flex;
        align-items: center;
        gap: 12px;
        min-width: 0;
        flex: 1;
      }
      .quick-actions {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .ref-grid {
        display: grid;
        grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
        gap: 10px;
        margin-top: 10px;
      }
      .ref-item {
        position: relative;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        overflow: hidden;
        background: var(--mx-bg-subtle);
      }
      .ref-item img {
        width: 100%;
        height: 96px;
        object-fit: cover;
        display: block;
      }
      .ref-cap {
        padding: 6px 8px;
        font-size: 11.5px;
        color: var(--mx-text-muted);
      }
      .ref-del {
        position: absolute;
        top: 6px;
        right: 6px;
        width: 22px;
        height: 22px;
        border-radius: 999px;
        border: none;
        background: rgba(15, 23, 42, 0.72);
        color: #fff;
        cursor: pointer;
        font-size: 12px;
        display: grid;
        place-items: center;
      }
      .refine-row {
        display: flex;
        gap: 10px;
        align-items: center;
        margin-top: 14px;
      }
      .refine-row .input {
        flex: 1;
      }
      .copy-row {
        display: flex;
        gap: 8px;
        align-items: center;
      }
      details.spec-details {
        margin-top: 16px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        padding: 10px 14px;
        background: var(--mx-bg-subtle);
      }
      details.spec-details summary {
        cursor: pointer;
        font-size: 13px;
        font-weight: 500;
        color: var(--mx-text-secondary);
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    if (!this.projectId) return;
    try {
      const st = await api.getProjectStyle(this.projectId);
      this.applyStyle(st);
    } catch {
      // 忽略静默错误
    }
  }

  private applyStyle(st: ProjectStyle): void {
    this.styleData = st;
    this.preferenceNote = st.preference_note || '';
    this.referenceImages = st.reference_images ?? [];
  }

  private async handleSave(): Promise<void> {
    this.saving = true;
    try {
      const saved = await api.updateProjectStyle(this.projectId, {
        preference_note: this.preferenceNote.trim(),
        reference_images: this.referenceImages,
      });
      this.applyStyle(saved);
      appState.showToast('项目约束与参考已保存，AI 后续开发将按项目形态自动遵循', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private async handleRefine(): Promise<void> {
    const fb = this.refineFeedback.trim();
    if (!fb) return;
    this.refining = true;
    try {
      const saved = await api.refineProjectStyle(this.projectId, fb);
      this.applyStyle(saved);
      this.refineFeedback = '';
      appState.showToast('已将补充要求融入项目参考规范', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '微调失败', 'danger');
    } finally {
      this.refining = false;
    }
  }

  private async handleExtractFromRepo(): Promise<void> {
    this.extracting = true;
    try {
      const saved = await api.extractProjectStyle(this.projectId);
      this.applyStyle(saved);
      appState.showToast('已从当前代码库自动提炼项目约定与参考规范', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '提炼失败', 'danger');
    } finally {
      this.extracting = false;
    }
  }

  private async handleCopyFromProject(): Promise<void> {
    if (!this.copySourceId) return;
    this.saving = true;
    try {
      const saved = await api.updateProjectStyle(this.projectId, {
        source_project_id: this.copySourceId,
      });
      this.applyStyle(saved);
      this.copySourceId = '';
      appState.showToast('已复用选定项目的约束与参考配置', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '复用失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private handleUploadRef(e: Event): void {
    const input = e.target as HTMLInputElement;
    const files = Array.from(input.files ?? []);
    if (files.length === 0) return;
    for (const f of files.slice(0, Math.max(0, 5 - this.referenceImages.length))) {
      if (f.size > 3 * 1024 * 1024) {
        appState.showToast(`图片 ${f.name} 超过 3MB，请压缩后上传`, 'danger');
        continue;
      }
      const reader = new FileReader();
      reader.onload = () => {
        const dataUrl = typeof reader.result === 'string' ? reader.result : '';
        if (!dataUrl) return;
        this.referenceImages = [
          ...this.referenceImages,
          {
            id: `${Date.now()}-${Math.random().toString(36).slice(2, 6)}`,
            name: f.name,
            mime_type: f.type || 'image/png',
            data_url: dataUrl,
          },
        ].slice(0, 5);
      };
      reader.readAsDataURL(f);
    }
    input.value = '';
  }

  override render() {
    const otherProjects = appState.projects.filter((p) => p.id !== this.projectId);
    const busyAI = this.saving || this.refining || this.extracting;

    return html`
      ${busyAI
        ? html`
            <div style="margin-bottom:14px;">
              <mx-ai-process-bar
                active
                compact
                title=${this.extracting
                  ? 'AI 正在分析代码库并提炼项目约定'
                  : 'AI 正在整理项目约束与参考规范'}
                .steps=${[
                  { label: '读取项目上下文与参考资料', status: 'done' },
                  { label: '整理通用参考规范', status: 'active' },
                  { label: '保存至项目上下文', status: 'pending' },
                ]}
              ></mx-ai-process-bar>
            </div>
          `
        : null}

      <div class="summary-banner">
        <div class="summary-left">
          <div class="tile tile-indigo">${mxIcon('sparkles', 18)}</div>
          <div style="min-width:0;">
            <div style="font-weight:600;font-size:14px;">项目约束与参考</div>
            ${this.styleData?.style_summary
              ? html`<div class="muted" style="font-size:12.5px;margin-top:2px;">${this.styleData.style_summary}</div>`
              : null}
          </div>
        </div>
        <div class="quick-actions">
          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${busyAI}
            @click=${() => void this.handleExtractFromRepo()}
          >
            ${mxIcon('sparkles', 13)} ${this.extracting ? '提炼中...' : '从代码库自动提炼'}
          </button>
          ${otherProjects.length > 0
            ? html`
                <div class="copy-row">
                  <select
                    class="select"
                    style="width:auto;min-width:150px;height:32px;padding:4px 8px;font-size:12.5px;"
                    .value=${this.copySourceId}
                    @change=${(e: Event) => {
                      this.copySourceId = (e.target as HTMLSelectElement).value;
                    }}
                  >
                    <option value="">复用其他项目约束...</option>
                    ${otherProjects.map((p) => html`<option value=${p.id}>${p.name}</option>`)}
                  </select>
                  ${this.copySourceId
                    ? html`
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          ?disabled=${busyAI}
                          @click=${() => void this.handleCopyFromProject()}
                        >
                          应用
                        </button>
                      `
                    : null}
                </div>
              `
            : null}
        </div>
      </div>

      <div class="field">
        <label class="field-label">项目约束、风格偏好与业务红线（可选）</label>
        <textarea
          class="textarea"
          style="min-height:110px;"
          placeholder="描述项目约束、风格偏好与业务红线..."
          .value=${this.preferenceNote}
          @input=${(e: Event) => {
            this.preferenceNote = (e.target as HTMLTextAreaElement).value;
          }}
        ></textarea>
      </div>

      <div class="field">
        <div class="row-between">
          <label class="field-label" style="margin:0;">
            参考截图 / 原型图（可选）
          </label>
          <label class="btn btn-outline btn-sm" style="cursor:pointer;">
            ${mxIcon('plus', 13)} 上传参考图
            <input
              type="file"
              accept="image/*"
              multiple
              style="display:none;"
              @change=${this.handleUploadRef}
            />
          </label>
        </div>
        ${this.referenceImages.length > 0
          ? html`
              <div class="ref-grid">
                ${this.referenceImages.map(
                  (img) => html`
                    <div class="ref-item">
                      <img src=${img.data_url} alt=${img.name} />
                      <div class="ref-cap truncate">${img.name}</div>
                      <button
                        type="button"
                        class="ref-del"
                        title="移除参考图"
                        @click=${() => {
                          this.referenceImages = this.referenceImages.filter((x) => x.id !== img.id);
                        }}
                      >
                        ×
                      </button>
                    </div>
                  `
                )}
              </div>
            `
          : html`
            `}
      </div>

      <div class="form-actions">
        <button
          type="button"
          class="btn btn-primary"
          ?disabled=${busyAI}
          @click=${() => void this.handleSave()}
        >
          ${mxIcon('check', 14)} ${this.saving ? '正在整理保存...' : '保存项目约束与参考'}
        </button>
      </div>

      <div class="refine-row">
        <input
          class="input"
          placeholder="一句话追加调整..."
          .value=${this.refineFeedback}
          @input=${(e: Event) => {
            this.refineFeedback = (e.target as HTMLInputElement).value;
          }}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' && !e.shiftKey) {
              e.preventDefault();
              void this.handleRefine();
            }
          }}
        />
        <button
          type="button"
          class="btn btn-outline"
          ?disabled=${busyAI || !this.refineFeedback.trim()}
          @click=${() => void this.handleRefine()}
        >
          ${mxIcon('sparkles', 14)} ${this.refining ? '融入中...' : 'AI 一句话追加'}
        </button>
      </div>

      ${this.styleData?.compiled_spec_md
        ? html`
            <details class="spec-details">
              <summary>查看 AI 整理的项目参考规范</summary>
              <div style="margin-top:10px;">
                <mx-markdown compact .content=${this.styleData.compiled_spec_md}></mx-markdown>
              </div>
            </details>
          `
        : null}
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-project-style-panel': MxProjectStylePanel;
  }
}
