# Pine 平台企业级 UI 与交互设计规范（Design System）

> 本文档是 Pine 控制面前端（`web/`）的唯一权威视觉与交互契约。所有页面开发、组件新增与重构必须严格遵循：以登录页的深海蓝、暖金与松青品牌基因为底色，融合实时数据可视化图表与克制的动态遥测反馈，保持明亮 / 暗色双模式一致的专业质感，杜绝散落色值、样式割裂与元素随意堆砌。

## 1. 视觉系统（Visual Tokens — `web/src/styles/tokens.css`）

- **色彩单一来源**：严禁在 `views/` 或 `components/` 中硬编码业务主题色与浅色背景，必须使用 CSS 变量：
  - 表面与层级：`--pine-bg`（工作区通栏素底）、`--pine-sidebar-bg`（统一侧边栏）、`--pine-topbar-bg`（半透明毛玻璃顶栏）、`--pine-surface`（卡片主表面）、`--pine-surface-subtle`（次级区块/表格头）、`--pine-surface-muted`（轨道/弱强调）、`--pine-surface-hover`（行悬浮态）；主工作区顶部可叠加 `.hero-bg` 纯净氛围径向柔光（深海蓝/暖金/松青），**不叠加背景网格或点阵纹理**。
  - 边框：`--pine-border`（常规边框）、`--pine-border-subtle`（列表内部分隔线）、`--pine-border-strong`（强调/悬浮边框）。
  - 文字层级：`--pine-text`（主文字）、`--pine-text-secondary`（正文次级文字）、`--pine-text-muted`（辅助说明）、`--pine-text-faint`（占位/时间/序号，均满足 WCAG AA 可读对比度）。
  - 品牌与 AI 强调：`--pine-primary` / `--pine-primary-bright` / `--pine-primary-solid` / `--pine-primary-soft` / `--pine-primary-border`（深海蓝品牌主色）、`--pine-gold` / `--pine-gold-vivid` / `--pine-gold-soft` / `--pine-gold-border`（暖金品牌点缀与优先验收强调）、`--pine-ai` / `--pine-ai-vivid` / `--pine-ai-soft` / `--pine-ai-border`（松青色 AI 语义）。
  - 图表与健康度色板：数据图表统一使用深海蓝（`--pine-primary-bright`）、松青（`--pine-ai-vivid`）与暖金（`--pine-gold-vivid`）作为主序列色；交付健康度环形图以深海蓝/松青表达健康成功态、暖金表达异常/待修复态，与全站品牌底色融为一体。
  - 语义状态：`--pine-success`、`--pine-warning`、`--pine-danger`、`--pine-info` 及其 `-soft` / `-border` 变体。
- **明暗双模式强制兼容**：内容页外壳、卡片、图表、表格、悬浮态、状态标签、弹窗与代码块必须通过上述变量自动适配 `:root`（明亮）与 `[data-theme='dark']`（暗色）。
- **排版与数字**：主字体 `--pine-font-sans`，等宽代码与日志 `--pine-font-mono`；所有数字、金额、Token、时间、百分比使用 `.tnum`（`tabular-nums`）。
- **圆角与阴影**：按钮与输入框 `8px`（`--pine-radius-md`），卡片与弹窗 `12px`（`--pine-radius-lg`），徽章与开关全圆角 `9999px`；卡片采用 `1px solid var(--pine-border)` + 贴地阴影 `--pine-shadow-card`，可交互卡片使用 `.card-hover` 上浮反馈。

## 2. 共享原语与组件白名单（`web/src/styles/primitives.ts` & `web/src/components/`）

- **样式原语（`primitives.ts`）**：
  - `pineBaseStyles`：`.hero-bg`（纯净顶部氛围柔光，无网格）、`.page-header`、`.page-title`、`.page-subtitle`、`.section-title`、`.grid-2` / `.grid-3` / `.grid-4` / `.grid-2-1`、`.stack-sm` / `.stack-md` / `.stack-lg`、`.row-between` / `.row-gap`、`.tabs-bar`、`.skeleton`、`.ai-flow`（AI 运行中深海蓝-松青-暖金流光旋转描边）、`.caret`（打字机闪烁光标）、`.dot` / `.dot.pulse`、`.prog-track` / `.prog-fill`（流光进度条）
  - `pineCardStyles`：`.card`、`.card-hover`、`.card-pad`、`.section-head`、`.tile` / `.tile-sm`
  - `pineButtonStyles`：`.btn`、`.btn-primary`（每屏/每个头部最多 1 个）、`.btn-secondary` / `.btn-outline`、`.btn-ghost`、`.btn-danger`、`.btn-sm`
  - `pineBadgeStyles`：`.badge`、`.st-ok` / `.st-warn` / `.st-err` / `.st-info` / `.st-ai` / `.st-gold` / `.st-neutral`、`.delta`
  - `pineFormStyles`：`.field`、`.field-label`、`.input`、`.select`、`.textarea`、`.switch`
  - `pineLogStyles`：终端日志与代码展示原语
