# Pine — 面向非技术用户的 SaaS 软件研发与验收平台

<img src="web/public/favicon-192x192.png" alt="" width="72" align="right" />

Pine 是一个 SaaS 化的软件研发 Web 工作台（面向软件研发领域深度优化的网页版 Codex），核心聚焦**需求对齐**与**自动化自测 + 真实验收**：
- **产品维度需求对齐**：支持从工作台或项目需求页自然语言提需求并上传多模态参考图与文档；全轮次需求均先进入只读深度代码感知的「AI 分析优化」阶段，结合真实代码库产出优化后业务需求说明、只读验收标准清单与待确认业务选择题，经确认后再进入 AI 编码，屏蔽底层技术参数。
- **自动化自测与真实验收**：零配置自动探测常见技术栈（Node/Go/Python/Rust/静态 Web）执行构建与自测；项目类型显式分为 Web 应用、后端服务 / API、桌面端应用、CLI 工具四类，按形态生成差异化起步工程与验收通道（Web 真实页面预览、后端 HTTP 接口试调、CLI 命令集试跑与构建产物下载、桌面端安装包下载），在隔离沙箱中启动真实应用服务进行预览与接口试跑，集成官方 `chromedp` 无头浏览器运行时体检与桌面/移动双端截图采集、AI 界面一致性体检（作为人工签核建议，不替代人工确认）、「指哪改哪」点选标注、免登录分享链接与一键重新自测（`POST /api/v1/requirements/{id}/retest`）。未配置真实 AI 模型时不会生成代码或伪造验收通过结论。

## 技术架构

- **前端**：Lit 3 + TypeScript（严格模式）+ Vite，采用 `--pine-*` Studio Light / Dark 设计系统，编译产物通过 `embed.FS` 内嵌至 Go 服务二进制。
- **后端**：Go 1.27 模块化单体（`cmd/pine`），基于 `gin-gonic/gin` 路由与中间件链、`casbin/casbin/v2`（嵌入式 `SyncedEnforcer`）权限决策器、`slog` 结构化日志、`pgxpool` 与 PostgreSQL `FOR UPDATE SKIP LOCKED` 原子领取任务队列（配合租约续期、租约过期回收与进程内唤醒信号，不再依赖内存队列或 `LISTEN/NOTIFY`）。
- **部署模式**：支持 `docker_local`（本机 Docker / 平台托管）与 `docker_ssh`（远程 SSH Docker）。

## 本地快速启动

`cmd/pine` 启动时必须通过 `PINE_DATABASE_URL` 连接 PostgreSQL 数据库（不再支持内置内存演示模式）。

```powershell
# 1. 启动 PostgreSQL 数据库容器
docker compose -f deploy/docker-compose.yml up -d postgres

# 2. 构建前端产物（输出至 web/dist）
npm --prefix web install
npm --prefix web run build

# 3. 设置数据库连接并启动服务（默认监听 :8080，默认使用 docker 隔离沙箱）
$env:PINE_DATABASE_URL = "postgres://pine:pine_dev_password@127.0.0.1:5432/pine?sslmode=disable"
$env:PINE_MASTER_KEY = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
$env:PINE_ENV = "development"
$env:PINE_SANDBOX_DRIVER = "docker"
go run ./cmd/pine
```

访问 `http://127.0.0.1:8080`。平台统一由管理员开户，不开放公开自助注册，也不内置任何默认管理员账号；首次部署请使用运维 CLI 引导创建首个系统管理员与初始组织，或对已有账号通过 `PINE_SYSTEM_ADMIN_EMAILS` / `pine admin grant` 授予平台管理权限：

```powershell
go run ./cmd/pine admin bootstrap --email admin@example.com --password "YourStrongPassword123" --org "默认组织" --slug default-org
```

### 关键环境变量

