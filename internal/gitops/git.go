// Package gitops 封装通用 Git 命令行操作（Clone/Branch/Commit/Push）。
package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"pine/internal/netguard"
	"pine/internal/storage"
)

// ValidateRemoteURL 校验外部 Git 仓库地址是否合法且不命中受限内网地址，
// 拒绝参数注入（前导 '-'）、本地路径、file://、ext:: 等危险协议。
func ValidateRemoteURL(ctx context.Context, raw string) error {
	u := strings.TrimSpace(raw)
	if u == "" {
		return fmt.Errorf("仓库地址不能为空")
	}
	if strings.HasPrefix(u, "-") || strings.ContainsAny(u, "\r\n\x00") {
		return fmt.Errorf("仓库地址包含非法字符或参数前缀")
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "file://") || strings.HasPrefix(lower, "ext::") {
		return fmt.Errorf("不支持本地或扩展协议的 Git 仓库地址")
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if err := netguard.ValidateURL(ctx, u, netguard.AllowPrivate()); err != nil {
			return fmt.Errorf("仓库地址校验未通过: %w", err)
		}
		return nil
	}
	var host string
	if strings.HasPrefix(lower, "ssh://") || strings.HasPrefix(lower, "git://") {
		parsed, err := url.Parse(u)
		if err != nil || parsed.Hostname() == "" {
			return fmt.Errorf("无效的 Git 仓库地址")
		}
		host = parsed.Hostname()
	} else if rest, ok := strings.CutPrefix(u, "git@"); ok {
		h, repoPath, cutOK := strings.Cut(rest, ":")
		if !cutOK || strings.TrimSpace(h) == "" || strings.TrimSpace(repoPath) == "" {
			return fmt.Errorf("无效的 SSH Git 仓库地址")
		}
		host = strings.TrimSpace(h)
	} else {
		return fmt.Errorf("外部 Git 仓库地址必须以 https://、http://、ssh:// 或 git@ 开头")
	}
	if ip := net.ParseIP(host); ip != nil {
		if netguard.IsBlockedIP(ip, netguard.AllowPrivate()) {
			return fmt.Errorf("仓库主机 %s 属于受限网络地址，已拒绝访问", host)
		}
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil || len(addrs) == 0 {
		return fmt.Errorf("无法解析仓库主机 %s: %v", host, err)
	}
	for _, addr := range addrs {
		if netguard.IsBlockedIP(addr.IP, netguard.AllowPrivate()) {
			return fmt.Errorf("仓库主机 %s 解析到受限网络地址 %s，已拒绝访问", host, addr.IP.String())
		}
	}
	return nil
}

// isManagedRepoDir 判断地址是否指向平台自身托管仓库根目录下的本地仓库。
func isManagedRepoDir(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "-") || strings.Contains(trimmed, "://") || strings.HasPrefix(trimmed, "git@") {
		return false
	}
	root, err := filepath.Abs(filepath.Clean(storage.RepositoriesDir()))
	if err != nil {
		return false
	}
	abs, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		abs = strings.ToLower(abs)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

func validateRepoTarget(ctx context.Context, repoURL string) error {
	if storage.IsManagedRepoRef(repoURL) {
		return fmt.Errorf("平台托管仓库逻辑地址（%s）尚未解析为本地目录，无法直接执行 Git 操作", strings.TrimSpace(repoURL))
	}
	if isManagedRepoDir(repoURL) {
		return nil
	}
	return ValidateRemoteURL(ctx, repoURL)
}

// MergeConflictError 表示将需求分支合并至目标主分支时存在 Git 合并冲突。
type MergeConflictError struct {
	DefaultBranch   string
	FeatureBranch   string
	ConflictedFiles []string
	Detail          string
}

// Error 返回可读的合并冲突说明。
func (e *MergeConflictError) Error() string {
	if e == nil {
		return "合并分支存在冲突"
	}
	if len(e.ConflictedFiles) > 0 {
		return fmt.Sprintf("合并需求分支 %s 至 %s 存在代码冲突（冲突文件：%s）",
			e.FeatureBranch, e.DefaultBranch, strings.Join(e.ConflictedFiles, ", "))
	}
	if strings.TrimSpace(e.Detail) != "" {
		return fmt.Sprintf("合并需求分支 %s 至 %s 存在代码冲突: %s", e.FeatureBranch, e.DefaultBranch, strings.TrimSpace(e.Detail))
	}
	return fmt.Sprintf("合并需求分支 %s 至 %s 存在代码冲突", e.FeatureBranch, e.DefaultBranch)
}

// MergeOptions 控制验收合并行为。
type MergeOptions struct {
	// SkipMissingFeatureBranch 为 true 时，若该仓库不存在需求分支（如多仓库项目中未改动的副仓库），
	// 则跳过分支合并并直接在默认主分支当前 HEAD 上打发布标签。
	SkipMissingFeatureBranch bool
}

// Client 提供标准 Git 操作与按仓库串行化锁能力。
type Client struct {
	repoLocksMu sync.Mutex
	repoLocks   map[string]*sync.Mutex
}

// NewClient 创建 Git 客户端。
func NewClient() *Client {
	return &Client{
		repoLocks: make(map[string]*sync.Mutex),
	}
}

// LockRepo 获取指定仓库地址或本地托管目录的进程内独占锁，返回释放函数；
// 用于串行化多需求并发推送与验收合并，避免本地托管仓库索引锁冲突或主分支推送竞态。
func (c *Client) LockRepo(repoTarget string) func() {
	key := normalizeRepoLockKey(repoTarget)
	c.repoLocksMu.Lock()
	if c.repoLocks == nil {
		c.repoLocks = make(map[string]*sync.Mutex)
	}
	mu, ok := c.repoLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		c.repoLocks[key] = mu
	}
	c.repoLocksMu.Unlock()
	mu.Lock()
	return mu.Unlock
}

