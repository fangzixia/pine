// Package docker 基于官方 Docker Engine SDK (github.com/docker/docker/client) 实现隔离容器沙箱驱动，
// 支持专属 Bridge 网络、PostgreSQL/Redis/MinIO Sidecar 自动拉起、Exec 复用与容器资源清理。
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"pine/internal/sandbox"
)

// sandboxPreviewPorts 列出控制面运行在宿主机（如 Windows/macOS Docker Desktop）时自动映射到 127.0.0.1 随机端口的常用预览端口。
var sandboxPreviewPorts = []int{8080, 5173, 3000, 4173, 5000, 8000}

// Driver 封装基于官方 Docker Engine SDK 的隔离容器沙箱实现。
type Driver struct {
	mu          sync.Mutex
	cli         *client.Client
	buildLocks  map[string]*sync.Mutex
	credDeriver func(scope, purpose string) string
}

// NewDriver 创建 Docker 沙箱驱动（延迟初始化 Docker Socket 客户端，无本地 Docker Daemon 时不阻断控制面启动）。
func NewDriver() *Driver { return &Driver{} }

// SetCredentialDeriver 注入基于服务端主密钥的凭据派生函数，为每个项目的托管存储生成唯一高熵密码。
func (d *Driver) SetCredentialDeriver(fn func(scope, purpose string) string) {
	d.mu.Lock()
	d.credDeriver = fn
	d.mu.Unlock()
}

func (d *Driver) deriveCred(scope, purpose string) string {
	d.mu.Lock()
	fn := d.credDeriver
	d.mu.Unlock()
	if fn != nil {
		if v := strings.TrimSpace(fn(scope, purpose)); v != "" {
			return v
		}
	}
	return stableShortHash("pine-fallback:"+scope+":"+purpose, 32)
}

// Name 返回驱动标识。
func (d *Driver) Name() string { return "docker" }

// defaultSandboxEnv 返回沙箱依赖安装加速的默认环境变量，项目自定义 EnvVars 可逐项覆盖。
// 配合按租户隔离的持久缓存卷，让 AI 自主安装依赖时避免每次冷启动重复下载二进制产物。
func defaultSandboxEnv() map[string]string {
	env := map[string]string{
		// Node.js 生态与浏览器二进制：npm/pnpm 走 npmrc，Yarn v1/Berry 各自读取独立变量。
		"npm_config_registry":         "https://registry.npmmirror.com",
		"YARN_REGISTRY":               "https://registry.npmmirror.com",
		"YARN_NPM_REGISTRY_SERVER":    "https://registry.npmmirror.com",
		"PLAYWRIGHT_DOWNLOAD_HOST":    "https://cdn.npmmirror.com/binaries/playwright",
		"PLAYWRIGHT_BROWSERS_PATH":    "/opt/ms-playwright",
		"PUPPETEER_DOWNLOAD_BASE_URL": "https://cdn.npmmirror.com/binaries/chrome-for-testing",
		"PUPPETEER_CACHE_DIR":         "/opt/puppeteer",
		// Go / Python 生态与模型下载：与按租户隔离的 gomod/pip 缓存卷配套。
		"GOPROXY":          "https://goproxy.cn,direct",
		"PIP_INDEX_URL":    "https://pypi.tuna.tsinghua.edu.cn/simple",
		"UV_DEFAULT_INDEX": "https://pypi.tuna.tsinghua.edu.cn/simple",
		"HF_ENDPOINT":      "https://hf-mirror.com",
		"DEBIAN_FRONTEND":  "noninteractive",
	}
	// 仅透传不含凭据的代理配置，避免把代理账号密码泄露进沙箱环境；
	// 宿主机代理若为回环地址（127.0.0.1/localhost），改写为 host.docker.internal 以便沙箱容器可达。
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" && !strings.Contains(val, "@") {
			if u, perr := url.Parse(val); perr == nil {
				host := strings.ToLower(strings.TrimSpace(u.Hostname()))
				if host == "127.0.0.1" || host == "localhost" || host == "::1" {
					if p := u.Port(); p != "" {
						u.Host = "host.docker.internal:" + p
					} else {
						u.Host = "host.docker.internal"
					}
					val = u.String()
				}
			}
			env[key] = val
		}
	}
	return env
}

func (d *Driver) getClient() (*client.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cli != nil {
		return d.cli, nil
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("初始化官方 Docker SDK 客户端失败: %w", err)
	}
	d.cli = cli
	return d.cli, nil
}

