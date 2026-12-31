import { css } from 'lit';

/**
 * 共享基础样式：对齐 Pine 六维 Token 的排版、网格、流光态与布局原语。
 */
export const pineBaseStyles = css`
  *,
  *::before,
  *::after {
    box-sizing: border-box;
  }

  .mono {
    font-family: var(--pine-font-mono);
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
    color: var(--pine-text-muted);
  }

  .secondary {
    color: var(--pine-text-secondary);
  }

  .page-header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: var(--pine-space-4);
    padding-bottom: 12px;
    border-bottom: 1px solid var(--pine-border);
    margin-bottom: var(--pine-space-5);
    flex-wrap: wrap;
  }

  .page-title {
    margin: 0;
    font-size: var(--pine-text-xl);
    font-weight: 600;
    letter-spacing: -0.02em;
    color: var(--pine-text);
    line-height: 1.25;
  }

  .page-subtitle {
    margin: 4px 0 0;
    font-size: var(--pine-text-sm);
    color: var(--pine-text-muted);
  }

  .section-title {
    margin: 0;
    font-size: var(--pine-text-lg);
    font-weight: 600;
    color: var(--pine-text);
    display: flex;
    align-items: center;
    gap: var(--pine-space-2);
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
      radial-gradient(52% 115% at 10% 0%, var(--pine-hero-glow-1), transparent 62%),
      radial-gradient(42% 95% at 86% 0%, var(--pine-hero-glow-2), transparent 58%),
      radial-gradient(36% 85% at 52% 0%, var(--pine-hero-glow-3), transparent 56%);
  }

  /* 流光进度条 */
  .prog-track {
    width: 96px;
    height: 6px;
    border-radius: 999px;
    background: var(--pine-surface-muted);
    overflow: hidden;
    display: inline-block;
    vertical-align: middle;
    position: relative;
  }

  .prog-fill {
    display: block;
    height: 100%;
    border-radius: 999px;
    background: linear-gradient(90deg, var(--pine-primary-bright), var(--pine-ai-vivid));
    position: relative;
    overflow: hidden;
  }

  .prog-fill::after {
    content: '';
    position: absolute;
    inset: 0;
    width: 45%;
    background: linear-gradient(90deg, transparent, rgba(255, 255, 255, 0.42), transparent);
    animation: pineProgShimmer 1.8s ease-in-out infinite;
  }

  @keyframes pineProgShimmer {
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
      var(--pine-primary-border) 0%,
      var(--pine-primary) 12%,
      var(--pine-ai) 22%,
      var(--pine-gold) 30%,
      var(--pine-primary-border) 38%,
      var(--pine-primary-border) 100%
    );
    -webkit-mask: linear-gradient(black 0 0) content-box, linear-gradient(black 0 0);
    -webkit-mask-composite: xor;
    mask-composite: exclude;
    animation: pineFlow 3.2s linear infinite;
    pointer-events: none;
  }

  @keyframes pineFlow {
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
    animation: pineBlink 1s steps(1) infinite;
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
    animation: pineBlink 1s steps(1) infinite;
  }

  @keyframes pineBlink {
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
    animation: pineDotPulse 1.6s ease-out infinite;
  }

  @keyframes pineDotPulse {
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
    border-radius: var(--pine-radius-md);
    background: linear-gradient(
      90deg,
      var(--pine-surface-muted) 25%,
      var(--pine-border-subtle) 50%,
      var(--pine-surface-muted) 75%
    );
    background-size: 200% 100%;
    animation: pineShimmer 1.4s ease-in-out infinite;
  }

  @keyframes pineShimmer {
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
export const pineCardStyles = css`
  .card {
    position: relative;
    background: var(--pine-surface);
    border: 1px solid var(--pine-border);
    border-radius: var(--pine-radius-lg);
    box-shadow: var(--pine-shadow-card);
  }

  .card-hover {
    cursor: pointer;
    transition: transform 180ms cubic-bezier(0.2, 0.8, 0.2, 1), box-shadow 180ms ease-out, border-color 180ms ease-out;
  }

  .card-hover:hover {
    transform: translateY(-2px);
    box-shadow: var(--pine-shadow-hover);
    border-color: var(--pine-primary-border);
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
    border-bottom: 1px solid var(--pine-border-subtle);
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
    color: var(--pine-text);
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
    border: 1px solid var(--pine-border);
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
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
    border-color: var(--pine-primary-border);
  }

  .tile-violet {
    background: var(--pine-ai-soft);
    color: var(--pine-ai);
    border-color: var(--pine-ai-border);
  }

  .tile-amber {
    background: var(--pine-warning-soft);
    color: var(--pine-warning);
    border-color: var(--pine-warning-border);
  }

  .tile-emerald {
    background: var(--pine-success-soft);
    color: var(--pine-success);
    border-color: var(--pine-success-border);
  }

  .tile-sky {
    background: var(--pine-info-soft);
    color: var(--pine-info);
    border-color: var(--pine-info-border);
  }

  .tile-rose {
    background: var(--pine-danger-soft);
    color: var(--pine-danger);
    border-color: var(--pine-danger-border);
  }

  .tile-zinc,
  .tile-slate {
    background: var(--pine-surface-muted);
    color: var(--pine-text-secondary);
    border-color: var(--pine-border);
  }

  /* 中性品牌图标底块 40x40 */
  .brand-tile {
    display: grid;
    place-items: center;
    width: 38px;
    height: 38px;
    border-radius: var(--pine-radius-md);
    border: 1px solid var(--pine-border);
    background: linear-gradient(180deg, var(--pine-surface), var(--pine-bg));
    box-shadow: var(--pine-shadow-control);
    flex-shrink: 0;
  }

  /* 项目渐变头像 */
  .avatar {
    display: grid;
    place-items: center;
    color: var(--pine-on-primary);
    font-weight: 600;
    flex-shrink: 0;
    box-shadow: var(--pine-shadow-avatar);
  }

  .av-indigo {
    background: linear-gradient(135deg, var(--pine-primary), var(--pine-primary-solid-hover));
  }
  .av-emerald {
    background: linear-gradient(135deg, var(--pine-success), var(--pine-ai));
  }
  .av-amber {
    background: linear-gradient(135deg, var(--pine-gold), var(--pine-warning));
  }
  .av-zinc {
    background: linear-gradient(135deg, var(--pine-text-secondary), var(--pine-text));
  }
  .av-sky {
    background: linear-gradient(135deg, var(--pine-info), var(--pine-primary));
  }
