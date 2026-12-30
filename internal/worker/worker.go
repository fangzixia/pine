// Package worker 实现异步研发流水线执行引擎，串联队列抢占、隔离沙箱、多轮 Tool-Calling Agent、门禁测试、Token 统计与发布部署。
package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"pine/internal/agent"
	"pine/internal/agent/harness"
	"pine/internal/apperr"
	"pine/internal/crypto"
	"pine/internal/db"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/mcp"
	"pine/internal/notify"
	"pine/internal/preview"
	"pine/internal/queue"
	"pine/internal/sandbox"
	"pine/internal/sandbox/docker"
	"pine/internal/storage"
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
	Executor  *agent.DualExecutor
	Gate      *testgate.Gate
	Git       *gitops.Client
	Deployers *deploy.Registry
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
	deps           Deps
	wakeCh         chan struct{}
	workerID       string
	mu             sync.Mutex
	activeSbx      map[string]string    // requirementID -> sandboxID
	sbxLastUsed    map[string]time.Time // sandboxID -> last active time（供空闲 GC 回收）
	sbxDriver      map[string]string    // sandboxID -> 沙箱驱动名（供 GC 按正确驱动销毁）
	sbxOrg         map[string]string    // sandboxID -> organizationID（租约不可用时仍可按归属清理预览路由）
	sbxRequirement map[string]string    // sandboxID -> requirementID（回收时清理绑定该沙箱的需求预览路由）
	retainedSbx    map[string]time.Time // sandboxID -> 验收期保活截止时间（人工验收观察期内不回收）
	processing     map[string]struct{}  // jobID 去重，避免同一进程内并发重复执行同一任务
	orgRunning     map[string]int       // organizationID -> 当前并发执行任务数（落实组织 max_concurrency）
	orgSlotCh      chan struct{}        // 组织并发槽位释放唤醒通知
	controls       *harness.ControlHub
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
		deps:           deps,
		wakeCh:         make(chan struct{}, 1),
		workerID:       "worker-" + db.NewUUIDv7()[:8],
		activeSbx:      make(map[string]string),
		sbxLastUsed:    make(map[string]time.Time),
		sbxDriver:      make(map[string]string),
		sbxOrg:         make(map[string]string),
		sbxRequirement: make(map[string]string),
		retainedSbx:    make(map[string]time.Time),
		processing:     make(map[string]struct{}),
		orgRunning:     make(map[string]int),
		orgSlotCh:      make(chan struct{}, 1),
		controls:       harness.NewControlHub(),
	}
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
		go w.loop(ctx, i)
	}
	go w.sandboxGCLoop(ctx)
	go w.exportCleanupLoop(ctx)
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
// 确保人工验收期间预览环境稳定可用，与预置分享链接的有效期保持一致；
// 先写入数据库租约（持久化成功后才更新内存保活截止时间），写入失败只记录日志、不延长内存保活期，
// 使多副本与重启后仍以数据库租约为准，避免内存与数据库保活状态分叉。
func (w *Worker) retainSandbox(ctx context.Context, orgID, requirementID, sbxID string, ttl time.Duration) bool {
	sbxID = strings.TrimSpace(sbxID)
	orgID = strings.TrimSpace(orgID)
	requirementID = strings.TrimSpace(requirementID)
	if w == nil || sbxID == "" || ttl <= 0 {
		return false
	}
	now := time.Now()
	until := now.Add(ttl)
	w.mu.Lock()
	if prev, ok := w.retainedSbx[sbxID]; ok && prev.After(until) {
		until = prev
	}
	w.mu.Unlock()
	if w.deps.Repo == nil {
		// 未注入仓储依赖时退化为进程内保活。
		w.applyRetainedSandbox(sbxID, until)
		return true
	}
	if orgID == "" || requirementID == "" {
		if w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "沙箱保活租约缺少组织或需求归属，本次不延长内存保活期", "sandbox_id", sbxID)
		}
		return false
	}
	lease := domain.SandboxLease{
		SandboxID:      sbxID,
		OrganizationID: orgID,
		RequirementID:  requirementID,
		ExpiresAt:      until,
	}
	if err := w.deps.Repo.UpsertSandboxLease(ctx, lease); err != nil {
		if w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "持久化沙箱保活租约失败，本次不延长内存保活期", "sandbox_id", sbxID, "error", err)
		}
		return false
	}
	w.applyRetainedSandbox(sbxID, until)
	w.mu.Lock()
	w.sbxOrg[sbxID] = orgID
	w.sbxRequirement[sbxID] = requirementID
	w.mu.Unlock()
	return true
}

// applyRetainedSandbox 在持久化成功后更新内存保活截止时间（只增不减，避免较短 TTL 缩短既有保活期）。
func (w *Worker) applyRetainedSandbox(sbxID string, until time.Time) {
	w.mu.Lock()
	if prev, ok := w.retainedSbx[sbxID]; !ok || until.After(prev) {
		w.retainedSbx[sbxID] = until
	}
	w.mu.Unlock()
}

// RetainSandbox 供控制面（如创建外部预览分享链接时）延长指定沙箱的保活期并持久化租约，
// 确保分享链接有效期内沙箱不会被空闲回收，链接不会提前失效。
func (w *Worker) RetainSandbox(ctx context.Context, orgID, requirementID, sbxID string, ttl time.Duration) {
	if w == nil {
		return
	}
	if w.retainSandbox(ctx, orgID, requirementID, sbxID, ttl) {
		w.touchSandbox(sbxID)
	}
}

// loadSandboxLeases 从持久化存储读取全部沙箱保活租约。
func (w *Worker) loadSandboxLeases(ctx context.Context) ([]domain.SandboxLease, error) {
	if w == nil || w.deps.Repo == nil {
		return nil, nil
	}
	leases, err := w.deps.Repo.ListSandboxLeases(ctx)
	if err != nil {
		return nil, fmt.Errorf("读取沙箱保活租约失败: %w", err)
	}
	return leases, nil
}

// restoreSandboxLeases 在 Worker 启动时从数据库恢复未过期的保活租约到内存缓存，并清理已过期租约。
func (w *Worker) restoreSandboxLeases(ctx context.Context) error {
	leases, err := w.loadSandboxLeases(ctx)
	if err != nil {
		return err
	}
	w.applySandboxLeases(ctx, leases, time.Now())
	return nil
}

// applySandboxLeases 以数据库租约为准同步内存保活表：未过期租约合并进内存并补齐 GC 追踪，
// 已过期租约从内存移除、删除数据库记录并清理对应的沙箱与需求预览路由；
// 返回沙箱 ID 到组织 ID、需求 ID 的映射供 GC 阶段定位归属。
func (w *Worker) applySandboxLeases(ctx context.Context, leases []domain.SandboxLease, now time.Time) (map[string]string, map[string]string) {
	orgBySandbox := make(map[string]string, len(leases))
	reqBySandbox := make(map[string]string, len(leases))
	var expired []domain.SandboxLease
	w.mu.Lock()
	for _, lease := range leases {
		sbxID := strings.TrimSpace(lease.SandboxID)
		if sbxID == "" {
			continue
		}
		orgBySandbox[sbxID] = lease.OrganizationID
		if org := strings.TrimSpace(lease.OrganizationID); org != "" {
			w.sbxOrg[sbxID] = org
		}
		reqID := strings.TrimSpace(lease.RequirementID)
		if reqID != "" {
			reqBySandbox[sbxID] = reqID
			w.sbxRequirement[sbxID] = reqID
		}
		if lease.ExpiresAt.After(now) {
			if prev, ok := w.retainedSbx[sbxID]; !ok || lease.ExpiresAt.After(prev) {
				w.retainedSbx[sbxID] = lease.ExpiresAt
			}
			if _, ok := w.sbxLastUsed[sbxID]; !ok {
				w.sbxLastUsed[sbxID] = now
			}
			if _, ok := w.sbxDriver[sbxID]; !ok && strings.TrimSpace(w.deps.SandboxDriver) != "" {
				w.sbxDriver[sbxID] = w.deps.SandboxDriver
			}
			continue
		}
		expired = append(expired, lease)
		if until, ok := w.retainedSbx[sbxID]; ok && !until.After(now) {
			delete(w.retainedSbx, sbxID)
		}
	}
	w.mu.Unlock()
	for _, lease := range expired {
		sbxID := strings.TrimSpace(lease.SandboxID)
		if sbxID == "" || w.deps.Repo == nil {
			continue
		}
		if err := w.deps.Repo.DeleteSandboxLease(ctx, sbxID); err != nil {
			if appErr, ok := apperr.AsAppError(err); !ok || appErr.Code != "NOT_FOUND" {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "清理过期沙箱保活租约失败", "sandbox_id", sbxID, "error", err)
				}
			}
		}
		w.cleanupSandboxRoute(ctx, lease.OrganizationID, sbxID, lease.RequirementID)
	}
	return orgBySandbox, reqBySandbox
}

