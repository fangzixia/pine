import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import type { NotificationItem, Project } from '../api/client';
import { appState, formatYuan, orgRoleLabel } from '../state/app-state';
import { mxBadgeStyles, mxBaseStyles, mxButtonStyles, mxCardStyles } from '../styles/primitives';
import { mxIcon } from './mx-icons';
import './mx-command-menu';
import './mx-confirm-dialog';
import './mx-markdown';
import './mx-notifications-popover';

const AVATAR_CLASSES = ['av-indigo', 'av-emerald', 'av-amber', 'av-sky', 'av-zinc'] as const;

export function projectAvatarClass(p: Project | undefined, idx = 0): string {
  const c = p?.avatar_color;
  if (c === 'emerald') return 'av-emerald';
  if (c === 'amber') return 'av-amber';
  if (c === 'sky') return 'av-sky';
  if (c === 'zinc') return 'av-zinc';
  if (c === 'indigo') return 'av-indigo';
  return AVATAR_CLASSES[idx % AVATAR_CLASSES.length] ?? 'av-indigo';
}

/**
 * 应用双模外壳：
 * 240px 侧边栏（全局/项目双模式 + 项目切换器 + AI 引擎进度卡 + 用户页脚）、
 * 56px 贴地顶栏（面包屑 + Ctrl K 搜索 + 问 AI + 通知铃铛 + 明暗切换）、
 * 通栏素底主工作区、右下角悬浮 AI 助手 FAB 与真实 LLM 抽屉。
 */
@customElement('mx-app-shell')
export class MxAppShell extends LitElement {
  @property({ type: String }) pageTitle = '';
  @property({ type: String }) projectId = '';