// emitProgress 在调用方提供回调时上报非空进度日志，避免镜像拉取或派生构建阶段黑盒等待。
func emitProgress(onProgress func(kind, text string), kind, text string) {
	if onProgress == nil {
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	onProgress(kind, text)
}

// pullImage 检查本地 Docker 是否已有目标镜像，缺失时通过官方 SDK 自动拉取并按节流上报进度。
func (d *Driver) pullImage(ctx context.Context, cli *client.Client, img string, onProgress func(kind, text string)) error {
	if _, err := cli.ImageInspect(ctx, img); err == nil {
		return nil
	}
	emitProgress(onProgress, "info", fmt.Sprintf("本地暂无镜像 %s，正在从镜像仓库拉取...", img))
	started := time.Now()
	pullCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	rc, err := cli.ImagePull(pullCtx, img, imagetypes.PullOptions{})
	if err != nil {
		return fmt.Errorf("自动拉取镜像 %s 失败: %w", img, err)
	}
	defer func() { _ = rc.Close() }()

	dec := json.NewDecoder(rc)
	lastReport := started
	lastStatus := ""
	for {
		var ev struct {
			ID          string `json:"id"`
			Status      string `json:"status"`
			Error       string `json:"error"`
			ErrorDetail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := dec.Decode(&ev); err != nil {
			if err == io.EOF {
				break
			}
			return fmt.Errorf("下载镜像 %s 数据流中断: %w", img, err)
		}
		if detail := strings.TrimSpace(ev.ErrorDetail.Message); detail != "" {
			return fmt.Errorf("拉取镜像 %s 失败: %s", img, detail)
		}
		if e := strings.TrimSpace(ev.Error); e != "" {
			return fmt.Errorf("拉取镜像 %s 失败: %s", img, e)
		}
		if st := strings.TrimSpace(ev.Status); st != "" {
			lastStatus = st
		}
		if time.Since(lastReport) >= 5*time.Second {
			lastReport = time.Now()
			elapsed := max(1, int(time.Since(started).Seconds()))
			if lastStatus != "" {
				emitProgress(onProgress, "dim", fmt.Sprintf("正在拉取镜像 %s（已耗时 %ds，当前：%s）...", img, elapsed, lastStatus))
			} else {
				emitProgress(onProgress, "dim", fmt.Sprintf("正在拉取镜像 %s（已耗时 %ds）...", img, elapsed))
			}
		}
	}
	emitProgress(onProgress, "ok", fmt.Sprintf("✓ 镜像 %s 拉取完成（耗时 %ds）", img, max(1, int(time.Since(started).Seconds()))))
	return nil
}

// ensureImage 检查本地是否已有目标镜像：若属于平台托管薄派生镜像（pine-sbx/*），自动一次性构建并缓存；
// 不再回退到缺少 rg/fd/git 等预装工具链的裸基础镜像，构建失败时直接返回明确错误。
func (d *Driver) ensureImage(ctx context.Context, cli *client.Client, img string, onProgress func(kind, text string)) (string, error) {
	if _, err := cli.ImageInspect(ctx, img); err == nil {
		return img, nil
	}
	if baseImg, ok := managedSandboxBaseImages[img]; ok {
		if err := d.buildManagedSandboxImage(ctx, cli, img, baseImg, onProgress); err != nil {
			return "", err
		}
		return img, nil
	}
	if err := d.pullImage(ctx, cli, img, onProgress); err != nil {
		return "", err
	}
	return img, nil
}

// stableShortHash 对完整标识（尤其是前 48 bit 为时间戳的 UUIDv7）计算 SHA-256 截断哈希，
// 避免直接截取 UUIDv7 前缀导致同时间窗口内创建的组织、项目、资源或沙箱发生 Docker 命名碰撞。
func stableShortHash(raw string, hexLen int) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "default"
	}
	sum := sha256.Sum256([]byte(trimmed))
	encoded := hex.EncodeToString(sum[:])
	if hexLen <= 0 || hexLen >= len(encoded) {
		return encoded
	}
	return encoded[:hexLen]
}

func sandboxResourceNames(id string) (containerName, netName string) {
	suffix := stableShortHash(id, 16)
	return "pine-sbx-" + suffix, "pine-net-" + suffix
}

