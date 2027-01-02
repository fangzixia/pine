import { html, svg, type SVGTemplateResult, type TemplateResult } from 'lit';

export type PineIconName =
  | 'logo'
  | 'hexagon'
  | 'dashboard'
  | 'projects'
  | 'plus'
  | 'jobs'
  | 'settings'
  | 'git'
  | 'rocket'
  | 'box'
  | 'check'
  | 'warn'
  | 'error'
  | 'sparkles'
  | 'search'
  | 'sun'
  | 'moon'
  | 'terminal'
  | 'eye'
  | 'desktop'
  | 'tablet'
  | 'mobile'
  | 'refresh'
  | 'external'
  | 'chevron-right'
  | 'chevron-down'
  | 'chevrons-up-down'
  | 'arrow-left'
  | 'arrow-right'
  | 'arrow-up'
  | 'cpu'
  | 'list'
  | 'layers'
  | 'bell'
  | 'trending-up'
  | 'trending-down'
  | 'flask'
  | 'undo'
  | 'database'
  | 'server'
  | 'lock'
  | 'key'
  | 'globe'
  | 'download'
  | 'pause'
  | 'play'
  | 'kanban'
  | 'file-text'
  | 'more-horizontal'
  | 'sliders'
  | 'square'
  | 'users'
  | 'zap'
  | 'hard-drive'
  | 'panel-left'
  | 'paperclip'
  | 'log-out'
  | 'x'
  | 'info'
  | 'chevron-left'
  | 'calendar'
  | 'shield'
  | 'trash'
  | 'edit'
  | 'copy'
  | 'brand-github'
  | 'brand-gitlab'
  | 'brand-gitee'
  | 'brand-openai'
  | 'brand-anthropic'
  | 'brand-gemini'
  | 'brand-deepseek'
  | 'brand-qwen'
  | 'brand-zhipu'
  | 'brand-moonshot'
  | 'brand-ollama'
  | 'brand-codebuddy'
  | 'brand-grok';

/**
 * 统一矢量图标库（全部使用 Lit svg 命名空间模板，1.75px 描边对齐 Lucide 视觉规范）。
 */
