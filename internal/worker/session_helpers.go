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

	"pine/internal/agent"
	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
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
			if logFn != nil {
				logFn("info", "正在轻量探测主仓库技术栈以匹配沙箱运行镜像...")
			}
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
				if logFn != nil {
					logFn("ok", fmt.Sprintf("✓ 自动识别仓库技术栈（%s），匹配运行镜像：%s", strings.Join(stack, ", "), img))
				}
			}
		}
	}

	// 租户活跃沙箱配额校验：若平台管理员为该组织配置了最大活跃沙箱数，超限时拒绝创建新容器。
	if w.deps.Repo != nil {
		if quotas, qerr := w.deps.Repo.GetOrgQuotas(ctx, job.OrganizationID); qerr == nil && quotas.MaxActiveSandboxes > 0 {
			leaseCount, _ := w.deps.Repo.CountOrgActiveSandboxLeases(ctx, job.OrganizationID)
			w.mu.Lock()
			memCount := 0
			for _, owner := range w.sbxOrg {
				if owner == job.OrganizationID {
					memCount++
				}
			}
			w.mu.Unlock()
			if max(leaseCount, memCount) >= quotas.MaxActiveSandboxes {
				return nil, false, fmt.Errorf("当前组织活跃沙箱数已达配额上限（%d 个），请等待已有沙箱释放或联系平台管理员扩容", quotas.MaxActiveSandboxes)
			}
		}
	}

	runtimeImg := resolveSmartRuntimeImage(projDet)
	if logFn != nil {
		logFn("info", fmt.Sprintf("正在准备 %s 隔离沙箱（目标镜像：%s）...", sbx.Name(), runtimeImg))
	}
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
		OnProgress:     logFn,
	})
	if err != nil {
		return nil, false, err
	}
	if logFn != nil {
		logFn("ok", fmt.Sprintf("已拉起 %s 隔离沙箱 %s（镜像：%s）", sbx.Name(), inst.ID[:min(8, len(inst.ID))], runtimeImg))
	}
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
	tmpDir, err := os.MkdirTemp("", "pine-runtime-probe-*")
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
			return "pine-sbx/maven:8", []string{"Java 8", "Maven"}
		case "11":
			return "pine-sbx/maven:11", []string{"Java 11", "Maven"}
		case "21":
			return "pine-sbx/maven:21", []string{"Java 21", "Maven"}
		default:
			return "pine-sbx/maven:17", []string{"Java 17", "Maven"}
		}
	}
	if findFile("build.gradle") != "" || findFile("build.gradle.kts") != "" {
		return "pine-sbx/gradle:8", []string{"Java", "Gradle"}
	}
	if findFile("go.mod") != "" {
		return "pine-sbx/go:1.27", []string{"Go"}
	}
	if findFile("package.json") != "" {
		return "pine-sbx/node:22", []string{"Node.js"}
	}
	if findFile("pyproject.toml") != "" || findFile("requirements.txt") != "" {
		return "pine-sbx/python:3.12", []string{"Python"}
	}
	if findFile("Cargo.toml") != "" {
		return "pine-sbx/rust:1.85", []string{"Rust"}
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
		switch val {
		case "1.8", "8":
			return "8"
		case "11":
			return "11"
		case "21":
			return "21"
		case "17":
			return "17"
		}
	}
	return "17"
}

// hasTechToken 按词边界（仅字母与数字构成词元）检测技术栈/命令文本中是否包含目标词，
// 避免类似 "javascript" 误命中 "java" 或 "mongo" 误命中 "go" 的子串误判。
func hasTechToken(text string, targets ...string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	for _, tok := range tokens {
		if slices.Contains(targets, tok) {
			return true
		}
	}
	return false
}

