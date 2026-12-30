import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  api,
  ApiClientError,
  type AuditLogItem,
  type MCPServer,
  type NotificationChannel,
} from '../api/client';
import { appState } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import '../components/pine-empty-state';
import '../components/ui/pine-alert';

/**
 * 组织级设置扩展面板（对齐 Studio Light/Dark 设计系统）：
 * 支持外部通知渠道、组织操作审计日志、以及基于官方 MCP SDK 的外部数据源连接。
 */
@customElement('pine-settings-integrations-panel')
export class PineSettingsIntegrationsPanel extends LitElement {
  /** 当前展示的子模块：notifications | audit | mcp */
  @property({ type: String }) mode: 'notifications' | 'audit' | 'mcp' = 'notifications';

  @state() private channels: NotificationChannel[] = [];
  @state() private chType: NotificationChannel['channel_type'] = 'feishu';
  @state() private chName = '';
  @state() private chWebhook = '';

  @state() private auditLogs: AuditLogItem[] = [];

  @state() private mcpServers: MCPServer[] = [];
  @state() private mcpName = '';
  @state() private mcpTransport: 'streamable_http' | 'sse' | 'stdio' = 'streamable_http';
  @state() private mcpURL = '';
  @state() private mcpCommand = '';
  @state() private mcpArgs = '';
  @state() private mcpAuth = '';
  @state() private busy = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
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
        border: 1px solid var(--pine-border);
        border-radius: 10px;
        background: var(--pine-surface-subtle);
        margin-bottom: 8px;
        font-size: 13px;
      }
      .sub {
        font-size: 12px;
        color: var(--pine-text-muted);
        margin-top: 2px;
      }
      .empty-box {
        padding: 24px 16px;
        text-align: center;
        border: 1px dashed var(--pine-border-strong, var(--pine-border));
        border-radius: 10px;
        color: var(--pine-text-muted);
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
      } else if (this.mode === 'audit') {
        const canAudit = appState.can('audit:read');
        this.auditLogs = canAudit
          ? await api.listAuditLogs().catch(() => [] as AuditLogItem[])
          : ([] as AuditLogItem[]);
      } else if (this.mode === 'mcp') {
        this.mcpServers = await api.listMCPServers().catch(() => []);
      }
    } catch {
      // 忽略权限差异导致的静默失败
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
    } finally {
      await this.loadData();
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
              ? html`<pine-empty-state compact icon="bell" title="暂未配置外部通知渠道"></pine-empty-state>`
              : this.channels.map(
                  (ch) => html`
                    <div class="item-row">
                      <div>
                        <span class="badge st-info">${ch.channel_type}</span>
                        <strong style="margin-left:6px;">${ch.name}</strong>
                        ${ch.last_delivery_status
                          ? html`<span
                              class="badge ${ch.last_delivery_status === 'succeeded' ? 'st-ok' : 'st-err'}"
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
                          ? html`<div class="sub" style="color: var(--pine-danger);">${ch.last_delivery_error}</div>`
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
                            try {
                              await api.deleteNotificationChannel(ch.id);
                              appState.showToast('已删除通知渠道', 'success');
                              await this.loadData();
                            } catch (e) {
                              appState.showToast(e instanceof ApiClientError ? e.message : '删除通知渠道失败', 'danger');
                            }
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

    if (this.mode === 'audit') {
      return html`
        <div class="card section-card">
          <h3 style="margin:0 0 12px;">操作审计日志</h3>
          ${!canAudit
            ? html`<pine-alert tone="warning" compact>当前角色缺少 <code class="mono">audit:read</code> 权限，无法查看组织操作审计日志。</pine-alert>`
            : this.auditLogs.length === 0
            ? html`<pine-empty-state compact icon="file-text" title="暂无操作审计记录"></pine-empty-state>`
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
              <pine-alert tone="warning" compact style="margin-bottom:12px;">
                当前角色缺少 <code class="mono">org:manage</code> 权限，仅可查看已接入的 MCP 外部连接。
              </pine-alert>
            `}
        <div style="margin-top:14px;">
          ${this.mcpServers.length === 0
            ? html`<pine-empty-state compact icon="zap" title="暂未接入外部 MCP 服务"></pine-empty-state>`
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
                          try {
                            await api.deleteMCPServer(srv.id);
                            appState.showToast('已删除外部连接', 'success');
                            await this.loadData();
                          } catch (e) {
                            appState.showToast(e instanceof ApiClientError ? e.message : '删除外部连接失败', 'danger');
                          }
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
    'pine-settings-integrations-panel': PineSettingsIntegrationsPanel;
  }
}
