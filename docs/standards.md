# Matrix 工程与设计系统规范（Engineering & Design System Standards）

本文档是 Matrix 项目的权威工程与设计规范，适用于所有人工开发者与 AI 编码代理。

## 1. Go 1.27 后端规范

- **版本与现代语法红线**：`go.mod` 锁定 `go 1.27`。严禁使用过时写法或废弃包：
  - 使用 `any` 替代 `interface{}`；禁用 `io/ioutil`。
  - 使用标准库增强 `net/http.ServeMux`（如 `GET /api/v1/projects/{id}`），不引入第三方路由框架。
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

## 3. UI 视觉与交互规范

- **视觉基准**：严格以 `design/`（精致亮色工作室风格，支持暗色切换）为基准：
  - 品牌强调色为靛蓝 `#4F46E5`，AI 运行态使用紫罗兰 `#7C3AED`，状态语义使用翠绿/琥珀/天蓝/珊瑚红/中性灰。
  - 第三方资源（GitHub、Docker、PostgreSQL、Redis、MinIO）使用中性白灰 `BrandTile`；平台业务概念使用彩色浅渐变 `Tile`。
  - 高对比深色 `LogViewer`（`#0C0C10`）在亮/暗主题下均保持深色；5 步发光编号 `StatusStepper` 与 `DevicePreview` 全站复用。
  - 全局 `tabular-nums`，命令/路径/分支/版本/变量名/耗时统一使用 `JetBrains Mono`。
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

## 6. 注释、测试与提交规范

- **中文注释**：Go 包与导出符号编写标准 GoDoc 中文注释（以标识符开头）；TS 组件/属性/事件/API 编写简洁中文 JSDoc；复杂状态机、并发与安全逻辑补充「为什么」行内中文注释。
- **测试**：Go 优先采用表驱动单测并通过 `go test -race ./...`；`tests/baseline/` 基线测试受保护。
- **提交**：遵循 Conventional Commits（`feat|fix|refactor|docs|test|chore(scope): 描述`）。
