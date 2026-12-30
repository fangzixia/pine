package testgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"pine/internal/sandbox"
)

// workspaceFS 统一封装工作区文件访问：优先读取宿主机直挂目录（local 驱动），
// 当工作区位于隔离容器内（docker 驱动，workDir 为容器内 /workspace）时自动通过沙箱接口读取，
// 消除门禁检查与产物扫描对宿主机路径的隐式假设。
type workspaceFS struct {
	ctx          context.Context
	workDir      string
	sbx          sandbox.Provider
	sbxID        string
	hostReadable bool

	listOnce sync.Once
	entries  []sandbox.FileEntry
}

func newWorkspaceFS(ctx context.Context, workDir string, sbx sandbox.Provider, sbxID string) *workspaceFS {
	if ctx == nil {
		ctx = context.Background()
	}
	hostOK := false
	if strings.TrimSpace(workDir) != "" {
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			hostOK = true
		}
	}
	return &workspaceFS{
		ctx:          ctx,
		workDir:      workDir,
		sbx:          sbx,
		sbxID:        strings.TrimSpace(sbxID),
		hostReadable: hostOK,
	}
}

func (w *workspaceFS) available() bool {
	return w.hostReadable || (w.sbx != nil && w.sbxID != "")
}

func (w *workspaceFS) listContainerEntries() []sandbox.FileEntry {
	w.listOnce.Do(func() {
		if w.sbx == nil || w.sbxID == "" {
			return
		}
		entries, err := w.sbx.ListFiles(w.ctx, w.sbxID, ".")
		if err != nil {
			return
		}
		w.entries = entries
	})
	return w.entries
}

func (w *workspaceFS) readFile(rel string) ([]byte, error) {
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./")
	if w.hostReadable {
		return os.ReadFile(filepath.Join(w.workDir, filepath.FromSlash(cleanRel)))
	}
	if w.sbx != nil && w.sbxID != "" {
		return w.sbx.ReadFile(w.ctx, w.sbxID, cleanRel)
	}
	return nil, os.ErrNotExist
}

func (w *workspaceFS) fileSHA256(rel string) (string, error) {
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./")
	if w.hostReadable {
		return fileSHA256(filepath.Join(w.workDir, filepath.FromSlash(cleanRel)))
	}
	data, err := w.readFile(cleanRel)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (w *workspaceFS) dirExists(rel string) bool {
	cleanRel := strings.Trim(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./"), "/")
	if w.hostReadable {
		info, err := os.Stat(filepath.Join(w.workDir, filepath.FromSlash(cleanRel)))
		return err == nil && info.IsDir()
	}
	if w.sbx == nil || w.sbxID == "" {
		return false
	}
	prefix := cleanRel + "/"
	for _, e := range w.listContainerEntries() {
		p := strings.Trim(strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./"), "/")
		if (p == cleanRel && e.IsDir) || strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func (w *workspaceFS) fileSize(rel string) (int64, bool) {
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./")
	if w.hostReadable {
		info, err := os.Stat(filepath.Join(w.workDir, filepath.FromSlash(cleanRel)))
		if err != nil || info.IsDir() {
			return 0, false
		}
		return info.Size(), true
	}
	if w.sbx == nil || w.sbxID == "" {
		return 0, false
	}
	for _, e := range w.listContainerEntries() {
		p := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
		if p == cleanRel && !e.IsDir && e.Size > 0 {
			return e.Size, true
		}
	}
	data, err := w.readFile(cleanRel)
	if err != nil {
		return 0, false
	}
	return int64(len(data)), true
}

func (w *workspaceFS) hasFileWithSuffix(suffixes ...string) bool {
	if w.hostReadable {
		return hasFileWithSuffix(w.workDir, suffixes...)
	}
	for _, e := range w.listContainerEntries() {
		if e.IsDir {
			continue
		}
		lower := strings.ToLower(e.Path)
		for _, suf := range suffixes {
			if strings.HasSuffix(lower, strings.ToLower(suf)) {
				return true
			}
		}
	}
	return false
}

// readHead 读取文件前 n 字节用于魔数头校验；容器内通过 head -c 避免拉取超大安装包全文。
func (w *workspaceFS) readHead(rel string, n int) ([]byte, error) {
	cleanRel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "./")
	if w.hostReadable {
		f, err := os.Open(filepath.Join(w.workDir, filepath.FromSlash(cleanRel)))
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		buf := make([]byte, n)
		got, err := io.ReadFull(f, buf)
		if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
			return nil, err
		}
		return buf[:got], nil
	}
	if w.sbx == nil || w.sbxID == "" {
		return nil, os.ErrNotExist
	}
	safe, err := sandbox.SafeRelPath(cleanRel)
	if err != nil {
		return nil, err
	}
	quoted := "'" + strings.ReplaceAll(safe, "'", `'\''`) + "'"
	res, err := w.sbx.Exec(w.ctx, w.sbxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("head -c %d -- %s", n, quoted),
	}, nil)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("读取容器文件头失败: %s", strings.TrimSpace(res.Stderr))
	}
	return []byte(res.Stdout), nil
}

// statContainerFileSize 在 ListFiles 未返回字节数（如 BusyBox find）时按单文件补充读取大小。
func (w *workspaceFS) statContainerFileSize(rel string) int64 {
	if w.sbx == nil || w.sbxID == "" {
		return 0
	}
	safe, err := sandbox.SafeRelPath(rel)
	if err != nil {
		return 0
	}
	quoted := "'" + strings.ReplaceAll(safe, "'", `'\''`) + "'"
	res, err := w.sbx.Exec(w.ctx, w.sbxID, sandbox.ExecCmd{
		Command: "wc -c < " + quoted,
	}, nil)
	if err != nil || res.ExitCode != 0 {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(res.Stdout), 10, 64)
	return n
}
