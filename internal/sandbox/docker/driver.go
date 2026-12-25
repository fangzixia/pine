// Package docker 基于官方 Docker Engine SDK (github.com/docker/docker/client) 实现隔离容器沙箱驱动，
// 支持专属 Bridge 网络、PostgreSQL/Redis/MinIO Sidecar 自动拉起、Exec 复用与容器资源清理。
package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"matrix/internal/sandbox"
)

// Driver 封装基于官方 Docker Engine SDK 的隔离容器沙箱实现。
type Driver struct {
	mu  sync.Mutex
	cli *client.Client
}

// NewDriver 创建 Docker 沙箱驱动（延迟初始化 Docker Socket 客户端，无本地 Docker Daemon 时不阻断控制面启动）。
func NewDriver() *Driver { return &Driver{} }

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
	// 仅透传不含凭据的代理配置，避免把代理账号密码泄露进沙箱环境。
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" && !strings.Contains(val, "@") {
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

// ensureImage 检查本地 Docker 是否已有目标镜像，缺失时通过官方 SDK 自动拉取，避免直接创建容器报 No such image。
func (d *Driver) ensureImage(ctx context.Context, cli *client.Client, img string) error {
	if _, err := cli.ImageInspect(ctx, img); err == nil {
		return nil
	}
	pullCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	rc, err := cli.ImagePull(pullCtx, img, imagetypes.PullOptions{})
	if err != nil {
		return fmt.Errorf("自动拉取镜像 %s 失败: %w", img, err)
	}
	defer rc.Close()
	if _, err := io.Copy(io.Discard, rc); err != nil {
		return fmt.Errorf("下载镜像 %s 数据流中断: %w", img, err)
	}
	return nil
}

