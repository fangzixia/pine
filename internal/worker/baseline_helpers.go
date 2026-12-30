// Git 基线提交解析与基线文件哈希采集辅助函数。
package worker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/sandbox"
)

const (
	// maxBaselineFiles 是单仓库从基线提交提取哈希的基线文件数上限，避免异常仓库拖慢门禁。
	maxBaselineFiles = 200
	// maxBaselineBlobBytes 是单个基线文件内容上限，超过时放弃哈希校验并退回路径规则。
	maxBaselineBlobBytes = 4 << 20
	// baselineGitTimeout 是单个仓库基线哈希提取的总超时。
	baselineGitTimeout = 45 * time.Second
)

// baselineCommitSHARe 限定需求记录的基线提交只能是十六进制提交号，避免把任意引用拼入 git 命令。
var baselineCommitSHARe = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

// collectBaselineHashes 从可信 Git 基线读取受保护 tests/baseline/ 文件内容并计算 SHA-256（相对工作目录路径 → hex）。
//
// 可信边界：只读取 git 对象库中“基线提交”的内容，绝不读取当前工作区文件（工作区可能已被编码智能体修改）；
// 基线提交优先取需求记录 BaseCommitSHA，其次取克隆时拉取的远端默认分支跟踪引用，不使用本次需求新产生的提交。
// 任一仓库无法确定可信基线（非 Git 仓库、空仓库、无 BaseCommitSHA 且无默认分支跟踪引用、命令失败）时跳过该仓库并写日志；
// 全部仓库都无法获得可信基线时返回 nil，由门禁退回路径规则检查。
func (w *Worker) collectBaselineHashes(
	ctx context.Context,
	sbx sandbox.Provider,
	sbxID, workDir string,
	proj domain.Project,
	req domain.Requirement,
	logFn func(kind, text string),
) map[string]string {
	if sbx == nil || strings.TrimSpace(sbxID) == "" || strings.TrimSpace(workDir) == "" {
		return nil
	}
	if logFn == nil {
		logFn = func(string, string) {}
	}
	scopes := baselineReposcopes(proj)
	hashes := make(map[string]string)
	for _, scope := range scopes {
		repoHashes, err := collectRepoBaselineHashes(ctx, sbx, sbxID, workDir, scope, proj, req)
		if err != nil {
			label := strings.TrimSuffix(scope, "/")
			if label == "" {
				label = "工作目录根"
			}
			logFn("info", fmt.Sprintf("⚠️ 未能从可信 Git 基线提取 [%s] 的 tests/baseline 哈希（%v），该仓库基线保护退回路径规则", label, err))
			continue
		}
		maps.Copy(hashes, repoHashes)
	}
	if len(hashes) == 0 {
		logFn("info", "未获得可信基线文件哈希，基线保护退回路径规则检查（仅拦截路径改动，无法校验内容篡改）")
		return nil
	}
	logFn("info", fmt.Sprintf("已从可信 Git 基线提取 %d 个受保护基线文件哈希，门禁将同时校验文件内容是否被篡改", len(hashes)))
	return hashes
}

// baselineReposcopes 返回需要检查基线哈希的仓库挂载子目录列表；未配置仓库时检查工作目录根（空串）。
func baselineReposcopes(proj domain.Project) []string {
	if len(proj.Repositories) == 0 {
		return []string{""}
	}
	scopes := make([]string, 0, len(proj.Repositories))
	seen := make(map[string]struct{}, len(proj.Repositories))
	for _, repo := range proj.Repositories {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if _, dup := seen[mp]; dup {
			continue
		}
		seen[mp] = struct{}{}
		scopes = append(scopes, mp)
	}
	return scopes
}

// baselineGit 封装在沙箱仓库目录执行只读 git 查询的能力。
// local 驱动的仓库位于宿主目录，直接调用宿主 git（二进制安全、不经过 PowerShell 文本转码）；
// docker/cloud 驱动通过 sbx.Exec 在容器内执行 sh 命令，文件内容经 base64 回传避免终端编码破坏字节。
type baselineGit struct {
	sbx     sandbox.Provider
	sbxID   string
	repoDir string
}

