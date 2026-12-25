package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
				// Local 沙箱的 WorkDir 由驱动内部维护，通过可选定位接口恢复真实目录，避免复用沙箱时找不到工作区。
				workDir = ""
				if loc, ok := sbx.(sandbox.WorkDirLocator); ok {
					if wd, found := loc.WorkDir(candidateID); found {
						workDir = wd
					}
				}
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

	// 若项目尚未记录有效技术栈/镜像（或仍为历史默认占位），在拉起容器前先轻量探测主仓库特征文件，避免用错运行镜像。
	if needsRuntimeProbe(projDet) && w.deps.Git != nil {
		if primary, ok := projDet.PrimaryRepository(); ok && strings.TrimSpace(primary.RepoURL) != "" {
			gitToken := w.resolveProjectGitToken(ctx, job.OrganizationID, job.ProjectID)
			branch := strings.TrimSpace(projDet.DefaultBranch)
			if branch == "" {
				branch = "main"
			}
			probeCtx, cancelProbe := context.WithTimeout(ctx, 20*time.Second)
			img, stack := probeRuntimeFromRepo(probeCtx, w.deps.Git, primary.RepoURL, branch, gitToken)
			cancelProbe()
			if img != "" {
				projDet.RuntimeImage = img
				if len(stack) > 0 {
					projDet.TechStack = stack
				}
				patch := map[string]any{"runtime_image": img}
				if len(stack) > 0 {
					patch["tech_stack"] = stack
				}
				_, _ = w.deps.Repo.UpdateProject(ctx, job.OrganizationID, job.ProjectID, patch)
				logFn("ok", fmt.Sprintf("✓ 自动识别仓库技术栈（%s），匹配运行镜像：%s", strings.Join(stack, ", "), img))
			}
		}
	}

	runtimeImg := resolveSmartRuntimeImage(projDet)
	sandboxID := db.NewUUIDv7()
	inst, err := sbx.Create(ctx, sandbox.CreateSpec{
		SandboxID:      sandboxID,
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		RequirementID:  job.RequirementID,
		Repositories:   projDet.Repositories,
		Branch:         req.BranchName,
		RuntimeImage:   runtimeImg,
		Resources:      resources,
		EnvVars:        envMap,
	})
	if err != nil {
		return nil, false, err
	}
	logFn("ok", fmt.Sprintf("已拉起 %s 隔离沙箱 %s（镜像：%s）", sbx.Name(), inst.ID[:min(8, len(inst.ID))], runtimeImg))
	return inst, false, nil
}

func needsRuntimeProbe(proj *domain.Project) bool {
	if proj == nil || len(proj.Repositories) == 0 {
		return false
	}
	img := strings.TrimSpace(proj.RuntimeImage)
	if len(proj.TechStack) > 0 {
		return img == ""
	}
	// 已知技术栈但镜像仍是通用占位，或尚未识别技术栈时，都需要探测仓库真实特征文件。
	return img == "" || img == "golang:1.27-bookworm" || img == "debian:bookworm-slim"
}

