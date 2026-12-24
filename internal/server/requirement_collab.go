package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/authz"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/onboarding"
	"matrix/internal/preview"
	"matrix/internal/store"
)

func (s *Server) registerRequirementCollabRoutes() {
	// P0.1 双轨项目冷启动：内置模板与外部 Git AI 自动探测
	s.api("GET /api/v1/project-templates", authz.PermProjectRead, s.handleListProjectTemplates)
	s.api("POST /api/v1/projects/detect-repo", authz.PermProjectWrite, s.handleDetectExternalRepo)

	// P0.2 需求多模态附件与 AI 需求澄清共创
	s.api("POST /api/v1/projects/{id}/requirements/clarify-draft", authz.PermProjectWrite, s.handleClarifyRequirementDraft)
	s.api("GET /api/v1/requirements/{id}/attachments", authz.PermProjectRead, s.handleListRequirementAttachments)
	s.api("POST /api/v1/requirements/{id}/attachments", authz.PermProjectWrite, s.handleCreateRequirementAttachment)
	s.api("DELETE /api/v1/requirements/{id}/attachments/{attId}", authz.PermProjectWrite, s.handleDeleteRequirementAttachment)
	s.api("POST /api/v1/requirements/{id}/clarify", authz.PermProjectWrite, s.handleClarifyRequirement)
	s.api("POST /api/v1/requirements/{id}/confirm-prd", authz.PermProjectWrite, s.handleConfirmRequirementPRD)
	s.api("PUT /api/v1/requirements/{id}/acceptance-items", authz.PermProjectWrite, s.handleReplaceAcceptanceItems)
	s.api("POST /api/v1/requirements/{id}/acceptance-items/{itemId}/signoff", authz.PermRequirementAccept, s.handleSignOffAcceptanceItem)
	s.api("POST /api/v1/requirements/{id}/retest", authz.PermProjectWrite, s.handleRetestRequirement)
	s.api("POST /api/v1/requirements/{id}/try-accept", authz.PermProjectWrite, s.handleTryAcceptRequirement)

	// P0.3 可视化预览点选标注与免登录外部分享链接
	s.api("GET /api/v1/requirements/{id}/annotations", authz.PermProjectRead, s.handleListPreviewAnnotations)
	s.api("POST /api/v1/requirements/{id}/annotations", authz.PermProjectWrite, s.handleCreatePreviewAnnotation)
	s.api("POST /api/v1/requirements/{id}/annotations/apply", authz.PermProjectWrite, s.handleApplyPreviewAnnotations)
	s.api("GET /api/v1/projects/{id}/share-links", authz.PermProjectRead, s.handleListPreviewShareLinks)
	s.api("POST /api/v1/projects/{id}/share-links", authz.PermProjectWrite, s.handleCreatePreviewShareLink)
	s.api("DELETE /api/v1/share-links/{id}", authz.PermProjectWrite, s.handleDeletePreviewShareLink)
	s.raw("GET /share/{token}", s.handlePublicSharePreview)
	s.raw("GET /share/{token}/{rest...}", s.handlePublicSharePreview)

	// P0.4 异步站内通知与外部 Webhook 通知渠道
	s.authOnly("GET /api/v1/notifications", s.handleListNotifications)
	s.authOnly("POST /api/v1/notifications/read", s.handleMarkNotificationsRead)
	s.api("GET /api/v1/org/notification-channels", authz.PermMemberRead, s.handleListNotificationChannels)
	s.api("POST /api/v1/org/notification-channels", authz.PermOrgManage, s.handleCreateNotificationChannel)
	s.api("POST /api/v1/org/notification-channels/{id}/test", authz.PermOrgManage, s.handleTestNotificationChannel)
	s.api("DELETE /api/v1/org/notification-channels/{id}", authz.PermOrgManage, s.handleDeleteNotificationChannel)
}

func (s *Server) handleListProjectTemplates(w http.ResponseWriter, _ *http.Request, _ *auth.OrgContext, reqID string) error {
	writeJSON(w, http.StatusOK, onboarding.BuiltinTemplates(), reqID)
	return nil
}

func (s *Server) handleDetectExternalRepo(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		RepoURL string `json:"repo_url"`
		Branch  string `json:"branch"`
		Token   string `json:"token"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.RepoURL) == "" {
		return apperr.Validation("请填写需要探测的 Git 仓库地址", map[string]string{"repo_url": "必填"})
	}
	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	res, err := onboarding.DetectExternalRepository(r.Context(), gitops.NewClient(), s.gateway, llmReq, body.RepoURL, body.Branch, body.Token)
	if err != nil {
		return apperr.BadRequest("REPO_DETECT_FAILED", err.Error())
	}
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

func (s *Server) handleListRequirementAttachments(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListRequirementAttachments(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateRequirementAttachment(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath); err != nil {
		return err
	}
	var body struct {
		Name          string `json:"name"`
		MimeType      string `json:"mime_type"`
		Kind          string `json:"kind"`
		SizeBytes     int64  `json:"size_bytes"`
		ContentBase64 string `json:"content_base64"`
		ExtractedText string `json:"extracted_text"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Name) == "" {
		return apperr.Validation("附件名称不能为空", map[string]string{"name": "必填"})
	}
	if len(body.ContentBase64) > 5*1024*1024 {
		return apperr.BadRequest("ATTACHMENT_TOO_LARGE", "单个附件不能超过 5MB")
	}
	att, err := s.repo.CreateRequirementAttachment(r.Context(), domain.RequirementAttachment{
		OrganizationID: org.OrganizationID,
		RequirementID:  reqIDPath,
		Name:           strings.TrimSpace(body.Name),
		MimeType:       body.MimeType,
		Kind:           body.Kind,
		SizeBytes:      body.SizeBytes,
		ContentBase64:  body.ContentBase64,
		ExtractedText:  body.ExtractedText,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, att, reqID)
	return nil
}

