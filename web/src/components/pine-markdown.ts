import { LitElement, css, html, type TemplateResult } from 'lit';
import { customElement, property } from 'lit/decorators.js';

type BlockNode =
  | { type: 'heading'; level: number; text: string }
  | { type: 'code'; lang: string; code: string }
  | { type: 'hr' }
  | { type: 'quote'; lines: string[] }
  | { type: 'table'; headers: string[]; rows: string[][] }
  | { type: 'list'; ordered: boolean; items: Array<{ text: string; checked?: boolean }> }
  | { type: 'paragraph'; text: string };

/**
 * 通用安全 Markdown 渲染组件（零外部依赖、纯 Lit 模板插值防 XSS，支持 GFM 表格/代码块/列表/引用/行内语法）。
 */
@customElement('pine-markdown')
export class PineMarkdown extends LitElement {
  /** 待渲染的 Markdown 原文 */
  @property({ type: String }) content = '';
  /** 紧凑模式（适用于气泡或侧栏卡片） */
  @property({ type: Boolean }) compact = false;

  static override styles = css`
    :host {
      display: block;
      color: var(--pine-text);
      font-size: 13px;
      line-height: 1.65;
      word-break: break-word;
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

    h1,
    h2,
    h3,
    h4 {
      margin: 4px 0 0;
      font-weight: 600;
      color: var(--pine-text);
      line-height: 1.35;
    }
    h1 {
      font-size: 1.25em;
      padding-bottom: 4px;
      border-bottom: 1px solid var(--pine-border);
    }
    h2 {
      font-size: 1.12em;
    }
    h3 {
      font-size: 1.03em;
    }
    h4 {
      font-size: 0.98em;
    }

    p {
      margin: 0;
      white-space: pre-wrap;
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
      line-height: 1.55;
    }

    .task-item {
      list-style: none;
      margin-left: -18px;
      display: flex;
      align-items: baseline;
      gap: 6px;
    }

    .task-box {
      display: inline-flex;
      align-items: center;
      justify-content: center;
      width: 14px;
      height: 14px;
      border-radius: 3px;
      border: 1px solid var(--pine-border-strong);
      font-size: 10px;
      flex-shrink: 0;
      color: var(--pine-text-muted);
    }

    .task-box.checked {
      background: var(--pine-primary);
      border-color: var(--pine-primary);
      color: var(--pine-on-primary);
    }

    blockquote {
      margin: 0;
      padding: 6px 12px;
      border-left: 3px solid var(--pine-primary);
      background: var(--pine-surface-subtle);
      border-radius: 0 var(--pine-radius-sm) var(--pine-radius-sm) 0;
      color: var(--pine-text-secondary);
    }

    hr {
      border: none;
      border-top: 1px solid var(--pine-border);
      margin: 4px 0;
    }

    .code-wrap {
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-md);
      background: var(--pine-surface-subtle);
      overflow: hidden;
    }

    .code-lang {
      font-family: var(--pine-font-mono);
      font-size: 10.5px;
      color: var(--pine-text-muted);
      padding: 4px 10px;
      border-bottom: 1px solid var(--pine-border);
      background: var(--pine-surface);
      text-transform: lowercase;
    }

    pre {
      margin: 0;
      padding: 10px 12px;
      overflow-x: auto;
      font-family: var(--pine-font-mono);
      font-size: 12px;
      line-height: 1.55;
      color: var(--pine-text);
    }

    code.inline-code {
      font-family: var(--pine-font-mono);
      font-size: 0.9em;
      padding: 1px 5px;
      border-radius: 4px;
      background: var(--pine-surface-subtle);
      border: 1px solid var(--pine-border);
      color: var(--pine-primary);
    }

    .table-scroll {
      overflow-x: auto;
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-md);
    }

    table {
      width: 100%;
      border-collapse: collapse;
      font-size: 12px;
    }

    th,
    td {
      padding: 7px 10px;
      text-align: left;
      border-bottom: 1px solid var(--pine-border);
      border-right: 1px solid var(--pine-border);
    }

    th:last-child,
    td:last-child {
      border-right: none;
    }

    tr:last-child td {
      border-bottom: none;
    }

    th {
      background: var(--pine-surface-subtle);
      font-weight: 600;
      color: var(--pine-text);
      white-space: nowrap;
    }

    a {
      color: var(--pine-primary);
      text-decoration: underline;
      text-underline-offset: 2px;
    }

    del {
      color: var(--pine-text-muted);
    }
  `;

