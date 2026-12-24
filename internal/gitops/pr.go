package gitops

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"code.gitea.io/sdk/gitea"
	"github.com/google/go-github/v72/github"
	gitlab "gitlab.com/gitlab-org/api/client-go"
)

// PRResult 记录在外部 Git 平台创建的 Pull Request / Merge Request 结果。
type PRResult struct {
	Number int    `json:"pr_number"`
	URL    string `json:"pr_url"`
	State  string `json:"state"`
}

// CreatePullRequest 使用官方 GitHub / GitLab / Gitea Go SDK 自动创建 Pull Request。
func (c *Client) CreatePullRequest(ctx context.Context, provider, repoURL, headBranch, baseBranch, title, body, token string) (*PRResult, error) {
	if strings.TrimSpace(token) == "" {
		return nil, fmt.Errorf("创建 PR 需要配置有效的 Git 访问令牌（PAT）")
	}
	scheme, host, owner, repo, err := parseRepoCoordinates(repoURL)
	if err != nil {
		return nil, err
	}
	if baseBranch == "" {
		baseBranch = "main"
	}
	prov := resolveGitProvider(provider, host)

	switch prov {
	case "github":
		gh := github.NewClient(nil).WithAuthToken(token)
		if host != "github.com" {
			base := fmt.Sprintf("%s://%s/api/v3/", scheme, host)
			if ghEnt, uerr := gh.WithEnterpriseURLs(base, base); uerr == nil {
				gh = ghEnt
			}
		}
		pr, _, err := gh.PullRequests.Create(ctx, owner, repo, &github.NewPullRequest{
			Title: new(title),
			Body:  new(body),
			Head:  new(headBranch),
			Base:  new(baseBranch),
		})
		if err != nil {
			return nil, fmt.Errorf("调用 GitHub SDK 创建 PR 失败: %w", err)
		}
		return &PRResult{
			Number: pr.GetNumber(),
			URL:    pr.GetHTMLURL(),
			State:  pr.GetState(),
		}, nil

	case "gitlab":
		gl, err := gitlab.NewClient(token, gitlab.WithBaseURL(fmt.Sprintf("%s://%s/api/v4", scheme, host)))
		if err != nil {
			return nil, fmt.Errorf("初始化 GitLab SDK 失败: %w", err)
		}
		mr, _, err := gl.MergeRequests.CreateMergeRequest(owner+"/"+repo, &gitlab.CreateMergeRequestOptions{
			Title:        new(title),
			Description:  new(body),
			SourceBranch: new(headBranch),
			TargetBranch: new(baseBranch),
		}, gitlab.WithContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("调用 GitLab SDK 创建 MR 失败: %w", err)
		}
		return &PRResult{
			Number: int(mr.IID),
			URL:    mr.WebURL,
			State:  mr.State,
		}, nil

	default: // gitea
		gt, err := gitea.NewClient(fmt.Sprintf("%s://%s", scheme, host), gitea.SetToken(token), gitea.SetContext(ctx))
		if err != nil {
			return nil, fmt.Errorf("初始化 Gitea SDK 失败: %w", err)
		}
		pr, _, err := gt.CreatePullRequest(owner, repo, gitea.CreatePullRequestOption{
			Head:  headBranch,
			Base:  baseBranch,
			Title: title,
			Body:  body,
		})
		if err != nil {
			return nil, fmt.Errorf("调用 Gitea SDK 创建 PR 失败: %w", err)
		}
		return &PRResult{
			Number: int(pr.Index),
			URL:    pr.HTMLURL,
			State:  string(pr.State),
		}, nil
	}
}