// cleanupSandboxRoute 在沙箱过期或回收后清理其持久化预览路由，并清理绑定该沙箱的需求预览路由，避免残留失效路由。
// requirementID 为空时尝试从内存的沙箱归属映射回查；只清理属于该组织且无其他活跃/保活沙箱承接该需求的路由键。
func (w *Worker) cleanupSandboxRoute(ctx context.Context, orgID, sbxID, requirementID string) {
	if w == nil || w.deps.Preview == nil {
		return
	}
	orgID = strings.TrimSpace(orgID)
	sbxID = strings.TrimSpace(sbxID)
	reqID := strings.TrimSpace(requirementID)
	if orgID == "" {
		return
	}
	now := time.Now()
	if reqID == "" && sbxID != "" {
		w.mu.Lock()
		reqID = strings.TrimSpace(w.sbxRequirement[sbxID])
		w.mu.Unlock()
	}
	if sbxID != "" {
		defer func() {
			w.mu.Lock()
			delete(w.sbxOrg, sbxID)
			delete(w.sbxRequirement, sbxID)
			w.mu.Unlock()
		}()
		if err := w.deps.Preview.Unregister(ctx, orgID, sbxID); err != nil && w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "清理沙箱预览路由失败", "sandbox_id", sbxID, "error", err)
		}
	}
	if reqID == "" || reqID == sbxID {
		return
	}
	// 需求预览路由以需求 ID 为键：若同一需求已有更新的活跃或保活沙箱承接，不得误删其路由。
	if w.otherSandboxActiveForRequirement(reqID, sbxID, now) {
		return
	}
	if err := w.deps.Preview.Unregister(ctx, orgID, reqID); err != nil && w.deps.Logger != nil {
		w.deps.Logger.WarnContext(ctx, "清理需求预览路由失败", "requirement_id", reqID, "error", err)
	}
}

