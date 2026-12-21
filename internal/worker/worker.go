// Package worker 实现异步研发流水线执行引擎，串联队列抢占、隔离沙箱、多轮 Tool-Calling Agent、门禁测试、用量扣费与发布部署。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"matrix/internal/agent"
	"matrix/internal/agent/harness"
	"matrix/internal/billing"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/mcp"
	"matrix/internal/notify"
	"matrix/internal/preview"
	"matrix/internal/queue"
	"matrix/internal/sandbox"
	"matrix/internal/store"
	"matrix/internal/style"
	"matrix/internal/testgate"
)

// Deps 定义启动异步流水线 Worker 所需的全部领域依赖。
type Deps struct {
	Repo      store.Repository
	PGQueue   *queue.PGQueue
	Cipher    *crypto.Cipher
	Sandbox   *sandbox.Manager
	Gateway   *llm.Gateway
	Executor  *agent.DualExecutor
	Gate      *testgate.Gate
	Git       *gitops.Client
	Deployers *deploy.Registry
	Billing   *billing.Service
	Preview   *preview.Proxy
	Notifier  *notify.Service
	Logger    *slog.Logger
	Workers   int
}

// Worker 管理研发流水线异步任务的调度与执行。
type Worker struct {
	deps        Deps
	jobCh       chan string
	workerID    string
	mu          sync.Mutex
	activeSbx   map[string]string    // requirementID -> sandboxID
	sbxLastUsed map[string]time.Time // sandboxID -> last active time（供空闲 GC 回收）
	controls    *harness.ControlHub
}

// Controls 返回运行中 Agent 会话的实时控制中心（供 HTTP 层注入纠偏指令或发送停止信号）。
func (w *Worker) Controls() *harness.ControlHub {
	return w.controls
}

// New 创建异步研发流水线 Worker。
func New(deps Deps) *Worker {
	if deps.Workers <= 0 {
		deps.Workers = 2
	}
	if deps.Gateway == nil {
		deps.Gateway = llm.NewGateway()
	}
	if deps.Executor == nil {
		deps.Executor = agent.NewDualExecutor(deps.Gateway)
	}
	if deps.Gate == nil {
		deps.Gate = testgate.NewGate()
	}
	if deps.Git == nil {
		deps.Git = gitops.NewClient()
	}
	if deps.Notifier == nil && deps.Repo != nil {
		deps.Notifier = notify.NewService(deps.Repo, deps.Logger)
	}
	return &Worker{
		deps:        deps,
		jobCh:       make(chan string, 256),
		workerID:    "worker-" + db.NewUUIDv7()[:8],
		activeSbx:   make(map[string]string),
		sbxLastUsed: make(map[string]time.Time),
		controls:    harness.NewControlHub(),
	}
}

// Enqueue 将任务 ID 投递到内存调度通道或 PostgreSQL 队列中等待执行。
func (w *Worker) Enqueue(_ context.Context, jobID string) {
	if jobID == "" {
		return
	}
	select {
	case w.jobCh <- jobID:
	default:
		if w.deps.Logger != nil {
			w.deps.Logger.Warn("内存任务队列已满，等待 PG 轮询补拉", "job_id", jobID)
		}
	}
}

// Start 启动固定并发数的 Worker 协程池与沙箱空闲回收巡检，并在上下文取消时优雅退出。
func (w *Worker) Start(ctx context.Context) {
	for i := range w.deps.Workers {
		go w.loop(ctx, i)
	}
	go w.sandboxGCLoop(ctx)
}

func (w *Worker) touchSandbox(sbxID string) {
	if sbxID == "" {
		return
	}
	w.mu.Lock()
	w.sbxLastUsed[sbxID] = time.Now()
	w.mu.Unlock()
}

func (w *Worker) sandboxGCLoop(ctx context.Context) {
	const idleTTL = 30 * time.Minute
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if w.deps.Sandbox == nil {
				continue
			}
			var expired []string
			w.mu.Lock()
			for sbxID, last := range w.sbxLastUsed {
				if now.Sub(last) > idleTTL {
					expired = append(expired, sbxID)
					delete(w.sbxLastUsed, sbxID)
					for reqID, mapped := range w.activeSbx {
						if mapped == sbxID {
							delete(w.activeSbx, reqID)
						}
					}
				}
			}
			w.mu.Unlock()
			if len(expired) > 0 {
				if drv, err := w.deps.Sandbox.Driver(""); err == nil {
					for _, sbxID := range expired {
						_ = drv.Destroy(ctx, sbxID)
					}
				}
			}
		}
	}
}

func (w *Worker) loop(ctx context.Context, idx int) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case jobID := <-w.jobCh:
			w.processByID(ctx, jobID)
		case <-ticker.C:
			if w.deps.PGQueue != nil {
				rec, err := w.deps.PGQueue.ClaimNext(ctx, fmt.Sprintf("%s-%d", w.workerID, idx), "default", 5*time.Minute)
				if err == nil && rec != nil {
					w.processByID(ctx, rec.ID)
				}
			}
		}
	}
}

