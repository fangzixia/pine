import { LitElement, html } from 'lit';
import { customElement } from 'lit/decorators.js';
import type { JobLog } from '../api/client';
import { mxBadgeStyles, mxBaseStyles, mxButtonStyles, mxCardStyles } from '../styles/primitives';
import '../components/mx-charts';
import '../components/mx-status-stepper';
import '../components/mx-log-viewer';
import '../components/mx-diff-viewer';
import '../components/mx-device-preview';

const SAMPLE_LOGS: JobLog[] = [
  { id: 1, job_id: 'demo', ts: '', kind: 'ai', text: '✦ 正在分析需求与仓库 AGENTS.md 编码规范...' },
  { id: 2, job_id: 'demo', ts: '', kind: 'cmd', text: '$ git checkout -b matrix/req-101' },
  { id: 3, job_id: 'demo', ts: '', kind: 'edit', text: '已通过工具调用写入接口路由与 Lit 3 视图组件' },
  { id: 4, job_id: 'demo', ts: '', kind: 'ok', text: '✓ go test ./... -> 全部通过 (100%)' },
];

/**
 * UI 组件规范画廊视图（/dev/components）。
 */
@customElement('mx-dev-components-view')
export class MxDevComponentsView extends LitElement {
  static override styles = [mxBaseStyles, mxCardStyles, mxButtonStyles, mxBadgeStyles];

  override render() {
    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">Matrix UI 组件与视觉规范预览</h1>
          <p class="page-subtitle">验证 Studio Light / Dark 令牌、BrandTile、图表、步骤条与终端日志组件</p>
        </div>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <h2 class="section-title">按钮与状态徽章</h2>
        <div style="display:flex;gap:8px;flex-wrap:wrap;margin-bottom:14px;">
          <button class="btn btn-primary">主要按钮</button>
          <button class="btn btn-ai">AI 触发按钮</button>
          <button class="btn btn-secondary">次要按钮</button>
          <button class="btn btn-ghost">幽灵按钮</button>
          <button class="btn btn-danger">危险操作</button>
        </div>
        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          <span class="badge badge-neutral">草稿</span>
          <span class="badge badge-ai ai-flow">AI 编码中</span>
          <span class="badge badge-info">自动测试中</span>
          <span class="badge badge-primary">待验收评审</span>
          <span class="badge badge-success">已上线</span>
          <span class="badge badge-danger">失败待修复</span>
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
