package domain

import (
	"fmt"
	"strings"
)

// ClarifyQuestionTemplate 描述按项目类型定制的产品维度澄清选择题模板。
type ClarifyQuestionTemplate struct {
	ID          string
	Question    string
	Options     []string
	Recommended string
}

// ProjectProfile 封装不同软件项目形态（web / cli / backend / desktop / general）的差异化产品对齐、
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
	FallbackQuestions    []ClarifyQuestionTemplate
}

// NormalizeProjectType 将项目形态归一化为受支持的枚举值（默认 general）。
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
		return "general"
	}
}

// ProfileForProjectType 返回指定项目形态对应的差异化策略配置。
func ProfileForProjectType(raw string) ProjectProfile {
	switch NormalizeProjectType(raw) {
	case "web":
		return ProjectProfile{
			Type:                "web",
			Label:               "Web 应用",
			SupportsWebPreview:  true,
			SupportsVisualCheck: true,
			ClarifyFocus:        "重点确认使用角色、页面布局与交互流程、数据空态与错误提示、桌面端与移动端体验。",
			CodingSelfTestPrompt: "【Web 应用专项自测要求】\n" +
				"- 为核心页面与交互编写自动化测试并跑通构建；\n" +
				"- 确保产物可直接静态预览或启动预览服务，无白屏、无控制台运行异常、桌面端与移动端排版正常。",
			FallbackQuestions: []ClarifyQuestionTemplate{
				{
					ID:          "q_audience",
					Question:    "这个页面主要给谁使用？",
					Options:     []string{"团队内部成员日常使用（推荐）", "外部客户或访客直接使用", "仅管理员查看与管理"},
					Recommended: "团队内部成员日常使用（推荐）",
				},
				{
					ID:          "q_scope",
					Question:    "第一版交互重点做到什么程度？",
					Options:     []string{"先跑通核心页面与主流程（推荐）", "同时支持搜索、筛选与批量操作", "重点打磨视觉展示与手机端体验"},
					Recommended: "先跑通核心页面与主流程（推荐）",
				},
			},
		}
	case "cli":
		return ProjectProfile{
			Type:             "cli",
			Label:            "命令行工具",
			SupportsCLITrial: true,
			ClarifyFocus:     "重点确认输入内容与格式（文件/文本/参数）、期望输出结果形式（可读文本/表格/JSON/输出文件）、报错时的提示方式，严禁询问网页布局或移动端适配问题。",
			CodingSelfTestPrompt: "【CLI 工具专项自测要求】\n" +
				"- 必须提供清晰的 `--help` 使用说明、合理的退出码（成功 0 / 异常非 0）与友好中文错误提示；\n" +
				"- 为每个核心子命令与边界输入编写自动化测试，并在交付前真实执行一次样例命令验证输出完全符合预期。",
			FallbackQuestions: []ClarifyQuestionTemplate{
				{
					ID:          "q_cli_output",
					Question:    "工具执行完成后，期望以什么形式查看结果？",
					Options:     []string{"直接打印清晰的中文汇总结果（推荐）", "输出结构化 JSON 方便其他工具衔接", "将结果保存为本地文件（如 CSV/Markdown）"},
					Recommended: "直接打印清晰的中文汇总结果（推荐）",
				},
				{
					ID:          "q_cli_error",
					Question:    "遇到无效输入或文件缺失时如何处理？",
					Options:     []string{"给出明确中文原因与修正建议并安全退出（推荐）", "跳过异常项继续处理其余内容并汇总报告", "自动创建默认配置或空文件"},
					Recommended: "给出明确中文原因与修正建议并安全退出（推荐）",
				},
			},
		}
	case "backend":
		return ProjectProfile{
			Type:             "backend",
			Label:            "后端服务",
			SupportsAPITrial: true,
			ClarifyFocus:     "重点确认业务输入与返回结果、权限与数据安全边界、失败时的业务提示语、是否需要健康检查与数据持久化，严禁询问页面配色或移动端排版问题。",
			CodingSelfTestPrompt: "【后端服务专项自测要求】\n" +
				"- 为核心业务接口编写单元与集成测试（覆盖正常流程、参数校验失败与越权场景），并全部跑通；\n" +
				"- 尽量提供健康检查端点（如 `/health`）与清晰的接口契约说明，方便用户在验收台直接试跑验证。",
			FallbackQuestions: []ClarifyQuestionTemplate{
				{
					ID:          "q_api_access",
					Question:    "这项服务能力的访问范围是？",
					Options:     []string{"仅已登录的业务成员可调用（推荐）", "对外公开查询，写操作需要鉴权", "仅内部系统或管理员调用"},
					Recommended: "仅已登录的业务成员可调用（推荐）",
				},
				{
					ID:          "q_api_scope",
					Question:    "异常输入或重复提交时期望如何保障？",
					Options:     []string{"返回明确中文提示并拒绝非法数据（推荐）", "自动去重保证多次提交结果一致", "记录失败详情方便后续排查"},
					Recommended: "返回明确中文提示并拒绝非法数据（推荐）",
				},
			},
		}
	case "desktop":
		return ProjectProfile{
			Type:         "desktop",
			Label:        "桌面端应用",
			ClarifyFocus: "重点确认核心窗口与操作流程、本地文件读写或快捷键需求、离线与异常状态提示。",
			CodingSelfTestPrompt: "【桌面端应用专项自测要求】\n" +
				"- 为核心业务逻辑编写自动化测试并确保完整构建通过，输出可验证的构建产物与操作验收步骤。",
			FallbackQuestions: []ClarifyQuestionTemplate{
				{
					ID:          "q_desktop_flow",
					Question:    "打开应用后，用户最常做的第一步操作是？",
					Options:     []string{"直接进入主工作区处理任务（推荐）", "先打开或导入本地文件/目录", "查看历史记录并继续上次工作"},
					Recommended: "直接进入主工作区处理任务（推荐）",
				},
			},
		}
	default:
		return ProjectProfile{
			Type:         "general",
			Label:        "通用软件",
			ClarifyFocus: "重点确认核心使用场景、输入与预期输出、关键边界规则，避免引入无关的技术参数。",
			CodingSelfTestPrompt: "【通用软件自测要求】\n" +
				"- 针对每条验收标准编写可重复运行的自动化测试并确保构建与测试全绿；\n" +
				"- 若生成可预览界面则确保页面可正常打开，若为非界面工具则提供清晰的可复现验证示例。",
			FallbackQuestions: []ClarifyQuestionTemplate{
				{
					ID:          "q_audience",
					Question:    "这个功能主要给谁使用？",
					Options:     []string{"团队内部成员日常使用（推荐）", "外部客户或访客直接使用", "仅管理员配置与查看"},
					Recommended: "团队内部成员日常使用（推荐）",
				},
				{
					ID:          "q_scope",
					Question:    "希望第一版重点做到什么程度？",
					Options:     []string{"先跑通核心流程，体验清晰稳定（推荐）", "覆盖更多筛选与批量处理场景", "重点补充异常处理与结果汇总"},
					Recommended: "先跑通核心流程，体验清晰稳定（推荐）",
				},
			},
		}
	}
}

