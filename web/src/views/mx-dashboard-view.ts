import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type DashboardSummary,
  type Project,
  type ProjectType,
  type RequirementDraftClarifyResult,
} from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import { projectAvatarClass } from '../components/mx-app-shell';
import '../components/mx-empty-state';

/**
 * 面向非技术用户的网页版 Codex 研发首页：
 * 聚焦「① 一句话提需求并由 AI 按产品维度对齐」「② 待我验收（立即进入真实验收台体验）」「③ 制作中进展与我的项目」，
 * 彻底移除运维图表与底层技术指标噪音。
 */
@customElement('mx-dashboard-view')
export class MxDashboardView extends LitElement {
  @state() private data: DashboardSummary | null = null;
  @state() private projects: Project[] = [];
  @state() private loading = true;

  // 顶部 Codex 式快速需求对齐工作台状态
  @state() private selectedProjectId = '';
  @state() private quickAppName = '';
  @state() private quickAppType: ProjectType = 'web';
  @state() private ideaTitle = '';
  @state() private ideaDesc = '';
  @state() private clarifying = false;
  @state() private launching = false;
  @state() private clarifyResult: RequirementDraftClarifyResult | null = null;
  @state() private answers: Record<string, string> = {};
  @state() private criteriaText = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .codex-hero {
        padding: 20px 22px;
        margin-bottom: 18px;
      }
      .hero-top {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        margin-bottom: 14px;
      }
      .hero-title {
        display: flex;
        align-items: center;
        gap: 10px;
        font-size: 17px;
        font-weight: 600;
        color: var(--mx-text);
        margin: 0;
      }
      .hero-sub {
        font-size: 13px;
        color: var(--mx-text-muted);
        margin: 4px 0 0;
      }
      .composer-grid {
        display: grid;
        grid-template-columns: 220px minmax(0, 1fr);
        gap: 10px;
        margin-bottom: 10px;
      }
      @media (max-width: 780px) {
        .composer-grid {
          grid-template-columns: 1fr;
        }
      }
      .align-panel {
        margin-top: 16px;
        padding-top: 16px;
        border-top: 1px solid var(--mx-border);
      }
      .align-banner {
        padding: 10px 14px;
        border-radius: 10px;
        background: var(--mx-ai-soft);
        border: 1px solid var(--mx-ai-border);
        color: var(--mx-text);
        font-size: 13px;
        line-height: 1.55;
        margin-bottom: 14px;
      }
      .q-box {
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface);
        margin-bottom: 10px;
      }
      .q-opt {
        padding: 6px 12px;
        border-radius: 9999px;
        border: 1px solid var(--mx-border-strong);
        background: var(--mx-surface-subtle);
        color: var(--mx-text-secondary);
        font-size: 12.5px;
        cursor: pointer;
        transition: border-color 140ms, background-color 140ms, color 140ms;
      }
      .q-opt.selected {
        border-color: var(--mx-primary);
        background: var(--mx-primary-soft);
        color: var(--mx-primary);
        font-weight: 600;
      }
      .metrics-strip {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        overflow: hidden;
        margin-bottom: 18px;
      }
      .metric-cell {
        padding: 15px 20px;
        display: flex;
        align-items: center;
        gap: 14px;
        cursor: pointer;
        border-right: 1px solid var(--mx-border-subtle);
        transition: background-color 140ms ease;
      }
      .metric-cell:last-child {
        border-right: none;
      }
      .metric-cell:hover {
        background: var(--mx-surface-subtle);
      }
      .metric-cell:focus-visible,
      .row-list > li:focus-visible {
        outline: 2px solid var(--mx-primary);
        outline-offset: -2px;
      }
      @media (max-width: 780px) {
        .metrics-strip {
          grid-template-columns: 1fr;
        }
        .metric-cell {
          border-right: none;
          border-bottom: 1px solid var(--mx-border-subtle);
        }
        .metric-cell:last-child {
          border-bottom: none;
        }
      }
      .metric-val {
        font-size: 22px;
        font-weight: 600;
        line-height: 1.15;
        color: var(--mx-text);
      }
      .metric-label {
        font-size: 12.5px;
        color: var(--mx-text-muted);
        margin-top: 2px;
      }
      .row-list {
        list-style: none;
        margin: 0;
        padding: 0;
      }
      .row-list > li {
        display: flex;
        align-items: center;
        gap: 14px;
        padding: 14px 20px;
        border-bottom: 1px solid var(--mx-border-subtle);
        cursor: pointer;
        transition: background-color 140ms ease;
      }
      .row-list > li:last-child {
        border-bottom: none;
      }
      .row-list > li:hover {
        background: var(--mx-surface-subtle);
      }
      .accept-pill {
        border-radius: 9999px;
        background: var(--mx-warning-soft);
        color: var(--mx-warning);
        border: 1px solid var(--mx-warning-border);
        padding: 1px 8px;
        font-size: 12px;
        font-weight: 600;
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.load();
  }

  private async load(): Promise<void> {
    this.loading = true;
    try {
      const [sum, projects] = await Promise.all([api.dashboard(), api.listProjects()]);
      this.data = sum;
      this.projects = projects ?? [];
      appState.projects = this.projects;
      if (!this.selectedProjectId && this.projects[0]?.id) {
        this.selectedProjectId = this.projects[0].id;
      }
      await appState.refreshBilling();
    } catch {
      appState.showToast('加载工作台数据失败', 'danger');
    } finally {
      this.loading = false;
    }
  }

  private greetingPrefix(): string {
    const h = new Date().getHours();
    if (h < 12) return '上午好';
    if (h < 18) return '下午好';
    return '晚上好';
  }

  private projectById(id: string): Project | undefined {
    return this.projects.find((p) => p.id === id);
  }

  private defaultTemplateForType(pt: ProjectType): string {
    switch (pt) {
      case 'cli':
        return 'cli-tool';
      case 'backend':
        return 'backend-api';
      case 'desktop':
        return 'desktop-app';
      case 'general':
        return 'general-tool';
      default:
        return 'crm';
    }
  }

  private async ensureTargetProject(): Promise<string | null> {
    if (this.selectedProjectId) return this.selectedProjectId;
    const appName = this.quickAppName.trim() || this.ideaTitle.trim().slice(0, 16) || '我的新应用';
    const created = await api.createProject({
      name: appName,
      description: this.ideaDesc.trim() || `${appName} 应用工作空间`,
      project_type: this.quickAppType,
      managed_mode: true,
      template_id: this.defaultTemplateForType(this.quickAppType),
      deploy_provider: 'docker_local',
    });
    this.projects = [created, ...this.projects];
    appState.projects = this.projects;
    this.selectedProjectId = created.id;
    appState.showToast(`已创建应用空间「${created.name}」`, 'success');
    return created.id;
  }

  private async handleClarify(withPreviousAnswers = false): Promise<void> {
    const title = this.ideaTitle.trim();
    if (!title) {
      appState.showToast('请先用一句话写下想做的功能', 'warning');
      return;
    }
    this.clarifying = true;
    try {
      const pid = await this.ensureTargetProject();
      if (!pid) return;
      const res = await api.clarifyRequirementDraft(pid, {
        title,
        description: this.ideaDesc.trim(),
        previous_answers: withPreviousAnswers ? this.answers : undefined,
      });
      this.clarifyResult = res;
      this.ideaDesc = res.refined_description || this.ideaDesc;
      this.criteriaText = (res.suggested_criteria ?? []).join('\n');
      const nextAns: Record<string, string> = {};
      for (const q of res.questions ?? []) {
        nextAns[q.id] = q.recommended || q.options?.[0] || '';
      }
      this.answers = nextAns;
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '需求分析失败，请稍后重试', 'danger');
    } finally {
      this.clarifying = false;
    }
  }

  private async handleLaunchRequirement(): Promise<void> {
    const title = this.ideaTitle.trim();
    if (!title) {
      appState.showToast('请填写需求标题', 'warning');
      return;
    }
    this.launching = true;
    try {
      const pid = await this.ensureTargetProject();
      if (!pid) return;
      let finalDesc = this.ideaDesc.trim();
      const extraLines = Object.entries(this.answers)
        .filter(([, v]) => v.trim())
        .map(([, v]) => `- ${v.trim()}`);
      if (extraLines.length > 0 && !finalDesc.includes('【已确认的产品细节】')) {
        finalDesc = `${finalDesc ? `${finalDesc}\n\n` : ''}【已确认的产品细节】\n${extraLines.join('\n')}`;
      }
      const criteria = this.criteriaText
        .split('\n')
        .map((s) => s.trim())
        .filter(Boolean);
      const created = await api.createRequirement(pid, {
        title,
        description: finalDesc,
        priority: 'P1',
        criteria,
        start_now: true,
      });
      appState.showToast(`已对齐需求「${title}」，AI 正在制作与自测中`, 'success');
      appState.navigate(`/projects/${pid}/requirements/${created.requirement.id}`);
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '启动制作失败', 'danger');
    } finally {
      this.launching = false;
    }
  }

  override render() {
    const d = this.data;
    const pendingItems = d?.pending_review_items ?? [];
    const inProgress = d?.in_progress_items ?? [];

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">${this.greetingPrefix()}，${appState.user?.display_name ?? '团队成员'}</h1>
        </div>
        <button class="btn btn-outline" @click=${() => appState.navigate('/projects/new')}>
          ${mxIcon('plus', 15)} 新建项目
        </button>
      </div>

      <!-- 核心入口：网页版 Codex 风格需求对齐工作台 -->
      <section class="card codex-hero">
        <div class="hero-top">
          <h2 class="hero-title">
            <span class="tile tile-sm tile-violet">${mxIcon('sparkles', 14)}</span>
            <span>新需求</span>
          </h2>
          ${this.clarifyResult
            ? html`
                <button
                  type="button"
                  class="btn btn-ghost btn-sm"
                  @click=${() => {
                    this.clarifyResult = null;
                    this.answers = {};
                    this.criteriaText = '';
                  }}
                >
                  重新填写想法
                </button>
              `
            : null}
        </div>

        <div class="composer-grid">
          ${this.projects.length > 0
            ? html`
                <select
                  class="select"
                  aria-label="选择目标项目"
                  .value=${this.selectedProjectId}
                  @change=${(e: Event) => {
                    this.selectedProjectId = (e.target as HTMLSelectElement).value;
                  }}
                >
                  ${this.projects.map((p) => html`<option value=${p.id}>${p.name}</option>`)}
                </select>
              `
            : html`
                <div style="display:flex;flex-direction:column;gap:6px;min-width:0;">
                  <input
                    class="input"
                    placeholder="给新应用起个名字..."
                    .value=${this.quickAppName}
                    @input=${(e: Event) => {
                      this.quickAppName = (e.target as HTMLInputElement).value;
                    }}
                  />
                  <select
                    class="select"
                    aria-label="要做成什么形态"
                    .value=${this.quickAppType}
                    @change=${(e: Event) => {
                      this.quickAppType = (e.target as HTMLSelectElement).value as ProjectType;
                    }}
                  >
                    <option value="web">网页 / 手机能打开的页面</option>
                    <option value="cli">电脑上运行的小工具</option>
                    <option value="backend">后台服务 / 接口</option>
                    <option value="desktop">桌面软件</option>
                    <option value="general">其他工具</option>
                  </select>
                </div>
              `}
          <input
            class="input"
            placeholder="一句话概括想法，例如：增加客户在线预约表单并支持按日期筛选"
            .value=${this.ideaTitle}
            @input=${(e: Event) => {
              this.ideaTitle = (e.target as HTMLInputElement).value;
            }}
          />
        </div>

        <textarea
          class="textarea"
          style="min-height:72px;"
          placeholder="补充需求细节（可选）"
          .value=${this.ideaDesc}
          @input=${(e: Event) => {
            this.ideaDesc = (e.target as HTMLTextAreaElement).value;
          }}
        ></textarea>

        ${this.clarifying
          ? html`
              <div style="margin-top:12px;display:flex;align-items:center;gap:8px;" class="muted">
                <span class="dot pulse" style="background:var(--mx-primary);"></span>
                <span style="font-size:13px;">正在梳理需求与验收标准...</span>
              </div>
            `
          : null}

        ${!this.clarifyResult
          ? html`
              <div style="display:flex;justify-content:flex-end;gap:10px;margin-top:12px;flex-wrap:wrap;">
                <button
                  type="button"
                  class="btn btn-primary"
                  ?disabled=${this.clarifying || !this.ideaTitle.trim()}
                  @click=${() => this.handleClarify(false)}
                >
                  ${mxIcon('sparkles', 14)} ${this.clarifying ? '正在理清需求...' : 'AI 帮我理清需求与验收标准'}
                </button>
              </div>
            `
          : html`
              <div class="align-panel">
                <div class="align-banner">${this.clarifyResult.summary}</div>

                ${(this.clarifyResult.questions ?? []).map(
                  (q, idx) => html`
                    <div class="q-box">
                      <div style="font-size:13px;font-weight:600;margin-bottom:8px;">
                        ${idx + 1}. ${q.question}
                      </div>
                      <div class="row-gap">
                        ${q.options.map(
                          (opt) => html`
                            <button
                              type="button"
                              class="q-opt ${this.answers[q.id] === opt ? 'selected' : ''}"
                              @click=${() => {
                                this.answers = { ...this.answers, [q.id]: opt };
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

                <div class="field" style="margin-top:12px;">
                  <label class="field-label">验收标准清单（每行一条，完成后 AI 会逐条自测并供您核对）</label>
                  <textarea
                    class="textarea"
                    style="min-height:84px;"
                    .value=${this.criteriaText}
                    @input=${(e: Event) => {
                      this.criteriaText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>

                <div class="form-actions">
                  <button
                    type="button"
                    class="btn btn-outline"
                    ?disabled=${this.clarifying || this.launching}
                    @click=${() => this.handleClarify(true)}
                  >
                    ${this.clarifying ? '细化中...' : '按我的选择再细化'}
                  </button>
                  <button
                    type="button"
                    class="btn btn-primary"
                    ?disabled=${this.clarifying || this.launching}
                    @click=${this.handleLaunchRequirement}
                  >
                    ${mxIcon('check', 14)} ${this.launching ? '正在启动制作...' : '确认需求并开始制作'}
                  </button>
                </div>
              </div>
            `}
      </section>

      ${this.loading && !d
        ? html`<div class="card card-pad muted">正在加载工作台...</div>`
        : d
          ? html`
              <!-- 3 列合并产品进度数据条 -->
              <section class="card metrics-strip">
                <div
                  class="metric-cell"
                  role="button"
                  tabindex="0"
                  @click=${() => {
                    const firstPending = pendingItems[0];
                    if (firstPending) {
                      appState.navigate(`/projects/${firstPending.project_id}/requirements/${firstPending.id}`);
                    } else {
                      appState.navigate('/projects');
                    }
                  }}
                  @keydown=${(e: KeyboardEvent) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      const firstPending = pendingItems[0];
                      if (firstPending) {
                        appState.navigate(`/projects/${firstPending.project_id}/requirements/${firstPending.id}`);
                      } else {
                        appState.navigate('/projects');
                      }
                    }
                  }}
                >
                  <span class="tile tile-amber">${mxIcon('eye', 18)}</span>
                  <div>
                    <div class="metric-val tnum">${d.pending_review_count}</div>
                    <div class="metric-label">待我体验验收</div>
                  </div>
                </div>

                <div
                  class="metric-cell"
                  role="button"
                  tabindex="0"
                  @click=${() => appState.navigate('/projects')}
                  @keydown=${(e: KeyboardEvent) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      appState.navigate('/projects');
                    }
                  }}
                >
                  <span class="tile tile-violet">${mxIcon('sparkles', 18)}</span>
                  <div>
                    <div class="metric-val tnum">${d.active_req_count}</div>
                    <div class="metric-label">正在对齐 / 制作 / 自测</div>
                  </div>
                </div>

                <div
                  class="metric-cell"
                  role="button"
                  tabindex="0"
                  @click=${() => appState.navigate('/projects')}
                  @keydown=${(e: KeyboardEvent) => {
                    if (e.key === 'Enter' || e.key === ' ') {
                      e.preventDefault();
                      appState.navigate('/projects');
                    }
                  }}
                >
                  <span class="tile tile-indigo">${mxIcon('projects', 18)}</span>
                  <div>
                    <div class="metric-val tnum">${d.project_count}</div>
                    <div class="metric-label">我的软件项目</div>
                  </div>
                </div>
              </section>

              <!-- 优先板块：待我验收 -->
              <section class="card" style="margin-bottom:20px;">
                <div class="section-head">
                  <div style="display:flex;align-items:center;gap:8px;">
                    <h2 class="section-title">待我验收</h2>
                    <span class="accept-pill tnum">${pendingItems.length}</span>
                  </div>
                </div>
                ${pendingItems.length === 0
                  ? html`
                      <mx-empty-state
                        icon="check"
                        title="暂无待验收需求"
                      ></mx-empty-state>
                    `
                  : html`
                      <ul class="row-list">
                        ${pendingItems.map((r) => {
                          const proj = this.projectById(r.project_id);
                          return html`
                            <li
                              role="link"
                              tabindex="0"
                              @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                              @keydown=${(e: KeyboardEvent) => {
                                if (e.key === 'Enter') {
                                  appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`);
                                }
                              }}
                            >
                              <span class="tile tile-amber">${mxIcon('eye', 16)}</span>
                              <div style="min-width:0;flex:1;">
                                <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                                  <span style="font-weight:600;" class="truncate">${r.title}</span>
                                  ${proj ? html`<span class="badge st-neutral">${proj.name}</span>` : null}
                                  <span class="badge st-ok">已就绪可体验</span>
                                </div>
                                <div class="muted truncate" style="font-size:12.5px;margin-top:3px;">
                                  ${r.business_summary || r.description || '点击进入真实验收台查看自测体检报告并体验界面'}
                                </div>
                              </div>
                              <button
                                class="btn btn-primary btn-sm"
                                @click=${(e: Event) => {
                                  e.stopPropagation();
                                  appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`);
                                }}
                              >
                                进入验收台 ${mxIcon('arrow-right', 13)}
                              </button>
                            </li>
                          `;
                        })}
                      </ul>
                    `}
              </section>

              <!-- 双栏：进行中需求 + 我的项目 -->
              <div class="grid-2" style="align-items:start;">
                <section class="card">
                  <div class="section-head">
                    <h2 class="section-title">正在进行中</h2>
                    <span class="badge st-ai tnum">${inProgress.length}</span>
                  </div>
                  ${inProgress.length === 0
                    ? html`<mx-empty-state compact icon="sparkles" title="当前没有进行中的需求"></mx-empty-state>`
                    : html`
                        <ul class="row-list">
                          ${inProgress.map((r) => {
                            const proj = this.projectById(r.project_id);
                            const meta = requirementStatusMeta(r.status);
                            return html`
                              <li
                              role="link"
                              tabindex="0"
                              @click=${() => appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`)}
                              @keydown=${(e: KeyboardEvent) => {
                                if (e.key === 'Enter') {
                                  appState.navigate(`/projects/${r.project_id}/requirements/${r.id}`);
                                }
                              }}
                            >
                                <div style="min-width:0;flex:1;">
                                  <div style="font-weight:500;" class="truncate">${r.title}</div>
                                  <div class="muted" style="font-size:12px;margin-top:2px;">
                                    ${proj?.name ?? '项目'} · ${formatRelativeTime(r.updated_at)}
                                  </div>
                                </div>
                                <span
                                  class="badge ${meta.tone === 'ai'
                                    ? 'st-ai'
                                    : meta.tone === 'warning'
                                      ? 'st-warn'
                                      : meta.tone === 'danger'
                                        ? 'st-err'
                                        : 'st-info'}"
                                >
                                  <span class="dot ${meta.tone === 'ai' ? 'pulse' : ''}"></span>${meta.label}
                                </span>
                              </li>
                            `;
                          })}
                        </ul>
                      `}
                </section>

                <section class="card">
                  <div class="section-head">
                    <h2 class="section-title">我的项目</h2>
                    <button class="btn btn-ghost btn-sm" @click=${() => appState.navigate('/projects')}>
                      全部项目 ${mxIcon('arrow-right', 13)}
                    </button>
                  </div>
                  ${this.projects.length === 0
                    ? html`
                        <mx-empty-state
                          icon="projects"
                          title="暂无项目"
                        ></mx-empty-state>
                      `
                    : html`
                        <ul class="row-list">
                          ${this.projects.slice(0, 6).map(
                            (p, idx) => html`
                              <li
                                role="link"
                                tabindex="0"
                                @click=${() => appState.navigate(`/projects/${p.id}/requirements`)}
                                @keydown=${(e: KeyboardEvent) => {
                                  if (e.key === 'Enter') {
                                    appState.navigate(`/projects/${p.id}/requirements`);
                                  }
                                }}
                              >
                                <span
                                  class="avatar ${projectAvatarClass(p, idx)}"
                                  style="width:32px;height:32px;border-radius:9px;font-size:13px;"
                                >
                                  ${p.name.slice(0, 1)}
                                </span>
                                <div style="min-width:0;flex:1;">
                                  <div style="font-weight:600;" class="truncate">${p.name}</div>
                                  <div class="muted truncate" style="font-size:12px;">
                                    ${p.description || (p.managed_mode ? '零配置全托管应用' : '外部仓库接入项目')}
                                  </div>
                                </div>
                                <span class="muted" style="font-size:12px;">需求与验收 →</span>
                              </li>
                            `
                          )}
                        </ul>
                      `}
                </section>
              </div>
            `
          : null}
    `;
  }
}
