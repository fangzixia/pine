package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/onboarding"
)

func (s *Server) registerRequirementCollabRoutes() {
	// P0.1 双轨项目冷启动：内置模板与外部 Git AI 自动探测
	s.mux.HandleFunc("GET /api/v1/project-templates", s.requireAuth(s.handleListProjectTemplates))
	s.mux.HandleFunc("POST /api/v1/projects/detect-repo", s.requireAuth(s.handleDetectExternalRepo))

	// P0.2 需求多模态附件与 AI 需求澄清共创
	s.mux.HandleFunc("POST /api/v1/projects/{id}/requirements/clarify-draft", s.requireAuth(s.handleClarifyRequirementDraft))
	s.mux.HandleFunc("GET /api/v1/requirements/{id}/attachments", s.requireAuth(s.handleListRequirementAttachments))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/attachments", s.requireAuth(s.handleCreateRequirementAttachment))
	s.mux.HandleFunc("DELETE /api/v1/requirements/{id}/attachments/{attId}", s.requireAuth(s.handleDeleteRequirementAttachment))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/clarify", s.requireAuth(s.handleClarifyRequirement))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/confirm-prd", s.requireAuth(s.handleConfirmRequirementPRD))

	// P0.3 可视化预览点选标注与免登录外部分享链接
	s.mux.HandleFunc("GET /api/v1/requirements/{id}/annotations", s.requireAuth(s.handleListPreviewAnnotations))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/annotations", s.requireAuth(s.handleCreatePreviewAnnotation))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/annotations/apply", s.requireAuth(s.handleApplyPreviewAnnotations))
	s.mux.HandleFunc("GET /api/v1/projects/{id}/share-links", s.requireAuth(s.handleListPreviewShareLinks))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/share-links", s.requireAuth(s.handleCreatePreviewShareLink))
	s.mux.HandleFunc("DELETE /api/v1/share-links/{id}", s.requireAuth(s.handleDeletePreviewShareLink))
	s.mux.HandleFunc("GET /share/{token}", s.handlePublicSharePreview)
	s.mux.HandleFunc("GET /share/{token}/{rest...}", s.handlePublicSharePreview)

	// P0.4 异步站内通知与外部 Webhook 通知渠道
	s.mux.HandleFunc("GET /api/v1/notifications", s.requireAuth(s.handleListNotifications))
	s.mux.HandleFunc("POST /api/v1/notifications/read", s.requireAuth(s.handleMarkNotificationsRead))
	s.mux.HandleFunc("GET /api/v1/org/notification-channels", s.requireAuth(s.handleListNotificationChannels))
	s.mux.HandleFunc("POST /api/v1/org/notification-channels", s.requireRole("admin", s.handleCreateNotificationChannel))
	s.mux.HandleFunc("POST /api/v1/org/notification-channels/{id}/test", s.requireRole("admin", s.handleTestNotificationChannel))
	s.mux.HandleFunc("DELETE /api/v1/org/notification-channels/{id}", s.requireRole("admin", s.handleDeleteNotificationChannel))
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
		Title       string `json:"title"`
		Description string `json:"description"`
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

	fallback := draftResult{
		Ready:              true,
		Summary:            "已基于你的描述整理了清晰的需求说明与验收标准，确认后即可启动 AI 自治开发，运行期间不再频繁打扰。",
		Questions:          []draftQuestion{},
		RefinedDescription: desc,
		SuggestedCriteria: []string{
			fmt.Sprintf("「%s」核心功能按预期完成并可正常交互", title),
			"页面视觉与交互符合项目既定企业级产品风格",
			"桌面端与移动端均无布局错位或报错",
		},
	}
	if fallback.RefinedDescription == "" {
		fallback.RefinedDescription = title
	}

	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	if s.gateway == nil || llmReq.ProviderType == "mock" {
		writeJSON(w, http.StatusOK, fallback, reqID)
		return nil
	}

	var ctxSB strings.Builder
	fmt.Fprintf(&ctxSB, "项目名称：%s\n", projDet.Project.Name)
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

	prompt := ctxSB.String() + `
请站在“资深产品经理”视角，在需求正式创建并交给 AI 自动编码之前，帮非技术用户把关键业务细节一次性确认清楚（以便后续 AI 编码运行期间不再打扰用户）。
要求：
1. 若需求本身已经足够明确，questions 返回空数组 []，ready 设为 true；
2. 若存在影响最终效果的 1~3 个关键业务歧义（例如交互范围、表现形式、是否保留原有功能等），用直白业务语言提出最多 3 个简短选择题（禁止出现技术术语），每题提供 2~3 个选项并标明 recommended 推荐项；
3. 同时给出整理后的 refined_description（完整简洁的业务说明）和 2~4 条可验证的 suggested_criteria（验收标准）。
严格返回合法 JSON：
{
  "ready": false,
  "summary": "一句话说明需要确认的重点（或说明需求已清晰可直接开始）",
  "questions": [
    {
      "id": "q1",
      "question": "需要确认的业务问题",
      "options": ["推荐方案", "备选方案 A", "备选方案 B"],
      "recommended": "推荐方案"
    }
  ],
  "refined_description": "整理后的需求详细说明",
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
		prompt := fmt.Sprintf(`请作为资深产品经理，根据以下需求想法与项目上下文，生成结构化 PRD 草案与验收标准。
