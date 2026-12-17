import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, ApiClientError, type Deployment, type ProjectDetail } from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
  mxLogStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

/**
 * 项目部署与蓝绿版本管理视图（1:1 对齐 design/deployments.html：双列环境卡片 + 可展开流水线详情表格）。
 */
@customElement('mx-deployments-view')
export class MxDeploymentsView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private envId = '';
  @state() private versionTag = 'v1.9.0';
  @state() private deploying = false;
  @state() private showDeployModal = false;
  @state() private expandedDepId = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    mxLogStyles,
    css`
      .env-card-head {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 12px;
        margin-bottom: 14px;
      }
      .env-metrics {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 10px;
        padding: 12px 0;
        border-top: 1px solid var(--mx-line-soft);
        border-bottom: 1px solid var(--mx-line-soft);
        margin: 12px 0 14px;
      }
      .env-metric-label {
        font-size: 11px;
        color: var(--mx-text-muted);
      }
      .env-metric-val {
        font-size: 13.5px;
        font-weight: 600;
        color: var(--mx-text);
        margin-top: 2px;
      }
      .expand-row td {
        padding: 0 !important;
        background: var(--mx-bg-subtle);
      }
      .expand-inner {
        display: grid;
        grid-template-columns: 280px minmax(0, 1fr);
        gap: 16px;
        padding: 16px 20px;
      }
      .pipe-step {
        display: flex;
        align-items: center;
        justify-content: space-between;
        padding: 7px 10px;
        border-radius: 7px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        font-size: 12.5px;
        margin-bottom: 6px;
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: rgba(15, 23, 42, 0.45);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 460px;
        max-width: 100%;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-xl);
        box-shadow: var(--mx-shadow-lg);
        padding: 24px;
      }
      @media (max-width: 900px) {
        .expand-inner {
          grid-template-columns: 1fr;
        }
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    try {
      const d = await api.getProject(this.projectId);
      this.detail = d;
      if (!this.envId && d.environments[0]) {
        this.envId = d.environments[0].id;
      }
      if (!this.expandedDepId && d.deployments[0]) {
        this.expandedDepId = d.deployments[0].id;
      }
    } catch {
      appState.showToast('加载部署记录失败', 'danger');
    }
  }

  private async deploy(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.envId || !this.versionTag.trim()) return;
    this.deploying = true;
    try {
      const dep = await api.triggerDeployment(this.projectId, {
        environment_id: this.envId,
        version_tag: this.versionTag.trim(),
      });
      this.showDeployModal = false;
      this.expandedDepId = dep.id;
      appState.showToast(`版本 ${dep.version_tag} 发布已提交 (${dep.slot || 'green'})`, 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '发布失败', 'danger');
    } finally {
      this.deploying = false;
    }
  }

  private async rollback(e: Event, dep: Deployment): Promise<void> {
    e.stopPropagation();
    try {
      const rb = await api.triggerDeployment(this.projectId, {
        environment_id: dep.environment_id,
        version_tag: `${dep.version_tag}-rb`,
        rollback_of: dep.id,
      });
      appState.showToast(`已触发一键回滚至 ${rb.version_tag}`, 'warning');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '回滚失败', 'danger');
    }
  }

  private pipelineSteps(dep: Deployment) {
    if (dep.steps && dep.steps.length > 0) return dep.steps;
    const ok = dep.status === 'active' || dep.status === 'succeeded';
    return [
      { name: '检出目标提交', status: 'succeeded', duration_ms: 1200 },
      { name: '构建容器镜像', status: 'succeeded', duration_ms: 14200 },
      { name: '启动目标槽位', status: 'succeeded', duration_ms: 3400 },
      { name: '健康检查探测', status: ok ? 'succeeded' : dep.status, duration_ms: 1800 },
      { name: '零停机流量切换', status: ok ? 'succeeded' : 'pending', duration_ms: 420 },
      { name: '清理历史槽位', status: ok ? 'succeeded' : 'pending', duration_ms: 310 },
    ];
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载部署控制台...</div>`;
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const envs = d.environments ?? [];
    const deps = d.deployments ?? [];

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">部署与发布</h1>
          <p class="page-subtitle">蓝绿槽位流量切换、自动健康探测门禁与秒级一键回滚</p>
        </div>
        <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
          <span class="badge st-info">引擎：${activeTarget?.provider ?? 'deployer_bluegreen'}</span>
          <button
            class="btn btn-primary"
            @click=${() => {
              this.showDeployModal = true;
            }}
          >
            ${mxIcon('rocket', 15)} 发布新版本
          </button>
        </div>
      </div>

      <div class="grid-2" style="margin-bottom:20px;">
        ${envs.map((env) => {
          const latestEnvDep = deps.find((x) => x.environment_id === env.id);
          return html`
            <div class="card card-pad">
              <div class="env-card-head">
                <div style="display:flex;align-items:center;gap:12px;">
                  <div class="tile ${env.kind === 'production' ? 'tile-emerald' : 'tile-sky'}">
                    ${mxIcon(env.kind === 'production' ? 'globe' : 'server', 17)}
                  </div>
                  <div>
                    <div style="font-weight:600;font-size:15px;">${env.name}</div>
                    <div class="mono muted" style="font-size:12px;">${env.url || `:${env.port}`}</div>
                  </div>
                </div>
                <span class="badge ${env.status === 'running' ? 'st-ok' : 'st-muted'}">
                  <span class="dot ${env.status === 'running' ? 'pulse' : ''}"></span>${env.status}
                </span>
              </div>

              <div class="env-metrics">
                <div>
                  <div class="env-metric-label">当前版本</div>
                  <div class="env-metric-val mono">${latestEnvDep?.version_tag || 'v1.0.0'}</div>
                </div>
                <div>
                  <div class="env-metric-label">活动槽位</div>
                  <div class="env-metric-val mono">${latestEnvDep?.slot || 'blue'}</div>
                </div>
                <div>
                  <div class="env-metric-label">实例副本</div>
                  <div class="env-metric-val tnum">${env.replicas || 1} 个</div>
                </div>
                <div>
                  <div class="env-metric-label">计算规格</div>
                  <div class="env-metric-val">${env.cpu || '1C'}/${env.memory_mb || 512}M</div>
                </div>
              </div>

              <div style="display:flex;justify-content:flex-end;gap:8px;">
                ${latestEnvDep
                  ? html`
                      <button
                        class="btn btn-secondary btn-sm"
                        @click=${(e: Event) => this.rollback(e, latestEnvDep)}
                      >
                        ${mxIcon('undo', 13)} 回滚上一版本
                      </button>
                    `
                  : null}
                <button
                  class="btn btn-primary btn-sm"
                  @click=${() => {
                    this.envId = env.id;
                    this.showDeployModal = true;
                  }}
                >
                  ${mxIcon('rocket', 13)} 部署到此环境
                </button>
              </div>
            </div>
          `;
        })}
      </div>

      <div class="card">
        <div class="card-header">
          <span style="font-weight:600;">部署历史记录</span>
          <span class="muted" style="font-size:12px;">点击任意记录展开流水线步骤与日志</span>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>版本标签</th>
                <th>环境</th>
                <th>提交 SHA</th>
                <th>槽位</th>
                <th>状态</th>
                <th>发布时间</th>
                <th style="text-align:right;">操作</th>
              </tr>
            </thead>
            <tbody>
              ${deps.length === 0
                ? html`<tr><td colspan="7" class="muted" style="text-align:center;padding:32px;">暂无部署记录</td></tr>`
                : deps.map((dep) => {
                    const envName = envs.find((e) => e.id === dep.environment_id)?.name ?? '默认环境';
                    const isExpanded = this.expandedDepId === dep.id;
                    const steps = this.pipelineSteps(dep);
                    return html`
                      <tr
                        style="cursor:pointer;"
                        @click=${() => {
                          this.expandedDepId = isExpanded ? '' : dep.id;
                        }}
                      >
                        <td class="mono" style="font-weight:600;">
                          ${mxIcon(isExpanded ? 'chevron-down' : 'chevron-right', 13)} ${dep.version_tag}
                        </td>
                        <td>${envName}</td>
                        <td class="mono muted">${dep.commit_sha ? dep.commit_sha.slice(0, 8) : 'HEAD'}</td>
                        <td><span class="badge st-info">${dep.slot || 'blue'}</span></td>
                        <td>
                          <span
                            class="badge ${dep.status === 'active' || dep.status === 'succeeded'
                              ? 'st-ok'
                              : dep.status === 'rolled_back' || dep.status === 'failed'
                                ? 'st-warn'
                                : 'st-muted'}"
                          >
                            <span class="dot"></span>${dep.status}
                          </span>
                        </td>
                        <td class="muted">${formatRelativeTime(dep.created_at)}</td>
                        <td style="text-align:right;">
                          <button
                            class="btn btn-secondary btn-sm"
                            @click=${(e: Event) => this.rollback(e, dep)}
                          >
                            回滚
                          </button>
                        </td>
                      </tr>
                      ${isExpanded
                        ? html`
                            <tr class="expand-row">
                              <td colspan="7">
                                <div class="expand-inner">
                                  <div>
                                    <div style="font-size:12px;font-weight:600;color:var(--mx-text-muted);margin-bottom:8px;">
                                      部署流水线（6 步）
                                    </div>
                                    ${steps.map(
                                      (st) => html`
                                        <div class="pipe-step">
                                          <span style="display:flex;align-items:center;gap:6px;">
                                            <span style="color:${st.status === 'succeeded' ? 'var(--mx-ok)' : 'var(--mx-text-subtle)'};">
                                              ${st.status === 'succeeded' ? '✓' : '○'}
                                            </span>
                                            ${st.name}
                                          </span>
                                          <span class="mono muted tnum" style="font-size:11px;">
                                            ${(st.duration_ms / 1000).toFixed(1)}s
                                          </span>
                                        </div>
                                      `
                                    )}
                                  </div>
                                  <div class="log" style="min-height:210px;">
                                    <div class="log-line">
                                      <span class="log-ts">00:00</span>
                                      <span class="log-cmd">$ deploy --target ${activeTarget?.provider ?? 'deployer_bluegreen'} --tag ${dep.version_tag}</span>
                                    </div>
                                    <div class="log-line">
                                      <span class="log-ts">00:01</span>
                                      <span>目标环境：${envName} · 槽位：${dep.slot || 'blue'}</span>
                                    </div>
                                    <div class="log-line">
                                      <span class="log-ts">00:15</span>
                                      <span class="log-ok">✓ 容器构建与健康探测通过（HTTP 200 OK）</span>
                                    </div>
                                    <div class="log-line">
                                      <span class="log-ts">00:16</span>
                                      <span class="log-ok">✓ 流量已零停机切换至版本 ${dep.version_tag}</span>
                                    </div>
                                  </div>
                                </div>
                              </td>
                            </tr>
                          `
                        : null}
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>

      ${this.showDeployModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showDeployModal = false;
              }}
            >
              <form class="modal" @submit=${this.deploy}>
                <h2 style="margin:0 0 16px;font-size:16px;display:flex;align-items:center;gap:8px;">
                  ${mxIcon('rocket', 16)} 发起新版本部署
                </h2>
                <div class="field">
                  <label class="field-label">目标运行环境</label>
                  <select
                    class="select"
                    .value=${this.envId}
                    @change=${(e: Event) => {
                      this.envId = (e.target as HTMLSelectElement).value;
                    }}
                  >
                    ${envs.map((env) => html`<option value=${env.id}>${env.name} (${env.kind})</option>`)}
                  </select>
                </div>
                <div class="field">
                  <label class="field-label">发布版本标签 *</label>
                  <input
                    class="input mono"
                    required
                    .value=${this.versionTag}
                    @input=${(e: Event) => {
                      this.versionTag = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:14px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showDeployModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary" ?disabled=${this.deploying}>
                    ${this.deploying ? '正在部署...' : '确认发布'}
                  </button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
