import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { projectTypeLabel, type NotificationItem, type Project } from '../api/client';
import { appState, orgRoleLabel } from '../state/app-state';
import { pineBadgeStyles, pineBaseStyles, pineButtonStyles, pineCardStyles } from '../styles/primitives';
import { pineIcon } from './pine-icons';
import './pine-command-menu';
import './pine-confirm-dialog';
import './pine-notifications-popover';

const AVATAR_CLASSES = ['av-indigo', 'av-emerald', 'av-amber', 'av-sky', 'av-zinc'] as const;
const SIDEBAR_STORAGE_KEY = 'pine_sidebar_collapsed';

/**
 * 为项目返回稳定的头像渐变色类名。
 */
export function projectAvatarClass(p: Project | undefined, idx = 0): string {
  const c = p?.avatar_color;
  if (c === 'emerald') return 'av-emerald';
  if (c === 'amber') return 'av-amber';
  if (c === 'sky') return 'av-sky';
  if (c === 'zinc') return 'av-zinc';
  if (c === 'indigo') return 'av-indigo';
  return AVATAR_CLASSES[idx % AVATAR_CLASSES.length] ?? 'av-indigo';
}

function projectTypeShort(type: Project['project_type'] | undefined): string {
  switch (type) {
    case 'web':
      return 'Web';
    case 'backend':
      return '后端';
    case 'desktop':
      return '桌面';
    case 'cli':
      return 'CLI';
    default:
      return '';
  }
}

/**
 * 应用统一外壳：
 * 232px ↔ 62px 可折叠稳定侧边栏（工作区主航道 + 常用项目直达，底部自然留白）、
 * 54px 贴地毛玻璃顶栏（面包屑 + Ctrl K 搜索 + 通知铃铛 + 明暗切换 + 右上角用户信息与菜单）、
 * 项目顶部横向 Sticky 子导航条（按项目类型自动显隐上线发布）以及纯净柔光通栏主工作区。
 */
@customElement('pine-app-shell')
export class PineAppShell extends LitElement {
  @property({ type: String }) pageTitle = '';
  @property({ type: String }) projectId = '';

  @state() private sidebarCollapsed = localStorage.getItem(SIDEBAR_STORAGE_KEY) === '1';
  @state() private userMenuOpen = false;
  @state() private notifOpen = false;

  private readonly onStateChange = (): void => {
    this.requestUpdate();
  };

