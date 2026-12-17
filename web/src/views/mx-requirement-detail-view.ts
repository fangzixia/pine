import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type ActionDescriptor,
  type FileChange,
  type JobLog,
  type RequirementDetail,
  type RequirementStatus,
} from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
  mxLogStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import '../components/mx-status-stepper';
import '../components/mx-device-preview';
import '../components/mx-charts';

type DetailTab = 'spec' | 'dev' | 'test' | 'review' | 'deploy';

/**
 * 需求详情、AI 开发实时工作台与多设备预览验收视图（1:1 对齐 requirement-dev.html + requirement-review.html）。
 */
@customElement('mx-requirement-detail-view')
export class MxRequirementDetailView extends LitElement {
  @property({ type: String }) projectId = '';
  @property({ type: String }) requirementId = '';

  @state() private detail: RequirementDetail | null = null;
  @state() private logs: JobLog[] = [];
  @state() private tab: DetailTab = 'dev';
  @state() private selectedFileIdx = 0;
  @state() private followUpNote = '';
  @state() private reviewNote = '';
  @state() private busyAction = false;

  private stopSSE: (() => void) | null = null;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    mxLogStyles,
    css`
      .dev-grid {
        display: grid;
        grid-template-columns: minmax(0, 1fr) 320px;
        gap: 20px;
        align-items: start;
      }
      .review-grid {
        display: grid;
        grid-template-columns: minmax(0, 1fr) 340px;
        gap: 20px;
        align-items: start;
      }
      .col-stack {
        display: flex;
        flex-direction: column;
        gap: 18px;
        min-width: 0;
      }
      .diff-split {
        display: grid;
        grid-template-columns: 230px minmax(0, 1fr);
        min-height: 280px;
      }
      .diff-files {
        border-right: 1px solid var(--mx-line);
        background: var(--mx-bg-subtle);
        overflow-y: auto;
        max-height: 400px;
      }
      .diff-file-btn {
        width: 100%;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        padding: 9px 12px;
        border: none;
        border-bottom: 1px solid var(--mx-line-soft);
        background: transparent;
        text-align: left;
        cursor: pointer;
        font-size: 12px;
        color: var(--mx-text);
      }
      .diff-file-btn:hover {
        background: var(--mx-surface);
      }
      .diff-file-btn.active {
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
      }
      .diff-code {
        overflow: auto;
        max-height: 400px;
        font-family: var(--mx-font-mono);
        font-size: 12px;
        line-height: 1.65;
        background: var(--mx-surface);
      }
      .diff-line {
        display: flex;
        padding: 0 12px;
        white-space: pre;
      }
      .diff-line.add {
        background: rgba(16, 185, 129, 0.1);
        color: #065f46;
      }
      .diff-line.del {
        background: rgba(244, 63, 94, 0.1);
        color: #9f1239;
      }
      .diff-line.hunk {
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
      }
      .diff-ln {
        width: 38px;
        flex-shrink: 0;
        color: var(--mx-text-subtle);
        user-select: none;
      }
      .stats-2x2 {
        display: grid;
        grid-template-columns: repeat(2, minmax(0, 1fr));
        gap: 10px;
      }
      .stat-box {
        padding: 12px;
        border-radius: var(--mx-radius-md);
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
      }
      .composer {
        display: flex;
        gap: 10px;
        padding: 14px 16px;
        border-top: 1px solid var(--mx-line);
        background: var(--mx-bg-subtle);
        border-radius: 0 0 var(--mx-radius-lg) var(--mx-radius-lg);
      }
      .check-row {
        display: flex;
        align-items: flex-start;
        gap: 10px;
        padding: 11px 0;
        border-bottom: 1px solid var(--mx-line-soft);
        cursor: pointer;
      }
      .check-row:last-child {
        border-bottom: none;
      }
      .info-row {
        display: flex;
        justify-content: space-between;
        padding: 8px 0;
        border-bottom: 1px solid var(--mx-line-soft);
        font-size: 12.5px;
      }
      .info-row:last-child {
        border-bottom: none;
      }
      @media (max-width: 1080px) {
        .dev-grid,
        .review-grid,
        .diff-split {
          grid-template-columns: 1fr;
        }
        .diff-files {
          border-right: none;
          border-bottom: 1px solid var(--mx-line);
        }
      }
    `,
  ];

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    this.stopSSE?.();
    this.stopSSE = null;
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('requirementId') && this.requirementId) {
      this.stopSSE?.();
      this.stopSSE = null;
      void this.load(true);
    }
  }

  private async load(autoPickTab = false): Promise<void> {
    try {
      const d = await api.getRequirement(this.requirementId);
      this.detail = d;
      if (autoPickTab) {
        if (d.requirement.status === 'reviewing' || d.requirement.status === 'accepted') {
          this.tab = 'review';
        } else if (d.requirement.status === 'deployed') {
          this.tab = 'deploy';
        } else if (d.requirement.status === 'testing') {
          this.tab = 'test';
        } else {
          this.tab = 'dev';
        }
      }
      const jobId = d.active_job_id;
      if (jobId) {
        const jr = await api.getJob(jobId, 0);
        this.logs = jr.logs ?? [];
        if (jr.job.status === 'running' || jr.job.status === 'queued') {
          this.stopSSE?.();
          this.stopSSE = api.subscribeJobEvents(
            jobId,
            (log) => {
              if (!this.logs.some((x) => x.id === log.id)) {
                this.logs = [...this.logs, log];
              }
            },
            () => {
              void this.load(false);
            }
          );
        }
      }
    } catch {
      appState.showToast('加载需求详情失败', 'danger');
    }
  }

  private async handleAction(act: ActionDescriptor): Promise<void> {
    if (act.action === 'view_logs') {
      this.tab = 'dev';
      return;
    }
    const statusMap: Record<string, RequirementStatus> = {
      start_develop: 'developing',
      approve_plan: 'developing',
      revise_plan: 'planning',
      stop: 'cancelled',
      approve: 'accepted',
      reject: 'developing',
      deploy: 'deployed',
      ai_fix: 'developing',
    };
    const targetStatus = statusMap[act.action];
    if (!targetStatus) return;
    if (act.action === 'reject' && !this.reviewNote.trim()) {
      this.tab = 'review';
      appState.showToast('退回修改时请在右侧「验收反馈」中填写修改意见', 'warning');
      return;
    }
    await this.transition(targetStatus, this.reviewNote.trim(), act.label);
  }

  private async transition(target: RequirementStatus, note: string, label: string): Promise<void> {
    this.busyAction = true;
    try {
      const res = await api.transitionRequirement(this.requirementId, target, note);
      this.reviewNote = '';
      this.followUpNote = '';
      appState.showToast(`操作「${label}」成功`, 'success');
      await this.load(false);
      if (res.job_id) {
        this.tab = 'dev';
      }
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '操作失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async sendFollowUp(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.followUpNote.trim()) return;
    await this.transition('developing', this.followUpNote.trim(), '补充 AI 指令');
  }

  private async toggleCheck(itemId: string, confirmed: boolean): Promise<void> {
    try {
      await api.confirmCheckItem(itemId, confirmed);
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '更新验收项失败', 'danger');
    }
  }

  private renderDiff(fc: FileChange | undefined) {
    if (!fc) {
      return html`<div class="muted" style="padding:36px;text-align:center;">暂无代码变更 Diff</div>`;
    }
    const lines = (fc.patch || '// 无补丁详情').split('\n');
    return html`
      <div class="diff-code">
        ${lines.map((line, i) => {
          const cls = line.startsWith('@@')
            ? 'hunk'
            : line.startsWith('+') && !line.startsWith('+++')
              ? 'add'
              : line.startsWith('-') && !line.startsWith('---')
                ? 'del'
                : '';
          return html`
            <div class="diff-line ${cls}">
              <span class="diff-ln tnum">${i + 1}</span>
              <span>${line}</span>
            </div>
          `;
        })}
      </div>
    `;
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载需求工作台...</div>`;

    const r = d.requirement;
    const meta = requirementStatusMeta(r.status);
    const actions = d.actions ?? [];
    const runs = d.runs ?? [];
    const latestRun = runs[0];
    const fileChanges = d.file_changes ?? [];
    const checkItems = d.check_items ?? [];
    const reports = d.reports ?? [];
    const testRuns = d.test_runs ?? [];
    const deps = d.deployments ?? [];
    const latestTest = testRuns[0];
    const latestPreview =
      reports[0]?.preview_url || (r.status === 'reviewing' || r.status === 'accepted' ? `/preview/${r.id}` : '');
    const isRunning = Boolean(d.active_job_id) || r.status === 'developing';
    const confirmedCount = checkItems.filter((c) => c.confirmed).length;

    return html`
      <div class="page-header">
        <div>
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <button
              class="btn btn-ghost btn-sm"
              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
            >
              ${mxIcon('arrow-left', 14)} 返回看板
            </button>
            <span class="mono muted">#${r.seq_number}</span>
            <h1 class="page-title">${r.title}</h1>
            <span class="badge ${r.priority === 'P0' ? 'tag-p0' : r.priority === 'P1' ? 'tag-p1' : 'tag-p2'}">
              ${r.priority}
            </span>
            <span class="badge ${meta.tone === 'ai' ? 'st-ai' : meta.tone === 'success' ? 'st-ok' : meta.tone === 'warning' ? 'st-warn' : meta.tone === 'danger' ? 'st-err' : 'st-info'}">
              <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
            </span>
          </div>
          <p class="page-subtitle">${r.description || '暂无详细描述'}</p>
        </div>

        <div style="display:flex;gap:8px;flex-wrap:wrap;">
          ${actions.map(
            (act) => html`
              <button
                class="btn ${act.style === 'danger'
                  ? 'btn-danger'
                  : act.style === 'outline'
                    ? 'btn-secondary'
                    : 'btn-primary'}"
                ?disabled=${this.busyAction}
                @click=${() => this.handleAction(act)}
              >
                ${act.label}
              </button>
            `
          )}
        </div>
      </div>

      <div style="margin-bottom:18px;">
        <mx-status-stepper .status=${r.status}></mx-status-stepper>
      </div>

      <div style="display:flex;align-items:center;justify-content:space-between;border-bottom:1px solid var(--mx-line);margin-bottom:20px;flex-wrap:wrap;gap:12px;">
        <div class="tabs" style="border-bottom:none;">
          ${(
            [
              { k: 'spec', l: '需求说明', c: null },
              { k: 'dev', l: 'AI 开发', c: fileChanges.length || null },
              { k: 'test', l: '测试门禁', c: testRuns.length || null },
              { k: 'review', l: '预览与验收', c: checkItems.length || null },
              { k: 'deploy', l: '部署记录', c: deps.length || null },
            ] as const
          ).map(
            (t) => html`
              <button
                class="tab ${this.tab === t.k ? 'active' : ''}"
                @click=${() => {
                  this.tab = t.k;
                }}
              >
                ${t.l}
                ${t.c !== null ? html`<span class="count">${t.c}</span>` : null}
              </button>
            `
          )}
        </div>
        <div class="mono muted" style="font-size:12px;padding-bottom:8px;">
          ${mxIcon('git', 13)} ${r.branch_name} · 第 ${Math.max(1, r.current_round)} 轮
        </div>
      </div>

      ${this.tab === 'spec'
        ? html`
            <div class="grid-2">
              <div class="card card-pad">
                <div class="section-head"><h2>需求描述与实现计划</h2></div>
                <p style="font-size:13.5px;line-height:1.7;color:var(--mx-text);white-space:pre-wrap;">
                  ${r.description || '暂无需求描述'}
                </p>
                ${r.plan_markdown
                  ? html`<pre class="code-block" style="margin-top:14px;">${r.plan_markdown}</pre>`
                  : null}
              </div>
              <div class="card card-pad">
                <div class="section-head"><h2>验收标准</h2></div>
                ${checkItems.length === 0
                  ? html`<div class="muted" style="font-size:13px;">暂无预设验收标准</div>`
                  : checkItems.map(
                      (item) => html`
                        <div class="check-row" @click=${() => this.toggleCheck(item.id, !item.confirmed)}>
                          <span class="cb ${item.confirmed ? 'checked' : ''}">${item.confirmed ? '✓' : ''}</span>
                          <div style="flex:1;font-size:13px;">${item.title}</div>
                        </div>
                      `
                    )}
              </div>
            </div>
          `
        : null}

      ${this.tab === 'dev'
        ? html`
            <div class="dev-grid">
              <div class="col-stack">
                <div class="card ${isRunning ? 'ai-flow' : ''}">
                  <div class="card-header">
                    <div style="display:flex;align-items:center;gap:8px;">
                      <span class="tile tile-sm tile-violet">${mxIcon('terminal', 13)}</span>
                      <span style="font-weight:600;">AI 编码执行流</span>
                    </div>
                    <span class="badge ${isRunning ? 'st-ai' : 'st-ok'}">
                      <span class="dot ${isRunning ? 'pulse' : ''}"></span>
                      ${isRunning ? '执行中' : '已就绪'}
                    </span>
                  </div>
                  <div class="log" style="border-radius:0;min-height:240px;max-height:340px;">
                    ${this.logs.length === 0
                      ? html`<div class="log-line"><span class="log-dim">暂无日志，点击右上角操作启动 AI 编码</span></div>`
                      : this.logs.map(
                          (l) => html`
                            <div class="log-line">
                              <span class="log-ts">${l.ts.slice(11, 19) || '--:--:--'}</span>
                              <span
                                class="${l.kind === 'error'
                                  ? 'log-err'
                                  : l.kind === 'tool'
                                    ? 'log-tool'
                                    : l.kind === 'cmd'
                                      ? 'log-cmd'
                                      : l.kind === 'success'
                                        ? 'log-ok'
                                        : ''}"
                                >${l.text}</span
                              >
                            </div>
                          `
                        )}
                    ${isRunning
                      ? html`<div class="log-line"><span class="log-dim">AI 思考与写入中</span><span class="caret"></span></div>`
                      : null}
                  </div>
                  <form class="composer" @submit=${this.sendFollowUp}>
                    <input
                      class="input"
                      style="flex:1;"
                      placeholder="向 AI 发送补充指令（如：补充边界条件单测并重新运行门禁）..."
                      .value=${this.followUpNote}
                      @input=${(e: Event) => {
                        this.followUpNote = (e.target as HTMLInputElement).value;
                      }}
                    />
                    <button class="btn btn-primary btn-sm" ?disabled=${this.busyAction || !this.followUpNote.trim()}>
                      ${mxIcon('arrow-up', 13)} 发送指令
                    </button>
                  </form>
                </div>

                <div class="card">
                  <div class="card-header">
                    <span style="font-weight:600;">代码变更 Diff（${fileChanges.length} 个文件）</span>
                    <span class="mono muted" style="font-size:12px;">${r.latest_commit_sha || r.branch_name}</span>
                  </div>
                  <div class="diff-split">
                    <div class="diff-files">
                      ${fileChanges.length === 0
                        ? html`<div class="muted" style="padding:18px;font-size:12px;">暂无变更文件</div>`
                        : fileChanges.map(
                            (fc, idx) => html`
                              <button
                                class="diff-file-btn ${this.selectedFileIdx === idx ? 'active' : ''}"
                                @click=${() => {
                                  this.selectedFileIdx = idx;
                                }}
                              >
                                <span class="mono truncate">${fc.path}</span>
                                <span class="tnum" style="font-size:11px;flex-shrink:0;">
                                  <span style="color:var(--mx-ok);">+${fc.additions}</span>
                                  <span style="color:var(--mx-err);margin-left:3px;">-${fc.deletions}</span>
                                </span>
                              </button>
                            `
                          )}
                    </div>
                    ${this.renderDiff(fileChanges[this.selectedFileIdx])}
                  </div>
                </div>
              </div>

              <div class="col-stack">
                <div class="card card-pad">
                  <div class="section-head"><h2>本轮统计</h2></div>
                  <div class="stats-2x2">
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">执行轮次</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;">
                        ${Math.max(1, r.current_round)}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">工具调用</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;">
                        ${latestRun?.tool_calls ?? 0}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">新增代码行</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;color:var(--mx-ok);">
                        +${latestRun?.additions ?? fileChanges.reduce((a, b) => a + b.additions, 0)}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">删除代码行</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;color:var(--mx-err);">
                        -${latestRun?.deletions ?? fileChanges.reduce((a, b) => a + b.deletions, 0)}
                      </div>
                    </div>
                  </div>
                </div>

                <div class="card card-pad">
                  <div class="section-head"><h2>需求元信息</h2></div>
                  <div class="info-row">
                    <span class="muted">研发分支</span>
                    <span class="mono">${r.branch_name}</span>
                  </div>
                  <div class="info-row">
                    <span class="muted">执行模型</span>
                    <span class="mono">${latestRun?.llm_model || '默认路由'}</span>
                  </div>
                  <div class="info-row">
                    <span class="muted">最新提交</span>
                    <span class="mono">${r.latest_commit_sha ? r.latest_commit_sha.slice(0, 8) : '待提交'}</span>
                  </div>
                  <div class="info-row">
                    <span class="muted">更新时间</span>
                    <span>${formatRelativeTime(r.updated_at)}</span>
                  </div>
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'test'
        ? html`
            <div class="grid-2">
              <div class="card card-pad">
                <div class="section-head"><h2>自动化测试门禁记录</h2></div>
                ${testRuns.length === 0
                  ? html`<div class="muted" style="font-size:13px;padding:18px 0;">暂无测试运行记录</div>`
                  : testRuns.map(
                      (tr) => html`
                        <div class="info-row">
                          <div>
                            <strong>第 ${tr.attempt} 次测试</strong>
                            <div class="muted" style="font-size:11.5px;">
                              ${tr.passed}/${tr.total} 用例通过 · ${Math.round(tr.duration_ms / 1000)}s
                            </div>
                          </div>
                          <span class="badge ${tr.status === 'passed' ? 'st-ok' : tr.status === 'failed' ? 'st-err' : 'st-ai'}">
                            ${tr.status}
                          </span>
                        </div>
                      `
                    )}
              </div>
              <div class="card card-pad" style="display:flex;align-items:center;justify-content:center;gap:24px;">
                <mx-donut-chart
                  .segments=${latestTest
                    ? [
                        { value: Math.max(1, latestTest.passed), color: '#10b981' },
                        { value: Math.max(0, latestTest.failed), color: '#f43f5e' },
                      ]
                    : [{ value: 1, color: '#e2e8f0' }]}
                  .size=${130}
                  .stroke=${14}
                >
                  <div class="tnum" style="font-size:20px;font-weight:700;">
                    ${latestTest && latestTest.total > 0
                      ? `${Math.round((latestTest.passed / latestTest.total) * 100)}%`
                      : '—'}
                  </div>
                  <div class="muted" style="font-size:11px;">通过率</div>
                </mx-donut-chart>
                <div>
                  <div style="font-weight:600;font-size:15px;">门禁健康度</div>
                  <div class="muted" style="font-size:12.5px;margin-top:4px;">
                    ${latestTest ? `最新一次共执行 ${latestTest.total} 项测试，失败 ${latestTest.failed} 项` : '等待测试执行'}
                  </div>
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'review'
        ? html`
            <div class="review-grid">
              <div class="col-stack">
                <mx-device-preview .url=${latestPreview} .title=${r.title}></mx-device-preview>

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>AI 变更说明</h2>
                    <span class="badge st-ai">第 ${Math.max(1, r.current_round)} 轮</span>
                  </div>
                  <div style="font-size:13.5px;line-height:1.7;color:var(--mx-text);">
                    ${reports[0]?.ai_change_summary ||
                    latestRun?.summary ||
                    '已完成代码变更与自动化测试门禁验证，请在上方多设备预览窗口中检查交互细节。'}
                  </div>
                </div>
              </div>

              <div class="col-stack">
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>验收清单</h2>
                    <span class="badge st-info tnum">${confirmedCount}/${checkItems.length}</span>
                  </div>
                  ${checkItems.length === 0
                    ? html`<div class="muted" style="font-size:12.5px;">暂无验收清单</div>`
                    : checkItems.map(
                        (item) => html`
                          <div class="check-row" @click=${() => this.toggleCheck(item.id, !item.confirmed)}>
                            <span class="cb ${item.confirmed ? 'checked' : ''}">${item.confirmed ? '✓' : ''}</span>
                            <div style="flex:1;min-width:0;">
                              <div style="font-size:13px;font-weight:500;${item.confirmed ? 'text-decoration:line-through;color:var(--mx-text-muted);' : ''}">
                                ${item.title}
                              </div>
                              <div class="muted" style="font-size:11.5px;margin-top:2px;">
                                AI 检查：${item.ai_status}
                              </div>
                            </div>
                          </div>
                        `
                      )}
                </div>

                <div class="card card-pad">
                  <div class="section-head"><h2>验收决定</h2></div>
                  <div class="field">
                    <label class="field-label">验收意见 / 退回修改指令</label>
                    <textarea
                      class="textarea"
                      placeholder="填写验收通过备注，或描述需要 AI 调整的细节..."
                      .value=${this.reviewNote}
                      @input=${(e: Event) => {
                        this.reviewNote = (e.target as HTMLTextAreaElement).value;
                      }}
                    ></textarea>
                  </div>
                  <div style="display:flex;gap:10px;">
                    <button
                      class="btn btn-primary"
                      style="flex:1;"
                      ?disabled=${this.busyAction}
                      @click=${() => this.transition('accepted', this.reviewNote.trim() || '验收通过', '通过验收')}
                    >
                      ${mxIcon('check', 14)} 通过验收
                    </button>
                    <button
                      class="btn btn-secondary"
                      style="flex:1;"
                      ?disabled=${this.busyAction}
                      @click=${() => {
                        if (!this.reviewNote.trim()) {
                          appState.showToast('请先填写需要 AI 修改的意见', 'warning');
                          return;
                        }
                        void this.transition('developing', this.reviewNote.trim(), '退回 AI 修改');
                      }}
                    >
                      退回修改
                    </button>
                  </div>
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'deploy'
        ? html`
            <div class="card">
              <div class="card-header">
                <span style="font-weight:600;">关联部署记录</span>
                <button
                  class="btn btn-primary btn-sm"
                  @click=${() => appState.navigate(`/projects/${this.projectId}/deployments`)}
                >
                  ${mxIcon('rocket', 13)} 前往部署控制台
                </button>
              </div>
              <div class="table-wrap">
                <table class="mx-table">
                  <thead>
                    <tr>
                      <th>版本标签</th>
                      <th>提交 SHA</th>
                      <th>槽位</th>
                      <th>状态</th>
                      <th style="text-align:right;">发布时间</th>
                    </tr>
                  </thead>
                  <tbody>
                    ${deps.length === 0
                      ? html`<tr><td colspan="5" class="muted" style="text-align:center;padding:28px;">暂无关联部署记录</td></tr>`
                      : deps.map(
                          (dep) => html`
                            <tr>
                              <td class="mono" style="font-weight:600;">${dep.version_tag}</td>
                              <td class="mono muted">${dep.commit_sha || 'HEAD'}</td>
                              <td><span class="badge st-info">${dep.slot || 'blue'}</span></td>
                              <td><span class="badge ${dep.status === 'active' ? 'st-ok' : 'st-muted'}">${dep.status}</span></td>
                              <td class="muted" style="text-align:right;">${formatRelativeTime(dep.created_at)}</td>
                            </tr>
                          `
                        )}
                  </tbody>
                </table>
              </div>
            </div>
          `
        : null}
    `;
  }
}
