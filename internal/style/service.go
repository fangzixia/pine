package style

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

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

	var userText strings.Builder
	fmt.Fprintf(&userText, "项目名称：%s\n", projectName)
	if len(techStack) > 0 {
		fmt.Fprintf(&userText, "项目技术栈：%s\n", strings.Join(techStack, ", "))
	}
	if mergedNote != "" {
		fmt.Fprintf(&userText, "团队自然语言约束、偏好与要求：\n%s\n", mergedNote)
	}
	if strings.TrimSpace(st.CompiledSpecMD) != "" && strings.TrimSpace(feedback) != "" {
		fmt.Fprintf(&userText, "\n已有项目参考规范（请在保留核心一致性的前提下融入本次微调）：\n%s\n", truncateRunes(st.CompiledSpecMD, 2500))
	}
	userText.WriteString(`
请严格返回合法 JSON（不要包裹在 markdown 代码块之外的多余文字），格式如下：
{
  "style_summary": "面向项目负责人的 2 句话项目约束与参考总结（清晰直白，不限定技术形态）",
  "compiled_spec_md": "面向 AI 工程师的项目参考规范 Markdown（按项目实际形态提炼：如 Web/桌面端可包含视觉与交互要点，纯后端/CLI 可包含接口契约、错误处理、架构分层与测试约束，不要强行编造不适用于该项目的 UI 规则）"
}`)

	images := extractImageParts(st.ReferenceImages, 3)
	resp, err := chatWithVisionFallback(ctx, gw, llmReq,
		"你是资深全栈软件架构师与产品顾问，擅长将团队的自然语言约束与参考资料整理为清晰、贴合项目实际形态的工程参考规范，并将具体实现方式的选择权留给执行 AI。",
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

	prompt := fmt.Sprintf(`请分析以下已有代码库的结构与关键文件摘要，提炼出该项目的工程约束、风格约定与参考规范，确保后续 AI 改动与现有项目保持高度一致（适用于 Web、纯后端、桌面端、CLI 等任意项目形态）。

项目名称：%s
代码库结构与关键文件摘要：
%s

请严格返回合法 JSON：
{
  "preference_note": "用 2-3 句清晰语言总结该项目的核心风格、架构约定与开发注意事项",
  "style_summary": "给项目负责人看的一句话项目规范摘要",
  "compiled_spec_md": "面向 AI 工程师的项目参考规范 Markdown（列出当前仓库已有的核心目录结构、关键约定或可复用模块路径，按项目真实形态撰写）"
}`, projectName, truncateRunes(repoSnapshot, 6000))

	req := llmReq
	req.Messages = []llm.Message{
		{Role: "system", Content: "你是资深软件架构师，擅长从现有代码库中提炼一致的架构约束、代码约定与参考规范。"},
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