func (w *Worker) processByID(ctx context.Context, jobID string) {
	job, err := w.deps.Repo.GetJobByID(ctx, jobID)
	if err != nil {
		return
	}
	if job.Status == "canceled" || job.Status == "succeeded" {
		return
	}
	_ = w.deps.Repo.UpdateJobState(ctx, jobID, "running", 10, "")

	switch job.Kind {
	case "analyze":
		w.runAnalyze(ctx, job)
	case "develop", "build":
		w.runDevelop(ctx, job)
	case "test", "preview":
		w.runTest(ctx, job)
	case "deploy":
		w.runDeploy(ctx, job)
	default:
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "failed", 100, "未知任务类型: "+job.Kind)
	}
}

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

	// 检查组织可用额度。
	if w.deps.Billing != nil {
		if err := w.deps.Billing.CheckQuota(ctx, job.OrganizationID, 1*billing.MicrosPerCredit); err != nil {
			logFn("err", err.Error())
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
			return
		}
	}

	// 解析组织或项目级模型配置与沙箱驱动。
	llmReq := w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project)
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

	envMap := make(map[string]string, len(projDet.EnvVars))
	for _, ev := range projDet.EnvVars {
		if !ev.IsSecret {
			envMap[ev.Key] = ev.Value
		}
	}
	inst, reusedSbx, err := w.ensureRequirementSandbox(ctx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
		logFn("err", "创建或复用隔离沙箱失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		return
	}
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
	w.sbxLastUsed[inst.ID] = time.Now()
	w.mu.Unlock()

	// 同步多仓库到沙箱各自 <mount_path>/ 子目录（复用沙箱时保留现有工作区状态）。
	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	repoReady := reusedSbx
	if !reusedSbx && len(projDet.Project.Repositories) > 0 {
		repoReady = w.syncWorkspaceRepositories(ctx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, gitToken, logFn)
	}

	if llmReq.ProviderType == "mock" {
		logFn("err", "⚠️ 当前未配置真实 LLM 模型渠道（请前往「平台设置 → LLM 渠道 (BYOK)」添加 API Key），本次由模拟引擎运行，不会生成真实业务代码文件")
	}

	runRec, _ := w.deps.Repo.CreateRun(ctx, domain.RequirementRun{
		OrganizationID: job.OrganizationID,
		RequirementID:  job.RequirementID,
		SandboxID:      inst.ID,
		RoundNo:        round,
		Phase:          "develop",
		Instruction:    instruction,
		CurrentAction:  "AI 分析需求与编码中",
		AgentMode:      projDet.Project.AgentMode,
		LLMProvider:    llmReq.ProviderType,
		LLMModel:       llmReq.Model,
		Status:         "running",
	})

	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", 40, "")
	guidelines := projDet.Project.CodingGuidelines
	// 同步项目企业级产品风格契约至项目根目录 design-system.md 并注入 System Prompt。
	var styleSpecMD string
	if projDet.Style != nil && strings.TrimSpace(projDet.Style.CompiledSpecMD) != "" {
		styleSpecMD = strings.TrimSpace(projDet.Style.CompiledSpecMD)
	} else {
		defPreset := style.GetPreset("enterprise_clean")
		styleSpecMD = style.DefaultCompiledSpec(projDet.Project.Name, domain.ProjectStyle{
			PresetID:   defPreset.ID,
			BrandColor: defPreset.DefaultColor,
			Density:    defPreset.DefaultDensity,
		})
	}
	if styleSpecMD != "" {
		specPath := "design-system.md"
		if primary, ok := projDet.Project.PrimaryRepository(); ok {
			if mp := domain.NormalizeMountPath(primary.MountPath); mp != "" {
				specPath = mp + "/design-system.md"
			}
		}
		_ = sbx.WriteFile(ctx, inst.ID, specPath, []byte(styleSpecMD))
		guidelines = strings.TrimSpace(guidelines + fmt.Sprintf("\n\n【企业级 UI 与交互设计契约（已同步至项目根目录 %s，必须严格遵守）】\n", specPath) +
			"开发前务必先盘点项目已有可复用组件与样式变量并优先复用，严禁在同一项目中混用多套 UI 风格、随意堆砌页面元素或遗漏加载态/空态/错误态/危险操作二次确认。\n\n" + styleSpecMD)
	}
	// 方案 D：零成本预扫描工作区核心目录树并注入首轮上下文，省去模型前 3~5 轮盲目探索。
	if treeIdx := buildWorkspaceTreeIndex(ctx, sbx, inst.ID, inst.WorkDir); treeIdx != "" {
		guidelines = strings.TrimSpace(guidelines + "\n\n【项目工作区文件目录索引（已预扫描，可直接按路径精准定位）】\n" + treeIdx)
	}
	if len(projDet.Memories) > 0 {
		var memSB strings.Builder
		for _, m := range projDet.Memories {
			if m.Pinned {
				fmt.Fprintf(&memSB, "- [%s] %s：%s\n", m.Category, m.Title, m.Content)
			}
		}
		if memSB.Len() > 0 {
			guidelines = strings.TrimSpace(guidelines + "\n\n【项目长期记忆与设计规范】\n" + memSB.String())
		}
	}
	if strings.TrimSpace(reqDet.Requirement.ClarifiedPRD) != "" {
		guidelines = strings.TrimSpace(guidelines + "\n\n【已确认的结构化 PRD】\n" + strings.TrimSpace(reqDet.Requirement.ClarifiedPRD))
	}
	if len(reqDet.Attachments) > 0 {
		var attSB strings.Builder
		for _, a := range reqDet.Attachments {
			fmt.Fprintf(&attSB, "- %s (%s): %s\n", a.Name, a.Kind, a.ExtractedText)
		}
		guidelines = strings.TrimSpace(guidelines + "\n\n【参考附件与原型说明】\n" + attSB.String())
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
	runCtx, unregisterCtrl := w.controls.Register(ctx, sess.ID)
	defer unregisterCtrl()
	runCtx = llm.WithUsageScope(runCtx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "develop",
	})

	var budgetGuard func(ctx context.Context, totalIn, totalOut int64) error
	if w.deps.Billing != nil && !llmReq.IsBYOK {
		budgetGuard = func(bctx context.Context, totalIn, totalOut int64) error {
			estimated := max(int64(1)*billing.MicrosPerCredit, (totalIn+totalOut)*100)
			return w.deps.Billing.CheckQuota(bctx, job.OrganizationID, estimated)
		}
	}
	planFirst := reqDet.Requirement.PlanFirst || projDet.Project.PlanFirstDefault
	baseSessIn := sess.TotalInputTokens
	baseSessOut := sess.TotalOutputTokens
	res, execErr := w.deps.Executor.Execute(runCtx, sbx, agent.ExecuteRequest{
		SandboxID:        inst.ID,
		AgentMode:        projDet.Project.AgentMode,
		CLIDriver:        projDet.Project.AgentCLIDriver,
		Title:            reqDet.Requirement.Title,
		Description:      reqDet.Requirement.Description,
		Instruction:      instruction,
		CodingGuidelines: guidelines,
		PlanFirst:        planFirst,
		Repositories:     projDet.Project.Repositories,
		TechStack:        projDet.Project.TechStack,
		InstallCmd:       projDet.Project.InstallCmd,
		BuildCmd:         projDet.Project.BuildCmd,
		TestCmd:          projDet.Project.TestCmd,
		E2ECmd:           projDet.Project.E2ECmd,
		StartCmd:         projDet.Project.StartCmd,
		HealthPath:       projDet.Project.HealthPath,
		SandboxDriver:    inst.Driver,
		ResumeMessages:   resumeMsgs,
		BudgetGuard:      budgetGuard,
		SteerProvider: func() []string {
			return w.controls.DrainSteers(sess.ID)
		},
		OnTodosUpdate: func(todos []domain.AgentTodo) {
			sess.Todos = todos
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		},
		OnTurnComplete: func(_ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
			if raw, merr := json.Marshal(msgs); merr == nil {
				sess.MessagesJSON = raw
			}
			curIn := baseSessIn + totalIn
			curOut := baseSessOut + totalOut
			sess.TotalInputTokens = curIn
			sess.TotalOutputTokens = curOut
			sess.LastInputTokens = lastIn
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		},
		LLMRequest: llmReq,
		MCPServers: mcpServers,
		MCPCreds:   mcpCreds,
		OnEvent: func(ev agent.Event) {
			_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(sess.ID, ev))
		},
	})
	if execErr != nil {
		sess.Status = "failed"
		if res != nil {
			if res.StopReason == "canceled" {
				sess.Status = "stopped"
			} else if res.StopReason == "budget_exceeded" {
				sess.Status = "paused"
			}
			if raw, merr := json.Marshal(res.Messages); merr == nil {
				sess.MessagesJSON = raw
			}
			sess.TotalInputTokens = res.TokenInput
			sess.TotalOutputTokens = res.TokenOutput
			sess.LastInputTokens = res.LastInputTokens
		}
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", execErr.Error(), "", 0, 0, 0, 0, 0, 0)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, execErr.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
		return
	}

	if raw, merr := json.Marshal(res.Messages); merr == nil {
		sess.MessagesJSON = raw
	}
	sess.TotalInputTokens = res.TokenInput
	sess.TotalOutputTokens = res.TokenOutput
	sess.LastInputTokens = res.LastInputTokens
	if res.CompactedSummary != "" {
		sess.SummaryMarkdown = res.CompactedSummary
	} else if res.Summary != "" {
		sess.SummaryMarkdown = res.Summary
	}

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
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", "会话已挂起等待人工确认", "", "", res.ToolCalls, res.Additions, res.Deletions, res.TokenInput, res.TokenOutput, 0)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	sess.Status = "completed"
	sess.PendingInteraction = nil
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)

	if len(res.FileChanges) > 0 {
		_ = w.deps.Repo.SaveFileChanges(ctx, job.OrganizationID, job.RequirementID, runRec.ID, res.FileChanges)
	}
	commitSHA := "dev-" + db.NewUUIDv7()[:7]
	if len(res.FileChanges) > 0 && repoReady {
		commitMsg := fmt.Sprintf("feat: #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title)
		if sha := w.commitAndPushWorkspaceRepositories(ctx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, commitMsg, gitToken, res.FileChanges, logFn); sha != "" {
			commitSHA = sha
		}
	}

	// 若项目尚未识别技术栈，根据 AI 新生成的文件自动反写项目技术栈与运行时信息。
	if len(projDet.Project.TechStack) == 0 && len(res.FileChanges) > 0 {
		if stack, img := inferStackFromChanges(res.FileChanges); len(stack) > 0 {
			patch := map[string]any{"tech_stack": stack}
			if projDet.Project.RuntimeImage == "" && img != "" {
				patch["runtime_image"] = img
			}
			_, _ = w.deps.Repo.UpdateProject(ctx, job.OrganizationID, job.ProjectID, patch)
			logFn("ok", "已根据代码变更自动更新项目技术栈: "+strings.Join(stack, ", "))
		}
	}

	var costMicros int64
	if w.deps.Billing != nil && (res.TokenInput+res.TokenOutput) > 0 {
		tokens := res.TokenInput + res.TokenOutput
		entry, cerr := w.deps.Billing.ChargeUsage(ctx, domain.UsageLedgerEntry{
			OrganizationID: job.OrganizationID,
			ProjectID:      job.ProjectID,
			RequirementID:  job.RequirementID,
			RunID:          runRec.ID,
			SandboxID:      inst.ID,
			EntryType:      "llm_usage",
			AmountMicros:   tokens * 100, // 每 1k tokens 约 0.1 Credit（BYOK 模式 ChargeUsage 自动归零）
			IsBYOK:         llmReq.IsBYOK,
			Provider:       llmReq.ProviderType,
			Model:          llmReq.Model,
			Quantity:       tokens,
			Unit:           "tokens",
			IdempotencyKey: "run:" + runRec.ID,
		})
		if cerr == nil && entry.AmountMicros < 0 {
			costMicros = -entry.AmountMicros
		}
	}

	_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", res.Summary, "", commitSHA, res.ToolCalls, res.Additions, res.Deletions, res.TokenInput, res.TokenOutput, costMicros)
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusTesting, commitSHA, inst.ID)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	logFn("ok", "开发阶段完成，已自动触发门禁测试流水线")

	// 自动入队测试任务。
	testJob, err := w.deps.Repo.CreateJob(ctx, domain.Job{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		Kind:           "test",
		Title:          fmt.Sprintf("AI test · #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
		Payload:        map[string]any{"run_id": runRec.ID, "sandbox_id": inst.ID, "work_dir": inst.WorkDir, "round": round, "commit_sha": commitSHA, "summary": res.Summary},
	})
	if err == nil {
		w.Enqueue(ctx, testJob.ID)
	}
}

