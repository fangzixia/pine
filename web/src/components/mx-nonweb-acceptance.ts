import { LitElement, css, html } from 'lit';
import { customElement, property, state } from 'lit/decorators.js';
import {
  mxBadgeStyles,
  mxBaseStyles,
  mxButtonStyles,
  mxCardStyles,
  mxFormStyles,
} from '../styles/primitives';
import { mxIcon } from './mx-icons';
import './mx-empty-state';

/** CLI 自动采集样例 */
export interface NonWebSampleRun {
  label: string;
  command: string;
  exit_code: number;
  output: string;
  duration_ms: number;
  passed: boolean;
}

/** 后端接口自动识别条目 */
export interface APIEndpointItem {
  method: string;
  path: string;
  description?: string;
  status_code?: number;
  latency_ms?: number;
  response_preview?: string;
  passed: boolean;
}

/** 桌面端构建产物条目 */
export interface DesktopDeliverableItem {
  name: string;
  rel_path: string;
  size_bytes: number;
  platform: string;
}

/** 通用软件交付物摘要 */
export interface GeneralDeliverableInfo {
  has_readme: boolean;
  test_file_count: number;
  doc_files: string[];
  output_files: string[];
}

/** 单次交互式试跑执行结果 */
export interface NonWebTrialOutput {
  command: string;
  exit_code: number;
  stdout: string;
  stderr: string;
  duration_ms: number;
  passed: boolean;
}

/** 试跑事件载荷 */
export interface AcceptanceTrialEventDetail {
  mode: 'command' | 'http';
  command?: string;
  method?: string;
  path?: string;
  body?: string;
}

/**
 * 面向 CLI / 后端服务 / 桌面端 / 通用软件的差异化真实验收体验台：
 * - cli     : 命令行运行证据 + 在线命令/参数试跑台
 * - backend : 业务接口清单（点选填充）+ HTTP 接口试调台（方法/路径/JSON 请求体）
 * - desktop : 桌面框架标识 + 安装包/可执行产物清单 + 导出源码包
 * - general : 文档/测试/产物概览 + 导出源码包 + 可选命令验证
 * 严禁直接调用 `api/`，通过 `run-trial` / `export-source` 事件交由视图层处理。
 */
@customElement('mx-nonweb-acceptance')
export class MxNonWebAcceptance extends LitElement {
  @property({ type: String }) projectType = 'general';
  @property({ type: Array }) samples: NonWebSampleRun[] = [];
  @property({ type: Array }) endpoints: APIEndpointItem[] = [];
  @property({ type: String }) desktopFramework = '';
  @property({ type: Array }) desktopArtifacts: DesktopDeliverableItem[] = [];
  @property({ type: Object }) generalSummary: GeneralDeliverableInfo | null = null;
  @property({ type: Object }) trialResult: NonWebTrialOutput | null = null;
  @property({ type: Boolean }) busy = false;
  /** 是否处于研发模式（展示原始命令 / HTTP 方法、路径与 JSON Body 输入）。 */
  @property({ type: Boolean }) devMode = false;

  @state() private cmdInput = '';
  @state() private httpMethod: 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE' = 'GET';
  @state() private httpPath = '/api/health';
  @state() private httpBody = '';

