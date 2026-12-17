# AGENTS.md — Matrix 仓库 AI 编码契约

修改本仓库代码时，必须严格遵守以下规则（完整细则见 `docs/standards.md`）：

1. **Go 1.27 现代语法**：禁止 `interface{}`（用 `any`）、禁止 `io/ioutil`、禁止三方 HTTP 路由（用 `net/http.ServeMux` 方法+路径参数）。优先使用 `slices`、`maps`、`sync.WaitGroup.Go`、`log/slog`、`for range n`、`errors.AsType`、`strings.SplitSeq`。
2. **Go 分层与错误/上下文**：所有 I/O 函数首个参数必须是 `ctx context.Context`；底层错误用 `fmt.Errorf("...: %w", err)` 包装；业务错误返回 `AppError`；禁止包级可变全局变量与 `init()` 副作用；所有租户查询必须校验 `organization_id`。
3. **API 与数据库**：JSON 字段全线 `snake_case`，统一 `{ data, meta }` / `{ error }` 信封；SQL 迁移仅向前兼容，核心表与业务字段写中文 `COMMENT ON`。
4. **Lit 3 + TypeScript**：`strict` + `noUncheckedIndexedAccess`，严禁 `any`；组件统一 `mx-` 前缀并引用 `--mx-*` CSS 变量，禁止硬编码散落色值；`components/` 不得直接调用 `api/`。
5. **中文注释**：Go 导出符号写标准 GoDoc 中文注释，TS 组件/属性/方法写中文 JSDoc，复杂并发与安全逻辑说明“为什么”。
6. **通用化边界与部署范围**：保持纯通用 Web 研发平台建模，不引入针对平台自身的特化字段或文案；不集成 Vercel / Cloudflare。
7. **提交前必检**：`go vet ./...`、`go fix -diff ./...`、`go test -race ./...`、`npm --prefix web run lint`、`npm --prefix web run typecheck`、`npm --prefix web run build`。
