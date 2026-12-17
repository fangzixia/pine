package worker

import (
	"io"
	"log/slog"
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
		Deployers: deploy.NewRegistry("http://127.0.0.1:9090", ""),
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
		RepoURL:        "",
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

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		det, derr := mem.GetRequirementDetail(ctx, orgID, req.ID)
		if derr == nil && det.Requirement.Status == domain.StatusReviewing {
			if len(det.Runs) == 0 || len(det.TestRuns) == 0 || len(det.Reports) == 0 {
				t.Fatalf("expected runs, testRuns and acceptance report, got runs=%d tests=%d reports=%d", len(det.Runs), len(det.TestRuns), len(det.Reports))
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	det, _ := mem.GetRequirementDetail(ctx, orgID, req.ID)
	_, logs, _ := mem.GetJobWithLogs(ctx, orgID, jobID, 0)
	t.Fatalf("timed out waiting for reviewing status, current=%s logs=%+v", det.Requirement.Status, logs)
}