| 变量 | 说明 |
| --- | --- |
| `PINE_DATABASE_URL` | 必填，PostgreSQL 连接串 |
| `PINE_MASTER_KEY` | 必填，64 位十六进制（32 字节）AES-256-GCM 主密钥；缺失时启动失败 |
| `PINE_ENV` | `production`（默认）或 `development` |
| `PINE_SANDBOX_DRIVER` | `docker`（默认）或 `cloud`（远程云端沙箱，需同时配置 `PINE_CLOUD_SANDBOX_URL`） |
| `PINE_SANDBOX_APT_MIRROR` | 可选，构建沙箱镜像时替换 APT 软件源的镜像域名（默认 `mirrors.aliyun.com`）；设为 `official` 时使用官方源，不替换；`deploy/docker-compose.yml` 已显式设为 `official` |
| `PINE_CLOUD_SANDBOX_URL` / `PINE_CLOUD_SANDBOX_TOKEN` | 可选，远程云端沙箱网关地址与鉴权令牌（`PINE_SANDBOX_DRIVER=cloud` 时必填地址） |
| `PINE_DATA_DIR` | 业务持久化数据根目录（托管仓库、已发布静态应用、验收产物）；默认 Unix `/var/lib/pine`、Windows `%ProgramData%\Pine`，默认位置不可创建时回退用户主目录 `.pine` |
| `PINE_ENGINE_STANDARD_API_KEY` | 平台内置日常任务引擎（standard）密钥，可选 |
| `PINE_ENGINE_ENHANCED_API_KEY` | 平台内置复杂任务引擎（enhanced）密钥，可选 |
| `PINE_ENGINE_<CODE>_BASE_URL` / `_MODEL` | 覆盖对应内置引擎的接入地址或模型名，可选 |
| `PINE_ALLOW_PRIVATE_OUTBOUND` | 设为 `1` 时允许 LLM/MCP/Webhook 出站访问私网与回环地址（默认生产环境禁止，用于 SSRF 防护） |
| `PINE_SSH_KNOWN_HOSTS` | 可选，SSH 部署主机的 known_hosts 文件路径；配置后启用严格主机密钥校验 |
| `PINE_CADDY_ADMIN_URL` | 可选，Caddy Admin API 地址；域名验证通过后自动写入反向代理路由，删除域名时同步撤销 |
| `PINE_DOMAIN_CNAME_TARGET` | 可选，自定义域名 DNS 指引中展示的 CNAME 接入目标 |
| `PINE_SYSTEM_ADMIN_EMAILS` | 可选，逗号分隔的引导系统管理员邮箱列表；启动时对已存在账号幂等同步授予 `system_admin` |
| `PINE_PUBLIC_BASE_URL` | 可选，对外访问地址（默认 `http://localhost:8080`），用于拼接激活 / 重置密码邮件中的链接 |
| `PINE_SMTP_HOST` / `PINE_SMTP_PORT` | 可选，SMTP 主机与端口（默认 587，STARTTLS）；未配置时激活与重置邮件仅写入服务日志（`docker logs`），由管理员转交本人 |
| `PINE_SMTP_USERNAME` / `PINE_SMTP_PASSWORD` / `PINE_SMTP_FROM` | 可选，SMTP 认证账号、密码与发件人（`Name <addr>` 或纯邮箱地址） |

## 权限体系（三级角色与权限矩阵）

平台采用「平台层系统管理员 → 组织层所有者/管理员/成员」的正交权限模型：

