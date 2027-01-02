// 多需求并发验收合并与 AI 自动解决 Git 冲突流水线（runMerge）。
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"pine/internal/agent"
	"pine/internal/domain"
	"pine/internal/engine/builtin"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/sandbox"
	"pine/internal/storage"
	"pine/internal/timeutil"
)

// maxMergeConflictRounds 限制单个合并任务中 AI 解决冲突与应对主分支并发推进的最大轮次，避免无限循环。
const maxMergeConflictRounds = 3

type mergeRepoTarget struct {
	Name                     string
	MountPath                string
	RepoURL                  string
	Token                    string
	Managed                  bool
	IsPrimary                bool
	SkipMissingFeatureBranch bool
}

type mergeTargetConflict struct {
	Target mergeRepoTarget
	Err    *gitops.MergeConflictError
}

func (w *Worker) runMerge(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		logFn("err", "读取项目详情失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}
	reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID)
	if err != nil {
		logFn("err", "读取需求详情失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	nextFreshReleaseTag := func(tagCtx context.Context) string {
		reqs := projDet.Requirements
		if latestProj, lerr := w.deps.Repo.GetProjectDetail(tagCtx, job.OrganizationID, job.ProjectID); lerr == nil {
			reqs = latestProj.Requirements
		}
		return domain.NextReleaseTag(timeutil.Now(), domain.CollectRequirementReleaseTags(reqs))
	}
	// 始终在真正执行合入打标时刻生成最新的日期时间戳标签，保证最后合并的功能标签号最大。
	releaseTag := nextFreshReleaseTag(ctx)
	acceptNote, _ := job.Payload["note"].(string)
	acceptNote = strings.TrimSpace(acceptNote)
	if acceptNote == "" {
		acceptNote = "验收通过"
	}
	selfAccepted, _ := job.Payload["self_accepted"].(bool)
	actorUserID, _ := job.Payload["actor_user_id"].(string)
	actorEmail, _ := job.Payload["actor_email"].(string)

	defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
	if defBranch == "" {
		defBranch = "main"
	}
	featureBranch := strings.TrimSpace(reqDet.Requirement.BranchName)
	sbxID := reqDet.Requirement.ActiveSandboxID

	appendAudit := func(auditCtx context.Context, action, summary string, meta map[string]any) {
		_, _ = w.deps.Repo.AppendAuditLog(auditCtx, domain.AuditLog{
			OrganizationID: job.OrganizationID,
			ActorUserID:    actorUserID,
			ActorEmail:     actorEmail,
			Action:         action,
			ResourceType:   "requirement",
			ResourceID:     job.RequirementID,
			Summary:        summary,
			Metadata:       meta,
		})
	}

	handleCanceled := func(runID string) {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cleanCancel()
		if runID != "" {
			_ = w.deps.Repo.FinishRun(cleanCtx, runID, "cancelled", "", "用户已停止合并任务", "", 0, 0, 0, 0, 0)
		}
		_ = w.deps.Repo.CloseStaleRuns(cleanCtx, job.OrganizationID, job.RequirementID, "merge", "用户已停止合并任务")
		_, _ = w.deps.Repo.AppendJobLog(cleanCtx, job.ID, "info", "合并与冲突解决任务已按用户请求停止")
		_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止合并任务")
		if cur, cerr := w.deps.Repo.GetRequirementDetail(cleanCtx, job.OrganizationID, job.RequirementID); cerr == nil && cur.Requirement.Status == domain.StatusMerging {
			_ = w.deps.Repo.UpdateRequirementRuntime(cleanCtx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, "", sbxID)
		}
	}

	failMerge := func(reason string) {
		if w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID) {
			handleCanceled("")
			return
		}
		logFn("err", "✗ "+reason)
		_ = w.deps.Repo.CloseStaleRuns(ctx, job.OrganizationID, job.RequirementID, "merge", reason)
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, "", sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, reason)
		appendAudit(ctx, "requirement.accept_release_failed",
			fmt.Sprintf("需求 #%d 验收合并或 AI 冲突解决失败（标签 %s），已退回待验收", reqDet.Requirement.SeqNumber, releaseTag),
			map[string]any{"release_tag": releaseTag, "error": reason})
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventAIWaiting,
				fmt.Sprintf("需求 #%d 合并冲突未能自动解决", reqDet.Requirement.SeqNumber),
				reason,
				"requirement", job.RequirementID)
		}
	}

	finalizeAccepted := func(mergedSHA string, resolvedByAI bool) {
		if mergedSHA == "" {
			mergedSHA = reqDet.Requirement.LatestCommitSHA
		}
		if _, uerr := w.deps.Repo.UpdateRequirementMeta(ctx, job.OrganizationID, job.RequirementID, map[string]any{
			"release_tag":       releaseTag,
			"merged_commit_sha": mergedSHA,
		}); uerr != nil {
			failMerge("保存发布标签信息失败: " + uerr.Error())
			return
		}
		if _, _, terr := w.deps.Repo.TransitionRequirement(ctx, job.OrganizationID, job.RequirementID, domain.StatusAccepted, acceptNote); terr != nil {
			// 若并发状态已变更则兜底写回 accepted，确保已合入主分支的结果不丢状态。
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusAccepted, mergedSHA, sbxID)
		} else if mergedSHA != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, "", mergedSHA, sbxID)
		}
		if derr := w.deps.Repo.RecordAcceptanceDecision(ctx, job.OrganizationID, job.RequirementID, "approved", acceptNote, time.Now()); derr != nil && w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "记录验收通过结论失败", "requirement_id", job.RequirementID, "error", derr)
		}
		summary := fmt.Sprintf("需求 #%d 验收通过，已合并主分支并打版本标签 %s", reqDet.Requirement.SeqNumber, releaseTag)
		if resolvedByAI {
			summary = fmt.Sprintf("需求 #%d 已由 AI 自动解决合并冲突并合入主分支（标签 %s）", reqDet.Requirement.SeqNumber, releaseTag)
		}
		appendAudit(ctx, "requirement.accept_release", summary, map[string]any{
			"release_tag":          releaseTag,
			"merged_commit_sha":    mergedSHA,
			"self_accepted":        selfAccepted,
			"conflict_resolved_ai": resolvedByAI,
		})
		logFn("ok", fmt.Sprintf("✓ 已合并分支 %s 至 %s 并创建版本标签 %s（提交 %s）", featureBranch, defBranch, releaseTag, mergedSHA))
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventSystem,
				fmt.Sprintf("需求 #%d 已自动解决冲突并完成合入", reqDet.Requirement.SeqNumber),
				summary,
				"requirement", job.RequirementID)
		}
	}

	if w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID) {
		handleCanceled("")
		return
	}

	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	targets, terr := resolveMergeTargets(projDet.Project, gitToken)
	if terr != nil {
		failMerge("解析项目合并仓库目标失败: " + terr.Error())
		return
	}
	if len(targets) == 0 {
		finalizeAccepted(reqDet.Requirement.LatestCommitSHA, false)
		return
	}

	// 1. 先执行一次快速合并尝试：若此时已无冲突（例如任务重试），0 Token 直接合入打标。
	logFn("info", fmt.Sprintf("正在检查需求分支 %s 与主分支 %s 的合入状态...", featureBranch, defBranch))
	mergedSHA, initialConflicts, fatalErrs := w.tryMergeReleaseTargets(ctx, targets, defBranch, featureBranch, releaseTag)
	if len(fatalErrs) > 0 {
		failMerge("验收后合并主分支或打版本标签失败，需求已退回待验收：" + strings.Join(fatalErrs, "; "))
		return
	}
	if len(initialConflicts) == 0 {
		finalizeAccepted(mergedSHA, false)
		return
	}

	// 2. 检测到真实 Git 合并冲突：准备系统 AI 引擎与隔离沙箱，启动 AI 冲突解决闭环。
	var conflictSummaryParts []string
	for _, mc := range initialConflicts {
		if len(mc.Err.ConflictedFiles) > 0 {
			conflictSummaryParts = append(conflictSummaryParts, fmt.Sprintf("%s(%s)", mc.Target.Name, strings.Join(mc.Err.ConflictedFiles, ", ")))
		} else {
			conflictSummaryParts = append(conflictSummaryParts, mc.Target.Name)
		}
	}
	logFn("cmd", "检测到与主分支存在代码合并冲突："+strings.Join(conflictSummaryParts, "；")+"，正在启动 AI 自动解决冲突并提交...")

	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "enhanced")
	if !engineCfg.IsReady(llmReq) {
		if engineCfg.IsExternal() {
			failMerge(fmt.Sprintf("合并存在代码冲突，但当前系统 AI 引擎（%s）尚未配置有效凭据，无法自动解决冲突", engineCfg.DisplayLabel()))
			return
		}
		failMerge("合并存在代码冲突，但尚未配置可用的 AI 模型渠道，无法自动解决冲突。请先在设置中配置模型渠道后重试。")
		return
	}

	driverName := w.resolveSandboxDriver(ctx, job.OrganizationID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, err = w.deps.Sandbox.Driver("")
	}
	if err != nil {
		failMerge("无法获取隔离沙箱驱动，无法执行 AI 冲突解决: " + err.Error())
		return
	}

	envMap, _ := w.resolveProjectRuntimeEnv(ctx, job.OrganizationID, job.ProjectID, projDet.EnvVars)
	inst, _, err := w.ensureRequirementSandbox(ctx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
		failMerge("创建或复用冲突解决沙箱失败: " + err.Error())
		return
	}
	sbxID = inst.ID
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
	w.sbxOrg[inst.ID] = job.OrganizationID
	w.sbxRequirement[inst.ID] = job.RequirementID
	w.sbxLastUsed[inst.ID] = time.Now()
	w.sbxDriver[inst.ID] = inst.Driver
	w.mu.Unlock()
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusMerging, "", inst.ID)

	if !w.syncWorkspaceRepositories(ctx, sbx, inst, projDet.Project, featureBranch, gitToken, logFn) {
		failMerge("同步项目仓库到冲突解决沙箱失败，请检查仓库地址、访问令牌与沙箱网络后重试")
		return
	}

	sess, _ := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "requirement", job.RequirementID, "coding", inst.ID, job.ID)
	runCtx, unregisterCtrl := w.controls.Register(ctx, sess.ID)
	defer unregisterCtrl()
	runCtx = llm.WithUsageScope(runCtx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "merge",
	})

	runProviderLabel := llmReq.ProviderType
	runModelLabel := llmReq.Model
	if engineCfg.IsExternal() {
		runProviderLabel = engineCfg.EffectiveType()
		runModelLabel = engineCfg.Model
		if runModelLabel == "" {
			runModelLabel = engineCfg.EffectiveType()
		}
	}

	var readOnlyLLM *llm.ChatRequest
	if stdLLM := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "standard"); stdLLM.ProviderType != "" && stdLLM.ProviderType != "mock" {
		readOnlyLLM = &stdLLM
	}
	memIndex := builtin.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "develop")

	var lastFeedback string
	var activeConflicts = initialConflicts

	for round := 1; round <= maxMergeConflictRounds; round++ {
		if w.isRunCanceled(runCtx, job.OrganizationID, job.RequirementID, job.ID) {
			handleCanceled("")
			return
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", min(85, 20+round*20), "")
		logFn("info", fmt.Sprintf("正在沙箱中拉取最新主分支 %s 并准备第 %d/%d 轮冲突融合...", defBranch, round, maxMergeConflictRounds))

		// 在沙箱中对存在冲突的仓库拉取最新主分支并触发合并，暴露完整冲突标记给智能体。
		conflictTargets := make([]mergeRepoTarget, 0, len(activeConflicts))
		for _, mc := range activeConflicts {
			conflictTargets = append(conflictTargets, mc.Target)
		}
		var agentConflicts []agent.RepoConflictContext
		var mergedTargets []mergeRepoTarget

		for _, target := range conflictTargets {
			cleanMerged, conflictCtx, prepErr := w.prepareSandboxMerge(runCtx, sbx, inst.ID, target, defBranch, featureBranch)
			if prepErr != nil {
				failMerge(fmt.Sprintf("沙箱内拉取最新主分支并准备合并 [%s] 失败: %v", target.Name, prepErr))
				return
			}
			mergedTargets = append(mergedTargets, target)
			if cleanMerged {
				logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 在沙箱中已无冲突完成与 %s 的合并", target.MountPath, defBranch))
				continue
			}
			if conflictCtx != nil {
				agentConflicts = append(agentConflicts, *conflictCtx)
				logFn("cmd", fmt.Sprintf("仓库 [%s/] 检测到 %d 个冲突文件：%s",
					target.MountPath, len(conflictCtx.ConflictedFiles), strings.Join(conflictCtx.ConflictedFiles, ", ")))
			}
		}

		// 若存在需要 AI 解决的冲突文件，则启动 MergeConflictAgent 融合双侧改动并校验提交。
		if len(agentConflicts) > 0 {
			runRec, _ := w.deps.Repo.CreateRun(ctx, domain.RequirementRun{
				OrganizationID: job.OrganizationID,
				RequirementID:  job.RequirementID,
				SandboxID:      inst.ID,
				RoundNo:        max(1, reqDet.Requirement.CurrentRound),
				Phase:          "merge",
				Instruction:    fmt.Sprintf("解决与主分支 %s 的合并冲突（第 %d 轮）", defBranch, round),
				CurrentAction:  "AI 解决合并冲突并验证提交中",
				AgentMode:      engineCfg.EffectiveType(),
				LLMProvider:    runProviderLabel,
				LLMModel:       runModelLabel,
				Status:         "running",
			})

			baseSessIn := sess.TotalInputTokens
			baseSessOut := sess.TotalOutputTokens
			var sessMu sync.Mutex

			resolver := agent.NewMergeConflictAgent(w.deps.Gateway)
			mres, merr := resolver.Execute(runCtx, sbx, agent.MergeConflictRequest{
				SandboxID:            inst.ID,
				Engine:               engineCfg,
				ProjectName:          projDet.Project.Name,
				ProjectType:          projDet.Project.ProjectType,
				TechStack:            projDet.Project.TechStack,
				InstallCmd:           projDet.Project.InstallCmd,
				BuildCmd:             projDet.Project.BuildCmd,
				TestCmd:              projDet.Project.TestCmd,
				CodingGuidelines:     projDet.Project.CodingGuidelines,
				DefaultBranch:        defBranch,
				FeatureBranch:        featureBranch,
				RequirementSeq:       reqDet.Requirement.SeqNumber,
				RequirementTitle:     reqDet.Requirement.Title,
				RequirementDesc:      reqDet.Requirement.Description,
				ClarifiedPRD:         reqDet.Requirement.ClarifiedPRD,
				AcceptanceCriteria:   reqDet.Requirement.AcceptanceCriteria,
				Conflicts:            agentConflicts,
				ExtraFeedback:        lastFeedback,
				SandboxDriver:        inst.Driver,
				Timeout:              w.orgTaskTimeout(ctx, job.OrganizationID),
				PromptCacheKey:       "pine:merge:" + sess.ID,
				OrganizationID:       job.OrganizationID,
				ProjectID:            job.ProjectID,
				RequirementID:        job.RequirementID,
				MemoryIndex:          memIndex,
				MemoryStore:          w.deps.Repo,
				LLMRequest:           llmReq,
				ReadOnlyLLMRequest:   readOnlyLLM,
				CompactionLLMRequest: readOnlyLLM,
				SteerProvider: func() []string {
					return w.controls.DrainSteers(sess.ID)
				},
				OnTodosUpdate: func(todos []domain.AgentTodo) {
					sessMu.Lock()
					sess.Todos = todos
					snap := sess
					sessMu.Unlock()
					_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)
				},
				OnTurnComplete: func(_ int, _ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
					sessMu.Lock()
					if raw, jerr := json.Marshal(msgs); jerr == nil {
						sess.MessagesJSON = raw
					}
					sess.TotalInputTokens = baseSessIn + totalIn
					sess.TotalOutputTokens = baseSessOut + totalOut
					sess.LastInputTokens = lastIn
					snap := sess
					sessMu.Unlock()
					_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)
				},
				OnEvent: func(ev agent.Event) {
					_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(sess.ID, ev))
				},
			})

			canceledByUser := (mres != nil && mres.StopReason == "canceled") || w.isRunCanceled(runCtx, job.OrganizationID, job.RequirementID, job.ID)
			if canceledByUser {
				sess.Status = "stopped"
				sess.PendingInteraction = nil
				_, _ = w.deps.Repo.UpsertAgentSession(context.WithoutCancel(ctx), sess)
				handleCanceled(runRec.ID)
				return
			}
			if merr != nil {
				sess.Status = "failed"
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
				var tCalls, adds, dels int
				var tIn, tOut int64
				if mres != nil {
					tCalls, adds, dels = mres.ToolCalls, mres.Additions, mres.Deletions
					tIn, tOut = mres.TokenInput, mres.TokenOutput
				}
				_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", merr.Error(), "", tCalls, adds, dels, tIn, tOut)
				failMerge("AI 解决合并冲突失败: " + merr.Error())
				return
			}

			sessMu.Lock()
			sess.Status = "completed"
			sess.PendingInteraction = nil
			if mres != nil {
				sess.TotalInputTokens = baseSessIn + mres.TokenInput
				sess.TotalOutputTokens = baseSessOut + mres.TokenOutput
				sess.LastInputTokens = mres.LastInputTokens
				if mres.Summary != "" {
					sess.SummaryMarkdown = mres.Summary
				}
			}
			snap := sess
			sessMu.Unlock()
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)

			// 客观校验：确认无未合并条目、无残留冲突标记、已完成合并提交且 origin/<defBranch> 已成为 HEAD 祖先。
			verifyErrs := make([]string, 0)
			conflictByMount := make(map[string][]string, len(agentConflicts))
			for _, ac := range agentConflicts {
				conflictByMount[ac.MountPath] = ac.ConflictedFiles
			}
			for _, target := range conflictTargets {
				if vErr := w.verifyAndFinalizeSandboxMerge(runCtx, sbx, inst.ID, target, defBranch, featureBranch, conflictByMount[target.MountPath]); vErr != nil {
					verifyErrs = append(verifyErrs, fmt.Sprintf("[%s] %v", target.Name, vErr))
				}
			}
			if len(verifyErrs) > 0 {
				lastFeedback = strings.Join(verifyErrs, "\n")
				logFn("err", fmt.Sprintf("第 %d 轮冲突解决客观校验未通过：%s", round, lastFeedback))
				_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", lastFeedback, "", mres.ToolCalls, mres.Additions, mres.Deletions, mres.TokenInput, mres.TokenOutput)
				continue
			}

			// 冲突融合后执行自动化门禁校验，确保合入主分支的代码可构建、测试不退化。
			if w.deps.Gate != nil {
				logFn("info", "冲突已解决，正在执行自动化构建与测试门禁复核...")
				gateRep, gerr := w.deps.Gate.Run(runCtx, sbx, buildGateSpec(inst.ID, inst.WorkDir, projDet, reqDet, nil), logFn)
				if gerr != nil {
					lastFeedback = "合并后门禁执行异常: " + gerr.Error()
					logFn("err", lastFeedback)
					_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", lastFeedback, "", mres.ToolCalls, mres.Additions, mres.Deletions, mres.TokenInput, mres.TokenOutput)
					continue
				}
				if gateRep != nil && !gateRep.Passed && !gateRep.Unverified {
					lastFeedback = "合并冲突解决后构建或测试未通过，请修复后重新提交：\n" + gateRep.ErrorOutput
					logFn("err", "✗ "+lastFeedback)
					_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", lastFeedback, "", mres.ToolCalls, mres.Additions, mres.Deletions, mres.TokenInput, mres.TokenOutput)
					continue
				}
				logFn("ok", "✓ 合并后构建与自动化测试校验通过")
			}

			_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", mres.Summary, "", "", mres.ToolCalls, mres.Additions, mres.Deletions, mres.TokenInput, mres.TokenOutput)
		}

		// 将沙箱中已完成冲突融合提交的需求分支推送回托管仓库或远端仓库。
		for _, target := range mergedTargets {
			pushedSHA, pushErr := w.pushResolvedBranchFromSandbox(runCtx, sbx, inst.ID, target, featureBranch, logFn)
			if pushErr != nil {
				failMerge(fmt.Sprintf("推送已解决冲突的分支 %s（%s）失败: %v", featureBranch, target.Name, pushErr))
				return
			}
			if pushedSHA != "" && target.IsPrimary {
				reqDet.Requirement.LatestCommitSHA = pushedSHA
			}
		}

		// 在按仓库串行锁保护下将更新后的需求分支合入主分支并打最新日期版本标签，保证后合入的功能标签号最大。
		releaseTag = nextFreshReleaseTag(runCtx)
		mergedSHA, nextConflicts, nextFatal := w.tryMergeReleaseTargets(runCtx, targets, defBranch, featureBranch, releaseTag)
		if len(nextFatal) > 0 {
			failMerge("推送已解决冲突分支后合入主分支或打标签失败：" + strings.Join(nextFatal, "; "))
			return
		}
		if len(nextConflicts) == 0 {
			finalizeAccepted(mergedSHA, true)
			return
		}

		// 冲突解决期间若有其他并发需求又合入了主分支导致新一轮冲突，携带新冲突进入下一轮继续解决。
		activeConflicts = nextConflicts
		lastFeedback = "冲突解决期间主分支有新的并发需求合入，产生新一轮代码冲突，请结合最新主分支再次融合并提交。"
		logFn("info", lastFeedback)
	}

	if strings.TrimSpace(lastFeedback) == "" {
		lastFeedback = "多次尝试后仍存在未解决的代码合并冲突"
	}
	failMerge(fmt.Sprintf("AI 连续 %d 轮未能完成合并冲突解决，需求已退回待验收：%s", maxMergeConflictRounds, lastFeedback))
}

