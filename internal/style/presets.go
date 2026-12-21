// Package style 提供面向非技术用户的企业级「产品风格」样板库、AI 风格编译/微调与纯 AI 界面一致性体检能力。
package style

import (
	"fmt"
	"strings"

	"matrix/internal/domain"
)

// ListPresets 返回平台预置的企业级可视化风格样板列表（纯业务语言描述，零技术术语）。
func ListPresets() []domain.StylePreset {
	return []domain.StylePreset{
		{
			ID:             "enterprise_clean",
			Name:           "清爽企业中后台",
			Tagline:        "稳重高效、层次清晰，适合内部管理系统、CRM、订单与审批流程",
			Audience:       "业务运营 · 企业管理 · 多表格流程类应用",
			DefaultColor:   "#2563EB",
			SurfaceColor:   "#FFFFFF",
			SidebarColor:   "#F8FAFC",
			TextColor:      "#0F172A",
			AccentColor:    "#EFF6FF",
			IsDark:         false,
			DefaultDensity: "balanced",
			Highlights:     []string{"清晰左侧导航与白底内容区", "表格与筛选区结构规整", "克制主色，零花哨渐变"},
		},
		{
			ID:             "modern_workspace",
			Name:           "极简现代工作台",
			Tagline:        "精致克制、留白舒展，适合 SaaS 产品、协作工具与面向客户的门户",
			Audience:       "SaaS 协作 · 知识工作台 · 对外客户门户",
			DefaultColor:   "#4F46E5",
			SurfaceColor:   "#FFFFFF",
			SidebarColor:   "#FAFAFA",
			TextColor:      "#18181B",
			AccentColor:    "#EEF2FF",
			IsDark:         false,
			DefaultDensity: "spacious",
			Highlights:     []string{"极细边框与轻盈卡片层级", "充足呼吸感，重点信息突出", "抽屉与弹窗交互顺滑统一"},
		},
		{
			ID:             "pro_analytics_dark",
			Name:           "深色专业数据屏",
			Tagline:        "沉稳专注、高对比度，适合数据看板、运营监控与专业分析平台",
			Audience:       "数据分析 · 监控运维 · 指挥调度中心",
			DefaultColor:   "#38BDF8",
			SurfaceColor:   "#111827",
			SidebarColor:   "#0B1120",
			TextColor:      "#F8FAFC",
			AccentColor:    "#1E293B",
			IsDark:         true,
			DefaultDensity: "compact",
			Highlights:     []string{"深色护眼基底与高对比指标", "数字等宽对齐，图表配色统一", "信息密度高而不杂乱"},
		},
	}
}

// GetPreset 按 ID 查找预置风格样板，未命中时回退至「清爽企业中后台」。
func GetPreset(id string) domain.StylePreset {
	presets := ListPresets()
	for _, p := range presets {
		if p.ID == id {
			return p
		}
	}
	return presets[0]
}

// NormalizeDensity 规范化页面松紧度取值。
func NormalizeDensity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "compact", "balanced", "spacious":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "balanced"
	}
}

// DensityLabel 返回面向业务用户的松紧度中文标签。
func DensityLabel(density string) string {
	switch NormalizeDensity(density) {
	case "compact":
		return "信息紧凑（同屏展示更多数据）"
	case "spacious":
		return "清爽舒展（留白充足、阅读轻松）"
	default:
		return "标准均衡（兼顾信息量与舒适度）"
	}
}

// DefaultStyleSummary 生成面向非技术用户的业务化风格摘要。
func DefaultStyleSummary(st domain.ProjectStyle) string {
	preset := GetPreset(st.PresetID)
	color := strings.TrimSpace(st.BrandColor)
	if color == "" {
		color = preset.DefaultColor
	}
	summary := fmt.Sprintf("采用「%s」企业级视觉体系，品牌主色 %s，页面节奏为%s。", preset.Name, color, DensityLabel(st.Density))
	if note := strings.TrimSpace(st.PreferenceNote); note != "" {
		summary += " 业务偏好：" + truncateRunes(note, 80)
	}
	return summary
}

