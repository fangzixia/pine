package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"matrix/internal/agent"
	"matrix/internal/billing"
	"matrix/internal/crypto"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/preview"
	"matrix/internal/sandbox"
	"matrix/internal/sandbox/local"
	"matrix/internal/store"
)

func TestWorkerEndToEndRequirementPipeline(t *testing.T) {
	mem := store.NewMemStore(nil)
	mem.EnableRealWorker()

	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	sbxMgr := sandbox.NewManager("local", local.NewDriver(t.TempDir()))
	gw := llm.NewGateway()
	w := New(Deps{
		Repo:      mem,
		Cipher:    cipher,
		Sandbox:   sbxMgr,
		Gateway:   gw,
		Executor:  agent.NewDualExecutor(gw),
		Deployers: deploy.NewRegistry(),
		Billing:   billing.NewService(mem),
		Preview:   preview.NewProxy(cipher, "preview.matrix.local"),
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Workers:   1,
	})

	ctx := t.Context()
	w.Start(ctx)

	orgID := "01940000-0000-7000-8000-000000000010"
	proj, err := mem.CreateProject(ctx, domain.Project{
		OrganizationID: orgID,
		Name:           "Worker Test App",
		DefaultBranch:  "main",
		AgentMode:      "builtin",
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("CreateProject failed: %v", err)
	}

	req, jobID, err := mem.CreateRequirement(ctx, domain.Requirement{
		OrganizationID: orgID,
		ProjectID:      proj.ID,
		Title:          "Worker 真实闭环验证",
		Description:    "验证 Worker 自动拉起沙箱并完成研发与测试跃迁",
		Priority:       "P1",
	}, []string{"门禁通过"}, true)
	if err != nil || jobID == "" {
		t.Fatalf("CreateRequirement failed: err=%v jobID=%s", err, jobID)
	}
	w.Enqueue(ctx, jobID)

	// 未配置真实模型时必须明确失败，不得产出虚假的代码提交、测试结果或验收通过记录。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		det, derr := mem.GetRequirementDetail(ctx, orgID, req.ID)
		if derr == nil && det.Requirement.Status == domain.StatusFailed {
			if len(det.Runs) != 0 || len(det.TestRuns) != 0 || len(det.Reports) != 0 || len(det.CheckItems) != 1 {
				t.Fatalf("mock mode must not fake runs/tests/reports, got runs=%d tests=%d reports=%d check_items=%d", len(det.Runs), len(det.TestRuns), len(det.Reports), len(det.CheckItems))
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	det, _ := mem.GetRequirementDetail(ctx, orgID, req.ID)
	_, logs, _ := mem.GetJobWithLogs(ctx, orgID, jobID, 0)
	t.Fatalf("timed out waiting for failed status without real LLM, current=%s logs=%+v", det.Requirement.Status, logs)
}

// TestSandboxLeasePersistsAndRestoresAcrossWorkerRestart 验证保活租约写入数据库后，
// 新建 Worker（模拟进程重启）能恢复未过期租约，且较短 TTL 不会缩短既有保活期。
func TestSandboxLeasePersistsAndRestoresAcrossWorkerRestart(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID = "01940000-0000-7000-8000-000000000010"
		reqID = "req-lease-1"
		sbxID = "sbx-lease-1"
	)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	w1 := New(Deps{Repo: mem, Logger: logger})
	w1.RetainSandbox(ctx, orgID, reqID, sbxID, time.Hour)

	leases, err := mem.ListSandboxLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("ListSandboxLeases() = (%d, %v), want 1 lease", len(leases), err)
	}
	lease := leases[0]
	if lease.SandboxID != sbxID || lease.OrganizationID != orgID || lease.RequirementID != reqID || !lease.ExpiresAt.After(time.Now().Add(30*time.Minute)) {
		t.Fatalf("persisted lease = %+v", lease)
	}

	// 模拟进程重启：新 Worker 内存缓存为空，restoreSandboxLeases 应从数据库恢复未过期租约。
	w2 := New(Deps{Repo: mem, Logger: logger})
	if err := w2.restoreSandboxLeases(ctx); err != nil {
		t.Fatalf("restoreSandboxLeases() error = %v", err)
	}
	w2.mu.Lock()
	until, retained := w2.retainedSbx[sbxID]
	_, tracked := w2.sbxLastUsed[sbxID]
	w2.mu.Unlock()
	if !retained || !until.After(time.Now()) || !tracked {
		t.Fatalf("restored state retained=%v until=%v tracked=%v", retained, until, tracked)
	}

	// 较短 TTL 的续期不得缩短已持久化的保活截止时间。
	w1.RetainSandbox(ctx, orgID, reqID, sbxID, time.Minute)
	leases, err = mem.ListSandboxLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("ListSandboxLeases() after shorter ttl = (%d, %v)", len(leases), err)
	}
	if leases[0].ExpiresAt.Before(lease.ExpiresAt) {
		t.Fatalf("shorter ttl shortened lease: before=%v after=%v", lease.ExpiresAt, leases[0].ExpiresAt)
	}
}