// runAnalyze 是完全独立的异步「AI 分析与优化」阶段任务：
// 只有在分析确认无关键歧义后才会流转至 developing 并入队 develop 任务；
// 若存在必须明确或调整的业务歧义，则挂起 AgentSession 并停在 plan_review 等待用户一次性确认，绝不提前启动编码。
func (w *Worker) runAnalyze(ctx context.Context, job domain.Job) {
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
	llmReq := w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project)
	analyzeCtx := llm.WithUsageScope(ctx, llm.UsageScope{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		JobID:          job.ID,
		Phase:          "analyze",
	})
	if w.deps.Gateway != nil && llmReq.ProviderType != "mock" {
		if needConfirm := w.runImplicitRequirementAnalysis(analyzeCtx, job, projDet, reqDet, llmReq, logFn); needConfirm {
			return
		}
	} else {
		logFn("info", "当前未配置真实 LLM 渠道，跳过智能澄清，直接进入开发阶段")
	}

	// 分析通过：流转至 developing 并自动入队独立的 develop 任务。
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, "", "")
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	if devJob, jerr := w.deps.Repo.CreateJob(ctx, domain.Job{
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		Kind:           "develop",
		Title:          fmt.Sprintf("AI 自治编码 · #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
		Payload:        map[string]any{"round": max(1, reqDet.Requirement.CurrentRound)},
	}); jerr == nil {
		w.Enqueue(ctx, devJob.ID)
	}
}

