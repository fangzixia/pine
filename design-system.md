# Pine 平台企业级 UI 与交互设计规范（Design System）

> 本文档是 Pine 控制面前端（`web/`）的唯一权威视觉、组件与模板契约。所有页面开发、组件新增与重构必须严格遵守：以深海蓝、暖金与松青品牌基因为底色，坚持「85% 中性面 + 克制语义色 + 标准紧凑密度 + 强组件/模板约束」，彻底杜绝散落色值、控件乱用、巨型空白选择卡与宽屏失控表单。

---

## 1. 六维视觉标尺（`web/src/styles/tokens.css`）

严禁在 `views/` 或 `components/` 中硬编码业务主题色、魔法间距或随意 `z-index`，所有样式必须引用以下标准 Token（明暗双模式自动适配 `:root` 与 `[data-theme='dark']`）：

### 1.1 色彩纪律（Color）
- **中性表面（占 85% 面积）**：`--pine-bg`（工作区通栏素底）、`--pine-sidebar-bg`（侧边栏）、`--pine-topbar-bg`（毛玻璃顶栏）、`--pine-surface`（主表面/卡片）、`--pine-surface-subtle`（次级区块/表头）、`--pine-surface-muted`（轨道/弱强调）、`--pine-surface-hover`（悬浮态）。
- **边框层级**：`--pine-border`（常规边框）、`--pine-border-subtle`（内部分隔线）、`--pine-border-strong`（强调/输入框悬浮边框）。
- **文字对比阶梯（严格由深到浅，满足 WCAG AA）**：`--pine-text`（主文字）→ `--pine-text-secondary`（正文次级）→ `--pine-text-muted`（辅助说明/表头）→ `--pine-text-faint`（占位符/时间/弱元信息）。
- **品牌与 AI 强调**：
  - 深海蓝（唯一主交互色）：`--pine-primary` / `--pine-primary-bright` / `--pine-primary-solid` / `--pine-primary-soft` / `--pine-primary-border`
  - 暖金（品牌点缀与高优/待验收强调）：`--pine-gold` / `--pine-gold-vivid` / `--pine-gold-soft` / `--pine-gold-border`
  - 松青（严格限定于 AI 运行与智能语义）：`--pine-ai` / `--pine-ai-vivid` / `--pine-ai-soft` / `--pine-ai-border`
- **状态语义色（只表状态，不作装饰）**：`--pine-success`、`--pine-info`、`--pine-warning`、`--pine-danger` 及其 `-soft` / `-border` 变体。

### 1.2 空间与密度标尺（Spacing & Layout）
- **4px 基准网格**：`--pine-space-1`（`4px`）→ `--pine-space-2`（`8px`）→ `--pine-space-3`（`12px`）→ `--pine-space-4`（`16px`）→ `--pine-space-5`（`20px`）→ `--pine-space-6`（`24px`）→ `--pine-space-8`（`32px`）。
- **混合分层宽度原则**：
  - **仪表盘与列表页**：通栏自适应（充分利用宽屏展现指标、图表与多列表格），表格标准行高 `42px`（紧凑 `36px`）。
  - **配置页、表单页与向导页**：严禁在宽屏下拉满整行；配置页内容区限宽 `--pine-content-narrow`（`840px`），向导页表单区限宽 `--pine-content-medium`（`980px`）。
- **输入控件按语义限宽**：短字段（端口/数字/版本号）`--pine-field-sm`（`200px`），常规单行输入（名称/标识/邮箱）`--pine-field-md`（`420px`），URL/连接串/多行文本最大 `--pine-field-lg`（`640px`）或容器 `100%`（仅在已限宽的表单容器内）。

### 1.3 字阶与数字（Typography）
- 主字体 `--pine-font-sans`，代码/路径/分支/日志/密钥统一 `--pine-font-mono`。
- **6 级字阶**：`--pine-text-xl`（`20px` 页面标题） / `--pine-text-lg`（`15px` 区块标题） / `--pine-text-md`（`14px` 卡片标题） / `--pine-text-base`（`13.5px` 标准正文） / `--pine-text-sm`（`12px` 表头/标签/辅助信息） / `--pine-text-xs`（`11px` 徽章计数/微标）。
- 所有数字、金额、Token、时长、百分比、版本号强制 `.tnum`（`tabular-nums`）。

