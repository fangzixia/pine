# Matrix 系统性审计报告

- 审计日期：2026-12-24
- 审计对象：`matrix-gemini-neon` 全仓（Go 后端、Lit 前端、SQL 迁移、部署配置、产品文档）
- 审计方式：静态通读关键链路 + 实际执行构建/测试/lint 检查 + 全仓检索交叉验证；**未修改任何业务代码**
- 审计视角：产品定位、核心闭环（需求对齐 / 自测验收）、分型策略、架构、代码、数据与安全、UI/UX 与审美、技术选型、工程流程

> 说明：本报告中的每一条事实性判断都尽量给出仓库内证据位置（文件:行号）或可复现命令结果。凡属推断而非实测的，均已标注「推断」或「风险」。

---

## 0. 结论摘要（先看这一页）

**一句话结论：Matrix 目前是一套包装完整、企业治理设施过剩的「AI 研发后台」，但真正的两个核心闭环——「非技术用户的产品级需求对齐」与「可信的可运行验收」——在代码层面都没有闭合。** 用户画像要求「不懂技术也能用」，而实际产品把 Docker、SSH、PostgreSQL、MCP、LLM BYOK、JSON 报文、HTTP 方法、shell 命令、Git 分支与版本标签直接摆到了非技术用户面前；验收侧最关键的「启动应用、真实打开、跑核心流程、留下可追溯证据」缺失，甚至存在无模型时伪造「全部通过」的假绿路径。

### 最重要的问题（按严重度）

| # | 级别 | 问题 | 一句话证据 |
|---|------|------|-----------|
| 1 | P0 | **应用运行时从未被启动，「实时预览/接口试跑」对动态应用不成立** | `sandbox.Provider.StartApp` 在 `internal/sandbox/*` 有 3 份实现，但全仓没有任何调用点；`runTest` 只在 `report.PreviewURL` 非空或存在静态 `index.html` 时挂预览，而 `Gate.Run` 从不赋值 `PreviewURL`（`internal/worker/worker.go:1140-1155`、`internal/testgate/gate.go`） |
| 2 | P0 | **Mock 模式下验收智能体伪造「全部通过」并写入验收证据** | `buildMockVerifyResult` 将每条验收标准置 `passed` 并写「已完成变更核验」（`internal/agent/verify_agent.go:436-455`），`worker.go:1362-1385` 落库覆盖 `ai_status/evidence` |
| 3 | P0 | **需求验收标准在创建后不可编辑，也无用户逐项确认能力；README 宣称的接口不存在** | 详情页标注「AI 生成 · 只读」（`web/src/views/mx-requirement-detail-view.ts:1750-1790`）；全仓检索 `check-items` 只出现在 README/Roadmap，路由表无此接口；`Confirmed`、`CheckedAt`、`Decision` 字段无任何写入路径 |
| 4 | P0 | **「分项目类型差异化」停留在提示词与文件名扫描层** | 首页「一句话提需求」硬编码 `project_type: 'web'` + 模板 `crm`（`mx-dashboard-view.ts:237-252`）；所有托管模板都只生成静态 `index.html + README`（`internal/onboarding/service.go` `InitManagedRepository`）；类型专项检查均为事后文件/正则扫描 |
| 5 | P0 | **SaaS 关键状态全部放在进程内存与 `os.TempDir()`** | 预览路由表 `Preview.targets/staticDirs` 为内存 map（`internal/preview/proxy.go`）；托管仓库 `/tmp/matrix-managed-repos`、发布目录 `/tmp/matrix-sandboxes/live`、验收产物 `/tmp/matrix-artifacts`；Worker 保活/去重/控制中心都在内存（`internal/worker/worker.go`）；重启即丢，无法多副本 |
| 6 | P0 | **界面体检只验证「首页非空白 + 无未捕获 JS 异常」；后端验收台 curl 的是未启动的 `127.0.0.1`** | `internal/testgate/visual.go:86-198`；`handleTryAcceptRequirement` 拼接 `curl http://127.0.0.1:<port><path>` 后在沙箱执行（`internal/server/requirement_collab.go:484-548`），沙箱内并无服务进程 |
| 7 | P0 | **领域逻辑写在 HTTP Handler 里，验收通过在请求线程内合并多仓库并打 Tag，失败靠手工回滚状态** | `internal/server/router.go:1105-1300`；多仓库部分成功、部分失败时留下半合并分支与孤立 Tag，且无补偿事务 |
| 8 | P1 | **面向非技术用户的产品持续暴露技术细节与研发运维概念** | 新建外部项目要填 Docker/SSH、PostgreSQL/Redis/MinIO；约束输入框示例直接写 `{ data, error }` 与 `--json`；非 Web 验收台让用户填 HTTP 方法/路径/JSON Body 与 shell 命令；设置页含密钥库、MCP stdio、BYOK 模型渠道、RBAC 矩阵 |
| 9 | P1 | **文档与实现大面积不一致；工程规范文档自相矛盾且未被遵守** | `docs/standards.md` 写「靛蓝 + 紫罗兰 + 品牌墨绿」，`design-system.md` 与 `tokens.css` 实际是深海蓝 + 松青 + 暖金；README/Roadmap 宣称的能力多处无代码对应（见第 9 节） |
| 10 | P1 | **质量保障与规模不匹配：约 3.1 万行 Go 生产代码 + 2.5 万行 TS，仅 71 个 Go 测试函数、0 个前端测试、无 CI** | `go test ./internal/... ./tests/...` 通过；`tests/e2e`、`ui_capture_test` 依赖真实运行环境或内存假数据；`deploy/queue/gitops/sandbox/mcp/notify/store` 等包无测试；仓库无 `.github/workflows` |

---

## 1. 事实基线（实测结果）

| 项目 | 结果 |
|------|------|
| `go build ./cmd/matrix` | 通过 |
| `gofmt -l cmd internal tests` | 无输出 |
| `go test ./internal/... ./tests/...` | 全部通过（多数命中缓存；无 PostgreSQL 实机、无 Docker 实机、`MATRIX_E2E_URL` 未设置时 E2E 直接 Skip） |
| 前端 `node_modules` | 已安装（本次未重跑构建，静态审查） |
| 代码规模 | Go 生产代码约 30,816 行，Go 测试约 5,638 行；TS 约 24,587 行；SQL 迁移 18 个文件约 1,226 行 |
| 测试函数 | `func Test` 共 71 个；前端 `*.test.ts`/`*.spec.ts` 为 0 |
| 最大单文件 | `internal/worker/worker.go` 2,268 行；`internal/server/router.go` 2,133 行；`web/src/views/mx-requirement-detail-view.ts` 2,145 行；`web/src/api/client.ts` 1,919 行；`web/src/views/mx-settings-view.ts` 1,825 行；`web/src/views/mx-admin-view.ts` 1,767 行 |
| 存储层 | `store.Repository` 接口 116 个方法；`PGStore` 与 `MemStore` 两套完整实现（MemStore 各文件合计约 5,000+ 行，含硬编码演示数据） |
| 路由 | 约 135 条路由；`requirement` 跃迁权限未在路由声明而写在 handler 内（`router.go:166`、`1105-1138`） |
| CI | 仓库内无 CI 配置；根目录存在本地构建产物 `bin/`、`matrix.exe`（已被 `.gitignore` 忽略但留在工作区） |

**值得肯定的部分**（客观记录，避免一边倒）：依赖选型基本遵循「官方 SDK 优先」（`anthropic-sdk-go`、`go-openai`、`genai`、`docker/docker`、`x/crypto/ssh`、`modelcontextprotocol/go-sdk`、`chromedp`、`casbin`、`gin`、`pgx`），没有手写协议；凭证使用 AES-256-GCM 加密且接口不回显明文；CSRF 采用双提交 Cookie + 常量时间比较；状态跃迁在事务内 `FOR UPDATE` 锁行；任务队列使用 `FOR UPDATE SKIP LOCKED` + 租约续期；路由权限覆盖测试能拦住未声明权限的新路由；`go build`/测试基线干净。

---

## 2. 产品定位与核心闭环的根本性错位

### 2.1 定位承诺与实现现实的落差

产品承诺（用户需求原文）：**给非技术人员用、聚焦需求与验收、不暴露技术细节、不同项目类型差异化处理**。

实现现实：

1. **非技术用户是产品名义用户，但系统真正的「高级用户」是研发/运维**。侧边栏虽做了收敛（工作台、我的项目、设置），但项目内「上线发布」「高级设置（资源）」对所有类型无差别展示（`web/src/components/mx-app-shell.ts:644-680`）：一个做 CLI 工具或桌面应用的用户同样看到「上线发布」。
2. **「一句话提需求」的首页入口隐藏了关键决策**：没有项目时，首页会自动静默创建 `project_type='web'`、`template_id='crm'` 的项目（`mx-dashboard-view.ts:237-252`），名字取需求标题前 16 字。用户只是说了句「帮我写个整理 Excel 的脚本」，系统给了他一个 Web CRM 空壳。这既违背「项目类型差异化」，也违背「用户知道系统替他做了什么」的基本信任。
3. **文档自己承认「屏蔽底层技术细节」，但产品里到处是底层技术细节**（见 2.4 清单）。
4. **Roadmap 的护栏（不做蓝绿、不做数据库管理、不做外部 CLI 驱动）与代码实际投入不一致**：却做了多副本部署/回滚/域名/Caddy Admin、SSH 部署、MCP、RBAC 版本回滚、平台审计、套餐计费、成员激活邮件……这些是高投入、低频、非核心的「企业后台能力」，而两个核心闭环（见第 3、4 节）处在半成品状态。这是典型的**用工程复杂度代替产品价值**。

### 2.2 分型策略名存实亡

`domain.ProjectProfile`（`internal/domain/project_profile.go`）看起来定义了 5 类形态的差异化：澄清重点、澄清问题模板、自测提示词、默认验收标准。但实际运行时：