export function pineIcon(name: PineIconName, size = 16): TemplateResult {
  if (name === 'logo') {
    // 使用与站点 favicon 同一套品牌图标资源（/web/public/pine-icon.png）。
    return html`
      <img
        src="/pine-icon.png"
        width="${size}"
        height="${size}"
        alt=""
        draggable="false"
        style="flex-shrink:0;display:block;width:${size}px;height:${size}px;border-radius:${Math.round(size * 0.22)}px;"
      />
    `;
  }

  if (name === 'brand-github') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="currentColor" style="flex-shrink:0;">
        <path
          d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12"
        />
      </svg>
    `;
  }

  if (name === 'brand-gitlab') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#FC6D26" style="flex-shrink:0;">
        <path
          d="m23.6 9.593-.033-.086L20.3.98a.851.851 0 0 0-.336-.405.875.875 0 0 0-1.002.054.875.875 0 0 0-.29.439l-2.206 6.748H7.537L5.331 1.068a.857.857 0 0 0-.29-.44.875.875 0 0 0-1.001-.053.851.851 0 0 0-.336.405L.433 9.502l-.032.086a6.066 6.066 0 0 0 2.012 7.01l.011.009.03.022 4.976 3.728 2.462 1.863 1.499 1.132a1.008 1.008 0 0 0 1.219 0l1.499-1.132 2.462-1.863 5.006-3.75.012-.01a6.068 6.068 0 0 0 2.011-7.004Z"
        />
      </svg>
    `;
  }

  if (name === 'brand-gitee') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#C71D23" style="flex-shrink:0;">
        <path
          d="M11.984 0A12 12 0 0 0 0 12a12 12 0 0 0 12 12 12 12 0 0 0 12-12A12 12 0 0 0 12 0a12 12 0 0 0-.016 0zm6.09 5.333c.328 0 .593.266.592.593v1.482a.594.594 0 0 1-.593.592H9.777c-.982 0-1.778.796-1.778 1.778v5.63c0 .327.266.592.593.592h5.63c.982 0 1.778-.796 1.778-1.778v-.296a.593.593 0 0 0-.592-.593h-4.15a.592.592 0 0 1-.592-.592v-1.482a.593.593 0 0 1 .593-.592h6.815c.327 0 .593.265.593.592v3.408a4 4 0 0 1-4 4H5.926a.593.593 0 0 1-.593-.593V9.778a4.444 4.444 0 0 1 4.445-4.444h8.296Z"
        />
      </svg>
    `;
  }

  if (name === 'brand-openai') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="currentColor" style="flex-shrink:0;">
        <path
          d="M22.28 9.82a5.98 5.98 0 0 0-.51-4.91 6.05 6.05 0 0 0-6.51-2.9A6.07 6.07 0 0 0 4.98 4.18a5.98 5.98 0 0 0-4 2.9 6.05 6.05 0 0 0 .74 7.1 5.98 5.98 0 0 0 .51 4.91 6.05 6.05 0 0 0 6.51 2.9A5.98 5.98 0 0 0 13.26 24a6.06 6.06 0 0 0 5.77-4.2 5.99 5.99 0 0 0 4-2.9 6.06 6.06 0 0 0-.75-7.08zm-9.02 12.61a4.48 4.48 0 0 1-2.88-1.04l.14-.08 4.78-2.76a.8.8 0 0 0 .39-.68v-6.74l2.02 1.17a.07.07 0 0 1 .04.05v5.58a4.5 4.5 0 0 1-4.49 4.5zm-9.66-4.13a4.47 4.47 0 0 1-.54-3.01l.14.09 4.78 2.76a.77.77 0 0 0 .78 0l5.84-3.37v2.33a.08.08 0 0 1-.03.06l-4.84 2.79a4.5 4.5 0 0 1-6.13-1.65zM2.34 7.9a4.49 4.49 0 0 1 2.37-1.97V11.6a.77.77 0 0 0 .39.68l5.81 3.35-2.02 1.17a.08.08 0 0 1-.07 0l-4.83-2.79A4.5 4.5 0 0 1 2.34 7.9zm16.6 3.86-5.84-3.37 2.02-1.16a.08.08 0 0 1 .07 0l4.83 2.79a4.49 4.49 0 0 1-.68 8.1v-5.68a.79.79 0 0 0-.4-.68zm2.01-3.02-.14-.09-4.77-2.78a.78.78 0 0 0-.79 0L9.41 9.23V6.9a.07.07 0 0 1 .03-.06l4.83-2.79a4.5 4.5 0 0 1 6.68 4.69zM8.31 12.86 6.29 11.7a.08.08 0 0 1-.04-.06V6.07a4.5 4.5 0 0 1 7.38-3.45l-.14.08L8.7 5.46a.8.8 0 0 0-.39.68zm1.1-2.37 2.6-1.5 2.6 1.5v3l-2.6 1.5-2.6-1.5z"
        />
      </svg>
    `;
  }

  if (name === 'brand-anthropic') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#D97757" style="flex-shrink:0;">
        <path d="M13.83 3.5h3.1l5.57 17h-3.17l-1.18-3.75h-5.6l-1.17 3.75H8.26l5.57-17zm-.37 10.6h3.82l-1.91-6.1-1.91 6.1zM4.56 3.5h3.07l5.57 17h-3.12L4.56 3.5z" />
      </svg>
    `;
  }

  if (name === 'brand-gemini') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" style="flex-shrink:0;">
        <path
          d="M12 2C12.8 7.6 16.4 11.2 22 12C16.4 12.8 12.8 16.4 12 22C11.2 16.4 7.6 12.8 2 12C7.6 11.2 11.2 7.6 12 2Z"
          fill="url(#pineGeminiGrad)"
        />
        <defs>
          <linearGradient id="pineGeminiGrad" x1="2" y1="2" x2="22" y2="22" gradientUnits="userSpaceOnUse">
            <stop stop-color="#4285F4" />
            <stop offset="0.5" stop-color="#9B72CB" />
            <stop offset="1" stop-color="#D96570" />
          </linearGradient>
        </defs>
      </svg>
    `;
  }

  if (name === 'brand-deepseek') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#4D6BFE" style="flex-shrink:0;">
        <path d="M12 2.5C6.75 2.5 2.5 6.75 2.5 12S6.75 21.5 12 21.5 21.5 17.25 21.5 12 17.25 2.5 12 2.5zm4.6 10.6c-.8 2.6-3.2 4.1-6 3.7-1.9-.3-3.5-1.5-4.1-3.2-.2-.5.2-1 .7-.9 1.4.2 2.7-.2 3.7-1.1.8-.8 1.2-1.8 1.1-2.9 0-.5.5-.9 1-.7 2.5.8 4.3 2.7 3.6 5.1z" />
      </svg>
    `;
  }

  if (name === 'brand-qwen') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#615CED" style="flex-shrink:0;">
        <path d="M12 2 20.5 7v10L12 22 3.5 17V7L12 2zm0 4.2L7.2 9v6l4.8 2.8 4.8-2.8V9L12 6.2zm0 2.6a3.2 3.2 0 1 1 0 6.4 3.2 3.2 0 0 1 0-6.4z" />
      </svg>
    `;
  }

  if (name === 'brand-zhipu') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#2563EB" style="flex-shrink:0;">
        <rect x="3" y="3" width="18" height="18" rx="5" fill="#2563EB" />
        <path d="M8 8.5h8l-6.5 7H16" stroke="#ffffff" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" fill="none" />
      </svg>
    `;
  }

  if (name === 'brand-moonshot') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="#18181B" style="flex-shrink:0;">
        <circle cx="12" cy="12" r="10" fill="#18181B" />
        <path d="M9.5 7.5v9M15 7.5l-4.5 4.5L15.5 16.5" stroke="#ffffff" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" fill="none" />
      </svg>
    `;
  }

  if (name === 'brand-ollama') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" style="flex-shrink:0;">
        <path d="M8 4v4M16 4v4M7 10a5 5 0 0 1 10 0v5a5 5 0 0 1-10 0v-5z" />
        <circle cx="10" cy="11.5" r="0.8" fill="currentColor" />
        <circle cx="14" cy="11.5" r="0.8" fill="currentColor" />
      </svg>
    `;
  }

  if (name === 'brand-codebuddy') {
    return html`
      <svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" style="flex-shrink:0;">
        <rect x="2.5" y="2.5" width="19" height="19" rx="5" fill="#0052D9" />
        <path d="M9.5 8.5 6 12l3.5 3.5M14.5 8.5 18 12l-3.5 3.5M13 7.8 11 16.2" stroke="#ffffff" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" />
      </svg>
    `;
  }

  if (name === 'brand-grok') {
    return html`
      <svg
        width="${size}"
        height="${size}"
        viewBox="0 0 24 24"
        fill="currentColor"
        fill-rule="evenodd"
        style="flex-shrink:0;"
      >
        <path
          d="M9.27 15.29l7.978-5.897c.391-.29.95-.177 1.137.272.98 2.369.542 5.215-1.41 7.169-1.951 1.954-4.667 2.382-7.149 1.406l-2.711 1.257c3.889 2.661 8.611 2.003 11.562-.953 2.341-2.344 3.066-5.539 2.388-8.42l.006.007c-.983-4.232.242-5.924 2.75-9.383.06-.082.12-.164.179-.248l-3.301 3.305v-.01L9.267 15.292M7.623 16.723c-2.792-2.67-2.31-6.801.071-9.184 1.761-1.763 4.647-2.483 7.166-1.425l2.705-1.25a7.808 7.808 0 00-1.829-1A8.975 8.975 0 005.984 5.83c-2.533 2.536-3.33 6.436-1.962 9.764 1.022 2.487-.653 4.246-2.34 6.022-.599.63-1.199 1.259-1.682 1.925l7.62-6.815"
        />
      </svg>
    `;
  }

  const paths: Record<string, SVGTemplateResult> = {
    hexagon: svg`<path d="M21 16V8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16z" />`,
    dashboard: svg`<rect x="3" y="3" width="7" height="9" rx="1.5" /><rect x="14" y="3" width="7" height="5" rx="1.5" /><rect x="14" y="12" width="7" height="9" rx="1.5" /><rect x="3" y="16" width="7" height="5" rx="1.5" />`,
    projects: svg`<path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7z" />`,
    plus: svg`<path d="M12 5v14M5 12h14" />`,
    jobs: svg`<polyline points="22 12 18 12 15 21 9 3 6 12 2 12" />`,
    settings: svg`<circle cx="12" cy="12" r="3" /><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33H9a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82V9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z" />`,
    git: svg`<circle cx="6" cy="6" r="3" /><circle cx="18" cy="6" r="3" /><circle cx="6" cy="18" r="3" /><path d="M6 9v6M18 9a6 6 0 0 1-6 6H9" />`,
    rocket: svg`<path d="M4.5 16.5c-1.5 1.26-2 5-2 5s3.74-.5 5-2c.71-.84.7-2.13-.09-2.91a2.18 2.18 0 0 0-2.91-.09z" /><path d="M12 15l-3-3a22 22 0 0 1 2-3.95A12.88 12.88 0 0 1 22 2c0 2.72-.78 7.5-6 11a22.35 22.35 0 0 1-4 2z" />`,
    box: svg`<path d="M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z" /><path d="m3.3 7 8.7 5 8.7-5M12 22V12" />`,
    check: svg`<polyline points="20 6 9 17 4 12" />`,
    warn: svg`<path d="m21.73 18-8-14a2 2 0 0 0-3.48 0l-8 14A2 2 0 0 0 4 21h16a2 2 0 0 0 1.73-3Z" /><path d="M12 9v4M12 17h.01" />`,
    error: svg`<circle cx="12" cy="12" r="9" /><path d="m15 9-6 6M9 9l6 6" />`,
    sparkles: svg`<path d="m12 3-1.9 5.8a2 2 0 0 1-1.3 1.3L3 12l5.8 1.9a2 2 0 0 1 1.3 1.3L12 21l1.9-5.8a2 2 0 0 1 1.3-1.3L21 12l-5.8-1.9a2 2 0 0 1-1.3-1.3L12 3Z" />`,
    search: svg`<circle cx="11" cy="11" r="8" /><path d="m21 21-4.3-4.3" />`,
    sun: svg`<circle cx="12" cy="12" r="4" /><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M6.34 17.66l-1.41 1.41M19.07 4.93l-1.41 1.41" />`,
    moon: svg`<path d="M12 3a6 6 0 0 0 9 9 9 9 0 1 1-9-9Z" />`,
    terminal: svg`<polyline points="4 17 10 11 4 5" /><line x1="12" y1="19" x2="20" y2="19" />`,
    eye: svg`<path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7Z" /><circle cx="12" cy="12" r="3" />`,
    desktop: svg`<rect x="2" y="3" width="20" height="14" rx="2" /><path d="M8 21h8M12 17v4" />`,
    tablet: svg`<rect x="4" y="2" width="16" height="20" rx="2" /><line x1="12" y1="18" x2="12.01" y2="18" />`,
    mobile: svg`<rect x="6" y="2" width="12" height="20" rx="2" /><line x1="12" y1="18" x2="12.01" y2="18" />`,
    refresh: svg`<path d="M3 12a9 9 0 1 0 3-6.7L3 8" /><path d="M3 3v5h5" />`,
    external: svg`<path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" /><polyline points="15 3 21 3 21 9" /><line x1="10" y1="14" x2="21" y2="3" />`,
    'chevron-right': svg`<path d="m9 18 6-6-6-6" />`,
    'chevron-down': svg`<path d="m6 9 6 6 6-6" />`,
    'chevrons-up-down': svg`<path d="m7 15 5 5 5-5M7 9l5-5 5 5" />`,
    'arrow-left': svg`<path d="m12 19-7-7 7-7M19 12H5" />`,
    'arrow-right': svg`<path d="M5 12h14m-7-7 7 7-7 7" />`,
    'arrow-up': svg`<path d="M12 19V5m-7 7 7-7 7 7" />`,
    cpu: svg`<rect x="4" y="4" width="16" height="16" rx="2" /><rect x="9" y="9" width="6" height="6" /><path d="M9 1v3M15 1v3M9 20v3M15 20v3M20 9h3M20 14h3M1 9h3M1 14h3" />`,
    list: svg`<line x1="8" y1="6" x2="21" y2="6" /><line x1="8" y1="12" x2="21" y2="12" /><line x1="8" y1="18" x2="21" y2="18" /><line x1="3" y1="6" x2="3.01" y2="6" /><line x1="3" y1="12" x2="3.01" y2="12" /><line x1="3" y1="18" x2="3.01" y2="18" />`,
    layers: svg`<polygon points="12 2 2 7 12 12 22 7 12 2" /><polyline points="2 17 12 22 22 17" /><polyline points="2 12 12 17 22 12" />`,
    bell: svg`<path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9" /><path d="M10.3 21a1.94 1.94 0 0 0 3.4 0" />`,
    'trending-up': svg`<polyline points="22 7 13.5 15.5 8.5 10.5 2 17" /><polyline points="16 7 22 7 22 13" />`,
    'trending-down': svg`<polyline points="22 17 13.5 8.5 8.5 13.5 2 7" /><polyline points="16 17 22 17 22 11" />`,
    flask: svg`<path d="M10 2v7.31L4.89 18.6A2 2 0 0 0 6.64 21.5h10.72a2 2 0 0 0 1.75-2.9L14 9.31V2" /><path d="M8.5 2h7" />`,
    undo: svg`<path d="M9 14 4 9l5-5" /><path d="M4 9h10.5a5.5 5.5 0 0 1 5.5 5.5v0a5.5 5.5 0 0 1-5.5 5.5H11" />`,
    database: svg`<ellipse cx="12" cy="5" rx="9" ry="3" /><path d="M3 5v14a9 3 0 0 0 18 0V5" /><path d="M3 12a9 3 0 0 0 18 0" />`,
    server: svg`<rect width="20" height="8" x="2" y="2" rx="2" /><rect width="20" height="8" x="2" y="14" rx="2" /><line x1="6" x2="6.01" y1="6" y2="6" /><line x1="6" x2="6.01" y1="18" y2="18" />`,
    lock: svg`<rect width="18" height="11" x="3" y="11" rx="2" /><path d="M7 11V7a5 5 0 0 1 10 0v4" />`,
    key: svg`<circle cx="7.5" cy="15.5" r="5.5" /><path d="m21 2-9.6 9.6M15.5 7.5l3 3L22 7l-3-3" />`,
    globe: svg`<circle cx="12" cy="12" r="10" /><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20M2 12h20" />`,
    download: svg`<path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4" /><polyline points="7 10 12 15 17 10" /><line x1="12" x2="12" y1="15" y2="3" />`,
    pause: svg`<rect x="6" y="4" width="4" height="16" /><rect x="14" y="4" width="4" height="16" />`,
    play: svg`<polygon points="6 4 20 12 6 20 6 4" />`,
    kanban: svg`<rect width="18" height="18" x="3" y="3" rx="2" /><path d="M8 7v7M12 7v4M16 7v9" />`,
    'file-text': svg`<path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" /><path d="M14 2v4a2 2 0 0 0 2 2h4M10 9H8M16 13H8M16 17H8" />`,
    'more-horizontal': svg`<circle cx="12" cy="12" r="1" /><circle cx="19" cy="12" r="1" /><circle cx="5" cy="12" r="1" />`,
    sliders: svg`<line x1="21" x2="14" y1="4" y2="4" /><line x1="10" x2="3" y1="4" y2="4" /><line x1="21" x2="12" y1="12" y2="12" /><line x1="8" x2="3" y1="12" y2="12" /><line x1="21" x2="16" y1="20" y2="20" /><line x1="12" x2="3" y1="20" y2="20" /><circle cx="12" cy="4" r="2" /><circle cx="10" cy="12" r="2" /><circle cx="14" cy="20" r="2" />`,
    square: svg`<rect width="14" height="14" x="5" y="5" rx="2" />`,
    users: svg`<path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" /><circle cx="9" cy="7" r="4" /><path d="M22 21v-2a4 4 0 0 0-3-3.87" /><path d="M16 3.13a4 4 0 0 1 0 7.75" />`,
    zap: svg`<polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2" />`,
    'hard-drive': svg`<line x1="22" y1="12" x2="2" y2="12" /><path d="M5.45 5.11 2 12v6a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-6l-3.45-6.89A2 2 0 0 0 16.76 4H7.24a2 2 0 0 0-1.79 1.11z" /><line x1="6" y1="16" x2="6.01" y2="16" /><line x1="10" y1="16" x2="10.01" y2="16" />`,
    'panel-left': svg`<rect x="3" y="4" width="18" height="16" rx="2" /><line x1="9" y1="4" x2="9" y2="20" />`,
    paperclip: svg`<path d="m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48" />`,
    'log-out': svg`<path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4" /><polyline points="16 17 21 12 16 7" /><line x1="21" y1="12" x2="9" y2="12" />`,
    x: svg`<path d="M18 6 6 18M6 6l12 12" />`,
    info: svg`<circle cx="12" cy="12" r="9" /><path d="M12 16v-4M12 8h.01" />`,
    'chevron-left': svg`<path d="m15 18-6-6 6-6" />`,
    calendar: svg`<rect x="3" y="4" width="18" height="18" rx="2" /><line x1="16" y1="2" x2="16" y2="6" /><line x1="8" y1="2" x2="8" y2="6" /><line x1="3" y1="10" x2="21" y2="10" />`,
    shield: svg`<path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />`,
    trash: svg`<path d="M3 6h18M19 6v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6m3 0V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />`,
    edit: svg`<path d="M11 4H4a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7" /><path d="M18.5 2.5a2.121 2.121 0 0 1 3 3L12 15l-4 1 1-4 9.5-9.5z" />`,
    copy: svg`<rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />`,
  };

  return html`
    <svg
      width="${size}"
      height="${size}"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      stroke-width="1.75"
      stroke-linecap="round"
      stroke-linejoin="round"
      style="flex-shrink:0;"
    >
      ${paths[name] ?? paths.box}
    </svg>
  `;
}
