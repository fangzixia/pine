import { css } from 'lit';

/**
 * 共享基础样式：1:1 对齐 design/assets/base.css 排版、流光边框、光标、点阵与布局工具类。
 */
export const mxBaseStyles = css`
  *,
  *::before,
  *::after {
    box-sizing: border-box;
  }

  .mono {
    font-family: var(--mx-font-mono);
  }

  .tnum {
    font-variant-numeric: tabular-nums;
  }

  .truncate {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .line-clamp-2 {
    display: -webkit-box;
    -webkit-line-clamp: 2;
    -webkit-box-orient: vertical;
    overflow: hidden;
  }

  .muted {
    color: var(--mx-text-muted);
  }

  .secondary {
    color: var(--mx-text-secondary);
  }

  .page-header {
    display: flex;
    align-items: flex-end;
    justify-content: space-between;
    gap: 16px;
    margin-bottom: 24px;
    flex-wrap: wrap;
  }

  .page-title {
    margin: 0;
    font-size: 22px;
    font-weight: 600;
    letter-spacing: -0.025em;
    color: var(--mx-text);
    line-height: 1.25;
  }

  .page-subtitle {
    margin: 4px 0 0;
    font-size: 13.5px;
    color: var(--mx-text-muted);
  }

  .section-title {
    margin: 0;
    font-size: 14.5px;
    font-weight: 600;
    color: var(--mx-text);
    display: flex;
    align-items: center;
    gap: 8px;
  }

  .grid-2 {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 20px;
  }

  .grid-3 {
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: 20px;
  }

  .grid-4 {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 18px;
  }

  .grid-2-1 {
    display: grid;
    grid-template-columns: minmax(0, 2fr) minmax(0, 1fr);
    gap: 20px;
  }

  @media (max-width: 1120px) {
    .grid-4 {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .grid-3 {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .grid-2-1 {
      grid-template-columns: 1fr;
    }
  }

  @media (max-width: 720px) {
    .grid-4,
    .grid-3,
    .grid-2 {
      grid-template-columns: 1fr;
    }
  }

  /* AI 运行中流光旋转描边（1:1 base.css .ai-flow） */
  .ai-flow {
    position: relative;
    border-color: transparent !important;
  }

  .ai-flow::before {
    content: '';
    position: absolute;
    inset: -1px;
    padding: 1.5px;
    border-radius: inherit;
    background: conic-gradient(
      from var(--flow-angle),
      #e0e7ff 0%,
      #6366f1 12%,
      #8b5cf6 22%,
      #e0e7ff 34%,
      #e0e7ff 100%
    );
    -webkit-mask: linear-gradient(#000 0 0) content-box, linear-gradient(#000 0 0);
    -webkit-mask-composite: xor;
    mask-composite: exclude;
    animation: mxFlow 3.2s linear infinite;
    pointer-events: none;
  }

  @keyframes mxFlow {
    to {
      --flow-angle: 360deg;
    }
  }

  /* 打字机闪烁光标（1:1 base.css .caret） */
  .caret::after {
    content: '';
    display: inline-block;
    width: 6px;
    height: 12px;
    margin-left: 3px;
    vertical-align: -1px;
    background: currentColor;
    animation: mxBlink 1s steps(1) infinite;
  }

  @keyframes mxBlink {
    50% {
      opacity: 0;
    }
  }

  /* 状态脉冲点 */
  .dot {
    width: 6px;
    height: 6px;
    border-radius: 9999px;
    background: currentColor;
    position: relative;
    display: inline-block;
    flex-shrink: 0;
  }

  .dot.pulse::after {
    content: '';
    position: absolute;
    inset: -3px;
    border-radius: 9999px;
    background: currentColor;
    opacity: 0.35;
    animation: mxDotPulse 1.6s ease-out infinite;
  }

  @keyframes mxDotPulse {
    0% {
      transform: scale(0.6);
      opacity: 0.5;
    }
    100% {
      transform: scale(1.8);
      opacity: 0;
    }
  }

  /* 统一企业级布局与交互原语 */
  .stack-sm {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .stack-md {
    display: flex;
    flex-direction: column;
    gap: 14px;
  }

  .stack-lg {
    display: flex;
    flex-direction: column;
    gap: 20px;
  }

  .row-between {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }

  .row-gap {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
  }

  .tabs-bar {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
  }

  .form-actions {
    display: flex;
    align-items: center;
    justify-content: flex-end;
    gap: 10px;
    flex-wrap: wrap;
    margin-top: 16px;
  }

  .page-back {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    margin-bottom: 10px;
  }

  .skeleton {
    border-radius: var(--mx-radius-md);
    background: linear-gradient(
      90deg,
      var(--mx-surface-muted) 25%,
      var(--mx-border-subtle) 50%,
      var(--mx-surface-muted) 75%
    );
    background-size: 200% 100%;
    animation: mxShimmer 1.4s ease-in-out infinite;
  }

  @keyframes mxShimmer {
    0% {
      background-position: 200% 0;
    }
    100% {
      background-position: -200% 0;
    }
  }
`;

