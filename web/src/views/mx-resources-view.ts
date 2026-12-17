import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, ApiClientError, type ProjectDetail } from '../api/client';
import { appState } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon, type MxIconName } from '../components/mx-icons';

/**
 * 项目部署方式、运行环境、存储资源与环境变量管理视图（1:1 对齐 design/resources.html，不含 Vercel/Cloudflare）。
 */
@customElement('mx-resources-view')
export class MxResourcesView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;

  @state() private showResModal = false;
  @state() private resType: 'database' | 'object_storage' | 'cache' = 'database';
  @state() private resName = '';
  @state() private resEngine = 'postgres';
  @state() private resProvisionMode: 'platform' | 'external' = 'platform';
  @state() private resExternalUrl = '';

  @state() private envFilter = 'all';
  @state() private envKey = '';
  @state() private envValue = '';
  @state() private envSecret = true;
  @state() private revealedIds = new Set<string>();
  @state() private showBulkModal = false;
  @state() private bulkEnvText = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .deploy-grid {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 14px;
      }
      .select-card.disabled {
        opacity: 0.56;
        cursor: not-allowed;
      }
      .res-grid {
        display: grid;
        grid-template-columns: repeat(3, minmax(0, 1fr));
        gap: 14px;
      }
      .res-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        border: 1px solid var(--mx-line);
        background: var(--mx-surface);
      }
      .res-add-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        border: 1.5px dashed var(--mx-line-strong);
        background: transparent;
        display: flex;
        flex-direction: column;
        align-items: center;
        justify-content: center;
        gap: 8px;
        color: var(--mx-text-muted);
        cursor: pointer;
        min-height: 118px;
        transition: border-color 0.14s ease, color 0.14s ease, background 0.14s ease;
      }
      .res-add-card:hover {
        border-color: var(--mx-primary);
        color: var(--mx-primary);
        background: var(--mx-primary-soft);
      }
      .env-card {
        padding: 16px;
        border-radius: var(--mx-radius-md);
        border: 1px solid var(--mx-line);
        background: var(--mx-bg-subtle);
      }
      .modal-backdrop {
        position: fixed;
        inset: 0;
        z-index: 80;
        background: rgba(15, 23, 42, 0.45);
        backdrop-filter: blur(4px);
        display: flex;
        align-items: center;
        justify-content: center;
        padding: 16px;
      }
      .modal {
        width: 480px;
        max-width: 100%;
        background: var(--mx-surface);
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-xl);
        box-shadow: var(--mx-shadow-lg);
        padding: 24px;
      }
      @media (max-width: 1080px) {
        .deploy-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
        .res-grid {
          grid-template-columns: repeat(2, minmax(0, 1fr));
        }
      }
      @media (max-width: 640px) {
        .deploy-grid,
        .res-grid {
          grid-template-columns: 1fr;
        }
      }
    `,
  ];

  override updated(changed: Map<string, unknown>): void {
    if (changed.has('projectId') && this.projectId) {
      void this.load();
    }
  }

  private async load(): Promise<void> {
    try {
      this.detail = await api.getProject(this.projectId);
    } catch {
      appState.showToast('加载项目资源失败', 'danger');
    }
  }

  private async setDeployTarget(provider: 'deployer_bluegreen' | 'docker_local' | 'docker_ssh'): Promise<void> {
    try {
      await api.setDeployTarget(this.projectId, provider);
      appState.showToast('部署方式已更新', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '切换失败', 'danger');
    }
  }

  private async addResource(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.resName.trim()) return;
    const defaultEnvKey =
      this.resType === 'database' ? 'DATABASE_URL' : this.resType === 'cache' ? 'REDIS_URL' : 'S3_ENDPOINT';
    try {
      await api.addResource(this.projectId, {
        resource_type: this.resType,
        name: this.resName.trim(),
        engine: this.resEngine,
        provision_mode: this.resProvisionMode,
        env_inject_key: defaultEnvKey,
      });
      if (this.resProvisionMode === 'external' && this.resExternalUrl.trim()) {
        await api.upsertEnvVar(this.projectId, {
          key: defaultEnvKey,
          value: this.resExternalUrl.trim(),
          is_secret: true,
        });
      }
      this.resName = '';
      this.resExternalUrl = '';
      this.showResModal = false;
      appState.showToast('存储资源已添加', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '添加资源失败', 'danger');
    }
  }

  private async saveEnvVar(e: Event): Promise<void> {
    e.preventDefault();
    if (!this.envKey.trim()) return;
    try {
      await api.upsertEnvVar(this.projectId, {
        environment_id: this.envFilter === 'all' ? undefined : this.envFilter,
        key: this.envKey.trim(),
        value: this.envValue,
        is_secret: this.envSecret,
      });
      this.envKey = '';
      this.envValue = '';
      appState.showToast('环境变量已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存环境变量失败', 'danger');
    }
  }

  private async importBulkEnv(e: Event): Promise<void> {
    e.preventDefault();
    const lines = this.bulkEnvText
      .split('\n')
      .map((l) => l.trim())
      .filter((l) => l && !l.startsWith('#') && l.includes('='));
    if (lines.length === 0) return;
    let ok = 0;
    for (const line of lines) {
      const idx = line.indexOf('=');
      const k = line.slice(0, idx).trim();
      const v = line.slice(idx + 1).trim();
      if (!k) continue;
      try {
        await api.upsertEnvVar(this.projectId, {
          key: k,
          value: v,
          is_secret: /KEY|SECRET|TOKEN|PASS/i.test(k),
        });
        ok++;
      } catch {
        // continue importing remaining lines
      }
    }
    this.bulkEnvText = '';
    this.showBulkModal = false;
    appState.showToast(`已导入 ${ok} 条环境变量`, 'success');
    await this.load();
  }

  private toggleReveal(id: string): void {
    const next = new Set(this.revealedIds);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    this.revealedIds = next;
  }

  private resourceVisual(type: string): { tile: string; icon: MxIconName; label: string } {
    if (type === 'database') return { tile: 'tile-indigo', icon: 'database', label: '关系数据库' };
    if (type === 'cache') return { tile: 'tile-rose', icon: 'zap', label: '内存缓存' };
    return { tile: 'tile-sky', icon: 'hard-drive', label: '对象存储' };
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载资源配置...</div>`;
    const activeTarget = d.deploy_targets?.find((t) => t.is_active) ?? d.deploy_targets?.[0];
    const envs = d.environments ?? [];
    const envVars = (d.env_vars ?? []).filter(
      (ev) => this.envFilter === 'all' || ev.environment_id === this.envFilter
    );

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">资源与环境</h1>
          <p class="page-subtitle">配置项目部署方式、运行环境、数据库与存储依赖，以及加密环境变量</p>
        </div>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <h2>部署方式</h2>
          <span class="badge st-info">${activeTarget?.provider ?? 'deployer_bluegreen'}</span>
        </div>
        <div class="deploy-grid">
          ${(
            [
              {
                id: 'deployer_bluegreen' as const,
                tile: 'tile-emerald',
                icon: 'shield' as MxIconName,
                title: '蓝绿零停机守卫',
                desc: 'Blue/Green 槽位切换、健康探针校验与秒级自动回滚',
                disabled: false,
              },
              {
                id: 'docker_local' as const,
                tile: 'tile-sky',
                icon: 'box' as MxIconName,
                title: 'Docker 本地容器',
                desc: '单机 Docker Engine 直接构建镜像并运行托管容器',
                disabled: false,
              },
              {
                id: 'docker_ssh' as const,
                tile: 'tile-indigo',
                icon: 'server' as MxIconName,
                title: '远程服务器 SSH',
                desc: '通过加密 SSH 密钥将容器镜像发布至自有 Linux 主机',
                disabled: false,
              },
              {
                id: null,
                tile: 'tile-slate',
                icon: 'layers' as MxIconName,
                title: 'Kubernetes 集群',
                desc: '即将支持 · Helm/Deployment 声明式弹性编排',
                disabled: true,
              },
            ] as const
          ).map(
            (item) => html`
              <div
                class="select-card ${item.disabled ? 'disabled' : ''} ${item.id && activeTarget?.provider === item.id ? 'selected' : ''}"
                @click=${() => {
                  if (item.id && !item.disabled) void this.setDeployTarget(item.id);
                }}
              >
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div class="tile ${item.tile}">${mxIcon(item.icon, 16)}</div>
                  ${item.id && activeTarget?.provider === item.id
                    ? html`<span style="color:var(--mx-primary);">${mxIcon('check', 18)}</span>`
                    : item.disabled
                      ? html`<span class="badge st-muted">即将支持</span>`
                      : null}
                </div>
                <div style="font-weight:600;font-size:13.5px;margin-bottom:4px;">${item.title}</div>
                <div class="muted" style="font-size:12px;line-height:1.5;">${item.desc}</div>
              </div>
            `
          )}
        </div>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <h2>运行环境</h2>
          <span class="muted" style="font-size:12px;">共 ${envs.length} 个环境</span>
        </div>
        <div class="grid-2">
          ${envs.map(
            (env) => html`
              <div class="env-card">
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:6px;">
                  <div style="display:flex;align-items:center;gap:8px;">
                    <span style="font-weight:600;font-size:14px;">${env.name}</span>
                    <span class="badge st-muted">${env.kind}</span>
                  </div>
                  <span class="badge ${env.status === 'running' ? 'st-ok' : 'st-muted'}">
                    <span class="dot ${env.status === 'running' ? 'pulse' : ''}"></span>${env.status}
                  </span>
                </div>
                <div class="mono muted" style="font-size:12.5px;">${env.url || `:${env.port}`}</div>
                <div class="muted" style="font-size:12px;margin-top:8px;">
                  副本：${env.replicas || 1} · 规格：${env.cpu || '1 vCPU'} / ${env.memory_mb || 512}MB
                </div>
              </div>
            `
          )}
        </div>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <h2>存储与中间件依赖</h2>
          <span class="muted" style="font-size:12px;">AI 沙箱自动注入 Sidecar 连接串</span>
        </div>
        <div class="res-grid">
          ${(d.resources ?? []).map((r) => {
            const vis = this.resourceVisual(r.resource_type);
            return html`
              <div class="res-card">
                <div style="display:flex;align-items:center;justify-content:space-between;margin-bottom:10px;">
                  <div class="tile ${vis.tile}">${mxIcon(vis.icon, 16)}</div>
                  <span class="badge st-ok"><span class="dot"></span>${r.health || 'healthy'}</span>
                </div>
                <div style="font-weight:600;font-size:14px;">${r.name}</div>
                <div style="display:flex;align-items:center;gap:6px;margin-top:4px;flex-wrap:wrap;">
                  <span class="muted" style="font-size:12px;">${vis.label} · ${r.engine}</span>
                  <span class="badge ${r.provision_mode === 'external' ? 'badge-neutral' : 'badge-primary'}">
                    ${r.provision_mode === 'external' ? '外部接入' : '本平台资源'}
                  </span>
                </div>
                <div class="mono muted" style="font-size:11.5px;margin-top:8px;padding-top:8px;border-top:1px solid var(--mx-line-soft);">
                  ENV: ${r.env_inject_key || 'DATABASE_URL'}
                </div>
              </div>
            `;
          })}
          <button
            type="button"
            class="res-add-card"
            @click=${() => {
              this.showResModal = true;
            }}
          >
            ${mxIcon('plus', 20)}
            <span style="font-weight:600;font-size:13px;">添加存储资源</span>
            <span style="font-size:11.5px;">PostgreSQL / Redis / MinIO</span>
          </button>
        </div>
      </div>

      <div class="card card-pad">
        <div class="section-head">
          <h2>环境变量与运行期密钥</h2>
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <div class="seg">
              <button
                class="${this.envFilter === 'all' ? 'active' : ''}"
                @click=${() => {
                  this.envFilter = 'all';
                }}
              >
                全部
              </button>
              ${envs.map(
                (env) => html`
                  <button
                    class="${this.envFilter === env.id ? 'active' : ''}"
                    @click=${() => {
                      this.envFilter = env.id;
                    }}
                  >
                    ${env.name}
                  </button>
                `
              )}
            </div>
            <button
              class="btn btn-secondary btn-sm"
              @click=${() => {
                this.showBulkModal = true;
              }}
            >
              导入 .env
            </button>
          </div>
        </div>

        <form @submit=${this.saveEnvVar} style="display:flex;gap:8px;margin-bottom:16px;flex-wrap:wrap;align-items:center;">
          <input
            class="input mono"
            style="width:220px;"
            placeholder="KEY_NAME"
            .value=${this.envKey}
            @input=${(e: Event) => {
              this.envKey = (e.target as HTMLInputElement).value;
            }}
          />
          <input
            class="input mono"
            style="flex:1;min-width:200px;"
            type=${this.envSecret ? 'password' : 'text'}
            placeholder="变量值"
            .value=${this.envValue}
            @input=${(e: Event) => {
              this.envValue = (e.target as HTMLInputElement).value;
            }}
          />
          <label style="display:flex;align-items:center;gap:5px;font-size:12.5px;cursor:pointer;">
            <input
              type="checkbox"
              .checked=${this.envSecret}
              @change=${(e: Event) => {
                this.envSecret = (e.target as HTMLInputElement).checked;
              }}
            />
            加密存储
          </label>
          <button class="btn btn-primary btn-sm">${mxIcon('plus', 14)} 保存变量</button>
        </form>

        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>变量名</th>
                <th>类型</th>
                <th>值</th>
                <th style="text-align:right;">显示</th>
              </tr>
            </thead>
            <tbody>
              ${envVars.length === 0
                ? html`<tr><td colspan="4" class="muted" style="text-align:center;padding:24px;">暂无环境变量</td></tr>`
                : envVars.map((ev) => {
                    const shown = !ev.is_secret || this.revealedIds.has(ev.id);
                    return html`
                      <tr>
                        <td class="mono" style="font-weight:600;">${ev.key}</td>
                        <td>
                          <span class="badge ${ev.is_secret ? 'st-warn' : 'st-muted'}">
                            ${ev.is_secret ? '密文' : '明文'}
                          </span>
                        </td>
                        <td class="mono muted">${shown ? ev.value : '••••••••••••••••'}</td>
                        <td style="text-align:right;">
                          ${ev.is_secret
                            ? html`
                                <button class="btn btn-ghost btn-sm" @click=${() => this.toggleReveal(ev.id)}>
                                  ${mxIcon('eye', 14)}
                                </button>
                              `
                            : '—'}
                        </td>
                      </tr>
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>

      ${this.showResModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showResModal = false;
              }}
            >
              <form class="modal" @submit=${this.addResource}>
                <h2 style="margin:0 0 16px;font-size:16px;">添加存储或中间件资源</h2>
                <div class="field">
                  <label class="field-label">资源类型</label>
                  <select
                    class="select"
                    .value=${this.resType}
                    @change=${(e: Event) => {
                      const v = (e.target as HTMLSelectElement).value as 'database' | 'object_storage' | 'cache';
                      this.resType = v;
                      this.resEngine = v === 'database' ? 'postgres' : v === 'cache' ? 'redis' : 'minio';
                    }}
                  >
                    <option value="database">关系数据库</option>
                    <option value="object_storage">对象存储</option>
                    <option value="cache">内存缓存</option>
                  </select>
                </div>
                <div class="field">
                  <label class="field-label">资源名称 *</label>
                  <input
                    class="input"
                    required
                    placeholder="例如：main-postgres"
                    .value=${this.resName}
                    @input=${(e: Event) => {
                      this.resName = (e.target as HTMLInputElement).value;
                    }}
                  />
                </div>
                <div class="field">
                  <label class="field-label">引擎</label>
                  <select
                    class="select"
                    .value=${this.resEngine}
                    @change=${(e: Event) => {
                      this.resEngine = (e.target as HTMLSelectElement).value;
                    }}
                  >
                    <option value="postgres">PostgreSQL 17</option>
                    <option value="redis">Redis 7</option>
                    <option value="minio">MinIO / S3</option>
                  </select>
                </div>
                <div class="field">
                  <label class="field-label">资源来源</label>
                  <div class="seg">
                    <button
                      type="button"
                      class="${this.resProvisionMode === 'platform' ? 'active' : ''}"
                      @click=${() => {
                        this.resProvisionMode = 'platform';
                      }}
                    >
                      使用本平台资源
                    </button>
                    <button
                      type="button"
                      class="${this.resProvisionMode === 'external' ? 'active' : ''}"
                      @click=${() => {
                        this.resProvisionMode = 'external';
                      }}
                    >
                      接入外部实例
                    </button>
                  </div>
                </div>
                ${this.resProvisionMode === 'external'
                  ? html`
                      <div class="field">
                        <label class="field-label">外部连接地址（AES-256-GCM 加密）</label>
                        <input
                          class="input mono"
                          type="password"
                          placeholder="postgres://user:pass@host:5432/db"
                          .value=${this.resExternalUrl}
                          @input=${(e: Event) => {
                            this.resExternalUrl = (e.target as HTMLInputElement).value;
                          }}
                        />
                      </div>
                    `
                  : null}
                <div style="display:flex;justify-content:flex-end;gap:8px;margin-top:12px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showResModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary">确认添加</button>
                </div>
              </form>
            </div>
          `
        : null}

      ${this.showBulkModal
        ? html`
            <div
              class="modal-backdrop"
              @click=${(e: Event) => {
                if (e.target === e.currentTarget) this.showBulkModal = false;
              }}
            >
              <form class="modal" @submit=${this.importBulkEnv}>
                <h2 style="margin:0 0 12px;font-size:16px;">批量导入 .env</h2>
                <div class="field">
                  <label class="field-label">粘贴 KEY=VALUE（每行一条）</label>
                  <textarea
                    class="textarea mono"
                    style="min-height:150px;"
                    placeholder="API_BASE_URL=https://api.example.com&#10;JWT_SECRET=..."
                    .value=${this.bulkEnvText}
                    @input=${(e: Event) => {
                      this.bulkEnvText = (e.target as HTMLTextAreaElement).value;
                    }}
                  ></textarea>
                </div>
                <div style="display:flex;justify-content:flex-end;gap:8px;">
                  <button
                    type="button"
                    class="btn btn-secondary"
                    @click=${() => {
                      this.showBulkModal = false;
                    }}
                  >
                    取消
                  </button>
                  <button class="btn btn-primary">开始导入</button>
                </div>
              </form>
            </div>
          `
        : null}
    `;
  }
}