// probeRuntimeFromRepo 浅克隆目标仓库至临时目录并按根/一级子目录特征文件识别真实技术栈与运行镜像。
func probeRuntimeFromRepo(ctx context.Context, gitClient interface {
	Clone(ctx context.Context, repoURL, branch, destDir, token string) error
}, repoURL, branch, token string) (string, []string) {
	tmpDir, err := os.MkdirTemp("", "matrix-runtime-probe-*")
	if err != nil {
		return "", nil
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
	cloneDir := filepath.Join(tmpDir, "repo")
	if err := gitClient.Clone(ctx, repoURL, branch, cloneDir, token); err != nil {
		// 指定分支可能不存在或项目默认分支配置不一致，去掉分支限制再试一次，避免误判为裸镜像。
		_ = os.RemoveAll(cloneDir)
		_ = os.MkdirAll(cloneDir, 0o755)
		if err := gitClient.Clone(ctx, repoURL, "", cloneDir, token); err != nil {
			return "", nil
		}
	}
	return detectRuntimeFromDir(cloneDir)
}

// detectRuntimeFromDir 扫描仓库根目录与一级子目录的工程特征文件，推断最匹配的沙箱基础镜像与技术栈。
func detectRuntimeFromDir(dir string) (string, []string) {
	findFile := func(name string) string {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return ""
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			sub := filepath.Join(dir, e.Name(), name)
			if info, err := os.Stat(sub); err == nil && !info.IsDir() {
				return sub
			}
		}
		return ""
	}

	if pomPath := findFile("pom.xml"); pomPath != "" {
		raw, _ := os.ReadFile(pomPath)
		ver := detectJavaVersionFromPom(string(raw))
		switch ver {
		case "8":
			return "maven:3.9-eclipse-temurin-8", []string{"Java 8", "Maven"}
		case "11":
			return "maven:3.9-eclipse-temurin-11", []string{"Java 11", "Maven"}
		case "21":
			return "maven:3.9-eclipse-temurin-21", []string{"Java 21", "Maven"}
		default:
			return "maven:3.9-eclipse-temurin-17", []string{"Java 17", "Maven"}
		}
	}
	if findFile("build.gradle") != "" || findFile("build.gradle.kts") != "" {
		return "gradle:8-jdk17", []string{"Java", "Gradle"}
	}
	if findFile("go.mod") != "" {
		return "golang:1.27-bookworm", []string{"Go"}
	}
	if findFile("package.json") != "" {
		return "node:22-bookworm-slim", []string{"Node.js"}
	}
	if findFile("pyproject.toml") != "" || findFile("requirements.txt") != "" {
		return "python:3.12-slim", []string{"Python"}
	}
	if findFile("Cargo.toml") != "" {
		return "rust:1.85-bookworm", []string{"Rust"}
	}
	return "", nil
}

func detectJavaVersionFromPom(pom string) string {
	lower := strings.ToLower(pom)
	for _, tag := range []string{"<java.version>", "<maven.compiler.source>", "<maven.compiler.target>", "<maven.compiler.release>", "<release>"} {
		_, rest, ok := strings.Cut(lower, tag)
		if !ok {
			continue
		}
		val, _, found := strings.Cut(rest, "<")
		if !found {
			continue
		}
		val = strings.TrimSpace(val)
		switch {
		case val == "1.8" || val == "8":
			return "8"
		case val == "11":
			return "11"
		case val == "21":
			return "21"
		case val == "17":
			return "17"
		}
	}
	return "17"
}

// hasTechToken 按词边界（仅字母与数字构成词元）检测技术栈/命令文本中是否包含目标词，
// 避免类似 "javascript" 误命中 "java" 或 "mongo" 误命中 "go" 的子串误判。
func hasTechToken(text string, targets ...string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	for _, tok := range tokens {
		if slices.Contains(targets, tok) {
			return true
		}
	}
	return false
}

