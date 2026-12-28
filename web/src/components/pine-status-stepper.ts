import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';

interface StepNode {
  key: string;
  label: string;
}

const PHASES: StepNode[] = [
  { key: 'draft', label: '需求草稿' },
  { key: 'planning', label: 'AI 分析优化' },
  { key: 'developing', label: 'AI 编码' },
  { key: 'testing', label: '自动门禁' },
  { key: 'reviewing', label: '人工验收' },
  { key: 'accepted', label: '已通过' },
  { key: 'deployed', label: '发布上线' },
];

function phaseIndexForStatus(status: string, failedPhase: string): { index: number; failed: boolean } {
  switch (status) {
    case 'draft':
      return { index: 0, failed: false };
    case 'planning':
    case 'plan_review':
      return { index: 1, failed: false };
    case 'developing':
      return { index: 2, failed: false };
    case 'testing':
      return { index: 3, failed: false };
    case 'failed': {
      switch (failedPhase) {
        case 'analyze':
          return { index: 1, failed: true };
        case 'develop':
        case 'build':
          return { index: 2, failed: true };
        case 'test':
        case 'preview':
          return { index: 3, failed: true };
        case 'deploy':
          return { index: 6, failed: true };
        default:
          return { index: 1, failed: true };
      }
    }
    case 'reviewing':
      return { index: 4, failed: false };
    case 'cancelled':
      return { index: 4, failed: true };
    case 'accepted':
    case 'deploying':
      return { index: 5, failed: false };
    case 'deployed':
      return { index: 6, failed: false };
    default:
      return { index: 0, failed: false };
  }
}

/**
 * 需求生命周期水平步骤条组件（支持 11 状态与真实失败阶段精准定位）。
 */
@customElement('pine-status-stepper')
export class PineStatusStepper extends LitElement {
  @property({ type: String }) status = 'draft';
  /** 失败时对应的真实任务阶段（analyze / develop / test / deploy），避免误标在自动门禁 */
  @property({ type: String }) failedPhase = '';

  static override styles = css`
    .stepper {
      display: flex;
      align-items: center;
      gap: 6px;
      padding: 14px 18px;
      background: var(--pine-surface);
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-lg);
      overflow-x: auto;
    }

    .step {
      display: flex;
      align-items: center;
      gap: 8px;
      flex: 1;
      min-width: 112px;
    }

    .dot {
      width: 24px;
      height: 24px;
      border-radius: 9999px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      font-size: 11.5px;
      font-weight: 600;
      border: 1.5px solid var(--pine-border-strong);
      color: var(--pine-text-muted);
      background: var(--pine-surface);
      flex-shrink: 0;
    }

    .step.done .dot {
      background: var(--pine-success);
      border-color: var(--pine-success);
      color: var(--pine-on-primary);
    }

    .step.current .dot {
      background: var(--pine-primary-solid);
      border-color: var(--pine-primary-solid);
      color: var(--pine-on-primary);
      box-shadow: 0 0 0 3px var(--pine-focus-ring);
    }

    .step.failed .dot {
      background: var(--pine-danger);
      border-color: var(--pine-danger);
      color: var(--pine-on-primary);
    }

    .label {
      font-size: 12.5px;
      font-weight: 500;
      color: var(--pine-text-muted);
      white-space: nowrap;
    }

    .step.done .label,
    .step.current .label {
      color: var(--pine-text);
      font-weight: 600;
    }

    .step.failed .label {
      color: var(--pine-danger);
      font-weight: 600;
    }

    .line {
      flex: 1;
      height: 2px;
      background: var(--pine-border);
      min-width: 14px;
    }

    .step.done .line {
      background: var(--pine-success);
    }
  `;

  override render() {
    const { index, failed } = phaseIndexForStatus(this.status, this.failedPhase);
    return html`
      <div class="stepper">
        ${PHASES.map((p, i) => {
          const isDone = i < index || (i === 5 && this.status === 'deployed');
          const isCurrent = i === index && !isDone;
          const cls = failed && i === index ? 'failed' : isDone ? 'done' : isCurrent ? 'current' : '';
          return html`
            <div class="step ${cls}">
              <span class="dot">${isDone ? '✓' : failed && i === index ? '!' : i + 1}</span>
              <span class="label">${p.label}</span>
              ${i < PHASES.length - 1 ? html`<div class="line"></div>` : null}
            </div>
          `;
        })}
      </div>
    `;
  }
}
