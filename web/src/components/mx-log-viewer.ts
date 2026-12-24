import { LitElement, css, html } from 'lit';
import { customElement, property, query, state } from 'lit/decorators.js';
import type { JobLog } from '../api/client';
import { mxButtonStyles } from '../styles/primitives';
import { mxIcon } from './mx-icons';

/**
 * 高对比度终端日志流组件：对齐后端 JobLog ({ id, job_id, ts, kind, text }) 契约，支持过滤、搜索与智能自动跟随。
 */
@customElement('mx-log-viewer')
export class MxLogViewer extends LitElement {
  @property({ type: Array }) logs: JobLog[] = [];
  @property({ type: String }) title = '实时执行日志';
  @property({ type: Boolean }) running = false;

  @state() private kindFilter = 'all';
  @state() private search = '';
  @state() private autoFollow = true;
  @state() private copied = false;

  @query('.log-body') private bodyEl?: HTMLDivElement;

  static override styles = [
    mxButtonStyles,
    css`
      .terminal {
        background: var(--mx-terminal-bg);
        border: 1px solid var(--mx-terminal-border);
        border-radius: var(--mx-radius-lg);
        overflow: hidden;
        color: var(--mx-terminal-text);
        position: relative;
      }

      .term-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 10px 14px;
        background: var(--mx-terminal-bg);
        border-bottom: 1px solid var(--mx-terminal-border);
        flex-wrap: wrap;
      }

      .term-title {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 12.5px;
        font-weight: 600;
        color: var(--mx-terminal-text-bright);
      }

      .term-controls {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
      }

      .filter-pill {
        background: var(--mx-terminal-bg-elevated);
        color: var(--mx-terminal-muted);
        border: 1px solid var(--mx-terminal-border-strong);
        border-radius: 9999px;
        font-size: 11px;
        padding: 3px 9px;
        cursor: pointer;
      }

      .filter-pill.active {
        background: var(--mx-primary-solid);
        color: var(--mx-on-primary);
        border-color: var(--mx-primary);
      }

      .term-search {
        background: var(--mx-terminal-bg-input);
        border: 1px solid var(--mx-terminal-border-strong);
        border-radius: 6px;
        color: var(--mx-terminal-text);
        font-size: 11.5px;
        padding: 4px 8px;
        width: 140px;
      }

      .log-body {
        max-height: 400px;
        min-height: 220px;
        overflow-y: auto;
        padding: 10px 0;
        font-family: var(--mx-font-mono);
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
        background: var(--mx-terminal-row-hover);
      }

      .seq {
        color: var(--mx-terminal-faint);
        text-align: right;
        user-select: none;
      }

      .lvl {
        font-size: 10.5px;
        text-transform: uppercase;
        font-weight: 600;
      }

      .lvl-ai {
        color: var(--mx-ai);
      }
      .lvl-read,
      .lvl-search {
        color: var(--mx-terminal-muted);
      }
      .lvl-edit,
      .lvl-create {
        color: var(--mx-terminal-flag);
      }
      .lvl-ok {
        color: var(--mx-terminal-ok);
      }
      .lvl-cmd {
        color: var(--mx-terminal-info);
      }
      .lvl-err {
        color: var(--mx-terminal-err);
      }
      .lvl-dim {
        color: var(--mx-terminal-dim);
      }

      .msg {
        white-space: pre-wrap;
        word-break: break-word;
      }

      .follow-btn {
        position: absolute;
        right: 16px;
        bottom: 14px;
        background: var(--mx-primary-solid);
        color: var(--mx-on-primary);
        border: none;
        border-radius: 9999px;
        padding: 5px 12px;
        font-size: 11.5px;
        font-weight: 500;
        cursor: pointer;
        box-shadow: var(--mx-terminal-shadow);
      }

      .empty {
        padding: 36px 16px;
        text-align: center;
        color: var(--mx-terminal-dim);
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
            ${mxIcon('terminal', 15)}
            <span>${this.title}</span>
            ${this.running
              ? html`<span style="display:inline-flex;align-items:center;gap:5px;color:var(--mx-ai);font-size:11px;">
                  <span
                    style="width:7px;height:7px;border-radius:9999px;background:var(--mx-ai);display:inline-block;"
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
