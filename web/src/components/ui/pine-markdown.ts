import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { unsafeHTML } from 'lit/directives/unsafe-html.js';
import DOMPurify from 'dompurify';
import { Marked, Renderer, type Tokens } from 'marked';

/** 转义 HTML 特殊字符，防止裸文本被误解析为标签 */
function escapeHtml(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/** 校验链接与图片地址是否使用安全协议 */
function isSafeUrl(raw: string | null | undefined, allowMailto = true): boolean {
  if (!raw) return false;
  const trimmed = raw.trim().toLowerCase();
  if (!trimmed) return false;
  if (trimmed.startsWith('http://') || trimmed.startsWith('https://')) return true;
  if (allowMailto && trimmed.startsWith('mailto:')) return true;
  if (trimmed.startsWith('#')) return true;
  if (trimmed.startsWith('/') && !trimmed.startsWith('//')) return true;
  return false;
}

/** 创建独立配置的安全 GFM Marked 解析实例 */
function createMarkdownEngine(): Marked {
  const defaultRenderer = new Renderer();
  const engine = new Marked({
    gfm: true,
    breaks: true,
  });

  engine.use({
    renderer: {
      code({ text, lang }: Tokens.Code): string {
        const cleanLang = (lang ?? '').trim().split(/\s+/)[0] ?? '';
        const langLabel = escapeHtml(cleanLang || 'text');
        const escapedCode = escapeHtml(text);
        return (
          `<div class="code-wrap">` +
          `<div class="code-bar">` +
          `<span class="code-lang">${langLabel}</span>` +
          `<button type="button" class="code-copy" data-copy-code="1">复制</button>` +
          `</div>` +
          `<pre><code>${escapedCode}</code></pre>` +
          `</div>`
        );
      },

      table(token: Tokens.Table): string {
        const inner = defaultRenderer.table.call(this, token);
        return `<div class="table-scroll">${inner}</div>`;
      },

      link({ href, title, tokens }: Tokens.Link): string {
        const label = this.parser.parseInline(tokens);
        if (!isSafeUrl(href, true)) {
          return label;
        }
        const safeHref = escapeHtml(href);
        const titleAttr = title ? ` title="${escapeHtml(title)}"` : '';
        const isAnchor = href.trim().startsWith('#');
        const targetAttr = isAnchor ? '' : ' target="_blank" rel="noopener noreferrer"';
        return `<a href="${safeHref}"${titleAttr}${targetAttr}>${label}</a>`;
      },

      image({ href, title, text }: Tokens.Image): string {
        if (!isSafeUrl(href, false)) {
          return escapeHtml(text || '');
        }
        const safeHref = escapeHtml(href);
        const altAttr = escapeHtml(text || '');
        const titleAttr = title ? ` title="${escapeHtml(title)}"` : '';
        return `<img src="${safeHref}" alt="${altAttr}"${titleAttr} loading="lazy" />`;
      },

      checkbox({ checked }: Tokens.Checkbox): string {
        return `<span class="task-box${checked ? ' checked' : ''}" aria-hidden="true">${checked ? '✓' : ''}</span>`;
      },

      listitem(item: Tokens.ListItem): string {
        const raw = defaultRenderer.listitem.call(this, item);
        if (item.task) {
          return raw.replace(/^<li>/, '<li class="task-item">');
        }
        return raw;
      },

      html({ text }: Tokens.HTML | Tokens.Tag): string {
        // 表格单元格等处常使用 <br> 换行；其余裸 HTML 一律转义，避免技术文本中的 <nil>/<T> 被吞掉或注入标签
        if (/^<br\s*\/?>$/i.test(text.trim())) {
          return '<br />';
        }
        return escapeHtml(text);
      },
    },
  });

  return engine;
}

const markdownEngine = createMarkdownEngine();

const PURIFY_CONFIG = {
  USE_PROFILES: { html: true },
  ADD_TAGS: ['button'],
  ADD_ATTR: ['target', 'rel', 'data-copy-code', 'type', 'aria-hidden', 'loading'],
  FORBID_TAGS: ['style', 'script', 'iframe', 'object', 'embed', 'form', 'input'],
};

/** 将 Markdown 原文安全渲染为经过 DOMPurify 清洗的 HTML */
function renderSafeMarkdown(src: string): string {
  const rawHtml = markdownEngine.parse(src, { async: false });
  return DOMPurify.sanitize(rawHtml, PURIFY_CONFIG);
}

/**
 * 通用安全 Markdown 渲染组件（基于 marked + DOMPurify）：
 * 支持完整 GFM（标题 h1~h6、表格与对齐、嵌套列表与任务清单、引用块、行内语法、图片、安全外链）
 * 及代码块语言栏与一键复制能力。
 */
@customElement('pine-markdown')
export class PineMarkdown extends LitElement {
  /** 待渲染的 Markdown 原文 */
  @property({ type: String }) content = '';
  /** 紧凑模式（适用于气泡、弹窗或侧栏卡片） */
  @property({ type: Boolean }) compact = false;

  private lastSource = '';
  private lastHtml = '';
  private readonly copyTimers = new WeakMap<HTMLButtonElement, number>();

  static override styles = css`
    :host {
      display: block;
      color: var(--pine-text);
      font-size: var(--pine-text-base, 13.5px);
      line-height: 1.65;
      word-break: break-word;
      overflow-wrap: anywhere;
    }

    .md-root {
      display: flex;
      flex-direction: column;
      gap: 10px;
    }

    .md-root.compact {
      gap: 6px;
      font-size: 12.5px;
      line-height: 1.55;
    }

    .md-root > :first-child {
      margin-top: 0;
    }

    .md-root > :last-child {
      margin-bottom: 0;
    }

    h1,
    h2,
    h3,
    h4,
    h5,
    h6 {
      margin: 6px 0 0;
      font-weight: 600;
      color: var(--pine-text);
      line-height: 1.38;
    }

    h1 {
      font-size: 1.28em;
      padding-bottom: 5px;
      border-bottom: 1px solid var(--pine-border);
    }

    h2 {
      font-size: 1.15em;
      padding-bottom: 3px;
      border-bottom: 1px solid var(--pine-border-subtle);
    }

    h3 {
      font-size: 1.05em;
    }

    h4 {
      font-size: 0.98em;
    }

    h5,
    h6 {
      font-size: 0.92em;
      color: var(--pine-text-secondary);
    }

    p {
      margin: 0;
    }

    strong {
      font-weight: 600;
      color: var(--pine-text);
    }

    ul,
    ol {
      margin: 0;
      padding-left: 20px;
      display: flex;
      flex-direction: column;
      gap: 4px;
    }

    li {
      line-height: 1.6;
    }

    li > ul,
    li > ol {
      margin-top: 4px;
    }

    li > p {
      margin: 0;
    }

    li > p + p,
    li > .code-wrap,
    li > blockquote {
      margin-top: 6px;
    }

    .task-item {
      list-style: none;
      margin-left: -18px;
    }

    .task-box {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 14px;
      height: 14px;
      margin-right: 6px;
      vertical-align: -2px;
      border-radius: var(--pine-radius-xs, 4px);
      border: 1px solid var(--pine-border-strong);
      font-size: 10px;
      color: var(--pine-text-muted);
      background: var(--pine-surface);
    }

    .task-box.checked {
      background: var(--pine-primary);
      border-color: var(--pine-primary);
      color: var(--pine-light-surface, #ffffff);
    }

    blockquote {
      margin: 0;
      padding: 8px 12px;
      border-left: 3px solid var(--pine-primary);
      background: var(--pine-surface-subtle);
      border-radius: 0 var(--pine-radius-sm, 6px) var(--pine-radius-sm, 6px) 0;
      color: var(--pine-text-secondary);
      display: flex;
      flex-direction: column;
      gap: 6px;
    }

    hr {
      border: none;
      border-top: 1px solid var(--pine-border);
      margin: 4px 0;
    }

    .code-wrap {
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-md, 8px);
      background: var(--pine-surface-subtle);
      overflow: hidden;
    }

    .code-bar {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
      padding: 4px 10px;
      border-bottom: 1px solid var(--pine-border);
      background: var(--pine-surface);
    }

    .code-lang {
      font-family: var(--pine-font-mono);
      font-size: var(--pine-text-xs, 11px);
      color: var(--pine-text-muted);
      text-transform: lowercase;
    }

    .code-copy {
      appearance: none;
      border: 1px solid var(--pine-border);
      background: var(--pine-surface-subtle);
      color: var(--pine-text-secondary);
      border-radius: var(--pine-radius-xs, 4px);
      padding: 2px 8px;
      font-family: var(--pine-font-sans);
      font-size: var(--pine-text-xs, 11px);
      line-height: 1.4;
      cursor: pointer;
      transition: background var(--pine-dur-fast, 140ms) var(--pine-ease),
        border-color var(--pine-dur-fast, 140ms) var(--pine-ease),
        color var(--pine-dur-fast, 140ms) var(--pine-ease);
    }

    .code-copy:hover {
      background: var(--pine-surface-hover);
      border-color: var(--pine-border-strong);
      color: var(--pine-text);
    }

    .code-copy.copied {
      border-color: var(--pine-success-border);
      background: var(--pine-success-soft);
      color: var(--pine-success);
    }

    pre {
      margin: 0;
      padding: 10px 12px;
      overflow-x: auto;
      font-family: var(--pine-font-mono);
      font-size: var(--pine-text-sm, 12px);
      line-height: 1.58;
      color: var(--pine-text);
      word-break: normal;
      overflow-wrap: normal;
    }

    pre code {
      font-family: inherit;
      font-size: inherit;
      padding: 0;
      border: none;
      background: transparent;
      color: inherit;
    }

    code {
      font-family: var(--pine-font-mono);
      font-size: 0.9em;
      padding: 1px 5px;
      border-radius: var(--pine-radius-xs, 4px);
      background: var(--pine-surface-subtle);
      border: 1px solid var(--pine-border);
      color: var(--pine-primary);
    }

    .table-scroll {
      overflow-x: auto;
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-md, 8px);
      background: var(--pine-surface);
    }

    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 12.5px;
    }

    th,
    td {
      padding: 7px 10px;
      text-align: left;
      border-bottom: 1px solid var(--pine-border);
      border-right: 1px solid var(--pine-border);
      vertical-align: top;
    }

    th:last-child,
    td:last-child {
      border-right: none;
    }

    tr:last-child td {
      border-bottom: none;
    }

    th {
      background: var(--pine-table-head-bg, var(--pine-surface-subtle));
      font-weight: 600;
      color: var(--pine-text);
      white-space: nowrap;
    }

    a {
      color: var(--pine-primary);
      text-decoration: underline;
      text-underline-offset: 2px;
    }

    a:hover {
      color: var(--pine-primary-bright);
    }

    del {
      color: var(--pine-text-muted);
    }

    img {
      max-width: 100%;
      height: auto;
      border-radius: var(--pine-radius-md, 8px);
      border: 1px solid var(--pine-border);
    }
  `;

  private getCompiledHtml(raw: string): string {
    if (raw === this.lastSource) return this.lastHtml;
    this.lastSource = raw;
    this.lastHtml = renderSafeMarkdown(raw);
    return this.lastHtml;
  }

  private async handleRootClick(e: Event): Promise<void> {
    const target = e.target;
    if (!(target instanceof HTMLElement)) return;
    const btn = target.closest<HTMLButtonElement>('button[data-copy-code="1"]');
    if (!btn) return;
    const codeEl = btn.closest('.code-wrap')?.querySelector('pre code');
    const codeText = codeEl?.textContent ?? '';
    if (!codeText) return;

    try {
      await navigator.clipboard.writeText(codeText);
      const prevTimer = this.copyTimers.get(btn);
      if (prevTimer !== undefined) window.clearTimeout(prevTimer);
      btn.textContent = '已复制';
      btn.classList.add('copied');
      const timer = window.setTimeout(() => {
        btn.textContent = '复制';
        btn.classList.remove('copied');
        this.copyTimers.delete(btn);
      }, 1600);
      this.copyTimers.set(btn, timer);
    } catch {
      btn.textContent = '复制失败';
      const timer = window.setTimeout(() => {
        btn.textContent = '复制';
      }, 1600);
      this.copyTimers.set(btn, timer);
    }
  }

  override render() {
    const raw = this.content ?? '';
    if (!raw.trim()) return null;
    const safeHtml = this.getCompiledHtml(raw);
    return html`
      <div class="md-root ${this.compact ? 'compact' : ''}" @click=${this.handleRootClick}>
        ${unsafeHTML(safeHtml)}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-markdown': PineMarkdown;
  }
}