  private readonly onWindowDismiss = (e: Event): void => {
    if (e instanceof KeyboardEvent && e.key !== 'Escape') return;
    if (this.notifOpen) this.notifOpen = false;
    if (this.userMenuOpen) this.userMenuOpen = false;
  };

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    css`
      :host {
        display: block;
        min-height: 100vh;
        background: var(--pine-bg);
        color: var(--pine-text);
      }

      .shell {
        display: flex;
        min-height: 100vh;
      }

      .sidebar {
        width: var(--pine-sidebar-w);
        flex-shrink: 0;
        background: var(--pine-sidebar-bg);
        border-right: 1px solid var(--pine-border);
        display: flex;
        flex-direction: column;
        position: sticky;
        top: 0;
        height: 100vh;
        z-index: 30;
        transition: width 200ms cubic-bezier(0.2, 0.8, 0.2, 1);
      }

      .shell.collapsed .sidebar {
        width: var(--pine-sidebar-collapsed-w);
      }

      .brand-bar {
        height: var(--pine-topbar-h);
        padding: 0 12px;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .brand-btn {
        display: flex;
        align-items: center;
        gap: 10px;
        border: none;
        background: transparent;
        padding: 4px;
        border-radius: 8px;
        min-width: 0;
        color: inherit;
        font-family: inherit;
        text-align: left;
        cursor: pointer;
      }

      .brand-mark {
        width: 30px;
        height: 30px;
        flex-shrink: 0;
        display: block;
        border-radius: 9px;
        overflow: hidden;
        box-shadow: var(--pine-shadow-brand);
      }

      .brand-mark img {
        width: 100%;
        height: 100%;
        display: block;
      }

      .brand-title {
        font-size: 14.5px;
        font-weight: 700;
        letter-spacing: -0.02em;
        line-height: 1.15;
        color: var(--pine-text);
      }

      .brand-sub {
        font-size: 11px;
        color: var(--pine-text-faint);
        line-height: 1.2;
      }

      .collapse-btn {
        width: 28px;
        height: 28px;
        border: none;
        background: transparent;
        border-radius: 7px;
        color: var(--pine-text-muted);
        display: grid;
        place-items: center;
        flex-shrink: 0;
        cursor: pointer;
      }

      .collapse-btn:hover {
        background: var(--pine-surface-muted);
        color: var(--pine-text);
      }

      .shell.collapsed .brand-text,
      .shell.collapsed .collapse-btn,
      .shell.collapsed .nav-label,
      .shell.collapsed .nav-count,
      .shell.collapsed .nav-group-label {
        display: none;
      }

      .shell.collapsed .brand-bar {
        justify-content: center;
        padding: 0;
      }

      .nav-scroll {
        flex: 1;
        overflow-y: auto;
        padding: 12px 10px;
      }

      .nav-group-label {
        font-size: 11px;
        font-weight: 500;
        color: var(--pine-text-faint);
        padding: 0 10px;
        margin: 16px 0 6px;
      }

      .nav-group-label:first-child {
        margin-top: 2px;
      }

      .nav-item {
        position: relative;
        display: flex;
        align-items: center;
        gap: 10px;
        width: 100%;
        height: 36px;
        padding: 0 10px;
        border: none;
        background: transparent;
        border-radius: var(--pine-radius-md);
        color: var(--pine-text-secondary);
        font-family: var(--pine-font-sans);
        font-size: 13px;
        font-weight: 450;
        cursor: pointer;
        text-align: left;
        transition: background-color 140ms ease, color 140ms ease;
        margin-bottom: 2px;
      }

      .shell.collapsed .nav-item {
        justify-content: center;
        padding: 0;
      }

      .nav-item:hover {
        background: var(--pine-surface-hover);
        color: var(--pine-text);
      }

      .nav-item.active {
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 550;
      }

      .nav-item.active::before {
        content: '';
        position: absolute;
        left: 0;
        top: 8px;
        bottom: 8px;
        width: 3px;
        border-radius: 0 3px 3px 0;
        background: linear-gradient(180deg, var(--pine-gold-vivid), var(--pine-primary));
      }

      .nav-count {
        margin-left: auto;
        border-radius: 9999px;
        background: var(--pine-surface-muted);
        padding: 1px 7px;
        font-size: 11px;
        font-weight: 500;
        color: var(--pine-text-muted);
      }

      .nav-item.active .nav-count {
        background: var(--pine-surface);
        color: var(--pine-primary);
      }

      .top-sep {
        width: 1px;
        height: 18px;
        background: var(--pine-border);
        margin: 0 2px;
        flex-shrink: 0;
      }

      .user-anchor {
        position: relative;
        display: flex;
        align-items: center;
      }

      .user-trigger {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        height: 32px;
        max-width: 180px;
        padding: 0 9px 0 4px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface);
        color: var(--pine-text);
        font-family: inherit;
        font-size: 12.5px;
        font-weight: 500;
        cursor: pointer;
        transition:
          background-color var(--pine-dur-fast) var(--pine-ease),
          border-color var(--pine-dur-fast) var(--pine-ease);
      }

      .user-trigger:hover,
      .user-trigger.open {
        background: var(--pine-surface-subtle);
        border-color: var(--pine-primary-border);
      }

      .user-avatar {
        width: 24px;
        height: 24px;
        border-radius: var(--pine-radius-full);
        background: linear-gradient(135deg, var(--pine-brand-deep), var(--pine-primary));
        color: var(--pine-gold-vivid);
        border: 1px solid var(--pine-gold-border);
        font-size: 11px;
        font-weight: 600;
        display: grid;
        place-items: center;
        flex-shrink: 0;
      }

      .user-avatar-lg {
        width: 32px;
        height: 32px;
        font-size: 13px;
      }

      .user-name {
        min-width: 0;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
        line-height: 1.2;
      }

      .user-chevron {
        color: var(--pine-text-faint);
        display: inline-flex;
        flex-shrink: 0;
      }

      .user-menu {
        position: absolute;
        right: 0;
        top: calc(100% + 8px);
        width: 236px;
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-lg);
        box-shadow: var(--pine-shadow-lg);
        padding: 6px;
        z-index: var(--pine-z-popover);
      }

      .user-menu-head {
        display: flex;
        align-items: center;
        gap: 10px;
        padding: 8px 10px;
      }

      .user-menu-name {
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
        line-height: 1.3;
      }

      .user-menu-sub {
        font-size: 11.5px;
        color: var(--pine-text-muted);
        line-height: 1.3;
        margin-top: 1px;
      }

      .menu-item {
        display: flex;
        align-items: center;
        gap: 9px;
        width: 100%;
        padding: 8px 10px;
        border: none;
        border-radius: 7px;
        background: transparent;
        color: var(--pine-text-secondary);
        font-family: inherit;
        font-size: 12.5px;
        text-align: left;
        cursor: pointer;
      }

      .menu-item:hover {
        background: var(--pine-surface-hover);
        color: var(--pine-text);
      }

      .menu-item.danger {
        color: var(--pine-danger);
      }

      .menu-sep {
        height: 1px;
        background: var(--pine-border-subtle);
        margin: 5px 0;
      }

      .main-col {
        flex: 1;
        min-width: 0;
        display: flex;
        flex-direction: column;
        position: relative;
        background: var(--pine-bg);
      }

      .topbar {
        height: var(--pine-topbar-h);
        position: sticky;
        top: 0;
        z-index: 25;
        background: var(--pine-topbar-bg);
        backdrop-filter: blur(14px);
        border-bottom: 1px solid var(--pine-border);
        padding: 0 24px;
        display: flex;
        align-items: center;
        gap: 16px;
      }

      .expand-btn {
        width: 30px;
        height: 30px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        border-radius: 8px;
        color: var(--pine-text-secondary);
        display: grid;
        place-items: center;
        cursor: pointer;
      }

      .expand-btn:hover {
        border-color: var(--pine-primary-border);
        color: var(--pine-primary);
      }

      .crumb {
        display: flex;
        align-items: center;
        gap: 6px;
        font-size: 13px;
        color: var(--pine-text-muted);
        min-width: 0;
      }

      .crumb-link {
        padding: 2px 5px;
        border: none;
        border-radius: 5px;
        background: transparent;
        color: inherit;
        font: inherit;
        cursor: pointer;
      }

      .crumb-link:hover {
        background: var(--pine-surface-muted);
        color: var(--pine-text);
      }

      .crumb strong {
        color: var(--pine-text);
        font-weight: 600;
      }

      .top-actions {
        margin-left: auto;
        display: flex;
        align-items: center;
        gap: 8px;
      }

      .cmd-trigger {
        height: 32px;
        width: 210px;
        padding: 0 10px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        color: var(--pine-text-muted);
        font-family: inherit;
        font-size: 12.5px;
        display: flex;
        align-items: center;
        gap: 8px;
        cursor: pointer;
      }

      .cmd-trigger:hover {
        border-color: var(--pine-primary-border);
        color: var(--pine-text);
      }

      .kbd {
        display: inline-flex;
        align-items: center;
        height: 18px;
        padding: 0 5px;
        border-radius: 4px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        color: var(--pine-text-faint);
        font-family: var(--pine-font-mono);
        font-size: 11px;
      }

      .icon-btn {
        position: relative;
        width: 32px;
        height: 32px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        color: var(--pine-text-secondary);
        display: grid;
        place-items: center;
        cursor: pointer;
      }

      .icon-btn:hover {
        border-color: var(--pine-primary-border);
        color: var(--pine-primary);
        background: var(--pine-primary-soft);
      }

      .notif-anchor {
        position: relative;
        display: flex;
        align-items: center;
      }

      .bell-dot {
        position: absolute;
        top: 6px;
        right: 6px;
        width: 6px;
        height: 6px;
        border-radius: 9999px;
        background: var(--pine-gold-vivid);
        box-shadow: 0 0 0 2px var(--pine-surface);
      }

      /* 项目顶部横向 Sticky 子导航条 */
      .project-subnav {
        position: sticky;
        top: var(--pine-topbar-h);
        z-index: 20;
        background: var(--pine-surface);
        border-bottom: 1px solid var(--pine-border);
        padding: 0 28px;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 16px;
        flex-wrap: wrap;
      }

      .subnav-left {
        display: flex;
        align-items: center;
        gap: 18px;
        min-width: 0;
        flex-wrap: wrap;
      }

      .proj-identity {
        display: flex;
        align-items: center;
        gap: 9px;
        padding: 10px 18px 10px 0;
        border-right: 1px solid var(--pine-border-subtle);
      }

      .subnav-tabs {
        display: flex;
        align-items: center;
        gap: 4px;
      }

      .subnav-tab {
        position: relative;
        height: 44px;
        padding: 0 12px;
        border: none;
        background: transparent;
        font-family: inherit;
        font-size: 13px;
        font-weight: 500;
        color: var(--pine-text-muted);
        display: inline-flex;
        align-items: center;
        gap: 6px;
        cursor: pointer;
      }

      .subnav-tab:hover {
        color: var(--pine-text);
      }

      .subnav-tab.active {
        color: var(--pine-primary);
        font-weight: 600;
      }

      .subnav-tab.active::after {
        content: '';
        position: absolute;
        left: 10px;
        right: 10px;
        bottom: 0;
        height: 2.5px;
        border-radius: 2px 2px 0 0;
        background: linear-gradient(90deg, var(--pine-primary), var(--pine-gold-vivid));
      }

      .content {
        flex: 1;
        min-width: 0;
        padding: 24px 28px 40px;
        position: relative;
      }

      .content-inner {
        position: relative;
      }

      .toast-stack {
        position: fixed;
        right: 20px;
        bottom: 20px;
        z-index: 120;
        display: flex;
        flex-direction: column;
        gap: 8px;
        max-width: 380px;
      }

      .toast {
        padding: 10px 14px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        box-shadow: var(--pine-shadow-lg);
        font-size: 13px;
        color: var(--pine-text);
      }

      .toast-success {
        border-color: var(--pine-success-border);
        color: var(--pine-success);
      }

      .toast-warning {
        border-color: var(--pine-warning-border);
        color: var(--pine-warning);
      }

      .toast-danger {
        border-color: var(--pine-danger-border);
        color: var(--pine-danger);
      }

      .brand-btn:focus-visible,
      .user-trigger:focus-visible,
      .crumb-link:focus-visible,
      .nav-item:focus-visible,
      .subnav-tab:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 2px;
      }

      @media (max-width: 900px) {
        .sidebar {
          display: none;
        }
        .cmd-trigger {
          width: 140px;
        }
        .content {
          padding: 18px 16px 32px;
        }
        .project-subnav {
          padding: 0 16px;
        }
      }

      @media (max-width: 680px) {
        .user-trigger {
          padding: 0 4px;
        }
        .user-name,
        .user-chevron {
          display: none;
        }
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onStateChange);
    window.addEventListener('click', this.onWindowDismiss);
    window.addEventListener('keydown', this.onWindowDismiss);
    void this.ensureShellData();
    void this.refreshNotifications();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onStateChange);
    window.removeEventListener('click', this.onWindowDismiss);
    window.removeEventListener('keydown', this.onWindowDismiss);
  }

  private async ensureShellData(): Promise<void> {
    if (appState.projects.length === 0) {
      await appState.refreshProjects();
    }
  }

  private async refreshNotifications(): Promise<void> {
    await appState.refreshNotifications();
  }

  private toggleSidebar(): void {
    this.sidebarCollapsed = !this.sidebarCollapsed;
    localStorage.setItem(SIDEBAR_STORAGE_KEY, this.sidebarCollapsed ? '1' : '0');
  }

  override render() {
    const route = appState.route;
    const activeProj = appState.projects.find((p) => p.id === this.projectId);
    const activeProjIdx = activeProj ? appState.projects.findIndex((p) => p.id === activeProj.id) : 0;
    const inProject = Boolean(this.projectId);
    // 上线发布仅对 Web / 后端服务项目开放；CLI 与桌面端隐藏上线发布入口。
    const canDeploy =
      !activeProj ||
      activeProj.project_type === 'web' ||
      activeProj.project_type === 'backend';
    const canManageProject = appState.can('project:manage');

    return html`
      <div class="shell ${this.sidebarCollapsed ? 'collapsed' : ''}">
        <aside class="sidebar">
          <div class="brand-bar">
            <button type="button" class="brand-btn" @click=${() => appState.navigate('/dashboard')} title="返回工作台">
              <span class="brand-mark">${pineIcon('logo', 30)}</span>
              <div class="brand-text">
                <div class="brand-title">Pine</div>
                <div class="brand-sub">AI 研发平台</div>
              </div>
            </button>
            <button
              type="button"
              class="collapse-btn"
              title="收起侧边栏"
              aria-label="收起侧边栏"
              @click=${this.toggleSidebar}
            >
              ${pineIcon('panel-left', 15)}
            </button>
          </div>

