package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"matrix/internal/agent"
	"matrix/internal/db"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
)

// ensureRequirementSandbox 优先探活并复用同一需求的已有沙箱（保留依赖缓存与 Git 状态）；不存在时才新建。
func (w *Worker) ensureRequirementSandbox(
	ctx context.Context,
	sbx sandbox.Provider,
	job domain.Job,
	projDet *domain.Project,
	resources []domain.ProjectResource,
	envMap map[string]string,
	req domain.Requirement,
	logFn func(kind, text string),
) (*sandbox.Instance, bool, error) {
	candidateID := req.ActiveSandboxID
	if candidateID == "" {
		w.mu.Lock()
		candidateID = w.activeSbx[job.RequirementID]
		w.mu.Unlock()
	}
	if candidateID != "" {
		if alive, err := sbx.Exists(ctx, candidateID); err == nil && alive {
			workDir := "/workspace"
			if sbx.Name() == "local" {
				// Local 沙箱的 WorkDir 由驱动内部维护，通过安全路径探测。
				workDir = ""
			}
			logFn("ok", fmt.Sprintf("♻ 已复用同需求隔离沙箱 %s（保留依赖缓存与工作区状态）", candidateID[:min(8, len(candidateID))]))
			return &sandbox.Instance{
				ID:      candidateID,
				Driver:  sbx.Name(),
				Status:  "running",
				WorkDir: workDir,
			}, true, nil
		}
	}

	sandboxID := db.NewUUIDv7()
	inst, err := sbx.Create(ctx, sandbox.CreateSpec{
		SandboxID:      sandboxID,
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		Repositories:   projDet.Repositories,
		Branch:         req.BranchName,
		RuntimeImage:   resolveSmartRuntimeImage(projDet),
		Resources:      resources,
		EnvVars:        envMap,
	})
	if err != nil {
		return nil, false, err
	}
	logFn("ok", fmt.Sprintf("已拉起 %s 隔离沙箱 %s（镜像：%s）", sbx.Name(), inst.ID[:min(8, len(inst.ID))], resolveSmartRuntimeImage(projDet)))
	return inst, false, nil
}

// resolveSmartRuntimeImage 根据项目技术栈与构建命令自动匹配预装对应工具链的沙箱镜像，
// 避免在裸容器里临时下载安装 JDK/Maven/Node/Python 拖慢 AI 执行速度。
func resolveSmartRuntimeImage(proj *domain.Project) string {
	if proj == nil {
		return "golang:1.27-bookworm"
	}
	explicit := strings.TrimSpace(proj.RuntimeImage)
	if explicit != "" && explicit != "golang:1.27-bookworm" {
		return explicit
	}
	joined := strings.ToLower(strings.Join(proj.TechStack, " ") + " " + proj.BuildCmd + " " + proj.TestCmd + " " + proj.InstallCmd + " " + proj.StartCmd)
	switch {
	case strings.Contains(joined, "java") || strings.Contains(joined, "spring") || strings.Contains(joined, "mvn") || strings.Contains(joined, "maven"):
		if strings.Contains(joined, "java 8") || strings.Contains(joined, "jdk8") || strings.Contains(joined, "jdk 8") {
			return "maven:3.9-eclipse-temurin-8"
		}
		return "maven:3.9-eclipse-temurin-17"
	case strings.Contains(joined, "python") || strings.Contains(joined, "pytest") || strings.Contains(joined, "pip") || strings.Contains(joined, "fastapi") || strings.Contains(joined, "django"):
		return "python:3.12-slim"
	case strings.Contains(joined, "node") || strings.Contains(joined, "npm") || strings.Contains(joined, "vite") || strings.Contains(joined, "react") || strings.Contains(joined, "vue") || strings.Contains(joined, "next") || strings.Contains(joined, "typescript"):
		return "node:22-bookworm-slim"
	case explicit != "":
		return explicit
	default:
		return "golang:1.27-bookworm"
	}
}

