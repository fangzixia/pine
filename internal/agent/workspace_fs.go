package agent

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"pine/internal/sandbox"
)

const deployWorkspaceFSName = "workspace_fs"

// deployWorkspaceFS 将控制面发布暂存目录适配为仅支持文件读写的 sandbox.Provider，
// 供 DeployAgent 复用 read_file / edit_file / write_file / find_files / grep_search 原语，
// 禁止直接执行宿主命令（命令执行统一经由 DeployAgent 的 run_target_cmd）。
type deployWorkspaceFS struct {
	rootDir string
}

func newDeployWorkspaceFS(rootDir string) *deployWorkspaceFS {
	return &deployWorkspaceFS{rootDir: filepath.Clean(rootDir)}
}

func (f *deployWorkspaceFS) Name() string { return deployWorkspaceFSName }

func (f *deployWorkspaceFS) Create(_ context.Context, _ sandbox.CreateSpec) (*sandbox.Instance, error) {
	return nil, fmt.Errorf("部署工作区仅支持文件访问，不支持创建沙箱")
}

func (f *deployWorkspaceFS) Exists(_ context.Context, _ string) (bool, error) {
	info, err := os.Stat(f.rootDir)
	return err == nil && info.IsDir(), nil
}

func (f *deployWorkspaceFS) Exec(_ context.Context, _ string, _ sandbox.ExecCmd, _ func(stream, chunk string)) (*sandbox.ExecResult, error) {
	return nil, fmt.Errorf("部署工作区不支持本地命令执行")
}

func (f *deployWorkspaceFS) ReadFile(_ context.Context, _, relPath string) ([]byte, error) {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relPath), "/"))
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(f.rootDir, filepath.FromSlash(safe)))
}

func (f *deployWorkspaceFS) WriteFile(_ context.Context, _, relPath string, data []byte) error {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relPath), "/"))
	if err != nil {
		return err
	}
	target := filepath.Join(f.rootDir, filepath.FromSlash(safe))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o644)
}

func (f *deployWorkspaceFS) ListFiles(_ context.Context, _, relDir string) ([]sandbox.FileEntry, error) {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relDir), "/"))
	if err != nil {
		return nil, err
	}
	root := filepath.Join(f.rootDir, filepath.FromSlash(safe))
	var entries []sandbox.FileEntry
	err = filepath.WalkDir(root, func(p string, de fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if de.IsDir() && (de.Name() == ".git" || de.Name() == "node_modules") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(f.rootDir, p)
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		var size int64
		if info, err := de.Info(); err == nil {
			size = info.Size()
		}
		entries = append(entries, sandbox.FileEntry{Path: rel, IsDir: de.IsDir(), Size: size})
		return nil
	})
	return entries, err
}

func (f *deployWorkspaceFS) StartApp(_ context.Context, _ string, _ sandbox.StartAppSpec) (string, error) {
	return "", fmt.Errorf("部署工作区不支持启动预览应用")
}

func (f *deployWorkspaceFS) Destroy(_ context.Context, _ string) error {
	return nil
}
