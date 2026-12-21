import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  formatTokens,
  type ActionDescriptor,
  type AgentSession,
  type FileChange,
  type JobLog,
  type RequirementDetail,
  type RequirementStatus,
  type UIReviewReport,
} from '../api/client';
import { appState, formatLocalTime, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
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
import '../components/mx-ai-process-bar';
import type { AiProcessStep } from '../components/mx-ai-process-bar';
import '../components/mx-charts';
import '../components/mx-agent-panel';
import './mx-requirement-collab-panel';
import '../components/mx-markdown';

type DetailTab = 'spec' | 'dev' | 'test' | 'review' | 'deploy';

/**
 * 需求详情、AI 开发实时工作台与多设备预览验收视图（1:1 对齐 requirement-dev.html + requirement-review.html）。
 */
@customElement('mx-requirement-detail-view')
export class MxRequirementDetailView extends LitElement {
  @property({ type: String }) projectId = '';
  @property({ type: String }) requirementId = '';

  @state() private detail: RequirementDetail | null = null;
  @state() private agentSession: AgentSession | null = null;
  @state() private agentRunning = false;
  @state() private deploySession: AgentSession | null = null;
  @state() private deployRunning = false;
  @state() private logs: JobLog[] = [];
  @state() private tab: DetailTab = 'dev';
  @state() private selectedFileIdx = 0;
  @state() private followUpNote = '';
  @state() private reviewNote = '';
  @state() private lightboxUrl = '';
  @state() private busyAction = false;
  @state() private uploadingAtt = false;
  @state() private liveStats = { turns: 0, toolCalls: 0, additions: 0, deletions: 0 };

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
      void this.refreshAgentSession();
      if (autoPickTab) {
        if (d.requirement.status === 'reviewing' || d.requirement.status === 'accepted') {
          this.tab = 'review';
        } else if (d.requirement.status === 'deploying' || d.requirement.status === 'deployed') {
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
        this.liveStats = { turns: 0, toolCalls: 0, additions: 0, deletions: 0 };
        const visibleLogs: JobLog[] = [];
        let seenTools = 0;
        for (const item of jr.logs ?? []) {
          if (item.kind === 'usage') {
            this.applyLiveUsage(item.meta);
            continue;
          }
          if (item.kind === 'stats') {
            this.applyLiveStats(item.meta);
            continue;
          }
          if (['read', 'search', 'edit', 'create', 'cmd'].includes(item.kind)) {
            seenTools += 1;
          }
          visibleLogs.push(item);
        }
        if (seenTools > this.liveStats.toolCalls) {
          this.liveStats = { ...this.liveStats, toolCalls: seenTools };
        }
        this.logs = visibleLogs;
        void this.refreshDeploySession(d, this.logs);
        if (jr.job.status === 'running' || jr.job.status === 'queued') {
          this.stopSSE?.();
          this.stopSSE = api.subscribeJobEvents(
            jobId,
            (log) => {
              if (log.kind === 'usage') {
                this.applyLiveUsage(log.meta);
                return;
              }
              if (log.kind === 'stats') {
                this.applyLiveStats(log.meta);
                return;
              }
              if (!this.logs.some((x) => x.id === log.id)) {
                this.logs = [...this.logs, log];
                if (['read', 'search', 'edit', 'create', 'cmd'].includes(log.kind)) {
                  this.liveStats = { ...this.liveStats, toolCalls: this.liveStats.toolCalls + 1 };
                }
              }
              if (log.kind === 'plan' || log.kind === 'question' || log.kind === 'todo') {
                void this.refreshAgentSession();
                void this.refreshDeploySession(this.detail, this.logs);
              }
            },
            () => {
              void this.load(true);
              window.setTimeout(() => {
                const st = this.detail?.requirement.status;
                if (st === 'planning' || st === 'testing' || st === 'developing' || st === 'deploying') {
                  void this.load(true);
                }
              }, 1000);
            }
          );
        } else if (
          d.requirement.status === 'planning' ||
          d.requirement.status === 'developing' ||
          d.requirement.status === 'testing' ||
          d.requirement.status === 'deploying'
        ) {
          window.setTimeout(() => {
            void this.load(true);
          }, 1000);
        }
      } else {
        void this.refreshDeploySession(d, this.logs);
        if (
          d.requirement.status === 'planning' ||
          d.requirement.status === 'developing' ||
          d.requirement.status === 'testing' ||
          d.requirement.status === 'deploying'
        ) {
          window.setTimeout(() => {
            void this.load(true);
          }, 1000);
        }
      }
    } catch {
      appState.showToast('加载需求详情失败', 'danger');
    }
  }

  private applyLiveStats(meta?: Record<string, unknown>): void {
    if (!meta) return;
    const turns = typeof meta['turns'] === 'number' ? meta['turns'] : 0;
    const toolCalls = typeof meta['tool_calls'] === 'number' ? meta['tool_calls'] : 0;
    const additions = typeof meta['additions'] === 'number' ? meta['additions'] : 0;
    const deletions = typeof meta['deletions'] === 'number' ? meta['deletions'] : 0;
    this.liveStats = {
      turns: Math.max(this.liveStats.turns, turns),
      toolCalls: Math.max(this.liveStats.toolCalls, toolCalls),
      additions: Math.max(this.liveStats.additions, additions),
      deletions: Math.max(this.liveStats.deletions, deletions),
    };
  }

  private async handleQuickAttach(e: Event, target: 'followup' | 'review'): Promise<void> {
    const input = e.target as HTMLInputElement;
    const file = input.files?.[0];
    if (!file || !this.requirementId) return;
    if (file.size > 4 * 1024 * 1024) {
      appState.showToast('单个附件不能超过 4MB', 'warning');
      input.value = '';
      return;
    }
    this.uploadingAtt = true;
    try {
      const dataUrl = await new Promise<string>((resolve) => {
        const reader = new FileReader();
        reader.onload = () => resolve(typeof reader.result === 'string' ? reader.result : '');
        reader.onerror = () => resolve('');
        reader.readAsDataURL(file);
      });
      const base64 = dataUrl.includes(',') ? (dataUrl.split(',')[1] ?? '') : '';
      const isImg = file.type.startsWith('image/');
      let extracted = '';
      if (!isImg && file.size < 200 * 1024) {
        extracted = await file.text().catch(() => '');
      }
      await api.createRequirementAttachment(this.requirementId, {
        name: file.name,
        mime_type: file.type || 'application/octet-stream',
        kind: isImg ? 'image' : 'doc',
        size_bytes: file.size,
        content_base64: base64,
        extracted_text: extracted.slice(0, 3000),
      });
      const refHint = `[已附参考文件：${file.name}]`;
      if (target === 'followup') {
        this.followUpNote = this.followUpNote ? `${this.followUpNote} ${refHint}` : `请结合附件 ${refHint} 调整：`;
      } else {
        this.reviewNote = this.reviewNote ? `${this.reviewNote}\n${refHint}` : `请结合附件 ${refHint} 修改：`;
      }
      appState.showToast(`已上传附件「${file.name}」，AI 将自动读取参考`, 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
    } finally {
      this.uploadingAtt = false;
      input.value = '';
    }
  }

  private applyLiveUsage(meta?: Record<string, unknown>): void {
    if (!meta || !this.detail) return;
    const tokIn = typeof meta['token_input'] === 'number' ? meta['token_input'] : 0;
    const tokOut = typeof meta['token_output'] === 'number' ? meta['token_output'] : 0;
    const tokTotal = typeof meta['token_total'] === 'number' ? meta['token_total'] : tokIn + tokOut;
    if (tokIn <= 0 && tokOut <= 0 && tokTotal <= 0) return;
    const cur = this.detail.requirement;
    this.detail = {
      ...this.detail,
      requirement: {
        ...cur,
        token_input: Math.max(cur.token_input ?? 0, tokIn),
        token_output: Math.max(cur.token_output ?? 0, tokOut),
        token_total: Math.max(cur.token_total ?? 0, tokTotal),
      },
    };
  }

  private async refreshAgentSession(): Promise<void> {
    if (!this.requirementId) return;
    try {
      const sr = await api.getAgentSessionByScope('requirement', this.requirementId);
      this.agentSession = sr.session;
      this.agentRunning = sr.running;
    } catch {
      // 静默忽略未建会话场景
    }
  }

  private async onApprovePlan(e: CustomEvent<{ note?: string }>): Promise<void> {
    if (!this.agentSession) return;
    this.busyAction = true;
    try {
      await api.approveAgentPlan(this.agentSession.id, e.detail?.note ?? '');
      appState.showToast('已确认方案，Agent 将在同一会话继续开发', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '确认方案失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async onRevisePlan(e: CustomEvent<{ feedback: string }>): Promise<void> {
    if (!this.agentSession) return;
    this.busyAction = true;
    try {
      await api.reviseAgentPlan(this.agentSession.id, e.detail.feedback);
      appState.showToast('已发送调整意见，Agent 正在修订方案', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '提交修改意见失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async onAnswerQuestion(e: CustomEvent<{ answer: string }>): Promise<void> {
    if (!this.agentSession) return;
    this.busyAction = true;
    try {
      await api.answerAgentQuestion(this.agentSession.id, e.detail.answer);
      appState.showToast('已回复 AI，任务已恢复执行', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '提交回复失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async onSteerAgent(e: CustomEvent<{ instruction: string }>): Promise<void> {
    if (!this.agentSession) return;
    this.busyAction = true;
    try {
      const res = await api.steerAgentSession(this.agentSession.id, e.detail.instruction);
      appState.showToast(res.injected ? '纠偏指令已实时注入，将在下一轮生效' : '已唤醒会话继续执行', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '发送纠偏指令失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async onStopAgent(): Promise<void> {
    if (!this.agentSession) return;
    this.busyAction = true;
    try {
      await api.stopAgentSession(this.agentSession.id);
      appState.showToast('已发送停止信号并保存会话检查点', 'info');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '停止任务失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async refreshDeploySession(d: RequirementDetail | null, logs: JobLog[]): Promise<void> {
    if (!d) return;
    try {
      // 1. 优先从关联部署记录中查找 deployment 会话。
      const latestDep = (d.deployments ?? [])[0];
      if (latestDep?.id) {
        const sr = await api.getAgentSessionByScope('deployment', latestDep.id);
        if (sr.session) {
          this.deploySession = sr.session;
          this.deployRunning = sr.running;
          return;
        }
      }
      // 2. 兜底从当前任务日志 meta.session_id 精准拉取（兼容未提前建 deployment 记录的场景）。
      for (let i = logs.length - 1; i >= 0; i--) {
        const sid = logs[i]?.meta?.['session_id'];
        if (typeof sid === 'string' && sid) {
          const sr = await api.getAgentSession(sid);
          if (sr.session && sr.session.profile === 'deploy') {
            this.deploySession = sr.session;
            this.deployRunning = sr.running;
            return;
          }
          break;
        }
      }
      // 3. 若当前有活跃部署 Job，也尝试按 job_id scope 探测。
      if (d.active_job_id && d.requirement.status === 'deploying') {
        const sr = await api.getAgentSessionByScope('deployment', d.active_job_id);
        if (sr.session) {
          this.deploySession = sr.session;
          this.deployRunning = sr.running;
        }
      }
    } catch {
      // 静默忽略未建部署会话场景
    }
  }

  private async runSessionAction(
    sess: AgentSession | null,
    action: 'approve' | 'revise' | 'answer' | 'steer' | 'stop',
    payload = ''
  ): Promise<void> {
    if (!sess) return;
    this.busyAction = true;
    try {
      if (action === 'approve') {
        await api.approveAgentPlan(sess.id, payload);
        appState.showToast('已确认方案，Agent 将在同一会话继续执行', 'success');
      } else if (action === 'revise') {
        await api.reviseAgentPlan(sess.id, payload);
        appState.showToast('已发送调整意见，Agent 正在修订方案', 'success');
      } else if (action === 'answer') {
        await api.answerAgentQuestion(sess.id, payload);
        appState.showToast('已回复 AI，任务已恢复执行', 'success');
      } else if (action === 'steer') {
        const res = await api.steerAgentSession(sess.id, payload);
        appState.showToast(res.injected ? '纠偏指令已实时注入，将在下一轮生效' : '已唤醒会话继续执行', 'success');
      } else {
        await api.stopAgentSession(sess.id);
        appState.showToast('已发送停止信号并保存会话检查点', 'info');
      }
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '执行会话操作失败', 'danger');
    } finally {
      this.busyAction = false;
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
      deploy: 'deploying',
      ai_fix: 'developing',
      reopen: 'draft',
    };
    const targetStatus = statusMap[act.action];
    if (!targetStatus) return;
    if (act.action === 'reject' && !this.reviewNote.trim()) {
      this.tab = 'review';
      appState.showToast('退回修改时请在右侧「验收决定」中填写修改意见', 'warning');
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
      if (target === 'deploying') {
        this.tab = 'deploy';
      } else if (res.job_id) {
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
    const note = this.followUpNote.trim();
    if (!note) return;
    const status = this.detail?.requirement.status;
    // 运行中状态直接注入纠偏，绝不重复触发 developing -> developing 状态跃迁。
    if (status === 'developing' || status === 'planning') {
      if (this.agentSession) {
        this.busyAction = true;
        try {
          const res = await api.steerAgentSession(this.agentSession.id, note);
          this.followUpNote = '';
          appState.showToast(res.injected ? '补充指令已实时注入运行中的 AI' : '已唤醒 AI 会话处理指令', 'success');
          await this.load(false);
        } catch (err) {
          appState.showToast(err instanceof ApiClientError ? err.message : '注入补充指令失败', 'danger');
        } finally {
          this.busyAction = false;
        }
        return;
      }
      appState.showToast('AI 正在当前阶段运行中，请等待本轮结束或先停止后再追加指令', 'warning');
      return;
    }
    if (status === 'testing' || status === 'deploying') {
      appState.showToast('当前正在执行自动门禁或发布流水线，请等待完成后再发起新一轮修改', 'warning');
      return;
    }
    await this.transition('developing', note, '补充 AI 指令');
  }

  private buildAiProcessState(status: RequirementStatus): { active: boolean; title: string; steps: AiProcessStep[]; detail: string } {
    const active = ['planning', 'plan_review', 'developing', 'testing', 'deploying'].includes(status) || Boolean(this.detail?.active_job_id);
    const lastLog = this.logs[this.logs.length - 1]?.text ?? '';
    // 若模型通过 update_plan 维护了 TodoList，优先在顶部流程条同步展示实时子任务完成进度。
    let latestTodos: Array<{ title: string; status: string }> = this.agentSession?.todos ?? [];
    for (let i = this.logs.length - 1; i >= 0; i--) {
      const lg = this.logs[i];
      if (lg?.kind === 'todo' && lg.meta && Array.isArray(lg.meta['todos'])) {
        latestTodos = lg.meta['todos'] as Array<{ title: string; status: string }>;
        break;
      }
    }
    let liveDetail = lastLog || '正在同步实时执行进展...';
    if (latestTodos.length > 0 && status === 'developing') {
      const doneCnt = latestTodos.filter((t) => t.status === 'done').length;
      const curTodo = latestTodos.find((t) => t.status === 'in_progress');
      liveDetail = curTodo
        ? `子任务进度 ${doneCnt}/${latestTodos.length} · 正在执行：${curTodo.title}`
        : `子任务进度 ${doneCnt}/${latestTodos.length} · ${lastLog || '持续推进中...'}`;
    }
    if (status === 'deploying') {
      return {
        active: true,
        title: 'AI 正在执行自动化构建与上线发布',
        steps: [
          { label: '同步代码与配置', status: 'done' },
          { label: '构建镜像与容器', status: 'active' },
          { label: '健康检查与切换上线', status: 'pending' },
        ],
        detail: lastLog || '正在准备发布流水线...',
      };
    }
    const steps: AiProcessStep[] = [
      {
        label: '需求分析与优化',
        status: status === 'planning' ? 'active' : status === 'plan_review' ? 'waiting' : 'done',
      },
      {
        label: 'AI 自治编码',
        status: status === 'developing' ? 'active' : status === 'testing' ? 'done' : 'pending',
      },
      {
        label: '自动门禁与预览',
        status: status === 'testing' ? 'active' : 'pending',
      },
      {
        label: 'AI 界面一致性体检',
        status: 'pending',
      },
    ];
    const titleMap: Record<string, string> = {
      planning: 'AI 正在分析并优化需求细节（清晰则直通编码，有歧义将一次性请您确认）',
      plan_review: '需求分析完成，请在下方确认关键细节后自动开始编码',
      developing: 'AI 正在沙箱内自治编码与自测验证',
      testing: 'AI 正在执行自动化门禁测试、多端截图与界面体检',
    };
    return {
      active,
      title: titleMap[status] ?? 'AI 流水线运行中',
      steps,
      detail: liveDetail,
    };
  }

  private extractUIReview(rep: { gate_results?: Record<string, unknown> } | undefined): UIReviewReport | null {
    const raw = rep?.gate_results?.['ui_review'];
    if (!raw || typeof raw !== 'object') return null;
    const obj = raw as Partial<UIReviewReport>;
    if (typeof obj.score !== 'number') return null;
    return {
      score: obj.score,
      verdict: typeof obj.verdict === 'string' ? obj.verdict : '良好',
      summary: typeof obj.summary === 'string' ? obj.summary : '',
      highlights: Array.isArray(obj.highlights) ? obj.highlights.map(String) : [],
      issues: Array.isArray(obj.issues) ? obj.issues : [],
      fix_prompt: typeof obj.fix_prompt === 'string' ? obj.fix_prompt : '',
      evaluated_at: typeof obj.evaluated_at === 'string' ? obj.evaluated_at : undefined,
    };
  }

  private renderUIReviewCard(review: UIReviewReport) {
    const badgeCls = review.score >= 85 ? 'st-ok' : review.score >= 70 ? 'st-info' : 'st-warn';
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>AI 界面一致性体检</h2>
          <span class="badge ${badgeCls} tnum">${review.score} 分 · ${review.verdict}</span>
        </div>
        ${review.summary
          ? html`<p style="margin:0 0 12px;font-size:13px;line-height:1.6;color:var(--mx-text);">${review.summary}</p>`
          : null}
        ${review.highlights.length > 0
          ? html`
              <div style="margin-bottom:12px;">
                <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">做得好的地方</div>
                <div style="display:flex;flex-wrap:wrap;gap:6px;">
                  ${review.highlights.map((h) => html`<span class="badge st-ok">✓ ${h}</span>`)}
                </div>
              </div>
            `
          : null}
        ${review.issues.length > 0
          ? html`
              <div style="margin-bottom:12px;">
                <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">可优化项（不阻断验收，可按需一键优化）</div>
                <div style="display:flex;flex-direction:column;gap:8px;">
                  ${review.issues.map(
                    (iss) => html`
                      <div style="padding:10px 12px;border-radius:8px;border:1px solid var(--mx-border);background:var(--mx-bg-subtle);">
                        <div style="display:flex;align-items:center;gap:8px;margin-bottom:4px;">
                          <span class="badge ${iss.severity === 'high' ? 'st-err' : iss.severity === 'medium' ? 'st-warn' : 'st-neutral'}">
                            ${iss.area}
                          </span>
                          <span style="font-size:13px;font-weight:600;">${iss.title}</span>
                        </div>
                        <div class="muted" style="font-size:12.5px;line-height:1.55;">${iss.suggestion}</div>
                      </div>
                    `
                  )}
                </div>
              </div>
              ${review.fix_prompt
                ? html`
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${this.busyAction || !['reviewing', 'accepted', 'deployed', 'failed'].includes(this.detail?.requirement.status ?? '')}
                      @click=${() => {
                        this.reviewNote = review.fix_prompt;
                        void this.transition('developing', review.fix_prompt, '按界面体检建议优化');
                      }}
                    >
                      ${mxIcon('sparkles', 13)} 一键让 AI 按建议优化界面
                    </button>
                  `
                : null}
            `
          : html`<div class="muted" style="font-size:12.5px;">未发现明显的风格不统一或元素堆砌问题。</div>`}
      </div>
    `;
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
      reports[0]?.preview_url || (r.status === 'reviewing' || r.status === 'accepted' ? `/preview/${r.id}/` : '');
    const isMockLLM = latestRun?.llm_provider === 'mock' || latestRun?.llm_model === 'mock-coder';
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

      <div style="margin-bottom:16px;">
        <mx-status-stepper .status=${r.status}></mx-status-stepper>
      </div>

      ${(() => {
        const proc = this.buildAiProcessState(r.status);
        return proc.active
          ? html`
              <div style="margin-bottom:18px;">
                <mx-ai-process-bar
                  active
                  .title=${proc.title}
                  .steps=${proc.steps}
                  .detail=${proc.detail}
                ></mx-ai-process-bar>
              </div>
            `
          : null;
      })()}

      ${isMockLLM
        ? html`
            <div
              class="card"
              style="margin-bottom:18px;padding:12px 16px;background:#fffbeb;border-color:#fde68a;display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;"
            >
              <div style="font-size:13px;color:#92400e;">
                <strong>当前正在使用内置模拟引擎（mock-coder）</strong>：尚未配置真实大模型 API Key，因此本次未实际写入业务代码文件。
              </div>
              <button
                class="btn btn-primary btn-sm"
                @click=${() => appState.navigate('/settings')}
              >
                前往配置 LLM 模型渠道 ${mxIcon('arrow-right', 13)}
              </button>
            </div>
          `
        : null}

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
                ${r.description
                  ? html`<mx-markdown .content=${r.description}></mx-markdown>`
                  : html`<div class="muted" style="font-size:13px;">暂无需求描述</div>`}
                ${r.plan_markdown
                  ? html`
                      <div style="margin-top:16px;padding-top:14px;border-top:1px solid var(--mx-line);">
                        <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:8px;">实施方案</div>
                        <mx-markdown .content=${r.plan_markdown}></mx-markdown>
                      </div>
                    `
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
                              <span class="log-ts">${formatLocalTime(l.ts)}</span>
                              <span
                                class="${l.kind === 'error' || l.kind === 'err'
                                  ? 'log-err'
                                  : l.kind === 'tool' || l.kind === 'ai'
                                    ? 'log-tool'
                                    : l.kind === 'cmd'
                                      ? 'log-cmd'
                                      : l.kind === 'success' || l.kind === 'ok'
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
                    <label
                      class="btn btn-outline btn-sm"
                      style="cursor:pointer;flex-shrink:0;"
                      title="上传参考截图、文档或报错日志"
                    >
                      ${this.uploadingAtt ? '上传中...' : '📎 附件'}
                      <input
                        type="file"
                        style="display:none;"
                        ?disabled=${this.uploadingAtt}
                        @change=${(e: Event) => this.handleQuickAttach(e, 'followup')}
                      />
                    </label>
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
                <mx-agent-session-panel
                  .session=${this.agentSession}
                  .logs=${this.logs}
                  .running=${this.agentRunning}
                  .busy=${this.busyAction}
                  @approve-plan=${this.onApprovePlan}
                  @revise-plan=${this.onRevisePlan}
                  @answer-question=${this.onAnswerQuestion}
                  @steer-agent=${this.onSteerAgent}
                  @stop-agent=${this.onStopAgent}
                ></mx-agent-session-panel>
                <div class="card card-pad">
                  <div class="section-head"><h2>本轮统计</h2></div>
                  <div class="stats-2x2">
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">执行轮次</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;">
                        ${Math.max(1, r.current_round, this.liveStats.turns)}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">工具调用</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;">
                        ${Math.max(latestRun?.tool_calls ?? 0, this.liveStats.toolCalls)}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">新增代码行</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;color:var(--mx-ok);">
                        +${Math.max(latestRun?.additions ?? fileChanges.reduce((a, b) => a + b.additions, 0), this.liveStats.additions)}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">删除代码行</div>
                      <div class="tnum" style="font-size:20px;font-weight:700;margin-top:2px;color:var(--mx-err);">
                        -${Math.max(latestRun?.deletions ?? fileChanges.reduce((a, b) => a + b.deletions, 0), this.liveStats.deletions)}
                      </div>
                    </div>
                  </div>
                  <div
                    class="stat-box"
                    style="margin-top:10px;display:flex;align-items:baseline;justify-content:space-between;gap:8px;"
                  >
                    <div>
                      <div class="muted" style="font-size:11.5px;">需求累计 Token</div>
                      <div class="tnum mono" style="font-size:18px;font-weight:700;margin-top:2px;">
                        ${formatTokens(r.token_total)}
                      </div>
                    </div>
                    <div class="muted mono tnum" style="font-size:11.5px;text-align:right;">
                      输入 ${formatTokens(r.token_input)}<br />输出 ${formatTokens(r.token_output)}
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
                  ${r.release_tag
                    ? html`
                        <div class="info-row">
                          <span class="muted">验收版本标签</span>
                          <span class="badge st-ok mono">${r.release_tag}</span>
                        </div>
                      `
                    : null}
                  ${r.merged_commit_sha
                    ? html`
                        <div class="info-row">
                          <span class="muted">主分支合并</span>
                          <span class="mono">${r.merged_commit_sha.slice(0, 8)}</span>
                        </div>
                      `
                    : null}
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
                  : testRuns.map((tr) => {
                      const errText = (tr.suites ?? [])
                        .map((s) => (typeof s['error'] === 'string' ? s['error'] : ''))
                        .filter(Boolean)
                        .join('\n');
                      return html`
                        <div style="padding:10px 0;border-bottom:1px solid var(--mx-border-subtle);">
                          <div style="display:flex;justify-content:space-between;align-items:center;">
                            <div>
                              <strong>第 ${tr.attempt} 次测试</strong>
                              <div class="muted" style="font-size:11.5px;">
                                ${tr.passed}/${tr.total} 用例通过 · ${Math.round(tr.duration_ms / 1000)}s
                              </div>
                            </div>
                            <span
                              class="badge ${tr.status === 'passed'
                                ? 'st-ok'
                                : tr.status === 'failed'
                                  ? 'st-err'
                                  : 'st-ai'}"
                            >
                              ${tr.status}
                            </span>
                          </div>
                          ${errText
                            ? html`<pre class="code-block" style="margin:8px 0 0;color:var(--mx-danger);font-size:11.5px;white-space:pre-wrap;">${errText}</pre>`
                            : null}
                        </div>
                      `;
                    })}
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
                <mx-device-preview
                  .url=${latestPreview}
                  .title=${r.title}
                  showShare
                  @share-preview=${async () => {
                    try {
                      const res = await api.createPreviewShareLink(r.project_id, {
                        requirement_id: r.id,
                        sandbox_id: r.active_sandbox_id || r.id,
                        label: `需求 #${r.seq_number} ${r.title}`,
                        expires_hours: 72,
                      });
                      const fullUrl = `${window.location.origin}${res.share_url}`;
                      await navigator.clipboard.writeText(fullUrl).catch(() => {});
                      appState.showToast(`已生成 72h 免登录预览链接并复制：${fullUrl}`, 'success');
                    } catch (err) {
                      appState.showToast(err instanceof ApiClientError ? err.message : '生成分享链接失败', 'danger');
                    }
                  }}
                ></mx-device-preview>

                ${(this.detail?.artifacts ?? []).filter(
                  (a) =>
                    typeof a['storage_path'] === 'string' &&
                    String(a['storage_path']).startsWith('/api/v1/artifacts/file/')
                ).length > 0
                  ? html`
                      <div class="card card-pad">
                        <div class="section-head">
                          <h2>自动化门禁多端截图</h2>
                          <span class="badge st-ok">真实无头浏览器采集</span>
                        </div>
                        <div class="grid-2" style="gap:12px;">
                          ${(this.detail?.artifacts ?? [])
                            .filter(
                              (a) =>
                                typeof a['storage_path'] === 'string' &&
                                String(a['storage_path']).startsWith('/api/v1/artifacts/file/')
                            )
                            .map((a) => {
                              const imgUrl = String(a['storage_path']);
                              const label = String(a['route_or_label'] || a['name'] || '验收截图');
                              return html`
                                <div
                                  style="border:1px solid var(--mx-border);border-radius:10px;overflow:hidden;cursor:pointer;background:var(--mx-bg-subtle);"
                                  @click=${() => (this.lightboxUrl = imgUrl)}
                                  title="点击查看大图"
                                >
                                  <img
                                    src=${imgUrl}
                                    alt=${label}
                                    style="width:100%;height:150px;object-fit:cover;object-position:top;display:block;"
                                  />
                                  <div style="padding:8px 10px;font-size:12px;font-weight:500;">${label}</div>
                                </div>
                              `;
                            })}
                        </div>
                      </div>
                    `
                  : null}

                ${this.lightboxUrl
                  ? html`
                      <div
                        style="position:fixed;inset:0;z-index:120;background:rgba(15,23,42,0.78);display:grid;place-items:center;padding:24px;cursor:zoom-out;"
                        @click=${() => (this.lightboxUrl = '')}
                      >
                        <img
                          src=${this.lightboxUrl}
                          alt="验收截图大图"
                          style="max-width:92vw;max-height:88vh;border-radius:12px;box-shadow:0 24px 60px rgba(0,0,0,0.45);background:#fff;"
                        />
                      </div>
                    `
                  : null}

                <div class="card card-pad">
                  <div class="section-head">
                    <h2>AI 变更说明</h2>
                    <span class="badge st-ai">第 ${Math.max(1, r.current_round)} 轮</span>
                  </div>
                  <mx-markdown
                    compact
                    .content=${reports[0]?.ai_change_summary ||
                    latestRun?.summary ||
                    '已完成代码变更与自动化测试门禁验证，请在上方多设备预览窗口中检查交互细节。'}
                  ></mx-markdown>
                </div>

                ${(() => {
                  const uiReview = this.extractUIReview(reports[0]);
                  return uiReview ? this.renderUIReviewCard(uiReview) : null;
                })()}
              </div>

              <div class="col-stack">
                <mx-agent-session-panel
                  .session=${this.agentSession}
                  .logs=${this.logs}
                  .running=${this.agentRunning}
                  .busy=${this.busyAction}
                  @approve-plan=${this.onApprovePlan}
                  @revise-plan=${this.onRevisePlan}
                  @answer-question=${this.onAnswerQuestion}
                  @steer-agent=${this.onSteerAgent}
                  @stop-agent=${this.onStopAgent}
                ></mx-agent-session-panel>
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
                  ${r.status === 'developing' || r.status === 'planning' || r.status === 'testing' || r.status === 'deploying'
                    ? html`
                        <div class="muted" style="font-size:13px;line-height:1.6;">
                          当前需求处于「${meta.label}」阶段，暂不可执行验收通过或退回修改。如需在运行中补充要求，请在「AI 开发」页使用实时纠偏或等待本轮完成后验收。
                        </div>
                      `
                    : html`
                        <div class="field">
                          <div class="row-between" style="margin-bottom:6px;">
                            <label class="field-label" style="margin:0;">验收意见 / 退回修改指令</label>
                            <label class="btn btn-ghost btn-sm" style="cursor:pointer;">
                              ${this.uploadingAtt ? '上传中...' : '📎 附截图/文档'}
                              <input
                                type="file"
                                style="display:none;"
                                ?disabled=${this.uploadingAtt}
                                @change=${(e: Event) => this.handleQuickAttach(e, 'review')}
                              />
                            </label>
                          </div>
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
                          ${r.status === 'reviewing'
                            ? html`
                                <button
                                  class="btn btn-primary"
                                  style="flex:1;"
                                  ?disabled=${this.busyAction}
                                  @click=${() => this.transition('accepted', this.reviewNote.trim() || '验收通过', '通过验收')}
                                >
                                  ${mxIcon('check', 14)} 通过验收
                                </button>
                              `
                            : null}
                          ${['reviewing', 'accepted', 'deployed', 'failed'].includes(r.status)
                            ? html`
                                <button
                                  class="btn btn-outline"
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
                                  ${r.status === 'reviewing' ? '退回修改' : '发起新一轮修改'}
                                </button>
                              `
                            : null}
                        </div>
                      `}
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'deploy'
        ? html`
            <div class="col-stack">
              <mx-agent-session-panel
                .session=${this.deploySession}
                .logs=${this.logs}
                .running=${this.deployRunning}
                .busy=${this.busyAction}
                @approve-plan=${(e: CustomEvent<{ note?: string }>) =>
                  void this.runSessionAction(this.deploySession, 'approve', e.detail?.note ?? '')}
                @revise-plan=${(e: CustomEvent<{ feedback: string }>) =>
                  void this.runSessionAction(this.deploySession, 'revise', e.detail.feedback)}
                @answer-question=${(e: CustomEvent<{ answer: string }>) =>
                  void this.runSessionAction(this.deploySession, 'answer', e.detail.answer)}
                @steer-agent=${(e: CustomEvent<{ instruction: string }>) =>
                  void this.runSessionAction(this.deploySession, 'steer', e.detail.instruction)}
                @stop-agent=${() => void this.runSessionAction(this.deploySession, 'stop')}
              ></mx-agent-session-panel>

              ${r.status === 'deploying' || this.logs.length > 0
                ? html`
                    <div class="card ${r.status === 'deploying' && this.deploySession?.status !== 'waiting_answer' && this.deploySession?.status !== 'waiting_approval' ? 'ai-flow' : ''}">
                      <div class="card-header">
                        <div style="display:flex;align-items:center;gap:8px;">
                          <span class="tile tile-sm tile-emerald">${mxIcon('rocket', 13)}</span>
                          <span style="font-weight:600;">真实部署执行流</span>
                        </div>
                        <span class="badge ${this.deploySession?.status === 'waiting_answer' || this.deploySession?.status === 'waiting_approval' ? 'st-warn' : r.status === 'deploying' ? 'st-ai' : r.status === 'deployed' ? 'st-ok' : r.status === 'failed' ? 'st-err' : 'st-muted'}">
                          <span class="dot ${r.status === 'deploying' && this.deploySession?.status !== 'waiting_answer' && this.deploySession?.status !== 'waiting_approval' ? 'pulse' : ''}"></span>
                          ${this.deploySession?.status === 'waiting_answer'
                            ? '等待你的答复'
                            : this.deploySession?.status === 'waiting_approval'
                              ? '等待确认方案'
                              : r.status === 'deploying'
                                ? '部署中'
                                : r.status === 'deployed'
                                  ? '已上线'
                                  : r.status === 'failed'
                                    ? '部署失败'
                                    : '已结束'}
                        </span>
                      </div>
                      <div class="log" style="border-radius:0;min-height:140px;max-height:280px;">
                        ${this.logs.map(
                          (l) => html`
                            <div class="log-line">
                              <span class="log-ts">${formatLocalTime(l.ts)}</span>
                              <span
                                class="${l.kind === 'error' || l.kind === 'err'
                                  ? 'log-err'
                                  : l.kind === 'success' || l.kind === 'ok'
                                    ? 'log-ok'
                                    : l.kind === 'cmd'
                                      ? 'log-cmd'
                                      : ''}"
                                >${l.text}</span
                              >
                            </div>
                          `
                        )}
                        ${r.status === 'deploying' &&
                        this.deploySession?.status !== 'waiting_answer' &&
                        this.deploySession?.status !== 'waiting_approval'
                          ? html`<div class="log-line"><span class="log-dim">正在合并代码并执行发布流程</span><span class="caret"></span></div>`
                          : null}
                      </div>
                    </div>
                  `
                : null}

              <div class="card">
                <div class="card-header">
                  <span style="font-weight:600;">关联部署记录</span>
                  <div style="display:flex;gap:8px;align-items:center;">
                    ${r.status === 'deployed' &&
                    appState.projects.find((p) => p.id === this.projectId)?.slug
                      ? html`
                          <a
                            class="btn btn-secondary btn-sm"
                            href="/apps/${appState.projects.find((p) => p.id === this.projectId)?.slug}/"
                            target="_blank"
                            rel="noopener noreferrer"
                          >
                            ${mxIcon('external', 13)} 打开已发布应用
                          </a>
                        `
                      : null}
                    <button
                      class="btn btn-primary btn-sm"
                      @click=${() => appState.navigate(`/projects/${this.projectId}/deployments`)}
                    >
                      ${mxIcon('rocket', 13)} 前往部署控制台
                    </button>
                  </div>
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
                                <td>
                                  <span
                                    class="badge ${dep.status === 'active' || dep.status === 'succeeded'
                                      ? 'st-ok'
                                      : dep.status === 'failed'
                                        ? 'st-err'
                                        : dep.status === 'deploying'
                                          ? 'st-ai'
                                          : 'st-muted'}"
                                    >${dep.status}</span
                                  >
                                </td>
                                <td class="muted" style="text-align:right;">${formatRelativeTime(dep.created_at)}</td>
                              </tr>
                            `
                          )}
                    </tbody>
                  </table>
                </div>
              </div>
            </div>
          `
        : null}

      <mx-requirement-collab-panel
        .requirement=${this.detail?.requirement ?? null}
        .attachments=${this.detail?.attachments ?? []}
        .annotations=${this.detail?.annotations ?? []}
        @refresh-detail=${() => void this.load()}
      ></mx-requirement-collab-panel>
    `;
  }
}
