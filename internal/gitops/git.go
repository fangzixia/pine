// Package gitops 封装通用 Git 命令行操作（Clone/Worktree/Branch/Diff/Commit/Push/Merge）与 GitHub PR 适配器。
package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Client 提供标准 Git 操作能力。
type Client struct{}

// NewClient 创建 Git 客户端。
func NewClient() *Client { return &Client{} }

// Clone 将远程仓库克隆到指定工作目录，支持注入 PAT 凭据。
func (c *Client) Clone(ctx context.Context, repoURL, branch, destDir, token string) error {
	args := []string{"clone", "--depth=1"}
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	args = append(args, repoURL, destDir)
	_, err := c.runGit(ctx, "", token, args...)
	return err
}

// CreateBranch 在指定工作目录创建或切换需求分支。
func (c *Client) CreateBranch(ctx context.Context, repoDir, branch string) error {
	_, err := c.runGit(ctx, repoDir, "", "checkout", "-B", branch)
	return err
}

// Diff 返回工作区相对 HEAD 的统一 Diff 文本。
func (c *Client) Diff(ctx context.Context, repoDir string) (string, error) {
	return c.runGit(ctx, repoDir, "", "diff", "HEAD")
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
		if _, err := c.runGit(ctx, repoDir, "", "-c", "user.name=Matrix Bot", "-c", "user.email=bot@matrix.local", "commit", "-m", message); err != nil {
			return "", err
		}
	}
	sha, err := c.runGit(ctx, repoDir, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha), err
}

// MergeIntoDefault 在本地仓库将需求分支快进或合并回默认分支。
func (c *Client) MergeIntoDefault(ctx context.Context, repoDir, defaultBranch, featureBranch string) (string, error) {
	if _, err := c.runGit(ctx, repoDir, "", "checkout", defaultBranch); err != nil {
		return "", err
	}
	if _, err := c.runGit(ctx, repoDir, "", "merge", "--no-ff", featureBranch, "-m", "chore: merge "+featureBranch); err != nil {
		return "", err
	}
	sha, err := c.runGit(ctx, repoDir, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(sha), err
}

// Push 将指定分支推送到远程仓库。
func (c *Client) Push(ctx context.Context, repoDir, branch, token string) error {
	_, err := c.runGit(ctx, repoDir, token, "push", "-u", "origin", branch)
	return err
}

func (c *Client) runGit(ctx context.Context, dir, token string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

	if token != "" {
		// 使用临时 ASKPASS 脚本传递凭据，避免 Token 出现在命令行参数或日志中。
		askpassFile, cleanup, err := writeAskPassScript(token)
		if err != nil {
			return "", err
		}
		defer cleanup()
		cmd.Env = append(cmd.Env, "GIT_ASKPASS="+askpassFile)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %v 失败: %w (%s)", args, err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func writeAskPassScript(token string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "mx-askpass-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("创建临时目录失败: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }

	scriptPath := filepath.Join(dir, "askpass.bat")
	content := "@echo off\r\necho " + token + "\r\n"
	if os.PathSeparator == '/' {
		scriptPath = filepath.Join(dir, "askpass.sh")
		content = "#!/bin/sh\necho '" + strings.ReplaceAll(token, "'", "'\\''") + "'\n"
	}
	if err := os.WriteFile(scriptPath, []byte(content), 0o700); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("写入 ASKPASS 脚本失败: %w", err)
	}
	return scriptPath, cleanup, nil
}

// HostProvider 定义 Git 托管平台（Generic Git / GitHub PR）操作接口。
type HostProvider interface {
	CreatePR(ctx context.Context, ownerRepo, head, base, title, body, token string) (number int, url string, err error)
}

// GitHubProvider 实现 GitHub REST API PR 创建。
type GitHubProvider struct {
	httpClient *http.Client
}

// NewGitHubProvider 创建 GitHub 托管适配器。
func NewGitHubProvider() *GitHubProvider {
	return &GitHubProvider{httpClient: &http.Client{Timeout: 15 * time.Second}}
}

// CreatePR 调用 GitHub REST API 创建 Pull Request。
func (g *GitHubProvider) CreatePR(ctx context.Context, ownerRepo, head, base, title, body, token string) (int, string, error) {
	payload, _ := json.Marshal(map[string]string{
		"title": title,
		"head":  head,
		"base":  base,
		"body":  body,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.github.com/repos/"+ownerRepo+"/pulls", bytes.NewReader(payload))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("请求 GitHub PR API 失败: %w", err)
	}
	defer resp.Body.Close()

	var res struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&res)
	if resp.StatusCode >= 300 {
		return 0, "", fmt.Errorf("GitHub 创建 PR 失败 (%d): %s", resp.StatusCode, res.Message)
	}
	return res.Number, res.HTMLURL, nil
}