// TestExpiredSandboxLeaseCleanedByReconcile 验证 GC 同步阶段会删除数据库中的过期租约且不将其恢复到内存缓存。
func TestExpiredSandboxLeaseCleanedByReconcile(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID = "01940000-0000-7000-8000-000000000010"
		sbxID = "sbx-expired-1"
	)
	if err := mem.UpsertSandboxLease(ctx, domain.SandboxLease{
		SandboxID:      sbxID,
		OrganizationID: orgID,
		RequirementID:  "req-expired",
		ExpiresAt:      time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("UpsertSandboxLease() error = %v", err)
	}
	w := New(Deps{Repo: mem, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	leases, err := w.loadSandboxLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("loadSandboxLeases() = (%d, %v), want 1", len(leases), err)
	}
	w.applySandboxLeases(ctx, leases, time.Now())

	remaining, err := mem.ListSandboxLeases(ctx)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expired lease should be deleted from store, got %+v err=%v", remaining, err)
	}
	w.mu.Lock()
	_, retained := w.retainedSbx[sbxID]
	w.mu.Unlock()
	if retained {
		t.Fatal("expired lease must not be restored into retainedSbx")
	}
}

// leaseLoadFailRepo 模拟读取沙箱租约时数据库不可用，其余方法透传给底层仓储。
type leaseLoadFailRepo struct {
	store.Repository
	err error
}

func (r leaseLoadFailRepo) ListSandboxLeases(context.Context) ([]domain.SandboxLease, error) {
	return nil, r.err
}

// leaseUpsertFailRepo 模拟持久化沙箱保活租约失败，其余方法透传给底层仓储。
type leaseUpsertFailRepo struct {
	store.Repository
	err error
}

func (r leaseUpsertFailRepo) UpsertSandboxLease(context.Context, domain.SandboxLease) error {
	return r.err
}

// recordingSandboxProvider 记录 Destroy 调用的最小沙箱驱动桩。
type recordingSandboxProvider struct {
	name      string
	mu        sync.Mutex
	destroyed []string
}

func (p *recordingSandboxProvider) Name() string { return p.name }

func (p *recordingSandboxProvider) Create(context.Context, sandbox.CreateSpec) (*sandbox.Instance, error) {
	return nil, errors.New("recording stub: Create 未实现")
}

func (p *recordingSandboxProvider) Exists(context.Context, string) (bool, error) {
	return true, nil
}

func (p *recordingSandboxProvider) Exec(context.Context, string, sandbox.ExecCmd, func(string, string)) (*sandbox.ExecResult, error) {
	return nil, errors.New("recording stub: Exec 未实现")
}

func (p *recordingSandboxProvider) ReadFile(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("recording stub: ReadFile 未实现")
}

func (p *recordingSandboxProvider) WriteFile(context.Context, string, string, []byte) error {
	return errors.New("recording stub: WriteFile 未实现")
}

func (p *recordingSandboxProvider) ListFiles(context.Context, string, string) ([]sandbox.FileEntry, error) {
	return nil, nil
}

func (p *recordingSandboxProvider) StartApp(context.Context, string, sandbox.StartAppSpec) (string, error) {
	return "", errors.New("recording stub: StartApp 未实现")
}

func (p *recordingSandboxProvider) Destroy(_ context.Context, id string) error {
	p.mu.Lock()
	p.destroyed = append(p.destroyed, id)
	p.mu.Unlock()
	return nil
}

func (p *recordingSandboxProvider) destroyedIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.destroyed...)
}