// resolveSmartRuntimeImage 根据项目技术栈与构建命令自动匹配预装通用编程 CLI 与对应工具链的派生沙箱镜像，
// 避免在裸容器里临时下载安装 git/curl/rg/jq/JDK/Node/Python 拖慢 AI 执行速度；同时保留用户自定义非默认镜像。
func resolveSmartRuntimeImage(proj *domain.Project) string {
	if proj == nil {
		return "pine-sbx/base"
	}
	explicit := strings.TrimSpace(proj.RuntimeImage)
	// 将历史自动探测写入的官方基础镜像统一映射到预装 rg/fd/git/jq 的派生沙箱镜像，自定义镜像保持原样。
	switch explicit {
	case "node:22-bookworm-slim", "node:22-bookworm", "node:22-alpine":
		return "pine-sbx/node:22"
	case "python:3.12-slim", "python:3.12-bookworm":
		return "pine-sbx/python:3.12"
	case "golang:1.27-alpine":
		return "pine-sbx/go:1.27"
	case "maven:3.9-eclipse-temurin-8":
		return "pine-sbx/maven:8"
	case "maven:3.9-eclipse-temurin-11":
		return "pine-sbx/maven:11"
	case "maven:3.9-eclipse-temurin-17":
		return "pine-sbx/maven:17"
	case "maven:3.9-eclipse-temurin-21":
		return "pine-sbx/maven:21"
	case "gradle:8-jdk17":
		return "pine-sbx/gradle:8"
	case "rust:1.85-bookworm":
		return "pine-sbx/rust:1.85"
	case "debian:bookworm-slim":
		return "pine-sbx/base"
	}
	if explicit != "" && explicit != "golang:1.27-bookworm" {
		return explicit
	}
	joined := strings.ToLower(strings.Join(proj.TechStack, " ") + " " + proj.BuildCmd + " " + proj.TestCmd + " " + proj.InstallCmd)
	switch {
	case hasTechToken(joined, "gradle", "gradlew"):
		return "pine-sbx/gradle:8"
	case hasTechToken(joined, "java", "jdk", "jdk8", "jdk11", "jdk17", "jdk21", "spring", "springboot", "mvn", "maven"):
		if strings.Contains(joined, "java 8") || hasTechToken(joined, "jdk8") || strings.Contains(joined, "jdk 8") || strings.Contains(joined, "1.8") {
			return "pine-sbx/maven:8"
		}
		if strings.Contains(joined, "java 11") || hasTechToken(joined, "jdk11") || strings.Contains(joined, "jdk 11") {
			return "pine-sbx/maven:11"
		}
		if strings.Contains(joined, "java 21") || hasTechToken(joined, "jdk21") || strings.Contains(joined, "jdk 21") {
			return "pine-sbx/maven:21"
		}
		return "pine-sbx/maven:17"
	case hasTechToken(joined, "go", "golang"):
		return "pine-sbx/go:1.27"
	case hasTechToken(joined, "python", "python3", "pytest", "pip", "pip3", "fastapi", "django", "flask"):
		return "pine-sbx/python:3.12"
	case hasTechToken(joined, "node", "nodejs", "npm", "pnpm", "yarn", "vite", "react", "vue", "next", "nextjs", "typescript", "javascript"):
		return "pine-sbx/node:22"
	case hasTechToken(joined, "rust", "cargo"):
		return "pine-sbx/rust:1.85"
	case explicit != "":
		return explicit
	default:
		return "pine-sbx/base"
	}
}

// shellQuote 使用 POSIX 单引号转义，避免仓库地址、分支名或令牌中的特殊字符被 Shell 解释。
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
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
git config user.email "ai-agent@pine.local"`,
			shellQuote(mp), shellQuote(mp), shellQuote(defaultBranch), shellQuote(branchName))
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: initCmd, Timeout: 30 * time.Second}, nil)
		if err != nil || res == nil || res.ExitCode != 0 {
			logFn("err", fmt.Sprintf("Docker 沙箱初始化空托管仓库 [%s/] 失败", mp))
			return false
		}
		logFn("ok", fmt.Sprintf("✓ 托管仓库 [%s/] 为空仓库，已在 Docker 沙箱初始化分支 %s", mp, branchName))
		return true
	}

	tmpDir, err := os.MkdirTemp("", "pine-bundle-sync-*")
	if err != nil {
		logFn("err", fmt.Sprintf("创建托管仓库同步临时目录失败: %v", err))
		return false
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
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
	const bundleRel = ".pine-sync.bundle"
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
git config user.email "ai-agent@pine.local"`,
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
	const pushBundleRel = ".pine-push.bundle"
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
	tmpDir, terr := os.MkdirTemp("", "pine-bundle-push-*")
	if terr != nil {
		logFn("err", fmt.Sprintf("创建托管仓库回推临时目录失败: %v", terr))
		return sha
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()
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
git config user.email "ai-agent@pine.local"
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
// captureRepoBaseSHAs 在编码执行前记录沙箱内各挂载仓库当前的 HEAD SHA，
// 以便开发结束后基于真实 Git 差异精确统计本次改动文件与增删行数。
func captureRepoBaseSHAs(ctx context.Context, sbx sandbox.Provider, sandboxID string, repos []domain.ProjectRepository) map[string]string {
	out := make(map[string]string, len(repos))
	if sbx == nil || strings.TrimSpace(sandboxID) == "" || len(repos) == 0 {
		return out
	}
	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		res, err := sbx.Exec(cctx, sandboxID, sandbox.ExecCmd{
			Command: "git rev-parse HEAD",
			WorkDir: mp,
			Timeout: 10 * time.Second,
		}, nil)
		cancel()
		if err == nil && res != nil && res.ExitCode == 0 {
			if sha := strings.TrimSpace(res.Stdout); len(sha) >= 7 {
				out[mp] = sha
			}
		}
	}
	return out
}