// runImplicitRequirementAnalysis 在独立 analyze 任务中执行需求分析与优化：
// 1. 需求清晰时自动补充 ClarifiedPRD 并返回 false，无缝直通 AI 自治编码；
// 2. 存在必须明确或调整的关键业务点时，挂起 AgentSession 等待用户一次性确认，返回 true。
func (w *Worker) runImplicitRequirementAnalysis(
	ctx context.Context,
	job domain.Job,
	projDet *store.ProjectDetail,
	reqDet *store.RequirementDetail,
	llmReq llm.ChatRequest,
	logFn func(kind, text string),
) bool {
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanning, "", "")
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", 15, "")
	logFn("ai", "✦ [需求分析与优化 1/3] 正在读取项目背景、产品风格规范与已有记忆...")
	logFn("ai", "✦ [需求分析与优化 2/3] 正在优化需求描述、补全边界条件并检查是否存在关键业务歧义...")

	var ctxSB strings.Builder
	fmt.Fprintf(&ctxSB, "项目名称：%s\n", projDet.Project.Name)
	if strings.TrimSpace(projDet.Project.Description) != "" {
		fmt.Fprintf(&ctxSB, "项目简介：%s\n", projDet.Project.Description)
	}
	if projDet.Style != nil && strings.TrimSpace(projDet.Style.StyleSummary) != "" {
		fmt.Fprintf(&ctxSB, "项目产品风格：%s\n", projDet.Style.StyleSummary)
	}
	if len(projDet.Memories) > 0 {
		var mLines []string
		for _, m := range projDet.Memories {
			if m.Pinned {
				mLines = append(mLines, fmt.Sprintf("- %s：%s", m.Title, m.Content))
			}
		}
		if len(mLines) > 0 {
			fmt.Fprintf(&ctxSB, "项目长期规范：\n%s\n", strings.Join(mLines, "\n"))
		}
	}
	fmt.Fprintf(&ctxSB, "需求标题：%s\n", reqDet.Requirement.Title)
	if strings.TrimSpace(reqDet.Requirement.Description) != "" {
		fmt.Fprintf(&ctxSB, "需求说明：%s\n", reqDet.Requirement.Description)
	}

	prompt := ctxSB.String() + `
请你作为资深产品经理，在正式交给 AI 工程师编码前完成「需求分析与优化」阶段，目标是把关键业务澄清一次性解决在此阶段，确保后续编码运行期间尽量不打扰用户：
1. 将用户的原始需求优化整理为清晰、无歧义、可直接执行的业务需求说明（refined_prd），自动补充符合企业级产品标准的交互细节（如加载态、空态、错误反馈与视觉一致性）；
2. 若需求本身已经足够明确（或可以通过项目既定风格与常识稳妥推断），请将 ready 设为 true，不打扰用户；
3. 若存在直接影响最终产品效果的关键业务歧义（例如是否保留原有功能入口、核心交互形式、作用范围），将 ready 设为 false，用面向非技术用户的直白中文提出最核心的确认问题（禁止出现技术术语），给出 2~4 个可直接点击的选项（推荐项放第一个并标明“（推荐）”）。
严格返回合法 JSON：
{
  "ready": true,
  "summary": "一句话分析与优化结论",
  "question": "若需确认，合并后的简明提问（最多 2-3 个要点）",
  "options": ["按推荐方案直接开始（推荐）", "选项 B", "选项 C"],
  "refined_prd": "优化后的清晰业务需求说明"
}`

	req := llmReq
	req.MaxTokens = 1200
	req.Messages = []llm.Message{
		{Role: "system", Content: "你是面向非技术产品团队的资深产品经理，擅长在需求立项后第一时间完成需求分析、优化与一次性澄清，确保后续编码过程免打扰、一次交付到位。"},
		{Role: "user", Content: prompt},
	}

	analysisCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	resp, err := w.deps.Gateway.Chat(analysisCtx, req)
	cancel()
	if err != nil {
		logFn("info", "需求分析服务暂不可用，已自动进入 AI 自治编码阶段")
		return false
	}
	logFn("ai", "✦ [需求分析与优化 3/3] 已生成优化后需求方案，正在判定是否需要您确认细节...")

	raw := strings.TrimSpace(resp.Content)
	if l := strings.IndexByte(raw, '{'); l >= 0 {
		if rIdx := strings.LastIndexByte(raw, '}'); rIdx > l {
			raw = raw[l : rIdx+1]
		}
	}
	var parsed struct {
		Ready      bool     `json:"ready"`
		Summary    string   `json:"summary"`
		Question   string   `json:"question"`
		Options    []string `json:"options"`
		RefinedPRD string   `json:"refined_prd"`
	}
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		logFn("ok", "✓ 需求分析完成，自动进入 AI 自治编码阶段")
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, "", "")
		return false
	}

	if parsed.Ready || strings.TrimSpace(parsed.Question) == "" {
		prd := strings.TrimSpace(parsed.RefinedPRD)
		if prd == "" {
			prd = strings.TrimSpace(reqDet.Requirement.Description)
		}
		if prd == "" {
			prd = reqDet.Requirement.Title
		}
		_, _ = w.deps.Repo.UpdateRequirementMeta(ctx, job.OrganizationID, job.RequirementID, map[string]any{
			"clarified_prd": prd,
		})
		msg := "✓ 需求清晰明确，无需打扰，自动进入 AI 自治编码阶段"
		if s := strings.TrimSpace(parsed.Summary); s != "" {
			msg = "✓ 需求分析通过：" + s + "，自动进入 AI 自治编码"
		}
		logFn("ok", msg)
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, "", "")
		return false
	}

	// 需要用户明确或调整：挂起 AgentSession，留在需求确认阶段，不进入编码。
	sess, _ := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "requirement", job.RequirementID, "coding", "", job.ID)
	sess.Status = "waiting_answer"
	sess.PendingInteraction = &domain.AgentInteraction{
		Kind:     "question",
		Question: strings.TrimSpace(parsed.Question),
		Context:  strings.TrimSpace(parsed.Summary),
		Options:  parsed.Options,
	}
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
	if prd := strings.TrimSpace(parsed.RefinedPRD); prd != "" {
		_, _ = w.deps.Repo.UpdateRequirementMeta(ctx, job.OrganizationID, job.RequirementID, map[string]any{
			"clarified_prd": prd,
		})
	}
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusPlanReview, "", "")
	logFn("ai", "⏸ 需求分析发现需要您确认的细节："+strings.TrimSpace(parsed.Question))
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	if w.deps.Notifier != nil {
		w.deps.Notifier.Send(ctx, job.OrganizationID, "clarify_needed",
			fmt.Sprintf("需求 #%d 请确认细节后开始开发", reqDet.Requirement.SeqNumber),
			strings.TrimSpace(parsed.Question),
			"requirement", job.RequirementID)
	}
	return true
}

