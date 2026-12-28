import { LitElement, css, html } from 'lit';
import { customElement, property, query, state } from 'lit/decorators.js';
import type { JobLog } from '../api/client';
import { pineButtonStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/**
 * 高对比度终端日志流组件：对齐后端 JobLog ({ id, job_id, ts, kind, text }) 契约，支持过滤、搜索与智能自动跟随。
 */
@customElement('pine-log-viewer')
export class PineLogViewer extends LitElement {
  @property({ type: Array }) logs: JobLog[] = [];
  @property({ type: String }) title = '实时执行日志';
  @property({ type: Boolean }) running = false;

  @state() private kindFilter = 'all';
  @state() private search = '';
  @state() private autoFollow = true;
  @state() private copied = false;

  @query('.log-body') private bodyEl?: HTMLDivElement;

  static override styles = [
    pineButtonStyles,
    css`
      .terminal {
        background: var(--pine-terminal-bg);
        border: 1px solid var(--pine-terminal-border);
        border-radius: var(--pine-radius-lg);
        overflow: hidden;
        color: var(--pine-terminal-text);
        position: relative;
      }

      .term-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 10px 14px;
        background: var(--pine-terminal-bg);
        border-bottom: 1px solid var(--pine-terminal-border);
        flex-wrap: wrap;
      }

      .term-title {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 12.5px;
        font-weight: 600;
        color: var(--pine-terminal-text-bright);
      }

      .term-controls {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
      }

      .filter-pill {
        background: var(--pine-terminal-bg-elevated);
        color: var(--pine-terminal-muted);
        border: 1px solid var(--pine-terminal-border-strong);
        border-radius: 9999px;
        font-size: 11px;
        padding: 3px 9px;
        cursor: pointer;
      }

      .filter-pill.active {
        background: var(--pine-primary-solid);
        color: var(--pine-on-primary);
        border-color: var(--pine-primary);
      }

      .term-search {
        background: var(--pine-terminal-bg-input);
        border: 1px solid var(--pine-terminal-border-strong);
        border-radius: 6px;
        color: var(--pine-terminal-text);
        font-size: 11.5px;
        padding: 4px 8px;
        width: 140px;
      }

      .log-body {
        max-height: 400px;
        min-height: 220px;
        overflow-y: auto;
        padding: 10px 0;
        font-family: var(--pine-font-mono);
        font-size: 12px;
        line-height: 1.6;
      }

      .log-row {
        display: grid;
        grid-template-columns: 44px 58px 1fr;
        gap: 10px;
        padding: 2px 14px;
        align-items: baseline;
      }

      .log-row:hover {
        background: var(--pine-terminal-row-hover);
      }

      .seq {
        color: var(--pine-terminal-faint);
        text-align: right;
        user-select: none;
      }

      .lvl {
        font-size: 10.5px;
        text-transform: uppercase;
        font-weight: 600;
      }

      .lvl-ai {
        color: var(--pine-ai);
      }
      .lvl-read,
      .lvl-search {
        color: var(--pine-terminal-muted);
      }
      .lvl-edit,
      .lvl-create {
        color: var(--pine-terminal-flag);
      }
      .lvl-ok {
        color: var(--pine-terminal-ok);
      }
      .lvl-cmd {
        color: var(--pine-terminal-info);
      }
      .lvl-err {
        color: var(--pine-terminal-err);
      }
      .lvl-dim {
        color: var(--pine-terminal-dim);
      }

      .msg {
        white-space: pre-wrap;
        word-break: break-word;
      }

      .follow-btn {
        position: absolute;
        right: 16px;
        bottom: 14px;
        background: var(--pine-primary-solid);
        color: var(--pine-on-primary);
        border: none;
        border-radius: 9999px;
        padding: 5px 12px;
        font-size: 11.5px;
        font-weight: 500;
        cursor: pointer;
        box-shadow: var(--pine-terminal-shadow);
      }

      .empty {
        padding: 36px 16px;
        text-align: center;
        color: var(--pine-terminal-dim);
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('logs') && this.autoFollow && this.bodyEl) {
      this.bodyEl.scrollTop = this.bodyEl.scrollHeight;
    }
  }

  private onScroll(): void {
    const el = this.bodyEl;
    if (!el) return;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 28;
    if (atBottom !== this.autoFollow) {
      this.autoFollow = atBottom;
    }
  }

  private scrollToBottom(): void {
    this.autoFollow = true;
    if (this.bodyEl) {
      this.bodyEl.scrollTop = this.bodyEl.scrollHeight;
    }
  }

  private async copyAll(): Promise<void> {
    const text = this.logs.map((l, i) => `[${i + 1}] [${l.kind}] ${l.text}`).join('\n');
    try {
      await navigator.clipboard.writeText(text);
      this.copied = true;
      window.setTimeout(() => {
        this.copied = false;
      }, 1500);
    } catch {
      // ignore clipboard errors
    }
  }

  override render() {
    const kw = this.search.trim().toLowerCase();
    const filtered = this.logs.filter((l) => {
      if (this.kindFilter !== 'all' && l.kind !== this.kindFilter) return false;
      if (kw && !l.text.toLowerCase().includes(kw) && !l.kind.toLowerCase().includes(kw)) {
        return false;
      }
      return true;
    });

    return html`
      <div class="terminal">
        <div class="term-head">
          <div class="term-title">
            ${pineIcon('terminal', 15)}
            <span>${this.title}</span>
            ${this.running
              ? html`<span style="display:inline-flex;align-items:center;gap:5px;color:var(--pine-ai);font-size:11px;">
                  <span
                    style="width:7px;height:7px;border-radius:9999px;background:var(--pine-ai);display:inline-block;"
                  ></span>
                  运行中
                </span>`
              : null}
          </div>
          <div class="term-controls">
            ${(['all', 'ai', 'cmd', 'edit', 'ok', 'err'] as const).map(
              (k) => html`
                <button
                  class="filter-pill ${this.kindFilter === k ? 'active' : ''}"
                  @click=${() => {
                    this.kindFilter = k;
                  }}
                >
                  ${k === 'all' ? '全部' : k}
                </button>
              `
            )}
            <input
              class="term-search"
              placeholder="过滤日志..."
              .value=${this.search}
              @input=${(e: Event) => {
                this.search = (e.target as HTMLInputElement).value;
              }}
            />
            <button class="filter-pill" @click=${this.copyAll}>
              ${this.copied ? '已复制' : '复制'}
            </button>
          </div>
        </div>
        <div class="log-body" @scroll=${this.onScroll}>
          ${filtered.length === 0
            ? html`<div class="empty">暂无匹配的日志记录</div>`
            : filtered.map(
                (l, idx) => html`
                  <div class="log-row">
                    <span class="seq">${idx + 1}</span>
                    <span class="lvl lvl-${l.kind}">${l.kind}</span>
                    <span class="msg">${l.text}</span>
                  </div>
                `
              )}
        </div>
        ${!this.autoFollow
          ? html`<button class="follow-btn" @click=${this.scrollToBottom}>回到底部 ↓</button>`
          : null}
      </div>
    `;
  }
}
