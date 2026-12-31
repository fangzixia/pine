import { LitElement, css, html } from 'lit';
import { customElement, state } from 'lit/decorators.js';
import type { JobLog } from '../api/client';
import { appState } from '../state/app-state';
import {
  pineBadgeStyles,
  pineBaseStyles,
  pineButtonStyles,
  pineCardStyles,
  pineFormStyles,
} from '../styles/primitives';
import '../components/ui';
import type { PineKvItem, PineOptionItem, PineSegmentedOption, PineTabItem } from '../components/ui';
import '../components/templates';
import '../components/pine-status-stepper';
import '../components/pine-log-viewer';
import '../components/pine-empty-state';

type GalleryTab = 'tokens' | 'controls' | 'data' | 'overlays';

const GALLERY_TABS: readonly PineTabItem[] = [
  { id: 'tokens', label: '六维标尺与色彩' },
  { id: 'controls', label: '选择器与表单规范' },
  { id: 'data', label: '数据展示与表格' },
  { id: 'overlays', label: '浮层与页面模板' },
];

const SOURCE_OPTIONS: readonly PineOptionItem[] = [
  { value: 'platform', label: '平台托管仓库', meta: '自动初始化 Git · 默认 main', icon: 'sparkles', iconTone: 'ok', tag: '推荐', tagTone: 'primary' },
  { value: 'external', label: '接入外部仓库', meta: 'GitHub / GitLab / Gitee / Gitea', icon: 'git', iconTone: 'primary' },
];

const DEPLOY_OPTIONS: readonly PineOptionItem[] = [
  { value: 'docker_local', label: '本平台容器', meta: '一键托管运行', icon: 'box', iconTone: 'info', tag: '托管', tagTone: 'primary' },
  { value: 'docker_ssh', label: '远程 SSH 主机', meta: '自有服务器 Docker', icon: 'server', iconTone: 'primary' },
];

const PROJECT_SEG_OPTIONS: readonly PineSegmentedOption[] = [
  { value: 'web', label: 'Web 应用' },
  { value: 'backend', label: '后端服务' },
  { value: 'desktop', label: '桌面应用' },
  { value: 'cli', label: 'CLI 工具' },
];

const SAMPLE_KV: readonly PineKvItem[] = [
  { label: '项目标识', value: 'fireworks-service', mono: true },
  { label: '当前分支', value: 'main', mono: true },
  { label: '运行状态', value: '健康运行', tone: 'ok' },
  { label: 'AI 引擎', value: '执行中 · 第 2 轮', tone: 'ai' },
];

const SAMPLE_LOGS: JobLog[] = [
  { id: 1, job_id: 'demo', ts: '', kind: 'ai', text: '正在校验 Pine 六维设计 Token 与组件契约...' },
  { id: 2, job_id: 'demo', ts: '', kind: 'cmd', text: '$ npm run typecheck && npm run build' },
  { id: 3, job_id: 'demo', ts: '', kind: 'ok', text: '✓ 构建通过，所有视图符合企业级 UI 标准' },
];

/**
 * Pine 企业级 UI 活体规范站（/dev/components）：
 * 实时展示六维视觉 Token、底层 UI 基础组件交互态、五套页面模板与明暗双模式对比。
 */
@customElement('pine-dev-components-view')
export class PineDevComponentsView extends LitElement {
  @state() private tab: GalleryTab = 'tokens';

  override connectedCallback(): void {
    super.connectedCallback();
    const t = new URLSearchParams(window.location.search).get('tab');
    if (t === 'tokens' || t === 'controls' || t === 'data' || t === 'overlays') {
      this.tab = t;
    }
    const theme = new URLSearchParams(window.location.search).get('theme');
    if (theme === 'dark' && appState.theme !== 'dark') {
      appState.toggleTheme();
    }
  }
  @state() private sourceMode = 'platform';
  @state() private deployMode = 'docker_local';
  @state() private projectType = 'web';
  @state() private switchOn = true;
  @state() private checkedA = true;
  @state() private checkedB = false;
  @state() private tableSearch = '';
  @state() private tablePage = 1;
  @state() private tableLoading = false;
  @state() private selectedRows = 1;
  @state() private modalOpen = false;
  @state() private drawerOpen = false;