// resolveSmartRuntimeImage 根据项目技术栈与构建命令自动匹配预装对应工具链的沙箱镜像，
// 避免在裸容器里临时下载安装 JDK/Maven/Node/Python 拖慢 AI 执行速度。
func resolveSmartRuntimeImage(proj *domain.Project) string {
	if proj == nil {
		return "debian:bookworm-slim"
	}
	explicit := strings.TrimSpace(proj.RuntimeImage)
	if explicit != "" && explicit != "golang:1.27-bookworm" {
		return explicit
	}
	joined := strings.ToLower(strings.Join(proj.TechStack, " ") + " " + proj.BuildCmd + " " + proj.TestCmd + " " + proj.InstallCmd)
	switch {
	case hasTechToken(joined, "gradle", "gradlew"):
		return "gradle:8-jdk17"
	case hasTechToken(joined, "java", "jdk", "jdk8", "jdk11", "jdk17", "jdk21", "spring", "springboot", "mvn", "maven"):
		if strings.Contains(joined, "java 8") || hasTechToken(joined, "jdk8") || strings.Contains(joined, "jdk 8") || strings.Contains(joined, "1.8") {
			return "maven:3.9-eclipse-temurin-8"
		}
		if strings.Contains(joined, "java 11") || hasTechToken(joined, "jdk11") || strings.Contains(joined, "jdk 11") {
			return "maven:3.9-eclipse-temurin-11"
		}
		if strings.Contains(joined, "java 21") || hasTechToken(joined, "jdk21") || strings.Contains(joined, "jdk 21") {
			return "maven:3.9-eclipse-temurin-21"
		}
		return "maven:3.9-eclipse-temurin-17"
	case hasTechToken(joined, "go", "golang"):
		return "golang:1.27-bookworm"
	case hasTechToken(joined, "python", "python3", "pytest", "pip", "pip3", "fastapi", "django", "flask"):
		return "python:3.12-slim"
	case hasTechToken(joined, "node", "nodejs", "npm", "pnpm", "yarn", "vite", "react", "vue", "next", "nextjs", "typescript", "javascript"):
		return "node:22-bookworm-slim"
	case hasTechToken(joined, "rust", "cargo"):
		return "rust:1.85-bookworm"
	case explicit != "":
		return explicit
	default:
		return "debian:bookworm-slim"
	}
}

// shellQuote 使用 POSIX 单引号转义，避免仓库地址、分支名或令牌中的特殊字符被 Shell 解释。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// ensureDockerSandboxGit 确保 Docker 沙箱内可用 git：精简基础镜像（debian-slim / maven / node-slim 等）
// 通常未预装 git，此前会导致仓库同步静默失败、AI 只能看到空工作区；这里按镜像包管理器自动补齐。
func ensureDockerSandboxGit(ctx context.Context, sbx sandbox.Provider, sandboxID string, logFn func(kind, text string)) bool {
	checkCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	check, err := sbx.Exec(checkCtx, sandboxID, sandbox.ExecCmd{
		Command: "command -v git >/dev/null 2>&1 && echo GIT_OK",
		Timeout: 10 * time.Second,
	}, nil)
	cancel()
	if err == nil && check != nil && check.ExitCode == 0 && strings.Contains(check.Stdout, "GIT_OK") {
		return true
	}
	const installScript = `set -e
if command -v apt-get >/dev/null 2>&1; then
  DEBIAN_FRONTEND=noninteractive apt-get update -qq >/dev/null 2>&1
  DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends git ca-certificates >/dev/null 2>&1
elif command -v apk >/dev/null 2>&1; then
  apk add --no-cache git ca-certificates >/dev/null 2>&1
elif command -v microdnf >/dev/null 2>&1; then
  microdnf install -y git ca-certificates >/dev/null 2>&1
elif command -v dnf >/dev/null 2>&1; then
  dnf install -y git ca-certificates >/dev/null 2>&1
elif command -v yum >/dev/null 2>&1; then
  yum install -y git ca-certificates >/dev/null 2>&1
else
  echo "no supported package manager" >&2
  exit 1
fi
command -v git >/dev/null 2>&1`
	installCtx, installCancel := context.WithTimeout(ctx, 180*time.Second)
	defer installCancel()
	install, ierr := sbx.Exec(installCtx, sandboxID, sandbox.ExecCmd{Command: installScript, Timeout: 180 * time.Second}, nil)
	if ierr != nil || install == nil || install.ExitCode != 0 {
		return false
	}
	logFn("cmd", "沙箱镜像未预装 git，已自动安装 git 用于同步项目仓库")
	return true
}

// isLocalManagedRepoPath 判断仓库地址是否为控制面本机托管仓库路径（非 http/https/ssh/git@ 远程地址）。
func isLocalManagedRepoPath(repoURL string) bool {
	u := strings.TrimSpace(repoURL)
	if u == "" || strings.Contains(u, "://") || strings.HasPrefix(u, "git@") {
		return false
	}
	info, err := os.Stat(u)
	return err == nil && info.IsDir()
}

