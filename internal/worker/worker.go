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
	// SandboxDriver 是平台部署配置指定的沙箱驱动（docker/local/cloud）。
	// 沙箱隔离级别属于平台级安全配置，租户组织设置无权覆盖。
	SandboxDriver string
}

// Worker 管理研发流水线异步任务的调度与执行。
type Worker struct {
	deps        Deps
	jobCh       chan string
	wakeCh      chan struct{}
	workerID    string
	mu          sync.Mutex
	activeSbx   map[string]string    // requirementID -> sandboxID
	sbxLastUsed map[string]time.Time // sandboxID -> last active time（供空闲 GC 回收）
	sbxDriver   map[string]string    // sandboxID -> 沙箱驱动名（供 GC 按正确驱动销毁）
	retainedSbx map[string]time.Time // sandboxID -> 验收期保活截止时间（人工验收观察期内不回收）
	processing  map[string]struct{}  // jobID 去重，避免内存队列与 PostgreSQL 队列并发重复执行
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
	if strings.TrimSpace(deps.SandboxDriver) == "" {
		deps.SandboxDriver = "docker"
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
		wakeCh:      make(chan struct{}, 1),
		workerID:    "worker-" + db.NewUUIDv7()[:8],
		activeSbx:   make(map[string]string),
		sbxLastUsed: make(map[string]time.Time),
		sbxDriver:   make(map[string]string),
		retainedSbx: make(map[string]time.Time),
		processing:  make(map[string]struct{}),
		controls:    harness.NewControlHub(),
	}
}

// Enqueue 唤醒后台 Worker 立即从 PostgreSQL 原子领取任务。
// 生产模式（配置了 PGQueue）下不再通过内存 channel 传递任务 ID，彻底消除内存队列与数据库轮询双路取任务导致的重复执行；
// 仅在未配置 PGQueue 的纯内存演示/单测模式下才使用进程内 channel。
func (w *Worker) Enqueue(_ context.Context, jobID string) {
	if jobID == "" {
		return
	}
	if w.deps.PGQueue != nil {
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
		return
	}
	select {
	case w.jobCh <- jobID:
	default:
		if w.deps.Logger != nil {
			w.deps.Logger.Warn("内存任务队列已满，任务将由轮询补拉", "job_id", jobID)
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

// retainSandbox 将沙箱标记为验收期保活对象：在 ttl 内即使空闲也不被 GC 回收，
// 确保人工验收期间预览环境稳定可用，与预置分享链接的有效期保持一致。
func (w *Worker) retainSandbox(sbxID string, ttl time.Duration) {
	if sbxID == "" || ttl <= 0 {
		return
	}
	w.mu.Lock()
	until := time.Now().Add(ttl)
	if prev, ok := w.retainedSbx[sbxID]; !ok || until.After(prev) {
		w.retainedSbx[sbxID] = until
	}
	w.mu.Unlock()
}

// RetainSandbox 供控制面（如创建外部预览分享链接时）延长指定沙箱的保活期，
// 确保分享链接有效期内沙箱不会被空闲回收，链接不会提前失效。
func (w *Worker) RetainSandbox(sbxID string, ttl time.Duration) {
	if w == nil {
		return
	}
	w.retainSandbox(sbxID, ttl)
	w.touchSandbox(sbxID)
}

// AcceptanceTrialResult 描述验收台交互式试跑（CLI 命令 / 后端接口测试）单次执行结果。
type AcceptanceTrialResult struct {
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMS int64  `json:"duration_ms"`
	Passed     bool   `json:"passed"`
}

// RunAcceptanceTrial 在指定验收沙箱中执行一次非 Web 项目的交互式试跑命令（超时 30s），
// 让用户在验收台直接输入命令/参数体验 CLI 或后端服务结果。
func (w *Worker) RunAcceptanceTrial(ctx context.Context, orgID, sbxID, command string) (*AcceptanceTrialResult, error) {
	if w == nil || w.deps.Sandbox == nil {
		return nil, fmt.Errorf("沙箱服务未初始化")
	}
	sbxID = strings.TrimSpace(sbxID)
	if sbxID == "" {
		return nil, fmt.Errorf("当前需求暂无运行中的验收环境，请先完成一轮制作或点击重新自测")
	}
	driverName := w.resolveSandboxDriver(ctx, orgID)
	sbx, err := w.deps.Sandbox.Driver(driverName)
	if err != nil {
		sbx, err = w.deps.Sandbox.Driver("")
	}
	if err != nil || sbx == nil {
		return nil, fmt.Errorf("未找到可用的隔离沙箱驱动")
	}
	w.touchSandbox(sbxID)
	started := time.Now()
	res, err := sbx.Exec(ctx, sbxID, sandbox.ExecCmd{
		Command: command,
		Timeout: 30 * time.Second,
	}, nil)
	dur := time.Since(started).Milliseconds()
	if err != nil && res == nil {
		return nil, fmt.Errorf("试跑执行失败: %w", err)
	}
	exitCode := -1
	var stdout, stderr string
	if res != nil {
		exitCode = res.ExitCode
		stdout = strings.TrimSpace(res.Stdout)
		stderr = strings.TrimSpace(res.Stderr)
	}
	return &AcceptanceTrialResult{
		Command:    command,
		ExitCode:   exitCode,
		Stdout:     stdout,
		Stderr:     stderr,
		DurationMS: dur,
		Passed:     err == nil && exitCode == 0,
	}, nil
}

// heartbeatSandbox 在任务执行期间周期续期沙箱活跃时间，避免长时间编码/构建任务被空闲 GC 误回收。
func (w *Worker) heartbeatSandbox(ctx context.Context, sbxID string) {
	if sbxID == "" {
		return
	}
	ticker := time.NewTicker(2 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.touchSandbox(sbxID)
		}
	}
}

// sandboxForRequirement 返回需求当前活跃的沙箱 ID。
func (w *Worker) sandboxForRequirement(reqID string) string {
	if reqID == "" {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.activeSbx[reqID]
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
			type expiredSandbox struct {
				id     string
				driver string
			}
			var expired []expiredSandbox
			w.mu.Lock()
			// 正在被任务使用或处于人工验收保活期内的沙箱不回收。
			inUse := make(map[string]struct{}, len(w.activeSbx))
			for _, sbxID := range w.activeSbx {
				inUse[sbxID] = struct{}{}
			}
			for sbxID, last := range w.sbxLastUsed {
				if until, ok := w.retainedSbx[sbxID]; ok {
					if now.Before(until) {
						continue
					}
					delete(w.retainedSbx, sbxID)
				}
				if _, busy := inUse[sbxID]; busy {
					continue
				}
				if now.Sub(last) > idleTTL {
					expired = append(expired, expiredSandbox{id: sbxID, driver: w.sbxDriver[sbxID]})
					delete(w.sbxLastUsed, sbxID)
					delete(w.sbxDriver, sbxID)
				}
			}
			w.mu.Unlock()
			for _, item := range expired {
				// 按创建该沙箱时的驱动销毁；驱动缺失时回退到默认驱动。
				drv, err := w.deps.Sandbox.Driver(item.driver)
				if err != nil {
					drv, err = w.deps.Sandbox.Driver("")
				}
				if err != nil {
					continue
				}
				_ = drv.Destroy(ctx, item.id)
			}
		}
	}
}

func (w *Worker) loop(ctx context.Context, idx int) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	// 纯内存模式（未配置 PGQueue）：保持进程内 channel 调度，仅用于单测与本地演示。
	if w.deps.PGQueue == nil {
		for {
			select {
			case <-ctx.Done():
				return
			case jobID := <-w.jobCh:
				w.runGuarded(ctx, jobID)
			}
		}
	}

	workerID := fmt.Sprintf("%s-%d", w.workerID, idx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wakeCh:
			w.drainClaims(ctx, workerID)
		case <-ticker.C:
			w.drainClaims(ctx, workerID)
		}
	}
}