`;

/**
 * 按钮、分段控件（.seg）与下划线标签页（.tabs / .tab）样式。
 */
export const pineButtonStyles = css`
  .btn {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 6px;
    height: var(--pine-control-md);
    padding: 0 14px;
    font-family: var(--pine-font-sans);
    font-size: 13px;
    font-weight: 500;
    border-radius: var(--pine-radius-md);
    border: 1px solid transparent;
    cursor: pointer;
    transition: background var(--pine-dur-fast) var(--pine-ease), box-shadow var(--pine-dur-fast) var(--pine-ease), border-color var(--pine-dur-fast) var(--pine-ease);
    white-space: nowrap;
    text-decoration: none;
  }

  .btn:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }

  .btn-sm {
    height: var(--pine-control-sm);
    padding: 0 10px;
    font-size: var(--pine-text-sm);
  }

  .btn-lg {
    height: var(--pine-control-lg);
    padding: 0 18px;
    font-size: var(--pine-text-md);
  }

  .btn-primary {
    color: var(--pine-on-primary);
    background: var(--pine-primary-solid);
    border-color: var(--pine-primary-solid);
    box-shadow: var(--pine-shadow-btn-primary);
  }

  .btn-primary:hover:not(:disabled) {
    background: var(--pine-primary-solid-hover);
    border-color: var(--pine-primary-solid-hover);
  }

  .btn-ai {
    color: var(--pine-on-primary);
    background: linear-gradient(135deg, var(--pine-primary-solid), var(--pine-ai));
    box-shadow: var(--pine-shadow-btn-ai);
  }

  .btn-ai:hover:not(:disabled) {
    filter: brightness(1.06);
  }

  .btn-outline,
  .btn-secondary {
    background: var(--pine-surface);
    color: var(--pine-text);
    border-color: var(--pine-border-strong);
    box-shadow: var(--pine-shadow-xs);
  }

  .btn-outline:hover:not(:disabled),
  .btn-secondary:hover:not(:disabled) {
    background: var(--pine-surface-subtle);
    border-color: var(--pine-primary-border);
  }

  .btn-ghost {
    background: transparent;
    color: var(--pine-text-secondary);
  }

  .btn-ghost:hover:not(:disabled) {
    background: var(--pine-surface-muted);
    color: var(--pine-text);
  }

  .btn-danger {
    background: var(--pine-surface);
    color: var(--pine-danger);
    border-color: var(--pine-danger-border);
    box-shadow: var(--pine-shadow-xs);
  }

  .btn-danger:hover:not(:disabled) {
    background: var(--pine-danger-soft);
    border-color: var(--pine-danger);
  }

  /* 分段控件 .seg / .seg-tabs */
  .seg,
  .seg-tabs {
    display: inline-flex;
    align-items: center;
    padding: 3px;
    border-radius: 8px;
    background: var(--pine-surface-muted);
    border: 1px solid var(--pine-border-subtle);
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
    font-family: var(--pine-font-sans);
    font-size: 12.5px;
    font-weight: 500;
    color: var(--pine-text-muted);
    cursor: pointer;
    transition: all 120ms ease;
    white-space: nowrap;
  }

  .seg > button:hover,
  .seg-tab:hover {
    color: var(--pine-text);
  }

  .seg > button.on,
  .seg > button.active,
  .seg-tab.active {
    background: var(--pine-surface);
    color: var(--pine-text);
    box-shadow: var(--pine-shadow-seg-active);
  }

  /* 下划线标签页 .tabs */
  .tabs {
    display: flex;
    gap: 24px;
    border-bottom: 1px solid var(--pine-border);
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
    color: var(--pine-text-muted);
    font-family: var(--pine-font-sans);
    font-size: 13px;
    font-weight: 500;
    cursor: pointer;
    padding: 0;
  }

  .tab:hover {
    color: var(--pine-text);
  }

  .tab.on,
  .tab.active {
    color: var(--pine-primary);
    font-weight: 600;
    border-color: var(--pine-primary);
  }

  .tab .count {
    border-radius: 9999px;
    background: var(--pine-surface-muted);
    padding: 1px 7px;
    font-size: 11px;
    color: var(--pine-text-muted);
  }