/**
 * 卡片、彩色图标底块（.tile）、中性品牌底块（.brand-tile）与项目渐变头像（.avatar）。
 */
export const mxCardStyles = css`
  .card {
    position: relative;
    background: var(--mx-surface);
    border: 1px solid var(--mx-border);
    border-radius: var(--mx-radius-lg);
    box-shadow: var(--mx-shadow-card);
  }

  .card-hover {
    cursor: pointer;
    transition: transform 200ms ease-out, box-shadow 200ms ease-out, border-color 200ms ease-out;
  }

  .card-hover:hover {
    transform: translateY(-2px);
    box-shadow: var(--mx-shadow-hover);
    border-color: #c7d2fe;
  }

  .card-pad {
    padding: 20px;
  }

  .section-head,
  .card-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    padding: 14px 20px;
    border-bottom: 1px solid var(--mx-border-subtle);
  }

  .card-pad > .section-head {
    padding: 0 0 12px;
    margin-bottom: 16px;
  }

  .section-head h2,
  .card-header h2 {
    margin: 0;
    font-size: 15px;
    font-weight: 600;
    color: var(--mx-text);
    line-height: 1.35;
  }

  .card-body {
    padding: 20px;
  }

  /* 彩色图标底块 36x36 / 28x28 */
  .tile {
    display: grid;
    place-items: center;
    width: 36px;
    height: 36px;
    border-radius: 10px;
    border: 1px solid var(--mx-border);
    flex-shrink: 0;
  }

  .tile-sm {
    width: 28px;
    height: 28px;
    border-radius: 8px;
  }

  .tile-lg {
    width: 44px;
    height: 44px;
    border-radius: 12px;
  }

  .tile-indigo {
    background: linear-gradient(180deg, #eef2ff, #e0e7ff);
    color: #4f46e5;
    border-color: #c7d2fe;
  }

  .tile-violet {
    background: linear-gradient(180deg, #f5f3ff, #ede9fe);
    color: #7c3aed;
    border-color: #ddd6fe;
  }

  .tile-amber {
    background: linear-gradient(180deg, #fffbeb, #fef3c7);
    color: #d97706;
    border-color: #fde68a;
  }

  .tile-emerald {
    background: linear-gradient(180deg, #ecfdf5, #d1fae5);
    color: #059669;
    border-color: #a7f3d0;
  }

  .tile-sky {
    background: linear-gradient(180deg, #f0f9ff, #e0f2fe);
    color: #0284c7;
    border-color: #bae6fd;
  }

  .tile-rose {
    background: linear-gradient(180deg, #fff1f2, #ffe4e6);
    color: #e11d48;
    border-color: #fecdd3;
  }

  .tile-zinc,
  .tile-slate {
    background: linear-gradient(180deg, #fafafa, #f4f4f5);
    color: #52525b;
    border-color: #e4e4e7;
  }

  /* 中性品牌图标底块 40x40 */
  .brand-tile {
    display: grid;
    place-items: center;
    width: 40px;
    height: 40px;
    border-radius: 10px;
    border: 1px solid var(--mx-border);
    background: linear-gradient(180deg, var(--mx-surface), var(--mx-bg));
    box-shadow: 0 1px 2px rgba(16, 24, 40, 0.05);
    flex-shrink: 0;
  }

  /* 可选卡片（2px 边框 + #eef2ff 光晕） */
  .select-card {
    position: relative;
    background: var(--mx-surface);
    border: 1px solid var(--mx-border);
    border-radius: 12px;
    padding: 16px;
    cursor: pointer;
    transition: border-color 150ms ease, box-shadow 150ms ease, transform 150ms ease;
  }

  .select-card:hover {
    border-color: #c7d2fe;
    transform: translateY(-1px);
  }

  .select-card.selected {
    border: 2px solid var(--mx-primary);
    box-shadow: 0 0 0 4px var(--mx-primary-soft);
  }

  .select-card .check-mark {
    position: absolute;
    right: 12px;
    top: 12px;
    width: 20px;
    height: 20px;
    border-radius: 9999px;
    background: var(--mx-primary);
    color: #ffffff;
    display: grid;
    place-items: center;
  }

  /* 项目渐变头像 */
  .avatar {
    display: grid;
    place-items: center;
    color: #ffffff;
    font-weight: 600;
    flex-shrink: 0;
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.25), 0 1px 2px rgba(16, 24, 40, 0.12);
  }

  .av-indigo {
    background: linear-gradient(135deg, #818cf8, #4f46e5);
  }
  .av-emerald {
    background: linear-gradient(135deg, #34d399, #059669);
  }
  .av-amber {
    background: linear-gradient(135deg, #fbbf24, #ea580c);
  }
  .av-zinc {
    background: linear-gradient(135deg, #52525b, #18181b);
  }
  .av-sky {
    background: linear-gradient(135deg, #38bdf8, #2563eb);
  }
`;