// WithRepoLock 在目标仓库独占锁保护下执行回调操作。
func (c *Client) WithRepoLock(repoTarget string, fn func() error) error {
	unlock := c.LockRepo(repoTarget)
	defer unlock()
	return fn()
}

func normalizeRepoLockKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "_default"
	}
	if !strings.Contains(trimmed, "://") && !strings.HasPrefix(trimmed, "git@") {
		if abs, err := filepath.Abs(filepath.Clean(trimmed)); err == nil {
			if runtime.GOOS == "windows" {
				return strings.ToLower(abs)
			}
			return abs
		}
	}
	return strings.TrimSuffix(trimmed, "/")
}

// Clone 将远程仓库或平台本地托管仓库克隆到指定工作目录，支持注入 PAT 凭据与开发期容器内 localhost 自动回退。
func (c *Client) Clone(ctx context.Context, repoURL, branch, destDir, token string) error {
	if err := validateRepoTarget(ctx, repoURL); err != nil {
		return err
	}
	managedLocal := isManagedRepoDir(repoURL)
	if managedLocal {
		if st, err := os.Stat(filepath.Join(strings.TrimSpace(repoURL), ".git")); err != nil || !st.IsDir() {
			return fmt.Errorf("平台托管仓库目录不存在或未初始化（%s）", strings.TrimSpace(repoURL))
		}
	}
	args := []string{"clone"}
	if !managedLocal {
		args = append(args, "--depth=1")
	}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, "--", repoURL, destDir)
	_, err := c.runGit(ctx, "", token, args...)
	if err != nil && !managedLocal && netguard.AllowPrivate() && isLocalhostURL(repoURL) {
		altURL := rewriteLocalhostForContainer(repoURL)
		altArgs := []string{"clone", "--depth=1"}
		if branch != "" {
			altArgs = append(altArgs, "--branch", branch)
		}
		altArgs = append(altArgs, "--", altURL, destDir)
		if _, altErr := c.runGit(ctx, "", token, altArgs...); altErr == nil {
			return nil
		} else if !strings.Contains(altErr.Error(), "Could not connect to server") {
			return altErr
		}
	}
	return err
}