| 环节 | 是否真正分型 | 证据 |
|------|------------|------|
| 首页「一句话提需求」 | 否，硬编码 web/CRM | `mx-dashboard-view.ts:237-252` |
| 托管模板脚手架 | 否，全部是静态 HTML/CSS/JS 模板 | `internal/onboarding/service.go` `BuiltinTemplates()` + `InitManagedRepository` 只写 `index.html`、`README.md` |
| 项目管理型选择 | 名义上有（5 个分段按钮），但选 CLI/桌面后仍用同一模板与技术栈默认 `['HTML5','TypeScript']` | `mx-new-project-view.ts:667-680`、`910-930`、`handleCreateManaged()` |
| 需求创建默认验收标准 | 前端硬编码 Web 文案且不随类型变化；后端仅在 `clarify-draft` 被调用时按类型返回 | `mx-requirements-view.ts:75-81` 默认值 vs `project_profile.go:165-201` |
| 需求页内澄清 | 否，离线兜底永远是 Web/移动端模板 PRD | `requirement_collab.go:378-393` |
| 编码系统提示词 | 是（每类型一段自测要求） | `project_profile.go:56-145`、`agent/executor.go:299-303` |
| 自动门禁 | 否，统一执行用户/探测到的 `build_cmd`/`test_cmd`；分型兜底探测只覆盖 Node/Go/Rust/Python/静态页 | `testgate/gate.go:310-393` |
| 专项体检 | 5 个事后扫描函数（见 4.3 节表格） | `testgate/profile_checks.go`、`cli_verify.go`、`visual.go` |
| 运行与预览 | 否，统一 `findStaticPreviewDir` 找 `index.html` | `worker.go:1140-1155`、`2212-2218` |
| 部署 | 仅区分「纯静态复制」与「Docker 构建」，与 5 种形态无关 | `worker.go:1491+`、`deploy/provider.go` |
| 验收 UI | 仅 Web 有双端预览；其余共用一套 `mx-nonweb-acceptance`，让用户手填命令/JSON | `mx-nonweb-acceptance.ts` |

**结论：所谓「五类项目形态全链路差异化」只是 5 段提示词 + 5 个只读扫描函数，不存在差异化交付物模型、差异化运行方式、差异化验收协议。**

### 2.3 概念过载：非技术用户无法建立心智模型

- **状态机 11 个状态**（`domain/models.go:13-24`），看板又合并为 6 列（`mx-requirements-view.ts:26-61`）：`failed` 被塞进「自动自测」列，`accepted` 与 `deploying` 合并成「已通过验收」，「待确认方案」「方案规划中」合并进「需求对齐」。列表里显示的状态标签与列名又不是同一套词，用户看到「失败待修复」却待在「自动自测」列。
- **「验收」被拆成至少 5 个不同概念**：自动化门禁（testgate）、独立验收智能体自检（verify agent）、人工验收（reviewing 状态）、试跑台（try-accept）、分享链接（外部预览）。对用户而言只是一件事「这东西到底能不能用、符不符合我要的」，却是 5 套术语、5 种界面、5 种结论，且互不一致（例如门禁 unverified 也能进入「待验收」）。
- **UI 词表在技术语言和产品语言间反复横跳**：「方案」「PRD」「仓库」「分支」「Tag」「版本标签」「合并主分支」「接口契约」「JSON」「Docker」「SSH」「MCP」「BYOK」「密钥」「硬编码修复」。即便这些能力保留，也应当收纳进「研发团队模式」而非主路径。

### 2.4 暴露给非技术用户的技术细节清单（按界面枚举）

| 位置 | 暴露内容 | 出处 |
|------|---------|------|
| 新建项目 → 外部 Git 仓库 | 三步向导：仓库 URL / 认证令牌 / 分支选择 → **部署平台（本平台 Docker / 远程 SSH：主机 IP、SSH 端口、用户名、SSH 私钥）** → **存储与中间件（PostgreSQL 17 / Redis 7 / MinIO 环境变量注入）** | `mx-new-project-view.ts:816-1100` |
| 新建项目 → 全托管 | 「项目约束与偏好」占位符直接写 `{ data, error }`、`--json 输出` | `mx-new-project-view.ts:683-690` |
| 新建项目 → 全托管 | 「项目类型」5 选一（Web/CLI/后端/桌面/通用），要求非技术用户先做技术分类 | `mx-new-project-view.ts:667-680` |
| 项目 → 高级设置（资源页） | 环境变量、部署目标、数据库/缓存/对象存储、构建/测试/启动命令、Dockerfile、沙箱驱动、项目 slug、多仓库挂载路径 | `mx-resources-view.ts`、`mx-project-ops-panel.ts` |
| 需求详情 → 真实验收台（非 Web） | 「输入命令试跑，例如：go run . --help」；「接口能力验收台」要填 HTTP 方法、`/api/v1/...` 路径、JSON Body；桌面端要认 `.exe/.msi/.dmg`；「软件交付物核验台」统计 README 与测试文件数 | `mx-nonweb-acceptance.ts:240-500` |
| 需求详情 → 对齐页 | 展示「实现方案 Markdown」「PRD」「参考附件」；多轮指令要求用户「补充要求或调整方向」 | `mx-requirement-detail-view.ts:1650-1970` |
| 设置 | LLM 渠道（OpenAI/Claude/Gemini/DeepSeek/通义/智谱/Kimi/Ollama，Base URL、模型名、密钥）、MCP 外部工具（stdio 命令、HTTP 端点）、密钥库、Webhook 通知渠道、成员与权限矩阵、套餐用量与预算 | `mx-settings-view.ts`、`mx-settings-integrations-panel.ts` |
| 管理端 | 组织停用、系统管理员任免、权限矩阵按版本回滚、平台审计 | `mx-admin-view.ts` 1,767 行 |

这些不是「折叠起来就没事」：折叠只能减少视觉噪音，不能消除心智负担——用户仍然要回答「我该选 Docker 还是 SSH？」。而真正的产品设计应该把这些问题转化为业务化决策（「部署到平台托管」/「部署到我自己的服务器，稍后让 IT 同事填」），并由系统给出默认值与后续引导。

### 2.5 范围膨胀：先建后台，后建核心

非核心但已投入大量实现的模块（均可从路由与代码规模验证）：
- 平台管理端 16 条接口 + 独立页面（组织/用户/权限矩阵/修订回滚/审计），Casbin 策略表 5 张、版本乐观锁与回滚（`internal/authz/`、`internal/server/admin.go`、迁移 `0016`）
- 账号体系：成员开户、激活令牌、重置密码、邀请、切换组织、个人工作区、停用组织、邮箱变更（迁移 `0015`–`0018`，`auth/service.go` 661 行）
- 计费：套餐、订阅、价格版本、AI 用量计费、月度预算、超额、Credits 历史账本兼容（`billing/service.go` 430 行 + 迁移 `0010`、`0011`）
- 部署：Docker 本地、SSH 远程部署、Caddy 动态路由、域名验证、自定义域名、一键版本回滚、CPU/内存/副本字段（多数未实际生效，仅数据模型）
- MCP 客户端（stdio/HTTP）、通知中心（站内 + Webhook）、项目记忆、设计风格提取/精炼、PR 创建/合并、源码导出、全局 AI 助手、分享链接、点选批注
- 预留但未实现：外部 Coding CLI 驱动（`agent_mode=cli` 直接返回 501，`executor.go:93-103`）

而核心链路的缺口（第 3、4 节）说明：**这不是「功能多」，而是主次颠倒**。软件研发平台当然可以有管理后台，但它必须建立在「核心闭环已经可信」之后。

---

## 3. 核心功能一：需求对齐（Requirement Alignment）

### 3.1 验收标准的生命周期是断的（P0）

这是「核心二」的入口，现状几乎不可用：

1. **创建后不可编辑、不可删除、不可重排**。`AcceptanceCheckItem` 只能在 `CreateRequirement` 时随需求写入（`pgstore_projects.go:468-475`）；`handleConfirmRequirementPRD` 通过 `UpdateRequirementMeta` 的 `criteria` 分支**仅追加**新条目（`pgstore_collab_governance.go:107-122`），没有去重、没有替换、没有删除接口。详情页统一显示「AI 生成 · 只读」（`mx-requirement-detail-view.ts:1750-1790`），用户只能看。
2. **README / Roadmap 宣称的 `PUT /api/v1/requirements/{id}/check-items` 在路由表中不存在**。全仓 grep 仅命中两份文档。
3. **反复「保存需求与验收标准」会重复追加同一批标准**：UI 每次调用 `confirmRequirementPRD(criteria)`，后端无幂等判断。
4. **「确认」与「结论」字段是死字段**：`Confirmed`、`CheckedAt`、`ReportID`、`FixedInRound` 中，`Confirmed`/`CheckedAt` 没有任何服务端写入路径（仅内存演示数据中出现），`Decision` 永远停留在 `"pending"`（`worker.go:1404`）。也就是说，系统没有记录「哪一条验收标准由谁、在什么时候、基于什么证据确认通过」。
5. **AI 每轮覆盖验收标准证据**：`worker.go:1363-1385` 用本轮核验结果覆盖 `AIStatus/Evidence` 并设置 `FixedInRound`，没有历史版本，上一轮为什么不过、这轮怎么修的完全丢失。
6. **验收标准与验收报告没有稳定关联**：`ReportID` 未在写入时设置；报告是每轮 JSON 快照，但验收项是全局可变的。

**产品影响**：用户无法在开发前写好「我要什么」，也无法在开发后逐条勾选「这条我认可」。所谓「验收标准」实际上成了「AI 自己出题、自己打分、自己写评语」。

### 3.2 澄清（Clarify）存在两套逻辑，质量不一致

系统里有两个「需求澄清」入口，行为完全不同：

| 维度 | 新建需求弹窗 `clarify-draft` | 需求创建后 `clarify` |
|------|-------------------------------|---------------------|
| 位置 | `requirement_collab.go:141-306` | `requirement_collab.go:308-397` |
| 是否分项目形态 | 是（模板问题按类型选，`project_profile.go`） | **否**：离线兜底永远是 Web/移动端问题（「移动端访问时有哪些核心操作必须保留？」「响应式布局：同时适配桌面端与移动端预览」），对 CLI/后端/桌面项目完全错误（`requirement_collab.go:378-393`） |
| 触发兜底条件 | 描述少于 45 字且无历史答案（魔数） | 无模型时无条件兜底 |
| 结构化输出 | 取首个 `{` 到末个 `}` 后 `json.Unmarshal`，失败静默回退 | 类似 |
| 结果持久化 | 用户手动点「保存」才走 `confirm-prd`，且**只保存 PRD 与追加 criteria**；`clarifying_questions` 不落库 | `clarifying_questions` 只回传给前端展示，不落库 |
| 多轮上下文 | `previous_answers` 以 `q_audience` 之类 ID 作 key 送入模型，问题原文丢失 | 只有一段自由文本 `answers` |
| 附件利用 | 新建入口的 draft 澄清不读取已上传附件（附件此时还没提交） | 会读附件文本与图片（仅此路径） |

