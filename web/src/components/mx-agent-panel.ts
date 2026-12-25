import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import type { AgentInteraction, AgentSession, AgentTodo, JobLog } from '../api/client';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from './mx-icons';
import './mx-markdown';

/**
 * 实施方案审批卡片组件：展示模型提交的 plan_markdown，通过自定义事件向上派发审批与调整动作。
 */
@customElement('mx-plan-review-card')
export class MxPlanReviewCard extends LitElement {
  /** 方案标题 */
  @property({ type: String }) planTitle = '实施方案待确认';
  /** 方案 Markdown 文本 */
  @property({ type: String }) planMarkdown = '';
  /** 是否处于提交中状态 */
  @property({ type: Boolean }) busy = false;

  @state() private showRevise = false;
  @state() private feedback = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }
      .plan-card {
        border: 1px solid var(--mx-primary);
        background: var(--mx-surface);
        border-radius: var(--mx-radius-lg);
        padding: 16px;
        display: flex;
        flex-direction: column;
        gap: 12px;
      }
      .plan-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
      }
      .plan-title {
        font-size: 14px;
        font-weight: 600;
        color: var(--mx-text);
        display: flex;
        align-items: center;
        gap: 8px;
      }
      .plan-body {
        background: var(--mx-bg-subtle);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-md);
        padding: 12px 14px;
        max-height: 360px;
        overflow-y: auto;
      }
      .plan-actions {
        display: flex;
        align-items: center;
        gap: 10px;
        flex-wrap: wrap;
      }
      .revise-box {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
    `,
  ];

  private onApprove(): void {
    this.dispatchEvent(new CustomEvent('approve-plan', { detail: { note: '' }, bubbles: true, composed: true }));
  }

  private onSubmitRevise(): void {
    const text = this.feedback.trim();
    if (!text) return;
    this.dispatchEvent(new CustomEvent('revise-plan', { detail: { feedback: text }, bubbles: true, composed: true }));
    this.feedback = '';
    this.showRevise = false;
  }

  override render() {
    return html`
      <div class="plan-card">
        <div class="plan-head">
          <div class="plan-title">${mxIcon('sparkles', 16)} <span>${this.planTitle}</span></div>
          <span class="badge st-warn">等待确认方案</span>
        </div>
        <div class="plan-body">
          <mx-markdown .content=${this.planMarkdown || '（未提供方案正文）'}></mx-markdown>
        </div>
        <div class="plan-actions">
          <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.onApprove}>
            确认方案并继续执行
          </button>
          <button
            class="btn btn-outline btn-sm"
            ?disabled=${this.busy}
            @click=${() => {
              this.showRevise = !this.showRevise;
            }}
          >
            ${this.showRevise ? '收起修改意见' : '提出调整意见'}
          </button>
        </div>
        ${this.showRevise
          ? html`
              <div class="revise-box">
                <textarea
                  class="textarea"
                  rows="3"
                  placeholder="输入调整意见..."
                  .value=${this.feedback}
                  @input=${(e: Event) => {
                    this.feedback = (e.target as HTMLTextAreaElement).value;
                  }}
                ></textarea>
                <div>
                  <button
                    class="btn btn-primary btn-sm"
                    ?disabled=${this.busy || !this.feedback.trim()}
                    @click=${this.onSubmitRevise}
                  >
                    发送调整意见并重做方案
                  </button>
                </div>
              </div>
            `
          : null}
      </div>
    `;
  }
}

/**
 * Agent 澄清提问卡片组件：展示 ask_user 提出的问题与可选建议项，派发 answer-question 事件。
 */
@customElement('mx-agent-question-card')
export class MxAgentQuestionCard extends LitElement {
  /** 挂起的交互对象 */
  @property({ type: Object }) interaction: AgentInteraction | null = null;
  /** 是否处于提交中状态 */
  @property({ type: Boolean }) busy = false;
  /** 卡片顶部状态标签文案（避免编码阶段提问仍误显示为需求分析） */
  @property({ type: String }) badge = '需要你确认';

  @state() private answer = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }
      .q-card {
        border: 1px solid var(--mx-warning);
        background: var(--mx-surface);
        border-radius: var(--mx-radius-lg);
        padding: 16px;
        display: flex;
        flex-direction: column;
        gap: 10px;
        min-width: 0;
      }
      .q-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        flex-wrap: wrap;
      }
      .q-text {
        font-size: 13.5px;
        font-weight: 600;
        color: var(--mx-text);
        line-height: 1.5;
        min-width: 0;
        overflow-wrap: anywhere;
      }
      .q-ctx {
        font-size: 12px;
        color: var(--mx-text-muted);
        white-space: pre-wrap;
        min-width: 0;
        overflow-wrap: anywhere;
      }
      .q-opts {
        display: flex;
        flex-direction: column;
        align-items: stretch;
        gap: 8px;
        min-width: 0;
        max-height: 240px;
        overflow-y: auto;
      }
      /* 长选项允许换行并限制在卡片宽度内，避免按钮文字溢出侧栏遮挡后续内容 */
      .q-opts .q-opt {
        white-space: normal;
        height: auto;
        min-height: 30px;
        max-width: 100%;
        padding: 6px 10px;
        justify-content: flex-start;
        text-align: left;
        line-height: 1.45;
        overflow-wrap: anywhere;
        word-break: break-word;
        flex-shrink: 0;
      }
      .q-row {
        display: flex;
        gap: 8px;
        min-width: 0;
      }
      .q-row .input {
        flex: 1 1 0;
        width: 0;
        min-width: 0;
      }
      .q-row .btn {
        flex: 0 0 auto;
      }
    `,
  ];

  private submitAnswer(text: string): void {
    const val = text.trim();
    if (!val) return;
    this.dispatchEvent(new CustomEvent('answer-question', { detail: { answer: val }, bubbles: true, composed: true }));
    this.answer = '';
  }

  override render() {
    if (!this.interaction?.question) return null;
    const options = this.interaction.options ?? [];
    return html`
      <div class="q-card">
        <div class="q-head">
          <span class="badge st-warn">${this.badge}</span>
        </div>
        <div class="q-text">
          <mx-markdown compact .content=${this.interaction.question}></mx-markdown>
        </div>
        ${this.interaction.context
          ? html`<div class="q-ctx"><mx-markdown compact .content=${this.interaction.context}></mx-markdown></div>`
          : null}
        ${options.length > 0
          ? html`
              <div class="q-opts">
                ${options.map(
                  (opt) => html`
                    <button
                      class="btn btn-outline btn-sm q-opt"
                      ?disabled=${this.busy}
                      @click=${() => this.submitAnswer(opt)}
                    >
                      ${opt}
                    </button>
                  `
                )}
              </div>
            `
          : null}
        <div class="q-row">
          <input
            class="input"
            placeholder="输入回复..."
            .value=${this.answer}
            @input=${(e: Event) => {
              this.answer = (e.target as HTMLInputElement).value;
            }}
            @keydown=${(e: KeyboardEvent) => {
              if (e.key === 'Enter' && !e.shiftKey) {
                e.preventDefault();
                this.submitAnswer(this.answer);
              }
            }}
          />
          <button
            class="btn btn-primary btn-sm"
            ?disabled=${this.busy || !this.answer.trim()}
            @click=${() => this.submitAnswer(this.answer)}
          >
            回复并继续
          </button>
        </div>
      </div>
    `;
  }
}

