import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type DomainDNSInstructions,
  type PreviewShareLink,
  type ProjectDeployScript,
  type ProjectDomain,
} from '../api/client';
import { appState, formatRelativeTime } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import { pineIcon } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/ui/pine-markdown';
import './pine-project-style-panel';

/**
 * 项目级托管与资产面板（对齐 Studio Light/Dark 设计系统）：
 * - overview 模式：项目约束与参考规范、免登录外部分享链接；
 * - deploy 模式：自定义域名与自动 HTTPS、线上容器日志与 AI 一键诊断修复。
 */
@customElement('pine-project-ops-panel')
export class PineProjectOpsPanel extends LitElement {
  /** 当前项目 ID */
  @property({ type: String }) projectId = '';
  /** 展示场景：overview（项目概览资产）| deploy（部署运维托管） */
  @property({ type: String }) mode: 'overview' | 'deploy' = 'overview';

  @state() private tab: 'style' | 'share' | 'script' | 'domain' | 'diagnose' = 'style';
  @state() private domains: ProjectDomain[] = [];
  @state() private shareLinks: PreviewShareLink[] = [];
  @state() private deployScript: ProjectDeployScript | null = null;
  @state() private deployScriptProvider: 'docker_local' | 'docker_ssh' = 'docker_local';
  @state() private scriptDraft = '';
  @state() private scriptNotesDraft = '';
  @state() private editingScript = false;

  @state() private domainHost = '';
  @state() private caddySnippet = '';
  @state() private dnsInstructions: DomainDNSInstructions | null = null;
  @state() private verifyingDomainId = '';