### 1.4 控件高度、圆角、层级与动效
- **三档控件高度**：`--pine-control-sm`（`28px` 行内/表格紧凑动作）、`--pine-control-md`（`34px` 默认按钮/输入/分段控件）、`--pine-control-lg`（`40px` 登录/向导主操作）。同行控件必须保持同一高度档位。
- **圆角**：`--pine-radius-xs`（`4px` 复选框）、`--pine-radius-sm`（`6px` 标签/分段项）、`--pine-radius-md`（`8px` 按钮/输入框/选项块）、`--pine-radius-lg`（`12px` 卡片/弹窗）、`--pine-radius-full`（`9999px` 徽章/开关）。
- **Z-index 阶梯**：`--pine-z-base` (`0`) → `--pine-z-sticky` (`20`) → `--pine-z-sidebar` (`30`) → `--pine-z-popover` (`50`) → `--pine-z-drawer` (`60`) → `--pine-z-modal` (`70`) → `--pine-z-toast` (`80`)。
- **动效**：`--pine-ease`、`--pine-dur-fast` (`140ms`)、`--pine-dur-base` (`180ms`)、`--pine-dur-slow` (`240ms`)，并自动尊重 `prefers-reduced-motion: reduce`。

---

## 2. 控件语义与交互硬契约

### 2.1 数据录入控件边界（严禁乱用）
- **单行 `<input>`**：仅限短单行值（名称、标识、邮箱、域名、端口、单行搜索、单行 Key/URL）。
- **多行 `<textarea>`**：所有描述、备注、变更/删除/创建/审计原因、部署说明、约束偏好、私钥/证书、脚本、多行 `.env` **必须使用 `<textarea>`**，禁止使用单行 `<input>`。
- **布尔切换与勾选**：
  - 功能启停/开关类布尔项 → `<pine-switch>`；
  - 表单多选/表格行选/权限矩阵勾选 → `<pine-checkbox>`；
  - **严禁在视图中裸写浏览器原生 `<input type="checkbox">` 或 `<input type="radio">`**。
- **表单五态**：默认、聚焦（品牌描边 + 轻聚焦环）、校验失败（红框 + 字段下方 `<pine-form-field>` 报错文案）、禁用、只读。

### 2.2 三级选择控件体系（彻底废弃通栏巨型选择卡片）
1. **纯文字 2~4 选 1**（项目类型、资源来源、视图切换、时间范围）→ `<pine-segmented>`（高 `34px`，宽度随内容自适应，绝不撑满整行）。
2. **需带图标或 1 行关键标签的 2~4 选 1**（代码仓库接入方式、代码托管平台、部署目标、主题外观）→ `<pine-option-group>`（紧凑横向选项块：单块宽度 `210–256px`、高度 `54–62px`，左图标 + 标题/精简元标签 + 右勾选，选中态 `1.5px` 深海蓝描边 + 轻底色，无夸张外发光）。
3. **5 项以上或动态列表**（远端分支、组织、角色、资源类型）→ `<select class="select">`。
- **铁律**：严禁使用 `.btn-primary` 冒充单选切换或 Tab；严禁把 2 个选项拉成占满整行的巨型卡片。

### 2.3 浮层与操作分层
- **高危确认**（删除、停用、撤销、回滚、覆盖）：必须调用 `await appState.confirm({ ..., tone: 'danger' })`，禁止原生 `window.confirm` / `alert`。
- **短新建 / 批量导入（≤5 字段）**：统一使用 `<pine-modal>`。
- **列表项详情查看与复杂编辑**：统一使用右侧 `<pine-drawer>`（保留列表上下文，取代在表格上方展开大块内联表单的做法）。
- **操作按钮纪律**：每屏/每个页头最多 1 个 `.btn-primary`；表单与弹窗底栏（`.form-actions`）统一右对齐，次要操作在左、主操作在右；异步提交期间必须绑定 `?disabled` 并切换进行中文案。
- **文案克制铁律**：页面禁止出现解释产品理念、教用户怎么用或重复标题含义的无意义副标题与宽慰提示，依靠结构、标签与真实数据自解释。

---

## 3. 底层 UI 组件库（`web/src/components/ui/`）

基础组件严禁直接调用 `api/`，由 `web/src/components/ui/index.ts` 统一导出：

