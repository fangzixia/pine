package domain

import "strings"

// ProjectProfile 封装不同软件项目形态（web / cli / backend / desktop）的差异化产品对齐、
// AI 编码自测要求与用户真实验收通道策略，避免用单一方案硬套所有项目类型。
type ProjectProfile struct {
	Type                 string
	Label                string
	SupportsWebPreview   bool
	SupportsVisualCheck  bool
	SupportsCLITrial     bool
	SupportsAPITrial     bool
	ClarifyFocus         string
	CodingSelfTestPrompt string
}

// NormalizeProjectType 将项目形态归一化为受支持的枚举值（web / backend / desktop / cli）。
// 项目类型必须显式且合法，无法识别的输入返回空字符串，由调用方拒绝请求，不再提供兜底类型。
func NormalizeProjectType(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "web":
		return "web"
	case "cli":
		return "cli"
	case "backend", "api", "service":
		return "backend"
	case "desktop":
		return "desktop"
	default:
		return ""
	}
}

// SupportsHostedDeployment 判断该形态是否需要部署到平台托管或外部服务器。
// Web 与后端服务走服务器托管部署；CLI 与桌面端不部署到服务器，直接提供构建产物下载。
func (p ProjectProfile) SupportsHostedDeployment() bool {
	return p.Type == "web" || p.Type == "backend"
}

// ProfileForProjectType 返回指定项目形态对应的差异化策略配置；类型为空或不受支持时返回 false。
func ProfileForProjectType(raw string) (ProjectProfile, bool) {
	switch NormalizeProjectType(raw) {
	case "web":
		return ProjectProfile{
			Type:                "web",
			Label:               "Web 应用",
			SupportsWebPreview:  true,
			SupportsVisualCheck: true,
			ClarifyFocus:        "重点关注使用角色、页面布局与交互流程、数据空态与错误提示、桌面端与移动端体验。",
			CodingSelfTestPrompt: "【Web 应用专项自测要求】\n" +
				"- 优先复用并按需增量补充项目已有自动化测试以覆盖本次改动与边界条件，确保构建与自动化测试全部通过；\n" +
				"- 保持应用入口与启动命令（或静态构建产物）可正常运行；提交后平台将自动启动预览服务、执行双端无头渲染体检与独立验收。",
		}, true
	case "cli":
		return ProjectProfile{
			Type:             "cli",
			Label:            "命令行工具",
			SupportsCLITrial: true,
			ClarifyFocus:     "重点关注输入内容与格式（文件/文本/参数）、期望输出结果形式（可读文本/表格/JSON/输出文件）、退出码与报错提示方式，严禁询问网页布局或移动端适配问题。",
			CodingSelfTestPrompt: "【CLI 工具专项自测要求】\n" +
				"- 必须提供清晰的 `--help` 使用说明、合理的退出码（成功 0 / 异常非 0）与友好中文错误提示；\n" +
				"- 优先复用并按需增量补充项目已有自动化测试覆盖改动子命令与边界输入，并在交付前真实执行一次样例命令验证输出符合预期；\n" +
				"- 构建出可直接分发的命令行产物（如可执行文件或分发包）并输出到 bin/ 或 dist/ 目录，供用户在验收台直接下载。",
		}, true
	case "backend":
		return ProjectProfile{
			Type:             "backend",
			Label:            "后端服务",
			SupportsAPITrial: true,
			ClarifyFocus:     "重点关注业务输入与返回结果、权限与数据安全边界、失败时的业务提示语与数据保存要求，严禁询问页面配色或移动端排版问题。",
			CodingSelfTestPrompt: "【后端服务专项自测要求】\n" +
				"- 优先复用并按需增量补充项目已有单元与集成测试（覆盖本次改动接口的正常流程、参数校验与权限边界），全部跑通；\n" +
				"- 尽量提供健康检查端点（如 `/health`）与清晰的接口契约说明，方便用户在验收台直接试跑验证。",
		}, true
	case "desktop":
		return ProjectProfile{
			Type:         "desktop",
			Label:        "桌面端应用",
			ClarifyFocus: "重点关注核心窗口与操作流程、本地文件读写或快捷键需求、离线与异常状态提示。",
			CodingSelfTestPrompt: "【桌面端应用专项自测要求】\n" +
				"- 优先复用并按需增量补充项目已有自动化测试覆盖本次核心改动，并确保完整构建通过；\n" +
				"- 打包生成可直接安装运行的桌面端产物（如 .exe / .msi / .dmg / .AppImage / .deb）并输出到 dist/ 或 release/ 目录，供用户在验收台直接下载安装。",
		}, true
	}
	return ProjectProfile{}, false
}