// drainClaims 循环原子领取并执行数据库中的可运行任务（含租约过期回收任务），直到队列为空。
func (w *Worker) drainClaims(ctx context.Context, workerID string) {
	for range 16 {
		if ctx.Err() != nil {
			return
		}
		rec, err := w.deps.PGQueue.ClaimNext(ctx, workerID, "default", 5*time.Minute)
		if err != nil {
			if w.deps.Logger != nil {
				w.deps.Logger.WarnContext(ctx, "领取任务失败", "error", err)
			}
			return
		}
		if rec == nil {
			return
		}
		w.runClaimed(ctx, workerID, rec.ID)
	}
}

// runClaimed 执行已被 PostgreSQL 原子领取的任务：全程续期租约并捕获 panic 防止消费循环退出。
func (w *Worker) runClaimed(ctx context.Context, workerID, jobID string) {
	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go func() {
		ticker := time.NewTicker(2 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				_ = w.deps.PGQueue.RenewLease(hbCtx, jobID, workerID, 5*time.Minute)
			}
		}
	}()
	w.runGuarded(ctx, jobID)
}

// runGuarded 为任务执行增加 panic 恢复：单次工具 panic 不得导致整个 Worker 消费循环退出。
func (w *Worker) runGuarded(ctx context.Context, jobID string) {
	defer func() {
		if r := recover(); r != nil {
			if w.deps.Logger != nil {
				w.deps.Logger.Error("任务执行发生 panic，已标记失败", "job_id", jobID, "panic", fmt.Sprint(r))
			}
			w.mu.Lock()
			delete(w.processing, jobID)
			w.mu.Unlock()
			_ = w.deps.Repo.UpdateJobState(ctx, jobID, "failed", 100, fmt.Sprintf("任务执行异常: %v", r))
		}
	}()
	w.processByID(ctx, jobID)
}