/**
 * 实时 TodoList 进度面板组件：渲染模型通过 update_plan 维护的结构化任务清单。
 */
@customElement('mx-todo-panel')
export class MxTodoPanel extends LitElement {
  /** 结构化子任务列表 */
  @property({ type: Array }) todos: AgentTodo[] = [];

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxBadgeStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }
      .todo-wrap {
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-lg);
        padding: 12px 14px;
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .todo-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        font-size: 12.5px;
        font-weight: 600;
        color: var(--mx-text);
      }
      .progress-track {
        height: 5px;
        border-radius: 9999px;
        background: var(--mx-bg-subtle);
        overflow: hidden;
      }
      .progress-fill {
        height: 100%;
        background: var(--mx-primary);
        transition: width 0.25s ease;
      }
      .todo-list {
        display: flex;
        flex-direction: column;
        gap: 6px;
      }
      .todo-item {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 12.5px;
        color: var(--mx-text);
        padding: 4px 6px;
        border-radius: 6px;
      }
      .todo-item.in_progress {
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 500;
      }
      .todo-item.done {
        color: var(--mx-text-muted);
        text-decoration: line-through;
      }
      .dot {
        width: 8px;
        height: 8px;
        border-radius: 9999px;
        flex-shrink: 0;
        background: var(--mx-border-strong);
      }
      .dot.in_progress {
        background: var(--mx-primary);
        box-shadow: 0 0 0 3px var(--mx-primary-soft);
      }
      .dot.done {
        background: var(--mx-success);
      }
      .dot.failed {
        background: var(--mx-danger);
      }
    `,
  ];

  override render() {
    if (this.todos.length === 0) return null;
    const done = this.todos.filter((t) => t.status === 'done').length;
    const pct = Math.round((done / this.todos.length) * 100);
    return html`
      <div class="todo-wrap">
        <div class="todo-head">
          <span>AI 执行计划清单</span>
          <span class="badge ${pct === 100 ? 'st-ok' : 'st-info'} tnum">${done} / ${this.todos.length} · ${pct}%</span>
        </div>
        <div class="progress-track">
          <div class="progress-fill" style="width:${pct}%"></div>
        </div>
        <div class="todo-list">
          ${this.todos.map(
            (t) => html`
              <div class="todo-item ${t.status}">
                <span class="dot ${t.status}"></span>
                <span style="flex:1;min-width:0;">${t.title}</span>
                ${t.status === 'in_progress'
                  ? html`<span class="badge st-ai" style="font-size:10.5px;">进行中</span>`
                  : t.status === 'done'
                    ? html`<span style="color:var(--mx-success);font-size:11px;">✓</span>`
                    : null}
              </div>
            `
          )}
        </div>
      </div>
    `;
  }
}

interface SubagentBranch {
  id: string;
  role: string;
  status: string;
  logs: JobLog[];
}

/**
 * 子 Agent 折叠执行树组件：按日志 meta.agent_id 聚合子 Agent 执行轨迹，避免刷屏主线。
 */
@customElement('mx-subagent-tree')
export class MxSubagentTree extends LitElement {
  /** 完整任务日志流 */
  @property({ type: Array }) logs: JobLog[] = [];

  @state() private expandedIds: Record<string, boolean> = {};

  static override styles = [
    mxBaseStyles,
    mxBadgeStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }
      .tree-wrap {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .branch {
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-md);
        background: var(--mx-surface);
        overflow: hidden;
      }
      .branch-head {
        width: 100%;
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        padding: 9px 12px;
        border: none;
        background: var(--mx-bg-subtle);
        color: var(--mx-text);
        font-size: 12px;
        font-weight: 600;
        cursor: pointer;
        text-align: left;
      }
      .branch-body {
        padding: 8px 12px;
        font-family: var(--mx-font-mono);
        font-size: 11.5px;
        line-height: 1.55;
        color: var(--mx-text-muted);
        display: flex;
        flex-direction: column;
        gap: 4px;
        max-height: 220px;
        overflow-y: auto;
      }
    `,
  ];

  private buildBranches(): SubagentBranch[] {
    const map = new Map<string, SubagentBranch>();
    for (const lg of this.logs) {
      const meta = lg.meta;
      if (!meta) continue;
      const agentId = typeof meta['agent_id'] === 'string' ? meta['agent_id'] : '';
      const parentId = typeof meta['parent_agent_id'] === 'string' ? meta['parent_agent_id'] : '';
      if (!agentId || !parentId) continue;

      let branch = map.get(agentId);
      if (!branch) {
        const role = typeof meta['role'] === 'string' && meta['role'] ? meta['role'] : agentId;
        branch = { id: agentId, role, status: 'running', logs: [] };
        map.set(agentId, branch);
      }
      if (lg.kind === 'subagent_end') {
        branch.status = meta['status'] === 'failed' ? 'failed' : 'completed';
      }
      branch.logs.push(lg);
    }
    return Array.from(map.values());
  }

  override render() {
    const branches = this.buildBranches();
    if (branches.length === 0) return null;
    return html`
      <div class="tree-wrap">
        ${branches.map((b) => {
          const open = Boolean(this.expandedIds[b.id]);
          return html`
            <div class="branch">
              <button
                class="branch-head"
                @click=${() => {
                  this.expandedIds = { ...this.expandedIds, [b.id]: !open };
                }}
              >
                <span>${open ? '▾' : '▸'} 子 Agent · ${b.role}（${b.logs.length} 条记录）</span>
                <span class="badge ${b.status === 'completed' ? 'badge-green' : b.status === 'failed' ? 'badge-red' : 'badge-indigo'}">
                  ${b.status === 'completed' ? '已完成' : b.status === 'failed' ? '失败' : '运行中'}
                </span>
              </button>
              ${open
                ? html`
                    <div class="branch-body">
                      ${b.logs.map((l) => html`<div>[${l.kind}] ${l.text}</div>`)}
                    </div>
                  `
                : null}
            </div>
          `;
        })}
      </div>
    `;
  }
}