// TestExpiredSandboxLeaseCleanupRemovesRequirementRoutes 验证过期租约回收后同时删除沙箱路由与绑定该沙箱的需求预览路由，
// 且不影响其他无关路由与租约。
func TestExpiredSandboxLeaseCleanupRemovesRequirementRoutes(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID      = "01940000-0000-7000-8000-000000000010"
		otherOrgID = "01940000-0000-7000-8000-000000000011"
		reqID      = "req-lease-route-1"
		sbxID      = "sbx-lease-route-1"
		otherKey   = "req-unrelated-1"
	)
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Register(ctx, orgID, sbxID, "http://127.0.0.1:19001"); err != nil {
		t.Fatalf("Register(sbx) error = %v", err)
	}
	if err := px.Register(ctx, orgID, reqID, "http://127.0.0.1:19002"); err != nil {
		t.Fatalf("Register(req) error = %v", err)
	}
	if err := px.Register(ctx, otherOrgID, otherKey, "http://127.0.0.1:19003"); err != nil {
		t.Fatalf("Register(unrelated) error = %v", err)
	}
	if err := mem.UpsertSandboxLease(ctx, domain.SandboxLease{
		SandboxID:      sbxID,
		OrganizationID: orgID,
		RequirementID:  reqID,
		ExpiresAt:      time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatalf("UpsertSandboxLease() error = %v", err)
	}
	w := New(Deps{
		Repo:    mem,
		Preview: px,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	leases, err := w.loadSandboxLeases(ctx)
	if err != nil || len(leases) != 1 {
		t.Fatalf("loadSandboxLeases() = (%d, %v), want 1", len(leases), err)
	}
	w.applySandboxLeases(ctx, leases, time.Now())

	if _, err := mem.GetPreviewRoute(ctx, sbxID); err == nil {
		t.Fatal("过期租约回收后沙箱预览路由应被删除")
	}
	if _, err := mem.GetPreviewRoute(ctx, reqID); err == nil {
		t.Fatal("过期租约回收后绑定该沙箱的需求预览路由应被删除")
	}
	if _, err := mem.GetPreviewRoute(ctx, otherKey); err != nil {
		t.Fatalf("无关组织的预览路由不应被清理: %v", err)
	}
	if remaining, err := mem.ListSandboxLeases(ctx); err != nil || len(remaining) != 0 {
		t.Fatalf("过期租约应已删除，remaining=%+v err=%v", remaining, err)
	}
}

// TestReconcileSkipsReclaimWhenLeaseLoadFails 验证读取租约失败时整轮跳过回收：不销毁沙箱、不删数据库租约、不清理路由。
func TestReconcileSkipsReclaimWhenLeaseLoadFails(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID = "01940000-0000-7000-8000-000000000010"
		reqID = "req-reconcile-fail-1"
		sbxID = "sbx-reconcile-fail-1"
	)
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Register(ctx, orgID, sbxID, "http://127.0.0.1:19011"); err != nil {
		t.Fatalf("Register(sbx) error = %v", err)
	}
	if err := px.Register(ctx, orgID, reqID, "http://127.0.0.1:19012"); err != nil {
		t.Fatalf("Register(req) error = %v", err)
	}
	if err := mem.UpsertSandboxLease(ctx, domain.SandboxLease{
		SandboxID:      sbxID,
		OrganizationID: orgID,
		RequirementID:  reqID,
		ExpiresAt:      time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("UpsertSandboxLease() error = %v", err)
	}
	provider := &recordingSandboxProvider{name: "record"}
	w := New(Deps{
		Repo:          leaseLoadFailRepo{Repository: mem, err: errors.New("lease store down")},
		Sandbox:       sandbox.NewManager("record", provider),
		Preview:       px,
		SandboxDriver: "record",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	now := time.Now()
	w.mu.Lock()
	w.sbxLastUsed[sbxID] = now.Add(-2 * time.Hour)
	w.sbxDriver[sbxID] = "record"
	w.sbxRequirement[sbxID] = reqID
	w.mu.Unlock()

	if err := w.reconcileSandboxLeases(ctx, now, 30*time.Minute); err == nil {
		t.Fatal("reconcileSandboxLeases() error = nil, want 读取租约失败错误")
	}
	if destroyed := provider.destroyedIDs(); len(destroyed) != 0 {
		t.Fatalf("读取租约失败时不得销毁沙箱，destroyed=%v", destroyed)
	}
	if leases, err := mem.ListSandboxLeases(ctx); err != nil || len(leases) != 1 {
		t.Fatalf("读取租约失败时不得删除数据库租约，leases=%+v err=%v", leases, err)
	}
	if _, err := mem.GetPreviewRoute(ctx, sbxID); err != nil {
		t.Fatalf("读取租约失败时不得清理沙箱路由: %v", err)
	}
	if _, err := mem.GetPreviewRoute(ctx, reqID); err != nil {
		t.Fatalf("读取租约失败时不得清理需求路由: %v", err)
	}
	w.mu.Lock()
	_, stillTracked := w.sbxLastUsed[sbxID]
	w.mu.Unlock()
	if !stillTracked {
		t.Fatal("读取租约失败时不应移除 GC 追踪状态")
	}
}

// TestReconcileReclaimsIdleSandboxAndRequirementRoute 验证租约读取成功时空闲沙箱按内存归属被销毁并清理其需求路由。
func TestReconcileReclaimsIdleSandboxAndRequirementRoute(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID = "01940000-0000-7000-8000-000000000010"
		reqID = "req-reconcile-ok-1"
		sbxID = "sbx-reconcile-ok-1"
	)
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Register(ctx, orgID, sbxID, "http://127.0.0.1:19021"); err != nil {
		t.Fatalf("Register(sbx) error = %v", err)
	}
	if err := px.Register(ctx, orgID, reqID, "http://127.0.0.1:19022"); err != nil {
		t.Fatalf("Register(req) error = %v", err)
	}
	provider := &recordingSandboxProvider{name: "record"}
	w := New(Deps{
		Repo:          mem,
		Sandbox:       sandbox.NewManager("record", provider),
		Preview:       px,
		SandboxDriver: "record",
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	now := time.Now()
	w.mu.Lock()
	w.sbxLastUsed[sbxID] = now.Add(-2 * time.Hour)
	w.sbxDriver[sbxID] = "record"
	w.sbxOrg[sbxID] = orgID
	w.sbxRequirement[sbxID] = reqID
	w.mu.Unlock()

	if err := w.reconcileSandboxLeases(ctx, now, 30*time.Minute); err != nil {
		t.Fatalf("reconcileSandboxLeases() error = %v", err)
	}
	if destroyed := provider.destroyedIDs(); len(destroyed) != 1 || destroyed[0] != sbxID {
		t.Fatalf("destroyed = %v, want [%s]", destroyed, sbxID)
	}
	if _, err := mem.GetPreviewRoute(ctx, sbxID); err == nil {
		t.Fatal("空闲回收后沙箱路由应被删除")
	}
	if _, err := mem.GetPreviewRoute(ctx, reqID); err == nil {
		t.Fatal("空闲回收后需求路由应被删除")
	}
}

// TestRetainSandboxKeepsMemoryUnchangedWhenPersistFails 验证租约写库失败时只记录日志，不更新/延长内存保活表。
func TestRetainSandboxKeepsMemoryUnchangedWhenPersistFails(t *testing.T) {
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const (
		orgID       = "01940000-0000-7000-8000-000000000010"
		reqID       = "req-retain-fail-1"
		existingSbx = "sbx-retain-existing"
		newSbx      = "sbx-retain-new"
	)
	w := New(Deps{
		Repo:   leaseUpsertFailRepo{Repository: mem, err: errors.New("lease write down")},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	existingUntil := time.Now().Add(time.Minute)
	w.retainedSbx[existingSbx] = existingUntil

	w.RetainSandbox(ctx, orgID, reqID, existingSbx, 2*time.Hour)
	w.RetainSandbox(ctx, orgID, reqID, newSbx, 2*time.Hour)

	w.mu.Lock()
	gotUntil, existingRetained := w.retainedSbx[existingSbx]
	_, newRetained := w.retainedSbx[newSbx]
	_, existingTouched := w.sbxLastUsed[existingSbx]
	_, newTouched := w.sbxLastUsed[newSbx]
	w.mu.Unlock()
	if !existingRetained || !gotUntil.Equal(existingUntil) {
		t.Fatalf("写库失败不得延长已有内存保活期: retained=%v until=%v want=%v", existingRetained, gotUntil, existingUntil)
	}
	if newRetained {
		t.Fatal("写库失败不得新增内存保活条目")
	}
	if existingTouched || newTouched {
		t.Fatalf("写库失败不应刷新沙箱活跃时间: existingTouched=%v newTouched=%v", existingTouched, newTouched)
	}
	if leases, err := mem.ListSandboxLeases(ctx); err != nil || len(leases) != 0 {
		t.Fatalf("写库失败不应存在租约记录: leases=%+v err=%v", leases, err)
	}
}

// baselineStubSandbox 是基线哈希单测用的最小沙箱桩：local 名称走宿主 git 路径，其余名称仅用于路径推导断言。
type baselineStubSandbox struct{ name string }

func (p baselineStubSandbox) Name() string { return p.name }

func (p baselineStubSandbox) Create(context.Context, sandbox.CreateSpec) (*sandbox.Instance, error) {
	return nil, errors.New("stub: Create 未实现")
}

func (p baselineStubSandbox) Exists(context.Context, string) (bool, error) { return true, nil }

func (p baselineStubSandbox) Exec(context.Context, string, sandbox.ExecCmd, func(string, string)) (*sandbox.ExecResult, error) {
	return nil, errors.New("stub: Exec 未实现")
}

func (p baselineStubSandbox) ReadFile(context.Context, string, string) ([]byte, error) {
	return nil, errors.New("stub: ReadFile 未实现")
}

func (p baselineStubSandbox) WriteFile(context.Context, string, string, []byte) error {
	return errors.New("stub: WriteFile 未实现")
}

func (p baselineStubSandbox) ListFiles(context.Context, string, string) ([]sandbox.FileEntry, error) {
	return nil, nil
}

func (p baselineStubSandbox) StartApp(context.Context, string, sandbox.StartAppSpec) (string, error) {
	return "", errors.New("stub: StartApp 未实现")
}

func (p baselineStubSandbox) Destroy(context.Context, string) error { return nil }

func TestAutoFixRoundBudgetAndPayloadParsing(t *testing.T) {
	if maxAutoFixRounds != 3 {
		t.Fatalf("maxAutoFixRounds = %d, want 3", maxAutoFixRounds)
	}
	parseCases := []struct {
		name    string
		payload map[string]any
		want    int
	}{
		{name: "nil payload", payload: nil, want: 0},
		{name: "missing key", payload: map[string]any{"round": 1}, want: 0},
		{name: "int", payload: map[string]any{"verify_autofix_round": 2}, want: 2},
		{name: "int64", payload: map[string]any{"verify_autofix_round": int64(1)}, want: 1},
		{name: "json float64", payload: map[string]any{"verify_autofix_round": float64(3)}, want: 3},
		{name: "json number", payload: map[string]any{"verify_autofix_round": json.Number("2")}, want: 2},
		{name: "negative", payload: map[string]any{"verify_autofix_round": -1}, want: 0},
		{name: "wrong type", payload: map[string]any{"verify_autofix_round": "3"}, want: 0},
	}
	for _, tc := range parseCases {
		if got := payloadAutoFixRound(tc.payload); got != tc.want {
			t.Fatalf("payloadAutoFixRound(%s) = %d, want %d", tc.name, got, tc.want)
		}
	}

	// 从 0 开始连续触发：只允许 1、2、3 三轮，第四轮必须拒绝，避免门禁自愈无限建任务。
	var allowedRounds []int
	current := 0
	for range maxAutoFixRounds + 2 {
		next, ok := nextAutoFixRound(current)
		if !ok {
			if next != maxAutoFixRounds {
				t.Fatalf("拒绝时返回轮次 = %d, want %d", next, maxAutoFixRounds)
			}
			break
		}
		allowedRounds = append(allowedRounds, next)
		current = next
	}
	if len(allowedRounds) != maxAutoFixRounds {
		t.Fatalf("允许的自动修复轮次 = %v, want %d 轮", allowedRounds, maxAutoFixRounds)
	}
	for i, r := range allowedRounds {
		if r != i+1 {
			t.Fatalf("轮次未逐轮递增: %v", allowedRounds)
		}
	}
	if next, ok := nextAutoFixRound(-2); !ok || next != 1 {
		t.Fatalf("负数轮次应重置为第一轮，got (%d, %v)", next, ok)
	}
	if _, ok := nextAutoFixRound(maxAutoFixRounds); ok {
		t.Fatal("达到上限后必须拒绝继续自动修复")
	}

	emptyMsg := autoFixLimitMessage("   ")
	if !strings.Contains(emptyMsg, "3") || !strings.Contains(emptyMsg, "人工") {
		t.Fatalf("上限说明缺少轮次或人工提示: %q", emptyMsg)
	}
	if strings.Contains(emptyMsg, "最后一次失败原因") {
		t.Fatalf("空失败原因不应追加明细: %q", emptyMsg)
	}
	withDetail := autoFixLimitMessage("go test ./... 失败：基线测试未通过")
	if !strings.Contains(withDetail, "go test ./... 失败：基线测试未通过") {
		t.Fatalf("上限说明应保留失败原因: %q", withDetail)
	}
	longDetail := autoFixLimitMessage(strings.Repeat("错", 3000))
	if !strings.Contains(longDetail, "…") || len([]rune(longDetail)) > 1700 {
		t.Fatalf("超长失败原因应被截断，实际长度 %d", len([]rune(longDetail)))
	}
}

func TestBackendProbeBaseURLSelection(t *testing.T) {
	cases := []struct {
		name     string
		service  string
		preview  string
		expected string
	}{
		{name: "service url preferred", service: "http://127.0.0.1:18080", preview: "https://preview.example.com/p", expected: "http://127.0.0.1:18080"},
		{name: "https service", service: "https://svc.local:9000", preview: "", expected: "https://svc.local:9000"},
		{name: "fallback http preview", service: "", preview: "http://127.0.0.1:3000", expected: "http://127.0.0.1:3000"},
		{name: "relative preview rejected", service: "", preview: "/preview/req-1/app/", expected: ""},
		{name: "non-http service rejected", service: "/internal/app", preview: "http://127.0.0.1:5173", expected: "http://127.0.0.1:5173"},
		{name: "all empty", service: "", preview: "", expected: ""},
		{name: "scheme typo rejected", service: "httpx://bad", preview: "ftp://x", expected: ""},
	}
	for _, tc := range cases {
		if got := backendProbeBaseURL(tc.service, tc.preview); got != tc.expected {
			t.Fatalf("%s: backendProbeBaseURL(%q, %q) = %q, want %q", tc.name, tc.service, tc.preview, got, tc.expected)
		}
	}
}

func TestBuildGateSpecCarriesProjectCommandsAndBaselineHashes(t *testing.T) {
	projDet := &store.ProjectDetail{Project: domain.Project{
		InstallCmd: "npm ci",
		BuildCmd:   "npm run build",
		TestCmd:    "npm test",
	}}
	reqDet := &store.RequirementDetail{FileChanges: []domain.FileChange{
		{Path: "src/app.ts", ChangeType: "modify"},
	}}
	hashes := map[string]string{"tests/baseline/keep_test.go": "abc123"}
	spec := buildGateSpec("sbx-1", "/workspace", projDet, reqDet, hashes)
	if spec.SandboxID != "sbx-1" || spec.WorkDir != "/workspace" {
		t.Fatalf("沙箱字段未透传: %+v", spec)
	}
	if spec.InstallCmd != "npm ci" || spec.BuildCmd != "npm run build" || spec.TestCmd != "npm test" {
		t.Fatalf("项目显式命令未透传: install=%q build=%q test=%q", spec.InstallCmd, spec.BuildCmd, spec.TestCmd)
	}
	if len(spec.Changed) != 1 || spec.Changed[0].Path != "src/app.ts" {
		t.Fatalf("变更列表未透传: %+v", spec.Changed)
	}
	if spec.BaselineHashes["tests/baseline/keep_test.go"] != "abc123" {
		t.Fatalf("基线哈希未透传: %+v", spec.BaselineHashes)
	}
	// 指针为空时不得 panic，且 InstallCmd 为空字符串以保留门禁自动探测能力。
	empty := buildGateSpec("", "", nil, nil, nil)
	if empty.InstallCmd != "" || empty.BuildCmd != "" || empty.TestCmd != "" || len(empty.Changed) != 0 || len(empty.BaselineHashes) != 0 {
		t.Fatalf("空详情构建的门禁规格异常: %+v", empty)
	}
}

func workerTestRunGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=Worker Test", "-c", "user.email=worker-test@example.com", "-c", "core.autocrlf=false"}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v 失败: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func workerTestWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func workerTestSHA256(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func workerTestLogCollector() (func(kind, text string), *[]string) {
	var lines []string
	return func(kind, text string) {
		lines = append(lines, kind+": "+text)
	}, &lines
}

func TestCollectBaselineHashesUsesTrustedGitBaseline(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("宿主未安装 git，跳过基线哈希提取测试")
	}
	const baselineContent = "package baseline\n\nfunc TestKeep(t *testing.T) {}\n"
	const tamperedContent = "package baseline\n\nfunc TestKeep(t *testing.T) { /* 被篡改 */ }\n"

	dir := t.TempDir()
	workerTestRunGit(t, dir, "init", "-b", "main")
	workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), baselineContent)
	workerTestWriteFile(t, filepath.Join(dir, "README.md"), "demo\n")
	workerTestRunGit(t, dir, "add", "-A")
	workerTestRunGit(t, dir, "commit", "-m", "base")
	baseSHA := workerTestRunGit(t, dir, "rev-parse", "HEAD")
	// 模拟克隆后存在的远端默认分支跟踪引用。
	workerTestRunGit(t, dir, "update-ref", "refs/remotes/origin/main", baseSHA)

	// 编码智能体在需求分支上篡改受保护基线文件并提交。
	workerTestRunGit(t, dir, "checkout", "-B", "feat/tamper")
	workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), tamperedContent)
	workerTestRunGit(t, dir, "add", "-A")
	workerTestRunGit(t, dir, "commit", "-m", "tamper baseline")
	tamperedSHA := workerTestRunGit(t, dir, "rev-parse", "HEAD")
	if tamperedSHA == baseSHA {
		t.Fatal("篡改提交应产生新的提交号")
	}

	w := New(Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	sbx := baselineStubSandbox{name: "local"}
	proj := domain.Project{DefaultBranch: "main"}

	t.Run("从远端默认分支跟踪引用读取基线而非工作区", func(t *testing.T) {
		logFn, logs := workerTestLogCollector()
		hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/tamper"}, logFn)
		if len(hashes) != 1 {
			t.Fatalf("期望提取 1 个基线文件哈希，got %+v", hashes)
		}
		got, ok := hashes["tests/baseline/keep_test.go"]
		if !ok {
			t.Fatalf("缺少 tests/baseline/keep_test.go 的哈希: %+v", hashes)
		}
		if got != workerTestSHA256(baselineContent) {
			t.Fatalf("基线哈希 = %s, want %s（不应取被篡改后的工作区或需求分支内容）", got, workerTestSHA256(baselineContent))
		}
		if got == workerTestSHA256(tamperedContent) {
			t.Fatal("基线哈希与被篡改内容一致，说明错误地使用了当前工作区")
		}
		if len(*logs) == 0 || !strings.Contains(strings.Join(*logs, "\n"), "可信 Git 基线") {
			t.Fatalf("应记录从可信 Git 基线提取哈希的日志: %v", *logs)
		}
	})

	t.Run("远端默认分支前进时 BaseCommitSHA 优先", func(t *testing.T) {
		workerTestRunGit(t, dir, "update-ref", "refs/remotes/origin/main", tamperedSHA)
		logFn, _ := workerTestLogCollector()
		hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{
			BranchName:    "feat/tamper",
			BaseCommitSHA: baseSHA,
		}, logFn)
		if hashes["tests/baseline/keep_test.go"] != workerTestSHA256(baselineContent) {
			t.Fatalf("BaseCommitSHA 应优先于跟踪引用，got %+v", hashes)
		}
		workerTestRunGit(t, dir, "update-ref", "refs/remotes/origin/main", baseSHA)
	})

	t.Run("需求分支等于默认分支时不信任工作分支本地引用", func(t *testing.T) {
		workerTestRunGit(t, dir, "update-ref", "-d", "refs/remotes/origin/main")
		logFn, logs := workerTestLogCollector()
		hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "main"}, logFn)
		if len(hashes) != 0 {
			t.Fatalf("默认分支即工作分支且无跟踪引用时不得读取该分支，got %+v", hashes)
		}
		if !strings.Contains(strings.Join(*logs, "\n"), "退回路径规则") {
			t.Fatalf("降级时应说明退回路径规则: %v", *logs)
		}
	})

	t.Run("工作分支不同于默认分支时可回退本地默认分支引用", func(t *testing.T) {
		// 当前工作区在 feat/tamper 分支，本地 refs/heads/main 仍指向基线提交。
		logFn, _ := workerTestLogCollector()
		hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/tamper"}, logFn)
		if hashes["tests/baseline/keep_test.go"] != workerTestSHA256(baselineContent) {
			t.Fatalf("应回退本地默认分支引用读取基线内容，got %+v", hashes)
		}
	})
}