/**
 * 按钮、分段控件（.seg）与下划线标签页（.tabs / .tab）样式。
 */
export const mxButtonStyles = css`
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    height: 34px;
    padding: 0 14px;
    font-family: var(--mx-font-sans);
    font-size: 13px;
    font-weight: 500;
    border-radius: 8px;
    border: 1px solid transparent;
    cursor: pointer;
    transition: background 150ms ease-out, box-shadow 150ms ease-out, border-color 150ms ease-out;
    white-space: nowrap;
    text-decoration: none;
  }

  .btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .btn-sm {
    height: 30px;
    padding: 0 10px;
    font-size: 12px;
  }

  .btn-lg {
    height: 40px;
    padding: 0 18px;
    font-size: 14px;
  }

  .btn-primary {
    color: #ffffff;
    background: linear-gradient(180deg, #6366f1, #4f46e5);
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.2), 0 0 0 1px #4338ca,
      0 2px 6px -1px rgba(79, 70, 229, 0.45);
  }

  .btn-primary:hover:not(:disabled) {
    background: linear-gradient(180deg, #5b5ff0, #4338ca);
  }

  .btn-ai {
    color: #ffffff;
    background: linear-gradient(135deg, #7c3aed, #4f46e5);
    box-shadow: inset 0 1px 0 rgba(255, 255, 255, 0.2), 0 2px 8px rgba(124, 58, 237, 0.32);
  }

  .btn-ai:hover:not(:disabled) {
    filter: brightness(1.06);
  }

  .btn-outline,
  .btn-secondary {
    background: var(--mx-surface);
    color: var(--mx-text);
    border-color: var(--mx-border-strong);
    box-shadow: var(--mx-shadow-xs);
  }

  .btn-outline:hover:not(:disabled),
  .btn-secondary:hover:not(:disabled) {
    background: var(--mx-surface-subtle);
    border-color: var(--mx-primary-border);
  }

  .btn-ghost {
    background: transparent;
    color: var(--mx-text-secondary);
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--mx-surface-muted);
    color: var(--mx-text);
  }

  .btn-danger {
    background: var(--mx-surface);
    color: var(--mx-danger);
    border-color: var(--mx-danger-border);
    box-shadow: var(--mx-shadow-xs);
  }

  .btn-danger:hover:not(:disabled) {
    background: var(--mx-danger-soft);
    border-color: var(--mx-danger);
  }

  /* 分段控件 .seg / .seg-tabs */
  .seg,
  .seg-tabs {
    display: inline-flex;
    align-items: center;
    padding: 3px;
    border-radius: 8px;
    background: var(--mx-surface-muted);
    border: 1px solid var(--mx-border-subtle);
    gap: 2px;
    flex-wrap: wrap;
  }

  .seg > button,
  .seg-tab {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 28px;
    padding: 0 12px;
    border: none;
    border-radius: 6px;
    background: transparent;
    font-family: var(--mx-font-sans);
    font-size: 12.5px;
    font-weight: 500;
    color: var(--mx-text-muted);
    cursor: pointer;
    transition: all 120ms ease;
    white-space: nowrap;
  }

  .seg > button:hover,
  .seg-tab:hover {
    color: var(--mx-text);
  }

  .seg > button.on,
  .seg > button.active,
  .seg-tab.active {
    background: var(--mx-surface);
    color: var(--mx-text);
    box-shadow: 0 1px 2px rgba(16, 24, 40, 0.08), 0 0 0 1px var(--mx-border);
  }

  /* 下划线标签页 .tabs */
  .tabs {
    display: flex;
    gap: 24px;
    border-bottom: 1px solid var(--mx-border);
  }

  .tab {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 42px;
    margin-bottom: -1px;
    border: none;
    border-bottom: 2px solid transparent;
    background: transparent;
    color: var(--mx-text-muted);
    font-family: var(--mx-font-sans);
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    padding: 0;
  }

  .tab:hover {
    color: var(--mx-text);
  }

  .tab.on {
    color: var(--mx-text);
    border-color: var(--mx-primary);
  }

  .tab .count {
    border-radius: 9999px;
    background: var(--mx-surface-muted);
    padding: 1px 7px;
    font-size: 11px;
    color: var(--mx-text-muted);
  }
`;

