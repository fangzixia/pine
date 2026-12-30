import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  formatTokens,
  projectTypeLabel,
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
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
  pineLogStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import { VirtualLogWindow } from '../components/pine-virtual-log';
import '../components/pine-status-stepper';
import '../components/pine-device-preview';
import '../components/pine-charts';
import '../components/pine-agent-panel';
import '../components/pine-markdown';
import '../components/pine-self-test-card';
import type { SelfTestCheckView } from '../components/pine-self-test-card';
import '../components/pine-nonweb-acceptance';
import '../components/pine-empty-state';
import '../components/pine-ai-composer';
import '../components/ui';
import type { PineTabItem } from '../components/ui';
import '../components/templates';
import type { AIComposerAttachment, AIComposerSubmitDetail } from '../components/pine-ai-composer';
import type {
  AcceptanceTrialEventDetail,
  APIEndpointItem,
  DeliverableArtifactItem,
  DesktopDeliverableItem,
  NonWebSampleRun,
} from '../components/pine-nonweb-acceptance';

type DetailTab = 'acceptance' | 'align' | 'progress';
type AcceptanceDrawer = 'none' | 'summary' | 'feedback';

/**
 * 需求详情、AI 制作自测与全宽沉浸式真实验收工作台。
 */
@customElement('pine-requirement-detail-view')
export class PineRequirementDetailView extends LitElement {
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
  @state() private followUpAttachments: AIComposerAttachment[] = [];
  @state() private reviewNote = '';
  @state() private reviewAttachments: AIComposerAttachment[] = [];
  @state() private lightboxUrl = '';
  @state() private busyAction = false;
  @state() private uploadingAtt = false;
  @state() private inspectMode = false;
  @state() private annLabel = '';
  @state() private annSelector = '';
  @state() private annPosX = 50;
  @state() private annPosY = 50;
  @state() private annComment = '';
  @state() private analysisAnswers: Record<string, string> = {};
  @state() private analysisAdjustNote = '';
  @state() private analysisAttachments: AIComposerAttachment[] = [];
  @state() private trialBusy = false;
  @state() private trialResult: AcceptanceTrialResult | null = null;
  @state() private liveStats = { turns: 0, toolCalls: 0, additions: 0, deletions: 0 };
  @state() private logScrollTop = 0;
  @state() private logViewportHeight = 320;
  @state() private logAutoFollow = true;

  private stopSSE: (() => void) | null = null;
  private readonly logVirtual = new VirtualLogWindow(22, 14, 6);
  private readonly seenLogIds = new Set<number>();
  private readonly pendingLogs: JobLog[] = [];
  private logFlushRaf = 0;
  private logResizeObserver?: ResizeObserver;

