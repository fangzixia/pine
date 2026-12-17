import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import { api, ApiClientError, type ProjectDetail } from '../api/client';
import { appState, formatRelativeTime, requirementStatusMeta } from '../state/app-state';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from '../components/mx-icons';

/**
 * 项目代码仓库、构建测试命令、Dockerfile 预览与 AI 编码规范配置视图（1:1 对齐 design/repository.html）。
 */
@customElement('mx-repository-view')
export class MxRepositoryView extends LitElement {
  @property({ type: String }) projectId = '';
  @state() private detail: ProjectDetail | null = null;
  @state() private repoUrl = '';
  @state() private defaultBranch = 'main';
  @state() private branchPrefix = 'feat/';
  @state() private installCmd = '';
  @state() private buildCmd = '';
  @state() private testCmd = '';
  @state() private startCmd = '';
  @state() private runtimeImage = '';
  @state() private appPort = 8080;
  @state() private healthPath = '/api/health';
  @state() private codingGuidelines = '';
  @state() private dirty = false;
  @state() private saving = false;
  @state() private testing = false;

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .repo-strip {
        display: grid;
        grid-template-columns: repeat(4, minmax(0, 1fr));
        gap: 12px;
        margin-top: 16px;
        padding-top: 16px;
        border-top: 1px solid var(--mx-line);
      }
      .cmd-input-wrap {
        display: flex;
        align-items: center;
        border: 1px solid var(--mx-line);
        border-radius: var(--mx-radius-md);
        background: var(--mx-surface);
        overflow: hidden;
      }
      .cmd-input-wrap:focus-within {
        border-color: var(--mx-primary);
        box-shadow: 0 0 0 3px var(--mx-primary-soft);
      }
      .cmd-prefix {
        padding: 0 10px;
        font-family: var(--mx-font-mono);
        font-size: 12.5px;
        font-weight: 600;
        color: var(--mx-text-subtle);
        background: var(--mx-bg-subtle);
        border-right: 1px solid var(--mx-line);
        height: 36px;
        display: inline-flex;
        align-items: center;
      }
      .cmd-input-wrap input {
        flex: 1;
        border: none;
        outline: none;
        background: transparent;
        padding: 0 11px;
        height: 36px;
        font-family: var(--mx-font-mono);
        font-size: 12.5px;
        color: var(--mx-text);
      }
      @media (max-width: 900px) {
        .repo-strip {
          grid-template-columns: repeat(2, minmax(0, 1fr));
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
      const d = await api.getProject(this.projectId);
      this.detail = d;
      const p = d.project;
      this.repoUrl = p.repo_url;
      this.defaultBranch = p.default_branch || 'main';
      this.branchPrefix = p.branch_prefix || 'feat/';
      this.installCmd = p.install_cmd || '';
      this.buildCmd = p.build_cmd || '';
      this.testCmd = p.test_cmd || '';
      this.startCmd = p.start_cmd || '';
      this.runtimeImage = p.runtime_image || 'golang:1.27';
      this.appPort = p.app_port || 8080;
      this.healthPath = p.health_path || '/api/health';
      this.codingGuidelines = p.coding_guidelines || '';
      this.dirty = false;
    } catch {
      appState.showToast('加载仓库信息失败', 'danger');
    }
  }

  private async testConnection(): Promise<void> {
    this.testing = true;
    try {
      const res = await api.testRepo(this.repoUrl);
      appState.showToast(
        res.message ?? (res.connected ? '仓库连通性验证成功' : '仓库连接失败'),
        res.connected ? 'success' : 'warning'
      );
    } catch {
      appState.showToast('测试仓库连接失败', 'danger');
    } finally {
      this.testing = false;
    }
  }

  private async save(): Promise<void> {
    this.saving = true;
    try {
      await api.updateProject(this.projectId, {
        repo_url: this.repoUrl,
        default_branch: this.defaultBranch,
        branch_prefix: this.branchPrefix,
        install_cmd: this.installCmd,
        build_cmd: this.buildCmd,
        test_cmd: this.testCmd,
        start_cmd: this.startCmd,
        runtime_image: this.runtimeImage,
        app_port: Number(this.appPort) || 8080,
        health_path: this.healthPath,
        coding_guidelines: this.codingGuidelines,
      });
      this.dirty = false;
      appState.showToast('仓库与构建配置已保存', 'success');
      await this.load();
    } catch (err) {
      appState.showToast(err instanceof ApiClientError ? err.message : '保存失败', 'danger');
    } finally {
      this.saving = false;
    }
  }