  static override styles = [
    pineBaseStyles,
    pineCardStyles,
    pineButtonStyles,
    pineBadgeStyles,
    pineFormStyles,
    css`
      .swatch-grid {
        display: grid;
        grid-template-columns: repeat(auto-fill, minmax(168px, 1fr));
        gap: 12px;
      }

      .swatch {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        overflow: hidden;
        background: var(--pine-surface);
      }

      .swatch-color {
        height: 44px;
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .swatch-meta {
        padding: 8px 10px;
      }

      .swatch-name {
        font-size: 12.5px;
        font-weight: 600;
        color: var(--pine-text);
      }

      .swatch-token {
        font-size: 11px;
        color: var(--pine-text-muted);
      }

      .scale-row {
        display: flex;
        align-items: baseline;
        justify-content: space-between;
        gap: 16px;
        padding: 8px 0;
        border-bottom: 1px solid var(--pine-border-subtle);
      }

      .scale-row:last-child {
        border-bottom: none;
      }

      .space-chip {
        display: inline-flex;
        align-items: center;
        gap: 8px;
        padding: 6px 10px;
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-sm);
        background: var(--pine-surface-subtle);
        font-size: 12px;
      }

      .space-bar {
        height: 8px;
        border-radius: 3px;
        background: var(--pine-primary);
      }

      .tpl-card {
        border: 1px solid var(--pine-border);
        border-radius: var(--pine-radius-md);
        padding: 14px;
        background: var(--pine-surface-subtle);
        display: flex;
        flex-direction: column;
        gap: 6px;
      }

      .tpl-title {
        font-weight: 600;
        font-size: 13.5px;
        color: var(--pine-text);
      }
    `,
  ];

  private async triggerConfirmDemo(): Promise<void> {
    const ok = await appState.confirm({
      title: '确认执行高风险操作？',
      message: '删除、停用、回滚等高风险操作统一调用 appState.confirm，禁止使用浏览器原生 alert/confirm。',
      confirmText: '确认执行',
      tone: 'danger',
    });
    appState.showToast(ok ? '已确认执行' : '已取消操作', ok ? 'success' : 'info');
  }

