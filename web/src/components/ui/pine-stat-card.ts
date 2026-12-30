import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineIcon, type PineIconName } from '../pine-icons';

/**
 * 统一企业级 KPI 指标卡组件：
 * 适用于工作台、项目总览、平台概览与列表顶部汇总条，强制 tabular-nums 数值对齐。
 */
@customElement('pine-stat-card')
export class PineStatCard extends LitElement {
  /** 指标标签 */
  @property({ type: String }) label = '';

  /** 主指标数值 */
  @property({ type: String }) value = '0';

  /** 指标右侧补充信息 */
  @property({ type: String }) meta = '';

  /** 底部次级说明 */
  @property({ type: String }) sub = '';

  /** 可选图标 */
  @property({ type: String }) icon: PineIconName | '' = '';

  /** 图标色调 */
  @property({ type: String }) tone: 'primary' | 'ai' | 'gold' | 'ok' | 'info' | 'warn' | 'err' | 'neutral' = 'primary';

  /** 是否强调（如待处理高优卡片） */
  @property({ type: Boolean }) accent = false;

  /** 是否可点击 */
  @property({ type: Boolean }) interactive = false;

  /** 紧凑横排模式（适用于列表页顶部 4 栏摘要条） */
  @property({ type: Boolean }) compact = false;

  static override styles = css`
    *, *::before, *::after { box-sizing: border-box; }

    :host {
      display: block;
    }

    .card {
      position: relative;
      height: 100%;
      background: var(--pine-surface);
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-lg);
      box-shadow: var(--pine-shadow-card);
      padding: 16px 18px;
      display: flex;
      flex-direction: column;
      gap: 8px;
      transition:
        transform var(--pine-dur-base) var(--pine-ease),
        border-color var(--pine-dur-fast) var(--pine-ease),
        box-shadow var(--pine-dur-base) var(--pine-ease);
    }

    .card.compact {
      flex-direction: row;
      align-items: center;
      gap: 12px;
      padding: 12px 16px;
    }

    .card.accent {
      border-color: var(--pine-gold-border);
      background: linear-gradient(180deg, var(--pine-gold-soft), var(--pine-surface) 58%);
    }

    .card.interactive {
      cursor: pointer;
    }

    .card.interactive:hover {
      transform: translateY(-2px);
      border-color: var(--pine-primary-border);
      box-shadow: var(--pine-shadow-hover);
    }

    .head {
      display: flex;
      align-items: center;
      justify-content: space-between;
      gap: 8px;
    }

    .label-wrap {
      display: inline-flex;
      align-items: center;
      gap: 8px;
      min-width: 0;
    }

    .tile {
      display: grid;
      place-items: center;
      width: 28px;
      height: 28px;
      border-radius: 7px;
      border: 1px solid var(--pine-border);
      flex-shrink: 0;
    }

    .card.compact .tile {
      width: 34px;
      height: 34px;
      border-radius: 9px;
    }

    .tone-primary {
      background: var(--pine-primary-soft);
      border-color: var(--pine-primary-border);
      color: var(--pine-primary);
    }
    .tone-ai {
      background: var(--pine-ai-soft);
      border-color: var(--pine-ai-border);
      color: var(--pine-ai);
    }
    .tone-gold {
      background: var(--pine-gold-soft);
      border-color: var(--pine-gold-border);
      color: var(--pine-gold);
    }
    .tone-ok {
      background: var(--pine-success-soft);
      border-color: var(--pine-success-border);
      color: var(--pine-success);
    }
    .tone-info {
      background: var(--pine-info-soft);
      border-color: var(--pine-info-border);
      color: var(--pine-info);
    }
    .tone-warn {
      background: var(--pine-warning-soft);
      border-color: var(--pine-warning-border);
      color: var(--pine-warning);
    }
    .tone-err {
      background: var(--pine-danger-soft);
      border-color: var(--pine-danger-border);
      color: var(--pine-danger);
    }
    .tone-neutral {
      background: var(--pine-surface-muted);
      border-color: var(--pine-border);
      color: var(--pine-text-secondary);
    }

    .label {
      font-size: var(--pine-text-sm);
      font-weight: 500;
      color: var(--pine-text-muted);
      white-space: nowrap;
      overflow: hidden;
      text-overflow: ellipsis;
    }

    .val-row {
      display: flex;
      align-items: baseline;
      gap: 8px;
      flex-wrap: wrap;
    }

    .value {
      font-size: var(--pine-text-2xl);
      font-weight: 700;
      letter-spacing: -0.025em;
      line-height: 1.15;
      color: var(--pine-text);
      font-variant-numeric: tabular-nums;
    }

    .card.compact .value {
      font-size: 18px;
    }

    .meta {
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
    }

    .sub {
      font-size: var(--pine-text-sm);
      color: var(--pine-text-muted);
      line-height: 1.4;
    }

    .compact-body {
      min-width: 0;
      display: flex;
      flex-direction: column;
      gap: 2px;
    }
  `;

  override render() {
    if (this.compact) {
      return html`
        <div class="card compact ${this.accent ? 'accent' : ''} ${this.interactive ? 'interactive' : ''}">
          ${this.icon ? html`<span class="tile tone-${this.tone}">${pineIcon(this.icon, 15)}</span>` : null}
          <div class="compact-body">
            <div class="label">${this.label}</div>
            <div class="val-row">
              <span class="value">${this.value}</span>
              ${this.meta ? html`<span class="meta">${this.meta}</span>` : null}
            </div>
          </div>
          <slot name="extra"></slot>
        </div>
      `;
    }

    return html`
      <div class="card ${this.accent ? 'accent' : ''} ${this.interactive ? 'interactive' : ''}">
        <div class="head">
          <div class="label-wrap">
            ${this.icon ? html`<span class="tile tone-${this.tone}">${pineIcon(this.icon, 14)}</span>` : null}
            <span class="label">${this.label}</span>
          </div>
          <slot name="extra"></slot>
        </div>
        <div class="val-row">
          <span class="value">${this.value}</span>
          ${this.meta ? html`<span class="meta">${this.meta}</span>` : null}
          <slot name="meta"></slot>
        </div>
        ${this.sub ? html`<div class="sub">${this.sub}</div>` : null}
        <slot></slot>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-stat-card': PineStatCard;
  }
}
