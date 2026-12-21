package style

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"matrix/internal/domain"
	"matrix/internal/llm"
)

// CompileResult 表示 AI 编译项目「产品风格」后的输出。
type CompileResult struct {
	StyleSummary   string
	CompiledSpecMD string
	PreferenceNote string
}

// CompileWithAI 根据用户选定的样板、品牌色、松紧度、大白话偏好/微调指令及参考截图，
// 自动编译出面向业务用户的「风格摘要」与面向 AI 工程师的 4 层工程级设计规范。
// 若未配置真实 LLM 或调用失败，则优雅降级为高质量确定性基线规范，绝不阻塞保存。
func CompileWithAI(
	ctx context.Context,
	gw *llm.Gateway,
	llmReq llm.ChatRequest,
	projectName string,
	techStack []string,
	st domain.ProjectStyle,
	feedback string,
) CompileResult {
	mergedNote := strings.TrimSpace(st.PreferenceNote)
	if fb := strings.TrimSpace(feedback); fb != "" {
		if mergedNote == "" {
			mergedNote = fb
		} else {
			mergedNote = mergedNote + "\n- " + fb
		}
	}
	st.PreferenceNote = mergedNote

	fallback := CompileResult{
		StyleSummary:   DefaultStyleSummary(st),
		CompiledSpecMD: DefaultCompiledSpec(projectName, st),
		PreferenceNote: mergedNote,
	}

	if gw == nil || llmReq.ProviderType == "" || llmReq.ProviderType == "mock" {
		return fallback
	}

	preset := GetPreset(st.PresetID)
	var userText strings.Builder
	fmt.Fprintf(&userText, "项目名称：%s\n", projectName)
	if len(techStack) > 0 {
		fmt.Fprintf(&userText, "项目技术栈：%s\n", strings.Join(techStack, ", "))
	}
	fmt.Fprintf(&userText, "选定样板：%s（%s）\n", preset.Name, preset.Tagline)
	fmt.Fprintf(&userText, "品牌主色：%s\n", st.BrandColor)
	fmt.Fprintf(&userText, "页面松紧度：%s\n", DensityLabel(st.Density))
	if mergedNote != "" {
		fmt.Fprintf(&userText, "业务用户的大白话偏好与微调要求：\n%s\n", mergedNote)
	}
	if strings.TrimSpace(st.CompiledSpecMD) != "" && strings.TrimSpace(feedback) != "" {
		fmt.Fprintf(&userText, "\n已有设计规范（请在保留核心一致性的前提下融入本次微调）：\n%s\n", truncateRunes(st.CompiledSpecMD, 2500))
	}
	userText.WriteString(`
请严格返回合法 JSON（不要包裹在 markdown 代码块之外的多余文字），格式如下：
{
  "style_summary": "面向非技术用户的 2 句话业务风格总结（禁止出现 CSS/Token/组件库等技术词）",
  "compiled_spec_md": "面向 AI 工程师的完整 Markdown 4 层企业级 UI 设计规范（包含：1.视觉 Token 2.组件复用与防堆砌铁律 3.页面布局骨架与信息密度 4.企业级交互完整度 5.业务偏好落细）"
}`)

	images := extractImageParts(st.ReferenceImages, 3)
	resp, err := chatWithVisionFallback(ctx, gw, llmReq,
		"你是资深企业级产品设计总监与前端架构师，擅长将非技术用户的直觉偏好和参考图转化为统一、克制、零玩具感的企业级设计规范。",
		userText.String(), images, 2200)
	if err != nil {
		return fallback
	}

	var parsed struct {
		StyleSummary   string `json:"style_summary"`
		CompiledSpecMD string `json:"compiled_spec_md"`
	}
	if err := decodeJSONBlock(resp.Content, &parsed); err != nil {
		return fallback
	}
	res := fallback
	if s := strings.TrimSpace(parsed.StyleSummary); s != "" {
		res.StyleSummary = s
	}
	if md := strings.TrimSpace(parsed.CompiledSpecMD); md != "" {
		res.CompiledSpecMD = md
	}
	return res
}