  private renderTokensTab() {
    const swatches = [
      { name: '深海蓝主按钮', token: '--pine-primary-solid', bg: 'var(--pine-primary-solid)' },
      { name: '深海蓝交互色', token: '--pine-primary', bg: 'var(--pine-primary)' },
      { name: '深海蓝浅底', token: '--pine-primary-soft', bg: 'var(--pine-primary-soft)' },
      { name: '暖金强调', token: '--pine-gold-vivid', bg: 'var(--pine-gold-vivid)' },
      { name: '松青 AI 语义', token: '--pine-ai', bg: 'var(--pine-ai)' },
      { name: '成功状态', token: '--pine-success', bg: 'var(--pine-success)' },
      { name: '警告状态', token: '--pine-warning', bg: 'var(--pine-warning)' },
      { name: '危险状态', token: '--pine-danger', bg: 'var(--pine-danger)' },
      { name: '工作区素底', token: '--pine-bg', bg: 'var(--pine-bg)' },
      { name: '主卡片表面', token: '--pine-surface', bg: 'var(--pine-surface)' },
      { name: '次级表面', token: '--pine-surface-subtle', bg: 'var(--pine-surface-subtle)' },
      { name: '弱轨道表面', token: '--pine-surface-muted', bg: 'var(--pine-surface-muted)' },
    ];

    return html`
      <div class="stack-lg">
        <section class="card card-pad stack-md">
          <h2 class="section-title">品牌与语义色板（明暗双模式）</h2>
          <div class="swatch-grid">
            ${swatches.map(
              (s) => html`
                <div class="swatch">
                  <div class="swatch-color" style="background:${s.bg};"></div>
                  <div class="swatch-meta">
                    <div class="swatch-name">${s.name}</div>
                    <div class="swatch-token mono">${s.token}</div>
                  </div>
                </div>
              `
            )}
          </div>
        </section>

        <div class="grid-2">
          <section class="card card-pad stack-sm">
            <h2 class="section-title">六级字阶与 tabular-nums</h2>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-xl);font-weight:600;">页面主标题 Heading XL</span>
              <span class="mono muted" style="font-size:12px;">20px / 600</span>
            </div>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-lg);font-weight:600;">区块标题 Section LG</span>
              <span class="mono muted" style="font-size:12px;">15px / 600</span>
            </div>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-md);font-weight:600;">卡片标题 Card MD</span>
              <span class="mono muted" style="font-size:12px;">14px / 600</span>
            </div>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-base);">标准正文与表格内容 1,248.50</span>
              <span class="mono muted" style="font-size:12px;">13.5px / 400</span>
            </div>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-sm);color:var(--pine-text-muted);">表头 / 标签 / 辅助说明</span>
              <span class="mono muted" style="font-size:12px;">12px / 500</span>
            </div>
            <div class="scale-row">
              <span style="font-size:var(--pine-text-xs);color:var(--pine-text-faint);">微标计数 99+</span>
              <span class="mono muted" style="font-size:12px;">11px / 500</span>
            </div>
          </section>

          <section class="card card-pad stack-md">
            <h2 class="section-title">间距网格（4px）与三档控件高度</h2>
            <div class="row-gap">
              ${[4, 8, 12, 16, 20, 24, 32].map(
                (px) => html`
                  <span class="space-chip mono">
                    <span class="space-bar" style="width:${px}px;"></span>
                    ${px}px
                  </span>
                `
              )}
            </div>
            <div class="row-gap">
              <button class="btn btn-primary btn-sm">紧凑 28px</button>
              <button class="btn btn-primary">标准 34px</button>
              <button class="btn btn-primary btn-lg">大号 40px</button>
              <button class="btn btn-outline">次要轮廓</button>
              <button class="btn btn-ghost">幽灵</button>
              <button class="btn btn-danger">高危</button>
            </div>
            <div class="row-gap">
              <span class="badge st-neutral">草稿</span>
              <span class="badge st-ai ai-flow">AI 执行中</span>
              <span class="badge st-info">自动测试</span>
              <span class="badge st-warn">待验收</span>
              <span class="badge st-gold">优先项</span>
              <span class="badge st-ok">已上线</span>
              <span class="badge st-err">失败</span>
            </div>
          </section>
        </div>
      </div>
    `;
  }

