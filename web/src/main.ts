import { LitElement, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { appState, type RouteMatch } from './state/app-state';
import './components/pine-app-shell';

type ViewName = RouteMatch['view'];

const VIEW_LOADERS: Record<ViewName, () => Promise<unknown>> = {
  auth: () => import('./views/pine-auth-view'),
  dashboard: () => import('./views/pine-dashboard-view'),
  projects: () => import('./views/pine-projects-view'),
  'new-project': () => import('./views/pine-new-project-view'),
  jobs: () => import('./views/pine-jobs-view'),
  stats: () => import('./views/pine-stats-view'),
  settings: () => import('./views/pine-settings-view'),
  admin: () => import('./views/pine-admin-view'),
  monitor: () => import('./views/pine-monitor-view'),
  account: () => import('./views/pine-account-view'),
  'project-overview': () => import('./views/pine-overview-view'),
  'project-requirements': () => import('./views/pine-requirements-view'),
  'project-requirement-detail': () => import('./views/pine-requirement-detail-view'),
  'project-resources': () => import('./views/pine-resources-view'),
  'project-deployments': () => import('./views/pine-deployments-view'),
  'dev-components': () =>
    import.meta.env.DEV
      ? import('./views/pine-dev-components-view')
      : import('./views/pine-dashboard-view'),
};

const loadedViews = new Set<ViewName>();
const loadingViews = new Map<ViewName, Promise<void>>();

/**
 * 前端根组件：负责全局快捷键监听、状态订阅与按路由动态懒加载视图分发。
 */
@customElement('pine-app')
export class PineApp extends LitElement {
  @state() private renderTick = 0;

  private ensureViewLoaded(view: ViewName): void {
    const target: ViewName = view === 'dev-components' && !import.meta.env.DEV ? 'dashboard' : view;
    if (loadedViews.has(target) || loadingViews.has(target)) return;
    const loader = VIEW_LOADERS[target] ?? VIEW_LOADERS.dashboard;
    const task = loader()
      .then(() => {
        loadedViews.add(target);
      })
      .catch((err) => {
        console.error(`加载视图模块失败: ${target}`, err);
      })
      .finally(() => {
        loadingViews.delete(target);
        this.renderTick += 1;
      });
    loadingViews.set(target, task);
  }

  private readonly onStateChange = (): void => {
    this.ensureViewLoaded(appState.route.view);
    this.renderTick += 1;
  };

  private readonly onKeyDown = (e: KeyboardEvent): void => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      appState.setCommandMenuOpen(!appState.commandMenuOpen);
    }
  };

  override connectedCallback(): void {
    super.connectedCallback();
    appState.addEventListener('change', this.onStateChange);
    window.addEventListener('keydown', this.onKeyDown);
    this.ensureViewLoaded(appState.route.view);
    void appState.bootstrap();
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    appState.removeEventListener('change', this.onStateChange);
    window.removeEventListener('keydown', this.onKeyDown);
  }

  private pageTitle(): string {
    switch (appState.route.view) {
      case 'dashboard':
        return '工作台';
      case 'projects':
        return '我的项目';
      case 'new-project':
        return '新建项目';
      case 'jobs':
        return '任务中心';
      case 'stats':
        return '用量统计';
      case 'settings':
        return '设置';
      case 'admin':
        return '平台管理';
      case 'monitor':
        return '资源监控';
      case 'account':
        return '账号管理';
      case 'project-overview':
        return '项目总览';
      case 'project-requirements':
        return '需求与验收';
      case 'project-requirement-detail':
        return '需求与真实验收';
      case 'project-resources':
        return '高级设置';
      case 'project-deployments':
        return '上线发布';
      case 'dev-components':
        return 'UI 组件规范';
      default:
        return 'AI 研发平台';
    }
  }

  private renderView() {
    const r = appState.route;
    const effectiveView: ViewName =
      r.view === 'dev-components' && !import.meta.env.DEV ? 'dashboard' : r.view;
    this.ensureViewLoaded(effectiveView);
    if (!loadedViews.has(effectiveView)) {
      return html`<div style="padding: 48px 24px; text-align: center; color: var(--pine-text-muted); font-size: 13px;">正在加载页面…</div>`;
    }
    switch (effectiveView) {
      case 'dashboard':
        return html`<pine-dashboard-view></pine-dashboard-view>`;
      case 'projects':
        return html`<pine-projects-view></pine-projects-view>`;
      case 'new-project':
        return html`<pine-new-project-view></pine-new-project-view>`;
      case 'jobs':
        return html`<pine-jobs-view></pine-jobs-view>`;
      case 'stats':
        return html`<pine-stats-view></pine-stats-view>`;
      case 'settings':
        return html`<pine-settings-view></pine-settings-view>`;
      case 'admin':
        return html`<pine-admin-view .adminTab=${r.adminTab ?? 'overview'}></pine-admin-view>`;
      case 'monitor':
        return html`<pine-monitor-view .monitorTab=${r.monitorTab ?? 'overview'}></pine-monitor-view>`;
      case 'account':
        return html`<pine-account-view .accountTab=${r.accountTab ?? 'profile'}></pine-account-view>`;
      case 'project-overview':
        return html`<pine-overview-view .projectId=${r.projectId ?? ''}></pine-overview-view>`;
      case 'project-requirements':
        return html`<pine-requirements-view
          .projectId=${r.projectId ?? ''}
          .openNew=${r.openNew ?? false}
        ></pine-requirements-view>`;
      case 'project-requirement-detail':
        return html`<pine-requirement-detail-view
          .projectId=${r.projectId ?? ''}
          .requirementId=${r.requirementId ?? ''}
        ></pine-requirement-detail-view>`;
      case 'project-resources':
        return html`<pine-resources-view .projectId=${r.projectId ?? ''}></pine-resources-view>`;
      case 'project-deployments':
        return html`<pine-deployments-view .projectId=${r.projectId ?? ''}></pine-deployments-view>`;
      case 'dev-components':
        return html`<pine-dev-components-view></pine-dev-components-view>`;
      default:
        return html`<pine-dashboard-view></pine-dashboard-view>`;
    }
  }

  override render() {
    void this.renderTick;
    if (appState.route.view === 'auth') {
      this.ensureViewLoaded('auth');
      if (!loadedViews.has('auth')) {
        return html`<div style="min-height: 100vh; display: grid; place-items: center; color: var(--pine-text-muted); font-size: 13px;">正在加载…</div>`;
      }
      return html`<pine-auth-view></pine-auth-view>`;
    }
    return html`
      <pine-app-shell
        .pageTitle=${this.pageTitle()}
        .projectId=${appState.route.projectId ?? ''}
      >
        ${this.renderView()}
      </pine-app-shell>
    `;
  }
}