// CloneOrInit 克隆远程仓库并切出特性分支；若远程为空仓库（0 分支），则自动初始化本地仓库并绑定 origin。
// 返回实际生效的远端地址及是否为空仓库初始化。
func (c *Client) CloneOrInit(ctx context.Context, repoURL, defaultBranch, featureBranch, destDir, token string) (effectiveURL string, initializedEmpty bool, err error) {
	if err := validateRepoTarget(ctx, repoURL); err != nil {
		return strings.TrimSpace(repoURL), false, err
	}
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	effectiveURL = strings.TrimSpace(repoURL)
	probeOut, probeErr := c.runGit(ctx, "", token, "ls-remote", "--heads", "--", effectiveURL)
	if probeErr != nil && netguard.AllowPrivate() && isLocalhostURL(effectiveURL) {
		altURL := rewriteLocalhostForContainer(effectiveURL)
		if altOut, altErr := c.runGit(ctx, "", token, "ls-remote", "--heads", "--", altURL); altErr == nil {
			effectiveURL = altURL
			probeOut = altOut
			probeErr = nil
		} else if !strings.Contains(altErr.Error(), "Could not connect to server") {
			probeErr = altErr
		}
	}
	if probeErr != nil {
		return effectiveURL, false, probeErr
	}

	// 空仓库（没有任何分支）：本地初始化并绑定 origin，准备首次提交与推送。
	if strings.TrimSpace(probeOut) == "" {
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			return effectiveURL, false, err
		}
		if _, err := c.runGit(ctx, destDir, "", "init", "-b", defaultBranch); err != nil {
			return effectiveURL, false, err
		}
		_, _ = c.runGit(ctx, destDir, "", "remote", "remove", "origin")
		if _, err := c.runGit(ctx, destDir, "", "remote", "add", "--", "origin", effectiveURL); err != nil {
			return effectiveURL, false, err
		}
		if featureBranch != "" && featureBranch != defaultBranch {
			_, _ = c.runGit(ctx, destDir, "", "checkout", "-B", featureBranch)
		}
		return effectiveURL, true, nil
	}

	// 非空仓库：克隆后切出特性分支。
	if _, err := c.runGit(ctx, "", token, "clone", "--depth=1", "--branch", defaultBranch, "--", effectiveURL, destDir); err != nil {
		// 指定分支不存在时回退为默认克隆。
		if _, err2 := c.runGit(ctx, "", token, "clone", "--depth=1", "--", effectiveURL, destDir); err2 != nil {
			return effectiveURL, false, err2
		}
	}
	if featureBranch != "" {
		_ = c.CreateBranch(ctx, destDir, featureBranch)
	}
	return effectiveURL, false, nil
}

// CreateBranch 在指定工作目录创建或切换需求分支。
func (c *Client) CreateBranch(ctx context.Context, repoDir, branch string) error {
	_, err := c.runGit(ctx, repoDir, "", "checkout", "-B", branch)
	return err
}

// CommitAll 暂存全部改动并提交，返回新的 Commit SHA。
func (c *Client) CommitAll(ctx context.Context, repoDir, message string) (string, error) {
	if _, err := c.runGit(ctx, repoDir, "", "add", "-A"); err != nil {
		return "", err
	}
	// 无改动时直接返回当前 HEAD，避免空提交报错。
	status, err := c.runGit(ctx, repoDir, "", "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(status) != "" {
		if _, err := c.runGit(ctx, repoDir, "", "-c", "user.name=Pine Bot", "-c", "user.email=bot@pine.local", "commit", "-m", message); err != nil {
			return "", err
		}
	}
	sha, err := c.runGit(ctx, repoDir, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha), err
}

// Push 将指定分支推送到远程仓库。
func (c *Client) Push(ctx context.Context, repoDir, branch, token string) error {
	_, err := c.runGit(ctx, repoDir, token, "push", "-u", "origin", branch)
	return err
}

