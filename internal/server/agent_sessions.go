package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/authz"
	"matrix/internal/domain"
)

func (s *Server) handleGetAgentSessionByScope(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	scopeType := strings.TrimSpace(r.URL.Query().Get("scope_type"))
	scopeID := strings.TrimSpace(r.URL.Query().Get("scope_id"))
	if scopeType == "" || scopeID == "" {
		return apperr.BadRequest("INVALID_SCOPE", "scope_type 与 scope_id 均不能为空")
	}
	sess, err := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, scopeType, scopeID)
	if err != nil {
		// 若尚未建立会话，返回 null 而非 404，方便前端详情页静默探测。
		if appErr, ok := apperr.AsAppError(err); ok && appErr.HTTPStatus == http.StatusNotFound {
			writeJSON(w, http.StatusOK, map[string]any{"session": nil, "running": false}, reqID)
			return nil
		}
		return err
	}
	running := s.worker != nil && s.worker.Controls().IsRunning(sess.ID)
	writeJSON(w, http.StatusOK, map[string]any{"session": sess, "running": running}, reqID)
	return nil
}

func (s *Server) handleGetAgentSession(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	running := s.worker != nil && s.worker.Controls().IsRunning(sess.ID)
	writeJSON(w, http.StatusOK, map[string]any{"session": sess, "running": running}, reqID)
	return nil
}

func (s *Server) handleApproveAgentPlan(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Note string `json:"note"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	instruction := "用户已确认实施方案，请立即按方案开始执行并在完成后进行完整验证。"
	if n := strings.TrimSpace(body.Note); n != "" {
		instruction += "\n用户补充说明：" + n
	}
	return s.resumeAgentSession(w, r, org, reqID, r.PathValue("id"), instruction, true)
}

func (s *Server) handleReviseAgentPlan(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Feedback string `json:"feedback"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Feedback) == "" {
		return apperr.BadRequest("FEEDBACK_REQUIRED", "请填写方案调整意见")
	}
	instruction := "用户对当前方案提出以下调整意见，请根据意见修订方案（如需再次确认可重新调用 request_plan_review）：\n" + strings.TrimSpace(body.Feedback)
	return s.resumeAgentSession(w, r, org, reqID, r.PathValue("id"), instruction, false)
}

func (s *Server) handleAnswerAgentQuestion(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Answer string `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Answer) == "" {
		return apperr.BadRequest("ANSWER_REQUIRED", "请填写回复内容")
	}
	instruction := "用户对你的提问给出如下回复，请基于此继续执行任务：\n" + strings.TrimSpace(body.Answer)
	return s.resumeAgentSession(w, r, org, reqID, r.PathValue("id"), instruction, true)
}

func (s *Server) handleSteerAgentSession(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Instruction string `json:"instruction"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Instruction) == "" {
		return apperr.BadRequest("INSTRUCTION_REQUIRED", "纠偏指令不能为空")
	}
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	ins := strings.TrimSpace(body.Instruction)
	injected := false
	if s.worker != nil {
		injected = s.worker.Controls().Steer(sess.ID, ins)
	}
	if injected {
		writeJSON(w, http.StatusOK, map[string]any{"injected": true, "session_id": sess.ID}, reqID)
		return nil
	}
	// 若会话当前已暂停/等待中，则以新指令直接唤醒续跑。
	return s.resumeAgentSession(w, r, org, reqID, sess.ID, ins, true)
}

func (s *Server) handleStopAgentSession(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	stopped := false
	if s.worker != nil {
		stopped = s.worker.Controls().Stop(sess.ID)
	}
	sess.Status = "stopped"
	sess.PendingInteraction = nil
	_, _ = s.repo.UpsertAgentSession(r.Context(), sess)
	if sess.JobID != "" {
		_ = s.repo.CancelJob(r.Context(), org.OrganizationID, sess.JobID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"stopped": stopped, "session_id": sess.ID}, reqID)
	return nil
}

// resumeAgentSession 唤醒挂起或暂停的通用 Agent Session（同时支持 Coding 与 Deploy Profile）。
func (s *Server) resumeAgentSession(
	w http.ResponseWriter,
	r *http.Request,
	org *auth.OrgContext,
	reqID, sessionID, instruction string,
	toDeveloping bool,
) error {
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, sessionID)
	if err != nil {
		return err
	}
	// 部署会话续跑会重新进入生产发布流程，必须与部署触发保持同一权限要求（project:deploy）。
	if sess.ScopeType == "deployment" && !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectDeploy) {
		return apperr.Forbidden("续跑部署会话需要 project:deploy 权限")
	}
	sess.Status = "running"
	sess.PendingInteraction = nil

	var job domain.Job
	switch sess.ScopeType {
	case "requirement":
		if toDeveloping {
			_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, sess.ScopeID, domain.StatusDeveloping, "", sess.SandboxID)
		}
		job, err = s.repo.CreateJob(r.Context(), domain.Job{
			OrganizationID: org.OrganizationID,
			ProjectID:      sess.ProjectID,
			RequirementID:  sess.ScopeID,
			Kind:           "develop",
			Title:          "AI 续跑会话 · " + sess.ID[:min(8, len(sess.ID))],
			Payload: map[string]any{
				"instruction":       instruction,
				"resume_session_id": sess.ID,
			},
		})
	case "deployment":
		// 继承原部署任务 payload 与 requirement_id，附带用户答复或确认指令重新入队续跑。
		payload := map[string]any{
			"deployment_id":     sess.ScopeID,
			"instruction":       instruction,
			"resume_session_id": sess.ID,
		}
		var reqIDRef string
		if sess.JobID != "" {
			if prevJob, jerr := s.repo.GetJobByID(r.Context(), sess.JobID); jerr == nil {
				reqIDRef = prevJob.RequirementID
				for k, v := range prevJob.Payload {
					if _, exists := payload[k]; !exists {
						payload[k] = v
					}
				}
			}
		}
		job, err = s.repo.CreateJob(r.Context(), domain.Job{
			OrganizationID: org.OrganizationID,
			ProjectID:      sess.ProjectID,
			RequirementID:  reqIDRef,
			Kind:           "deploy",
			Title:          fmt.Sprintf("AI 续跑部署 · %s", sess.ID[:min(8, len(sess.ID))]),
			Payload:        payload,
		})
	default:
		return apperr.BadRequest("UNSUPPORTED_SCOPE", "暂不支持续跑的会话类型: "+sess.ScopeType)
	}
	if err != nil {
		return err
	}

	sess.JobID = job.ID
	saved, _ := s.repo.UpsertAgentSession(r.Context(), sess)
	if s.worker != nil {
		s.worker.Enqueue(r.Context(), job.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"session": saved,
		"job_id":  job.ID,
	}, reqID)
	return nil
}