          <nav class="nav-scroll">
            <div class="nav-group-label">工作区</div>
            <button
              type="button"
              class="nav-item ${route.view === 'dashboard' ? 'active' : ''}"
              title="工作台"
              @click=${() => appState.navigate('/dashboard')}
            >
              ${pineIcon('dashboard', 16)}<span class="nav-label">工作台</span>
            </button>
            <button
              type="button"
              class="nav-item ${route.view === 'projects' || route.view === 'new-project' ? 'active' : ''}"
              title="我的项目"
              @click=${() => appState.navigate('/projects')}
            >
              ${pineIcon('projects', 16)}<span class="nav-label">我的项目</span>
              ${appState.projects.length > 0
                ? html`<span class="nav-count tnum">${appState.projects.length}</span>`
                : null}
            </button>
            <button
              type="button"
              class="nav-item ${route.view === 'stats' ? 'active' : ''}"
              title="用量统计"
              @click=${() => appState.navigate('/stats')}
            >
              ${pineIcon('trending-up', 16)}<span class="nav-label">用量统计</span>
            </button>
            ${appState.isSystemAdmin()
              ? html`
                  <button
                    type="button"
                    class="nav-item ${route.view === 'admin' ? 'active' : ''}"
                    title="平台管理"
                    @click=${() => appState.navigate('/admin')}
                  >
                    ${pineIcon('lock', 16)}<span class="nav-label">平台管理</span>
                    <span class="nav-count">系统</span>
                  </button>
                  <button
                    type="button"
                    class="nav-item ${route.view === 'monitor' ? 'active' : ''}"
                    title="资源监控"
                    @click=${() => appState.navigate('/admin/monitor')}
                  >
                    ${pineIcon('server', 16)}<span class="nav-label">资源监控</span>
                    <span class="nav-count">系统</span>
                  </button>
                `
              : null}

