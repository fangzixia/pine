import { LitElement, html } from 'lit';
import { customElement } from 'lit/decorators.js';
import type { JobLog } from '../api/client';
import { appState } from '../state/app-state';
import { mxBadgeStyles, mxBaseStyles, mxButtonStyles, mxCardStyles } from '../styles/primitives';
import '../components/mx-status-stepper';
import '../components/mx-log-viewer';
import '../components/mx-diff-viewer';
import '../components/mx-device-preview';
import '../components/mx-empty-state';

const SAMPLE_LOGS: JobLog[] = [
  { id: 1, job_id: 'demo', ts: '', kind: 'ai', text: '✦ 正在读取 design-system.md 与仓库编码规范...' },
  { id: 2, job_id: 'demo', ts: '', kind: 'cmd', text: '$ git checkout -b matrix/req-101' },
  { id: 3, job_id: 'demo', ts: '', kind: 'edit', text: '已复用共享原语与组件完成页面更新' },
  { id: 4, job_id: 'demo', ts: '', kind: 'ok', text: '✓ npm run build && go test ./... -> 全部通过 (100%)' },
];

/**
 * UI 组件与企业级视觉规范画廊视图（/dev/components）。
 */
@customElement('mx-dev-components-view')
export class MxDevComponentsView extends LitElement {
  static override styles = [mxBaseStyles, mxCardStyles, mxButtonStyles, mxBadgeStyles];

  private async triggerConfirmDemo(): Promise<void> {
    const ok = await appState.confirm({
      title: '确认执行此高风险操作？',
      message: '所有删除、撤销与线上回滚操作必须使用统一确认弹窗，禁止使用浏览器原生 alert/confirm。',
      confirmText: '确认执行',
      tone: 'danger',
    });
    appState.showToast(ok ? '已点击确认' : '已取消操作', ok ? 'success' : 'info');
  }

  override render() {
    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">Matrix 企业级 UI 与交互规范画廊</h1>
          <p class="page-subtitle">对齐根目录 design-system.md：Studio Light / Dark 令牌、按钮层级、状态徽章、空态与二次确认弹窗</p>
        </div>
        <button class="btn btn-outline btn-sm" @click=${() => appState.toggleTheme()}>
          切换亮/暗色主题
        </button>
      </div>

      <div class="card card-pad stack-md" style="margin-bottom:20px;">
        <h2 class="section-title">按钮层级与状态徽章</h2>
        <div class="row-gap">
          <button class="btn btn-primary">主操作按钮</button>
          <button class="btn btn-outline">次要轮廓按钮</button>
          <button class="btn btn-secondary">次要填充按钮</button>
          <button class="btn btn-ghost">幽灵按钮</button>
          <button class="btn btn-danger" @click=${this.triggerConfirmDemo}>触发二次确认弹窗</button>
        </div>
        <div class="row-gap">
          <span class="badge st-neutral">草稿 / 中性</span>
          <span class="badge st-ai ai-flow">AI 执行中</span>
          <span class="badge st-info">自动测试中</span>
          <span class="badge st-warn">待人工确认</span>
          <span class="badge st-ok">已通过 / 已上线</span>
          <span class="badge st-err">失败待修复</span>
        </div>
      </div>

      <div class="grid-2" style="margin-bottom:20px;">
        <div class="card card-pad stack-md">
          <h2 class="section-title">统一空状态引导（mx-empty-state）</h2>
          <mx-empty-state
            compact
            icon="sparkles"
            title="暂无运行中的研发需求"
            description="提交业务目标后，AI 将按项目既定企业级风格自动完成编码与预览构建。"
            actionLabel="体验引导按钮"
            @action=${() => appState.showToast('触发了空态主行动按钮', 'info')}
          ></mx-empty-state>
        </div>

        <div class="card card-pad stack-md">
          <h2 class="section-title">统一加载骨架屏（.skeleton）</h2>
          <div class="stack-sm">
            <div class="skeleton" style="height:18px;width:45%;"></div>
            <div class="skeleton" style="height:14px;width:85%;"></div>
            <div class="skeleton" style="height:14px;width:70%;"></div>
            <div class="skeleton" style="height:64px;width:100%;margin-top:4px;"></div>
          </div>
        </div>
      </div>

      <div style="margin-bottom:20px;">
        <mx-status-stepper status="reviewing"></mx-status-stepper>
      </div>

      <div class="grid-2" style="margin-bottom:20px;">
        <mx-log-viewer .logs=${SAMPLE_LOGS} running></mx-log-viewer>
        <mx-diff-viewer branch="matrix/req-101"></mx-diff-viewer>
      </div>

      <mx-device-preview url="/api/health" title="组件预览框示例"></mx-device-preview>
    `;
  }
}