`;

/**
 * 徽章、环比 .delta、优先级 .tag、开关 .switch 与复选框 .cb 样式。
 */
export const pineBadgeStyles = css`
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
    background: var(--pine-surface-muted);
    color: var(--pine-text-secondary);
    border-color: var(--pine-border);
  }

  .badge-developing,
  .badge-ai,
  .st-ai {
    background: var(--pine-ai-soft);
    color: var(--pine-ai);
    border-color: var(--pine-ai-border);
  }

  .st-gold {
    background: var(--pine-gold-soft);
    color: var(--pine-gold);
    border-color: var(--pine-gold-border);
  }

  .badge-testing,
  .badge-info,
  .st-info {
    background: var(--pine-info-soft);
    color: var(--pine-info);
    border-color: var(--pine-info-border);
  }

  .badge-reviewing,
  .badge-warning,
  .st-warn {
    background: var(--pine-warning-soft);
    color: var(--pine-warning);
    border-color: var(--pine-warning-border);
  }

  .badge-accepted {
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
    border-color: var(--pine-primary-border);
  }

  .badge-deployed,
  .badge-success,
  .st-ok {
    background: var(--pine-success-soft);
    color: var(--pine-success);
    border-color: var(--pine-success-border);
  }

  .badge-failed,
  .badge-danger,
  .st-err {
    background: var(--pine-danger-soft);
    color: var(--pine-danger);
    border-color: var(--pine-danger-border);
  }

  .badge-primary {
    background: var(--pine-primary-soft);
    color: var(--pine-primary);
    border-color: var(--pine-primary-border);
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
    background: var(--pine-success-soft);
    color: var(--pine-success);
  }

  .delta-flat {
    background: var(--pine-surface-muted);
    color: var(--pine-text-secondary);
  }

  .tag {
    display: inline-flex;
    align-items: center;
    height: 20px;
    padding: 0 7px;
    border-radius: 6px;
    background: var(--pine-surface-muted);
    color: var(--pine-text-secondary);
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
    background: var(--pine-border-strong);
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
    background: var(--pine-on-primary);
    box-shadow: var(--pine-shadow-switch);
    transition: transform 150ms;
  }

  .switch.on {
    background: var(--pine-primary);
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
    border: 1px solid var(--pine-border-strong);
    background: var(--pine-surface);
    flex-shrink: 0;
    color: var(--pine-on-primary);
    cursor: pointer;
    padding: 0;
  }

  .cb.checked {
    background: var(--pine-primary);
    border-color: var(--pine-primary);
    color: var(--pine-on-primary);
    font-size: 11px;
    font-weight: 700;
  }
