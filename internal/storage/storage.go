// Package storage 统一管理平台业务持久化数据根目录及其子目录布局（托管仓库、已发布应用、验收产物、沙箱工作区），
// 消除生产业务数据落入操作系统临时目录的问题，并保证按组织隔离与路径穿越防护。
// 根目录优先读取环境变量 PINE_DATA_DIR；未设置时 Unix 使用 /var/lib/pine，
// Windows 使用 %ProgramData%\Pine，若默认位置不可创建或不可写则回退到用户主目录下的 .pine。
package storage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	// EnvDataDir 是显式指定持久化数据根目录的环境变量名。
	EnvDataDir = "PINE_DATA_DIR"
	// ManagedRepoScheme 是平台托管仓库在数据库中持久化的跨平台逻辑地址前缀。
	ManagedRepoScheme = "managed://"
	// defaultUnixRoot 是 Unix 系统上未显式配置时的稳定持久化根目录。
	defaultUnixRoot = "/var/lib/pine"

	dirRepositories = "repositories"
	dirLiveApps     = "live-apps"
	dirArtifacts    = "artifacts"
	dirExports      = "exports"
	dirWork         = "work"
	dirPreviews     = "previews"
	dirDeploys      = "deploys"
)

var (
	orgIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	slugPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	objectIDRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,127}$`)
)

// Root 返回持久化数据根目录绝对路径：优先 PINE_DATA_DIR，其次平台稳定默认目录，
// 默认目录不可创建或不可写时回退到用户主目录下的 .pine。
// ctx 按 I/O 函数约定置于首参：文件系统探测不支持上下文取消，仅在上下文已取消时跳过平台目录探测直接回退。
func Root(ctx context.Context) string {
	if ctx == nil {
		ctx = context.Background()
	}
	if v := strings.TrimSpace(os.Getenv(EnvDataDir)); v != "" {
		if abs, err := filepath.Abs(filepath.Clean(v)); err == nil {
			return abs
		}
		return filepath.Clean(v)
	}
	if ctx.Err() != nil {
		return homeFallback()
	}
	return defaultRoot()
}

func defaultRoot() string {
	if runtime.GOOS == "windows" {
		if programData := strings.TrimSpace(os.Getenv("ProgramData")); programData != "" {
			candidate := filepath.Join(programData, "Pine")
			if dirUsable(candidate) {
				return candidate
			}
		}
		return homeFallback()
	}
	if dirUsable(defaultUnixRoot) {
		return defaultUnixRoot
	}
	return homeFallback()
}

func homeFallback() string {
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".pine")
	}
	// 极端情况下（无法解析用户主目录）退化为当前工作目录下的相对目录，仍不落入系统临时目录。
	if abs, err := filepath.Abs(".pine"); err == nil {
		return abs
	}
	return ".pine"
}

// rootDir 供子目录路径派生函数使用：这些函数只做同步路径拼接（根目录已在启动时由 Ensure 校验），
// 不具备请求级可取消 I/O 语义，因此以 background 上下文解析根目录。
func rootDir() string {
	return Root(context.Background())
}

// dirUsable 判断目录是否真实可用：不存在时尝试创建；无论新建还是已存在都执行一次可写探测。
func dirUsable(dir string) bool {
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return false
		}
	} else if err := os.MkdirAll(dir, 0o750); err != nil {
		return false
	}
	probe, err := os.CreateTemp(dir, ".pine-write-probe-*")
	if err != nil {
		return false
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return true
}

// RepositoriesDir 返回零配置全托管项目的 Git 仓库根目录：<root>/repositories。
func RepositoriesDir() string {
	return filepath.Join(rootDir(), dirRepositories)
}

// LiveAppsDir 返回平台已发布静态应用的托管根目录：<root>/live-apps。
func LiveAppsDir() string {
	return filepath.Join(rootDir(), dirLiveApps)
}

// ArtifactsDir 返回验收截图与产物根目录：<root>/artifacts。
func ArtifactsDir() string {
	return filepath.Join(rootDir(), dirArtifacts)
}

// ExportsDir 返回项目临时导出归档根目录：<root>/exports。
func ExportsDir() string {
	return filepath.Join(rootDir(), dirExports)
}

// WorkDir 返回预览检出与发布暂存根目录：<root>/work。
func WorkDir() string {
	return filepath.Join(rootDir(), dirWork)
}

// Ensure 创建持久化根目录及一级子目录，并通过写探测验证根目录确实可写。
func Ensure(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("初始化持久化数据目录已取消: %w", err)
	}
	root := Root(ctx)
	dirs := []string{
		root,
		filepath.Join(root, dirRepositories),
		filepath.Join(root, dirLiveApps),
		filepath.Join(root, dirArtifacts),
		filepath.Join(root, dirExports),
		filepath.Join(root, dirWork),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("创建持久化数据目录 %s 失败: %w", dir, err)
		}
	}
	probe, err := os.CreateTemp(root, ".pine-write-probe-*")
	if err != nil {
		return fmt.Errorf("持久化数据目录 %s 不可写: %w", root, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return nil
}

// ValidOrgID 校验组织标识是否可安全用作目录段。
func ValidOrgID(orgID string) bool {
	return orgIDPattern.MatchString(strings.TrimSpace(orgID))
}

// ValidSlug 校验项目标识（slug）是否可安全用作目录段。
func ValidSlug(slug string) bool {
	return slugPattern.MatchString(strings.TrimSpace(slug))
}

// ValidObjectID 校验需求 ID、沙箱 ID、任务 ID 等对象标识是否可安全用作目录段。
func ValidObjectID(id string) bool {
	return objectIDRe.MatchString(strings.TrimSpace(id))
}

// OrgDir 返回 base 下按组织隔离的子目录，要求组织标识合法且结果不得越出 base。
func OrgDir(base, orgID string) (string, error) {
	base = strings.TrimSpace(base)
	orgID = strings.TrimSpace(orgID)
	if base == "" {
		return "", fmt.Errorf("存储根目录不能为空")
	}
	if !ValidOrgID(orgID) {
		return "", fmt.Errorf("组织标识不合法，拒绝创建目录")
	}
	return safeJoin(base, orgID)
}

// ManagedRepoRef 返回平台托管仓库的跨平台逻辑标识（managed://<orgID>/<slug>），
// 避免在数据库中持久化宿主机操作系统相关的绝对路径。
func ManagedRepoRef(orgID, slug string) string {
	return ManagedRepoScheme + strings.TrimSpace(orgID) + "/" + strings.TrimSpace(slug)
}

// IsManagedRepoRef 判断地址是否为平台托管仓库的逻辑标识（managed://...）。
func IsManagedRepoRef(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), ManagedRepoScheme)
}

// RepositoryDir 返回按租户隔离的托管仓库目录：<root>/repositories/<orgID>/<slug>。
func RepositoryDir(orgID, slug string) (string, error) {
	return RepositoryDirIn(RepositoriesDir(), orgID, slug)
}

// ResolveManagedRepoDir 解析平台托管项目的本地 Git 仓库绝对路径，并校验该仓库已初始化（存在 .git 目录）。
// 托管仓库路径始终由当前 PINE_DATA_DIR 与 (orgID, slug) 动态推导，不依赖数据库中可能过时的宿主机路径。
func ResolveManagedRepoDir(orgID, slug string) (string, error) {
	dir, err := RepositoryDir(orgID, slug)
	if err != nil {
		return "", fmt.Errorf("解析托管仓库路径失败: %w", err)
	}
	st, serr := os.Stat(filepath.Join(dir, ".git"))
	if serr != nil || !st.IsDir() {
		return "", fmt.Errorf("平台托管仓库目录不存在或未初始化（%s）：如已切换运行环境或变更 PINE_DATA_DIR，请将原托管仓库数据迁移至当前存储根目录", dir)
	}
	return dir, nil
}

// RepositoryDirIn 返回指定仓库根目录 baseDir 下按租户隔离的托管仓库目录：<baseDir>/<orgID>/<slug>。
// orgID 与 slug（为空时默认 app）都必须通过安全目录段校验，杜绝路径穿越与跨租户覆盖。
func RepositoryDirIn(baseDir, orgID, slug string) (string, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		slug = "app"
	}
	if !ValidSlug(slug) {
		return "", fmt.Errorf("项目标识（slug）不合法，拒绝创建托管仓库目录")
	}
	orgDir, err := OrgDir(baseDir, orgID)
	if err != nil {
		return "", err
	}
	return safeJoin(orgDir, slug)
}

// LiveAppDir 返回按租户隔离的已发布静态应用目录：<root>/live-apps/<orgID>/<slug>。
func LiveAppDir(orgID, slug string) (string, bool) {
	slug = strings.TrimSpace(slug)
	if !ValidSlug(slug) {
		return "", false
	}
	orgDir, err := OrgDir(LiveAppsDir(), orgID)
	if err != nil {
		return "", false
	}
	dir, err := safeJoin(orgDir, slug)
	if err != nil {
		return "", false
	}
	return dir, true
}

// ArtifactDir 返回按租户隔离的验收产物目录：<root>/artifacts/<orgID>。
func ArtifactDir(orgID string) (string, error) {
	return OrgDir(ArtifactsDir(), orgID)
}

// ExportDir 返回按租户隔离的项目临时导出归档目录：<root>/exports/<orgID>。
func ExportDir(orgID string) (string, error) {
	return OrgDir(ExportsDir(), orgID)
}

// PreviewDir 返回按租户隔离的需求静态预览源码检出目录：<root>/work/<orgID>/previews/<requirementID>。
func PreviewDir(orgID, requirementID string) (string, error) {
	requirementID = strings.TrimSpace(requirementID)
	if !ValidObjectID(requirementID) {
		return "", fmt.Errorf("需求标识不合法，拒绝解析预览目录")
	}
	orgWork, err := OrgDir(WorkDir(), orgID)
	if err != nil {
		return "", err
	}
	return safeJoin(filepath.Join(orgWork, dirPreviews), requirementID)
}

// DeployDir 返回按租户隔离的发布任务源码检出目录：<root>/work/<orgID>/deploys/<jobID>。
func DeployDir(orgID, jobID string) (string, error) {
	jobID = strings.TrimSpace(jobID)
	if !ValidObjectID(jobID) {
		return "", fmt.Errorf("任务标识不合法，拒绝解析发布目录")
	}
	orgWork, err := OrgDir(WorkDir(), orgID)
	if err != nil {
		return "", err
	}
	return safeJoin(filepath.Join(orgWork, dirDeploys), jobID)
}

// OrgWorkDir 返回指定组织的临时工作目录根：<root>/work/<orgID>，便于组织清理与磁盘统计。
func OrgWorkDir(orgID string) (string, error) {
	return OrgDir(WorkDir(), orgID)
}

// safeJoin 将单个已校验的路径段拼接到 base 下，并再次确认结果不越出 base。
func safeJoin(base, segment string) (string, error) {
	base = filepath.Clean(base)
	joined := filepath.Join(base, segment)
	rel, err := filepath.Rel(base, joined)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("目录路径越界，拒绝使用")
	}
	return joined, nil
}