/**
 * 运行中实时控制条组件：提供运行中纠偏指令注入与安全停止按钮，派发 steer-agent / stop-agent 事件。
 */
@customElement('mx-agent-control-bar')
export class MxAgentControlBar extends LitElement {
  /** 会话是否处于运行中 */
  @property({ type: Boolean }) running = false;
  /** 是否处于请求提交中 */
  @property({ type: Boolean }) busy = false;

  @state() private instruction = '';

  static override styles = [
    mxBaseStyles,
    mxButtonStyles,
    mxFormStyles,
    css`
      :host {
        display: block;
        min-width: 0;
      }
      .ctrl-bar {
        display: flex;
        flex-direction: column;
        gap: 10px;
        padding: 14px;
        background: var(--mx-surface);
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-lg);
        box-shadow: var(--mx-shadow-card);
      }
      .ctrl-actions {
        display: flex;
        align-items: center;
        justify-content: flex-end;
        gap: 8px;
      }
    `,
  ];

  private onSteer(): void {
    const val = this.instruction.trim();
    if (!val) return;
    this.dispatchEvent(new CustomEvent('steer-agent', { detail: { instruction: val }, bubbles: true, composed: true }));
    this.instruction = '';
  }

  private onStop(): void {
    this.dispatchEvent(new CustomEvent('stop-agent', { bubbles: true, composed: true }));
  }

