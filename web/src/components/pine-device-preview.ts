import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { pineButtonStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';

/**
 * 1:1 对齐 requirement-review.html 的浏览器预览框：
 * macOS 交通灯顶栏、点阵画布、桌面/平板/拟真手机边框三端切换、刷新与新窗口打开。
 */
@customElement('pine-device-preview')
export class PineDevicePreview extends LitElement {
  @property({ type: String }) url = '';
  @property({ type: String }) title = '沙箱预览环境';
  @property({ type: String }) envBadge = '预览环境';
  /** 是否开启“指哪改哪”可视化元素点选标注模式 */
  @property({ type: Boolean }) inspectMode = false;
  /** 是否在工具栏展示免登录分享按钮 */
  @property({ type: Boolean }) showShare = false;
  /** 是否开启全宽沉浸式大视口模式（用于真实验收台） */
  @property({ type: Boolean, reflect: true }) immersive = false;

  @state() private viewport: 'desktop' | 'tablet' | 'mobile' = 'desktop';
  @state() private refreshNonce = 0;

  static override styles = [
    pineButtonStyles,
    css`
      .preview-wrap {
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: 12px;
        box-shadow: var(--pine-shadow-card);
        overflow: hidden;
      }

      .toolbar {
        display: flex;
        align-items: center;
        gap: 10px;
        padding: 8px 12px;
        background: var(--pine-surface-subtle);
        border-bottom: 1px solid var(--pine-border-subtle);
        flex-wrap: wrap;
      }

      .lights {
        display: flex;
        gap: 6px;
        padding-left: 4px;
      }
      .light {
        width: 11px;
        height: 11px;
        border-radius: 9999px;
      }
      .light-red {
        background: var(--pine-traffic-red);
      }
      .light-yellow {
        background: var(--pine-traffic-yellow);
      }
      .light-green {
        background: var(--pine-traffic-green);
      }

      .url-bar {
        flex: 1;
        min-width: 180px;
        height: 32px;
        display: flex;
        align-items: center;
        gap: 8px;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: 8px;
        padding: 0 10px;
        font-family: var(--pine-font-mono);
        font-size: 12px;
        color: var(--pine-text-secondary);
        box-shadow: var(--pine-shadow-xs);
        overflow: hidden;
      }

      .env-pill {
        margin-left: auto;
        background: var(--pine-warning-soft);
        color: var(--pine-warning);
        border: 1px solid var(--pine-warning-border);
        font-family: var(--pine-font-sans);
        font-size: 11px;
        padding: 2px 6px;
        border-radius: 4px;
        white-space: nowrap;
      }

      .stage {
        background: radial-gradient(var(--pine-border-strong) 1px, transparent 1px) 0 0 / 16px 16px, var(--pine-surface-muted);
        padding: 24px 18px;
        display: flex;
        justify-content: center;
        min-height: 440px;
      }

      :host([immersive]) .stage {
        padding: 16px;
        min-height: 580px;
      }

      .frame-desktop {
        width: 100%;
        height: 460px;
        background: var(--pine-device-surface);
        border: 1px solid var(--pine-border-strong);
        border-radius: 10px;
        box-shadow: var(--pine-shadow-md);
        overflow: hidden;
      }

      :host([immersive]) .frame-desktop {
        height: clamp(560px, calc(100vh - 280px), 840px);
      }

      .frame-tablet {
        width: 768px;
        max-width: 100%;
        height: 480px;
        background: var(--pine-device-surface);
        border: 8px solid var(--pine-device-frame);
        border-radius: 24px;
        box-shadow: var(--pine-device-shadow);
        overflow: hidden;
      }

      :host([immersive]) .frame-tablet {
        height: clamp(560px, calc(100vh - 280px), 800px);
      }

      .frame-mobile {
        width: 340px;
        max-width: 100%;
        height: 540px;
        background: var(--pine-device-surface);
        border: 10px solid var(--pine-device-frame);
        border-radius: 38px;
        box-shadow: var(--pine-device-shadow-lg);
        overflow: hidden;
        display: flex;
        flex-direction: column;
      }

      :host([immersive]) .frame-mobile {
        height: 640px;
      }

      .notch-bar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        padding: 10px 22px 6px;
        font-size: 11px;
        font-weight: 600;
        color: var(--pine-device-frame);
      }

      .notch {
        width: 76px;
        height: 18px;
        border-radius: 9999px;
        background: var(--pine-device-frame);
      }

      iframe {
        width: 100%;
        flex: 1;
        height: 100%;
        border: none;
        display: block;
      }

      .empty {
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        height: 100%;
        color: var(--pine-text-muted);
        gap: 8px;
        padding: 24px;
        text-align: center;
      }
    `,
  ];

  private sanitizePreviewUrl(raw: string): string {
    const trimmed = (raw ?? '').trim();
    if (!trimmed) return '';
    const lower = trimmed.toLowerCase();
    if (
      lower.startsWith('/preview/') ||
      lower.startsWith('/apps/') ||
      lower.startsWith('/share/') ||
      lower.startsWith('http://') ||
      lower.startsWith('https://')
    ) {
      return trimmed;
    }
    return '';
  }

  /** 判断目标预览地址是否与当前控制台跨源；仅跨源页面允许在 iframe 中保留自身 origin 与设备权限。 */
  private isCrossOriginUrl(target: string): boolean {
    if (!target || typeof window === 'undefined' || !window.location?.origin) return false;
    try {
      return new URL(target, window.location.origin).origin !== window.location.origin;
    } catch {
      return false;
    }
  }

  override render() {
    const safeUrl = this.sanitizePreviewUrl(this.url);
    const sep = safeUrl.includes('?') ? '&' : '?';
    const inspectQuery = this.inspectMode ? '&pine_inspect=1' : '';
    const iframeSrc = safeUrl ? `${safeUrl}${sep}_r=${this.refreshNonce}${inspectQuery}` : '';
    const crossOrigin = this.isCrossOriginUrl(iframeSrc);

    const frameClass =
      this.viewport === 'mobile'
        ? 'frame-mobile'
        : this.viewport === 'tablet'
          ? 'frame-tablet'
          : 'frame-desktop';

    return html`
      <div class="preview-wrap">
        <div class="toolbar">
          <span class="lights" aria-hidden="true">
            <span class="light light-red"></span>
            <span class="light light-yellow"></span>
            <span class="light light-green"></span>
          </span>

          <button
            class="btn btn-ghost btn-sm"
            style="width:28px;padding:0;"
            @click=${() => {
              this.refreshNonce += 1;
            }}
            ?disabled=${!this.url}
            title="刷新预览"
          >
            ${pineIcon('refresh', 14)}
          </button>

          <div class="url-bar">
            ${pineIcon('lock', 12)}
            <span style="overflow:hidden;text-overflow:ellipsis;white-space:nowrap;">
              ${this.url || '预览环境等待生成'}
            </span>
            <span class="env-pill">${this.envBadge}</span>
            ${iframeSrc && !crossOrigin
              ? html`<span
                  class="env-pill"
                  title="当前为同源安全沙箱预览，麦克风、摄像头与本地存储等能力受限，请点击右侧新窗口打开"
                  >受限沙箱</span
                >`
              : null}
          </div>

          <div class="seg">
            <button
              class=${this.viewport === 'desktop' ? 'on' : ''}
              @click=${() => {
                this.viewport = 'desktop';
              }}
              title="桌面端"
            >
              ${pineIcon('desktop', 14)}
            </button>
            <button
              class=${this.viewport === 'tablet' ? 'on' : ''}
              @click=${() => {
                this.viewport = 'tablet';
              }}
              title="平板端"
            >
              ${pineIcon('tablet', 14)}
            </button>
            <button
              class=${this.viewport === 'mobile' ? 'on' : ''}
              @click=${() => {
                this.viewport = 'mobile';
              }}
              title="移动端"
            >
              ${pineIcon('mobile', 14)}
            </button>
          </div>

          ${this.url
            ? html`
                <button
                  type="button"
                  class="btn btn-sm ${this.inspectMode ? 'btn-primary' : 'btn-outline'}"
                  @click=${() => {
                    this.inspectMode = !this.inspectMode;
                    this.dispatchEvent(
                      new CustomEvent('toggle-inspect', {
                        detail: { active: this.inspectMode },
                        bubbles: true,
                        composed: true,
                      })
                    );
                  }}
                  title="开启后可直接点击页面任意元素提修改意见"
                >
                  ${pineIcon('sparkles', 13)} ${this.inspectMode ? '点选中（点击元素标注）' : '指哪改哪'}
                </button>
              `
            : null}

          ${this.showShare && this.url
            ? html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  @click=${() =>
                    this.dispatchEvent(new CustomEvent('share-preview', { bubbles: true, composed: true }))}
                  title="生成免登录外部预览链接发给客户或同事"
                >
                  ${pineIcon('external', 13)} 分享预览
                </button>
              `
            : null}

          ${safeUrl
            ? html`
                <a class="btn btn-ghost btn-sm" style="width:28px;padding:0;" href=${safeUrl} target="_blank" rel="noopener noreferrer" title="新窗口打开">
                  ${pineIcon('external', 14)}
                </a>
              `
            : null}
        </div>
        <div class="stage">
          <div class=${frameClass}>
            ${this.viewport === 'mobile'
              ? html`<div class="notch-bar"><span>9:41</span><span class="notch"></span><span>5G</span></div>`
              : null}
            ${iframeSrc
              ? crossOrigin
                ? html`<iframe
                    src=${iframeSrc}
                    title=${this.title}
                    sandbox="allow-scripts allow-forms allow-popups allow-downloads allow-modals allow-same-origin"
                    allow="microphone; camera; clipboard-read; clipboard-write; autoplay; fullscreen"
                  ></iframe>`
                : html`<iframe
                    src=${iframeSrc}
                    title=${this.title}
                    sandbox="allow-scripts allow-forms allow-popups allow-downloads allow-modals"
                  ></iframe>`
              : html`
                  <div class="empty">
                    ${pineIcon('eye', 28)}
                    <div style="font-weight:600;color:var(--pine-text);">暂无可交互的预览地址</div>
                  </div>
                `}
          </div>
        </div>
      </div>
    `;
  }
}
