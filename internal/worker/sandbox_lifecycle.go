// 沙箱保活租约、空闲回收 GC、组织运行时清理与交互式验收试跑。
package worker

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/domain"
	"pine/internal/sandbox"
	"pine/internal/sandbox/docker"
	"pine/internal/storage"
)

// CleanupOrgRuntime 在组织停用或删除时立即终止该组织的全部在途运行任务、销毁沙箱并清理 Docker/磁盘残余。
// deletePersistent=false（组织停用）仅终止任务与沙箱，保留持久化托管数据与已发布目录；
// deletePersistent=true（组织删除）同步移除该组织的托管存储容器、本地部署容器及本地工作/发布/导出目录。
func (w *Worker) CleanupOrgRuntime(ctx context.Context, orgID string, deletePersistent bool) {
	orgID = strings.TrimSpace(orgID)
	if w == nil || orgID == "" {
		return
	}

	var cancels []context.CancelFunc
	type sbxTarget struct {
		id     string
		driver string
		reqID  string
	}
	var sandboxes []sbxTarget

	w.mu.Lock()
	for jobID, owner := range w.runningJobOrgs {
		if owner == orgID {
			if c := w.runningCancels[jobID]; c != nil {
				cancels = append(cancels, c)
			}
		}
	}
	for sbxID, owner := range w.sbxOrg {
		if owner != orgID {
			continue
		}
		reqID := w.sbxRequirement[sbxID]
		sandboxes = append(sandboxes, sbxTarget{
			id:     sbxID,
			driver: w.sbxDriver[sbxID],
			reqID:  reqID,
		})
		delete(w.sbxOrg, sbxID)
		delete(w.sbxRequirement, sbxID)
		delete(w.sbxLastUsed, sbxID)
		delete(w.sbxDriver, sbxID)
		delete(w.retainedSbx, sbxID)
		if reqID != "" && w.activeSbx[reqID] == sbxID {
			delete(w.activeSbx, reqID)
		}
	}
	w.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}

	cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	if w.deps.Sandbox != nil {
		for _, item := range sandboxes {
			drv, derr := w.deps.Sandbox.Driver(item.driver)
			if derr != nil {
				drv, derr = w.deps.Sandbox.Driver("")
			}
			if derr == nil && drv != nil {
				_ = drv.Destroy(cleanCtx, item.id)
			}
			if w.deps.Repo != nil {
				_ = w.deps.Repo.DeleteSandboxLease(cleanCtx, item.id)
			}
		}
		if drv, derr := w.deps.Sandbox.Driver("docker"); derr == nil {
			if dockerDrv, ok := drv.(*docker.Driver); ok {
				_ = dockerDrv.CleanupOrgContainers(cleanCtx, orgID, deletePersistent)
			}
		}
	}
	if w.deps.Preview != nil {
		w.deps.Preview.EvictOrg(orgID)
	}
	if deletePersistent {
		if dir, err := storage.OrgWorkDir(orgID); err == nil {
			_ = os.RemoveAll(dir)
		}
		if dir, err := storage.ExportDir(orgID); err == nil {
			_ = os.RemoveAll(dir)
		}
		if dir, err := storage.OrgDir(storage.LiveAppsDir(), orgID); err == nil {
			_ = os.RemoveAll(dir)
		}
	}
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