/**
 * 徽章、环比 .delta、优先级 .tag、开关 .switch 与复选框 .cb 样式。
 */
export const mxBadgeStyles = css`
  .badge {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    height: 22px;
    padding: 0 8px;
    border-radius: 9999px;
    border: 1px solid transparent;
    font-size: 12px;
    font-weight: 500;
    line-height: 1;
    white-space: nowrap;
  }

  .badge-draft,
  .badge-neutral,
  .st-muted {
    background: #f4f4f5;
    color: #52525b;
    border-color: #e4e4e7;
  }

  .badge-developing,
  .badge-ai,
  .st-ai {
    background: #f5f3ff;
    color: #6d28d9;
    border-color: #ddd6fe;
  }

  .badge-testing,
  .badge-info,
  .st-info {
    background: #eff6ff;
    color: #1d4ed8;
    border-color: #bfdbfe;
  }

  .badge-reviewing,
  .badge-warning,
  .st-warn {
    background: #fffbeb;
    color: #b45309;
    border-color: #fde68a;
  }

  .badge-accepted {
    background: #f0fdfa;
    color: #0f766e;
    border-color: #99f6e4;
  }

  .badge-deployed,
  .badge-success,
  .st-ok {
    background: #ecfdf5;
    color: #047857;
    border-color: #a7f3d0;
  }

  .badge-failed,
  .badge-danger,
  .st-err {
    background: #fef2f2;
    color: #b91c1c;
    border-color: #fecaca;
  }

  .badge-primary {
    background: #eef2ff;
    color: #4f46e5;
    border-color: #c7d2fe;
  }

  .delta {
    display: inline-flex;
    align-items: center;
    gap: 2px;
    height: 20px;
    padding: 0 6px;
    border-radius: 9999px;
    font-size: 11px;
    font-weight: 600;
  }

  .delta-up {
    background: #ecfdf5;
    color: #047857;
  }

  .delta-flat {
    background: #f4f4f5;
    color: #52525b;
  }

  .tag {
    display: inline-flex;
    align-items: center;
    height: 20px;
    padding: 0 7px;
    border-radius: 6px;
    background: var(--mx-surface-muted);
    color: var(--mx-text-secondary);
    font-size: 12px;
    font-weight: 500;
    white-space: nowrap;
  }

  .tag-p0 {
    background: #fef2f2;
    color: #b91c1c;
  }

  .tag-p1 {
    background: #fffbeb;
    color: #b45309;
  }

  .tag-p2 {
    background: #f4f4f5;
    color: #52525b;
  }

  .switch {
    display: inline-block;
    position: relative;
    width: 34px;
    height: 20px;
    border-radius: 9999px;
    background: #e4e4e7;
    flex-shrink: 0;
    cursor: pointer;
    border: none;
    padding: 0;
    transition: background 150ms;
  }

  .switch::after {
    content: '';
    position: absolute;
    top: 2px;
    left: 2px;
    width: 16px;
    height: 16px;
    border-radius: 9999px;
    background: #ffffff;
    box-shadow: 0 1px 2px rgba(0, 0, 0, 0.2);
    transition: transform 150ms;
  }

  .switch.on {
    background: var(--mx-primary);
  }

  .switch.on::after {
    transform: translateX(14px);
  }

  .cb {
    display: grid;
    place-items: center;
    width: 16px;
    height: 16px;
    border-radius: 4px;
    border: 1px solid #d4d4d8;
    background: var(--mx-surface);
    flex-shrink: 0;
    color: #ffffff;
    cursor: pointer;
    padding: 0;
  }

  .cb.checked {
    background: var(--mx-primary);
    border-color: var(--mx-primary);
    color: #ffffff;
    font-size: 11px;
    font-weight: 700;
  }
`;

