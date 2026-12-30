import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type JobLog,
  type ProjectExport,
  type ProjectExportCapabilities,
} from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
  pineLogStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/ui/pine-checkbox';

/**
 * 项目导出面板（嵌入「高级设置」）：
 * 按平台托管归属分流展示可导出资产（平台托管源码、需求列表、平台托管数据），
 * 支持勾选导出模块、异步任务实时进度订阅与 24h 归档下载。
 */
@customElement('pine-project-export-panel')
export class PineProjectExportPanel extends LitElement {
  /** 当前项目 ID */
  @property({ type: String }) projectId = '';
  /** 在「高级设置」中的区块序号 */
  @property({ type: Number }) sectionNumber = 5;

  @state() private loading = true;
  @state() private submitting = false;
  @state() private exports: ProjectExport[] = [];
  @state() private capabilities: ProjectExportCapabilities | null = null;

  @state() private includeSource = true;
  @state() private includeRequirements = true;
  @state() private includeData = true;
  @state() private optionsInitialized = false;

  @state() private activeJobId = '';
  @state() private activeLogs: JobLog[] = [];
  @state() private activeProgress = 0;

  private stopSSE: (() => void) | null = null;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    pineLogStyles,
    css`
      .section-num {
        width: 24px;
        height: 24px;
        border-radius: 50%;
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-size: 12px;
        font-weight: 700;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        flex-shrink: 0;
      }
      .section-title-wrap {
        display: flex;
        align-items: center;
        gap: 10px;
      }
      .asset-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 12px;
        margin-bottom: 18px;
      }
      @media (max-width: 900px) {
        .asset-grid {
          grid-template-columns: 1fr;
        }
      }
      .asset-option {
        display: flex;
        flex-direction: column;
        gap: 8px;
        padding: 14px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        cursor: pointer;
        transition: border-color 0.14s ease, background 0.14s ease;
      }
      .asset-option.checked {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
      }
      .asset-option.disabled {
        cursor: not-allowed;
        opacity: 0.72;
        background: var(--pine-surface-subtle);
      }
      .asset-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
      }
      .asset-check {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        font-weight: 600;
        font-size: 13.5px;
        color: var(--pine-text);
      }
      .asset-meta {
        font-size: 12px;
        color: var(--pine-text-muted);
        display: flex;
        flex-wrap: wrap;
        gap: 6px;
        align-items: center;
      }
      .progress-box {
        margin-bottom: 18px;
        padding: 14px 16px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-surface-subtle);
      }
      .progress-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        margin-bottom: 8px;
        font-size: 13px;
        font-weight: 600;
      }
      .progress-track {
        height: 6px;
        border-radius: 999px;
        background: var(--pine-border);
        overflow: hidden;
        margin-bottom: 10px;
      }
      .progress-fill {
        height: 100%;
        background: var(--pine-primary);
        border-radius: 999px;
        transition: width 0.25s ease;
      }
      .mini-logs {
        max-height: 150px;
        overflow-y: auto;
        font-size: 12px;
        display: flex;
        flex-direction: column;
        gap: 4px;
      }
      .mini-log-line {
        display: flex;
        gap: 8px;
        color: var(--pine-text-muted);
        line-height: 1.45;
      }
      .mini-log-line.ok {
        color: var(--pine-success);
      }
      .mini-log-line.err {
        color: var(--pine-danger);
      }
      .history-list {
        display: flex;
        flex-direction: column;
        gap: 10px;
      }
      .history-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 14px;
        border-radius: var(--pine-radius-md);
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        flex-wrap: wrap;
      }
      .history-main {
        display: flex;
        flex-direction: column;
        gap: 5px;
        min-width: 0;
        flex: 1;
      }
      .history-top {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .history-sub {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
        font-size: 12px;
        color: var(--pine-text-muted);
      }
      .err-inline {
        font-size: 12px;
        color: var(--pine-danger);
      }
    `,
  ];

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.stopSSE?.();
    this.stopSSE = null;
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      this.optionsInitialized = false;
      this.stopSSE?.();
      this.stopSSE = null;
      this.activeJobId = '';
      this.activeLogs = [];
      this.activeProgress = 0;
      void this.refresh();
    }
  }

  /** 刷新本项目可导出资产状态与最近导出记录列表。 */
  async refresh(): Promise<void> {
    if (!this.projectId) return;
    try {
      const res = await api.listProjectExports(this.projectId);
      this.capabilities = res.capabilities;
      this.exports = res.exports ?? [];
      const hasManagedData = (res.capabilities.managed_resources ?? []).length > 0;
      if (!this.optionsInitialized) {
        this.includeSource = res.capabilities.source_managed;
        this.includeRequirements = true;
        this.includeData = hasManagedData;
        this.optionsInitialized = true;
      } else {
        if (!res.capabilities.source_managed) this.includeSource = false;
        if (!hasManagedData) this.includeData = false;
      }

      const running = this.exports.find((item) => item.status === 'queued' || item.status === 'running');
      if (running?.job_id && running.job_id !== this.activeJobId) {
        this.attachJobStream(running.job_id);
      }
    } catch {
      // 无权限或加载异常由外层视图处理
    } finally {
      this.loading = false;
    }
  }

  private attachJobStream(jobId: string): void {
    this.stopSSE?.();
    this.stopSSE = null;
    this.activeJobId = jobId;
    this.activeLogs = [];
    this.activeProgress = 10;

    void api
      .getJob(jobId, 0)
      .then((detail) => {
        if (this.activeJobId !== jobId) return;
        this.activeLogs = detail.logs ?? [];
        this.activeProgress = detail.job.progress ?? 10;
        if (detail.job.status === 'running' || detail.job.status === 'queued') {
          this.stopSSE = api.subscribeJobEvents(
            jobId,
            (log) => {
              if (!this.activeLogs.some((item) => item.id === log.id)) {
                this.activeLogs = [...this.activeLogs, log];
              }
              if (this.activeProgress < 92) {
                this.activeProgress = Math.min(92, this.activeProgress + 12);
              }
            },
            (doneJob) => {
              this.activeProgress = doneJob.status === 'succeeded' ? 100 : this.activeProgress;
              this.activeJobId = '';
              this.stopSSE = null;
              if (doneJob.status === 'succeeded') {
                appState.showToast('项目导出完成，可直接下载 ZIP', 'success');
              } else {
                appState.showToast(doneJob.last_error || '项目导出失败', 'danger');
              }
              void this.refresh();
            },
            () => {
              this.stopSSE = null;
              void this.refresh();
            }
          );
        } else {
          this.activeJobId = '';
          void this.refresh();
        }
      })
      .catch(() => {
        this.activeJobId = '';
      });
  }

  private async startExport(): Promise<void> {
    if (!this.projectId || this.submitting) return;
    if (!this.includeSource && !this.includeRequirements && !this.includeData) {
      appState.showToast('请至少勾选一项要导出的内容', 'warning');
      return;
    }
    this.submitting = true;
    try {
      const res = await api.createProjectExport(this.projectId, {
        include_source: this.includeSource,
        include_requirements: this.includeRequirements,
        include_data: this.includeData,
      });
      this.exports = [res.export, ...this.exports];
      appState.showToast('已创建导出任务，正在后台打包', 'info');
      if (res.job_id) {
        this.attachJobStream(res.job_id);
      }
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '发起项目导出失败', 'danger');
    } finally {
      this.submitting = false;
    }
  }

  private formatBytes(bytes: number): string {
    if (!bytes || bytes <= 0) return '0 B';
    const units = ['B', 'KB', 'MB', 'GB'];
    let value = bytes;
    let idx = 0;
    while (value >= 1024 && idx < units.length - 1) {
      value /= 1024;
      idx++;
    }
    return `${value >= 10 || idx === 0 ? value.toFixed(0) : value.toFixed(1)} ${units[idx]}`;
  }

  private formatExpiry(expiresAt?: string): string {
    if (!expiresAt) return '';
    const diffMs = new Date(expiresAt).getTime() - Date.now();
    if (Number.isNaN(diffMs) || diffMs <= 0) return '已过期';
    const hours = Math.ceil(diffMs / (60 * 60 * 1000));
    return `${hours}h 后自动清理`;
  }

  private renderStatusBadge(exp: ProjectExport) {
    switch (exp.status) {
      case 'queued':
        return html`<span class="badge st-info"><span class="dot"></span>排队中</span>`;
      case 'running':
        return html`<span class="badge st-ai"><span class="dot pulse"></span>打包中</span>`;
      case 'succeeded':
        return html`<span class="badge st-ok"><span class="dot"></span>可下载</span>`;
      case 'expired':
        return html`<span class="badge st-muted">已过期清理</span>`;
      default:
        return html`<span class="badge st-err"><span class="dot"></span>失败</span>`;
    }
  }

  private renderOptionBadges(exp: ProjectExport) {
    const items: string[] = [];
    if (exp.options.include_source) items.push('源码');
    if (exp.options.include_requirements) items.push('需求列表');
    if (exp.options.include_data) items.push('托管数据');
    return items.map((label) => html`<span class="badge st-neutral">${label}</span>`);
  }

  override render() {
    const caps = this.capabilities;
    const sourceManaged = Boolean(caps?.source_managed);
    const managedResources = caps?.managed_resources ?? [];
    const externalResources = caps?.external_resources ?? [];
    const hasManagedData = managedResources.length > 0;
    const anySelected = this.includeSource || this.includeRequirements || this.includeData;
    const hasActiveTask = Boolean(this.activeJobId);

    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>项目导出</h2>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            ?disabled=${this.loading || this.submitting || hasActiveTask || !anySelected}
            @click=${this.startExport}
          >
            ${pineIcon('download', 13)}
            ${this.submitting ? '提交中...' : hasActiveTask ? '打包中...' : '开始导出'}
          </button>
        </div>

        <div class="asset-grid">
          <div
            class="asset-option ${sourceManaged ? (this.includeSource ? 'checked' : '') : 'disabled'}"
          >
            <div class="asset-head">
              <pine-checkbox
                label="项目源码"
                ?checked=${sourceManaged && this.includeSource}
                ?disabled=${!sourceManaged}
                @change=${(e: CustomEvent<{ checked: boolean }>) => {
                  this.includeSource = e.detail.checked;
                }}
              ></pine-checkbox>
              <span class="badge ${sourceManaged ? 'st-ok' : 'st-muted'}">
                ${sourceManaged ? '平台托管' : '外部仓库 · 跳过'}
              </span>
            </div>
            <div class="asset-meta">
              ${sourceManaged
                ? html`<span>含 <code class="mono">.git</code> 提交历史</span>`
                : html`<span>仅在清单记录外部仓库地址</span>`}
            </div>
          </div>

          <div class="asset-option ${this.includeRequirements ? 'checked' : ''}">
            <div class="asset-head">
              <pine-checkbox
                label="需求列表"
                ?checked=${this.includeRequirements}
                @change=${(e: CustomEvent<{ checked: boolean }>) => {
                  this.includeRequirements = e.detail.checked;
                }}
              ></pine-checkbox>
              <span class="badge st-info tnum">${caps?.requirement_count ?? 0} 条</span>
            </div>
            <div class="asset-meta">
              <span>Markdown + JSON + 需求附件</span>
            </div>
          </div>

          <div
            class="asset-option ${hasManagedData ? (this.includeData ? 'checked' : '') : 'disabled'}"
          >
            <div class="asset-head">
              <pine-checkbox
                label="平台托管数据"
                ?checked=${hasManagedData && this.includeData}
                ?disabled=${!hasManagedData}
                @change=${(e: CustomEvent<{ checked: boolean }>) => {
                  this.includeData = e.detail.checked;
                }}
              ></pine-checkbox>
              <span class="badge ${hasManagedData ? 'st-ok' : 'st-muted'}">
                ${hasManagedData ? `${managedResources.length} 项托管` : '无托管实例'}
              </span>
            </div>
            <div class="asset-meta">
              ${hasManagedData
                ? managedResources.map(
                    (r) => html`<span class="badge st-neutral mono">${r.engine}</span>`
                  )
                : externalResources.length > 0
                  ? html`<span>${externalResources.length} 项外部实例已跳过</span>`
                  : html`<span>PG / Redis / MinIO</span>`}
            </div>
          </div>
        </div>

        ${hasActiveTask
          ? html`
              <div class="progress-box">
                <div class="progress-head">
                  <span style="display:inline-flex;align-items:center;gap:8px;">
                    <span class="dot pulse" style="background:var(--pine-primary);"></span>
                    正在打包项目导出归档
                  </span>
                  <span class="mono tnum" style="color:var(--pine-primary);">${this.activeProgress}%</span>
                </div>
                <div class="progress-track">
                  <div class="progress-fill" style="width:${Math.max(8, this.activeProgress)}%;"></div>
                </div>
                ${this.activeLogs.length > 0
                  ? html`
                      <div class="mini-logs mono">
                        ${this.activeLogs.slice(-8).map(
                          (l) => html`
                            <div class="mini-log-line ${l.kind === 'ok' ? 'ok' : l.kind === 'err' ? 'err' : ''}">
                              <span>${l.text}</span>
                            </div>
                          `
                        )}
                      </div>
                    `
                  : null}
              </div>
            `
          : null}

        ${this.exports.length === 0
          ? html`<pine-empty-state compact icon="download" title="暂无导出记录"></pine-empty-state>`
          : html`
              <div class="history-list">
                ${this.exports.slice(0, 10).map((exp) => {
                  const expired =
                    exp.status === 'expired' ||
                    (exp.expires_at ? new Date(exp.expires_at).getTime() <= Date.now() : false);
                  const canDownload = exp.status === 'succeeded' && !expired;
                  return html`
                    <div class="history-row">
                      <div class="history-main">
                        <div class="history-top">
                          ${this.renderStatusBadge(exp)}
                          <strong class="mono" style="font-size:12.5px;">
                            ${exp.filename || `export-${exp.id.slice(0, 8)}.zip`}
                          </strong>
                          ${this.renderOptionBadges(exp)}
                        </div>
                        <div class="history-sub">
                          <span>${formatRelativeTime(exp.created_at)}</span>
                          ${exp.size_bytes > 0
                            ? html`<span class="tnum">${this.formatBytes(exp.size_bytes)}</span>`
                            : null}
                          ${canDownload && exp.expires_at
                            ? html`<span>${this.formatExpiry(exp.expires_at)}</span>`
                            : null}
                          ${exp.error_message
                            ? html`<span class="err-inline">${exp.error_message}</span>`
                            : null}
                        </div>
                      </div>
                      ${canDownload
                        ? html`
                            <a
                              class="btn btn-secondary btn-sm"
                              href=${api.projectExportDownloadUrl(this.projectId, exp.id)}
                              download
                            >
                              ${pineIcon('download', 13)} 下载 ZIP
                            </a>
                          `
                        : null}
                    </div>
                  `;
                })}
              </div>
            `}
      </div>
    `;
  }
}
