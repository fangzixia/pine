// Package worker 实现异步研发流水线执行引擎，串联队列抢占、隔离沙箱、多轮 Tool-Calling Agent、门禁测试、Token 统计与发布部署。
package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"pine/internal/agent"
	"pine/internal/crypto"
	"pine/internal/db"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/engine/builtin/harness"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/notify"
	"pine/internal/preview"
	"pine/internal/queue"
	"pine/internal/sandbox"
	"pine/internal/store"
	"pine/internal/testgate"
)

// maxAutoFixRounds 是自动化门禁失败或独立验收未通过后触发自动修复的统一轮次上限，
// 两条自动修复分支共用同一上限并逐轮递增 payload 中的 verify_autofix_round，避免无限循环消耗 Token。
const maxAutoFixRounds = 3

// Deps 定义启动异步流水线 Worker 所需的全部领域依赖。
type Deps struct {
	Repo      store.Repository
	PGQueue   *queue.PGQueue
	Cipher    *crypto.Cipher
	Sandbox   *sandbox.Manager
	Gateway   *llm.Gateway
	Executor  *agent.SystemEngineExecutor
	Gate      *testgate.Gate
	Git       *gitops.Client
	Deployers *deploy.Registry
	Preview   *preview.Proxy
	Notifier  *notify.Service
	Logger    *slog.Logger
	Workers   int
	// SandboxDriver 是平台部署配置指定的沙箱驱动（docker/cloud）。
	// 沙箱隔离级别属于平台级安全配置，租户组织设置无权覆盖。
	SandboxDriver string
}

// Worker 管理研发流水线异步任务的调度与执行。
type Worker struct {
	deps            Deps
	wakeCh          chan struct{}
	workerID        string
	mu              sync.Mutex
	activeSbx       map[string]string             // requirementID -> sandboxID
	sbxLastUsed     map[string]time.Time          // sandboxID -> last active time（供空闲 GC 回收）
	sbxDriver       map[string]string             // sandboxID -> 沙箱驱动名（供 GC 按正确驱动销毁）
	sbxOrg          map[string]string             // sandboxID -> organizationID（租约不可用时仍可按归属清理预览路由）
	sbxRequirement  map[string]string             // sandboxID -> requirementID（回收时清理绑定该沙箱的需求预览路由）
	retainedSbx     map[string]time.Time          // sandboxID -> 验收期保活截止时间（人工验收观察期内不回收）
	processing      map[string]struct{}           // jobID 去重，避免同一进程内并发重复执行同一任务
	runningCancels  map[string]context.CancelFunc // jobID -> 运行中任务取消函数，支撑主动取消与组织停用实时中断
	runningJobOrgs  map[string]string             // jobID -> organizationID，支撑按组织批量中止在途任务
	runningJobReqs  map[string]string             // jobID -> requirementID，支撑按需求一键中止全部在途阶段任务
	projectMemMu    sync.Mutex
	projectMemLocks map[string]*sync.Mutex // projectID -> 记忆写入互斥锁，串行化同项目热提取与 Auto-Dream 巩固
	wg              sync.WaitGroup         // 追踪全部后台协程以便进程退出时优雅等待收尾
	controls        *harness.ControlHub
	codexRefresher  *llm.CodexTokenRefresher
}

// Controls 返回运行中 Agent 会话的实时控制中心（供 HTTP 层注入纠偏指令或发送停止信号）。
func (w *Worker) Controls() *harness.ControlHub {
	return w.controls
}

// Git 返回 Worker 持有的共享 Git 客户端（携带按仓库串行化锁，供控制面与后台任务共用）。
func (w *Worker) Git() *gitops.Client {
	if w == nil {
		return nil
	}
	return w.deps.Git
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
		deps.Executor = agent.NewSystemEngineExecutor(deps.Gateway)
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
		deps:            deps,
		wakeCh:          make(chan struct{}, 1),
		workerID:        "worker-" + db.NewUUIDv7()[:8],
		activeSbx:       make(map[string]string),
		sbxLastUsed:     make(map[string]time.Time),
		sbxDriver:       make(map[string]string),
		sbxOrg:          make(map[string]string),
		sbxRequirement:  make(map[string]string),
		retainedSbx:     make(map[string]time.Time),
		processing:      make(map[string]struct{}),
		runningCancels:  make(map[string]context.CancelFunc),
		runningJobOrgs:  make(map[string]string),
		runningJobReqs:  make(map[string]string),
		projectMemLocks: make(map[string]*sync.Mutex),
		controls:        harness.NewControlHub(),
		codexRefresher:  llm.NewCodexTokenRefresher(),
	}
}