func resolveMergeTargets(proj domain.Project, gitToken string) ([]mergeRepoTarget, error) {
	if proj.IsManaged() {
		repoDir, err := storage.ResolveManagedRepoDir(proj.OrganizationID, proj.Slug)
		if err != nil {
			return nil, err
		}
		return []mergeRepoTarget{{
			Name:      proj.Slug,
			MountPath: managedRepoMountPath(proj),
			RepoURL:   repoDir,
			Managed:   true,
			IsPrimary: true,
		}}, nil
	}
	out := make([]mergeRepoTarget, 0, len(proj.Repositories))
	multi := len(proj.Repositories) > 1
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		out = append(out, mergeRepoTarget{
			Name:                     repo.Name,
			MountPath:                mp,
			RepoURL:                  repo.RepoURL,
			Token:                    gitToken,
			Managed:                  false,
			IsPrimary:                repo.IsPrimary,
			SkipMissingFeatureBranch: multi,
		})
	}
	return out, nil
}

func (w *Worker) tryMergeReleaseTargets(
	ctx context.Context,
	targets []mergeRepoTarget,
	defaultBranch, featureBranch, releaseTag string,
) (string, []mergeTargetConflict, []string) {
	gc := w.deps.Git
	if gc == nil {
		gc = gitops.NewClient()
	}
	var mergedSHA string
	var conflicts []mergeTargetConflict
	var fatals []string

	for _, t := range targets {
		mergeCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		sha, err := gc.MergeAndTagWithOptions(mergeCtx, t.RepoURL, defaultBranch, featureBranch, releaseTag, t.Token, gitops.MergeOptions{
			SkipMissingFeatureBranch: t.SkipMissingFeatureBranch,
		})
		cancel()
		if err != nil {
			if conflictErr, ok := errors.AsType[*gitops.MergeConflictError](err); ok {
				conflicts = append(conflicts, mergeTargetConflict{Target: t, Err: conflictErr})
				continue
			}
			fatals = append(fatals, fmt.Sprintf("%s: %v", t.Name, err))
			continue
		}
		if sha != "" && (t.IsPrimary || mergedSHA == "") {
			mergedSHA = sha
		}
	}
	return mergedSHA, conflicts, fatals
}