  private parseBlocks(src: string): BlockNode[] {
    const lines = src.replace(/\r\n/g, '\n').split('\n');
    const blocks: BlockNode[] = [];
    let i = 0;

    while (i < lines.length) {
      const line = lines[i] ?? '';
      const trimmed = line.trim();

      if (trimmed === '') {
        i++;
        continue;
      }

      // 1. 围栏代码块 ```lang
      const fenceMatch = /^```([\w+-]*)\s*$/.exec(trimmed);
      if (fenceMatch) {
        const lang = fenceMatch[1] ?? '';
        const codeLines: string[] = [];
        i++;
        while (i < lines.length && !(lines[i] ?? '').trim().startsWith('```')) {
          codeLines.push(lines[i] ?? '');
          i++;
        }
        if (i < lines.length) i++;
        blocks.push({ type: 'code', lang, code: codeLines.join('\n') });
        continue;
      }

      // 2. 标题 # ~ ####
      const headingMatch = /^(#{1,4})\s+(.+)$/.exec(trimmed);
      if (headingMatch) {
        const hashes = headingMatch[1] ?? '#';
        const text = headingMatch[2] ?? '';
        blocks.push({ type: 'heading', level: hashes.length, text });
        i++;
        continue;
      }

      // 3. 水平分隔线
      if (/^([-*_])\1{2,}$/.test(trimmed)) {
        blocks.push({ type: 'hr' });
        i++;
        continue;
      }

      // 4. 引用块 >
      if (trimmed.startsWith('>')) {
        const qLines: string[] = [];
        while (i < lines.length && (lines[i] ?? '').trim().startsWith('>')) {
          qLines.push((lines[i] ?? '').trim().replace(/^>\s?/, ''));
          i++;
        }
        blocks.push({ type: 'quote', lines: qLines });
        continue;
      }

      // 5. GFM 表格（当前行含 | 且下一行为 | --- | 分隔行）
      if (trimmed.includes('|') && i + 1 < lines.length && isTableSepLine(lines[i + 1] ?? '')) {
        const headers = splitTableRow(trimmed);
        i += 2;
        const rows: string[][] = [];
        while (i < lines.length) {
          const rowLine = (lines[i] ?? '').trim();
          if (!rowLine || !rowLine.includes('|')) break;
          rows.push(splitTableRow(rowLine));
          i++;
        }
        blocks.push({ type: 'table', headers, rows });
        continue;
      }

      // 6. 无序 / 任务列表
      if (/^[-*+]\s+/.test(trimmed)) {
        const items: Array<{ text: string; checked?: boolean }> = [];
        while (i < lines.length) {
          const t = (lines[i] ?? '').trim();
          const m = /^[-*+]\s+(.+)$/.exec(t);
          if (!m) break;
          const body = m[1] ?? '';
          const taskM = /^\[(x|X| )\]\s+(.+)$/.exec(body);
          if (taskM) {
            items.push({ text: taskM[2] ?? '', checked: (taskM[1] ?? '').toLowerCase() === 'x' });
          } else {
            items.push({ text: body });
          }
          i++;
        }
        blocks.push({ type: 'list', ordered: false, items });
        continue;
      }

      // 7. 有序列表
      if (/^\d+\.\s+/.test(trimmed)) {
        const items: Array<{ text: string; checked?: boolean }> = [];
        while (i < lines.length) {
          const t = (lines[i] ?? '').trim();
          const m = /^\d+\.\s+(.+)$/.exec(t);
          if (!m) break;
          items.push({ text: m[1] ?? '' });
          i++;
        }
        blocks.push({ type: 'list', ordered: true, items });
        continue;
      }

      // 8. 普通段落（合并连续非特殊行）
      const paraLines: string[] = [line];
      i++;
      while (i < lines.length) {
        const next = lines[i] ?? '';
        const nt = next.trim();
        if (
          nt === '' ||
          nt.startsWith('```') ||
          /^#{1,4}\s+/.test(nt) ||
          /^([-*_])\1{2,}$/.test(nt) ||
          nt.startsWith('>') ||
          /^[-*+]\s+/.test(nt) ||
          /^\d+\.\s+/.test(nt) ||
          (nt.includes('|') && i + 1 < lines.length && isTableSepLine(lines[i + 1] ?? ''))
        ) {
          break;
        }
        paraLines.push(next);
        i++;
      }
      blocks.push({ type: 'paragraph', text: paraLines.join('\n') });
    }