func TestCollectBaselineHashesMultiRepoScope(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("宿主未安装 git，跳过基线哈希提取测试")
	}
	root := t.TempDir()
	const svcContent = "package svc\n\nfunc TestSvc(t *testing.T) {}\n"
	svcDir := filepath.Join(root, "svc")
	if err := os.MkdirAll(svcDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", svcDir, err)
	}
	workerTestRunGit(t, svcDir, "init", "-b", "main")
	workerTestWriteFile(t, filepath.Join(svcDir, "tests", "baseline", "svc_test.go"), svcContent)
	workerTestRunGit(t, svcDir, "add", "-A")
	workerTestRunGit(t, svcDir, "commit", "-m", "svc base")

	w := New(Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	proj := domain.Project{
		DefaultBranch: "main",
		Repositories: []domain.ProjectRepository{
			{Name: "svc", RepoURL: "https://example.com/svc.git", MountPath: "svc"},
			{Name: "svc-dup", RepoURL: "https://example.com/svc-dup.git", MountPath: "svc"},
		},
	}
	logFn, _ := workerTestLogCollector()
	hashes := w.collectBaselineHashes(t.Context(), baselineStubSandbox{name: "local"}, "sbx-1", root, proj, domain.Requirement{BranchName: "feat/x"}, logFn)
	key := "svc/tests/baseline/svc_test.go"
	if hashes[key] != workerTestSHA256(svcContent) {
		t.Fatalf("多仓库挂载路径哈希 = %+v, want key %s", hashes, key)
	}
	if len(hashes) != 1 {
		t.Fatalf("重复挂载路径应去重，got %d 项", len(hashes))
	}

	scopes := baselineReposcopes(domain.Project{})
	if len(scopes) != 1 || scopes[0] != "" {
		t.Fatalf("未配置仓库时应检查工作目录根，got %v", scopes)
	}
}

