import { LitElement, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import { appState } from './state/app-state';
import './components/mx-app-shell';
import './views/mx-auth-view';
import './views/mx-dashboard-view';
import './views/mx-projects-view';
import './views/mx-new-project-view';
import './views/mx-overview-view';
import './views/mx-requirements-view';
import './views/mx-requirement-detail-view';
import './views/mx-resources-view';
import './views/mx-deployments-view';
import './views/mx-jobs-view';
import './views/mx-stats-view';
import './views/mx-settings-view';
import './views/mx-admin-view';
import './views/mx-account-view';
import './views/mx-dev-components-view';

/**
 * 前端根组件：负责全局快捷键监听、状态订阅与视图路由分发。
 */
@customElement('mx-app')
export class MxApp extends LitElement {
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
        return html`<mx-dashboard-view></mx-dashboard-view>`;
      case 'projects':
        return html`<mx-projects-view></mx-projects-view>`;
      case 'new-project':
        return html`<mx-new-project-view></mx-new-project-view>`;
      case 'jobs':
        return html`<mx-jobs-view></mx-jobs-view>`;
      case 'stats':
        return html`<mx-stats-view></mx-stats-view>`;
      case 'settings':
        return html`<mx-settings-view></mx-settings-view>`;
      case 'admin':
        return html`<mx-admin-view .adminTab=${r.adminTab ?? 'overview'}></mx-admin-view>`;
      case 'account':
        return html`<mx-account-view .accountTab=${r.accountTab ?? 'profile'}></mx-account-view>`;
      case 'project-overview':
        return html`<mx-overview-view .projectId=${r.projectId ?? ''}></mx-overview-view>`;
      case 'project-requirements':
        return html`<mx-requirements-view
          .projectId=${r.projectId ?? ''}
          .openNew=${r.openNew ?? false}
        ></mx-requirements-view>`;
      case 'project-requirement-detail':
        return html`<mx-requirement-detail-view
          .projectId=${r.projectId ?? ''}
          .requirementId=${r.requirementId ?? ''}
        ></mx-requirement-detail-view>`;
      case 'project-resources':
        return html`<mx-resources-view .projectId=${r.projectId ?? ''}></mx-resources-view>`;
      case 'project-deployments':
        return html`<mx-deployments-view .projectId=${r.projectId ?? ''}></mx-deployments-view>`;
      case 'dev-components':
        return html`<mx-dev-components-view></mx-dev-components-view>`;
      default:
        return html`<mx-dashboard-view></mx-dashboard-view>`;
    }
  }

  override render() {
    void this.renderTick;
    if (appState.route.view === 'auth') {
      return html`<mx-auth-view></mx-auth-view>`;
    }
    return html`
      <mx-app-shell
        .pageTitle=${this.pageTitle()}
        .projectId=${appState.route.projectId ?? ''}
      >
        ${this.renderView()}
      </mx-app-shell>
    `;
  }
}