// Create 创建专属隔离 Bridge 网络、按需拉起资源 Sidecar 并启动工作容器。
func (d *Driver) Create(ctx context.Context, spec sandbox.CreateSpec) (*sandbox.Instance, error) {
	cli, err := d.getClient()
	if err != nil {
		return nil, err
	}
	containerName, netName := sandboxResourceNames(spec.SandboxID)

	if _, err := cli.NetworkCreate(ctx, netName, network.CreateOptions{
		Driver: "bridge",
		Labels: map[string]string{
			"pine.managed":         "true",
			"pine.sandbox":         "true",
			"pine.organization_id": spec.OrganizationID,
			"pine.project_id":      spec.ProjectID,
		},
	}); err != nil {
		return nil, fmt.Errorf("创建 Docker 隔离网络失败: %w", err)
	}

	envMap := defaultSandboxEnv()
	maps.Copy(envMap, spec.EnvVars)

	// 为项目的平台托管存储资源（PostgreSQL / Redis / MinIO）确保项目级持久化容器与数据卷就绪，
	// 沙箱销毁时仅清理沙箱自身，不销毁项目持久化数据。
	managedSvc, err := d.EnsureProjectServices(ctx, spec.OrganizationID, spec.ProjectID, spec.Resources, spec.OnProgress)
	if err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("准备项目持久化托管存储失败: %w", err)
	}
	maps.Copy(envMap, managedSvc.EnvVars)

	image := strings.TrimSpace(spec.RuntimeImage)
	if image == "" {
		image = "pine-sbx/base"
	}
	resolvedImage, err := d.ensureImage(ctx, cli, image, spec.OnProgress)
	if err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("准备沙箱镜像失败: %w", err)
	}
	image = resolvedImage
	envSlice := make([]string, 0, len(envMap))
	for k, v := range envMap {
		envSlice = append(envSlice, k+"="+v)
	}

	// 构建缓存卷按租户完整 ID 哈希隔离，避免 UUIDv7 前缀碰撞导致多租户共享依赖缓存卷发生缓存投毒；
	// 同时设置 CPU 与进程数上限，防止单个沙箱耗尽宿主机资源。
	cacheSuffix := "shared"
	if tenant := strings.TrimSpace(spec.OrganizationID); tenant != "" {
		cacheSuffix = stableShortHash(tenant, 16)
	}
	mounts := []mount.Mount{
		{Type: mount.TypeVolume, Source: "pine-cache-m2-" + cacheSuffix, Target: "/root/.m2"},
		{Type: mount.TypeVolume, Source: "pine-cache-npm-" + cacheSuffix, Target: "/root/.npm"},
		{Type: mount.TypeVolume, Source: "pine-cache-gomod-" + cacheSuffix, Target: "/go/pkg/mod"},
		{Type: mount.TypeVolume, Source: "pine-cache-pip-" + cacheSuffix, Target: "/root/.cache/pip"},
		{Type: mount.TypeVolume, Source: "pine-cache-playwright-" + cacheSuffix, Target: "/opt/ms-playwright"},
		{Type: mount.TypeVolume, Source: "pine-cache-puppeteer-" + cacheSuffix, Target: "/opt/puppeteer"},
		{Type: mount.TypeVolume, Source: "pine-cache-apt-" + cacheSuffix, Target: "/var/cache/apt/archives"},
		{Type: mount.TypeVolume, Source: "pine-cache-cli-" + cacheSuffix, Target: "/opt/pine-cli"},
	}
	// 为每个项目挂载专属持久化系统引擎实例卷：
	// 不同项目彼此物理隔离（独立配置、会话与缓存），同项目并发多个需求时自动复用同一个实例卷。
	if projID := strings.TrimSpace(spec.ProjectID); projID != "" {
		for _, specMount := range sandbox.ProjectEngineMounts() {
			volName, verr := ensureProjectEngineVolume(ctx, cli, spec.OrganizationID, projID, specMount)
			if verr != nil {
				_ = d.Destroy(ctx, spec.SandboxID)
				return nil, fmt.Errorf("准备项目 %s 实例卷失败: %w", specMount.Engine, verr)
			}
			mounts = append(mounts, mount.Mount{
				Type:   mount.TypeVolume,
				Source: volName,
				Target: specMount.MountDir,
			})
		}
	}
	// 当控制面直接运行在宿主机（如 Windows/macOS Docker Desktop）时，容器桥接 IP 在宿主机不可直连；
	// 仅绑定 127.0.0.1 随机宿主端口，既保证预览代理与后端体检可达，又绝不对局域网/外网暴露。
	var exposedPorts nat.PortSet
	var portBindings nat.PortMap
	if d.selfContainerID(ctx, cli) == "" {
		exposedPorts = make(nat.PortSet, len(sandboxPreviewPorts))
		portBindings = make(nat.PortMap, len(sandboxPreviewPorts))
		for _, p := range sandboxPreviewPorts {
			np := nat.Port(fmt.Sprintf("%d/tcp", p))
			exposedPorts[np] = struct{}{}
			portBindings[np] = []nat.PortBinding{{HostIP: "127.0.0.1", HostPort: ""}}
		}
	}

	pidsLimit := int64(512)
	created, err := cli.ContainerCreate(ctx,
		&container.Config{
			Image:        image,
			WorkingDir:   "/workspace",
			Env:          envSlice,
			Cmd:          []string{"sleep", "infinity"},
			ExposedPorts: exposedPorts,
			Labels: map[string]string{
				"pine.managed":         "true",
				"pine.sandbox":         "true",
				"pine.organization_id": spec.OrganizationID,
				"pine.project_id":      spec.ProjectID,
				"pine.sandbox_id":      spec.SandboxID,
			},
		},
		&container.HostConfig{
			PortBindings: portBindings,
			Mounts:       mounts,
			Resources: container.Resources{
				Memory:    3 * 1024 * 1024 * 1024, // 单沙箱 3GB 内存上限，保障 Maven/Vite/Go 编译流畅
				NanoCPUs:  2_000_000_000,          // 最多 2 vCPU，防止多沙箱并发时互相拖垮
				PidsLimit: &pidsLimit,             // 进程数上限，防止 fork 炸弹
			},
			// 剥离全部默认 Linux Capabilities 并仅保留包管理/构建所需最小集合，阻止 NET_RAW/SYS_PTRACE/SYS_ADMIN 等内核滥用。
			CapDrop: []string{"ALL"},
			CapAdd:  []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
			// 禁止进程通过 setuid 提权，降低沙箱内 AI 生成代码逃逸风险。
			SecurityOpt: []string{"no-new-privileges:true"},
		},
		&network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{netName: {}},
		},
		nil, containerName,
	)
	if err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("创建沙箱容器失败: %w", err)
	}
	// 将沙箱接入项目级持久化服务网络，使同项目沙箱可访问持久化 PG/Redis/MinIO，同时保持跨项目严格隔离。
	if managedSvc.NetworkName != "" {
		if cerr := cli.NetworkConnect(ctx, managedSvc.NetworkName, created.ID, nil); cerr != nil {
			_ = d.Destroy(ctx, spec.SandboxID)
			return nil, fmt.Errorf("连接项目持久化服务网络失败: %w", cerr)
		}
	}
	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("启动沙箱容器失败: %w", err)
	}

	return &sandbox.Instance{
		ID:         spec.SandboxID,
		Driver:     d.Name(),
		ExternalID: created.ID,
		WorkDir:    "/workspace",
		Status:     "running",
		StartedAt:  time.Now(),
	}, nil
}

// Exists 检查对应的 Docker 沙箱容器是否处于运行中。
func (d *Driver) Exists(ctx context.Context, id string) (bool, error) {
	if id == "" {
		return false, nil
	}
	cli, err := d.getClient()
	if err != nil {
		return false, nil
	}
	containerName, _ := sandboxResourceNames(id)
	info, err := cli.ContainerInspect(ctx, containerName)
	if err != nil || info.State == nil {
		return false, nil
	}
	return info.State.Running, nil
}

