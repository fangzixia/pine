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
import './views/mx-repository-view';
import './views/mx-resources-view';
import './views/mx-deployments-view';
import './views/mx-jobs-view';
import './views/mx-settings-view';
import './views/mx-dev-components-view';

/**
 * Matrix 前端根组件：负责全局快捷键监听、状态订阅与视图路由分发。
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
        return '概览仪表盘';
      case 'projects':
        return '项目管理';
      case 'new-project':
        return '接入新项目';
      case 'jobs':
        return 'AI 任务队列';
      case 'settings':
        return '平台设置与额度';
      case 'project-overview':
        return '项目概览';
      case 'project-requirements':
        return '需求与 AI 交付';
      case 'project-requirement-detail':
        return '需求详情与验收';
      case 'project-repository':
        return '代码仓库';
      case 'project-resources':
        return '资源与环境变量';
      case 'project-deployments':
        return '部署与版本';
      case 'dev-components':
        return 'UI 组件规范';
      default:
        return 'Matrix';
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
      case 'settings':
        return html`<mx-settings-view></mx-settings-view>`;
      case 'project-overview':
        return html`<mx-overview-view .projectId=${r.projectId ?? ''}></mx-overview-view>`;
      case 'project-requirements':
        return html`<mx-requirements-view .projectId=${r.projectId ?? ''}></mx-requirements-view>`;
      case 'project-requirement-detail':
        return html`<mx-requirement-detail-view
          .projectId=${r.projectId ?? ''}
          .requirementId=${r.requirementId ?? ''}
        ></mx-requirement-detail-view>`;
      case 'project-repository':
        return html`<mx-repository-view .projectId=${r.projectId ?? ''}></mx-repository-view>`;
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