`;

/**
 * 表单控件、表格与底部吸顶保存栏样式。
 */
export const pineFormStyles = css`
  .field {
    display: flex;
    flex-direction: column;
    gap: 6px;
    margin-bottom: var(--pine-space-4);
  }

  .field-sm {
    max-width: var(--pine-field-sm);
  }

  .field-md {
    max-width: var(--pine-field-md);
  }

  .field-lg {
    max-width: var(--pine-field-lg);
  }

  .field-label,
  .label {
    font-size: 13px;
    font-weight: 500;
    color: var(--pine-text);
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 8px;
  }

  .hint {
    margin: 2px 0 0;
    font-size: var(--pine-text-sm);
    color: var(--pine-text-muted);
  }

  .field-error {
    margin: 2px 0 0;
    font-size: var(--pine-text-sm);
    color: var(--pine-danger);
  }

  .input,
  .select,
  .textarea {
    width: 100%;
    background: var(--pine-surface);
    color: var(--pine-text);
    border: 1px solid var(--pine-border);
    border-radius: var(--pine-radius-md);
    font-family: var(--pine-font-sans);
    font-size: 13px;
    padding: 7px 11px;
    box-shadow: var(--pine-shadow-xs);
    transition: border-color var(--pine-dur-fast) var(--pine-ease), box-shadow var(--pine-dur-fast) var(--pine-ease);
  }

  .input,
  .select {
    height: var(--pine-control-md);
  }

  .textarea {
    min-height: 84px;
    resize: vertical;
    line-height: 1.55;
  }

  .input:hover:not(:disabled):not(:read-only),
  .select:hover:not(:disabled),
  .textarea:hover:not(:disabled):not(:read-only) {
    border-color: var(--pine-border-strong);
  }

  .input:focus,
  .select:focus,
  .textarea:focus {
    outline: none;
    border-color: var(--pine-primary);
    box-shadow: 0 0 0 3px var(--pine-focus-ring);
  }

  .input.invalid,
  .select.invalid,
  .textarea.invalid {
    border-color: var(--pine-danger);
    box-shadow: 0 0 0 3px var(--pine-danger-soft);
  }

  .input:disabled,
  .select:disabled,
  .textarea:disabled {
    background: var(--pine-surface-muted);
    color: var(--pine-text-muted);
    cursor: not-allowed;
    opacity: 0.78;
  }

  .input:read-only,
  .textarea:read-only {
    background: var(--pine-surface-subtle);
    color: var(--pine-text-secondary);
  }

  .table-wrap {
    width: 100%;
    overflow-x: auto;
  }

  table.pine-table {
    width: 100%;
    border-collapse: collapse;
    font-size: 13px;
  }

  table.pine-table th {
    text-align: left;
    font-size: var(--pine-text-sm);
    font-weight: 500;
    color: var(--pine-text-muted);
    padding: 9px 14px;
    border-bottom: 1px solid var(--pine-border);
    background: var(--pine-table-head-bg);
    white-space: nowrap;
  }

  table.pine-table td {
    padding: 10px 14px;
    border-bottom: 1px solid var(--pine-border-subtle);
    color: var(--pine-text);
    vertical-align: middle;
  }

  table.pine-table th.col-right,
  table.pine-table td.col-right {
    text-align: right;
  }

  table.pine-table th.col-center,
  table.pine-table td.col-center {
    text-align: center;
  }

  table.pine-table tr:last-child td {
    border-bottom: none;
  }

  table.pine-table tbody tr:hover td {
    background: var(--pine-surface-hover);
  }

  .code-block {
    background: var(--pine-surface-subtle);
    border: 1px solid var(--pine-border);
    border-radius: var(--pine-radius-md);
    font-family: var(--pine-font-mono);
    font-size: var(--pine-text-sm);
    line-height: 20px;
    padding: 12px 14px;
    overflow-x: auto;
  }

  .sticky-save-bar {
    position: fixed;
    bottom: 20px;
    left: calc(50% + 116px);
    transform: translateX(-50%);
    z-index: var(--pine-z-sticky);
    background: var(--pine-sticky-bar-bg);
    backdrop-filter: blur(10px);
    border: 1px solid var(--pine-border);
    box-shadow: var(--pine-shadow-lg);
    border-radius: var(--pine-radius-lg);
    padding: 8px 10px 8px 16px;
    display: flex;
    align-items: center;
    gap: 12px;
  }
`;

/**
 * 终端与 AI 执行日志暗色面板样式。
 */
export const pineLogStyles = css`
  .log {
    background: var(--pine-terminal-bg);
    color: var(--pine-terminal-text);
    font-family: var(--pine-font-mono);
    font-size: 12.2px;
    line-height: 1.7;
    padding: 14px 16px;
    border-radius: var(--pine-radius-md);
    overflow-y: auto;
  }
  .log-line {
    display: flex;
    gap: 10px;
    white-space: pre-wrap;
    word-break: break-word;
  }
  .log-ts {
    color: var(--pine-terminal-dim);
    flex-shrink: 0;
    user-select: none;
  }
  .log-dim {
    color: var(--pine-terminal-muted);
  }
  .log-ok {
    color: var(--pine-terminal-ok);
  }
  .log-err {
    color: var(--pine-terminal-err);
  }
  .log-tool {
    color: var(--pine-terminal-tool);
  }
  .log-cmd {
    color: var(--pine-terminal-info);
  }
`;