// syncLocalManagedRepoToDocker 将控制面本地托管仓库通过单文件 git bundle 安全传入 Docker 沙箱，
// 避免向沙箱容器挂载控制面数据卷导致跨租户暴露，同时兼容 Docker Named Volume 与远程 Docker Daemon。
func syncLocalManagedRepoToDocker(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID, mp, repoPath, defaultBranch, branchName string,
	logFn func(kind, text string),
) bool {
	// 若沙箱内该目录已有完整 .git，直接复用不再重复传输。
	chk, cerr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("if [ -d %s/.git ]; then echo SYNC_READY; fi", shellQuote(mp)),
		Timeout: 10 * time.Second,
	}, nil)
	if cerr == nil && chk != nil && strings.Contains(chk.Stdout, "SYNC_READY") {
		return true
	}

	// 检查托管仓库是否已有提交（空仓库直接初始化分支）。
	cntOut, cntErr := exec.CommandContext(ctx, "git", "-C", repoPath, "rev-list", "--all", "--count").CombinedOutput()
	hasCommits := cntErr == nil && strings.TrimSpace(string(cntOut)) != "" && strings.TrimSpace(string(cntOut)) != "0"
	if !hasCommits {
		initCmd := fmt.Sprintf(`set -e
mkdir -p %s
cd %s
find . -mindepth 1 -maxdepth 1 -exec rm -rf -- {} + 2>/dev/null || true
git init -b %s >/dev/null 2>&1 || git init >/dev/null 2>&1
git checkout -b %s >/dev/null 2>&1 || true
git config user.name "AI Agent"
git config user.email "ai-agent@platform.local"`,
			shellQuote(mp), shellQuote(mp), shellQuote(defaultBranch), shellQuote(branchName))
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: initCmd, Timeout: 30 * time.Second}, nil)
		if err != nil || res == nil || res.ExitCode != 0 {
			logFn("err", fmt.Sprintf("Docker 沙箱初始化空托管仓库 [%s/] 失败", mp))
			return false
		}
		logFn("ok", fmt.Sprintf("✓ 托管仓库 [%s/] 为空仓库，已在 Docker 沙箱初始化分支 %s", mp, branchName))
		return true
	}

	tmpDir, err := os.MkdirTemp("", "mx-bundle-sync-*")
	if err != nil {
		logFn("err", fmt.Sprintf("创建托管仓库同步临时目录失败: %v", err))
		return false
	}
	defer os.RemoveAll(tmpDir)
	bundleHostPath := filepath.Join(tmpDir, "repo.bundle")
	if out, berr := exec.CommandContext(ctx, "git", "-C", repoPath, "bundle", "create", bundleHostPath, "--all").CombinedOutput(); berr != nil {
		logFn("err", fmt.Sprintf("打包托管仓库 [%s/] 失败: %s", mp, strings.TrimSpace(string(out))))
		return false
	}
	bundleBytes, rerr := os.ReadFile(bundleHostPath)
	if rerr != nil {
		logFn("err", fmt.Sprintf("读取托管仓库同步包失败: %v", rerr))
		return false
	}
	const bundleRel = ".mx-sync.bundle"
	if werr := sbx.WriteFile(ctx, sandboxID, bundleRel, bundleBytes); werr != nil {
		logFn("err", fmt.Sprintf("向 Docker 沙箱传输托管仓库 [%s/] 失败: %v", mp, werr))
		return false
	}

	cloneCmd := fmt.Sprintf(`set -e
mkdir -p %s
cd %s
find . -mindepth 1 -maxdepth 1 -exec rm -rf -- {} + 2>/dev/null || true
if ! git clone --branch %s /workspace/%s . >/dev/null 2>&1; then
  find . -mindepth 1 -maxdepth 1 -exec rm -rf -- {} + 2>/dev/null || true
  git clone /workspace/%s . >/dev/null 2>&1
  git checkout %s >/dev/null 2>&1 || git checkout -b %s >/dev/null 2>&1
fi
rm -f /workspace/%s
git config user.name "AI Agent"
git config user.email "ai-agent@platform.local"`,
		shellQuote(mp), shellQuote(mp),
		shellQuote(branchName), bundleRel,
		bundleRel,
		shellQuote(branchName), shellQuote(branchName),
		bundleRel,
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cloneCmd, Timeout: 60 * time.Second}, nil)
	if err != nil || res == nil || res.ExitCode != 0 {
		detail := ""
		if err != nil {
			detail = err.Error()
		} else if res != nil {
			detail = strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
		}
		_, _ = sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: "rm -f /workspace/" + bundleRel, Timeout: 5 * time.Second}, nil)
		logFn("err", fmt.Sprintf("Docker 沙箱解包托管仓库 [%s/] 失败: %s", mp, detail))
		return false
	}
	logFn("ok", fmt.Sprintf("✓ 已通过隔离镜像包将托管仓库 [%s/] 同步至 Docker 沙箱并检出分支 %s", mp, branchName))
	return true
}