// syncDockerSandboxGit 在 Docker 沙箱容器内的指定子目录拉取或初始化 Git 仓库并检出需求分支（凭据用后即焚，不落盘 .git/config）。
func syncDockerSandboxGit(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID, mountPath, repoURL, defaultBranch, branchName, gitToken string,
	logFn func(kind, text string),
) bool {
	if strings.TrimSpace(repoURL) == "" {
		return false
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	if branchName == "" {
		branchName = defaultBranch
	}
	mp := domain.NormalizeMountPath(mountPath)
	if mp == "" {
		mp = domain.DeriveRepoMountPath(repoURL, "repo")
	}
	authURL := injectGitTokenIntoURL(repoURL, gitToken)
	cmd := fmt.Sprintf(
		`set -e
mkdir -p %q
cd %q
if [ -d .git ]; then
  git checkout %q 2>/dev/null || git checkout -b %q
else
  if git clone --branch %q --single-branch %q . 2>/dev/null || git clone %q . 2>/dev/null; then
    git remote set-url origin %q
    git checkout %q 2>/dev/null || git checkout -b %q
  else
    git init -b %q
    git remote add origin %q
    git checkout -b %q 2>/dev/null || true
  fi
fi
git config user.name "Matrix AI"
git config user.email "ai@matrix.dev"`,
		mp, mp,
		branchName, branchName,
		branchName, authURL, authURL,
		repoURL,
		branchName, branchName,
		defaultBranch, repoURL, branchName,
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 45 * time.Second}, nil)
	if err != nil || res.ExitCode != 0 {
		logFn("cmd", fmt.Sprintf("Docker 沙箱同步仓库 [%s] 提示（将在子目录继续）", mp))
		return false
	}
	logFn("ok", fmt.Sprintf("✓ 已在 Docker 沙箱子目录 %s/ 同步仓库并检出分支 %s", mp, branchName))
	return true
}

// commitAndPushDockerSandboxGit 在 Docker 沙箱指定仓库子目录内提交变更并推送至远程需求分支。
func commitAndPushDockerSandboxGit(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID, mountPath, repoURL, branchName, commitMsg, gitToken string,
	logFn func(kind, text string),
) string {
	mp := domain.NormalizeMountPath(mountPath)
	if mp == "" {
		mp = domain.DeriveRepoMountPath(repoURL, "repo")
	}
	authURL := injectGitTokenIntoURL(repoURL, gitToken)
	cmd := fmt.Sprintf(
		`set -e
cd %q
git add -A
if git diff --cached --quiet; then
  exit 0
fi
git commit -m %q >/dev/null
sha=$(git rev-parse --short HEAD 2>/dev/null || echo "")
push_err=""
if [ -n %q ]; then
  if ! push_out=$(git push %q HEAD:%q 2>&1); then
    push_err="$push_out"
  fi
fi
echo "SHA=$sha"
if [ -n "$push_err" ]; then
  echo "PUSH_ERR=$push_err"
fi`,
		mp, commitMsg, authURL, authURL, branchName,
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 30 * time.Second}, nil)
	if err != nil || res.ExitCode != 0 {
		logFn("err", fmt.Sprintf("仓库 [%s/] 代码提交失败，请检查沙箱 Git 状态", mp))
		return ""
	}
	var sha, pushErr string
	for line := range strings.SplitSeq(res.Stdout, "\n") {
		line = strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(line, "SHA="); ok {
			sha = strings.TrimSpace(after)
		} else if after, ok := strings.CutPrefix(line, "PUSH_ERR="); ok {
			pushErr = strings.TrimSpace(after)
		}
	}
	if pushErr != "" {
		if gitToken != "" {
			pushErr = strings.ReplaceAll(pushErr, gitToken, "***")
		}
		logFn("err", fmt.Sprintf("仓库 [%s/] 已本地提交 %s，但推送分支 %s 到远端 Git 失败（请检查访问令牌写权限）: %s", mp, sha, branchName, pushErr))
	} else if sha != "" {
		logFn("ok", fmt.Sprintf("✓ 已在 Docker 沙箱仓库 [%s/] 提交 %s 并推送至分支 %s", mp, sha, branchName))
	}
	return sha
}