// otherSandboxActiveForRequirement 判断除指定沙箱外是否还有活跃或处于未过期保活期内的沙箱绑定同一需求。
func (w *Worker) otherSandboxActiveForRequirement(reqID, sbxID string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if active := strings.TrimSpace(w.activeSbx[reqID]); active != "" && active != sbxID {
		return true
	}
	for other, until := range w.retainedSbx {
		if other == sbxID || !until.After(now) {
			continue
		}
		if w.sbxRequirement[other] == reqID {
			return true
		}
	}
	return false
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

// reconcileSandboxLeases 执行单轮沙箱租约对账与空闲回收。
// 读取租约失败时整轮跳过所有回收动作（不销毁沙箱、不删除数据库租约、不清理预览路由），
// 避免在数据库状态未知时误回收仍处于保活期的沙箱或误删有效路由。
func (w *Worker) reconcileSandboxLeases(ctx context.Context, now time.Time, idleTTL time.Duration) error {
	if w == nil || w.deps.Sandbox == nil {
		return nil
	}
	leases, err := w.loadSandboxLeases(ctx)
	if err != nil {
		return err
	}
	// 以数据库租约为准同步内存保活表，实现多副本保活共享与过期租约清理。
	orgBySandbox, reqBySandbox := w.applySandboxLeases(ctx, leases, now)
	type expiredSandbox struct {
		id     string
		driver string
		orgID  string
		reqID  string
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
			reqID := reqBySandbox[sbxID]
			if reqID == "" {
				reqID = w.sbxRequirement[sbxID]
			}
			orgID := orgBySandbox[sbxID]
			if orgID == "" {
				orgID = w.sbxOrg[sbxID]
			}
			expired = append(expired, expiredSandbox{
				id:     sbxID,
				driver: w.sbxDriver[sbxID],
				orgID:  orgID,
				reqID:  reqID,
			})
			delete(w.sbxLastUsed, sbxID)
			delete(w.sbxDriver, sbxID)
		}
	}
	w.mu.Unlock()
	for _, item := range expired {
		// 按创建该沙箱时的驱动销毁；驱动缺失时回退到默认驱动。
		drv, derr := w.deps.Sandbox.Driver(item.driver)
		if derr != nil {
			drv, derr = w.deps.Sandbox.Driver("")
		}
		if derr == nil {
			_ = drv.Destroy(ctx, item.id)
		}
		if w.deps.Repo != nil {
			if err := w.deps.Repo.DeleteSandboxLease(ctx, item.id); err != nil {
				if appErr, ok := apperr.AsAppError(err); !ok || appErr.Code != "NOT_FOUND" {
					if w.deps.Logger != nil {
						w.deps.Logger.WarnContext(ctx, "删除沙箱保活租约失败", "sandbox_id", item.id, "error", err)
					}
				}
			}
		}
		if item.orgID != "" {
			w.cleanupSandboxRoute(ctx, item.orgID, item.id, item.reqID)
		}
	}
	return nil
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
			if err := w.reconcileSandboxLeases(ctx, now, idleTTL); err != nil && w.deps.Logger != nil {
				w.deps.Logger.WarnContext(ctx, "读取沙箱保活租约失败，跳过本轮沙箱回收", "error", err)
			}
		}
	}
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
	// 无论由 PGQueue.ClaimNext 抢占还是直接唤起，均在开始执行时统一推进进度并发布 running 状态事件。
	if job.Status != "running" || job.Progress < 10 {
		_ = w.deps.Repo.UpdateJobState(ctx, jobID, "running", max(job.Progress, 10), "")
	}

	// 按组织 max_concurrency 配置限制单组织并发槽位，避免并发设置形同虚设。
	if !w.acquireOrgSlot(ctx, job.OrganizationID) {
		return
	}
	defer w.releaseOrgSlot(job.OrganizationID)

	// 按组织 task_timeout_min 配置为单轮任务设置总超时上下文。
	jobCtx, cancelJob := context.WithTimeout(ctx, w.orgTaskTimeout(ctx, job.OrganizationID))
	defer cancelJob()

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

	// 解析平台内置引擎或组织自有模型渠道与沙箱驱动；复杂编码阶段优先使用增强档位引擎。
	llmReq := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "enhanced")
	if w.failIfMockLLM(ctx, job, llmReq, logFn) {
		return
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

	envMap := make(map[string]string, len(projDet.EnvVars))
	for _, ev := range projDet.EnvVars {
		if !ev.IsSecret {
			envMap[ev.Key] = ev.Value
		}
	}
	inst, _, err := w.ensureRequirementSandbox(ctx, sbx, job, &projDet.Project, projDet.Resources, envMap, reqDet.Requirement, logFn)
	if err != nil {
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
			logFn("err", "✗ 项目仓库同步到隔离沙箱失败，已中止本轮编码：请检查仓库地址、访问令牌读写权限与沙箱网络连通性后重试")
			_ = w.deps.Repo.CloseStaleRuns(ctx, job.OrganizationID, job.RequirementID, "develop", "项目仓库同步到隔离沙箱失败")
			_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "项目仓库同步到隔离沙箱失败，请检查仓库地址、访问令牌权限与沙箱网络")
			_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
			return
		}
	}

	if llmReq.EngineCode != "" {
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
	if strings.TrimSpace(reqDet.Requirement.ClarifiedPRD) != "" {
		guidelines = strings.TrimSpace(guidelines + "\n\n【已确认的需求说明】\n" + strings.TrimSpace(reqDet.Requirement.ClarifiedPRD))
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
	devMemIndex := agent.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "develop")
	var readOnlyLLM *llm.ChatRequest
	if stdLLM := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "standard"); stdLLM.ProviderType != "" && stdLLM.ProviderType != "mock" {
		readOnlyLLM = &stdLLM
	}
	res, execErr := w.deps.Executor.Execute(runCtx, sbx, agent.ExecuteRequest{
		SandboxID:          inst.ID,
		AgentMode:          projDet.Project.AgentMode,
		CLIDriver:          projDet.Project.AgentCLIDriver,
		Title:              reqDet.Requirement.Title,
		Description:        reqDet.Requirement.Description,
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
		ResumeMessages:     resumeMsgs,
		OrganizationID:     job.OrganizationID,
		ProjectID:          job.ProjectID,
		RequirementID:      job.RequirementID,
		MemoryIndex:        devMemIndex,
		MemoryStore:        w.deps.Repo,
		SteerProvider: func() []string {
			return w.controls.DrainSteers(sess.ID)
		},
		OnTodosUpdate: func(todos []domain.AgentTodo) {
			sess.Todos = todos
			_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		},
		OnTurnComplete: func(_ int, _ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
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
		LLMRequest:         llmReq,
		ReadOnlyLLMRequest: readOnlyLLM,
		MCPServers:         mcpServers,
		MCPCreds:           mcpCreds,
		OnEvent: func(ev agent.Event) {
			_, _ = w.deps.Repo.AppendJobLogWithMeta(ctx, job.ID, ev.Kind, ev.Text, eventToLogMeta(sess.ID, ev))
		},
	})
	if execErr != nil {
		sess.Status = "failed"
		var failToolCalls, failAdds, failDels int
		var failTokIn, failTokOut int64
		if res != nil {
			if res.StopReason == "canceled" {
				sess.Status = "stopped"
			}
			if raw, merr := json.Marshal(res.Messages); merr == nil {
				sess.MessagesJSON = raw
			}
			sess.TotalInputTokens = res.TokenInput
			sess.TotalOutputTokens = res.TokenOutput
			sess.LastInputTokens = res.LastInputTokens
			failToolCalls = res.ToolCalls
			failAdds = res.Additions
			failDels = res.Deletions
			failTokIn = res.TokenInput
			failTokOut = res.TokenOutput
		}
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "failed", "", execErr.Error(), "", failToolCalls, failAdds, failDels, failTokIn, failTokOut)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, execErr.Error())
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", inst.ID)
		if res == nil || res.StopReason != "canceled" {
			w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "develop_failed", "")
		}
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
		_ = w.deps.Repo.FinishRun(ctx, runRec.ID, "succeeded", "会话已挂起等待人工确认", "", "", res.ToolCalls, res.Additions, res.Deletions, res.TokenInput, res.TokenOutput)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		return
	}

	sess.Status = "completed"
	sess.PendingInteraction = nil
	_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)

	commitSHA := "dev-" + db.NewUUIDv7()[:7]
	if repoReady {
		commitMsg := fmt.Sprintf("feat: #%d %s", reqDet.Requirement.SeqNumber, reqDet.Requirement.Title)
		if sha := w.commitAndPushWorkspaceRepositories(ctx, sbx, inst, projDet.Project, reqDet.Requirement.BranchName, commitMsg, gitToken, res.FileChanges, logFn); sha != "" {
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

	llmReq := w.resolveLLMRequestTier(ctx, job.OrganizationID, projDet.Project, "enhanced")
	if w.failIfMockLLM(ctx, job, llmReq, logFn) {
		return
	}
	if w.deps.Gateway == nil {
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
		if curJob, jerr := w.deps.Repo.GetJobByID(ctx, job.ID); jerr == nil && curJob.Status == "canceled" {
			return true
		}
		if curReq, rerr := w.deps.Repo.GetRequirementDetail(ctx, job.OrganizationID, job.RequirementID); rerr == nil && curReq.Requirement.Status == domain.StatusCancelled {
			return true
		}
		return false
	}
	handleCanceled := func(runID string) {
		sess.Status = "stopped"
		sess.PendingInteraction = nil
		_, _ = w.deps.Repo.UpsertAgentSession(ctx, sess)
		if runID != "" {
			_ = w.deps.Repo.FinishRun(ctx, runID, "failed", "", "用户已停止需求分析", "", 0, 0, 0, 0, 0)
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "canceled", 100, "用户已停止需求分析")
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

	envMap := make(map[string]string, len(projDet.EnvVars))
	for _, ev := range projDet.EnvVars {
		if !ev.IsSecret {
			envMap[ev.Key] = ev.Value
		}
	}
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

	runRec, runErr := w.deps.Repo.CreateRun(ctx, domain.RequirementRun{
		OrganizationID: job.OrganizationID,
		RequirementID:  job.RequirementID,
		SandboxID:      inst.ID,
		RoundNo:        round,
		Phase:          "analyze",
		Instruction:    instruction,
		CurrentAction:  "AI 只读分析代码库与优化需求中",
		AgentMode:      projDet.Project.AgentMode,
		LLMProvider:    llmReq.ProviderType,
		LLMModel:       llmReq.Model,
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
	analyzeMemIndex := agent.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "analyze")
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
		// 从可信 Git 基线（需求基线提交或远端默认分支跟踪引用）提取 tests/baseline 文件哈希；
		// 无法获得可信基线或工作目录无法被宿主读取时返回空表，由门禁退回路径规则并在日志中说明。
		baselineHashes := w.collectBaselineHashes(ctx, sbx, sbxID, workDir, projDet.Project, reqDet.Requirement, logFn)
		report, err = w.deps.Gate.Run(ctx, sbx, buildGateSpec(sbxID, workDir, projDet, reqDet, baselineHashes), logFn)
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

	profile, profileOK := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !profileOK {
		msg := fmt.Sprintf("项目类型（%s）未明确或不受支持，无法确定验收与部署方式，请先在项目设置中明确项目类型", projDet.Project.ProjectType)
		logFn("err", "✗ "+msg)
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, "", "")
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, msg)
		return
	}
	previewURL := ""
	staticRoot := ""
	previewServiceURL := ""
	autoPreview := w.shouldAutoPreview(ctx, job.OrganizationID)
	if autoPreview && w.deps.Preview != nil && profile.SupportsWebPreview {
		if strings.HasPrefix(report.PreviewURL, "http") {
			if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, job.RequirementID, report.PreviewURL); rerr != nil {
				logFn("err", "✗ 持久化需求预览路由失败: "+rerr.Error())
			}
			if sbxID != "" {
				if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, sbxID, report.PreviewURL); rerr != nil {
					logFn("err", "✗ 持久化沙箱预览路由失败: "+rerr.Error())
				}
			}
			previewURL = "/preview/" + job.RequirementID + "/"
		} else if sr := findWorkspaceStaticPreviewDir(workDir, projDet.Project.Repositories); sr != "" {
			staticRoot = sr
			if rerr := w.deps.Preview.RegisterStaticDir(ctx, job.OrganizationID, job.RequirementID, staticRoot); rerr != nil {
				logFn("err", "✗ 持久化静态预览路由失败: "+rerr.Error())
			}
			previewURL = "/preview/" + job.RequirementID + "/"
			logFn("ok", "✓ 检测到可预览静态页面目录，已自动挂载预览: "+staticRoot)
		}
	}
	// 动态 Web / 后端服务：按组织 auto_preview 配置在验收阶段自动启动真实应用进程，
	// 返回可达地址用于无头体检、人工预览与服务试跑；静态项目无需额外进程。
	if autoPreview && staticRoot == "" && sbx != nil && sbxID != "" && (profile.SupportsWebPreview || profile.Type == "backend") {
		startCmd, appPort, healthPath := detectRuntimeStartSpec(ctx, sbx, sbxID, projDet, profile)
		if startCmd != "" {
			envMap := make(map[string]string)
			for _, ev := range projDet.EnvVars {
				if !ev.IsSecret {
					envMap[ev.Key] = ev.Value
				}
			}
			runCtx, cancelRun := context.WithTimeout(ctx, 45*time.Second)
			internalURL, serr := sbx.StartApp(runCtx, sbxID, sandbox.StartAppSpec{
				StartCmd:   startCmd,
				AppPort:    appPort,
				HealthPath: healthPath,
				Env:        envMap,
			})
			cancelRun()
			if serr != nil || !strings.HasPrefix(internalURL, "http") {
				if serr != nil {
					logFn("err", "✗ 启动应用运行环境失败: "+serr.Error())
				}
			} else {
				previewServiceURL = internalURL
				report.PreviewURL = internalURL
				if w.deps.Preview != nil {
					if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, job.RequirementID, internalURL); rerr != nil {
						logFn("err", "✗ 持久化需求预览路由失败: "+rerr.Error())
					}
					if rerr := w.deps.Preview.Register(ctx, job.OrganizationID, sbxID, internalURL); rerr != nil {
						logFn("err", "✗ 持久化沙箱预览路由失败: "+rerr.Error())
					}
					previewURL = "/preview/" + job.RequirementID + "/"
				}
				logFn("ok", "✓ 已在隔离环境启动应用服务: "+startCmd)
			}
		}
	}

	// 按项目形态全部分流执行专项运行时体检（4 类项目各走专属验收校验管道）：
	// - web     : 真实无头 Chromium 打开与双端截图体检，用户在真实页面预览中人工验收
	// - cli     : 自动探测入口并运行 --help 命令集冒烟体检，构建产物持久化为可下载交付物
	// - backend : 自动扫描接口路由声明并关联测试通过状态，用户通过 HTTP 接口试调复核
	// - desktop : 识别桌面端框架与安装包/可执行产物，安装包持久化为可下载交付物
	var (
		screenshotPaths     []string
		cliVerification     *testgate.CLIVerifyResult
		backendVerification *testgate.BackendVerifyResult
		desktopVerification *testgate.DesktopVerifyResult
	)
	if report.Passed || report.Unverified {
		switch profile.Type {
		case "web":
			if strings.HasPrefix(report.PreviewURL, "http") || staticRoot != "" {
				artifactDir, aerr := storage.ArtifactDir(job.OrganizationID)
				if aerr != nil {
					logFn("err", "✗ 解析验收产物持久化目录失败: "+aerr.Error())
					artifactDir = ""
				}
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
			deliverables, derr := w.persistBuildDeliverables(ctx, sbx, sbxID, job.OrganizationID, job.RequirementID, workDir, "cli", nil)
			if derr != nil {
				logFn("err", "✗ 保存 CLI 构建产物失败: "+derr.Error())
			} else if len(deliverables) > 0 {
				report.Artifacts = append(report.Artifacts, deliverables...)
				logFn("ok", fmt.Sprintf("✓ 已归档 %d 个可下载构建产物，用户可在验收台直接下载", len(deliverables)))
			}
		case "backend":
			// 仅传入真实可达的 http(s) 服务地址；优先使用沙箱 StartApp 返回的内部地址，
			// 避免把 /preview/... 相对路由或未启动服务的空地址误当探测目标。
			probeBaseURL := backendProbeBaseURL(previewServiceURL, report.PreviewURL)
			beRes := testgate.RunBackendProbeCheck(ctx, sbx, sbxID, workDir, probeBaseURL, report.TestOK)
			backendVerification = &beRes
			if beRes.Check.Title != "" {
				report.Checks = append(report.Checks, beRes.Check)
				switch beRes.Check.Status {
				case "passed":
					logFn("ok", "✓ "+beRes.Check.Summary)
				case "failed":
					logFn("err", "⚠️ "+beRes.Check.Summary)
				default:
					logFn("info", "⚠️ "+beRes.Check.Summary)
				}
			}
		case "desktop":
			dtRes := testgate.RunDesktopArtifactCheck(ctx, sbx, sbxID, workDir)
			desktopVerification = &dtRes
			if dtRes.Check.Title != "" {
				report.Checks = append(report.Checks, dtRes.Check)
				logFn("ok", "✓ "+dtRes.Check.Summary)
			}
			deliverables, derr := w.persistBuildDeliverables(ctx, sbx, sbxID, job.OrganizationID, job.RequirementID, workDir, "desktop", dtRes.Artifacts)
			if derr != nil {
				logFn("err", "✗ 保存桌面端安装包失败: "+derr.Error())
			} else if len(deliverables) > 0 {
				report.Artifacts = append(report.Artifacts, deliverables...)
				logFn("ok", fmt.Sprintf("✓ 已归档 %d 个可下载桌面端构建产物，用户可在验收台直接下载", len(deliverables)))
			}
		}
	}

	verifyAutoFixRound := payloadAutoFixRound(job.Payload)

	// 自动化门禁通过，或项目未配置构建/测试命令（标记为未验证，交由人工验收环境兜底）时，进入人工验收阶段。
	if report.Passed || report.Unverified {
		if runID != "" {
			gateResults := map[string]any{
				"build_ok":            report.BuildOK,
				"test_ok":             report.TestOK,
				"baseline_ok":         report.BaselineOK,
				"unverified":          report.Unverified,
				"auto_detected":       report.AutoDetected,
				"business_summary":    report.BusinessSummary,
				"checks":              report.Checks,
				"preview_service_url": previewServiceURL,
				"project_type":        profile.Type,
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
			// 独立验收测试智能体（Verify Agent）：与编码智能体完全隔离，按客观门禁与改动规模分级执行
			// （Tier 1 单轮快速审阅 → Tier 2 只读沙箱深度核验），客观核验验收标准与严重视觉缺陷。
			var verifyRes *agent.VerifyResult
			if strings.TrimSpace(reqDet.Requirement.AcceptanceCriteria) != "" || (profile.SupportsVisualCheck && len(screenshotPaths) > 0) {
				changedPaths, codeDiff, diffTruncated, changedLines, hasCorePath := buildVerifyDiffContext(reqDet.FileChanges, runID, 12000)
				gateSummary := buildVerifyGateSummary(report)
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
				const verifyTimeout = 3 * time.Minute
				verifyCtx, cancelVerify := context.WithTimeout(ctx, verifyTimeout+10*time.Second)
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
				verifyMemIndex := agent.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "verify")
				var verr error
				verifyRes, verr = agent.NewVerifyAgent(w.deps.Gateway).Execute(verifyCtx, agent.VerifyRequest{
					ProjectName:            projDet.Project.Name,
					ProjectType:            projDet.Project.ProjectType,
					RequirementTitle:       reqDet.Requirement.Title,
					RequirementDescription: reqDesc,
					StyleSpecMD:            styleSpecMD,
					AcceptanceCriteria:     reqDet.Requirement.AcceptanceCriteria,
					ChangedFiles:           changedPaths,
					CodeDiff:               codeDiff,
					CodeDiffTruncated:      diffTruncated,
					ChangedLineCount:       changedLines,
					HasCorePathChange:      hasCorePath,
					GateFullyVerified:      report.FullyVerified(),
					GateSummary:            gateSummary,
					GateEvidence:           gateEvidence,
					ScreenshotPaths:        screenshotPaths,
					PreviewServiceURL:      previewServiceURL,
					SupportsVisualCheck:    profile.SupportsVisualCheck && len(screenshotPaths) > 0,
					Sandbox:                sbx,
					SandboxID:              sbxID,
					OrganizationID:         job.OrganizationID,
					ProjectID:              job.ProjectID,
					RequirementID:          job.RequirementID,
					MemoryIndex:            verifyMemIndex,
					MemoryStore:            w.deps.Repo,
					LLMRequest:             llmReq,
					Timeout:                verifyTimeout,
					OnEvent: func(ev agent.Event) {
						logFn(ev.Kind, "[独立验收] "+ev.Text)
					},
				})
				cancelVerify()
				if verr != nil {
					logFn("info", fmt.Sprintf("独立验收智能体执行遇到异常（已保留客观门禁结果）：%v", verr))
				}
				if llmReq.ProviderType != "mock" {
					if verifyRes != nil && verifyRes.Report != nil {
						gateResults["criteria_verification"] = verifyRes.Report
						logFn("ok", "✓ 独立验收智能体核验完成："+verifyRes.Report.Summary)
					} else {
						status := "error"
						failSummary := "独立验收智能体执行异常，未能生成结构化核验结论；本次已保留客观门禁结果，请在验收台人工复核。"
						if errors.Is(verr, context.DeadlineExceeded) {
							status = "timed_out"
							failSummary = "独立验收智能体在时限内未完成结论提交（已超时）；本次已保留客观门禁结果，请在验收台重点人工复核。"
						} else if verr != nil {
							failSummary = fmt.Sprintf("独立验收智能体执行异常（%s）；本次已保留客观门禁结果，请在验收台人工复核。", truncateLogText(verr.Error(), 240))
						}
						gateResults["criteria_verification"] = &agent.VerifyReportSummary{
							Passed:             false,
							Status:             status,
							Tier:               "deep_verify",
							Summary:            failSummary,
							VerificationMethod: "mixed",
						}
					}
					if verifyRes != nil && verifyRes.UIReview != nil {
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
					if _, aerr := w.deps.Repo.SaveAcceptanceArtifact(ctx, job.OrganizationID, art); aerr != nil && w.deps.Logger != nil {
						w.deps.Logger.WarnContext(ctx, "保存验收产物记录失败", "requirement_id", job.RequirementID, "artifact", art.Name, "error", aerr)
					}
				}
			}

			// 构建阶段自检自修闭环：当独立验收智能体发现验收标准未通过或存在高严重度视觉缺陷时，
			// 自动退回编码智能体修复；两条自动修复分支统一受 maxAutoFixRounds 限制并逐轮递增轮次，达到上限后标记失败交人工处理。
			if verifyRes != nil && (verifyRes.HasFailedChecks || verifyRes.HasHighVisualIssue) &&
				w.shouldAutoFix(ctx, job.OrganizationID) &&
				w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project).ProviderType != "mock" {
				roundNo := max(1, reqDet.Requirement.CurrentRound)
				nextRound, allowed := nextAutoFixRound(verifyAutoFixRound)
				if !allowed {
					detail := strings.TrimSpace(report.ErrorOutput)
					if detail == "" {
						detail = strings.TrimSpace(verifyRes.FixInstruction)
					}
					if detail == "" && verifyRes.Report != nil {
						detail = strings.TrimSpace(verifyRes.Report.Summary)
					}
					limitMsg := autoFixLimitMessage(detail)
					logFn("err", "✗ "+limitMsg)
					_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
					_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, limitMsg)
					w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_failed", "")
					return
				}
				logFn("cmd", fmt.Sprintf("独立验收智能体发现待修复缺陷，已触发构建阶段自动回炉修复（第 %d 轮，自动修复上限 %d 轮）", nextRound, maxAutoFixRounds))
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
						"verify_autofix_round": nextRound,
					},
				}); jerr == nil {
					w.Enqueue(ctx, fixJob.ID)
				}
				return
			}
		}
		// 进入人工验收阶段：验收环境保活 7 天，确保验收期内不因空闲被回收。
		w.retainSandbox(ctx, job.OrganizationID, job.RequirementID, sbxID, 7*24*time.Hour)
		if sbxID != "" {
			w.touchSandbox(sbxID)
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusReviewing, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_completed", "")
		if w.deps.Notifier != nil {
			reviewBody := fmt.Sprintf("项目「%s」的需求「%s」已完成开发与验收标准核验，点击进入验收确认。", projDet.Project.Name, reqDet.Requirement.Title)
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventReviewReady,
				fmt.Sprintf("需求 #%d 已就绪，请验收", reqDet.Requirement.SeqNumber),
				reviewBody,
				"requirement", job.RequirementID)
		}
	} else {
		// 测试失败自动修复策略：受统一轮次上限 maxAutoFixRounds 约束，达到上限后停止自动修复并标记失败，避免无限循环消耗额度。
		roundNo := max(1, reqDet.Requirement.CurrentRound)
		canAutoFix := w.shouldAutoFix(ctx, job.OrganizationID) && w.resolveLLMRequest(ctx, job.OrganizationID, projDet.Project).ProviderType != "mock"
		if canAutoFix {
			nextRound, allowed := nextAutoFixRound(verifyAutoFixRound)
			if !allowed {
				limitMsg := autoFixLimitMessage(report.ErrorOutput)
				logFn("err", "✗ "+limitMsg)
				_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, limitMsg)
				return
			}
			logFn("cmd", fmt.Sprintf("最终客观门禁未通过，正在把失败报告送回同一会话与沙箱继续修复（第 %d 轮，自动修复上限 %d 轮）", nextRound, maxAutoFixRounds))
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
					"verify_autofix_round": nextRound,
				},
			}); jerr == nil {
				w.Enqueue(ctx, fixJob.ID)
			}
			return
		}
		_ = w.deps.Repo.UpdateRequirementRuntime(ctx, job.OrganizationID, job.RequirementID, domain.StatusFailed, commitSHA, sbxID)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, report.ErrorOutput)
		w.EnqueueLearn(ctx, job.OrganizationID, job.ProjectID, job.RequirementID, "verify_failed", "")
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
	// 兜底拦截：仅 web 与 backend 允许部署，避免历史部署任务或旧会话续跑为 CLI/桌面端项目执行服务器部署。
	if profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType); !ok || !profile.SupportsHostedDeployment() {
		failDeploy("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物")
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
			_, liveManifestErr := os.Stat(filepath.Join(liveDir, ".pine-release.json"))
			_, backupManifestErr := os.Stat(filepath.Join(backupDir, ".pine-release.json"))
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
				if werr := os.WriteFile(filepath.Join(liveDir, ".pine-release.json"), []byte(manifest), 0o644); werr != nil {
					logFn("err", "写入回滚发布清单失败: "+werr.Error())
				}
				livePath := "/apps/" + slug + "/"
				logFn("ok", fmt.Sprintf("✓ 静态应用已回滚至上一发布版本 %s：%s", targetTag, livePath))
				if w.deps.Preview != nil {
					if rerr := w.deps.Preview.RegisterLiveDir(ctx, job.OrganizationID, preview.HostedAppKey(job.OrganizationID, slug), liveDir); rerr != nil {
						logFn("err", "✗ 持久化托管应用路由失败: "+rerr.Error())
					}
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
				{Name: "历史镜像回滚", Status: "succeeded", DurationMS: res.DurationMS},
			}, time.Since(start).Milliseconds())
		}
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
		if w.deps.Notifier != nil {
			w.deps.Notifier.Send(ctx, job.OrganizationID, domain.NotifyEventDeploySucceeded,
				"应用已一键回滚至 "+targetTag, res.Message, "deployment", depID)
		}
		return
	}

	deployDir, dirErr := storage.DeployDir(job.ID)
	if dirErr != nil {
		failDeploy("解析发布工作目录失败: " + dirErr.Error())
		return
	}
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

	// 2. 若为纯静态 Web 应用（存在 index.html 且无自定义 Dockerfile）且部署到本平台托管，直接发布到持久化托管目录 /apps/{slug}/。
	// 同时检查根目录与各仓库 mount_path 子目录，避免多仓库/挂载子目录结构下漏判静态入口或 Dockerfile。
	staticRoot := findWorkspaceStaticPreviewDir(deployDir, projDet.Project.Repositories)
	dockerfileDir := findWorkspaceDockerfileDir(deployDir, projDet.Project.Repositories)
	hasDockerfile := dockerfileDir != ""
	isPlatformTarget := providerName == "" || providerName == "docker_local"
	if staticRoot != "" && !hasDockerfile && isPlatformTarget {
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
		if werr := os.WriteFile(filepath.Join(stagingDir, ".pine-release.json"), []byte(manifest), 0o644); werr != nil {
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
			if rerr := w.deps.Preview.RegisterLiveDir(ctx, job.OrganizationID, preview.HostedAppKey(job.OrganizationID, slug), liveDir); rerr != nil {
				logFn("err", "✗ 持久化托管应用路由失败: "+rerr.Error())
			}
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

	// 若部署到本平台容器（docker_local）且项目配置了平台托管存储（PG/Redis/MinIO），
	// 先确保项目级持久化托管服务与专属网络就绪，并将网络名与连接变量透传给容器部署与 AI 部署代理。
	var managedDeploySvc docker.ManagedServicesResult
	if isPlatformTarget && len(projDet.Resources) > 0 && w.deps.Sandbox != nil {
		if drv, derr := w.deps.Sandbox.Driver("docker"); derr == nil {
			if dockerDrv, ok := drv.(*docker.Driver); ok {
				if svcRes, serr := dockerDrv.EnsureProjectServices(ctx, job.OrganizationID, job.ProjectID, projDet.Resources, logFn); serr != nil {
					failDeploy("准备项目持久化托管存储失败: " + serr.Error())
					return
				} else {
					managedDeploySvc = svcRes
				}
			}
		}
	}
	if managedDeploySvc.NetworkName != "" {
		var hintLines []string
		hintLines = append(hintLines, fmt.Sprintf("平台持久化托管存储网络：%s（本地 docker run 请加入 --network %s）", managedDeploySvc.NetworkName, managedDeploySvc.NetworkName))
		for k, v := range managedDeploySvc.EnvVars {
			hintLines = append(hintLines, fmt.Sprintf("托管存储环境变量：%s=%s", k, v))
		}
		managedHint := strings.Join(hintLines, "\n")
		if deployNotes != "" {
			deployNotes += "\n\n" + managedHint
		} else {
			deployNotes = managedHint
		}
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

		instruction, _ := job.Payload["instruction"].(string)

		deployMemIndex := agent.BuildMemoryIndex(ctx, w.deps.Repo, job.OrganizationID, job.ProjectID, "deploy")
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
			OrganizationID: job.OrganizationID,
			ProjectID:      job.ProjectID,
			MemoryIndex:    deployMemIndex,
			MemoryStore:    w.deps.Repo,
			SteerProvider: func() []string {
				return w.controls.DrainSteers(depSess.ID)
			},
			OnTodosUpdate: func(todos []domain.AgentTodo) {
				depSess.Todos = todos
				_, _ = w.deps.Repo.UpsertAgentSession(ctx, depSess)
			},
			OnTurnComplete: func(_ int, _ int, msgs []llm.Message, totalIn, totalOut, lastIn int64) {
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

		// 部署 Agent 的 Token 用量已由网关观察者按调用逐条计入 ai_usage_events，无需在此重复记录。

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
	deployContextDir := deployDir
	if dockerfileDir != "" {
		deployContextDir = dockerfileDir
	}
	res, err := prov.Deploy(ctx, deploy.Request{
		DeploymentID: depID,
		ProjectSlug:  projDet.Project.Slug,
		RepoURL:      primaryRepoURL,
		CommitSHA:    commitSHA,
		VersionTag:   versionTag,
		Environment:  envKind,
		TargetURL:    targetURL,
		ContextDir:   deployContextDir,
		AppPort:      8080,
		HealthPath:   "/api/health",
		BuildCmd:     projDet.Project.BuildCmd,
		Network:      managedDeploySvc.NetworkName,
		EnvVars:      managedDeploySvc.EnvVars,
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

// resolveLLMRequest 解析本次调用使用的模型渠道：优先平台内置引擎（标准档），其次组织自有模型渠道，最后回退模拟引擎。
func (w *Worker) resolveLLMRequest(ctx context.Context, orgID string, proj domain.Project) llm.ChatRequest {
	return w.resolveLLMRequestTier(ctx, orgID, proj, "standard")
}

// resolveLLMRequestTier 按期望档位选择平台内置引擎；平台引擎不可用时回退组织自有模型渠道，均不可用时回退 mock。
func (w *Worker) resolveLLMRequestTier(ctx context.Context, orgID string, proj domain.Project, preferTier string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "mock-coder"}
	// 1. 平台内置多引擎目录：按档位与排序选择已启用且已配置密钥的引擎。
	if engines, err := w.deps.Repo.ListAIEngines(ctx); err == nil {
		if engine, apiKey, ok := llm.SelectPlatformEngine(engines, preferTier); ok {
			return llm.ChatRequest{
				EngineCode:   engine.Code,
				ProviderType: engine.ProviderType,
				BaseURL:      engine.BaseURL,
				Model:        engine.Model,
				APIKey:       apiKey,
			}
		}
	}
	// 2. 组织自有模型渠道。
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
	baseURL := llm.RewriteLocalEndpointForContainer(chosen.BaseURL)
	if strings.TrimSpace(apiKey) == "" && !llm.IsLocalEndpoint(baseURL) {
		return req
	}
	model := chosen.DefaultModel
	if proj.LLMModelOverride != "" {
		model = proj.LLMModelOverride
	}
	return llm.ChatRequest{
		ProviderType: chosen.ProviderType,
		BaseURL:      baseURL,
		Model:        model,
		APIKey:       apiKey,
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

func (w *Worker) shouldAutoPreview(ctx context.Context, orgID string) bool {
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return true
	}
	if v, ok := settings["auto_preview"].(bool); ok {
		return v
	}
	return true
}

func (w *Worker) orgTaskTimeout(ctx context.Context, orgID string) time.Duration {
	const defaultTimeout = 20 * time.Minute
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return defaultTimeout
	}
	if raw, ok := settings["task_timeout_min"]; ok {
		switch v := raw.(type) {
		case float64:
			if v >= 5 && v <= 60 {
				return time.Duration(v) * time.Minute
			}
		case int:
			if v >= 5 && v <= 60 {
				return time.Duration(v) * time.Minute
			}
		}
	}
	return defaultTimeout
}

func (w *Worker) orgMaxConcurrency(ctx context.Context, orgID string) int {
	limit := max(1, w.deps.Workers)
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return limit
	}
	if raw, ok := settings["max_concurrency"]; ok {
		switch v := raw.(type) {
		case float64:
			if n := int(v); n >= 1 && n <= 5 {
				return min(n, limit)
			}
		case int:
			if v >= 1 && v <= 5 {
				return min(v, limit)
			}
		}
	}
	return limit
}

// acquireOrgSlot 按组织 max_concurrency 申请执行槽位，超限时等待同组织任务释放或上下文取消。
func (w *Worker) acquireOrgSlot(ctx context.Context, orgID string) bool {
	if strings.TrimSpace(orgID) == "" {
		return true
	}
	for {
		limit := w.orgMaxConcurrency(ctx, orgID)
		w.mu.Lock()
		if w.orgRunning[orgID] < limit {
			w.orgRunning[orgID]++
			w.mu.Unlock()
			return true
		}
		w.mu.Unlock()
		timer := time.NewTimer(500 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-w.orgSlotCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (w *Worker) releaseOrgSlot(orgID string) {
	if strings.TrimSpace(orgID) == "" {
		return
	}
	w.mu.Lock()
	if cur := w.orgRunning[orgID]; cur <= 1 {
		delete(w.orgRunning, orgID)
	} else {
		w.orgRunning[orgID] = cur - 1
	}
	w.mu.Unlock()
	select {
	case w.orgSlotCh <- struct{}{}:
	default:
	}
}

// detectRuntimeStartSpec 根据项目显式配置与沙箱工作区（含多仓库 mount_path 子目录）的真实清单推断可执行的启动命令、端口与健康检查路径，
// 供动态应用及 Docker 沙箱中的静态 Web 项目在验收期真正启动可达服务。
func detectRuntimeStartSpec(ctx context.Context, sbx sandbox.Provider, sbxID string, projDet *store.ProjectDetail, profile domain.ProjectProfile) (startCmd string, appPort int, healthPath string) {
	appPort = 8080
	healthPath = "/"
	if profile.Type == "backend" {
		healthPath = "/api/health"
	}
	if projDet != nil {
		for _, env := range projDet.Environments {
			if env.Port > 0 {
				appPort = env.Port
				break
			}
		}
	}

	// 依次检查工作区根与各仓库 mount_path（含单托管仓库目录）。
	dirs := []string{""}
	seen := map[string]bool{"": true}
	addDir := func(d string) {
		d = strings.Trim(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(d), "\\", "/"), "./"), "/")
		if d == "." {
			d = ""
		}
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	if projDet != nil {
		for _, repo := range projDet.Project.Repositories {
			mp := domain.NormalizeMountPath(repo.MountPath)
			if mp == "" {
				mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
			}
			addDir(mp)
		}
		if slug := strings.TrimSpace(projDet.Project.Slug); slug != "" {
			addDir(slug)
		}
	}
	wrapDir := func(dir, cmd string) string {
		if dir == "" {
			return cmd
		}
		return "cd " + shellQuote(dir) + " && " + cmd
	}
	joinRel := func(dir, file string) string {
		if dir == "" {
			return file
		}
		return dir + "/" + file
	}

	for _, dir := range dirs {
		if raw, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "package.json")); err == nil {
			var pkg struct {
				Scripts      map[string]string `json:"scripts"`
				Dependencies map[string]string `json:"dependencies"`
			}
			if json.Unmarshal(raw, &pkg) == nil {
				if _, ok := pkg.Scripts["start"]; ok {
					return wrapDir(dir, "npm run start"), appPort, healthPath
				}
				if _, ok := pkg.Scripts["serve"]; ok {
					return wrapDir(dir, "npm run serve"), appPort, healthPath
				}
				if _, ok := pkg.Scripts["dev"]; ok {
					port := appPort
					if _, isVite := pkg.Dependencies["vite"]; isVite || strings.Contains(strings.ToLower(pkg.Scripts["dev"]), "vite") {
						if port == 8080 {
							port = 5173
						}
					}
					return wrapDir(dir, fmt.Sprintf("npm run dev -- --host 0.0.0.0 --port %d", port)), port, healthPath
				}
			}
		}
		if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "go.mod")); err == nil {
			if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "main.go")); err == nil {
				return wrapDir(dir, "go run ."), appPort, healthPath
			}
			if entries, lerr := sbx.ListFiles(ctx, sbxID, joinRel(dir, "cmd")); lerr == nil {
				prefix := joinRel(dir, "cmd") + "/"
				for _, e := range entries {
					name := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(e.Path), "\\", "/"), "./")
					if rest, ok := strings.CutPrefix(name, prefix); ok {
						parts := strings.Split(rest, "/")
						if len(parts) >= 1 && parts[0] != "" {
							return wrapDir(dir, "go run ./cmd/"+parts[0]), appPort, healthPath
						}
					}
				}
			}
			return wrapDir(dir, "go run ./..."), appPort, healthPath
		}
		for _, candidate := range []string{"app.py", "main.py", "server.py"} {
			if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, candidate)); err == nil {
				return wrapDir(dir, "python3 "+candidate), appPort, healthPath
			}
		}
	}

	// Docker 沙箱中的纯静态 Web 页面兜底：探测到 index.html 后在容器内起轻量子进程，供控制面预览与 chromedp 访问。
	if profile.SupportsWebPreview {
		for _, dir := range dirs {
			for _, sub := range []string{"dist", "build", "public", ""} {
				targetDir := dir
				if sub != "" {
					targetDir = joinRel(dir, sub)
				}
				if _, err := sbx.ReadFile(ctx, sbxID, joinRel(targetDir, "index.html")); err == nil {
					staticCmd := fmt.Sprintf(
						`if command -v python3 >/dev/null 2>&1; then exec python3 -m http.server %d --bind 0.0.0.0; `+
							`elif command -v node >/dev/null 2>&1; then exec node -e "const http=require('http'),fs=require('fs'),path=require('path');const mime={'.html':'text/html;charset=utf-8','.js':'application/javascript;charset=utf-8','.css':'text/css;charset=utf-8','.json':'application/json','.svg':'image/svg+xml','.png':'image/png','.jpg':'image/jpeg','.ico':'image/x-icon'};http.createServer((req,res)=>{const u=(req.url||'/').split('?')[0];let p=path.resolve('.',u==='/'?'index.html':u.replace(/^\/+/, ''));if(!p.startsWith(process.cwd())){res.writeHead(403);return res.end();}fs.readFile(p,(e,d)=>{if(e){res.writeHead(404);return res.end('Not Found');}res.writeHead(200,{'Content-Type':mime[path.extname(p).toLowerCase()]||'application/octet-stream'});res.end(d);});}).listen(%d,'0.0.0.0');"; fi`,
						appPort, appPort,
					)
					return wrapDir(targetDir, staticCmd), appPort, "/"
				}
			}
		}
	}
	return "", appPort, healthPath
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