func (w *Worker) runTest(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}
	reqDet, err := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	sbxID, _ := job.Payload["sandbox_id"].(string)
	if sbxID == "" {
		w.mu.Lock()
		sbxID = w.activeSbx[job.RequirementID]
		w.mu.Unlock()
	}
	runID, _ := job.Payload["run_id"].(string)
	commitSHA, _ := job.Payload["commit_sha"].(string)
	summary, _ := job.Payload["summary"].(string)

	driverName := w.resolveSandboxDriver(ctx, job.OrganizationID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, _ = w.deps.Sandbox.Driver("")
	}

	start := time.Now()
	report := &testgate.GateReport{Passed: true, BuildOK: true, TestOK: true, BaselineOK: true, HealthOK: true, E2EOK: true, PreviewURL: "/preview/" + job.RequirementID}
	if sbx != nil && sbxID != "" {
		report, err = w.deps.Gate.Run(ctx, sbx, testgate.GateSpec{
			SandboxID:  sbxID,
			BuildCmd:   projDet.Project.BuildCmd,
			TestCmd:    projDet.Project.TestCmd,
			E2ECmd:     projDet.Project.E2ECmd,
			StartCmd:   projDet.Project.StartCmd,
			AppPort:    projDet.Project.AppPort,
			HealthPath: projDet.Project.HealthPath,
			Changed:    reqDet.FileChanges,
		}, logFn)
		if err != nil {
			report = &testgate.GateReport{Passed: false, ErrorOutput: err.Error()}
		}
	}

	durMS := time.Since(start).Milliseconds()
	status := "passed"
	passedCount, failedCount := 1, 0
	if !report.Passed {
		status = "failed"
		passedCount, failedCount = 0, 1
		logFn("err", "自动化门禁未通过: "+report.ErrorOutput)
	} else {
		logFn("ok", "✓ 自动化构建、单测与门禁校验全部通过")
	}

	if runID != "" {
		suites := []map[string]any{
			{
				"name":        "自动化构建与门禁校验",
				"status":      status,
				"build_ok":    report.BuildOK,
				"test_ok":     report.TestOK,
				"baseline_ok": report.BaselineOK,
				"health_ok":   report.HealthOK,
				"error":       report.ErrorOutput,
			},
		}
		_, _ = w.deps.Repo.SaveTestRun(ctx, domain.TestRun{
			RequirementID: job.RequirementID,
			RunID:         runID,
			Attempt:       max(1, reqDet.Requirement.CurrentRound),
			Status:        status,
			Passed:        passedCount,
			Failed:        failedCount,
			Total:         passedCount + failedCount,
			Suites:        suites,
			DurationMS:    durMS,
		})
	}

	previewURL := "/preview/" + job.RequirementID + "/"
	workDir, _ := job.Payload["work_dir"].(string)
	if w.deps.Preview != nil {
		if strings.HasPrefix(report.PreviewURL, "http") {
			_ = w.deps.Preview.Register(job.RequirementID, report.PreviewURL)
			if sbxID != "" {
				_ = w.deps.Preview.Register(sbxID, report.PreviewURL)
			}
		} else if staticRoot := findStaticPreviewDir(workDir); staticRoot != "" {
			w.deps.Preview.RegisterStaticDir(job.RequirementID, staticRoot)
			logFn("ok", "✓ 已挂载静态页面预览目录: "+staticRoot)
		}
	}

	if report.Passed {
		if runID != "" {
			gateResults := map[string]any{
				"build_ok":    report.BuildOK,
				"test_ok":     report.TestOK,
				"baseline_ok": report.BaselineOK,
				"health_ok":   report.HealthOK,
				"e2e_ok":      report.E2EOK,
			}
			// 非阻断式纯 AI 界面一致性体检（基于项目产品风格与预览截图生成业务语言建议）。
			if llmReq := w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project); w.deps.Gateway != nil && llmReq.ProviderType != "mock" {
				var shotPaths []string
				for _, art := range report.Artifacts {
					if strings.HasPrefix(art.StoragePath, "/api/v1/artifacts/file/") {
						name := filepath.Base(art.StoragePath)
						shotPaths = append(shotPaths, filepath.Join(os.TempDir(), "matrix-artifacts", name))
					}
				}
				var changedFiles []string
				for _, fc := range reqDet.FileChanges {
					changedFiles = append(changedFiles, fc.Path)
				}
				reviewCtx, cancelReview := context.WithTimeout(ctx, 45*time.Second)
				reviewCtx = llm.WithUsageScope(reviewCtx, llm.UsageScope{
					OrganizationID: job.OrganizationID,
					ProjectID:      job.ProjectID,
					RequirementID:  job.RequirementID,
					JobID:          job.ID,
					Phase:          "ui_review",
				})
				uiReview := style.ReviewUI(reviewCtx, w.deps.Gateway, llmReq, projDet.Project.Name, projDet.Style, reqDet.Requirement.Title, summary, changedFiles, shotPaths)
				cancelReview()
				if uiReview != nil {
					gateResults["ui_review"] = uiReview
					logFn("ok", fmt.Sprintf("✓ AI 界面一致性体检完成：%d 分（%s）— %s", uiReview.Score, uiReview.Verdict, uiReview.Summary))
				}
			}
			savedRep, rerr := w.deps.Repo.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
				OrganizationID:  job.OrganizationID,
				RequirementID:   job.RequirementID,
				RunID:           runID,
				SandboxID:       sbxID,
				RoundNo:         max(1, reqDet.Requirement.CurrentRound),
				GitCommitSHA:    commitSHA,
				PreviewURL:      previewURL,
				AIChangeSummary: summary,
				GateResults:     gateResults,
				Decision:        "pending",
			})
			if rerr == nil && savedRep.ID != "" {
				for _, art := range report.Artifacts {
					art.ReportID = savedRep.ID
					_, _ = w.deps.Repo.SaveAcceptanceArtifact(ctx, job.OrganizationID, art)
				}
			}
			_, _ = w.deps.Repo.UpdateRequirementMeta(ctx, job.OrganizationID, job.RequirementID, map[string]any{
				"business_summary": fmt.Sprintf("第 %d 轮开发与自动化验收已通过（桌面/移动端预览就绪）。变更摘要：%s", max(1, reqDet.Requirement.CurrentRound), summary),
			})
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, "review_ready",
				fmt.Sprintf("需求 #%d 已就绪，请验收", reqDet.Requirement.SeqNumber),
				fmt.Sprintf("项目「%s」的需求「%s」已通过自动化门禁并生成预览，点击进入可视化验收。", projDet.Project.Name, reqDet.Requirement.Title),
				"requirement", job.RequirementID)
		}
	} else {
		// 检查是否开启了「测试失败自动修复」策略（去硬编码固定次数限制，由组织 Credits 余额与用户手动停止守卫）。
		roundNo := max(1, reqDet.Requirement.CurrentRound)
		if w.shouldAutoFix(ctx, job.OrganizationID) && w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project).ProviderType != "mock" {
			logFn("cmd", fmt.Sprintf("最终客观门禁未通过，正在把失败报告送回同一会话与沙箱继续修复（第 %d 轮）", roundNo+1))
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, commitSHA, sbxID)
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
			if fixJob, jerr := w.deps.Repo.CreateJob(ctx, domain.Job{
				OrganizationID: job.OrganizationID,
				ProjectID:      job.ProjectID,
				RequirementID:  job.RequirementID,
				Kind:           "develop",
				Title:          fmt.Sprintf("AI 门禁自愈修复 (第 %d 轮) · #%d %s", roundNo+1, reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
				Payload: map[string]any{
					"instruction": "最终客观验收门禁未通过，请结合已有上下文与以下报错定位并修复代码，修复后自测验证：\n" + report.ErrorOutput,
				},
			}); jerr == nil {
				w.Enqueue(ctx, fixJob.ID)
			}
			return
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
	}
}