// commitAndPushLocalManagedRepoFromDocker 在 Docker 沙箱提交变更后通过 git bundle 安全回推至控制面托管仓库分支。
func commitAndPushLocalManagedRepoFromDocker(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID, mp, repoPath, branchName, commitMsg string,
	logFn func(kind, text string),
) string {
	const pushBundleRel = ".mx-push.bundle"
	// AI 编码代理可能已在沙箱内自行提交（工作区干净但 HEAD 领先于平台托管分支），
	// 因此不能仅以 git diff --cached 是否为空决定是否回推：无论是否有待提交变更，
	// 都以沙箱当前 HEAD 打包同步，由控制面比对分支 HEAD 后决定是否落库。
	cmd := fmt.Sprintf(`set -e
cd %s
git add -A
if ! git diff --cached --quiet; then
  git commit -m %s >/dev/null
fi
sha=$(git rev-parse --short HEAD 2>/dev/null || echo "")
if [ -z "$sha" ]; then
  echo "SHA="
  exit 0
fi
rm -f /workspace/%s
git bundle create /workspace/%s HEAD >/dev/null
echo "SHA=$sha"`,
		shellQuote(mp), shellQuote(commitMsg), pushBundleRel, pushBundleRel,
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 45 * time.Second}, nil)
	if err != nil || res == nil || res.ExitCode != 0 {
		logFn("err", fmt.Sprintf("托管仓库 [%s/] 代码提交失败，请检查沙箱 Git 状态", mp))
		return ""
	}
	var sha string
	for line := range strings.SplitSeq(res.Stdout, "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "SHA="); ok {
			sha = strings.TrimSpace(after)
		}
	}
	if sha == "" {
		return ""
	}
	bundleBytes, rerr := sbx.ReadFile(ctx, sandboxID, pushBundleRel)
	_, _ = sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: "rm -f /workspace/" + pushBundleRel, Timeout: 5 * time.Second}, nil)
	if rerr != nil || len(bundleBytes) == 0 {
		logFn("err", fmt.Sprintf("托管仓库 [%s/] 已提交 %s，但从沙箱读取回推包失败: %v", mp, sha, rerr))
		return sha
	}
	tmpDir, terr := os.MkdirTemp("", "mx-bundle-push-*")
	if terr != nil {
		logFn("err", fmt.Sprintf("创建托管仓库回推临时目录失败: %v", terr))
		return sha
	}
	defer os.RemoveAll(tmpDir)
	bundleHostPath := filepath.Join(tmpDir, "push.bundle")
	if werr := os.WriteFile(bundleHostPath, bundleBytes, 0o600); werr != nil {
		logFn("err", fmt.Sprintf("写入托管仓库回推包失败: %v", werr))
		return sha
	}
	headsOut, herr := exec.CommandContext(ctx, "git", "bundle", "list-heads", bundleHostPath).Output()
	if herr != nil {
		logFn("err", fmt.Sprintf("托管仓库 [%s/] 回推包无法解析: %v", mp, herr))
		return sha
	}
	fields := strings.Fields(string(headsOut))
	if len(fields) == 0 {
		logFn("err", fmt.Sprintf("托管仓库 [%s/] 回推包缺少 HEAD 引用", mp))
		return sha
	}
	bundleHead := fields[0]
	currentOut, cerr := exec.CommandContext(ctx, "git", "-C", repoPath, "rev-parse", "--verify", "refs/heads/"+branchName).Output()
	if cerr == nil && strings.TrimSpace(string(currentOut)) == bundleHead {
		return sha
	}
	refSpec := fmt.Sprintf("+HEAD:refs/heads/%s", branchName)
	if out, ferr := exec.CommandContext(ctx, "git", "-C", repoPath, "fetch", bundleHostPath, refSpec).CombinedOutput(); ferr != nil {
		logFn("err", fmt.Sprintf("托管仓库 [%s/] 已提交 %s，但同步到平台托管分支 %s 失败: %s", mp, sha, branchName, strings.TrimSpace(string(out))))
		return sha
	}
	logFn("ok", fmt.Sprintf("✓ 沙箱仓库 [%s/] 提交 %s 已安全同步至平台托管分支 %s", mp, sha, branchName))
	return sha
}