// prepareSandboxMerge 将最新默认主分支同步到隔离沙箱并在需求分支上发起合并；
// 若无冲突直接提交并返回 cleanMerged=true；若存在冲突则保留冲突工作区并返回结构化冲突上下文供智能体处理。
func (w *Worker) prepareSandboxMerge(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID string,
	target mergeRepoTarget,
	defaultBranch, featureBranch string,
) (cleanMerged bool, conflictCtx *agent.RepoConflictContext, err error) {
	mp := target.MountPath
	if target.Managed {
		tmpDir, terr := os.MkdirTemp("", "pine-merge-sync-*")
		if terr != nil {
			return false, nil, fmt.Errorf("创建临时同步目录失败: %w", terr)
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		bundlePath := filepath.Join(tmpDir, "sync.bundle")

		packFn := func() error {
			refs := []string{"refs/heads/" + defaultBranch}
			if _, ferr := exec.CommandContext(ctx, "git", "-c", "safe.directory=*", "-C", target.RepoURL, "rev-parse", "--verify", "refs/heads/"+featureBranch).Output(); ferr == nil {
				refs = append(refs, "refs/heads/"+featureBranch)
			}
			args := append([]string{"-c", "safe.directory=*", "-C", target.RepoURL, "bundle", "create", bundlePath}, refs...)
			if out, berr := exec.CommandContext(ctx, "git", args...).CombinedOutput(); berr != nil {
				return fmt.Errorf("打包最新托管分支失败: %s", strings.TrimSpace(string(out)))
			}
			return nil
		}
		if w.deps.Git != nil {
			err = w.deps.Git.WithRepoLock(target.RepoURL, packFn)
		} else {
			err = packFn()
		}
		if err != nil {
			return false, nil, err
		}
		rawBundle, rerr := os.ReadFile(bundlePath)
		if rerr != nil {
			return false, nil, fmt.Errorf("读取托管同步包失败: %w", rerr)
		}
		const bundleRel = ".pine-merge-sync.bundle"
		if werr := sbx.WriteFile(ctx, sandboxID, bundleRel, rawBundle); werr != nil {
			return false, nil, fmt.Errorf("向沙箱写入主分支同步包失败: %w", werr)
		}
		defer func() {
			_, _ = sbx.Exec(context.WithoutCancel(ctx), sandboxID, sandbox.ExecCmd{
				Command: "rm -f /workspace/" + bundleRel,
				Timeout: 5 * time.Second,
			}, nil)
		}()

		syncCmd := fmt.Sprintf(`set -e
cd %s
git merge --abort >/dev/null 2>&1 || true
git config user.name "AI Agent"
git config user.email "ai-agent@pine.local"
git checkout %s >/dev/null 2>&1 || git checkout -B %s >/dev/null 2>&1
git fetch /workspace/%s %s:%s >/dev/null 2>&1
rm -f /workspace/%s`,
			shellQuote(mp),
			shellQuote(featureBranch), shellQuote(featureBranch),
			bundleRel,
			shellQuote("refs/heads/"+defaultBranch),
			shellQuote("refs/remotes/origin/"+defaultBranch),
			bundleRel,
		)
		res, serr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: syncCmd, Timeout: 45 * time.Second}, nil)
		if serr != nil || res == nil || res.ExitCode != 0 {
			return false, nil, fmt.Errorf("沙箱同步最新主分支 %s 失败: %s", defaultBranch, sandboxExecErrDetail(serr, res, ""))
		}
	} else {
		authURL := injectGitTokenIntoURL(target.RepoURL, target.Token)
		syncCmd := fmt.Sprintf(`set -e
cd %s
git merge --abort >/dev/null 2>&1 || true
git config user.name "AI Agent"
git config user.email "ai-agent@pine.local"
git checkout %s >/dev/null 2>&1 || git checkout -B %s >/dev/null 2>&1
git fetch %s %s:%s >/dev/null 2>&1`,
			shellQuote(mp),
			shellQuote(featureBranch), shellQuote(featureBranch),
			shellQuote(authURL),
			shellQuote("refs/heads/"+defaultBranch),
			shellQuote("refs/remotes/origin/"+defaultBranch),
		)
		res, serr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: syncCmd, Timeout: 60 * time.Second}, nil)
		if serr != nil || res == nil || res.ExitCode != 0 {
			return false, nil, fmt.Errorf("沙箱拉取远端主分支 %s 失败: %s", defaultBranch, sandboxExecErrDetail(serr, res, target.Token))
		}
	}

	// 若沙箱中工作区有残留未提交变更，先暂存提交到需求分支避免阻塞 git merge。
	preCommitCmd := fmt.Sprintf(`set -e
cd %s
git add -A
if ! git diff --cached --quiet; then
  git commit -m "chore: 合并前保存工作区改动" >/dev/null 2>&1
fi`, shellQuote(mp))
	if res, perr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: preCommitCmd, Timeout: 20 * time.Second}, nil); perr != nil || res == nil || res.ExitCode != 0 {
		return false, nil, fmt.Errorf("保存合并前工作区改动失败: %s", sandboxExecErrDetail(perr, res, target.Token))
	}

	mergeCmd := fmt.Sprintf(`cd %s
git merge --no-ff --no-edit %s`, shellQuote(mp), shellQuote("refs/remotes/origin/"+defaultBranch))
	mres, merr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: mergeCmd, Timeout: 30 * time.Second}, nil)
	if merr == nil && mres != nil && mres.ExitCode == 0 {
		return true, nil, nil
	}

	// 检查是否存在未合并冲突文件。
	unmergedRes, _ := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("cd %s && git diff --name-only --diff-filter=U", shellQuote(mp)),
		Timeout: 10 * time.Second,
	}, nil)
	var conflictFiles []string
	if unmergedRes != nil {
		for line := range strings.SplitSeq(strings.TrimSpace(unmergedRes.Stdout), "\n") {
			if f := strings.TrimSpace(line); f != "" {
				conflictFiles = append(conflictFiles, f)
			}
		}
	}
	if len(conflictFiles) == 0 {
		return false, nil, fmt.Errorf("沙箱执行合并失败且未发现冲突文件: %s", sandboxExecErrDetail(merr, mres, target.Token))
	}
	statusRes, _ := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("cd %s && git status --short", shellQuote(mp)),
		Timeout: 10 * time.Second,
	}, nil)
	gitStatus := ""
	if statusRes != nil {
		gitStatus = strings.TrimSpace(statusRes.Stdout)
	}
	excerpts := extractSandboxConflictExcerpts(ctx, sbx, sandboxID, mp, conflictFiles)
	return false, &agent.RepoConflictContext{
		RepoName:         target.Name,
		MountPath:        mp,
		ConflictedFiles:  conflictFiles,
		GitStatus:        gitStatus,
		ConflictExcerpts: excerpts,
	}, nil
}