// findWorkspaceStaticPreviewDir 在沙箱根及各仓库 mount_path 子目录中查找静态入口，
// 避免多仓库工作区（如 /workspace/<mount_path>/index.html）遗漏可预览页面。
func findWorkspaceStaticPreviewDir(workDir string, repos []domain.ProjectRepository) string {
	if dir := findStaticPreviewDir(workDir); dir != "" {
		return dir
	}
	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if dir := findStaticPreviewDir(filepath.Join(workDir, filepath.FromSlash(mp))); dir != "" {
			return dir
		}
	}
	return ""
}

// findWorkspaceDockerfileDir 在发布根目录及各仓库 mount_path 子目录中查找 Dockerfile 所在目录。
func findWorkspaceDockerfileDir(workDir string, repos []domain.ProjectRepository) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	if info, err := os.Stat(filepath.Join(workDir, "Dockerfile")); err == nil && !info.IsDir() {
		return workDir
	}
	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		subDir := filepath.Join(workDir, filepath.FromSlash(mp))
		if info, err := os.Stat(filepath.Join(subDir, "Dockerfile")); err == nil && !info.IsDir() {
			return subDir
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
		img = "pine-sbx/go:1.27"
	}
	if hasTS {
		stack = append(stack, "TypeScript")
		if img == "" {
			img = "pine-sbx/node:22"
		}
	} else if hasJS {
		stack = append(stack, "JavaScript")
		if img == "" {
			img = "pine-sbx/node:22"
		}
	}
	if hasPy {
		stack = append(stack, "Python")
		if img == "" {
			img = "pine-sbx/python:3.12"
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

// payloadAutoFixRound 从任务 payload 解析自动修复轮次 verify_autofix_round。
// 任务经 JSON 反序列化时数字为 float64，内存构造时为 int 或 int64，缺失或非法值统一视为 0。
func payloadAutoFixRound(payload map[string]any) int {
	if payload == nil {
		return 0
	}
	switch v := payload["verify_autofix_round"].(type) {
	case int:
		if v > 0 {
			return v
		}
	case int32:
		if v > 0 {
			return int(v)
		}
	case int64:
		if v > 0 {
			return int(v)
		}
	case float64:
		if v > 0 {
			return int(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return int(n)
		}
	}
	return 0
}

// nextAutoFixRound 根据当前已触发的自动修复轮次计算下一轮编号。
// 仅当当前轮次小于统一上限 maxAutoFixRounds 时允许继续自动修复，返回 (下一轮编号, true)；
// 达到上限时返回 (当前轮次, false)，调用方必须停止自动回炉并交人工处理。
func nextAutoFixRound(current int) (int, bool) {
	if current < 0 {
		current = 0
	}
	if current >= maxAutoFixRounds {
		return current, false
	}
	return current + 1, true
}

// autoFixLimitMessage 生成自动修复达到轮次上限后的失败说明，并保留最近一次失败原因供人工排查。
func autoFixLimitMessage(detail string) string {
	msg := fmt.Sprintf("自动修复已达轮次上限（%d 轮），已停止继续自动回炉，请人工介入排查", maxAutoFixRounds)
	if d := strings.TrimSpace(detail); d != "" {
		if runes := []rune(d); len(runes) > 1500 {
			d = string(runes[:1500]) + "…"
		}
		msg += "。最后一次失败原因：" + d
	}
	return msg
}

// buildVerifyDiffContext 从当前开发轮次的 FileChanges 提取变更文件清单、内联 Unified Diff 与风险特征，
// 供独立验收智能体直接审阅（避免重复跑 git diff）并决定走 Tier 1 快速审阅或 Tier 2 深度核验。
func buildVerifyDiffContext(fileChanges []domain.FileChange, runID string, maxRunes int) ([]string, string, bool, int, bool) {
	selected := make([]domain.FileChange, 0, len(fileChanges))
	if runID != "" {
		for _, fc := range fileChanges {
			if fc.RunID == runID {
				selected = append(selected, fc)
			}
		}
	}
	if len(selected) == 0 {
		selected = fileChanges
	}

	changedPaths := make([]string, 0, len(selected))
	var diffSB strings.Builder
	usedRunes := 0
	truncated := false
	changedLines := 0
	hasCorePath := false

	for _, fc := range selected {
		changedPaths = append(changedPaths, fmt.Sprintf("%s (+%d/-%d)", fc.Path, fc.Additions, fc.Deletions))
		changedLines += fc.Additions + fc.Deletions
		if fc.IsCorePath {
			hasCorePath = true
		}
		patch := strings.TrimSpace(fc.Patch)
		if patch == "" || truncated {
			if patch != "" && truncated {
				truncated = true
			}
			continue
		}
		header := fmt.Sprintf("=== %s (%s, +%d/-%d) ===\n", fc.Path, fc.ChangeType, fc.Additions, fc.Deletions)
		block := header + patch + "\n\n"
		blockRunes := []rune(block)
		if maxRunes > 0 && usedRunes+len(blockRunes) > maxRunes {
			remain := max(0, maxRunes-usedRunes)
			if remain > 0 {
				diffSB.WriteString(string(blockRunes[:remain]))
				diffSB.WriteString("\n...（Diff 已截断）\n")
			}
			truncated = true
			continue
		}
		diffSB.WriteString(block)
		usedRunes += len(blockRunes)
	}
	return changedPaths, strings.TrimSpace(diffSB.String()), truncated, changedLines, hasCorePath
}

// buildVerifyGateSummary 汇总自动化门禁已执行的客观检查项，供独立验收智能体快速了解已验证事实、避免重复执行相同测试。
func buildVerifyGateSummary(report *testgate.GateReport) string {
	if report == nil || len(report.Checks) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, ck := range report.Checks {
		meta := ck.Status
		if ck.DurationMS > 0 {
			meta = fmt.Sprintf("%s · %dms", ck.Status, ck.DurationMS)
		}
		if cmd := strings.TrimSpace(ck.Command); cmd != "" {
			fmt.Fprintf(&sb, "- [%s] %s（命令：%s）：%s\n", meta, ck.Title, cmd, ck.Summary)
		} else {
			fmt.Fprintf(&sb, "- [%s] %s：%s\n", meta, ck.Title, ck.Summary)
		}
	}
	return strings.TrimSpace(sb.String())
}

// backendProbeBaseURL 选择后端体检可真实访问的 http(s) 服务地址：
// 优先使用沙箱 StartApp 返回的内部服务地址，其次仅在报告中的预览地址本身以 http(s) 开头时使用；
// 相对路由（如 /preview/...）或空地址返回空串，由体检按“未执行真实接口探测”诚实降级，不伪造通过。
func backendProbeBaseURL(previewServiceURL, previewURL string) string {
	for _, candidate := range []string{previewServiceURL, previewURL} {
		u := strings.TrimSpace(candidate)
		lower := strings.ToLower(u)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return u
		}
	}
	return ""
}

// buildGateSpec 由项目配置与需求上下文构建门禁规格：
// 显式安装命令取项目 InstallCmd（留空时由门禁自动探测）；基线哈希来自可信 Git 基线，缺失时退回路径规则。
func buildGateSpec(sandboxID, workDir string, projDet *store.ProjectDetail, reqDet *store.RequirementDetail, baselineHashes map[string]string) testgate.GateSpec {
	spec := testgate.GateSpec{
		SandboxID:      sandboxID,
		WorkDir:        workDir,
		BaselineHashes: baselineHashes,
	}
	if projDet != nil {
		spec.InstallCmd = projDet.Project.InstallCmd
		spec.BuildCmd = projDet.Project.BuildCmd
		spec.TestCmd = projDet.Project.TestCmd
	}
	if reqDet != nil {
		spec.Changed = reqDet.FileChanges
	}
	return spec
}

const (
	// maxBaselineFiles 是单仓库从基线提交提取哈希的基线文件数上限，避免异常仓库拖慢门禁。
	maxBaselineFiles = 200
	// maxBaselineBlobBytes 是单个基线文件内容上限，超过时放弃哈希校验并退回路径规则。
	maxBaselineBlobBytes = 4 << 20
	// baselineGitTimeout 是单个仓库基线哈希提取的总超时。
	baselineGitTimeout = 45 * time.Second
)

// baselineCommitSHARe 限定需求记录的基线提交只能是十六进制提交号，避免把任意引用拼入 git 命令。
var baselineCommitSHARe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// collectBaselineHashes 从可信 Git 基线读取受保护 tests/baseline/ 文件内容并计算 SHA-256（相对工作目录路径 → hex）。
//
// 可信边界：只读取 git 对象库中“基线提交”的内容，绝不读取当前工作区文件（工作区可能已被编码智能体修改）；
// 基线提交优先取需求记录 BaseCommitSHA，其次取克隆时拉取的远端默认分支跟踪引用，不使用本次需求新产生的提交。
// 任一仓库无法确定可信基线（非 Git 仓库、空仓库、无 BaseCommitSHA 且无默认分支跟踪引用、命令失败）时跳过该仓库并写日志；
// 全部仓库都无法获得可信基线时返回 nil，由门禁退回路径规则检查。
func (w *Worker) collectBaselineHashes(
	ctx context.Context,
	sbx sandbox.Provider,
	sbxID, workDir string,
	proj domain.Project,
	req domain.Requirement,
	logFn func(kind, text string),
) map[string]string {
	if sbx == nil || strings.TrimSpace(sbxID) == "" || strings.TrimSpace(workDir) == "" {
		return nil
	}
	if logFn == nil {
		logFn = func(string, string) {}
	}
	scopes := baselineReposcopes(proj)
	hashes := make(map[string]string)
	for _, scope := range scopes {
		repoHashes, err := collectRepoBaselineHashes(ctx, sbx, sbxID, workDir, scope, proj, req)
		if err != nil {
			label := strings.TrimSuffix(scope, "/")
			if label == "" {
				label = "工作目录根"
			}
			logFn("info", fmt.Sprintf("⚠️ 未能从可信 Git 基线提取 [%s] 的 tests/baseline 哈希（%v），该仓库基线保护退回路径规则", label, err))
			continue
		}
		maps.Copy(hashes, repoHashes)
	}
	if len(hashes) == 0 {
		logFn("info", "未获得可信基线文件哈希，基线保护退回路径规则检查（仅拦截路径改动，无法校验内容篡改）")
		return nil
	}
	logFn("info", fmt.Sprintf("已从可信 Git 基线提取 %d 个受保护基线文件哈希，门禁将同时校验文件内容是否被篡改", len(hashes)))
	return hashes
}

// baselineReposcopes 返回需要检查基线哈希的仓库挂载子目录列表；未配置仓库时检查工作目录根（空串）。
func baselineReposcopes(proj domain.Project) []string {
	if len(proj.Repositories) == 0 {
		return []string{""}
	}
	scopes := make([]string, 0, len(proj.Repositories))
	seen := make(map[string]struct{}, len(proj.Repositories))
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if _, dup := seen[mp]; dup {
			continue
		}
		seen[mp] = struct{}{}
		scopes = append(scopes, mp)
	}
	return scopes
}

// baselineGit 封装在沙箱仓库目录执行只读 git 查询的能力。
// local 驱动的仓库位于宿主目录，直接调用宿主 git（二进制安全、不经过 PowerShell 文本转码）；
// docker/cloud 驱动通过 sbx.Exec 在容器内执行 sh 命令，文件内容经 base64 回传避免终端编码破坏字节。
type baselineGit struct {
	sbx     sandbox.Provider
	sbxID   string
	repoDir string
}

// run 执行只读 git 子命令并返回标准输出字节；失败时携带退出码与截断后的标准错误。
func (g baselineGit) run(ctx context.Context, args ...string) ([]byte, error) {
	if g.sbx.Name() == "local" {
		fullArgs := append([]string{"-C", g.repoDir, "-c", "core.quotepath=false"}, args...)
		cmd := exec.CommandContext(ctx, "git", fullArgs...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = err.Error()
			}
			return nil, fmt.Errorf("git %s 执行失败: %s", args[0], truncateLogText(detail, 300))
		}
		return stdout.Bytes(), nil
	}

	parts := make([]string, 0, len(args)+4)
	parts = append(parts, "git", "-C", shellQuote(g.repoDir), "-c", "core.quotepath=false")
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := g.sbx.Exec(cmdCtx, g.sbxID, sandbox.ExecCmd{Command: strings.Join(parts, " "), Timeout: 20 * time.Second}, nil)
	if err != nil {
		return nil, fmt.Errorf("沙箱内执行 git %s 失败: %w", args[0], err)
	}
	if res == nil || res.ExitCode != 0 {
		detail := ""
		if res != nil {
			detail = strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
		}
		if detail == "" {
			detail = "未知错误"
		}
		return nil, fmt.Errorf("git %s 退出码非 0: %s", args[0], truncateLogText(detail, 300))
	}
	return []byte(res.Stdout), nil
}