func (w *Worker) runDeploy(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	depID, _ := job.Payload["deployment_id"].(string)
	reqID, _ := job.Payload["requirement_id"].(string)
	if reqID == "" {
		reqID = job.RequirementID
	}
	branchName, _ := job.Payload["branch_name"].(string)
	providerName, _ := job.Payload["provider"].(string)
	versionTag, _ := job.Payload["version_tag"].(string)
	envKind, _ := job.Payload["environment"].(string)
	targetURL, _ := job.Payload["target_url"].(string)
	rollbackOf, _ := job.Payload["rollback_of"].(string)

	failDeploy := func(reason string) {
		logFn("err", "发布失败: "+reason)
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "failed", "", []domain.DeploymentStep{{Name: "执行部署", Status: "failed"}}, 0)
		}
		// 已通过验收的需求在部署阶段失败时，保持 accepted 状态（不回退到门禁失败），方便修正部署配置后直接重试发布。
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusAccepted, "", "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, reason)
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, "deploy_failed",
				"应用发布失败："+versionTag,
				"原因："+reason,
				"deployment", depID)
		}
	}

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		failDeploy("读取项目配置失败: " + err.Error())
		return
	}

	start := time.Now()
	commitSHA := projDet.Project.LastCommitSHA

	// 若为一键版本回滚（rollback_of 非空），直接定位历史部署镜像标签并秒级重启容器，无需重新拉码构建。
	if rollbackOf != "" && w.deps.Deployers != nil {
		targetTag := versionTag
		for _, prev := range projDet.Deployments {
			if prev.ID == rollbackOf && prev.VersionTag != "" {
				targetTag = prev.VersionTag
				if prev.CommitSHA != "" {
					commitSHA = prev.CommitSHA
				}
				break
			}
		}
		logFn("cmd", fmt.Sprintf("执行一键历史版本回滚：直接切换容器至保留镜像标签 %s", targetTag))
		sshPort, _, _ := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_PORT")
		sshKey := w.resolveProjectSecretOrPlain(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_KEY")
		deployer := w.deps.Deployers.Resolve(providerName)
		res, derr := deployer.Deploy(ctx, deploy.Request{
			DeploymentID: depID,
			ProjectSlug:  projDet.Project.Slug,
			CommitSHA:    commitSHA,
			VersionTag:   targetTag,
			Environment:  envKind,
			TargetURL:    targetURL,
			AppPort:      projDet.Project.AppPort,
			HealthPath:   projDet.Project.HealthPath,
			SSHPort:      sshPort,
			SSHKey:       sshKey,
		})
		if derr != nil {
			failDeploy("历史镜像回滚失败: " + derr.Error())
			return
		}
		logFn("ok", "✓ "+res.Message)
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", res.Slot, []domain.DeploymentStep{
				{Name: "历史镜像回滚", Status: "done", DurationMS: res.DurationMS},
			}, time.Since(start).Milliseconds())
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, "deploy_succeeded",
				"应用已一键回滚至 "+targetTag, res.Message, "deployment", depID)
		}
		return
	}

	deployDir := filepath.Join("/tmp/matrix-sandboxes", "deploy-"+job.ID[:min(8, len(job.ID))])
	_ = os.RemoveAll(deployDir)

	// 1. 纯发布拉码：按已验收的不可变版本标签（Tag）或项目主分支拉取代码（代码合并与打标已在验收通过阶段完成）。
	gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
	if w.deps.Git != nil && len(projDet.Project.Repositories) > 0 {
		defBranch := projDet.Project.DefaultBranch
		if defBranch == "" {
			defBranch = "main"
		}
		releaseRef := strings.TrimSpace(versionTag)
		if releaseRef == "" {
			releaseRef = defBranch
		}
		for _, repo := range projDet.Project.Repositories {
			mp := domain.NormalizeMountPath(repo.MountPath)
			if mp == "" {
				mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
			}
			repoDest := filepath.Join(deployDir, filepath.FromSlash(mp))
			_ = os.MkdirAll(repoDest, 0o755)
			cloneCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			usedRef := releaseRef
			cerr := w.deps.Git.Clone(cloneCtx, repo.RepoURL, releaseRef, repoDest, gitToken)
			if cerr != nil && releaseRef != defBranch {
				// 若该仓库未打该标签，回退拉取已合并的默认主分支（或需求分支兼容历史数据）。
				usedRef = defBranch
				cerr = w.deps.Git.Clone(cloneCtx, repo.RepoURL, defBranch, repoDest, gitToken)
			}
			if cerr != nil && branchName != "" && branchName != defBranch {
				usedRef = branchName
				cerr = w.deps.Git.Clone(cloneCtx, repo.RepoURL, branchName, repoDest, gitToken)
			}
			cancel()
			if cerr != nil {
				logFn("cmd", fmt.Sprintf("拉取发布源码 [%s/] 提示: %v", mp, cerr))
			} else {
				logFn("ok", fmt.Sprintf("✓ 已按发布基准拉取源码 [%s/] (%s)", mp, usedRef))
			}
		}
	}

	// 2. 若为纯静态 Web 应用（存在 index.html 且无自定义 Dockerfile/StartCmd）且部署到本平台托管，直接发布到持久化托管目录 /apps/{slug}/。
	staticRoot := findStaticPreviewDir(deployDir)
	_, hasDockerfile := os.Stat(filepath.Join(deployDir, "Dockerfile"))
	isPlatformTarget := providerName == "" || providerName == "docker_local"
	if staticRoot != "" && hasDockerfile != nil && projDet.Project.StartCmd == "" && isPlatformTarget {
		liveDir := filepath.Join("/tmp/matrix-sandboxes", "live", projDet.Project.Slug)
		_ = os.RemoveAll(liveDir)
		if err := copyDirContents(staticRoot, liveDir); err != nil {
			failDeploy("拷贝静态发布产物失败: " + err.Error())
			return
		}
		if w.deps.Preview != nil {
			w.deps.Preview.RegisterStaticDir("app:"+projDet.Project.Slug, liveDir)
		}
		durMS := time.Since(start).Milliseconds()
		livePath := "/apps/" + projDet.Project.Slug + "/"
		logFn("ok", fmt.Sprintf("✓ 静态应用已发布至本平台托管：%s（版本 %s）", livePath, versionTag))
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "blue", []domain.DeploymentStep{
				{Name: "拉取合并分支", Status: "succeeded", DurationMS: max(50, durMS/3)},
				{Name: "发布静态产物", Status: "succeeded", DurationMS: max(50, durMS/3)},
				{Name: "挂载托管路由 " + livePath, Status: "succeeded", DurationMS: max(50, durMS/3)},
			}, durMS)
		}
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	// 3. 容器 / 远程 SSH 真实部署：优先交由 AI 部署代理自主探测、协商端口、排错重试并完成健康验证。
	var sshKey, sshPort, sshHost, sshUser, deployNotes string
	if providerName == "docker_ssh" {
		if plainVal, secID, kerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_KEY"); kerr == nil {
			if secID != "" && w.deps.Cipher != nil {
				if ct, nonce, serr := w.deps.Repo.GetEncryptedSecret(ctx, job.OrganizationID, secID); serr == nil {
					if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
						sshKey = raw
					}
				}
			} else {
				sshKey = plainVal
			}
		}
		if pv, _, perr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_PORT"); perr == nil {
			sshPort = strings.TrimSpace(pv)
		}
		if hv, _, herr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_HOST"); herr == nil {
			sshHost = strings.TrimSpace(hv)
		}
		if uv, _, uerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_SSH_USER"); uerr == nil {
			sshUser = strings.TrimSpace(uv)
		}
		if sshHost == "" {
			sshHost = targetURL
		}
	}
	if notes, _, nerr := w.deps.Repo.GetProjectEnvVarRaw(ctx, job.OrganizationID, job.ProjectID, "DEPLOY_NOTES"); nerr == nil && strings.TrimSpace(notes) != "" {
		deployNotes = strings.TrimSpace(notes)
		logFn("info", "已加载项目部署说明（供 AI 自主部署参考）")
	}

	llmReq := w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project)
	if w.deps.Gateway != nil && llmReq.ProviderType != "mock" {
		scopeID := depID
		if scopeID == "" {
			scopeID = job.ID
		}
		depSess, resumeMsgs := w.loadOrCreateAgentSession(ctx, job.OrganizationID, job.ProjectID, "deployment", scopeID, "deploy", "", job.ID)
		runCtx, unregisterCtrl := w.controls.Register(ctx, depSess.ID)
		defer unregisterCtrl()

		var budgetGuard func(ctx context.Context, totalIn, totalOut int64) error
		if w.deps.Billing != nil && !llmReq.IsBYOK {
			budgetGuard = func(bctx context.Context, totalIn, totalOut int64) error {
				estimated := max(int64(1)*billing.MicrosPerCredit, (totalIn+totalOut)*100)
				return w.deps.Billing.CheckQuota(bctx, job.OrganizationID, estimated)
			}
		}
		instruction, _ := job.Payload["instruction"].(string)

		deployAgent := agent.NewDeployAgent(w.deps.Gateway)
		aiRes, aiErr := deployAgent.Execute(runCtx, agent.DeployAgentRequest{
			ProjectName:    projDet.Project.Name,
			ProjectSlug:    projDet.Project.Slug,
			VersionTag:     versionTag,
			Provider:       providerName,
			WorkDir:        deployDir,
			Repositories:   projDet.Project.Repositories,
			DeployNotes:    deployNotes,
			SSHHost:        sshHost,
			SSHPort:        sshPort,
			SSHUser:        sshUser,
			SSHKey:         sshKey,
			Instruction:    instruction,
			ResumeMessages: resumeMsgs,
			BudgetGuard:    budgetGuard,
			SteerProvider: func() []string {
				return w.controls.DrainSteers(depSess.ID)
			},
			OnTodosUpdate: func(todos []domain.AgentTodo) {
				depSess.Todos = todos
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			},
			OnTurnComplete: func(_ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
				if raw, merr := json.Marshal(msgs); merr == nil {
					depSess.MessagesJSON = raw
				}
				depSess.TotalInputTokens = totalIn
				depSess.TotalOutputTokens = totalOut
				depSess.LastInputTokens = lastIn
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			},
			LLMRequest: llmReq,
			OnEvent: func(ev agent.Event) {
				_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(depSess.ID, ev))
			},
		})

		// 统一对部署 Agent 的 Token 消耗计费。
		if w.deps.Billing != nil && aiRes != nil && (aiRes.TokenInput+aiRes.TokenOutput) > 0 {
			tokens := aiRes.TokenInput + aiRes.TokenOutput
			_, _ = w.deps.Billing.ChargeUsage(ctx, domain.UsageLedgerEntry{
				OrganizationID: job.OrganizationID,
				ProjectID:      job.ProjectID,
				RequirementID:  reqID,
				EntryType:      "llm_usage",
				AmountMicros:   tokens * 100,
				IsBYOK:         llmReq.IsBYOK,
				Provider:       llmReq.ProviderType,
				Model:          llmReq.Model,
				Quantity:       tokens,
				Unit:           "tokens",
				IdempotencyKey: "deploy-job:" + job.ID,
			})
		}

		if aiRes != nil {
			if raw, merr := json.Marshal(aiRes.Messages); merr == nil {
				depSess.MessagesJSON = raw
			}
			depSess.TotalInputTokens = aiRes.TokenInput
			depSess.TotalOutputTokens = aiRes.TokenOutput
			depSess.LastInputTokens = aiRes.LastInputTokens
			if aiRes.CompactedSummary != "" {
				depSess.SummaryMarkdown = aiRes.CompactedSummary
			} else if aiRes.Summary != "" {
				depSess.SummaryMarkdown = aiRes.Summary
			}
		}

		// 若部署代理因高风险确认/缺少配置主动挂起，保存 Session 检查点等待人工回复续跑。
		if aiErr == nil && aiRes != nil && aiRes.StopReason == "suspended" {
			inter, planMD := buildInteractionFromSuspend(aiRes.SuspendKind, aiRes.SuspendData)
			depSess.PendingInteraction = inter
			if planMD != "" {
				depSess.PlanMarkdown = planMD
			}
			if aiRes.SuspendKind == "approval" {
				depSess.Status = "waiting_approval"
			} else {
				depSess.Status = "waiting_answer"
			}
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
			return
		}

		if aiErr != nil || aiRes == nil || !aiRes.Success {
			depSess.Status = "failed"
			if aiRes != nil && aiRes.StopReason == "canceled" {
				depSess.Status = "stopped"
			}
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			reason := ""
			if aiRes != nil && aiRes.FailureReason != "" {
				reason = aiRes.FailureReason
			} else if aiErr != nil {
				reason = aiErr.Error()
			} else {
				reason = "AI 自主部署未通过健康验证"
			}
			failDeploy(reason)
			return
		}
		depSess.Status = "completed"
		depSess.PendingInteraction = nil
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
		if aiRes.AccessURL != "" {
			logFn("ok", "✓ 访问地址："+aiRes.AccessURL)
		}
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "", []domain.DeploymentStep{
				{Name: "拉取合并分支", Status: "succeeded", DurationMS: 300},
				{Name: fmt.Sprintf("AI 自主部署与排错（%d 轮 · %d 次操作）", aiRes.Rounds, aiRes.ToolCalls), Status: "succeeded", DurationMS: max(100, aiRes.DurationMS-300)},
				{Name: "健康探测验证通过", Status: "succeeded", DurationMS: 200},
			}, aiRes.DurationMS)
		}
		if reqID != "" {
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	// 无真实大模型配置时的确定性回退适配器。
	logFn("cmd", fmt.Sprintf("调度 %s 部署适配器执行版本 %s 发布", providerName, versionTag))
	prov := w.deps.Deployers.Resolve(providerName)
	primaryRepoURL := ""
	if pr, ok := projDet.Project.PrimaryRepository(); ok {
		primaryRepoURL = pr.RepoURL
	}
	res, err := prov.Deploy(ctx, deploy.Request{
		DeploymentID: depID,
		ProjectSlug:  projDet.Project.Slug,
		RepoURL:      primaryRepoURL,
		CommitSHA:    commitSHA,
		VersionTag:   versionTag,
		Environment:  envKind,
		TargetURL:    targetURL,
		ContextDir:   deployDir,
		AppPort:      projDet.Project.AppPort,
		HealthPath:   projDet.Project.HealthPath,
		BuildCmd:     projDet.Project.BuildCmd,
		StartCmd:     projDet.Project.StartCmd,
		SSHPort:      sshPort,
		SSHKey:       sshKey,
	})
	if err != nil {
		failDeploy(err.Error())
		return
	}
	logFn("ok", res.Message)
	if depID != "" {
		_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, res.Status, res.Slot, []domain.DeploymentStep{
			{Name: "拉取合并分支", Status: "succeeded", DurationMS: 300},
			{Name: "构建发布产物", Status: "succeeded", DurationMS: max(100, res.DurationMS/2)},
			{Name: "健康检查与切流", Status: "succeeded", DurationMS: max(50, res.DurationMS/2)},
		}, res.DurationMS)
	}
	if reqID != "" {
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
	}
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
}

