import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type PreviewShareLink,
  type ProjectDomain,
  type ProjectMemory,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';
import './mx-project-style-panel';
import '../components/mx-ai-process-bar';

/**
 * 项目级托管与知识资产面板（对齐 Studio Light/Dark 设计系统）：
 * - overview 模式：项目长期记忆与设计规范、免登录外部分享链接、一键导出源码 ZIP；
 * - deploy 模式：自定义域名与自动 HTTPS、线上容器日志与 AI 一键诊断修复。
 */
@customElement('mx-project-ops-panel')
export class MxProjectOpsPanel extends LitElement {
  /** 当前项目 ID */
  @property({ type: String }) projectId = '';
  /** 展示场景：overview（项目概览资产）| deploy（部署运维托管） */
  @property({ type: String }) mode: 'overview' | 'deploy' = 'overview';

  @state() private tab: 'style' | 'memory' | 'share' | 'domain' | 'diagnose' = 'style';
  @state() private memories: ProjectMemory[] = [];
  @state() private domains: ProjectDomain[] = [];
  @state() private shareLinks: PreviewShareLink[] = [];

  @state() private memCategory: ProjectMemory['category'] = 'design_system';
  @state() private memTitle = '';
  @state() private memContent = '';

  @state() private domainHost = '';
  @state() private caddySnippet = '';