func TestCollectBaselineHashesDegradesHonestly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("宿主未安装 git，跳过基线哈希提取测试")
	}
	w := New(Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	sbx := baselineStubSandbox{name: "local"}
	proj := domain.Project{DefaultBranch: "main"}

	t.Run("非 git 目录返回空并说明退回路径规则", func(t *testing.T) {
		dir := t.TempDir()
		workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), "package baseline\n")
		logFn, logs := workerTestLogCollector()
		if hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/x"}, logFn); len(hashes) != 0 {
			t.Fatalf("非 git 目录不得产出哈希: %+v", hashes)
		}
		joined := strings.Join(*logs, "\n")
		if !strings.Contains(joined, "退回路径规则") {
			t.Fatalf("应记录退回路径规则的日志: %v", *logs)
		}
	})

	t.Run("空仓库无基线提交返回空", func(t *testing.T) {
		dir := t.TempDir()
		workerTestRunGit(t, dir, "init", "-b", "main")
		workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), "package baseline\n")
		logFn, logs := workerTestLogCollector()
		if hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/x"}, logFn); len(hashes) != 0 {
			t.Fatalf("空仓库不得产出哈希: %+v", hashes)
		}
		if !strings.Contains(strings.Join(*logs, "\n"), "退回路径规则") {
			t.Fatalf("应记录降级日志: %v", *logs)
		}
	})

	t.Run("非法 BaseCommitSHA 不得拼入命令", func(t *testing.T) {
		dir := t.TempDir()
		workerTestRunGit(t, dir, "init", "-b", "main")
		workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), "package baseline\n")
		workerTestRunGit(t, dir, "add", "-A")
		workerTestRunGit(t, dir, "commit", "-m", "base")
		logFn, _ := workerTestLogCollector()
		hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/x", BaseCommitSHA: "main; echo pwned"}, logFn)
		if len(hashes) != 0 {
			t.Fatalf("非法提交号必须降级为路径规则: %+v", hashes)
		}
	})

	t.Run("缺少沙箱或工作目录时直接返回空", func(t *testing.T) {
		logFn, logs := workerTestLogCollector()
		if hashes := w.collectBaselineHashes(t.Context(), nil, "sbx-1", t.TempDir(), proj, domain.Requirement{}, logFn); len(hashes) != 0 {
			t.Fatalf("无沙箱时不得产出哈希: %+v", hashes)
		}
		if len(*logs) != 0 {
			t.Fatalf("未执行提取时不应写日志: %v", *logs)
		}
	})

	t.Run("无 tests/baseline 目录时降级", func(t *testing.T) {
		dir := t.TempDir()
		workerTestRunGit(t, dir, "init", "-b", "main")
		workerTestWriteFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() {}\n")
		workerTestRunGit(t, dir, "add", "-A")
		workerTestRunGit(t, dir, "commit", "-m", "base")
		logFn, _ := workerTestLogCollector()
		if hashes := w.collectBaselineHashes(t.Context(), sbx, "sbx-1", dir, proj, domain.Requirement{BranchName: "feat/x"}, logFn); len(hashes) != 0 {
			t.Fatalf("基线提交无受保护文件时应返回空: %+v", hashes)
		}
	})
}