// syncDockerSandboxGit 在 Docker 沙箱容器内的指定子目录拉取仓库并检出需求分支（凭据仅用于命令执行，不写入 .git/config）。
// 与旧实现不同：远程非空仓库克隆失败时直接返回明确错误，不再静默 git init 伪装成功；
// 若目标目录已是完整仓库则跳过，支持复用沙箱时自动补齐之前同步失败的仓库。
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
	if !ensureDockerSandboxGit(ctx, sbx, sandboxID, logFn) {
		logFn("err", fmt.Sprintf("Docker 沙箱缺少 git 且自动安装失败，无法同步仓库 [%s/]", mp))
		return false
	}
	if isLocalManagedRepoPath(repoURL) {
		return syncLocalManagedRepoToDocker(ctx, sbx, sandboxID, mp, strings.TrimSpace(repoURL), defaultBranch, branchName, logFn)
	}
	authURL := injectGitTokenIntoURL(repoURL, gitToken)
	cmd := fmt.Sprintf(`set -u
mkdir -p %s || exit 1
cd %s || exit 1
if [ -d .git ]; then
  echo "SYNC_READY"
  exit 0
fi
find . -mindepth 1 -maxdepth 1 -exec rm -rf -- {} + 2>/dev/null || true
if ! ls_out=$(git ls-remote --heads %s 2>&1); then
  echo "SYNC_ERR=$ls_out" >&2
  exit 2
fi
heads=$(printf '%%s\n' "$ls_out" | grep -c . || true)
if [ "$heads" = "0" ]; then
  git init -b %s >/dev/null 2>&1 || git init >/dev/null 2>&1 || { echo "SYNC_ERR=初始化空仓库失败" >&2; exit 4; }
  git checkout -b %s >/dev/null 2>&1 || true
  git remote add origin %s 2>/dev/null || git remote set-url origin %s
  echo "SYNC_OK_EMPTY"
else
  if ! clone_err=$(git clone --branch %s --single-branch %s . 2>&1); then
    find . -mindepth 1 -maxdepth 1 -exec rm -rf -- {} + 2>/dev/null || true
    if ! clone_err=$(git clone %s . 2>&1); then
      echo "SYNC_ERR=$clone_err" >&2
      exit 3
    fi
    git checkout %s >/dev/null 2>&1 || git checkout -b %s >/dev/null 2>&1 || true
  fi
  git remote set-url origin %s >/dev/null 2>&1 || true
  echo "SYNC_OK"
fi
git config user.name "AI Agent"
git config user.email "ai-agent@platform.local"
exit 0`,
		shellQuote(mp), shellQuote(mp),
		shellQuote(authURL),
		shellQuote(defaultBranch),
		shellQuote(branchName), shellQuote(repoURL), shellQuote(repoURL),
		shellQuote(branchName), shellQuote(authURL),
		shellQuote(authURL),
		shellQuote(branchName), shellQuote(branchName),
		shellQuote(repoURL),
	)
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 75 * time.Second}, nil)
	if err != nil || res == nil || res.ExitCode != 0 {
		detail := ""
		switch {
		case err != nil:
			detail = err.Error()
		case res != nil:
			detail = strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
		}
		detail = strings.TrimPrefix(detail, "SYNC_ERR=")
		detail = strings.TrimSpace(maskGitToken(detail, gitToken))
		if detail == "" {
			detail = "未知错误"
		}
		logFn("err", fmt.Sprintf("Docker 沙箱同步仓库 [%s/] 失败: %s", mp, detail))
		return false
	}
	if strings.Contains(res.Stdout, "SYNC_READY") {
		return true
	}
	if strings.Contains(res.Stdout, "SYNC_OK_EMPTY") {
		logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 为空仓库，已在 Docker 沙箱初始化分支 %s", mp, branchName))
		return true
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
	if isLocalManagedRepoPath(repoURL) {
		return commitAndPushLocalManagedRepoFromDocker(ctx, sbx, sandboxID, mp, strings.TrimSpace(repoURL), branchName, commitMsg, logFn)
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

// syncWorkspaceRepositories 将项目下的所有 Git 仓库同步到沙箱的 <mount_path>/ 子目录中。
// 对已初始化的仓库（存在 .git）直接跳过，既支持新建沙箱首次拉取，也支持复用沙箱时自动补齐缺失仓库；
// 返回 true 表示全部已配置仓库均处于可用状态（任一仓库同步失败即返回 false，由调用方中止本轮编码并给出明确提示）。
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
	allReady := true
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if inst.Driver == "local" && w.deps.Git != nil && inst.WorkDir != "" {
			destDir := filepath.Join(inst.WorkDir, filepath.FromSlash(mp))
			if isGitRepoDir(destDir) {
				continue
			}
			_ = os.MkdirAll(destDir, 0o755)
			cloneCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
				allReady = false
				logFn("err", fmt.Sprintf("仓库 [%s/] 拉取失败: %v", mp, maskGitToken(cerr.Error(), gitToken)))
			} else if isEmpty {
				logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 为空仓库，已初始化分支 %s", mp, branchName))
			} else {
				logFn("ok", fmt.Sprintf("✓ 仓库 [%s/] 已同步并检出分支 %s", mp, branchName))
			}
		} else if inst.Driver == "docker" {
			if !syncDockerSandboxGit(ctx, sbx, inst.ID, mp, repo.RepoURL, proj.DefaultBranch, branchName, gitToken, logFn) {
				allReady = false
			}
		} else {
			allReady = false
			logFn("err", fmt.Sprintf("当前沙箱驱动 [%s] 不支持自动同步仓库 [%s/]", inst.Driver, mp))
		}
	}
	return allReady
}

func isGitRepoDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && info.IsDir()
}

// maskGitToken 将日志中的明文令牌（含 URL 编码形式）替换为掩码，避免凭据泄露到任务日志。
func maskGitToken(text, token string) string {
	token = strings.TrimSpace(token)
	if token == "" || text == "" {
		return text
	}
	out := strings.ReplaceAll(text, token, "***")
	if escaped := url.QueryEscape(token); escaped != token {
		out = strings.ReplaceAll(out, escaped, "***")
	}
	if escaped := url.PathEscape(token); escaped != token {
		out = strings.ReplaceAll(out, escaped, "***")
	}
	return out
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