  private dockerfilePreview(): string {
    const img = this.runtimeImage || 'golang:1.27-alpine';
    const install = this.installCmd || 'go mod download';
    const build = this.buildCmd || 'go build -o /app/server ./cmd/server';
    const start = this.startCmd || '/app/server';
    return [
      `FROM ${img} AS builder`,
      `WORKDIR /workspace`,
      `COPY . .`,
      `RUN ${install}`,
      `RUN ${build}`,
      ``,
      `EXPOSE ${this.appPort || 8080}`,
      `HEALTHCHECK CMD wget -qO- http://127.0.0.1:${this.appPort || 8080}${this.healthPath || '/api/health'} || exit 1`,
      `CMD ["sh", "-c", "${start}"]`,
    ].join('\n');
  }

  override render() {
    const d = this.detail;
    if (!d) return html`<div class="card card-pad muted">正在加载代码仓库...</div>`;
    const p = d.project;

    return html`
      <div class="page-header">
        <div>
          <h1 class="page-title">代码仓库与构建</h1>
          <p class="page-subtitle">管理 Git 远程连接、构建与测试门禁命令、容器运行配置及 AI 编码准则</p>
        </div>
        <button class="btn btn-secondary" ?disabled=${this.testing} @click=${this.testConnection}>
          ${mxIcon('git', 15)} ${this.testing ? '探测中...' : '测试仓库连接'}
        </button>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <div style="display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap;">
          <div style="display:flex;align-items:center;gap:12px;min-width:0;flex:1;">
            <div class="tile tile-slate">${mxIcon('git', 18)}</div>
            <div style="min-width:0;flex:1;">
              <div style="display:flex;align-items:center;gap:8px;">
                <span style="font-weight:600;font-size:15px;">${p.repo_provider || 'Git'} 远程仓库</span>
                <span class="badge st-ok"><span class="dot"></span>已绑定</span>
              </div>
              <input
                class="input mono"
                style="margin-top:6px;max-width:540px;"
                .value=${this.repoUrl}
                @input=${(e: Event) => {
                  this.repoUrl = (e.target as HTMLInputElement).value;
                  this.dirty = true;
                }}
              />
            </div>
          </div>
        </div>

        <div class="repo-strip">
          <div>
            <div class="muted" style="font-size:11.5px;margin-bottom:4px;">默认分支</div>
            <input
              class="input mono"
              style="height:32px;"
              .value=${this.defaultBranch}
              @input=${(e: Event) => {
                this.defaultBranch = (e.target as HTMLInputElement).value;
                this.dirty = true;
              }}
            />
          </div>
          <div>
            <div class="muted" style="font-size:11.5px;margin-bottom:4px;">AI 特性分支前缀</div>
            <input
              class="input mono"
              style="height:32px;"
              .value=${this.branchPrefix}
              @input=${(e: Event) => {
                this.branchPrefix = (e.target as HTMLInputElement).value;
                this.dirty = true;
              }}
            />
          </div>
          <div>
            <div class="muted" style="font-size:11.5px;margin-bottom:4px;">认证方式</div>
            <div class="mono" style="font-size:13px;font-weight:600;padding-top:6px;">
              ${p.repo_auth_type || 'HTTPS Token'}
            </div>
          </div>
          <div>
            <div class="muted" style="font-size:11.5px;margin-bottom:4px;">最近同步</div>
            <div style="font-size:13px;font-weight:500;padding-top:6px;">
              ${p.last_synced_at ? formatRelativeTime(p.last_synced_at) : formatRelativeTime(p.updated_at)}
            </div>
          </div>
        </div>
      </div>

      <div class="card card-pad" style="margin-bottom:20px;">
        <div class="section-head">
          <h2>构建与门禁命令</h2>
          <span class="muted" style="font-size:12px;">AI 在隔离沙箱中按此流水线验证每次变更</span>
        </div>
        <div class="grid-2">
          <div class="field">
            <label class="field-label">安装依赖</label>
            <div class="cmd-input-wrap">
              <span class="cmd-prefix">$</span>
              <input
                placeholder="npm ci / go mod download"
                .value=${this.installCmd}
                @input=${(e: Event) => {
                  this.installCmd = (e.target as HTMLInputElement).value;
                  this.dirty = true;
                }}
              />
            </div>
          </div>
          <div class="field">
            <label class="field-label">构建命令</label>
            <div class="cmd-input-wrap">
              <span class="cmd-prefix">$</span>
              <input
                placeholder="npm run build / go build ./..."
                .value=${this.buildCmd}
                @input=${(e: Event) => {
                  this.buildCmd = (e.target as HTMLInputElement).value;
                  this.dirty = true;
                }}
              />
            </div>
          </div>
          <div class="field">
            <label class="field-label">自动化测试门禁</label>
            <div class="cmd-input-wrap">
              <span class="cmd-prefix">$</span>
              <input
                placeholder="go test -race ./... / npm test"
                .value=${this.testCmd}
                @input=${(e: Event) => {
                  this.testCmd = (e.target as HTMLInputElement).value;
                  this.dirty = true;
                }}
              />
            </div>
          </div>
          <div class="field">
            <label class="field-label">启动命令</label>
            <div class="cmd-input-wrap">
              <span class="cmd-prefix">$</span>
              <input
                placeholder="./bin/server"
                .value=${this.startCmd}
                @input=${(e: Event) => {
                  this.startCmd = (e.target as HTMLInputElement).value;
                  this.dirty = true;
                }}
              />
            </div>
          </div>
        </div>

        <div class="grid-3" style="margin-top:6px;">
          <div class="field" style="margin-bottom:0;">
            <label class="field-label">运行时基础镜像</label>
            <input
              class="input mono"
              .value=${this.runtimeImage}
              @input=${(e: Event) => {
                this.runtimeImage = (e.target as HTMLInputElement).value;
                this.dirty = true;
              }}
            />
          </div>
          <div class="field" style="margin-bottom:0;">
            <label class="field-label">服务监听端口</label>
            <input
              class="input mono tnum"
              type="number"
              .value=${String(this.appPort)}
              @input=${(e: Event) => {
                this.appPort = Number((e.target as HTMLInputElement).value);
                this.dirty = true;
              }}
            />
          </div>
          <div class="field" style="margin-bottom:0;">
            <label class="field-label">健康检查路径</label>
            <input
              class="input mono"
              .value=${this.healthPath}
              @input=${(e: Event) => {
                this.healthPath = (e.target as HTMLInputElement).value;
                this.dirty = true;
              }}
            />
          </div>
        </div>
      </div>

      <div class="grid-2" style="margin-bottom:20px;">
        <div class="card card-pad">
          <div class="section-head">
            <h2>Dockerfile 预览</h2>
            <span class="badge st-muted">自动生成</span>
          </div>
          <pre class="code-block" style="margin:0;min-height:190px;">${this.dockerfilePreview()}</pre>
        </div>

        <div class="card card-pad">
          <div class="section-head">
            <h2>AI 编码规范（AGENTS.md）</h2>
            <span class="badge st-ai">注入每次对话</span>
          </div>
          <textarea
            class="textarea mono"
            style="min-height:190px;"
            placeholder="例如：严格使用 TypeScript strict 模式，接口字段统一 snake_case，所有函数编写中文注释..."
            .value=${this.codingGuidelines}
            @input=${(e: Event) => {
              this.codingGuidelines = (e.target as HTMLTextAreaElement).value;
              this.dirty = true;
            }}
          ></textarea>
        </div>
      </div>

      <div class="card" style="margin-bottom:64px;">
        <div class="card-header">
          <span style="font-weight:600;">活跃 AI 特性分支</span>
          <span class="muted" style="font-size:12px;">共 ${(d.requirements ?? []).length} 条</span>
        </div>
        <div class="table-wrap">
          <table class="mx-table">
            <thead>
              <tr>
                <th>分支名称</th>
                <th>关联需求</th>
                <th>状态</th>
              </tr>
            </thead>
            <tbody>
              ${(d.requirements ?? []).length === 0
                ? html`<tr><td colspan="3" class="muted" style="text-align:center;padding:24px;">暂无活跃分支</td></tr>`
                : (d.requirements ?? []).map((r) => {
                    const meta = requirementStatusMeta(r.status);
                    return html`
                      <tr
                        style="cursor:pointer;"
                        @click=${() => appState.navigate(`/projects/${this.projectId}/requirements/${r.id}`)}
                      >
                        <td class="mono">${r.branch_name}</td>
                        <td>#${r.seq_number} ${r.title}</td>
                        <td>
                          <span class="badge ${meta.tone === 'success' ? 'st-ok' : meta.tone === 'ai' ? 'st-ai' : 'st-info'}">
                            ${meta.label}
                          </span>
                        </td>
                      </tr>
                    `;
                  })}
            </tbody>
          </table>
        </div>
      </div>

      ${this.dirty
        ? html`
            <div class="sticky-save-bar">
              <span>检测到仓库与构建配置有未保存更改</span>
              <div style="display:flex;gap:8px;">
                <button class="btn btn-ghost btn-sm" @click=${this.load}>放弃</button>
                <button class="btn btn-primary btn-sm" ?disabled=${this.saving} @click=${this.save}>
                  ${this.saving ? '保存中...' : '保存配置'}
                </button>
              </div>
            </div>
          `
        : null}
    `;
  }
}
