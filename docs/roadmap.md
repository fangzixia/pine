# Matrix 产品能力路线图（Roadmap）

## 产品定位

Matrix 是面向**非技术产品与业务用户**的 SaaS 化软件研发平台（网页版 Codex）：
- 核心聚焦两大能力：**① 产品维度需求对齐** 与 **② 自动化自测 + 用户真实验收**；
- 隐藏 Git 分支、构建脚本、容器端口等底层研发心智，技术细节统一折叠供研发团队按需接管；
- 支持通用软件形态（Web、后端服务、桌面端、CLI），同时保留外部 Git 仓库接入、PR 合并与源码导出。

## 范围护栏

- 不做蓝绿/滚动无停机发布
- 不做内置可视化数据库表格管理（BaaS）
- 不集成外部 Coding CLI 驱动与 Vercel / Cloudflare
- 不做沙箱内嵌 Web 终端或在线代码编辑器

---

## 已交付核心能力

### 1. 网页版 Codex 需求对齐工作台
- 首页与需求页原位支持自然语言提需求、多轮产品维度选择题澄清（`clarify-draft` / `clarify`）、参考图与文档上传、业务验收标准清单实时维护（`PUT /api/v1/requirements/{id}/acceptance-items` 与逐条签核 `POST /api/v1/requirements/{id}/acceptance-items/{itemId}/signoff`）。

### 2. 自动化自测与用户真实验收台
- **零配置自测引擎**：自动探测 Node / Go / Python / Rust / 纯静态 Web 项目并执行构建与测试，输出面向业务用户的中文结构化自测体检报告，支持一键重新自测（`POST /api/v1/requirements/{id}/retest`）。
- **五类项目形态全链路差异化自测与验收**：
  - `web`：三端实时预览 + 无头 Chromium 白屏/JS 异常体检与双端截图 + AI 界面一致性体检 +「指哪改哪」点选标注 + 免登录分享链接；
  - `cli`：自动探测入口并运行 `--help` 冒烟体检 +「命令行实测体验台」在线试跑；
  - `backend`：自动扫描业务路由契约与单测核验 +「接口能力验收台」点选路由发起 HTTP 试调；
  - `desktop`：框架识别（Tauri/Electron/Wails）与安装包产物扫描 +「桌面端产物验收台」与源码导出；
  - `general`：文档/测试/构建产物完整性核验 +「软件交付物核验台」与可选命令验证。

### 3. 生产托管、三级权限与生态扩展
- 平台全托管发布与一键版本回退、自定义域名与自动 HTTPS、线上健康诊断、沙箱空闲 GC。
- 平台系统管理员 → 组织所有者/管理员/成员三级正交权限体系（Gin + Casbin + 不可变审计 + 账号激活/找回）。
- 外部 Git PR 创建/合并、完整源码 ZIP 导出、站内与 Webhook 通知、标准 MCP（`modelcontextprotocol/go-sdk`）接入。