  static override styles = [
    mxBaseStyles,
    mxCardStyles,
    mxButtonStyles,
    mxBadgeStyles,
    mxFormStyles,
    css`
      .sample-card {
        border: 1px solid var(--mx-border);
        border-radius: 10px;
        background: var(--mx-surface-subtle);
        overflow: hidden;
        margin-bottom: 12px;
      }
      .sample-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 10px 14px;
        border-bottom: 1px solid var(--mx-border-subtle);
        flex-wrap: wrap;
      }
      .term-out {
        margin: 0;
        padding: 12px 14px;
        background: var(--mx-terminal-bg);
        color: var(--mx-terminal-text);
        font-family: var(--mx-font-mono);
        font-size: 12px;
        line-height: 1.6;
        overflow-x: auto;
        white-space: pre-wrap;
        word-break: break-word;
        max-height: 280px;
      }
      .trial-bar {
        display: flex;
        align-items: center;
        gap: 8px;
        flex-wrap: wrap;
      }
      .trial-bar .input {
        flex: 1;
        min-width: 200px;
      }
      .ep-list {
        display: flex;
        flex-direction: column;
        gap: 8px;
        margin-bottom: 14px;
      }
      .ep-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 10px 12px;
        border-radius: 9px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        cursor: pointer;
        transition: border-color 140ms ease;
      }
      .ep-row:hover {
        border-color: var(--mx-primary-border);
      }
      .artifact-row {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
        margin-bottom: 10px;
      }
      .stat-tile {
        padding: 12px 14px;
        border-radius: 10px;
        border: 1px solid var(--mx-border);
        background: var(--mx-surface-subtle);
      }
      .stat-num {
        font-size: 20px;
        font-weight: 600;
        color: var(--mx-text);
      }
      .scenario-bar {
        display: flex;
        flex-wrap: wrap;
        gap: 8px;
        margin-bottom: 12px;
      }
      .dev-fold {
        margin-top: 14px;
        border: 1px solid var(--mx-border);
        border-radius: var(--mx-radius-md);
        background: var(--mx-surface-subtle);
        overflow: hidden;
      }
      .dev-fold > summary {
        padding: 9px 12px;
        cursor: pointer;
        font-size: 12px;
        font-weight: 600;
        color: var(--mx-text-secondary);
        user-select: none;
      }
      .dev-fold-body {
        padding: 12px;
        border-top: 1px solid var(--mx-border-subtle);
      }
      .ep-title {
        font-size: 13px;
        font-weight: 600;
        color: var(--mx-text);
      }
      button.ep-row {
        width: 100%;
        font-family: var(--mx-font-sans);
        text-align: left;
      }
    `,
  ];

  private emitTrial(detail: AcceptanceTrialEventDetail): void {
    this.dispatchEvent(new CustomEvent('run-trial', { detail, bubbles: true, composed: true }));
  }

  private emitExport(): void {
    this.dispatchEvent(new CustomEvent('export-source', { bubbles: true, composed: true }));
  }

  private formatBytes(bytes: number): string {
    if (!bytes || bytes <= 0) return '—';
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    return `${(bytes / (1024 * 1024)).toFixed(2)} MB`;
  }

  private methodTone(m: string): string {
    switch (m.toUpperCase()) {
      case 'GET':
        return 'st-info';
      case 'POST':
        return 'st-ok';
      case 'PUT':
      case 'PATCH':
        return 'st-warn';
      case 'DELETE':
        return 'st-err';
      default:
        return 'st-neutral';
    }
  }

  private runPresetCommand(command = ''): void {
    this.emitTrial({ mode: 'command', command: command.trim() });
  }

  private renderTrialResult() {
    if (!this.trialResult) return null;
    const out = [this.trialResult.stdout, this.trialResult.stderr].filter(Boolean).join('\n') || '(无输出)';
    return html`
      <div class="sample-card" style="margin-top:14px;margin-bottom:0;">
        <div class="sample-head">
          <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
            <span class="badge ${this.trialResult.passed ? 'st-ok' : 'st-err'}">
              ${this.trialResult.passed ? '执行通过' : `执行失败（退出码 ${this.trialResult.exit_code}）`}
            </span>
            ${this.devMode ? html`<code class="mono" style="font-size:12px;">${this.trialResult.command}</code>` : null}
          </div>
          <span class="muted tnum" style="font-size:11.5px;">${this.trialResult.duration_ms}ms</span>
        </div>
        <pre class="term-out">${out}</pre>
      </div>
    `;
  }