// RemoteBranchExists 通过 git ls-remote 校验远程仓库中是否存在指定分支。
func (c *Client) RemoteBranchExists(ctx context.Context, repoURL, branch, token string) (bool, error) {
	if strings.TrimSpace(repoURL) == "" || strings.TrimSpace(branch) == "" {
		return false, nil
	}
	if err := validateRepoTarget(ctx, repoURL); err != nil {
		return false, err
	}
	ref := "refs/heads/" + strings.TrimSpace(branch)
	out, err := c.runGit(ctx, "", token, "ls-remote", "--heads", "--", repoURL, ref)
	if err != nil && netguard.AllowPrivate() && isLocalhostURL(repoURL) {
		alt := rewriteLocalhostForContainer(repoURL)
		out, err = c.runGit(ctx, "", token, "ls-remote", "--heads", "--", alt, ref)
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// cloneForMerge 克隆完整提交历史的仓库至临时合并目录（不加 --depth=1），
// 确保多需求并发导致主分支推进后仍具备完整共同祖先（merge-base），避免浅克隆引发无关历史或误报冲突。
func (c *Client) cloneForMerge(ctx context.Context, repoURL, branch, destDir, token string) error {
	if err := validateRepoTarget(ctx, repoURL); err != nil {
		return err
	}
	managedLocal := isManagedRepoDir(repoURL)
	if managedLocal {
		if st, err := os.Stat(filepath.Join(strings.TrimSpace(repoURL), ".git")); err != nil || !st.IsDir() {
			return fmt.Errorf("平台托管仓库目录不存在或未初始化（%s）", strings.TrimSpace(repoURL))
		}
	}
	buildArgs := func(target string) []string {
		args := []string{"clone"}
		if branch != "" {
			args = append(args, "--branch", branch)
		}
		return append(args, "--", target, destDir)
	}
	_, err := c.runGit(ctx, "", token, buildArgs(repoURL)...)
	if err != nil && !managedLocal && netguard.AllowPrivate() && isLocalhostURL(repoURL) {
		altURL := rewriteLocalhostForContainer(repoURL)
		_ = os.RemoveAll(destDir)
		_ = os.MkdirAll(destDir, 0o755)
		if _, altErr := c.runGit(ctx, "", token, buildArgs(altURL)...); altErr == nil {
			return nil
		} else if !strings.Contains(altErr.Error(), "Could not connect to server") {
			return altErr
		}
	}
	return err
}

// MergeAndTag 在临时工作区将需求分支合并至默认主分支、创建不可变版本标签并推送到远端。
// 用于人工验收通过（reviewing -> accepted）阶段，与纯发布部署解耦。
func (c *Client) MergeAndTag(ctx context.Context, repoURL, defaultBranch, featureBranch, tagName, token string) (string, error) {
	return c.MergeAndTagWithOptions(ctx, repoURL, defaultBranch, featureBranch, tagName, token, MergeOptions{})
}

// MergeAndTagWithOptions 在按仓库串行锁保护下将需求分支合并至默认主分支、打不可变版本标签并推送到远端；
// 支持远端主分支并发推进时的推送竞态自动重试，并在检测到代码冲突时返回结构化 *MergeConflictError。
func (c *Client) MergeAndTagWithOptions(ctx context.Context, repoURL, defaultBranch, featureBranch, tagName, token string, opts MergeOptions) (string, error) {
	if strings.TrimSpace(repoURL) == "" {
		return "", fmt.Errorf("仓库地址为空")
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	unlock := c.LockRepo(repoURL)
	defer unlock()

	tmpDir, err := os.MkdirTemp("", "pine-merge-tag-*")
	if err != nil {
		return "", fmt.Errorf("创建临时合并目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	fb := strings.TrimSpace(featureBranch)
	needMerge := fb != "" && fb != defaultBranch
	if err := c.cloneForMerge(ctx, repoURL, defaultBranch, tmpDir, token); err != nil {
		// 兼容首次空仓库场景：若远端尚无默认主分支但已存在需求分支，则基于需求分支初始化主分支并推送。
		if needMerge {
			if fbExists, chkErr := c.RemoteBranchExists(ctx, repoURL, fb, token); chkErr == nil && fbExists {
				_ = os.RemoveAll(tmpDir)
				if mkErr := os.MkdirAll(tmpDir, 0o755); mkErr != nil {
					return "", fmt.Errorf("重建临时合并目录失败: %w", mkErr)
				}
				if fbErr := c.cloneForMerge(ctx, repoURL, fb, tmpDir, token); fbErr != nil {
					return "", fmt.Errorf("克隆主分支 %s 与需求分支 %s 均失败: %w", defaultBranch, fb, err)
				}
				if _, coErr := c.runGit(ctx, tmpDir, "", "checkout", "-B", defaultBranch); coErr != nil {
					return "", fmt.Errorf("初始化主分支 %s 失败: %w", defaultBranch, coErr)
				}
				if err := c.ensureLocalReceiveUpdateInstead(ctx, repoURL); err != nil {
					return "", fmt.Errorf("配置本地托管仓库接收策略失败: %w", err)
				}
				if _, pushErr := c.runGit(ctx, tmpDir, token, "push", "-u", "origin", defaultBranch); pushErr != nil {
					return "", fmt.Errorf("推送初始化主分支 %s 失败: %w", defaultBranch, pushErr)
				}
				needMerge = false
			} else {
				return "", fmt.Errorf("克隆主分支 %s 失败: %w", defaultBranch, err)
			}
		} else {
			return "", fmt.Errorf("克隆主分支 %s 失败: %w", defaultBranch, err)
		}
	}
	_, _ = c.runGit(ctx, tmpDir, "", "config", "user.name", "Release Bot")
	_, _ = c.runGit(ctx, tmpDir, "", "config", "user.email", "release@pine.local")

	if needMerge {
		lsOut, lsErr := c.runGit(ctx, tmpDir, token, "ls-remote", "--heads", "origin", "refs/heads/"+fb)
		if lsErr != nil {
			return "", fmt.Errorf("检查远端需求分支 %s 失败: %w", fb, lsErr)
		}
		if strings.TrimSpace(lsOut) == "" {
			if !opts.SkipMissingFeatureBranch {
				return "", fmt.Errorf("远端仓库中不存在需求分支 %s，无法合并至 %s", fb, defaultBranch)
			}
			needMerge = false
		}
	}

	if needMerge {
		const maxPushAttempts = 3
		for attempt := range maxPushAttempts {
			if attempt > 0 {
				_, _ = c.runGit(ctx, tmpDir, "", "merge", "--abort")
				if _, ferr := c.runGit(ctx, tmpDir, token, "fetch", "origin", defaultBranch); ferr != nil {
					return "", fmt.Errorf("并发重试前拉取最新主分支 %s 失败: %w", defaultBranch, ferr)
				}
				if _, rerr := c.runGit(ctx, tmpDir, "", "reset", "--hard", "FETCH_HEAD"); rerr != nil {
					return "", fmt.Errorf("并发重试前重置主分支 %s 失败: %w", defaultBranch, rerr)
				}
			}
			if _, err := c.runGit(ctx, tmpDir, token, "fetch", "origin", fb); err != nil {
				return "", fmt.Errorf("拉取需求分支 %s 失败: %w", fb, err)
			}
			mergeMsg := fmt.Sprintf("merge: 验收通过合并 %s (%s)", fb, tagName)
			if _, merr := c.runGit(ctx, tmpDir, "", "merge", "--no-ff", "FETCH_HEAD", "-m", mergeMsg); merr != nil {
				conflictFiles := c.listUnmergedFiles(ctx, tmpDir)
				if len(conflictFiles) > 0 || isGitConflictOutput(merr.Error()) {
					_, _ = c.runGit(ctx, tmpDir, "", "merge", "--abort")
					return "", &MergeConflictError{
						DefaultBranch:   defaultBranch,
						FeatureBranch:   fb,
						ConflictedFiles: conflictFiles,
						Detail:          merr.Error(),
					}
				}
				return "", fmt.Errorf("合并需求分支 %s 至 %s 失败: %w", fb, defaultBranch, merr)
			}
			if err := c.ensureLocalReceiveUpdateInstead(ctx, repoURL); err != nil {
				return "", fmt.Errorf("配置本地托管仓库接收策略失败: %w", err)
			}
			_, pushErr := c.runGit(ctx, tmpDir, token, "push", "origin", defaultBranch)
			if pushErr == nil {
				break
			}
			if attempt+1 < maxPushAttempts && isPushRaceError(pushErr.Error()) {
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(time.Duration(attempt+1) * 200 * time.Millisecond):
				}
				continue
			}
			return "", fmt.Errorf("推送合并后的主分支 %s 失败: %w", defaultBranch, pushErr)
		}
	}

	sha, err := c.runGit(ctx, tmpDir, "", "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if tag := strings.TrimSpace(tagName); tag != "" {
		// 多仓库验收部分失败后重试时，若远端同名标签已存在且指向当前 HEAD（同一合并提交），幂等放行；
		// 仍严禁使用 tag -f / push -f 覆盖指向其他提交的不可变发布标签。
		fullHead, _ := c.runGit(ctx, tmpDir, "", "rev-parse", "HEAD")
		fullHead = strings.TrimSpace(fullHead)
		if existingOut, lerr := c.runGit(ctx, tmpDir, token, "ls-remote", "--tags", "origin", "refs/tags/"+tag, "refs/tags/"+tag+"^{}"); lerr == nil && strings.TrimSpace(existingOut) != "" {
			matchedSameCommit := false
			for line := range strings.SplitSeq(strings.TrimSpace(existingOut), "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && fullHead != "" && fields[0] == fullHead {
					matchedSameCommit = true
					break
				}
			}
			if matchedSameCommit {
				return strings.TrimSpace(sha), nil
			}
			return strings.TrimSpace(sha), fmt.Errorf("版本标签 %s 已存在且指向不同提交，禁止覆盖不可变发布标签", tag)
		}
		if _, terr := c.runGit(ctx, tmpDir, "", "tag", "-a", tag, "-m", "验收通过发布标签 "+tag); terr != nil {
			return strings.TrimSpace(sha), fmt.Errorf("创建版本标签 %s 失败（同名标签可能已存在，禁止覆盖）: %w", tag, terr)
		}
		if _, err := c.runGit(ctx, tmpDir, token, "push", "origin", "refs/tags/"+tag); err != nil {
			return strings.TrimSpace(sha), fmt.Errorf("推送版本标签 %s 失败: %w", tag, err)
		}
	}
	return strings.TrimSpace(sha), nil
}

func (c *Client) listUnmergedFiles(ctx context.Context, dir string) []string {
	out, err := c.runGit(ctx, dir, "", "diff", "--name-only", "--diff-filter=U")
	if err != nil {
		return nil
	}
	var files []string
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if f := strings.TrimSpace(line); f != "" {
			files = append(files, f)
		}
	}
	return files
}

func isGitConflictOutput(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "conflict (") ||
		strings.Contains(lower, "automatic merge failed") ||
		strings.Contains(lower, "merge conflict") ||
		strings.Contains(lower, "fix conflicts and then commit")
}

func isPushRaceError(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "non-fast-forward") ||
		strings.Contains(lower, "fetch first") ||
		strings.Contains(lower, "failed to push some refs") ||
		strings.Contains(lower, "cannot lock ref") ||
		strings.Contains(lower, "reference already exists")
}

