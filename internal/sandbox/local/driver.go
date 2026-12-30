// Package local 实现开发期本机隔离目录沙箱驱动，支持在无 Docker 的环境下执行命令、文件读写与动态端口预览。
package local

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"pine/internal/sandbox"
)

// streamWriter 在缓存完整输出的同时实时回调增量分片，避免长耗时命令执行期无输出。
type streamWriter struct {
	mu       sync.Mutex
	stream   string
	buf      bytes.Buffer
	maxBytes int
	onOutput func(stream, chunk string)
}

func (w *streamWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	if w.maxBytes <= 0 || w.buf.Len() < w.maxBytes {
		remain := len(p)
		if w.maxBytes > 0 && w.buf.Len()+remain > w.maxBytes {
			remain = w.maxBytes - w.buf.Len()
		}
		if remain > 0 {
			w.buf.Write(p[:remain])
		}
	}
	cb := w.onOutput
	stream := w.stream
	w.mu.Unlock()
	if cb != nil && len(p) > 0 {
		cb(stream, string(p))
	}
	return len(p), nil
}

func (w *streamWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type localInstance struct {
	meta    sandbox.Instance
	appCmd  *exec.Cmd
	appPort int
}

// Driver 实现基于本机独立工作目录与动态端口的开发期沙箱。
type Driver struct {
	rootDir   string
	mu        sync.Mutex
	instances map[string]*localInstance
}

// NewDriver 创建本机沙箱驱动。
func NewDriver(rootDir string) *Driver {
	return &Driver{
		rootDir:   rootDir,
		instances: make(map[string]*localInstance),
	}
}

// Name 返回驱动标识。
func (d *Driver) Name() string { return "local" }

// WorkDir 返回指定本机沙箱实例的工作目录；实例尚未加载但磁盘目录仍存在时同样返回真实路径。
func (d *Driver) WorkDir(id string) (string, bool) {
	workDir, err := d.sandboxDir(id)
	if err != nil {
		return "", false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if inst, ok := d.instances[id]; ok && inst.meta.WorkDir != "" {
		return inst.meta.WorkDir, true
	}
	if info, statErr := os.Stat(workDir); statErr == nil && info.IsDir() {
		return workDir, true
	}
	return "", false
}

// sandboxDir 将沙箱标识安全拼接到根目录下：标识必须是单一合法路径段且结果不得越出根目录，杜绝路径穿越。
func (d *Driver) sandboxDir(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || filepath.IsAbs(id) || filepath.VolumeName(id) != "" {
		return "", fmt.Errorf("非法沙箱标识: %q", id)
	}
	base := filepath.Clean(d.rootDir)
	workDir := filepath.Join(base, id)
	rel, err := filepath.Rel(base, workDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("沙箱工作目录越界，拒绝使用")
	}
	return workDir, nil
}

// Create 为目标需求创建独立工作目录。
func (d *Driver) Create(_ context.Context, spec sandbox.CreateSpec) (*sandbox.Instance, error) {
	workDir, err := d.sandboxDir(spec.SandboxID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建本机沙箱目录失败: %w", err)
	}
	inst := sandbox.Instance{
		ID:         spec.SandboxID,
		Driver:     d.Name(),
		ExternalID: spec.SandboxID,
		WorkDir:    workDir,
		Status:     "running",
		StartedAt:  time.Now(),
	}
	d.mu.Lock()
	d.instances[spec.SandboxID] = &localInstance{meta: inst}
	d.mu.Unlock()
	return &inst, nil
}

// Exists 检查本机沙箱实例及工作目录是否仍然存活。
func (d *Driver) Exists(_ context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	d.mu.Lock()
	inst, ok := d.instances[id]
	d.mu.Unlock()
	if !ok {
		// 兼容服务重启后同目录仍存在的情况：若磁盘目录存在则重新挂载实例。
		workDir, dirErr := d.sandboxDir(id)
		if dirErr != nil {
			return false, nil
		}
		if info, err := os.Stat(workDir); err == nil && info.IsDir() {
			d.mu.Lock()
			d.instances[id] = &localInstance{
				meta: sandbox.Instance{
					ID:         id,
					Driver:     d.Name(),
					ExternalID: id,
					WorkDir:    workDir,
					Status:     "running",
					StartedAt:  time.Now(),
				},
			}
			d.mu.Unlock()
			return true, nil
		}
		return false, nil
	}
	info, err := os.Stat(inst.meta.WorkDir)
	return err == nil && info.IsDir(), nil
}

// Exec 在沙箱工作目录内执行命令并实时回调输出。
func (d *Driver) Exec(ctx context.Context, id string, cmdSpec sandbox.ExecCmd, onOutput func(stream, chunk string)) (*sandbox.ExecResult, error) {
	inst, err := d.get(id)
	if err != nil {
		return nil, err
	}
	timeout := cmdSpec.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "powershell", "-NoProfile", "-Command", cmdSpec.Command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", cmdSpec.Command)
	}
	configureCmdProcessGroup(cmd)
	// 取消或超时时终止整棵进程树，并设置 WaitDelay 上限，防止后台子进程继承管道句柄导致 cmd.Run 永久阻塞。
	cmd.Cancel = func() error { return killProcessTree(cmd) }
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = inst.meta.WorkDir
	if wd := strings.TrimSpace(cmdSpec.WorkDir); wd != "" {
		safeWD, wdErr := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(wd), "/"))
		if wdErr != nil {
			return nil, fmt.Errorf("非法的命令工作目录: %w", wdErr)
		}
		cmd.Dir = filepath.Join(inst.meta.WorkDir, filepath.FromSlash(safeWD))
	}
	env := sanitizedEnviron()
	for k, v := range cmdSpec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	stdout := &streamWriter{stream: "stdout", onOutput: onOutput}
	stderr := &streamWriter{stream: "stderr", onOutput: onOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	start := time.Now()
	runErr := cmd.Run()
	dur := time.Since(start)

	exitCode := 0
	stderrText := stderr.String()
	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			timeoutHint := fmt.Sprintf("命令执行超时（上限 %s），已强制终止进程树", timeout)
			if stderrText != "" {
				stderrText += "\n" + timeoutHint
			} else {
				stderrText = timeoutHint
			}
		}
	}
	res := &sandbox.ExecResult{
		ExitCode: exitCode,
		Stdout:   stdout.String(),
		Stderr:   stderrText,
		Duration: dur,
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	return res, nil
}