// Create 创建专属隔离 Bridge 网络、按需拉起资源 Sidecar 并启动工作容器。
func (d *Driver) Create(ctx context.Context, spec sandbox.CreateSpec) (*sandbox.Instance, error) {
	cli, err := d.getClient()
	if err != nil {
		return nil, err
	}
	shortID := spec.SandboxID[:min(12, len(spec.SandboxID))]
	netName := "mx-net-" + shortID
	containerName := "mx-sbx-" + shortID

	if _, err := cli.NetworkCreate(ctx, netName, network.CreateOptions{Driver: "bridge"}); err != nil {
		return nil, fmt.Errorf("创建 Docker 隔离网络失败: %w", err)
	}

	envMap := make(map[string]string, len(spec.EnvVars)+len(defaultSandboxEnv()))
	maps.Copy(envMap, defaultSandboxEnv())
	maps.Copy(envMap, spec.EnvVars)

	startSidecar := func(scName, img string, env []string, cmd []string) error {
		if err := d.ensureImage(ctx, cli, img); err != nil {
			return err
		}
		resp, cerr := cli.ContainerCreate(ctx,
			&container.Config{Image: img, Env: env, Cmd: cmd},
			&container.HostConfig{AutoRemove: false},
			&network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{netName: {}}},
			nil, scName,
		)
		if cerr != nil {
			return cerr
		}
		return cli.ContainerStart(ctx, resp.ID, container.StartOptions{})
	}

	// 根据项目资源声明拉起隔离 Sidecar 并注入连接环境变量。
	for _, res := range spec.Resources {
		if res.ProvisionMode == "external_byo" {
			continue
		}
		switch strings.ToLower(res.Engine) {
		case "postgres", "postgresql":
			scName := "mx-pg-" + shortID
			if err := startSidecar(scName, "postgres:17-alpine",
				[]string{"POSTGRES_USER=matrix", "POSTGRES_PASSWORD=matrix", "POSTGRES_DB=app"}, nil); err != nil {
				_ = d.Destroy(ctx, spec.SandboxID)
				return nil, fmt.Errorf("启动 PostgreSQL Sidecar 失败: %w", err)
			}
			key := res.EnvInjectKey
			if key == "" {
				key = "DATABASE_URL"
			}
			envMap[key] = fmt.Sprintf("postgres://matrix:matrix@%s:5432/app?sslmode=disable", scName)

		case "redis":
			scName := "mx-redis-" + shortID
			if err := startSidecar(scName, "redis:7-alpine", nil, nil); err != nil {
				_ = d.Destroy(ctx, spec.SandboxID)
				return nil, fmt.Errorf("启动 Redis Sidecar 失败: %w", err)
			}
			key := res.EnvInjectKey
			if key == "" {
				key = "REDIS_URL"
			}
			envMap[key] = fmt.Sprintf("redis://%s:6379/0", scName)

		case "minio", "s3":
			scName := "mx-minio-" + shortID
			if err := startSidecar(scName, "minio/minio:latest",
				[]string{"MINIO_ROOT_USER=minioadmin", "MINIO_ROOT_PASSWORD=minioadmin"}, []string{"server", "/data"}); err != nil {
				_ = d.Destroy(ctx, spec.SandboxID)
				return nil, fmt.Errorf("启动 MinIO Sidecar 失败: %w", err)
			}
			key := res.EnvInjectKey
			if key == "" {
				key = "S3_ENDPOINT"
			}
			envMap[key] = fmt.Sprintf("http://%s:9000", scName)
		}
	}

	image := strings.TrimSpace(spec.RuntimeImage)
	if image == "" {
		image = "debian:bookworm-slim"
	}
	if err := d.ensureImage(ctx, cli, image); err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("准备沙箱镜像失败: %w", err)
	}
	envSlice := make([]string, 0, len(envMap))
	for k, v := range envMap {
		envSlice = append(envSlice, k+"="+v)
	}

	// 构建缓存卷按租户隔离，避免多租户共享 mx-cache-* 卷导致依赖缓存投毒或串扰；
	// 同时设置 CPU 与进程数上限，防止单个沙箱耗尽宿主机资源。
	cacheSuffix := "shared"
	if tenant := strings.TrimSpace(spec.OrganizationID); tenant != "" {
		if len(tenant) > 8 {
			tenant = tenant[:8]
		}
		cacheSuffix = tenant
	}
	pidsLimit := int64(512)
	created, err := cli.ContainerCreate(ctx,
		&container.Config{
			Image:      image,
			WorkingDir: "/workspace",
			Env:        envSlice,
			Cmd:        []string{"sleep", "infinity"},
		},
		&container.HostConfig{
			Mounts: []mount.Mount{
				{Type: mount.TypeVolume, Source: "mx-cache-m2-" + cacheSuffix, Target: "/root/.m2"},
				{Type: mount.TypeVolume, Source: "mx-cache-npm-" + cacheSuffix, Target: "/root/.npm"},
				{Type: mount.TypeVolume, Source: "mx-cache-gomod-" + cacheSuffix, Target: "/go/pkg/mod"},
				{Type: mount.TypeVolume, Source: "mx-cache-pip-" + cacheSuffix, Target: "/root/.cache/pip"},
				{Type: mount.TypeVolume, Source: "mx-cache-playwright-" + cacheSuffix, Target: "/opt/ms-playwright"},
				{Type: mount.TypeVolume, Source: "mx-cache-puppeteer-" + cacheSuffix, Target: "/opt/puppeteer"},
				{Type: mount.TypeVolume, Source: "mx-cache-apt-" + cacheSuffix, Target: "/var/cache/apt/archives"},
			},
			Resources: container.Resources{
				Memory:    3 * 1024 * 1024 * 1024, // 单沙箱 3GB 内存上限，保障 Maven/Vite/Go 编译流畅
				NanoCPUs:  2_000_000_000,          // 最多 2 vCPU，防止多沙箱并发时互相拖垮
				PidsLimit: &pidsLimit,             // 进程数上限，防止 fork 炸弹
			},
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
	containerName := "mx-sbx-" + id[:min(12, len(id))]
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
	containerName := "mx-sbx-" + id[:min(12, len(id))]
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
	_, _ = stdcopy.StdCopy(&stdout, &stderr, attach.Reader)

	inspect, ierr := cli.ContainerExecInspect(ctx, execResp.ID)
	code := 0
	if ierr == nil {
		code = inspect.ExitCode
	}
	if onOutput != nil && stdout.Len() > 0 {
		onOutput("stdout", stdout.String())
	}
	if onOutput != nil && stderr.Len() > 0 {
		onOutput("stderr", stderr.String())
	}
	return &sandbox.ExecResult{
		ExitCode: code,
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Duration: time.Since(start),
	}, nil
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
	containerName := "mx-sbx-" + id[:min(12, len(id))]
	dir := path.Dir(safe)
	if dir != "" && dir != "." {
		_, _ = d.Exec(ctx, id, sandbox.ExecCmd{Command: "mkdir -p " + dir}, nil)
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

// ListFiles 列出容器工作区文件列表。
func (d *Driver) ListFiles(ctx context.Context, id, _ string) ([]sandbox.FileEntry, error) {
	res, err := d.Exec(ctx, id, sandbox.ExecCmd{Command: "find . -maxdepth 4 -not -path '*/.git*'"}, nil)
	if err != nil {
		return nil, err
	}
	var out []sandbox.FileEntry
	for line := range strings.SplitSeq(strings.TrimSpace(res.Stdout), "\n") {
		if line == "" || line == "." {
			continue
		}
		out = append(out, sandbox.FileEntry{Path: strings.TrimPrefix(line, "./")})
	}
	return out, nil
}

// StartApp 在容器内后台启动预览服务并返回内部访问地址。
func (d *Driver) StartApp(ctx context.Context, id string, spec sandbox.StartAppSpec) (string, error) {
	cli, err := d.getClient()
	if err != nil {
		return "", err
	}
	containerName := "mx-sbx-" + id[:min(12, len(id))]
	port := spec.AppPort
	if port <= 0 {
		port = 8080
	}
	// 把应用端口与启动环境变量注入进程，保证应用监听在平台约定端口上。
	envSlice := []string{fmt.Sprintf("PORT=%d", port), fmt.Sprintf("MATRIX_APP_PORT=%d", port)}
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
	// 返回容器在隔离网络中的可达 IP，确保控制面预览代理可直接访问（容器名仅容器内可解析）。
	inspect, ierr := cli.ContainerInspect(ctx, containerName)
	endpointHost := containerName
	if ierr == nil && inspect.NetworkSettings != nil {
		if ip := strings.TrimSpace(inspect.NetworkSettings.IPAddress); ip != "" {
			endpointHost = ip
		}
		for _, netw := range inspect.NetworkSettings.Networks {
			if netw != nil && strings.TrimSpace(netw.IPAddress) != "" {
				endpointHost = netw.IPAddress
				break
			}
		}
	}
	return fmt.Sprintf("http://%s:%d", endpointHost, port), nil
}

// Destroy 删除沙箱容器、关联 Sidecar 与专属网络。
func (d *Driver) Destroy(ctx context.Context, id string) error {
	cli, err := d.getClient()
	if err != nil {
		return nil
	}
	shortID := id[:min(12, len(id))]
	for _, prefix := range []string{"mx-sbx-", "mx-pg-", "mx-redis-", "mx-minio-"} {
		_ = cli.ContainerRemove(ctx, prefix+shortID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}
	_ = cli.NetworkRemove(ctx, "mx-net-"+shortID)
	return nil
}

// TailContainerLogs 使用官方 Docker SDK 拉取指定容器最近 N 行日志。
func TailContainerLogs(ctx context.Context, containerName string, tail string) (string, error) {
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return "", err
	}
	defer func() { _ = cli.Close() }()
	rc, err := cli.ContainerLogs(ctx, containerName, container.LogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Tail:       tail,
	})
	if err != nil {
		return "", err
	}
	defer rc.Close()
	var out bytes.Buffer
	if _, err := stdcopy.StdCopy(&out, &out, rc); err != nil {
		// 非多路复用流（如 TTY 容器）直接回退读取
		_, _ = io.Copy(&out, rc)
	}
	return out.String(), nil
}