  override render() {
    return html`
      <div class="ctrl-bar">
        <input
          class="input"
          placeholder=${this.running ? '输入纠偏指令...' : '输入补充指令...'}
          .value=${this.instruction}
          @input=${(e: Event) => {
            this.instruction = (e.target as HTMLInputElement).value;
          }}
          @keydown=${(e: KeyboardEvent) => {
            if (e.key === 'Enter' && !e.shiftKey) {
              e.preventDefault();
              this.onSteer();
            }
          }}
        />
        <div class="ctrl-actions">
          ${this.running
            ? html`
                <button class="btn btn-danger btn-sm" ?disabled=${this.busy} @click=${this.onStop}>
                  停止
                </button>
              `
            : null}
          <button
            class="btn btn-primary btn-sm"
            ?disabled=${this.busy || !this.instruction.trim()}
            @click=${this.onSteer}
          >
            ${this.running ? '注入纠偏' : '继续对话'}
          </button>
        </div>
      </div>
    `;
  }
}

/**
 * 通用 Agent Session 组合控制面板：在需求详情页（Coding）与部署详情页（Deploy）直接复用。
 */
@customElement('mx-agent-session-panel')
export class MxAgentSessionPanel extends LitElement {
  /** 当前绑定的通用 AgentSession */
  @property({ type: Object }) session: AgentSession | null = null;
  /** 关联任务增量日志流（用于聚合子 Agent 折叠树与实时 Todo） */
  @property({ type: Array }) logs: JobLog[] = [];
  /** 会话是否正在执行中 */
  @property({ type: Boolean }) running = false;
  /** 是否正在提交控制操作 */
  @property({ type: Boolean }) busy = false;
  /** 为 true 时隐藏底部追加指令控制条（页面已在执行流卡片内提供统一输入框时使用，避免出现两个重复入口） */
  @property({ type: Boolean }) hideControlBar = false;

