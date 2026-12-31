// 需求生命周期、异步任务中心与部署发布触发接口处理器。
package server

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/storage"
)

func (s *Server) handleListRequirements(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListRequirements(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		StartNow    bool   `json:"start_now"`
		Attachments []struct {
			Name          string `json:"name"`
			MimeType      string `json:"mime_type"`
			Kind          string `json:"kind"`
			SizeBytes     int64  `json:"size_bytes"`
			ContentBase64 string `json:"content_base64"`
			ExtractedText string `json:"extracted_text"`
		} `json:"attachments"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	firstAttName := ""
	if len(body.Attachments) > 0 {
		firstAttName = strings.TrimSpace(body.Attachments[0].Name)
	}
	resolvedTitle := deriveRequirementTitle(body.Title, body.Description, firstAttName)
	if resolvedTitle == "" {
		return apperr.Validation("请输入需求描述或标题", map[string]string{"description": "必填"})
	}
	body.Title = resolvedTitle
	projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if perr != nil {
		return perr
	}
	if _, ok := domain.ProfileForProjectType(projDet.Project.ProjectType); !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	attachments := make([]domain.RequirementAttachment, 0, min(len(body.Attachments), 5))
	for i, att := range body.Attachments {
		if i >= 5 || strings.TrimSpace(att.Name) == "" || len(att.ContentBase64) > 5*1024*1024 {
			continue
		}
		attachments = append(attachments, domain.RequirementAttachment{
			Name:          strings.TrimSpace(att.Name),
			MimeType:      att.MimeType,
			Kind:          att.Kind,
			SizeBytes:     att.SizeBytes,
			ContentBase64: att.ContentBase64,
			ExtractedText: att.ExtractedText,
		})
	}
	req, jobID, err := s.repo.CreateRequirement(r.Context(), domain.Requirement{
		OrganizationID: org.OrganizationID,
		ProjectID:      r.PathValue("id"),
		CreatedBy:      org.UserID,
		Title:          body.Title,
		Description:    body.Description,
	}, attachments, body.StartNow)
	if err != nil {
		return err
	}
	if jobID != "" && s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"requirement": req, "job_id": jobID}, reqID)
	return nil
}

// deriveRequirementTitle 根据用户输入提炼需求标题：显式填写时直接保留；留空时从需求正文首句或首个附件名自动提炼。
func deriveRequirementTitle(title, description, firstAttachmentName string) string {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		return trimmed
	}
	for rawLine := range strings.SplitSeq(description, "\n") {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimLeft(line, "#-*•>0123456789.、) ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 36 {
			return string(runes[:36]) + "…"
		}
		return line
	}
	if firstAttachmentName != "" {
		return "基于附件「" + firstAttachmentName + "」的需求"
	}
	return ""
}

func (s *Server) handleGetRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, det, reqID)
	return nil
}

func (s *Server) handleTransitionRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		TargetStatus domain.RequirementStatus `json:"target_status"`
		Note         string                   `json:"note"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	// 验收通过会合并主分支并打版本标签，上线发布（deploying）会触发生产部署，分别按权限点校验。
	if body.TargetStatus == domain.StatusAccepted && !s.authz.Can(org.Role, org.OrganizationID, authz.PermRequirementAccept) {
		return apperr.Forbidden("验收通过需要 requirement:accept 权限")
	}
	if body.TargetStatus == domain.StatusDeploying && !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectDeploy) {
		return apperr.Forbidden("上线发布需要 project:deploy 权限")
	}
	curDet, detErr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if detErr != nil {
		return detErr
	}
	if body.TargetStatus == domain.StatusDeploying {
		projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, curDet.Requirement.ProjectID)
		if perr != nil {
			return perr
		}
		profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
		if !ok {
			return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
		}
		if !profile.SupportsHostedDeployment() {
			return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
		}
	}
	// 职责分离：多人组织中，验收人不能是需求提交人本人；单人工作区允许自验（并在审计元数据中标注）。
	selfAccepted := false
	if body.TargetStatus == domain.StatusAccepted {
		if curDet.Requirement.CreatedBy != "" && curDet.Requirement.CreatedBy == org.UserID {
			members, merr := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
			if merr == nil && len(members) > 1 {
				return apperr.Forbidden("需求提交人不能验收自己提交的需求，请由其他管理员执行验收")
			}
			selfAccepted = true
		}
	}
	updated, jobID, err := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, r.PathValue("id"), body.TargetStatus, body.Note)
	if err != nil {
		return err
	}

	// 退回修改进入新一轮 AI 分析优化时：记录本轮验收报告结论为 rejected，并触发后台自主记忆整理沉淀用户纠偏。
	if body.TargetStatus == domain.StatusPlanning && curDet.Requirement.Status == domain.StatusReviewing {
		if derr := s.repo.RecordAcceptanceDecision(r.Context(), org.OrganizationID, updated.ID, "rejected", body.Note, time.Now()); derr != nil {
			s.logger.WarnContext(r.Context(), "记录验收驳回结论失败", "requirement_id", updated.ID, "error", derr)
		}
		if s.worker != nil {
			s.worker.EnqueueLearn(r.Context(), org.OrganizationID, updated.ProjectID, updated.ID, "review_rejected", body.Note)
		}
	}
	// 取消或停止进行中的分析/开发/测试/部署任务时，一并通知运行中 AgentSession 停止、取消数据库与内存中的全部在途 Job。
	if body.TargetStatus == domain.StatusCancelled {
		if sess, serr := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, "requirement", updated.ID); serr == nil {
			if s.worker != nil {
				s.worker.Controls().Stop(sess.ID)
			}
			sess.Status = "stopped"
			sess.PendingInteraction = nil
			_, _ = s.repo.UpsertAgentSession(r.Context(), sess)
		}
		// 若需求在部署中取消，同时尝试停止关联的部署 Agent 会话。
		for _, dep := range curDet.Deployments {
			if dep.Status == "deploying" {
				if dsess, dserr := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, "deployment", dep.ID); dserr == nil {
					if s.worker != nil {
						s.worker.Controls().Stop(dsess.ID)
					}
					dsess.Status = "stopped"
					dsess.PendingInteraction = nil
					_, _ = s.repo.UpsertAgentSession(r.Context(), dsess)
				}
			}
		}
		canceledIDs, _ := s.repo.CancelActiveJobsByRequirement(r.Context(), org.OrganizationID, updated.ID)
		if curDet.ActiveJobID != "" {
			_ = s.repo.CancelJob(r.Context(), org.OrganizationID, curDet.ActiveJobID)
		}
		if s.worker != nil {
			s.worker.CancelRunningJobsByRequirement(updated.ID)
			if curDet.ActiveJobID != "" {
				s.worker.CancelRunningJob(curDet.ActiveJobID)
			}
			for _, cid := range canceledIDs {
				s.worker.CancelRunningJob(cid)
			}
		}
	}

	// 人工验收通过（accepted）时自动执行代码合并至主分支与不可变版本标签（Tag）操作，与后续纯发布部署解耦。
	if body.TargetStatus == domain.StatusAccepted {
		releaseTag := fmt.Sprintf("v1.0.%d-r%d", updated.SeqNumber, max(1, updated.CurrentRound))
		mergedSHA := updated.LatestCommitSHA
		var mergeFailures []string
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, updated.ProjectID); perr != nil {
			mergeFailures = append(mergeFailures, "读取项目仓库配置失败: "+perr.Error())
		} else if projDet.Project.IsManaged() {
			// 平台托管项目始终按当前 PINE_DATA_DIR 动态解析本地仓库目录，不依赖数据库历史绝对路径，
			// 避免迁移数据目录或跨宿主机/容器运行时误触发外部 Git URL 校验。
			repoDir, rerr := storage.ResolveManagedRepoDir(projDet.Project.OrganizationID, projDet.Project.Slug)
			if rerr != nil {
				mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", projDet.Project.Slug, rerr))
			} else {
				defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
				if defBranch == "" {
					defBranch = "main"
				}
				gc := gitops.NewClient()
				mergeCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
				sha, merr := gc.MergeAndTag(mergeCtx, repoDir, defBranch, updated.BranchName, releaseTag, "")
				cancel()
				if merr != nil {
					mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", projDet.Project.Slug, merr))
				} else if sha != "" {
					mergedSHA = sha
				}
			}
		} else if len(projDet.Project.Repositories) > 0 {
			gitToken := s.resolveProjectGitToken(r.Context(), org.OrganizationID, updated.ProjectID)
			defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
			if defBranch == "" {
				defBranch = "main"
			}
			gc := gitops.NewClient()
			mergeCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			for _, repoItem := range projDet.Project.Repositories {
				sha, merr := gc.MergeAndTag(mergeCtx, repoItem.RepoURL, defBranch, updated.BranchName, releaseTag, gitToken)
				if merr != nil {
					mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", repoItem.Name, merr))
					continue
				}
				if sha != "" && (repoItem.IsPrimary || mergedSHA == "") {
					mergedSHA = sha
				}
			}
			cancel()
		}
		if len(mergeFailures) > 0 {
			// 合并或打标失败时不得吞错：回退需求至待验收，避免出现“已验收但主分支未合并、无版本标签”的假成功。
			_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, updated.ID, domain.StatusReviewing, "", "")
			s.recordAudit(r.Context(), org, "requirement.accept_release_failed", "requirement", updated.ID,
				fmt.Sprintf("需求 #%d 验收后合并主分支或打版本标签 %s 失败，已退回待验收", updated.SeqNumber, releaseTag),
				map[string]any{"release_tag": releaseTag, "errors": mergeFailures})
			return apperr.New(http.StatusBadGateway, "RELEASE_MERGE_FAILED", "验收后合并主分支或打版本标签失败，需求已退回待验收："+strings.Join(mergeFailures, "; "))
		}
		if refreshed, uerr := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, updated.ID, map[string]any{
			"release_tag":       releaseTag,
			"merged_commit_sha": mergedSHA,
		}); uerr == nil {
			updated = refreshed
		} else {
			return fmt.Errorf("保存发布标签信息失败: %w", uerr)
		}
		acceptNote := strings.TrimSpace(body.Note)
		if acceptNote == "" {
			acceptNote = "验收通过"
		}
		if derr := s.repo.RecordAcceptanceDecision(r.Context(), org.OrganizationID, updated.ID, "approved", acceptNote, time.Now()); derr != nil {
			s.logger.WarnContext(r.Context(), "记录验收通过结论失败", "requirement_id", updated.ID, "error", derr)
		}
		s.recordAudit(r.Context(), org, "requirement.accept_release", "requirement", updated.ID,
			fmt.Sprintf("需求 #%d 验收通过，已合并主分支并打版本标签 %s", updated.SeqNumber, releaseTag),
			map[string]any{"release_tag": releaseTag, "merged_commit_sha": mergedSHA, "self_accepted": selfAccepted})
	}

	// 当需求从 accepted 跃迁至 deploying 时，自动创建真实部署记录并入队纯发布 deploy 流水线任务。
	if body.TargetStatus == domain.StatusDeploying && s.worker != nil {
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, updated.ProjectID); perr == nil {
			envID, envKind := "", "production"
			for _, e := range projDet.Environments {
				if e.Kind == "production" {
					envID = e.ID
					envKind = e.Kind
					break
				}
			}
			if envID == "" && len(projDet.Environments) > 0 {
				envID = projDet.Environments[0].ID
				envKind = projDet.Environments[0].Kind
			}
			providerName := "docker_local"
			targetURL := ""
			for _, t := range projDet.DeployTargets {
				if t.IsActive {
					providerName = t.Provider
					if u, ok := t.Config["target_url"].(string); ok {
						targetURL = u
					}
					break
				}
			}
			// 若为 docker_ssh 且环境变量存有主机信息，自动组装 user@host。
			if providerName == "docker_ssh" && targetURL == "" {
				var sshHost, sshUser string
				for _, ev := range projDet.EnvVars {
					switch ev.Key {
					case "DEPLOY_SSH_HOST":
						sshHost = strings.TrimSpace(ev.Value)
					case "DEPLOY_SSH_USER":
						sshUser = strings.TrimSpace(ev.Value)
					}
				}
				if sshHost != "" {
					if sshUser != "" {
						targetURL = sshUser + "@" + sshHost
					} else {
						targetURL = sshHost
					}
				}
			}

			versionTag := strings.TrimSpace(updated.ReleaseTag)
			if versionTag == "" {
				versionTag = fmt.Sprintf("v1.0.%d-r%d", updated.SeqNumber, max(1, updated.CurrentRound))
			}
			dep, derr := s.repo.TriggerDeployment(r.Context(), org.OrganizationID, updated.ProjectID, envID, versionTag, []string{updated.ID}, "")
			if derr != nil {
				return fmt.Errorf("创建发布记录失败: %w", derr)
			}
			j, jerr := s.repo.CreateJob(r.Context(), domain.Job{
				OrganizationID: org.OrganizationID,
				ProjectID:      updated.ProjectID,
				RequirementID:  updated.ID,
				Kind:           "deploy",
				Title:          fmt.Sprintf("部署发布 · #%d %s (%s)", updated.SeqNumber, updated.Title, versionTag),
				Payload: map[string]any{
					"deployment_id":  dep.ID,
					"requirement_id": updated.ID,
					"branch_name":    updated.BranchName,
					"provider":       providerName,
					"version_tag":    versionTag,
					"environment":    envKind,
					"target_url":     targetURL,
				},
			})
			if jerr != nil {
				_ = s.repo.UpdateDeploymentStatus(r.Context(), dep.ID, "failed", "", nil, 0)
				return fmt.Errorf("创建部署后台任务失败: %w", jerr)
			}
			jobID = j.ID
			_ = s.repo.BindDeploymentJob(r.Context(), dep.ID, j.ID)
		}
	}

	if jobID != "" && s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
	return nil
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	jobs, err := s.repo.ListJobs(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, jobs, reqID)
	return nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	sinceID, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	job, logs, err := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, r.PathValue("id"), sinceID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job, "logs": logs}, reqID)
	return nil
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	jobID := r.PathValue("id")
	job, _ := s.repo.GetJobByID(r.Context(), jobID)
	if err := s.repo.CancelJob(r.Context(), org.OrganizationID, jobID); err != nil {
		return err
	}
	if s.worker != nil {
		s.worker.CancelRunningJob(jobID)
		if job.OrganizationID == org.OrganizationID && job.RequirementID != "" {
			if sess, serr := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, "requirement", job.RequirementID); serr == nil {
				s.worker.Controls().Stop(sess.ID)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"canceled": true}, reqID)
	return nil
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListDeployments(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleTriggerDeployment(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		EnvironmentID  string   `json:"environment_id"`
		VersionTag     string   `json:"version_tag"`
		RequirementIDs []string `json:"requirement_ids"`
		RollbackOf     string   `json:"rollback_of"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.VersionTag == "" {
		body.VersionTag = "v1.9.0"
	}
	projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if perr != nil {
		return perr
	}
	// 严格校验跨表关联的 environment_id / rollback_of / requirement_ids 均归属当前组织与项目，防止跨租户引用注入。
	body.EnvironmentID = strings.TrimSpace(body.EnvironmentID)
	if body.EnvironmentID != "" && !projectHasEnvironment(projDet, body.EnvironmentID) {
		return apperr.Validation("指定的部署环境不存在或不属于当前项目", map[string]string{"environment_id": "无效环境"})
	}
	body.RollbackOf = strings.TrimSpace(body.RollbackOf)
	if body.RollbackOf != "" {
		foundPrev := false
		for _, prev := range projDet.Deployments {
			if prev.ID == body.RollbackOf {
				foundPrev = true
				break
			}
		}
		if !foundPrev {
			return apperr.Validation("指定的回滚目标部署记录不存在或不属于当前项目", map[string]string{"rollback_of": "无效部署记录"})
		}
	}
	if len(body.RequirementIDs) > 0 {
		validReqs := make(map[string]struct{}, len(projDet.Requirements))
		for _, reqItem := range projDet.Requirements {
			validReqs[reqItem.ID] = struct{}{}
		}
		for _, rid := range body.RequirementIDs {
			if _, exists := validReqs[strings.TrimSpace(rid)]; !exists {
				return apperr.Validation("包含不存在或不属于当前项目的需求 ID", map[string]string{"requirement_ids": "无效需求"})
			}
		}
	}
	profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	if !profile.SupportsHostedDeployment() {
		return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
	}
	dep, err := s.repo.TriggerDeployment(r.Context(), org.OrganizationID, r.PathValue("id"), body.EnvironmentID, body.VersionTag, body.RequirementIDs, body.RollbackOf)
	if err != nil {
		return err
	}
	auditAction := "deployment.trigger"
	auditSummary := "触发环境发布 " + dep.VersionTag
	if body.RollbackOf != "" {
		auditAction = "deployment.rollback"
		auditSummary = "触发一键回滚至历史版本 " + dep.VersionTag
	}
	s.recordAudit(r.Context(), org, auditAction, "deployment", dep.ID, auditSummary, map[string]any{"rollback_of": body.RollbackOf})
	if s.worker != nil {
		providerName := "docker_local"
		envKind := "production"
		targetURL := ""
		branchName := "main"
		if projDet.Project.DefaultBranch != "" {
			branchName = projDet.Project.DefaultBranch
		}
		for _, t := range projDet.DeployTargets {
			if t.IsActive {
				providerName = t.Provider
				if u, ok := t.Config["target_url"].(string); ok {
					targetURL = u
				}
				break
			}
		}
		if providerName == "docker_ssh" && targetURL == "" {
			var sshHost, sshUser string
			for _, ev := range projDet.EnvVars {
				switch ev.Key {
				case "DEPLOY_SSH_HOST":
					sshHost = ev.Value
				case "DEPLOY_SSH_USER":
					sshUser = ev.Value
				}
			}
			if sshHost != "" {
				if sshUser != "" {
					targetURL = sshUser + "@" + sshHost
				} else {
					targetURL = sshHost
				}
			}
		}
		for _, e := range projDet.Environments {
			if e.ID == dep.EnvironmentID {
				envKind = e.Kind
				break
			}
		}
		j, jerr := s.repo.CreateJob(r.Context(), domain.Job{
			OrganizationID: org.OrganizationID,
			ProjectID:      r.PathValue("id"),
			Kind:           "deploy",
			Title:          "部署发布 · " + dep.VersionTag,
			Payload: map[string]any{
				"deployment_id": dep.ID,
				"provider":      providerName,
				"version_tag":   dep.VersionTag,
				"environment":   envKind,
				"target_url":    targetURL,
				"branch_name":   branchName,
				"rollback_of":   body.RollbackOf,
			},
		})
		if jerr != nil {
			_ = s.repo.UpdateDeploymentStatus(r.Context(), dep.ID, "failed", "", nil, 0)
			return fmt.Errorf("创建部署后台任务失败: %w", jerr)
		}
		_ = s.repo.BindDeploymentJob(r.Context(), dep.ID, j.ID)
		s.worker.Enqueue(r.Context(), j.ID)
	}
	writeJSON(w, http.StatusCreated, dep, reqID)
	return nil
}