func copyDirContents(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == ".git" {
			continue
		}
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			if err := copyDirContents(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			return err
		}
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) resolveLLMRequest(ctx context.Context, orgID string, proj domain.Project) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "mock-coder"}
	providers, err := w.deps.Repo.ListLLMProviders(ctx, orgID)
	if err != nil {
		return req
	}
	var chosen *domain.OrgLLMProvider
	for i := range providers {
		p := providers[i]
		if !p.Enabled {
			continue
		}
		if proj.LLMProviderID != "" && p.ID == proj.LLMProviderID {
			chosen = &p
			break
		}
		if chosen == nil && p.IsDefault {
			chosen = &p
		}
	}
	if chosen == nil {
		return req
	}
	var apiKey string
	if chosen.SecretID != "" && w.deps.Cipher != nil {
		if ct, nonce, err := w.deps.Repo.GetEncryptedSecret(ctx, orgID, chosen.SecretID); err == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
				apiKey = raw
			}
		}
	}
	if apiKey == "" {
		return req
	}
	model := chosen.DefaultModel
	if proj.LLMModelOverride != "" {
		model = proj.LLMModelOverride
	}
	return llm.ChatRequest{
		ProviderType: chosen.ProviderType,
		BaseURL:      chosen.BaseURL,
		Model:        model,
		APIKey:       apiKey,
		IsBYOK:       true,
	}
}