// Exec 在运行中的容器内执行命令并返回结构化退出码、标准输出与标准错误。
func (d *Driver) Exec(ctx context.Context, id string, cmdSpec sandbox.ExecCmd, onOutput func(stream, chunk string)) (*sandbox.ExecResult, error) {
	cli, err := d.getClient()
	if err != nil {
		return nil, err
	}
	containerName, _ := sandboxResourceNames(id)
	start := time.Now()

	// 尊重调用方传入的超时设置，为超时命令创建独立 ctx，避免长命令无限占用执行槽。
	execCtx := ctx
	if cmdSpec.Timeout > 0 {
		var cancel context.CancelFunc
		execCtx, cancel = context.WithTimeout(ctx, cmdSpec.Timeout)
		defer cancel()
	}
	workDir := "/workspace"
	if wd := strings.TrimSpace(cmdSpec.WorkDir); wd != "" {
		clean := path.Clean(wd)
		if strings.HasPrefix(clean, "/") && !strings.Contains(clean, "..") {
			workDir = clean
		} else if !strings.Contains(clean, "..") {
			workDir = path.Join("/workspace", clean)
		}
	}
	envSlice := make([]string, 0, len(cmdSpec.Env))
	for k, v := range cmdSpec.Env {
		envSlice = append(envSlice, k+"="+v)
	}

	execResp, err := cli.ContainerExecCreate(execCtx, containerName, container.ExecOptions{
		Cmd:          []string{"sh", "-c", cmdSpec.Command},
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   workDir,
		Env:          envSlice,
	})
	if err != nil {
		return &sandbox.ExecResult{ExitCode: 1, Stderr: err.Error(), Duration: time.Since(start)}, nil
	}
	attach, err := cli.ContainerExecAttach(execCtx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return &sandbox.ExecResult{ExitCode: 1, Stderr: err.Error(), Duration: time.Since(start)}, nil
	}
	defer attach.Close()

	var stdout, stderr bytes.Buffer
	var outMu sync.Mutex
	var outWriter io.Writer = &stdout
	var errWriter io.Writer = &stderr
	if onOutput != nil {
		outWriter = &streamCaptureWriter{buf: &stdout, mu: &outMu, stream: "stdout", onOutput: onOutput}
		errWriter = &streamCaptureWriter{buf: &stderr, mu: &outMu, stream: "stderr", onOutput: onOutput}
	}

	// 当外部上下文取消或超时时立即关闭连接，解除 stdcopy 阻塞并让上层迅速响应用户停止信号。
	copyDone := make(chan struct{})
	go func() {
		select {
		case <-execCtx.Done():
			attach.Close()
		case <-copyDone:
		}
	}()
	_, _ = stdcopy.StdCopy(outWriter, errWriter, attach.Reader)
	close(copyDone)

	inspectCtx, inspectCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer inspectCancel()
	inspect, ierr := cli.ContainerExecInspect(inspectCtx, execResp.ID)
	code := 0
	if ierr == nil {
		code = inspect.ExitCode
	}
	if execCtx.Err() != nil && code == 0 {
		code = 130
	}
	return &sandbox.ExecResult{
		ExitCode: code,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: time.Since(start),
	}, nil
}

// dockerInteractiveExec 封装基于官方 Docker SDK 的双向 stdin/stdout/stderr 流式执行会话。
type dockerInteractiveExec struct {
	ctx        context.Context
	cancel     context.CancelFunc
	cli        *client.Client
	execID     string
	attach     types.HijackedResponse
	start      time.Time
	writeMu    sync.Mutex
	closeOnce  sync.Once
	doneCh     chan struct{}
	stdoutBuf  bytes.Buffer
	stderrBuf  bytes.Buffer
	resultOnce sync.Once
	result     *sandbox.ExecResult
}

func (e *dockerInteractiveExec) WriteStdin(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	if e.attach.Conn == nil {
		return 0, fmt.Errorf("沙箱 stdin 连接未就绪")
	}
	return e.attach.Conn.Write(p)
}

func (e *dockerInteractiveExec) CloseStdin() error {
	e.writeMu.Lock()
	defer e.writeMu.Unlock()
	return e.attach.CloseWrite()
}

func (e *dockerInteractiveExec) Close() error {
	e.closeOnce.Do(func() {
		if e.cancel != nil {
			e.cancel()
		}
		e.attach.Close()
	})
	return nil
}

func (e *dockerInteractiveExec) Wait() (*sandbox.ExecResult, error) {
	<-e.doneCh
	e.resultOnce.Do(func() {
		inspectCtx, inspectCancel := context.WithTimeout(context.WithoutCancel(e.ctx), 5*time.Second)
		defer inspectCancel()
		inspect, ierr := e.cli.ContainerExecInspect(inspectCtx, e.execID)
		code := 0
		if ierr == nil {
			code = inspect.ExitCode
		}
		if e.ctx.Err() != nil && code == 0 {
			code = 130
		}
		e.result = &sandbox.ExecResult{
			ExitCode: code,
			Stdout:   e.stdoutBuf.String(),
			Stderr:   e.stderrBuf.String(),
			Duration: time.Since(e.start),
		}
		_ = e.Close()
	})
	return e.result, nil
}