func (w *Worker) processByID(ctx context.Context, jobID string) {
	// 同一任务可能同时来自内存队列与 PostgreSQL 队列，进程内先去重。
	w.mu.Lock()
	if _, busy := w.processing[jobID]; busy {
		w.mu.Unlock()
		return
	}
	w.processing[jobID] = struct{}{}
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.processing, jobID)
		w.mu.Unlock()
	}()

	job, err := w.deps.Repo.GetJobByID(ctx, jobID)
	if err != nil {
		return
	}
	switch job.Status {
	case "canceled", "succeeded", "failed", "dead":
		return
	}
	if job.Status != "running" {
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "running", 10, "")
	}

	// 任务执行期间为需求沙箱续期心跳，避免长耗时任务被空闲 GC 回收。
	if sbxID := w.sandboxForRequirement(job.RequirementID); sbxID != "" {
		hbCtx, stopHB := context.WithCancel(ctx)
		defer stopHB()
		go w.heartbeatSandbox(hbCtx, sbxID)
	}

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

	// 解析平台内置引擎或组织 BYOK 渠道与沙箱驱动；复杂编码阶段优先使用增强档位引擎。
	llmReq := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "enhanced")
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
	inst, _, err := w.ensureRequirementSandbox(ctx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
		logFn("err", "创建或复用隔离沙箱失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		return
	}
	w.mu.Lock()
	w.activeSbx[job.RequirementID] = inst.ID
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
			logFn("err", "✗ 项目仓库同步到隔离沙箱失败，已中止本轮编码：请检查仓库地址、访问令牌读写权限与沙箱网络连通性后重试")
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "项目仓库同步到隔离沙箱失败，请检查仓库地址、访问令牌权限与沙箱网络")
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
			return
		}
	}

	if llmReq.ProviderType == "mock" {
		logFn("err", "⚠️ 当前未配置可用的平台内置 AI 引擎（请设置环境变量 MATRIX_ENGINE_STANDARD_API_KEY / MATRIX_ENGINE_ENHANCED_API_KEY）或组织自有模型渠道，本次由模拟引擎运行，不会生成真实业务代码文件")
	} else if llmReq.EngineCode != "" {
		logFn("info", fmt.Sprintf("已选用平台内置引擎 %s（模型 %s），本次执行用量将按套餐内用量计量", llmReq.EngineCode, llmReq.Model))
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
	if w.deps.Billing != nil && !llmReq.IsBYOK && llmReq.EngineCode != "" {
		var lastTokens int64
		budgetGuard = func(bctx context.Context, totalIn, totalOut int64) error {
			total := totalIn + totalOut
			delta := total - lastTokens
			if delta < 0 {
				delta = total
			}
			lastTokens = total
			estimated := w.deps.Billing.EstimateUsageMicros(bctx, llmReq.EngineCode, delta)
			if estimated <= 0 {
				estimated = 1
			}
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
		ProjectType:      projDet.Project.ProjectType,
		Instruction:      instruction,
		CodingGuidelines: guidelines,
		CheckItems:       reqDet.CheckItems,
		PlanFirst:        planFirst,
		Repositories:     projDet.Project.Repositories,
		TechStack:        projDet.Project.TechStack,
		InstallCmd:       projDet.Project.InstallCmd,
		BuildCmd:         projDet.Project.BuildCmd,
		TestCmd:          projDet.Project.TestCmd,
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

	// 平台内置引擎的实际用量已在每次模型调用时由网关观察者按调用明细逐条落账（usage_charges），
	// 此处仅汇总本任务已落账的客户侧金额写入运行记录，避免重复扣费。
	var costMicros int64
	if w.deps.Billing != nil {
		costMicros = w.deps.Billing.SumJobUsageMicros(ctx, job.OrganizationID, job.ID)
	}

	_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", res.Summary, "", commitSHA, res.ToolCalls, res.Additions, res.Deletions, res.TokenInput, res.TokenOutput, costMicros)
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusTesting, commitSHA, inst.ID)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
	logFn("ok", "开发阶段完成，已自动触发门禁测试流水线")

	// 自动入队测试任务。
	verifyAutoFixRound := 0
	if rawRound, ok := job.Payload["verify_autofix_round"].(float64); ok {
		verifyAutoFixRound = int(rawRound)
	} else if rawRound, ok := job.Payload["verify_autofix_round"].(int); ok {
		verifyAutoFixRound = rawRound
	}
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
	if w.deps.Billing != nil {
		if err := w.deps.Billing.CheckQuota(ctx, job.OrganizationID, 0); err != nil {
			logFn("err", err.Error())
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
			return
		}
	}
	llmReq := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "enhanced")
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
	fmt.Fprintf(&ctxSB, "项目形态：%s\n", projDet.Project.ProjectType)
	if projDet.Style != nil && strings.TrimSpace(projDet.Style.StyleSummary) != "" {
		fmt.Fprintf(&ctxSB, "项目约束与参考：%s\n", projDet.Style.StyleSummary)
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
请你作为资深产品与研发顾问，在正式交给 AI 工程师编码前完成「需求分析与验收标准梳理」阶段，目标是把关键业务澄清一次性解决在此阶段，确保后续编码运行期间尽量不打扰用户：
1. 将用户的原始需求整理为清晰、无歧义、可直接执行的业务需求说明（refined_prd），并按项目实际形态（Web/后端/桌面端/CLI/通用）提炼出 3~5 条可执行、可验证的「验收标准清单」（acceptance_criteria）；
2. 若需求本身已经足够明确（或可以通过项目既定约束与常识稳妥推断），请将 ready 设为 true，不打扰用户；
3. 若存在直接影响最终交付效果的关键业务歧义（例如核心行为边界、作用范围、兼容策略），将 ready 设为 false，用清晰直白的中文提出最核心的确认问题，给出 2~4 个可直接点击的选项（推荐项放第一个并标明“（推荐）”）。
严格返回合法 JSON：
{
  "ready": true,
  "summary": "一句话分析与优化结论",
  "question": "若需确认，合并后的简明提问（最多 2-3 个要点）",
  "options": ["按推荐方案直接开始（推荐）", "选项 B", "选项 C"],
  "refined_prd": "优化后的清晰需求说明",
  "acceptance_criteria": ["验收标准 1（具体可验证）", "验收标准 2"]
}`

	req := llmReq
	req.MaxTokens = 1400
	req.Messages = []llm.Message{
		{Role: "system", Content: "你是资深产品与软件交付顾问，擅长将用户的原始想法转化为清晰的需求说明与可执行验收标准清单，并确保后续编码过程免打扰、一次交付到位。"},
		{Role: "user", Content: prompt},
	}

	analysisCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	resp, err := w.deps.Gateway.Chat(analysisCtx, req)
	cancel()
	if err != nil {
		logFn("info", "需求分析服务暂不可用，已自动进入 AI 自治编码阶段")
		return false
	}
	logFn("ai", "✦ [需求分析与优化 3/3] 已生成优化后需求方案与验收标准，正在判定是否需要您确认细节...")

	raw := strings.TrimSpace(resp.Content)
	if l := strings.IndexByte(raw, '{'); l >= 0 {
		if rIdx := strings.LastIndexByte(raw, '}'); rIdx > l {
			raw = raw[l : rIdx+1]
		}
	}
	var parsed struct {
		Ready              bool     `json:"ready"`
		Summary            string   `json:"summary"`
		Question           string   `json:"question"`
		Options            []string `json:"options"`
		RefinedPRD         string   `json:"refined_prd"`
		AcceptanceCriteria []string `json:"acceptance_criteria"`
	}
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		logFn("ok", "✓ 需求分析完成，自动进入 AI 自治编码阶段")
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, "", "")
		return false
	}

	// 若需求尚未配置自定义验收标准，则自动落库 AI 提炼的可执行验收标准清单。
	if len(reqDet.CheckItems) == 0 && len(parsed.AcceptanceCriteria) > 0 {
		items := make([]domain.AcceptanceCheckItem, 0, len(parsed.AcceptanceCriteria))
		for i, c := range parsed.AcceptanceCriteria {
			if t := strings.TrimSpace(c); t != "" {
				items = append(items, domain.AcceptanceCheckItem{
					SortOrder: i + 1,
					Title:     t,
					AIStatus:  "pending",
				})
			}
		}
		if len(items) > 0 {
			_, _ = w.deps.Repo.UpsertCheckItems(ctx, job.OrganizationID, job.RequirementID, items)
			logFn("ok", fmt.Sprintf("✓ 已自动生成 %d 条可执行验收标准，编码完成后将逐条举证核验", len(items)))
		}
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
		w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventAIWaiting,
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

	workDir, _ := job.Payload["work_dir"].(string)
	if workDir == "" && sbx != nil && sbxID != "" {
		if loc, ok := sbx.(sandbox.WorkDirLocator); ok {
			if found, exists := loc.WorkDir(sbxID); exists {
				workDir = found
			}
		}
	}

	start := time.Now()
	// 默认视为“未验证”，只有沙箱真实执行门禁且通过后才置为通过，避免无沙箱时门禁空转假成功。
	report := &testgate.GateReport{
		Passed:          false,
		BuildOK:         false,
		TestOK:          false,
		BaselineOK:      false,
		ErrorOutput:     "未找到可用的隔离沙箱，无法完成自动化基线与构建校验",
		BusinessSummary: "当前未检测到可用的运行环境，自动化自测未能执行。",
	}
	if sbx != nil && sbxID != "" {
		report, err = w.deps.Gate.Run(ctx, sbx, testgate.GateSpec{
			SandboxID: sbxID,
			WorkDir:   workDir,
			BuildCmd:  projDet.Project.BuildCmd,
			TestCmd:   projDet.Project.TestCmd,
			Changed:   reqDet.FileChanges,
		}, logFn)
		if err != nil {
			report = &testgate.GateReport{Passed: false, ErrorOutput: err.Error(), BusinessSummary: "自动化自测执行异常：" + err.Error()}
		}
	} else {
		logFn("err", "未找到可用的隔离沙箱，验收门禁无法执行")
	}

	durMS := time.Since(start).Milliseconds()
	status := "passed"
	if report.Unverified {
		status = "unverified"
		logFn("info", "⚠️ "+report.ErrorOutput)
	} else if !report.Passed {
		status = "failed"
		logFn("err", "自动化自测未通过: "+report.ErrorOutput)
	} else {
		logFn("ok", "✓ "+report.BusinessSummary)
	}

	passedCount, failedCount, totalCount := report.PassedCount, report.FailedCount, report.TotalCount
	if totalCount == 0 {
		switch status {
		case "passed":
			passedCount, failedCount, totalCount = 1, 0, 1
		case "failed":
			passedCount, failedCount, totalCount = 0, 1, 1
		}
	}

	if runID != "" {
		var suites []map[string]any
		if len(report.Checks) > 0 {
			suites = make([]map[string]any, 0, len(report.Checks))
			for _, ck := range report.Checks {
				suites = append(suites, map[string]any{
					"id":          ck.ID,
					"name":        ck.Title,
					"category":    ck.Category,
					"status":      ck.Status,
					"summary":     ck.Summary,
					"duration_ms": ck.DurationMS,
					"command":     ck.Command,
					"output":      ck.Output,
				})
			}
		} else {
			suites = []map[string]any{
				{
					"name":        "自动化自测检查",
					"status":      status,
					"summary":     report.BusinessSummary,
					"build_ok":    report.BuildOK,
					"test_ok":     report.TestOK,
					"baseline_ok": report.BaselineOK,
					"unverified":  report.Unverified,
					"error":       report.ErrorOutput,
				},
			}
		}
		_, _ = w.deps.Repo.SaveTestRun(ctx, domain.TestRun{
			RequirementID: job.RequirementID,
			RunID:         runID,
			Attempt:       max(1, reqDet.Requirement.CurrentRound),
			Status:        status,
			Passed:        passedCount,
			Failed:        failedCount,
			Total:         totalCount,
			Suites:        suites,
			DurationMS:    durMS,
		})
	}

	profile := domain.ProfileForProjectType(projDet.Project.ProjectType)
	previewURL := ""
	staticRoot := ""
	if w.deps.Preview != nil && (profile.SupportsWebPreview || profile.Type == "general") {
		if strings.HasPrefix(report.PreviewURL, "http") {
			_ = w.deps.Preview.Register(job.RequirementID, report.PreviewURL)
			if sbxID != "" {
				_ = w.deps.Preview.Register(sbxID, report.PreviewURL)
			}
			previewURL = "/preview/" + job.RequirementID + "/"
		} else if sr := findStaticPreviewDir(workDir); sr != "" {
			staticRoot = sr
			w.deps.Preview.RegisterStaticDir(job.RequirementID, staticRoot)
			previewURL = "/preview/" + job.RequirementID + "/"
			logFn("ok", "✓ 检测到可预览静态页面目录，已自动挂载预览: "+staticRoot)
		}
	}

	// 按项目形态全部分流执行专项运行时体检（5 类项目各走专属验收校验管道）：
	// - web     : 真实无头 Chromium 打开与双端截图体检
	// - cli     : 自动探测入口并运行 --help 命令行冒烟体检
	// - backend : 自动扫描接口路由声明并关联测试通过状态
	// - desktop : 识别桌面端框架与安装包/可执行产物
	// - general : 检查 README 文档、测试文件数与构建产物完整性
	var (
		screenshotPaths     []string
		cliVerification     *testgate.CLIVerifyResult
		backendVerification *testgate.BackendVerifyResult
		desktopVerification *testgate.DesktopVerifyResult
		generalVerification *testgate.GeneralVerifyResult
	)
	if report.Passed || report.Unverified {
		switch profile.Type {
		case "web":
			if strings.HasPrefix(report.PreviewURL, "http") || staticRoot != "" {
				artifactDir := filepath.Join(os.TempDir(), "matrix-artifacts")
				vis := testgate.RunVisualSmokeCheck(ctx, report.PreviewURL, staticRoot, artifactDir, job.RequirementID)
				if vis.Check.Title != "" {
					report.Checks = append(report.Checks, vis.Check)
					report.Artifacts = append(report.Artifacts, vis.Artifacts...)
					screenshotPaths = append(screenshotPaths, vis.ScreenshotPaths...)
					if vis.Check.Status == "passed" {
						logFn("ok", "✓ "+vis.Check.Summary)
					} else if vis.Check.Status == "failed" {
						logFn("err", "⚠️ "+vis.Check.Summary)
					}
				}
			}
		case "cli":
			cliRes := testgate.RunCLISmokeCheck(ctx, sbx, sbxID, workDir)
			cliVerification = &cliRes
			if cliRes.Check.Title != "" {
				report.Checks = append(report.Checks, cliRes.Check)
				if cliRes.Check.Status == "passed" {
					logFn("ok", "✓ "+cliRes.Check.Summary)
				} else if cliRes.Check.Status == "failed" {
					logFn("err", "⚠️ "+cliRes.Check.Summary)
				}
			}
		case "backend":
			beRes := testgate.RunBackendSmokeCheck(workDir, report.TestOK)
			backendVerification = &beRes
			if beRes.Check.Title != "" {
				report.Checks = append(report.Checks, beRes.Check)
				logFn("ok", "✓ "+beRes.Check.Summary)
			}
		case "desktop":
			dtRes := testgate.RunDesktopArtifactCheck(workDir)
			desktopVerification = &dtRes
			if dtRes.Check.Title != "" {
				report.Checks = append(report.Checks, dtRes.Check)
				logFn("ok", "✓ "+dtRes.Check.Summary)
			}
		default:
			genRes := testgate.RunGeneralDeliverableCheck(workDir)
			generalVerification = &genRes
			if genRes.Check.Title != "" {
				report.Checks = append(report.Checks, genRes.Check)
				logFn("ok", "✓ "+genRes.Check.Summary)
			}
		}
	}

	// 高风险需求识别：命中支付、认证权限、个人敏感信息、数据删除/迁移/批量操作、外部集成等特征时，
	// 自动标记为高风险并要求在上线前完成管理员技术复核。
	verifyAutoFixRound := 0
	if rawRound, ok := job.Payload["verify_autofix_round"].(float64); ok {
		verifyAutoFixRound = int(rawRound)
	} else if rawRound, ok := job.Payload["verify_autofix_round"].(int); ok {
		verifyAutoFixRound = rawRound
	}
	checkTitles := make([]string, 0, len(reqDet.CheckItems))
	for _, ci := range reqDet.CheckItems {
		checkTitles = append(checkTitles, ci.Title)
	}
	riskLevel, riskReasons := domain.AssessRequirementRisk(reqDet.Requirement.Title, reqDet.Requirement.Description, checkTitles)

	// 自动化门禁通过，或项目未配置构建/测试命令（标记为未验证，交由人工验收环境兜底）时，进入人工验收阶段。
	if report.Passed || report.Unverified {
		if runID != "" {
			gateResults := map[string]any{
				"build_ok":         report.BuildOK,
				"test_ok":          report.TestOK,
				"baseline_ok":      report.BaselineOK,
				"unverified":       report.Unverified,
				"auto_detected":    report.AutoDetected,
				"business_summary": report.BusinessSummary,
				"checks":           report.Checks,
				"project_type":     profile.Type,
				"risk_level":       riskLevel,
			}
			if cliVerification != nil && len(cliVerification.Samples) > 0 {
				gateResults["cli_verification"] = cliVerification.Samples
			}
			if backendVerification != nil {
				gateResults["api_verification"] = backendVerification
			}
			if desktopVerification != nil {
				gateResults["desktop_verification"] = desktopVerification
			}
			if generalVerification != nil {
				gateResults["general_verification"] = generalVerification
			}
			if riskLevel == "high" {
				gateResults["risk_reasons"] = riskReasons
				_, _ = w.deps.Repo.AppendAuditLog(ctx, domain.AuditLog{
					OrganizationID: job.OrganizationID,
					ActorEmail:     "system",
					Action:         "requirement.high_risk_detected",
					ResourceType:   "requirement",
					ResourceID:     job.RequirementID,
					Summary:        "高风险需求命中特征：" + strings.Join(riskReasons, "、") + "，上线前需管理员完成技术复核",
					Metadata:       map[string]any{"risk_level": "high", "reasons": riskReasons},
				})
			}
			// 独立验收测试智能体（Verify Agent）：与编码智能体完全隔离，仅授予只读代码浏览、
			// 沙箱只读测试命令与真实截图审查权限，客观核验验收标准与严重视觉缺陷。
			var verifyRes *agent.VerifyResult
			if len(reqDet.CheckItems) > 0 || (profile.SupportsVisualCheck && len(screenshotPaths) > 0) {
				changedPaths := make([]string, 0, len(reqDet.FileChanges))
				for _, fc := range reqDet.FileChanges {
					changedPaths = append(changedPaths, fmt.Sprintf("%s (+%d/-%d)", fc.Path, fc.Additions, fc.Deletions))
				}
				gateEvidence := ""
				if rawDetails, jerr := json.Marshal(map[string]any{
					"passed":       report.Passed,
					"unverified":   report.Unverified,
					"build_ok":     report.BuildOK,
					"test_ok":      report.TestOK,
					"baseline_ok":  report.BaselineOK,
					"error_output": report.ErrorOutput,
					"details":      report.Details,
				}); jerr == nil {
					gateEvidence = string(rawDetails)
				}
				styleSpecMD := ""
				if projDet.Style != nil {
					styleSpecMD = projDet.Style.CompiledSpecMD
				}
				llmReq := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "standard")
				quotaOK := true
				var verifyBudgetGuard harness.BudgetGuard
				if w.deps.Billing != nil && !llmReq.IsBYOK && llmReq.EngineCode != "" {
					if qerr := w.deps.Billing.CheckQuota(ctx, job.OrganizationID, 1); qerr != nil {
						quotaOK = false
						logFn("info", fmt.Sprintf("组织额度不足，跳过独立验收智能体自检（已保留客观门禁结果）：%v", qerr))
					} else {
						var lastTokens int64
						verifyBudgetGuard = func(bctx context.Context, totalIn, totalOut int64) error {
							total := totalIn + totalOut
							delta := total - lastTokens
							if delta < 0 {
								delta = total
							}
							lastTokens = total
							estimated := w.deps.Billing.EstimateUsageMicros(bctx, llmReq.EngineCode, delta)
							if estimated <= 0 {
								estimated = 1
							}
							return w.deps.Billing.CheckQuota(bctx, job.OrganizationID, estimated)
						}
					}
				}
				if quotaOK {
					verifyCtx, cancelVerify := context.WithTimeout(ctx, 3*time.Minute)
					verifyCtx = llm.WithUsageScope(verifyCtx, llm.UsageScope{
						OrganizationID: job.OrganizationID,
						ProjectID:      job.ProjectID,
						RequirementID:  job.RequirementID,
						JobID:          job.ID,
						Phase:          "verify",
					})
					reqDesc := reqDet.Requirement.ClarifiedPRD
					if strings.TrimSpace(reqDesc) == "" {
						reqDesc = reqDet.Requirement.Description
					}
					var verr error
					verifyRes, verr = agent.NewVerifyAgent(w.deps.Gateway).Execute(verifyCtx, agent.VerifyRequest{
						ProjectName:            projDet.Project.Name,
						ProjectType:            projDet.Project.ProjectType,
						RequirementTitle:       reqDet.Requirement.Title,
						RequirementDescription: reqDesc,
						StyleSpecMD:            styleSpecMD,
						CheckItems:             reqDet.CheckItems,
						ChangedFiles:           changedPaths,
						GateEvidence:           gateEvidence,
						ScreenshotPaths:        screenshotPaths,
						SupportsVisualCheck:    profile.SupportsVisualCheck && len(screenshotPaths) > 0,
						Sandbox:                sbx,
						SandboxID:              sbxID,
						LLMRequest:             llmReq,
						Timeout:                3 * time.Minute,
						BudgetGuard:            verifyBudgetGuard,
						OnEvent: func(ev agent.Event) {
							logFn(ev.Kind, "[独立验收] "+ev.Text)
						},
					})
					cancelVerify()
					if verr != nil {
						logFn("info", fmt.Sprintf("独立验收智能体执行遇到异常（已保留客观门禁结果）：%v", verr))
					}
				}
				if verifyRes != nil {
					if verifyRes.CriteriaReport != nil {
						gateResults["criteria_verification"] = verifyRes.CriteriaReport
						roundNo := max(1, reqDet.Requirement.CurrentRound)
						byID := make(map[string]agent.VerifyCriteriaItem, len(verifyRes.CriteriaReport.Items))
						for _, vi := range verifyRes.CriteriaReport.Items {
							byID[vi.ID] = vi
						}
						updated := make([]domain.AcceptanceCheckItem, 0, len(reqDet.CheckItems))
						for _, ci := range reqDet.CheckItems {
							if vi, ok := byID[ci.ID]; ok {
								if vi.AIStatus != "" {
									ci.AIStatus = vi.AIStatus
								}
								if strings.TrimSpace(vi.Evidence) != "" {
									ci.Evidence = strings.TrimSpace(vi.Evidence)
								}
								ci.FixedInRound = &roundNo
							}
							updated = append(updated, ci)
						}
						if len(updated) > 0 {
							_, _ = w.deps.Repo.UpsertCheckItems(ctx, job.OrganizationID, job.RequirementID, updated)
							logFn("ok", fmt.Sprintf("✓ 独立验收智能体已逐条核验 %d 项验收标准：%s", len(updated), verifyRes.CriteriaReport.Summary))
						}
					}
					if verifyRes.UIReview != nil {
						gateResults["ui_review"] = verifyRes.UIReview
						logFn("ok", fmt.Sprintf("✓ 独立验收智能体界面视觉体检完成：%d 分（%s）", verifyRes.UIReview.Score, verifyRes.UIReview.Verdict))
					}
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
				"business_summary": fmt.Sprintf("第 %d 轮开发与独立自检已完成。变更摘要：%s", max(1, reqDet.Requirement.CurrentRound), summary),
			})

			// 构建阶段自检自修闭环：当独立验收智能体发现验收标准未通过或存在高严重度视觉缺陷时，
			// 自动退回编码智能体修复（最多自动回炉 1 次防死循环），修完复检后再交付真实验收台。
			if verifyRes != nil && (verifyRes.HasFailedCriteria || verifyRes.HasHighVisualIssue) &&
				verifyAutoFixRound < 1 &&
				w.shouldAutoFix(ctx, job.OrganizationID) &&
				w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project).ProviderType != "mock" {
				roundNo := max(1, reqDet.Requirement.CurrentRound)
				logFn("cmd", fmt.Sprintf("独立验收智能体发现待修复缺陷，已触发构建阶段自动回炉修复（第 %d 轮）", roundNo+1))
				_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusDeveloping, commitSHA, sbxID)
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
				if fixJob, jerr := w.deps.Repo.CreateJob(ctx, domain.Job{
					OrganizationID: job.OrganizationID,
					ProjectID:      job.ProjectID,
					RequirementID:  job.RequirementID,
					Kind:           "develop",
					Title:          fmt.Sprintf("AI 独立自检自修 (第 %d 轮) · #%d %s", roundNo+1, reqDet.Requirement.SeqNumber, reqDet.Requirement.Title),
					Payload: map[string]any{
						"instruction":          verifyRes.FixInstruction,
						"verify_autofix_round": verifyAutoFixRound + 1,
					},
				}); jerr == nil {
					w.Enqueue(ctx, fixJob.ID)
				}
				return
			}
		}
		// 进入人工验收阶段：按组织套餐约定保活验收环境（体验 3 天 / 轻量 7 天 / 团队 14 天 / 企业 30 天），
		// 确保验收期内不因空闲被回收。
		retention := 7 * 24 * time.Hour
		if w.deps.Billing != nil {
			retention = w.deps.Billing.AcceptanceRetention(ctx, job.OrganizationID)
		}
		w.retainSandbox(sbxID, retention)
		if sbxID != "" {
			w.touchSandbox(sbxID)
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			reviewBody := fmt.Sprintf("项目「%s」的需求「%s」已完成开发与验收标准核验，点击进入验收确认。", projDet.Project.Name, reqDet.Requirement.Title)
			if riskLevel == "high" {
				reviewBody += " 该需求命中高风险特征（" + strings.Join(riskReasons, "、") + "），上线前需管理员完成技术复核。"
			}
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventReviewReady,
				fmt.Sprintf("需求 #%d 已就绪，请验收", reqDet.Requirement.SeqNumber),
				reviewBody,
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
					"instruction":          "最终客观验收门禁未通过，请结合已有上下文与以下报错定位并修复代码，修复后自测验证：\n" + report.ErrorOutput,
					"verify_autofix_round": verifyAutoFixRound,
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
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventDeployFailed,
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
	// 若为一键版本回滚（rollback_of 非空）：平台托管静态站走同一静态发布管道，交换当前版本与上一版本目录；
	// 容器/SSH 部署则定位历史镜像标签秒级重启容器。
	if rollbackOf != "" && isSafeStaticSlug(projDet.Project.Slug) {
		slug := projDet.Project.Slug
		// 与正式发布共用租户隔离目录：live/<orgID>/<slug>，避免多租户同名 slug 互相覆盖与串站。
		liveDir, dirOK := preview.HostedLiveDir(job.OrganizationID, slug)
		if dirOK {
			liveRoot := filepath.Dir(liveDir)
			backupDir := filepath.Join(liveRoot, "."+slug+"-previous")
			_, liveManifestErr := os.Stat(filepath.Join(liveDir, ".matrix-release.json"))
			_, backupManifestErr := os.Stat(filepath.Join(backupDir, ".matrix-release.json"))
			if liveManifestErr == nil && backupManifestErr == nil {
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
				tmpDir := filepath.Join(liveRoot, "."+slug+"-rollback-"+job.ID[:min(8, len(job.ID))])
				_ = os.RemoveAll(tmpDir)
				if rerr := os.Rename(liveDir, tmpDir); rerr != nil {
					failDeploy("切换静态回滚目录失败: " + rerr.Error())
					return
				}
				if rerr := os.Rename(backupDir, liveDir); rerr != nil {
					_ = os.Rename(tmpDir, liveDir)
					failDeploy("恢复上一静态发布版本失败: " + rerr.Error())
					return
				}
				_ = os.Rename(tmpDir, backupDir)
				manifest := fmt.Sprintf(`{"version_tag":%q,"commit_sha":%q,"requirement_id":%q,"rollback_of":%q,"deployed_at":%q}`,
					targetTag, commitSHA, reqID, rollbackOf, time.Now().UTC().Format(time.RFC3339))
				if werr := os.WriteFile(filepath.Join(liveDir, ".matrix-release.json"), []byte(manifest), 0o644); werr != nil {
					logFn("err", "写入回滚发布清单失败: "+werr.Error())
				}
				livePath := "/apps/" + slug + "/"
				logFn("ok", fmt.Sprintf("✓ 静态应用已回滚至上一发布版本 %s：%s", targetTag, livePath))
				if w.deps.Preview != nil {
					w.deps.Preview.RegisterStaticDir(preview.HostedAppKey(job.OrganizationID, slug), liveDir)
				}
				durMS := time.Since(start).Milliseconds()
				if depID != "" {
					_ = w.deps.Repo.UpdateDeploymentStatus(ctx, depID, "active", "blue", []domain.DeploymentStep{
						{Name: "定位历史发布版本 " + targetTag, Status: "succeeded", DurationMS: max(50, durMS/2)},
						{Name: "切换静态发布目录 " + livePath, Status: "succeeded", DurationMS: max(50, durMS/2)},
					}, durMS)
				}
				if reqID != "" {
					_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, reqID, domain.StatusDeployed, commitSHA, "")
				}
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
				w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, targetTag, "静态应用已一键回滚至 "+livePath)
				return
			}
		}
	}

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
			AppPort:      8080,
			HealthPath:   "/api/health",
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
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventDeploySucceeded,
				"应用已一键回滚至 "+targetTag, res.Message, "deployment", depID)
		}
		return
	}

	deployDir := filepath.Join(os.TempDir(), "matrix-sandboxes", "deploy-"+job.ID[:min(8, len(job.ID))])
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
			usedRef := releaseRef
			// 每次尝试独立计时，避免回退分支复用首次 clone 已耗尽的超时上下文。
			cloneAttempt := func(ref string) error {
				attemptCtx, attemptCancel := context.WithTimeout(ctx, 20*time.Second)
				defer attemptCancel()
				return w.deps.Git.Clone(attemptCtx, repo.RepoURL, ref, repoDest, gitToken)
			}
			cerr := cloneAttempt(releaseRef)
			if cerr != nil && releaseRef != defBranch {
				// 若该仓库未打该标签，回退拉取已合并的默认主分支（或需求分支兼容历史数据）。
				usedRef = defBranch
				cerr = cloneAttempt(defBranch)
			}
			if cerr != nil && branchName != "" && branchName != defBranch {
				usedRef = branchName
				cerr = cloneAttempt(branchName)
			}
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
	if staticRoot != "" && hasDockerfile != nil && isPlatformTarget {
		slug := projDet.Project.Slug
		if !isSafeStaticSlug(slug) {
			failDeploy("项目标识（slug）不合法，拒绝发布静态产物")
			return
		}
		// 原子发布：先完整拷贝到暂存目录，再通过目录交换切换线上版本；中途失败时恢复上一版本，避免 RemoveAll 后拷贝失败导致线上版本丢失。
		// 发布目录按租户隔离：live/<orgID>/<slug>，杜绝跨租户同名 slug 互相覆盖与串站。
		liveDir, dirOK := preview.HostedLiveDir(job.OrganizationID, slug)
		if !dirOK {
			failDeploy("项目或组织标识不合法，拒绝发布静态产物")
			return
		}
		liveRoot := filepath.Dir(liveDir)
		if err := os.MkdirAll(liveRoot, 0o755); err != nil {
			failDeploy("创建静态托管根目录失败: " + err.Error())
			return
		}
		stagingDir := filepath.Join(liveRoot, "."+slug+"-staging-"+job.ID[:min(8, len(job.ID))])
		backupDir := filepath.Join(liveRoot, "."+slug+"-previous")
		_ = os.RemoveAll(stagingDir)
		if err := copyDirContents(staticRoot, stagingDir); err != nil {
			_ = os.RemoveAll(stagingDir)
			failDeploy("拷贝静态发布产物失败: " + err.Error())
			return
		}
		// 写入版本清单，便于验收版本与上线版本一致性核对。
		manifest := fmt.Sprintf(`{"version_tag":%q,"commit_sha":%q,"requirement_id":%q,"deployed_at":%q}`,
			versionTag, commitSHA, reqID, time.Now().UTC().Format(time.RFC3339))
		if werr := os.WriteFile(filepath.Join(stagingDir, ".matrix-release.json"), []byte(manifest), 0o644); werr != nil {
			_ = os.RemoveAll(stagingDir)
			failDeploy("写入发布清单失败: " + werr.Error())
			return
		}
		_ = os.RemoveAll(backupDir)
		hadLive := false
		if _, statErr := os.Stat(liveDir); statErr == nil {
			if rerr := os.Rename(liveDir, backupDir); rerr != nil {
				_ = os.RemoveAll(stagingDir)
				failDeploy("切换静态发布目录失败: " + rerr.Error())
				return
			}
			hadLive = true
		}
		if rerr := os.Rename(stagingDir, liveDir); rerr != nil {
			if hadLive {
				_ = os.Rename(backupDir, liveDir)
			}
			_ = os.RemoveAll(stagingDir)
			failDeploy("启用静态发布产物失败: " + rerr.Error())
			return
		}
		// 保留上一版本目录（.<slug>-previous）作为一键回滚槽位；首次发布无上一版本时清理陈旧备份。
		if !hadLive {
			_ = os.RemoveAll(backupDir)
		}
		if w.deps.Preview != nil {
			w.deps.Preview.RegisterStaticDir(preview.HostedAppKey(job.OrganizationID, slug), liveDir)
		}
		durMS := time.Since(start).Milliseconds()
		livePath := "/apps/" + slug + "/"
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
		w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, "静态应用已发布至 "+livePath)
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
		runCtx = llm.WithUsageScope(runCtx, llm.UsageScope{
			OrganizationID: job.OrganizationID,
			ProjectID:      job.ProjectID,
			RequirementID:  reqID,
			JobID:          job.ID,
			Phase:          "deploy",
		})

		var budgetGuard func(ctx context.Context, totalIn, totalOut int64) error
		if w.deps.Billing != nil && !llmReq.IsBYOK && llmReq.EngineCode != "" {
			var lastTokens int64
			budgetGuard = func(bctx context.Context, totalIn, totalOut int64) error {
				total := totalIn + totalOut
				delta := total - lastTokens
				if delta < 0 {
					delta = total
				}
				lastTokens = total
				estimated := w.deps.Billing.EstimateUsageMicros(bctx, llmReq.EngineCode, delta)
				if estimated <= 0 {
					estimated = 1
				}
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

		// 部署 Agent 的平台引擎用量已由网关观察者按调用逐条计入 usage_charges，无需在此重复扣费。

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
		w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, firstNonEmptyStr(aiRes.AccessURL, "应用已通过 AI 自主部署并完成健康验证"))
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
		AppPort:      8080,
		HealthPath:   "/api/health",
		BuildCmd:     projDet.Project.BuildCmd,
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
	w.notifyDeploySucceeded(ctx, job.OrganizationID, depID, projDet.Project.Name, versionTag, res.Message)
}

// notifyDeploySucceeded 在任意部署路径（静态托管 / AI 部署 / 适配器部署 / 回滚）成功后统一发送发布成功通知。
func (w *Worker) notifyDeploySucceeded(ctx context.Context, orgID, depID, projectName, versionTag, detail string) {
	if w.deps.Notifier == nil {
		return
	}
	title := "应用已发布上线"
	if strings.TrimSpace(versionTag) != "" {
		title = "应用已发布上线：" + versionTag
	}
	body := strings.TrimSpace(fmt.Sprintf("项目「%s」%s", projectName, detail))
	w.deps.Notifier.Send(ctx, orgID, domain.NotifyEventDeploySucceeded, title, body, "deployment", depID)
}

// isSafeStaticSlug 校验托管静态发布目录名，避免路径穿越。
func isSafeStaticSlug(slug string) bool {
	if len(slug) < 2 || len(slug) > 41 {
		return false
	}
	for i, ch := range slug {
		if ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || (ch == '-' && i > 0) {
			continue
		}
		return false
	}
	return true
}

func firstNonEmptyStr(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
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

// resolveLLMRequest 解析本次调用使用的模型渠道：优先平台内置引擎（标准档），其次组织 BYOK 渠道，最后回退模拟引擎。
func (w *Worker) resolveLLMRequest(ctx context.Context, orgID string, proj domain.Project) llm.ChatRequest {
	return w.resolveLLMRequestTier(ctx, orgID, proj, "standard")
}

// resolveLLMRequestTier 按期望档位选择平台内置引擎；平台引擎不可用时回退组织 BYOK（IsBYOK=true），均不可用时回退 mock。
func (w *Worker) resolveLLMRequestTier(ctx context.Context, orgID string, proj domain.Project, preferTier string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "mock-coder"}
	// 1. 平台内置多引擎目录：按档位与排序选择已启用且已配置密钥的引擎，用量由平台统一计量。
	if engines, err := w.deps.Repo.ListAIEngines(ctx); err == nil {
		if engine, apiKey, ok := llm.SelectPlatformEngine(engines, preferTier); ok {
			return llm.ChatRequest{
				EngineCode:   engine.Code,
				ProviderType: engine.ProviderType,
				BaseURL:      engine.BaseURL,
				Model:        engine.Model,
				APIKey:       apiKey,
				IsBYOK:       false,
			}
		}
	}
	// 2. 组织 BYOK 渠道（高级选项，费用由组织自行与模型供应商结算）。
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

// resolveSandboxDriver 统一返回平台部署配置的沙箱驱动。
// 旧实现会读取组织设置 settings["sandbox_mode"] 并默认回落 local，导致租户可绕过平台隔离基线在控制面宿主机执行命令；
// 现改为只信任平台配置（且生产环境由 config.Load 与驱动注册双重禁用 local）。
func (w *Worker) resolveSandboxDriver(_ context.Context, _ string) string {
	driver := strings.ToLower(strings.TrimSpace(w.deps.SandboxDriver))
	if driver == "" {
		return "docker"
	}
	return driver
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

// resolveProjectGitToken 解析项目 Git 访问令牌：优先取最新的 git_credential 密钥，
// 其次回退项目显式绑定的 git_secret_id，最后兼容项目环境变量 GIT_TOKEN（与设置页连通性测试、PR 推码保持一致）。
func (w *Worker) resolveProjectGitToken(ctx context.Context, orgID, projectID string) string {
	if w.deps.Cipher == nil || projectID == "" {
		return ""
	}
	if secrets, err := w.deps.Repo.ListSecrets(ctx, orgID); err == nil {
		var latestID string
		var latestAt time.Time
		for _, sec := range secrets {
			if sec.ProjectID == projectID && sec.Kind == "git_credential" {
				if latestID == "" || sec.CreatedAt.After(latestAt) {
					latestID = sec.ID
					latestAt = sec.CreatedAt
				}
			}
		}
		if latestID != "" {
			if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, latestID); gerr == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
			}
		}
	}
	if det, derr := w.deps.Repo.GetProjectDetail(ctx, orgID, projectID); derr == nil && det != nil && det.Project.GitSecretID != "" {
		if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, det.Project.GitSecretID); gerr == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	plain, secretID, err := w.deps.Repo.GetProjectEnvVarRaw(ctx, orgID, projectID, "GIT_TOKEN")
	if err == nil {
		if strings.TrimSpace(plain) != "" {
			return strings.TrimSpace(plain)
		}
		if secretID != "" {
			if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, secretID); gerr == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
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
