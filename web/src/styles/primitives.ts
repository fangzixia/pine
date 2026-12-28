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
    align-items: center;
    justify-content: space-between;
    gap: 16px;
    padding-bottom: 14px;
    border-bottom: 1px solid var(--mx-border);
    margin-bottom: 18px;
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

  /* 顶部纯净氛围柔光（无网格、无点阵） */
  .hero-bg {
    position: absolute;
    inset: 0 0 auto 0;
    height: 240px;
    pointer-events: none;
    z-index: 0;
    background:
      radial-gradient(52% 115% at 10% 0%, var(--mx-hero-glow-1), transparent 62%),
      radial-gradient(42% 95% at 86% 0%, var(--mx-hero-glow-2), transparent 58%),
      radial-gradient(36% 85% at 52% 0%, var(--mx-hero-glow-3), transparent 56%);
  }

  /* 流光进度条 */
  .prog-track {
    width: 96px;
    height: 6px;
    border-radius: 999px;
    background: var(--mx-surface-muted);
    overflow: hidden;
    display: inline-block;
    vertical-align: middle;
    position: relative;
  }

  .prog-fill {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: linear-gradient(90deg, var(--mx-primary-bright), var(--mx-ai-vivid));
    position: relative;
    overflow: hidden;
  }

  .prog-fill::after {
    content: '';
    position: absolute;
    inset: 0;
    width: 45%;
    background: linear-gradient(90deg, transparent, rgba(255, 255, 255, 0.42), transparent);
    animation: mxProgShimmer 1.8s ease-in-out infinite;
  }

  @keyframes mxProgShimmer {
    0% {
      transform: translateX(-100%);
    }
    100% {
      transform: translateX(220%);
    }
  }

  /* AI 运行中流光旋转描边（深海蓝 → 松青 → 暖金） */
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
      var(--mx-primary-border) 0%,
      var(--mx-primary) 12%,
      var(--mx-ai) 22%,
      var(--mx-gold) 30%,
      var(--mx-primary-border) 38%,
      var(--mx-primary-border) 100%
    );
    -webkit-mask: linear-gradient(black 0 0) content-box, linear-gradient(black 0 0);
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

  /* 单行实时动态消息容器：固定单行截断不撑开卡片高度，且独立光标不被 overflow 裁切 */
  .live-msg-line {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    max-width: 100%;
    min-width: 0;
    line-height: 1.45;
  }

  .live-msg-text {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .live-caret {
    display: inline-block;
    flex-shrink: 0;
    width: 6px;
    height: 12px;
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
    transition: transform 180ms cubic-bezier(0.2, 0.8, 0.2, 1), box-shadow 180ms ease-out, border-color 180ms ease-out;
  }

  .card-hover:hover {
    transform: translateY(-2px);
    box-shadow: var(--mx-shadow-hover);
    border-color: var(--mx-primary-border);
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
    background: var(--mx-primary-soft);
    color: var(--mx-primary);
    border-color: var(--mx-primary-border);
  }

  .tile-violet {
    background: var(--mx-ai-soft);
    color: var(--mx-ai);
    border-color: var(--mx-ai-border);
  }

  .tile-amber {
    background: var(--mx-warning-soft);
    color: var(--mx-warning);
    border-color: var(--mx-warning-border);
  }

  .tile-emerald {
    background: var(--mx-success-soft);
    color: var(--mx-success);
    border-color: var(--mx-success-border);
  }

  .tile-sky {
    background: var(--mx-info-soft);
    color: var(--mx-info);
    border-color: var(--mx-info-border);
  }

  .tile-rose {
    background: var(--mx-danger-soft);
    color: var(--mx-danger);
    border-color: var(--mx-danger-border);
  }

  .tile-zinc,
  .tile-slate {
    background: var(--mx-surface-muted);
    color: var(--mx-text-secondary);
    border-color: var(--mx-border);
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
    box-shadow: var(--mx-shadow-control);
    flex-shrink: 0;
  }

  /* 可选卡片（2px 边框 + 品牌柔光） */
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
    border-color: var(--mx-primary-border);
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
    color: var(--mx-on-primary);
    display: grid;
    place-items: center;
  }

  /* 项目渐变头像 */
  .avatar {
    display: grid;
    place-items: center;
    color: var(--mx-on-primary);
    font-weight: 600;
    flex-shrink: 0;
    box-shadow: var(--mx-shadow-avatar);
  }

  .av-indigo {
    background: linear-gradient(135deg, var(--mx-primary), var(--mx-primary-solid-hover));
  }
  .av-emerald {
    background: linear-gradient(135deg, var(--mx-success), var(--mx-ai));
  }
  .av-amber {
    background: linear-gradient(135deg, var(--mx-gold), var(--mx-warning));
  }
  .av-zinc {
    background: linear-gradient(135deg, var(--mx-text-secondary), var(--mx-text));
  }
  .av-sky {
    background: linear-gradient(135deg, var(--mx-info), var(--mx-primary));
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
    color: var(--mx-on-primary);
    background: var(--mx-primary-solid);
    border-color: var(--mx-primary-solid);
    box-shadow: var(--mx-shadow-btn-primary);
  }

  .btn-primary:hover:not(:disabled) {
    background: var(--mx-primary-solid-hover);
    border-color: var(--mx-primary-solid-hover);
  }

  .btn-ai {
    color: var(--mx-on-primary);
    background: linear-gradient(135deg, var(--mx-primary-solid), var(--mx-ai));
    box-shadow: var(--mx-shadow-btn-ai);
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
    box-shadow: var(--mx-shadow-seg-active);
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

  .tab.on,
  .tab.active {
    color: var(--mx-primary);
    font-weight: 600;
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
  .st-neutral,
  .st-muted {
    background: var(--mx-surface-muted);
    color: var(--mx-text-secondary);
    border-color: var(--mx-border);
  }

  .badge-developing,
  .badge-ai,
  .st-ai {
    background: var(--mx-ai-soft);
    color: var(--mx-ai);
    border-color: var(--mx-ai-border);
  }

  .st-gold {
    background: var(--mx-gold-soft);
    color: var(--mx-gold);
    border-color: var(--mx-gold-border);
  }

  .badge-testing,
  .badge-info,
  .st-info {
    background: var(--mx-info-soft);
    color: var(--mx-info);
    border-color: var(--mx-info-border);
  }

  .badge-reviewing,
  .badge-warning,
  .st-warn {
    background: var(--mx-warning-soft);
    color: var(--mx-warning);
    border-color: var(--mx-warning-border);
  }

  .badge-accepted {
    background: var(--mx-primary-soft);
    color: var(--mx-primary);
    border-color: var(--mx-primary-border);
  }

  .badge-deployed,
  .badge-success,
  .st-ok {
    background: var(--mx-success-soft);
    color: var(--mx-success);
    border-color: var(--mx-success-border);
  }

  .badge-failed,
  .badge-danger,
  .st-err {
    background: var(--mx-danger-soft);
    color: var(--mx-danger);
    border-color: var(--mx-danger-border);
  }

  .badge-primary {
    background: var(--mx-primary-soft);
    color: var(--mx-primary);
    border-color: var(--mx-primary-border);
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
    background: var(--mx-success-soft);
    color: var(--mx-success);
  }

  .delta-flat {
    background: var(--mx-surface-muted);
    color: var(--mx-text-secondary);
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

  .switch {
    display: inline-block;
    position: relative;
    width: 34px;
    height: 20px;
    border-radius: 9999px;
    background: var(--mx-border-strong);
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
    background: var(--mx-on-primary);
    box-shadow: var(--mx-shadow-switch);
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
    border: 1px solid var(--mx-border-strong);
    background: var(--mx-surface);
    flex-shrink: 0;
    color: var(--mx-on-primary);
    cursor: pointer;
    padding: 0;
  }

  .cb.checked {
    background: var(--mx-primary);
    border-color: var(--mx-primary);
    color: var(--mx-on-primary);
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
    border: 1px solid var(--mx-border);
    border-radius: 8px;
    font-family: var(--mx-font-sans);
    font-size: 13px;
    padding: 8px 11px;
    box-shadow: var(--mx-shadow-xs);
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
    border-color: var(--mx-primary);
    box-shadow: 0 0 0 3px var(--mx-focus-ring);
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
    background: var(--mx-table-head-bg);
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
    background: var(--mx-surface-subtle);
  }

  .code-block {
    background: var(--mx-surface-subtle);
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
    background: var(--mx-sticky-bar-bg);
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
 * 终端与 AI 执行日志暗色面板样式。
 */
export const mxLogStyles = css`
  .log {
    background: var(--mx-terminal-bg);
    color: var(--mx-terminal-text);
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
    color: var(--mx-terminal-dim);
    flex-shrink: 0;
    user-select: none;
  }
  .log-dim {
    color: var(--mx-terminal-muted);
  }
  .log-ok {
    color: var(--mx-terminal-ok);
  }
  .log-err {
    color: var(--mx-terminal-err);
  }
  .log-tool {
    color: var(--mx-terminal-tool);
  }
  .log-cmd {
    color: var(--mx-terminal-info);
  }
`;