// ExtractFromRepo 让 AI 分析已有代码库的关键样式、配置与组件文件列表，自动识别并生成项目「产品风格」。
func ExtractFromRepo(
	ctx context.Context,
	gw *llm.Gateway,
	llmReq llm.ChatRequest,
	projectName string,
	repoSnapshot string,
) domain.ProjectStyle {
	base := domain.ProjectStyle{
		PresetID:   "enterprise_clean",
		BrandColor: "#2563EB",
		Density:    "balanced",
	}
	if gw == nil || llmReq.ProviderType == "" || llmReq.ProviderType == "mock" || strings.TrimSpace(repoSnapshot) == "" {
		base.StyleSummary = DefaultStyleSummary(base)
		base.CompiledSpecMD = DefaultCompiledSpec(projectName, base)
		return base
	}

	prompt := fmt.Sprintf(`请分析以下已有 Web 项目的代码与样式摘要，提炼出该项目的企业级「产品风格」配置与设计规范，确保后续 AI 开发的新页面与现有页面保持高度一致。

项目名称：%s
代码库样式与组件摘要：
%s

请严格返回合法 JSON：
{
  "preset_id": "enterprise_clean | modern_workspace | pro_analytics_dark 三选一（最接近当前项目气质的）",
  "brand_color": "#RRGGBB（从代码中识别的主品牌色，未识别到则用 #2563EB）",
  "density": "compact | balanced | spacious 三选一",
  "preference_note": "用 2-3 句非技术业务语言总结该项目的视觉气质与交互特点",
  "style_summary": "给非技术用户看的一句话风格卡片摘要（零技术术语）",
  "compiled_spec_md": "面向 AI 工程师的完整 4 层设计规范 Markdown（务必列出当前仓库已有的核心样式文件、主题变量与可复用基础组件路径）"
}`, projectName, truncateRunes(repoSnapshot, 6000))

	req := llmReq
	req.Messages = []llm.Message{
		{Role: "system", Content: "你是企业级前端设计系统专家，擅长从现有代码库中提炼一致的视觉风格与组件复用规范。"},
		{Role: "user", Content: prompt},
	}
	req.MaxTokens = 2400
	resp, err := gw.Chat(ctx, req)
	if err != nil {
		base.StyleSummary = DefaultStyleSummary(base)
		base.CompiledSpecMD = DefaultCompiledSpec(projectName, base)
		return base
	}

	var parsed struct {
		PresetID       string `json:"preset_id"`
		BrandColor     string `json:"brand_color"`
		Density        string `json:"density"`
		PreferenceNote string `json:"preference_note"`
		StyleSummary   string `json:"style_summary"`
		CompiledSpecMD string `json:"compiled_spec_md"`
	}
	if err := decodeJSONBlock(resp.Content, &parsed); err != nil {
		base.StyleSummary = DefaultStyleSummary(base)
		base.CompiledSpecMD = DefaultCompiledSpec(projectName, base)
		return base
	}
	base.PresetID = GetPreset(parsed.PresetID).ID
	if strings.HasPrefix(strings.TrimSpace(parsed.BrandColor), "#") && len(strings.TrimSpace(parsed.BrandColor)) == 7 {
		base.BrandColor = strings.TrimSpace(parsed.BrandColor)
	}
	base.Density = NormalizeDensity(parsed.Density)
	base.PreferenceNote = strings.TrimSpace(parsed.PreferenceNote)
	base.StyleSummary = strings.TrimSpace(parsed.StyleSummary)
	if base.StyleSummary == "" {
		base.StyleSummary = DefaultStyleSummary(base)
	}
	base.CompiledSpecMD = strings.TrimSpace(parsed.CompiledSpecMD)
	if base.CompiledSpecMD == "" {
		base.CompiledSpecMD = DefaultCompiledSpec(projectName, base)
	}
	return base
}