其它需求对齐问题：

- **PRD 不是版本化文档**：`clarified_prd` 是单个字段，反复澄清直接覆盖；「确认 PRD」没有冻结快照，编码期间仍可被改写而无法追溯编码依据的是哪版。
- **需求模型过于扁平**：`requirements` 只有 `title / description / clarified_prd / plan_markdown / priority`。没有结构化的：业务目标与成功度量、目标用户/角色、范围与非目标（Out of Scope）、关键流程/状态、业务规则与边界、数据来源与样例、兼容/迁移要求、上线约束、验证方式。非技术用户最需要被结构化引导的，恰恰是这些；系统目前只把它们塞进一个自由文本 `description` + AI 摘要。
- **优先级含义未定义**：`P0/P1/P2` 默认 `P1`，首页硬编码 `P1`（`mx-dashboard-view.ts:307`）。非技术用户不理解 P0/P1/P2，产品也不解释它如何影响排期。
- **附件是「上传即弃」**：超过 200KB 的文档只存 base64、不抽取文本（`mx-requirements-view.ts:424-440` `file.size < 200 * 1024` 才 `file.text()`）；`extracted_text` 最多 3000 字符；图片只在「需求页 clarify」传入模型一次，编码/评审阶段不再带图；base64 直接存数据库（`content_base64`），5MB 上限 × 每需求 5 个附件，无对象存储、无缩略图、无病毒/格式校验。
- **「退回修改」与需求对齐脱节**：驳回只是把用户随手写的反馈作为一个字符串塞进下一轮 `develop` 的 instruction（`TransitionRequirement` 写 `instruction: note`，`pgstore_projects.go:684-695`），不记录反馈属于哪条验收标准、不更新验收标准、不形成「修改请求单」。多轮迭代的累积需求只能靠模型从历史消息里猜。
- **「先审方案」是可选开关且默认关闭**：`PlanFirst` 只在提示词里说「用 request_plan_review」；面向非技术用户，真正需要被确认的是「要做什么/不做什么/验收标准」，而不是技术实现方案。

### 3.3 需求对齐环节的交互缺陷

- 新建需求弹窗默认验收标准写死为 Web 文案（`mx-requirements-view.ts:75-81`），用户如果直接填写而不点 AI 澄清，就会把「在电脑与手机端均可完整展示」带到 CLI 项目上。
- 澄清结果里的「推荐项」逻辑脆弱：`q.recommended === opt && !opt.includes('推荐')`（`mx-requirements-view.ts:901`），靠字符串包含「推荐」二字避免重复，一旦模型或模板文案变化就重复显示。
- `handleClarify` 首次调用就自动把 `recommended` 全部预选（`mx-requirements-view.ts:330-335`），用户很容易直接跳过逐项思考——「对齐」退化为「点推荐」。
- 需求详情页「需求与对齐」Tab 同时放：Agent 会话面板 + 需求文档 + 澄清输入框 + 草案编辑框 + 验收标准只读列表 + 附件上传，信息密集但顺序不清；核心动作「确认需求并开始制作」和「保存需求与验收标准」被埋在两张卡片的右下角。

---

## 4. 核心功能二：自动化自测与真实验收

这是产品最核心、也是问题最集中的部分。

### 4.1 运行时缺位：没有任何地方真正把应用「跑起来」（P0，已核实）

- `sandbox.Provider` 接口定义了 `StartApp(ctx, id, StartAppSpec) (internalURL, err)`（`internal/sandbox/provider.go:78`），`local`、`docker`、`cloud` 三套驱动都有实现（`local/driver.go:241`、`docker/driver.go:346`、`cloud/driver.go:148`）。
- **全仓 grep `StartApp` 只出现在定义、接口与测试 stub 中，没有任何生产调用点。**
- `worker.runTest` 中预览登记逻辑为：`if strings.HasPrefix(report.PreviewURL, "http") { ... } else if sr := findStaticPreviewDir(workDir); sr != "" { RegisterStaticDir ... }`（`worker.go:1140-1155`）。而 `testgate.Gate.Run` 从未给 `report.PreviewURL` 赋值（通读 `gate.go` 全部 429 行）。
- 因此唯一能出现在「真实验收台」里的 Web 预览，是**沙箱工作区里碰巧存在 `dist/`、`build/`、`public/` 或根目录 `index.html`** 的静态文件目录（`findStaticPreviewDir`，`worker.go:2212-2218`）。
- 后果：
  - Next.js/Nuxt/Remix/SSR、需要 API 的全栈应用、带登录态的 SPA：没有后端服务，页面打不开或全是 404/网络错误。
  - 纯后端项目：服务从未启动，`try-accept` 的 HTTP 模式在沙箱内 `curl 127.0.0.1:<port>`，命中的是空端口（`requirement_collab.go:513-530`）。默认端口还取自项目环境配置 `Environments[0].Port`，未配置时写死 `8080`——与构建产物实际监听端口无关。
  - CLI 项目：只能跑一次 `--help`（20 秒超时）；「命令行实测体验台」每次调用都是一次性的 `sbx.Exec`（30 秒超时），**无状态**，无法验证需要连续交互或依赖持久状态的 CLI 流程。
  - 桌面端：只扫描工作区里是否存在 `.exe/.msi/.dmg/.appimage/.deb`（`profile_checks.go:212-254`），从未启动过应用，也不验证安装包可运行。
  - 静态托管模板项目：因为模板自带 `index.html`，预览能打开；但这只是碰巧满足，而且静态 HTML 模板里没有任何后端/持久化能力，用户真做出「客户线索管理」也无法保存数据。

**结论：「实时预览 / 三端实时试玩 / 接口能力验收台」在核心场景下不成立，不是体验瑕疵，是能力缺失。**

### 4.2 通用门禁（Gate）的能力边界过窄

`testgate/gate.go` 的通用流程只有三步：基线文件检查 → 构建命令 → 测试命令。实际情况：

1. **未执行依赖安装**：`install_cmd` 在项目中存在，但 Gate 只用 `build_cmd`/`test_cmd`（`worker.go:1064-1066`）；第一次跑测试 / 沙箱重建后没有 `node_modules`，`npm test` 直接失败（除非 AI 在编码阶段已经装过依赖，而沙箱重建后不会保留）。
2. **自动探测规则过于简单**（`gate.go:310-393`）：
   - 只看根目录和一级子目录；多包 monorepo、`apps/web`、`packages/*` 容易漏；
   - 只认 `npm`（不认 pnpm/yarn/bun/workspace）；
   - `package.json` 有任意 `test` 脚本就认为是测试（很多脚手架是 `echo "Error: no test specified" && exit 1`，他们排除了 `no test specified` 文本，但其它占位脚本仍会被当成测试）；
   - Python 只有同时存在 `pytest.ini/pyproject.toml` 与 `tests/test` 目录才跑 `pytest`，且不安装依赖（`pip install -r requirements.txt` 不执行）、不识别 `uv/poetry/venv`；
   - 不覆盖 Java/Maven/Gradle、.NET、PHP、Ruby，也没有 `Makefile`/自定义 CI 脚本探测；
   - Rust 用 `cargo check` 当 build，不能证明可运行产物。
3. **门禁命令来自项目字段，非技术用户无法修改**：`build_cmd`/`test_cmd` 只在外部仓库探测或「高级设置」资源页出现；全托管项目由 AI 自由决定是否写测试。也就是说，**「有没有测试」本身取决于 AI 心情，而用户没有任何手段要求「必须有测试」**。`domain.DefaultCriteria` 里写了「全部自动化测试运行通过」，但如果测试命令为空，门禁会标记 `unverified` 并**放行进入待验收**（`gate.go:155-167`、`worker.go:1238`）。
4. **`unverified` 与 `passed` 在业务上被等同对待**：`runTest` 只要 `report.Passed || report.Unverified` 就进入人工验收并生成验收报告（`worker.go:1238`）。这让「没有可验证证据」与「验证通过」看起来都是「待验收」，用户无法区分风险。
5. **失败自动修复可能无限循环**：`shouldAutoFix` 默认 `true`（`worker.go:2197-2207`），门禁失败时无轮次上限，只要组织有额度就不断新建 `develop` job「自愈」（`worker.go:1465-1485`、`1418-1440`）。虽然注释称「去硬编码固定次数限制，由 Credits 余额与用户手动停止守卫」，但非技术用户根本不知道在烧钱，且预算耗尽前不会停止。对照组：`verify` 失败的自愈有 `verifyAutoFixRound < 1` 限制（`worker.go:1419`）——两套策略不一致。
6. **基线保护是路径字符串匹配**：只要 AI 改动路径命中 `tests/baseline/`（`gate.go:73-88`），与仓库真实结构、文件名无关；换一个测试框架或目录就形同虚设。

### 4.3 「五类形态专项体检」的真实含金量

