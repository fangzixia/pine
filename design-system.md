# Matrix 平台企业级 UI 与交互设计规范（Design System）

> 本文档是 Matrix 控制面前端（`web/`）的唯一权威视觉与交互契约。所有页面开发、组件新增与重构必须严格遵循，以登录页的深海蓝、暖金与松针绿建筑网格风格为基准，保持明亮 / 暗色双模式一致的克制、高效、企业级专业质感，杜绝散落色值、样式割裂与元素随意堆砌。

## 1. 视觉系统（Visual Tokens — `web/src/styles/tokens.css`）

- **色彩单一来源**：严禁在 `views/` 或 `components/` 中硬编码业务主题色与浅色背景（如 `#4f46e5`、`#6366f1`、`#f5f3ff`、`#fafafa`、`#ffffff` 等），必须使用 CSS 变量：
  - 表面与层级：`--mx-bg`（工作区通栏素底：明亮态冷灰 / 暗色态深海蓝）、`--mx-sidebar-bg`（导航侧边栏）、`--mx-surface`（卡片主表面）、`--mx-surface-subtle`（次级区块/行悬浮）、`--mx-surface-muted`（轨道/弱强调）；登录页保留深海蓝建筑网格品牌画面，日常高频工作区统一采用干净素底避免视觉干扰与漂浮感
  - 边框：`--mx-border`（常规边框）、`--mx-border-subtle`（列表内部分隔线）、`--mx-border-strong`（强调/悬浮边框）
  - 文字层级：`--mx-text`（主文字）、`--mx-text-secondary`（正文次级文字）、`--mx-text-muted`（辅助说明）、`--mx-text-faint`（占位/时间/序号）
  - 品牌与 AI 强调：`--mx-primary` / `--mx-primary-solid` / `--mx-primary-soft` / `--mx-primary-border`（深海蓝品牌主色，兼作 `--mx-accent`）、`--mx-gold` / `--mx-gold-soft` / `--mx-gold-border`（暖金品牌点缀）、`--mx-ai` / `--mx-ai-soft` / `--mx-ai-border`（松青色 AI 语义）
  - 语义状态：`--mx-success` / `--mx-success-soft` / `--mx-success-border`、`--mx-warning` / `--mx-warning-soft` / `--mx-warning-border`、`--mx-danger` / `--mx-danger-soft` / `--mx-danger-border`、`--mx-info` / `--mx-info-soft` / `--mx-info-border`
- **明暗双模式强制兼容**：内容页外壳、卡片、表格、悬浮态、状态标签、弹窗、图表与代码块必须通过上述变量自动适配 `:root`（明亮）与 `[data-theme='dark']`（暗色），禁止写死浅色 `rgba(250, 250, 250, ...)` 或 `#fff` 背景。
- **排版与数字**：
  - 主字体 `--mx-font-sans`，等宽代码与日志 `--mx-font-mono`；
  - 所有数字、金额、Token、时间、百分比使用 `.tnum`（`tabular-nums`）；
  - 页面标题 `22px / 600`（`.page-title`），副标题 `13.5px`（`.page-subtitle`），区块标题 `14.5px / 600`（`.section-title` / `.section-head h2`）。
- **圆角与阴影**：按钮与输入框 `8px`（`--mx-radius-md`），卡片与弹窗 `10px`（`--mx-radius-lg`），徽章与开关全圆角 `9999px`；卡片采用 `1px solid var(--mx-border)` + 极轻贴地阴影 `--mx-shadow-card`，禁止大扩散浮空阴影。

## 2. 共享原语与组件白名单（`web/src/styles/primitives.ts` & `web/src/components/`）

开发页面前必须先盘点并复用以下既有原语与组件，禁止在单页内重复手写基础样式或臆造不存在类名：

- **样式原语（`primitives.ts`）**：
  - `mxBaseStyles`：`.page-header`、`.page-title`、`.page-subtitle`、`.section-title`、`.grid-2` / `.grid-3` / `.grid-4` / `.grid-2-1`、`.stack-sm` / `.stack-md` / `.stack-lg`、`.row-between` / `.row-gap`、`.tabs-bar`、`.skeleton`、`.ai-flow`、`.dot`
  - `mxCardStyles`：`.card`、`.card-pad`、`.section-head`
  - `mxButtonStyles`：`.btn`、`.btn-primary`（每屏/每个头部最多 1 个）、`.btn-secondary` / `.btn-outline`、`.btn-ghost`、`.btn-danger`、`.btn-sm`
  - `mxBadgeStyles`：`.badge`、`.st-ok` / `.st-warn` / `.st-err` / `.st-info` / `.st-ai` / `.st-neutral`
  - `mxFormStyles`：`.field`、`.field-label`、`.input`、`.select`、`.textarea`、`.switch`
  - `mxLogStyles`：终端日志与代码展示原语