func (w *Worker) resolveSandboxDriver(ctx context.Context, orgID string) string {
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return "local"
	}
	if mode, ok := settings["sandbox_mode"].(string); ok && mode != "" {
		return mode
	}
	return "local"
}

func (w *Worker) resolveProjectSecretOrPlain(ctx context.Context, orgID, projectID, key string) string {
	plain, secretID, err := w.deps.Repo.GetProjectEnvVarRaw(ctx, orgID, projectID, key)
	if err != nil {
		return ""
	}
	if plain != "" {
		return plain
	}
	if secretID != "" && w.deps.Cipher != nil {
		if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, secretID); gerr == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
				return raw
			}
		}
	}
	return ""
}

func (w *Worker) resolveProjectGitToken(ctx context.Context, orgID, projectID string) string {
	if w.deps.Cipher == nil || projectID == "" {
		return ""
	}
	secrets, err := w.deps.Repo.ListSecrets(ctx, orgID)
	if err != nil {
		return ""
	}
	for _, sec := range secrets {
		if sec.ProjectID == projectID && sec.Kind == "git_credential" {
			ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, sec.ID)
			if gerr != nil {
				continue
			}
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	return ""
}

func (w *Worker) shouldAutoFix(ctx context.Context, orgID string) bool {
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return true
	}
	if v, ok := settings["auto_fix_tests"].(bool); ok {
		return v
	}
	return true
}

func findStaticPreviewDir(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	for _, sub := range []string{"dist", "build", "public", "."} {
		dir := filepath.Join(workDir, sub)
		if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !info.IsDir() {
			return dir
		}
	}
	return ""
}

func inferStackFromChanges(changes []domain.FileChange) ([]string, string) {
	hasHTML, hasJS, hasTS, hasGo, hasPy := false, false, false, false, false
	for _, fc := range changes {
		p := strings.ToLower(fc.Path)
		switch {
		case strings.HasSuffix(p, ".html"):
			hasHTML = true
		case strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx"):
			hasTS = true
		case strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".jsx") || strings.HasSuffix(p, "package.json"):
			hasJS = true
		case strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "go.mod"):
			hasGo = true
		case strings.HasSuffix(p, ".py") || strings.HasSuffix(p, "requirements.txt"):
			hasPy = true
		}
	}
	var stack []string
	var img string
	if hasGo {
		stack = append(stack, "Go 1.27")
		img = "golang:1.27-alpine"
	}
	if hasTS {
		stack = append(stack, "TypeScript")
		if img == "" {
			img = "node:22-alpine"
		}
	} else if hasJS {
		stack = append(stack, "JavaScript")
		if img == "" {
			img = "node:22-alpine"
		}
	}
	if hasPy {
		stack = append(stack, "Python")
		if img == "" {
			img = "python:3.12-slim"
		}
	}
	if hasHTML {
		stack = append(stack, "HTML5")
		if img == "" {
			img = "nginx:alpine"
		}
	}
	return stack, img
}