// ReadFile 读取沙箱内指定相对路径的文件内容。
func (d *Driver) ReadFile(_ context.Context, id, relPath string) ([]byte, error) {
	inst, err := d.get(id)
	if err != nil {
		return nil, err
	}
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relPath), "/"))
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(inst.meta.WorkDir, filepath.FromSlash(safe)))
}

// WriteFile 将内容写入沙箱内指定相对路径。
func (d *Driver) WriteFile(_ context.Context, id, relPath string, data []byte) error {
	inst, err := d.get(id)
	if err != nil {
		return err
	}
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relPath), "/"))
	if err != nil {
		return err
	}
	target := filepath.Join(inst.meta.WorkDir, filepath.FromSlash(safe))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o644)
}

// ListFiles 列出沙箱工作目录内的文件清单。
func (d *Driver) ListFiles(_ context.Context, id, relDir string) ([]sandbox.FileEntry, error) {
	inst, err := d.get(id)
	if err != nil {
		return nil, err
	}
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(filepath.ToSlash(relDir), "/"))
	if err != nil {
		return nil, err
	}
	root := filepath.Join(inst.meta.WorkDir, filepath.FromSlash(safe))
	var entries []sandbox.FileEntry
	err = filepath.WalkDir(root, func(p string, de fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if de.IsDir() && (de.Name() == ".git" || de.Name() == "node_modules") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(inst.meta.WorkDir, p)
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

// StartApp 分配本机空闲端口并启动常驻预览服务。
// 预览进程生命周期独立于单次启动调用的短超时 ctx（与 Docker 驱动 Detach 语义保持一致），
// 由 Destroy 或下次 StartApp 显式终止，避免调用方 cancelRun 后立即误杀刚启动的服务。
func (d *Driver) StartApp(ctx context.Context, id string, spec sandbox.StartAppSpec) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	inst, err := d.get(id)
	if err != nil {
		return "", err
	}
	port, err := pickFreePort()
	if err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-Command", spec.StartCmd)
	} else {
		cmd = exec.Command("sh", "-c", spec.StartCmd)
	}
	configureCmdProcessGroup(cmd)
	cmd.Dir = inst.meta.WorkDir
	env := append(sanitizedEnviron(), fmt.Sprintf("PORT=%d", port))
	for k, v := range spec.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env

	bootLog := &streamWriter{maxBytes: 8192}
	cmd.Stdout = bootLog
	cmd.Stderr = bootLog

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("启动预览应用失败: %w", err)
	}
	exitedCh := make(chan error, 1)
	go func() {
		exitedCh <- cmd.Wait()
	}()

	// 探测目标端口是否在短窗口内就绪；若进程提前退出则返回真实报错输出，避免把已崩溃进程包装成看似可用的地址。
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	probeDeadline := time.NewTimer(15 * time.Second)
	defer probeDeadline.Stop()
	probeTicker := time.NewTicker(200 * time.Millisecond)
	defer probeTicker.Stop()