  private renderControlsTab() {
    return html`
      <div class="stack-lg" style="max-width:var(--pine-content-narrow);">
        <section class="card card-pad stack-md">
          <h2 class="section-title">三级选择体系（彻底取代巨型通栏选择卡）</h2>

          <pine-form-field label="1. 纯文字 2~4 选 1（<pine-segmented>）" flush>
            <pine-segmented
              .options=${PROJECT_SEG_OPTIONS}
              .value=${this.projectType}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.projectType = e.detail.value;
              }}
            ></pine-segmented>
          </pine-form-field>

          <pine-form-field label="2. 代码仓库接入（<pine-option-group>，限宽紧凑横向）" flush>
            <pine-option-group
              .options=${SOURCE_OPTIONS}
              .value=${this.sourceMode}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.sourceMode = e.detail.value;
              }}
            ></pine-option-group>
          </pine-form-field>

          <pine-form-field label="3. 部署目标（<pine-option-group>）" flush>
            <pine-option-group
              .options=${DEPLOY_OPTIONS}
              .value=${this.deployMode}
              @change=${(e: CustomEvent<{ value: string }>) => {
                this.deployMode = e.detail.value;
              }}
            ></pine-option-group>
          </pine-form-field>
        </section>

        <section class="card card-pad stack-md">
          <h2 class="section-title">数据录入控件语义边界与五态规范</h2>

          <pine-form-field label="项目名称（短单行输入 · field-md 限宽 420px）" required width="md" flush>
            <input class="input" value="fireworks-service" />
          </pine-form-field>

          <pine-form-field label="端口（field-sm · 200px）" width="sm" flush>
            <input class="input mono" type="number" value="8080" />
          </pine-form-field>

          <pine-form-field label="项目描述（多字文本强制使用 <textarea>）" width="lg" flush>
            <textarea class="textarea" rows="3" placeholder="业务目标、核心功能或使用场景">企业级供热监测与工单协同中台</textarea>
          </pine-form-field>

          <div class="grid-2">
            <pine-form-field label="校验错误态" error="标识仅允许小写字母、数字与连字符" flush>
              <input class="input invalid mono" value="Bad Slug!" />
            </pine-form-field>
            <pine-form-field label="只读 / 禁用态" flush>
              <input class="input mono" readonly value="org-prod-01（系统分配）" />
            </pine-form-field>
          </div>

          <div class="row-gap">
            <pine-switch
              label="自动运行测试门禁"
              ?checked=${this.switchOn}
              @change=${(e: CustomEvent<{ checked: boolean }>) => {
                this.switchOn = e.detail.checked;
              }}
            ></pine-switch>
            <pine-checkbox
              label="导出源码仓库"
              ?checked=${this.checkedA}
              @change=${(e: CustomEvent<{ checked: boolean }>) => {
                this.checkedA = e.detail.checked;
              }}
            ></pine-checkbox>
            <pine-checkbox
              label="导出数据库快照"
              ?checked=${this.checkedB}
              @change=${(e: CustomEvent<{ checked: boolean }>) => {
                this.checkedB = e.detail.checked;
              }}
            ></pine-checkbox>
          </div>
        </section>
      </div>
    `;
  }