// run 执行只读 git 子命令并返回标准输出字节；失败时携带退出码与截断后的标准错误。
func (g baselineGit) run(ctx context.Context, args ...string) ([]byte, error) {
	if g.sbx.Name() == "local" {
		fullArgs := append([]string{"-C", g.repoDir, "-c", "core.quotepath=false"}, args...)
		cmd := exec.CommandContext(ctx, "git", fullArgs...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			detail := strings.TrimSpace(stderr.String())
			if detail == "" {
				detail = err.Error()
			}
			return nil, fmt.Errorf("git %s 执行失败: %s", args[0], truncateLogText(detail, 300))
		}
		return stdout.Bytes(), nil
	}

	parts := make([]string, 0, len(args)+4)
	parts = append(parts, "git", "-C", shellQuote(g.repoDir), "-c", "core.quotepath=false")
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := g.sbx.Exec(cmdCtx, g.sbxID, sandbox.ExecCmd{Command: strings.Join(parts, " "), Timeout: 20 * time.Second}, nil)
	if err != nil {
		return nil, fmt.Errorf("沙箱内执行 git %s 失败: %w", args[0], err)
	}
	if res == nil || res.ExitCode != 0 {
		detail := ""
		if res != nil {
			detail = strings.TrimSpace(res.Stderr)
			if detail == "" {
				detail = strings.TrimSpace(res.Stdout)
			}
		}
		if detail == "" {
			detail = "未知错误"
		}
		return nil, fmt.Errorf("git %s 退出码非 0: %s", args[0], truncateLogText(detail, 300))
	}
	return []byte(res.Stdout), nil
}

// blob 读取基线提交中指定文件（spec 形如 <commit>:<path>）的原始字节。
func (g baselineGit) blob(ctx context.Context, spec string) ([]byte, error) {
	if g.sbx.Name() == "local" {
		return g.run(ctx, "cat-file", "blob", spec)
	}
	// 容器内先校验对象存在（避免管道吞掉 git 退出码），再以 base64 输出保证任意字节安全回传。
	base := []string{"git", "-C", shellQuote(g.repoDir)}
	cmd := strings.Join(base, " ") + " cat-file -e " + shellQuote(spec) +
		" && " + strings.Join(base, " ") + " cat-file blob " + shellQuote(spec) + " | base64"
	cmdCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := g.sbx.Exec(cmdCtx, g.sbxID, sandbox.ExecCmd{Command: cmd, Timeout: 20 * time.Second}, nil)
	if err != nil {
		return nil, fmt.Errorf("沙箱内读取基线文件 %s 失败: %w", spec, err)
	}
	if res == nil || res.ExitCode != 0 {
		detail := ""
		if res != nil {
			detail = strings.TrimSpace(res.Stderr)
		}
		if detail == "" {
			detail = "退出码非 0"
		}
		return nil, fmt.Errorf("读取基线文件 %s 失败: %s", spec, truncateLogText(detail, 200))
	}
	compact := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		}
		return r
	}, res.Stdout)
	raw, derr := base64.StdEncoding.DecodeString(compact)
	if derr != nil {
		return nil, fmt.Errorf("解码基线文件 %s 内容失败: %w", spec, derr)
	}
	return raw, nil
}

