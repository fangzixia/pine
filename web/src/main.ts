import { LitElement, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { appState } from './state/app-state';
import './components/pine-app-shell';
import './views/pine-auth-view';
import './views/pine-dashboard-view';
import './views/pine-projects-view';
import './views/pine-new-project-view';
import './views/pine-overview-view';
import './views/pine-requirements-view';
import './views/pine-requirement-detail-view';
import './views/pine-resources-view';
import './views/pine-deployments-view';
import './views/pine-jobs-view';
import './views/pine-stats-view';
import './views/pine-settings-view';
import './views/pine-admin-view';
import './views/pine-account-view';
import './views/pine-dev-components-view';

/**
 * 前端根组件：负责全局快捷键监听、状态订阅与视图路由分发。
 */
@customElement('pine-app')
export class PineApp extends LitElement {
  @state() private renderTick = 0;

  private readonly onStateChange = (): void => {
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
    switch (r.view) {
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
