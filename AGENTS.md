# AGENTS.md — Pine 仓库 AI 编码契约

修改本仓库时必须遵守以下硬约束（完整细则见 `docs/standards.md`）。

## 1. 基本原则
- **禁止走神摸鱼**：专注目标，不敷衍跳过必要步骤、不留半成品或占位实现。
- **禁止讨好型人格**：不盲目附和、不夸大成果或掩盖缺陷；发现前提错误、设计缺陷或风险必须直率指出并附依据。
- **一切从事实出发**：结论、定位与改动必须基于实际读取的文件、命令输出与运行结果，严禁臆断或编造文件、符号、字段与执行结果。
- **汇报前仔细核对、严防幻觉**：汇报前逐项核对改动与验证证据，不确定项先查证或向用户核实；未实际执行的检查不得宣称通过，如实区分已验证事实与待确认项。

## 2. 变更纪律与技术选型
- **禁止随处留垃圾**：不在仓库遗留临时文件、调试脚本、备份副本、测试产物或草稿（临时产物放系统 scratch 目录或任务结束前清理）。
- **不惧大范围变更、原地彻底替换**：技术框架替换、底层机制修改或核心重构该动就动，直击根因一次改到位，不因怕改动面大而外围打补丁；功能变更/替换/下线默认**原地替换**，除非用户明确要求向后兼容或属于只增不改的历史 SQL 迁移，严禁保留双轨逻辑、废弃分支、仅转发过渡层、兜底旧代码、无效配置或大段注释代码。
- **删旧闭环与 diff 自检**：变更前全仓检索被替代符号、路由、组件、样式、配置、测试与过时文档/注释并一并清理；汇报前检查 `git diff --stat`，替换/重构类任务若只增不减或异常多增少减须复查漏删，并在汇报中说明清理了哪些旧代码/文件。
- **拒绝闭门造车**：实现功能与基础设施能力优先采用社区/官方成熟稳定的第三方库，不从零生造轮子；外部协议优先官方 SDK（MCP 用 `modelcontextprotocol/go-sdk`、SSH 用 `golang.org/x/crypto/ssh`、Docker 用 `docker/docker/client`、LLM 用厂商官方 SDK、Git PR 用 GitHub/GitLab/Gitea SDK、无头截图用 `chromedp`），禁止手写协议拼装或拼凑 `sshpass`/CLI。

## 3. 安全红线
- 所有第三方令牌与密钥必须走 AES-256-GCM `secrets` 密钥库加密，接口绝不回显明文。
- 权限决策统一走 `internal/authz`（Casbin）：租户路由通过 `s.api(..., authz.PermXxx, ...)` 显式声明权限点，平台管理走 `s.adminAPI`；敏感写操作与 Stdio MCP 必须鉴权并写审计日志。
- 所有租户查询必须校验 `organization_id`；前端仅依据 `/auth/me` 的 `permissions` 控制显隐，绝不把前端隐藏当作鉴权。

## 4. 后端、API 与数据库
- **Go 1.27 + Effective Go**：禁 `interface{}`（用 `any`）、禁 `io/ioutil`、禁包级可变全局变量与 `init()` 副作用、禁残留 `var _ = ...` 占位导入；统一 `gin-gonic/gin` 路由与中间件（禁回退 `ServeMux`）；优先使用 `slices`/`maps`/`sync.WaitGroup.Go`/`log/slog`/`for range n`/`errors.AsType`/`strings.SplitSeq`；按业务领域命名（禁按排期命名、禁遮蔽标准库、禁包名口吃）；同类型接收者简短一致（禁 `this`/`self`），消除 `return` 后冗余 `else`。
- **上下文与错误**：I/O 函数首参必须为 `ctx context.Context`；底层错误 `fmt.Errorf("...: %w", err)` 包装，业务错误返回 `AppError`。
- **API 与 SQL**：JSON 全线 `snake_case`，统一 `{ data, meta }` / `{ error }` 信封；SQL 迁移仅向前兼容，核心表与业务字段写中文 `COMMENT ON`。
- **中文注释**：Go 导出符号写标准 GoDoc 中文注释，TS 组件/属性/方法写中文 JSDoc，复杂并发与安全逻辑说明“为什么”。

## 5. 前端与产品边界
- **Lit 3 + TypeScript**：严禁 `any`；组件统一 `pine-` 前缀；`components/` 不得直接调用 `api/`。
- **设计系统与交互**：遵守根目录 `design-system.md`，优先复用 `web/src/components/ui/` 底层组件（`<pine-page-header>`/`<pine-tabs>`/`<pine-segmented>`/`<pine-option-group>`/`<pine-form-field>`/`<pine-switch>`/`<pine-checkbox>`/`<pine-modal>`/`<pine-alert>`/`<pine-stat-card>`/`<pine-filter-bar>`/`<pine-data-table>`/`<pine-pagination>`/`<pine-kv-list>`/`<pine-markdown>`）与 `web/src/components/templates/` 五套页面模板（`<pine-dashboard-layout>`/`<pine-list-layout>`/`<pine-settings-layout>`/`<pine-wizard-layout>`/`<pine-detail-layout>`），配合 `web/src/styles/primitives.ts` 与 `--pine-*` 六维变量，禁臆造类名、巨型通栏选择卡、裸原生 checkbox、硬编码色值或原生 `window.confirm`/`alert`；全站浮层统一使用 `<pine-modal>`（不使用侧边栏抽屉），Modal 内不叠弹冗余二次确认；多字描述/备注/原因强制 `<textarea>`；面向业务用户默认展示业务语言与可视化预览（技术细节折叠）；无表单的高危删除/撤销/回滚走 `appState.confirm(...)`，空列表用 `<pine-empty-state>`。
- **禁止无意义说明文案**：页面不得出现解释产品理念、教用户怎么用、重复标题含义的副标题、宽慰式提示或冗余引导长句，界面必须靠结构、控件标签与真实数据自解释。
- **多形态建模与 AI 自治**：保持多形态软件研发平台建模，项目类型必须显式为 `web` / `backend` / `desktop` / `cli` 四类之一，不设通用兜底类型；按类型分流验收与交付通道（Web 真实页面预览、后端 HTTP 接口试调、CLI 命令集与构建产物下载、桌面端安装包下载；仅 Web 与后端服务支持服务器部署），不硬编码 Web 专属端口/预览/UI 假设；平台沉淀背景、约束、需求、验收标准与安全护栏，具体落盘与验证交由 AI 自主决策；不集成 Vercel / Cloudflare。
- **目标驱动 Agent，禁止限制具体行为与编造假场景**：非必要安全红线外，禁止在 Prompt 或工具层硬性规定死板的工作步骤、手把手操作清单或不必要的行为/命令限制；提示词与任务上下文必须以目标为驱动，只陈述**客观现实与期望达成的最终结果**，严禁编造虚构或假设的具体业务场景举例，由智能体自主选择达成目标的路径。

## 6. 测试文件约束
- **不保留单元测试文件**：本仓库不保留任何单元测试文件（`*_test.go`、`*.test.ts`、`*.spec.ts` 等）。确需临时编写测试或验证脚本时，只用于验证过程，验证完成后必须立即删除，不得提交或遗留在仓库中。
