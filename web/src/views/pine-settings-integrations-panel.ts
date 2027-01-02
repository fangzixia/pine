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
import { pineIcon } from '../components/pine-icons';
import '../components/pine-empty-state';
import '../components/ui';

/**
 * 组织级设置扩展面板（对齐 Studio Light/Dark 设计系统）：
 * 支持全引擎共享的 MCP 外部工具连接、外部异步通知渠道与组织操作审计日志。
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
  @state() private showMCPModal = false;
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

  private emitMCPChanged(): void {
    this.dispatchEvent(
      new CustomEvent<number>('mcp-count-change', {
        detail: this.mcpServers.length,
        bubbles: true,
        composed: true,
      })
    );
    this.dispatchEvent(new CustomEvent('secrets-change', { bubbles: true, composed: true }));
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
        this.mcpServers = (await api.listMCPServers().catch(() => [] as MCPServer[])) ?? [];
        this.dispatchEvent(
          new CustomEvent<number>('mcp-count-change', {
            detail: this.mcpServers.length,
            bubbles: true,
            composed: true,
          })
        );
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

  private openAddMCPModal(): void {
    this.mcpName = '';
    this.mcpTransport = 'streamable_http';
    this.mcpURL = '';
    this.mcpCommand = '';
    this.mcpArgs = '';
    this.mcpAuth = '';
    this.showMCPModal = true;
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
    if (!this.mcpName.trim()) {
      appState.showToast('请填写连接名称', 'warning');
      return;
    }
    if (this.mcpTransport === 'stdio' && !this.mcpCommand.trim()) {
      appState.showToast('请填写可执行命令', 'warning');
      return;
    }
    if (this.mcpTransport !== 'stdio' && !this.mcpURL.trim()) {
      appState.showToast('请填写服务地址（Endpoint URL）', 'warning');
      return;
    }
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
      this.showMCPModal = false;
      appState.showToast('已添加 MCP 外部连接（凭据已加密入库）', 'success');
      await this.loadData();
      this.emitMCPChanged();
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
        <div class="section-head">
          <div class="row-gap">
            <h2>MCP 外部工具</h2>
            <span class="badge st-ai">全引擎共享</span>
          </div>
          ${canOrgManage
            ? html`
                <button type="button" class="btn btn-primary btn-sm" @click=${this.openAddMCPModal}>
                  ${pineIcon('plus', 13)} 添加外部连接
                </button>
              `
            : null}
        </div>
        ${!canOrgManage
          ? html`
              <pine-alert tone="warning" compact style="margin-bottom:12px;">
                当前角色缺少 <code class="mono">org:manage</code> 权限，仅可查看已接入的 MCP 外部连接。
              </pine-alert>
            `
          : null}
        <div>
          ${this.mcpServers.length === 0
            ? html`
                <pine-empty-state compact icon="globe" title="暂未接入外部 MCP 服务">
                  ${canOrgManage
                    ? html`
                        <button
                          slot="action"
                          type="button"
                          class="btn btn-primary btn-sm"
                          @click=${this.openAddMCPModal}
                        >
                          ${pineIcon('plus', 13)} 添加外部连接
                        </button>
                      `
                    : null}
                </pine-empty-state>
              `
            : this.mcpServers.map(
                (srv) => html`
                  <div class="item-row">
                    <div>
                      <strong>${srv.name}</strong>
                      <span class="badge st-info" style="margin-left:6px;">${srv.transport}</span>
                      <span class="badge st-ai tnum" style="margin-left:4px;">${srv.cached_tools?.length ?? 0} 工具</span>
                      <span class="badge st-ok tnum" style="margin-left:4px;">${srv.cached_resources?.length ?? 0} 资源</span>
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
                        测试并同步
                      </button>
                      <button
                        class="btn btn-ghost btn-sm"
                        ?disabled=${this.busy || !canOrgManage}
                        @click=${async () => {
                          if (!appState.can('org:manage')) return;
                          const ok = await appState.confirm({
                            title: `删除外部连接「${srv.name}」？`,
                            message: '删除后全部系统引擎将不再挂载该 MCP 外部工具或数据源。',
                            confirmText: '确认删除',
                            tone: 'danger',
                          });
                          if (!ok) return;
                          try {
                            await api.deleteMCPServer(srv.id);
                            appState.showToast('已删除外部连接', 'success');
                            await this.loadData();
                            this.emitMCPChanged();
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

      <pine-modal
        ?open=${this.showMCPModal}
        heading="添加 MCP 外部连接"
        size="md"
        @close=${() => {
          this.showMCPModal = false;
        }}
      >
        <div class="stack-md">
          <pine-form-field label="连接名称" required flush>
            <input
              class="input"
              placeholder="例如：Figma 设计稿"
              .value=${this.mcpName}
              @input=${(e: Event) => {
                this.mcpName = (e.target as HTMLInputElement).value;
              }}
            />
          </pine-form-field>

          <pine-form-field label="传输协议" flush>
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
          </pine-form-field>

          ${this.mcpTransport === 'stdio' && canMCPStdio
            ? html`
                <pine-form-field label="可执行命令" required flush>
                  <input
                    class="input mono"
                    placeholder="例如：npx"
                    .value=${this.mcpCommand}
                    @input=${(e: Event) => {
                      this.mcpCommand = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>
                <pine-form-field label="命令参数" flush>
                  <input
                    class="input mono"
                    placeholder="空格分隔参数"
                    .value=${this.mcpArgs}
                    @input=${(e: Event) => {
                      this.mcpArgs = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>
              `
            : html`
                <pine-form-field label="服务地址（Endpoint URL）" required flush>
                  <input
                    class="input mono"
                    placeholder="https://..."
                    .value=${this.mcpURL}
                    @input=${(e: Event) => {
                      this.mcpURL = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>
                <pine-form-field label="认证令牌（可选）" flush>
                  <input
                    class="input mono"
                    type="password"
                    placeholder="Bearer ..."
                    .value=${this.mcpAuth}
                    @input=${(e: Event) => {
                      this.mcpAuth = (e.target as HTMLInputElement).value;
                    }}
                  />
                </pine-form-field>
              `}
        </div>

        <button
          slot="footer"
          type="button"
          class="btn btn-outline"
          @click=${() => {
            this.showMCPModal = false;
          }}
        >
          取消
        </button>
        <button
          slot="footer"
          type="button"
          class="btn btn-primary"
          ?disabled=${this.busy || !canOrgManage}
          @click=${this.handleCreateMCP}
        >
          ${this.busy ? '保存中...' : '添加连接'}
        </button>
      </pine-modal>
    `;
  }
}

declare global {
  interface HTMLElementTagNameMap {
    'pine-settings-integrations-panel': PineSettingsIntegrationsPanel;
  }
}