| 形态 | 声称 | 实际实现 | 关键漏洞 |
|------|------|---------|---------|
| `web` | 无头 Chromium 打开、无白屏无异常、双端截图、AI 界面一致性体检、点选批注 | `RunVisualSmokeCheck`：打开单个 URL → 等 `body` → 睡 500ms → 取 `innerText.length` → 1280×800 截图 → 390×844 截图；监听 `runtime.EventExceptionThrown`（`visual.go`） | 只测首页；不滚动、不点击、不提交表单、不检查网络 4xx/5xx、不检查资源加载失败、不校验内容正确性；`innerText.length > 0` 即可通过，一个「加载中…」占位页也算通过；无登录态、无测试数据；SPA 路由页面完全未覆盖；移动端只改视口尺寸，不检查溢出/遮挡；浏览器缺失时直接 `skipped` 且不阻断 |
| `cli` | 自动探测入口并运行 `--help` 冒烟 | `detectCLIHelpCommand` 猜 `go run ./cmd/<第一个目录>`、`node <bin> --help`、`python cli.py/main.py --help`；执行一次 20s 超时（`cli_verify.go`） | 只跑 `--help`，不执行任何真实业务命令；只看 exit code 0 + 输出非空；两个不同 CLI 子命令不会被覆盖 |
| `backend` | 自动扫描业务路由契约与单测核验，验收台点选路由发 HTTP 试调 | 正则 `\b(GET|POST|PUT|PATCH|DELETE)\s+(/[a-zA-Z0-9_/{}:.-]+)` 扫 `.go/.ts/.js/.py` 源码（`profile_checks.go:57-157`）；把扫描到的每个 endpoint 的 `Passed` 统一设为 `testOK` | 正则会把注释、文档字符串、前端路由、字符串字面量里的 `GET /xxx` 都当业务接口；不解析框架路由（Gin `r.GET("/x")` 恰好能中，但 `Group` 前缀会丢）；`Passed` 与真实接口无关，只是复制单测结果；接口从未被调用；无 OpenAPI/契约数据 |
| `desktop` | 识别 Tauri/Electron/Wails 并检查安装包产物 | 看 `src-tauri`、`wails.json`、`package.json` 是否含 `electron`；遍历文件找安装包扩展名（`profile_checks.go:159-254`） | 只看文件存在，不验证可安装/可启动/窗口可用；Mac/Linux 包在 Linux 容器内根本不可运行验证 |
| `general` | 文档/测试/构建产物完整性核验 | 统计是否存在 `README.md`、文件名含 `_test.`/`.test.`/`.spec.`/`test_` 的文件数、`dist/ bin/ build/` 下文件（`profile_checks.go:256-313`） | 存在性检查不代表内容有效；无 README 且无测试文件且无产物才 `skipped`，否则即 `passed` |

这些检查函数还有一个共同问题：**它们只在 `report.Passed || report.Unverified` 时执行**（`worker.go:1171`），且结果只是追加到 `report.Checks` 展示，**并不改变需求状态或门禁通过性**——即便 `visual_runtime` 检测到 JS 异常返回 `failed`，此时需求状态已经进入 `reviewing`（见 4.5 的顺序问题：门禁判定、专项检查、报告保存、状态更新在同一函数内依次执行，专项检查失败不会回退状态，只有 verify agent 的结论可能触发自愈）。

### 4.4 独立验收智能体（Verify Agent）与「假绿」

设计意图是对的（与编码智能体隔离的只读验证、基于截图与门禁证据），但实现与可信度有几个致命问题：

1. **Mock 模式伪造全面通过（P0）**：`buildMockVerifyResult` 把所有 `CheckItems` 标为 `passed`，摘要写「所有验收标准均已核验通过」，证据写「独立验收智能体已完成变更核验与基础门禁确认」（`verify_agent.go:436-455`）。随后 `worker.go:1363-1385` 把这些结果写回 `acceptance_check_items`。即使 UI 顶部有「体验演示模式」横幅（只在 `isMockLLM` 时显示），数据库里的 `ai_status=passed` 与验收报告里的 `criteria_verification` 已经是「全部通过」。
2. **`verify` 的触发条件不稳定**：只有 `len(CheckItems) > 0` 或（视觉项目且有截图）才执行（`worker.go:1278`）；没有验收标准的需求、没有截图的非 Web 项目，根本不会触发独立验收。
3. **只喂最多 2 张截图**（`verify_agent.go:329` `loadVerifyScreenshots(req.ScreenshotPaths, 2)`），而截图是首页桌面 + 移动两张；对多页面应用，其余页面没有任何证据。
4. **AI 判断无确定性锚点**：验收标准能否通过由模型看代码 + 截图自由裁量，没有可执行断言（例如「点击保存后列表新增一行且刷新后仍在」）。这种做法在 demo 中好看，在真实验收中不可靠且不可复现。
5. **`criteria_verification` 与门禁互不约束**：verify agent 的结论只用于「可能触发一次自愈」和页面展示，不进入需求状态机；`hasFailedCriteria` 仅在自愈开启、非 mock、且第一轮时触发重跑（`worker.go:1418-1440`），之后即便仍然失败也会以 `reviewing` 交付，并在验收页展示为「待验收」。
6. **Mock 模式的其他连锁问题**：
   - `clarify` 的兜底 PRD 与验收标准对非 Web 类型永远错位（3.2 节）。
   - `runDevelop` 在 mock 下仍会把需求推进到 `testing`，写入 `commitSHA = "dev-<uuid>"`（没有代码变更），然后门禁 `unverified` → 进入 `reviewing`（`worker.go:734-764`、`1238-1453`）。用户看到「待验收」，下面可能什么产物都没有。虽然有「演示模式」提示，但业务状态本身并未阻止假流程。
   - `runDeploy` 在 mock 下与真实无关。

### 4.5 验收结论、状态与证据链不成立（P1）

- **验收报告 `Decision` 永远是 `pending`**，没有「通过 / 驳回 / 有条件通过」的报告级结论；`ReviewNote` 也不写入报告。验收动作只通过 `transition` 改需求状态，验收报告与最终决定之间没有关联。
- **状态推进发生在前，结论产生在后**：`runTest` 先做门禁与专项检查，再保存报告，最后才更新需求状态；但过程中 `runTest` 内部的专项检查失败（`visual_runtime failed`）不会中止进入 `reviewing`。
- **验收证据存在临时目录**：截图写在 `os.TempDir()/matrix-artifacts`，由本地文件服务器暴露（`handleServeArtifactFile`）；实例重启或迁移后文件消失，数据库里的产物记录变成死链。
- **「保活验收环境」是内存假象**（见 4.6 与 5.1）：`retainSandbox` 仅写入进程内 `retainedSbx` map，进程重启即失效；沙箱空闲 30 分钟后由 GC 直接销毁（`worker.go:257-310`），默认保活 7 天（`worker.go:1444-1448`）在单进程长跑时有效，但在重启、发版、扩容后全部作废。
- **分享链接依赖实时沙箱或已发布目录**：`handlePublicSharePreview` 先查内存预览表，再回退到 `/tmp/.../live/<org>/<slug>`；从未部署过的项目，分享链接打开是「暂无运行中的沙箱预览实例」占位页（`requirement_collab.go:699-739`）。
- **验收之后的「上线发布」与类型无关**：CLI/桌面/通用项目也有「上线发布」入口，Deploy 流水线按 Docker / 静态站处理，对 CLI 工具、桌面安装包并不成立。

### 4.6 验收产物与持久化缺陷

| 数据 | 存放位置 | 生命周期风险 |
|------|---------|-------------|
| 托管项目仓库（零配置全托管） | `os.TempDir()/matrix-managed-repos/<org>/<slug>`（`onboarding/service.go`，调用处传空 baseDir） | 进程/容器重启即丢，用户代码蒸发；且靠 `exec.Command("git")` 依赖宿主机安装 Git |
| 已发布静态应用 | `os.TempDir()/matrix-sandboxes/live/<org>/<slug>`（`preview.HostedLiveDir`） | 重启即丢；不在共享存储，多副本不一致 |
| 验收截图/产物 | `os.TempDir()/matrix-artifacts/<org>/` | 重启即丢；无法做对象存储/生命周期管理 |
| 预览路由表 | 进程内 `map`（`preview.Proxy`） | 重启后 `/preview/<id>` 与 `/apps/<slug>` 全部 404/502（含已发布应用） |
| 沙箱保活/GC 表、运行中控制中心、任务去重表 | Worker 进程内存 | 重启丢失；多副本各自为政 |

---

## 5. 架构、代码、数据与安全

### 5.1 「SaaS」与单机单体现实

- 上述临时目录与内存状态决定了当前形态**只能单进程、单节点、不能滚动发布**。README 宣传「SaaS 平台」「平台全托管发布」「验收期保活 3~30 天」，但一次发版就会让所有预览、分享链接、托管仓库、验收产物、保活环境一起失效。
- 反过来，为了像 SaaS，代码写入了大量「企业治理」：多租户组织、平台管理员、成员激活、计费、审计、权限矩阵版本回滚。这些数据都在 PostgreSQL，表现得很像 SaaS；但真正承载业务价值的代码/产物/环境却不在持久层。这是**数据持久化本末倒置**。
- `preview.Proxy.Register` 的 error 被忽略（`worker.go:1145-1148`），注册失败无提示。

### 5.2 领域逻辑错位与一致性风险

- **HTTP Handler 直接编排长事务与外部副作用**：
  - `handleTransitionRequirement` 在请求内完成：权限判断（handler 内二次判断，违反「路由显式声明权限点」规范）→ 职责分离校验 → 高风险技术复核校验 → 状态跃迁（事务提交）→ 逐仓库 `MergeAndTag`（30 秒超时）→ 失败时用另一个独立 SQL 把状态改回 `reviewing` → 写审计。`router.go:1105-1210`
  - 问题：非原子。多仓库场景下部分仓库成功、部分失败会留下已合并/已打 Tag 的分支，但需求退回 `reviewing`；重试会再次合并/打标（Tag 冲突）；请求超时/客户端断开时状态可能停在中间态；Git 操作在 HTTP 请求线程执行，慢且不可重试、无队列化。
  - `handleTriggerDeployment` 也类似：先建部署记录再入队，失败补偿逻辑散落。
- **状态机被旁路**：状态机 `domain.CanTransition` 只在 `TransitionRequirement` 里校验；Worker 与 Handler 大量直接调用 `UpdateRequirementRuntime` 写状态（`runDevelop` → `testing`、`runTest` → `reviewing/failed/developing`、`runDeploy` → `deployed`、`retest` → `testing`、`retry` 行 1424 直接置 `developing`），`UpdateRequirementRuntime` 只是 `UPDATE requirements SET status=...`（`pgstore_projects.go:890-900`），完全绕过状态机与并发保护。两套状态写入路径是后续状态错乱的根源。
- **Worker 是 2,268 行的「上帝文件」**：`runDevelop/runAnalyze/runTest/runDeploy` 与各类工具函数全在一个文件；`runTest` 单函数约 480 行，混合了门禁、预览注册、分型体检、风险识别、verify agent、报告落库、自动回滚、状态更新、通知。任何一处改动都可能影响整条流水线。
- **Handler 与 Store 的职责混合**：`internal/server/router.go` 2,133 行含 51 个 handler 以及权限、组织上下文、错误处理、AI assist、计费、LLM 连通性测试、预览鉴权等；`project_governance_pr.go` 1,083 行；`store.Repository` 116 个方法一个接口（`store/store.go`），任何消费方都依赖全部方法，测试与实现成本极高。
- **双 Store 并行**：`PGStore`（真实）与 `MemStore`（测试/内存）各实现 116 个方法。`go test` 绝大部分服务端测试跑在 `MemStore` 上，而 `MemStore` 内含硬编码演示数据（`memstore.go:300-340`，如需求 #24、验收项「倒计时 60 秒」等）。内存实现与 PostgreSQL 实现的 SQL/约束/事务行为差异不会被测试发现；`MemStore` 本身维护成本很高（多个 `memstore_*.go` 文件共数千行）。