// ExecInteractive 在运行中的容器内启动支持可写 stdin 的双向流式进程，供外部引擎实时注入 Steer 或双向 stream-json 消息。
func (d *Driver) ExecInteractive(ctx context.Context, id string, cmdSpec sandbox.ExecCmd, onOutput func(stream, chunk string)) (sandbox.InteractiveExec, error) {
	cli, err := d.getClient()
	if err != nil {
		return nil, err
	}
	containerName, _ := sandboxResourceNames(id)
	start := time.Now()

	var execCtx context.Context
	var cancel context.CancelFunc
	if cmdSpec.Timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, cmdSpec.Timeout)
	} else {
		execCtx, cancel = context.WithCancel(ctx)
	}

	workDir := "/workspace"
	if wd := strings.TrimSpace(cmdSpec.WorkDir); wd != "" {
		clean := path.Clean(wd)
		if strings.HasPrefix(clean, "/") && !strings.Contains(clean, "..") {
			workDir = clean
		} else if !strings.Contains(clean, "..") {
			workDir = path.Join("/workspace", clean)
		}
	}
	envSlice := make([]string, 0, len(cmdSpec.Env))
	for k, v := range cmdSpec.Env {
		envSlice = append(envSlice, k+"="+v)
	}

	execResp, err := cli.ContainerExecCreate(execCtx, containerName, container.ExecOptions{
		Cmd:          []string{"sh", "-c", cmdSpec.Command},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		WorkingDir:   workDir,
		Env:          envSlice,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	attach, err := cli.ContainerExecAttach(execCtx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		cancel()
		return nil, err
	}

	sess := &dockerInteractiveExec{
		ctx:    execCtx,
		cancel: cancel,
		cli:    cli,
		execID: execResp.ID,
		attach: attach,
		start:  start,
		doneCh: make(chan struct{}),
	}

	var outMu sync.Mutex
	var outWriter io.Writer = &sess.stdoutBuf
	var errWriter io.Writer = &sess.stderrBuf
	if onOutput != nil {
		outWriter = &streamCaptureWriter{buf: &sess.stdoutBuf, mu: &outMu, stream: "stdout", onOutput: onOutput}
		errWriter = &streamCaptureWriter{buf: &sess.stderrBuf, mu: &outMu, stream: "stderr", onOutput: onOutput}
	}

	go func() {
		defer close(sess.doneCh)
		_, _ = stdcopy.StdCopy(outWriter, errWriter, attach.Reader)
	}()

	go func() {
		select {
		case <-execCtx.Done():
			_ = sess.Close()
		case <-sess.doneCh:
		}
	}()

	return sess, nil
}

// streamCaptureWriter 在累积完整输出的同时，将每个字节块实时推送给 onOutput 回调，
// 保障外部 Coding CLI（Antigravity / Codex）与长构建命令能够流式展示实时进度。
type streamCaptureWriter struct {
	buf      *bytes.Buffer
	mu       *sync.Mutex
	stream   string
	onOutput func(stream, chunk string)
}

func (w *streamCaptureWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	chunk := string(p)
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	w.mu.Unlock()
	if w.onOutput != nil {
		w.onOutput(w.stream, chunk)
	}
	return len(p), nil
}

// ReadFile 读取容器内文件内容。
func (d *Driver) ReadFile(ctx context.Context, id, relPath string) ([]byte, error) {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(relPath, "/"))
	if err != nil {
		return nil, err
	}
	// 使用单引号包裹并对内部单引号转义，避免路径中的空格或 shell 元字符被解释执行。
	quoted := "'" + strings.ReplaceAll(safe, "'", `'\''`) + "'"
	res, err := d.Exec(ctx, id, sandbox.ExecCmd{Command: "cat -- " + quoted}, nil)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, fmt.Errorf("读取容器文件失败: %s", strings.TrimSpace(res.Stderr))
	}
	return []byte(res.Stdout), nil
}

// WriteFile 使用官方 Docker SDK CopyToContainer 原子写入容器工作区文件。
func (d *Driver) WriteFile(ctx context.Context, id, relPath string, data []byte) error {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(relPath, "/"))
	if err != nil {
		return err
	}
	cli, err := d.getClient()
	if err != nil {
		return err
	}
	containerName, _ := sandboxResourceNames(id)
	dir := path.Dir(safe)
	if dir != "" && dir != "." {
		quotedDir := "'" + strings.ReplaceAll(dir, "'", `'\''`) + "'"
		_, _ = d.Exec(ctx, id, sandbox.ExecCmd{Command: "mkdir -p -- " + quotedDir}, nil)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name: safe,
		Mode: 0o644,
		Size: int64(len(data)),
	}); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return cli.CopyToContainer(ctx, containerName, "/workspace", bytes.NewReader(buf.Bytes()), container.CopyToContainerOptions{})
}

// ListFiles 列出容器工作区文件列表，并尽可能回填目录标记与文件字节数（支持 GNU find 与 BusyBox find 回退）。
func (d *Driver) ListFiles(ctx context.Context, id, relDir string) ([]sandbox.FileEntry, error) {
	target := "."
	if trimmed := strings.TrimSpace(relDir); trimmed != "" && trimmed != "." {
		safe, err := sandbox.SafeRelPath(strings.TrimPrefix(trimmed, "/"))
		if err != nil {
			return nil, err
		}
		target = safe
	}
	quotedTarget := "'" + strings.ReplaceAll(target, "'", `'\''`) + "'"
	cmd := fmt.Sprintf(
		"find %s -maxdepth 5 -not -path '*/.git*' -not -path '*/node_modules*' -printf '%%y\\t%%s\\t%%p\\n' 2>/dev/null || find %s -maxdepth 5 -not -path '*/.git*' -not -path '*/node_modules*'",
		quotedTarget, quotedTarget,
	)
	res, err := d.Exec(ctx, id, sandbox.ExecCmd{Command: cmd}, nil)
	if err != nil {
		return nil, err
	}
	var out []sandbox.FileEntry
	for line := range strings.SplitSeq(strings.TrimSpace(res.Stdout), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line == "." {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) == 3 {
			p := strings.TrimPrefix(parts[2], "./")
			if p == "" || p == "." {
				continue
			}
			sz, _ := strconv.ParseInt(parts[1], 10, 64)
			out = append(out, sandbox.FileEntry{
				Path:  p,
				IsDir: parts[0] == "d",
				Size:  sz,
			})
			continue
		}
		out = append(out, sandbox.FileEntry{Path: strings.TrimPrefix(line, "./")})
	}
	return out, nil
}

