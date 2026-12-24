package server

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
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
		targetURL := "http://127.0.0.1:8080" + epPath
		if len(projDet.Environments) > 0 && projDet.Environments[0].Port > 0 {
			targetURL = fmt.Sprintf("http://127.0.0.1:%d%s", projDet.Environments[0].Port, epPath)
		}
		if strings.TrimSpace(body.Body) != "" && method != "GET" {
			safePayload := strings.ReplaceAll(strings.TrimSpace(body.Body), "'", `'\''`)
			cmd = fmt.Sprintf("curl -sS -i -X %s -H 'Content-Type: application/json' -d '%s' %s", method, safePayload, targetURL)
		} else {
			cmd = fmt.Sprintf("curl -sS -i -X %s %s", method, targetURL)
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
	// 分享链接有效期与沙箱保活绑定：创建链接时即把对应沙箱保活至链接过期，避免中途被空闲 GC 回收。
	if body.SandboxID != "" && s.worker != nil {
		s.worker.RetainSandbox(body.SandboxID, time.Duration(hours)*time.Hour)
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
					s.preview.RegisterStaticDir(key, liveDir)
					if s.preview.ServeByKey(w, r, key, "/"+rest) {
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