- **共享业务组件（`components/`，严禁直接调用 `api/`）**：
  - `<mx-confirm-dialog>`：全局统一二次确认弹窗（通过 `await appState.confirm({ title, message, confirmText, tone })` 命令式调用，**禁止使用浏览器原生 `window.confirm` 或 `window.alert`**）
  - `<mx-empty-state>`：统一空列表 / 空数据引导组件（图标 + 标题 + 说明 + 可选主行动按钮）
  - `<mx-icons>`：统一 SVG 图标集合（`mxIcon(name, size)`）
  - `<mx-markdown>`、`<mx-status-stepper>`、`<mx-device-preview>`、`<mx-diff-viewer>`、`<mx-log-viewer>`、`<mx-charts>`

## 3. 页面布局骨架、按钮位置与防堆砌规则

- **工作区通栏素底与贴地卡片铁律**：主内容区（`.content`）一律通栏铺满素底工作区（`var(--mx-bg)`），**禁止**在内容页再套居中的 `max-width` + `margin: 0 auto` 容器，也不在日常工作区叠加网格或大面积柔光。页头（`.page-header`）底部自带 `1px` 分隔线锚定；信息层级由贴地 `.card` 承载（中性 `1px` 边框 + 轻阴影），同类短指标优先合并为单张内部分隔数据条而非多张零散小卡；页面内多栏区块可自由使用 `.grid-2` / `.grid-3` / `.grid-4` / `.grid-2-1` 拉通铺满。
- **返回与页面头部位置铁律**：
  - **左上返回**：二级详情页或向导页的「返回」入口统一置于左上角（`.page-back` + `.btn.btn-ghost.btn-sm`），绝不放在右上角与行动按钮混排。
  - **右上行动**：`.page-header` 右侧仅放置当前页的行动按钮，且最多 1 个主按钮（`.btn-primary`）+ 1~2 个次要按钮（`.btn-outline`）。
- **表单与弹窗操作栏（`.form-actions`）**：统一右对齐，**取消/次要操作在左、主提交按钮（`.btn-primary`）在右**。
- **Tab 与模式切换铁律**：
  - 卡片内/视图内子面板切换统一使用 `.seg` 分段控件或下划线 `.tabs`，**禁止使用 `.btn-primary` 蓝色主按钮冒充 Tab 切换**，避免与下方提交主按钮抢视觉焦点。
- **列表与卡片点击交互**：可进入详情的列表行/卡片统一具备 `cursor: pointer` 与 `var(--mx-surface-subtle)` 悬浮反馈；行内操作按钮必须 `stopPropagation()` 防止误触整行跳转。
- **面向非技术用户优先**：默认展示清晰的业务语言与可视化预览，底层技术参数、JSON、原始脚本与工程规范必须放入 `<details>` 折叠区或次级 Tab。
- **严禁无意义的说明性信息（文案克制铁律）**：页面上**禁止**出现解释产品理念、教用户怎么操作、重复页面/区块标题含义的副标题（如“说出你的产品想法，AI 会先帮你…”“无需自备服务器…”“日常使用无需修改此页…”“非必要无需展开”等）。界面必须依靠清晰布局、简短控件标签与真实状态数据自解释，仅保留必要操作文案、简短占位符与真实错误/状态反馈。

## 4. 企业级交互完整度

- **四态齐全**：所有异步列表与详情区域必须提供明确的加载态（`.skeleton` 或 loading 提示）、空列表引导（`<mx-empty-state>`）、报错提示与操作反馈（`appState.showToast(...)`）。
- **破坏性操作二次确认**：删除、撤销、停用、回滚、覆盖等不可逆或高风险操作，**必须**先调用 `await appState.confirm({ ..., tone: 'danger' })` 获得用户确认后再执行。
- **防重复提交**：所有写操作按钮在异步执行期间必须绑定 `?disabled=${this.busy}` 并切换进行中文案。
- **实时检视入口**：可通过 `/dev/components` 随时检视全部视觉 Token、按钮、徽章、空态与确认弹窗规范。
