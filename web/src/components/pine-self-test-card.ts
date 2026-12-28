import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineCardStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/** 单条面向非技术用户的自动化自测检查项 */
export interface SelfTestCheckView {
  id: string;
  title: string;
  category: string;
  status: 'passed' | 'failed' | 'skipped';
  summary: string;
  durationMs?: number;
  command?: string;
  output?: string;
}

/**
 * 面向非技术用户的自动化自测体检卡组件：
 * 默认用清晰中文呈现整体自测结论与逐项检查状态，技术命令与日志折叠隐藏在 `<details>` 中；
 * 不直接调用 `api/`，点击「重新自测」时通过 `retest` 事件交由视图层处理。
 */
@customElement('pine-self-test-card')
export class PineSelfTestCard extends LitElement {
  /** 整体状态：passed | failed | unverified | running | pending */
  @property({ type: String }) status = 'pending';
  /** 面向业务用户的中文自测总评 */
  @property({ type: String }) summary = '';
  /** 结构化自测检查项列表 */
  @property({ type: Array }) checks: SelfTestCheckView[] = [];
  /** 是否允许一键重新运行自测 */
  @property({ type: Boolean }) canRetest = false;
  /** 是否正在执行中 */
  @property({ type: Boolean }) busy = false;
  /** 最近一次自测耗时（毫秒） */
  @property({ type: Number }) durationMs = 0;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    css`
      .health-head {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 14px;
        flex-wrap: wrap;
      }
      .health-title {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }
      .health-summary {
        margin-top: 6px;
        font-size: 13.5px;
        line-height: 1.6;
        color: var(--pine-text-secondary);
      }
      .check-list {
        margin-top: 14px;
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .check-item {
        padding: 11px 14px;
        border-radius: 10px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
      }
      .check-item.failed {
        border-color: var(--pine-danger-border);
        background: var(--pine-danger-soft);
      }
      .check-item.passed {
        border-color: var(--pine-success-border);
      }
      .check-top {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
      }
      .check-name {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
      }
      .check-desc {
        margin-top: 4px;
        font-size: 12.5px;
        line-height: 1.55;
        color: var(--pine-text-secondary);
      }
      .tech-fold {
        margin-top: 8px;
      }
      .tech-fold summary {
        cursor: pointer;
        font-size: 11.5px;
        color: var(--pine-text-muted);
        user-select: none;
      }
      .tech-pre {
        margin: 6px 0 0;
        padding: 10px 12px;
        border-radius: 8px;
        background: var(--pine-terminal-bg);
        color: var(--pine-terminal-text);
        font-family: var(--pine-font-mono);
        font-size: 11.5px;
        line-height: 1.55;
        overflow-x: auto;
        white-space: pre-wrap;
        word-break: break-word;
      }
    `,
  ];

  private statusMeta(): { label: string; cls: string; fallbackSummary: string } {
    switch (this.status) {
      case 'passed':
        return {
          label: '自测全部通过',
          cls: 'st-ok',
          fallbackSummary: '自动化构建与核心测试均已通过，可前往人工验收确认。',
        };
      case 'failed':
        return {
          label: '发现待修复问题',
          cls: 'st-err',
          fallbackSummary: '自动化自测发现异常，待修复通过后再交付验收。',
        };
      case 'unverified':
        return {
          label: '需人工重点体验',
          cls: 'st-warn',
          fallbackSummary: '当前项目暂无自动化测试脚本，请在人工验收中亲自确认。',
        };
      case 'running':
        return {
          label: '自动测试中',
          cls: 'st-ai',
          fallbackSummary: '系统正在隔离环境中自动验证构建与核心功能，请稍候。',
        };
      default:
        return {
          label: '等待首次自测',
          cls: 'st-neutral',
          fallbackSummary: 'AI 完成本轮开发后，将自动运行全套自测并在此展示中文体检报告。',
        };
    }
  }

  private formatDur(ms?: number): string {
    if (!ms || ms <= 0) return '';
    if (ms < 1000) return `${ms}ms`;
    return `${(ms / 1000).toFixed(1)}s`;
  }

  override render() {
    const meta = this.statusMeta();
    const passedCount = this.checks.filter((c) => c.status === 'passed').length;
    const totalCount = this.checks.length;

    return html`
      <div class="card card-pad">
        <div class="health-head">
          <div style="min-width:0;flex:1;">
            <div class="health-title">
              <span class="tile tile-sm ${this.status === 'passed' ? 'tile-emerald' : this.status === 'failed' ? 'tile-rose' : 'tile-indigo'}">
                ${pineIcon('check', 14)}
              </span>
              <h2 style="margin:0;font-size:15px;font-weight:600;">自动化自测体检报告</h2>
              <span class="badge ${meta.cls}">
                <span class="dot ${this.status === 'running' ? 'pulse' : ''}"></span>
                ${meta.label}
              </span>
              ${totalCount > 0
                ? html`<span class="badge st-neutral tnum">${passedCount}/${totalCount} 项通过</span>`
                : null}
              ${this.durationMs > 0
                ? html`<span class="muted tnum" style="font-size:12px;">耗时 ${this.formatDur(this.durationMs)}</span>`
                : null}
            </div>
            <div class="health-summary">${this.summary || meta.fallbackSummary}</div>
          </div>

          ${this.canRetest
            ? html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  ?disabled=${this.busy || this.status === 'running'}
                  @click=${() => this.dispatchEvent(new CustomEvent('retest', { bubbles: true, composed: true }))}
                >
                  ${pineIcon('refresh', 13)} ${this.status === 'running' ? '自测中...' : '重新运行自测'}
                </button>
              `
            : null}
        </div>

        ${this.checks.length > 0
          ? html`
              <div class="check-list">
                ${this.checks.map(
                  (ck) => html`
                    <div class="check-item ${ck.status}">
                      <div class="check-top">
                        <div class="check-name">
                          <span
                            class="badge ${ck.status === 'passed'
                              ? 'st-ok'
                              : ck.status === 'failed'
                                ? 'st-err'
                                : 'st-warn'}"
                          >
                            ${ck.status === 'passed' ? '通过' : ck.status === 'failed' ? '未通过' : '待人工确认'}
                          </span>
                          <span>${ck.title}</span>
                        </div>
                        ${ck.durationMs
                          ? html`<span class="muted tnum" style="font-size:11.5px;">${this.formatDur(ck.durationMs)}</span>`
                          : null}
                      </div>
                      <div class="check-desc">${ck.summary}</div>
                      ${ck.command || ck.output
                        ? html`
                            <details class="tech-fold">
                              <summary>查看技术校验详情（研发可选）</summary>
                              <pre class="tech-pre">${ck.command ? `$ ${ck.command}\n` : ''}${ck.output || ''}</pre>
                            </details>
                          `
                        : null}
                    </div>
                  `
                )}
              </div>
            `
          : null}
      </div>
    `;
  }
}
