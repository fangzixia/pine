import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type ProjectStyle,
  type StylePreset,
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

const BRAND_SWATCHES = [
  { name: '商务蓝', hex: '#2563EB' },
  { name: '靛青紫', hex: '#4F46E5' },
  { name: '翡翠绿', hex: '#059669' },
  { name: '松石青', hex: '#0891B2' },
  { name: '琥珀橙', hex: '#D97706' },
  { name: '中国红', hex: '#DC2626' },
  { name: '深石板', hex: '#334155' },
];

/**
 * 面向非技术业务用户的「产品风格」可视化配置面板：
 * - 表层零技术术语：提供企业级风格样板卡片、品牌主色、页面松紧度、参考图上传与大白话微调；
 * - 底层由 AI 自动编译为 4 层企业级工程规范（默认折叠在高级区，不打扰业务用户）。
 */
@customElement('mx-project-style-panel')
export class MxProjectStylePanel extends LitElement {
  /** 当前项目 ID */
  @property({ type: String }) projectId = '';

  @state() private presets: StylePreset[] = [];
  @state() private styleData: ProjectStyle | null = null;
  @state() private presetId = 'enterprise_clean';
  @state() private brandColor = '#2563EB';
  @state() private density: 'compact' | 'balanced' | 'spacious' = 'balanced';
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
      .color-orb {
        width: 34px;
        height: 34px;
        border-radius: 10px;
        flex-shrink: 0;
        box-shadow: inset 0 0 0 1px rgba(0, 0, 0, 0.08);
      }
      .quick-actions {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .preset-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
        margin-bottom: 18px;
      }
      @media (max-width: 960px) {
        .preset-grid {
          grid-template-columns: 1fr;
        }
      }
      .preset-card {
        display: flex;
        flex-direction: column;
        text-align: left;
        padding: 12px;
        border-radius: 12px;
        border: 1.5px solid var(--mx-border);
        background: var(--mx-surface);
        cursor: pointer;
        transition: border-color 140ms ease, box-shadow 140ms ease, transform 140ms ease;
        font-family: var(--mx-font-sans);
        color: var(--mx-text);
      }
      .preset-card:hover {
        border-color: var(--mx-border-strong);
      }
      .preset-card.selected {
        border-color: var(--mx-primary);
        box-shadow: 0 0 0 3px var(--mx-primary-soft);
      }
      .mini-frame {
        height: 92px;
        border-radius: 8px;
        border: 1px solid rgba(148, 163, 184, 0.25);
        overflow: hidden;
        display: grid;
        grid-template-columns: 28% 1fr;
        margin-bottom: 10px;
      }
      .mini-side {
        padding: 8px 6px;
        display: flex;
        flex-direction: column;
        gap: 5px;
      }
      .mini-nav {
        height: 6px;
        border-radius: 3px;
        opacity: 0.35;
      }
      .mini-nav.active {
        opacity: 1;
      }
      .mini-body {
        padding: 8px;
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .mini-top {
        display: flex;
        align-items: center;
        justify-content: space-between;
      }
      .mini-title {
        width: 44%;
        height: 7px;
        border-radius: 3px;
        opacity: 0.7;
      }
      .mini-btn {
        width: 24%;
        height: 11px;
        border-radius: 4px;
      }
      .mini-cards {
        display: grid;
        grid-template-columns: 1fr 1fr;
        gap: 6px;
        flex: 1;
      }
      .mini-box {
        border-radius: 5px;
        border: 1px solid rgba(148, 163, 184, 0.22);
      }
      .preset-name {
        font-size: 14px;
        font-weight: 600;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
      }
      .preset-tagline {
        font-size: 12px;
        color: var(--mx-text-muted);
        margin-top: 4px;
        line-height: 1.5;
      }
      .preset-tags {
        display: flex;
        flex-wrap: wrap;
        gap: 4px;
        margin-top: 8px;
      }
      .config-grid {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 16px;
        margin-bottom: 16px;
      }
      @media (max-width: 820px) {
        .config-grid {
          grid-template-columns: 1fr;
        }
      }
      .sub-box {
        padding: 14px 16px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-bg-subtle);
      }
      .swatch-row {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
        margin-top: 8px;
      }
      .swatch-btn {
        width: 26px;
        height: 26px;
        border-radius: 9999px;
        border: 2px solid transparent;
        cursor: pointer;
        padding: 0;
        transition: transform 120ms ease;
      }
      .swatch-btn:hover {
        transform: scale(1.1);
      }
      .swatch-btn.active {
        border-color: var(--mx-text);
        box-shadow: 0 0 0 2px var(--mx-surface) inset;
      }
      .density-row {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 8px;
        margin-top: 8px;
      }
      .density-btn {
        padding: 8px 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        color: var(--mx-text-secondary);
        font-size: 12.5px;
        cursor: pointer;
        text-align: center;
        font-family: var(--mx-font-sans);
      }
      .density-btn.active {
        border-color: var(--mx-primary);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
      }
      .ref-thumbs {
        display: flex;
        gap: 10px;
        flex-wrap: wrap;
        margin-top: 10px;
      }
      .ref-item {
        position: relative;
        width: 112px;
        border-radius: 8px;
        overflow: hidden;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
      }
      .ref-item img {
        width: 100%;
        height: 68px;
        object-fit: cover;
        display: block;
      }
      .ref-item-name {
        font-size: 11px;
        padding: 4px 6px;
        color: var(--mx-text-muted);
      }
      .ref-remove {
        position: absolute;
        top: 4px;
        right: 4px;
        width: 20px;
        height: 20px;
        border-radius: 9999px;
        border: none;
        background: rgba(15, 23, 42, 0.72);
        color: #ffffff;
        cursor: pointer;
        font-size: 12px;
        line-height: 1;
      }
      .refine-bar {
        display: flex;
        gap: 10px;
        align-items: center;
        margin-top: 14px;
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
      }
      .adv-details {
        margin-top: 14px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        padding: 10px 14px;
        background: var(--mx-bg-subtle);
      }
      .adv-details summary {
        cursor: pointer;
        font-size: 12.5px;
        font-weight: 500;
        color: var(--mx-text-muted);
        user-select: none;
      }
      .adv-body {
        margin-top: 12px;
        max-height: 320px;
        overflow: auto;
        padding: 12px;
        border-radius: 8px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border);
      }
    `,
  ];

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.loadAll();
    }
  }

  private async loadAll(): Promise<void> {
    if (!this.projectId) return;
    try {
      const [presets, st] = await Promise.all([
        api.listStylePresets(),
        api.getProjectStyle(this.projectId),
      ]);
      this.presets = presets;
      this.applyStyleState(st);
    } catch {
      // 忽略静默加载失败
    }
  }

  private applyStyleState(st: ProjectStyle): void {
    this.styleData = st;
    this.presetId = st.preset_id || 'enterprise_clean';
    this.brandColor = st.brand_color || '#2563EB';
    this.density = st.density || 'balanced';
    this.preferenceNote = st.preference_note || '';
    this.referenceImages = st.reference_images ?? [];
  }

  private handleSelectPreset(p: StylePreset): void {
    this.presetId = p.id;
    this.brandColor = p.default_color;
    this.density = p.default_density;
  }

  private async handleUploadRef(e: Event): Promise<void> {
    const input = e.target as HTMLInputElement;
    const files = input.files;
    if (!files || files.length === 0) return;
    const remaining = Math.max(0, 5 - this.referenceImages.length);
    if (remaining === 0) {
      appState.showToast('最多上传 5 张参考界面截图', 'warning');
      input.value = '';
      return;
    }
    const nextList = [...this.referenceImages];
    for (let i = 0; i < Math.min(files.length, remaining); i++) {
      const file = files[i];
      if (!file) continue;
      if (file.size > 2 * 1024 * 1024) {
        appState.showToast(`「${file.name}」超过 2MB，请压缩后再上传`, 'warning');
        continue;
      }
      const dataUrl = await new Promise<string>((resolve) => {
        const reader = new FileReader();
        reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
        reader.onerror = () => resolve('');
        reader.readAsDataURL(file);
      });
      if (dataUrl) {
        nextList.push({
          id: `${Date.now()}-${i}`,
          name: file.name,
          mime_type: file.type || 'image/png',
          data_url: dataUrl,
        });
      }
    }
    this.referenceImages = nextList;
    input.value = '';
  }

  private async handleSave(): Promise<void> {
    this.saving = true;
    try {
      const saved = await api.updateProjectStyle(this.projectId, {
        preset_id: this.presetId,
        brand_color: this.brandColor,
        density: this.density,
        preference_note: this.preferenceNote.trim(),
        reference_images: this.referenceImages,
      });
      this.applyStyleState(saved);
      appState.showToast('产品风格已保存，后续 AI 开发的每个页面都将自动统一遵循', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存产品风格失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private async handleCopyFromProject(): Promise<void> {
    if (!this.copySourceId) {
      appState.showToast('请先选择要复制风格的来源项目', 'warning');
      return;
    }
    this.saving = true;
    try {
      const saved = await api.updateProjectStyle(this.projectId, {
        source_project_id: this.copySourceId,
      });
      this.applyStyleState(saved);
      this.copySourceId = '';
      appState.showToast('已一键复制该项目的企业级产品风格', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '复制项目风格失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private async handleRefine(): Promise<void> {
    const fb = this.refineFeedback.trim();
    if (!fb) {
      appState.showToast('请用大白话输入你想调整的风格感受', 'warning');
      return;
    }
    this.refining = true;
    try {
      const saved = await api.refineProjectStyle(this.projectId, fb);
      this.applyStyleState(saved);
      this.refineFeedback = '';
      appState.showToast('AI 已理解你的偏好并更新项目产品风格', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : 'AI 微调风格失败', 'danger');
    } finally {
      this.refining = false;
    }
  }

  private async handleExtractFromRepo(): Promise<void> {
    this.extracting = true;
    try {
      const saved = await api.extractProjectStyle(this.projectId);
      this.applyStyleState(saved);
      appState.showToast('已从现有代码库自动识别并提炼产品风格', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '从代码库识别失败', 'danger');
    } finally {
      this.extracting = false;
    }
  }

  protected override render() {
    const otherProjects = appState.projects.filter((p) => p.id !== this.projectId);

    return html`
      ${this.saving || this.refining || this.extracting
        ? html`
            <div style="margin-bottom:14px;">
              <mx-ai-process-bar
                active
                compact
                .title=${this.extracting
                  ? 'AI 正在分析现有项目代码并提炼企业级产品风格'
                  : this.refining
                    ? 'AI 正在理解你的大白话偏好并更新产品风格'
                    : 'AI 正在编译企业级设计规范并同步至项目'}
                .steps=${this.extracting
                  ? [
                      { label: '读取代码与样式配置', status: 'done' },
                      { label: '识别视觉色板与组件体系', status: 'active' },
                      { label: '生成 design-system.md', status: 'pending' },
                    ]
                  : [
                      { label: '解析品牌色与偏好/参考图', status: 'done' },
                      { label: '编译 4 层企业级设计规范', status: 'active' },
                      { label: '保存并同步给 AI 工程师', status: 'pending' },
                    ]}
                .detail=${this.refining ? `微调指令：${this.refineFeedback}` : '完成后所有新需求将自动统一遵循此产品风格'}
              ></mx-ai-process-bar>
            </div>
          `
        : null}

      <div class="summary-banner">
        <div class="summary-left">
          <span class="color-orb" style="background:${this.brandColor};"></span>
          <div style="min-width:0;">
            <div style="font-size:13.5px;font-weight:600;color:var(--mx-text);">
              当前生效的产品风格
            </div>
            <div class="muted" style="font-size:12.5px;margin-top:2px;line-height:1.5;">
              ${this.styleData?.style_summary ||
              '选择一套企业级视觉样板并设定品牌主色，AI 后续开发的所有新页面都会保持同一套专业风格。'}
            </div>
          </div>
        </div>
        <div class="quick-actions">
          ${otherProjects.length > 0
            ? html`
                <select
                  class="select"
                  style="width:auto;min-width:168px;height:32px;font-size:12px;"
                  .value=${this.copySourceId}
                  @change=${(e: Event) => {
                    this.copySourceId = (e.target as HTMLSelectElement).value;
                  }}
                >
                  <option value="">复制同团队项目风格...</option>
                  ${otherProjects.map((p) => html`<option value=${p.id}>${p.name}</option>`)}
                </select>
                ${this.copySourceId
                  ? html`
                      <button
                        type="button"
                        class="btn btn-outline btn-sm"
                        ?disabled=${this.saving}
                        @click=${this.handleCopyFromProject}
                      >
                        应用复制
                      </button>
                    `
                  : null}
              `
            : null}
          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.extracting}
            @click=${this.handleExtractFromRepo}
            title="自动分析该项目已有页面与代码，提炼当前产品风格"
          >
            ${mxIcon('sparkles', 13)} ${this.extracting ? '识别中...' : '从现有项目自动识别'}
          </button>
        </div>
      </div>

      <div style="font-size:13px;font-weight:600;margin-bottom:10px;">1. 选择企业级视觉样板</div>
      <div class="preset-grid">
        ${this.presets.map(
          (p) => html`
            <button
              type="button"
              class="preset-card ${this.presetId === p.id ? 'selected' : ''}"
              @click=${() => this.handleSelectPreset(p)}
            >
              <div class="mini-frame" style="background:${p.surface_color};">
                <div class="mini-side" style="background:${p.sidebar_color};">
                  <div class="mini-nav active" style="background:${this.presetId === p.id ? this.brandColor : p.default_color};width:75%;"></div>
                  <div class="mini-nav" style="background:${p.text_color};width:60%;"></div>
                  <div class="mini-nav" style="background:${p.text_color};width:70%;"></div>
                  <div class="mini-nav" style="background:${p.text_color};width:50%;"></div>
                </div>
                <div class="mini-body" style="background:${p.surface_color};">
                  <div class="mini-top">
                    <div class="mini-title" style="background:${p.text_color};"></div>
                    <div class="mini-btn" style="background:${this.presetId === p.id ? this.brandColor : p.default_color};"></div>
                  </div>
                  <div class="mini-cards">
                    <div class="mini-box" style="background:${p.accent_color};"></div>
                    <div class="mini-box" style="background:${p.sidebar_color};"></div>
                  </div>
                </div>
              </div>
              <div class="preset-name">
                <span>${p.name}</span>
                ${this.presetId === p.id ? html`<span class="badge st-ok">已选中</span>` : null}
              </div>
              <div class="preset-tagline">${p.tagline}</div>
              <div class="preset-tags">
                ${p.highlights.map((h) => html`<span class="badge st-neutral">${h}</span>`)}
              </div>
            </button>
          `
        )}
      </div>

      <div style="font-size:13px;font-weight:600;margin-bottom:10px;">2. 品牌色与页面松紧度</div>
      <div class="config-grid">
        <div class="sub-box">
          <div style="font-size:12.5px;font-weight:600;">品牌主色</div>
          <div class="muted" style="font-size:12px;margin-top:2px;">用于主操作按钮、选中导航与重点数据强调</div>
          <div class="swatch-row">
            ${BRAND_SWATCHES.map(
              (sw) => html`
                <button
                  type="button"
                  class="swatch-btn ${this.brandColor.toLowerCase() === sw.hex.toLowerCase() ? 'active' : ''}"
                  style="background:${sw.hex};"
                  title=${sw.name}
                  @click=${() => (this.brandColor = sw.hex)}
                ></button>
              `
            )}
            <label style="display:inline-flex;align-items:center;gap:6px;font-size:12px;color:var(--mx-text-muted);cursor:pointer;">
              <input
                type="color"
                .value=${this.brandColor}
                @input=${(e: Event) => {
                  this.brandColor = (e.target as HTMLInputElement).value;
                }}
                style="width:26px;height:26px;border:none;background:transparent;cursor:pointer;padding:0;"
              />
              <span class="mono">${this.brandColor}</span>
            </label>
          </div>
        </div>

        <div class="sub-box">
          <div style="font-size:12.5px;font-weight:600;">页面松紧度</div>
          <div class="muted" style="font-size:12px;margin-top:2px;">控制表格、表单和卡片之间的信息密度与留白</div>
          <div class="density-row">
            <button
              type="button"
              class="density-btn ${this.density === 'compact' ? 'active' : ''}"
              @click=${() => (this.density = 'compact')}
            >
              信息紧凑
            </button>
            <button
              type="button"
              class="density-btn ${this.density === 'balanced' ? 'active' : ''}"
              @click=${() => (this.density = 'balanced')}
            >
              标准均衡
            </button>
            <button
              type="button"
              class="density-btn ${this.density === 'spacious' ? 'active' : ''}"
              @click=${() => (this.density = 'spacious')}
            >
              清爽舒展
            </button>
          </div>
        </div>
      </div>

      <div class="sub-box" style="margin-bottom:14px;">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;">
          <div>
            <div style="font-size:12.5px;font-weight:600;">3. 参考截图与大白话偏好（可选）</div>
            <div class="muted" style="font-size:12px;margin-top:2px;">
              上传你喜欢的页面截图，或直接写下偏好（如“表格为主、不要花哨渐变、删除都要弹窗确认”）
            </div>
          </div>
          <label class="btn btn-outline btn-sm" style="cursor:pointer;">
            上传参考图（${this.referenceImages.length}/5）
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
              <div class="ref-thumbs">
                ${this.referenceImages.map(
                  (img, idx) => html`
                    <div class="ref-item">
                      <img src=${img.data_url} alt=${img.name} />
                      <div class="ref-item-name truncate">${img.name}</div>
                      <button
                        type="button"
                        class="ref-remove"
                        title="移除参考图"
                        @click=${() => {
                          this.referenceImages = this.referenceImages.filter((_, i) => i !== idx);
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
        <textarea
          class="textarea"
          style="margin-top:10px;min-height:68px;"
          placeholder="例如：面向企业内部财务与运营使用，界面要干练克制，避免过多装饰卡片，操作按钮清晰简洁..."
          .value=${this.preferenceNote}
          @input=${(e: Event) => {
            this.preferenceNote = (e.target as HTMLTextAreaElement).value;
          }}
        ></textarea>
        <div style="margin-top:10px;display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;">
          <span class="muted" style="font-size:12px;">保存后将自动同步为项目统一设计标准，AI 每次开发都会严格遵循</span>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            ?disabled=${this.saving}
            @click=${this.handleSave}
          >
            ${mxIcon('check', 13)} ${this.saving ? '正在同步产品风格...' : '保存产品风格'}
          </button>
        </div>
      </div>

      <div class="refine-bar">
        <input
          class="input"
          style="flex:1;"
          placeholder="用大白话随时微调风格，例如：“整体再紧凑一点、圆角别太大、表格默认带搜索和分页”"
          .value=${this.refineFeedback}
          @input=${(e: Event) => {
            this.refineFeedback = (e.target as HTMLInputElement).value;
          }}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' && !this.refining) {
              void this.handleRefine();
            }
          }}
        />
        <button
          type="button"
          class="btn btn-outline btn-sm"
          ?disabled=${this.refining}
          @click=${this.handleRefine}
        >
          ${mxIcon('sparkles', 13)} ${this.refining ? 'AI 微调中...' : '让 AI 微调风格'}
        </button>
      </div>

      ${this.styleData?.compiled_spec_md
        ? html`
            <details class="adv-details">
              <summary>查看给 AI 的设计规范（高级，自动维护）</summary>
              <div class="adv-body">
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