// blob 读取基线提交中指定文件（spec 形如 <commit>:<path>）的原始字节。
func (g baselineGit) blob(ctx context.Context, spec string) ([]byte, error) {
	if g.sbx.Name() == "local" {
		return g.run(ctx, "cat-file", "blob", spec)
	}
	// 容器内先校验对象存在（避免管道吞掉 git 退出码），再以 base64 输出保证任意字节安全回传。
	base := []string{"git", "-C", shellQuote(g.repoDir)}
	cmd := strings.Join(base, " ") + " cat-file -e " + shellQuote(spec) +
		" && " + strings.Join(base, " ") + " cat-file blob " + shellQuote(spec) + " | base64"
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := g.sbx.Exec(cmdCtx, g.sbxID, sandbox.ExecCmd{Command: cmd, Timeout: 20 * time.Second}, nil)
	if err != nil {
		return nil, fmt.Errorf("沙箱内读取基线文件 %s 失败: %w", spec, err)
	}
	if res == nil || res.ExitCode != 0 {
		detail := ""
		if res != nil {
			detail = strings.TrimSpace(res.Stderr)
		}
		if detail == "" {
			detail = "退出码非 0"
		}
		return nil, fmt.Errorf("读取基线文件 %s 失败: %s", spec, truncateLogText(detail, 200))
	}
	compact := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, res.Stdout)
	raw, derr := base64.StdEncoding.DecodeString(compact)
	if derr != nil {
		return nil, fmt.Errorf("解码基线文件 %s 内容失败: %w", spec, derr)
	}
	return raw, nil
}