  @state() private switcherOpen = false;
  @state() private notifOpen = false;
  private notifTimer: number | null = null;
  private readonly onWindowDismiss = (e: Event): void => {
    if (e instanceof KeyboardEvent && e.key !== 'Escape') return;
    if (this.notifOpen) this.notifOpen = false;
    if (this.switcherOpen) this.switcherOpen = false;
  };
  private async refreshNotifications(): Promise<void> {
    await appState.refreshNotifications();
  }
  @state() private aiPrompt = '';
  @state() private aiBusy = false;
  @state() private aiStatusText = '';
  @state() private aiMessages: Array<{ role: 'user' | 'assistant'; content: string }> = [
    {
      role: 'assistant',
      content: '你好！我是 AI 智能助手。',
    },
  ];

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    css`
      :host {
        display: block;
        min-height: 100vh;
        background: var(--mx-bg);
        color: var(--mx-text);
      }

      .shell {
        display: flex;
        min-height: 100vh;
      }

      .sidebar {
        width: var(--mx-sidebar-w);
        flex-shrink: 0;
        background: var(--mx-sidebar-bg);
        border-right: 1px solid var(--mx-border);
        display: flex;
        flex-direction: column;
        position: sticky;
        top: 0;
        height: 100vh;
        z-index: 20;
      }

      .brand {
        height: 56px;
        padding: 0 16px;
        display: flex;
        align-items: center;
        gap: 10px;
        cursor: pointer;
      }
      button.brand {
        width: 100%;
        border: none;
        background: transparent;
        color: inherit;
        font-family: inherit;
        text-align: left;
      }
      .account-link {
        display: flex;
        align-items: center;
        gap: 10px;
        width: 100%;
        padding: 8px 10px 2px;
        border: none;
        border-radius: var(--mx-radius-md);
        background: transparent;
        color: inherit;
        font-family: inherit;
        text-align: left;
        cursor: pointer;
      }
      .account-link:hover {
        background: var(--mx-surface-subtle);
      }
      .crumb-link {
        padding: 0;
        border: none;
        background: transparent;
        color: inherit;
        font: inherit;
        cursor: pointer;
      }
      .crumb-link:hover {
        color: var(--mx-primary);
      }
      .brand:focus-visible,
      .account-link:focus-visible,
      .crumb-link:focus-visible {
        outline: 2px solid var(--mx-primary);
        outline-offset: 2px;
      }

      .brand-mark {
        width: 32px;
        height: 32px;
        flex-shrink: 0;
        display: block;
        border-radius: 9px;
        overflow: hidden;
        box-shadow: var(--mx-shadow-brand);
      }

      .brand-mark img {
        width: 100%;
        height: 100%;
        display: block;
      }

      .nav-scroll {
        flex: 1;
        overflow-y: auto;
        padding: 12px;
      }

      .nav-group-label {
        font-size: 11px;
        font-weight: 600;
        color: var(--mx-text-faint);
        text-transform: uppercase;
        letter-spacing: 0.05em;
        padding: 0 10px;
        margin: 0 0 6px;
      }

      .nav-item {
        position: relative;
        display: flex;
        align-items: center;
        gap: 10px;
        width: 100%;
        height: 34px;
        padding: 0 10px;
        border: none;
        background: transparent;
        border-radius: 8px;
        color: var(--mx-text-secondary);
        font-family: var(--mx-font-sans);
        font-size: 13px;
        font-weight: 500;
        cursor: pointer;
        text-align: left;
        transition: background-color 150ms ease-out;
        margin-bottom: 2px;
      }

      .nav-item:hover {
        background: var(--mx-surface-muted);
        color: var(--mx-text);
      }

      .nav-item.active {
        background: var(--mx-surface);
        color: var(--mx-primary);
        box-shadow: var(--mx-shadow-nav-active);
      }

      .nav-count {
        margin-left: auto;
        border-radius: 9999px;
        background: var(--mx-surface-muted);
        padding: 1px 6px;
        font-size: 11px;
        font-weight: 600;
        color: var(--mx-text-muted);
      }

      .proj-switcher {
        position: relative;
        margin-bottom: 18px;
      }

      .proj-switcher-btn {
        display: flex;
        align-items: center;
        gap: 10px;
        width: 100%;
        padding: 8px 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        box-shadow: var(--mx-shadow-xs);
        cursor: pointer;
        text-align: left;
      }

      .proj-switcher-menu {
        position: absolute;
        top: calc(100% + 6px);
        left: 0;
        right: 0;
        z-index: 40;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        box-shadow: var(--mx-shadow-lg);
        padding: 6px;
      }

      .engine-card {
        margin: 0 12px 12px;
        padding: 12px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        box-shadow: var(--mx-shadow-xs);
      }

      .sidebar-foot {
        padding: 12px;
        border-top: 1px solid var(--mx-border);
      }

      .main-col {
        flex: 1;
        min-width: 0;
        display: flex;
        flex-direction: column;
        position: relative;
        background: var(--mx-bg);
      }

      .topbar {
        height: 56px;
        position: sticky;
        top: 0;
        z-index: 25;
        background: var(--mx-topbar-bg);
        backdrop-filter: blur(12px);
        border-bottom: 1px solid var(--mx-border);
        padding: 0 24px;
        display: flex;
        align-items: center;
        gap: 16px;
      }

      .crumb {
        display: flex;
        align-items: center;
        gap: 6px;
        font-size: 13px;
        color: var(--mx-text-muted);
      }

      .crumb strong {
        color: var(--mx-text);
        font-weight: 500;
      }

      .top-actions {
        margin-left: auto;
        display: flex;
        align-items: center;
        gap: 8px;
      }

      .cmd-trigger {
        display: flex;
        align-items: center;
        gap: 8px;
        height: 32px;
        width: 240px;
        padding: 0 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        color: var(--mx-text-faint);
        font-size: 13px;
        box-shadow: var(--mx-shadow-xs);
        cursor: pointer;
      }

      .cmd-trigger:hover {
        border-color: var(--mx-border-strong);
      }

      .ask-ai-btn {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        height: 32px;
        padding: 0 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-ai-border);
        background: var(--mx-ai-soft);
        color: var(--mx-ai);
        font-size: 13px;
        font-weight: 500;
        cursor: pointer;
      }

      .ask-ai-btn:hover {
        filter: brightness(0.96);
      }

      .dev-toggle {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        height: 32px;
        padding: 0 10px;
        border-radius: 8px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        color: var(--mx-text-secondary);
        font-family: var(--mx-font-sans);
        font-size: 12.5px;
        font-weight: 500;
        cursor: pointer;
        white-space: nowrap;
      }

      .dev-toggle:hover {
        border-color: var(--mx-border-strong);
        color: var(--mx-text);
      }

      .dev-toggle[aria-pressed='true'] {
        border-color: var(--mx-primary-border);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
      }

      .icon-btn {
        position: relative;
        width: 32px;
        height: 32px;
        border: none;
        border-radius: 8px;
        background: transparent;
        color: var(--mx-text-secondary);
        display: grid;
        place-items: center;
        cursor: pointer;
      }

      .notif-anchor {
        position: relative;
        display: flex;
        align-items: center;
      }

      .notif-anchor mx-notifications-popover {
        position: absolute;
        top: 0;
        right: 0;
        width: 0;
        height: 0;
      }

      .icon-btn:hover {
        background: var(--mx-surface-muted);
        color: var(--mx-text);
      }

      .bell-dot {
        position: absolute;
        right: 6px;
        top: 6px;
        width: 8px;
        height: 8px;
        border-radius: 9999px;
        background: var(--mx-danger);
        border: 2px solid var(--mx-surface);
      }

      /* 通栏铺满：去掉居中最大宽度限制，内容直接铺满整个素底工作区（留统一呼吸边距） */
      .content {
        position: relative;
        z-index: 1;
        flex: 1;
        width: 100%;
        min-width: 0;
        margin: 0;
        padding: 20px clamp(18px, 2.2vw, 32px) 64px;
      }

      /* 1:1 右下角悬浮 AI 助手 FAB */
      .ai-fab {
        position: fixed;
        right: 24px;
        bottom: 24px;
        z-index: 30;
        height: 46px;
        padding: 0 20px 0 16px;
        border-radius: 9999px;
        border: none;
        color: var(--mx-on-primary);
        font-family: var(--mx-font-sans);
        font-size: 13.5px;
        font-weight: 500;
        display: inline-flex;
        align-items: center;
        gap: 8px;
        cursor: pointer;
        background: linear-gradient(135deg, var(--mx-primary-solid), var(--mx-ai));
        box-shadow: var(--mx-shadow-fab), 0 0 0 1px var(--mx-primary-border);
      }

      .ai-fab:hover {
        filter: brightness(1.06);
      }

      .toast-stack {
        position: fixed;
        right: 20px;
        bottom: 84px;
        z-index: 90;
        display: flex;
        flex-direction: column;
        gap: 8px;
      }

      .toast {
        padding: 10px 14px;
        border-radius: 10px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border-strong);
        box-shadow: var(--mx-shadow-lg);
        font-size: 13px;
        font-weight: 500;
        min-width: 240px;
      }

      .toast-success { border-left: 4px solid var(--mx-success); }
      .toast-danger { border-left: 4px solid var(--mx-danger); }
      .toast-warning { border-left: 4px solid var(--mx-warning); }
      .toast-info { border-left: 4px solid var(--mx-primary); }

      .ai-drawer {
        position: fixed;
        top: 56px;
        right: 0;
        bottom: 0;
        width: 390px;
        max-width: 100vw;
        z-index: 50;
        background: var(--mx-surface);
        border-left: 1px solid var(--mx-border);
        box-shadow: var(--mx-shadow-lg);
        display: flex;
        flex-direction: column;
      }

      .ai-drawer-head {
        padding: 14px 16px;
        border-bottom: 1px solid var(--mx-border);
        display: flex;
        align-items: center;
        justify-content: space-between;
        font-weight: 600;
      }

      .ai-drawer-body {
        flex: 1;
        overflow-y: auto;
        padding: 14px;
        display: flex;
        flex-direction: column;
        gap: 10px;
      }

      .ai-bubble {
        padding: 10px 12px;
        border-radius: 10px;
        font-size: 13px;
        line-height: 1.55;
        white-space: pre-wrap;
      }

      .ai-bubble.assistant {
        background: var(--mx-ai-soft);
        border: 1px solid var(--mx-ai-border);
      }

      .ai-bubble.user {
        background: var(--mx-primary-soft);
        border: 1px solid var(--mx-primary-border);
        align-self: flex-end;
      }

      .ai-drawer-foot {
        padding: 12px;
        border-top: 1px solid var(--mx-border);
        display: flex;
        gap: 8px;
      }

      @media (max-width: 900px) {
        .sidebar { display: none; }
        .cmd-trigger { width: 140px; }
      }
      @media (max-width: 640px) {
        .dev-toggle span { display: none; }
      }
    `,
  ];

  private readonly onStateChange = (): void => {
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onStateChange);
    window.addEventListener('click', this.onWindowDismiss);
    window.addEventListener('keydown', this.onWindowDismiss);
    void this.ensureShellData();
    void this.refreshNotifications();
    this.notifTimer = window.setInterval(() => {
      void this.refreshNotifications();
    }, 30000);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onStateChange);
    window.removeEventListener('click', this.onWindowDismiss);
    window.removeEventListener('keydown', this.onWindowDismiss);
    if (this.notifTimer !== null) {
      window.clearInterval(this.notifTimer);
      this.notifTimer = null;
    }
  }

  private async ensureShellData(): Promise<void> {
    if (appState.projects.length === 0) {
      await appState.refreshProjects();
    }
    if (!appState.billing) {
      await appState.refreshBilling();
    }
  }

  private async sendAiMessage(): Promise<void> {
    const msg = this.aiPrompt.trim();
    if (!msg || this.aiBusy) return;
    const history = this.aiMessages.slice(-8);
    this.aiMessages = [
      ...this.aiMessages,
      { role: 'user', content: msg },
      { role: 'assistant', content: '' },
    ];
    const replyIdx = this.aiMessages.length - 1;
    this.aiPrompt = '';
    this.aiBusy = true;
    this.aiStatusText = '';
    let didMutate = false;
    try {
      await appState.streamAssistant(
        {
          prompt: msg,
          project_id: this.projectId || undefined,
          history,
        },
        (delta) => {
          if (delta.kind === 'status') {
            this.aiStatusText = delta.text;
            return;
          }
          if (delta.kind === 'reasoning') {
            return;
          }
          this.aiStatusText = '';
          const updated = [...this.aiMessages];
          const cur = updated[replyIdx];
          if (cur) {
            updated[replyIdx] = { ...cur, content: cur.content + delta.text };
            this.aiMessages = updated;
          }
        },
        (info) => {
          if (info.mutated) {
            didMutate = true;
          }
        }
      );
      if (didMutate) {
        await appState.refreshProjects();
        appState.showToast('AI 助手已完成系统操作，页面数据已同步更新', 'success');
      }
    } catch (err) {
      const errMsg = err instanceof Error ? err.message : '请求失败，请稍后重试';
      const updated = [...this.aiMessages];
      updated[replyIdx] = { role: 'assistant', content: `处理失败：${errMsg}` };
      this.aiMessages = updated;
    } finally {
      this.aiBusy = false;
      this.aiStatusText = '';
    }
  }

  override render() {
    const route = appState.route;
    const activeProj = appState.projects.find((p) => p.id === this.projectId);
    const inProject = Boolean(this.projectId);
    const showFab = route.view !== 'auth';
    // 研发模式关闭时隐藏面向开发者的技术配置入口；上线发布仅对 Web / 后端服务项目开放。
    const devMode = appState.devMode;
    const canDeploy =
      devMode ||
      !activeProj ||
      activeProj.project_type === 'web' ||
      activeProj.project_type === 'backend';

    return html`
      <div class="shell">
        <aside class="sidebar">
          <button type="button" class="brand" @click=${() => appState.navigate('/dashboard')}>
            <span class="brand-mark">${mxIcon('logo', 32)}</span>
            <div style="line-height:1.2;">
              <div style="font-size:15px;font-weight:600;letter-spacing:-0.02em;">AI 研发平台</div>
            </div>
          </button>

          <div class="nav-scroll">
            ${inProject
              ? html`
                  <button
                    class="nav-item"
                    style="margin-bottom:8px;color:var(--mx-text-muted);"
                    @click=${() => appState.navigate('/projects')}
                  >
                    ${mxIcon('arrow-left', 15)}<span>全部项目</span>
                  </button>

                  <div class="proj-switcher">
                    <button
                      class="proj-switcher-btn"
                      @click=${() => {
                        this.switcherOpen = !this.switcherOpen;
                      }}
                    >
                      <span
                        class="avatar ${projectAvatarClass(activeProj)}"
                        style="width:32px;height:32px;border-radius:8px;font-size:12px;"
                      >
                        ${(activeProj?.name ?? '项').slice(0, 1)}
                      </span>
                      <span style="min-width:0;flex:1;">
                        <span style="display:block;font-size:13px;font-weight:600;" class="truncate">
                          ${activeProj?.name ?? '当前项目'}
                        </span>
                        <span
                          style="display:block;font-size:11px;color:var(--mx-text-muted);"
                          class="truncate"
                        >
                          ${activeProj?.managed_mode ? '全托管应用' : '外部仓库项目'}
                        </span>
                      </span>
                      <span style="color:var(--mx-text-faint);">${mxIcon('chevrons-up-down', 15)}</span>
                    </button>

                    ${this.switcherOpen
                      ? html`
                          <div class="proj-switcher-menu">
                            ${appState.projects.map(
                              (p, idx) => html`
                                <button
                                  class="nav-item ${p.id === this.projectId ? 'active' : ''}"
                                  @click=${() => {
                                    this.switcherOpen = false;
                                    appState.navigate(`/projects/${p.id}/overview`);
                                  }}
                                >
                                  <span
                                    class="avatar ${projectAvatarClass(p, idx)}"
                                    style="width:20px;height:20px;border-radius:6px;font-size:10px;"
                                  >
                                    ${p.name.slice(0, 1)}
                                  </span>
                                  <span class="truncate">${p.name}</span>
                                </button>
                              `
                            )}
                          </div>
                        `
                      : null}
                  </div>

                  <div class="nav-group-label">产品研发</div>
                  <button
                    class="nav-item ${route.view === 'project-requirements' ||
                    route.view === 'project-requirement-detail'
                      ? 'active'
                      : ''}"
                    @click=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
                  >
                    ${mxIcon('list', 16)}<span>需求与验收</span>
                  </button>
                  <button
                    class="nav-item ${route.view === 'project-overview' ? 'active' : ''}"
                    @click=${() => appState.navigate(`/projects/${this.projectId}/overview`)}
                  >
                    ${mxIcon('dashboard', 16)}<span>项目总览</span>
                  </button>
                  ${canDeploy
                    ? html`
                        <button
                          class="nav-item ${route.view === 'project-deployments' ? 'active' : ''}"
                          @click=${() => appState.navigate(`/projects/${this.projectId}/deployments`)}
                        >
                          ${mxIcon('rocket', 16)}<span>上线发布</span>
                        </button>
                      `
                    : null}
                  ${devMode
                    ? html`
                        <button
                          class="nav-item ${route.view === 'project-resources' ? 'active' : ''}"
                          @click=${() => appState.navigate(`/projects/${this.projectId}/resources`)}
                        >
                          ${mxIcon('layers', 16)}<span>高级设置</span>
                        </button>
                      `
                    : null}
                `
              : html`
                  <div class="nav-group-label">导航</div>
                  <button
                    class="nav-item ${route.view === 'dashboard' ? 'active' : ''}"
                    @click=${() => appState.navigate('/dashboard')}
                  >
                    ${mxIcon('dashboard', 16)}<span>工作台</span>
                  </button>
                  <button
                    class="nav-item ${route.view === 'projects' || route.view === 'new-project' ? 'active' : ''}"
                    @click=${() => appState.navigate('/projects')}
                  >
                    ${mxIcon('projects', 16)}<span>我的项目</span>
                    ${appState.projects.length > 0
                      ? html`<span class="nav-count">${appState.projects.length}</span>`
                      : null}
                  </button>
                  ${appState.isSystemAdmin() && devMode
                    ? html`
                        <div class="nav-group-label" style="margin-top:22px;">平台管理</div>
                        <button
                          class="nav-item ${route.view === 'admin' ? 'active' : ''}"
                          @click=${() => appState.navigate('/admin')}
                        >
                          ${mxIcon('lock', 16)}<span>平台管理</span>
                          <span class="nav-count">系统</span>
                        </button>
                      `
                    : null}

                  ${appState.projects.length > 0
                    ? html`
                        <div class="nav-group-label" style="margin-top:22px;">最近项目</div>
                        ${appState.projects.slice(0, 5).map(
                          (p, idx) => html`
                            <button
                              class="nav-item"
                              @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                            >
                              <span
                                class="avatar ${projectAvatarClass(p, idx)}"
                                style="width:20px;height:20px;border-radius:6px;font-size:10px;"
                              >
                                ${p.name.slice(0, 1)}
                              </span>
                              <span class="truncate" style="flex:1;">${p.name}</span>
                              ${idx === 0 ? html`<span class="dot pulse" style="color:var(--mx-ai);"></span>` : null}
                            </button>
                          `
                        )}
                      `
                    : null}
                `}
          </div>

          <div class="engine-card">
            <div style="display:flex;align-items:center;gap:8px;font-size:12px;font-weight:500;">
              <span class="tile tile-violet tile-sm">${mxIcon('cpu', 14)}</span>
              <span class="truncate">${appState.billing ? `${appState.billing.plan.name} · 本期用量` : '当前套餐'}</span>
            </div>
            ${appState.billing
              ? html`
                  <div style="margin-top:10px;display:flex;justify-content:space-between;font-size:11px;color:var(--mx-text-muted);">
                    <span>已用 ${formatYuan(appState.billing.used_micros)}</span>
                    <span class="mono" style="color:var(--mx-text);font-weight:500;">${formatYuan(appState.billing.remaining_micros)} 可用</span>
                  </div>
                  <div style="margin-top:6px;height:6px;border-radius:9999px;background:var(--mx-surface-muted);overflow:hidden;">
                    <div
                      style="height:100%;width:${Math.min(100, Math.max(2, Math.round(appState.billing.usage_percent)))}%;border-radius:9999px;background:${appState.billing.usage_percent >= 90
                        ? 'linear-gradient(90deg,var(--mx-warning),var(--mx-danger))'
                        : 'linear-gradient(90deg,var(--mx-primary),var(--mx-ai))'};"
                    ></div>
                  </div>
                `
              : null}
          </div>

          <div class="sidebar-foot">
            <button
              class="nav-item ${route.view === 'settings' ? 'active' : ''}"
              @click=${() => appState.navigate('/settings')}
            >
              ${mxIcon('settings', 16)}<span>设置</span>
            </button>
            <button
              class="nav-item ${route.view === 'account' ? 'active' : ''}"
              @click=${() => appState.navigate('/account')}
            >
              ${mxIcon('users', 16)}<span>账号中心</span>
            </button>
            <button
              type="button"
              class="account-link"
              title="打开账号中心：维护个人资料、密码、所属组织与退出登录"
              @click=${() => appState.navigate('/account')}
            >
              <span
                class="avatar av-zinc"
                style="width:28px;height:28px;border-radius:9999px;font-size:12px;"
              >
                ${(appState.user?.display_name ?? 'Y').slice(0, 1).toUpperCase()}
              </span>
              <div style="min-width:0;flex:1;">
                <div style="font-size:13px;font-weight:500;" class="truncate">
                  ${appState.user?.display_name ?? '团队成员'}
                </div>
                <div style="font-size:11px;color:var(--mx-text-muted);" class="truncate">
                  ${appState.user?.org_name ?? '本地工作区'}
                </div>
                <div style="font-size:10px;color:var(--mx-text-faint);" class="truncate">
                  ${orgRoleLabel(appState.user?.role)}${appState.isSystemAdmin() ? ' · 系统管理员' : ''}
                </div>
              </div>
            </button>
          </div>
        </aside>

        <div class="main-col">
          <header class="topbar">
            <div class="crumb">
              ${activeProj
                ? html`
                    <button type="button" class="crumb-link" @click=${() => appState.navigate('/projects')}>项目</button>
                    ${mxIcon('chevron-right', 14)}
                    <button
                      type="button"
                      class="crumb-link"
                      @click=${() => appState.navigate(`/projects/${activeProj.id}/overview`)}
                    >
                      ${activeProj.name}
                    </button>
                    ${mxIcon('chevron-right', 14)}
                  `
                : null}
              <strong>${this.pageTitle || '工作台'}</strong>
            </div>

            <div class="top-actions">
              <button class="cmd-trigger" @click=${() => appState.setCommandMenuOpen(true)}>
                ${mxIcon('search', 15)}
                <span style="flex:1;text-align:left;" class="truncate">搜索项目、需求…</span>
                <span class="kbd">Ctrl K</span>
              </button>

              <button
                class="ask-ai-btn"
                @click=${() => appState.setAiDrawerOpen(!appState.aiDrawerOpen)}
              >
                ${mxIcon('sparkles', 15)} 问 AI
              </button>

              <span style="width:1px;height:20px;background:var(--mx-border);margin:0 4px;"></span>

              <div class="notif-anchor" @click=${(e: Event) => e.stopPropagation()}>
                <button
                  class="icon-btn"
                  @click=${async () => {
                    this.notifOpen = !this.notifOpen;
                    if (this.notifOpen) {
                      await this.refreshNotifications();
                    }
                  }}
                  title="异步通知中心"
                >
                  ${mxIcon('bell', 16)}
                  ${appState.unreadNotifications > 0 ? html`<span class="bell-dot"></span>` : null}
                </button>
                <mx-notifications-popover
                  .open=${this.notifOpen}
                  .items=${appState.notifications}
                  .unreadCount=${appState.unreadNotifications}
                  @mark-all-read=${async () => {
                    await appState.markNotificationsRead();
                  }}
                  @select-notification=${(e: CustomEvent<NotificationItem>) => {
                    this.notifOpen = false;
                    const item = e.detail;
                    if (item.ref_type === 'requirement' && item.ref_id && this.projectId) {
                      appState.navigate(`/projects/${this.projectId}/requirements/${item.ref_id}`);
                    } else if (appState.projects[0]?.id && item.ref_type === 'requirement' && item.ref_id) {
                      appState.navigate(`/projects/${appState.projects[0].id}/requirements/${item.ref_id}`);
                    } else {
                      appState.navigate('/dashboard');
                    }
                  }}
                ></mx-notifications-popover>
              </div>

              <button
                type="button"
                class="dev-toggle"
                aria-pressed=${devMode ? 'true' : 'false'}
                aria-label="研发模式"
                title="研发模式"
                @click=${() => appState.toggleDevMode()}
              >
                ${mxIcon('terminal', 14)}<span>研发模式</span>
              </button>

              <button
                class="icon-btn"
                @click=${() => appState.toggleTheme()}
                aria-label=${appState.theme === 'light' ? '切换到暗色模式' : '切换到明亮模式'}
                title=${appState.theme === 'light' ? '切换到暗色模式' : '切换到明亮模式'}
              >
                ${appState.theme === 'light' ? mxIcon('moon', 16) : mxIcon('sun', 16)}
              </button>
            </div>
          </header>

          ${appState.orgSuspended
            ? html`
                <div
                  style="margin:0 28px 12px;padding:12px 16px;border-radius:10px;border:1px solid var(--mx-danger-border);background:var(--mx-danger-soft);color:var(--mx-danger);font-size:13px;display:flex;align-items:center;gap:10px;justify-content:space-between;flex-wrap:wrap;"
                >
                  <span>
                    <strong>当前组织已被平台管理员停用</strong>，租户业务接口暂不可用（/auth/me 除外）。如需恢复请联系平台管理员。
                  </span>
                  ${appState.isSystemAdmin()
                    ? html`<button class="btn btn-outline btn-sm" @click=${() => appState.navigate('/admin/orgs')}>前往平台管理</button>`
                    : null}
                </div>
              `
            : null}

          <main class="content">
            <slot></slot>
          </main>
        </div>
      </div>

      ${showFab && !appState.aiDrawerOpen
        ? html`
            <button class="ai-fab" @click=${() => appState.setAiDrawerOpen(true)}>
              ${mxIcon('sparkles', 16)} AI 助手
            </button>
          `
        : null}

      ${appState.aiDrawerOpen
        ? html`
            <aside class="ai-drawer">
              <div class="ai-drawer-head">
                <span style="display:inline-flex;align-items:center;gap:8px;">
                  <span class="tile tile-violet tile-sm">${mxIcon('sparkles', 14)}</span>
                  AI 智能助手
                </span>
                <button class="btn btn-ghost btn-sm" @click=${() => appState.setAiDrawerOpen(false)}>
                  关闭
                </button>
              </div>
              <div class="ai-drawer-body">
                ${this.aiMessages.map((m) =>
                  m.role === 'assistant'
                    ? html`<div class="ai-bubble assistant"><mx-markdown compact .content=${m.content || (this.aiBusy ? '正在思考...' : '')}></mx-markdown></div>`
                    : html`<div class="ai-bubble user">${m.content}</div>`
                )}
                ${this.aiBusy
                  ? html`
                      <div class="muted" style="display:flex;align-items:center;gap:8px;font-size:12.5px;">
                        <span class="dot pulse" style="background:var(--mx-ai);"></span>
                        <span>${this.aiStatusText || 'AI 正在生成回复...'}</span>
                      </div>
                    `
                  : null}
              </div>
              <div class="ai-drawer-foot">
                <input
                  style="flex:1;height:36px;border:1px solid var(--mx-border);border-radius:8px;padding:0 10px;background:var(--mx-surface);color:var(--mx-text);"
                  placeholder="输入你的问题或指令..."
                  .value=${this.aiPrompt}
                  @input=${(e: Event) => {
                    this.aiPrompt = (e.target as HTMLInputElement).value;
                  }}
                  @keydown=${(e: KeyboardEvent) => {
                    if (e.key === 'Enter') void this.sendAiMessage();
                  }}
                />
                <button class="btn btn-primary btn-sm" ?disabled=${this.aiBusy} @click=${this.sendAiMessage}>
                  ${this.aiBusy ? '思考中' : '发送'}
                </button>
              </div>
            </aside>
          `
        : null}

      <div class="toast-stack">
        ${appState.toasts.map((t) => html`<div class="toast toast-${t.tone}">${t.message}</div>`)}
      </div>

      <mx-command-menu ?open=${appState.commandMenuOpen}></mx-command-menu>

      <mx-confirm-dialog
        ?open=${appState.confirmDialog.open}
        .title=${appState.confirmDialog.title}
        .message=${appState.confirmDialog.message}
        .confirmText=${appState.confirmDialog.confirmText}
        .cancelText=${appState.confirmDialog.cancelText}
        .tone=${appState.confirmDialog.tone}
        @confirm=${() => appState.resolveConfirm(true)}
        @cancel=${() => appState.resolveConfirm(false)}
      ></mx-confirm-dialog>
    `;
  }
}