    return blocks;
  }

  /** 安全解析行内语法：行内代码、粗体、斜体、删除线与安全链接 */
  private renderInline(text: string): Array<string | TemplateResult> {
    const out: Array<string | TemplateResult> = [];
    const re =
      /`([^`]+)`|\*\*([^*]+)\*\*|~~([^~]+)~~|\*([^*]+)\*|\[([^\]]+)\]\(([^)\s]+)\)/g;
    let lastIdx = 0;
    let match: RegExpExecArray | null;
    while ((match = re.exec(text)) !== null) {
      if (match.index > lastIdx) {
        out.push(text.slice(lastIdx, match.index));
      }
      if (match[1] !== undefined) {
        out.push(html`<code class="inline-code">${match[1]}</code>`);
      } else if (match[2] !== undefined) {
        out.push(html`<strong>${this.renderInline(match[2])}</strong>`);
      } else if (match[3] !== undefined) {
        out.push(html`<del>${this.renderInline(match[3])}</del>`);
      } else if (match[4] !== undefined) {
        out.push(html`<em>${this.renderInline(match[4])}</em>`);
      } else if (match[5] !== undefined && match[6] !== undefined) {
        const href = match[6];
        if (isSafeHref(href)) {
          out.push(html`<a href=${href} target="_blank" rel="noopener noreferrer">${match[5]}</a>`);
        } else {
          out.push(match[5]);
        }
      }
      lastIdx = re.lastIndex;
    }
    if (lastIdx < text.length) {
      out.push(text.slice(lastIdx));
    }
    return out;
  }

  private renderBlock(b: BlockNode): TemplateResult {
    switch (b.type) {
      case 'heading':
        if (b.level === 1) return html`<h1>${this.renderInline(b.text)}</h1>`;
        if (b.level === 2) return html`<h2>${this.renderInline(b.text)}</h2>`;
        if (b.level === 3) return html`<h3>${this.renderInline(b.text)}</h3>`;
        return html`<h4>${this.renderInline(b.text)}</h4>`;

      case 'code':
        return html`
          <div class="code-wrap">
            ${b.lang ? html`<div class="code-lang">${b.lang}</div>` : null}
            <pre><code>${b.code}</code></pre>
          </div>
        `;

      case 'hr':
        return html`<hr />`;

      case 'quote':
        return html`<blockquote>${this.renderInline(b.lines.join('\n'))}</blockquote>`;

      case 'table':
        return html`
          <div class="table-scroll">
            <table>
              <thead>
                <tr>
                  ${b.headers.map((h) => html`<th>${this.renderInline(h)}</th>`)}
                </tr>
              </thead>
              <tbody>
                ${b.rows.map(
                  (row) => html`
                    <tr>
                      ${b.headers.map((_, ci) => html`<td>${this.renderInline(row[ci] ?? '')}</td>`)}
                    </tr>
                  `
                )}
              </tbody>
            </table>
          </div>
        `;

      case 'list':
        if (b.ordered) {
          return html`
            <ol>
              ${b.items.map((it) => html`<li>${this.renderInline(it.text)}</li>`)}
            </ol>
          `;
        }
        return html`
          <ul>
            ${b.items.map((it) =>
              it.checked !== undefined
                ? html`
                    <li class="task-item">
                      <span class="task-box ${it.checked ? 'checked' : ''}">${it.checked ? '✓' : ''}</span>
                      <span>${this.renderInline(it.text)}</span>
                    </li>
                  `
                : html`<li>${this.renderInline(it.text)}</li>`
            )}
          </ul>
        `;

      case 'paragraph':
        return html`<p>${this.renderInline(b.text)}</p>`;
    }
  }

  override render() {
    const raw = this.content ?? '';
    if (!raw.trim()) return null;
    const blocks = this.parseBlocks(raw);
    return html`
      <div class="md-root ${this.compact ? 'compact' : ''}">
        ${blocks.map((b) => this.renderBlock(b))}
      </div>
    `;
  }
}

function isTableSepLine(line: string): boolean {
  const t = line.trim();
  if (!t.includes('|') || !t.includes('-')) return false;
  return /^\|?(\s*:?-{3,}:?\s*\|)+\s*:?-{3,}:?\s*\|?$/.test(t);
}

function splitTableRow(line: string): string[] {
  const stripped = line.trim().replace(/^\|/, '').replace(/\|$/, '');
  return stripped.split('|').map((cell) => cell.trim());
}

function isSafeHref(href: string): boolean {
  const low = href.trim().toLowerCase();
  return (
    low.startsWith('http://') ||
    low.startsWith('https://') ||
    low.startsWith('mailto:') ||
    (low.startsWith('/') && !low.startsWith('//'))
  );
}
