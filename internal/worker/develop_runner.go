// 需求 AI 分析优化（runAnalyze）与多轮 AI 编码执行（runDevelop）流水线。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"pine/internal/agent"
	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/engine/builtin"
	"pine/internal/llm"
	"pine/internal/mcp"
)

func (w *Worker) runDevelop(ctx context.Context, job domain.Job) {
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

	// 解析当前生效的系统 AI 引擎（builtin | codex | antigravity 三者平级可互相替换）。
	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "enhanced")
	if !engineCfg.IsReady(llmReq) {
		if engineCfg.IsExternal() {
			msg := fmt.Sprintf("当前系统 AI 引擎已设为 %s，但尚未配置有效凭据。请前往「平台设置 → AI 引擎」按引导完成配置后重试。", engineCfg.DisplayLabel())
			logFn("err", "✗ "+msg)
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, msg)
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
			return
		}
		if w.failIfMockLLM(ctx, job, llmReq, logFn) {
			return
		}
	}
	round := reqDet.Requirement.CurrentRound
	if round <= 0 {
		round = 1
	}
	instruction, _ := job.Payload["instruction"].(string)

	driverName := w.resolveSandboxDriver(ctx, job.OrganizationID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, err = w.deps.Sandbox.Driver("")
	}
	if err != nil {
		logFn("err", "无法获取沙箱驱动: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	envMap, _ := w.resolveProjectRuntimeEnv(ctx, job.OrganizationID, job.ProjectID, projDet.EnvVars)
	inst, _, err := w.ensureRequirementSandbox(ctx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
		if w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID) {
			cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cleanCancel()
			_ = w.deps.Repo.CloseStaleRuns(cleanCtx, job.OrganizationID, job.RequirementID, "develop", "用户已停止开发任务")
			_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止开发任务")
			return
		}
		logFn("err", "创建或复用隔离沙箱失败: "+err.Error())
		_ = w.deps.Repo.CloseStaleRuns(ctx, job.OrganizationID, job.RequirementID, "develop", "创建或复用隔离沙箱失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		return
	}
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
	w.sbxOrg[inst.ID] = job.OrganizationID
	w.sbxRequirement[inst.ID] = job.RequirementID
	w.sbxLastUsed[inst.ID] = time.Now()
	w.sbxDriver[inst.ID] = inst.Driver
	w.mu.Unlock()

	// 同步多仓库到沙箱各自 <mount_path>/ 子目录：复用沙箱时仅补齐尚未初始化的仓库，
	// 避免此前同步失败的沙箱被永久跳过导致 AI 只能看到空工作区。
	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	repoReady := false
	if len(projDet.Project.Repositories) > 0 {
		repoReady = w.syncWorkspaceRepositories(ctx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, gitToken, logFn)
		if !repoReady {
			if w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID) {
				cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cleanCancel()
				_ = w.deps.Repo.CloseStaleRuns(cleanCtx, job.OrganizationID, job.RequirementID, "develop", "用户已停止开发任务")
				_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止开发任务")
				return
			}
			logFn("err", "✗ 项目仓库同步到隔离沙箱失败，已中止本轮编码：请检查仓库地址、访问令牌读写权限与沙箱网络连通性后重试")
			_ = w.deps.Repo.CloseStaleRuns(ctx, job.OrganizationID, job.RequirementID, "develop", "项目仓库同步到隔离沙箱失败")
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "项目仓库同步到隔离沙箱失败，请检查仓库地址、访问令牌权限与沙箱网络")
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
			return
		}
	}

	runProviderLabel := llmReq.ProviderType
	runModelLabel := llmReq.Model
	if engineCfg.IsExternal() {
		runProviderLabel = engineCfg.EffectiveType()
		runModelLabel = engineCfg.Model
		if runModelLabel == "" {
			runModelLabel = engineCfg.EffectiveType()
		}
		logFn("info", fmt.Sprintf("已选用系统 AI 引擎 %s（认证方式：%s）", engineCfg.DisplayLabel(), engineCfg.AuthMode))
	} else if llmReq.EngineCode != "" {
		logFn("info", fmt.Sprintf("已选用平台内置引擎 %s（模型 %s），本次执行 Token 用量将计入统计", llmReq.EngineCode, llmReq.Model))
	}

	baseSHAs := make(map[string]string)
	if repoReady {
		baseSHAs = captureRepoBaseSHAs(ctx, sbx, inst.ID, projDet.Project.Repositories)
	}

	runRec, _ := w.deps.Repo.CreateRun(ctx, domain.RequirementRun{
		OrganizationID: job.OrganizationID,
		RequirementID:  job.RequirementID,
		SandboxID:      inst.ID,
		RoundNo:        round,
		Phase:          "develop",
		Instruction:    instruction,
		CurrentAction:  "AI 分析需求与编码中",
		AgentMode:      engineCfg.EffectiveType(),
		LLMProvider:    runProviderLabel,
		LLMModel:       runModelLabel,
		Status:         "running",
	})

	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", 40, "")
	guidelines := projDet.Project.CodingGuidelines
	// 若项目维护了通用约束与参考说明，将其作为上下文注入给 AI，由 AI 结合项目形态自主决定是否落盘规范文件。
	if projDet.Style != nil {
		var constraintParts []string
		if note := strings.TrimSpace(projDet.Style.PreferenceNote); note != "" {
			constraintParts = append(constraintParts, note)
		}
		if spec := strings.TrimSpace(projDet.Style.CompiledSpecMD); spec != "" {
			constraintParts = append(constraintParts, spec)
		}
		if len(constraintParts) > 0 {
			guidelines = strings.TrimSpace(guidelines + "\n\n【项目约束与参考规范（请结合项目实际形态遵循，具体工程落地方式由你自主决定）】\n" + strings.Join(constraintParts, "\n\n"))
		}
	}
	// 动态上下文（目录树索引、已确认 PRD、参考附件摘要）与稳定的项目规范分离，
	// 放入首条 User 消息以保护 System 前缀字节级稳定、最大化 Prompt Cache 命中率。
	workspaceTreeIdx := buildWorkspaceTreeIndex(ctx, sbx, inst.ID, inst.WorkDir)
	clarifiedPRD := strings.TrimSpace(reqDet.Requirement.ClarifiedPRD)
	var attachmentsSummary string
	if len(reqDet.Attachments) > 0 {
		var attSB strings.Builder
		for _, a := range reqDet.Attachments {
			fmt.Fprintf(&attSB, "- %s (%s): %s\n", a.Name, a.Kind, a.ExtractedText)
		}
		attachmentsSummary = strings.TrimSpace(attSB.String())
	}
	if deployNotes, _, nerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_NOTES"); nerr == nil && strings.TrimSpace(deployNotes) != "" {
		guidelines = strings.TrimSpace(guidelines + "\n\n【项目部署说明】\n" + strings.TrimSpace(deployNotes))
	}
	mcpServers, _ := w.deps.Repo.ListMCPServers(ctx, job.OrganizationID, job.ProjectID)
	mcpCreds := make(map[string]mcp.Credentials, len(mcpServers))
	for _, ms := range mcpServers {
		if ms.SecretID != "" && w.deps.Cipher != nil {
			if ct, nonce, serr := w.deps.Repo.GetEncryptedSecret(ctx, job.OrganizationID, ms.SecretID); serr == nil {
				if plain, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
					mcpCreds[ms.ID] = mcp.ParseCredentials(plain)
				}
			}
		}
	}
	// 加载或初始化通用 Agent Session，并注册到运行中 ControlHub（支持实时纠偏与停止）。
	sess, resumeMsgs := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "requirement", job.RequirementID, "coding", inst.ID, job.ID)
	// 进入编码时清理分析阶段残留的待确认交互，避免前端误判仍处于分析挂起态。
	if sess.PendingInteraction != nil && (sess.PendingInteraction.Kind == "analysis_ready" || sess.PendingInteraction.Kind == "analysis_clarify") {
		sess.PendingInteraction = nil
		sess.Status = "running"
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
	}
	runCtx, unregisterCtrl := w.controls.Register(ctx, sess.ID)
	defer unregisterCtrl()
	runCtx = llm.WithUsageScope(runCtx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "develop",
	})

	baseSessIn := sess.TotalInputTokens
	baseSessOut := sess.TotalOutputTokens
	var sessMu sync.Mutex
	devMemIndex := builtin.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "develop")
	var readOnlyLLM *llm.ChatRequest
	if stdLLM := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "standard"); stdLLM.ProviderType != "" && stdLLM.ProviderType != "mock" {
		readOnlyLLM = &stdLLM
	}
	resumeExternalID := ""
	if engineCfg.IsExternal() && sess.ExternalEngine == engineCfg.EffectiveType() {
		resumeExternalID = strings.TrimSpace(sess.ExternalSessionID)
	}
	res, execErr := w.deps.Executor.Execute(runCtx, sbx, agent.ExecuteRequest{
		SandboxID:          inst.ID,
		Engine:             engineCfg,
		Title:              reqDet.Requirement.Title,
		Description:        reqDet.Requirement.Description,
		ClarifiedPRD:       clarifiedPRD,
		AttachmentsSummary: attachmentsSummary,
		Attachments:        reqDet.Attachments,
		WorkspaceTreeIndex: workspaceTreeIdx,
		ProjectType:        projDet.Project.ProjectType,
		Instruction:        instruction,
		CodingGuidelines:   guidelines,
		AcceptanceCriteria: reqDet.Requirement.AcceptanceCriteria,
		CodebaseHandoff:    reqDet.Requirement.CodebaseHandoff,
		Repositories:       projDet.Project.Repositories,
		TechStack:          projDet.Project.TechStack,
		InstallCmd:         projDet.Project.InstallCmd,
		BuildCmd:           projDet.Project.BuildCmd,
		TestCmd:            projDet.Project.TestCmd,
		SandboxDriver:      inst.Driver,
		Timeout:            w.orgTaskTimeout(ctx, job.OrganizationID),
		PromptCacheKey:     "pine:dev:" + sess.ID,
		ResumeMessages:     resumeMsgs,
		ResumeExternalID:   resumeExternalID,
		LastActivityAt:     sess.UpdatedAt,
		OrganizationID:     job.OrganizationID,
		ProjectID:          job.ProjectID,
		RequirementID:      job.RequirementID,
		MemoryIndex:        devMemIndex,
		MemoryStore:        w.deps.Repo,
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
			if raw, merr := json.Marshal(msgs); merr == nil {
				sess.MessagesJSON = raw
			}
			sess.TotalInputTokens = baseSessIn + totalIn
			sess.TotalOutputTokens = baseSessOut + totalOut
			sess.LastInputTokens = lastIn
			snap := sess
			sessMu.Unlock()
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, snap)
		},
		LLMRequest:           llmReq,
		ReadOnlyLLMRequest:   readOnlyLLM,
		CompactionLLMRequest: readOnlyLLM,
		MCPServers:           mcpServers,
		MCPCreds:             mcpCreds,
		OnEvent: func(ev agent.Event) {
			_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(sess.ID, ev))
		},
	})
	canceledByUser := (res != nil && res.StopReason == "canceled") || w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID)
	if execErr != nil || canceledByUser {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cleanCancel()
		sessMu.Lock()
		if canceledByUser {
			sess.Status = "stopped"
			sess.PendingInteraction = nil
		} else {
			sess.Status = "failed"
		}
		var failToolCalls, failAdds, failDels int
		var failTokIn, failTokOut int64
		if res != nil {
			if raw, merr := json.Marshal(res.Messages); merr == nil {
				sess.MessagesJSON = raw
			}
			if extID := strings.TrimSpace(res.ExternalSessionID); extID != "" {
				sess.ExternalSessionID = extID
				sess.ExternalEngine = engineCfg.EffectiveType()
			}
			sess.TotalInputTokens = baseSessIn + res.TokenInput
			sess.TotalOutputTokens = baseSessOut + res.TokenOutput
			sess.LastInputTokens = res.LastInputTokens
			failToolCalls = res.ToolCalls
			failAdds = res.Additions
			failDels = res.Deletions
			failTokIn = res.TokenInput
			failTokOut = res.TokenOutput
		}
		snap := sess
		sessMu.Unlock()
		_, _ = w.deps.Repo.UpsertAgentSession(cleanCtx, snap)
		if canceledByUser {
			_, _ = w.deps.Repo.AppendJobLog(cleanCtx, job.ID, "info", "任务已按用户请求停止，已保存会话检查点")
			_ = w.deps.Repo.FinishRun(cleanCtx, runRec.ID, "cancelled", "", "用户已停止任务", "", failToolCalls, failAdds, failDels, failTokIn, failTokOut)
			_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止任务")
			_ = w.deps.Repo.UpdateRequirementRuntime(cleanCtx, job.OrganizationID, job.RequirementID, domain.StatusCancelled, "", inst.ID)
			return
		}
		_ = w.deps.Repo.FinishRun(cleanCtx, runRec.ID, "failed", "", execErr.Error(), "", failToolCalls, failAdds, failDels, failTokIn, failTokOut)
		_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "failed", 100, execErr.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(cleanCtx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
		w.EnqueueLearn(cleanCtx, job.OrganizationID, job.ProjectID, job.RequirementID, "develop_failed", "")
		return
	}

	sessMu.Lock()
	if raw, merr := json.Marshal(res.Messages); merr == nil {
		sess.MessagesJSON = raw
	}
	if extID := strings.TrimSpace(res.ExternalSessionID); extID != "" {
		sess.ExternalSessionID = extID
		sess.ExternalEngine = engineCfg.EffectiveType()
	}
	sess.TotalInputTokens = baseSessIn + res.TokenInput
	sess.TotalOutputTokens = baseSessOut + res.TokenOutput
	sess.LastInputTokens = res.LastInputTokens
	if res.CompactedSummary != "" {
		sess.SummaryMarkdown = res.CompactedSummary
	} else if res.Summary != "" {
		sess.SummaryMarkdown = res.Summary
	}
	sessMu.Unlock()

	// 若模型通过 ask_user / request_plan_review 主动挂起等待人工审批或作答，保存检查点并优雅退出当前 Job。
	if res.StopReason == "suspended" {
		inter, planMD := buildInteractionFromSuspend(res.SuspendKind, res.SuspendData)
		sess.PendingInteraction = inter
		if planMD != "" {
			sess.PlanMarkdown = planMD
		}
		if res.SuspendKind == "approval" {
			sess.Status = "waiting_approval"
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanReview, "", inst.ID)
		} else {
			sess.Status = "waiting_answer"
		}
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", "会话已挂起等待人工确认", "", "", res.ToolCalls, res.Additions, res.Deletions, res.TokenInput, res.TokenOutput)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	sess.Status = "completed"
	sess.PendingInteraction = nil
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)

	// 内置 Harness 编码刚结束、服务端 Prompt Cache 尚热时，异步派生独立记忆提取代理（外部引擎 Snapshot 为 nil，不受影响）。
	if res.MemoryForkSnapshot != nil {
		w.spawnMemoryExtract(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, job.ID, "develop", res.MemoryForkSnapshot)
	}

	commitSHA := "dev-" + db.NewUUIDv7()[:7]
	if repoReady {
		commitMsg := fmt.Sprintf("feat: #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title)
		if sha := w.commitAndPushWorkspaceRepositories(ctx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, commitMsg, gitToken, res.FileChanges, baseSHAs, logFn); sha != "" {
			commitSHA = sha
		}
	}

	// 优先基于沙箱真实 Git 差异（baseSHA..HEAD）重建最终变更清单与净增删行数，
	// 消除多次 edit_file 覆盖统计与已删临时文件残留进 file_changes 的失真问题。
	finalChanges := res.FileChanges
	finalAdds, finalDels := res.Additions, res.Deletions
	if repoReady {
		if gitChanges, gAdds, gDels, ok := collectRealGitFileChanges(ctx, sbx, inst.ID, projDet.Project.Repositories, baseSHAs); ok {
			finalChanges = gitChanges
			finalAdds = gAdds
			finalDels = gDels
		}
	}

	if len(finalChanges) > 0 {
		_ = w.deps.Repo.SaveFileChanges(ctx, job.OrganizationID, job.RequirementID, runRec.ID, finalChanges)
	}

	// 若项目尚未识别技术栈，根据 AI 新生成的文件自动反写项目技术栈与运行时信息。
	if len(projDet.Project.TechStack) == 0 && len(finalChanges) > 0 {
		if stack, img := inferStackFromChanges(finalChanges); len(stack) > 0 {
			patch := map[string]any{"tech_stack": stack}
			if projDet.Project.RuntimeImage == "" && img != "" {
				patch["runtime_image"] = img
			}
			_, _ = w.deps.Repo.UpdateProject(ctx, job.OrganizationID, job.ProjectID, patch)
			logFn("ok", "已根据代码变更自动更新项目技术栈: "+strings.Join(stack, ", "))
		}
	}

	_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", res.Summary, "", commitSHA, res.ToolCalls, finalAdds, finalDels, res.TokenInput, res.TokenOutput)
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusTesting, commitSHA, inst.ID)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	logFn("ok", "开发阶段完成，已自动触发门禁测试流水线")

	// 自动入队测试任务；透传自动修复轮次，供下一轮 runTest 判断是否已达上限。
	verifyAutoFixRound := payloadAutoFixRound(job.Payload)
	testJob, err := w.deps.Repo.CreateJob(ctx, domain.Job{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		Kind:           "test",
		Title:          fmt.Sprintf("AI test · #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
		Payload: map[string]any{
			"run_id":               runRec.ID,
			"sandbox_id":           inst.ID,
			"work_dir":             inst.WorkDir,
			"round":                round,
			"commit_sha":           commitSHA,
			"summary":              res.Summary,
			"verify_autofix_round": verifyAutoFixRound,
		},
	})
	if err == nil {
		w.Enqueue(ctx, testJob.ID)
	}
}