  private renderDataTab() {
    const rows = [
      { id: 'REQ-108', title: '统一企业级 UI 组件库落地', owner: 'yaoji', status: 'ok', label: '已通过', updated: '2 分钟前' },
      { id: 'REQ-109', title: '项目高级设置左侧导航分区', owner: 'linwei', status: 'ai', label: 'AI 开发中', updated: '18 分钟前' },
      { id: 'REQ-110', title: '平台管理成员右侧抽屉编辑', owner: 'chenyu', status: 'warn', label: '待验收', updated: '1 小时前' },
    ].filter((r) => !this.tableSearch.trim() || r.title.includes(this.tableSearch) || r.id.includes(this.tableSearch));

    return html`
      <div class="stack-lg">
        <div class="grid-4">
          <pine-stat-card label="受管项目" value="12" meta="活跃 9" icon="projects" tone="primary"></pine-stat-card>
          <pine-stat-card label="AI 运行中" value="3" meta="实时执行" icon="sparkles" tone="ai"></pine-stat-card>
          <pine-stat-card label="待人工验收" value="2" meta="优先处理" icon="check" tone="gold" accent></pine-stat-card>
          <pine-stat-card label="构建通过率" value="96.4%" meta="近 14 天" icon="rocket" tone="ok"></pine-stat-card>
        </div>

        <div class="stack-sm">
          <pine-alert tone="info" compact>行内信息提示（info）：用于非阻塞上下文状态。</pine-alert>
          <pine-alert tone="warning" compact>行内警告提示（warning）：用于配置缺失或权限受限提醒。</pine-alert>
          <pine-alert tone="danger" compact>行内错误提示（danger）：用于接口失败或前置检查阻断。</pine-alert>
        </div>

        <section>
          <pine-filter-bar
            placeholder="搜索编号或标题..."
            .search=${this.tableSearch}
            .selectedCount=${this.selectedRows}
            @search-change=${(e: CustomEvent<{ value: string }>) => {
              this.tableSearch = e.detail.value;
            }}
            @clear-selection=${() => {
              this.selectedRows = 0;
            }}
          >
            <button
              slot="actions"
              class="btn btn-outline btn-sm"
              @click=${() => {
                this.tableLoading = !this.tableLoading;
              }}
            >
              ${this.tableLoading ? '退出骨架态' : '预览骨架加载'}
            </button>
            <button slot="batch" class="btn btn-outline btn-sm" @click=${() => appState.showToast('触发批量操作', 'info')}>
              批量标记
            </button>
          </pine-filter-bar>

          <pine-data-table
            ?loading=${this.tableLoading}
            ?empty=${rows.length === 0}
            emptyTitle="无匹配条目"
          >
            <table class="pine-table">
              <thead>
                <tr>
                  <th>编号</th>
                  <th>任务标题</th>
                  <th>负责人</th>
                  <th>状态</th>
                  <th style="text-align:right;">更新时间</th>
                </tr>
              </thead>
              <tbody>
                ${rows.map(
                  (r) => html`
                    <tr>
                      <td class="mono muted">${r.id}</td>
                      <td style="font-weight:500;">${r.title}</td>
                      <td>${r.owner}</td>
                      <td><span class="badge st-${r.status}">${r.label}</span></td>
                      <td class="tnum muted" style="text-align:right;">${r.updated}</td>
                    </tr>
                  `
                )}
              </tbody>
            </table>
            <pine-pagination
              slot="footer"
              .page=${this.tablePage}
              .pageSize=${10}
              .total=${36}
              @page-change=${(e: CustomEvent<{ page: number }>) => {
                this.tablePage = e.detail.page;
              }}
            ></pine-pagination>
          </pine-data-table>
        </section>

        <div class="grid-2">
          <div class="card card-pad stack-sm">
            <h2 class="section-title">键值对元信息（&lt;pine-kv-list&gt;）</h2>
            <pine-kv-list .items=${SAMPLE_KV}></pine-kv-list>
          </div>
          <pine-log-viewer .logs=${SAMPLE_LOGS} running></pine-log-viewer>
        </div>

        <section class="card card-pad stack-sm">
          <h2 class="section-title">安全 Markdown 渲染（&lt;pine-markdown&gt;）</h2>
          <pine-markdown
            .content=${'### 根因分析\n\n服务绑定在 `127.0.0.1:8080`，外部流量无法访问。\n\n| 检查项 | 状态 | 建议 |\n| --- | --- | --- |\n| 监听地址 | 异常 | 改为 `0.0.0.0:8080` |\n| 恢复中间件 | 未启用 | 补充 `middleware.Recover()` |\n\n- [x] 已定位监听地址问题\n- [ ] 待补充启动日志与健康检查\n\n```go\naddr := os.Getenv("LISTEN_ADDR")\nif addr == "" {\n\taddr = ":8080"\n}\n```'}
          ></pine-markdown>
        </section>
      </div>
    `;
  }