func (s *Server) handleDeleteRequirementAttachment(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.DeleteRequirementAttachment(r.Context(), org.OrganizationID, r.PathValue("attId")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleClarifyRequirementDraft(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	projDet, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	var body struct {
		Title           string            `json:"title"`
		Description     string            `json:"description"`
		PreviousAnswers map[string]string `json:"previous_answers"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		return apperr.Validation("请先填写需求标题", map[string]string{"title": "必填"})
	}
	desc := strings.TrimSpace(body.Description)

	type draftQuestion struct {
		ID          string   `json:"id"`
		Question    string   `json:"question"`
		Options     []string `json:"options"`
		Recommended string   `json:"recommended"`
	}
	type draftResult struct {
		Ready              bool            `json:"ready"`
		Summary            string          `json:"summary"`
		Questions          []draftQuestion `json:"questions"`
		RefinedDescription string          `json:"refined_description"`
		SuggestedCriteria  []string        `json:"suggested_criteria"`
	}

	profile := domain.ProfileForProjectType(projDet.Project.ProjectType)

	// 离线/未配置真实模型时的产品维度智能澄清兜底：
	// 按项目形态（Web / CLI / 后端 / 桌面 / 通用）提供对应产品维度选择题，避免拿网页问题套 CLI/后端项目。
	fallbackQuestions := []draftQuestion{}
	fallbackReady := true
	if len(body.PreviousAnswers) == 0 && len([]rune(desc)) < 45 {
		fallbackReady = false
		for _, q := range profile.FallbackQuestions {
			fallbackQuestions = append(fallbackQuestions, draftQuestion{
				ID:          q.ID,
				Question:    q.Question,
				Options:     q.Options,
				Recommended: q.Recommended,
			})
		}
	}
	refinedFallback := desc
	if refinedFallback == "" {
		refinedFallback = fmt.Sprintf("围绕「%s」（%s）完成核心产品功能，确保流程清晰、反馈明确。", title, profile.Label)
	}
	if len(body.PreviousAnswers) > 0 {
		var ansLines []string
		for _, v := range body.PreviousAnswers {
			if tv := strings.TrimSpace(v); tv != "" {
				ansLines = append(ansLines, "- "+tv)
			}
		}
		if len(ansLines) > 0 {
			refinedFallback += "\n\n【已确认的产品细节】\n" + strings.Join(ansLines, "\n")
		}
	}
	fallbackSummary := fmt.Sprintf("已按「%s」整理需求说明与验收标准，确认后即可开始制作。", profile.Label)
	if !fallbackReady {
		fallbackSummary = fmt.Sprintf("针对「%s」请先确认下面 %d 个产品细节（已标出推荐项）。", profile.Label, len(fallbackQuestions))
	}
	fallback := draftResult{
		Ready:              fallbackReady,
		Summary:            fallbackSummary,
		Questions:          fallbackQuestions,
		RefinedDescription: refinedFallback,
		SuggestedCriteria:  profile.DefaultCriteria(title),
	}

	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	if s.gateway == nil || llmReq.ProviderType == "mock" {
		writeJSON(w, http.StatusOK, fallback, reqID)
		return nil
	}

	var ctxSB strings.Builder
	fmt.Fprintf(&ctxSB, "项目名称：%s\n项目形态：%s（%s）\n本形态澄清重点：%s\n", projDet.Project.Name, profile.Label, profile.Type, profile.ClarifyFocus)
	if strings.TrimSpace(projDet.Project.Description) != "" {
		fmt.Fprintf(&ctxSB, "项目简介：%s\n", projDet.Project.Description)
	}
	if projDet.Style != nil && strings.TrimSpace(projDet.Style.StyleSummary) != "" {
		fmt.Fprintf(&ctxSB, "产品风格：%s\n", projDet.Style.StyleSummary)
	}
	fmt.Fprintf(&ctxSB, "待创建需求标题：%s\n", title)
	if desc != "" {
		fmt.Fprintf(&ctxSB, "待创建需求说明：%s\n", desc)
	}
	if len(body.PreviousAnswers) > 0 {
		ctxSB.WriteString("用户已确认的产品澄清选择：\n")
		for k, v := range body.PreviousAnswers {
			if tv := strings.TrimSpace(v); tv != "" {
				fmt.Fprintf(&ctxSB, "- %s: %s\n", k, tv)
			}
		}
	}

	prompt := ctxSB.String() + `
请基于以上项目实际情况与待创建需求，在正式进入开发前对齐关键业务预期，并结合项目现状提供体验与界面优化推荐。
期望结果：
- 需求已足够清晰时，questions 返回空数组 []，ready 为 true；若存在影响最终效果的关键业务歧义或值得确认的优化方向，用直白业务语言给出简短选择题并标明 recommended 推荐项。
- 输出整理后的业务需求说明 refined_description（融入针对本项目的优化推荐）和可验证的只读验收标准 suggested_criteria。
严格返回合法 JSON：
{
  "ready": false,
  "summary": "一句话总结核心确认点或结论",
  "questions": [
    {
      "id": "q1",
      "question": "待确认问题",
      "options": ["推荐方案", "备选方案"],
      "recommended": "推荐方案"
    }
  ],
  "refined_description": "整理后的需求说明",
  "suggested_criteria": ["验收标准 1", "验收标准 2"]
}`

	llmReq.MaxTokens = 1200
	llmReq.Messages = []llm.Message{
		{Role: "system", Content: "你是面向非技术业务团队的资深产品经理，擅长在需求立项前快速消除关键歧义，让后续研发过程免打扰、一次交付到位。"},
		{Role: "user", Content: prompt},
	}
	resp, callErr := s.gateway.Chat(r.Context(), llmReq)
	if callErr != nil {
		writeJSON(w, http.StatusOK, fallback, reqID)
		return nil
	}

	raw := strings.TrimSpace(resp.Content)
	if l := strings.IndexByte(raw, '{'); l >= 0 {
		if rIdx := strings.LastIndexByte(raw, '}'); rIdx > l {
			raw = raw[l : rIdx+1]
		}
	}
	var parsed draftResult
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		writeJSON(w, http.StatusOK, fallback, reqID)
		return nil
	}
	if parsed.Questions == nil {
		parsed.Questions = []draftQuestion{}
	}
	if len(parsed.Questions) > 3 {
		parsed.Questions = parsed.Questions[:3]
	}
	if strings.TrimSpace(parsed.RefinedDescription) == "" {
		parsed.RefinedDescription = fallback.RefinedDescription
	}
	if len(parsed.SuggestedCriteria) == 0 {
		parsed.SuggestedCriteria = fallback.SuggestedCriteria
	}
	if strings.TrimSpace(parsed.Summary) == "" {
		parsed.Summary = fallback.Summary
	}
	writeJSON(w, http.StatusOK, parsed, reqID)
	return nil
}

func (s *Server) handleClarifyRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	var body struct {
		Answers string `json:"answers"`
	}
	_ = decodeJSON(r, &body)

	projDet, _ := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, det.Requirement.ProjectID)
	var memContext strings.Builder
	if projDet != nil {
		for _, m := range projDet.Memories {
			if m.Pinned {
				fmt.Fprintf(&memContext, "- [%s] %s: %s\n", m.Category, m.Title, m.Content)
			}
		}
	}
	var attContext strings.Builder
	var attImages []llm.ImagePart
	for _, a := range det.Attachments {
		fmt.Fprintf(&attContext, "- 附件 %s (%s): %s\n", a.Name, a.Kind, a.ExtractedText)
		if (a.Kind == "image" || a.Kind == "mockup") && strings.TrimSpace(a.ContentBase64) != "" {
			attImages = append(attImages, llm.ImagePart{
				MimeType:   a.MimeType,
				DataBase64: a.ContentBase64,
			})
		}
	}

	type clarifyResp struct {
		ClarifyingQuestions []string `json:"clarifying_questions"`
		ClarifiedPRD        string   `json:"clarified_prd"`
		SuggestedCriteria   []string `json:"suggested_criteria"`
	}

	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	if s.gateway != nil && llmReq.ProviderType != "" && llmReq.ProviderType != "mock" {
		prompt := fmt.Sprintf(`请基于以下真实需求与项目上下文，整理结构化 PRD 草案与只读验收标准，并结合项目实际情况在草案和问题中给出可落地的体验与界面优化推荐。
严格输出合法 JSON（不含 Markdown 代码块围栏）：
{"clarifying_questions":["待确认问题或优化方向"],"clarified_prd":"Markdown 格式需求说明（含结合本项目现状的优化推荐）","suggested_criteria":["验收标准1","验收标准2"]}

需求标题：%s
需求描述：%s
用户补充回答：%s
项目长期记忆与设计规范：
%s
参考附件：
%s`, det.Requirement.Title, det.Requirement.Description, body.Answers, memContext.String(), attContext.String())
		llmReq.Messages = []llm.Message{
			{Role: "system", Content: "你是面向业务团队的 AI 产品经理，只输出合法 JSON。"},
			{Role: "user", Content: prompt, Images: attImages},
		}
		if chatRes, cerr := s.gateway.Chat(r.Context(), llmReq); cerr == nil {
			raw := strings.TrimSpace(chatRes.Content)
			raw = strings.TrimPrefix(raw, "```json")
			raw = strings.TrimPrefix(raw, "```")
			raw = strings.TrimSuffix(raw, "```")
			var parsed clarifyResp
			if json.Unmarshal([]byte(strings.TrimSpace(raw)), &parsed) == nil && parsed.ClarifiedPRD != "" {
				writeJSON(w, http.StatusOK, parsed, reqID)
				return nil
			}
		}
	}

	// 离线/未配置 LLM 时的确定性 PRD 模板兜底：必须按项目形态给出对应的问题与验收标准，不得一律套用 Web/移动端模板。
	projectType := "general"
	if projDet != nil {
		projectType = projDet.Project.ProjectType
	}
	profile := domain.ProfileForProjectType(projectType)
	questions := make([]string, 0, len(profile.FallbackQuestions))
	for _, q := range profile.FallbackQuestions {
		questions = append(questions, q.Question)
	}
	prd := fmt.Sprintf("## 需求目标\n%s\n\n## 背景说明\n%s\n\n## 验收关注点（%s）\n%s\n", det.Requirement.Title, det.Requirement.Description, profile.Label, profile.ClarifyFocus)
	if strings.TrimSpace(body.Answers) != "" {
		prd += "\n## 已确认的业务补充规则\n" + strings.TrimSpace(body.Answers) + "\n"
	}
	fallback := clarifyResp{
		ClarifyingQuestions: questions,
		ClarifiedPRD:        prd,
		SuggestedCriteria:   profile.DefaultCriteria(det.Requirement.Title),
	}
	writeJSON(w, http.StatusOK, fallback, reqID)
	return nil
}

func (s *Server) handleConfirmRequirementPRD(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	var body struct {
		ClarifiedPRD string   `json:"clarified_prd"`
		Criteria     []string `json:"criteria"`
		StartDevelop bool     `json:"start_develop"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	// 验收标准采用整表替换语义：未传 criteria 时不改动，传入时复用同名条目 ID，避免反复保存造成重复追加与签核丢失。
	if len(body.Criteria) > 0 {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
		if derr != nil {
			return derr
		}
		byTitle := make(map[string]string, len(det.CheckItems))
		for _, ci := range det.CheckItems {
			if _, exists := byTitle[ci.Title]; !exists {
				byTitle[ci.Title] = ci.ID
			}
		}
		items := make([]domain.AcceptanceCheckItem, 0, len(body.Criteria))
		for _, raw := range body.Criteria {
			title := strings.TrimSpace(raw)
			if title == "" {
				continue
			}
			items = append(items, domain.AcceptanceCheckItem{ID: byTitle[title], Title: title})
		}
		if _, err := s.repo.ReplaceCheckItems(r.Context(), org.OrganizationID, reqIDPath, items); err != nil {
			return err
		}
	}
	updated, err := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, reqIDPath, map[string]any{
		"clarified_prd": body.ClarifiedPRD,
	})
	if err != nil {
		return err
	}
	var jobID string
	if body.StartDevelop && updated.Status == domain.StatusDraft {
		updated, jobID, err = s.repo.TransitionRequirement(r.Context(), org.OrganizationID, reqIDPath, domain.StatusDeveloping, "按已确认 PRD 开始 AI 开发")
		if err != nil {
			return err
		}
		if s.worker != nil && jobID != "" {
			s.worker.Enqueue(r.Context(), jobID)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
	return nil
}

// acceptanceItemsEditable 判断需求当前状态是否允许修改验收标准：已验收、上线中与已上线的需求保持冻结，避免改变验收依据。
func acceptanceItemsEditable(status domain.RequirementStatus) bool {
	switch status {
	case domain.StatusAccepted, domain.StatusDeploying, domain.StatusDeployed:
		return false
	}
	return true
}

// handleReplaceAcceptanceItems 以整表替换方式保存用户编辑后的验收标准（支持新增、修改、删除与排序）。
func (s *Server) handleReplaceAcceptanceItems(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	var body struct {
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	if !acceptanceItemsEditable(det.Requirement.Status) {
		return apperr.Conflict("ACCEPTANCE_FROZEN", "需求已验收或上线中，验收标准已冻结；如需调整请先驳回修改或新建需求")
	}
	seen := make(map[string]struct{}, len(body.Items))
	items := make([]domain.AcceptanceCheckItem, 0, len(body.Items))
	for _, raw := range body.Items {
		title := strings.TrimSpace(raw.Title)
		if title == "" {
			continue
		}
		if len([]rune(title)) > 300 {
			return apperr.Validation("单条验收标准不能超过 300 字", map[string]string{"items": "标题过长"})
		}
		if _, dup := seen[title]; dup {
			return apperr.Validation("验收标准存在重复条目", map[string]string{"items": "存在重复：" + title})
		}
		seen[title] = struct{}{}
		items = append(items, domain.AcceptanceCheckItem{ID: strings.TrimSpace(raw.ID), Title: title})
	}
	if len(items) == 0 {
		return apperr.Validation("至少保留 1 条验收标准", map[string]string{"items": "至少 1 条"})
	}
	if len(items) > 50 {
		return apperr.Validation("验收标准最多 50 条", map[string]string{"items": "数量超出上限"})
	}
	saved, err := s.repo.ReplaceCheckItems(r.Context(), org.OrganizationID, reqIDPath, items)
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "requirement.acceptance_items_update", "requirement", reqID,
		fmt.Sprintf("更新需求 #%d 的验收标准（共 %d 条）", det.Requirement.SeqNumber, len(saved)),
		map[string]any{"count": len(saved)})
	writeJSON(w, http.StatusOK, map[string]any{"check_items": saved}, reqID)
	return nil
}

// handleSignOffAcceptanceItem 记录真人对某条验收标准的逐条签核结论（通过 / 不通过 / 撤销签核）。
func (s *Server) handleSignOffAcceptanceItem(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	itemID := r.PathValue("itemId")
	var body struct {
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	verdict := strings.ToLower(strings.TrimSpace(body.Verdict))
	switch verdict {
	case "passed", "failed", "pending":
	default:
		return apperr.Validation("无效的签核结论，仅支持 passed / failed / pending", map[string]string{"verdict": "无效"})
	}
	if verdict == "failed" && strings.TrimSpace(body.Note) == "" {
		return apperr.Validation("标记不通过时请填写具体原因", map[string]string{"note": "必填"})
	}
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	if det.Requirement.Status != domain.StatusReviewing {
		return apperr.Conflict("SIGNOFF_NOT_AVAILABLE", "仅待验收的需求可以逐条签核验收标准")
	}
	signedBy := strings.TrimSpace(org.Email)
	if signedBy == "" {
		signedBy = org.UserID
	}
	item, err := s.repo.SignOffCheckItem(r.Context(), org.OrganizationID, reqIDPath, itemID, verdict, body.Note, signedBy, time.Now())
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "requirement.acceptance_item_signoff", "requirement", reqID,
		fmt.Sprintf("对需求 #%d 的验收标准「%s」签核：%s", det.Requirement.SeqNumber, item.Title, signOffVerdictLabel(verdict)),
		map[string]any{"item_id": item.ID, "verdict": verdict, "note": item.SignNote})
	writeJSON(w, http.StatusOK, map[string]any{"item": item}, reqID)
	return nil
}

func signOffVerdictLabel(v string) string {
	switch v {
	case "passed":
		return "通过"
	case "failed":
		return "不通过"
	default:
		return "撤销签核"
	}
}

// handleRetestRequirement 允许在制作与自测阶段重新触发自动化门禁与独立验收智能体复检。
func (s *Server) handleRetestRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	st := det.Requirement.Status
	if st == domain.StatusDeveloping || st == domain.StatusTesting || st == domain.StatusDeploying {
		return apperr.BadRequest("REQUIREMENT_BUSY", "当前需求正在执行中，请等待本轮完成后再重新自测")
	}

	var runID string
	if len(det.Runs) > 0 {
		runID = det.Runs[0].ID
	}
	sbxID := det.Requirement.ActiveSandboxID
	if sbxID == "" && len(det.Reports) > 0 {
		sbxID = det.Reports[0].SandboxID
	}
	summary := det.Requirement.BusinessSummary
	if summary == "" && len(det.Runs) > 0 {
		summary = det.Runs[0].Summary
	}

	_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, reqIDPath, domain.StatusTesting, det.Requirement.LatestCommitSHA, sbxID)
	job, err := s.repo.CreateJob(r.Context(), domain.Job{
		OrganizationID: org.OrganizationID,
		ProjectID:      det.Requirement.ProjectID,
		RequirementID:  reqIDPath,
		Kind:           "test",
		Title:          fmt.Sprintf("重新运行自动化自测 · #%d %s", det.Requirement.SeqNumber, det.Requirement.Title),
		Payload: map[string]any{
			"run_id":     runID,
			"sandbox_id": sbxID,
			"commit_sha": det.Requirement.LatestCommitSHA,
			"summary":    summary,
		},
	})
	if err != nil {
		return err
	}
	if s.worker != nil {
		s.worker.Enqueue(r.Context(), job.ID)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"status": domain.StatusTesting,
	}, reqID)
	return nil
}

// handleTryAcceptRequirement 为 CLI / 后端 / 桌面端 / 通用软件项目提供验收台交互式试跑能力：
// - mode="http"（后端服务）：构造安全的本机/沙箱 HTTP 探测命令并返回状态码与响应体；
// - mode="command"（CLI/通用，默认）：在当前需求的隔离沙箱内执行指定命令，返回退出码、耗时与输出。
func (s *Server) handleTryAcceptRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	projDet, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, det.Requirement.ProjectID)
	if err != nil {
		return err
	}
	var body struct {
		Mode    string `json:"mode"` // command | http
		Command string `json:"command"`
		Method  string `json:"method"`
		Path    string `json:"path"`
		Body    string `json:"body"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}

	cmd := strings.TrimSpace(body.Command)
	if strings.EqualFold(strings.TrimSpace(body.Mode), "http") {
		method := strings.ToUpper(strings.TrimSpace(body.Method))
		switch method {
		case "GET", "POST", "PUT", "PATCH", "DELETE":
		default:
			method = "GET"
		}
		epPath := strings.TrimSpace(body.Path)
		if epPath == "" || !strings.HasPrefix(epPath, "/") || strings.ContainsAny(epPath, " \t\r\n'\"`$;|&<>") {
			return apperr.Validation("请输入以 / 开头的合法接口路径", map[string]string{"path": "无效路径"})
		}
		// 优先使用本轮真实启动的应用服务端口（沙箱内通过本机回环访问），避免探测未监听端口。
		probePort := 8080
		if len(det.Reports) > 0 {
			if u, perr := url.Parse(strings.TrimSpace(det.Reports[0].PreviewURL)); perr == nil && u.Port() != "" {
				if p, cerr := strconv.Atoi(u.Port()); cerr == nil && p > 0 {
					probePort = p
				}
			}
		}
		if probePort == 8080 && len(projDet.Environments) > 0 && projDet.Environments[0].Port > 0 {
			probePort = projDet.Environments[0].Port
		}
		targetURL := fmt.Sprintf("http://127.0.0.1:%d%s", probePort, epPath)
		if strings.TrimSpace(body.Body) != "" && method != "GET" {
			safePayload := strings.ReplaceAll(strings.TrimSpace(body.Body), "'", `'\''`)
			cmd = fmt.Sprintf("curl -sS -i -X %s -H 'Content-Type: application/json' -d '%s' '%s'", method, safePayload, targetURL)
		} else {
			cmd = fmt.Sprintf("curl -sS -i -X %s '%s'", method, targetURL)
		}
	} else {
		if len([]rune(cmd)) > 400 {
			return apperr.Validation("单次试跑命令不能超过 400 个字符", map[string]string{"command": "命令过长"})
		}
		if strings.ContainsAny(cmd, "\r\n") {
			return apperr.Validation("试跑命令仅支持单行输入", map[string]string{"command": "不支持多行命令"})
		}
	}
	if cmd == "" {
		cmd = strings.TrimSpace(projDet.Project.TestCmd)
	}
	if cmd == "" {
		return apperr.Validation("请输入需要试跑的命令或接口路径", map[string]string{"command": "必填"})
	}
	if s.worker == nil {
		return apperr.BadRequest("SANDBOX_UNAVAILABLE", "当前暂无运行中的验收环境，请先执行一次制作或重新自测")
	}
	sbxID := det.Requirement.ActiveSandboxID
	if sbxID == "" && len(det.Reports) > 0 {
		sbxID = det.Reports[0].SandboxID
	}
	res, err := s.worker.RunAcceptanceTrial(r.Context(), org.OrganizationID, sbxID, cmd)
	if err != nil {
		return apperr.BadRequest("TRIAL_EXEC_FAILED", err.Error())
	}
	auditCmd := cmd
	if len([]rune(auditCmd)) > 200 {
		auditCmd = string([]rune(auditCmd)[:200]) + "…"
	}
	s.recordAudit(r.Context(), org, "requirement.try_accept", "requirement", reqIDPath,
		fmt.Sprintf("在验收环境试跑需求 #%d：%s", det.Requirement.SeqNumber, auditCmd),
		map[string]any{"mode": body.Mode, "command": auditCmd, "exit_code": res.ExitCode, "passed": res.Passed})
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

func (s *Server) handleListPreviewAnnotations(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListPreviewAnnotations(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreatePreviewAnnotation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	var body struct {
		Selector     string  `json:"selector"`
		ElementLabel string  `json:"element_label"`
		PageURL      string  `json:"page_url"`
		PosX         float64 `json:"pos_x"`
		PosY         float64 `json:"pos_y"`
		Comment      string  `json:"comment"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Comment) == "" {
		return apperr.Validation("请填写具体的视觉或交互修改意见", map[string]string{"comment": "必填"})
	}
	ann, err := s.repo.CreatePreviewAnnotation(r.Context(), domain.PreviewAnnotation{
		OrganizationID: org.OrganizationID,
		ProjectID:      det.Requirement.ProjectID,
		RequirementID:  reqIDPath,
		Selector:       strings.TrimSpace(body.Selector),
		ElementLabel:   strings.TrimSpace(body.ElementLabel),
		PageURL:        strings.TrimSpace(body.PageURL),
		PosX:           body.PosX,
		PosY:           body.PosY,
		Comment:        strings.TrimSpace(body.Comment),
		Status:         "open",
		CreatedBy:      org.Email,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, ann, reqID)
	return nil
}

func (s *Server) handleApplyPreviewAnnotations(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	anns, err := s.repo.ListPreviewAnnotations(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	var lines []string
	var openIDs []string
	for _, a := range anns {
		if a.Status == "open" {
			openIDs = append(openIDs, a.ID)
			loc := a.ElementLabel
			if loc == "" {
				loc = a.Selector
			}
			if loc == "" {
				loc = fmt.Sprintf("坐标(%.0f%%, %.0f%%)", a.PosX, a.PosY)
			}
			lines = append(lines, fmt.Sprintf("- [%s] %s", loc, a.Comment))
		}
	}
	if len(openIDs) == 0 {
		return apperr.BadRequest("NO_OPEN_ANNOTATIONS", "当前没有待提交的预览标注")
	}
	note := "请根据以下预览页可视化标注逐项修改：\n" + strings.Join(lines, "\n")
	updated, jobID, err := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, reqIDPath, domain.StatusDeveloping, note)
	if err != nil {
		return err
	}
	for _, id := range openIDs {
		_ = s.repo.UpdatePreviewAnnotationStatus(r.Context(), org.OrganizationID, id, "applied")
	}
	if s.worker != nil && jobID != "" {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID, "applied_count": len(openIDs)}, reqID)
	return nil
}

func (s *Server) handleListPreviewShareLinks(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListPreviewShareLinks(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreatePreviewShareLink(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	if _, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID); err != nil {
		return err
	}
	var body struct {
		RequirementID string `json:"requirement_id"`
		SandboxID     string `json:"sandbox_id"`
		Label         string `json:"label"`
		ExpiresHours  int    `json:"expires_hours"`
	}
	_ = decodeJSON(r, &body)
	targetReqID := strings.TrimSpace(body.RequirementID)
	targetSbxID := strings.TrimSpace(body.SandboxID)
	// 校验需求与沙箱归属当前组织与项目，防止跨租户或跨需求保活他人沙箱、把他人预览挂到本组织分享链接。
	if targetReqID != "" {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, targetReqID)
		if derr != nil {
			return derr
		}
		if det.Requirement.ProjectID != projID {
			return apperr.NotFound("需求不存在或不属于当前项目")
		}
		// 兼容前端在无活跃沙箱时以需求 ID 作为沙箱路由键的既有行为；其余沙箱必须确实服务过该需求。
		if targetSbxID != "" && targetSbxID != targetReqID && !requirementHasSandbox(det, targetSbxID) {
			return apperr.New(http.StatusForbidden, "SANDBOX_NOT_OWNED", "指定沙箱不属于当前需求或组织，拒绝保活")
		}
	} else if targetSbxID != "" {
		// 未显式关联需求时，仅允许当前组织持久化预览路由中登记过的沙箱，杜绝跨租户保活。
		if s.preview == nil || s.preview.RouteOrganization(r.Context(), targetSbxID) != org.OrganizationID {
			return apperr.New(http.StatusForbidden, "SANDBOX_NOT_OWNED", "指定沙箱不属于当前组织，拒绝保活")
		}
	}
	hours := body.ExpiresHours
	if hours <= 0 || hours > 720 {
		hours = 72
	}
	raw := make([]byte, 18)
	_, _ = rand.Read(raw)
	token := base64.RawURLEncoding.EncodeToString(raw)

	link, err := s.repo.CreatePreviewShareLink(r.Context(), domain.PreviewShareLink{
		OrganizationID: org.OrganizationID,
		ProjectID:      projID,
		RequirementID:  targetReqID,
		SandboxID:      targetSbxID,
		Token:          token,
		Label:          strings.TrimSpace(body.Label),
		ExpiresAt:      time.Now().Add(time.Duration(hours) * time.Hour),
		CreatedBy:      org.Email,
	})
	if err != nil {
		return err
	}
	// 分享链接有效期与沙箱保活绑定：创建链接时即把对应沙箱保活至链接过期，避免中途被空闲 GC 回收。
	if targetSbxID != "" && targetReqID != "" && s.worker != nil {
		s.worker.RetainSandbox(r.Context(), org.OrganizationID, targetReqID, targetSbxID, time.Duration(hours)*time.Hour)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"link":      link,
		"share_url": "/share/" + link.Token,
	}, reqID)
	return nil
}

// requirementHasSandbox 判断指定沙箱是否确实服务过该需求（当前活跃沙箱、历史运行轮次或验收快照记录了归属），
// 用于创建分享链接前校验沙箱归属，避免跨租户/跨需求保活。
func requirementHasSandbox(det *store.RequirementDetail, sbxID string) bool {
	if det == nil || sbxID == "" {
		return false
	}
	if strings.TrimSpace(det.Requirement.ActiveSandboxID) == sbxID {
		return true
	}
	for _, run := range det.Runs {
		if strings.TrimSpace(run.SandboxID) == sbxID {
			return true
		}
	}
	for _, report := range det.Reports {
		if strings.TrimSpace(report.SandboxID) == sbxID {
			return true
		}
	}
	return false
}

func (s *Server) handleDeletePreviewShareLink(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	linkID := r.PathValue("id")
	var token string
	if s.preview != nil {
		// 删除前取出令牌以便同步清理进程内临时分享路由（列表接口 projectID 为空时返回组织全部分享链接）。
		if links, lerr := s.repo.ListPreviewShareLinks(r.Context(), org.OrganizationID, ""); lerr == nil {
			for _, l := range links {
				if l.ID == linkID {
					token = l.Token
					break
				}
			}
		}
	}
	if err := s.repo.DeletePreviewShareLink(r.Context(), org.OrganizationID, linkID); err != nil {
		return err
	}
	if s.preview != nil && token != "" {
		if uerr := s.preview.Unregister(r.Context(), org.OrganizationID, "share:"+token); uerr != nil && s.logger != nil {
			s.logger.WarnContext(r.Context(), "清理分享预览路由失败", "error", uerr)
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handlePublicSharePreview 提供免登录的外部只读预览代理入口（校验令牌与有效期）。
func (s *Server) handlePublicSharePreview(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, err := s.repo.GetPreviewShareLinkByToken(r.Context(), token)
	if err != nil || time.Now().After(link.ExpiresAt) {
		if s.preview != nil {
			// 令牌失效或已过期时顺手清理进程内临时分享路由缓存（不涉及持久化删除）。
			_ = s.preview.Unregister(r.Context(), "", "share:"+token)
		}
		setHTMLSecurityHeaders(w)
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#183426"><title>预览链接已失效</title><link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png"></head><body style="font-family:sans-serif;display:grid;place-items:center;min-height:100vh;background:#f8fafc;color:#334155"><div style="text-align:center"><img src="/matrix-icon.png" alt="" style="width:44px;height:44px;border-radius:12px;margin-bottom:14px"><h2>该外部预览链接不存在或已过期</h2><p>请联系项目负责人重新生成分享链接。</p></div></body></html>`))
		return
	}
	sbxID := link.SandboxID
	rest := r.PathValue("rest")
	if s.preview != nil {
		// 1) 优先使用保活中的实时沙箱预览（沙箱 ID 或需求 ID 注册的代理/静态目录）。
		if sbxID != "" {
			if s.preview.ServeByKey(w, r, sbxID, "/"+rest) {
				return
			}
		}
		if link.RequirementID != "" && s.preview.ServeByKey(w, r, link.RequirementID, "/"+rest) {
			return
		}
		// 2) 实时沙箱不可用（已归档或服务重启）时，回退到平台托管静态发布目录重放已上线版本，
		//    保证分享链接在有效期内始终可打开，而不是只显示“暂无实例”的占位页。
		if det, derr := s.repo.GetProjectDetail(r.Context(), link.OrganizationID, link.ProjectID); derr == nil && isValidProjectSlug(det.Project.Slug) {
			liveDir, dirOK := preview.HostedLiveDir(link.OrganizationID, det.Project.Slug)
			if dirOK {
				if info, serr := os.Stat(filepath.Join(liveDir, "index.html")); serr == nil && !info.IsDir() {
					key := "share:" + link.Token
					// 分享令牌路由仅在进程内按令牌缓存并绑定分享链接过期时间，不落持久化路由表，避免一次性令牌无限累积。
					if rerr := s.preview.RegisterLiveDirUntil(r.Context(), link.OrganizationID, key, liveDir, link.ExpiresAt); rerr != nil {
						if s.logger != nil {
							s.logger.WarnContext(r.Context(), "登记分享预览临时路由失败", "error", rerr)
						}
					} else if s.preview.ServeByKey(w, r, key, "/"+rest) {
						return
					}
				}
			}
		}
	}
	setHTMLSecurityHeaders(w)
	// 分享链接名称由用户输入，必须转义后再拼入 HTML，避免存储型 XSS。
	safeLabel := html.EscapeString(link.Label)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#183426"><title>%s - 外部预览</title><link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png"></head><body style="font-family:sans-serif;max-width:720px;margin:64px auto;padding:24px;color:#0f172a"><img src="/matrix-icon.png" alt="" style="width:44px;height:44px;border-radius:12px;display:block;margin-bottom:14px"><h1>%s</h1><p>该分享链接有效（有效期至 %s），当前暂无运行中的沙箱预览实例，请等待最新一轮门禁构建完成。</p></body></html>`, safeLabel, safeLabel, link.ExpiresAt.Format("2006-01-02 15:04"))
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, unread, err := s.repo.ListNotifications(r.Context(), org.OrganizationID, 40)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        items,
		"unread_count": unread,
	}, reqID)
	return nil
}