readyLoop:
	for {
		select {
		case <-ctx.Done():
			_ = killProcessTree(cmd)
			return "", ctx.Err()
		case waitErr := <-exitedCh:
			detail := strings.TrimSpace(bootLog.String())
			if detail != "" {
				return "", fmt.Errorf("预览应用启动后立即退出（%v）：%s", waitErr, detail)
			}
			return "", fmt.Errorf("预览应用启动后立即退出: %w", waitErr)
		case <-probeDeadline.C:
			// 编译型服务（如 go run）首次启动可能稍慢，若进程仍存活且未退出，允许放行交由后续探测。
			break readyLoop
		case <-probeTicker.C:
			conn, derr := net.DialTimeout("tcp", addr, 200*time.Millisecond)
			if derr == nil {
				_ = conn.Close()
				break readyLoop
			}
		}
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	d.mu.Lock()
	prevCmd := inst.appCmd
	inst.appCmd = cmd
	inst.appPort = port
	inst.meta.InternalEndpoint = endpoint
	d.mu.Unlock()
	if prevCmd != nil && prevCmd.Process != nil {
		_ = killProcessTree(prevCmd)
	}
	return endpoint, nil
}

// Destroy 停止预览进程并清理本机沙箱目录。
func (d *Driver) Destroy(_ context.Context, id string) error {
	d.mu.Lock()
	inst, ok := d.instances[id]
	if ok {
		delete(d.instances, id)
	}
	d.mu.Unlock()
	if !ok {
		return nil
	}
	if inst.appCmd != nil && inst.appCmd.Process != nil {
		_ = killProcessTree(inst.appCmd)
	}
	return os.RemoveAll(inst.meta.WorkDir)
}

func (d *Driver) get(id string) (*localInstance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if inst, ok := d.instances[id]; ok {
		return inst, nil
	}
	// 服务重启后若磁盘上沙箱工作目录仍存在，自动重新挂载实例，避免在途 test/trial 任务误报「沙箱实例不存在」。
	if workDir, err := d.sandboxDir(id); err == nil {
		if info, statErr := os.Stat(workDir); statErr == nil && info.IsDir() {
			inst := &localInstance{
				meta: sandbox.Instance{
					ID:         id,
					Driver:     d.Name(),
					ExternalID: id,
					WorkDir:    workDir,
					Status:     "running",
					StartedAt:  time.Now(),
				},
			}
			d.instances[id] = inst
			return inst, nil
		}
	}
	return nil, fmt.Errorf("沙箱实例不存在: %s", id)
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().(*net.TCPAddr).Port, nil
}