            ${appState.projects.length > 0
              ? html`
                  <div class="nav-group-label">常用项目</div>
                  ${appState.projects.slice(0, 6).map(
                    (p, idx) => html`
                      <button
                        type="button"
                        class="nav-item ${this.projectId === p.id ? 'active' : ''}"
                        title=${`${p.name}（${projectTypeLabel(p.project_type)}）`}
                        @click=${() => appState.navigate(`/projects/${p.id}/overview`)}
                      >
                        <span
                          class="avatar ${projectAvatarClass(p, idx)}"
                          style="width:22px;height:22px;border-radius:6px;font-size:11px;flex-shrink:0;"
                        >
                          ${p.name.slice(0, 1).toUpperCase()}
                        </span>
                        <span class="nav-label truncate" style="flex:1;">${p.name}</span>
                        <span class="nav-count">${projectTypeShort(p.project_type)}</span>
                      </button>
                    `
                  )}
                `
              : null}
          </nav>
        </aside>

        <div class="main-col">
          <header class="topbar">
            ${this.sidebarCollapsed
              ? html`
                  <button
                    type="button"
                    class="expand-btn"
                    title="展开侧边栏"
                    aria-label="展开侧边栏"
                    @click=${this.toggleSidebar}
                  >
                    ${pineIcon('chevron-right', 15)}
                  </button>
                `
              : null}

