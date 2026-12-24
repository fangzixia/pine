import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AuditLogItem,
  type MCPServer,
  type NotificationChannel,
  type OrgInvitation,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import '../components/mx-empty-state';

/**
 * 组织级设置扩展面板（对齐 Studio Light/Dark 设计系统）：
 * 支持外部通知渠道、团队邀请与审计日志、以及基于官方 MCP SDK 的外部数据源连接。
 */
@customElement('mx-settings-integrations-panel')
export class MxSettingsIntegrationsPanel extends LitElement {
  /** 当前展示的子模块：notifications | governance | mcp */
  @property({ type: String }) mode: 'notifications' | 'governance' | 'mcp' = 'notifications';

  @state() private channels: NotificationChannel[] = [];
  @state() private chType: NotificationChannel['channel_type'] = 'feishu';
  @state() private chName = '';
  @state() private chWebhook = '';

  @state() private invitations: OrgInvitation[] = [];
  @state() private auditLogs: AuditLogItem[] = [];
  @state() private inviteEmail = '';
  @state() private inviteRole: 'admin' | 'member' = 'member';
  @state() private acceptCode = '';

  @state() private mcpServers: MCPServer[] = [];
  @state() private mcpName = '';
  @state() private mcpTransport: 'streamable_http' | 'sse' | 'stdio' = 'streamable_http';
  @state() private mcpURL = '';
  @state() private mcpCommand = '';
  @state() private mcpArgs = '';
  @state() private mcpAuth = '';
  @state() private busy = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .section-card {
        padding: 20px;
        margin-bottom: 16px;
      }
      .grid {
        display: grid;
        grid-template-columns: repeat(auto-fit, minmax(210px, 1fr));
        gap: 10px;
        margin-bottom: 12px;
      }
      .item-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 11px 14px;
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        background: var(--mx-bg-subtle);
        margin-bottom: 8px;
        font-size: 13px;
      }
      .sub {
        font-size: 12px;
        color: var(--mx-text-muted);
        margin-top: 2px;
      }
      .empty-box {
        padding: 24px 16px;
        text-align: center;
        border: 1px dashed var(--mx-border-strong, var(--mx-border));
        border-radius: 10px;
        color: var(--mx-text-muted);
        font-size: 12.5px;
      }
    `,
  ];

  override connectedCallback(): void {
    super.connectedCallback();
    void this.loadData();
  }

  protected override updated(changed: Map<string, unknown>): void {
    if (changed.has('mode')) {
      void this.loadData();
    }
  }

  private async loadData(): Promise<void> {
    try {
      if (this.mode === 'notifications') {
        this.channels = await api.listNotificationChannels().catch(() => []);
      } else if (this.mode === 'governance') {
        const canInvite = appState.can('member:invite');
        const canAudit = appState.can('audit:read');
        const [invs, logs] = await Promise.all([
          canInvite ? api.listOrgInvitations().catch(() => [] as OrgInvitation[]) : Promise.resolve([] as OrgInvitation[]),
          canAudit ? api.listAuditLogs().catch(() => [] as AuditLogItem[]) : Promise.resolve([] as AuditLogItem[]),
        ]);
        this.invitations = invs;
        this.auditLogs = logs;
      } else if (this.mode === 'mcp') {
        this.mcpServers = await api.listMCPServers().catch(() => []);
      }
    } catch {
      // 忽略权限差异导致的静默失败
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

  private async handleCreateChannel(): Promise<void> {
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权管理通知渠道', 'warning');
      return;
    }
    if (!this.chName.trim() || !this.chWebhook.trim()) return;
    this.busy = true;
    try {
      await api.createNotificationChannel({
        channel_type: this.chType,
        name: this.chName.trim(),
        webhook_url: this.chWebhook.trim(),
      });
      this.chName = '';
      this.chWebhook = '';
      appState.showToast('已添加外部通知渠道', 'success');
      await this.loadData();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '添加失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleTestChannel(id: string): Promise<void> {
    try {
      await api.testNotificationChannel(id);
      appState.showToast('测试通知已发送成功', 'success');
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '发送测试失败', 'danger');
    }
  }

  private async handleInvite(): Promise<void> {
    if (!appState.can('member:invite')) {
      appState.showToast('当前角色无权邀请成员', 'warning');
      return;
    }
    if (this.inviteRole === 'admin' && !appState.can('member:manage')) {
      appState.showToast('只有所有者可以邀请管理员，管理员仅可邀请业务成员', 'warning');
      this.inviteRole = 'member';
      return;
    }
    if (!this.inviteEmail.trim()) return;
    this.busy = true;
    try {
      const inv = await api.createOrgInvitation({ email: this.inviteEmail.trim(), role: this.inviteRole });
      this.inviteEmail = '';
      await this.copyText(inv.invite_code, `邀请码 ${inv.invite_code}`);
      await this.loadData();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '邀请失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleAcceptInvite(): Promise<void> {
    if (!this.acceptCode.trim()) return;
    this.busy = true;
    try {
      await api.acceptOrgInvitation(this.acceptCode.trim());
      this.acceptCode = '';
      appState.showToast('已成功加入组织，可在账号中心切换当前组织', 'success');
      await this.loadData();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '接受邀请失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleCreateMCP(): Promise<void> {
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权管理 MCP 外部连接', 'warning');
      return;
    }
    if (this.mcpTransport === 'stdio' && !appState.can('mcp:stdio')) {
      appState.showToast('当前角色无权配置 stdio 本地命令模式 MCP', 'warning');
      return;
    }
    if (!this.mcpName.trim()) return;
    if (this.mcpTransport === 'stdio' && !this.mcpCommand.trim()) return;
    if (this.mcpTransport !== 'stdio' && !this.mcpURL.trim()) return;
    this.busy = true;
    try {
      const parsedArgs = this.mcpArgs
        .split(/\s+/)
        .map((s) => s.trim())
        .filter(Boolean);
      await api.createMCPServer({
        name: this.mcpName.trim(),
        transport: this.mcpTransport,
        endpoint_url: this.mcpTransport === 'stdio' ? '' : this.mcpURL.trim(),
        command: this.mcpTransport === 'stdio' ? this.mcpCommand.trim() : '',
        args: this.mcpTransport === 'stdio' ? parsedArgs : [],
        auth_header: this.mcpAuth.trim(),
      });
      this.mcpName = '';
      this.mcpURL = '';
      this.mcpCommand = '';
      this.mcpArgs = '';
      this.mcpAuth = '';
      appState.showToast('已添加外部数据源（敏感凭据已加密入库）', 'success');
      await this.loadData();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '添加 MCP 服务失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  private async handleDiscoverMCP(id: string): Promise<void> {
    if (!appState.can('org:manage')) {
      appState.showToast('当前角色无权探测 MCP 外部连接', 'warning');
      return;
    }
    this.busy = true;
    try {
      const res = await api.discoverMCPServer(id);
      const resCount = res.resources?.length ?? 0;
      appState.showToast(`握手成功：已发现 ${res.tools.length} 个工具与 ${resCount} 个资源`, 'success');
      await this.loadData();
    } catch (e) {
      appState.showToast(e instanceof ApiClientError ? e.message : '探测 MCP 失败', 'danger');
    } finally {
      this.busy = false;
    }
  }

  protected override render() {
    const canOrgManage = appState.can('org:manage');
    const canInvite = appState.can('member:invite');
    const canMemberManage = appState.can('member:manage');
    const canAudit = appState.can('audit:read');
    const canMCPStdio = appState.can('mcp:stdio');
    if (this.mode === 'notifications') {
      return html`
        <div class="card section-card">
          <h3 style="margin:0 0 14px;">外部异步通知渠道</h3>
          ${canOrgManage
            ? html`
                <div class="grid">
                  <select
                    class="select"
                    .value=${this.chType}
                    @change=${(e: Event) => {
                      this.chType = (e.target as HTMLSelectElement).value as NotificationChannel['channel_type'];
                    }}
                  >
                    <option value="feishu">飞书机器人</option>
                    <option value="dingtalk">钉钉机器人</option>
                    <option value="wecom">企业微信机器人</option>
                    <option value="slack">Slack Webhook</option>
                    <option value="webhook">自定义 Webhook</option>
                  </select>
                  <input
                    class="input"
                    placeholder="渠道名称，例如：产品研发群"
                    .value=${this.chName}
                    @input=${(e: Event) => {
                      this.chName = (e.target as HTMLInputElement).value;
                    }}
                  />
                  <input
                    class="input"
                    placeholder="Webhook URL"
                    .value=${this.chWebhook}
                    @input=${(e: Event) => {
                      this.chWebhook = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleCreateChannel}>
                  添加通知渠道
                </button>
              `
            : html`
                <div class="sub" style="margin-bottom:12px;">
                  当前角色缺少 <code>org:manage</code> 权限，仅可查看通知渠道。
                </div>
              `}
          <div style="margin-top:14px;">
            ${this.channels.length === 0
              ? html`<mx-empty-state compact icon="bell" title="暂未配置外部通知渠道"></mx-empty-state>`
              : this.channels.map(
                  (ch) => html`
                    <div class="item-row">
                      <div>
                        <span class="badge st-info">${ch.channel_type}</span>
                        <strong style="margin-left:6px;">${ch.name}</strong>
                        ${ch.last_delivery_status
                          ? html`<span
                              class="badge ${ch.last_delivery_status === 'succeeded' ? 'st-ok' : 'st-danger'}"
                              style="margin-left:6px;"
                              title=${ch.last_delivery_error || ''}
                            >
                              最近推送：${ch.last_delivery_status === 'succeeded' ? '成功' : '失败'}${ch.last_delivery_at
                                ? ` · ${ch.last_delivery_at}`
                                : ''}
                            </span>`
                          : html`<span class="badge st-muted" style="margin-left:6px;">尚未推送</span>`}
                        <div class="sub mono">${ch.webhook_url}</div>
                        ${ch.last_delivery_status === 'failed' && ch.last_delivery_error
                          ? html`<div class="sub" style="color: var(--mx-danger);">${ch.last_delivery_error}</div>`
                          : null}
                      </div>
                      <div style="display:flex; gap:6px;">
                        <button
                          class="btn btn-outline btn-sm"
                          ?disabled=${!canOrgManage || this.busy}
                          @click=${() => this.handleTestChannel(ch.id)}
                        >
                          测试推送
                        </button>
                        <button
                          class="btn btn-ghost btn-sm"
                          ?disabled=${!canOrgManage || this.busy}
                          @click=${async () => {
                            if (!appState.can('org:manage')) return;
                            const ok = await appState.confirm({
                              title: `删除通知渠道「${ch.name}」？`,
                              message: '删除后该 Webhook 将不再接收构建、验收与发布通知。',
                              confirmText: '确认删除',
                              tone: 'danger',
                            });
                            if (!ok) return;
                            await api.deleteNotificationChannel(ch.id);
                            await this.loadData();
                          }}
                        >
                          删除
                        </button>
                      </div>
                    </div>
                  `
                )}
          </div>
        </div>
      `;
    }

    if (this.mode === 'governance') {
      return html`
        <div class="card section-card">
          <h3 style="margin:0 0 14px;">成员邀请</h3>
          ${canInvite
            ? html`
                <div class="grid">
                  <input
                    class="input"
                    placeholder="受邀成员邮箱"
                    .value=${this.inviteEmail}
                    @input=${(e: Event) => {
                      this.inviteEmail = (e.target as HTMLInputElement).value;
                    }}
                  />
                  <select
                    class="select"
                    .value=${this.inviteRole}
                    @change=${(e: Event) => {
                      this.inviteRole = (e.target as HTMLSelectElement).value as 'admin' | 'member';
                    }}
                  >
                    <option value="member">业务成员</option>
                    ${canMemberManage
                      ? html`<option value="admin">管理员</option>`
                      : null}
                  </select>
                  <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleInvite}>
                    生成邀请码并复制
                  </button>
                </div>
              `
            : html`
                <div class="sub" style="margin-bottom:12px;">
                  当前角色缺少 <code>member:invite</code> 权限，无法创建或查看组织邀请。${canMemberManage
                    ? ''
                    : '邀请管理员需所有者权限（member:manage）。'}
                </div>
              `}
          <div style="display:flex; gap:8px; margin-bottom:14px;">
            <input
              class="input"
              placeholder="输入他人分享的邀请码加入组织..."
              .value=${this.acceptCode}
              @input=${(e: Event) => {
                this.acceptCode = (e.target as HTMLInputElement).value;
              }}
            />
            <button class="btn btn-outline btn-sm" ?disabled=${this.busy} @click=${this.handleAcceptInvite}>
              接受邀请
            </button>
          </div>
          ${!canInvite
            ? null
            : this.invitations.length === 0
            ? html`<mx-empty-state compact icon="layers" title="暂无待处理的成员邀请"></mx-empty-state>`
            : this.invitations.map(
                (inv) => html`
                  <div class="item-row">
                    <div>
                      <strong>${inv.email}</strong>
                      <span class="badge st-info" style="margin-left:6px;">${inv.role}</span>
                      <span class="badge ${inv.status === 'pending' ? 'st-warn' : 'st-ok'}" style="margin-left:4px;">
                        ${inv.status}
                      </span>
                      <div class="sub mono">邀请码：${inv.invite_code}</div>
                    </div>
                    <div style="display:flex; gap:6px;">
                      ${inv.status === 'pending'
                        ? html`
                            <button
                              class="btn btn-outline btn-sm"
                              @click=${() => this.copyText(inv.invite_code, '邀请码')}
                            >
                              复制邀请码
                            </button>
                            <button
                              class="btn btn-outline btn-sm"
                              @click=${() =>
                                this.copyText(
                                  `${window.location.origin}/?invite=${encodeURIComponent(inv.invite_code)}`,
                                  '邀请链接'
                                )}
                            >
                              复制邀请链接
                            </button>
                            <button
                              class="btn btn-ghost btn-sm"
                              @click=${async () => {
                                const ok = await appState.confirm({
                                  title: `撤销给 ${inv.email} 的邀请？`,
                                  message: '撤销后该邀请码将立即失效。',
                                  confirmText: '确认撤销',
                                  tone: 'danger',
                                });
                                if (!ok) return;
                                await api.revokeOrgInvitation(inv.id);
                                await this.loadData();
                              }}
                            >
                              撤销
                            </button>
                          `
                        : null}
                    </div>
                  </div>
                `
              )}
        </div>

        <div class="card section-card">
          <h3 style="margin:0 0 12px;">操作审计日志</h3>
          ${!canAudit
            ? html`<div class="empty-box">当前角色缺少 audit:read 权限，无法查看组织操作审计日志。</div>`
            : this.auditLogs.length === 0
            ? html`<mx-empty-state compact icon="layers" title="暂无操作审计记录"></mx-empty-state>`
            : this.auditLogs.slice(0, 20).map(
                (log) => html`
                  <div class="item-row">
                    <div>
                      <span class="badge st-muted">${log.action}</span>
                      <strong style="margin-left:6px;">${log.summary}</strong>
                      <div class="sub">${log.actor_email} · ${log.created_at}</div>
                    </div>
                  </div>
                `
              )}
        </div>
      `;
    }

    return html`
      <div class="card section-card">
        <h3 style="margin:0 0 14px;">外部工具与数据源连接（MCP）</h3>
        ${canOrgManage
          ? html`
              <div class="grid">
                <input
                  class="input"
                  placeholder="连接名称，例如：Figma 设计稿"
                  .value=${this.mcpName}
                  @input=${(e: Event) => {
                    this.mcpName = (e.target as HTMLInputElement).value;
                  }}
                />
                <select
                  class="select"
                  .value=${this.mcpTransport}
                  @change=${(e: Event) => {
                    this.mcpTransport = (e.target as HTMLSelectElement).value as 'streamable_http' | 'sse' | 'stdio';
                  }}
                >
                  <option value="streamable_http">远程连接 · 标准 HTTP</option>
                  <option value="sse">远程连接 · 旧版 SSE</option>
                  ${canMCPStdio ? html`<option value="stdio">本地命令 · Stdio</option>` : null}
                </select>
                ${this.mcpTransport === 'stdio' && canMCPStdio
                  ? html`
                      <input
                        class="input mono"
                        placeholder="可执行命令，例如：npx"
                        .value=${this.mcpCommand}
                        @input=${(e: Event) => {
                          this.mcpCommand = (e.target as HTMLInputElement).value;
                        }}
                      />
                      <input
                        class="input mono"
                        placeholder="命令参数"
                        .value=${this.mcpArgs}
                        @input=${(e: Event) => {
                          this.mcpArgs = (e.target as HTMLInputElement).value;
                        }}
                      />
                    `
                  : html`
                      <input
                        class="input"
                        placeholder="服务地址（Endpoint URL）"
                        .value=${this.mcpURL}
                        @input=${(e: Event) => {
                          this.mcpURL = (e.target as HTMLInputElement).value;
                        }}
                      />
                      <input
                        class="input"
                        type="password"
                        placeholder="认证令牌（可选）"
                        .value=${this.mcpAuth}
                        @input=${(e: Event) => {
                          this.mcpAuth = (e.target as HTMLInputElement).value;
                        }}
                      />
                    `}
              </div>
              <button class="btn btn-primary btn-sm" ?disabled=${this.busy} @click=${this.handleCreateMCP}>
                添加外部连接
              </button>
            `
          : html`
              <div class="sub" style="margin-bottom:12px;">
                当前角色缺少 <code>org:manage</code> 权限，仅可查看已接入的 MCP 外部连接。
              </div>
            `}
        <div style="margin-top:14px;">
          ${this.mcpServers.length === 0
            ? html`<mx-empty-state compact icon="zap" title="暂未接入外部 MCP 服务"></mx-empty-state>`
            : this.mcpServers.map(
                (srv) => html`
                  <div class="item-row">
                    <div>
                      <strong>${srv.name}</strong>
                      <span class="badge st-info" style="margin-left:6px;">${srv.transport}</span>
                      <span class="badge st-ai" style="margin-left:4px;">${srv.cached_tools?.length ?? 0} 工具</span>
                      <span class="badge st-ok" style="margin-left:4px;">${srv.cached_resources?.length ?? 0} 资源</span>
                      ${srv.has_secret ? html`<span class="badge st-muted" style="margin-left:4px;">凭证已加密</span>` : null}
                      <div class="sub mono">
                        ${srv.transport === 'stdio'
                          ? `${srv.command ?? ''} ${(srv.args ?? []).join(' ')}`
                          : srv.endpoint_url ?? ''}
                      </div>
                    </div>
                    <div style="display:flex; gap:6px;">
                      <button
                        class="btn btn-outline btn-sm"
                        ?disabled=${this.busy || !canOrgManage}
                        @click=${() => this.handleDiscoverMCP(srv.id)}
                      >
                        测试并同步能力
                      </button>
                      <button
                        class="btn btn-ghost btn-sm"
                        ?disabled=${this.busy || !canOrgManage}
                        @click=${async () => {
                          if (!appState.can('org:manage')) return;
                          const ok = await appState.confirm({
                            title: `删除外部连接「${srv.name}」？`,
                            message: '删除后 AI 将无法再调用该 MCP 外部工具或数据源。',
                            confirmText: '确认删除',
                            tone: 'danger',
                          });
                          if (!ok) return;
                          await api.deleteMCPServer(srv.id);
                          await this.loadData();
                        }}
                      >
                        删除
                      </button>
                    </div>
                  </div>
                `
              )}
        </div>
      </div>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'mx-settings-integrations-panel': MxSettingsIntegrationsPanel;
  }
}