// collectRealGitFileChanges 从沙箱内各仓库的真实 Git 差异（baseSHA..HEAD）重建最终文件变更与净增删行数，
// 彻底解决多次 edit_file 覆盖统计、run_command 修改漏记以及已删除临时文件残留进 file_changes 的问题。
func collectRealGitFileChanges(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID string,
	repos []domain.ProjectRepository,
	baseSHAs map[string]string,
) ([]domain.FileChange, int, int, bool) {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" || len(repos) == 0 || len(baseSHAs) == 0 {
		return nil, 0, 0, false
	}
	var all []domain.FileChange
	totalAdds, totalDels := 0, 0
	inspected := false

	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		baseSHA := strings.TrimSpace(baseSHAs[mp])
		if baseSHA == "" {
			continue
		}
		hctx, hcancel := context.WithTimeout(ctx, 10*time.Second)
		hres, herr := sbx.Exec(hctx, sandboxID, sandbox.ExecCmd{
			Command: "git rev-parse HEAD",
			WorkDir: mp,
			Timeout: 10 * time.Second,
		}, nil)
		hcancel()
		if herr != nil || hres == nil || hres.ExitCode != 0 {
			continue
		}
		inspected = true
		curSHA := strings.TrimSpace(hres.Stdout)
		if curSHA == "" || curSHA == baseSHA {
			continue
		}

		diffRange := baseSHA + "..HEAD"
		sctx, scancel := context.WithTimeout(ctx, 15*time.Second)
		sres, serr := sbx.Exec(sctx, sandboxID, sandbox.ExecCmd{
			Command: "git diff --name-status " + diffRange,
			WorkDir: mp,
			Timeout: 15 * time.Second,
		}, nil)
		scancel()
		if serr != nil || sres == nil || sres.ExitCode != 0 {
			continue
		}
		statusPart := strings.TrimSpace(sres.Stdout)
		if statusPart == "" {
			continue
		}

		nctx, ncancel := context.WithTimeout(ctx, 15*time.Second)
		nres, _ := sbx.Exec(nctx, sandboxID, sandbox.ExecCmd{
			Command: "git diff --numstat " + diffRange,
			WorkDir: mp,
			Timeout: 15 * time.Second,
		}, nil)
		ncancel()
		numstatPart := ""
		if nres != nil && nres.ExitCode == 0 {
			numstatPart = nres.Stdout
		}

		changeTypes := make(map[string]string)
		var orderedFiles []string
		for line := range strings.SplitSeq(statusPart, "\n") {
			fields := strings.Split(strings.TrimSpace(line), "\t")
			if len(fields) < 2 {
				continue
			}
			code := strings.TrimSpace(fields[0])
			fileRel := strings.TrimSpace(fields[len(fields)-1])
			if fileRel == "" {
				continue
			}
			ct := "modified"
			switch {
			case strings.HasPrefix(code, "A"):
				ct = "added"
			case strings.HasPrefix(code, "D"):
				ct = "deleted"
			}
			changeTypes[fileRel] = ct
			orderedFiles = append(orderedFiles, fileRel)
		}
		addsMap := make(map[string]int)
		delsMap := make(map[string]int)
		for line := range strings.SplitSeq(strings.TrimSpace(numstatPart), "\n") {
			fields := strings.Split(strings.TrimSpace(line), "\t")
			if len(fields) < 3 {
				continue
			}
			fileRel := strings.TrimSpace(fields[len(fields)-1])
			var a, d int
			_, _ = fmt.Sscanf(fields[0], "%d", &a)
			_, _ = fmt.Sscanf(fields[1], "%d", &d)
			addsMap[fileRel] = a
			delsMap[fileRel] = d
		}

		for _, fileRel := range orderedFiles {
			pctx, pcancel := context.WithTimeout(ctx, 10*time.Second)
			pres, _ := sbx.Exec(pctx, sandboxID, sandbox.ExecCmd{
				Command: fmt.Sprintf("git diff %s -- %s", diffRange, shellQuote(fileRel)),
				WorkDir: mp,
				Timeout: 10 * time.Second,
			}, nil)
			pcancel()
			patch := ""
			if pres != nil {
				patch = pres.Stdout
				if len(patch) > 65536 {
					patch = patch[:65536]
				}
			}
			fullPath := strings.TrimSuffix(mp, "/") + "/" + strings.TrimPrefix(filepath.ToSlash(fileRel), "/")
			a, d := addsMap[fileRel], delsMap[fileRel]
			totalAdds += a
			totalDels += d
			all = append(all, domain.FileChange{
				Path:       fullPath,
				ChangeType: changeTypes[fileRel],
				Additions:  a,
				Deletions:  d,
				Patch:      patch,
			})
		}
	}
	return all, totalAdds, totalDels, inspected
}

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
		hasDirty := repoHasChanges(mp, changes)
		if !hasDirty && sbx != nil && inst != nil && inst.ID != "" {
			sctx, scancel := context.WithTimeout(ctx, 10*time.Second)
			sres, serr := sbx.Exec(sctx, inst.ID, sandbox.ExecCmd{
				Command: "git status --porcelain",
				WorkDir: mp,
				Timeout: 10 * time.Second,
			}, nil)
			scancel()
			if serr == nil && sres != nil && sres.ExitCode == 0 && strings.TrimSpace(sres.Stdout) != "" {
				hasDirty = true
			}
		}
		if !hasDirty {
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

// buildWorkspaceTreeIndex 零成本扫描沙箱工作区精简目录树（最多 120 条关键源码路径，排除依赖与构建目录）
// 与轻量级 Repo Map 顶层符号骨架（函数/类/类型/导出定义及行号，≤2500 字符），注入首轮上下文以省去模型前几轮盲目找文件与盲读。
func buildWorkspaceTreeIndex(ctx context.Context, sbx sandbox.Provider, sbxID, workDir string) string {
	var treeStr string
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
				treeStr = strings.Join(paths, "\n")
			}
		}
	}

	if treeStr == "" {
		// Docker 等远端沙箱：直接调用预装的 fd 与 rg 单次采集目录树（≤120 条）与 Repo Map 顶层符号骨架。
		scanCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		const scanScript = `fd --type f --max-depth 4 --color=never --exclude .git --exclude node_modules --exclude target --exclude dist --exclude build --exclude vendor --exclude .next --exclude __pycache__ . | head -n 120
echo "===REPO_MAP==="
rg -n --no-heading --color=never --max-count=25 --max-filesize=256K \
  --glob '!.git/**' --glob '!node_modules/**' --glob '!dist/**' --glob '!build/**' --glob '!vendor/**' --glob '!target/**' --glob '!.next/**' --glob '!__pycache__/**' --glob '!*.min.*' --glob '!package-lock.json' --glob '!*.lock' \
  -e '^(export[[:space:]]+)?(async[[:space:]]+)?(function|class|interface|type)[[:space:]]+[A-Za-z0-9_]+|^(export[[:space:]]+)?const[[:space:]]+[A-Za-z0-9_]+[[:space:]]*=[[:space:]]*(async[[:space:]]*)?\(|^(func|type)[[:space:]]+(\([^)]*\)[[:space:]]*)?[A-Za-z0-9_]+|^(def|class)[[:space:]]+[A-Za-z0-9_]+|^(pub[[:space:]]+)?(fn|struct|enum|trait|impl)[[:space:]]+[A-Za-z0-9_]+|^[[:space:]]*(public|private|protected)[[:space:]]+(static[[:space:]]+)?(class|interface|enum|record)[[:space:]]+[A-Za-z0-9_]+' . 2>/dev/null | head -n 80 || true`
		res, err := sbx.Exec(scanCtx, sbxID, sandbox.ExecCmd{
			Command: scanScript,
			Timeout: 8 * time.Second,
		}, nil)
		if err != nil || res == nil || strings.TrimSpace(res.Stdout) == "" {
			return ""
		}
		treePart, mapPart, hasMap := strings.Cut(res.Stdout, "===REPO_MAP===")
		treeStr = strings.TrimSpace(treePart)
		if hasMap {
			repoMap := clipRepoMap(strings.TrimSpace(mapPart), 2500)
			if repoMap != "" {
				if treeStr != "" {
					return treeStr + "\n\n【核心源码符号骨架（文件路径:行号:签名，供快速定位）】\n" + repoMap
				}
				return "【核心源码符号骨架（文件路径:行号:签名，供快速定位）】\n" + repoMap
			}
		}
	}
	return treeStr
}

func clipRepoMap(raw string, maxBytes int) string {
	if raw == "" {
		return ""
	}
	var out strings.Builder
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(line) > 140 {
			line = line[:140] + "..."
		}
		if out.Len()+len(line)+1 > maxBytes {
			out.WriteString("...(符号骨架已截断，完整检索请用 grep_search)")
			break
		}
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(line)
	}
	return out.String()
}