- **平台层（`users.platform_role`）**：`system_admin` 可进入前端 `/admin` 平台管理端并访问 `/api/v1/admin/*`，管理组织的创建/编辑/停用/删除、**管理员账号**的创建/编辑/删除（仅限团队组织的所有者/管理员或系统管理员账号；另外不属于任何有效组织的**无组织账号**也可在平台列表查看并删除以释放邮箱，但不可调整平台角色或发送重置邮件；其余普通成员账号由组织管理员管理）、任免系统管理员、编辑角色权限矩阵、查看平台审计。系统管理员**不进入** Casbin 组织角色、**不自动获得**任何租户项目/需求/密钥数据权限；租户接口仍按当前组织角色判定。
- **账号与组织关系（账号不归属任何组织）**：`users` 是全局账号，`organization_members` 只维护账号与组织的成员关系；同一账号可加入多个组织（含自动创建的个人工作区），权限、数据与审计按登录后的当前组织上下文（`sessions.active_organization_id`）生效，可随时切换。**密码、登录邮箱与显示名只能由账号本人在「账号中心」维护**；组织管理员与平台管理员均无法查看或代设密码。登录时若账号属于多个组织，先校验密码并返回组织列表，用户选择组织后再建立会话（不选择不建会话）；也可在登录请求中直接携带 `organization_id`。
- **待激活与一次性令牌**：管理员新建账号（平台端管理员账号、组织端成员开户）时不再设置初始密码，账号以 `password_hash IS NULL` 的待激活状态创建，系统签发一次性激活令牌（7 天有效）并通过邮件发送链接；本人打开链接设置密码后激活，激活前无法登录（登录返回 403）。邀请加入已有账号时校验登录账号邮箱与邀请邮箱一致（否则 `403 INVITE_EMAIL_MISMATCH`）。令牌只保存哈希（`account_tokens`，迁移 `0018_account_tokens.sql`），同用户同用途新令牌会作废旧令牌，消费后失效该用户全部未用令牌并吊销其全部会话。
- **自助找回与改密**：`POST /api/v1/auth/password/forgot`（未知邮箱静默 200 防枚举；同邮箱+IP 15 分钟 5 次限流，超出 `429 RESET_RATE_LIMITED`；命中发 30 分钟有效重置链接）；`POST /api/v1/auth/password/reset`（设置新密码并吊销全部会话）；`POST /api/v1/auth/password/change`（验证当前密码，成功后保留当前会话、吊销其他会话）；`PATCH /api/v1/auth/profile`（改显示名/邮箱，改邮箱需验证当前密码）。
- **组织层（`organization_members.role`）**：`owner` ⊃ `admin` ⊃ `member` 三级继承。权限决策由 `internal/authz`（Casbin `SyncedEnforcer` + 内存模型 `r = sub, dom, obj, act`）完成，权限目录由代码声明并同步入库，管理端修改即时热更新且重启持久化。组织所有者与管理员默认可通过 `member:account`（“成员开户与激活”）为未注册邮箱开户并加入本组织、同时分配组织角色（可选 `admin`/`member`，默认 `member`：所有者可选管理员或成员，管理员仅可为成员开户，不创建个人工作区）、对待激活成员重发激活（新令牌使旧令牌失效）、邀请已有账号加入本组织、调整成员角色与移除成员关系；不能修改账号凭证、资料或删除账号。
- **默认直接授权**：
  - `member`：`member:read`、`project:read`、`project:write`
  - `admin`：`member:account`、`requirement:accept`、`project:manage`、`project:deploy`、`org:manage`、`secret:manage`、`audit:read`、`tokens:read`
  - `owner`：`member:manage`、`mcp:stdio`（其中 `member:manage` 为 Owner 锁定核心权限，不可取消；`mcp:stdio` 默认仅授予所有者但可按需调整）
- **高风险与保护规则**：`requirement:accept`、`project:deploy`、`secret:manage`、`mcp:stdio`、`member:manage`、`member:account` 标记为高风险，变更需二次确认（`confirm=true`）。组织始终至少保留一名 `owner`，平台始终至少保留一名 `system_admin`；管理员只能授予/管理 `member`，仅所有者可任免 `admin`/`owner`；`admin` 默认不具备 `member:manage`。
- **版本与回滚**：每次权限矩阵保存都会递增 `authz_meta.version`（乐观锁，冲突返回 `409 AUTHZ_VERSION_CONFLICT`），写入 `authz_policy_revisions` 快照与 `platform_audit_logs`，支持按修订版本回滚并生成新版本。首次初始化写入默认授权，后续启动不再覆盖管理端修改。
- **组织停用**：平台管理员可将组织置为 `suspended`（停用原因可选）；停用后该组织租户接口统一返回 `403 ORG_SUSPENDED`，仅 `/api/v1/auth/me` 放行用于前端识别停用状态并展示提示。
- **系统管理员引导与运维 CLI**：

