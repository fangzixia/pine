package testgate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"matrix/internal/domain"
	"matrix/internal/sandbox"
)

type stubSandbox struct {
	results map[string]*sandbox.ExecResult
	ran     []string
}

func (s *stubSandbox) Name() string { return "stub" }
func (s *stubSandbox) Create(context.Context, sandbox.CreateSpec) (*sandbox.Instance, error) {
	return &sandbox.Instance{ID: "sbx-stub"}, nil
}
func (s *stubSandbox) Exists(context.Context, string) (bool, error) { return true, nil }
func (s *stubSandbox) Exec(_ context.Context, _ string, cmd sandbox.ExecCmd, _ func(stream, chunk string)) (*sandbox.ExecResult, error) {
	s.ran = append(s.ran, cmd.Command)
	if res, ok := s.results[cmd.Command]; ok {
		return res, nil
	}
	return &sandbox.ExecResult{ExitCode: 0, Stdout: "ok"}, nil
}
func (s *stubSandbox) WriteFile(context.Context, string, string, []byte) error { return nil }
func (s *stubSandbox) ReadFile(context.Context, string, string) ([]byte, error) {
	return nil, nil
}
func (s *stubSandbox) ListFiles(context.Context, string, string) ([]sandbox.FileEntry, error) {
	return nil, nil
}
func (s *stubSandbox) StartApp(context.Context, string, sandbox.StartAppSpec) (string, error) {
	return "", nil
}
func (s *stubSandbox) Destroy(context.Context, string) error { return nil }