// withProjectMemoryLock 按项目串行化长期记忆的写入与整理操作，避免热缓存提取与 Auto-Dream 并发覆盖。
func (w *Worker) withProjectMemoryLock(projectID string, fn func()) {
	if w == nil || fn == nil {
		return
	}
	key := strings.TrimSpace(projectID)
	if key == "" {
		fn()
		return
	}
	w.projectMemMu.Lock()
	mu, ok := w.projectMemLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		w.projectMemLocks[key] = mu
	}
	w.projectMemMu.Unlock()

	mu.Lock()
	defer mu.Unlock()
	fn()
}

// Enqueue 唤醒后台 Worker 立即从 PostgreSQL 原子领取任务。
func (w *Worker) Enqueue(_ context.Context, jobID string) {
	if jobID == "" {
		return
	}
	select {
	case w.wakeCh <- struct{}{}:
	default:
	}
}

// Start 启动固定并发数的 Worker 协程池与沙箱空闲回收巡检，并在上下文取消时优雅退出。
func (w *Worker) Start(ctx context.Context) {
	// 启动时从数据库恢复未过期的沙箱保活租约，保证进程重启后人工验收环境不被空闲 GC 误回收。
	if err := w.restoreSandboxLeases(ctx); err != nil && w.deps.Logger != nil {
		w.deps.Logger.WarnContext(ctx, "恢复沙箱保活租约失败", "error", err)
	}
	for i := range w.deps.Workers {
		idx := i
		w.wg.Go(func() { w.loop(ctx, idx) })
	}
	w.wg.Go(func() { w.sandboxGCLoop(ctx) })
	w.wg.Go(func() { w.exportCleanupLoop(ctx) })
}

// Wait 阻塞等待全部 Worker 后台协程优雅退出（配合信号取消 ctx 使用）。
func (w *Worker) Wait() {
	if w == nil {
		return
	}
	w.wg.Wait()
}

// CancelRunningJob 主动取消当前进程内正在执行的指定任务上下文。
func (w *Worker) CancelRunningJob(jobID string) bool {
	if w == nil || strings.TrimSpace(jobID) == "" {
		return false
	}
	w.mu.Lock()
	cancel := w.runningCancels[jobID]
	w.mu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return false
}

// CancelRunningJobsByRequirement 主动取消当前进程内归属指定需求的全部运行中任务（覆盖分析、编码、测试、部署全阶段）。
func (w *Worker) CancelRunningJobsByRequirement(reqID string) int {
	reqID = strings.TrimSpace(reqID)
	if w == nil || reqID == "" {
		return 0
	}
	var cancels []context.CancelFunc
	w.mu.Lock()
	for jobID, rid := range w.runningJobReqs {
		if rid == reqID {
			if c := w.runningCancels[jobID]; c != nil {
				cancels = append(cancels, c)
			}
		}
	}
	w.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels)
}

// isRunCanceled 检查当前任务或所属需求是否已被用户主动取消；使用独立短超时上下文查询数据库，避免 ctx 已取消导致误判。
func (w *Worker) isRunCanceled(ctx context.Context, orgID, reqID, jobID string) bool {
	if errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	if w == nil || w.deps.Repo == nil {
		return false
	}
	checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if jobID != "" {
		if curJob, err := w.deps.Repo.GetJobByID(checkCtx, jobID); err == nil && curJob.Status == "canceled" {
			return true
		}
	}
	if orgID != "" && reqID != "" {
		if curReq, err := w.deps.Repo.GetRequirementDetail(checkCtx, orgID, reqID); err == nil && curReq.Requirement.Status == domain.StatusCancelled {
			return true
		}
	}
	return false
}