  private renderOverlaysTab() {
    const templates = [
      { tag: '<pine-dashboard-layout>', name: '总览仪表盘模板', desc: '页头 + KPI 行 + 主次双栏可视化 + 动态区（工作台、项目总览、用量统计）' },
      { tag: '<pine-list-layout>', name: '标准列表管理模板', desc: '页头 + 分栏 Tab + 汇总条 + 筛选工具栏 + 数据表格 + 分页 + 抽屉槽' },
      { tag: '<pine-settings-layout>', name: '配置与表单中心模板', desc: '左侧 184px 分组目录 + 右侧限宽 840px 单模块表单区（高级设置、系统设置、账号中心）' },
      { tag: '<pine-wizard-layout>', name: '分步向导模板', desc: '左上返回 + 步骤条 + 限宽主表单区 + 右侧实时摘要轨 + 底部吸顶操作栏' },
      { tag: '<pine-detail-layout>', name: '详情工作区模板', desc: '左上返回 + 状态抬头 + 步骤条/Tab + 主工作区与辅助信息轨' },
    ];

    return html`
      <div class="stack-lg">
        <section class="card card-pad stack-md">
          <h2 class="section-title">三层浮层交互体验</h2>
          <div class="row-gap">
            <button class="btn btn-primary" @click=${() => (this.modalOpen = true)}>打开标准弹窗 Modal</button>
            <button class="btn btn-outline" @click=${() => (this.drawerOpen = true)}>打开右侧抽屉 Drawer</button>
            <button class="btn btn-danger" @click=${this.triggerConfirmDemo}>触发高危二次确认</button>
          </div>
          <pine-status-stepper status="reviewing"></pine-status-stepper>
        </section>

        <section class="card card-pad stack-md">
          <h2 class="section-title">五套标准页面模板（components/templates/）</h2>
          <div class="grid-2">
            ${templates.map(
              (t) => html`
                <div class="tpl-card">
                  <div class="tpl-title">${t.name}</div>
                  <code class="mono" style="font-size:12px;color:var(--pine-primary);">${t.tag}</code>
                  <div class="muted" style="font-size:12.5px;">${t.desc}</div>
                </div>
              `
            )}
          </div>
        </section>
      </div>
    `;
  }

  override render() {
    return html`
      <pine-list-layout heading="Pine 企业级 UI 规范站" compactHeader>
        <button slot="header-actions" class="btn btn-outline btn-sm" @click=${() => appState.toggleTheme()}>
          切换亮/暗色主题
        </button>

        <pine-tabs
          slot="tabs"
          .items=${GALLERY_TABS}
          .value=${this.tab}
          @change=${(e: CustomEvent<{ value: string }>) => {
            this.tab = e.detail.value as GalleryTab;
          }}
        ></pine-tabs>

        ${this.tab === 'tokens'
          ? this.renderTokensTab()
          : this.tab === 'controls'
            ? this.renderControlsTab()
            : this.tab === 'data'
              ? this.renderDataTab()
              : this.renderOverlaysTab()}

        <div slot="overlays">
          <pine-modal
            ?open=${this.modalOpen}
            heading="短新建弹窗示例"
            @close=${() => {
              this.modalOpen = false;
            }}
          >
            <pine-form-field label="资源名称" required width="md">
              <input class="input" placeholder="例如：主业务库" />
            </pine-form-field>
            <pine-form-field label="用途说明" flush>
              <textarea class="textarea" rows="3" placeholder="多字说明强制使用 textarea"></textarea>
            </pine-form-field>
            <button slot="footer" class="btn btn-outline" @click=${() => (this.modalOpen = false)}>取消</button>
            <button
              slot="footer"
              class="btn btn-primary"
              @click=${() => {
                this.modalOpen = false;
                appState.showToast('已提交示例弹窗', 'success');
              }}
            >
              确认保存
            </button>
          </pine-modal>

          <pine-drawer
            ?open=${this.drawerOpen}
            heading="对象详情抽屉示例"
            subheading="右侧抽屉保留左侧列表上下文，适用于查看详情与复杂编辑"
            @close=${() => {
              this.drawerOpen = false;
            }}
          >
            <pine-kv-list .items=${SAMPLE_KV} style="margin-bottom:20px;"></pine-kv-list>
            <pine-form-field label="变更原因" required flush>
              <textarea class="textarea" rows="3" placeholder="记录本次变更原因"></textarea>
            </pine-form-field>
            <button slot="footer-left" class="btn btn-danger btn-sm" @click=${this.triggerConfirmDemo}>停用</button>
            <button slot="footer" class="btn btn-outline" @click=${() => (this.drawerOpen = false)}>关闭</button>
            <button
              slot="footer"
              class="btn btn-primary"
              @click=${() => {
                this.drawerOpen = false;
                appState.showToast('已保存抽屉修改', 'success');
              }}
            >
              保存修改
            </button>
          </pine-drawer>
        </div>
      </pine-list-layout>
    `;
  }
}