/**
 * 表单控件、表格与底部吸顶保存栏样式。
 */
export const mxFormStyles = css`
  .field {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin-bottom: 16px;
  }

  .field-label,
  .label {
    font-size: 13px;
    font-weight: 500;
    color: var(--mx-text);
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .hint {
    margin: 4px 0 0;
    font-size: 12px;
    color: var(--mx-text-muted);
  }

  .input,
  .select,
  .textarea {
    width: 100%;
    background: var(--mx-surface);
    color: var(--mx-text);
    border: 1px solid #e4e4e7;
    border-radius: 8px;
    font-family: var(--mx-font-sans);
    font-size: 13px;
    padding: 8px 11px;
    box-shadow: 0 1px 2px rgba(16, 24, 40, 0.04);
    transition: border-color 150ms ease-out, box-shadow 150ms ease-out;
  }

  .input,
  .select {
    height: 36px;
  }

  .textarea {
    min-height: 88px;
    resize: vertical;
    line-height: 1.5;
  }

  .input:focus,
  .select:focus,
  .textarea:focus {
    outline: none;
    border-color: #818cf8;
    box-shadow: 0 0 0 4px #eef2ff, 0 1px 2px rgba(16, 24, 40, 0.04);
  }

  .table-wrap {
    width: 100%;
    overflow-x: auto;
  }

  table.mx-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 13.5px;
  }

  table.mx-table th {
    text-align: left;
    font-size: 12px;
    font-weight: 500;
    color: var(--mx-text-muted);
    padding: 10px 16px;
    border-bottom: 1px solid var(--mx-border-subtle);
    background: rgba(250, 250, 250, 0.7);
  }

  table.mx-table td {
    padding: 12px 16px;
    border-bottom: 1px solid var(--mx-border-subtle);
    color: var(--mx-text);
    vertical-align: middle;
  }

  table.mx-table tr:last-child td {
    border-bottom: none;
  }

  table.mx-table tbody tr:hover td {
    background: rgba(250, 250, 250, 0.7);
  }

  .code-block {
    background: #fafafb;
    border: 1px solid var(--mx-border);
    border-radius: 8px;
    font-family: var(--mx-font-mono);
    font-size: 12px;
    line-height: 20px;
    padding: 14px;
    overflow-x: auto;
  }

  .sticky-save-bar {
    position: fixed;
    bottom: 24px;
    left: calc(50% + 120px);
    transform: translateX(-50%);
    z-index: 40;
    background: rgba(255, 255, 255, 0.92);
    backdrop-filter: blur(10px);
    border: 1px solid var(--mx-border);
    box-shadow: var(--mx-shadow-lg);
    border-radius: 12px;
    padding: 8px 10px 8px 16px;
    display: flex;
    align-items: center;
    gap: 12px;
  }
`;

/**
 * 终端与 AI 执行日志暗色面板样式（1:1 对齐 design/assets/base.css .log）。
 */
export const mxLogStyles = css`
  .log {
    background: #141418;
    color: #e4e4e7;
    font-family: var(--mx-font-mono);
    font-size: 12.2px;
    line-height: 1.7;
    padding: 14px 16px;
    border-radius: var(--mx-radius-md);
    overflow-y: auto;
  }
  .log-line {
    display: flex;
    gap: 10px;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .log-ts {
    color: #71717a;
    flex-shrink: 0;
    user-select: none;
  }
  .log-dim {
    color: #a1a1aa;
  }
  .log-ok {
    color: #34d399;
  }
  .log-err {
    color: #fb7185;
  }
  .log-tool {
    color: #c4b5fd;
  }
  .log-cmd {
    color: #38bdf8;
  }
`;
