import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  formatTokens,
  type AcceptanceCheckItem,
  type AcceptanceTrialResult,
  type ActionDescriptor,
  type AgentSession,
  type FileChange,
  type JobLog,
  type Requirement,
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
import '../components/mx-charts';
import '../components/mx-agent-panel';
import '../components/mx-markdown';
import '../components/mx-self-test-card';
import type { SelfTestCheckView } from '../components/mx-self-test-card';
import '../components/mx-nonweb-acceptance';
import '../components/mx-empty-state';
import type {
  AcceptanceTrialEventDetail,
  APIEndpointItem,
  DesktopDeliverableItem,
  GeneralDeliverableInfo,
  NonWebSampleRun,
} from '../components/mx-nonweb-acceptance';

type DetailTab = 'acceptance' | 'align' | 'progress';
type AcceptanceDrawer = 'none' | 'summary' | 'feedback';

/**
 * 需求详情、AI 制作自测与全宽沉浸式真实验收工作台。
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
  @state() private tab: DetailTab = 'acceptance';
  @state() private acceptanceDrawer: AcceptanceDrawer = 'none';
  @state() private selectedFileIdx = 0;
  @state() private followUpNote = '';
  @state() private reviewNote = '';
  @state() private lightboxUrl = '';
  @state() private busyAction = false;
  @state() private uploadingAtt = false;
  @state() private inspectMode = false;
  @state() private annLabel = '';
  @state() private annSelector = '';
  @state() private annPosX = 50;
  @state() private annPosY = 50;
  @state() private annComment = '';
  @state() private clarifyAnswers = '';
  @state() private clarifyQuestions: string[] = [];
  @state() private clarifyPrdDraft = '';
  @state() private clarifyCriteria: string[] = [];
  @state() private clarifying = false;
  @state() private trialBusy = false;
  @state() private trialResult: AcceptanceTrialResult | null = null;
  @state() private liveStats = { turns: 0, toolCalls: 0, additions: 0, deletions: 0 };
  @state() private criteriaEditing = false;
  @state() private criteriaEditText = '';
  @state() private criteriaSaving = false;
  @state() private signBusyId = '';
  @state() private failItemId = '';
  @state() private failNote = '';

  private stopSSE: (() => void) | null = null;

  private readonly onInspectorMessage = (e: MessageEvent): void => {
    if (e.origin !== window.location.origin) return;
    const data = e.data as {
      type?: string;
      selector?: string;
      element_label?: string;
      pos_x?: number;
      pos_y?: number;
    } | null;
    if (data?.type !== 'mx-inspect-select') return;
    this.tab = 'acceptance';
    this.acceptanceDrawer = 'feedback';
    this.annLabel = data.element_label || '页面元素';
    this.annSelector = data.selector || '';
    this.annPosX = typeof data.pos_x === 'number' ? data.pos_x : 50;
    this.annPosY = typeof data.pos_y === 'number' ? data.pos_y : 50;
    appState.showToast(`已选中「${this.annLabel}」，请在下方填写修改意见`, 'info');
  };

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    mxLogStyles,
    css`
      .acceptance-stage {
        display: flex;
        flex-direction: column;
        gap: 16px;
        padding-bottom: 12px;
      }
      .sticky-dock {
        position: sticky;
        bottom: 14px;
        z-index: 40;
        display: flex;
        flex-direction: column;
        gap: 10px;
        /* 为全局右下角悬浮 AI 助手按钮预留安全避让空间，避免遮挡「通过验收」主按钮 */
        margin-right: 132px;
      }
      @media (max-width: 760px) {
        .sticky-dock {
          margin-right: 0;
          bottom: 74px;
        }
      }
      .dock-drawer {
        background: var(--mx-surface);
        border: 1px solid var(--mx-border-strong);
        border-radius: var(--mx-radius-lg);
        box-shadow: var(--mx-shadow-lg);
        padding: 16px 18px;
        max-height: 52vh;
        overflow-y: auto;
      }
      .dock-bar {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        padding: 11px 16px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border-strong);
        border-radius: var(--mx-radius-lg);
        box-shadow: var(--mx-shadow-md);
      }
      .dock-group {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .criteria-readonly-row {
        display: flex;
        align-items: flex-start;
        gap: 10px;
        padding: 10px 0;
        border-bottom: 1px solid var(--mx-line-soft);
      }
      .criteria-readonly-row:last-child {
        border-bottom: none;
      }
      .criteria-item {
        padding: 12px 0;
        border-bottom: 1px solid var(--mx-line-soft);
      }
      .criteria-item:last-child {
        border-bottom: none;
      }
      .criteria-item-head {
        display: flex;
        align-items: flex-start;
        gap: 10px;
      }
      .criteria-item-body {
        flex: 1;
        min-width: 0;
      }
      .criteria-item-meta {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
        margin-top: 6px;
      }
      .criteria-item-actions {
        display: flex;
        align-items: center;
        gap: 6px;
        flex-wrap: wrap;
        margin-top: 8px;
      }
      .criteria-note-box {
        margin-top: 8px;
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .criteria-index {
        width: 22px;
        height: 22px;
        border-radius: 9999px;
        background: var(--mx-surface-subtle);
        border: 1px solid var(--mx-border);
        color: var(--mx-text-secondary);
        font-size: 11.5px;
        font-weight: 600;
        display: inline-flex;
        align-items: center;
        justify-content: center;
        flex-shrink: 0;
        margin-top: 1px;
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
        background: var(--mx-success-soft);
        color: var(--mx-success);
      }
      .diff-line.del {
        background: var(--mx-danger-soft);
        color: var(--mx-danger);
      }
      .diff-line.hunk {
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
      }
      .tech-drawer {
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-lg);
        background: var(--mx-surface);
        overflow: hidden;
      }
      .tech-drawer > summary {
        padding: 14px 18px;
        cursor: pointer;
        font-size: 13.5px;
        font-weight: 600;
        color: var(--mx-text-secondary);
        user-select: none;
        display: flex;
        align-items: center;
        justify-content: space-between;
      }
      .tech-drawer > summary:hover {
        background: var(--mx-surface-subtle);
      }
      .tech-drawer-body {
        padding: 0 18px 18px;
        border-top: 1px solid var(--mx-border-subtle);
        display: flex;
        flex-direction: column;
        gap: 16px;
        padding-top: 16px;
      }
      .ann-row {
        padding: 10px 12px;
        border-radius: 9px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        font-size: 12.5px;
      }
      .diff-ln {
        width: 38px;
        flex-shrink: 0;
        color: var(--mx-text-subtle);
        user-select: none;
      }
      .stat-box {
        padding: 12px;
        border-radius: var(--mx-radius-md);
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
      }
      .composer {
        display: flex;
        align-items: center;
        gap: 8px;
        min-width: 0;
        padding: 12px 14px;
        border-top: 1px solid var(--mx-line);
        background: var(--mx-bg-subtle);
        border-radius: 0 0 calc(var(--mx-radius-lg) - 1px) calc(var(--mx-radius-lg) - 1px);
      }
      .composer .composer-input {
        flex: 1 1 0;
        width: 0;
        min-width: 0;
      }
      .composer .composer-action {
        flex: 0 0 auto;
      }
      .tabs {
        flex-wrap: wrap;
      }
      .snapshot-card {
        display: block;
        width: 100%;
        padding: 0;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        overflow: hidden;
        cursor: zoom-in;
        background: var(--mx-surface-subtle);
        font-family: var(--mx-font-sans);
        text-align: left;
        color: var(--mx-text);
      }
      .snapshot-card:hover {
        border-color: var(--mx-primary-border);
      }
      .snapshot-card:focus-visible {
        outline: 2px solid var(--mx-primary);
        outline-offset: 2px;
      }
      @media (max-width: 1080px) {
        .diff-split {
          grid-template-columns: 1fr;
        }
        .diff-files {
          border-right: none;
          border-bottom: 1px solid var(--mx-line);
        }
      }
      /* 窄屏验收台：底部操作条随内容流式排列，避免与页签、验收标准按钮和右下角助手重叠 */
      @media (max-width: 820px) {
        .acceptance-stage {
          gap: 12px;
        }
        .sticky-dock {
          position: static;
          margin-right: 0;
          bottom: auto;
        }
        .dock-bar {
          flex-direction: column;
          align-items: stretch;
          padding: 10px 12px;
          gap: 8px;
        }
        .dock-group {
          width: 100%;
          justify-content: flex-start;
        }
        .dock-group:last-child {
          justify-content: flex-end;
        }
        .dock-drawer {
          padding: 12px 14px;
          max-height: 48vh;
        }
        .criteria-item-actions {
          gap: 6px;
        }
        .criteria-item-actions .btn {
          flex: 1 1 auto;
          min-width: 0;
          justify-content: center;
        }
        .tab {
          height: 38px;
        }
        .composer {
          flex-wrap: wrap;
        }
        .composer .composer-input {
          flex: 1 1 100%;
          width: 100%;
        }
      }
    `,
  ];

  private readonly onAppStateChange = (): void => {
    this.requestUpdate();
  };

  override connectedCallback(): void {
    super.connectedCallback();
    window.addEventListener('message', this.onInspectorMessage);
    appState.addEventListener('change', this.onAppStateChange);
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('message', this.onInspectorMessage);
    appState.removeEventListener('change', this.onAppStateChange);
    this.stopSSE?.();
    this.stopSSE = null;
  }

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('requirementId') && this.requirementId) {
      this.stopSSE?.();
      this.stopSSE = null;
      this.acceptanceDrawer = 'none';
      this.inspectMode = false;
      this.annLabel = '';
      this.annSelector = '';
      this.annComment = '';
      this.reviewNote = '';
      this.followUpNote = '';
      this.clarifyAnswers = '';
      this.clarifyQuestions = [];
      this.clarifyPrdDraft = '';
      this.clarifyCriteria = [];
      this.trialResult = null;
      this.lightboxUrl = '';
      void this.load(true);
    }
  }

  private async load(autoPickTab = false): Promise<void> {
    try {
      const d = await api.getRequirement(this.requirementId);
      this.detail = d;
      void this.refreshAgentSession();
      if (autoPickTab) {
        if (d.requirement.status === 'reviewing' || d.requirement.status === 'accepted' || d.requirement.status === 'deployed') {
          this.tab = 'acceptance';
        } else if (d.requirement.status === 'draft' || d.requirement.status === 'planning' || d.requirement.status === 'plan_review') {
          this.tab = 'align';
        } else {
          this.tab = 'progress';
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
      this.tab = 'progress';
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
      this.tab = 'acceptance';
      this.acceptanceDrawer = 'feedback';
      appState.showToast('退回修改时请在下方反馈面板中填写修改意见', 'warning');
      return;
    }
    await this.transition(targetStatus, this.reviewNote.trim(), act.label);
  }

  private async transition(target: RequirementStatus, note: string, label: string): Promise<void> {
    const current = this.detail?.requirement.status;
    if (target === 'accepted') {
      const ok = await appState.confirm({
        title: '确认通过验收？',
        message: '通过后本轮改动会合并到主分支并生成发布版本标签，验收标准与证据将一并归档。',
        confirmText: '确认通过验收',
        cancelText: '再看看',
        tone: 'primary',
      });
      if (!ok) return;
    } else if (target === 'deploying') {
      const ok = await appState.confirm({
        title: '确认上线发布？',
        message: '将使用当前已通过验收的版本发起上线发布，发布完成后用户将访问生产环境。',
        confirmText: '确认发布',
        cancelText: '取消',
        tone: 'primary',
      });
      if (!ok) return;
    } else if (
      target === 'developing' &&
      current !== undefined &&
      ['reviewing', 'accepted', 'deployed'].includes(current)
    ) {
      const ok = await appState.confirm({
        title: '确认退回修改？',
        message: '当前验收结论将回退，AI 会按修改意见继续调整并重新执行自测与验收。',
        confirmText: '确认退回',
        cancelText: '取消',
        tone: 'danger',
      });
      if (!ok) return;
    } else if (target === 'cancelled') {
      const ok = await appState.confirm({
        title: '确认停止当前制作？',
        message: '停止后本轮 AI 制作将中止，会话检查点会保留以便后续恢复。',
        confirmText: '确认停止',
        cancelText: '取消',
        tone: 'danger',
      });
      if (!ok) return;
    }
    this.busyAction = true;
    try {
      const res = await api.transitionRequirement(this.requirementId, target, note);
      this.reviewNote = '';
      this.followUpNote = '';
      appState.showToast(`操作「${label}」成功`, 'success');
      await this.load(false);
      if (target === 'deploying' || res.job_id) {
        this.tab = 'progress';
      }
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '操作失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async handleRetest(): Promise<void> {
    if (!this.requirementId) return;
    this.busyAction = true;
    try {
      await api.retestRequirement(this.requirementId);
      appState.showToast('已启动自动化自测，完成后将刷新体检报告', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '启动重新自测失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async handleRunTrial(e: CustomEvent<AcceptanceTrialEventDetail>): Promise<void> {
    if (!this.requirementId) return;
    this.trialBusy = true;
    try {
      this.trialResult = await api.tryAcceptRequirement(this.requirementId, e.detail);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '试跑执行失败', 'danger');
    } finally {
      this.trialBusy = false;
    }
  }

  private handleExportSource(): void {
    if (!this.projectId) return;
    window.open(`/api/v1/projects/${encodeURIComponent(this.projectId)}/export.zip`, '_blank', 'noopener');
  }

  private extractBackendEndpoints(): APIEndpointItem[] {
    const raw = this.detail?.reports?.[0]?.gate_results?.['api_verification'] as
      | { endpoints?: Array<Record<string, unknown>> }
      | undefined;
    if (!raw || !Array.isArray(raw.endpoints)) return [];
    return raw.endpoints.map((ep) => ({
      method: String(ep['method'] ?? 'GET'),
      path: String(ep['path'] ?? '/'),
      description: typeof ep['description'] === 'string' ? ep['description'] : undefined,
      status_code: typeof ep['status_code'] === 'number' ? ep['status_code'] : undefined,
      latency_ms: typeof ep['latency_ms'] === 'number' ? ep['latency_ms'] : undefined,
      response_preview: typeof ep['response_preview'] === 'string' ? ep['response_preview'] : undefined,
      passed: Boolean(ep['passed']),
    }));
  }

  private extractDesktopVerification(): { framework: string; artifacts: DesktopDeliverableItem[] } {
    const raw = this.detail?.reports?.[0]?.gate_results?.['desktop_verification'] as
      | { framework?: string; artifacts?: Array<Record<string, unknown>> }
      | undefined;
    const artifacts: DesktopDeliverableItem[] = Array.isArray(raw?.artifacts)
      ? raw.artifacts.map((a) => ({
          name: String(a['name'] ?? ''),
          rel_path: String(a['rel_path'] ?? ''),
          size_bytes: typeof a['size_bytes'] === 'number' ? a['size_bytes'] : 0,
          platform: String(a['platform'] ?? 'Desktop'),
        }))
      : [];
    return { framework: typeof raw?.framework === 'string' ? raw.framework : '', artifacts };
  }

  private extractGeneralVerification(): GeneralDeliverableInfo | null {
    const raw = this.detail?.reports?.[0]?.gate_results?.['general_verification'] as
      | { summary?: Record<string, unknown> }
      | undefined;
    if (!raw?.summary) return null;
    const s = raw.summary;
    return {
      has_readme: Boolean(s['has_readme']),
      test_file_count: typeof s['test_file_count'] === 'number' ? s['test_file_count'] : 0,
      doc_files: Array.isArray(s['doc_files']) ? s['doc_files'].map(String) : [],
      output_files: Array.isArray(s['output_files']) ? s['output_files'].map(String) : [],
    };
  }

  private resolveProjectType(): string {
    const repType = this.detail?.reports?.[0]?.gate_results?.['project_type'];
    if (typeof repType === 'string' && repType) return repType;
    const proj = appState.projects.find((p) => p.id === this.projectId);
    return proj?.project_type || 'general';
  }

  private projectTypeLabel(pt: string): string {
    switch (pt) {
      case 'web':
        return 'Web 应用';
      case 'cli':
        return '命令行工具';
      case 'backend':
        return '后端服务';
      case 'desktop':
        return '桌面端应用';
      default:
        return '通用软件';
    }
  }

  private extractCLISamples(): NonWebSampleRun[] {
    const raw = this.detail?.reports?.[0]?.gate_results?.['cli_verification'];
    if (!Array.isArray(raw)) return [];
    return raw.map((item) => {
      const obj = item as Record<string, unknown>;
      return {
        label: String(obj['label'] ?? '命令验证'),
        command: String(obj['command'] ?? ''),
        exit_code: typeof obj['exit_code'] === 'number' ? obj['exit_code'] : 0,
        output: String(obj['output'] ?? ''),
        duration_ms: typeof obj['duration_ms'] === 'number' ? obj['duration_ms'] : 0,
        passed: Boolean(obj['passed']),
      };
    });
  }

  private async handleSaveAnnotation(): Promise<void> {
    if (!this.detail || !this.annComment.trim()) return;
    this.busyAction = true;
    try {
      await api.createPreviewAnnotation(this.detail.requirement.id, {
        selector: this.annSelector,
        element_label: this.annLabel || '页面位置',
        pos_x: this.annPosX,
        pos_y: this.annPosY,
        comment: this.annComment.trim(),
      });
      this.annComment = '';
      this.annLabel = '';
      this.annSelector = '';
      appState.showToast('已保存视觉标注，可继续标注或一键交给 AI 修改', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存标注失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async handleApplyAnnotations(): Promise<void> {
    if (!this.detail) return;
    this.busyAction = true;
    try {
      const res = await api.applyPreviewAnnotations(this.detail.requirement.id);
      appState.showToast(`已将 ${res.applied_count} 条视觉标注提交给 AI 修改`, 'success');
      this.tab = 'progress';
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '提交标注失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private async handleClarifyExisting(): Promise<void> {
    if (!this.detail) return;
    this.clarifying = true;
    try {
      const res = await api.clarifyRequirement(this.detail.requirement.id, this.clarifyAnswers);
      this.clarifyQuestions = res.clarifying_questions ?? [];
      this.clarifyPrdDraft = res.clarified_prd || '';
      this.clarifyCriteria = res.suggested_criteria ?? [];
      appState.showToast('AI 已整理产品需求草案与建议验收标准', 'success');
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '需求澄清失败', 'danger');
    } finally {
      this.clarifying = false;
    }
  }

  private async handleConfirmClarified(startNow: boolean): Promise<void> {
    if (!this.detail) return;
    const prd = this.clarifyPrdDraft.trim() || this.detail.requirement.clarified_prd || this.detail.requirement.description;
    const criteria = this.clarifyCriteria.length > 0
      ? this.clarifyCriteria
      : (this.detail.check_items ?? []).map((c) => c.title);
    this.busyAction = true;
    try {
      await api.confirmRequirementPRD(this.detail.requirement.id, {
        clarified_prd: prd,
        criteria,
        start_develop: startNow,
      });
      this.clarifyPrdDraft = '';
      this.clarifyQuestions = [];
      this.clarifyAnswers = '';
      appState.showToast(startNow ? '已确认需求并启动 AI 制作' : '已保存对齐后的需求与验收标准', 'success');
      if (startNow) this.tab = 'progress';
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存需求失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  private criteriaEditable(r: Requirement): boolean {
    return !['accepted', 'deploying', 'deployed'].includes(r.status);
  }

  private openCriteriaEditor(): void {
    const items = this.detail?.check_items ?? [];
    this.criteriaEditText = items.map((i) => i.title).join('\n');
    this.failItemId = '';
    this.criteriaEditing = true;
  }

  private async saveCriteriaItems(): Promise<void> {
    if (!this.detail) return;
    const titles = this.criteriaEditText
      .split('\n')
      .map((s) => s.trim())
      .filter(Boolean);
    if (titles.length === 0) {
      appState.showToast('至少保留 1 条验收标准', 'warning');
      return;
    }
    // 按出现次序为同名验收标准逐一配对原 id，避免重复标题在整表 PUT 中复用同一个 id。
    const pendingIds = new Map<string, string[]>();
    for (const item of this.detail.check_items ?? []) {
      const list = pendingIds.get(item.title) ?? [];
      list.push(item.id);
      pendingIds.set(item.title, list);
    }
    this.criteriaSaving = true;
    try {
      const res = await api.replaceAcceptanceItems(
        this.detail.requirement.id,
        titles.map((title) => {
          const id = pendingIds.get(title)?.shift();
          return { id, title };
        })
      );
      this.detail = { ...this.detail, check_items: res.check_items };
      this.criteriaEditing = false;
      appState.showToast('验收标准已保存', 'success');
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存验收标准失败', 'danger');
    } finally {
      this.criteriaSaving = false;
    }
  }

  private async signOffItem(itemId: string, verdict: 'passed' | 'failed' | 'pending', note = ''): Promise<void> {
    if (!this.detail) return;
    if (verdict === 'failed' && !note.trim()) {
      appState.showToast('请填写不通过的具体原因', 'warning');
      return;
    }
    this.signBusyId = itemId;
    try {
      await api.signOffAcceptanceItem(this.detail.requirement.id, itemId, { verdict, note: note.trim() });
      this.failItemId = '';
      this.failNote = '';
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存签核失败', 'danger');
    } finally {
      this.signBusyId = '';
    }
  }

  private aiStatusBadge(item: AcceptanceCheckItem) {
    if (item.ai_status === 'passed') return { cls: 'st-ok', label: '自检通过' };
    if (item.ai_status === 'failed') return { cls: 'st-err', label: '自检未通过' };
    if (item.ai_status === 'needs_review') return { cls: 'st-warn', label: '自检待人工核对' };
    return { cls: 'st-neutral', label: '待自检' };
  }

  private renderCriteriaCard(checkItems: AcceptanceCheckItem[], r: Requirement) {
    const editable = this.criteriaEditable(r);
    const canSign = r.status === 'reviewing';
    const signedCount = checkItems.filter((i) => i.verdict === 'passed').length;
    const failedCount = checkItems.filter((i) => i.verdict === 'failed').length;
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>验收标准</h2>
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <span class="badge ${failedCount > 0 ? 'st-err' : signedCount === checkItems.length && checkItems.length > 0 ? 'st-ok' : 'st-neutral'} tnum">
              ${failedCount > 0
                ? `${failedCount} 条不通过`
                : checkItems.length > 0
                  ? `已确认 ${signedCount}/${checkItems.length}`
                  : '暂无标准'}
            </span>
            ${editable
              ? this.criteriaEditing
                ? null
                : html`
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${this.criteriaSaving || this.busyAction}
                      @click=${this.openCriteriaEditor}
                    >
                      编辑验收标准
                    </button>
                  `
              : html`<span class="badge st-neutral">已验收冻结</span>`}
          </div>
        </div>

        ${this.criteriaEditing
          ? html`
              <div class="field">
                <label class="field-label">每行一条验收标准，可增删、改写或调整顺序，保存后按当前顺序生效</label>
                <textarea
                  class="textarea"
                  style="min-height:150px;"
                  .value=${this.criteriaEditText}
                  @input=${(e: Event) => {
                    this.criteriaEditText = (e.target as HTMLTextAreaElement).value;
                  }}
                ></textarea>
              </div>
              <div class="form-actions">
                <button
                  type="button"
                  class="btn btn-ghost btn-sm"
                  ?disabled=${this.criteriaSaving}
                  @click=${() => {
                    this.criteriaEditing = false;
                  }}
                >
                  取消
                </button>
                <button
                  type="button"
                  class="btn btn-primary btn-sm"
                  ?disabled=${this.criteriaSaving}
                  @click=${this.saveCriteriaItems}
                >
                  ${this.criteriaSaving ? '保存中...' : '保存验收标准'}
                </button>
              </div>
            `
          : checkItems.length === 0
            ? html`<mx-empty-state compact icon="check" title="暂无验收标准"></mx-empty-state>`
            : checkItems.map((item, idx) => {
                const ai = this.aiStatusBadge(item);
                const verdict = item.verdict || 'pending';
                return html`
                  <div class="criteria-item">
                    <div class="criteria-item-head">
                      <span class="criteria-index tnum">${idx + 1}</span>
                      <div class="criteria-item-body">
                        <div style="font-size:13px;line-height:1.55;font-weight:500;">${item.title}</div>
                        <div class="criteria-item-meta">
                          <span class="badge ${ai.cls}" style="font-size:11px;">${ai.label}</span>
                          <span class="badge ${verdict === 'passed' ? 'st-ok' : verdict === 'failed' ? 'st-err' : 'st-neutral'}" style="font-size:11px;">
                            ${verdict === 'passed' ? '已确认通过' : verdict === 'failed' ? '已标记不通过' : '待你确认'}
                          </span>
                          ${item.signed_by
                            ? html`<span class="muted" style="font-size:11px;">${item.signed_by}</span>`
                            : null}
                        </div>
                        ${item.evidence
                          ? html`<div class="muted" style="font-size:12px;margin-top:5px;line-height:1.5;">${item.evidence}</div>`
                          : null}
                        ${item.sign_note
                          ? html`<div style="font-size:12px;margin-top:5px;color:var(--mx-danger);">不通过原因：${item.sign_note}</div>`
                          : null}
                        ${canSign
                          ? this.failItemId === item.id
                            ? html`
                                <div class="criteria-note-box">
                                  <textarea
                                    class="textarea"
                                    style="min-height:60px;"
                                    placeholder="填写不通过的具体原因，便于 AI 准确修改"
                                    .value=${this.failNote}
                                    @input=${(e: Event) => {
                                      this.failNote = (e.target as HTMLTextAreaElement).value;
                                    }}
                                  ></textarea>
                                  <div class="criteria-item-actions" style="margin-top:0;">
                                    <button
                                      type="button"
                                      class="btn btn-ghost btn-sm"
                                      ?disabled=${this.signBusyId === item.id}
                                      @click=${() => {
                                        this.failItemId = '';
                                        this.failNote = '';
                                      }}
                                    >
                                      取消
                                    </button>
                                    <button
                                      type="button"
                                      class="btn btn-danger btn-sm"
                                      ?disabled=${this.signBusyId === item.id || !this.failNote.trim()}
                                      @click=${() => this.signOffItem(item.id, 'failed', this.failNote)}
                                    >
                                      ${this.signBusyId === item.id ? '保存中...' : '提交不通过'}
                                    </button>
                                  </div>
                                </div>
                              `
                            : html`
                                <div class="criteria-item-actions">
                                  ${verdict !== 'passed'
                                    ? html`
                                        <button
                                          type="button"
                                          class="btn btn-outline btn-sm"
                                          ?disabled=${this.signBusyId === item.id}
                                          @click=${() => this.signOffItem(item.id, 'passed')}
                                        >
                                          认可通过
                                        </button>
                                      `
                                    : null}
                                  ${verdict !== 'failed'
                                    ? html`
                                        <button
                                          type="button"
                                          class="btn btn-ghost btn-sm"
                                          ?disabled=${this.signBusyId === item.id}
                                          @click=${() => {
                                            this.failItemId = item.id;
                                            this.failNote = '';
                                          }}
                                        >
                                          标记不通过
                                        </button>
                                      `
                                    : null}
                                  ${verdict !== 'pending'
                                    ? html`
                                        <button
                                          type="button"
                                          class="btn btn-ghost btn-sm"
                                          ?disabled=${this.signBusyId === item.id}
                                          @click=${() => this.signOffItem(item.id, 'pending')}
                                        >
                                          撤销签核
                                        </button>
                                      `
                                    : null}
                                </div>
                              `
                          : null}
                      </div>
                    </div>
                  </div>
                `;
              })}
      </div>
    `;
  }

  private buildSelfTestData(): { status: string; summary: string; checks: SelfTestCheckView[]; durationMs: number } {
    const d = this.detail;
    if (!d) return { status: 'pending', summary: '', checks: [], durationMs: 0 };
    if (d.requirement.status === 'testing') {
      return { status: 'running', summary: '系统正在隔离环境中自动验证构建与核心功能，请稍候…', checks: [], durationMs: 0 };
    }
    const latestReport = d.reports?.[0];
    const latestTest = d.test_runs?.[0];
    const rawChecks = (latestReport?.gate_results?.['checks'] as Array<Record<string, unknown>> | undefined)
      ?? (latestTest?.suites as Array<Record<string, unknown>> | undefined)
      ?? [];

    const checks: SelfTestCheckView[] = rawChecks.map((item, idx) => {
      const st = String(item['status'] ?? 'passed');
      const normStatus: SelfTestCheckView['status'] =
        st === 'failed' ? 'failed' : st === 'skipped' || st === 'unverified' ? 'skipped' : 'passed';
      return {
        id: String(item['id'] ?? `ck-${idx}`),
        title: String(item['title'] ?? item['name'] ?? `检查项 ${idx + 1}`),
        category: String(item['category'] ?? 'test'),
        status: normStatus,
        summary: String(
          item['summary'] ??
            (normStatus === 'passed'
              ? '检查已通过，功能运行正常。'
              : normStatus === 'failed'
                ? String(item['error'] ?? '该项检查未通过，请展开技术详情或交由 AI 修复。')
                : '暂未自动验证，建议在下方预览中人工核对。')
        ),
        durationMs: typeof item['duration_ms'] === 'number' ? item['duration_ms'] : undefined,
        command: typeof item['command'] === 'string' ? item['command'] : undefined,
        output: typeof item['output'] === 'string'
          ? item['output']
          : typeof item['error'] === 'string'
            ? item['error']
            : undefined,
      };
    });

    const summary =
      typeof latestReport?.gate_results?.['business_summary'] === 'string'
        ? String(latestReport.gate_results['business_summary'])
        : '';
    const status = latestTest?.status
      ?? (latestReport?.gate_results?.['unverified'] ? 'unverified' : latestReport ? 'passed' : 'pending');
    return { status, summary, checks, durationMs: latestTest?.duration_ms ?? 0 };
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
      appState.showToast('当前正在执行自动检查或发布流程，请等待完成后再发起新一轮修改', 'warning');
      return;
    }
    await this.transition('developing', note, '补充 AI 指令');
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
      evaluated_at: typeof obj.evaluated_at === 'string' ? obj.evaluated_at : undefined,
    };
  }

  private verificationMethodLabel(method?: string): string {
    switch (method) {
      case 'unit_test':
        return '单元测试核验';
      case 'api_probe':
        return '接口探测核验';
      case 'cli_check':
        return '命令行核验';
      case 'web_preview':
        return '真实预览核验';
      default:
        return '综合核验';
    }
  }

  /** 在「制作与自测」中只读展示独立验收智能体的界面视觉体检记录（无一键优化按钮）。 */
  private renderReadOnlyUIReviewCard(review: UIReviewReport) {
    const badgeCls = review.score >= 85 ? 'st-ok' : review.score >= 70 ? 'st-info' : 'st-warn';
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>独立视觉体检记录</h2>
          <span class="badge ${badgeCls} tnum">${review.score} 分 · ${review.verdict}</span>
        </div>
        ${review.summary
          ? html`<p style="margin:0 0 12px;font-size:13px;line-height:1.6;color:var(--mx-text);">${review.summary}</p>`
          : null}
        ${review.highlights.length > 0
          ? html`
              <div style="margin-bottom:12px;">
                <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">核验通过要点</div>
                <div style="display:flex;flex-wrap:wrap;gap:6px;">
                  ${review.highlights.map((h) => html`<span class="badge st-ok">✓ ${h}</span>`)}
                </div>
              </div>
            `
          : null}
        ${review.issues.length > 0
          ? html`
              <div>
                <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:6px;">体检发现项</div>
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
            `
          : html`<div class="muted" style="font-size:12.5px;">未发现视觉异常</div>`}
      </div>
    `;
  }

  private toggleAcceptanceDrawer(next: AcceptanceDrawer): void {
    this.acceptanceDrawer = this.acceptanceDrawer === next ? 'none' : next;
  }

  private renderDiff(fc: FileChange | undefined) {
    if (!fc) {
      return html`<mx-empty-state compact icon="file-text" title="暂无代码变更"></mx-empty-state>`;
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
    const projectType = this.resolveProjectType();
    const isWebProject = projectType === 'web' || Boolean(reports[0]?.preview_url);
    const cliSamples = this.extractCLISamples();
    const apiEndpoints = this.extractBackendEndpoints();
    const desktopVer = this.extractDesktopVerification();
    const generalVer = this.extractGeneralVerification();
    const latestPreview =
      reports[0]?.preview_url || (isWebProject && (r.status === 'reviewing' || r.status === 'accepted' || r.status === 'deployed') ? `/preview/${r.id}/` : '');
    const isRunning = Boolean(d.active_job_id) || r.status === 'developing';
    const annotations = d.annotations ?? [];
    const openAnnotations = annotations.filter((a) => a.status === 'open');
    const attachments = d.attachments ?? [];
    const selfTest = this.buildSelfTestData();
    const canRetest = !['draft', 'planning', 'plan_review', 'developing', 'testing', 'deploying'].includes(r.status);
    const snapshotArtifacts = (this.detail?.artifacts ?? []).filter(
      (a) =>
        typeof a['storage_path'] === 'string' &&
        String(a['storage_path']).startsWith('/api/v1/artifacts/file/')
    );
    const isPipelineBusy = ['developing', 'planning', 'testing', 'deploying'].includes(r.status);
    const canSubmitFeedback = ['reviewing', 'accepted', 'deployed', 'failed'].includes(r.status);
    const deployedSlug = appState.projects.find((p) => p.id === this.projectId)?.slug || '';
    const criteriaVerification = reports[0]?.gate_results?.['criteria_verification'] as
      | { summary?: string; verification_method?: string }
      | undefined;
    const uiReview = this.extractUIReview(reports[0]);

    return html`
      <div class="page-header">
        <div>
          <div class="page-back" style="margin-bottom:8px;">
            <button
              class="btn btn-ghost btn-sm"
              @click=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
            >
              ${mxIcon('arrow-left', 14)} 返回需求列表
            </button>
          </div>
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <span class="mono muted">#${r.seq_number}</span>
            <h1 class="page-title">${r.title}</h1>
            <span class="badge st-neutral">${this.projectTypeLabel(projectType)}</span>
            <span class="badge ${r.priority === 'P0' ? 'tag-p0' : r.priority === 'P1' ? 'tag-p1' : 'tag-p2'}">
              ${r.priority}
            </span>
            <span class="badge ${meta.tone === 'ai' ? 'st-ai' : meta.tone === 'success' ? 'st-ok' : meta.tone === 'warning' ? 'st-warn' : meta.tone === 'danger' ? 'st-err' : 'st-info'}">
              <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
            </span>
          </div>
          ${r.business_summary || r.description
            ? html`<p class="page-subtitle">${r.business_summary || r.description}</p>`
            : null}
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

      <div style="display:flex;align-items:center;justify-content:space-between;border-bottom:1px solid var(--mx-border);margin-bottom:20px;flex-wrap:wrap;gap:12px;">
        <div class="tabs" style="border-bottom:none;">
          ${(
            [
              { k: 'acceptance', l: '真实验收台', c: openAnnotations.length || null },
              { k: 'align', l: '需求与对齐', c: checkItems.length || attachments.length || null },
              { k: 'progress', l: '制作与自测', c: testRuns.length || null },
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
        <div class="muted tnum" style="font-size:12px;padding-bottom:8px;">
          第 ${Math.max(1, r.current_round)} 轮迭代 · 更新于 ${formatRelativeTime(r.updated_at)}
        </div>
      </div>

      ${this.tab === 'acceptance'
        ? html`
            <div class="acceptance-stage">
              ${isWebProject && latestPreview
                ? html`
                    <mx-device-preview
                      immersive
                      .url=${latestPreview}
                      .title=${r.title}
                      .inspectMode=${this.inspectMode}
                      showShare
                      @toggle-inspect=${(e: CustomEvent<{ active: boolean }>) => {
                        this.inspectMode = e.detail.active;
                      }}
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
                          appState.showToast(`已生成 72h 免登录体验链接并复制：${fullUrl}`, 'success');
                        } catch (err) {
                          appState.showToast(err instanceof ApiClientError ? err.message : '生成分享链接失败', 'danger');
                        }
                      }}
                    ></mx-device-preview>
                  `
                : isWebProject && snapshotArtifacts.length > 0
                  ? html`
                      <div class="card card-pad">
                        <div class="section-head">
                          <h2>界面静态快照</h2>
                          <span class="badge st-neutral">实时预览暂不可用</span>
                        </div>
                        <div class="grid-2" style="gap:12px;">
                          ${snapshotArtifacts.map((a) => {
                            const imgUrl = String(a['storage_path']);
                            const label = String(a['route_or_label'] || a['name'] || '验收快照');
                            return html`
                              <button
                                type="button"
                                class="snapshot-card"
                                aria-label=${`查看快照大图：${label}`}
                                @click=${() => (this.lightboxUrl = imgUrl)}
                              >
                                <img
                                  src=${imgUrl}
                                  alt=${label}
                                  style="width:100%;height:220px;object-fit:cover;object-position:top;display:block;"
                                />
                                <div style="padding:8px 10px;font-size:12px;font-weight:500;">${label}</div>
                              </button>
                            `;
                          })}
                        </div>
                      </div>
                    `
                  : html`
                      <mx-nonweb-acceptance
                        .projectType=${projectType}
                        .samples=${cliSamples}
                        .endpoints=${apiEndpoints}
                        .desktopFramework=${desktopVer.framework}
                        .desktopArtifacts=${desktopVer.artifacts}
                        .generalSummary=${generalVer}
                        .trialResult=${this.trialResult}
                        .busy=${this.trialBusy}
                        .devMode=${appState.devMode}
                        @run-trial=${this.handleRunTrial}
                        @export-source=${this.handleExportSource}
                      ></mx-nonweb-acceptance>
                    `}

              ${this.renderCriteriaCard(checkItems, r)}

              <div class="sticky-dock">
                ${this.acceptanceDrawer === 'summary'
                  ? html`
                      <div class="dock-drawer">
                        <div class="section-head" style="margin-bottom:10px;">
                          <div style="display:flex;align-items:center;gap:8px;">
                            <h2>本轮交付说明</h2>
                            <span class="badge st-ai">第 ${Math.max(1, r.current_round)} 轮</span>
                          </div>
                          <button
                            type="button"
                            class="btn btn-ghost btn-sm"
                            @click=${() => (this.acceptanceDrawer = 'none')}
                          >
                            收起
                          </button>
                        </div>
                        <mx-markdown
                          compact
                          .content=${reports[0]?.ai_change_summary || latestRun?.summary || '暂无交付说明'}
                        ></mx-markdown>
                      </div>
                    `
                  : null}

                ${this.acceptanceDrawer === 'feedback'
                  ? html`
                      <div class="dock-drawer">
                        <div class="section-head" style="margin-bottom:12px;">
                          <div style="display:flex;align-items:center;gap:8px;">
                            <h2>体验反馈与视觉批注</h2>
                            ${openAnnotations.length > 0
                              ? html`<span class="badge st-warn tnum">${openAnnotations.length} 条待改批注</span>`
                              : null}
                          </div>
                          <button
                            type="button"
                            class="btn btn-ghost btn-sm"
                            @click=${() => (this.acceptanceDrawer = 'none')}
                          >
                            收起
                          </button>
                        </div>

                        ${this.annLabel
                          ? html`
                              <div class="field" style="padding:12px;border-radius:10px;border:1px solid var(--mx-border);background:var(--mx-surface-subtle);margin-bottom:14px;">
                                <div class="row-between" style="margin-bottom:8px;">
                                  <span class="badge st-ai">已选中元素：${this.annLabel}</span>
                                  <button
                                    type="button"
                                    class="btn btn-ghost btn-sm"
                                    @click=${() => {
                                      this.annLabel = '';
                                      this.annComment = '';
                                    }}
                                  >
                                    取消选中
                                  </button>
                                </div>
                                <textarea
                                  class="textarea"
                                  style="min-height:68px;"
                                  placeholder="描述希望这里改成什么效果..."
                                  .value=${this.annComment}
                                  @input=${(e: Event) => {
                                    this.annComment = (e.target as HTMLTextAreaElement).value;
                                  }}
                                ></textarea>
                                <div style="display:flex;justify-content:flex-end;margin-top:8px;">
                                  <button
                                    type="button"
                                    class="btn btn-primary btn-sm"
                                    ?disabled=${this.busyAction || !this.annComment.trim()}
                                    @click=${this.handleSaveAnnotation}
                                  >
                                    保存这条标注
                                  </button>
                                </div>
                              </div>
                            `
                          : null}

                        ${openAnnotations.length > 0
                          ? html`
                              <div class="stack-sm" style="margin-bottom:14px;">
                                ${openAnnotations.map(
                                  (a) => html`
                                    <div class="ann-row">
                                      <div style="font-weight:600;margin-bottom:2px;">${a.element_label || '页面位置'}</div>
                                      <div class="muted">${a.comment}</div>
                                    </div>
                                  `
                                )}
                                <button
                                  type="button"
                                  class="btn btn-primary btn-sm"
                                  ?disabled=${this.busyAction}
                                  @click=${this.handleApplyAnnotations}
                                >
                                  ${mxIcon('sparkles', 13)} 一键把 ${openAnnotations.length} 条标注交给 AI 修改
                                </button>
                              </div>
                            `
                          : null}

                        ${canSubmitFeedback
                          ? html`
                              <div class="field" style="margin-bottom:10px;">
                                <div class="row-between" style="margin-bottom:6px;">
                                  <label class="field-label" style="margin:0;">修改意见</label>
                                  <label class="btn btn-ghost btn-sm" style="cursor:pointer;">
                                    ${this.uploadingAtt ? '上传中...' : '📎 附截图参考'}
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
                                  style="min-height:76px;"
                                  placeholder="填写具体体验问题或修改要求..."
                                  .value=${this.reviewNote}
                                  @input=${(e: Event) => {
                                    this.reviewNote = (e.target as HTMLTextAreaElement).value;
                                  }}
                                ></textarea>
                              </div>
                              <div style="display:flex;justify-content:flex-end;gap:8px;">
                                <button
                                  type="button"
                                  class="btn btn-primary btn-sm"
                                  ?disabled=${this.busyAction || !this.reviewNote.trim()}
                                  @click=${() => {
                                    if (!this.reviewNote.trim()) {
                                      appState.showToast('请先填写希望 AI 调整的地方', 'warning');
                                      return;
                                    }
                                    this.acceptanceDrawer = 'none';
                                    void this.transition('developing', this.reviewNote.trim(), '按意见继续修改');
                                  }}
                                >
                                  ${r.status === 'reviewing' ? '提交修改意见' : '继续优化一轮'}
                                </button>
                              </div>
                            `
                          : null}
                      </div>
                    `
                  : null}

                <div class="dock-bar">
                  <div class="dock-group">
                    <button
                      type="button"
                      class="btn ${this.acceptanceDrawer === 'summary' ? 'btn-secondary' : 'btn-ghost'} btn-sm"
                      @click=${() => this.toggleAcceptanceDrawer('summary')}
                    >
                      本轮交付说明 · 第 ${Math.max(1, r.current_round)} 轮
                    </button>
                    <button
                      type="button"
                      class="btn ${this.acceptanceDrawer === 'feedback' ? 'btn-secondary' : 'btn-ghost'} btn-sm"
                      @click=${() => this.toggleAcceptanceDrawer('feedback')}
                    >
                      视觉批注
                      ${openAnnotations.length > 0
                        ? html`<span class="badge st-warn tnum" style="margin-left:4px;">${openAnnotations.length}</span>`
                        : null}
                    </button>
                  </div>

                  <div class="dock-group">
                    ${isPipelineBusy
                      ? html`
                          <span class="badge st-ai">
                            <span class="dot pulse"></span>${meta.label}
                          </span>
                          <button
                            type="button"
                            class="btn btn-outline btn-sm"
                            @click=${() => {
                              this.tab = 'progress';
                            }}
                          >
                            查看制作与自测
                          </button>
                        `
                      : html`
                          ${['reviewing', 'accepted', 'deployed', 'failed'].includes(r.status)
                            ? html`
                                <button
                                  type="button"
                                  class="btn btn-outline btn-sm"
                                  ?disabled=${this.busyAction}
                                  @click=${() => this.toggleAcceptanceDrawer('feedback')}
                                >
                                  ${r.status === 'reviewing' ? '提出修改意见' : '继续优化一轮'}
                                </button>
                              `
                            : null}
                          ${r.status === 'reviewing'
                            ? html`
                                <button
                                  type="button"
                                  class="btn btn-primary btn-sm"
                                  ?disabled=${this.busyAction}
                                  @click=${() => this.transition('accepted', this.reviewNote.trim() || '验收通过', '通过验收')}
                                >
                                  ${mxIcon('check', 14)} 通过验收
                                </button>
                              `
                            : null}
                          ${r.status === 'deployed' && deployedSlug
                            ? html`
                                <a
                                  class="btn btn-secondary btn-sm"
                                  href="/apps/${deployedSlug}/"
                                  target="_blank"
                                  rel="noopener noreferrer"
                                >
                                  ${mxIcon('external', 14)} 打开已上线应用
                                </a>
                              `
                            : null}
                        `}
                  </div>
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'align'
        ? html`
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

              <div class="grid-2">
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>需求说明与 AI 对齐</h2>
                    <button
                      type="button"
                      class="btn btn-outline btn-sm"
                      ?disabled=${this.clarifying || this.busyAction}
                      @click=${this.handleClarifyExisting}
                    >
                      ${mxIcon('sparkles', 13)} ${this.clarifying ? 'AI 梳理中...' : 'AI 帮我细化需求'}
                    </button>
                  </div>
                  ${r.business_summary || r.description
                    ? html`<p style="margin:0 0 12px;font-size:13.5px;line-height:1.7;color:var(--mx-text);">
                        ${r.business_summary || r.description}
                      </p>`
                    : html`<mx-empty-state compact icon="file-text" title="暂无需求说明"></mx-empty-state>`}
                  ${r.clarified_prd || r.plan_markdown
                    ? html`
                        <details class="tech-drawer">
                          <summary>查看完整需求文档</summary>
                          <div class="tech-drawer-body">
                            ${r.clarified_prd
                              ? html`
                                  <div>
                                    <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:8px;">产品需求说明</div>
                                    <mx-markdown .content=${r.clarified_prd}></mx-markdown>
                                  </div>
                                `
                              : null}
                            ${r.plan_markdown
                              ? html`
                                  <div>
                                    <div class="muted" style="font-size:12px;font-weight:600;margin-bottom:8px;">实现方案</div>
                                    <mx-markdown .content=${r.plan_markdown}></mx-markdown>
                                  </div>
                                `
                              : null}
                          </div>
                        </details>
                      `
                    : null}

                  <div style="margin-top:16px;padding-top:14px;border-top:1px solid var(--mx-border);">
                    <div class="field">
                      <label class="field-label">补充你的产品想法或回答 AI 澄清问题</label>
                      <textarea
                        class="textarea"
                        style="min-height:74px;"
                        placeholder="补充需求细节或回答澄清问题"
                        .value=${this.clarifyAnswers}
                        @input=${(e: Event) => {
                          this.clarifyAnswers = (e.target as HTMLTextAreaElement).value;
                        }}
                      ></textarea>
                    </div>
                    ${this.clarifyQuestions.length > 0
                      ? html`
                          <div class="ann-row" style="margin-bottom:12px;">
                            <div style="font-weight:600;margin-bottom:6px;">建议确认的产品细节：</div>
                            ${this.clarifyQuestions.map((q, idx) => html`<div class="muted" style="margin-bottom:3px;">${idx + 1}. ${q}</div>`)}
                          </div>
                        `
                      : null}
                    ${this.clarifyPrdDraft
                      ? html`
                          <div class="field">
                            <label class="field-label">AI 整理后的需求草案（可修改）</label>
                            <textarea
                              class="textarea"
                              style="min-height:110px;"
                              .value=${this.clarifyPrdDraft}
                              @input=${(e: Event) => {
                                this.clarifyPrdDraft = (e.target as HTMLTextAreaElement).value;
                              }}
                            ></textarea>
                          </div>
                          <div class="form-actions">
                            <button
                              type="button"
                              class="btn btn-outline btn-sm"
                              ?disabled=${this.busyAction}
                              @click=${() => this.handleConfirmClarified(false)}
                            >
                              保存需求与验收标准
                            </button>
                            ${r.status === 'draft'
                              ? html`
                                  <button
                                    type="button"
                                    class="btn btn-primary btn-sm"
                                    ?disabled=${this.busyAction}
                                    @click=${() => this.handleConfirmClarified(true)}
                                  >
                                    确认并开始制作
                                  </button>
                                `
                              : null}
                          </div>
                        `
                      : null}
                  </div>
                </div>

                <div class="col-stack">
                  ${this.renderCriteriaCard(checkItems, r)}

                  <div class="card card-pad">
                    <div class="section-head">
                      <h2>参考图片与文档</h2>
                      <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                        ${this.uploadingAtt ? '上传中...' : '📎 上传参考'}
                        <input
                          type="file"
                          style="display:none;"
                          ?disabled=${this.uploadingAtt}
                          @change=${(e: Event) => this.handleQuickAttach(e, 'followup')}
                        />
                      </label>
                    </div>
                    ${attachments.length === 0
                      ? html`<mx-empty-state compact icon="file-text" title="暂无参考附件"></mx-empty-state>`
                      : html`
                          <div class="stack-sm">
                            ${attachments.map(
                              (att) => html`
                                <div class="ann-row" style="display:flex;align-items:center;justify-content:space-between;gap:8px;">
                                  <span class="truncate" style="font-weight:500;">${att.name}</span>
                                  <span class="muted" style="font-size:11.5px;flex-shrink:0;">${att.kind === 'image' ? '参考图' : '文档'}</span>
                                </div>
                              `
                            )}
                          </div>
                        `}
                  </div>
                </div>
              </div>
            </div>
          `
        : null}

      ${this.tab === 'progress'
        ? html`
            <div class="col-stack">
              <mx-self-test-card
                .status=${selfTest.status}
                .summary=${selfTest.summary}
                .checks=${selfTest.checks}
                .durationMs=${selfTest.durationMs}
                .canRetest=${canRetest}
                .busy=${this.busyAction}
                @retest=${this.handleRetest}
              ></mx-self-test-card>

              ${checkItems.length > 0 || criteriaVerification?.summary
                ? html`
                    <div class="card card-pad">
                      <div class="section-head">
                        <h2>独立验收智能体自检结论</h2>
                        ${criteriaVerification?.verification_method
                          ? html`<span class="badge st-info">${this.verificationMethodLabel(criteriaVerification.verification_method)}</span>`
                          : html`<span class="badge st-neutral tnum">${checkItems.length} 项</span>`}
                      </div>
                      ${criteriaVerification?.summary
                        ? html`<p style="margin:0 0 12px;font-size:13.5px;line-height:1.65;">${criteriaVerification.summary}</p>`
                        : null}
                      ${checkItems.map(
                        (item, idx) => html`
                          <div class="criteria-readonly-row">
                            <span class="criteria-index tnum">${idx + 1}</span>
                            <div style="flex:1;min-width:0;">
                              <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                                <span style="font-size:13px;font-weight:500;">${item.title}</span>
                                <span
                                  class="badge ${item.ai_status === 'passed'
                                    ? 'st-ok'
                                    : item.ai_status === 'failed'
                                      ? 'st-err'
                                      : item.ai_status === 'needs_review'
                                        ? 'st-warn'
                                        : 'st-neutral'}"
                                  style="font-size:11px;"
                                >
                                  ${item.ai_status === 'passed'
                                    ? '独立自检通过'
                                    : item.ai_status === 'failed'
                                      ? '独立自检未通过'
                                      : item.ai_status === 'needs_review'
                                        ? '待人工核对'
                                        : '待自检'}
                                </span>
                              </div>
                              ${item.evidence
                                ? html`
                                    <div class="muted" style="font-size:12px;margin-top:4px;line-height:1.5;">
                                      ${item.evidence}
                                    </div>
                                  `
                                : null}
                            </div>
                          </div>
                        `
                      )}
                    </div>
                  `
                : null}

              ${uiReview ? this.renderReadOnlyUIReviewCard(uiReview) : null}

              ${snapshotArtifacts.length > 0
                ? html`
                    <div class="card card-pad">
                      <div class="section-head">
                        <h2>自检采集的界面快照</h2>
                        <span class="badge st-ok">真实渲染证据</span>
                      </div>
                      <div class="grid-2" style="gap:12px;">
                        ${snapshotArtifacts.map((a) => {
                          const imgUrl = String(a['storage_path']);
                          const label = String(a['route_or_label'] || a['name'] || '验收快照');
                          return html`
                            <button
                              type="button"
                              class="snapshot-card"
                              aria-label=${`查看快照大图：${label}`}
                              @click=${() => (this.lightboxUrl = imgUrl)}
                            >
                              <img
                                src=${imgUrl}
                                alt=${label}
                                style="width:100%;height:150px;object-fit:cover;object-position:top;display:block;"
                              />
                              <div style="padding:8px 10px;font-size:12px;font-weight:500;">${label}</div>
                            </button>
                          `;
                        })}
                      </div>
                    </div>
                  `
                : null}

              <div class="card card-pad">
                <div class="section-head">
                  <h2>实时协作与补充指令</h2>
                  <span class="badge ${isRunning ? 'st-ai' : 'st-ok'}">
                    <span class="dot ${isRunning ? 'pulse' : ''}"></span>
                    ${isRunning ? 'AI 正在制作中' : '等待你的下一步指令'}
                  </span>
                </div>
                <mx-agent-session-panel
                  hideControlBar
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
                <form class="composer" style="margin-top:14px;border-radius:10px;border:1px solid var(--mx-border);" @submit=${this.sendFollowUp}>
                  <label
                    class="btn btn-outline btn-sm composer-action"
                    style="cursor:pointer;"
                    title="上传参考截图或文档"
                  >
                    ${this.uploadingAtt ? '上传中...' : '📎 附参考'}
                    <input
                      type="file"
                      style="display:none;"
                      ?disabled=${this.uploadingAtt}
                      @change=${(e: Event) => this.handleQuickAttach(e, 'followup')}
                    />
                  </label>
                  <input
                    class="input composer-input"
                    placeholder="随时用自然语言补充要求或调整方向..."
                    .value=${this.followUpNote}
                    @input=${(e: Event) => {
                      this.followUpNote = (e.target as HTMLInputElement).value;
                    }}
                  />
                  ${this.agentSession && (this.agentRunning || isRunning)
                    ? html`
                        <button
                          type="button"
                          class="btn btn-danger btn-sm composer-action"
                          ?disabled=${this.busyAction}
                          @click=${this.onStopAgent}
                        >
                          ${mxIcon('square', 12)} 暂停
                        </button>
                      `
                    : null}
                  <button
                    class="btn btn-primary btn-sm composer-action"
                    ?disabled=${this.busyAction || !this.followUpNote.trim()}
                  >
                    ${mxIcon('arrow-up', 13)} 发送
                  </button>
                </form>
              </div>

              ${this.deploySession
                ? html`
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
                  `
                : null}

              <details class="tech-drawer">
                <summary>
                  <span>开发者技术详情（变更 ${fileChanges.length} 个文件）</span>
                </summary>
                <div class="tech-drawer-body">
                  <div class="grid-4" style="gap:10px;">
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">研发分支</div>
                      <div class="mono truncate" style="font-size:12.5px;font-weight:600;margin-top:4px;">${r.branch_name || '—'}</div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">最新提交</div>
                      <div class="mono" style="font-size:12.5px;font-weight:600;margin-top:4px;">
                        ${r.latest_commit_sha ? r.latest_commit_sha.slice(0, 8) : '待提交'}
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">代码变更行</div>
                      <div class="tnum" style="font-size:13px;font-weight:600;margin-top:4px;">
                        <span style="color:var(--mx-ok);">+${Math.max(latestRun?.additions ?? fileChanges.reduce((a, b) => a + b.additions, 0), this.liveStats.additions)}</span>
                        <span style="color:var(--mx-err);margin-left:6px;">-${Math.max(latestRun?.deletions ?? fileChanges.reduce((a, b) => a + b.deletions, 0), this.liveStats.deletions)}</span>
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">累计 Token</div>
                      <div class="mono tnum" style="font-size:13px;font-weight:600;margin-top:4px;">${formatTokens(r.token_total)}</div>
                    </div>
                  </div>

                  <div class="card">
                    <div class="card-header">
                      <span style="font-weight:600;">AI 执行原始日志</span>
                      <span class="muted tnum" style="font-size:12px;">${this.logs.length} 条</span>
                    </div>
                    <div class="log" style="border-radius:0;min-height:160px;max-height:280px;">
                      ${this.logs.length === 0
                        ? html`<div class="log-line"><span class="log-dim">暂无日志</span></div>`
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
                    </div>
                  </div>

                  <div class="card">
                    <div class="card-header">
                      <span style="font-weight:600;">代码变更 Diff（${fileChanges.length} 个文件）</span>
                    </div>
                    <div class="diff-split">
                      <div class="diff-files">
                        ${fileChanges.length === 0
                          ? html`<mx-empty-state compact icon="file-text" title="暂无变更文件"></mx-empty-state>`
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

                  ${deps.length > 0
                    ? html`
                        <div class="card">
                          <div class="card-header">
                            <span style="font-weight:600;">关联部署记录</span>
                            <button
                              class="btn btn-outline btn-sm"
                              @click=${() => appState.navigate(`/projects/${this.projectId}/deployments`)}
                            >
                              前往上线发布页
                            </button>
                          </div>
                          <div class="table-wrap">
                            <table class="mx-table">
                              <thead>
                                <tr>
                                  <th>版本标签</th>
                                  <th>状态</th>
                                  <th style="text-align:right;">发布时间</th>
                                </tr>
                              </thead>
                              <tbody>
                                ${deps.map(
                                  (dep) => html`
                                    <tr>
                                      <td class="mono" style="font-weight:600;">${dep.version_tag}</td>
                                      <td><span class="badge st-info">${dep.status}</span></td>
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
                </div>
              </details>
            </div>
          `
        : null}

      ${this.lightboxUrl
        ? html`
            <div
              style="position:fixed;inset:0;z-index:120;background:var(--mx-overlay-strong);display:grid;place-items:center;padding:24px;cursor:zoom-out;"
              @click=${() => (this.lightboxUrl = '')}
            >
              <img
                src=${this.lightboxUrl}
                alt="验收截图大图"
                style="max-width:92vw;max-height:88vh;border-radius:12px;box-shadow:var(--mx-shadow-lightbox);background:var(--mx-surface);"
              />
            </div>
          `
        : null}
    `;
  }
}
