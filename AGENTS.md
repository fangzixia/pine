# AGENTS.md — Matrix 仓库 AI 编码契约

修改本仓库代码时，必须严格遵守以下规则（完整细则见 `docs/standards.md`）：

1. **Go 1.27 现代语法与 Effective Go（`https://go.dev/doc/effective_go`）**：严格遵守 Effective Go 与 Go 1.27 现代语法。禁止 `interface{}`（用 `any`）、禁止 `io/ioutil`、禁止三方 HTTP 路由（用 `net/http.ServeMux` 方法+路径参数）；优先使用 `slices`、`maps`、`sync.WaitGroup.Go`、`log/slog`、`for range n`、`errors.AsType`、`strings.SplitSeq`；必须保持 `gofmt` 零差异；按业务领域命名文件、包与符号（禁止按阶段/排期命名，禁止遮蔽 Go 标准库包名，禁止包名口吃如 `foo.FooBar`）；同一类型方法接收者命名保持一致（简短 1-2 字母，禁用 `this`/`self`）；消除 `return` 后的冗余 `else`；禁止残留 `var _ = ...` 临时导入占位符。
2. **Go 分层与错误/上下文**：所有 I/O 函数首个参数必须是 `ctx context.Context`；底层错误用 `fmt.Errorf("...: %w", err)` 包装；业务错误返回 `AppError`；禁止包级可变全局变量与 `init()` 副作用；所有租户查询必须校验 `organization_id`。
3. **API 与数据库**：JSON 字段全线 `snake_case`，统一 `{ data, meta }` / `{ error }` 信封；SQL 迁移仅向前兼容，核心表与业务字段写中文 `COMMENT ON`。
4. **官方 SDK 与凭证安全红线**：外部协议与基础设施优先使用成熟官方 SDK（MCP 用 `modelcontextprotocol/go-sdk`、SSH 用 `golang.org/x/crypto/ssh`、Docker 用 `docker/docker/client`、LLM 用厂商官方 SDK、Git PR 用 GitHub/GitLab/Gitea SDK、无头截图用 `chromedp`），禁止手写协议拼装或拼凑 `sshpass`/CLI；所有第三方令牌与密钥必须走 AES-256-GCM `secrets` 密钥库加密，接口绝不回显明文；敏感写操作与 Stdio MCP 必须通过 RBAC 角色校验并写审计日志。
5. **Lit 3 + TypeScript 与产品体验**：`strict` + `noUncheckedIndexedAccess`，严禁 `any`；组件统一 `mx-` 前缀，**必须遵守根目录 `design-system.md` 并复用 `web/src/styles/primitives.ts` 中已导出的 `.card`/`.btn`/`.input`/`.select`/`.textarea`/`.badge`/`.tabs-bar` 与 `--mx-*` 变量**（禁止臆造不存在类名、硬编码散落色值或使用原生 `window.confirm`/`alert`）；`components/` 不得直接调用 `api/`；面向产品/业务用户默认展示业务语言与可视化预览（技术细节折叠），删除/撤销/回滚必须通过 `appState.confirm(...)` 二次确认、空列表统一使用 `<mx-empty-state>`。
6. **中文注释**：Go 导出符号写标准 GoDoc 中文注释，TS 组件/属性/方法写中文 JSDoc，复杂并发与安全逻辑说明“为什么”。
7. **通用化边界与部署范围**：保持纯通用 Web 研发平台建模（路线图见 `docs/roadmap.md`），不引入针对平台自身的特化字段或文案；不集成 Vercel / Cloudflare。
8. **提交前必检**：`gofmt -l cmd internal tests`（必须输出为空）、`go vet ./cmd/... ./internal/... ./tests/...`、`go fix -diff ./cmd/... ./internal/... ./tests/...`、`go test -race ./cmd/... ./internal/... ./tests/...`（无 CGO 的 Windows 环境可用 `go test` 替代 `-race`）、`npm --prefix web run lint`、`npm --prefix web run typecheck`、`npm --prefix web run build`（避免 `./...` 误扫 `web/node_modules/`）。