请严格输出 JSON（不要包含 Markdown 代码块围栏），结构如下：
{"clarifying_questions":["问题1","问题2"],"clarified_prd":"Markdown格式PRD（包含目标用户、核心页面清单、业务规则、边界条件）","suggested_criteria":["验收标准1","验收标准2","验收标准3"]}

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

	// 离线/未配置 LLM 时的确定性 PRD 模板兜底。
	prd := fmt.Sprintf("## 需求目标\n%s\n\n## 背景说明\n%s\n\n## 核心页面与交互清单\n- 主列表/工作台视图：支持筛选、搜索与状态展示\n- 创建与编辑表单：支持基础字段校验与友好错误提示\n- 响应式布局：同时适配桌面端与移动端预览\n", det.Requirement.Title, det.Requirement.Description)
	if strings.TrimSpace(body.Answers) != "" {
		prd += "\n## 已确认的业务补充规则\n" + strings.TrimSpace(body.Answers) + "\n"
	}
	fallback := clarifyResp{
		ClarifyingQuestions: []string{
			"该功能主要面向哪类角色使用（内部员工 / 外部客户 / 管理员）？",
			"是否需要数据持久化存储或导出报表？",
			"在移动端访问时有哪些核心操作必须保留？",
		},
		ClarifiedPRD: prd,
		SuggestedCriteria: []string{
			"核心页面在桌面端与移动端均能正常渲染且无报错",
			"主流程创建、编辑与状态流转符合需求描述",
			"空数据、异常输入场景有清晰的中文引导提示",
		},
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
	updated, err := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, reqIDPath, map[string]any{
		"clarified_prd": body.ClarifiedPRD,
		"criteria":      body.Criteria,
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
		RequirementID:  body.RequirementID,
		SandboxID:      body.SandboxID,
		Token:          token,
		Label:          strings.TrimSpace(body.Label),
		ExpiresAt:      time.Now().Add(time.Duration(hours) * time.Hour),
		CreatedBy:      org.Email,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"link":      link,
		"share_url": "/share/" + link.Token,
	}, reqID)
	return nil
}

func (s *Server) handleDeletePreviewShareLink(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.DeletePreviewShareLink(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// handlePublicSharePreview 提供免登录的外部只读预览代理入口（校验令牌与有效期）。
func (s *Server) handlePublicSharePreview(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, err := s.repo.GetPreviewShareLinkByToken(r.Context(), token)
	if err != nil || time.Now().After(link.ExpiresAt) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>预览链接已失效</title><body style="font-family:sans-serif;display:grid;place-items:center;min-height:100vh;background:#f8fafc;color:#334155"><div><h2>该外部预览链接不存在或已过期</h2><p>请联系项目负责人重新生成分享链接。</p></div></body></html>`))
		return
	}
	sbxID := link.SandboxID
	if sbxID != "" && s.preview != nil {
		r2 := r.Clone(r.Context())
		rest := r.PathValue("rest")
		if rest != "" {
			r2.URL.Path = "/preview/" + sbxID + "/" + rest
		} else {
			r2.URL.Path = "/preview/" + sbxID
		}
		r2.SetPathValue("id", sbxID)
		r2.SetPathValue("rest", rest)
		s.handlePreviewRoute(w, r2)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>%s - Matrix 外部预览</title><body style="font-family:sans-serif;max-width:720px;margin:64px auto;padding:24px;color:#0f172a"><h1>%s</h1><p>该分享链接有效（有效期至 %s），当前暂无运行中的沙箱预览实例，请等待最新一轮门禁构建完成。</p></body></html>`, link.Label, link.Label, link.ExpiresAt.Format("2006-01-02 15:04"))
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
		body.Events = []string{"ai_waiting", "review_ready", "deploy_succeeded", "deploy_failed"}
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
			if derr := s.notifier.DispatchWebhook(r.Context(), ch, "system", "Matrix 渠道连通性测试", "这是一条来自 Matrix 的测试通知，配置已生效。", "org", org.OrganizationID); derr != nil {
				return apperr.BadRequest("WEBHOOK_TEST_FAILED", derr.Error())
			}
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