// selfContainerID 检测当前控制面进程是否运行于 Docker 容器中，若是则返回容器 ID，
// 以便按需将控制面单向接入沙箱专属网络访问预览端口（沙箱之间始终彼此隔离）。
func (d *Driver) selfContainerID(ctx context.Context, cli *client.Client) string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		return ""
	}
	info, err := cli.ContainerInspect(ctx, strings.TrimSpace(host))
	if err != nil || info.ID == "" {
		return ""
	}
	return info.ID
}

// StartApp 在容器内后台启动预览服务并返回内部访问地址。
func (d *Driver) StartApp(ctx context.Context, id string, spec sandbox.StartAppSpec) (string, error) {
	cli, err := d.getClient()
	if err != nil {
		return "", err
	}
	containerName, netName := sandboxResourceNames(id)
	port := spec.AppPort
	if port <= 0 {
		port = 8080
	}
	// 把应用端口与启动环境变量注入进程，保证应用监听在平台约定端口上。
	envSlice := []string{fmt.Sprintf("PORT=%d", port), fmt.Sprintf("PINE_APP_PORT=%d", port)}
	for k, v := range spec.Env {
		if strings.TrimSpace(k) != "" {
			envSlice = append(envSlice, k+"="+v)
		}
	}
	execResp, err := cli.ContainerExecCreate(ctx, containerName, container.ExecOptions{
		Cmd:        []string{"sh", "-c", spec.StartCmd},
		WorkingDir: "/workspace",
		Env:        envSlice,
		Detach:     true,
	})
	if err != nil {
		return "", err
	}
	if err := cli.ContainerExecStart(ctx, execResp.ID, container.ExecStartOptions{Detach: true}); err != nil {
		return "", err
	}
	// 当控制面运行在独立 Docker 容器中时，仅将控制面接入当前沙箱的隔离网络，确保预览代理与无头体检可达；
	// 当控制面运行在宿主机（Windows/macOS Docker Desktop）时，优先走 127.0.0.1 映射端口直连容器服务。
	selfID := d.selfContainerID(ctx, cli)
	if selfID != "" {
		_ = cli.NetworkConnect(ctx, netName, selfID, nil)
	}
	inspect, ierr := cli.ContainerInspect(ctx, containerName)
	endpointHost, endpointPort := containerName, port
	if ierr == nil {
		endpointHost, endpointPort = resolveContainerEndpoint(inspect, netName, port, selfID == "")
	}
	// 等待目标 HTTP 服务真实就绪（最多 25 秒）：使用短超时 HTTP 探测而非纯 TCP Dial，
	// 避免 Docker Desktop 用户态代理提前 accept TCP 连接导致 go run 尚未编译完成就被误判就绪。
	baseURL := fmt.Sprintf("http://%s:%d", endpointHost, endpointPort)
	probePath := strings.TrimSpace(spec.HealthPath)
	if probePath == "" || !strings.HasPrefix(probePath, "/") {
		probePath = "/"
	}
	probeClient := &http.Client{Timeout: 800 * time.Millisecond}
	deadline := time.Now().Add(25 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		req, rerr := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+probePath, nil)
		if rerr == nil {
			if resp, herr := probeClient.Do(req); herr == nil {
				_ = resp.Body.Close()
				break
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	return baseURL, nil
}

// ResolveEndpoint 返回控制面可直连的沙箱指定端口 HTTP 基地址，必要时将控制面容器接入当前沙箱专属网络。
func (d *Driver) ResolveEndpoint(ctx context.Context, id string, port int) (string, error) {
	cli, err := d.getClient()
	if err != nil {
		return "", err
	}
	if port <= 0 {
		port = 8080
	}
	containerName, netName := sandboxResourceNames(id)
	selfID := d.selfContainerID(ctx, cli)
	if selfID != "" {
		_ = cli.NetworkConnect(ctx, netName, selfID, nil)
	}
	inspect, err := cli.ContainerInspect(ctx, containerName)
	if err != nil {
		return "", fmt.Errorf("检查沙箱容器网络失败: %w", err)
	}
	endpointHost, endpointPort := resolveContainerEndpoint(inspect, netName, port, selfID == "")
	return fmt.Sprintf("http://%s:%d", endpointHost, endpointPort), nil
}

// ResolveDeployEndpoint 定位指定项目当前运行中的平台受管部署容器，并返回控制面真实可达的 HTTP 基地址。
// 当控制面运行在独立 Docker 容器中时，自动确保控制面接入目标容器所在网络并返回容器内网 IP 与端口；
// 当控制面运行在宿主机时，优先返回 127.0.0.1 宿主机映射端口。
func (d *Driver) ResolveDeployEndpoint(ctx context.Context, orgID, projectSlug, hintURL string) (string, error) {
	orgID = strings.TrimSpace(orgID)
	projectSlug = strings.TrimSpace(projectSlug)
	if orgID == "" || projectSlug == "" {
		return "", fmt.Errorf("组织 ID 与项目标识不能为空")
	}
	cli, err := d.getClient()
	if err != nil {
		return "", err
	}
	args := filters.NewArgs(
		filters.Arg("label", "pine.deploy=true"),
		filters.Arg("label", "pine.organization_id="+orgID),
		filters.Arg("label", "pine.project_slug="+projectSlug),
		filters.Arg("status", "running"),
	)
	ctrs, err := cli.ContainerList(ctx, container.ListOptions{Filters: args})
	if err != nil {
		return "", fmt.Errorf("查询项目部署容器失败: %w", err)
	}
	if len(ctrs) == 0 {
		return "", fmt.Errorf("未找到项目 %s 运行中的受管部署容器", projectSlug)
	}

	hintPort := parseURLPort(hintURL)
	slices.SortFunc(ctrs, func(a, b container.Summary) int {
		if a.Created > b.Created {
			return -1
		}
		if a.Created < b.Created {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})

	selected := ctrs[0]
	if hintPort > 0 {
		for _, c := range ctrs {
			for _, p := range c.Ports {
				if int(p.PublicPort) == hintPort {
					selected = c
					break
				}
			}
			if selected.ID == c.ID {
				break
			}
		}
	}

	inspect, err := cli.ContainerInspect(ctx, selected.ID)
	if err != nil {
		return "", fmt.Errorf("检查部署容器网络失败: %w", err)
	}
	containerPort := detectDeployContainerPort(inspect, hintPort)
	selfID := d.selfContainerID(ctx, cli)
	if selfID == "" {
		endpointHost, endpointPort := resolveContainerEndpoint(inspect, "", containerPort, true)
		return fmt.Sprintf("http://%s:%d", endpointHost, endpointPort), nil
	}

	// 控制面运行在容器内：优先复用已共享的 Docker 网络，否则将控制面单向接入目标部署容器所在网络。
	selfNets := make(map[string]struct{})
	if selfInspect, serr := cli.ContainerInspect(ctx, selfID); serr == nil && selfInspect.NetworkSettings != nil {
		for netName := range selfInspect.NetworkSettings.Networks {
			selfNets[netName] = struct{}{}
		}
	}
	if inspect.NetworkSettings != nil {
		for netName, netw := range inspect.NetworkSettings.Networks {
			if netw == nil || strings.TrimSpace(netw.IPAddress) == "" {
				continue
			}
			if _, shared := selfNets[netName]; shared {
				return fmt.Sprintf("http://%s:%d", strings.TrimSpace(netw.IPAddress), containerPort), nil
			}
		}
		for netName, netw := range inspect.NetworkSettings.Networks {
			if netName == "" || netName == "none" || netName == "host" || netw == nil || strings.TrimSpace(netw.IPAddress) == "" {
				continue
			}
			_ = cli.NetworkConnect(ctx, netName, selfID, nil)
			return fmt.Sprintf("http://%s:%d", strings.TrimSpace(netw.IPAddress), containerPort), nil
		}
	}
	endpointHost, endpointPort := resolveContainerEndpoint(inspect, "", containerPort, false)
	return fmt.Sprintf("http://%s:%d", endpointHost, endpointPort), nil
}

func parseURLPort(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	u, err := url.Parse(raw)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(strings.TrimSpace(u.Port()))
	if err != nil || p <= 0 {
		return 0
	}
	return p
}

func detectDeployContainerPort(inspect container.InspectResponse, hintHostPort int) int {
	if inspect.NetworkSettings != nil {
		if hintHostPort > 0 {
			for portSpec, bindings := range inspect.NetworkSettings.Ports {
				if portSpec.Proto() != "tcp" {
					continue
				}
				for _, b := range bindings {
					if hp, err := strconv.Atoi(strings.TrimSpace(b.HostPort)); err == nil && hp == hintHostPort {
						if cp := portSpec.Int(); cp > 0 {
							return cp
						}
					}
				}
			}
		}
		for portSpec, bindings := range inspect.NetworkSettings.Ports {
			if portSpec.Proto() != "tcp" || len(bindings) == 0 {
				continue
			}
			if cp := portSpec.Int(); cp > 0 {
				return cp
			}
		}
	}
	if inspect.Config != nil {
		for portSpec := range inspect.Config.ExposedPorts {
			if portSpec.Proto() != "tcp" {
				continue
			}
			if cp := portSpec.Int(); cp > 0 {
				return cp
			}
		}
	}
	return 8080
}

// resolveContainerEndpoint 解析沙箱容器对控制面可达的主机与端口：
// 控制面位于宿主机时优先取 127.0.0.1 映射端口（适配 Windows/macOS Docker Desktop），否则取沙箱隔离网络内的容器 IP。
func resolveContainerEndpoint(inspect container.InspectResponse, netName string, port int, preferHostBinding bool) (string, int) {
	if inspect.NetworkSettings != nil {
		if preferHostBinding {
			np := nat.Port(fmt.Sprintf("%d/tcp", port))
			if bindings := inspect.NetworkSettings.Ports[np]; len(bindings) > 0 {
				for _, b := range bindings {
					if hp, err := strconv.Atoi(strings.TrimSpace(b.HostPort)); err == nil && hp > 0 {
						host := strings.TrimSpace(b.HostIP)
						if host == "" || host == "0.0.0.0" || host == "::" {
							host = "127.0.0.1"
						}
						return host, hp
					}
				}
			}
		}
		if netw, ok := inspect.NetworkSettings.Networks[netName]; ok && netw != nil && strings.TrimSpace(netw.IPAddress) != "" {
			return netw.IPAddress, port
		}
		if ip := strings.TrimSpace(inspect.NetworkSettings.IPAddress); ip != "" {
			return ip, port
		}
		for _, netw := range inspect.NetworkSettings.Networks {
			if netw != nil && strings.TrimSpace(netw.IPAddress) != "" {
				return netw.IPAddress, port
			}
		}
	}
	return strings.TrimPrefix(inspect.Name, "/"), port
}

// Destroy 删除沙箱容器与沙箱专属网络（不销毁项目级持久化托管存储容器与数据卷）。
func (d *Driver) Destroy(ctx context.Context, id string) error {
	cli, err := d.getClient()
	if err != nil {
		return nil
	}
	containerName, netName := sandboxResourceNames(id)
	_ = cli.ContainerRemove(ctx, containerName, container.RemoveOptions{Force: true, RemoveVolumes: true})
	if selfID := d.selfContainerID(ctx, cli); selfID != "" {
		_ = cli.NetworkDisconnect(ctx, netName, selfID, true)
	}
	_ = cli.NetworkRemove(ctx, netName)
	return nil
}

// CleanupOrgContainers 清理指定组织的 Docker 容器与隔离网络：
// includePersistent=false（停用组织）仅销毁沙箱容器与沙箱网络；
// includePersistent=true（删除组织）同步停止并移除该组织的托管存储容器、本地部署容器与隔离网络。
func (d *Driver) CleanupOrgContainers(ctx context.Context, orgID string, includePersistent bool) error {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return nil
	}
	cli, err := d.getClient()
	if err != nil {
		return nil
	}
	args := filters.NewArgs(
		filters.Arg("label", "pine.managed=true"),
		filters.Arg("label", "pine.organization_id="+orgID),
	)
	if !includePersistent {
		args.Add("label", "pine.sandbox=true")
	}
	ctrs, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: args})
	if err == nil {
		for _, c := range ctrs {
			_ = cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true, RemoveVolumes: false})
		}
	}
	selfID := d.selfContainerID(ctx, cli)
	nets, nerr := cli.NetworkList(ctx, network.ListOptions{Filters: args})
	if nerr == nil {
		for _, n := range nets {
			if selfID != "" {
				_ = cli.NetworkDisconnect(ctx, n.ID, selfID, true)
			}
			_ = cli.NetworkRemove(ctx, n.ID)
		}
	}
	if includePersistent {
		for _, specMount := range sandbox.ProjectEngineMounts() {
			volArgs := filters.NewArgs(
				filters.Arg("label", "pine.managed=true"),
				filters.Arg("label", "pine.organization_id="+orgID),
				filters.Arg("label", "pine.resource="+specMount.ResourceKind),
			)
			if vlist, verr := cli.VolumeList(ctx, volume.ListOptions{Filters: volArgs}); verr == nil {
				for _, v := range vlist.Volumes {
					_ = cli.VolumeRemove(ctx, v.Name, true)
				}
			}
		}
	}
	return nil
}