            <div class="crumb">
              ${activeProj
                ? html`
                    <button type="button" class="crumb-link" @click=${() => appState.navigate('/projects')}>项目</button>
                    ${pineIcon('chevron-right', 14)}
                    <button
                      type="button"
                      class="crumb-link"
                      @click=${() => appState.navigate(`/projects/${activeProj.id}/overview`)}
                    >
                      ${activeProj.name}
                    </button>
                    ${pineIcon('chevron-right', 14)}
                  `
                : null}
              <strong class="truncate">${this.pageTitle || '工作台'}</strong>
            </div>

            <div class="top-actions">
              <button type="button" class="cmd-trigger" @click=${() => appState.setCommandMenuOpen(true)}>
                ${pineIcon('search', 14)}
                <span style="flex:1;text-align:left;" class="truncate">搜索项目、需求…</span>
                <span class="kbd">Ctrl K</span>
              </button>

              <div class="notif-anchor" @click=${(e: Event) => e.stopPropagation()}>
                <button
                  type="button"
                  class="icon-btn"
                  @click=${async () => {
                    this.notifOpen = !this.notifOpen;
                    if (this.notifOpen) {
                      this.userMenuOpen = false;
                      await this.refreshNotifications();
                    }
                  }}
                  title="站内通知"
                >
                  ${pineIcon('bell', 15)}
                  ${appState.unreadNotifications > 0 ? html`<span class="bell-dot"></span>` : null}
                </button>
                <pine-notifications-popover
                  .open=${this.notifOpen}
                  .items=${appState.notifications}
                  .unreadCount=${appState.unreadNotifications}
                  @mark-all-read=${async () => {
                    await appState.markNotificationsRead();
                  }}
                  @select-notification=${(e: CustomEvent<NotificationItem>) => {
                    this.notifOpen = false;
                    const item = e.detail;
                    if (!item.is_read) {
                      void appState.markNotificationsRead(item.id);
                    }
                    if (item.ref_type === 'requirement' && item.ref_id && this.projectId) {
                      appState.navigate(`/projects/${this.projectId}/requirements/${item.ref_id}`);
                    } else if (appState.projects[0]?.id && item.ref_type === 'requirement' && item.ref_id) {
                      appState.navigate(`/projects/${appState.projects[0].id}/requirements/${item.ref_id}`);
                    } else {
                      appState.navigate('/dashboard');
                    }
                  }}
                ></pine-notifications-popover>
              </div>