  @state() private shareLabel = '';
  @state() private runtimeLogs = '';
  @state() private diagnosisText = '';
  @state() private busy = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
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
        border: 1px solid var(--pine-border);
        border-radius: 10px;
        background: var(--pine-surface-subtle);
      }
      .empty-box {
        padding: 28px 16px;
        text-align: center;
        border: 1px dashed var(--pine-border-strong, var(--pine-border));
        border-radius: 10px;
        color: var(--pine-text-muted);
        font-size: 13px;
      }
      .mono-box {
        font-family: var(--pine-font-mono);
        font-size: 12px;
        background: var(--pine-terminal-bg);
        color: var(--pine-terminal-text);
        border: 1px solid var(--pine-terminal-border);
        padding: 12px 14px;
        border-radius: 10px;
        white-space: pre-wrap;
        max-height: 240px;
        overflow: auto;
        margin-top: 8px;
      }
      .diag-box {
        padding: 16px 18px;
        border-radius: var(--pine-radius-md, 10px);
        background: var(--pine-surface);
        border: 1px solid var(--pine-border);
        margin-top: 12px;
        color: var(--pine-text);
      }
      .diag-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 8px;
        margin-bottom: 12px;
        padding-bottom: 10px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }
      .diag-title {
        display: inline-flex;
        align-items: center;
        gap: 6px;
        font-size: 13px;
        font-weight: 600;
        color: var(--pine-text);
      }
    `,
  ];

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('mode')) {
      this.tab = this.mode === 'deploy' ? 'script' : 'style';
    }
    if (changed.has('projectId') && this.projectId) {
      void this.loadAll();
    }
  }

  private loadSeq = 0;

  private async loadAll(): Promise<void> {
    const targetProjectId = this.projectId;
    if (!targetProjectId) return;
    const seq = ++this.loadSeq;
    try {
      const [doms, links, dsRes] = await Promise.all([
        api.listProjectDomains(targetProjectId),
        api.listPreviewShareLinks(targetProjectId),
        api.getProjectDeployScript(targetProjectId).catch(() => null),
      ]);
      if (!this.isConnected || seq !== this.loadSeq || this.projectId !== targetProjectId) return;
      this.domains = doms;
      this.shareLinks = links;
      if (dsRes) {
        this.deployScriptProvider = dsRes.provider;
        this.deployScript = dsRes.script;
        if (!this.editingScript) {
          this.scriptDraft = dsRes.script?.script ?? '';
          this.scriptNotesDraft = dsRes.script?.notes ?? '';
        }
      }
    } catch {
      // 忽略静默刷新失败
    }
  }

  /** 保存人工编辑的项目部署脚本。 */
  private async handleSaveDeployScript(): Promise<void> {
    if (!appState.can('project:manage')) {
      appState.showToast('当前角色无权修改项目部署脚本', 'warning');
      return;
    }
    if (!this.scriptDraft.trim()) {
      appState.showToast('部署脚本不能为空', 'warning');
      return;
    }
    this.busy = true;
    try {
      const saved = await api.saveProjectDeployScript(this.projectId, {
        script: this.scriptDraft,
        notes: this.scriptNotesDraft.trim(),
      });
      this.deployScript = saved;
      this.scriptDraft = saved.script;
      this.scriptNotesDraft = saved.notes;
      this.editingScript = false;
      appState.showToast('已保存项目部署脚本', 'success');
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '保存部署脚本失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  /** 清空已保存的项目部署脚本，下次部署重新由 AI 探索生成。 */
  private async handleResetDeployScript(): Promise<void> {
    if (!appState.can('project:manage')) {
      appState.showToast('当前角色无权重置项目部署脚本', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: '重置项目部署脚本？',
      message: '清空后，下次上线发布将由 AI 重新探索环境并生成新的部署脚本。',
      confirmText: '确认重置',
      tone: 'danger',
    });
    if (!ok) return;
    this.busy = true;
    try {
      await api.deleteProjectDeployScript(this.projectId);
      this.deployScript = null;
      this.scriptDraft = '';
      this.scriptNotesDraft = '';
      this.editingScript = false;
      appState.showToast('已清空项目部署脚本', 'success');
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '重置部署脚本失败', 'danger');
    } finally {
      this.busy = false;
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

  private async handleAddDomain(): Promise<void> {
    if (!appState.can('project:manage')) {
      appState.showToast('当前角色无权管理项目域名', 'warning');
      return;
    }
    if (!this.domainHost.trim()) return;
    this.busy = true;
    try {
      const res = await api.createProjectDomain(this.projectId, {
        hostname: this.domainHost.trim(),
        tls_mode: 'auto_https',
      });
      this.domainHost = '';
      this.caddySnippet = res.caddy_snippet;
      this.dnsInstructions = res.dns_instructions ?? null;
      appState.showToast('域名已登记，请按指引添加 DNS TXT 记录后点击「验证归属」激活 HTTPS', 'info');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '绑定域名失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleVerifyDomain(d: ProjectDomain): Promise<void> {
    if (!appState.can('project:manage')) {
      appState.showToast('当前角色无权验证项目域名', 'warning');
      return;
    }
    this.verifyingDomainId = d.id;
    try {
      const res = await api.verifyProjectDomain(this.projectId, d.id);
      this.caddySnippet = res.caddy_snippet;
      appState.showToast(
        res.caddy_synced
          ? `域名 ${d.hostname} 验证通过，自动 HTTPS 路由已生效`
          : `域名 ${d.hostname} 归属验证已通过（未配置边缘网关自动同步，可复制下方反代配置）`,
        'success'
      );
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '域名验证失败，请确认 DNS TXT 已生效', 'danger');
    } finally {
      this.verifyingDomainId = '';
    }
  }

  private async handleDeleteDomain(d: ProjectDomain): Promise<void> {
    if (!appState.can('project:manage')) {
      appState.showToast('当前角色无权解绑项目域名', 'warning');
      return;
    }
    const ok = await appState.confirm({
      title: `解绑域名「${d.hostname}」？`,
      message: '解绑后该域名将不再指向本项目线上环境。',
      confirmText: '确认解绑',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await api.deleteProjectDomain(this.projectId, d.id);
      appState.showToast('已解绑域名', 'success');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '解绑域名失败', 'danger');
    }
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
    try {
      await api.deletePreviewShareLink(l.id);
      appState.showToast('已撤销外部预览链接', 'success');
      await this.loadAll();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '撤销分享链接失败', 'danger');
    }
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
                    ${pineIcon('sparkles', 13)} 项目约束与参考
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'share' ? 'active' : ''}"
                    @click=${() => (this.tab = 'share')}
                  >
                    ${pineIcon('external', 13)} 免登录外部预览 (${this.shareLinks.length})
                  </button>
                `
              : html`
                  <button
                    type="button"
                    class="${this.tab === 'script' ? 'active' : ''}"
                    @click=${() => (this.tab = 'script')}
                  >
                    ${pineIcon('terminal', 13)} 部署脚本 ${this.deployScript ? '· 已沉淀' : ''}
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'domain' ? 'active' : ''}"
                    @click=${() => (this.tab = 'domain')}
                  >
                    ${pineIcon('globe', 13)} 域名与自动 HTTPS (${this.domains.length})
                  </button>
                  <button
                    type="button"
                    class="${this.tab === 'diagnose' ? 'active' : ''}"
                    @click=${() => (this.tab = 'diagnose')}
                  >
                    ${pineIcon('sparkles', 13)} 线上日志与 AI 诊断
                  </button>
                `}
          </div>
        </div>

        ${this.busy && this.tab === 'diagnose'
          ? html`
              <div class="muted" style="display:flex;align-items:center;gap:8px;font-size:12.5px;margin-bottom:12px;">
                <span class="dot pulse" style="background:var(--pine-ai);"></span>
                <span>AI 正在诊断线上运行报错日志...</span>
              </div>
            `
          : null}

        ${this.tab === 'script'
          ? html`
              ${!this.deployScript && !this.editingScript
                ? html`
                    <pine-empty-state
                      compact
                      icon="terminal"
                      title="暂无已沉淀的部署脚本"
                      actionLabel=${appState.can('project:manage') ? '手动编写脚本' : ''}
                      @action=${() => {
                        this.editingScript = true;
                      }}
                    ></pine-empty-state>
                  `
                : html`
                    <div style="display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:10px;">
                      <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                        <span class="badge st-neutral mono">${this.deployScriptProvider}</span>
                        ${this.deployScript
                          ? html`
                              <span class="badge ${this.deployScript.updated_by === 'user' ? 'st-info' : 'st-ok'}">
                                ${this.deployScript.updated_by === 'user' ? '人工维护' : 'AI 沉淀'}
                              </span>
                              ${this.deployScript.last_version_tag
                                ? html`<span class="muted mono" style="font-size:12px;">最近验证：${this.deployScript.last_version_tag}</span>`
                                : null}
                              ${this.deployScript.last_verified_at
                                ? html`<span class="muted" style="font-size:12px;">${formatRelativeTime(this.deployScript.last_verified_at)}</span>`
                                : null}
                            `
                          : null}
                      </div>
                      <div style="display:flex;gap:6px;flex-wrap:wrap;">
                        ${this.deployScript && !this.editingScript
                          ? html`
                              <button
                                type="button"
                                class="btn btn-outline btn-sm"
                                @click=${() => void this.copyText(this.deployScript?.script ?? '', '部署脚本')}
                              >
                                复制脚本
                              </button>
                              ${appState.can('project:manage')
                                ? html`
                                    <button
                                      type="button"
                                      class="btn btn-outline btn-sm"
                                      @click=${() => {
                                        this.scriptDraft = this.deployScript?.script ?? '';
                                        this.scriptNotesDraft = this.deployScript?.notes ?? '';
                                        this.editingScript = true;
                                      }}
                                    >
                                      编辑
                                    </button>
                                    <button
                                      type="button"
                                      class="btn btn-ghost btn-sm"
                                      ?disabled=${this.busy}
                                      @click=${() => void this.handleResetDeployScript()}
                                    >
                                      重置
                                    </button>
                                  `
                                : null}
                            `
                          : html`
                              <button
                                type="button"
                                class="btn btn-outline btn-sm"
                                ?disabled=${this.busy}
                                @click=${() => {
                                  this.editingScript = false;
                                  this.scriptDraft = this.deployScript?.script ?? '';
                                  this.scriptNotesDraft = this.deployScript?.notes ?? '';
                                }}
                              >
                                取消
                              </button>
                              <button
                                type="button"
                                class="btn btn-primary btn-sm"
                                ?disabled=${this.busy}
                                @click=${() => void this.handleSaveDeployScript()}
                              >
                                ${this.busy ? '保存中...' : '保存脚本'}
                              </button>
                            `}
                      </div>
                    </div>

                    ${this.editingScript
                      ? html`
                          <div style="display:flex;flex-direction:column;gap:10px;">
                            <textarea
                              class="textarea mono"
                              rows="12"
                              placeholder="#!/bin/sh&#10;set -eu"
                              .value=${this.scriptDraft}
                              @input=${(e: Event) => {
                                this.scriptDraft = (e.target as HTMLTextAreaElement).value;
                              }}
                            ></textarea>
                            <textarea
                              class="textarea"
                              rows="2"
                              placeholder="部署注意事项（可选）"
                              .value=${this.scriptNotesDraft}
                              @input=${(e: Event) => {
                                this.scriptNotesDraft = (e.target as HTMLTextAreaElement).value;
                              }}
                            ></textarea>
                          </div>
                        `
                      : html`
                          ${this.deployScript?.notes
                            ? html`<div class="muted" style="font-size:12.5px;margin-bottom:8px;white-space:pre-wrap;">${this.deployScript.notes}</div>`
                            : null}
                          <div class="mono-box" style="max-height:360px;">${this.deployScript?.script ?? ''}</div>
                        `}
                  `}
            `
          : null}

        ${this.tab === 'style'
          ? html`<pine-project-style-panel .projectId=${this.projectId}></pine-project-style-panel>`
          : null}

        ${this.tab === 'share'
          ? html`
              ${appState.can('project:write')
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
                  `
                : null}
              ${this.shareLinks.length === 0
                ? html`<pine-empty-state compact icon="external" title="暂无外部预览链接"></pine-empty-state>`
                : html`
                    <div class="list">
                      ${this.shareLinks.map((l) => {
                        const fullUrl = `${window.location.origin}/share/${l.token}`;
                        return html`
                          <div class="row">
                            <div>
                              <strong style="font-size:13.5px;">${l.label || '外部预览链接'}</strong>
                              <div class="mono" style="font-size:12px; color:var(--pine-primary); margin-top:2px;">
                                <a href="/share/${l.token}" target="_blank" rel="noopener">${fullUrl}</a>
                              </div>
                            </div>
                            <div style="display:flex; gap:6px;">
                              <button class="btn btn-outline btn-sm" @click=${() => this.copyText(fullUrl, '预览链接')}>
                                复制链接
                              </button>
                              ${appState.can('project:write')
                                ? html`
                                    <button class="btn btn-ghost btn-sm" @click=${() => this.handleDeleteShareLink(l)}>
                                      撤销
                                    </button>
                                  `
                                : null}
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
              ${appState.can('project:manage')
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
                        登记自定义域名
                      </button>
                    </div>
                  `
                : null}
              ${this.dnsInstructions
                ? html`
                    <div class="mono-box" style="margin-bottom:12px;">
                      <div>TXT 记录名：${this.dnsInstructions.verify_txt_name}</div>
                      <div>TXT 记录值：${this.dnsInstructions.verify_txt_value}</div>
                      <div>CNAME 指向：${this.dnsInstructions.cname_name} -> ${this.dnsInstructions.cname_target}</div>
                    </div>
                  `
                : null}
              ${this.caddySnippet
                ? html`
                    <div style="display:flex; justify-content:space-between; align-items:center; margin-top:8px;">
                      <span class="muted" style="font-size:12px;">反代与 HTTPS 配置：</span>
                      <button class="btn btn-outline btn-sm" @click=${() => this.copyText(this.caddySnippet, '反代配置')}>
                        复制配置
                      </button>
                    </div>
                    <div class="mono-box">${this.caddySnippet}</div>
                  `
                : null}
              <div style="margin-top:12px;">
                ${this.domains.length === 0
                  ? html`<pine-empty-state compact icon="globe" title="暂未绑定自定义域名"></pine-empty-state>`
                  : html`
                      <div class="list">
                        ${this.domains.map((d) => {
                          const isActive = d.status === 'active';
                          const isPending = d.status === 'pending_dns';
                          const txtName = `_pine-verify.${d.hostname}`;
                          const canManage = appState.can('project:manage');
                          return html`
                            <div class="row" style="align-items:flex-start;">
                              <div style="min-width:0;flex:1;">
                                <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                                  <strong class="mono" style="font-size:13px;">https://${d.hostname}</strong>
                                  <span class="badge ${isActive ? 'st-ok' : isPending ? 'st-warn' : 'st-err'}">
                                    ${isActive ? '自动 HTTPS 已生效' : isPending ? '待 DNS 验证' : d.status}
                                  </span>
                                </div>
                                <div class="muted" style="font-size:12px; margin-top:3px;">
                                  转发上游：<span class="mono">${d.target_upstream}</span>
                                </div>
                                ${!isActive && d.verification_token
                                  ? html`
                                      <div class="muted" style="font-size:11.5px; margin-top:4px; word-break:break-all;">
                                        TXT：<span class="mono">${txtName}</span> =
                                        <span class="mono">${d.verification_token}</span>
                                      </div>
                                    `
                                  : null}
                              </div>
                              ${canManage
                                ? html`
                                    <div style="display:flex;gap:6px;flex-shrink:0;">
                                      ${!isActive
                                        ? html`
                                            <button
                                              class="btn btn-primary btn-sm"
                                              ?disabled=${this.verifyingDomainId === d.id}
                                              @click=${() => void this.handleVerifyDomain(d)}
                                            >
                                              ${this.verifyingDomainId === d.id ? '验证中...' : '验证归属'}
                                            </button>
                                          `
                                        : null}
                                      <button class="btn btn-ghost btn-sm" @click=${() => this.handleDeleteDomain(d)}>
                                        解绑
                                      </button>
                                    </div>
                                  `
                                : null}
                            </div>
                          `;
                        })}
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
                class="textarea mono"
                rows="4"
                placeholder="粘贴业务报错信息..."
                .value=${this.runtimeLogs}
                @input=${(e: Event) => {
                  this.runtimeLogs = (e.target as HTMLTextAreaElement).value;
                }}
              ></textarea>
              ${this.diagnosisText
                ? html`
                    <div class="diag-box">
                      <div class="diag-head">
                        <span class="diag-title">${pineIcon('sparkles', 14)} AI 诊断结论</span>
                        <button
                          type="button"
                          class="btn btn-outline btn-sm"
                          @click=${() => void this.copyText(this.diagnosisText, 'AI 诊断结论')}
                        >
                          复制内容
                        </button>
                      </div>
                      <pine-markdown .content=${this.diagnosisText}></pine-markdown>
                    </div>
                  `
                : null}
            `
          : null}
      </section>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-project-ops-panel': PineProjectOpsPanel;
  }
}