func TestBaselineGitHelpers(t *testing.T) {
	if got := baselineRepoDir(baselineStubSandbox{name: "docker"}, "/workspace", "svc"); got != "/workspace/svc" {
		t.Fatalf("docker 仓库目录 = %q, want /workspace/svc", got)
	}
	if got := baselineRepoDir(baselineStubSandbox{name: "docker"}, "/workspace/", ""); got != "/workspace/" {
		t.Fatalf("docker 根目录 = %q", got)
	}
	localDir := baselineRepoDir(baselineStubSandbox{name: "local"}, filepath.Join("tmp", "ws"), "svc/api")
	if localDir != filepath.Join("tmp", "ws", "svc", "api") {
		t.Fatalf("local 仓库目录 = %q", localDir)
	}
	safe := []string{"main", "release/v1.2", "feat_x-1", "a.b"}
	for _, name := range safe {
		if !isSafeGitBranchName(name) {
			t.Fatalf("合法分支名被拒绝: %q", name)
		}
	}
	unsafe := []string{"", "-x", "a..b", "/main", "main/", "main;rm", "a b", "refs/heads/main~1"}
	for _, name := range unsafe {
		if isSafeGitBranchName(name) {
			t.Fatalf("非法分支名被接受: %q", name)
		}
	}
	if got := shortSHA("1234567890abcdef"); got != "12345678" {
		t.Fatalf("shortSHA = %q", got)
	}
	if got := shortSHA("abc"); got != "abc" {
		t.Fatalf("shortSHA 短串 = %q", got)
	}

	if got := truncateLogText("abcdef", 3); got != "abc…" {
		t.Fatalf("truncateLogText = %q", got)
	}
	if got := truncateLogText("abc", 3); got != "abc" {
		t.Fatalf("truncateLogText 未超长不应截断: %q", got)
	}
}