  @state() private shareLabel = '';
  @state() private runtimeLogs = '';
  @state() private diagnosisText = '';
  @state() private busy = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .ops-card {
        margin-top: 20px;
        padding: 20px;
      }
      .ops-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        flex-wrap: wrap;
        margin-bottom: 16px;
      }
      .tabs {
        display: flex;
        gap: 8px;
        flex-wrap: wrap;
      }
      .grid-form {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
        gap: 10px;
        margin-bottom: 10px;
      }
      .list {
        display: flex;
        flex-direction: column;
        gap: 8px;
      }
      .row {
        display: flex;
        align-items: flex-start;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 14px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        background: var(--mx-bg-subtle);
      }
      .empty-box {
        padding: 28px 16px;
        text-align: center;
        border: 1px dashed var(--mx-border-strong, var(--mx-border));
        border-radius: 10px;
        color: var(--mx-text-muted);
        font-size: 13px;
      }
      .mono-box {
        font-family: var(--mx-font-mono);
        font-size: 12px;
        background: var(--mx-terminal-bg);
        color: var(--mx-terminal-text);
        border: 1px solid var(--mx-terminal-border);
        padding: 12px 14px;
        border-radius: 10px;
        white-space: pre-wrap;
        max-height: 240px;
        overflow: auto;
        margin-top: 8px;
      }
      .diag-box {
        padding: 14px;
        border-radius: 10px;
        background: var(--mx-accent-soft);
        border: 1px solid var(--mx-border);
        font-size: 13px;
        line-height: 1.65;
        white-space: pre-wrap;
        margin-top: 12px;
        color: var(--mx-text);
      }
    `,
  ];

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('mode')) {
      this.tab = this.mode === 'deploy' ? 'domain' : 'style';
    }
    if (changed.has('projectId') && this.projectId) {
      void this.loadAll();
    }
  }

  private async loadAll(): Promise<void> {
    if (!this.projectId) return;
    try {
      const [mems, doms, links] = await Promise.all([
        api.listProjectMemories(this.projectId),
        api.listProjectDomains(this.projectId),
        api.listPreviewShareLinks(this.projectId),
      ]);
      this.memories = mems;
      this.domains = doms;
      this.shareLinks = links;
    } catch {
      // 忽略静默刷新失败
    }
  }

  private async copyText(text: string, label: string): Promise<void> {
    try {
      await navigator.clipboard.writeText(text);
      appState.showToast(`已复制${label}`, 'success');
    } catch {
      appState.showToast('复制失败，请手动选中复制', 'warning');
    }
  }

  private async handleAddMemory(): Promise<void> {
    if (!this.memTitle.trim() || !this.memContent.trim()) {
      appState.showToast('请填写标题与规范内容', 'warning');
      return;
    }
    this.busy = true;
    try {
      await api.createProjectMemory(this.projectId, {
        category: this.memCategory,
        title: this.memTitle.trim(),
        content: this.memContent.trim(),
        pinned: true,
      });
      this.memTitle = '';
      this.memContent = '';
      appState.showToast('已沉淀为项目长期记忆，AI 后续开发将自动遵循', 'success');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '保存失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleDeleteMemory(m: ProjectMemory): Promise<void> {
    const ok = await appState.confirm({
      title: `删除项目记忆「${m.title}」？`,
      message: '删除后 AI 在后续需求开发中将不再参考该条规范。',
      confirmText: '确认删除',
      tone: 'danger',
    });
    if (!ok) return;
    await api.deleteProjectMemory(this.projectId, m.id);
    appState.showToast('已删除记忆条目', 'success');
    await this.loadAll();
  }

  private async handleAddDomain(): Promise<void> {
    if (!this.domainHost.trim()) return;
    this.busy = true;
    try {
      const res = await api.createProjectDomain(this.projectId, {
        hostname: this.domainHost.trim(),
        tls_mode: 'auto_https',
      });
      this.domainHost = '';
      this.caddySnippet = res.caddy_snippet;
      appState.showToast('域名已绑定并生成自动 HTTPS 反代配置', 'success');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '绑定域名失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleDeleteDomain(d: ProjectDomain): Promise<void> {
    const ok = await appState.confirm({
      title: `解绑域名「${d.hostname}」？`,
      message: '解绑后该域名将不再指向本项目线上环境。',
      confirmText: '确认解绑',
      tone: 'danger',
    });
    if (!ok) return;
    await api.deleteProjectDomain(this.projectId, d.id);
    appState.showToast('已解绑域名', 'success');
    await this.loadAll();
  }

  private async handleCreateShareLink(): Promise<void> {
    this.busy = true;
    try {
      const res = await api.createPreviewShareLink(this.projectId, {
        label: this.shareLabel.trim() || '外部免登录体验链接',
        expires_hours: 72,
      });
      this.shareLabel = '';
      const fullUrl = `${window.location.origin}${res.share_url}`;
      await this.copyText(fullUrl, '外部免登录预览链接');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '生成分享链接失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleDeleteShareLink(l: PreviewShareLink): Promise<void> {
    const ok = await appState.confirm({
      title: `撤销分享链接「${l.label || l.token}」？`,
      message: '撤销后外部人员将立即无法通过该链接访问预览页面。',
      confirmText: '确认撤销',
      tone: 'danger',
    });
    if (!ok) return;
    await api.deletePreviewShareLink(l.id);
    appState.showToast('已撤销外部预览链接', 'success');
    await this.loadAll();
  }

  private async handleLoadLogs(): Promise<void> {
    this.busy = true;
    try {
      const res = await api.getRuntimeLogs(this.projectId);
      this.runtimeLogs = res.logs;
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '拉取日志失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleDiagnose(createReq: boolean): Promise<void> {
    const logText = this.runtimeLogs.trim();
    if (!logText) {
      appState.showToast('请先拉取或粘贴线上报错日志', 'warning');
      return;
    }
    this.busy = true;
    try {
      const res = await api.diagnoseRuntimeError(this.projectId, {
        error_log: logText,
        create_requirement: createReq,
      });
      this.diagnosisText = res.diagnosis;
      if (createReq && res.requirement) {
        appState.showToast(`已自动创建修复需求 #${res.requirement.seq_number}`, 'success');
      }
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : 'AI 诊断失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private categoryLabel(cat: ProjectMemory['category']): string {
    switch (cat) {
      case 'design_system':
        return '设计规范';
      case 'business_rule':
        return '业务规则';
      case 'architecture':
        return '架构约定';
      default:
        return '历史决策';
    }
  }

  protected override render() {
    if (!this.projectId) return html``;
    const isDeployMode = this.mode === 'deploy';

    return html`
      <section class="card ops-card">
        <div class="ops-head">
          <div class="seg">
            ${!isDeployMode
              ? html`
                  <button
                    type="button"
                    class="${this.tab === 'style' ? 'active' : ''}"
                    @click=${() => (this.tab = 'style')}
                  >
                    ${mxIcon('sparkles', 13)} 产品风格与统一规范
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'memory' ? 'active' : ''}"
                    @click=${() => (this.tab = 'memory')}
                  >
                    ${mxIcon('layers', 13)} 项目记忆 (${this.memories.length})
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'share' ? 'active' : ''}"
                    @click=${() => (this.tab = 'share')}
                  >
                    ${mxIcon('external', 13)} 免登录外部预览 (${this.shareLinks.length})
                  </button>
                `
              : html`
                  <button
                    type="button"
                    class="${this.tab === 'domain' ? 'active' : ''}"
                    @click=${() => (this.tab = 'domain')}
                  >
                    ${mxIcon('globe', 13)} 域名与自动 HTTPS (${this.domains.length})
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'diagnose' ? 'active' : ''}"
                    @click=${() => (this.tab = 'diagnose')}
                  >
                    ${mxIcon('sparkles', 13)} 线上日志与 AI 诊断
                  </button>
                `}
          </div>
          ${!isDeployMode
            ? html`
                <a
                  class="btn btn-outline btn-sm"
                  href="/api/v1/projects/${encodeURIComponent(this.projectId)}/export.zip"
                  download
                >
                  一键导出源码 ZIP
                </a>
              `
            : null}
        </div>

        ${this.busy && this.tab === 'diagnose'
          ? html`
              <div style="margin-bottom:12px;">
                <mx-ai-process-bar
                  active
                  compact
                  title="AI 正在诊断线上运行报错日志"
                  .steps=${[
                    { label: '读取容器日志', status: 'done' },
                    { label: '定位根因与修复方案', status: 'active' },
                    { label: '生成诊断报告', status: 'pending' },
                  ]}
                  detail="正在分析错误堆栈并生成可落地的修复建议..."
                ></mx-ai-process-bar>
              </div>
            `
          : null}

        ${this.tab === 'style'
          ? html`<mx-project-style-panel .projectId=${this.projectId}></mx-project-style-panel>`
          : null}

        ${this.tab === 'memory'
          ? html`
              <div class="grid-form">
                <select
                  class="select"
                  .value=${this.memCategory}
                  @change=${(e: Event) => {
                    this.memCategory = (e.target as HTMLSelectElement).value as ProjectMemory['category'];
                  }}
                >
                  <option value="design_system">设计规范 / 品牌色</option>
                  <option value="business_rule">业务规则</option>
                  <option value="architecture">架构约定</option>
                  <option value="decision">历史决策</option>
                </select>
                <input
                  class="input"
                  placeholder="标题，例如：主色调与按钮风格"
                  .value=${this.memTitle}
                  @input=${(e: Event) => {
                    this.memTitle = (e.target as HTMLInputElement).value;
                  }}
                />
              </div>
              <textarea
                class="input"
                rows="2"
                placeholder="填写规范内容，AI 在后续每次需求澄清与编码时会自动遵守，防止风格与规则漂移"
                .value=${this.memContent}
                @input=${(e: Event) => {
                  this.memContent = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
              <div class="form-actions" style="margin: 10px 0 14px;">
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleAddMemory}>
                  沉淀为长期记忆
                </button>
              </div>
              ${this.memories.length === 0
                ? html`<div class="empty-box">暂无沉淀的项目记忆。添加品牌配色或核心业务规则后，AI 每次开发都会自动遵循。</div>`
                : html`
                    <div class="list">
                      ${this.memories.map(
                        (m) => html`
                          <div class="row">
                            <div>
                              <span class="badge st-ai">${this.categoryLabel(m.category)}</span>
                              <strong style="margin-left: 6px; font-size: 13.5px;">${m.title}</strong>
                              <div class="muted" style="font-size: 12.5px; margin-top: 4px; line-height: 1.5;">
                                ${m.content}
                              </div>
                            </div>
                            <button class="btn btn-ghost btn-sm" @click=${() => this.handleDeleteMemory(m)}>删除</button>
                          </div>
                        `
                      )}
                    </div>
                  `}
            `
          : null}

        ${this.tab === 'share'
          ? html`
              <div style="display:flex; gap:8px; margin-bottom:14px; flex-wrap:wrap;">
                <input
                  class="input"
                  style="flex:1; min-width:220px;"
                  placeholder="分享备注，例如：给客户演示的 V1 预览版"
                  .value=${this.shareLabel}
                  @input=${(e: Event) => {
                    this.shareLabel = (e.target as HTMLInputElement).value;
                  }}
                />
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleCreateShareLink}>
                  生成 72h 免登录链接并复制
                </button>
              </div>
              ${this.shareLinks.length === 0
                ? html`<div class="empty-box">暂无外部预览链接。生成后可直接发给客户或领导体验，无需登录 Matrix。</div>`
                : html`
                    <div class="list">
                      ${this.shareLinks.map((l) => {
                        const fullUrl = `${window.location.origin}/share/${l.token}`;
                        return html`
                          <div class="row">
                            <div>
                              <strong style="font-size:13.5px;">${l.label || '外部预览链接'}</strong>
                              <div class="mono" style="font-size:12px; color:var(--mx-accent); margin-top:2px;">
                                <a href="/share/${l.token}" target="_blank" rel="noopener">${fullUrl}</a>
                              </div>
                            </div>
                            <div style="display:flex; gap:6px;">
                              <button class="btn btn-outline btn-sm" @click=${() => this.copyText(fullUrl, '预览链接')}>
                                复制链接
                              </button>
                              <button class="btn btn-ghost btn-sm" @click=${() => this.handleDeleteShareLink(l)}>
                                撤销
                              </button>
                            </div>
                          </div>
                        `;
                      })}
                    </div>
                  `}
            `
          : null}

        ${this.tab === 'domain'
          ? html`
              <div style="display:flex; gap:8px; margin-bottom:12px; flex-wrap:wrap;">
                <input
                  class="input"
                  style="flex:1; min-width:220px;"
                  placeholder="输入子域名或自定义域名，例如 app.example.com"
                  .value=${this.domainHost}
                  @input=${(e: Event) => {
                    this.domainHost = (e.target as HTMLInputElement).value;
                  }}
                />
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleAddDomain}>
                  绑定并开启自动 HTTPS
                </button>
              </div>
              ${this.caddySnippet
                ? html`
                    <div style="display:flex; justify-content:space-between; align-items:center; margin-top:8px;">
                      <span class="muted" style="font-size:12px;">自动生成的反代与 HTTPS 配置（已配置 Caddy Admin API 时自动热生效）：</span>
                      <button class="btn btn-outline btn-sm" @click=${() => this.copyText(this.caddySnippet, '反代配置')}>
                        复制配置
                      </button>
                    </div>
                    <div class="mono-box">${this.caddySnippet}</div>
                  `
                : null}
              <div style="margin-top:12px;">
                ${this.domains.length === 0
                  ? html`<div class="empty-box">暂未绑定自定义域名。绑定后支持自动签发 HTTPS 证书并转发至当前应用容器。</div>`
                  : html`
                      <div class="list">
                        ${this.domains.map(
                          (d) => html`
                            <div class="row">
                              <div>
                                <strong class="mono" style="font-size:13px;">https://${d.hostname}</strong>
                                <span class="badge st-ok" style="margin-left:8px;">自动 HTTPS</span>
                                <div class="muted" style="font-size:12px; margin-top:3px;">
                                  转发上游：<span class="mono">${d.target_upstream}</span>
                                </div>
                              </div>
                              <button class="btn btn-ghost btn-sm" @click=${() => this.handleDeleteDomain(d)}>解绑</button>
                            </div>
                          `
                        )}
                      </div>
                    `}
              </div>
            `
          : null}

        ${this.tab === 'diagnose'
          ? html`
              <div style="display:flex; gap:8px; margin-bottom:10px; flex-wrap:wrap;">
                <button class="btn btn-outline btn-sm" ?disabled=${this.busy} @click=${this.handleLoadLogs}>
                  拉取线上容器日志
                </button>
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${() => this.handleDiagnose(false)}>
                  AI 一键诊断根因
                </button>
                <button class="btn btn-secondary btn-sm" ?disabled=${this.busy} @click=${() => this.handleDiagnose(true)}>
                  诊断并自动创建修复需求
                </button>
              </div>
              <textarea
                class="input mono"
                rows="4"
                placeholder="点击上方拉取线上实时日志，或直接粘贴业务报错信息..."
                .value=${this.runtimeLogs}
                @input=${(e: Event) => {
                  this.runtimeLogs = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
              ${this.diagnosisText ? html`<div class="diag-box">${this.diagnosisText}</div>` : null}
            `
          : null}
      </section>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-project-ops-panel': MxProjectOpsPanel;
  }
}
