package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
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
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if sess.ScopeType == "requirement" {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, sess.ScopeID)
		if derr != nil {
			return derr
		}
		// 需求分析确认阶段统一走状态机流转（含未解答问题门禁校验）。
		if det.Requirement.Status == domain.StatusPlanReview {
			if sess.PendingInteraction == nil || sess.PendingInteraction.Kind == "analysis_ready" || sess.PendingInteraction.Kind == "analysis_clarify" {
				updated, jobID, terr := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, sess.ScopeID, domain.StatusDeveloping, strings.TrimSpace(body.Note))
				if terr != nil {
					return terr
				}
				if s.worker != nil && jobID != "" {
					s.worker.Enqueue(r.Context(), jobID)
				}
				writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
				return nil
			}
		} else {
			return apperr.Conflict("INVALID_SESSION_STATE", "当前需求不处于待确认方案状态，无法通过会话接口确认方案")
		}
		if sess.Status != "waiting_approval" {
			return apperr.Conflict("INVALID_SESSION_STATE", "当前会话未挂起待审批方案")
		}
	}
	instruction := "用户已确认实施方案，请立即按方案开始执行并在完成后进行完整验证。"
	if n := strings.TrimSpace(body.Note); n != "" {
		instruction += "\n用户补充说明：" + n
	}
	return s.resumeAgentSession(w, r, org, reqID, sess.ID, instruction, true)
}

func (s *Server) handleReviseAgentPlan(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Feedback string `json:"feedback"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Feedback) == "" {
		return apperr.BadRequest("FEEDBACK_REQUIRED", "请填写调整意见")
	}
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if sess.ScopeType == "requirement" {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, sess.ScopeID)
		if derr != nil {
			return derr
		}
		if det.Requirement.Status != domain.StatusPlanReview {
			return apperr.Conflict("INVALID_SESSION_STATE", "当前需求不处于待确认方案状态，请通过需求状态流转发起新一轮分析")
		}
		if sess.PendingInteraction == nil || sess.PendingInteraction.Kind == "analysis_ready" || sess.PendingInteraction.Kind == "analysis_clarify" {
			updated, jobID, terr := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, sess.ScopeID, domain.StatusPlanning, strings.TrimSpace(body.Feedback))
			if terr != nil {
				return terr
			}
			if s.worker != nil && jobID != "" {
				s.worker.Enqueue(r.Context(), jobID)
			}
			writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
			return nil
		}
		if sess.Status != "waiting_approval" {
			return apperr.Conflict("INVALID_SESSION_STATE", "当前会话未挂起待审批方案")
		}
	}
	instruction := "用户对当前方案提出以下调整意见，请根据意见修订方案（如需再次确认可重新调用 request_plan_review）：\n" + strings.TrimSpace(body.Feedback)
	return s.resumeAgentSession(w, r, org, reqID, sess.ID, instruction, false)
}

func (s *Server) handleAnswerAgentQuestion(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Answer string `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Answer) == "" {
		return apperr.BadRequest("ANSWER_REQUIRED", "请填写回复内容")
	}
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	if sess.ScopeType == "requirement" {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, sess.ScopeID)
		if derr != nil {
			return derr
		}
		// 分析阶段待确认问题回复后一律回到 planning 重新分析，更新需求说明与只读验收标准，不直接跳进编码。
		if det.Requirement.Status == domain.StatusPlanReview && sess.PendingInteraction != nil && sess.PendingInteraction.Kind == "analysis_clarify" {
			updated, jobID, terr := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, sess.ScopeID, domain.StatusPlanning, strings.TrimSpace(body.Answer))
			if terr != nil {
				return terr
			}
			if s.worker != nil && jobID != "" {
				s.worker.Enqueue(r.Context(), jobID)
			}
			writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
			return nil
		}
		if det.Requirement.Status != domain.StatusDeveloping || sess.Status != "waiting_answer" || sess.PendingInteraction == nil || sess.PendingInteraction.Kind != "question" {
			return apperr.Conflict("INVALID_SESSION_STATE", "当前会话没有处于编码阶段待回复的问题")
		}
	}
	instruction := "用户对你的提问给出如下回复，请基于此继续执行任务：\n" + strings.TrimSpace(body.Answer)
	return s.resumeAgentSession(w, r, org, reqID, sess.ID, instruction, true)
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
	// 非运行态严禁借由 steer 绕过需求状态机与分析确认门禁直接跳入编码：仅允许编码期挂起/暂停的会话续跑。
	if sess.ScopeType == "requirement" {
		det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, sess.ScopeID)
		if derr != nil {
			return derr
		}
		if det.Requirement.Status != domain.StatusDeveloping || (sess.Status != "paused" && sess.Status != "waiting_answer") {
			return apperr.Conflict("SESSION_NOT_RESUMABLE", "当前阶段无法直接续跑编码，请通过需求分析确认或发起新一轮优化继续")
		}
	}
	return s.resumeAgentSession(w, r, org, reqID, sess.ID, ins, true)
}

func (s *Server) handleStopAgentSession(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	sess, err := s.repo.GetAgentSessionByID(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	// 严禁对处于静态分析确认态（analysis_clarify / analysis_ready）的会话执行停止而擦除 pending_interaction 门禁。
	if sess.ScopeType == "requirement" && sess.PendingInteraction != nil &&
		(sess.PendingInteraction.Kind == "analysis_clarify" || sess.PendingInteraction.Kind == "analysis_ready") {
		return apperr.Conflict("SESSION_NOT_RUNNING", "当前需求处于分析待确认态，请通过取消需求操作中止，不能清空待确认问题")
	}
	stopped := false
	if s.worker != nil {
		if s.worker.Controls().Stop(sess.ID) {
			stopped = true
		}
		if sess.JobID != "" && s.worker.CancelRunningJob(sess.JobID) {
			stopped = true
		}
	}
	sess.Status = "stopped"
	sess.PendingInteraction = nil
	_, _ = s.repo.UpsertAgentSession(r.Context(), sess)
	if sess.JobID != "" {
		_ = s.repo.CancelJob(r.Context(), org.OrganizationID, sess.JobID)
	}
	// 同步取消该需求下全部排队中/运行中的任务（含 analyze/develop/test/deploy）并标记需求为 cancelled，
	// 避免开发阶段已结束但测试/验收/部署阶段仍在运行时停止按钮失效。
	if sess.ScopeType == "requirement" {
		if canceledIDs, cerr := s.repo.CancelActiveJobsByRequirement(r.Context(), org.OrganizationID, sess.ScopeID); cerr == nil && len(canceledIDs) > 0 {
			stopped = true
			if s.worker != nil {
				for _, cid := range canceledIDs {
					s.worker.CancelRunningJob(cid)
				}
			}
		}
		if s.worker != nil && s.worker.CancelRunningJobsByRequirement(sess.ScopeID) > 0 {
			stopped = true
		}
		if det, derr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, sess.ScopeID); derr == nil {
			switch det.Requirement.Status {
			case domain.StatusPlanning, domain.StatusDeveloping, domain.StatusTesting, domain.StatusDeploying:
				_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, sess.ScopeID, domain.StatusCancelled, "", det.Requirement.ActiveSandboxID)
			}
		}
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
