package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"matrix/internal/domain"
	"matrix/internal/sandbox"
	"matrix/internal/store"
)

func TestMaskGitToken(t *testing.T) {
	const token = "glpat-secret-token-123"
	raw := "fatal: unable to access 'http://oauth2:glpat-secret-token-123@192.168.1.61:8088/a/b.git'"
	got := maskGitToken(raw, token)
	if strings.Contains(got, token) {
		t.Fatalf("expected token to be masked, got %q", got)
	}
	if !strings.Contains(got, "oauth2:***@") {
		t.Fatalf("expected masked credential in url, got %q", got)
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("a'b c"); got != `'a'\''b c'` {
		t.Fatalf("unexpected quoted string: %q", got)
	}
}

func TestSyncWorkspaceRepositoriesSkipsInitializedLocalRepo(t *testing.T) {
	w := New(Deps{Repo: store.NewMemStore(nil)})
	workDir := t.TempDir()
	repoDir := filepath.Join(workDir, "monitor-service")
	if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	inst := &sandbox.Instance{ID: "sbx-1", Driver: "local", WorkDir: workDir}
	proj := domain.Project{
		DefaultBranch: "main",
		Repositories: []domain.ProjectRepository{
			{RepoURL: "http://127.0.0.1:1/unreachable.git", MountPath: "monitor-service", Name: "monitor-service", IsPrimary: true},
		},
	}
	var logs []string
	ok := w.syncWorkspaceRepositories(t.Context(), nil, inst, proj, "matrix/req-1", "",
		func(kind, text string) { logs = append(logs, kind+":"+text) })
	if !ok {
		t.Fatalf("expected already initialized repo to be treated as ready, logs=%v", logs)
	}
	if len(logs) != 0 {
		t.Fatalf("expected no sync logs for initialized repo, got %v", logs)
	}
}

func TestSyncWorkspaceRepositoriesReportsFailureForMissingLocalRepo(t *testing.T) {
	w := New(Deps{Repo: store.NewMemStore(nil)})
	workDir := t.TempDir()
	inst := &sandbox.Instance{ID: "sbx-2", Driver: "local", WorkDir: workDir}
	proj := domain.Project{
		DefaultBranch: "main",
		Repositories: []domain.ProjectRepository{
			{RepoURL: "http://127.0.0.1:1/unreachable.git", MountPath: "monitor-service", Name: "monitor-service", IsPrimary: true},
		},
	}
	var logs []string
	ok := w.syncWorkspaceRepositories(t.Context(), nil, inst, proj, "matrix/req-1", "",
		func(kind, text string) { logs = append(logs, kind+":"+text) })
	if ok {
		t.Fatalf("expected unreachable repo sync to fail, logs=%v", logs)
	}
	if len(logs) == 0 || !strings.HasPrefix(logs[0], "err:") {
		t.Fatalf("expected explicit error log, got %v", logs)
	}
}

func TestInjectGitTokenIntoURL(t *testing.T) {
	got := injectGitTokenIntoURL("http://192.168.1.61:8088/group/repo.git", "glpat-abc")
	if !strings.Contains(got, "oauth2:glpat-abc@192.168.1.61:8088") {
		t.Fatalf("unexpected auth url: %q", got)
	}
	if plain := injectGitTokenIntoURL("http://192.168.1.61:8088/group/repo.git", ""); plain != "http://192.168.1.61:8088/group/repo.git" {
		t.Fatalf("empty token should keep url unchanged, got %q", plain)
	}
}
