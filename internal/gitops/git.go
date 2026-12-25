// Package gitops 封装通用 Git 命令行操作（Clone/Branch/Commit/Push）。
package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Client 提供标准 Git 操作能力。
type Client struct{}

// NewClient 创建 Git 客户端。
func NewClient() *Client { return &Client{} }

// Clone 将远程仓库克隆到指定工作目录，支持注入 PAT 凭据与容器内 localhost 自动回退。
func (c *Client) Clone(ctx context.Context, repoURL, branch, destDir, token string) error {
	args := []string{"clone", "--depth=1"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, repoURL, destDir)
	_, err := c.runGit(ctx, "", token, args...)
	if err != nil && isLocalhostURL(repoURL) {
		altURL := rewriteLocalhostForContainer(repoURL)
		altArgs := []string{"clone", "--depth=1"}
		if branch != "" {
			altArgs = append(altArgs, "--branch", branch)
		}
		altArgs = append(altArgs, altURL, destDir)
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
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	effectiveURL = strings.TrimSpace(repoURL)
	probeOut, probeErr := c.runGit(ctx, "", token, "ls-remote", "--heads", effectiveURL)
	if probeErr != nil && isLocalhostURL(effectiveURL) {
		altURL := rewriteLocalhostForContainer(effectiveURL)
		if altOut, altErr := c.runGit(ctx, "", token, "ls-remote", "--heads", altURL); altErr == nil {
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
		if _, err := c.runGit(ctx, destDir, "", "remote", "add", "origin", effectiveURL); err != nil {
			return effectiveURL, false, err
		}
		if featureBranch != "" && featureBranch != defaultBranch {
			_, _ = c.runGit(ctx, destDir, "", "checkout", "-B", featureBranch)
		}
		return effectiveURL, true, nil
	}

	// 非空仓库：克隆后切出特性分支。
	if _, err := c.runGit(ctx, "", token, "clone", "--depth=1", "--branch", defaultBranch, effectiveURL, destDir); err != nil {
		// 指定分支不存在时回退为默认克隆。
		if _, err2 := c.runGit(ctx, "", token, "clone", "--depth=1", effectiveURL, destDir); err2 != nil {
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
		if _, err := c.runGit(ctx, repoDir, "", "-c", "user.name=Platform Bot", "-c", "user.email=bot@platform.local", "commit", "-m", message); err != nil {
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
	ref := "refs/heads/" + strings.TrimSpace(branch)
	out, err := c.runGit(ctx, "", token, "ls-remote", "--heads", repoURL, ref)
	if err != nil && isLocalhostURL(repoURL) {
		alt := rewriteLocalhostForContainer(repoURL)
		out, err = c.runGit(ctx, "", token, "ls-remote", "--heads", alt, ref)
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// MergeAndTag 在临时工作区将需求分支合并至默认主分支、创建不可变版本标签并推送到远端。
// 用于人工验收通过（reviewing -> accepted）阶段，与纯发布部署解耦。
func (c *Client) MergeAndTag(ctx context.Context, repoURL, defaultBranch, featureBranch, tagName, token string) (string, error) {
	if strings.TrimSpace(repoURL) == "" {
		return "", fmt.Errorf("仓库地址为空")
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}
	tmpDir, err := os.MkdirTemp("", "matrix-merge-tag-*")
	if err != nil {
		return "", fmt.Errorf("创建临时合并目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := c.Clone(ctx, repoURL, defaultBranch, tmpDir, token); err != nil {
		return "", fmt.Errorf("克隆主分支 %s 失败: %w", defaultBranch, err)
	}
	_, _ = c.runGit(ctx, tmpDir, "", "config", "user.name", "Release Bot")
	_, _ = c.runGit(ctx, tmpDir, "", "config", "user.email", "release@matrix.local")

	if fb := strings.TrimSpace(featureBranch); fb != "" && fb != defaultBranch {
		if _, err := c.runGit(ctx, tmpDir, token, "fetch", "origin", fb); err != nil {
			return "", fmt.Errorf("拉取需求分支 %s 失败: %w", fb, err)
		}
		if _, err := c.runGit(ctx, tmpDir, "", "merge", "--no-ff", "FETCH_HEAD", "-m", fmt.Sprintf("merge: 验收通过合并 %s (%s)", fb, tagName)); err != nil {
			return "", fmt.Errorf("合并需求分支 %s 至 %s 存在冲突或失败: %w", fb, defaultBranch, err)
		}
		if err := c.ensureLocalReceiveUpdateInstead(ctx, repoURL); err != nil {
			return "", fmt.Errorf("配置本地托管仓库接收策略失败: %w", err)
		}
		if _, err := c.runGit(ctx, tmpDir, token, "push", "origin", defaultBranch); err != nil {
			return "", fmt.Errorf("推送合并后的主分支 %s 失败: %w", defaultBranch, err)
		}
	}

	sha, err := c.runGit(ctx, tmpDir, "", "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	if tag := strings.TrimSpace(tagName); tag != "" {
		// 不可变版本标签：禁止使用 tag -f / push -f 覆盖已存在的发布标签，
		// 若同名标签已存在则直接报错，确保“验收版本即上线版本”的历史不可被改写。
		if _, terr := c.runGit(ctx, tmpDir, "", "tag", "-a", tag, "-m", "验收通过发布标签 "+tag); terr != nil {
			return strings.TrimSpace(sha), fmt.Errorf("创建版本标签 %s 失败（同名标签可能已存在，禁止覆盖）: %w", tag, terr)
		}
		if _, err := c.runGit(ctx, tmpDir, token, "push", "origin", "refs/tags/"+tag); err != nil {
			return strings.TrimSpace(sha), fmt.Errorf("推送版本标签 %s 失败: %w", tag, err)
		}
	}
	return strings.TrimSpace(sha), nil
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
		fullArgs := make([]string, 0, len(args)+4)
		fullArgs = append(fullArgs, "-c", "credential.helper=")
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
			return "", fmt.Errorf("git %v 失败: %w (%s)", args, err, strings.TrimSpace(stderr.String()))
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