// DefaultCompiledSpec 基于业务风格配置生成严谨的 4 层工程级设计契约（Markdown），
// 用于写入项目根目录 design-system.md 并注入 AI 编码 System Prompt。
func DefaultCompiledSpec(projectName string, st domain.ProjectStyle) string {
	preset := GetPreset(st.PresetID)
	color := strings.TrimSpace(st.BrandColor)
	if color == "" {
		color = preset.DefaultColor
	}
	density := NormalizeDensity(st.Density)

	spacingRule := "卡片内边距 20px，区块间距 20px，表单项间距 16px，表格行高 44px"
	if density == "compact" {
		spacingRule = "卡片内边距 14px，区块间距 14px，表单项间距 12px，表格行高 36px"
	} else if density == "spacious" {
		spacingRule = "卡片内边距 24px，区块间距 24px，表单项间距 20px，表格行高 52px"
	}

	themeSurface := fmt.Sprintf("页面背景 `%s` / 卡片表面 `%s` / 侧边栏 `%s` / 主文字 `%s` / 浅色强调 `%s`",
		preset.SidebarColor, preset.SurfaceColor, preset.SidebarColor, preset.TextColor, preset.AccentColor)

	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s — 企业级产品视觉与交互设计规范\n\n", strings.TrimSpace(projectName))
	sb.WriteString("> 本文件由 Matrix 根据业务团队选定的「产品风格」自动生成与维护。所有页面开发、组件新增与需求迭代必须严格遵守，杜绝页面风格割裂、组件重复造轮子与元素随意堆砌。\n\n")

	sb.WriteString("## 1. 视觉系统（Visual Tokens）\n")
	fmt.Fprintf(&sb, "- **基准风格**：%s（%s）\n", preset.Name, preset.Tagline)
	fmt.Fprintf(&sb, "- **品牌主色**：`%s`（仅用于主操作按钮、激活态导航、关键链接与高亮指标，严禁大面积滥用高饱和底色）\n", color)
	fmt.Fprintf(&sb, "- **基础表面与文字**：%s\n", themeSurface)
	sb.WriteString("- **语义色规范**：成功 `#10B981`、警告 `#F59E0B`、危险/错误 `#EF4444`、信息 `#3B82F6`；状态徽章统一采用低饱和浅底+深色文字。\n")
	sb.WriteString("- **字体与数字**：系统无衬线字体为主，金额/数量/百分比/时间戳统一启用 `font-variant-numeric: tabular-nums` 等宽数字对齐。\n")
	fmt.Fprintf(&sb, "- **间距与松紧度**：%s（%s）；圆角统一 8px（按钮/输入框）与 12px（卡片/弹窗），禁止混用突兀圆角与重阴影。\n\n", DensityLabel(density), spacingRule)

	sb.WriteString("## 2. 组件复用与防堆砌铁律（Component Governance）\n")
	sb.WriteString("- **编码前必须先盘点现有组件**：开发新页面或新功能前，先查阅项目已有组件目录与全局样式 Token，优先复用现有按钮、表单、表格、弹窗、徽章、卡片组件。\n")
	sb.WriteString("- **严禁混用多套 UI 组件库**：整个项目只保持一套统一的基础组件体系与图标风格，禁止在单个页面临时引入另一套风格迥异的 UI 库或内联散落色值。\n")
	sb.WriteString("- **禁止写死散落颜色**：优先通过 CSS 变量 / 主题 Token 引用颜色，确保全局视觉统一且便于一键换肤。\n\n")

	sb.WriteString("## 3. 页面布局骨架与信息密度（Layout & Hierarchy）\n")
	sb.WriteString("- **全局导航一致**：同项目所有业务页面共享统一的顶栏/侧边栏壳层与页面头部结构（左侧标题+副标题，右侧最多 1 个主按钮 + 1~2 个次按钮）。\n")
	sb.WriteString("- **标准页面范式**：\n")
	sb.WriteString("  - **列表/管理页**：顶部标题与主操作 → 单行简洁筛选条 → 规整数据表格/卡片列表 → 底部清晰分页。\n")
	sb.WriteString("  - **详情页**：清晰返回导航与状态摘要 → 分区卡片或 Tab 组织信息，单屏主视觉焦点不超过 2 个。\n")
	sb.WriteString("  - **表单/新建页**：逻辑分组、明确必填标识、单列或双列整齐对齐，避免满屏散乱输入框。\n")
	sb.WriteString("- **克制信息堆砌**：避免在同一卡片堆砌过多装饰图标、彩虹渐变、冗余说明文案或超过 4 个并列操作按钮；次要操作收拢进「更多」或行内文字按钮。\n\n")

	sb.WriteString("## 4. 企业级交互完整度（Interaction Standards）\n")
	sb.WriteString("- **四态齐全**：每个异步数据区域必须提供加载态（骨架屏或明确 Loading）、空列表引导态（说明+主行动按钮）、错误态（友好提示+重试按钮）与操作成功/失败反馈（统一 Toast）。\n")
	sb.WriteString("- **高风险操作保护**：删除、停用、回滚、覆盖等破坏性操作必须弹出二次确认弹窗并说明影响范围。\n")
	sb.WriteString("- **表单与提交体验**：提交中按钮必须禁用并展示进度状态，防止重复提交；校验报错精准提示在对应字段下方。\n")
	sb.WriteString("- **业务语言优先**：面向终端用户默认使用清晰自然的业务术语，不直接裸露后端报错堆栈、数据库字段名或内部 ID。\n")

	if note := strings.TrimSpace(st.PreferenceNote); note != "" {
		sb.WriteString("\n## 5. 业务团队补充偏好与微调要求\n")
		sb.WriteString(note)
		sb.WriteString("\n")
	}
	if len(st.ReferenceImages) > 0 {
		sb.WriteString("\n## 6. 参考界面视觉要点\n")
		for _, img := range st.ReferenceImages {
			if strings.TrimSpace(img.Summary) != "" {
				fmt.Fprintf(&sb, "- **%s**：%s\n", img.Name, strings.TrimSpace(img.Summary))
			} else {
				fmt.Fprintf(&sb, "- **%s**：已提供参考截图，请贴合其整体色彩克制感、留白比例与信息层级。\n", img.Name)
			}
		}
	}
	return sb.String()
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen {
		return string(r)
	}
	return string(r[:maxLen]) + "..."
}