// ReviewUI 执行验收阶段的纯 AI 界面一致性体检（非阻断式、纯业务语言输出）。
// 优先将无头浏览器采集的预览截图发给多模态模型评审；模型不支持图片时自动降级为纯文本评审。
func ReviewUI(
	ctx context.Context,
	gw *llm.Gateway,
	llmReq llm.ChatRequest,
	projectName string,
	st *domain.ProjectStyle,
	reqTitle string,
	changeSummary string,
	changedFiles []string,
	screenshotFiles []string,
) *domain.UIReviewReport {
	if gw == nil || llmReq.ProviderType == "" || llmReq.ProviderType == "mock" {
		return nil
	}

	var specText string
	if st != nil && strings.TrimSpace(st.CompiledSpecMD) != "" {
		specText = truncateRunes(st.CompiledSpecMD, 3000)
	} else {
		specText = "遵循企业级 Web 应用通用标准：视觉克制统一、排版层次清晰、避免元素随意堆砌、具备完整的加载态/空态/错误态与危险操作二次确认。"
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "项目名称：%s\n需求标题：%s\n", projectName, reqTitle)
	if strings.TrimSpace(changeSummary) != "" {
		fmt.Fprintf(&sb, "本轮变更说明：%s\n", truncateRunes(changeSummary, 1200))
	}
	if len(changedFiles) > 0 {
		fmt.Fprintf(&sb, "涉及变更文件：%s\n", strings.Join(changedFiles[:min(len(changedFiles), 20)], ", "))
	}
	fmt.Fprintf(&sb, "\n【项目既定产品风格与企业级标准】\n%s\n", specText)
	sb.WriteString(`
请你站在“企业级产品设计总监”的视角，结合预览截图（如有）与本次需求变更，对界面的一致性、专业感与交互完整度做一次体检。
重要要求：
1. 面向非技术业务用户撰写，禁止出现 CSS、DOM、Token、Tailwind、组件类名等技术术语，全部用直白的产品/界面语言描述（例如“顶部筛选区按钮较多显得略挤”“删除操作建议增加确认弹窗”）。
2. 严禁吹毛求疵或胡乱编造不存在的问题，客观评分（0-100）。
3. 严格返回合法 JSON：
{
  "score": 88,
  "verdict": "优秀 | 良好 | 建议优化",
  "summary": "一句话面向产品负责人的体检结论",
  "highlights": ["做得好的地方 1", "做得好的地方 2"],
  "issues": [
    {
      "severity": "high | medium | low",
      "area": "视觉统一 | 排版与留白 | 交互完整度 | 易用性",
      "title": "简短问题标题",
      "suggestion": "面向产品用户的具体优化建议"
    }
  ],
  "fix_prompt": "如果用户点击一键优化，直接发给 AI 开发工程师的简洁清晰的整改指令"
}`)

	var imgs []llm.ImagePart
	for _, p := range screenshotFiles {
		if len(imgs) >= 2 {
			break
		}
		raw, err := os.ReadFile(p)
		if err != nil || len(raw) == 0 || len(raw) > 4*1024*1024 {
			continue
		}
		imgs = append(imgs, llm.ImagePart{
			MimeType:   "image/png",
			DataBase64: base64.StdEncoding.EncodeToString(raw),
		})
	}

	resp, err := chatWithVisionFallback(ctx, gw, llmReq,
		"你是面向非技术产品团队的企业级 UI/UX 体检专家，善于识别页面中的玩具感、元素堆砌与风格不统一问题，并用直白的业务语言给出改进建议。",
		sb.String(), imgs, 1500)
	if err != nil {
		return nil
	}

	var parsed domain.UIReviewReport
	if err := decodeJSONBlock(resp.Content, &parsed); err != nil {
		return nil
	}
	if parsed.Score < 0 {
		parsed.Score = 0
	}
	if parsed.Score > 100 {
		parsed.Score = 100
	}
	if strings.TrimSpace(parsed.Verdict) == "" {
		switch {
		case parsed.Score >= 85:
			parsed.Verdict = "优秀"
		case parsed.Score >= 70:
			parsed.Verdict = "良好"
		default:
			parsed.Verdict = "建议优化"
		}
	}
	if parsed.Highlights == nil {
		parsed.Highlights = []string{}
	}
	if parsed.Issues == nil {
		parsed.Issues = []domain.UIReviewIssue{}
	}
	if strings.TrimSpace(parsed.FixPrompt) == "" && len(parsed.Issues) > 0 {
		var fp strings.Builder
		fp.WriteString("请按照项目既有企业级产品风格优化以下界面体验问题，保持整体统一与克制：\n")
		for i, iss := range parsed.Issues {
			fmt.Fprintf(&fp, "%d. [%s] %s：%s\n", i+1, iss.Area, iss.Title, iss.Suggestion)
		}
		parsed.FixPrompt = fp.String()
	}
	parsed.EvaluatedAt = time.Now().UTC()
	return &parsed
}

func chatWithVisionFallback(ctx context.Context, gw *llm.Gateway, base llm.ChatRequest, sysPrompt, userText string, images []llm.ImagePart, maxTokens int) (*llm.ChatResponse, error) {
	req := base
	req.MaxTokens = maxTokens
	req.Messages = []llm.Message{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userText, Images: images},
	}
	resp, err := gw.Chat(ctx, req)
	if err == nil {
		return resp, nil
	}
	if len(images) == 0 {
		return nil, err
	}
	// 部分纯文本模型不支持多模态图片，自动降级为纯文本调用。
	req.Messages = []llm.Message{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: userText},
	}
	return gw.Chat(ctx, req)
}

func extractImageParts(refs []domain.StyleReferenceImage, limit int) []llm.ImagePart {
	var out []llm.ImagePart
	for _, r := range refs {
		if len(out) >= limit {
			break
		}
		mime, b64, ok := parseDataURL(r.DataURL)
		if !ok {
			continue
		}
		if mime == "" {
			mime = r.MimeType
		}
		if mime == "" {
			mime = "image/png"
		}
		out = append(out, llm.ImagePart{MimeType: mime, DataBase64: b64})
	}
	return out
}

func parseDataURL(raw string) (mimeType, dataBase64 string, ok bool) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "data:") {
		return "", "", false
	}
	comma := strings.IndexByte(raw, ',')
	if comma <= 5 || comma+1 >= len(raw) {
		return "", "", false
	}
	meta := raw[5:comma]
	if !strings.Contains(meta, ";base64") {
		return "", "", false
	}
	mimeType = strings.TrimSuffix(meta, ";base64")
	dataBase64 = raw[comma+1:]
	return mimeType, dataBase64, true
}

func decodeJSONBlock(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if start := strings.Index(trimmed, "```"); start >= 0 {
		trimmed = trimmed[start+3:]
		if nl := strings.IndexByte(trimmed, '\n'); nl >= 0 {
			trimmed = trimmed[nl+1:]
		}
		if end := strings.LastIndex(trimmed, "```"); end >= 0 {
			trimmed = trimmed[:end]
		}
		trimmed = strings.TrimSpace(trimmed)
	}
	l := strings.IndexByte(trimmed, '{')
	r := strings.LastIndexByte(trimmed, '}')
	if l >= 0 && r > l {
		trimmed = trimmed[l : r+1]
	}
	return json.Unmarshal([]byte(trimmed), dst)
}