// syncWorkspaceRepositories 将项目下的所有 Git 仓库依次拉取到沙箱的 <mount_path>/ 子目录中。
func (w *Worker) syncWorkspaceRepositories(
	ctx context.Context,
	sbx sandbox.Provider,
	inst *sandbox.Instance,
	proj domain.Project,
	branchName, gitToken string,
	logFn func(kind, text string),
) bool {
	if len(proj.Repositories) == 0 {
		return false
	}
	anyReady := false
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if inst.Driver == "local" && w.deps.Git != nil && inst.WorkDir != "" {
			destDir := filepath.Join(inst.WorkDir, filepath.FromSlash(mp))
			_ = os.MkdirAll(destDir, 0o755)
			cloneCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			_, isEmpty, cerr := w.deps.Git.CloneOrInit(
				cloneCtx,
				repo.RepoURL,
				proj.DefaultBranch,
				branchName,
				destDir,
				gitToken,
			)
			cancel()
			if cerr != nil {
				logFn("cmd", fmt.Sprintf("仓库 [%s/] 拉取提示（将在本地子目录继续）: %v", mp, cerr))
			} else {
				anyReady = true
				if isEmpty {
					logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 为空仓库，已初始化分支 %s", mp, branchName))
				} else {
					logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 已同步并检出分支 %s", mp, branchName))
				}
			}
		} else if inst.Driver == "docker" {
			if syncDockerSandboxGit(ctx, sbx, inst.ID, mp, repo.RepoURL, proj.DefaultBranch, branchName, gitToken, logFn) {
				anyReady = true
			}
		}
	}
	return anyReady
}

// commitAndPushWorkspaceRepositories 遍历项目下所有仓库，仅对有实际变更的仓库执行 commit 与 push。
func (w *Worker) commitAndPushWorkspaceRepositories(
	ctx context.Context,
	sbx sandbox.Provider,
	inst *sandbox.Instance,
	proj domain.Project,
	branchName, commitMsg, gitToken string,
	changes []domain.FileChange,
	logFn func(kind, text string),
) string {
	latestSHA := ""
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if !repoHasChanges(mp, changes) {
			continue
		}
		if inst.Driver == "local" && w.deps.Git != nil && inst.WorkDir != "" {
			destDir := filepath.Join(inst.WorkDir, filepath.FromSlash(mp))
			if sha, cerr := w.deps.Git.CommitAll(ctx, destDir, commitMsg); cerr == nil && sha != "" {
				latestSHA = sha
				pushCtx, pushCancel := context.WithTimeout(ctx, 15*time.Second)
				if perr := w.deps.Git.Push(pushCtx, destDir, branchName, gitToken); perr != nil {
					errMsg := perr.Error()
					if gitToken != "" {
						errMsg = strings.ReplaceAll(errMsg, gitToken, "***")
					}
					logFn("err", fmt.Sprintf("仓库 [%s/] 已本地提交 %s，但推送分支 %s 到远端 Git 失败（请检查访问令牌写权限）: %s", mp, sha, branchName, errMsg))
				} else {
					logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 已提交 %s 并推送至分支 %s", mp, sha, branchName))
				}
				pushCancel()
			}
		} else if inst.Driver == "docker" {
			if sha := commitAndPushDockerSandboxGit(ctx, sbx, inst.ID, mp, repo.RepoURL, branchName, commitMsg, gitToken, logFn); sha != "" {
				latestSHA = sha
			}
		}
	}
	return latestSHA
}