// extractSandboxConflictExcerpts 用纯 Go 确定性扫描各冲突文件的 Git 冲突标记区间，
// 预提取精确行号与前后文片段供 MergeConflictAgent 首轮直接定位修改，减少多轮 shell 侦查。
func extractSandboxConflictExcerpts(ctx context.Context, sbx sandbox.Provider, sandboxID, mountPath string, conflictFiles []string) string {
	const (
		maxFiles          = 12
		maxFileBytes      = 192 * 1024
		maxTotalRunes     = 12_000
		contextRadius     = 3
		maxHunkLines      = 60
		maxHunksPerFile   = 6
	)
	var sb strings.Builder
	usedRunes := 0
	for idx, f := range conflictFiles {
		if idx >= maxFiles || usedRunes >= maxTotalRunes {
			fmt.Fprintf(&sb, "... 其余 %d 个冲突文件已省略，可按需读取。\n", len(conflictFiles)-idx)
			break
		}
		rel := strings.TrimPrefix(strings.ReplaceAll(filepath.Join(mountPath, f), "\\", "/"), "./")
		if isGeneratedOrLockFile(f, "", 0) {
			line := fmt.Sprintf("  - `%s`：锁文件或构建生成物，建议按项目构建/依赖命令重建或按需检视。\n", rel)
			sb.WriteString(line)
			usedRunes += len([]rune(line))
			continue
		}
		raw, err := sbx.ReadFile(ctx, sandboxID, rel)
		if err != nil {
			continue
		}
		if len(raw) > maxFileBytes {
			line := fmt.Sprintf("  - `%s`：文件较大（%d 字节），已跳过全文预提取，请用 read_file/rg 精准定位冲突行。\n", rel, len(raw))
			sb.WriteString(line)
			usedRunes += len([]rune(line))
			continue
		}
		lines := strings.Split(string(raw), "\n")
		type hunkRange struct{ start, end int }
		var hunks []hunkRange
		inHunk := false
		curStart := 0
		for i, l := range lines {
			if strings.HasPrefix(l, "<<<<<<<") {
				inHunk = true
				curStart = i
			} else if inHunk && strings.HasPrefix(l, ">>>>>>>") {
				hunks = append(hunks, hunkRange{start: curStart, end: i})
				inHunk = false
				if len(hunks) >= maxHunksPerFile {
					break
				}
			}
		}
		if len(hunks) == 0 {
			continue
		}
		var fileSB strings.Builder
		fmt.Fprintf(&fileSB, "  #### `%s`（共 %d 行，提取 %d 处冲突块）\n", rel, len(lines), len(hunks))
		for _, hk := range hunks {
			from := max(0, hk.start-contextRadius)
			to := min(len(lines)-1, hk.end+contextRadius)
			fmt.Fprintf(&fileSB, "  ```text\n")
			printed := 0
			for i := from; i <= to; i++ {
				if printed >= maxHunkLines {
					fmt.Fprintf(&fileSB, "  ...（该冲突块后续 %d 行已省略，请 read_file L%d-L%d 查看）\n", to-i+1, i+1, to+1)
					break
				}
				fmt.Fprintf(&fileSB, "  %d: %s\n", i+1, strings.TrimRight(lines[i], "\r"))
				printed++
			}
			fileSB.WriteString("  ```\n")
		}
		chunk := fileSB.String()
		chunkRunes := len([]rune(chunk))
		if usedRunes+chunkRunes > maxTotalRunes {
			fmt.Fprintf(&sb, "  - `%s`：冲突上下文超出预提取预算，请用 read_file 定位（首个冲突始于 L%d）。\n", rel, hunks[0].start+1)
			break
		}
		sb.WriteString(chunk)
		usedRunes += chunkRunes
	}
	return strings.TrimSpace(sb.String())
}