              <button
                type="button"
                class="icon-btn"
                @click=${() => appState.toggleTheme()}
                aria-label=${appState.theme === 'light' ? '切换到暗色模式' : '切换到明亮模式'}
                title=${appState.theme === 'light' ? '切换到暗色模式' : '切换到明亮模式'}
              >
                ${appState.theme === 'light' ? pineIcon('moon', 15) : pineIcon('sun', 15)}
              </button>

              <span class="top-sep" aria-hidden="true"></span>

              <div class="user-anchor" @click=${(e: Event) => e.stopPropagation()}>
                <button
                  type="button"
                  class="user-trigger ${this.userMenuOpen ? 'open' : ''}"
                  aria-haspopup="menu"
                  aria-expanded=${String(this.userMenuOpen)}
                  title="账号与系统菜单"
                  @click=${() => {
                    this.userMenuOpen = !this.userMenuOpen;
                    if (this.userMenuOpen) this.notifOpen = false;
                  }}
                >
                  <span class="user-avatar">
                    ${(appState.user?.display_name ?? 'M').slice(0, 1).toUpperCase()}
                  </span>
                  <span class="user-name">${appState.user?.display_name ?? '团队成员'}</span>
                  <span class="user-chevron">${pineIcon('chevron-down', 13)}</span>
                </button>

                ${this.userMenuOpen
                  ? html`
                      <div class="user-menu" role="menu">
                        <div class="user-menu-head">
                          <span class="user-avatar user-avatar-lg">
                            ${(appState.user?.display_name ?? 'M').slice(0, 1).toUpperCase()}
                          </span>
                          <div style="min-width:0;flex:1;">
                            <div class="user-menu-name truncate">
                              ${appState.user?.display_name ?? '团队成员'}
                            </div>
                            <div class="user-menu-sub truncate">
                              ${appState.user?.org_name ?? '工作区'} · ${orgRoleLabel(appState.user?.role)}
                            </div>
                          </div>
                        </div>
                        <div class="menu-sep"></div>
                        <button
                          type="button"
                          role="menuitem"
                          class="menu-item"
                          @click=${() => {
                            this.userMenuOpen = false;
                            appState.navigate('/account');
                          }}
                        >
                          ${pineIcon('users', 14)}<span>账号管理</span>
                        </button>
                        <button
                          type="button"
                          role="menuitem"
                          class="menu-item"
                          @click=${() => {
                            this.userMenuOpen = false;
                            appState.navigate('/settings');
                          }}
                        >
                          ${pineIcon('settings', 14)}<span>组织与系统设置</span>
                        </button>
                        <div class="menu-sep"></div>
                        <button
                          type="button"
                          role="menuitem"
                          class="menu-item danger"
                          @click=${async () => {
                            this.userMenuOpen = false;
                            await appState.logout();
                          }}
                        >
                          ${pineIcon('log-out', 14)}<span>退出登录</span>
                        </button>
                      </div>
                    `
                  : null}
              </div>
            </div>
          </header>