### 5.3 权限、租户与数据模型

- **权限模型粒度与产品错位**：Casbin 策略模型是 `r = sub, dom, obj, act`，实际只写入 `p, <role>, *, <permission>, *`（`authz/service.go:80-105`），即权限只在「组织 + 角色」维度生效，没有项目级、资源级隔离；所有同组织成员对组织内所有项目一视同仁。真正需要区分的场景（外部验收人只看单个项目、外部客户只验收某个需求、研发只维护指定项目）无法表达。`authz` 的 5 张表 + 乐观锁 + 修订快照 + 回滚，本质上包装了一张「角色-权限」映射表，成本远高于收益（3 个固定角色、16 个权限点）。
- **`requirement:accept` / `project:deploy` 权限没有在路由声明**：路由声明为 `PermProjectWrite`（任何成员都有），handler 内再判断 `s.authz.Can`。规范（`AGENTS.md`、`docs/standards.md`）明确要求所有租户路由显式声明权限点、处理函数内禁止角色判断；这也使路由权限覆盖测试无法发现遗漏。
- **「验收人不能是提交人」规则粗糙**：仅当组织成员数 > 1 时禁止本人验收（`router.go:1122-1132`）；单人工作区允许自验并在审计标注。对非技术用户，「自己提的需求自己点验收」是常态，强制职责分离会阻断单人协作；真正要控制的应是「AI 自测 vs 人工签核」而非「提交人 vs 验收人」。
- **`seq_number` 生成**：`CreateRequirement` 在事务内 `SELECT COALESCE(MAX(seq_number),0) FROM requirements WHERE project_id=$1` 后 +1，未加锁；有唯一索引 `uq_requirements_proj_seq`（`0001_init.sql:298`）兜底，但并发创建会直接报唯一冲突 500/未映射错误。
- **软删除/历史**：`acceptance_check_items`、`acceptance_reports`、`requirement_runs` 均无历史版本与删除留痕；报告只增不改，但验收项被原地覆盖。
- **数据模型里的僵尸字段**：项目 `CreditsBalanceMicros`、`AgentCLIDriver`、`CPU/MemoryMB/Replicas`、`TemplateID` 等大量字段无实际作用或仅展示；`credits_balance_micros` 注释已承认被 Plan+Usage 取代但仍保留。

### 5.4 AI 工程化能力不足

- **无结构化输出契约**：`clarify-draft`、`clarify`、verify agent 全部依赖「从模型回复里截取首尾大括号再 `json.Unmarshal`」（`verify_agent.go:457-475`、`requirement_collab.go:263-270`、`285-295`）。没有 OpenAI `response_format`/工具强制 schema，也没有失败重试与降级采样；解析失败静默回退到硬编码模板，用户与日志都不知道模型到底返回了什么。
- **提示词硬编码在 Go 源码里**：`worker.go:855-940`、`requirement_collab.go:216-245`、`executor.go:285-324`、`verify_agent.go:281-330`；没有版本、没有评测集、没有回归基线；`MaxTokens=1200` 等魔数散落。
- **角色/能力边界靠 prompt 而非工具权限**：编码智能体通过 `buildCodingToolRegistry` 获得写文件/执行命令能力；验证智能体通过 `CloneExcluding("edit_file","write_file")` 只读。但两者共享同一个 `harness.Runner` 与提示词拼接方式，验证智能体仍可执行任意命令（包括写文件、启动服务、修改环境），「只读」只是不提供写文件工具，不构成安全边界。
- **Prompt 规则与产品原则冲突**：`worker.go:897` 要求「若存在直接影响最终交付效果的关键业务歧义……用清晰直白的中文提出最核心的确认问题」——但产品目标是「非必要不打断」，而现有流程里 clarify 与 runAnalyze 都可能挂起 session 等待用户回答（`pending_interaction`），挂起后的入口与提示不清晰；`runAnalyze` 与 `clarify` 又各有一套打断机制。
- **AI 成本/用量可见性有限**：用量按调用记录并计费，但没有「本轮预计消耗」「剩余可用轮次」给用户的直观提示；mock 不计费但仍走完整流水线。

### 5.5 安全与隔离

做得好的：AES-256-GCM 密钥库、密钥元数据脱敏返回、CSRF、会话令牌哈希存储、Cookie HttpOnly、路由此权限中间件、租户 `organization_id` 校验普遍存在、`netguard` 限制 LLM/MCP/Webhook 出站、分享页 HTML 转义。

风险点（列出供修复）：

1. **SSH 默认不校验主机密钥**：`internal/deploy/provider.go:280` `ssh.InsecureIgnoreHostKey()`，仅在配置 `MATRIX_SSH_KNOWN_HOSTS` 时改用 `knownhosts`。面向 SaaS 的远程部署这是 MITM 风险。
2. **仅单主密钥、无轮换**：`secrets.key_version` 字段存在但 `Cipher` 只持有一个 `MATRIX_MASTER_KEY`；无法轮换密钥，泄露即全量失守。
3. **沙箱隔离依赖平台配置**：生产强制 `docker`（`main.go:101-105`），但 docker 驱动以高权限访问宿主机 Docker daemon；容器内资源限制、网络出站策略、镜像白名单未在代码中体现；`Exec` 直接接收模型/用户命令。
4. **试跑台用户输入直接进 shell**：`handleTryAcceptRequirement` 的 HTTP 模式把 `body.Path` 拼进 shell 字符串（对路径做了字符黑名单，但 `Body` 只转义单引号，`Method` 白名单）；command 模式则直接执行用户输入。虽在沙箱内，但用户（或有 `project:write` 的成员）可执行任意命令，且响应直接返回标准输出——这是把「模型/成员任意命令执行」暴露成常态功能。
5. **分享链接 token 位于 URL 路径**（`/share/{token}/...`）会进入访问日志、Referer、浏览器历史；有效期 72h 默认；没有访问次数/密码/撤销审计。
6. **登录限流在进程内存**（`auth/service.go:127` `loginAttempts map`），多副本可绕过；忘记密码限流同样依赖内存。
7. **产物目录权限与隔离**：`/tmp/matrix-artifacts/<org>` 按组织分目录，但文件名由需求 ID + 时间戳组成，`handleServeArtifactFile` 有 org 归属校验（这点正确）；只是持久化与目录穿越之外缺少加密/访问审计。
8. **托管仓库位于 `/tmp`** 且由 `exec.Command("git")` 操作，任何多租户平台把客户源码放临时目录都是不可接受的。
9. **`s.raw("GET /apps/{slug}")` 公开路由**：已发布应用公开可访问是有意设计，但没有提供「密码保护/仅内部访问/下架」能力，也没有速率限制。

### 5.6 工程流程与可观测性

- **无 CI**：仓库没有 `.github/workflows` 或等价配置；所有检查靠本地 `Makefile` 手工执行；`Makefile` 的 `test` 目标用 `./...`，而 `AGENTS.md` 明确提醒 `./...` 会误扫 `web/node_modules` 中的 Go 文件（如果存在），实际执行需小心。
- **测试金字塔倒置**：核心链路（Worker 流水线、Gate、沙箱驱动、部署、队列、Git 操作、PG Store）几乎无单测或只有桩测试；服务端集成测试集中在权限/管理端；UI 测试是「把内存数据塞进 MemStore 然后截图」的验收截图测试（`ui_capture_test.go`），验证的是样式而不是业务流程；E2E 测试需要外部环境变量否则 Skip。
- **可观测性**：结构化日志有 `request_id`/`organization_id`；但无指标（任务耗时、失败率、沙箱启动时间、验收通过率、token 成本分布）、无链路追踪、`/api/health` 不检查数据库/队列/Worker 活性；SSE 每个客户端 400ms 轮询 PostgreSQL（`handleJobSSE`），连接多了会放大数据库压力；Worker 队列注释仍写「LISTEN/NOTIFY」（`internal/queue/queue.go:1`）与 README「不再依赖 LISTEN/NOTIFY」矛盾（实际只用 `pg_notify` 唤醒，无 LISTEN）。
- **错误语义**：`writeJSON`/`apperr` 体系整体统一，但不少 handler 用 `continue`/忽略 error（`_, _ =` 随处可见，尤其 worker 与 streaming artifact 保存），失败被吞后用户看到「成功」或空白。

---

## 6. UI / UX / 视觉与品味

### 6.1 设计与实现脱节

- 设计系统文档要求复用 `primitives.ts` 与 `--mx-*` 变量、禁止内联样式堆砌与硬编码色值。实际：
  - `style=` 内联样式在核心页面大量存在：`mx-requirement-detail-view.ts` 100 处、`mx-settings-view.ts` 98 处、`mx-admin-view.ts` 59 处、`mx-new-project-view.ts` 51 处、`mx-resources-view.ts` 45 处、`mx-app-shell.ts` 32 处；
  - 仍有 78 处硬编码十六进制色值（集中在登录页与少量状态色，如 `mx-auth-view.ts:102-243` 重新定义了一整套 `--mx-*` 变量，等于在登录页维护了第二套主题）；
  - 预览注入脚本 `internal/preview/proxy.go:47-48` 硬编码 `#4F46E5`（旧靛蓝），与 `tokens.css` 的 `#1f5a8a` 深海蓝不一致；
  - `docs/standards.md:43-47` 与 `design-system.md:5-13`、`tokens.css` 对品牌色的描述自相矛盾（靛蓝+紫罗兰+墨绿 vs 深海蓝+松青+暖金）。两份文档都自称「唯一权威基准」。