// verifyAndFinalizeSandboxMerge 客观校验智能体是否彻底解决了全部合并冲突并完成合并提交。
func (w *Worker) verifyAndFinalizeSandboxMerge(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID string,
	target mergeRepoTarget,
	defaultBranch, featureBranch string,
	conflictedFiles []string,
) error {
	mp := target.MountPath
	// 1. 校验索引中不存在任何未解决的冲突条目。
	unmergedRes, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("cd %s && git diff --name-only --diff-filter=U", shellQuote(mp)),
		Timeout: 10 * time.Second,
	}, nil)
	if err != nil || unmergedRes == nil || unmergedRes.ExitCode != 0 {
		return fmt.Errorf("检查未合并文件失败: %s", sandboxExecErrDetail(err, unmergedRes, ""))
	}
	if remain := strings.TrimSpace(unmergedRes.Stdout); remain != "" {
		return fmt.Errorf("仍存在未解决的合并冲突文件：%s", strings.ReplaceAll(remain, "\n", ", "))
	}

	// 2. 校验曾经冲突的文件中不存在残留 Git 冲突标记。
	if len(conflictedFiles) > 0 {
		quotedFiles := make([]string, 0, len(conflictedFiles))
		for _, f := range conflictedFiles {
			quotedFiles = append(quotedFiles, shellQuote(f))
		}
		markerCmd := fmt.Sprintf(`cd %s
for f in %s; do
  if [ -f "$f" ] && grep -nE '^(<<<<<<< |>>>>>>> |\|\|\|\|\|\|\| )' "$f" >/dev/null 2>&1; then
    echo "$f"
  fi
done`, shellQuote(mp), strings.Join(quotedFiles, " "))
		mres, _ := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: markerCmd, Timeout: 15 * time.Second}, nil)
		if mres != nil && strings.TrimSpace(mres.Stdout) != "" {
			return fmt.Errorf("以下文件仍残留 Git 冲突标记（<<<<<<< / >>>>>>>）：%s", strings.ReplaceAll(strings.TrimSpace(mres.Stdout), "\n", ", "))
		}
	}

	// 3. 若智能体解决了文件但尚未执行最后一步 git commit，则自动完成合并提交。
	finalizeCmd := fmt.Sprintf(`set -e
cd %s
git config user.name "AI Agent"
git config user.email "ai-agent@pine.local"
if [ -f .git/MERGE_HEAD ]; then
  git add -A
  git commit --no-edit >/dev/null 2>&1 || git commit -m %s >/dev/null 2>&1
elif [ -n "$(git status --porcelain)" ]; then
  git add -A
  git commit -m %s >/dev/null 2>&1
fi`,
		shellQuote(mp),
		shellQuote(fmt.Sprintf("merge: 解决 %s 与 %s 的合并冲突", featureBranch, defaultBranch)),
		shellQuote(fmt.Sprintf("fix: 完成 %s 合并冲突修复", featureBranch)),
	)
	if fres, ferr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: finalizeCmd, Timeout: 20 * time.Second}, nil); ferr != nil || fres == nil || fres.ExitCode != 0 {
		return fmt.Errorf("完成合并提交失败: %s", sandboxExecErrDetail(ferr, fres, ""))
	}

	// 4. 校验 origin/<defaultBranch> 确实已成为当前 HEAD 的祖先（防止 git merge --abort 伪完成）。
	ancCmd := fmt.Sprintf("cd %s && git merge-base --is-ancestor %s HEAD",
		shellQuote(mp), shellQuote("refs/remotes/origin/"+defaultBranch))
	ancRes, ancErr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: ancCmd, Timeout: 10 * time.Second}, nil)
	if ancErr != nil || ancRes == nil || ancRes.ExitCode != 0 {
		return fmt.Errorf("当前分支 HEAD 未包含最新主分支 %s 的提交历史（请勿中止合并，需完成真实合并提交）", defaultBranch)
	}
	return nil
}