  static override styles = css`
    :host {
      display: block;
      min-width: 0;
    }
    .panel-stack {
      display: flex;
      flex-direction: column;
      gap: 12px;
      min-width: 0;
    }
  `;

  private resolveLatestTodos(): AgentTodo[] {
    // 优先从最新 todo SSE 事件读取，回退至持久化 session.todos。
    for (let i = this.logs.length - 1; i >= 0; i--) {
      const lg = this.logs[i];
      if (lg?.kind === 'todo' && lg.meta && Array.isArray(lg.meta['todos'])) {
        return lg.meta['todos'] as AgentTodo[];
      }
    }
    return this.session?.todos ?? [];
  }

  override render() {
    if (!this.session && this.logs.length === 0) return null;
    const todos = this.resolveLatestTodos();
    const hasSubagents = this.logs.some(
      (lg) =>
        lg.kind === 'subagent_start' ||
        lg.kind === 'subagent_end' ||
        Boolean(lg.meta && typeof lg.meta['agent_id'] === 'string' && lg.meta['agent_id'] !== 'main')
    );
    const pending = this.session?.pending_interaction ?? null;
    // analysis_ready / analysis_clarify 由需求详情页「需求说明」Tab 专属工作区呈现，避免重复渲染审批卡片。
    const isAnalysisInteraction =
      pending?.kind === 'analysis_ready' || pending?.kind === 'analysis_clarify';
    const showPlan =
      !isAnalysisInteraction &&
      this.session?.status === 'waiting_approval' &&
      Boolean(this.session.plan_markdown);
    const showQuestion =
      !isAnalysisInteraction &&
      this.session?.status === 'waiting_answer' &&
      Boolean(pending?.question);
    const showControlBar = Boolean(this.session) && !this.hideControlBar;

    if (!showPlan && !showQuestion && todos.length === 0 && !hasSubagents && !showControlBar) {
      return null;
    }

    return html`
      <div class="panel-stack">
        ${showPlan
          ? html`
              <mx-plan-review-card
                .planTitle=${pending?.plan_title || '实施方案待确认'}
                .planMarkdown=${this.session?.plan_markdown || ''}
                .busy=${this.busy}
              ></mx-plan-review-card>
            `
          : null}
        ${showQuestion
          ? html`
              <mx-agent-question-card
                .interaction=${pending}
                .busy=${this.busy}
              ></mx-agent-question-card>
            `
          : null}
        ${todos.length > 0 ? html`<mx-todo-panel .todos=${todos}></mx-todo-panel>` : null}
        ${hasSubagents ? html`<mx-subagent-tree .logs=${this.logs}></mx-subagent-tree>` : null}
        ${showControlBar
          ? html`
              <mx-agent-control-bar
                .running=${this.running || this.session?.status === 'running'}
                .busy=${this.busy}
              ></mx-agent-control-bar>
            `
          : null}
      </div>
    `;
  }
}