// collectRepoBaselineHashes 计算单个仓库挂载子目录在可信基线提交中的 tests/baseline 文件哈希。
func collectRepoBaselineHashes(
	ctx context.Context,
	sbx sandbox.Provider,
	sbxID, workDir, scope string,
	proj domain.Project,
	req domain.Requirement,
) (map[string]string, error) {
	repoDir := baselineRepoDir(sbx, workDir, scope)
	if sbx.Name() == "local" {
		if info, err := os.Stat(repoDir); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("本地仓库目录不存在: %s", repoDir)
		}
	}
	repoCtx, cancel := context.WithTimeout(ctx, baselineGitTimeout)
	defer cancel()
	g := baselineGit{sbx: sbx, sbxID: sbxID, repoDir: repoDir}

	sha, err := resolveBaselineCommit(repoCtx, g, proj, req)
	if err != nil {
		return nil, err
	}
	out, err := g.run(repoCtx, "ls-tree", "-r", "--name-only", sha, "--", "tests/baseline")
	if err != nil {
		return nil, fmt.Errorf("列出基线提交 %s 的 tests/baseline 失败: %w", shortSHA(sha), err)
	}
	hashes := make(map[string]string)
	count := 0
	for rawLine := range strings.SplitSeq(string(out), "\n") {
		rel := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if rel == "" {
			continue
		}
		if strings.ContainsAny(rel, "\x00\r\n") {
			return nil, fmt.Errorf("基线提交包含无法安全处理的文件路径")
		}
		count++
		if count > maxBaselineFiles {
			return nil, fmt.Errorf("基线提交的 tests/baseline 文件数超过上限 %d", maxBaselineFiles)
		}
		content, berr := g.blob(repoCtx, sha+":"+rel)
		if berr != nil {
			return nil, berr
		}
		if len(content) > maxBaselineBlobBytes {
			return nil, fmt.Errorf("基线文件 %s 超过大小上限 %d 字节", rel, maxBaselineBlobBytes)
		}
		key := path.Clean(rel)
		if scope != "" {
			key = path.Join(scope, key)
		}
		sum := sha256.Sum256(content)
		hashes[key] = hex.EncodeToString(sum[:])
	}
	if len(hashes) == 0 {
		return nil, fmt.Errorf("基线提交 %s 中不存在 tests/baseline 受保护文件", shortSHA(sha))
	}
	return hashes, nil
}

// baselineRepoDir 返回仓库在宿主或容器内的目录路径。
func baselineRepoDir(sbx sandbox.Provider, workDir, scope string) string {
	if sbx.Name() == "local" {
		if scope == "" {
			return workDir
		}
		return filepath.Join(workDir, filepath.FromSlash(scope))
	}
	base := strings.ReplaceAll(strings.TrimSpace(workDir), "\\", "/")
	if scope == "" {
		return base
	}
	return path.Join(base, scope)
}

// resolveBaselineCommit 解析可信基线提交，返回完整提交 SHA。
// 候选顺序：需求 BaseCommitSHA → 远端 origin 默认分支跟踪引用 → 本地默认分支引用（仅当默认分支不同于需求分支，
// 避免默认分支就是工作分支时读到本轮新提交）；并校验为真实 commit 对象。
func resolveBaselineCommit(ctx context.Context, g baselineGit, proj domain.Project, req domain.Requirement) (string, error) {
	var candidates []string
	if raw := strings.TrimSpace(req.BaseCommitSHA); raw != "" {
		if !baselineCommitSHARe.MatchString(raw) {
			return "", fmt.Errorf("需求记录的基线提交 %q 不是合法提交号", truncateLogText(raw, 64))
		}
		candidates = append(candidates, raw)
	}
	defBranch := strings.TrimSpace(proj.DefaultBranch)
	if defBranch == "" {
		defBranch = "main"
	}
	if isSafeGitBranchName(defBranch) {
		candidates = append(candidates, "refs/remotes/origin/"+defBranch)
		if strings.TrimSpace(req.BranchName) != defBranch {
			candidates = append(candidates, "refs/heads/"+defBranch)
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("无可用基线引用")
	}
	for _, ref := range candidates {
		out, err := g.run(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
		if err != nil {
			continue
		}
		if sha := strings.TrimSpace(string(out)); baselineCommitSHARe.MatchString(sha) {
			return sha, nil
		}
	}
	return "", fmt.Errorf("未找到可信基线提交（已尝试 %s）", strings.Join(candidates, "、"))
}

// isSafeGitBranchName 校验分支名仅包含常见合法字符且无路径穿越或选项注入风险。
func isSafeGitBranchName(branch string) bool {
	if branch == "" || strings.HasPrefix(branch, "-") || strings.Contains(branch, "..") ||
		strings.HasPrefix(branch, "/") || strings.HasSuffix(branch, "/") {
		return false
	}
	for _, r := range branch {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '/', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}

// shortSHA 截取提交号前 8 位用于日志与错误信息展示。
func shortSHA(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// truncateLogText 将文本按字符数截断并追加省略号，避免日志与错误信息过长。
func truncateLogText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
