package domain

import "time"

// StylePreset 描述平台预置的企业级可视化风格样板（面向非技术用户选择）。
type StylePreset struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Tagline        string   `json:"tagline"`
	Audience       string   `json:"audience"`
	DefaultColor   string   `json:"default_color"`
	SurfaceColor   string   `json:"surface_color"`
	SidebarColor   string   `json:"sidebar_color"`
	TextColor      string   `json:"text_color"`
	AccentColor    string   `json:"accent_color"`
	IsDark         bool     `json:"is_dark"`
	DefaultDensity string   `json:"default_density"` // compact | balanced | spacious
	Highlights     []string `json:"highlights"`
}

// StyleReferenceImage 表示用户上传用于定义视觉气质的参考页面截图。
type StyleReferenceImage struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	MimeType string `json:"mime_type"`
	DataURL  string `json:"data_url"`
	Summary  string `json:"summary,omitempty"`
}

// ProjectStyle 表示项目级「项目约束与参考」配置（自然语言约束、参考图/文档附件与 AI 整理的参考规范摘要）。
// 字段名与表结构保持向后兼容，PresetID/BrandColor/Density 为历史可选字段，不再强制要求。
type ProjectStyle struct {
	ProjectID       string                `json:"project_id"`
	OrganizationID  string                `json:"organization_id"`
	PresetID        string                `json:"preset_id,omitempty"`
	BrandColor      string                `json:"brand_color,omitempty"`
	Density         string                `json:"density,omitempty"`
	PreferenceNote  string                `json:"preference_note"`
	ReferenceImages []StyleReferenceImage `json:"reference_images"`
	SourceProjectID string                `json:"source_project_id,omitempty"`
	StyleSummary    string                `json:"style_summary"`
	CompiledSpecMD  string                `json:"compiled_spec_md"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

// UIReviewIssue 表示验收阶段纯 AI 界面一致性体检发现的单条改进建议（面向业务语言）。
type UIReviewIssue struct {
	Severity   string `json:"severity"`   // high | medium | low
	Area       string `json:"area"`       // 视觉统一 | 排版与留白 | 交互完整度 | 易用性
	Title      string `json:"title"`      // 简短业务标题
	Suggestion string `json:"suggestion"` // 面向产品用户的具体改进说明
}

// UIReviewReport 表示验收报告中非阻断式的纯 AI 界面一致性体检结果。
type UIReviewReport struct {
	Score       int             `json:"score"`      // 0-100 综合一致性评分
	Verdict     string          `json:"verdict"`    // 优秀 | 良好 | 建议优化
	Summary     string          `json:"summary"`    // 一句话业务总结
	Highlights  []string        `json:"highlights"` // 核验通过要点
	Issues      []UIReviewIssue `json:"issues"`     // 体检发现项
	EvaluatedAt time.Time       `json:"evaluated_at"`
}