- 设计系统文档强调 4 态齐全、空列表必须用 `<mx-empty-state>`，实际 `mx-empty-state` 只在少数页面出现，更多页面仍用普通 `div.muted` 文案（检索到 30+ 处「暂无」「当前没有」类文本）；骨架屏、报错态、加载态在部分列表缺失。
- 页面不统一：有的页面用 `.page-header` + `.page-back`，有的直接自定义 `style` 栅格；`mx-requirement-detail-view` 验收台使用大量自定义样式（`dock-drawer`、`acceptance-stage`、`sticky-dock`）。

### 6.2 文案与信息密度

- 仍存在设计规范明令禁止的「解释产品理念/教用户操作/宽慰式」文案：
  - 「可上传手绘草图、参考网站截图或文档，帮助 AI 更精准理解预期。」（`mx-requirement-detail-view.ts` 附件卡片）
  - 「当前处于体验演示模式：尚未配置真实 AI 模型渠道……」（teardown 信息，不应在需求页打扰业务用户）
  - 「AI 产品助手正在梳理需求细节与验收清单」及三步假进度条（`mx-dashboard-view.ts:410-420`）——步骤是静态拼的，不代表真实进度，属于「表演式 AI」。
  - 大量 placeholder 示例混合业务与技术；「请输入需求标题/需求说明/验收标准（每行一条）」尚可，但「AI 帮我理清需求与验收标准」「按我的选择再细化」「确认需求并开始制作」按钮语义相近，用户不清楚区别。
- 关键业务语义没有解释：P0/P1/P2、「轮次」、「沙箱」、「门禁」、「自测 self-test」、「独立验收」；新用户第一次进入工作台面对的是一个「一句话提需求」输入框 + 6 个空列看板，没有任何关于「我会得到什么、怎么验证」的可感知预期。

### 6.3 交互与信任细节

- **一键「验收通过」会立即合并主分支、打 Tag，却没有二次确认**（`mx-requirement-detail-view.ts:693-736` 直接 `transition('accepted')`），也未展示将合并到哪个分支、哪个版本号；这与设计规范「不可逆/高风险操作必须 `appState.confirm`」相悖。
- **验收标准不可勾选/不可修改**，但验收页却围绕「验收标准」展开（显示条数、AI 状态），用户被动观看。
- **`acceptanceDrawer` 抽屉 + 固定底栏 + 页签** 的层级在移动端和窄屏下信息挤压严重；`mx-device-preview` 的 `immersive` 模式内嵌在页面里，同时外面还有 app shell 侧边栏，真实可视区域被压缩。
- **看板使用 `quickDeploy`**（`mx-requirements-view.ts:359-370`）直接调用 `transition('deploying')`，而部署动作应只对 `accepted` 状态开放（后端状态机会拦截，但前端按钮对任意卡片出现？实际 `quickDeploy` 在卡片菜单处——若状态不匹配会报错 toast，属于无效控件）。
- 用户登录后首次 `bootstrap` 组织被停用时，前端只清空数据并依赖页面 shell 展示提示（`app-state.ts:219-237`）；停用态页面与正常页面割裂。

### 6.4 可访问性与响应式

- 大量可点击元素是 `<div @click>` 或 `<button class="card">` 无 `aria-label`/键盘可达性（如 `mx-device-preview` 快照卡片、项目卡片）；焦点管理在自定义弹窗/抽屉中缺失（无 focus trap、Esc 处理需逐个确认）。
- 仅桌面优先设计，表格与 4 列 KPI 卡片在平板/手机上按 CSS 自适应，但验收台、管理端表格未针对窄屏做替代布局；目标用户「非技术业务人员」很可能在手机端查看验收结果，目前关键流（验收、批注）未做移动端优化验证。
- 图表 `mx-charts.ts` 为自绘 SVG，无文本替代/数据表（可访问性与打印不友好）。

### 6.5 审美与品味判断

- **身份感割裂**：登录页是「深海蓝建筑网格 + 暖金 + 松青」的定制品牌语言，进入工作台后变成通用 SaaS 管理后台（灰白卡片 + 蓝色按钮 + 紫色 AI 徽章）；AI 语义色实际是松青（`#1a6b60`），但代码里仍在多处使用「AI 紫」（如 `--mx-ai` 在旧组件/脚本里对应 `#4F46E5` 的残余、`tile-violet`），品牌主色文档也写成靛蓝。视觉上「AI 产品」的常见套路（紫色渐变 + 闪光图标 + 进度条）与品牌文档要求的「克制、高效、企业级专业质感」互相拉扯。
- **页面像「后台功能的陈列」而不是「任务的工作台」**：需求详情页把对齐、制作、验收、日志、会话全部堆在一页的 3 个 Tab + 抽屉 + 底栏；首页把「一句话提需求」+ 待验收 + 进行中 + 我的项目 + AI 助手全部放进来。信息架构不是围绕「我现在要完成哪件事」组织，而是围绕「系统有哪些数据表」组织。
- **排版细节**：标题/徽章/标签尺寸层级多（badge、tag-p0、count、tile、nav-count…），同一页面 4–5 种彩色标签并存；表格缺少统一密度规范；大量「按钮内嵌图标+长文案」造成按钮宽度不一；中文标点与英文术语混排未统一（「AI 帮我理清需求与验收标准」「PRD」「MCP 外部工具」）。
- **值得保留的品味**：`design-system.md` 的克制方向、`tokens.css` 的双主题体系、`mx-device-preview` 的双端对比、`mx-ai-process-bar` 的视觉语言有基础；问题在于没有被强制执行，也没有围绕核心闭环收敛页面。

---

## 7. 技术选型评估

| 领域 | 现状 | 评价 | 建议 |
|------|------|------|------|
| 后端语言/框架 | Go 1.27 + Gin + pgx | 合理，团队可控、并发模型适合长任务 | 保留；但把领域逻辑从 Gin Handler 抽出为应用服务层，Handler 只做协议适配 |
| 前端 | Lit 3 + TS 无框架状态管理，手写 2,000 行组件 + 1,900 行 API client | 轻量但规模化后组件难以测试、状态分散、无路由库 | 保留 Lit 或换 React/Vue 均可，关键不是框架而是：组件拆分、统一 store、类型化 API SDK（由 OpenAPI 生成）、加 Vitest/Playwright 测试 |
| 数据库 | PostgreSQL 18 个迁移，116 方法 Repository | 选型正确；迁移纪律可用，但接口过大、MemStore 重复、缺事务边界设计 | 按聚合拆 Repository（ProjectRepo、RequirementRepo、AcceptanceRepo、BillingRepo…），领域服务显式事务；去掉生产无用的 MemStore，测试用 testcontainer 跑真 PG |
| 异步任务 | 自研 PG 队列（SKIP LOCKED + 租约） | 选型合理，代码基本可用；但无重试退避/死信处理细节、无任务超时取消传播、业务逻辑与任务耦合 | 保留 PG 队列或换 River/Asynq 等成熟库（River 原生 PG），补超时、重试、幂等、可观测性 |
| 沙箱 | Docker SDK 自研驱动 + local + cloud 占位 | Docker SDK 正确；但缺运行时生命周期（启动/健康检查/端口映射/日志/停止）、资源配额、镜像预置管理、网络策略；`cloud` 驱动未真正实现 | 把「应用运行时」提升为一等能力：Container Runner（启动命令、端口、健康检查、环境变量、卷、日志、TTL、每轮快照）；Windows 本地开发用 WSL2/Docker Desktop 而非 local PowerShell 驱动 |
| 浏览器自动化 | chromedp | 能用但 API 偏底层，截图/上下文/网络/可访问性能力都要手写；无 trace、无多浏览器 | 换 Playwright（Go 可用 playright-go 或独立 Node runner 服务），支持 storageState、trace、network、a11y、多页面流程录制与回放；截图/视频/trace 存对象存储 |
| 权限 | Casbin + 5 张表 + 修订回滚 + 平台管理员 | **过度设计且粒度过粗**：实际只有 3 角色 × 16 权限，obj 恒为 `*`，没有资源级授权；却引入策略持久化、版本、回滚、审计等复杂度 | 回到简单 `role → permission` 映射（DB 或配置，带版本即可） + 真正的项目级成员/角色（ProjectMember/Reviewer/Guest）与需求级验收权限；只有当出现可配置的 ABAC 需求时才引入 Casbin |
| LLM 接入 | 官方 SDK（OpenAI Responses、Anthropic、Gemini）+ BYOK + 平台引擎目录 + 定价版本 | 方向正确；但模型层抽象很薄，mock 回退污染业务；无结构化输出保障；定价/引擎目录对核心闭环非必要 | 保留多厂商适配；强制结构化输出（工具调用/JSON Schema）并校验重试；把 mock 严格限制在测试环境且业务层显式标记 `simulated`，不得写入通过结论；价格与计费可以先简化或后置 |
| 认证 | 自研会话（Cookie + 哈希 + CSRF）+ 激活/找回 + 组织切换 | 实现较完整，安全细节（Argon2id、令牌哈希、CSRF、会话吊销）做得不错；但限流内存化、无多因素、无 OAuth 登录（字段有 `github_id` 但未见实现） | 短期保留；中期可评估成熟 IdP（OIDC）或至少把限流放 Redis/PG；加审计与多设备会话管理 |
| 部署 | 自研 Docker/SSH + Caddy Admin API + 静态目录拷贝 | 对非技术 SaaS 用户没有必要自建这套；SSH 默认忽略主机密钥；静态站放 /tmp；蓝图可简化 | 核心阶段直接依托平台容器运行时发布应用（预览与生产同源）；外部服务器部署降级为「研发模式」可选插件；域名/HTTPS 走成熟反向代理平台而非手写 Caddy 集成 |
| 存储 | 全部本地磁盘 / `os.TempDir()` | **必须替换** | 对象存储（S3/OSS/MinIO）放产物、截图、源码归档、发布包；仓库用托管 Git 服务或持久卷；所有索引与状态进 PostgreSQL |
| 前端测试与 CI | 无 | 缺失 | GitHub Actions/GitLab CI：gofmt/vet/fix/lint/typecheck/build + 单测 + testcontainers 集成测试 + Playwright 冒烟；合并门禁 |
| 可观测性 | slog + 请求 ID | 不足 | 接入 OpenTelemetry（trace/metrics/logs）或至少 Prometheus 指标 + 结构化任务事件表；健康检查覆盖 DB/队列/Worker/对象存储 |