// MergePullRequest 使用官方 GitHub / GitLab / Gitea Go SDK 将已验收通过的 PR 自动合并至主分支。
func (c *Client) MergePullRequest(ctx context.Context, provider, repoURL string, prNumber int, token string) error {
	if prNumber <= 0 {
		return fmt.Errorf("无效的 PR 编号")
	}
	if strings.TrimSpace(token) == "" {
		return fmt.Errorf("合并 PR 需要配置 Git 访问令牌（PAT）")
	}
	scheme, host, owner, repo, err := parseRepoCoordinates(repoURL)
	if err != nil {
		return err
	}
	prov := resolveGitProvider(provider, host)

	switch prov {
	case "github":
		gh := github.NewClient(nil).WithAuthToken(token)
		if host != "github.com" {
			base := fmt.Sprintf("%s://%s/api/v3/", scheme, host)
			if ghEnt, uerr := gh.WithEnterpriseURLs(base, base); uerr == nil {
				gh = ghEnt
			}
		}
		_, _, err := gh.PullRequests.Merge(ctx, owner, repo, prNumber, "Merged after acceptance", &github.PullRequestOptions{
			MergeMethod: "squash",
		})
		if err != nil {
			return fmt.Errorf("调用 GitHub SDK 合并 PR 失败: %w", err)
		}
		return nil

	case "gitlab":
		gl, err := gitlab.NewClient(token, gitlab.WithBaseURL(fmt.Sprintf("%s://%s/api/v4", scheme, host)))
		if err != nil {
			return fmt.Errorf("初始化 GitLab SDK 失败: %w", err)
		}
		_, _, err = gl.MergeRequests.AcceptMergeRequest(owner+"/"+repo, int64(prNumber), &gitlab.AcceptMergeRequestOptions{
			Squash: new(true),
		}, gitlab.WithContext(ctx))
		if err != nil {
			return fmt.Errorf("调用 GitLab SDK 合并 MR 失败: %w", err)
		}
		return nil

	default: // gitea
		gt, err := gitea.NewClient(fmt.Sprintf("%s://%s", scheme, host), gitea.SetToken(token), gitea.SetContext(ctx))
		if err != nil {
			return fmt.Errorf("初始化 Gitea SDK 失败: %w", err)
		}
		_, _, err = gt.MergePullRequest(owner, repo, int64(prNumber), gitea.MergePullRequestOption{
			Style: gitea.MergeStyleSquash,
		})
		if err != nil {
			return fmt.Errorf("调用 Gitea SDK 合并 PR 失败: %w", err)
		}
		return nil
	}
}

// ExportDirectoryZip 将指定源码目录打包为 ZIP 归档写入目标 io.Writer（自动排除 .git 与 node_modules）。
func ExportDirectoryZip(srcDir string, w io.Writer) error {
	zw := zip.NewWriter(w)
	defer zw.Close()

	return filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" || name == ".next" {
				return filepath.SkipDir
			}
			return nil
		}
		// 跳过符号链接，避免把链接目标（可能是宿主机敏感文件）打进导出压缩包。
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		info, serr := f.Stat()
		if serr != nil || info.IsDir() {
			_ = f.Close()
			return nil
		}
		hdr, herr := zip.FileInfoHeader(info)
		if herr != nil {
			_ = f.Close()
			return herr
		}
		hdr.Name = rel
		hdr.Method = zip.Deflate
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = f.Close()
			return err
		}
		_, copyErr := io.Copy(fw, f)
		// 逐个文件及时关闭，避免大目录打包时同时持有大量文件句柄。
		_ = f.Close()
		return copyErr
	})
}

func resolveGitProvider(provider, host string) string {
	prov := strings.ToLower(strings.TrimSpace(provider))
	if prov != "" {
		return prov
	}
	switch {
	case strings.Contains(host, "github"):
		return "github"
	case strings.Contains(host, "gitlab"):
		return "gitlab"
	default:
		return "gitea"
	}
}

func parseRepoCoordinates(repoURL string) (scheme, host, owner, repo string, err error) {
	u, err := url.Parse(strings.TrimSpace(repoURL))
	if err != nil || u.Host == "" {
		return "", "", "", "", fmt.Errorf("无法解析 Git 仓库地址: %s", repoURL)
	}
	scheme = u.Scheme
	if scheme == "" {
		scheme = "https"
	}
	trimmed := strings.Trim(strings.TrimSuffix(u.Path, ".git"), "/")
	parts := strings.Split(trimmed, "/")
	if len(parts) < 2 {
		return "", "", "", "", fmt.Errorf("Git 仓库路径缺少 owner/repo: %s", repoURL)
	}
	return scheme, u.Host, parts[0], parts[1], nil
}
