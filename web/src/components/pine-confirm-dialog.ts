import { LitElement, css, html, nothing } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import { pineBaseStyles, pineButtonStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/** 穿透 open shadowRoot 链获取真实持有焦点的元素：document.activeElement 在 Shadow DOM 下只能拿到宿主。 */
function deepActiveElement(): HTMLElement | null {
  let active: Element | null = document.activeElement;
  while (active instanceof HTMLElement && active.shadowRoot?.activeElement) {
    active = active.shadowRoot.activeElement;
  }
  return active instanceof HTMLElement ? active : null;
}

/**
 * 全局统一二次确认弹窗组件：
 * 替代浏览器原生 window.confirm，用于删除、撤销、回滚等高风险操作保护。
 */
@customElement('pine-confirm-dialog')
export class PineConfirmDialog extends LitElement {
  /** 是否打开弹窗 */
  @property({ type: Boolean }) open = false;
  /** 弹窗标题 */
  @property({ type: String }) title = '确认执行此操作？';
  /** 风险与影响范围说明 */
  @property({ type: String }) message = '';
  /** 确认按钮文案 */
  @property({ type: String }) confirmText = '确认';
  /** 取消按钮文案 */
  @property({ type: String }) cancelText = '取消';
  /** 语义级别：danger（删除/回滚）| primary（常规确认） */
  @property({ type: String }) tone: 'danger' | 'primary' = 'danger';

  static override styles = [
    pineBaseStyles,
    pineButtonStyles,
    css`
      .backdrop {
        position: fixed;
        inset: 0;
        z-index: 200;
        background: var(--pine-overlay);
        backdrop-filter: blur(2px);
        display: grid;
        place-items: center;
        padding: 20px;
        animation: pineFadeIn 120ms ease;
      }
      @keyframes pineFadeIn {
        from {
          opacity: 0;
        }
        to {
          opacity: 1;
        }
      }
      .dialog {
        width: 100%;
        max-width: 420px;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-xl);
        box-shadow: var(--pine-shadow-lg);
        padding: 22px 24px 20px;
      }
      .head {
        display: flex;
        align-items: flex-start;
        gap: 12px;
      }
      .icon-box {
        width: 38px;
        height: 38px;
        border-radius: 10px;
        display: grid;
        place-items: center;
        flex-shrink: 0;
      }
      .icon-box.danger {
        background: var(--pine-danger-soft);
        border: 1px solid var(--pine-danger-border);
        color: var(--pine-danger);
      }
      .icon-box.primary {
        background: var(--pine-primary-soft);
        border: 1px solid var(--pine-primary-border);
        color: var(--pine-primary);
      }
      .title {
        margin: 0;
        font-size: 15.5px;
        font-weight: 600;
        color: var(--pine-text);
        line-height: 1.35;
      }
      .msg {
        margin: 6px 0 0;
        font-size: 13px;
        color: var(--pine-text-secondary);
        line-height: 1.6;
      }
      .foot {
        display: flex;
        justify-content: flex-end;
        gap: 10px;
        margin-top: 20px;
      }
    `,
  ];

  /** 打开弹窗前获得焦点的元素，关闭后恢复焦点 */
  private previousFocus: HTMLElement | null = null;

  /** 上一次更新时弹窗是否处于打开状态：仅真正从打开变为关闭时才恢复焦点。 */
  private wasOpen = false;

  /** 弹窗内可聚焦的按钮列表（按 DOM 顺序）。 */
  private focusableButtons(): HTMLButtonElement[] {
    return Array.from(this.renderRoot.querySelectorAll<HTMLButtonElement>('button:not([disabled])'));
  }

  /** 仅在弹窗打开时抓取焦点：Esc 关闭并返回取消，Tab 全程锁定在弹窗内循环。 */
  private readonly onKeyDown = (e: KeyboardEvent): void => {
    if (!this.open) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      this.cancel();
      return;
    }
    if (e.key !== 'Tab') return;
    const buttons = this.focusableButtons();
    const first = buttons[0];
    const last = buttons[buttons.length - 1];
    if (!first || !last) {
      e.preventDefault();
      return;
    }
    const active = this.shadowRoot?.activeElement ?? null;
    const idx = active ? buttons.indexOf(active as HTMLButtonElement) : -1;
    // 焦点落在容器或弹窗之外：Tab 进入首位，Shift+Tab 进入末位。
    if (idx === -1) {
      e.preventDefault();
      (e.shiftKey ? last : first).focus();
      return;
    }
    // 末位正向 Tab 回绕到首位，首位反向 Shift+Tab 回绕到末位，其余交给浏览器默认顺序。
    if (!e.shiftKey && idx === buttons.length - 1) {
      e.preventDefault();
      first.focus();
    } else if (e.shiftKey && idx === 0) {
      e.preventDefault();
      last.focus();
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener('keydown', this.onKeyDown);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('keydown', this.onKeyDown);
  }

  protected override updated(changed: Map<string, unknown>): void {
    if (!changed.has('open')) return;
    if (this.open) {
      this.wasOpen = true;
      const focused = deepActiveElement();
      // 焦点在 body/documentElement 上不算有效的触发元素，避免关闭后把焦点丢回 body。
      this.previousFocus =
        focused && focused !== document.body && focused !== document.documentElement ? focused : null;
      // danger 语气默认聚焦取消按钮，避免误触删除/停止等危险主操作；常规确认保留聚焦主按钮。
      const primaryTarget =
        this.tone === 'danger'
          ? this.renderRoot.querySelector<HTMLButtonElement>('.cancel-btn')
          : this.renderRoot.querySelector<HTMLButtonElement>('.confirm-btn');
      const fallbackTarget = this.renderRoot.querySelector<HTMLElement>('.dialog');
      (primaryTarget ?? fallbackTarget)?.focus();
    } else if (this.wasOpen) {
      // 首次挂载时 Lit 也会把初始值 false 计入 changed，不能据此触发焦点恢复，
      // 否则页面一加载就会把焦点抢到 <main> 上并在键盘操作时画出整块工作区的默认焦点环。
      this.wasOpen = false;
      this.restoreFocus();
    }
  }

  /** 关闭后恢复触发元素焦点；触发元素已失效时回退到主内容区或页面首个可聚焦控件，不把焦点丢到 body。 */
  private restoreFocus(): void {
    const target = this.previousFocus;
    this.previousFocus = null;
    if (target?.isConnected) {
      target.focus({ preventScroll: true });
      if (deepActiveElement() === target) return;
    }
    const root = this.getRootNode();
    const scope = root instanceof Document || root instanceof ShadowRoot ? root : document;
    const main = scope.querySelector<HTMLElement>('main, [role="main"]');
    if (main) {
      if (!main.hasAttribute('tabindex')) main.setAttribute('tabindex', '-1');
      main.focus({ preventScroll: true });
      if (deepActiveElement() === main) return;
    }
    const focusable = scope.querySelector<HTMLElement>(
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
    );
    if (focusable && !this.contains(focusable)) {
      focusable.focus({ preventScroll: true });
      if (deepActiveElement() === focusable) return;
    }
    const host = this.parentElement;
    if (host) {
      if (!host.hasAttribute('tabindex')) host.setAttribute('tabindex', '-1');
      host.focus({ preventScroll: true });
    }
  }

  private cancel(): void {
    this.dispatchEvent(new CustomEvent('cancel', { bubbles: true, composed: true }));
  }

  private confirm(): void {
    this.dispatchEvent(new CustomEvent('confirm', { bubbles: true, composed: true }));
  }

  protected override render() {
    if (!this.open) return html``;
    const hasMessage = Boolean(this.message);
    return html`
      <div class="backdrop" @click=${this.cancel}>
        <div
          class="dialog"
          role=${this.tone === 'danger' ? 'alertdialog' : 'dialog'}
          aria-modal="true"
          aria-labelledby="pine-confirm-dialog-title"
          aria-describedby=${hasMessage ? 'pine-confirm-dialog-message' : nothing}
          tabindex="-1"
          @click=${(e: Event) => e.stopPropagation()}
        >
          <div class="head">
            <div class="icon-box ${this.tone}">
              ${pineIcon(this.tone === 'danger' ? 'warn' : 'sparkles', 18)}
            </div>
            <div style="min-width:0;flex:1;">
              <h3 class="title" id="pine-confirm-dialog-title">${this.title}</h3>
              ${hasMessage ? html`<p class="msg" id="pine-confirm-dialog-message">${this.message}</p>` : null}
            </div>
          </div>
          <div class="foot">
            <button type="button" class="btn btn-outline btn-sm cancel-btn" @click=${this.cancel}>
              ${this.cancelText}
            </button>
            <button
              type="button"
              class="btn ${this.tone === 'danger' ? 'btn-danger' : 'btn-primary'} btn-sm confirm-btn"
              @click=${this.confirm}
            >
              ${this.confirmText}
            </button>
          </div>
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-confirm-dialog': PineConfirmDialog;
  }
}