---

## 8. 如果重来：重建蓝图（不迁就现有代码）

### 8.1 产品概念先收敛

**对外只保留一个核心心智模型**：
> 「说出你要的软件 → 和 AI 把需求和验收标准对齐清楚 → AI 做出来并自己证明给你看 → 你在一个真实可用的环境里验收 → 通过后上线。」

对应地：

1. **默认给业务用户的界面只保留 4 个主概念**：项目（应用）、需求（要改什么）、验收标准（怎么算对）、验收记录（证据 + 结论）。其余全部收纳进「研发模式」开关（角色/开关控制），普通用户默认不可见：Git 仓库、分支、PR、Docker/SSH、数据库、环境变量、模型渠道、MCP、密钥、权限矩阵、计费细节。
2. **类型不是让用户选的表单题，而是由产品形态自然得出的**（Web 应用 / 网页后台 / 命令行工具 / 桌面软件 / 后端服务 / 其他）。首页创建应用时只问「它长什么样、给谁用、在哪儿用」，项目形态作为可修改属性自动推断并展示；「一句话提需求」在没有选中项目时先给出 1–2 个业务选项（如「做成网页/手机能打开的页面」还是「做成能在电脑上运行的小工具」），或者创建后允许一键改型并重生成脚手架，而不是静默默认 Web CRM。
3. **高级能力按角色隔离**：开发者/管理员才有仓库与部署配置；普通业务用户只看到「服务状态、预览链接、验收结果」。
4. **去掉「体验演示模式」这种半成品状态**：没有真实模型或没有可运行环境时，产品应明确停在「尚未开始制作：缺少 AI 引擎配置，请联系管理员/前往配置」，且所有状态必须标注 `未验证`，禁止产出任何「已通过」记录。

### 8.2 核心领域模型（建议重画）

```
User / Organization / ProjectMember(role: owner|admin|builder|reviewer|guest)
Project: id, name, intent_summary, form(web_app|web_admin|cli|desktop|backend|general), runtime_spec
Requirement: id, project_id, title, goal, background, audience[], in_scope[], out_of_scope[],
             key_flows[], constraints[], priority(business: must|should|could),
             status, current_cycle_id
AcceptanceSpec (versioned, per requirement cycle):
  - items: [{ id, text, category(flow|data|error|visual|performance|compat), verifier(manual|auto|both), evidence_requirement }]
  - immutable once cycle starts; changes create new version with diff
Run / Cycle: attempt number, base_commit, changeset, test_report, runtime_session_id
Evidence (append-only): { id, run_id, type(pytest|build|e2e|screenshot|video|api_probe|manual_sign), uri, hash, created_at, produced_by }
Verification:
  - AutoCheck: deterministic command/assertion result
  - AgentReview: model verdict (advisory only, clearly labeled)
  - SignOff: { item_id, verdict(pass|fail|waived), by, note, at, evidence_ids[] }
Decision: { requirement_cycle_id, verdict(accepted|rejected), signed_by, at, release_tag? }
Release: only from accepted Decision; deployment records tied to artifacts + environment health
```

关键变化：
- **验收标准是一等公民、版本化、可编辑**，用户能随时新增/修改/删除/排序/合并；已开始的轮次冻结版本，修改生成新版本并记录差异；每一条标准必须有「如何验证」字段（自动验证 / 人工确认 / 两者）。
- **每个结论必须挂 Evidence，Evidence 不可变且可追溯**；AI 的判断是 `AgentReview`（建议），不能替代 `AutoCheck` 与 `SignOff`。
- **`Decision` 与 `Report` 分离**：报告是每轮事实集合，Decision 是人工签核和最终裁定。
- **`verified` / `unverified` / `failed` 三态显式**，`unverified` 不得自动进入「待验收」，除非用户明确选择「无自动测试，人工验收」。

### 8.3 验收协议（按类型定义「可运行交付」与「可执行验收」）

所有类型统一遵守 4 条原则：
1. **运行优先**：没有可运行的交付环境，不得宣称可验收；
2. **声明式运行清单（Runtime Manifest）**：每个项目必须生成并维护一个 `matrix.runtime.json`（由 AI 推断/生成、开发者可改），描述：构建命令、启动命令、端口、健康检查路径、依赖安装命令、测试命令、必需环境变量、数据初始化命令、类型专属字段（CLI 的入口命令与示例调用、桌面端的产物路径与启动方式）。
3. **验收脚本化**：AI 每个需求必须同时交付「验收执行清单」（机器可执行的检查定义：浏览器流程 / API 调用序列 / CLI 调用序列 / 文件/产物断言），与验收标准逐条映射；
4. **用户验收环境**：每轮产出启动一个持久化的验收环境实例（容器/进程 + 数据库/种子数据），暴露稳定 URL（Web/后端）或可下载产物（CLI/桌面），并在保活期内可从任意实例访问（存 DB + 对象存储，不存内存）。

#### 五类形态差异化矩阵（建议目标态）

| 维度 | Web 应用（含前端） | 后端服务（API） | CLI 工具 | 桌面应用 | 通用/脚本 |
|------|-------------------|----------------|----------|----------|-----------|
| 交付物 | 可访问站点（构建产物 + 运行进程） | 运行中的服务 + 契约（OpenAPI/端点清单） | 可执行入口（构建产物/安装方式）+ `--help` | 可下载安装包 + 启动方式 | 产物/脚本 + 说明 + 测试 |
| 运行环境 | 静态/Node/容器，按 Manifest 启动，端口映射 + 健康检查 | 容器/进程启动，自动迁移/种子数据，健康检查 | 沙箱内一次性命令会话 + 可交互会话（可带状态） | 容器内无头/虚拟显示启动或返回可下载产物 + 本地验收指南 | 容器内一次性执行 + 产物列表 |
| 自动验收（确定性） | Playwright：页面流程脚本（点击、表单、登录、空态、错误态）、网络请求失败断言、控制台错误、双视口截图、关键文本断言、可访问性扫描 | 启动服务 → 按端点清单发请求（正常/边界/未授权）、校验状态码/schema/关键字段、数据库种子后校验 | 对 Manifest 中列出的示例命令逐条执行，断言退出码/输出格式/边界错误用例；交互式用预置 stdin 序列 | 启动应用（或验证安装包结构/签名）、自动化检查启动成功、关键窗口/单元测试 | 按 Manifest 执行检查命令 + 产物断言（文件存在且可解析、测试通过、README 关键段） |
| AI 验收 | 仅作为建议：对照截图/流程结果评估体验与需求一致性，输出「疑点清单」，不写 passed | 同左（可读 OpenAPI + 响应样本） | 同左 | 同左 | 同左 |
| 用户验收动作 | 打开真实环境点选体验 + 逐条勾选「通过/不通过」+ 批注截图 | 打开「接口调试台」但以业务语言组织（如「查询订单」表单：填订单号→查看结果），逐条勾选 | 在「命令行体验台」选择示例命令或输入参数，立刻看到真实输出；逐条勾选 | 下载产物/安装包 + 查看自动检查结果 + 逐条勾选 | 查看产物/运行结果 + 逐条勾选 |
| 不通过时的反馈 | 截图批注 + 验收项勾选「不通过」→ 绑定到具体验收项与页面区域 | 同左，接口结果可标「预期/实际」 | 输入/输出差异描述 | 截图或运行日志 | 同左 |
| 用户需要提供 | 基本业务描述、参考图（可选） | 业务场景描述、样例数据（可选） | 示例命令与输入样例（可选，由 AI 推断） | 目标平台（Windows/macOS/Linux，可推断默认） | 业务目标 |

这样每个类型都有**专属的运行方式、自动断言集合、用户验收动作**，而不是用同一套「构建+测试」门禁和同一个只读页面硬套。

### 8.4 目标架构

```
[Web 前端（业务用户视图 / 研发模式）]
        │  REST + SSE/WebSocket（持久化事件流，非轮询 DB）
        ▼
[API 层：仅鉴权、校验、协议适配]
        ▼
[应用服务层：ProjectService / RequirementService / AcceptanceService /
  RunOrchestrator / SignOffService / ReleaseService]  ← 领域规则、状态机（唯一写入口）、事务边界
        ▼
[领域事件 outbox → Worker（任务编排）]
   ├── AgentRuntime：CodingAgent / VerifyAgent（工具权限最小化，结构化输出，Prompt 版本化+评测）
   ├── AppRunner：按 Runtime Manifest 启动应用（docker 容器生命周期、健康检查、端口、日志、TTL）
   ├── CheckRunner：按项目类型执行确定性检查（Playwright / HTTP probe / CLI runner / artifact inspector）
   └── EvidenceStore：对象存储（截图/视频/trace/日志/产物）+ 哈希索引
        ▼
[PostgreSQL：业务实体 + 事件/证据索引 + 任务队列（River/pgque）]
[对象存储：产物、截图、日志、归档源码]
[执行集群：每租户/需求隔离的容器，资源配额、网络策略、只读根文件系统]
```

关键架构约束（用于指导重建，避免重蹈覆辙）：
- **唯一写入状态机**：任何状态变更只能经过领域服务 + 事务 + 领域事件；Worker 也不能直接 `UPDATE status`。
- **外部副作用（Git 合并/打标、部署、通知、LLM 调用）全部异步化**，请求线程只做校验、落库、入队；失败用 outbox 重试/补偿。
- **无进程内业务状态**：预览、保活、限流、去重、幂等 key、任务租约全部进 DB/Redis；支持多副本与滚动发布。
- **产物与仓库不放 `/tmp`**：对象存储 + 持久卷（或托管 Git），并做生命周期与租户隔离。
- **单 Store**：删除 MemStore 生产级模拟；测试用真实 PostgreSQL（testcontainers）与容器运行时；测试数据由工厂构造，不塞演示数据。
- **认证授权**：保持 Argon2id、Cookie 哈希、CSRF；增加项目级成员与角色（reviewer/guest）、限流持久化；SSH 强制 known_hosts。
- **可观测**：每需求一条可追踪的 trace（需求 → 轮次 → 任务 → agent turns → 检查 → 证据），关键指标暴露给运维与产品看板。

