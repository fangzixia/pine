import { LitElement, css, html } from 'lit';
import { customElement, property } from 'lit/decorators.js';
import type { FileChange } from '../api/client';

/**
 * 代码变更 Diff 对比查看器组件：展示变更文件列表、高风险核心路径警告及统一 Patch Diff。
 */
@customElement('pine-diff-viewer')
export class PineDiffViewer extends LitElement {
  @property({ type: Array }) changes: FileChange[] = [];
  @property({ type: String }) diffText = '';
  @property({ type: String }) branch = '';

  static override styles = css`
    .diff-box {
      background: var(--pine-surface);
      border: 1px solid var(--pine-border);
      border-radius: var(--pine-radius-lg);
      overflow: hidden;
      margin-bottom: 14px;
    }

    .diff-head {
      padding: 10px 14px;
      background: var(--pine-surface-subtle);
      border-bottom: 1px solid var(--pine-border);
      display: flex;
      align-items: center;
      justify-content: space-between;
      font-size: 12.5px;
      font-weight: 600;
      gap: 10px;
    }

    .core-warn {
      padding: 10px 14px;
      background: var(--pine-warning-soft);
      border: 1px solid var(--pine-warning-border);
      color: var(--pine-warning);
      border-radius: var(--pine-radius-md);
      font-size: 12.5px;
      font-weight: 500;
      margin-bottom: 14px;
    }

    .diff-body {
      font-family: var(--pine-font-mono);
      font-size: 12px;
      line-height: 1.55;
      overflow-x: auto;
      max-height: 360px;
      overflow-y: auto;
    }

    .line {
      padding: 1px 14px;
      white-space: pre;
    }

    .line-add {
      background: var(--pine-success-soft);
      color: var(--pine-success);
    }

    .line-del {
      background: var(--pine-danger-soft);
      color: var(--pine-danger);
    }

    .line-hunk {
      background: var(--pine-primary-soft);
      color: var(--pine-primary);
      font-weight: 600;
    }

    .line-file {
      background: var(--pine-surface-muted);
      color: var(--pine-text);
      font-weight: 600;
      padding-top: 6px;
      padding-bottom: 6px;
    }
  `;

  private renderPatchLines(patch: string) {
    return patch.split('\n').map((line) => {
      let cls = 'line';
      if (line.startsWith('diff --git') || line.startsWith('+++') || line.startsWith('---')) {
        cls += ' line-file';
      } else if (line.startsWith('@@')) {
        cls += ' line-hunk';
      } else if (line.startsWith('+')) {
        cls += ' line-add';
      } else if (line.startsWith('-')) {
        cls += ' line-del';
      }
      return html`<div class=${cls}>${line || ' '}</div>`;
    });
  }

  override render() {
    const coreHits = this.changes.filter((c) => c.is_core_path);
    if (this.changes.length === 0) {
      return html`
        <div class="diff-box">
          <div class="diff-head">
            <span>代码变更 Diff</span>
            ${this.branch ? html`<span class="mono" style="color:var(--pine-text-muted);font-weight:400;">${this.branch}</span>` : null}
          </div>
          <div style="padding:28px;text-align:center;color:var(--pine-text-muted);font-size:13px;">
            ${this.diffText ? this.renderPatchLines(this.diffText) : '本轮尚无已记录的代码文件变更'}
          </div>
        </div>
      `;
    }

    return html`
      ${coreHits.length > 0
        ? html`
            <div class="core-warn">
              ⚠️ 高风险路径提醒：本轮修改涉及核心保护目录（${coreHits.map((c) => c.path).join('、')}），请重点评审后再通过验收。
            </div>
          `
        : null}
      ${this.changes.map(
        (fc) => html`
          <div class="diff-box">
            <div class="diff-head">
              <span class="mono">${fc.path}</span>
              <span class="mono" style="font-size:12px;">
                <span style="color:var(--pine-success);">+${fc.additions}</span>
                <span style="color:var(--pine-danger);margin-left:6px;">-${fc.deletions}</span>
                <span style="color:var(--pine-text-muted);margin-left:8px;">[${fc.change_type}]</span>
              </span>
            </div>
            <div class="diff-body">${this.renderPatchLines(fc.patch)}</div>
          </div>
        `
      )}
    `;
  }
}
