import { LitElement, css, html } from 'lit';
import { customElement, property, query, state } from 'lit/decorators.js';
import { pineBaseStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/**
 * 统一 AI 对话框暂存的附件项（提交时再由宿主视图统一上传，支持图片缩略图预览与小文本抽取）。
 */
export interface AIComposerAttachment {
  name: string;
  mime_type: string;
  kind: 'image' | 'doc';
  size_bytes: number;
  content_base64: string;
  extracted_text: string;
  preview_url?: string;
}

/**
 * 统一 AI 对话框提交事件载荷。
 */
export interface AIComposerSubmitDetail {
  text: string;
  attachments: AIComposerAttachment[];
}

/**
 * 全站统一的主流 AI 对话输入组件：
 * - 单层圆角卡片容器，内置可选顶部插槽（如新建需求的轻量标题行）与底部左工具栏插槽；
 * - 支持点击附件按钮、拖拽文件直接放入（无全屏遮罩高亮）以及 Ctrl+V 粘贴剪贴板截图/文件；
 * - 顶部以缩略图/文件芯片展示暂存附件，支持点击大图预览与一键移除；
 * - 文本区随行数自适应增高，统一 Enter 发送 / Shift+Enter 换行，严格拦截中文输入法组字期回车；
 * - 支持 AI 运行中双态按钮自适应：空输入时右侧显示实心停止按钮，输入纠偏内容后并排显示停止与注入纠偏按钮。
 */
@customElement('pine-ai-composer')
export class PineAIComposer extends LitElement {
  /** 当前输入文本 */
  @property({ type: String }) value = '';
  /** 当前暂存附件列表 */
  @property({ type: Array }) attachments: AIComposerAttachment[] = [];
  /** 占位提示文案 */
  @property({ type: String }) placeholder = '输入消息...';
  /** 空闲态提交按钮文案 */
  @property({ type: String }) submitLabel = '发送';
  /** 运行中带内容时的纠偏提交按钮文案 */
  @property({ type: String }) steerLabel = '注入纠偏';
  /** 运行中停止按钮文案 */
  @property({ type: String }) stopLabel = '停止';
  /** 附件按钮文案 */
  @property({ type: String }) attachLabel = '附件';
  /** 底部快捷键提示文案 */
  @property({ type: String }) hint = 'Enter 发送 · Shift+Enter 换行';
  /** 运行中空输入时的右侧提示文案 */
  @property({ type: String }) runningHint = '输入后可直接注入纠偏';
  /** 是否开启附件能力（点击选择、拖拽放入、复制粘贴） */
  @property({ type: Boolean }) allowAttachments = true;
  /** 单次最大附件数 */
  @property({ type: Number }) maxAttachments = 5;
  /** 单个文件大小上限（字节，默认 4MB） */
  @property({ type: Number }) maxFileSizeBytes = 4 * 1024 * 1024;
  /** 关联 AI 会话是否处于运行中（开启停止/纠偏双态自适应） */
  @property({ type: Boolean }) running = false;
  /** 异步提交中禁用交互 */
  @property({ type: Boolean }) busy = false;
  /** 允许空文本且无附件时提交（如已点选澄清选项直接提交） */
  @property({ type: Boolean }) allowEmptySubmit = false;
  /** 视觉尺寸档位：hero（新建需求弹窗）/ default / compact（卡片内嵌与控制条） */
  @property({ type: String }) size: 'hero' | 'default' | 'compact' = 'default';

  @state() private previewImageUrl = '';
  @state() private previewImageName = '';

  @query('textarea') private textareaEl?: HTMLTextAreaElement;
  @query('input[type="file"]') private fileInputEl?: HTMLInputElement;

  private composing = false;

  static override styles = [
    pineBaseStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }

      .composer-shell {
        display: flex;
        flex-direction: column;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border-strong);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-card);
        transition: border-color 150ms ease, box-shadow 150ms ease;
        min-width: 0;
      }

      .composer-shell:focus-within {
        border-color: var(--pine-primary);
        box-shadow: 0 0 0 3px var(--pine-focus-ring), var(--pine-shadow-md);
      }

      .composer-shell.compact {
        border-radius: var(--pine-radius-lg);
      }

      .top-slot::slotted(*) {
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .attachments-bar {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
        padding: 10px 14px 2px;
      }

      .composer-shell.compact .attachments-bar {
        padding: 9px 12px 2px;
      }

      .att-chip {
        display: inline-flex;
        align-items: center;
        gap: 7px;
        max-width: 220px;
        padding: 4px 6px 4px 5px;
        border-radius: 9px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        color: var(--pine-text-secondary);
        font-size: 12px;
        transition: border-color 120ms ease;
      }

      .att-chip:hover {
        border-color: var(--pine-border-strong);
      }

      .att-thumb-btn {
        width: 28px;
        height: 28px;
        padding: 0;
        border-radius: 6px;
        border: 1px solid var(--pine-border);
        overflow: hidden;
        background: var(--pine-surface);
        cursor: zoom-in;
        flex-shrink: 0;
        display: block;
      }

      .att-thumb-btn img {
        width: 100%;
        height: 100%;
        object-fit: cover;
        display: block;
      }

      .att-doc-badge {
        width: 28px;
        height: 28px;
        border-radius: 6px;
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        display: grid;
        place-items: center;
        font-size: 10px;
        font-weight: 700;
        letter-spacing: -0.02em;
        flex-shrink: 0;
      }

      .att-meta {
        min-width: 0;
        display: flex;
        flex-direction: column;
        line-height: 1.25;
      }

      .att-name {
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
        font-weight: 500;
        color: var(--pine-text);
      }

      .att-size {
        font-size: 10.5px;
        color: var(--pine-text-faint);
      }

      .att-remove {
        width: 18px;
        height: 18px;
        padding: 0;
        border-radius: 50%;
        border: none;
        background: transparent;
        color: var(--pine-text-faint);
        display: grid;
        place-items: center;
        cursor: pointer;
        flex-shrink: 0;
        font-size: 14px;
        line-height: 1;
        transition: background 120ms ease, color 120ms ease;
      }

      .att-remove:hover {
        background: var(--pine-surface-muted);
        color: var(--pine-danger);
      }

      .input-wrap {
        padding: 10px 14px 4px;
      }

      .composer-shell.compact .input-wrap {
        padding: 9px 13px 3px;
      }

      .composer-textarea {
        width: 100%;
        border: none;
        outline: none;
        resize: none;
        background: transparent;
        color: var(--pine-text);
        font-family: var(--pine-font-sans);
        font-size: 14px;
        line-height: 1.6;
        min-height: 44px;
        max-height: 220px;
        overflow-y: auto;
        display: block;
      }

      .composer-shell.hero .composer-textarea {
        min-height: 108px;
        font-size: 14.5px;
      }

      .composer-shell.compact .composer-textarea {
        min-height: 34px;
        font-size: 13.5px;
      }

      .composer-textarea::placeholder {
        color: var(--pine-text-faint);
      }

      .composer-textarea:disabled {
        opacity: 0.7;
        cursor: not-allowed;
      }

      .toolbar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 6px 10px 9px 11px;
        flex-wrap: wrap;
      }

      .composer-shell.compact .toolbar {
        padding: 5px 9px 8px 10px;
      }

      .toolbar-left,
      .toolbar-right {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
      }

      .tool-btn {
        display: inline-flex;
        align-items: center;
        gap: 5px;
        height: 30px;
        padding: 0 9px;
        border-radius: var(--pine-radius-md);
        border: 1px solid transparent;
        background: transparent;
        color: var(--pine-text-muted);
        font-size: 12.5px;
        font-weight: 500;
        font-family: var(--pine-font-sans);
        cursor: pointer;
        transition: background 140ms ease, color 140ms ease, border-color 140ms ease;
      }

      .tool-btn:hover:not(:disabled) {
        background: var(--pine-surface-subtle);
        color: var(--pine-text);
        border-color: var(--pine-border);
      }

      .tool-btn:disabled {
        opacity: 0.5;
        cursor: not-allowed;
      }

      .kbd-hint {
        font-size: 11.5px;
        color: var(--pine-text-faint);
        margin-right: 4px;
        user-select: none;
      }

      .send-btn {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        gap: 5px;
        height: 32px;
        padding: 0 12px;
        border-radius: 9px;
        border: none;
        background: var(--pine-primary-solid);
        color: var(--pine-on-primary);
        font-size: 12.5px;
        font-weight: 500;
        font-family: var(--pine-font-sans);
        cursor: pointer;
        box-shadow: var(--pine-shadow-btn-primary);
        transition: background 140ms ease, opacity 140ms ease;
      }

      .send-btn:hover:not(:disabled) {
        background: var(--pine-primary-solid-hover);
      }

      .send-btn:disabled {
        opacity: 0.42;
        cursor: not-allowed;
        box-shadow: none;
      }

      .stop-btn {
        display: inline-flex;
        align-items: center;
        justify-content: center;
        gap: 5px;
        height: 32px;
        padding: 0 11px;
        border-radius: 9px;
        border: 1px solid var(--pine-danger-border);
        background: var(--pine-danger-soft);
        color: var(--pine-danger);
        font-size: 12.5px;
        font-weight: 600;
        font-family: var(--pine-font-sans);
        cursor: pointer;
        transition: filter 140ms ease, opacity 140ms ease;
      }

      .stop-btn.solid {
        background: var(--pine-danger);
        border-color: var(--pine-danger);
        color: var(--pine-on-primary);
      }

      .stop-btn:hover:not(:disabled) {
        filter: brightness(0.95);
      }

      .stop-btn:disabled {
        opacity: 0.5;
        cursor: not-allowed;
      }

      .stop-sq {
        width: 9px;
        height: 9px;
        border-radius: 2px;
        background: currentColor;
        flex-shrink: 0;
      }

      .preview-backdrop {
        position: fixed;
        inset: 0;
        z-index: 140;
        background: var(--pine-overlay-strong);
        display: grid;
        place-items: center;
        padding: 24px;
        cursor: zoom-out;
      }

      .preview-backdrop img {
        max-width: 90vw;
        max-height: 86vh;
        border-radius: var(--pine-radius-lg);
        box-shadow: var(--pine-shadow-lightbox);
        background: var(--pine-surface);
      }

      @media (max-width: 640px) {
        .kbd-hint {
          display: none;
        }
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('value')) {
      this.syncTextareaHeight();
    }
  }

  /** 将输入光标聚焦到文本域。 */
  public focusInput(): void {
    this.textareaEl?.focus();
  }

  private syncTextareaHeight(): void {
    const el = this.textareaEl;
    if (!el) return;
    el.style.height = 'auto';
    const maxH = 220;
    const next = Math.min(maxH, el.scrollHeight);
    if (next > 0) {
      el.style.height = `${next}px`;
    }
  }

  private hasPayload(): boolean {
    return this.value.trim().length > 0 || this.attachments.length > 0;
  }

  private canSubmit(): boolean {
    if (this.busy) return false;
    return this.allowEmptySubmit || this.hasPayload();
  }

  private emitWarning(message: string): void {
    this.dispatchEvent(
      new CustomEvent('composer-warning', {
        detail: { message },
        bubbles: true,
        composed: true,
      })
    );
  }

  private emitValue(next: string): void {
    this.value = next;
    this.dispatchEvent(
      new CustomEvent('value-change', {
        detail: { value: next },
        bubbles: true,
        composed: true,
      })
    );
  }

  private emitAttachments(next: AIComposerAttachment[]): void {
    this.attachments = next;
    this.dispatchEvent(
      new CustomEvent('attachments-change', {
        detail: { attachments: next },
        bubbles: true,
        composed: true,
      })
    );
  }

  private onInput(e: Event): void {
    const el = e.target as HTMLTextAreaElement;
    this.emitValue(el.value);
    this.syncTextareaHeight();
  }

  private onKeyDown(e: KeyboardEvent): void {
    if (e.key !== 'Enter' || e.shiftKey) return;
    // 严格拦截中文等输入法组字期间的 Enter，避免误发送。
    if (this.composing || e.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    this.triggerSubmit();
  }

  private triggerSubmit(): void {
    if (!this.canSubmit()) return;
    const text = this.value.trim();
    const attachments = [...this.attachments];
    this.dispatchEvent(
      new CustomEvent<AIComposerSubmitDetail>('composer-submit', {
        detail: { text, attachments },
        bubbles: true,
        composed: true,
      })
    );
  }

  private triggerStop(): void {
    if (this.busy) return;
    this.dispatchEvent(new CustomEvent('composer-stop', { bubbles: true, composed: true }));
  }

  private onPickFiles(e: Event): void {
    const input = e.target as HTMLInputElement;
    if (input.files && input.files.length > 0) {
      void this.ingestFiles(Array.from(input.files));
    }
    input.value = '';
  }

  private onDragOver(e: DragEvent): void {
    if (!this.allowAttachments || this.busy) return;
    if (e.dataTransfer?.types?.includes('Files')) {
      e.preventDefault();
      e.dataTransfer.dropEffect = 'copy';
    }
  }

  private onDrop(e: DragEvent): void {
    if (!this.allowAttachments || this.busy) return;
    const files = e.dataTransfer?.files;
    if (!files || files.length === 0) return;
    e.preventDefault();
    void this.ingestFiles(Array.from(files));
  }

  private onPaste(e: ClipboardEvent): void {
    if (!this.allowAttachments || this.busy) return;
    const dt = e.clipboardData;
    if (!dt) return;
    const collected: File[] = [];
    if (dt.items && dt.items.length > 0) {
      for (const item of Array.from(dt.items)) {
        if (item.kind === 'file') {
          const f = item.getAsFile();
          if (f) collected.push(f);
        }
      }
    } else if (dt.files && dt.files.length > 0) {
      collected.push(...Array.from(dt.files));
    }
    if (collected.length === 0) return;
    // 若剪贴板仅包含图片/文件而无纯文本，阻止浏览器把文件名写入 textarea。
    const hasPlainText = Boolean(dt.getData('text/plain'));
    if (!hasPlainText) {
      e.preventDefault();
    }
    void this.ingestFiles(collected, true);
  }

  private async ingestFiles(files: File[], fromPaste = false): Promise<void> {
    if (this.attachments.length >= this.maxAttachments) {
      this.emitWarning(`单次最多附带 ${this.maxAttachments} 个参考附件`);
      return;
    }
    const parsed: AIComposerAttachment[] = [];
    const limitMB = Math.round(this.maxFileSizeBytes / (1024 * 1024));
    let skippedOverflow = 0;

    for (let i = 0; i < files.length; i++) {
      const file = files[i];
      if (!file) continue;
      if (this.attachments.length + parsed.length >= this.maxAttachments) {
        skippedOverflow++;
        continue;
      }
      if (file.size > this.maxFileSizeBytes) {
        this.emitWarning(`「${file.name || '粘贴文件'}」超过 ${limitMB}MB，请压缩后上传`);
        continue;
      }
      const dataUrl = await this.readFileAsDataURL(file);
      if (!dataUrl) continue;
      const base64 = dataUrl.includes(',') ? (dataUrl.split(',')[1] ?? '') : '';
      const isImg = file.type.startsWith('image/');
      let extracted = '';
      if (!isImg && file.size < 200 * 1024) {
        extracted = await file.text().catch(() => '');
      }
      const resolvedName = this.resolveFileName(file, fromPaste, this.attachments.length + parsed.length + 1);
      parsed.push({
        name: resolvedName,
        mime_type: file.type || 'application/octet-stream',
        kind: isImg ? 'image' : 'doc',
        size_bytes: file.size,
        content_base64: base64,
        extracted_text: extracted.slice(0, 3000),
        preview_url: isImg ? dataUrl : undefined,
      });
    }

    if (parsed.length > 0) {
      const available = Math.max(0, this.maxAttachments - this.attachments.length);
      if (parsed.length > available) {
        skippedOverflow += parsed.length - available;
      }
      if (available > 0) {
        this.emitAttachments([...this.attachments, ...parsed.slice(0, available)]);
      }
    }
    if (skippedOverflow > 0) {
      this.emitWarning(`单次最多附带 ${this.maxAttachments} 个参考附件，已忽略超出部分`);
    }
  }

  private readFileAsDataURL(file: File): Promise<string> {
    return new Promise((resolve) => {
      const reader = new FileReader();
      reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
      reader.onerror = () => resolve('');
      reader.readAsDataURL(file);
    });
  }

  private resolveFileName(file: File, fromPaste: boolean, seq: number): string {
    const raw = (file.name || '').trim();
    if (raw && !(fromPaste && raw.toLowerCase() === 'image.png')) {
      return raw;
    }
    const ext = file.type.startsWith('image/')
      ? (file.type.split('/')[1] || 'png').replace('jpeg', 'jpg')
      : 'bin';
    const now = new Date();
    const pad = (n: number) => String(n).padStart(2, '0');
    const stamp = `${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
    return `粘贴截图_${stamp}_${seq}.${ext}`;
  }

  private removeAttachment(index: number): void {
    const next = this.attachments.filter((_, i) => i !== index);
    this.emitAttachments(next);
  }

  private formatSize(bytes: number): string {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  }

  private fileExtLabel(name: string): string {
    const idx = name.lastIndexOf('.');
    if (idx <= 0 || idx === name.length - 1) return 'DOC';
    return name.slice(idx + 1, idx + 5).toUpperCase();
  }

  override render() {
    const hasContent = this.hasPayload();
    const showSteer = this.running && hasContent;
    const showSoloStop = this.running && !hasContent;

    return html`
      <div
        class="composer-shell ${this.size}"
        @dragover=${this.onDragOver}
        @drop=${this.onDrop}
        @paste=${this.onPaste}
      >
        <slot class="top-slot" name="top"></slot>

        ${this.allowAttachments && this.attachments.length > 0
          ? html`
              <div class="attachments-bar">
                ${this.attachments.map(
                  (att, idx) => html`
                    <div class="att-chip">
                      ${att.preview_url
                        ? html`
                            <button
                              type="button"
                              class="att-thumb-btn"
                              title="查看大图"
                              @click=${() => {
                                this.previewImageUrl = att.preview_url ?? '';
                                this.previewImageName = att.name;
                              }}
                            >
                              <img src=${att.preview_url} alt=${att.name} />
                            </button>
                          `
                        : html`<span class="att-doc-badge">${this.fileExtLabel(att.name)}</span>`}
                      <span class="att-meta">
                        <span class="att-name" title=${att.name}>${att.name}</span>
                        <span class="att-size tnum">${this.formatSize(att.size_bytes)}</span>
                      </span>
                      <button
                        type="button"
                        class="att-remove"
                        title="移除附件"
                        aria-label=${`移除附件 ${att.name}`}
                        ?disabled=${this.busy}
                        @click=${() => this.removeAttachment(idx)}
                      >
                        ×
                      </button>
                    </div>
                  `
                )}
              </div>
            `
          : null}

        <div class="input-wrap">
          <textarea
            class="composer-textarea"
            rows=${this.size === 'hero' ? 4 : this.size === 'compact' ? 1 : 2}
            placeholder=${this.placeholder}
            .value=${this.value}
            ?disabled=${this.busy}
            @input=${this.onInput}
            @keydown=${this.onKeyDown}
            @compositionstart=${() => {
              this.composing = true;
            }}
            @compositionend=${() => {
              this.composing = false;
            }}
          ></textarea>
        </div>

        <div class="toolbar">
          <div class="toolbar-left">
            ${this.allowAttachments
              ? html`
                  <button
                    type="button"
                    class="tool-btn"
                    title="上传参考图片或文档（也支持直接拖入或 Ctrl+V 粘贴）"
                    ?disabled=${this.busy || this.attachments.length >= this.maxAttachments}
                    @click=${() => this.fileInputEl?.click()}
                  >
                    ${pineIcon('paperclip', 14)}
                    <span class="tnum">
                      ${this.attachments.length > 0
                        ? `${this.attachLabel} ${this.attachments.length}/${this.maxAttachments}`
                        : this.attachLabel}
                    </span>
                  </button>
                  <input
                    type="file"
                    multiple
                    style="display:none;"
                    ?disabled=${this.busy}
                    @change=${this.onPickFiles}
                  />
                `
              : null}
            <slot name="toolbar-left"></slot>
          </div>

          <div class="toolbar-right">
            ${showSoloStop
              ? html`
                  ${this.runningHint ? html`<span class="kbd-hint">${this.runningHint}</span>` : null}
                  <button
                    type="button"
                    class="stop-btn solid"
                    ?disabled=${this.busy}
                    @click=${this.triggerStop}
                  >
                    <span class="stop-sq"></span>
                    <span>${this.stopLabel}</span>
                  </button>
                `
              : showSteer
                ? html`
                    <button
                      type="button"
                      class="stop-btn"
                      ?disabled=${this.busy}
                      @click=${this.triggerStop}
                    >
                      <span class="stop-sq"></span>
                      <span>${this.stopLabel}</span>
                    </button>
                    <button
                      type="button"
                      class="send-btn"
                      ?disabled=${this.busy}
                      @click=${this.triggerSubmit}
                    >
                      <span>${this.steerLabel}</span>
                      ${pineIcon('arrow-up', 13)}
                    </button>
                  `
                : html`
                    ${this.hint ? html`<span class="kbd-hint">${this.hint}</span>` : null}
                    <button
                      type="button"
                      class="send-btn"
                      ?disabled=${!this.canSubmit()}
                      @click=${this.triggerSubmit}
                    >
                      <span>${this.submitLabel}</span>
                      ${pineIcon('arrow-up', 13)}
                    </button>
                  `}
          </div>
        </div>
      </div>

      ${this.previewImageUrl
        ? html`
            <div
              class="preview-backdrop"
              @click=${() => {
                this.previewImageUrl = '';
                this.previewImageName = '';
              }}
            >
              <img src=${this.previewImageUrl} alt=${this.previewImageName || '附件预览'} />
            </div>
          `
        : null}
    `;
  }
}