### 8.5 需要删除/合并/降级的东西（「推翻」清单）

可以直接删掉或移到「研发模式/后续版本」而不伤害核心闭环：

- 平台管理端（组织/用户/权限矩阵/修订回滚/平台审计）→ 简化为最小的「组织与成员管理」；权限用简单表；
- Casbin 及 5 张权限表与版本回滚 → 删除，换成 role→permission 映射 + 项目成员表；
- 计费、套餐、Credits 账本、价格版本 → 移出主产品（若商业化需要，作为独立 billing 服务后置）；
- 部署中心的 Docker/SSH/域名/Caddy/回滚 → 第一阶段只保留「平台托管运行环境」一种发布方式；SSH/自定义域名全部后置；
- 外部 Git 仓库接入向导的三步技术配置（部署平台/存储中间件）→ 改为 AI 自动探测 + 默认平台托管，技术项折叠到研发模式；
- MCP 外部工具、多模型 BYOK 渠道、密钥库页面、Webhook 通知渠道 → 设置页保留极简「AI 引擎状态」（平台统一提供）即可；BYOK/MCP 归研发模式；
- 项目设计风格提取/精炼、项目长期记忆、PR 创建/合并、源码导出、点选批注（保留？批注是验收刚需，但应收敛为「截图批注 + 绑定验收项」）、全局 AI 助手抽屉 → 逐个评估，非核心先下架；
- 外部 Coding CLI 驱动残壳（`agent_mode=cli` 501）→ 删除或明确隐藏；
- 完整的 `MemStore` 实现 → 删除；
- `mx-admin-view.ts`、`mx-settings-integrations-panel.ts`、`mx-project-style-panel.ts` 等巨型非核心页面 → 拆分或下线；
- `web/src/api/client.ts` 1,900 行手写类型 → 由 OpenAPI 生成类型客户端，按领域拆分。

### 8.6 分期路线与验收指标

**Phase 0（止血，1–2 周）——让「真实验收」名副其实**
1. 实现并接入 `AppRunner`：每轮验收按 `Runtime Manifest` 启动应用（支持静态/Node/Python/Go 容器），健康检查，生成真实可访问的验收 URL；预览与分享路由改为 DB/对象存储驱动，重启不丢。
2. 删除 Mock 验收的 `passed` 产物：mock 模式下 verify 不落库、不显示通过，状态停在「未验证」并明确提示。
3. 修复验收标准：提供增删改/排序/重新生成 API（`PUT /requirements/{id}/acceptance-items` 等），创建轮次时冻结版本；实现逐条 `SignOff`；验收报告记录 `Decision` 与 `ReviewNote`。
4. 把验收通过与合并/打标解耦：`accept` 只记录签核与生成不可变验收记录，合并/打标异步执行并在失败时保持「已签核但合入失败」的清晰状态（可重试），不再回滚已发生的合并。
5. 「验收通过」加二次确认，展示将执行的结果。

**Phase 1（核心闭环，4–8 周）——按类型重建验收**
1. Runtime Manifest 生成与校验（AI 产出 + 用户可改 + 每轮更新）。
2. Playwright 检查器：按验收标准生成并运行 E2E 脚本（登录/主流程/空态/错误态/双视口/网络与控制台错误/截图），输出逐条标准映射的确定性结果与证据。
3. 后端/CLI/桌面/通用检查器：按 8.3 矩阵建立对应 Runner 与验收 UI（业务化表单，不让用户写 shell/JSON）。
4. 验收主页重构：一屏内完成「需求与验收标准（可编辑）→ 逐条结果（证据可点开）→ 真人体验 → 通过/不通过（逐条签核）」，技术细节折叠到「研发详情」。
5. 修复 Gate：安装依赖、Monorepo/多包管理器探测、超时/重试、失败自动修复加轮次上限与用户可见预算、`unverified` 不再等同通过。

**Phase 2（架构与持久化，4–8 周）**
1. 状态机单一写入口 + Outbox 事件 + 异步副作用；拆分 `worker.go` 与 `router.go`。
2. 存储迁移：对象存储（证据/产物/归档）、托管 Git 仓库持久化、发布目录持久化；预览/保活/限流/幂等全量入库。
3. Store 拆分 + 删除 MemStore + 真实 PG/容器集成测试；引入 CI（lint/build/test/e2e/Playwright）。
4. 权限与租户简化；项目成员/评审人/访客角色。
5. 可观测性与 SLO 看板。

**Phase 3（收敛与体验）**
1. 信息架构与视觉系统统一（单一设计 token 权威、移除内联样式、删减非核心页面、移动端验收流）。
2. 研发模式/高级功能按角色收拢；删减清单执行。
3. 提示词版本化与离线评测集（需求澄清、验收脚本生成、修复质量）；上线 A/B 与回归。
4. 商业化/企业治理按需重新引入（独立 billing/SSO）。

**验收指标（建议作为产品健康度看板）**
- 真实可运行验收环境生成率（应接近 100%）
- 验收标准自动证据覆盖率（每条标准都有确定性 Evidence 或明确的「需人工」标记）
- 假绿率（标 pass 但实际不可用 / 用户驳回率）= 0
- 用户从「提交需求」到「首次可点开真实验收环境」时长
- 验收→上线一次通过率、返工轮次分布、每轮成本
- 预览/证据在重启、发版后的可用率（目标 100%）
- 关键 UI 流程 E2E 覆盖率、后端核心服务单测覆盖

---

## 9. 文档与现实不一致清单（需立即修正或明确删除）

| 文档表述 | 现实 | 证据 |
|---------|------|------|
| README/Roadmap：支持业务验收标准清单实时维护 `PUT /api/v1/requirements/{id}/check-items` | 路由不存在；验收标准创建后只读，`confirm-prd` 仅追加 | 路由表全量检索无此接口；`mx-requirement-detail-view.ts:1750-1790` |
| README/Roadmap：三端实时预览、三端实时试玩、真实验收台 | `StartApp` 无任何调用；仅静态 `index.html` 目录可预览；后端接口试跑 curl 未启动服务端口 | `worker.go:1140-1155`、`gate.go`、`requirement_collab.go:484-548` |
| Roadmap：五类项目形态全链路差异化自测与验收 | 仅提示词 + 5 个事后扫描函数；模板全为静态 HTML；预览/部署不分型 | 第 2.2、4.3 节 |
| Roadmap/README：免登录分享链接 | 依赖内存预览表或 `/tmp` 已发布目录，重启即失效；未部署项目分享页为空占位 | `handlerPublicSharePreview`、`preview.Proxy` |
| README：容器化部署 = SaaS 平台 | 托管仓库/发布产物/验收截图/预览路由均不在持久层 | 第 4.6、5.1 节 |
| AGENTS/standards：所有租户路由必须显式声明权限点，handler 内禁止角色判断 | `transition` 路由声明 `project:write`，`requirement:accept`、`project:deploy` 在 handler 内判断 | `router.go:166`、`1105-1119` |
| design-system.md（深海蓝/暖金/松青）vs docs/standards.md（靛蓝/紫罗兰/墨绿） | 两份文档对同一 token 给出不同品牌色；代码 tokens 为深海蓝/暖金/松青，预览脚本仍用旧靛蓝 `#4F46E5` | `design-system.md:11`、`docs/standards.md:43-44`、`tokens.css:3-51`、`preview/proxy.go:47-48` |
| README：不再依赖内存队列或 LISTEN/NOTIFY | 队列代码注释仍写 LISTEN/NOTIFY 且调用 `pg_notify`（无 LISTEN）；Worker 仍有内存 channel 与内存状态表 | `queue/queue.go:1,68`、`worker.go:55-67` |
| Roadmap 护栏：不做内置可视化数据库管理 | 新建外部项目提供 PostgreSQL/Redis/MinIO 存储资源创建面板 | `mx-new-project-view.ts:996-1080` |
| 设计规范：禁止说明性文案、禁止硬编码色值、必须复用空态组件 | 仍有说明性文案、78 处硬编码 hex、大量内联 style、空态多用普通 div | 第 6.1、6.2 节 |
| standards：文件/包命名、代码卫生（不留构建产物与临时文件） | 根目录遗留 `bin/`、`matrix.exe` 未清理（虽被 `.gitignore` 忽略） | 工作区 `ls` 实测 |

---

## 10. 附录：本次审计的复现证据

```bash
# 构建与测试
go build ./cmd/matrix                  # 成功
gofmt -l cmd internal tests            # 无输出
go test ./internal/... ./tests/...     # 全部通过（E2E 未设置 MATRIX_E2E_URL 时 Skip）

# 关键检索
grep -rn "StartApp" internal/          # 仅接口、3 个驱动实现、1 个测试 stub，无生产调用
grep -rn "check-items" .               # 仅 README.md、docs/roadmap.md
grep -rn "Confirmed\|Decision" internal --include=*.go  # 无写入路径
grep -rn "handleTransitionRequirement" -A 40 internal/server/router.go
grep -rn "style=" web/src/views web/src/components | wc -l  # 数百处；明细见 6.1
find web/src -name "*.test.ts" -o -name "*.spec.ts" | wc -l  # 0
# 规模统计：Go 生产 30,816 / Go 测试 5,638 / TS 24,587 行；71 个 Test 函数；18 个迁移
```

**最后一句直话**：这个项目的工程底子（Go、Postgres、官方 SDK、加密、基础权限、测试基线干净）并不差，差的是**取舍和闭环**——把 80% 的精力花在了「看起来像企业 SaaS 的周边」上，而把两个决定产品生死的闭环做成了演示级实现（静态扫描、单次 `--help`、首页截图、mock 全通过、只读验收标准、临时目录存客户代码）。如果不从「验收标准 → 运行环境 → 确定性检查 → 可追溯证据 → 人工签核」这条主链重新设计并砍掉非核心范围，继续在现有代码上叠加功能，只会让「看起来什么都有、实际什么都不算数」的局面更严重。建议接受重写核心验收链路与数据模型，保留可复用的底层设施（加密、认证基础、PG 队列、LLM SDK 适配、设计 token 骨架），按第 8 节分期落地。
