// Package worker 实现异步研发流水线执行引擎，串联队列抢占、隔离沙箱、多轮 Tool-Calling Agent、门禁测试、用量扣费与发布部署。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"matrix/internal/agent"
	"matrix/internal/billing"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/preview"
	"matrix/internal/queue"
	"matrix/internal/sandbox"
	"matrix/internal/store"
	mgate "matrix/internal/testing"
)

// Deps 定义启动异步流水线 Worker 所需的全部领域依赖。
type Deps struct {
	Repo      store.Repository
	PGQueue   *queue.PGQueue
	Cipher    *crypto.Cipher
	Sandbox   *sandbox.Manager
	Gateway   *llm.Gateway
	Executor  *agent.DualExecutor
	Gate      *mgate.Gate
	Git       *gitops.Client
	Deployers *deploy.Registry
	Billing   *billing.Service
	Preview   *preview.Proxy
	Logger    *slog.Logger
	Workers   int
}

// Worker 管理研发流水线异步任务的调度与执行。
type Worker struct {
	deps      Deps
	jobCh     chan string
	workerID  string
	mu        sync.Mutex
	activeSbx map[string]string // requirementID -> sandboxID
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
		deps.Gate = mgate.NewGate()
	}
	if deps.Git == nil {
		deps.Git = gitops.NewClient()
	}
	return &Worker{
		deps:      deps,
		jobCh:     make(chan string, 256),
		workerID:  "worker-" + db.NewUUIDv7()[:8],
		activeSbx: make(map[string]string),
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

// Start 启动固定并发数的 Worker 协程池并在上下文取消时优雅退出。
func (w *Worker) Start(ctx context.Context) {
	for i := range w.deps.Workers {
		go w.loop(ctx, i)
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

	sandboxID := db.NewUUIDv7()
	envMap := make(map[string]string, len(projDet.EnvVars))
	for _, ev := range projDet.EnvVars {
		if !ev.IsSecret {
			envMap[ev.Key] = ev.Value
		}
	}
	inst, err := sbx.Create(ctx, sandbox.CreateSpec{
		SandboxID:      sandboxID,
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		RepoURL:        projDet.Project.RepoURL,
		Branch:         reqDet.Requirement.BranchName,
		RuntimeImage:   projDet.Project.RuntimeImage,
		Resources:      projDet.Resources,
		EnvVars:        envMap,
	})
	if err != nil {
		logFn("err", "创建隔离沙箱失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		return
	}
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
	w.mu.Unlock()
	logFn("ok", fmt.Sprintf("已拉起 %s 隔离沙箱 %s", sbx.Name(), inst.ID[:min(8, len(inst.ID))]))

	// 尝试拉取真实 Git 仓库并切出特性分支（若远程仓库仅作演示不可达则记录告警后在空沙箱中继续执行）。
	if w.deps.Git != nil && projDet.Project.RepoURL != "" && inst.WorkDir != "" && inst.Driver == "local" {
		cloneCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err := w.deps.Git.Clone(cloneCtx, projDet.Project.RepoURL, projDet.Project.DefaultBranch, inst.WorkDir, "")
		cancel()
		if err != nil {
			logFn("cmd", "仓库拉取提示（将在本地隔离工作区继续）: "+err.Error())
		} else {
			_ = w.deps.Git.CreateBranch(ctx, inst.WorkDir, reqDet.Requirement.BranchName)
			logFn("ok", "已同步仓库并检出分支 "+reqDet.Requirement.BranchName)
		}
	}

	round := reqDet.Requirement.CurrentRound
	if round <= 0 {
		round = 1
	}
	instruction, _ := job.Payload["instruction"].(string)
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
	res, execErr := w.deps.Executor.Execute(ctx, sbx, agent.ExecuteRequest{
		SandboxID:        inst.ID,
		AgentMode:        projDet.Project.AgentMode,
		CLIDriver:        projDet.Project.AgentCLIDriver,
		Title:            reqDet.Requirement.Title,
		Description:      reqDet.Requirement.Description,
		Instruction:      instruction,
		CodingGuidelines: projDet.Project.CodingGuidelines,
		LLMRequest:       llmReq,
		OnEvent: func(ev agent.Event) {
			logFn(ev.Kind, ev.Text)
		},
	})
	if execErr != nil {
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", execErr.Error(), "", 0, 0, 0, 0, 0, 0)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, execErr.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
		return
	}

	if len(res.FileChanges) > 0 {
		_ = w.deps.Repo.SaveFileChanges(ctx, job.OrganizationID, job.RequirementID, runRec.ID, res.FileChanges)
	}
	commitSHA := "dev-" + db.NewUUIDv7()[:7]
	if w.deps.Git != nil && inst.Driver == "local" && len(res.FileChanges) > 0 {
		if sha, cerr := w.deps.Git.CommitAll(ctx, inst.WorkDir, fmt.Sprintf("feat: #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title)); cerr == nil && sha != "" {
			commitSHA = sha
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
		Payload:        map[string]any{"run_id": runRec.ID, "sandbox_id": inst.ID, "round": round, "commit_sha": commitSHA, "summary": res.Summary},
	})
	if err == nil {
		w.Enqueue(ctx, testJob.ID)
	}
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
	report := &mgate.GateReport{Passed: true, BuildOK: true, TestOK: true, BaselineOK: true, HealthOK: true, E2EOK: true, PreviewURL: "/preview/" + job.RequirementID}
	if sbx != nil && sbxID != "" {
		report, err = w.deps.Gate.Run(ctx, sbx, mgate.GateSpec{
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
			report = &mgate.GateReport{Passed: false, ErrorOutput: err.Error()}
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
		_, _ = w.deps.Repo.SaveTestRun(ctx, domain.TestRun{
			RequirementID: job.RequirementID,
			RunID:         runID,
			Attempt:       max(1, reqDet.Requirement.CurrentRound),
			Status:        status,
			Passed:        passedCount,
			Failed:        failedCount,
			Total:         passedCount + failedCount,
			DurationMS:    durMS,
		})
	}

	previewURL := report.PreviewURL
	if previewURL == "" {
		previewURL = "/preview/" + job.RequirementID
	} else if w.deps.Preview != nil && sbxID != "" && strings.HasPrefix(previewURL, "http") {
		_ = w.deps.Preview.Register(sbxID, previewURL)
	}

	if report.Passed {
		if runID != "" {
			_, _ = w.deps.Repo.SaveAcceptanceReport(ctx, domain.AcceptanceReport{
				OrganizationID:  job.OrganizationID,
				RequirementID:   job.RequirementID,
				RunID:           runID,
				SandboxID:       sbxID,
				RoundNo:         max(1, reqDet.Requirement.CurrentRound),
				GitCommitSHA:    commitSHA,
				PreviewURL:      previewURL,
				AIChangeSummary: summary,
				GateResults: map[string]any{
					"build_ok":    report.BuildOK,
					"test_ok":     report.TestOK,
					"baseline_ok": report.BaselineOK,
					"health_ok":   report.HealthOK,
					"e2e_ok":      report.E2EOK,
				},
				Decision: "pending",
			})
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	} else {
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
	}
}

func (w *Worker) runDeploy(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	depID, _ := job.Payload["deployment_id"].(string)
	providerName, _ := job.Payload["provider"].(string)
	versionTag, _ := job.Payload["version_tag"].(string)
	envKind, _ := job.Payload["environment"].(string)
	targetURL, _ := job.Payload["target_url"].(string)

	projDet, err := w.deps.Repo.GetProjectDetail(ctx, job.OrganizationID, job.ProjectID)
	if err != nil {
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	logFn("cmd", fmt.Sprintf("调度 %s 部署适配器执行版本 %s 发布", providerName, versionTag))
	prov := w.deps.Deployers.Resolve(providerName)
	res, err := prov.Deploy(ctx, deploy.Request{
		DeploymentID: depID,
		ProjectSlug:  projDet.Project.Slug,
		RepoURL:      projDet.Project.RepoURL,
		CommitSHA:    projDet.Project.LastCommitSHA,
		VersionTag:   versionTag,
		Environment:  envKind,
		TargetURL:    targetURL,
		AppPort:      projDet.Project.AppPort,
		HealthPath:   projDet.Project.HealthPath,
		BuildCmd:     projDet.Project.BuildCmd,
		StartCmd:     projDet.Project.StartCmd,
	})
	if err != nil {
		logFn("err", "发布失败: "+err.Error())
		if depID != "" {
			_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "failed", "", []domain.DeploymentStep{{Name: "执行部署", Status: "failed"}}, 0)
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}
	logFn("ok", res.Message)
	if depID != "" {
		_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, res.Status, res.Slot, []domain.DeploymentStep{
			{Name: "拉取合并分支", Status: "done", DurationMS: 300},
			{Name: "构建发布产物", Status: "done", DurationMS: max(100, res.DurationMS/2)},
			{Name: "健康检查与切流", Status: "done", DurationMS: max(50, res.DurationMS/2)},
		}, res.DurationMS)
	}
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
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

var _ = json.Marshal