// DefaultCriteria 返回按项目形态定制的默认业务验收标准。
func (p ProjectProfile) DefaultCriteria(title string) []string {
	t := strings.TrimSpace(title)
	if t == "" {
		t = "本需求"
	}
	switch p.Type {
	case "cli":
		return []string{
			fmt.Sprintf("执行「%s」对应命令能按预期输出准确结果并返回正常状态", t),
			"运行 --help 可查看清晰的中文用法与参数说明",
			"传入缺失或非法输入时给出明确中文提示且不会崩溃",
		}
	case "backend":
		return []string{
			fmt.Sprintf("「%s」核心业务能力按预期返回正确数据与状态", t),
			"非法参数、越权访问与空数据场景均返回清晰中文错误提示",
			"全部自动化接口与单元测试运行通过",
		}
	case "desktop":
		return []string{
			fmt.Sprintf("「%s」主流程操作顺畅，窗口交互响应及时", t),
			"异常操作或文件不可用时有清晰中文提示且不会闪退",
			"应用构建与核心逻辑自动化测试全部通过",
		}
	case "web":
		return []string{
			fmt.Sprintf("「%s」主流程操作顺畅，点击与提交后有清晰反馈", t),
			"没有数据时展示友好引导，填写错误时给出明确中文提示",
			"在电脑与手机屏幕上都能完整清晰展示，无错位遮挡",
		}
	default:
		return []string{
			fmt.Sprintf("「%s」核心功能按描述准确完成并可验证", t),
			"异常与边界输入有清晰的中文反馈提示",
			"自动化构建与功能自测全部通过",
		}
	}
}