func TestGateWithoutCommandsIsUnverified(t *testing.T) {
	report, err := NewGate().Run(context.Background(), nil, GateSpec{SandboxID: "sbx-1"}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if report.Passed {
		t.Fatal("gate without build/test commands must not report Passed")
	}
	if !report.Unverified {
		t.Fatal("gate without build/test commands should be marked Unverified")
	}
	if report.ErrorOutput == "" {
		t.Fatal("expected explanatory error output for unverified gate")
	}
	if len(report.Checks) < 2 {
		t.Fatalf("expected structured checks, got %d", len(report.Checks))
	}
	if report.BusinessSummary == "" {
		t.Fatal("expected non-empty business summary")
	}
}

func TestGateBaselineProtectionInNestedRepository(t *testing.T) {
	report, err := NewGate().Run(context.Background(), nil, GateSpec{
		SandboxID: "sbx-1",
		BuildCmd:  "make build",
		Changed: []domain.FileChange{
			{Path: "shop-web/tests/baseline/login_test.go", ChangeType: "modified"},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if report.Passed || report.BaselineOK {
		t.Fatalf("expected baseline violation in nested repo, got passed=%v baseline_ok=%v", report.Passed, report.BaselineOK)
	}
	if report.FailedCount != 1 {
		t.Fatalf("expected FailedCount=1, got %d", report.FailedCount)
	}
}

func TestGateAutoDetectsNodeBuildAndTest(t *testing.T) {
	dir := t.TempDir()
	pkg := `{"name":"demo","scripts":{"build":"vite build","test":"vitest run"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	sbx := &stubSandbox{
		results: map[string]*sandbox.ExecResult{
			"npm run build": {ExitCode: 0, Stdout: "built in 1.2s"},
			"npm test":      {ExitCode: 0, Stdout: "3 passed"},
		},
	}
	report, err := NewGate().Run(context.Background(), sbx, GateSpec{
		SandboxID: "sbx-1",
		WorkDir:   dir,
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.Passed || !report.AutoDetected || !report.BuildOK || !report.TestOK {
		t.Fatalf("expected auto-detected pass, got %+v", report)
	}
	if report.PassedCount != 3 || report.TotalCount != 3 || report.FailedCount != 0 {
		t.Fatalf("unexpected counts: passed=%d failed=%d total=%d", report.PassedCount, report.FailedCount, report.TotalCount)
	}
	if len(sbx.ran) != 2 || sbx.ran[0] != "npm run build" || sbx.ran[1] != "npm test" {
		t.Fatalf("unexpected commands executed: %v", sbx.ran)
	}
}

func TestGateAutoDetectsStaticWebApp(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<!doctype html><h1>Hello</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := NewGate().Run(context.Background(), nil, GateSpec{
		SandboxID: "sbx-1",
		WorkDir:   dir,
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.Passed || !report.AutoDetected || report.Unverified {
		t.Fatalf("expected static web self-check pass, got %+v", report)
	}
	if report.PassedCount != 2 {
		t.Fatalf("expected 2 passed checks (baseline + static_web), got %d", report.PassedCount)
	}
}

func TestGateBuildOnlyDoesNotClaimUnitTestsPassed(t *testing.T) {
	dir := t.TempDir()
	pkg := `{"name":"demo","scripts":{"build":"vite build"}}`
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(pkg), 0o644); err != nil {
		t.Fatal(err)
	}
	sbx := &stubSandbox{
		results: map[string]*sandbox.ExecResult{
			"npm run build": {ExitCode: 0, Stdout: "built"},
		},
	}
	report, err := NewGate().Run(context.Background(), sbx, GateSpec{
		SandboxID: "sbx-1",
		WorkDir:   dir,
	}, nil)
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if !report.Passed || !report.BuildOK {
		t.Fatalf("expected build-only pass, got %+v", report)
	}
	if report.TestOK {
		t.Fatal("build-only project must not claim TestOK=true when no tests ran")
	}
	if len(report.Checks) != 3 || report.Checks[2].Status != "skipped" {
		t.Fatalf("expected skipped unit_test check, got %+v", report.Checks)
	}
}

func TestRunVisualSmokeCheckStaticPage(t *testing.T) {
	siteDir := t.TempDir()
	artDir := t.TempDir()
	html := `<!doctype html><html lang="zh-CN"><body><h1>Matrix 验收实测页面</h1><button>提交</button></body></html>`
	if err := os.WriteFile(filepath.Join(siteDir, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatal(err)
	}
	res := RunVisualSmokeCheck(context.Background(), "", siteDir, artDir, "req-visual-1")
	if res.Check.ID != "visual_runtime" {
		t.Fatalf("unexpected check id: %+v", res.Check)
	}
	if res.Check.Status == "failed" {
		t.Fatalf("visual smoke check unexpectedly failed: %+v", res.Check)
	}
	if res.Check.Status == "passed" {
		if len(res.Artifacts) != 2 || len(res.ScreenshotPaths) != 2 {
			t.Fatalf("expected desktop & mobile screenshots when passed, got artifacts=%d paths=%d", len(res.Artifacts), len(res.ScreenshotPaths))
		}
	}
}

func TestRunCLISmokeCheckDetectsGoCLIAndCapturesOutput(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module demo-cli\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "cmd", "mytool"), 0o755); err != nil {
		t.Fatal(err)
	}
	sbx := &stubSandbox{
		results: map[string]*sandbox.ExecResult{
			"go run ./cmd/mytool --help": {ExitCode: 0, Stdout: "Usage: mytool [flags]\n  --input string  输入文件路径"},
		},
	}
	res := RunCLISmokeCheck(context.Background(), sbx, "sbx-cli-1", dir)
	if res.Check.Status != "passed" {
		t.Fatalf("expected CLI smoke check passed, got %+v", res.Check)
	}
	if len(res.Samples) != 1 || !res.Samples[0].Passed || !strings.Contains(res.Samples[0].Output, "Usage: mytool") {
		t.Fatalf("unexpected CLI sample output: %+v", res.Samples)
	}
}

func TestRunBackendDesktopAndGeneralChecks(t *testing.T) {
	// 1. Backend endpoint discovery
	beDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(beDir, "routes.go"), []byte(`package api
func register() {
	r.Handle("GET /api/v1/orders", listOrders)
	r.Handle("POST /api/v1/orders", createOrder)
}`), 0o644); err != nil {
		t.Fatal(err)
	}
	beRes := RunBackendSmokeCheck(beDir, true)
	if beRes.Check.Status != "skipped" || len(beRes.Endpoints) != 2 {
		t.Fatalf("unexpected backend check: %+v", beRes)
	}
	if !strings.Contains(beRes.Check.Summary, "未提供运行中服务地址，未执行真实接口探测") {
		t.Fatalf("backend smoke check without baseURL must state no real probe: %+v", beRes.Check)
	}
	for _, ep := range beRes.Endpoints {
		if ep.Passed {
			t.Fatalf("backend smoke check without baseURL must not mark endpoint passed: %+v", ep)
		}
	}

	// 2. Desktop framework & installer artifact check
	dtDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dtDir, "src-tauri", "target", "release"), 0o755)
	_ = os.WriteFile(filepath.Join(dtDir, "src-tauri", "tauri.conf.json"), []byte(`{"productName":"MatrixApp"}`), 0o644)
	_ = os.WriteFile(filepath.Join(dtDir, "src-tauri", "target", "release", "MatrixApp.exe"), []byte("MZ-stub"), 0o644)
	dtRes := RunDesktopArtifactCheck(dtDir)
	if dtRes.Framework != "Tauri" || dtRes.Check.Status != "passed" || len(dtRes.Artifacts) != 1 {
		t.Fatalf("unexpected desktop check: %+v", dtRes)
	}

	// 3. General software deliverable check
	genDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(genDir, "README.md"), []byte("# Demo\n\n这是一个用于验证交付物完整性的示例项目说明文档。"), 0o644)
	_ = os.WriteFile(filepath.Join(genDir, "core_test.go"), []byte("package core"), 0o644)
	genRes := RunGeneralDeliverableCheck(genDir)
	if genRes.Check.Status != "passed" || !genRes.Summary.HasReadme || genRes.Summary.TestFileCount != 1 {
		t.Fatalf("unexpected general check: %+v", genRes)
	}
}