func (s *Server) handleMarkNotificationsRead(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		NotificationID string `json:"notification_id"`
	}
	_ = decodeJSON(r, &body)
	if err := s.repo.MarkNotificationRead(r.Context(), org.OrganizationID, body.NotificationID); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

func (s *Server) handleListNotificationChannels(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListNotificationChannels(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateNotificationChannel(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ChannelType string   `json:"channel_type"`
		Name        string   `json:"name"`
		WebhookURL  string   `json:"webhook_url"`
		Events      []string `json:"events"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Name) == "" || strings.TrimSpace(body.WebhookURL) == "" {
		return apperr.Validation("渠道名称与 Webhook 地址不能为空", map[string]string{"webhook_url": "必填"})
	}
	if len(body.Events) == 0 {
		body.Events = domain.DefaultNotificationEvents()
	}
	ch, err := s.repo.CreateNotificationChannel(r.Context(), domain.NotificationChannel{
		OrganizationID: org.OrganizationID,
		ChannelType:    strings.ToLower(strings.TrimSpace(body.ChannelType)),
		Name:           strings.TrimSpace(body.Name),
		WebhookURL:     strings.TrimSpace(body.WebhookURL),
		Events:         body.Events,
		Enabled:        true,
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "notification_channel.create", "notification_channel", ch.ID, "新增外部通知渠道 "+ch.Name, nil)
	writeJSON(w, http.StatusCreated, ch, reqID)
	return nil
}

func (s *Server) handleTestNotificationChannel(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	channels, err := s.repo.ListNotificationChannels(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	targetID := r.PathValue("id")
	for _, ch := range channels {
		if ch.ID == targetID {
			if s.notifier == nil {
				return apperr.BadRequest("NOTIFIER_UNAVAILABLE", "通知服务未就绪")
			}
			if derr := s.notifier.DispatchWebhook(r.Context(), ch, domain.NotifyEventSystem, "渠道连通性测试", "这是一条来自平台的测试通知，配置已生效。", "org", org.OrganizationID); derr != nil {
				_ = s.repo.UpdateNotificationChannelDelivery(r.Context(), org.OrganizationID, ch.ID, "failed", derr.Error())
				return apperr.BadRequest("WEBHOOK_TEST_FAILED", derr.Error())
			}
			_ = s.repo.UpdateNotificationChannelDelivery(r.Context(), org.OrganizationID, ch.ID, "succeeded", "")
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
			return nil
		}
	}
	return apperr.NotFound("通知渠道不存在")
}

func (s *Server) handleDeleteNotificationChannel(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.DeleteNotificationChannel(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "notification_channel.delete", "notification_channel", r.PathValue("id"), "删除外部通知渠道", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