func TestGateSpecBaselineHashDetectsTamperWithoutPathChange(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("宿主未安装 git")
	}
	dir := t.TempDir()
	const baselineContent = "package baseline\n\nfunc TestKeep(t *testing.T) {}\n"
	workerTestRunGit(t, dir, "init", "-b", "main")
	workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), baselineContent)
	workerTestRunGit(t, dir, "add", "-A")
	workerTestRunGit(t, dir, "commit", "-m", "base")
	baseSHA := workerTestRunGit(t, dir, "rev-parse", "HEAD")

	w := New(Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	proj := domain.Project{DefaultBranch: "main"}
	logFn, _ := workerTestLogCollector()
	hashes := w.collectBaselineHashes(t.Context(), baselineStubSandbox{name: "local"}, "sbx-1", dir, proj, domain.Requirement{
		BranchName:    "feat/x",
		BaseCommitSHA: baseSHA,
	}, logFn)
	if len(hashes) != 1 {
		t.Fatalf("基线哈希数量 = %d, want 1", len(hashes))
	}

	// 只改内容不改路径：Changed 不含基线路径，必须依赖哈希比对拦截（Gate.Run 在 testgate 包已有覆盖，这里校验哈希本身）。
	workerTestWriteFile(t, filepath.Join(dir, "tests", "baseline", "keep_test.go"), "package baseline\n\nfunc TestKeep(t *testing.T) { /* tampered */ }\n")
	spec := buildGateSpec("sbx-1", dir, &store.ProjectDetail{}, &store.RequirementDetail{}, hashes)
	if got := spec.BaselineHashes["tests/baseline/keep_test.go"]; got != workerTestSHA256(baselineContent) {
		t.Fatalf("期望哈希 = %s, want %s", got, workerTestSHA256(baselineContent))
	}
	if workerTestSHA256("tampered") == hashes["tests/baseline/keep_test.go"] {
		t.Fatal("篡改后的内容不应与基线哈希一致")
	}
	if spec.InstallCmd != "" {
		t.Fatalf("项目未配置安装命令时门禁规格应留空以保留自动探测: %q", spec.InstallCmd)
	}
}
