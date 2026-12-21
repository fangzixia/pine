# Matrix — AI Web 应用研发与部署平台

Matrix 是一个面向团队的多租户 AI Web 应用研发、自动化门禁测试、隔离沙箱预览与容器部署平台。

## 技术架构

- **前端**：Lit 3 + TypeScript（严格模式）+ Vite，采用 `--mx-*` Studio Light / Dark 设计系统，编译产物通过 `embed.FS` 内嵌至 Go 服务二进制。
- **后端**：Go 1.27 模块化单体（`cmd/matrix`），基于标准库 `net/http.ServeMux` 方法+路径路由、`slog` 结构化日志、`pgxpool` 与 PostgreSQL `FOR UPDATE SKIP LOCKED` + `LISTEN/NOTIFY` 任务队列。
- **部署模式**：支持 `docker_local`（本机 Docker / 平台托管）与 `docker_ssh`（远程 SSH Docker）。

## 本地快速启动

`cmd/matrix` 启动时必须通过 `MATRIX_DATABASE_URL` 连接 PostgreSQL 数据库（不再支持内置内存演示模式）。

```powershell
# 1. 启动 PostgreSQL 数据库容器
docker compose -f deploy/docker-compose.yml up -d postgres

# 2. 构建前端产物（输出至 web/dist）
npm --prefix web install
npm --prefix web run build

# 3. 设置数据库连接并启动 Matrix 服务（默认监听 :8080）
$env:MATRIX_DATABASE_URL = "postgres://matrix:matrix_dev_password@127.0.0.1:5432/matrix?sslmode=disable"
$env:MATRIX_MASTER_KEY = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
go run ./cmd/matrix
```

访问 `http://127.0.0.1:8080`，默认初始账号：`yaoji@acme.dev` / `matrix2026`。

## 容器化部署

```bash
docker compose -f deploy/docker-compose.yml up --build -d
```

## 质量校验命令

```powershell
go vet ./...
go fix -diff ./...
go test -v ./...
npm --prefix web run lint
npm --prefix web run typecheck
npm --prefix web run build
```
