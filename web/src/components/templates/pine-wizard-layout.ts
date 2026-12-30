import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon } from '../pine-icons';
import '../ui/pine-page-header';

/** 向导步骤定义 */
export interface PineWizardStep {
  id: number;
  label: string;
}

/**
 * 企业级分步向导模板：
 * 固化「左上返回 + 页头 + 横向步骤条 + 限宽主表单区 + 右侧实时摘要轨 + 底部吸顶操作栏」。
 */
@customElement('pine-wizard-layout')
export class PineWizardLayout extends LitElement {
  /** 页面主标题 */
  @property({ type: String }) heading = '';

  /** 左上角返回按钮文案 */
  @property({ type: String }) backLabel = '';

  /** 步骤列表 */
  @property({ attribute: false }) steps: readonly PineWizardStep[] = [];

  /** 当前激活步骤 ID */
  @property({ type: Number }) currentStep = 1;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .grid {
      display: grid;
      grid-template-columns: minmax(0, 1fr) 300px;
      gap: 24px;
      align-items: start;
      max-width: 1180px;
      padding-bottom: 84px;
    }

    .main-col {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: var(--pine-space-4);
    }

    .stepper {
      display: flex;
      align-items: center;
      gap: 8px;
      padding: 12px 18px;
      background: var(--pine-surface);
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-lg);
      box-shadow: var(--pine-shadow-card);
      flex-wrap: wrap;
    }

    .step-btn {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      background: transparent;
      border: none;
      cursor: pointer;
      padding: 2px 4px;
      font-family: var(--pine-font-sans);
    }

    .step-num {
      width: 22px;
      height: 22px;
      border-radius: var(--pine-radius-full);
      display: grid;
      place-items: center;
      font-size: var(--pine-text-sm);
      font-weight: 600;
      border: 1.5px solid var(--pine-border-strong);
      color: var(--pine-text-muted);
      font-variant-numeric: tabular-nums;
    }

    .step-btn.done .step-num {
      background: var(--pine-success);
      border-color: var(--pine-success);
      color: var(--pine-on-primary);
    }

    .step-btn.current .step-num {
      background: var(--pine-primary);
      border-color: var(--pine-primary);
      color: var(--pine-on-primary);
      box-shadow: 0 0 0 3px var(--pine-primary-soft);
    }

    .step-label {
      font-size: 13px;
      color: var(--pine-text-muted);
      font-weight: 500;
    }

    .step-btn.done .step-label {
      color: var(--pine-text);
    }

    .step-btn.current .step-label {
      color: var(--pine-primary);
      font-weight: 600;
    }

    .step-line {
      flex: 1;
      min-width: 18px;
      height: 1px;
      background: var(--pine-border);
    }

    .step-line.done {
      background: var(--pine-success-border);
    }

    .side-col {
      position: sticky;
      top: 72px;
      display: flex;
      flex-direction: column;
      gap: 16px;
    }

    .bottom-bar {
      position: fixed;
      bottom: 0;
      left: var(--pine-sidebar-w);
      right: 0;
      z-index: var(--pine-z-sticky);
      border-top: 1px solid var(--pine-border);
      background: var(--pine-sticky-bar-bg);
      backdrop-filter: blur(12px);
    }

    .bottom-inner {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 12px;
      padding: 10px clamp(18px, 2.2vw, 36px);
      max-width: 1240px;
    }

    .progress-wrap {
      display: flex;
      align-items: center;
      gap: 10px;
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
      font-variant-numeric: tabular-nums;
    }

    .progress-track {
      width: 112px;
      height: 4px;
      border-radius: var(--pine-radius-full);
      background: var(--pine-surface-muted);
      overflow: hidden;
    }

    .progress-fill {
      height: 100%;
      background: linear-gradient(90deg, var(--pine-primary), var(--pine-ai));
      transition: width var(--pine-dur-base) var(--pine-ease);
    }

    .footer-actions {
      display: flex;
      align-items: center;
      gap: 8px;
    }

    @media (max-width: 1020px) {
      .grid {
        grid-template-columns: 1fr;
      }
      .side-col {
        position: static;
      }
    }

    @media (max-width: 900px) {
      .bottom-bar {
        left: 0;
      }
    }
  `;

  private selectStep(id: number): void {
    this.dispatchEvent(
      new CustomEvent<{ id: number }>('step-select', {
        detail: { id },
        bubbles: true,
        composed: true,
      })
    );
  }

  override render() {
    const total = Math.max(1, this.steps.length);
    const idx = Math.max(1, this.steps.findIndex((s) => s.id === this.currentStep) + 1);
    const pct = Math.round((idx / total) * 100);

    return html`
      <pine-page-header
        heading=${this.heading}
        backLabel=${this.backLabel}
        @back=${() => this.dispatchEvent(new CustomEvent('back', { bubbles: true, composed: true }))}
      >
        <slot name="header-meta" slot="meta"></slot>
        <slot name="header-actions" slot="actions"></slot>
      </pine-page-header>

      <div class="grid">
        <div class="main-col">
          ${this.steps.length > 0
            ? html`
                <div class="stepper" role="tablist" aria-label="创建步骤">
                  ${this.steps.map(
                    (s, i) => html`
                      <button
                        type="button"
                        class="step-btn ${this.currentStep > s.id
                          ? 'done'
                          : this.currentStep === s.id
                            ? 'current'
                            : ''}"
                        @click=${() => this.selectStep(s.id)}
                      >
                        <span class="step-num">${this.currentStep > s.id ? pineIcon('check', 11) : i + 1}</span>
                        <span class="step-label">${s.label}</span>
                      </button>
                      ${i < this.steps.length - 1
                        ? html`<div class="step-line ${this.currentStep > s.id ? 'done' : ''}"></div>`
                        : null}
                    `
                  )}
                </div>
              `
            : null}
          <slot></slot>
        </div>

        <aside class="side-col">
          <slot name="summary"></slot>
        </aside>
      </div>

      <div class="bottom-bar">
        <div class="bottom-inner">
          <div class="progress-wrap">
            <span>第 ${idx} / ${total} 步</span>
            <div class="progress-track">
              <div class="progress-fill" style="width:${pct}%;"></div>
            </div>
          </div>
          <div class="footer-actions">
            <slot name="footer-actions"></slot>
          </div>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-wizard-layout': PineWizardLayout;
  }
}