func (w *Worker) loop(ctx context.Context, idx int) {
	if w.deps.PGQueue == nil {
		if w.deps.Logger != nil {
			w.deps.Logger.ErrorContext(ctx, "未配置 PGQueue，Worker 消费循环退出", "worker_index", idx)
		}
		return
	}

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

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
		rec, err := w.deps.PGQueue.ClaimNext(ctx, workerID, "default", 5*time.Minute, w.deps.Workers)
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
	// 进程内并发去重，防止同一任务在同一 Worker 进程内被并发重复执行。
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
	// 执行前二次校验所属组织仍处于 active 状态，防止停用/删除窗口期内已被领取的任务继续消耗资源。
	if active, aerr := w.deps.Repo.IsOrgActive(ctx, job.OrganizationID); aerr == nil && !active {
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "canceled", 100, "组织已停用或删除，任务自动中止")
		return
	}
	// 无论由 PGQueue.ClaimNext 抢占还是直接唤起，均在开始执行时统一推进进度并发布 running 状态事件。
	if job.Status != "running" || job.Progress < 10 {
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "running", max(job.Progress, 10), "")
	}

	// 按组织 task_timeout_min 配置为单轮任务设置总超时上下文，并注册取消句柄支持接口主动中止与组织停用批量终止。
	jobCtx, cancelJob := context.WithTimeout(ctx, w.orgTaskTimeout(ctx, job.OrganizationID))
	w.mu.Lock()
	w.runningCancels[jobID] = cancelJob
	w.runningJobOrgs[jobID] = job.OrganizationID
	if job.RequirementID != "" {
		w.runningJobReqs[jobID] = job.RequirementID
	}
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.runningCancels, jobID)
		delete(w.runningJobOrgs, jobID)
		delete(w.runningJobReqs, jobID)
		w.mu.Unlock()
		cancelJob()
	}()

	// 任务执行期间为需求沙箱续期心跳，避免长耗时任务被空闲 GC 回收。
	if sbxID := w.sandboxForRequirement(job.RequirementID); sbxID != "" {
		hbCtx, stopHB := context.WithCancel(jobCtx)
		defer stopHB()
		go w.heartbeatSandbox(hbCtx, sbxID)
	}

	switch job.Kind {
	case "analyze":
		w.runAnalyze(jobCtx, job)
	case "develop", "build":
		w.runDevelop(jobCtx, job)
	case "test", "preview":
		w.runTest(jobCtx, job)
	case "merge":
		w.runMerge(jobCtx, job)
	case "deploy":
		w.runDeploy(jobCtx, job)
	case "learn":
		w.runLearn(jobCtx, job)
	case "export":
		w.runExport(jobCtx, job)
	default:
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "failed", 100, "未知任务类型: "+job.Kind)
	}
}

// failIfMockLLM 在未配置真实 AI 模型渠道时立即终止当前任务：不得由模拟引擎伪造分析、代码变更、测试通过或验收状态。
func (w *Worker) failIfMockLLM(ctx context.Context, job domain.Job, llmReq llm.ChatRequest, logFn func(kind, text string)) bool {
	if llmReq.ProviderType != "mock" {
		return false
	}
	const msg = "尚未配置可用的 AI 模型渠道，本次任务未执行。请先在设置中配置模型渠道后重试。"
	logFn("err", "✗ "+msg)
	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, msg)
	_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
	if w.deps.Notifier != nil {
		w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventAIWaiting,
			fmt.Sprintf("任务 %s 未执行", job.Title), msg, "requirement", job.RequirementID)
	}
	return true
}

// runAnalyze 执行深度代码感知的「AI 分析优化」阶段：
// 1. 准备并复用需求隔离沙箱与仓库代码，启动只读 AnalyzeAgent 探索真实代码库与参考附件；
// 2. 未配置模型、仓库同步失败、分析超时或未提交有效结构化结果时严格失败（绝不静默跳过进入编码）；
// 3. 分析成功后落库优化后需求说明、业务摘要与只读验收标准，每次均停在 plan_review 等待用户确认或调整。
