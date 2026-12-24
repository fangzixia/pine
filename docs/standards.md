# Matrix 工程与设计系统规范（Engineering & Design System Standards）

本文档是 Matrix 项目的权威工程与设计规范，适用于所有人工开发者与 AI 编码代理。

## 1. Go 1.27 后端规范

- **版本与现代语法红线**：`go.mod` 锁定 `go 1.27`。严禁使用过时写法或废弃包：
  - 使用 `any` 替代 `interface{}`；禁用 `io/ioutil`。
  - 统一使用 `gin-gonic/gin` 路由与中间件链（`internal/server/middleware.go`），**禁止**回退到手写 `ServeMux`、`wrap` 或散落的路由级角色判断。
  - 所有租户路由必须通过 `s.api(pattern, perm, handler)` 注册并显式声明 `internal/authz/catalog.go` 中的权限点常量；仅登录路由用 `s.authOnly`，公开入口用 `s.public`/`s.raw`（新增必须经评审并登记白名单），平台管理员路由用 `s.adminAPI`（仅校验 `system_admin`，不要求组织成员关系）。
  - 权限决策统一走 `internal/authz.Service`（Casbin `SyncedEnforcer`，角色继承 `owner -> admin -> member`，策略持久化于 DB 并支持热更新、版本乐观锁、修订快照回滚）；处理函数内部禁止再做 `role == "admin"` 之类的字符串比较，确需角色不变量时使用 `internal/domain/roles.go` 的表驱动函数。
  - 优先使用 `for range n`、`slices` / `maps` 标准库、`min` / `max` / `clear`、`sync.WaitGroup.Go`、`log/slog`、`strings.SplitSeq`、`errors.AsType`、`errors.Join`。
- **Effective Go（`https://go.dev/doc/effective_go`）与领域命名红线**：
  - **格式化**：所有 Go 源码提交前必须通过 `gofmt -l cmd internal tests` 零差异检查。
  - **命名与实际职责对齐**：文件、包、类型与函数必须以**业务领域职责**命名，严禁以开发排期/阶段（如 `roadmap_p1_p2`）命名；新包严禁遮蔽 Go 标准库包名（如 `testing`、`http`、`errors`）；导出标识符不得与包名口吃重复（如 `gate.GateRunner` 应简化为 `gate.Runner` 或 `testgate.Gate`）；单方法接口以 `-er` 结尾。
  - **接收者与控制流**：同一类型的全部方法必须使用一致且简短（1–2 字母）的接收者名，禁用 `this`/`self`；`if` 分支以 `return`/`break`/`continue` 结尾时必须省略多余的 `else`。
  - **空白标识符与错误处理**：禁止在提交代码中残留 `var _ = pkg.Sym` 等临时屏蔽未用导入的占位符（编译期接口实现断言 `var _ Interface = (*Impl)(nil)` 除外）；库代码禁止调用 `panic`；错误信息不以句号/感叹号结尾。
- **包组织（Feature-sliced 领域分包）**：
  - `cmd/matrix`：仅负责配置加载、依赖装配、HTTP 启动与信号优雅退出，不写业务逻辑。
  - `internal/<domain>/`：按业务域分包（`auth`、`billing`、`domain`、`gitops`、`sandbox`、`preview`、`llm`、`agent`、`testgate`、`pipeline`、`deploy`、`queue`），接口定义在消费侧且保持小巧。
  - `internal/server/`：集中处理路由、参数解析校验、统一响应/错误编码与 SSE 推送。
  - 严禁包级可变全局变量与隐式 `init()` 副作用。
- **Context、错误与日志**：
  - 所有数据库、文件、网络、沙箱与子进程函数首个参数必须为 `ctx context.Context`。
  - 底层错误使用 `fmt.Errorf("上下文: %w", err)` 包装；领域错误返回结构化 `AppError`（含 `Code`、`HTTPStatus`、`Message`、`Details`、`Err`）。
  - 统一使用 `log/slog` 结构化日志，请求链附带 `request_id`、`organization_id`、`user_id`。

## 2. REST API 契约

- **统一信封**：
  - 成功：`{ "data": ..., "meta": { "request_id": "...", "next_cursor": "..." } }`（无内容删除可返回 `204`）。
  - 失败：`{ "error": { "code": "...", "message": "...", "details": ..., "request_id": "..." } }`。
- **命名与分页**：请求/响应 JSON 字段统一 `snake_case`；列表统一使用基于 UUIDv7 的游标分页（`?cursor=<uuid>&limit=20`）。
- **鉴权与权限契约**：
  - 新增或修改接口必须同步在路由处声明权限点，并确保 `internal/server/routes_coverage_test.go` 通过（未声明权限的新路由会直接导致测试失败）。
  - `/auth/me` 返回 `permissions` 与 `authz_version` 仅供前端控制界面显隐；后端始终按 `RequireAuth -> RequirePermission` 链强制校验，前端隐藏不等于鉴权。
  - 平台管理接口统一位于 `/api/v1/admin/*`，只返回组织/用户元数据与统计，不暴露租户项目、需求与密钥内容；所有平台级写操作写入不可变 `platform_audit_logs`。
  - 统一错误码：`ORG_SUSPENDED`（403，组织停用）、`AUTHZ_VERSION_CONFLICT`（409，权限矩阵并发冲突）、`HIGH_RISK_CHANGE_CONFIRM_REQUIRED`（422，高风险权限变更需 `confirm=true`）、`LAST_SYSTEM_ADMIN`（422，最后一名系统管理员不可降级）。

## 3. UI 视觉与交互规范

