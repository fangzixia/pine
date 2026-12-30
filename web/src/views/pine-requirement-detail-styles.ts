import { css } from 'lit';

/** 需求详情与全宽沉浸式真实验收工作台的局部样式。 */
export const pineRequirementDetailStyles = css`
  .acceptance-stage {
    display: flex;
    flex-direction: column;
    gap: 16px;
    padding-bottom: 12px;
  }
  .sticky-dock {
    position: sticky;
    bottom: 14px;
    z-index: 40;
    display: flex;
    flex-direction: column;
    gap: 10px;
  }
  .dock-drawer {
    background: var(--pine-surface);
    border: 1px solid var(--pine-border-strong);
    border-radius: var(--pine-radius-lg);
    box-shadow: var(--pine-shadow-lg);
    padding: 16px 18px;
    max-height: 52vh;
    overflow-y: auto;
  }
  .dock-bar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
    padding: 11px 16px;
    background: var(--pine-surface);
    border: 1px solid var(--pine-border-strong);
    border-radius: var(--pine-radius-lg);
    box-shadow: var(--pine-shadow-md);
  }
  .dock-group {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }
  .col-stack {
    display: flex;
    flex-direction: column;
    gap: 18px;
    min-width: 0;
  }
  .diff-split {
    display: grid;
    grid-template-columns: 230px minmax(0, 1fr);
    min-height: 280px;
  }
  .diff-files {
    border-right: 1px solid var(--pine-border);
    background: var(--pine-surface-subtle);
    overflow-y: auto;
    max-height: 400px;
  }
  .diff-file-btn {
    width: 100%;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
    padding: 9px 12px;
    border: none;
    border-bottom: 1px solid var(--pine-border-subtle);
    background: transparent;
    text-align: left;
    cursor: pointer;
    font-size: 12px;
    color: var(--pine-text);
  }
  .diff-file-btn:hover {
    background: var(--pine-surface);
  }
  .diff-file-btn.active {
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
    font-weight: 600;
  }
  .diff-code {
    overflow: auto;
    max-height: 400px;
    font-family: var(--pine-font-mono);
    font-size: 12px;
    line-height: 1.65;
    background: var(--pine-surface);
  }
  .diff-line {
    display: flex;
    padding: 0 12px;
    white-space: pre;
  }
  .diff-line.add {
    background: var(--pine-success-soft);
    color: var(--pine-success);
  }
  .diff-line.del {
    background: var(--pine-danger-soft);
    color: var(--pine-danger);
  }
  .diff-line.hunk {
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
  }
  .tech-drawer {
    border: 1px solid var(--pine-border);
    border-radius: var(--pine-radius-lg);
    background: var(--pine-surface);
    overflow: hidden;
  }
  .tech-drawer > summary {
    padding: 14px 18px;
    cursor: pointer;
    font-size: 13.5px;
    font-weight: 600;
    color: var(--pine-text-secondary);
    user-select: none;
    display: flex;
    align-items: center;
    justify-content: space-between;
  }
  .tech-drawer > summary:hover {
    background: var(--pine-surface-subtle);
  }
  .tech-drawer-body {
    padding: 0 18px 18px;
    border-top: 1px solid var(--pine-border-subtle);
    display: flex;
    flex-direction: column;
    gap: 16px;
    padding-top: 16px;
  }
  .ann-row {
    padding: 10px 12px;
    border-radius: 9px;
    border: 1px solid var(--pine-border);
    background: var(--pine-surface-subtle);
    font-size: 12.5px;
  }
  .diff-ln {
    width: 38px;
    flex-shrink: 0;
    color: var(--pine-text-faint);
    user-select: none;
  }
  .stat-box {
    padding: 12px;
    border-radius: var(--pine-radius-md);
    background: var(--pine-surface-subtle);
    border: 1px solid var(--pine-border);
  }
  .tabs {
    flex-wrap: wrap;
  }
  .snapshot-card {
    display: block;
    width: 100%;
    padding: 0;
    border: 1px solid var(--pine-border);
    border-radius: 10px;
    overflow: hidden;
    cursor: zoom-in;
    background: var(--pine-surface-subtle);
    font-family: var(--pine-font-sans);
    text-align: left;
    color: var(--pine-text);
  }
  .snapshot-card:hover {
    border-color: var(--pine-primary-border);
  }
  .snapshot-card:focus-visible {
    outline: 2px solid var(--pine-primary);
    outline-offset: 2px;
  }
  .analysis-stage-card {
    border: 1px solid var(--pine-primary-border);
    background: var(--pine-surface);
    border-radius: var(--pine-radius-lg);
    padding: 18px 20px;
    display: flex;
    flex-direction: column;
    gap: 14px;
  }
  .analysis-stage-card.warn {
    border-color: var(--pine-warning);
  }
  .analysis-stage-footer {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 8px;
    padding-top: 12px;
    border-top: 1px solid var(--pine-border-subtle);
  }
  .stop-sq {
    width: 8px;
    height: 8px;
    border-radius: 2px;
    background: currentColor;
    display: inline-block;
    flex-shrink: 0;
  }
  .failure-banner {
    border: 1px solid var(--pine-danger-border);
    background: var(--pine-danger-soft);
    border-radius: var(--pine-radius-lg);
    padding: 14px 18px;
    margin-bottom: 16px;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .failure-banner-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 10px;
    flex-wrap: wrap;
    font-size: 13.5px;
    font-weight: 600;
    color: var(--pine-danger);
  }
  .failure-banner-msg {
    font-size: 13px;
    line-height: 1.6;
    color: var(--pine-text);
    word-break: break-word;
  }
  .analysis-summary-bar {
    padding: 10px 14px;
    border-radius: 10px;
    background: var(--pine-primary-soft);
    border: 1px solid var(--pine-primary-border);
    font-size: 13px;
    line-height: 1.6;
    color: var(--pine-text);
  }
  .analysis-q-card {
    padding: 12px 14px;
    border-radius: 10px;
    border: 1px solid var(--pine-border);
    background: var(--pine-surface-subtle);
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .analysis-q-opts {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
  }
  .analysis-q-opt {
    display: inline-flex;
    align-items: center;
    padding: 6px 12px;
    border-radius: 8px;
    border: 1px solid var(--pine-border);
    background: var(--pine-surface);
    color: var(--pine-text-secondary);
    font-size: 12.5px;
    line-height: 1.45;
    text-align: left;
    cursor: pointer;
    font-family: var(--pine-font-sans);
    transition: border-color 140ms ease, background 140ms ease, color 140ms ease;
  }
  .analysis-q-opt:hover {
    border-color: var(--pine-primary-border);
    color: var(--pine-text);
  }
  .analysis-q-opt.selected {
    border-color: var(--pine-primary);
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
    font-weight: 600;
  }
  @media (max-width: 1080px) {
    .diff-split {
      grid-template-columns: 1fr;
    }
    .diff-files {
      border-right: none;
      border-bottom: 1px solid var(--pine-border);
    }
  }
  /* 窄屏验收台：底部操作条随内容流式排列，避免与页签、验收标准按钮和右下角助手重叠 */
  @media (max-width: 820px) {
    .acceptance-stage {
      gap: 12px;
    }
    .sticky-dock {
      position: static;
      margin-right: 0;
      bottom: auto;
    }
    .dock-bar {
      flex-direction: column;
      align-items: stretch;
      padding: 10px 12px;
      gap: 8px;
    }
    .dock-group {
      width: 100%;
      justify-content: flex-start;
    }
    .dock-group:last-child {
      justify-content: flex-end;
    }
    .dock-drawer {
      padding: 12px 14px;
      max-height: 48vh;
    }
    .tab {
      height: 38px;
    }
  }
`;