// collectRepoBaselineHashes 计算单个仓库挂载子目录在可信基线提交中的 tests/baseline 文件哈希。
func collectRepoBaselineHashes(
	ctx context.Context,
	sbx sandbox.Provider,
	sbxID, workDir, scope string,
	proj domain.Project,
	req domain.Requirement,
) (map[string]string, error) {
	repoDir := baselineRepoDir(sbx, workDir, scope)
	if sbx.Name() == "local" {
		if info, err := os.Stat(repoDir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("本地仓库目录不存在: %s", repoDir)
		}
	}
	repoCtx, cancel := context.WithTimeout(ctx, baselineGitTimeout)
	defer cancel()
	g := baselineGit{sbx: sbx, sbxID: sbxID, repoDir: repoDir}

	sha, err := resolveBaselineCommit(repoCtx, g, proj, req)
	if err != nil {
		return nil, err
	}
	out, err := g.run(repoCtx, "ls-tree", "-r", "--name-only", sha, "--", "tests/baseline")
	if err != nil {
		return nil, fmt.Errorf("列出基线提交 %s 的 tests/baseline 失败: %w", shortSHA(sha), err)
	}
	hashes := make(map[string]string)
	count := 0
	for rawLine := range strings.SplitSeq(string(out), "\n") {
		rel := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if rel == "" {
			continue
		}
		if strings.ContainsAny(rel, "\x00\r\n") {
			return nil, fmt.Errorf("基线提交包含无法安全处理的文件路径")
		}
		count++
		if count > maxBaselineFiles {
			return nil, fmt.Errorf("基线提交的 tests/baseline 文件数超过上限 %d", maxBaselineFiles)
		}
		content, berr := g.blob(repoCtx, sha+":"+rel)
		if berr != nil {
			return nil, berr
		}
		if len(content) > maxBaselineBlobBytes {
			return nil, fmt.Errorf("基线文件 %s 超过大小上限 %d 字节", rel, maxBaselineBlobBytes)
		}
		key := path.Clean(rel)
		if scope != "" {
			key = path.Join(scope, key)
		}
		sum := sha256.Sum256(content)
		hashes[key] = hex.EncodeToString(sum[:])
	}
	if len(hashes) == 0 {
		return nil, fmt.Errorf("基线提交 %s 中不存在 tests/baseline 受保护文件", shortSHA(sha))
	}
	return hashes, nil
}