// pushResolvedBranchFromSandbox 将沙箱中已解决冲突并提交的需求分支回推到托管仓库或远端仓库。
func (w *Worker) pushResolvedBranchFromSandbox(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID string,
	target mergeRepoTarget,
	featureBranch string,
	logFn func(kind, text string),
) (string, error) {
	if target.Managed {
		sha := commitAndPushLocalManagedRepoFromDocker(
			ctx, w.deps.Git, sbx, sandboxID, target.MountPath, target.RepoURL, featureBranch,
			"merge: 解决合并冲突", logFn,
		)
		if sha == "" {
			return "", fmt.Errorf("打包并回推托管分支 %s 失败", featureBranch)
		}
		return sha, nil
	}

	authURL := injectGitTokenIntoURL(target.RepoURL, target.Token)
	pushCmd := fmt.Sprintf(`set -e
cd %s
sha=$(git rev-parse --short HEAD)
git push %s HEAD:%s 2>&1
echo "PINE_SHA=$sha"`,
		shellQuote(target.MountPath),
		shellQuote(authURL),
		shellQuote("refs/heads/"+featureBranch),
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: pushCmd, Timeout: 45 * time.Second}, nil)
	if err != nil || res == nil || res.ExitCode != 0 {
		return "", fmt.Errorf("推送需求分支 %s 到远端失败: %s", featureBranch, sandboxExecErrDetail(err, res, target.Token))
	}
	var sha string
	for line := range strings.SplitSeq(res.Stdout, "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "PINE_SHA="); ok {
			sha = strings.TrimSpace(after)
		}
	}
	logFn("ok", fmt.Sprintf("✓ 已将冲突解决提交 %s 推送至远端分支 %s（%s）", sha, featureBranch, target.Name))
	return sha, nil
}

func sandboxExecErrDetail(err error, res *sandbox.ExecResult, token string) string {
	var parts []string
	if err != nil {
		parts = append(parts, err.Error())
	}
	if res != nil {
		if s := strings.TrimSpace(res.Stderr); s != "" {
			parts = append(parts, s)
		}
		if s := strings.TrimSpace(res.Stdout); s != "" {
			parts = append(parts, s)
		}
	}
	out := strings.TrimSpace(strings.Join(parts, " | "))
	if out == "" {
		out = "未知错误"
	}
	return maskGitToken(out, token)
}