| 组件 | 职责与核心能力 |
| --- | --- |
| `<pine-page-header>` | 统一页面头部（左上返回入口、页面标题、状态徽章槽、右侧行动按钮槽） |
| `<pine-tabs>` | 统一页面/区块级下划线标签页（支持计数徽章、图标、键盘左右切换） |
| `<pine-segmented>` | 紧凑分段控制器（纯文字 2~4 选 1，支持 `sm`/`md` 尺寸） |
| `<pine-option-group>` | 紧凑横向选项卡组（带图标与精简元标签的 2~4 选 1，定宽不膨胀） |
| `<pine-form-field>` | 统一表单字段容器（标签、必填标、右侧辅助槽、错误提示、帮助提示、语义宽度） |
| `<pine-switch>` | 统一开关控件（带标签、禁用态与完整 `role="switch"` 无障碍语义） |
| `<pine-checkbox>` | 统一复选框控件（支持勾选、半选 `indeterminate` 与禁用态） |
| `<pine-modal>` | 统一居中弹窗（Esc/遮罩关闭、标题栏、滚动内容区、底栏 `.form-actions` 槽） |
| `<pine-drawer>` | 统一右侧抽屉（`sm`/`md`/`lg` 宽度档位、不打断列表上下文的详情与编辑容器） |
| `<pine-alert>` | 统一行内状态提示条（`info` / `success` / `warning` / `danger` / `ai`） |
| `<pine-stat-card>` | 统一 KPI 指标卡片（标题、大号 `tnum` 数值、趋势/辅助元信息、可选点击态） |
| `<pine-filter-bar>` | 统一列表筛选工具栏（搜索框 + 筛选槽 + 右侧工具槽 + 选中项批量操作条） |
| `<pine-data-table>` | 统一企业级数据表格容器（骨架加载态、空态、行选与操作列右对齐规范） |
| `<pine-pagination>` | 统一分页器（总条数、页码切换、上下页禁用控制） |
| `<pine-kv-list>` | 统一键值对元信息列表（用于抽屉详情、向导配置清单与状态摘要） |
| `<pine-markdown>` | 统一安全 Markdown 渲染组件（基于 `marked` + `DOMPurify`，支持完整 GFM、表格滚动、任务清单与代码块复制） |
| `<pine-date-range-picker>` | 紧凑胶囊式日期范围选择浮层（点击日期胶囊展开单月日历，两次点击起止日期自动收起并派发变更事件） |

---

## 4. 五套标准页面模板（`web/src/components/templates/`）

所有业务视图必须归属并复用以下 5 套页面骨架之一（由 `web/src/components/templates/index.ts` 统一导出）：

| 模板 | 结构契约 | 适用页面 |
| --- | --- | --- |
| `<pine-dashboard-layout>` | 页头 + KPI 指标行 + 主次双栏可视化区 + 待办/动态区 | 工作台、项目总览、用量统计 |
| `<pine-list-layout>` | 页头 + 可选 KPI 汇总条 + 筛选工具栏 + 数据表格/网格 + 分页 + 抽屉/弹窗槽 | 项目列表、需求列表、平台管理、上线发布、任务中心 |
| `<pine-settings-layout>` | 页头 + 左侧固定分组导航（`184px`）+ 右侧限宽（`840px`）单模块表单区 + 底部吸顶保存栏槽 | 项目高级设置、系统设置、账号中心 |
| `<pine-wizard-layout>` | 左上返回 + 页头 + 步骤指示条 + 限宽主表单区 + 右侧实时摘要轨 + 底部吸顶步骤条 | 新建项目向导 |
| `<pine-detail-layout>` | 左上返回 + 状态与操作抬头 + 主工作区/辅助轨（支持单栏或双栏切换） | 需求与真实验收详情 |

---

## 5. 壳层骨架与活体规范站

- **统一稳定可折叠侧边栏 + 右上角用户菜单 + 项目顶部横向 Sticky 子导航**：左侧主航道 `232px ↔ 62px` 可折叠，底部自然留白，不随进入项目而消失；账号信息、账号管理、组织与系统设置与退出登录统一收敛于顶栏右上角用户菜单（与搜索、通知、明暗切换并排对齐）；进入项目后顶部展示横向 Sticky 子导航（`cli` / `desktop` 自动隐藏「上线发布」）；不提供全局悬浮球（FAB）。
- **活体规范站（`/dev/components`）**：集中展示 6 维 Token、全部基础组件交互态、5 套页面模板与明暗双模式切换，作为开发与视觉验收的唯一实时基准。
