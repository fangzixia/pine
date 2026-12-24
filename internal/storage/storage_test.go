package storage

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRootPrefersEnvAndResolvesAbsolutePath 验证 MATRIX_DATA_DIR 优先且相对路径会被规范化为绝对路径。
func TestRootPrefersEnvAndResolvesAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(EnvDataDir, dir)
	got := Root(context.Background())
	want, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		t.Fatalf("filepath.Abs() error = %v", err)
	}
	if got != want {
		t.Fatalf("Root() = %q, want %q", got, want)
	}

	// 上下文已取消时，显式配置的根目录仍应返回而不回退到其他目录。
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if gotCanceled := Root(canceled); gotCanceled != want {
		t.Fatalf("Root(canceled) = %q, want %q", gotCanceled, want)
	}

	// 相对目录应转换为绝对路径，避免随工作目录漂移。
	t.Setenv(EnvDataDir, "relative-data-dir")
	absGot := Root(context.Background())
	if !filepath.IsAbs(absGot) || !strings.HasSuffix(filepath.Clean(absGot), "relative-data-dir") {
		t.Fatalf("Root(relative env) = %q, want absolute path ending with relative-data-dir", absGot)
	}
}

// TestEnsureCreatesDataLayoutAndRejectsCanceledContext 验证 Ensure 创建根目录及一级子目录，并在上下文取消时失败。
func TestEnsureCreatesDataLayoutAndRejectsCanceledContext(t *testing.T) {
	root := filepath.Join(t.TempDir(), "matrix-data")
	t.Setenv(EnvDataDir, root)
	if err := Ensure(context.Background()); err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	for _, dir := range []string{
		root,
		filepath.Join(root, dirRepositories),
		filepath.Join(root, dirLiveApps),
		filepath.Join(root, dirArtifacts),
		filepath.Join(root, dirWork),
		filepath.Join(root, dirWork, dirSandboxes),
	} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatalf("Ensure() 应创建目录 %s: info=%v err=%v", dir, info, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("ReadDir(%s) error = %v", root, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".matrix-write-probe-") {
			t.Fatalf("Ensure() 遗留写探测临时文件: %s", entry.Name())
		}
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Ensure(canceled); err == nil {
		t.Fatal("Ensure(canceled) error = nil, want 取消错误")
	}
}

// TestPathHelpersIsolateTenantsAndSandboxes 验证各路径辅助函数按组织/对象隔离，且沙箱目录使用独立命名空间。
func TestPathHelpersIsolateTenantsAndSandboxes(t *testing.T) {
	root := t.TempDir()
	t.Setenv(EnvDataDir, root)

	repoDir, err := RepositoryDir("org-a", "demo-app")
	if err != nil {
		t.Fatalf("RepositoryDir() error = %v", err)
	}
	wantRepo := filepath.Join(root, dirRepositories, "org-a", "demo-app")
	if repoDir != wantRepo {
		t.Fatalf("RepositoryDir() = %q, want %q", repoDir, wantRepo)
	}
	// slug 为空时默认使用 app，保持历史行为。
	defaultRepo, err := RepositoryDir("org-a", "  ")
	if err != nil {
		t.Fatalf("RepositoryDir(default slug) error = %v", err)
	}
	if defaultRepo != filepath.Join(root, dirRepositories, "org-a", "app") {
		t.Fatalf("RepositoryDir(default slug) = %q", defaultRepo)
	}
	if otherOrg, err := RepositoryDir("org-b", "demo-app"); err != nil || otherOrg == repoDir {
		t.Fatalf("不同组织仓库目录必须隔离: dir=%q err=%v", otherOrg, err)
	}

	// RepositoryDirIn 支持自定义仓库根目录（如测试或外部部署），仍执行相同的分段校验与越界防护。
	customBase := t.TempDir()
	customDir, err := RepositoryDirIn(customBase, "org-a", "demo-app")
	if err != nil {
		t.Fatalf("RepositoryDirIn() error = %v", err)
	}
	if customDir != filepath.Join(customBase, "org-a", "demo-app") {
		t.Fatalf("RepositoryDirIn() = %q", customDir)
	}

	liveDir, ok := LiveAppDir("org-a", "demo-app")
	if !ok {
		t.Fatal("LiveAppDir() ok = false, want true")
	}
	if liveDir != filepath.Join(root, dirLiveApps, "org-a", "demo-app") {
		t.Fatalf("LiveAppDir() = %q", liveDir)
	}

	artifactDir, err := ArtifactDir("org-a")
	if err != nil || artifactDir != filepath.Join(root, dirArtifacts, "org-a") {
		t.Fatalf("ArtifactDir() = (%q, %v)", artifactDir, err)
	}

	sbxDir, err := SandboxDir("sbx-123")
	if err != nil {
		t.Fatalf("SandboxDir() error = %v", err)
	}
	if sbxDir != filepath.Join(root, dirWork, dirSandboxes, "sbx-123") {
		t.Fatalf("SandboxDir() = %q, want 独立 sandboxes 命名空间", sbxDir)
	}
	if SandboxesDir() != filepath.Join(root, dirWork, dirSandboxes) {
		t.Fatalf("SandboxesDir() = %q", SandboxesDir())
	}

	previewDir, err := PreviewDir("req-123")
	if err != nil || previewDir != filepath.Join(root, dirWork, dirPreviews, "req-123") {
		t.Fatalf("PreviewDir() = (%q, %v)", previewDir, err)
	}
	deployDir, err := DeployDir("job-123")
	if err != nil || deployDir != filepath.Join(root, dirWork, dirDeploys, "job-123") {
		t.Fatalf("DeployDir() = (%q, %v)", deployDir, err)
	}
}

// TestSegmentValidationRejectsTraversal 验证所有标识校验与路径拼接均拒绝路径穿越、绝对路径与非法字符。
func TestSegmentValidationRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	t.Setenv(EnvDataDir, root)
	base := filepath.Join(root, "base")

	badOrgs := []string{"", ".", "..", "../evil", "org/evil", `org\evil`, "/etc", "org with space", strings.Repeat("a", 65)}
	for _, org := range badOrgs {
		if ValidOrgID(org) {
			t.Fatalf("ValidOrgID(%q) = true, want false", org)
		}
		if _, err := OrgDir(base, org); err == nil {
			t.Fatalf("OrgDir(%q) error = nil, want 非法组织标识错误", org)
		}
		if _, err := ArtifactDir(org); err == nil {
			t.Fatalf("ArtifactDir(%q) error = nil, want 非法组织标识错误", org)
		}
		if _, ok := LiveAppDir(org, "app"); ok {
			t.Fatalf("LiveAppDir(%q) ok = true, want false", org)
		}
	}
	for _, org := range []string{"org-a", "01940000-0000-7000-8000-000000000010", "Org_1"} {
		if !ValidOrgID(org) {
			t.Fatalf("ValidOrgID(%q) = false, want true", org)
		}
	}

	badSlugs := []string{"..", "../evil", "a/b", `a\b`, "/abs", "UPPER", "-dash", "has space", strings.Repeat("a", 42)}
	for _, slug := range badSlugs {
		if ValidSlug(slug) {
			t.Fatalf("ValidSlug(%q) = true, want false", slug)
		}
		if _, err := RepositoryDir("org-a", slug); err == nil {
			t.Fatalf("RepositoryDir(%q) error = nil, want 非法 slug 错误", slug)
		}
		if _, ok := LiveAppDir("org-a", slug); ok {
			t.Fatalf("LiveAppDir(slug=%q) ok = true, want false", slug)
		}
	}
	if !ValidSlug("demo-app") || !ValidSlug("app") {
		t.Fatal("合法 slug 被拒绝")
	}

	if _, err := RepositoryDirIn("", "org-a", "app"); err == nil {
		t.Fatal("RepositoryDirIn 空根目录应返回错误")
	}

	badIDs := []string{"", ".", "..", "../evil", "sbx/evil", `sbx\evil`, "/abs", "id with space", strings.Repeat("a", 129)}
	for _, id := range badIDs {
		if ValidObjectID(id) {
			t.Fatalf("ValidObjectID(%q) = true, want false", id)
		}
		if _, err := SandboxDir(id); err == nil {
			t.Fatalf("SandboxDir(%q) error = nil, want 非法标识错误", id)
		}
		if _, err := PreviewDir(id); err == nil {
			t.Fatalf("PreviewDir(%q) error = nil, want 非法标识错误", id)
		}
		if _, err := DeployDir(id); err == nil {
			t.Fatalf("DeployDir(%q) error = nil, want 非法标识错误", id)
		}
	}
	if !ValidObjectID("sbx-123") || !ValidObjectID("01940000-0000-7000-8000-000000000010") {
		t.Fatal("合法对象标识被拒绝")
	}

	// 直接检验 safeJoin 拒绝越界段。
	if _, err := safeJoin(base, ".."); err == nil {
		t.Fatal("safeJoin(..) error = nil, want 越界错误")
	}
	if _, err := safeJoin(base, "../evil"); err == nil {
		t.Fatal("safeJoin(../evil) error = nil, want 越界错误")
	}
	if joined, err := safeJoin(base, "child"); err != nil || joined != filepath.Join(base, "child") {
		t.Fatalf("safeJoin(child) = (%q, %v)", joined, err)
	}
}

// TestDirUsableProbesExistingDirectoryWritable 验证 dirUsable 对已存在目录同样执行真实写探测。
func TestDirUsableProbesExistingDirectoryWritable(t *testing.T) {
	dir := t.TempDir()
	if !dirUsable(dir) {
		t.Fatal("可写已存在目录 dirUsable() = false, want true")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir() error = %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("dirUsable() 应清理写探测文件，残留: %v", entries)
	}

	filePath := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if dirUsable(filePath) {
		t.Fatalf("普通文件路径 dirUsable(%q) = true, want false", filePath)
	}

	created := filepath.Join(dir, "nested", "created")
	if !dirUsable(created) {
		t.Fatalf("不存在但可创建的目录 dirUsable(%q) = false, want true", created)
	}
	info, err := os.Stat(created)
	if err != nil || !info.IsDir() {
		t.Fatalf("dirUsable(%q) 应创建目录: info=%v err=%v", created, info, err)
	}
}