          ${inProject && activeProj
            ? html`
                <div class="project-subnav">
                  <div class="subnav-left">
                    <div class="proj-identity">
                      <span
                        class="avatar ${projectAvatarClass(activeProj, Math.max(0, activeProjIdx))}"
                        style="width:24px;height:24px;border-radius:6px;font-size:11px;"
                      >
                        ${activeProj.name.slice(0, 1).toUpperCase()}
                      </span>
                      <strong style="font-size:13.5px;">${activeProj.name}</strong>
                      <span class="badge st-neutral">${projectTypeLabel(activeProj.project_type)}</span>
                    </div>
                    <div class="subnav-tabs">
                      <button
                        type="button"
                        class="subnav-tab ${route.view === 'project-overview' ? 'active' : ''}"
                        @click=${() => appState.navigate(`/projects/${this.projectId}/overview`)}
                      >
                        项目总览
                      </button>
                      <button
                        type="button"
                        class="subnav-tab ${route.view === 'project-requirements' ||
                        route.view === 'project-requirement-detail'
                          ? 'active'
                          : ''}"
                        @click=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
                      >
                        需求与验收
                      </button>
                      ${canDeploy
                        ? html`
                            <button
                              type="button"
                              class="subnav-tab ${route.view === 'project-deployments' ? 'active' : ''}"
                              @click=${() => appState.navigate(`/projects/${this.projectId}/deployments`)}
                            >
                              上线发布
                            </button>
                          `
                        : null}
                      ${canManageProject
                        ? html`
                            <button
                              type="button"
                              class="subnav-tab ${route.view === 'project-resources' ? 'active' : ''}"
                              @click=${() => appState.navigate(`/projects/${this.projectId}/resources`)}
                            >
                              高级设置
                            </button>
                          `
                        : null}
                    </div>
                  </div>
                </div>
              `
            : null}

          ${appState.orgSuspended
            ? html`
                <div
                  style="margin:14px 28px 0;padding:12px 16px;border-radius:10px;border:1px solid var(--pine-danger-border);background:var(--pine-danger-soft);color:var(--pine-danger);font-size:13px;display:flex;align-items:center;gap:10px;justify-content:space-between;flex-wrap:wrap;"
                >
                  <span>
                    <strong>当前组织已被平台管理员停用</strong>，业务功能暂不可用。如需恢复请联系平台管理员，或切换至其他正常组织。
                  </span>
                  ${appState.isSystemAdmin()
                    ? html`<button class="btn btn-outline btn-sm" @click=${() => appState.navigate('/admin/orgs')}>前往平台管理</button>`
                    : null}
                </div>
              `
            : null}

          <main class="content">
            <div class="hero-bg"></div>
            <div class="content-inner">
              <slot></slot>
            </div>
          </main>
        </div>
      </div>

      <div class="toast-stack">
        ${appState.toasts.map((t) => html`<div class="toast toast-${t.tone}">${t.message}</div>`)}
      </div>

      <pine-command-menu ?open=${appState.commandMenuOpen}></pine-command-menu>

      <pine-confirm-dialog
        ?open=${appState.confirmDialog.open}
        .title=${appState.confirmDialog.title}
        .message=${appState.confirmDialog.message}
        .confirmText=${appState.confirmDialog.confirmText}
        .cancelText=${appState.confirmDialog.cancelText}
        .tone=${appState.confirmDialog.tone}
        @confirm=${() => appState.resolveConfirm(true)}
        @cancel=${() => appState.resolveConfirm(false)}
      ></pine-confirm-dialog>
    `;
  }
}
