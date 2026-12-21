import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { mxBadgeStyles, mxBaseStyles } from '../styles/primitives';
import { mxIcon } from './mx-icons';

/** AI 执行流程中的单个阶段节点 */
export interface AiProcessStep {
  label: string;
  status: 'done' | 'active' | 'waiting' | 'pending';
}

/**
 * 全局统一实时 AI 执行流程可视化组件：
 * 用于所有涉及 AI 交互的场景（需求分析/编码/门禁/部署、产品风格编译与识别、外部仓库探测、线上报错诊断、AI 助手等），
 * 以流光描边卡片 + 水平步骤时间线 + 实时动作说明 + 动态秒表呈现 AI 工作进展。
 */
@customElement('mx-ai-process-bar')
export class MxAiProcessBar extends LitElement {
  /** 是否处于运行中或等待人工确认 */
  @property({ type: Boolean }) active = false;
  /** 流程主标题 */
  @property({ type: String }) title = 'AI 正在执行';
  /** 实时当前动作/最新日志摘要 */
  @property({ type: String }) detail = '';
  /** 执行阶段列表 */
  @property({ type: Array }) steps: AiProcessStep[] = [];
  /** 是否为紧凑模式（用于弹窗或侧边抽屉） */
  @property({ type: Boolean }) compact = false;

  @state() private elapsedSec = 0;
  private timer: number | null = null;

  static override styles = [
    mxBaseStyles,
    mxBadgeStyles,
    css`
      :host {
        display: block;
      }
      .proc-card {
        position: relative;
        border-radius: var(--mx-radius-lg);
        border: 1px solid var(--mx-ai-border);
        background: var(--mx-surface);
        padding: 14px 16px;
        box-shadow: var(--mx-shadow-card);
      }
      .proc-card.compact {
        padding: 10px 12px;
      }
      .proc-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
      }
      .proc-title {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        font-size: 13px;
        font-weight: 600;
        color: var(--mx-text);
      }
      .ai-orb {
        width: 22px;
        height: 22px;
        border-radius: 7px;
        background: var(--mx-ai-soft);
        color: var(--mx-ai);
        display: grid;
        place-items: center;
        flex-shrink: 0;
      }
      .timer-pill {
        font-family: var(--mx-font-mono);
        font-variant-numeric: tabular-nums;
        font-size: 11.5px;
        color: var(--mx-ai);
        background: var(--mx-ai-soft);
        border: 1px solid var(--mx-ai-border);
        border-radius: 9999px;
        padding: 2px 8px;
      }
      .steps-row {
        display: flex;
        align-items: center;
        gap: 6px;
        margin-top: 12px;
        flex-wrap: wrap;
      }
      .proc-card.compact .steps-row {
        margin-top: 8px;
      }
      .step-chip {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        padding: 4px 10px;
        border-radius: 9999px;
        font-size: 12px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        color: var(--mx-text-muted);
      }
      .step-chip.done {
        border-color: var(--mx-success-border);
        background: var(--mx-success-soft);
        color: var(--mx-success);
        font-weight: 500;
      }
      .step-chip.active {
        border-color: var(--mx-ai-border);
        background: var(--mx-ai-soft);
        color: var(--mx-ai);
        font-weight: 600;
      }
      .step-chip.waiting {
        border-color: var(--mx-warning-border);
        background: var(--mx-warning-soft);
        color: var(--mx-warning);
        font-weight: 600;
      }
      .step-arrow {
        color: var(--mx-border-strong);
        font-size: 11px;
        user-select: none;
      }
      .spin-dot {
        width: 8px;
        height: 8px;
        border-radius: 9999px;
        border: 1.5px solid currentColor;
        border-top-color: transparent;
        animation: mxSpin 0.8s linear infinite;
        display: inline-block;
      }
      @keyframes mxSpin {
        to {
          transform: rotate(360deg);
        }
      }
      .proc-detail {
        margin-top: 10px;
        padding-top: 8px;
        border-top: 1px dashed var(--mx-border);
        font-size: 12px;
        color: var(--mx-text-secondary);
        display: flex;
        align-items: center;
        gap: 6px;
        line-height: 1.5;
      }
    `,
  ];

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('active')) {
      if (this.active) {
        this.startTimer();
      } else {
        this.stopTimer();
      }
    }
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.stopTimer();
  }

  private startTimer(): void {
    this.stopTimer();
    this.elapsedSec = 0;
    this.timer = window.setInterval(() => {
      this.elapsedSec += 1;
    }, 1000);
  }

  private stopTimer(): void {
    if (this.timer !== null) {
      window.clearInterval(this.timer);
      this.timer = null;
    }
  }

  protected override render() {
    if (!this.active) return html``;
    const hasWaiting = this.steps.some((s) => s.status === 'waiting');
    return html`
      <div class="proc-card ${hasWaiting ? '' : 'ai-flow'} ${this.compact ? 'compact' : ''}">
        <div class="proc-head">
          <div class="proc-title">
            <span class="ai-orb">${mxIcon('sparkles', 13)}</span>
            <span>${this.title}</span>
          </div>
          <span class="timer-pill">
            ${hasWaiting ? '等待确认' : `执行中 · ${this.elapsedSec}s`}
          </span>
        </div>

        ${this.steps.length > 0
          ? html`
              <div class="steps-row">
                ${this.steps.map(
                  (st, i) => html`
                    <span class="step-chip ${st.status}">
                      ${st.status === 'done'
                        ? html`<span>✓</span>`
                        : st.status === 'active'
                          ? html`<span class="spin-dot"></span>`
                          : st.status === 'waiting'
                            ? html`<span class="dot pulse"></span>`
                            : html`<span>${i + 1}</span>`}
                      <span>${st.label}</span>
                    </span>
                    ${i < this.steps.length - 1 ? html`<span class="step-arrow">→</span>` : null}
                  `
                )}
              </div>
            `
          : null}

        ${this.detail
          ? html`
              <div class="proc-detail">
                <span class="dot pulse" style="color:var(--mx-ai);"></span>
                <span class="truncate">${this.detail}</span>
              </div>
            `
          : null}
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-ai-process-bar': MxAiProcessBar;
  }
}