- **品牌与图标资产**：平台品牌图标统一来自 `web/public/`（`favicon.ico`、各尺寸 `favicon-*.png`、`apple-touch-icon.png`、`maskable-512x512.png` 与 `matrix-icon.png`），`index.html` 绑定 favicon、Apple Touch Icon 与 `site.webmanifest`；应用内品牌标识统一通过 `mxIcon('logo', size)` 渲染 `/matrix-icon.png`，禁止另画或硬编码旧版 Logo；主题色 `theme-color` 为品牌深海蓝 `#0d2237`。
- **视觉基准**：严格以根目录 `design-system.md` 与 `web/src/styles/tokens.css`（Studio Light / Dark 双主题）为唯一权威基准：
  - 品牌主色为深海蓝（`--mx-primary`，`#1f5a8a`），品牌点缀为暖金（`--mx-gold`），松青用于 AI 运行态（`--mx-ai`，`#1a6b60`），状态语义使用 `--mx-success` / `--mx-warning` / `--mx-info` / `--mx-danger`；与 `design-system.md` 和 `tokens.css` 保持单一权威一致。
  - 严禁硬编码散落色值；严禁在页面上出现无意义的说明性信息（如解释产品理念、教用户怎么操作、重复标题含义的副标题或宽慰式长提示），界面必须通过结构、控件标签与真实数据自解释。
  - 高对比深色 `LogViewer`（`--mx-terminal-bg`）在亮/暗主题下均保持深色；`mx-self-test-card`、`mx-status-stepper` 与 `mx-device-preview` 全站复用。
  - 全局 `tabular-nums`，命令/路径/版本/耗时使用 `--mx-font-mono`。
- **交互规范**：
  - URL 驱动页面 Tab、筛选条件与视图模式；`Ctrl/Cmd + K` 命令面板支持跨项目直达。
  - 首屏骨架屏防跳动、空列表 `EmptyState` 引导、提交按钮 Loading 防重；SSE 日志流默认自动贴底，手动上滑暂停并浮出「回到底部」。
  - 表单提交时统一校验并回显服务端字段错误；长表单使用底部通栏操作条，设置页使用居中悬浮 `StickySaveBar`；删除与回滚采用轻量「确认 / 取消」弹窗，驳回验收必须填写反馈。
  - 需求看板禁止拖拽改状态；核心路径（SQL 迁移、加密、执行器、部署守卫）改动在验收页置顶提示。
  - 轻反馈用 3s Toast，阻断异常用页顶 Banner；简单确认/新建用居中 Modal，环境/资源编辑与 AI 助手用右侧 Drawer。

## 4. Lit 3 + TypeScript 前端规范

- `tsconfig.json` 开启 `strict: true` 与 `noUncheckedIndexedAccess: true`，禁止使用 `any`。
- 所有自定义组件统一 `mx-` 前缀与 Shadow DOM `static styles`，颜色/间距/阴影/字体变量统一引用 `--mx-*`。
- `web/src/components/` 纯展示组件仅通过属性与 `CustomEvent` 通信，不直接调用 `api/`；`web/src/views/` 负责衔接状态与接口。

## 5. PostgreSQL 数据库规范

- 表名 `snake_case` 复数、列名 `snake_case` 单数；主键统一 UUIDv7；时间戳统一 `TIMESTAMPTZ`；金额/额度统一 `BIGINT`（`*_micros`）。
- 所有租户表显式持有 `organization_id`；核心配置表支持 `deleted_at` 软删除与部分唯一索引。
- 核心表与业务字段（含枚举值含义）需编写 PostgreSQL `COMMENT ON` 中文注释；采用仅向前兼容的版本化迁移。
- 权限相关表：`users.platform_role`、`organizations.status/suspended_reason`、`authz_permissions`、`authz_roles`、`role_permissions`（仅直接授权）、`authz_meta`（策略版本乐观锁）、`authz_policy_revisions`（快照）、`platform_audit_logs`（不可变触发器）；权限目录由代码声明、启动时同步，首次初始化才写入默认授权，后续不得覆盖管理端修改。

## 6. 注释、测试与提交规范

- **中文注释**：Go 包与导出符号编写标准 GoDoc 中文注释（以标识符开头）；TS 组件/属性/事件/API 编写简洁中文 JSDoc；复杂状态机、并发与安全逻辑补充「为什么」行内中文注释。
- **测试**：Go 优先采用表驱动单测并通过 `go test ./cmd/... ./internal/... ./tests/...`（支持 CGO 的环境加 `-race`）；`tests/baseline/` 基线测试受保护。权限相关改动必须同时覆盖：领域不变量单测（`internal/domain`）、Casbin 决策与策略/回滚单测（`internal/authz`）、多角色越权与平台管理集成测试（`internal/server/authz_admin_test.go`）以及路由权限覆盖测试（`internal/server/routes_coverage_test.go`）。
- **提交**：遵循 Conventional Commits（`feat|fix|refactor|docs|test|chore(scope): 描述`）。

## 7. AI 智能体与提示词设计规范

- **目标驱动、不限制具体行为**：除明确的安全底线与角色职责边界（如密钥隔离、检建分离不写业务源码）外，严禁在 Prompt 中手把手规定固定工作步骤、工具调用顺序或不必要的命令/行为限制，把探索、规划、实现与验证路径的决策权完整交还给智能体。
- **只描述现实与期望，严禁编造假场景**：Prompt 与工具说明仅陈述当前项目的**客观现实上下文**（需求、约束、已有产物、运行环境与证据）及**期望达成的最终结果**，严禁编造虚构或假设的具体业务场景举例，避免误导模型或窄化其通用能力。