  private renderCLI() {
    const primaryScenario = this.samples[0];
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <span class="tile tile-sm tile-indigo">${mxIcon('terminal', 14)}</span>
            <h2>功能实测体验台</h2>
            <span class="badge st-info">命令行工具</span>
          </div>
          <button type="button" class="btn btn-outline btn-sm" @click=${this.emitExport}>
            ${mxIcon('external', 13)} 导出源码包
          </button>
        </div>

        <div class="scenario-bar">
          ${this.samples.length > 0
            ? this.samples.map(
                (sc) => html`
                  <button
                    type="button"
                    class="btn btn-outline btn-sm"
                    ?disabled=${this.busy || !sc.command}
                    @click=${() => this.runPresetCommand(sc.command)}
                  >
                    ${mxIcon('play', 12)} ${sc.label}
                  </button>
                `
              )
            : html`
                <button
                  type="button"
                  class="btn btn-outline btn-sm"
                  ?disabled=${this.busy}
                  @click=${() => this.runPresetCommand('')}
                >
                  ${mxIcon('play', 12)} 运行默认检查
                </button>
              `}
        </div>

        ${this.samples.length === 0 && !this.devMode
          ? html`<mx-empty-state compact icon="terminal" title="暂无可展示的预设场景"></mx-empty-state>`
          : this.samples.map(
              (sc) => html`
                <div class="sample-card">
                  <div class="sample-head">
                    <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;">
                      <span class="badge ${sc.passed ? 'st-ok' : 'st-err'}">
                        ${sc.passed ? '运行正常' : `退出码 ${sc.exit_code}`}
                      </span>
                      <strong style="font-size:13px;">${sc.label}</strong>
                      ${this.devMode
                        ? html`<code class="mono muted" style="font-size:12px;">$ ${sc.command}</code>`
                        : null}
                    </div>
                    <span class="muted tnum" style="font-size:11.5px;">${sc.duration_ms}ms</span>
                  </div>
                  <pre class="term-out">${sc.output || '(无输出)'}</pre>
                </div>
              `
            )}

        ${this.devMode
          ? html`
              <details class="dev-fold">
                <summary>研发模式 · 自定义命令试跑</summary>
                <div class="dev-fold-body">
                  <form
                    class="trial-bar"
                    @submit=${(e: Event) => {
                      e.preventDefault();
                      const cmd = this.cmdInput.trim() || primaryScenario?.command || '';
                      if (cmd) this.emitTrial({ mode: 'command', command: cmd });
                    }}
                  >
                    <input
                      class="input mono"
                      placeholder="输入命令试跑，例如：go run . --help"
                      .value=${this.cmdInput}
                      @input=${(e: Event) => {
                        this.cmdInput = (e.target as HTMLInputElement).value;
                      }}
                    />
                    <button
                      type="submit"
                      class="btn btn-primary btn-sm"
                      ?disabled=${this.busy || (!this.cmdInput.trim() && !primaryScenario?.command)}
                    >
                      ${mxIcon('terminal', 13)} ${this.busy ? '运行中...' : '运行命令'}
                    </button>
                  </form>
                </div>
              </details>
            `
          : null}
        ${this.renderTrialResult()}
      </div>
    `;
  }

  private presetEndpoints(): APIEndpointItem[] {
    if (this.endpoints.length > 0) return this.endpoints;
    return [
      {
        method: 'GET',
        path: '/api/health',
        description: '检查服务是否正常运行',
        passed: false,
      },
    ];
  }

  private renderBackend() {
    const presets = this.presetEndpoints();
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <span class="tile tile-sm tile-sky">${mxIcon('server', 14)}</span>
            <h2>接口能力验收台</h2>
            <span class="badge st-info">后端服务</span>
            ${this.endpoints.length > 0
              ? html`<span class="badge st-neutral tnum">${this.endpoints.length} 个业务场景</span>`
              : null}
          </div>
          <button type="button" class="btn btn-outline btn-sm" @click=${this.emitExport}>
            ${mxIcon('external', 13)} 导出源码包
          </button>
        </div>

        <div class="ep-list">
          ${presets.map(
            (ep, idx) => html`
              <button
                type="button"
                class="ep-row"
                ?disabled=${this.busy}
                @click=${() =>
                  this.emitTrial({
                    mode: 'http',
                    method: ep.method.toUpperCase(),
                    path: ep.path,
                    body: '',
                  })}
              >
                <div style="display:flex;align-items:center;gap:8px;min-width:0;flex:1;">
                  <span class="ep-title truncate">${ep.description || `业务场景 ${idx + 1}`}</span>
                  ${this.devMode
                    ? html`
                        <span class="badge ${this.methodTone(ep.method)} mono">${ep.method}</span>
                        <code class="mono truncate muted" style="font-size:12px;">${ep.path}</code>
                      `
                    : null}
                </div>
                <div style="display:flex;align-items:center;gap:8px;flex-shrink:0;">
                  ${this.devMode && ep.status_code
                    ? html`<span class="mono muted tnum" style="font-size:11.5px;">HTTP ${ep.status_code}</span>`
                    : null}
                  <span class="badge ${ep.passed ? 'st-ok' : 'st-info'}">
                    ${ep.passed ? '已通过测试' : '点击试调'}
                  </span>
                </div>
              </button>
            `
          )}
        </div>

        ${this.devMode
          ? html`
              <details class="dev-fold">
                <summary>研发模式 · 自定义 HTTP 调试</summary>
                <div class="dev-fold-body">
                  <form
                    @submit=${(e: Event) => {
                      e.preventDefault();
                      if (!this.httpPath.trim()) return;
                      this.emitTrial({
                        mode: 'http',
                        method: this.httpMethod,
                        path: this.httpPath.trim(),
                        body: this.httpMethod === 'GET' ? '' : this.httpBody.trim(),
                      });
                    }}
                  >
                    <div class="trial-bar">
                      <select
                        class="select mono"
                        style="width:110px;"
                        .value=${this.httpMethod}
                        @change=${(e: Event) => {
                          this.httpMethod = (e.target as HTMLSelectElement).value as typeof this.httpMethod;
                        }}
                      >
                        <option value="GET">GET</option>
                        <option value="POST">POST</option>
                        <option value="PUT">PUT</option>
                        <option value="PATCH">PATCH</option>
                        <option value="DELETE">DELETE</option>
                      </select>
                      <input
                        class="input mono"
                        placeholder="/api/v1/..."
                        .value=${this.httpPath}
                        @input=${(e: Event) => {
                          this.httpPath = (e.target as HTMLInputElement).value;
                        }}
                      />
                      <button type="submit" class="btn btn-primary btn-sm" ?disabled=${this.busy || !this.httpPath.trim()}>
                        ${mxIcon('zap', 13)} ${this.busy ? '请求中...' : '发送测试请求'}
                      </button>
                    </div>
                    ${this.httpMethod !== 'GET'
                      ? html`
                          <textarea
                            class="textarea mono"
                            style="margin-top:8px;min-height:68px;"
                            placeholder='{"key": "value"}'
                            .value=${this.httpBody}
                            @input=${(e: Event) => {
                              this.httpBody = (e.target as HTMLTextAreaElement).value;
                            }}
                          ></textarea>
                        `
                      : null}
                  </form>
                </div>
              </details>
            `
          : null}
        ${this.renderTrialResult()}
      </div>
    `;
  }

