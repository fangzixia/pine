package server

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/onboarding"
	"pine/internal/preview"
	"pine/internal/store"
	"pine/internal/timeutil"
)

func (s *Server) registerRequirementCollabRoutes() {
	// 外部 Git 仓库 AI 自动探测
	s.api("POST /api/v1/projects/detect-repo", authz.PermProjectWrite, s.handleDetectExternalRepo)

	// 需求多模态附件、自动化自测与交互式试跑
	s.api("GET /api/v1/requirements/{id}/attachments", authz.PermProjectRead, s.handleListRequirementAttachments)
	s.api("POST /api/v1/requirements/{id}/attachments", authz.PermProjectWrite, s.handleCreateRequirementAttachment)
	s.api("DELETE /api/v1/requirements/{id}/attachments/{attId}", authz.PermProjectWrite, s.handleDeleteRequirementAttachment)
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
	if err := gitops.ValidateRemoteURL(r.Context(), body.RepoURL); err != nil {
		return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repo_url": "无效的仓库地址"})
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

// handleRetestRequirement 允许在制作与自测阶段重新触发自动化门禁与独立验收智能体复检。
func (s *Server) handleRetestRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	st := det.Requirement.Status
	if st == domain.StatusDraft || st == domain.StatusPlanning || st == domain.StatusPlanReview || st == domain.StatusDeveloping || st == domain.StatusTesting || st == domain.StatusDeploying {
		return apperr.BadRequest("REQUIREMENT_BUSY", "当前需求尚未完成编码或正在执行中，暂不可重新自测")
	}

	var runID string
	if len(det.Runs) > 0 {
		runID = det.Runs[0].ID
	}
	sbxID := det.Requirement.ActiveSandboxID
	if sbxID == "" && len(det.Reports) > 0 {
		sbxID = det.Reports[0].SandboxID
	}
	var summary string
	if len(det.Runs) > 0 {
		summary = det.Runs[0].Summary
	}
	if summary == "" && len(det.Reports) > 0 {
		summary = det.Reports[0].AIChangeSummary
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

// handleTryAcceptRequirement 提供按项目形态严格区分的验收台交互式试跑能力：
// - 后端服务（mode="http"）：构造安全的本机/沙箱 HTTP 探测命令并返回状态码与响应体；
// - CLI 工具（mode="command"）：在当前需求的隔离沙箱内执行指定命令，返回退出码、耗时与输出；
// - Web 与桌面端不接受在线试跑：Web 使用实时页面预览验收，桌面端下载构建产物验收。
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
	profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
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

	// 每种项目形态只开放与其对应的验收通道，避免用错误的验收方式给出误导性的通过结论。
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	switch profile.Type {
	case "backend":
		if mode == "" {
			mode = "http"
		}
		if mode != "http" {
			return apperr.Validation("后端服务项目请使用 HTTP 接口试调进行验收", map[string]string{"mode": "仅支持 http"})
		}
	case "cli":
		if mode == "" {
			mode = "command"
		}
		if mode != "command" {
			return apperr.Validation("CLI 项目请使用命令集试跑进行验收", map[string]string{"mode": "仅支持 command"})
		}
	case "web":
		return apperr.Validation("Web 项目请直接在实时预览页面中验收", map[string]string{"project_type": "使用实时预览"})
	default:
		return apperr.Validation("桌面端项目请下载构建产物进行验收", map[string]string{"project_type": "使用产物下载"})
	}

	cmd := strings.TrimSpace(body.Command)
	if mode == "http" {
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
	note := "请根据以下预览页可视化标注调整需求并逐项修改：\n" + strings.Join(lines, "\n")
	updated, jobID, err := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, reqIDPath, domain.StatusPlanning, note)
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
		_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#0d2237"><title>预览链接已失效</title><link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png"></head><body style="font-family:sans-serif;display:grid;place-items:center;min-height:100vh;background:#f8fafc;color:#334155"><div style="text-align:center"><img src="/pine-icon.png" alt="" style="width:44px;height:44px;border-radius:12px;margin-bottom:14px"><h2>该外部预览链接不存在或已过期</h2><p>请联系项目负责人重新生成分享链接。</p></div></body></html>`))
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
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#0d2237"><title>%s - 外部预览</title><link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png"></head><body style="font-family:sans-serif;max-width:720px;margin:64px auto;padding:24px;color:#0f172a"><img src="/pine-icon.png" alt="" style="width:44px;height:44px;border-radius:12px;display:block;margin-bottom:14px"><h1>%s</h1><p>该分享链接有效（有效期至 %s），当前暂无运行中的沙箱预览实例，请等待最新一轮门禁构建完成。</p></body></html>`, safeLabel, safeLabel, timeutil.InLocal(link.ExpiresAt).Format("2006-01-02 15:04"))
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, unread, err := s.repo.ListNotifications(r.Context(), org.OrganizationID, org.UserID, 40)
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
	if err := s.repo.MarkNotificationRead(r.Context(), org.OrganizationID, org.UserID, body.NotificationID); err != nil {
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