func isLocalhostURL(u string) bool {
	return strings.Contains(u, "://localhost") || strings.Contains(u, "://127.0.0.1")
}

func rewriteLocalhostForContainer(u string) string {
	u = strings.Replace(u, "://localhost", "://host.docker.internal", 1)
	u = strings.Replace(u, "://127.0.0.1", "://host.docker.internal", 1)
	return u
}

// ensureLocalReceiveUpdateInstead 若目标地址为本机非裸托管仓库，则启用 receive.denyCurrentBranch=updateInstead，
// 使验收合并推送默认分支（如 main）时能够成功并同步更新托管仓库工作树（同时兼容存量托管仓库）。
func (c *Client) ensureLocalReceiveUpdateInstead(ctx context.Context, repoURL string) error {
	target := strings.TrimSpace(repoURL)
	if target == "" || strings.Contains(target, "://") || strings.HasPrefix(target, "git@") {
		return nil
	}
	st, err := os.Stat(filepath.Join(target, ".git"))
	if err != nil || !st.IsDir() {
		return nil
	}
	_, err = c.runGit(ctx, target, "", "config", "receive.denyCurrentBranch", "updateInstead")
	return err
}

func (c *Client) runGit(ctx context.Context, dir, token string, args ...string) (string, error) {
	execOnce := func(extraHeader string) (string, error) {
		fullArgs := make([]string, 0, len(args)+6)
		// 跨宿主机与容器迁移托管仓库卷时可能存在目录属主差异，显式放行 safe.directory 避免 Git 拒绝对托管仓库的操作。
		fullArgs = append(fullArgs, "-c", "credential.helper=", "-c", "safe.directory=*")
		if extraHeader != "" {
			fullArgs = append(fullArgs, "-c", "http.extraHeader="+extraHeader)
		}
		fullArgs = append(fullArgs, args...)
		cmd := exec.CommandContext(ctx, "git", fullArgs...)
		if dir != "" {
			cmd.Dir = dir
		}
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if outStr := strings.TrimSpace(stdout.String()); outStr != "" {
				if detail != "" {
					detail = detail + "\n" + outStr
				} else {
					detail = outStr
				}
			}
			return "", fmt.Errorf("git %v 失败: %w (%s)", args, err, detail)
		}
		return stdout.String(), nil
	}

	tok := strings.TrimSpace(token)
	if tok == "" {
		return execOnce("")
	}
	// 先尝试 token 头，失败自动回退至通用 HTTP Basic (oauth2:token)，兼容 Gitea/GitHub/GitLab/Gitee。
	if out, err := execOnce("Authorization: token " + tok); err == nil {
		return out, nil
	}
	basic := base64.StdEncoding.EncodeToString([]byte("oauth2:" + tok))
	return execOnce("Authorization: Basic " + basic)
}