func repoHasChanges(mountPath string, changes []domain.FileChange) bool {
	if len(changes) == 0 {
		return false
	}
	prefix := strings.TrimSuffix(mountPath, "/") + "/"
	for _, fc := range changes {
		norm := strings.TrimPrefix(strings.ReplaceAll(fc.Path, "\\", "/"), "./")
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return false
}

func injectGitTokenIntoURL(repoURL, token string) string {
	token = strings.TrimSpace(token)
	if token == "" || !strings.HasPrefix(repoURL, "http") {
		return repoURL
	}
	u, err := url.Parse(repoURL)
	if err != nil {
		return repoURL
	}
	u.User = url.UserPassword("oauth2", token)
	return u.String()
}

// loadOrCreateAgentSession 加载同一业务域的历史会话检查点，或初始化全新会话。
func (w *Worker) loadOrCreateAgentSession(
	ctx context.Context,
	orgID, projectID, scopeType, scopeID, profile, sandboxID, jobID string,
) (domain.AgentSession, []llm.Message) {
	sess, err := w.deps.Repo.GetAgentSessionByScope(ctx, orgID, scopeType, scopeID)
	var resumeMsgs []llm.Message
	if err != nil {
		sess = domain.AgentSession{
			ID:             db.NewUUIDv7(),
			OrganizationID: orgID,
			ProjectID:      projectID,
			ScopeType:      scopeType,
			ScopeID:        scopeID,
			Profile:        profile,
			SandboxID:      sandboxID,
			JobID:          jobID,
			Status:         "running",
		}
	} else {
		if sandboxID != "" {
			sess.SandboxID = sandboxID
		}
		sess.JobID = jobID
		sess.Status = "running"
		sess.PendingInteraction = nil
		if len(sess.MessagesJSON) > 0 {
			_ = json.Unmarshal(sess.MessagesJSON, &resumeMsgs)
		}
	}
	saved, uerr := w.deps.Repo.UpsertAgentSession(ctx, sess)
	if uerr == nil {
		sess = saved
	}
	return sess, resumeMsgs
}

func buildInteractionFromSuspend(kind string, data map[string]any) (*domain.AgentInteraction, string) {
	inter := &domain.AgentInteraction{Kind: kind}
	planMD := ""
	if data != nil {
		if q, ok := data["question"].(string); ok {
			inter.Question = q
		}
		if ctxStr, ok := data["context"].(string); ok {
			inter.Context = ctxStr
		}
		if pt, ok := data["plan_title"].(string); ok {
			inter.PlanTitle = pt
		}
		if pm, ok := data["plan_markdown"].(string); ok {
			planMD = pm
		}
		if rawOpts, ok := data["options"].([]string); ok {
			inter.Options = rawOpts
		} else if rawAny, ok := data["options"].([]any); ok {
			for _, item := range rawAny {
				if s, ok := item.(string); ok {
					inter.Options = append(inter.Options, s)
				}
			}
		}
	}
	return inter, planMD
}

func eventToLogMeta(sessionID string, ev agent.Event) map[string]any {
	meta := make(map[string]any, len(ev.Meta)+4)
	maps.Copy(meta, ev.Meta)
	if sessionID != "" {
		meta["session_id"] = sessionID
	}
	if ev.AgentID != "" {
		meta["agent_id"] = ev.AgentID
	}
	if ev.ParentAgentID != "" {
		meta["parent_agent_id"] = ev.ParentAgentID
	}
	if ev.ToolName != "" {
		meta["tool_name"] = ev.ToolName
	}
	return meta
}

// buildWorkspaceTreeIndex 零成本扫描沙箱工作区精简目录树（最多 120 条关键源码路径，排除依赖与构建目录），
// 注入首轮上下文以省去模型前几轮盲目找文件耗时。
func buildWorkspaceTreeIndex(ctx context.Context, sbx sandbox.Provider, sbxID, workDir string) string {
	// 优先直接扫描本地沙箱目录（极快、零进程开销）。
	if workDir != "" && sbx.Name() == "local" {
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			var paths []string
			_ = filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				name := d.Name()
				if d.IsDir() {
					if name == ".git" || name == "node_modules" || name == "target" || name == "dist" || name == "build" || name == "vendor" || name == ".next" || name == "__pycache__" {
						return filepath.SkipDir
					}
					return nil
				}
				if len(paths) >= 120 {
					return filepath.SkipAll
				}
				if rel, rerr := filepath.Rel(workDir, p); rerr == nil {
					paths = append(paths, filepath.ToSlash(rel))
				}
				return nil
			})
			if len(paths) > 0 {
				return strings.Join(paths, "\n")
			}
		}
	}

	// Docker 等远端沙箱：单条极轻量 find 命令采集前 120 条路径。
	scanCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := sbx.Exec(scanCtx, sbxID, sandbox.ExecCmd{
		Command: `find . -maxdepth 4 \( -name .git -o -name node_modules -o -name target -o -name dist -o -name build -o -name vendor \) -prune -o -type f -print | head -n 120`,
	}, nil)
	if err != nil || res == nil || strings.TrimSpace(res.Stdout) == "" {
		return ""
	}
	return strings.TrimSpace(res.Stdout)
}