// baselineRepoDir 返回仓库在宿主或容器内的目录路径。
func baselineRepoDir(sbx sandbox.Provider, workDir, scope string) string {
	if sbx.Name() == "local" {
		if scope == "" {
			return workDir
		}
		return filepath.Join(workDir, filepath.FromSlash(scope))
	}
	base := strings.ReplaceAll(strings.TrimSpace(workDir), "\\", "/")
	if scope == "" {
		return base
	}
	return path.Join(base, scope)
}

// resolveBaselineCommit 解析可信基线提交，返回完整提交 SHA。
// 候选顺序：需求 BaseCommitSHA → 远端 origin 默认分支跟踪引用 → 本地默认分支引用（仅当默认分支不同于需求分支，
// 避免默认分支就是工作分支时读到本轮新提交）；并校验为真实 commit 对象。
func resolveBaselineCommit(ctx context.Context, g baselineGit, proj domain.Project, req domain.Requirement) (string, error) {
	var candidates []string
	if raw := strings.TrimSpace(req.BaseCommitSHA); raw != "" {
		if !baselineCommitSHARe.MatchString(raw) {
			return "", fmt.Errorf("需求记录的基线提交 %q 不是合法提交号", truncateLogText(raw, 64))
		}
		candidates = append(candidates, raw)
	}
	defBranch := strings.TrimSpace(proj.DefaultBranch)
	if defBranch == "" {
		defBranch = "main"
	}
	if isSafeGitBranchName(defBranch) {
		candidates = append(candidates, "refs/remotes/origin/"+defBranch)
		if strings.TrimSpace(req.BranchName) != defBranch {
			candidates = append(candidates, "refs/heads/"+defBranch)
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("无可用基线引用")
	}
	for _, ref := range candidates {
		out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err != nil {
			continue
		}
		if sha := strings.TrimSpace(string(out)); baselineCommitSHARe.MatchString(sha) {
			return sha, nil
		}
	}
	return "", fmt.Errorf("未找到可信基线提交（已尝试 %s）", strings.Join(candidates, "、"))
}

// isSafeGitBranchName 校验分支名仅包含常见合法字符且无路径穿越或选项注入风险。
func isSafeGitBranchName(branch string) bool {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return false
	}
	for _, r := range branch {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '/', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// shortSHA 截取提交号前 8 位用于日志与错误信息展示。
func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// truncateLogText 将文本按字符数截断并追加省略号，避免日志与错误信息过长。
func truncateLogText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// maxDeliverableArtifactBytes 限制单个可下载交付产物的体积上限，避免异常大文件拖垮产物存储。
const maxDeliverableArtifactBytes = 300 << 20

// persistBuildDeliverables 将 CLI 构建产物或桌面端安装包复制到租户隔离的持久化产物目录，
// 同时兼容本地宿主机目录与 Docker 容器内工作区，返回可写入验收报告的产物记录（Kind=deliverable）。
func (w *Worker) persistBuildDeliverables(ctx context.Context, sbx sandbox.Provider, sbxID, orgID, requirementID, workDir, projectType string, desktopArtifacts []testgate.DesktopDeliverable) ([]domain.AcceptanceArtifact, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(workDir) == "" && (sbx == nil || strings.TrimSpace(sbxID) == "") {
		return nil, nil
	}
	type deliverableCandidate struct {
		relPath   string
		sizeBytes int64
		valid     bool
	}
	var candidates []deliverableCandidate
	switch projectType {
	case "desktop":
		for _, a := range desktopArtifacts {
			candidates = append(candidates, deliverableCandidate{relPath: a.RelPath, sizeBytes: a.SizeBytes, valid: a.Valid})
		}
	case "cli":
		for _, d := range testgate.DiscoverCLIDeliverables(ctx, sbx, sbxID, workDir) {
			candidates = append(candidates, deliverableCandidate{relPath: d.RelPath, sizeBytes: d.SizeBytes, valid: true})
		}
	default:
		return nil, nil
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	artifactDir, err := storage.ArtifactDir(orgID)
	if err != nil {
		return nil, fmt.Errorf("解析验收产物目录失败: %w", err)
	}
	if err := os.MkdirAll(artifactDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建验收产物目录失败: %w", err)
	}
	hostReadable := false
	if strings.TrimSpace(workDir) != "" {
		if st, serr := os.Stat(workDir); serr == nil && st.IsDir() {
			hostReadable = true
		}
	}
	cleanWorkDir := filepath.Clean(workDir)
	ts := time.Now().Format("20060102-150405")
	var out []domain.AcceptanceArtifact
	for idx, c := range candidates {
		if !c.valid || len(out) >= 8 {
			continue
		}
		relSlash := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(c.relPath), "\\", "/"), "./")
		if relSlash == "" {
			continue
		}
		baseName := sanitizeArtifactFileName(path.Base(relSlash))
		fname := fmt.Sprintf("%s-%s-%d-%s", requirementID, ts, idx+1, baseName)
		dstPath := filepath.Join(artifactDir, fname)
		var sizeBytes int64

		if hostReadable {
			srcPath := filepath.Clean(filepath.Join(cleanWorkDir, filepath.FromSlash(relSlash)))
			relCheck, relErr := filepath.Rel(cleanWorkDir, srcPath)
			if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				continue
			}
			// 使用 Lstat 拒绝符号链接并确认是常规文件，避免产物链接指向工作目录之外的敏感文件后被复制并开放下载。
			info, statErr := os.Lstat(srcPath)
			if statErr != nil || !info.Mode().IsRegular() {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过非常规构建产物", "requirement_id", requirementID, "path", c.relPath, "error", statErr)
				}
				continue
			}
			if info.Size() <= 0 || info.Size() > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过体积超限或为空的构建产物", "requirement_id", requirementID, "path", c.relPath, "size", info.Size())
				}
				continue
			}
			if err := copyFileForArtifact(srcPath, dstPath); err != nil {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "复制构建产物失败", "requirement_id", requirementID, "path", c.relPath, "error", err)
				}
				continue
			}
			sizeBytes = info.Size()
		} else if sbx != nil && strings.TrimSpace(sbxID) != "" {
			if c.sizeBytes > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "跳过体积超限的容器构建产物", "requirement_id", requirementID, "path", c.relPath, "size", c.sizeBytes)
				}
				continue
			}
			raw, rerr := sbx.ReadFile(ctx, sbxID, relSlash)
			if rerr != nil || len(raw) == 0 || int64(len(raw)) > maxDeliverableArtifactBytes {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "读取容器构建产物失败或体积非法", "requirement_id", requirementID, "path", c.relPath, "error", rerr)
				}
				continue
			}
			if werr := os.WriteFile(dstPath, raw, 0o644); werr != nil {
				if w.deps.Logger != nil {
					w.deps.Logger.WarnContext(ctx, "写入容器构建产物失败", "requirement_id", requirementID, "path", c.relPath, "error", werr)
				}
				continue
			}
			sizeBytes = int64(len(raw))
		} else {
			continue
		}

		mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(baseName)))
		if mimeType == "" {
			mimeType = "application/octet-stream"
		}
		out = append(out, domain.AcceptanceArtifact{
			Kind:         "deliverable",
			Name:         fname,
			RouteOrLabel: strings.TrimSpace(c.relPath),
			MimeType:     mimeType,
			SizeBytes:    sizeBytes,
			StoragePath:  "/api/v1/artifacts/file/" + fname,
		})
	}
	return out, nil
}

// sanitizeArtifactFileName 将交付产物原始文件名清洗为仅含 ASCII 安全字符的文件名，避免路径穿越与 URL 编码歧义。
func sanitizeArtifactFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "artifact.bin"
	}
	ext := filepath.Ext(out)
	base := strings.TrimSuffix(out, ext)
	if len(base) > 80 {
		base = base[:80]
	}
	return base + ext
}

// copyFileForArtifact 将构建产物从工作区复制到持久化验收产物目录，失败时清理半成品文件。
func copyFileForArtifact(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