func (w *Worker) runAnalyze(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	failAnalyze := func(runID, sbxID, errMsg string) {
		logFn("err", "✗ "+errMsg)
		if runID != "" {
			_ = w.deps.Repo.FinishRun(ctx, runID, "failed", "", errMsg, "", 0, 0, 0, 0, 0)
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, errMsg)
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", sbxID)
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventAIWaiting,
				fmt.Sprintf("需求分析失败 · %s", job.Title), errMsg, "requirement", job.RequirementID)
		}
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		failAnalyze("", "", "读取项目详情失败: "+err.Error())
		return
	}
	reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID)
	if err != nil {
		failAnalyze("", "", "读取需求详情失败: "+err.Error())
		return
	}

	engineCfg := w.resolveSystemEngine(ctx, job.OrganizationID, projDet.Project)
	llmReq := w.resolveLLMRequestForEngine(ctx, job.OrganizationID, projDet.Project, engineCfg, "enhanced")
	if !engineCfg.IsReady(llmReq) {
		if engineCfg.IsExternal() {
			failAnalyze("", "", fmt.Sprintf("当前系统 AI 引擎已设为 %s，但尚未配置有效凭据。请前往「平台设置 → AI 引擎」按引导完成配置后重试。", engineCfg.DisplayLabel()))
			return
		}
		if w.failIfMockLLM(ctx, job, llmReq, logFn) {
			return
		}
	}
	if !engineCfg.IsExternal() && w.deps.Gateway == nil {
		failAnalyze("", "", "AI 模型网关未初始化，无法执行需求分析")
		return
	}

	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanning, "", reqDet.Requirement.ActiveSandboxID)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", 15, "")

	// 在沙箱初始化与仓库同步之前即注册 ControlHub，确保全流程均可实时响应用户停止或取消信号。
	sess, _ := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "requirement", job.RequirementID, "coding", reqDet.Requirement.ActiveSandboxID, job.ID)
	sess.Status = "running"
	sess.PendingInteraction = nil
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)

	analyzeRunCtx, unregisterCtrl := w.controls.Register(ctx, sess.ID)
	defer unregisterCtrl()
	analyzeRunCtx = llm.WithUsageScope(analyzeRunCtx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "analyze",
	})

	isCanceled := func() bool {
		if analyzeRunCtx.Err() != nil && ctx.Err() == nil {
			return true
		}
		return w.isRunCanceled(ctx, job.OrganizationID, job.RequirementID, job.ID)
	}
	handleCanceled := func(runID string) {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cleanCancel()
		sess.Status = "stopped"
		sess.PendingInteraction = nil
		_, _ = w.deps.Repo.UpsertAgentSession(cleanCtx, sess)
		if runID != "" {
			_ = w.deps.Repo.FinishRun(cleanCtx, runID, "cancelled", "", "用户已停止需求分析", "", 0, 0, 0, 0, 0)
		}
		_, _ = w.deps.Repo.AppendJobLog(cleanCtx, job.ID, "info", "需求分析已按用户请求停止")
		_ = w.deps.Repo.UpdateJobState(cleanCtx, job.ID, "canceled", 100, "用户已停止需求分析")
		_ = w.deps.Repo.UpdateRequirementRuntime(cleanCtx, job.OrganizationID, job.RequirementID, domain.StatusCancelled, "", sess.SandboxID)
	}

	driverName := w.resolveSandboxDriver(analyzeRunCtx, job.OrganizationID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, err = w.deps.Sandbox.Driver("")
	}
	if err != nil {
		if isCanceled() {
			handleCanceled("")
			return
		}
		failAnalyze("", "", "无法获取沙箱驱动: "+err.Error())
		return
	}

	envMap, _ := w.resolveProjectRuntimeEnv(ctx, job.OrganizationID, job.ProjectID, projDet.EnvVars)
	inst, _, err := w.ensureRequirementSandbox(analyzeRunCtx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
		if isCanceled() {
			handleCanceled("")
			return
		}
		failAnalyze("", "", "创建或复用隔离沙箱失败: "+err.Error())
		return
	}
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
	w.sbxOrg[inst.ID] = job.OrganizationID
	w.sbxRequirement[inst.ID] = job.RequirementID
	w.sbxLastUsed[inst.ID] = time.Now()
	w.sbxDriver[inst.ID] = inst.Driver
	w.mu.Unlock()
	sess.SandboxID = inst.ID
	if isCanceled() {
		handleCanceled("")
		return
	}
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanning, "", inst.ID)

	gitToken := w.resolveProjectGitToken(analyzeRunCtx, job.OrganizationID, job.ProjectID)
	if len(projDet.Project.Repositories) > 0 {
		if !w.syncWorkspaceRepositories(analyzeRunCtx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, gitToken, logFn) {
			if isCanceled() {
				handleCanceled("")
				return
			}
			failAnalyze("", inst.ID, "项目仓库同步到隔离沙箱失败，无法基于真实代码库执行分析，请检查仓库地址、访问令牌权限与网络连通性后重试")
			return
		}
	}
	if isCanceled() {
		handleCanceled("")
		return
	}

	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", 35, "")
	round := max(1, reqDet.Requirement.CurrentRound)
	instruction, _ := job.Payload["instruction"].(string)

	analyzeProvider := llmReq.ProviderType
	analyzeModel := llmReq.Model
	if engineCfg.IsExternal() {
		analyzeProvider = engineCfg.EffectiveType()
		analyzeModel = engineCfg.Model
		if analyzeModel == "" {
			analyzeModel = engineCfg.EffectiveType()
		}
	}
	runRec, runErr := w.deps.Repo.CreateRun(ctx, domain.RequirementRun{
		OrganizationID: job.OrganizationID,
		RequirementID:  job.RequirementID,
		SandboxID:      inst.ID,
		RoundNo:        round,
		Phase:          "analyze",
		Instruction:    instruction,
		CurrentAction:  "AI 只读分析代码库与优化需求中",
		AgentMode:      engineCfg.EffectiveType(),
		LLMProvider:    analyzeProvider,
		LLMModel:       analyzeModel,
		Status:         "running",
	})
	if runErr != nil {
		logFn("info", "记录分析轮次元数据失败（不影响分析继续）："+runErr.Error())
	}

	var styleSummary, styleSpecMD string
	if projDet.Style != nil {
		styleSummary = strings.TrimSpace(projDet.Style.StyleSummary)
		var specParts []string
		if note := strings.TrimSpace(projDet.Style.PreferenceNote); note != "" {
			specParts = append(specParts, note)
		}
		if spec := strings.TrimSpace(projDet.Style.CompiledSpecMD); spec != "" {
			specParts = append(specParts, spec)
		}
		styleSpecMD = strings.Join(specParts, "\n\n")
	}
	analyzeMemIndex := builtin.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "analyze")
	treeIdx := buildWorkspaceTreeIndex(analyzeRunCtx, sbx, inst.ID, inst.WorkDir)

	baseIn, baseOut, _ := w.deps.Repo.GetRequirementTokenTotal(ctx, job.OrganizationID, job.RequirementID)
	analyzer := agent.NewAnalyzeAgent(w.deps.Gateway)
	res, execErr := analyzer.Execute(analyzeRunCtx, agent.AnalyzeRequest{
		ProjectName:              projDet.Project.Name,
		ProjectDescription:       projDet.Project.Description,
		ProjectType:              projDet.Project.ProjectType,
		TechStack:                projDet.Project.TechStack,
		Repositories:             projDet.Project.Repositories,
		StyleSummary:             styleSummary,
		StyleSpecMD:              styleSpecMD,
		OrganizationID:           job.OrganizationID,
		ProjectID:                job.ProjectID,
		RequirementID:            job.RequirementID,
		MemoryIndex:              analyzeMemIndex,
		MemoryStore:              w.deps.Repo,
		RequirementTitle:         reqDet.Requirement.Title,
		RequirementDescription:   reqDet.Requirement.Description,
		ExistingClarifiedPRD:     reqDet.Requirement.ClarifiedPRD,
		ExistingAcceptancePrompt: reqDet.Requirement.AcceptanceCriteria,
		ExistingCodebaseHandoff:  reqDet.Requirement.CodebaseHandoff,
		Attachments:              reqDet.Attachments,
		IterationInstruction:     instruction,
		WorkspaceTreeIndex:       treeIdx,
		Sandbox:                  sbx,
		SandboxID:                inst.ID,
		Engine:                   engineCfg,
		LLMRequest:               llmReq,
		Timeout:                  3 * time.Minute,
		SteerProvider: func() []string {
			return w.controls.DrainSteers(sess.ID)
		},
		OnEvent: func(ev agent.Event) {
			if strings.TrimSpace(ev.Text) == "" {
				return
			}
			meta := map[string]any{}
			if ev.Meta != nil {
				maps.Copy(meta, ev.Meta)
			}
			if ev.AgentID != "" {
				meta["agent_id"] = ev.AgentID
			}
			if ev.ToolName != "" {
				meta["tool_name"] = ev.ToolName
			}
			if len(meta) == 0 {
				_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, ev.Kind, ev.Text)
				return
			}
			_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, meta)
		},
	})

	if res != nil && (res.TokenInput > 0 || res.TokenOutput > 0) {
		curIn := baseIn + res.TokenInput
		curOut := baseOut + res.TokenOutput
		_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, "usage",
			fmt.Sprintf("分析阶段 Token 用量：输入 %d / 输出 %d", res.TokenInput, res.TokenOutput),
			map[string]any{
				"token_input":  curIn,
				"token_output": curOut,
				"token_total":  curIn + curOut,
			})
	}

	// 落库前再次检查用户是否已取消/停止，防止竞态覆盖 cancelled 状态。
	if isCanceled() {
		handleCanceled(runRec.ID)
		return
	}

	if execErr != nil {
		sess.Status = "failed"
		sess.PendingInteraction = nil
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		failAnalyze(runRec.ID, inst.ID, "AI 需求分析失败: "+execErr.Error())
		return
	}

	// 持久化本轮优化后的业务需求说明、验收标准提示文本、一句话摘要与内部代码交接摘要。
	if _, uerr := w.deps.Repo.UpdateRequirementMeta(ctx, job.OrganizationID, job.RequirementID, map[string]any{
		"clarified_prd":       res.RefinedPRD,
		"acceptance_criteria": res.AcceptanceCriteria,
		"business_summary":    res.Summary,
		"codebase_handoff":    res.CodebaseHandoff,
	}); uerr != nil {
		failAnalyze(runRec.ID, inst.ID, "保存优化后的需求说明失败: "+uerr.Error())
		return
	}

	// 新一轮分析落库后重置旧轮次编码对话检查点，确保确认进入编码时以最新 clarified_prd 与验收标准提示开启干净上下文。
	sess.MessagesJSON = nil
	sess.Todos = nil
	sess.SummaryMarkdown = ""
	sess.PlanMarkdown = res.RefinedPRD
	if !res.Ready && len(res.Questions) > 0 {
		sess.Status = "waiting_answer"
		sess.PendingInteraction = &domain.AgentInteraction{
			Kind:      "analysis_clarify",
			Context:   res.Summary,
			Question:  res.Questions[0].Question,
			Options:   res.Questions[0].Options,
			Questions: res.Questions,
		}
		logFn("ai", fmt.Sprintf("⏸ 需求分析完成，有 %d 个业务细节需要你确认后重新分析", len(res.Questions)))
	} else {
		sess.Status = "waiting_approval"
		sess.PendingInteraction = &domain.AgentInteraction{
			Kind:      "analysis_ready",
			PlanTitle: "AI 需求分析与验收标准待确认",
			Context:   res.Summary,
		}
		logFn("ok", "✓ 需求分析优化完成并已生成验收标准提示，请确认后开始编码")
	}
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)

	if runRec.ID != "" {
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", res.Summary, "", "", res.ToolCalls, 0, 0, res.TokenInput, res.TokenOutput)
	}
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanReview, "", inst.ID)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	if w.deps.Notifier != nil {
		notifyTitle := fmt.Sprintf("需求 #%d 分析完成，请确认后开始编码", reqDet.Requirement.SeqNumber)
		notifyBody := res.Summary
		if !res.Ready && len(res.Questions) > 0 {
			notifyTitle = fmt.Sprintf("需求 #%d 请确认关键业务细节", reqDet.Requirement.SeqNumber)
			notifyBody = res.Questions[0].Question
		}
		w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventAIWaiting,
			notifyTitle, notifyBody, "requirement", job.RequirementID)
	}
}