// projectEngineVolumeName 基于组织 ID、项目 ID 与引擎卷前缀生成全局唯一的项目级引擎实例卷名。
func projectEngineVolumeName(orgID, projectID, prefix string) string {
	key := strings.TrimSpace(orgID) + ":" + strings.TrimSpace(projectID)
	return prefix + stableShortHash(key, 16)
}

func ensureProjectEngineVolume(ctx context.Context, cli *client.Client, orgID, projectID string, spec sandbox.ProjectEngineMount) (string, error) {
	volName := projectEngineVolumeName(orgID, projectID, spec.VolumePrefix)
	if _, err := cli.VolumeInspect(ctx, volName); err == nil {
		return volName, nil
	}
	_, err := cli.VolumeCreate(ctx, volume.CreateOptions{
		Name: volName,
		Labels: map[string]string{
			"pine.managed":         "true",
			"pine.organization_id": strings.TrimSpace(orgID),
			"pine.project_id":      strings.TrimSpace(projectID),
			"pine.resource":        spec.ResourceKind,
		},
	})
	if err != nil {
		return "", fmt.Errorf("创建项目 %s 实例卷 %s 失败: %w", spec.Engine, volName, err)
	}
	return volName, nil
}

// CleanupProjectEngineVolumes 清理指定项目的全部外部引擎持久化实例卷（项目删除或重置时调用）。
func (d *Driver) CleanupProjectEngineVolumes(ctx context.Context, orgID, projectID string) error {
	if strings.TrimSpace(projectID) == "" {
		return nil
	}
	cli, err := d.getClient()
	if err != nil {
		return nil
	}
	var firstErr error
	for _, spec := range sandbox.ProjectEngineMounts() {
		if rerr := cli.VolumeRemove(ctx, projectEngineVolumeName(orgID, projectID, spec.VolumePrefix), true); rerr != nil && firstErr == nil {
			firstErr = rerr
		}
	}
	return firstErr
}

// TailOrgContainerLogs 使用官方 Docker SDK 校验容器 pine.organization_id 标签归属当前组织后再拉取最近 N 行日志，
// 防止仅凭容器名跨租户读取他人运行日志。
func TailOrgContainerLogs(ctx context.Context, containerName, orgID, tail string) (string, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return "", err
	}
	defer func() { _ = cli.Close() }()
	info, err := cli.ContainerInspect(ctx, containerName)
	if err != nil {
		return "", err
	}
	if info.Config == nil || strings.TrimSpace(info.Config.Labels["pine.organization_id"]) != strings.TrimSpace(orgID) {
		return "", fmt.Errorf("容器不存在或不属于当前组织")
	}
	rc, err := cli.ContainerLogs(ctx, containerName, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       tail,
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, rc); err != nil {
		_, _ = io.Copy(&out, rc)
	}
	return out.String(), nil
}
