# Matrix — AI Web 应用研发与部署平台

Matrix 是一个面向团队的多租户 AI Web 应用研发、自动化门禁测试、隔离沙箱预览与蓝绿零停机部署平台。

## 技术架构

- **前端**：Lit 3 + TypeScript（严格模式）+ Vite，采用 `--mx-*` Studio Light / Dark 设计系统，编译产物通过 `embed.FS` 内嵌至 Go 服务二进制。
- **后端**：Go 1.27 模块化单体（`cmd/matrix`），基于标准库 `net/http.ServeMux` 方法+路径路由、`slog` 结构化日志、`pgxpool` 与 PostgreSQL `FOR UPDATE SKIP LOCKED` + `LISTEN/NOTIFY` 任务队列。
- **部署守护进程**：独立 Watchdog（`cmd/deployer`），负责外部反向代理流量分发、Blue/Green 槽位切换、健康检查与异常自动回滚。
- **部署模式**：支持 `deployer_bluegreen`（蓝绿守护进程）、`docker_local`（本机 Docker）与 `docker_ssh`（远程 SSH Docker）。

## 本地快速启动（无外部数据库亦可演示）

当未设置 `MATRIX_DATABASE_URL` 时，`cmd/matrix` 会自动使用内置的种子内存存储（`MemStore`）启动，开箱即可体验完整业务流与 SSE 实时日志。

```powershell
# 1. 构建前端产物（输出至 web/dist）
npm --prefix web install
npm --prefix web run build

# 2. 启动 Matrix 服务（默认监听 :8080）
go run ./cmd/matrix
```

访问 `http://127.0.0.1:8080`，演示账号：`demo@matrix.dev` / `matrix-demo-123`。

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