```powershell
# 环境变量引导（逗号分隔多个邮箱；启动时对已存在账号幂等授予 system_admin）
$env:PINE_SYSTEM_ADMIN_EMAILS = "admin@example.com,ops@example.com"

# 运维 CLI（首次引导开户 + 查看/任免系统管理员，复用与 HTTP 相同的“最后一名管理员保护”）
go run ./cmd/pine admin bootstrap --email admin@example.com --password "YourStrongPassword123" --org "默认组织" --slug default-org
go run ./cmd/pine admin list
go run ./cmd/pine admin grant --email admin@example.com
go run ./cmd/pine admin revoke --email admin@example.com
```

- **主要接口**：`GET /api/v1/org/roles`（所有成员只读查看角色矩阵）；平台管理端 `/api/v1/admin/overview`、`/admin/orgs`（GET 列表 / POST 创建，可指定所有者邮箱：已注册账号直接绑定为 `owner`；未注册邮箱则自动创建待激活账号（不设密码）、绑定为 `owner` 并发送激活邮件，由本人在激活链接中设置密码，响应带 `owner_pending_activation`）、`/admin/orgs/{id}`（GET / PATCH 改名/改 slug/停用恢复 / DELETE 软删除需 `reason` 且不可删除当前会话所在组织）、`/admin/users`（GET 仅列出管理员账号与无组织账号（`org_count=0`，`admin_account=false`）/ POST 创建管理员账号：必须指定组织并固定创建为「非系统管理员 + 组织所有者（owner）」，不接收 `platform_role` 与非 `owner` 的 `org_role`（返回 422）；系统管理员角色通过 `/admin/users/{id}` 的 PATCH 单独授予）、`/admin/users/{id}`（PATCH 仅支持调整 `platform_role`，不再支持改邮箱/显示名/密码 / DELETE 软删除需 `reason`，管理员账号与无组织账号可删除，平台审计 `user.delete` meta 对无组织账号标记 `orgless=true`；仍属于组织的普通成员账号返回 `403 NOT_ADMIN_ACCOUNT`，并受最后一名系统管理员、`ORG_LAST_OWNER` 与不可删除当前登录用户保护）、`/admin/users/{id}/password-reset`（POST，需 `reason`，向管理员本人邮箱发送一次性重置邮件；非管理员账号返回 `403 NOT_ADMIN_ACCOUNT`）、`/admin/authz`（GET/PUT）、`/admin/authz/revisions`、`/admin/authz/revisions/{id}/rollback`、`/admin/audit`；平台端创建管理员账号固定为非系统管理员且担任组织所有者，不再接收密码与角色字段，创建后签发激活令牌并发激活邮件；组织端 `/api/v1/org/members`（POST 邮箱+显示名+角色+原因，为未注册邮箱开户并分配角色：`role` 可选 `admin`/`member`（默认 `member`），所有者可选管理员或成员、管理员仅可为成员开户（越权返回 403），已存在邮箱返回 `409 ACCOUNT_EXISTS` 并引导走邀请，请求中的 `password` 被忽略，需 `member:account`）、`/org/members/{userId}/activation`（POST 重发激活，已激活返回 `422 ALREADY_ACTIVATED`，非成员 404，邮件失败 `502 MAIL_SEND_FAILED`）；旧的 `/org/members/{userId}/account` 与 `ACCOUNT_SHARED` / `NOT_MEMBER_ACCOUNT` 已下线。相关迁移：`0015_platform_admin_and_org_status.sql`、`0016_authz_policy.sql`、`0017_account_scope.sql`、`0018_account_tokens.sql`。

## 容器化部署

```bash
docker compose -f deploy/docker-compose.yml up --build -d
```

`deploy/docker-compose.yml` 为 pine 服务设置 `PINE_DATA_DIR=/var/lib/pine` 并挂载持久卷 `pinedata:/var/lib/pine`，托管仓库、已发布静态应用、验收产物与沙箱工作区不再落入容器临时目录；预览路由与沙箱保活租约持久化在 PostgreSQL（迁移 `0020_preview_routes.sql`、`0021_sandbox_leases.sql`），容器重启后仍可恢复。

## 质量校验命令

```powershell
gofmt -l cmd internal
go vet ./cmd/... ./internal/...
go fix -diff ./cmd/... ./internal/...
golangci-lint run ./cmd/... ./internal/...
npm --prefix web run lint
npm --prefix web run typecheck
npm --prefix web run build
```