  private renderDesktop() {
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <span class="tile tile-sm tile-violet">${mxIcon('desktop', 14)}</span>
            <h2>桌面端产物验收台</h2>
            <span class="badge st-ai">${this.desktopFramework || '桌面端应用'}</span>
          </div>
          <button type="button" class="btn btn-primary btn-sm" @click=${this.emitExport}>
            ${mxIcon('external', 13)} 导出完整源码与产物
          </button>
        </div>

        ${this.desktopArtifacts.length === 0
          ? html`<mx-empty-state compact icon="box" title="暂未检测到安装包产物"></mx-empty-state>`
          : this.desktopArtifacts.map(
              (a) => html`
                <div class="artifact-row">
                  <div style="display:flex;align-items:center;gap:10px;min-width:0;">
                    <span class="tile tile-sm tile-emerald">${mxIcon('box', 14)}</span>
                    <div style="min-width:0;">
                      <div style="font-weight:600;font-size:13.5px;" class="truncate">${a.name}</div>
                      <div class="mono muted truncate" style="font-size:11.5px;">${a.rel_path}</div>
                    </div>
                  </div>
                  <div style="display:flex;align-items:center;gap:8px;flex-shrink:0;">
                    <span class="badge st-info">${a.platform}</span>
                    <span class="muted tnum" style="font-size:12px;">${this.formatBytes(a.size_bytes)}</span>
                  </div>
                </div>
              `
            )}
      </div>
    `;
  }

  private renderGeneral() {
    const g = this.generalSummary;
    return html`
      <div class="card card-pad">
        <div class="section-head">
          <div style="display:flex;align-items:center;gap:10px;flex-wrap:wrap;">
            <span class="tile tile-sm tile-indigo">${mxIcon('box', 14)}</span>
            <h2>软件交付物核验台</h2>
            <span class="badge st-neutral">通用软件</span>
          </div>
          <button type="button" class="btn btn-outline btn-sm" @click=${this.emitExport}>
            ${mxIcon('external', 13)} 导出源码包
          </button>
        </div>

        <div class="grid-3" style="gap:10px;margin-bottom:14px;">
          <div class="stat-tile">
            <div class="muted" style="font-size:12px;">交付文档</div>
            <div class="stat-num tnum">${g?.doc_files?.length ?? 0}</div>
          </div>
          <div class="stat-tile">
            <div class="muted" style="font-size:12px;">自动化检查</div>
            <div class="stat-num tnum">${g?.test_file_count ?? 0}</div>
          </div>
          <div class="stat-tile">
            <div class="muted" style="font-size:12px;">可运行产物</div>
            <div class="stat-num tnum">${g?.output_files?.length ?? 0}</div>
          </div>
        </div>

        ${(g?.output_files?.length ?? 0) > 0
          ? html`
              <div class="row-gap" style="margin-bottom:14px;">
                ${(g?.output_files ?? []).map((f) => html`<span class="tag mono">${f}</span>`)}
              </div>
            `
          : null}

        <div class="scenario-bar">
          <button
            type="button"
            class="btn btn-outline btn-sm"
            ?disabled=${this.busy}
            @click=${() => this.runPresetCommand(this.samples[0]?.command ?? '')}
          >
            ${mxIcon('play', 12)} 运行项目自检
          </button>
        </div>

        ${this.devMode
          ? html`
              <details class="dev-fold">
                <summary>研发模式 · 自定义命令验证</summary>
                <div class="dev-fold-body">
                  <form
                    class="trial-bar"
                    @submit=${(e: Event) => {
                      e.preventDefault();
                      if (this.cmdInput.trim()) this.emitTrial({ mode: 'command', command: this.cmdInput.trim() });
                    }}
                  >
                    <input
                      class="input mono"
                      placeholder="输入命令试跑（可选）"
                      .value=${this.cmdInput}
                      @input=${(e: Event) => {
                        this.cmdInput = (e.target as HTMLInputElement).value;
                      }}
                    />
                    <button type="submit" class="btn btn-primary btn-sm" ?disabled=${this.busy || !this.cmdInput.trim()}>
                      ${mxIcon('terminal', 13)} ${this.busy ? '运行中...' : '运行验证'}
                    </button>
                  </form>
                </div>
              </details>
            `
          : null}
        ${this.renderTrialResult()}
      </div>
    `;
  }

  override render() {
    switch (this.projectType) {
      case 'cli':
        return this.renderCLI();
      case 'backend':
        return this.renderBackend();
      case 'desktop':
        return this.renderDesktop();
      default:
        return this.renderGeneral();
    }
  }
}