- **共享业务组件（`components/`，严禁直接调用 `api/`）**：
  - `<pine-confirm-dialog>`：全局统一二次确认弹窗（通过 `await appState.confirm(...)` 调用，禁止原生 `window.confirm` / `alert`）
  - `<pine-empty-state>`：统一空列表 / 空数据引导组件
  - `<pine-icons>`：统一 SVG 图标集合（`pineIcon(name, size)`）
  - `<pine-charts>`：`<pine-sparkline>`（迷你趋势面积线）、`<pine-area-trend>`（交互式多序列面积趋势图）、`<pine-donut-chart>`（环形占比图）、`<pine-grouped-bars>`（分组柱状图）、`<pine-mini-bars>`（迷你柱状图）
  - `<pine-markdown>`、`<pine-status-stepper>`、`<pine-device-preview>`、`<pine-diff-viewer>`、`<pine-log-viewer>`

## 3. 壳层骨架、导航结构与防堆砌规则

- **统一稳定可折叠侧边栏 + 项目顶部横向子导航**：
  - 左侧边栏始终保持稳定的全局主航道（「工作台」「我的项目」「用量统计」「平台管理」与「常用项目」直达），支持一键折叠为图标轨（`232px` ↔ `62px`）；不再在进入项目时整栏切换消失，不在侧栏堆放冗余 Token 图表卡片；账号管理、组织/系统设置、明暗主题切换与退出登录统一收敛至左下角用户菜单。
  - 进入任意具体项目后，在主内容区顶部紧贴顶栏展示横向 Sticky 子导航条（「项目总览」「需求与验收」「上线发布」「高级设置」），其中 `cli` 与 `desktop` 项目自动隐藏「上线发布」。
  - 控制台不提供全局悬浮球（FAB）或全局通用知识问答抽屉，AI 交互聚焦于项目内「需求对齐 → 开发自测 → 真实验收」主链路。
- **返回与页面头部位置铁律**：
  - 二级详情页或向导页的「返回」入口统一置于左上角（`.page-back` + `.btn.btn-ghost.btn-sm`）；`.page-header` 右侧仅放置当前页行动按钮（最多 1 个 `.btn-primary` + 1~2 个 `.btn-outline`）。
- **表单与弹窗操作栏（`.form-actions`）**：统一右对齐，取消/次要操作在左、主提交按钮在右。
- **Tab 与模式切换铁律**：视图内或卡片内子面板切换统一使用 `.seg` 分段控件或下划线 `.tabs`，禁止使用 `.btn-primary` 冒充 Tab 切换。
- **面向非技术用户优先**：默认展示清晰的业务语言、数据图表与可视化预览，底层技术参数、JSON、原始脚本与工程规范放入 `<details>` 折叠区或次级 Tab。
- **严禁无意义的说明性信息（文案克制铁律）**：页面禁止出现解释产品理念、教用户怎么操作或重复标题含义的副标题，依靠结构、控件标签、可视化图表与真实数据自解释。

## 4. 企业级交互完整度

- **四态齐全**：异步列表与详情区域提供明确的加载态（`.skeleton`）、空列表引导（`<pine-empty-state>`）、报错提示与操作反馈（`appState.showToast(...)`）。
- **破坏性操作二次确认**：删除、撤销、停用、回滚、覆盖等高风险操作，必须先调用 `await appState.confirm({ ..., tone: 'danger' })` 确认。
- **防重复提交**：写操作按钮在异步执行期间必须绑定 `?disabled=${this.busy}` 并切换进行中文案。
- **实时检视入口**：可通过 `/dev/components` 检视全部视觉 Token、按钮、徽章、图表、空态与确认弹窗规范。
