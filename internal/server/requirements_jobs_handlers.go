// 需求生命周期、异步任务中心与部署发布触发接口处理器。
package server

import (
	"context"
	"errors"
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
	"pine/internal/timeutil"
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
	id := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, id)
	if err != nil {
		return err
	}
	// 当控制台支持独立跨源预览子域（如 <id>.preview.localhost 或配置的 PINE_PREVIEW_BASE_DOMAIN）时，
	// 直接为最新验收预览签发带短时 HMAC 令牌的跨源地址，使内嵌预览解除同源 CSP sandbox 对麦克风/摄像头/本地存储等能力的限制。
	if len(det.Reports) > 0 && strings.HasPrefix(det.Reports[0].PreviewURL, "/preview/") &&
		s.preview != nil && s.cipher != nil {
		if isolatedURL := s.buildIsolatedPreviewURL(r, org.OrganizationID, id, ""); isolatedURL != "" {
			if s.preview.HasRoute(r.Context(), id) || s.hydrateStaticPreview(r.Context(), r, id) {
				det.Reports[0].PreviewURL = isolatedURL
			}
		}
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
	// 验收通过会合并主分支并打版本标签，需要 requirement:accept 权限。
	if body.TargetStatus == domain.StatusAccepted && !s.authz.Can(org.Role, org.OrganizationID, authz.PermRequirementAccept) {
		return apperr.Forbidden("验收通过需要 requirement:accept 权限")
	}
	curDet, detErr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if detErr != nil {
		return detErr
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
	// 人工验收通过（reviewing -> accepted）：
	// 1. 先原子流转至 merging 锁定该需求，避免并发重复点击验收，且绝不在合入主分支成功前提前写入 accepted；
	// 2. 在共享按仓库串行锁保护下尝试快速合并与不可变打标；
	// 3. 若命中真实 Git 合并冲突，自动创建并入队异步 merge 任务，由隔离沙箱内的 AI 智能体解决冲突、复核构建并提交合入；
	// 4. 若遇非冲突类致命错误（如网络/鉴权失败），立即回退至 reviewing 并返回明确原因。
	if body.TargetStatus == domain.StatusAccepted {
		mergingReq, _, merr := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, r.PathValue("id"), domain.StatusMerging, body.Note)
		if merr != nil {
			return merr
		}
		releaseTag := domain.NextReleaseTag(timeutil.Now(), nil)
		mergedSHA := mergingReq.LatestCommitSHA
		type conflictSummaryItem struct {
			RepoName  string   `json:"repo_name"`
			MountPath string   `json:"mount_path"`
			Files     []string `json:"files,omitempty"`
		}
		var conflictItems []conflictSummaryItem
		var mergeFailures []string

		gc := s.gitClient()
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, mergingReq.ProjectID); perr != nil {
			mergeFailures = append(mergeFailures, "读取项目仓库配置失败: "+perr.Error())
		} else {
			releaseTag = domain.NextReleaseTag(timeutil.Now(), domain.CollectRequirementReleaseTags(projDet.Requirements))
			if projDet.Project.IsManaged() {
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
					mergeCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
					sha, err := gc.MergeAndTagWithOptions(mergeCtx, repoDir, defBranch, mergingReq.BranchName, releaseTag, "", gitops.MergeOptions{})
					cancel()
					if err != nil {
						if cerr, ok := errors.AsType[*gitops.MergeConflictError](err); ok {
							mp := projDet.Project.Slug
							if primary, ok := projDet.Project.PrimaryRepository(); ok && strings.TrimSpace(primary.MountPath) != "" {
								mp = primary.MountPath
							}
							conflictItems = append(conflictItems, conflictSummaryItem{
								RepoName:  projDet.Project.Slug,
								MountPath: mp,
								Files:     cerr.ConflictedFiles,
							})
						} else {
							mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", projDet.Project.Slug, err))
						}
					} else if sha != "" {
						mergedSHA = sha
					}
				}
			} else if len(projDet.Project.Repositories) > 0 {
				gitToken := s.resolveProjectGitToken(r.Context(), org.OrganizationID, mergingReq.ProjectID)
				defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
				if defBranch == "" {
					defBranch = "main"
				}
				multiRepo := len(projDet.Project.Repositories) > 1
				mergeCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
				for _, repoItem := range projDet.Project.Repositories {
					sha, err := gc.MergeAndTagWithOptions(mergeCtx, repoItem.RepoURL, defBranch, mergingReq.BranchName, releaseTag, gitToken, gitops.MergeOptions{
						SkipMissingFeatureBranch: multiRepo,
					})
					if err != nil {
						if cerr, ok := errors.AsType[*gitops.MergeConflictError](err); ok {
							mp := domain.NormalizeMountPath(repoItem.MountPath)
							if mp == "" {
								mp = domain.DeriveRepoMountPath(repoItem.RepoURL, repoItem.Name)
							}
							conflictItems = append(conflictItems, conflictSummaryItem{
								RepoName:  repoItem.Name,
								MountPath: mp,
								Files:     cerr.ConflictedFiles,
							})
							continue
						}
						mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", repoItem.Name, err))
						continue
					}
					if sha != "" && (repoItem.IsPrimary || mergedSHA == "") {
						mergedSHA = sha
					}
				}
				cancel()
			}
		}

		// 若命中代码合并冲突且无其他阻断性故障，自动入队 merge 任务交由 AI 智能体解决冲突并提交合入。
		if len(conflictItems) > 0 && len(mergeFailures) == 0 {
			acceptNote := strings.TrimSpace(body.Note)
			if acceptNote == "" {
				acceptNote = "验收通过"
			}
			mergeJob, jerr := s.repo.CreateJob(r.Context(), domain.Job{
				OrganizationID: org.OrganizationID,
				ProjectID:      mergingReq.ProjectID,
				RequirementID:  mergingReq.ID,
				Kind:           "merge",
				Title:          fmt.Sprintf("AI 解决合并冲突 · #%d %s (%s)", mergingReq.SeqNumber, mergingReq.Title, releaseTag),
				Payload: map[string]any{
					"release_tag":   releaseTag,
					"note":          acceptNote,
					"self_accepted": selfAccepted,
					"actor_user_id": org.UserID,
					"actor_email":   org.Email,
					"conflicts":     conflictItems,
				},
			})
			if jerr != nil {
				_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, mergingReq.ID, domain.StatusReviewing, "", "")
				return fmt.Errorf("创建 AI 冲突解决任务失败: %w", jerr)
			}
			if s.worker != nil {
				s.worker.Enqueue(r.Context(), mergeJob.ID)
			}
			s.recordAudit(r.Context(), org, "requirement.accept_merge_conflict", "requirement", mergingReq.ID,
				fmt.Sprintf("需求 #%d 验收合并存在代码冲突，已自动调度 AI 解决冲突并完成提交（标签 %s）", mergingReq.SeqNumber, releaseTag),
				map[string]any{"release_tag": releaseTag, "job_id": mergeJob.ID, "conflicts": conflictItems})
			writeJSON(w, http.StatusOK, map[string]any{
				"requirement":        mergingReq,
				"job_id":             mergeJob.ID,
				"conflict_resolving": true,
			}, reqID)
			return nil
		}

		if len(mergeFailures) > 0 {
			// 合并或打标失败时不得吞错：回退需求至待验收，避免出现“已验收但主分支未合并、无版本标签”的假成功。
			_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, mergingReq.ID, domain.StatusReviewing, "", "")
			s.recordAudit(r.Context(), org, "requirement.accept_release_failed", "requirement", mergingReq.ID,
				fmt.Sprintf("需求 #%d 验收后合并主分支或打版本标签 %s 失败，已退回待验收", mergingReq.SeqNumber, releaseTag),
				map[string]any{"release_tag": releaseTag, "errors": mergeFailures})
			return apperr.New(http.StatusBadGateway, "RELEASE_MERGE_FAILED", "验收后合并主分支或打版本标签失败，需求已退回待验收："+strings.Join(mergeFailures, "; "))
		}

		updated, _, aerr := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, mergingReq.ID, domain.StatusAccepted, body.Note)
		if aerr != nil {
			return fmt.Errorf("更新需求验收通过状态失败: %w", aerr)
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
		writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": ""}, reqID)
		return nil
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
	// 取消或停止进行中的分析/开发/测试/合并/部署任务时，一并通知运行中 AgentSession 停止、取消数据库与内存中的全部在途 Job。
	if body.TargetStatus == domain.StatusCancelled {
		if sess, serr := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, "requirement", updated.ID); serr == nil {
			if s.worker != nil {
				s.worker.Controls().Stop(sess.ID)
			}
			sess.Status = "stopped"
			sess.PendingInteraction = nil
			_, _ = s.repo.UpsertAgentSession(r.Context(), sess)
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
		EnvironmentID string `json:"environment_id"`
		VersionTag    string `json:"version_tag"`
		RollbackOf    string `json:"rollback_of"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if perr != nil {
		return perr
	}
	branchName := strings.TrimSpace(projDet.Project.DefaultBranch)
	if branchName == "" {
		branchName = "main"
	}
	taggedReqs := domain.AcceptedReleaseTagRequirements(projDet.Requirements)
	body.VersionTag = strings.TrimSpace(body.VersionTag)
	// 严格校验跨表关联的 environment_id / rollback_of 均归属当前组织与项目，防止跨租户引用注入。
	body.EnvironmentID = strings.TrimSpace(body.EnvironmentID)
	if body.EnvironmentID != "" && !projectHasEnvironment(projDet, body.EnvironmentID) {
		return apperr.Validation("指定的部署环境不存在或不属于当前项目", map[string]string{"environment_id": "无效环境"})
	}
	body.RollbackOf = strings.TrimSpace(body.RollbackOf)
	var rollbackTarget *domain.Deployment
	if body.RollbackOf != "" {
		for i := range projDet.Deployments {
			if projDet.Deployments[i].ID == body.RollbackOf {
				rollbackTarget = &projDet.Deployments[i]
				break
			}
		}
		if rollbackTarget == nil {
			return apperr.Validation("指定的回滚目标部署记录不存在或不属于当前项目", map[string]string{"rollback_of": "无效部署记录"})
		}
	}
	profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	if !profile.SupportsHostedDeployment() {
		return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
	}

	// 普通发布以验收创建的不可变版本标签为准（默认取最新标签），检出该标签对应的代码快照构建部署；
	// 当项目尚无验收标签（如首次导入已有代码仓库）时允许基于默认主分支发布。
	sourceRef := branchName
	var includedReqIDs []string
	if rollbackTarget != nil {
		if body.VersionTag == "" {
			body.VersionTag = rollbackTarget.VersionTag + "-rb"
		}
		includedReqIDs = append(includedReqIDs, rollbackTarget.RequirementIDs...)
	} else {
		if body.VersionTag == "" {
			if len(taggedReqs) > 0 {
				body.VersionTag = taggedReqs[0].ReleaseTag
			} else {
				body.VersionTag = branchName
			}
		}
		if selectedTagReq, ok := domain.FindRequirementByReleaseTag(projDet.Requirements, body.VersionTag); ok {
			sourceRef = strings.TrimSpace(selectedTagReq.ReleaseTag)
			for _, pendingReq := range projDet.PendingReleaseRequirements {
				if domain.IsRequirementAtOrBeforeTag(pendingReq, *selectedTagReq) {
					includedReqIDs = append(includedReqIDs, pendingReq.ID)
				}
			}
		} else if len(taggedReqs) > 0 && body.VersionTag != branchName {
			return apperr.Validation("指定的发布版本标签不存在，请从已验收版本标签中选择", map[string]string{"version_tag": "无效的版本标签"})
		} else {
			for _, pendingReq := range projDet.PendingReleaseRequirements {
				includedReqIDs = append(includedReqIDs, pendingReq.ID)
			}
		}
	}

	dep, err := s.repo.TriggerDeployment(r.Context(), org.OrganizationID, r.PathValue("id"), body.EnvironmentID, body.VersionTag, includedReqIDs, body.RollbackOf)
	if err != nil {
		return err
	}
	auditAction := "deployment.trigger"
	auditSummary := fmt.Sprintf("触发项目版本发布 %s（包含 %d 个已合入需求）", dep.VersionTag, len(includedReqIDs))
	if body.RollbackOf != "" {
		auditAction = "deployment.rollback"
		auditSummary = "触发一键回滚至历史版本 " + dep.VersionTag
	}
	s.recordAudit(r.Context(), org, auditAction, "deployment", dep.ID, auditSummary, map[string]any{
		"rollback_of":       body.RollbackOf,
		"source_ref":        sourceRef,
		"requirement_ids":   includedReqIDs,
		"requirement_count": len(includedReqIDs),
	})
	if s.worker != nil {
		providerName := "docker_local"
		envKind := "production"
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
				"source_ref":    sourceRef,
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