  private readonly onInspectorMessage = (e: MessageEvent): void => {
    if (e.origin !== window.location.origin) return;
    const data = e.data as {
      type?: string;
      selector?: string;
      element_label?: string;
      pos_x?: number;
      pos_y?: number;
    } | null;
    if (data?.type !== 'pine-inspect-select') return;
    this.tab = 'acceptance';
    this.acceptanceDrawer = 'feedback';
    this.annLabel = data.element_label || '页面元素';
    this.annSelector = data.selector || '';
    this.annPosX = typeof data.pos_x === 'number' ? data.pos_x : 50;
    this.annPosY = typeof data.pos_y === 'number' ? data.pos_y : 50;
    appState.showToast(`已选中「${this.annLabel}」，请在下方填写修改意见`, 'info');
  };

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    pineLogStyles,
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
      }
      .dock-drawer {
        background: var(--pine-surface);
        border: 1px solid var(--pine-border-strong);
        border-radius: var(--pine-radius-lg);
        box-shadow: var(--pine-shadow-lg);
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
        background: var(--pine-surface);
        border: 1px solid var(--pine-border-strong);
        border-radius: var(--pine-radius-lg);
        box-shadow: var(--pine-shadow-md);
      }
      .dock-group {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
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
        border-right: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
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
        border-bottom: 1px solid var(--pine-border-subtle);
        background: transparent;
        text-align: left;
        cursor: pointer;
        font-size: 12px;
        color: var(--pine-text);
      }
      .diff-file-btn:hover {
        background: var(--pine-surface);
      }
      .diff-file-btn.active {
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 600;
      }
      .diff-code {
        overflow: auto;
        max-height: 400px;
        font-family: var(--pine-font-mono);
        font-size: 12px;
        line-height: 1.65;
        background: var(--pine-surface);
      }
      .diff-line {
        display: flex;
        padding: 0 12px;
        white-space: pre;
      }
      .diff-line.add {
        background: var(--pine-success-soft);
        color: var(--pine-success);
      }
      .diff-line.del {
        background: var(--pine-danger-soft);
        color: var(--pine-danger);
      }
      .diff-line.hunk {
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
      }
      .tech-drawer {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-lg);
        background: var(--pine-surface);
        overflow: hidden;
      }
      .tech-drawer > summary {
        padding: 14px 18px;
        cursor: pointer;
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-text-secondary);
        user-select: none;
        display: flex;
        align-items: center;
        justify-content: space-between;
      }
      .tech-drawer > summary:hover {
        background: var(--pine-surface-subtle);
      }
      .tech-drawer-body {
        padding: 0 18px 18px;
        border-top: 1px solid var(--pine-border-subtle);
        display: flex;
        flex-direction: column;
        gap: 16px;
        padding-top: 16px;
      }
      .ann-row {
        padding: 10px 12px;
        border-radius: 9px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        font-size: 12.5px;
      }
      .diff-ln {
        width: 38px;
        flex-shrink: 0;
        color: var(--pine-text-faint);
        user-select: none;
      }
      .stat-box {
        padding: 12px;
        border-radius: var(--pine-radius-md);
        background: var(--pine-surface-subtle);
        border: 1px solid var(--pine-border);
      }
      .tabs {
        flex-wrap: wrap;
      }
      .snapshot-card {
        display: block;
        width: 100%;
        padding: 0;
        border: 1px solid var(--pine-border);
        border-radius: 10px;
        overflow: hidden;
        cursor: zoom-in;
        background: var(--pine-surface-subtle);
        font-family: var(--pine-font-sans);
        text-align: left;
        color: var(--pine-text);
      }
      .snapshot-card:hover {
        border-color: var(--pine-primary-border);
      }
      .snapshot-card:focus-visible {
        outline: 2px solid var(--pine-primary);
        outline-offset: 2px;
      }
      .analysis-stage-card {
        border: 1px solid var(--pine-primary-border);
        background: var(--pine-surface);
        border-radius: var(--pine-radius-lg);
        padding: 18px 20px;
        display: flex;
        flex-direction: column;
        gap: 14px;
      }
      .analysis-stage-card.warn {
        border-color: var(--pine-warning);
      }
      .analysis-stage-footer {
        display: flex;
        align-items: center;
        justify-content: flex-end;
        gap: 8px;
        padding-top: 12px;
        border-top: 1px solid var(--pine-border-subtle);
      }
      .stop-sq {
        width: 8px;
        height: 8px;
        border-radius: 2px;
        background: currentColor;
        display: inline-block;
        flex-shrink: 0;
      }
      .failure-banner {
        border: 1px solid var(--pine-danger-border);
        background: var(--pine-danger-soft);
        border-radius: var(--pine-radius-lg);
        padding: 14px 18px;
        margin-bottom: 16px;
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .failure-banner-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        flex-wrap: wrap;
        font-size: 13.5px;
        font-weight: 600;
        color: var(--pine-danger);
      }
      .failure-banner-msg {
        font-size: 13px;
        line-height: 1.6;
        color: var(--pine-text);
        word-break: break-word;
      }
      .analysis-summary-bar {
        padding: 10px 14px;
        border-radius: 10px;
        background: var(--pine-primary-soft);
        border: 1px solid var(--pine-primary-border);
        font-size: 13px;
        line-height: 1.6;
        color: var(--pine-text);
      }
      .analysis-q-card {
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface-subtle);
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .analysis-q-opts {
        display: flex;
        flex-wrap: wrap;
        gap: 8px;
      }
      .analysis-q-opt {
        display: inline-flex;
        align-items: center;
        padding: 6px 12px;
        border-radius: 8px;
        border: 1px solid var(--pine-border);
        background: var(--pine-surface);
        color: var(--pine-text-secondary);
        font-size: 12.5px;
        line-height: 1.45;
        text-align: left;
        cursor: pointer;
        font-family: var(--pine-font-sans);
        transition: border-color 140ms ease, background 140ms ease, color 140ms ease;
      }
      .analysis-q-opt:hover {
        border-color: var(--pine-primary-border);
        color: var(--pine-text);
      }
      .analysis-q-opt.selected {
        border-color: var(--pine-primary);
        background: var(--pine-primary-soft);
        color: var(--pine-primary);
        font-weight: 600;
      }
      @media (max-width: 1080px) {
        .diff-split {
          grid-template-columns: 1fr;
        }
        .diff-files {
          border-right: none;
          border-bottom: 1px solid var(--pine-border);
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
        .tab {
          height: 38px;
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
    if (typeof ResizeObserver !== 'undefined') {
      this.logResizeObserver = new ResizeObserver(() => {
        const box = this.renderRoot.querySelector<HTMLElement>('[data-auto-scroll-log]');
        const h = box?.clientHeight ?? 0;
        if (h > 0 && h !== this.logViewportHeight) this.logViewportHeight = h;
      });
    }
  }

  override disconnectedCallback(): void {
    super.disconnectedCallback();
    window.removeEventListener('message', this.onInspectorMessage);
    appState.removeEventListener('change', this.onAppStateChange);
    this.stopSSE?.();
    this.stopSSE = null;
    if (this.logFlushRaf) cancelAnimationFrame(this.logFlushRaf);
    this.logFlushRaf = 0;
    this.pendingLogs.length = 0;
    this.logResizeObserver?.disconnect();
    this.logResizeObserver = undefined;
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
      this.reviewAttachments = [];
      this.followUpNote = '';
      this.followUpAttachments = [];
      this.analysisAnswers = {};
      this.analysisAdjustNote = '';
      this.analysisAttachments = [];
      this.trialResult = null;
      this.lightboxUrl = '';
      void this.load(true);
    }
    const box = this.renderRoot.querySelector<HTMLElement>('[data-auto-scroll-log]');
    if (box) {
      this.logResizeObserver?.observe(box);
      const h = box.clientHeight;
      if (h > 0 && h !== this.logViewportHeight) this.logViewportHeight = h;
      let remeasured = false;
      for (const row of box.querySelectorAll<HTMLElement>('[data-log-id]')) {
        const id = Number(row.dataset.logId);
        if (Number.isFinite(id) && this.logVirtual.measure(id, row.offsetHeight)) {
          remeasured = true;
        }
      }
      if (remeasured) this.requestUpdate();
      // 行高实测收敛会改变总高度，只要处于跟随态就在每次更新后贴底，确保始终显示最新输出。
      if (this.logAutoFollow && this.logs.length > 0) {
        const target = box.scrollHeight - box.clientHeight;
        if (target > 0 && Math.abs(box.scrollTop - target) > 1) box.scrollTop = target;
      }
    }
  }

  private onLogScroll(e: Event): void {
    const box = e.currentTarget as HTMLElement;
    this.logScrollTop = box.scrollTop;
    if (box.clientHeight > 0 && box.clientHeight !== this.logViewportHeight) {
      this.logViewportHeight = box.clientHeight;
    }
    this.logAutoFollow = box.scrollHeight - box.scrollTop - box.clientHeight < 28;
  }

  private scrollLogToBottom(): void {
    this.logAutoFollow = true;
    const box = this.renderRoot.querySelector<HTMLElement>('[data-auto-scroll-log]');
    if (box) box.scrollTop = box.scrollHeight;
  }

  private async load(autoPickTab = false): Promise<void> {
    try {
      const d = await api.getRequirement(this.requirementId);
      this.detail = d;
      void this.refreshAgentSession();
      if (autoPickTab) {
        if (d.requirement.status === 'reviewing' || d.requirement.status === 'accepted' || d.requirement.status === 'deployed') {
          this.tab = 'acceptance';
        } else if (
          d.requirement.status === 'draft' ||
          d.requirement.status === 'planning' ||
          d.requirement.status === 'plan_review' ||
          (d.requirement.status === 'failed' && d.latest_job_kind === 'analyze')
        ) {
          this.tab = 'align';
        } else {
          this.tab = 'progress';
        }
      }
      const jobId = d.active_job_id || d.latest_job_id;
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
        this.seenLogIds.clear();
        for (const l of visibleLogs) this.seenLogIds.add(l.id);
        this.pendingLogs.length = 0;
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
              if (!this.seenLogIds.has(log.id)) {
                this.seenLogIds.add(log.id);
                this.pendingLogs.push(log);
                if (['read', 'search', 'edit', 'create', 'cmd'].includes(log.kind)) {
                  this.liveStats = { ...this.liveStats, toolCalls: this.liveStats.toolCalls + 1 };
                }
                // 同一帧内的多条 SSE 日志合并为一次状态更新，避免逐条全量拷贝与主线程重渲染。
                if (!this.logFlushRaf) {
                  this.logFlushRaf = requestAnimationFrame(() => {
                    this.logFlushRaf = 0;
                    if (this.pendingLogs.length === 0) return;
                    const batch = this.pendingLogs.splice(0, this.pendingLogs.length);
                    this.logs = [...this.logs, ...batch];
                  });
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

  /** 上传对话框内暂存的附件至当前需求，返回已上传的文件名列表。 */
  private async uploadStagedAttachments(items: AIComposerAttachment[]): Promise<string[]> {
    if (!this.requirementId || items.length === 0) return [];
    const uploaded: string[] = [];
    for (const att of items) {
      await api.createRequirementAttachment(this.requirementId, {
        name: att.name,
        mime_type: att.mime_type,
        kind: att.kind,
        size_bytes: att.size_bytes,
        content_base64: att.content_base64,
        extracted_text: att.extracted_text,
      });
      uploaded.push(att.name);
    }
    return uploaded;
  }

  /** 将已上传的附件名称干净地拼入提交给 AI 的指令正文（不污染用户输入框文本）。 */
  private composeNoteWithAttachments(text: string, uploadedNames: string[], fallbackPrefix: string): string {
    const clean = text.trim();
    if (uploadedNames.length === 0) return clean;
    const refs = uploadedNames.map((n) => `「${n}」`).join('、');
    return clean ? `${clean}\n（附参考文件：${refs}）` : `${fallbackPrefix}参考附件：${refs}`;
  }

  /** 需求说明页签「参考图片与文档」卡片直接上传附件（不往任何输入框写入文本）。 */
  private async handleDirectUploadAttachment(e: Event): Promise<void> {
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
      appState.showToast(`已上传附件「${file.name}」，AI 将自动读取参考`, 'success');
      await this.load(false);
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
      const pending = sr.session?.pending_interaction;
      if (pending?.kind === 'analysis_clarify' && pending.questions?.length) {
        const next: Record<string, string> = {};
        for (const q of pending.questions) {
          const cur = this.analysisAnswers[q.id];
          if (cur && q.options.includes(cur)) {
            next[q.id] = cur;
          } else {
            const rec = q.recommended && q.options.includes(q.recommended) ? q.recommended : (q.options[0] ?? '');
            if (rec) next[q.id] = rec;
          }
        }
        this.analysisAnswers = next;
      } else {
        this.analysisAnswers = {};
      }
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

  /**
   * 统一中止当前运行中的分析或编码任务（兼顾沙箱初始化期与 Agent 会话运行期）。
   * 对话框外独立停止按钮需要二次确认，对话框内停止按钮点击即停无需确认。
   */
  private async onStopRunningTask(requireConfirm: boolean): Promise<void> {
    const status = this.detail?.requirement.status;
    if (status === 'planning' || status === 'developing') {
      await this.transition('cancelled', '', '停止', !requireConfirm);
      return;
    }
    if (!this.agentSession) return;
    if (requireConfirm) {
      const ok = await appState.confirm({
        title: '确认停止当前任务？',
        message: '停止后本轮运行将中止，你可以稍后重新开启。',
        confirmText: '确认停止',
        cancelText: '取消',
        tone: 'danger',
      });
      if (!ok) return;
    }
    await this.onStopAgent();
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
      start_analyze: 'planning',
      retry_analyze: 'planning',
      approve_plan: 'developing',
      revise_plan: 'planning',
      stop: 'cancelled',
      approve: 'accepted',
      reject: 'planning',
      deploy: 'deploying',
      ai_fix: 'developing',
      reopen: 'draft',
    };
    const targetStatus = statusMap[act.action];
    if (!targetStatus) return;
    if (act.action === 'reject') {
      if (!this.reviewNote.trim() && this.reviewAttachments.length === 0) {
        this.tab = 'acceptance';
        this.acceptanceDrawer = 'feedback';
        appState.showToast('请在下方反馈面板中填写修改意见后再提交', 'warning');
        return;
      }
      await this.submitReviewFeedback({
        text: this.reviewNote,
        attachments: this.reviewAttachments,
      });
      return;
    }
    await this.transition(targetStatus, this.reviewNote.trim(), act.label);
  }

  private async transition(
    target: RequirementStatus,
    note: string,
    label: string,
    skipConfirm = false
  ): Promise<void> {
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
      target === 'planning' &&
      current !== undefined &&
      ['reviewing', 'accepted', 'deployed'].includes(current)
    ) {
      const ok = await appState.confirm({
        title: current === 'reviewing' ? '确认退回修改？' : '确认发起新一轮优化？',
        message: 'AI 将先结合当前代码与修改意见重新分析需求并更新只读验收标准，待你确认后再开始编码。',
        confirmText: '确认提交',
        cancelText: '取消',
        tone: current === 'reviewing' ? 'danger' : 'primary',
      });
      if (!ok) return;
    } else if (target === 'cancelled' && !skipConfirm) {
      const ok = await appState.confirm({
        title: '确认停止当前任务？',
        message: '停止后本轮运行将中止，你可以稍后重新开启。',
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
      this.reviewAttachments = [];
      this.followUpNote = '';
      this.followUpAttachments = [];
      this.analysisAdjustNote = '';
      this.analysisAttachments = [];
      appState.showToast(`操作「${label}」成功`, 'success');
      await this.load(false);
      if (target === 'planning') {
        this.tab = 'align';
      } else if (target === 'deploying' || target === 'developing' || res.job_id) {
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
    appState.navigate(`/projects/${encodeURIComponent(this.projectId)}/resources#export`);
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

  private extractDeliverables(): DeliverableArtifactItem[] {
    const arts = this.detail?.artifacts ?? [];
    const latestReportId = this.detail?.reports?.[0]?.id ?? '';
    return arts
      .filter(
        (a) =>
          String(a['kind'] ?? '') === 'deliverable' &&
          typeof a['storage_path'] === 'string' &&
          String(a['storage_path']).startsWith('/api/v1/artifacts/file/') &&
          (!latestReportId || String(a['report_id'] ?? '') === latestReportId)
      )
      .map((a) => {
        const relPath = String(a['route_or_label'] || a['name'] || '构建产物');
        return {
          label: relPath.split('/').pop() || relPath,
          rel_path: relPath,
          url: String(a['storage_path']),
          size_bytes: typeof a['size_bytes'] === 'number' ? a['size_bytes'] : 0,
          mime_type: typeof a['mime_type'] === 'string' ? a['mime_type'] : '',
        };
      });
  }

  private resolveProjectType(): string {
    // 历史报告可能记录已下线的 general 类型；仅接受当前四类枚举，其余回退到项目当前类型。
    const repType = this.detail?.reports?.[0]?.gate_results?.['project_type'];
    if (repType === 'web' || repType === 'backend' || repType === 'desktop' || repType === 'cli') return repType;
    const proj = appState.projects.find((p) => p.id === this.projectId);
    return proj?.project_type || '';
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
      appState.showToast(`已将 ${res.applied_count} 条视觉标注提交给 AI 重新分析`, 'success');
      this.tab = 'align';
      await this.load(false);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '提交标注失败', 'danger');
    } finally {
      this.busyAction = false;
    }
  }

  /** 提交人工验收修改意见（含暂存截图/文件附件统一上传）。 */
  private async submitReviewFeedback(detail: AIComposerSubmitDetail): Promise<void> {
    const clean = detail.text.trim();
    if (!clean && detail.attachments.length === 0) {
      appState.showToast('请先填写希望 AI 调整的地方', 'warning');
      return;
    }
    this.busyAction = true;
    let uploadedNames: string[] = [];
    try {
      uploadedNames = await this.uploadStagedAttachments(detail.attachments);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
      this.busyAction = false;
      return;
    }
    this.busyAction = false;
    const note = this.composeNoteWithAttachments(clean, uploadedNames, '请结合以下修改');
    this.acceptanceDrawer = 'none';
    await this.transition('planning', note, '按意见重新分析优化');
  }

  /** 提交用户在 plan_review 中对业务澄清问题的选择与补充说明，回到 planning 重跑分析 */
  private async submitAnalysisClarification(detail?: AIComposerSubmitDetail): Promise<void> {
    const questions = this.agentSession?.pending_interaction?.questions ?? [];
    const lines: string[] = [];
    for (const q of questions) {
      const ans = (this.analysisAnswers[q.id] ?? '').trim();
      if (ans) {
        lines.push(`- ${q.question}：${ans}`);
      }
    }
    const extra = (detail?.text ?? this.analysisAdjustNote).trim();
    const staged = detail?.attachments ?? this.analysisAttachments;
    if (lines.length === 0 && !extra && staged.length === 0) {
      appState.showToast('请先选择选项或填写补充说明', 'warning');
      return;
    }
    let uploadedNames: string[] = [];
    if (staged.length > 0) {
      this.busyAction = true;
      try {
        uploadedNames = await this.uploadStagedAttachments(staged);
      } catch (err) {
        appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
        this.busyAction = false;
        return;
      }
      this.busyAction = false;
    }
    const extraNote = this.composeNoteWithAttachments(extra, uploadedNames, '补充');
    if (extraNote) {
      lines.push(`- 补充说明：${extraNote}`);
    }
    const note = `用户已确认以下业务细节，请结合最新答复更新需求说明与只读验收标准：\n${lines.join('\n')}`;
    await this.transition('planning', note, '提交回复并重新分析');
  }

  /** 在 plan_review 状态下提交需求调整意见，回到 planning 重新分析并刷新验收标准提示 */
  private async submitAnalysisAdjustment(detail?: AIComposerSubmitDetail): Promise<void> {
    const clean = (detail?.text ?? this.analysisAdjustNote).trim();
    const staged = detail?.attachments ?? this.analysisAttachments;
    if (!clean && staged.length === 0) {
      appState.showToast('请先填写需要调整的需求内容', 'warning');
      return;
    }
    let uploadedNames: string[] = [];
    if (staged.length > 0) {
      this.busyAction = true;
      try {
        uploadedNames = await this.uploadStagedAttachments(staged);
      } catch (err) {
        appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
        this.busyAction = false;
        return;
      }
      this.busyAction = false;
    }
    const note = this.composeNoteWithAttachments(clean, uploadedNames, '请结合以下附件调整需求，');
    await this.transition('planning', note, '调整需求并重新分析');
  }

  /** 统一渲染只读分析与编码构建的实时执行日志流，保持跨阶段交互与视觉一致。 */
  private renderLiveLogStream(emptyText: string, minHeight = '140px', maxHeight = '320px') {
    return html`
      <div style="position:relative;">
      <div
        class="log"
        data-auto-scroll-log
        @scroll=${this.onLogScroll}
        style="padding:0;min-height:${minHeight};max-height:${maxHeight};"
      >
        ${this.logs.length === 0
          ? html`<div class="log-line" style="padding:14px 16px;"><span class="log-dim">${emptyText}</span></div>`
          : (() => {
              const range = this.logVirtual.compute(this.logs, this.logScrollTop, this.logViewportHeight);
              const rows = [];
              for (let idx = range.start; idx < range.end; idx++) {
                const l = this.logs[idx];
                if (!l) continue;
                rows.push(html`
                  <div
                    class="log-line"
                    data-log-id=${l.id}
                    style="position:absolute;left:0;right:0;top:${range.topOf(idx)}px;padding:0 16px;"
                  >
                    <span class="log-ts">${formatLocalTime(l.ts)}</span>
                    <span
                      class="${l.kind === 'error' || l.kind === 'err'
                        ? 'log-err'
                        : l.kind === 'tool' || l.kind === 'read' || l.kind === 'search' || l.kind === 'edit' || l.kind === 'create' || l.kind === 'ai'
                          ? 'log-tool'
                          : l.kind === 'cmd'
                            ? 'log-cmd'
                            : l.kind === 'success' || l.kind === 'ok'
                              ? 'log-ok'
                              : ''}"
                      >${l.text}</span
                    >
                  </div>
                `);
              }
              return html`<div style="position:relative;width:100%;height:${range.totalHeight}px;">${rows}</div>`;
            })()}
      </div>
      ${!this.logAutoFollow
        ? html`<button
            class="btn btn-primary btn-sm"
            style="position:absolute;right:12px;bottom:12px;"
            @click=${this.scrollLogToBottom}
          >
            回到底部 ↓
          </button>`
        : null}
      </div>
    `;
  }

  /** 渲染「AI 分析优化」阶段工作区（planning 实时代码探索流 / plan_review 澄清与确认区）。 */
  private renderAnalysisStageCard(r: Requirement) {
    if (r.status === 'planning') {
      return html`
        <div class="analysis-stage-card">
          <div class="section-head" style="margin-bottom:0;">
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
              <h2 style="margin:0;">AI 正在结合代码库分析优化</h2>
              <span class="badge st-ai"><span class="dot pulse"></span>只读分析中</span>
            </div>
            <span class="muted tnum" style="font-size:12px;">${this.logs.length} 条动态</span>
          </div>
          ${this.renderLiveLogStream('正在准备隔离工作区并同步代码仓库...', '140px', '280px')}
          <div class="analysis-stage-footer">
            <button
              type="button"
              class="btn btn-danger btn-sm"
              ?disabled=${this.busyAction}
              @click=${() => void this.onStopRunningTask(true)}
            >
              <span class="stop-sq" aria-hidden="true"></span>
              <span>停止</span>
            </button>
          </div>
        </div>
      `;
    }

    if (r.status !== 'plan_review') return null;

    const pending = this.agentSession?.pending_interaction;
    // 若会话挂起的是编码期方案审批（approval），交由 pine-agent-session-panel 处理，避免同时渲染两张确认卡片。
    if (pending?.kind === 'approval') return null;
    const questions = pending?.kind === 'analysis_clarify' ? (pending.questions ?? []) : [];
    const hasPendingQuestions = questions.length > 0;
    const summaryText = r.business_summary || pending?.context || '';

    if (hasPendingQuestions) {
      return html`
        <div class="analysis-stage-card warn">
          <div class="section-head" style="margin-bottom:0;">
            <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
              <h2 style="margin:0;">待确认业务细节</h2>
              <span class="badge st-warn">确认并重新分析后方可编码</span>
            </div>
          </div>
          ${summaryText ? html`<div class="analysis-summary-bar">${summaryText}</div>` : null}
          <div class="stack-sm">
            ${questions.map(
              (q, idx) => html`
                <div class="analysis-q-card">
                  <div style="font-size:13.5px;font-weight:600;line-height:1.5;">
                    ${idx + 1}. ${q.question}
                  </div>
                  <div class="analysis-q-opts">
                    ${q.options.map(
                      (opt) => html`
                        <button
                          type="button"
                          class="analysis-q-opt ${this.analysisAnswers[q.id] === opt ? 'selected' : ''}"
                          @click=${() => {
                            this.analysisAnswers = { ...this.analysisAnswers, [q.id]: opt };
                          }}
                        >
                          ${opt}${q.recommended === opt && !opt.includes('推荐') ? '（推荐）' : ''}
                        </button>
                      `
                    )}
                  </div>
                </div>
              `
            )}
          </div>
          <pine-ai-composer
            size="compact"
            .value=${this.analysisAdjustNote}
            .attachments=${this.analysisAttachments}
            .busy=${this.busyAction}
            .allowEmptySubmit=${Object.values(this.analysisAnswers).some((v) => Boolean(v.trim()))}
            placeholder="补充额外要求或自定义说明（可选，支持拖入文件或粘贴截图）..."
            attachLabel="附参考"
            submitLabel="提交回复并重分析"
            @value-change=${(e: CustomEvent<{ value: string }>) => {
              this.analysisAdjustNote = e.detail.value;
            }}
            @attachments-change=${(e: CustomEvent<{ attachments: AIComposerAttachment[] }>) => {
              this.analysisAttachments = e.detail.attachments;
            }}
            @composer-warning=${(e: CustomEvent<{ message: string }>) => {
              appState.showToast(e.detail.message, 'warning');
            }}
            @composer-submit=${(e: CustomEvent<AIComposerSubmitDetail>) => {
              void this.submitAnalysisClarification(e.detail);
            }}
          ></pine-ai-composer>
        </div>
      `;
    }

    return html`
      <div class="analysis-stage-card">
        <div class="section-head" style="margin-bottom:0;">
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <h2 style="margin:0;">AI 分析优化待确认</h2>
            <span class="badge st-ok">已就绪</span>
          </div>
          <button
            type="button"
            class="btn btn-primary btn-sm"
            ?disabled=${this.busyAction}
            @click=${() => this.transition('developing', '', '确认并开始编码')}
          >
            ${pineIcon('check', 14)} 确认并开始编码
          </button>
        </div>
        ${summaryText ? html`<div class="analysis-summary-bar">${summaryText}</div>` : null}
        <pine-ai-composer
          size="compact"
          .value=${this.analysisAdjustNote}
          .attachments=${this.analysisAttachments}
          .busy=${this.busyAction}
          placeholder="如需调整需求范围、边界条件或验收标准，直接输入意见重新分析..."
          attachLabel="附参考"
          submitLabel="调整并重分析"
          @value-change=${(e: CustomEvent<{ value: string }>) => {
            this.analysisAdjustNote = e.detail.value;
          }}
          @attachments-change=${(e: CustomEvent<{ attachments: AIComposerAttachment[] }>) => {
            this.analysisAttachments = e.detail.attachments;
          }}
          @composer-warning=${(e: CustomEvent<{ message: string }>) => {
            appState.showToast(e.detail.message, 'warning');
          }}
          @composer-submit=${(e: CustomEvent<AIComposerSubmitDetail>) => {
            void this.submitAnalysisAdjustment(e.detail);
          }}
        ></pine-ai-composer>
      </div>
    `;
  }

  /** 渲染纯文本验收标准提示（作为后续编码与验收任务参考，不维护任何结构化状态）。 */
  private renderCriteriaCard(criteriaText: string) {
    const content = criteriaText.trim();
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <h2>验收标准</h2>
        </div>

        ${content
          ? html`<pine-markdown .content=${content}></pine-markdown>`
          : html`<pine-empty-state compact icon="check" title="启动 AI 分析优化后自动生成"></pine-empty-state>`}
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

  private async sendFollowUp(detail: AIComposerSubmitDetail): Promise<void> {
    const clean = detail.text.trim();
    if (!clean && detail.attachments.length === 0) return;
    const status = this.detail?.requirement.status;
    if (status === 'testing' || status === 'deploying') {
      appState.showToast('当前正在执行自动检查或发布流程，请等待完成后再发起新一轮修改', 'warning');
      return;
    }
    if ((status === 'developing' || status === 'planning') && !this.agentSession) {
      appState.showToast('AI 正在当前阶段运行中，请等待本轮结束或先停止后再追加指令', 'warning');
      return;
    }

    this.busyAction = true;
    let uploadedNames: string[] = [];
    try {
      uploadedNames = await this.uploadStagedAttachments(detail.attachments);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '上传附件失败', 'danger');
      this.busyAction = false;
      return;
    }
    const note = this.composeNoteWithAttachments(clean, uploadedNames, '请结合以下附件调整，');

    // 运行中状态直接注入纠偏，绝不重复触发 developing -> developing 状态跃迁。
    if (status === 'developing' || status === 'planning') {
      if (this.agentSession) {
        try {
          const res = await api.steerAgentSession(this.agentSession.id, note);
          this.followUpNote = '';
          this.followUpAttachments = [];
          appState.showToast(res.injected ? '补充指令已实时注入运行中的 AI' : '已唤醒 AI 会话处理指令', 'success');
          await this.load(false);
        } catch (err) {
          appState.showToast(err instanceof ApiClientError ? err.message : '注入补充指令失败', 'danger');
        } finally {
          this.busyAction = false;
        }
        return;
      }
    }
    this.busyAction = false;
    await this.transition('planning', note, '按补充意见重新分析');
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

  private jobKindLabel(kind?: string): string {
    switch (kind) {
      case 'analyze':
        return 'AI 分析优化';
      case 'develop':
      case 'build':
        return 'AI 编码';
      case 'test':
      case 'preview':
        return '自动门禁';
      case 'deploy':
        return '发布上线';
      case 'export':
        return '项目导出';
      default:
        return '任务执行';
    }
  }

  private verifyStatusBadge(cv: { passed?: boolean; status?: string }): { cls: string; label: string } | null {
    switch (cv.status) {
      case 'timed_out':
        return { cls: 'st-warn', label: '核验超时 · 需人工复核' };
      case 'error':
        return { cls: 'st-err', label: '核验异常 · 需人工复核' };
      case 'mock':
        return { cls: 'st-neutral', label: '未核验' };
      case 'passed':
        return { cls: 'st-ok', label: '核验通过' };
      case 'failed':
        return { cls: 'st-err', label: '发现缺陷' };
      default:
        if (cv.passed === true) return { cls: 'st-ok', label: '核验通过' };
        if (cv.passed === false) return { cls: 'st-err', label: '发现缺陷' };
        return null;
    }
  }

  private verifyTierLabel(tier?: string): string {
    switch (tier) {
      case 'quick_review':
        return '快速审阅';
      case 'deep_verify':
        return '深度核验';
      default:
        return '';
    }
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
          ? html`<p style="margin:0 0 12px;font-size:13px;line-height:1.6;color:var(--pine-text);">${review.summary}</p>`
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
                      <div style="padding:10px 12px;border-radius:8px;border:1px solid var(--pine-border);background:var(--pine-surface-subtle);">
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
      return html`<pine-empty-state compact icon="file-text" title="暂无代码变更"></pine-empty-state>`;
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
    const runs = d.runs ?? [];
    const latestRun = runs[0];
    const fileChanges = d.file_changes ?? [];
    const acceptanceCriteria = r.acceptance_criteria ?? '';
    const reports = d.reports ?? [];
    const testRuns = d.test_runs ?? [];
    const deps = d.deployments ?? [];
    const projectType = this.resolveProjectType();
    // 上线发布仅适用于 Web 与后端服务；CLI / 桌面端通过下载构建产物交付，不提供部署动作。
    const canHostedDeploy = projectType === 'web' || projectType === 'backend';
    const canWriteProject = appState.can('project:write');
    const canAcceptRequirement = appState.can('requirement:accept');
    const canDeployProject = appState.can('project:deploy');
    // AI 分析优化与 AI 编码运行中时，「停止」收口到对应进度框下方，避免在页面顶部重复展示。
    const hideHeaderStop = r.status === 'planning' || r.status === 'developing';
    const actions = (d.actions ?? []).filter((act) => {
      if (act.action === 'deploy' && (!canHostedDeploy || !canDeployProject)) return false;
      if (act.action === 'approve' && !canAcceptRequirement) return false;
      if (act.action !== 'deploy' && act.action !== 'approve' && !canWriteProject) return false;
      if (hideHeaderStop && act.action === 'stop') return false;
      return true;
    });
    // 验收通道由项目类型严格决定：仅 Web 项目展示页面预览，其余形态走各自的非 Web 验收台。
    const isWebProject = projectType === 'web';
    const cliSamples = this.extractCLISamples();
    const apiEndpoints = this.extractBackendEndpoints();
    const desktopVer = this.extractDesktopVerification();
    const deliverables = this.extractDeliverables();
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
      | { passed?: boolean; status?: string; tier?: string; summary?: string; verification_method?: string; issues?: string[] }
      | undefined;
    const criteriaStatusBadge = criteriaVerification ? this.verifyStatusBadge(criteriaVerification) : null;
    const criteriaTierLabel = criteriaVerification ? this.verifyTierLabel(criteriaVerification.tier) : '';
    const uiReview = this.extractUIReview(reports[0]);

    const detailTabs: PineTabItem[] = [
      { id: 'acceptance', label: '人工验收', count: openAnnotations.length || undefined },
      { id: 'align', label: '需求说明', count: attachments.length || undefined },
      { id: 'progress', label: '构建与测试', count: testRuns.length || undefined },
    ];

    return html`
      <pine-detail-layout
        heading=${r.title}
        backLabel="返回需求列表"
        @back=${() => appState.navigate(`/projects/${this.projectId}/requirements`)}
      >
        <span slot="header-meta" class="mono muted">#${r.seq_number}</span>
        <span slot="header-meta" class="badge st-neutral">${projectTypeLabel(projectType)}</span>
        <span
          slot="header-meta"
          class="badge ${meta.tone === 'ai'
            ? 'st-ai'
            : meta.tone === 'success'
              ? 'st-ok'
              : meta.tone === 'warning'
                ? 'st-warn'
                : meta.tone === 'danger'
                  ? 'st-err'
                  : 'st-info'}"
        >
          <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
        </span>

        ${actions.map(
          (act) => html`
            <button
              slot="header-actions"
              type="button"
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

        <div slot="banner" class="stack-sm">
          <pine-status-stepper .status=${r.status} .failedPhase=${d.latest_job_kind ?? ''}></pine-status-stepper>
          ${r.status === 'failed' &&
          (d.latest_job_error || this.logs.some((l) => l.kind === 'err' || l.kind === 'error'))
            ? html`
                <pine-alert tone="danger" heading="${this.jobKindLabel(d.latest_job_kind)}阶段失败">
                  ${d.latest_job_error ||
                    [...this.logs].reverse().find((l) => l.kind === 'err' || l.kind === 'error')?.text ||
                    '执行失败，请展开构建日志排查原因后重试。'}
                </pine-alert>
              `
            : null}
        </div>

        <div slot="tabs" class="row-between" style="border-bottom:1px solid var(--pine-border);">
          <pine-tabs
            style="border-bottom:none;"
            .items=${detailTabs}
            .value=${this.tab}
            @change=${(e: CustomEvent<{ value: string }>) => {
              this.tab = e.detail.value as DetailTab;
            }}
          ></pine-tabs>
          <span class="muted tnum" style="font-size:12px;">
            第 ${Math.max(1, r.current_round)} 轮迭代 · 更新于 ${formatRelativeTime(r.updated_at)}
          </span>
        </div>

      ${this.tab === 'acceptance'
        ? html`
            <div class="acceptance-stage">
              ${isWebProject && latestPreview
                ? html`
                    <pine-device-preview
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
                    ></pine-device-preview>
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
                      <pine-nonweb-acceptance
                        .projectType=${projectType}
                        .samples=${cliSamples}
                        .endpoints=${apiEndpoints}
                        .desktopFramework=${desktopVer.framework}
                        .desktopArtifacts=${desktopVer.artifacts}
                        .deliverables=${deliverables}
                        .trialResult=${this.trialResult}
                        .busy=${this.trialBusy}
                        @run-trial=${this.handleRunTrial}
                        @export-source=${this.handleExportSource}
                      ></pine-nonweb-acceptance>
                    `}

              ${this.renderCriteriaCard(acceptanceCriteria)}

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
                        <pine-markdown
                          compact
                          .content=${reports[0]?.ai_change_summary || latestRun?.summary || '暂无交付说明'}
                        ></pine-markdown>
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
                              <div style="margin-bottom:14px;">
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
                                <pine-ai-composer
                                  size="compact"
                                  .allowAttachments=${false}
                                  .value=${this.annComment}
                                  .busy=${this.busyAction}
                                  placeholder="描述希望这里改成什么效果..."
                                  submitLabel="保存标注"
                                  @value-change=${(e: CustomEvent<{ value: string }>) => {
                                    this.annComment = e.detail.value;
                                  }}
                                  @composer-submit=${() => void this.handleSaveAnnotation()}
                                ></pine-ai-composer>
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
                                  ${pineIcon('sparkles', 13)} 一键把 ${openAnnotations.length} 条标注交给 AI 修改
                                </button>
                              </div>
                            `
                          : null}

                        ${canSubmitFeedback
                          ? html`
                              <pine-ai-composer
                                size="compact"
                                .value=${this.reviewNote}
                                .attachments=${this.reviewAttachments}
                                .busy=${this.busyAction}
                                placeholder="填写具体体验问题或修改要求，可直接拖入或 Ctrl+V 粘贴对比截图..."
                                attachLabel="附截图"
                                submitLabel=${r.status === 'reviewing' ? '提交修改意见' : '继续优化一轮'}
                                @value-change=${(e: CustomEvent<{ value: string }>) => {
                                  this.reviewNote = e.detail.value;
                                }}
                                @attachments-change=${(e: CustomEvent<{ attachments: AIComposerAttachment[] }>) => {
                                  this.reviewAttachments = e.detail.attachments;
                                }}
                                @composer-warning=${(e: CustomEvent<{ message: string }>) => {
                                  appState.showToast(e.detail.message, 'warning');
                                }}
                                @composer-submit=${(e: CustomEvent<AIComposerSubmitDetail>) => {
                                  void this.submitReviewFeedback(e.detail);
                                }}
                              ></pine-ai-composer>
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
                              this.tab = r.status === 'planning' ? 'align' : 'progress';
                            }}
                          >
                            ${r.status === 'planning' ? '查看分析进度' : '查看构建与测试'}
                          </button>
                        `
                      : html`
                          ${canWriteProject && ['reviewing', 'accepted', 'deployed', 'failed'].includes(r.status)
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
                          ${canAcceptRequirement && r.status === 'reviewing'
                            ? html`
                                <button
                                  type="button"
                                  class="btn btn-primary btn-sm"
                                  ?disabled=${this.busyAction}
                                  @click=${() => this.transition('accepted', this.reviewNote.trim() || '验收通过', '通过验收')}
                                >
                                  ${pineIcon('check', 14)} 通过验收
                                </button>
                              `
                            : null}
                          ${r.status === 'deployed' && deployedSlug && canHostedDeploy
                            ? html`
                                <a
                                  class="btn btn-secondary btn-sm"
                                  href="/apps/${deployedSlug}/"
                                  target="_blank"
                                  rel="noopener noreferrer"
                                >
                                  ${pineIcon('external', 14)} 打开已上线应用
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
              ${this.renderAnalysisStageCard(r)}

              <pine-agent-session-panel
                hideControlBar
                .session=${this.agentSession}
                .logs=${this.logs}
                .running=${this.agentRunning}
                .busy=${this.busyAction}
                @approve-plan=${this.onApprovePlan}
                @revise-plan=${this.onRevisePlan}
                @answer-question=${this.onAnswerQuestion}
                @steer-agent=${this.onSteerAgent}
                @stop-agent=${() => void this.onStopRunningTask(false)}
              ></pine-agent-session-panel>

              <div class="grid-2">
                <div class="card card-pad">
                  <div class="section-head">
                    <h2>${r.clarified_prd ? 'AI 优化后的需求说明' : '需求说明'}</h2>
                    ${r.clarified_prd
                      ? html`<span class="badge st-ai">基于代码库分析生成</span>`
                      : html`<span class="badge st-neutral">原始需求</span>`}
                  </div>
                  ${r.clarified_prd
                    ? html`
                        <pine-markdown .content=${r.clarified_prd}></pine-markdown>
                        ${r.description && r.description.trim() !== r.clarified_prd.trim()
                          ? html`
                              <details class="tech-drawer" style="margin-top:14px;">
                                <summary>查看原始需求输入</summary>
                                <div class="tech-drawer-body">
                                  <div style="font-size:13px;line-height:1.7;white-space:pre-wrap;">${r.description}</div>
                                </div>
                              </details>
                            `
                          : null}
                      `
                    : r.description
                      ? html`<p style="margin:0;font-size:13.5px;line-height:1.7;white-space:pre-wrap;color:var(--pine-text);">${r.description}</p>`
                      : html`<pine-empty-state compact icon="file-text" title="暂无需求说明"></pine-empty-state>`}
                  ${r.plan_markdown && r.plan_markdown.trim() !== (r.clarified_prd || '').trim()
                    ? html`
                        <details class="tech-drawer" style="margin-top:14px;">
                          <summary>查看历史实现方案</summary>
                          <div class="tech-drawer-body">
                            <pine-markdown .content=${r.plan_markdown}></pine-markdown>
                          </div>
                        </details>
                      `
                    : null}
                </div>

                <div class="col-stack">
                  ${this.renderCriteriaCard(acceptanceCriteria)}

                  <div class="card card-pad">
                    <div class="section-head">
                      <h2>参考图片与文档</h2>
                      <label class="btn btn-outline btn-sm" style="cursor:pointer;">
                        ${this.uploadingAtt ? '上传中...' : '上传参考'}
                        <input
                          type="file"
                          style="display:none;"
                          ?disabled=${this.uploadingAtt}
                          @change=${(e: Event) => this.handleDirectUploadAttachment(e)}
                        />
                      </label>
                    </div>
                    ${attachments.length === 0
                      ? html`<pine-empty-state compact icon="file-text" title="暂无参考附件"></pine-empty-state>`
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
              <div class="card card-pad">
                <div class="section-head">
                  <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                    <h2 style="margin:0;">AI 编码与实时协作</h2>
                    <span class="badge ${isRunning ? 'st-ai' : r.status === 'failed' ? 'st-err' : 'st-ok'}">
                      <span class="dot ${isRunning ? 'pulse' : ''}"></span>
                      ${isRunning ? '正在构建中' : r.status === 'failed' ? '执行中断' : '本轮已完成'}
                    </span>
                  </div>
                  <div class="muted tnum" style="display:flex;align-items:center;gap:10px;font-size:12px;flex-wrap:wrap;">
                    ${this.liveStats.turns > 0 ? html`<span>第 ${this.liveStats.turns} 轮推理</span>` : null}
                    ${this.liveStats.toolCalls > 0 ? html`<span>${this.liveStats.toolCalls} 次工具调用</span>` : null}
                    <span>${this.logs.length} 条动态</span>
                  </div>
                </div>

                ${this.renderLiveLogStream(
                  isRunning ? '正在拉起隔离沙箱并初始化编码会话...' : '暂无编码过程日志',
                  '180px',
                  '340px'
                )}

                <div style="margin-top:12px;">
                  <pine-agent-session-panel
                    hideControlBar
                    .session=${this.agentSession}
                    .logs=${this.logs}
                    .running=${this.agentRunning}
                    .busy=${this.busyAction}
                    @approve-plan=${this.onApprovePlan}
                    @revise-plan=${this.onRevisePlan}
                    @answer-question=${this.onAnswerQuestion}
                    @steer-agent=${this.onSteerAgent}
                    @stop-agent=${() => void this.onStopRunningTask(false)}
                  ></pine-agent-session-panel>
                </div>

                <div style="margin-top:14px;">
                  <pine-ai-composer
                    size="compact"
                    .value=${this.followUpNote}
                    .attachments=${this.followUpAttachments}
                    .running=${Boolean(isRunning || (this.agentSession && this.agentRunning))}
                    .busy=${this.busyAction}
                    placeholder=${isRunning
                      ? '随时补充要求、粘贴报错截图或输入纠偏指令...'
                      : '输入补充要求或修改方向，可直接拖入文件或 Ctrl+V 粘贴截图...'}
                    attachLabel="附参考"
                    submitLabel="发送"
                    steerLabel="注入纠偏"
                    stopLabel="停止"
                    @value-change=${(e: CustomEvent<{ value: string }>) => {
                      this.followUpNote = e.detail.value;
                    }}
                    @attachments-change=${(e: CustomEvent<{ attachments: AIComposerAttachment[] }>) => {
                      this.followUpAttachments = e.detail.attachments;
                    }}
                    @composer-warning=${(e: CustomEvent<{ message: string }>) => {
                      appState.showToast(e.detail.message, 'warning');
                    }}
                    @composer-submit=${(e: CustomEvent<AIComposerSubmitDetail>) => {
                      void this.sendFollowUp(e.detail);
                    }}
                    @composer-stop=${() => void this.onStopRunningTask(false)}
                  ></pine-ai-composer>
                </div>
              </div>

              ${this.deploySession
                ? html`
                    <pine-agent-session-panel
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
                    ></pine-agent-session-panel>
                  `
                : null}

              <pine-self-test-card
                .status=${selfTest.status}
                .summary=${selfTest.summary}
                .checks=${selfTest.checks}
                .durationMs=${selfTest.durationMs}
                .canRetest=${canRetest}
                .busy=${this.busyAction}
                @retest=${this.handleRetest}
              ></pine-self-test-card>

              ${criteriaVerification?.summary
                ? html`
                    <div class="card card-pad">
                      <div class="section-head">
                        <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                          <h2 style="margin:0;">独立验收智能体自检结论</h2>
                          ${criteriaStatusBadge
                            ? html`<span class="badge ${criteriaStatusBadge.cls}">${criteriaStatusBadge.label}</span>`
                            : null}
                          ${criteriaTierLabel
                            ? html`<span class="badge st-neutral">${criteriaTierLabel}</span>`
                            : null}
                        </div>
                        ${criteriaVerification.verification_method &&
                        criteriaVerification.status !== 'timed_out' &&
                        criteriaVerification.status !== 'error'
                          ? html`<span class="badge st-info">${this.verificationMethodLabel(criteriaVerification.verification_method)}</span>`
                          : null}
                      </div>
                      <p style="margin:0;font-size:13.5px;line-height:1.65;">${criteriaVerification.summary}</p>
                      ${Array.isArray(criteriaVerification.issues) && criteriaVerification.issues.length > 0
                        ? html`
                            <div class="stack-sm" style="margin-top:12px;">
                              ${criteriaVerification.issues.map(
                                (iss) => html`<div class="ann-row" style="color:var(--pine-danger);">${iss}</div>`
                              )}
                            </div>
                          `
                        : null}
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
                        <span style="color:var(--pine-success);">+${Math.max(latestRun?.additions ?? fileChanges.reduce((a, b) => a + b.additions, 0), this.liveStats.additions)}</span>
                        <span style="color:var(--pine-danger);margin-left:6px;">-${Math.max(latestRun?.deletions ?? fileChanges.reduce((a, b) => a + b.deletions, 0), this.liveStats.deletions)}</span>
                      </div>
                    </div>
                    <div class="stat-box">
                      <div class="muted" style="font-size:11.5px;">累计 Token</div>
                      <div class="mono tnum" style="font-size:13px;font-weight:600;margin-top:4px;">${formatTokens(r.token_total)}</div>
                    </div>
                  </div>

                  <div class="card">
                    <div class="card-header">
                      <span style="font-weight:600;">代码变更 Diff（${fileChanges.length} 个文件）</span>
                    </div>
                    <div class="diff-split">
                      <div class="diff-files">
                        ${fileChanges.length === 0
                          ? html`<pine-empty-state compact icon="file-text" title="暂无变更文件"></pine-empty-state>`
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
                                    <span style="color:var(--pine-success);">+${fc.additions}</span>
                                    <span style="color:var(--pine-danger);margin-left:3px;">-${fc.deletions}</span>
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
                            <table class="pine-table">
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
              slot="overlays"
              style="position:fixed;inset:0;z-index:var(--pine-z-modal);background:var(--pine-overlay-strong);display:grid;place-items:center;padding:24px;cursor:zoom-out;"
              @click=${() => (this.lightboxUrl = '')}
            >
              <img
                src=${this.lightboxUrl}
                alt="验收截图大图"
                style="max-width:92vw;max-height:88vh;border-radius:var(--pine-radius-lg);box-shadow:var(--pine-shadow-lightbox);background:var(--pine-surface);"
              />
            </div>
          `
        : null}
      </pine-detail-layout>
    `;
  }
}
