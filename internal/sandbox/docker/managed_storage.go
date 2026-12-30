package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/docker/go-connections/nat"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"pine/internal/domain"
)

// ErrResourceNotInitialized 表示平台托管的数据资源尚未初始化过容器或持久化数据卷。
var ErrResourceNotInitialized = errors.New("平台托管数据资源尚未初始化")

const managedPGDB = "app"

// ManagedServicesResult 描述确保项目级持久化托管服务就绪后返回的网络与注入环境变量。
type ManagedServicesResult struct {
	NetworkName string
	EnvVars     map[string]string
}

// ManagedServiceSpec 封装单个平台托管存储资源的确定性容器/数据卷命名、每项目独立随机凭据与镜像规格。
type ManagedServiceSpec struct {
	Engine        string
	ContainerName string
	VolumeName    string
	NetworkName   string
	Image         string
	MountTarget   string
	Env           []string
	Cmd           []string
	EnvInjectKey  string
	EnvInjectVal  string
	ExtraEnv      map[string]string
	ExposePort    nat.Port
	Username      string
	Password      string
}

// IsPlatformManagedResource 判断项目存储资源是否属于本平台托管（排除外部接入 external / external_byo）。
func IsPlatformManagedResource(res domain.ProjectResource) bool {
	mode := strings.ToLower(strings.TrimSpace(res.ProvisionMode))
	return mode != "external_byo" && mode != "external"
}

// NormalizeManagedEngine 归一化平台托管存储引擎名称（postgres / redis / minio），不支持的引擎返回空串。
func NormalizeManagedEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "postgres", "postgresql":
		return "postgres"
	case "redis":
		return "redis"
	case "minio", "s3":
		return "minio"
	default:
		return ""
	}
}

// ProjectNetworkName 返回指定项目的持久化托管服务专属 Docker Bridge 网络名（按完整项目 ID 哈希，避免 UUIDv7 前缀碰撞）。
func ProjectNetworkName(projectID string) string {
	return "pine-proj-net-" + stableShortHash(projectID, 16)
}

// BuildManagedServiceSpec 根据租户、项目与资源元数据推导确定性的容器名、数据卷名与每资源独立高熵凭据。
func BuildManagedServiceSpec(orgID, projectID string, res domain.ProjectResource, derive func(scope, purpose string) string) (ManagedServiceSpec, bool) {
	engine := NormalizeManagedEngine(res.Engine)
	if engine == "" || !IsPlatformManagedResource(res) {
		return ManagedServiceSpec{}, false
	}
	projShort := stableShortHash(projectID, 16)
	resShort := stableShortHash(res.ID, 12)
	netName := ProjectNetworkName(projectID)
	containerName := fmt.Sprintf("pine-svc-%s-%s-%s", projShort, engine, resShort)
	volumeName := fmt.Sprintf("pine-vol-%s-%s-%s", projShort, engine, resShort)

	credScope := strings.TrimSpace(orgID) + ":" + strings.TrimSpace(projectID) + ":" + strings.TrimSpace(res.ID)
	derivePass := func(purpose string) string {
		if derive != nil {
			if v := strings.TrimSpace(derive(credScope, purpose)); v != "" {
				return v
			}
		}
		return stableShortHash("pine-svc-cred:"+credScope+":"+purpose, 32)
	}

	spec := ManagedServiceSpec{
		Engine:        engine,
		ContainerName: containerName,
		VolumeName:    volumeName,
		NetworkName:   netName,
		EnvInjectKey:  strings.TrimSpace(res.EnvInjectKey),
	}
	switch engine {
	case "postgres":
		pgUser := "pine_" + resShort[:8]
		pgPass := derivePass("postgres")
		spec.Username = pgUser
		spec.Password = pgPass
		spec.Image = "postgres:17-alpine"
		spec.MountTarget = "/var/lib/postgresql/data"
		spec.Env = []string{
			"POSTGRES_USER=" + pgUser,
			"POSTGRES_PASSWORD=" + pgPass,
			"POSTGRES_DB=" + managedPGDB,
		}
		if spec.EnvInjectKey == "" {
			spec.EnvInjectKey = "DATABASE_URL"
		}
		spec.EnvInjectVal = fmt.Sprintf("postgres://%s:%s@%s:5432/%s?sslmode=disable",
			pgUser, pgPass, containerName, managedPGDB)
	case "redis":
		redisPass := derivePass("redis")
		spec.Password = redisPass
		spec.Image = "redis:7-alpine"
		spec.MountTarget = "/data"
		spec.Cmd = []string{"redis-server", "--appendonly", "yes", "--save", "60", "1", "--requirepass", redisPass}
		if spec.EnvInjectKey == "" {
			spec.EnvInjectKey = "REDIS_URL"
		}
		spec.EnvInjectVal = fmt.Sprintf("redis://:%s@%s:6379/0", redisPass, containerName)
	case "minio":
		minioUser := "pine" + resShort[:10]
		minioPass := derivePass("minio")
		spec.Username = minioUser
		spec.Password = minioPass
		spec.Image = "minio/minio:latest"
		spec.MountTarget = "/data"
		spec.Env = []string{
			"MINIO_ROOT_USER=" + minioUser,
			"MINIO_ROOT_PASSWORD=" + minioPass,
		}
		spec.Cmd = []string{"server", "/data"}
		spec.ExposePort = nat.Port("9000/tcp")
		if spec.EnvInjectKey == "" {
			spec.EnvInjectKey = "S3_ENDPOINT"
		}
		spec.EnvInjectVal = fmt.Sprintf("http://%s:9000", containerName)
		spec.ExtraEnv = map[string]string{
			"MINIO_ACCESS_KEY": minioUser,
			"MINIO_SECRET_KEY": minioPass,
		}
	}
	return spec, true
}

// EnsureProjectServices 为指定项目确保所有平台托管存储（PG/Redis/MinIO）对应的持久化数据卷、
// 专属项目网络与运行中容器全部就绪；容器与数据卷按项目独立持久保存，不会随沙箱销毁而清空。
func (d *Driver) EnsureProjectServices(
	ctx context.Context,
	orgID, projectID string,
	resources []domain.ProjectResource,
	onProgress func(kind, text string),
) (ManagedServicesResult, error) {
	result := ManagedServicesResult{EnvVars: make(map[string]string)}
	specs := make([]ManagedServiceSpec, 0, len(resources))
	for _, res := range resources {
		if spec, ok := BuildManagedServiceSpec(orgID, projectID, res, d.deriveCred); ok {
			specs = append(specs, spec)
		}
	}
	if len(specs) == 0 {
		return result, nil
	}

	cli, err := d.getClient()
	if err != nil {
		return result, err
	}
	netName := ProjectNetworkName(projectID)
	if err := ensureProjectNetwork(ctx, cli, netName, orgID, projectID); err != nil {
		return result, err
	}
	result.NetworkName = netName

	for _, spec := range specs {
		if err := d.ensureManagedContainer(ctx, cli, orgID, projectID, spec, onProgress); err != nil {
			return result, err
		}
		if spec.EnvInjectKey != "" {
			result.EnvVars[spec.EnvInjectKey] = spec.EnvInjectVal
		}
		for k, v := range spec.ExtraEnv {
			if _, exists := result.EnvVars[k]; !exists {
				result.EnvVars[k] = v
			}
		}
	}
	return result, nil
}

func ensureProjectNetwork(ctx context.Context, cli *client.Client, netName, orgID, projectID string) error {
	if _, err := cli.NetworkInspect(ctx, netName, network.InspectOptions{}); err == nil {
		return nil
	}
	_, err := cli.NetworkCreate(ctx, netName, network.CreateOptions{
		Driver: "bridge",
		Labels: map[string]string{
			"pine.managed":         "true",
			"pine.organization_id": orgID,
			"pine.project_id":      projectID,
		},
	})
	if err != nil {
		// 并发创建同名网络时若已存在则视为就绪。
		if _, ierr := cli.NetworkInspect(ctx, netName, network.InspectOptions{}); ierr == nil {
			return nil
		}
		return fmt.Errorf("创建项目持久化服务网络 %s 失败: %w", netName, err)
	}
	return nil
}

func ensureManagedVolume(ctx context.Context, cli *client.Client, orgID, projectID string, spec ManagedServiceSpec) error {
	if _, err := cli.VolumeInspect(ctx, spec.VolumeName); err == nil {
		return nil
	}
	_, err := cli.VolumeCreate(ctx, volume.CreateOptions{
		Name: spec.VolumeName,
		Labels: map[string]string{
			"pine.managed":         "true",
			"pine.organization_id": orgID,
			"pine.project_id":      projectID,
			"pine.engine":          spec.Engine,
		},
	})
	if err != nil {
		return fmt.Errorf("创建持久化数据卷 %s 失败: %w", spec.VolumeName, err)
	}
	return nil
}

func (d *Driver) ensureManagedContainer(
	ctx context.Context,
	cli *client.Client,
	orgID, projectID string,
	spec ManagedServiceSpec,
	onProgress func(kind, text string),
) error {
	if err := ensureManagedVolume(ctx, cli, orgID, projectID, spec); err != nil {
		return err
	}
	if info, err := cli.ContainerInspect(ctx, spec.ContainerName); err == nil {
		// 确保容器挂在项目网络上，并在已停止时重新拉起。
		if info.NetworkSettings == nil || info.NetworkSettings.Networks[spec.NetworkName] == nil {
			_ = cli.NetworkConnect(ctx, spec.NetworkName, info.ID, nil)
		}
		if info.State == nil || !info.State.Running {
			emitProgress(onProgress, "info", fmt.Sprintf("正在启动项目持久化服务 %s...", spec.ContainerName))
			if err := cli.ContainerStart(ctx, info.ID, container.StartOptions{}); err != nil {
				return fmt.Errorf("启动项目持久化服务 %s 失败: %w", spec.ContainerName, err)
			}
			if err := waitManagedServiceReady(ctx, cli, spec); err != nil {
				return err
			}
			emitProgress(onProgress, "ok", fmt.Sprintf("✓ 项目持久化服务 %s 已就绪", spec.ContainerName))
		}
		return nil
	}

	emitProgress(onProgress, "info", fmt.Sprintf("正在初始化项目持久化服务 %s（镜像：%s，数据卷：%s）...", spec.ContainerName, spec.Image, spec.VolumeName))
	resolvedImg, err := d.ensureImage(ctx, cli, spec.Image, onProgress)
	if err != nil {
		return err
	}
	cfg := &container.Config{
		Image: resolvedImg,
		Env:   spec.Env,
		Cmd:   spec.Cmd,
		Labels: map[string]string{
			"pine.managed":         "true",
			"pine.organization_id": orgID,
			"pine.project_id":      projectID,
			"pine.engine":          spec.Engine,
			"pine.volume":          spec.VolumeName,
		},
	}
	hostCfg := &container.HostConfig{
		AutoRemove: false,
		RestartPolicy: container.RestartPolicy{
			Name: container.RestartPolicyUnlessStopped,
		},
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: spec.VolumeName, Target: spec.MountTarget},
		},
	}
	// 仅在控制面运行于宿主机（如 Windows/macOS Docker Desktop 无法直连容器网段）时按 127.0.0.1 随机端口映射 MinIO；
	// 生产容器化部署下控制面通过项目隔离网络直连 MinIO 9000，不暴露任何宿主机端口。
	if spec.ExposePort != "" && d.selfContainerID(ctx, cli) == "" {
		cfg.ExposedPorts = nat.PortSet{spec.ExposePort: struct{}{}}
		hostCfg.PortBindings = nat.PortMap{
			spec.ExposePort: {{HostIP: "127.0.0.1", HostPort: "0"}},
		}
	}

	resp, err := cli.ContainerCreate(ctx, cfg, hostCfg, &network.NetworkingConfig{
		EndpointsConfig: map[string]*network.EndpointSettings{spec.NetworkName: {}},
	}, nil, spec.ContainerName)
	if err != nil {
		return fmt.Errorf("创建项目持久化服务 %s 失败: %w", spec.ContainerName, err)
	}
	if err := cli.ContainerStart(ctx, resp.ID, container.StartOptions{}); err != nil {
		return fmt.Errorf("启动项目持久化服务 %s 失败: %w", spec.ContainerName, err)
	}
	if err := waitManagedServiceReady(ctx, cli, spec); err != nil {
		return err
	}
	emitProgress(onProgress, "ok", fmt.Sprintf("✓ 项目持久化服务 %s 已启动并绑定持久化数据卷", spec.ContainerName))
	return nil
}

func waitManagedServiceReady(ctx context.Context, cli *client.Client, spec ManagedServiceSpec) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var cmd []string
		switch spec.Engine {
		case "postgres":
			cmd = []string{"pg_isready", "-U", spec.Username, "-d", managedPGDB}
		case "redis":
			cmd = []string{"redis-cli", "-a", spec.Password, "--no-auth-warning", "ping"}
		case "minio":
			if endpoint, ok := resolveMinIOEndpoint(ctx, cli, spec); ok {
				conn, derr := net.DialTimeout("tcp", endpoint, 500*time.Millisecond)
				if derr == nil {
					_ = conn.Close()
					return nil
				}
			}
		}
		if len(cmd) > 0 {
			code, _, _, err := execInContainer(ctx, cli, spec.ContainerName, cmd)
			if err == nil && code == 0 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
	return fmt.Errorf("等待项目持久化服务 %s 就绪超时", spec.ContainerName)
}

func execInContainer(ctx context.Context, cli *client.Client, containerName string, cmd []string) (int, []byte, []byte, error) {
	execResp, err := cli.ContainerExecCreate(ctx, containerName, container.ExecOptions{
		Cmd:          cmd,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return -1, nil, nil, err
	}
	attach, err := cli.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		return -1, nil, nil, err
	}
	defer attach.Close()

	var stdout, stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(&stdout, &stderr, attach.Reader); err != nil {
		return -1, stdout.Bytes(), stderr.Bytes(), err
	}
	inspect, err := cli.ContainerExecInspect(ctx, execResp.ID)
	if err != nil {
		return -1, stdout.Bytes(), stderr.Bytes(), err
	}
	return inspect.ExitCode, stdout.Bytes(), stderr.Bytes(), nil
}

// ExportManagedResource 导出单个平台托管存储资源的业务数据：
// - PostgreSQL: pg_dump 标准 SQL（writeFile("<safeName>.sql", ...)）
// - Redis: 执行 SAVE 后导出 dump.rdb（writeFile("<safeName>/dump.rdb", ...)）
// - MinIO: 通过官方 minio-go S3 SDK 逐桶导出原始对象文件（writeFile("<safeName>/<bucket>/<key>", ...)）
// 若对应持久化数据卷与容器均不存在，返回 ErrResourceNotInitialized，由调用方按“未初始化跳过”处理。
func (d *Driver) ExportManagedResource(
	ctx context.Context,
	orgID, projectID string,
	res domain.ProjectResource,
	writeFile func(relPath string, r io.Reader) (int64, error),
) (filesExported int, totalBytes int64, err error) {
	spec, ok := BuildManagedServiceSpec(orgID, projectID, res, d.deriveCred)
	if !ok {
		return 0, 0, ErrResourceNotInitialized
	}
	cli, err := d.getClient()
	if err != nil {
		return 0, 0, fmt.Errorf("连接 Docker 引擎失败: %w", err)
	}

	_, volErr := cli.VolumeInspect(ctx, spec.VolumeName)
	info, ctrErr := cli.ContainerInspect(ctx, spec.ContainerName)
	if volErr != nil && ctrErr != nil {
		return 0, 0, ErrResourceNotInitialized
	}

	wasRunning := ctrErr == nil && info.State != nil && info.State.Running
	createdTemporarily := ctrErr != nil
	if !wasRunning {
		if err := ensureProjectNetwork(ctx, cli, spec.NetworkName, orgID, projectID); err != nil {
			return 0, 0, err
		}
		if err := d.ensureManagedContainer(ctx, cli, orgID, projectID, spec, nil); err != nil {
			return 0, 0, err
		}
		defer func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			timeout := 10
			_ = cli.ContainerStop(stopCtx, spec.ContainerName, container.StopOptions{Timeout: &timeout})
			if createdTemporarily {
				// 若导出前仅有持久化卷、无容器，导出后只清理临时容器，保留持久化数据卷。
				_ = cli.ContainerRemove(stopCtx, spec.ContainerName, container.RemoveOptions{Force: true, RemoveVolumes: false})
			}
		}()
	}

	switch spec.Engine {
	case "postgres":
		return exportPostgresContainer(ctx, cli, spec, writeFile)
	case "redis":
		return exportRedisContainer(ctx, cli, spec, writeFile)
	case "minio":
		return d.exportMinIOContainer(ctx, cli, spec, writeFile)
	default:
		return 0, 0, fmt.Errorf("不支持导出的托管存储引擎: %s", spec.Engine)
	}
}

func exportPostgresContainer(
	ctx context.Context,
	cli *client.Client,
	spec ManagedServiceSpec,
	writeFile func(relPath string, r io.Reader) (int64, error),
) (int, int64, error) {
	code, stdout, stderr, err := execInContainer(ctx, cli, spec.ContainerName, []string{
		"pg_dump",
		"-U", spec.Username,
		"-d", managedPGDB,
		"--clean",
		"--if-exists",
		"--no-owner",
		"--no-privileges",
	})
	if err != nil {
		return 0, 0, fmt.Errorf("执行 PostgreSQL pg_dump 失败: %w", err)
	}
	if code != 0 {
		return 0, 0, fmt.Errorf("PostgreSQL pg_dump 返回错误（退出码 %d）: %s", code, strings.TrimSpace(string(stderr)))
	}
	n, err := writeFile("dump.sql", bytes.NewReader(stdout))
	if err != nil {
		return 0, 0, err
	}
	return 1, n, nil
}

func exportRedisContainer(
	ctx context.Context,
	cli *client.Client,
	spec ManagedServiceSpec,
	writeFile func(relPath string, r io.Reader) (int64, error),
) (int, int64, error) {
	code, _, stderr, err := execInContainer(ctx, cli, spec.ContainerName, []string{"redis-cli", "-a", spec.Password, "--no-auth-warning", "SAVE"})
	if err != nil {
		return 0, 0, fmt.Errorf("触发 Redis SAVE 快照失败: %w", err)
	}
	if code != 0 {
		return 0, 0, fmt.Errorf("redis SAVE 返回错误（退出码 %d）: %s", code, strings.TrimSpace(string(stderr)))
	}

	rc, _, err := cli.CopyFromContainer(ctx, spec.ContainerName, "/data/dump.rdb")
	if err != nil {
		return 0, 0, fmt.Errorf("从 Redis 容器读取 dump.rdb 失败: %w", err)
	}
	defer func() { _ = rc.Close() }()

	tr := tar.NewReader(rc)
	for {
		hdr, terr := tr.Next()
		if terr == io.EOF {
			break
		}
		if terr != nil {
			return 0, 0, fmt.Errorf("解析 Redis dump.rdb 归档流失败: %w", terr)
		}
		if hdr.Typeflag == tar.TypeReg {
			n, werr := writeFile("dump.rdb", tr)
			if werr != nil {
				return 0, 0, werr
			}
			return 1, n, nil
		}
	}
	return 0, 0, fmt.Errorf("托管 Redis 容器中未找到有效 dump.rdb 文件")
}

func (d *Driver) exportMinIOContainer(
	ctx context.Context,
	cli *client.Client,
	spec ManagedServiceSpec,
	writeFile func(relPath string, r io.Reader) (int64, error),
) (int, int64, error) {
	// 当控制面运行在 Docker 容器中时，临时接入项目托管网络以直连 MinIO 9000 端口。
	if selfID := d.selfContainerID(ctx, cli); selfID != "" {
		_ = cli.NetworkConnect(ctx, spec.NetworkName, selfID, nil)
		defer func() {
			discCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = cli.NetworkDisconnect(discCtx, spec.NetworkName, selfID, false)
		}()
	}

	endpoint, ok := resolveMinIOEndpoint(ctx, cli, spec)
	if !ok {
		return 0, 0, fmt.Errorf("无法解析 MinIO 容器 %s 的可访问端点", spec.ContainerName)
	}

	mc, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(spec.Username, spec.Password, ""),
		Secure: false,
	})
	if err != nil {
		return 0, 0, fmt.Errorf("初始化 MinIO S3 客户端失败: %w", err)
	}

	buckets, err := mc.ListBuckets(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("列举 MinIO 存储桶失败: %w", err)
	}

	files := 0
	var total int64
	for _, b := range buckets {
		bucketName := sanitizeExportSegment(b.Name)
		if bucketName == "" {
			continue
		}
		for objInfo := range mc.ListObjects(ctx, b.Name, minio.ListObjectsOptions{Recursive: true}) {
			if objInfo.Err != nil {
				return files, total, fmt.Errorf("遍历存储桶 %s 对象失败: %w", b.Name, objInfo.Err)
			}
			// 跳过目录占位键。
			if strings.HasSuffix(objInfo.Key, "/") {
				continue
			}
			cleanKey := path.Clean(strings.TrimPrefix(strings.ReplaceAll(objInfo.Key, "\\", "/"), "/"))
			if cleanKey == "" || cleanKey == "." || strings.HasPrefix(cleanKey, "..") || strings.Contains(cleanKey, "/../") {
				continue
			}
			obj, gerr := mc.GetObject(ctx, b.Name, objInfo.Key, minio.GetObjectOptions{})
			if gerr != nil {
				return files, total, fmt.Errorf("读取 MinIO 对象 %s/%s 失败: %w", b.Name, objInfo.Key, gerr)
			}
			n, werr := writeFile(path.Join(bucketName, cleanKey), obj)
			_ = obj.Close()
			if werr != nil {
				return files, total, fmt.Errorf("写入 MinIO 对象 %s/%s 到导出包失败: %w", b.Name, objInfo.Key, werr)
			}
			files++
			total += n
		}
	}
	return files, total, nil
}

func resolveMinIOEndpoint(ctx context.Context, cli *client.Client, spec ManagedServiceSpec) (string, bool) {
	info, err := cli.ContainerInspect(ctx, spec.ContainerName)
	if err != nil || info.NetworkSettings == nil {
		return "", false
	}
	// 优先使用宿主机回环映射端口（兼容 Windows/macOS Docker Desktop 与 Linux 宿主机）。
	if bindings := info.NetworkSettings.Ports[nat.Port("9000/tcp")]; len(bindings) > 0 {
		for _, b := range bindings {
			if strings.TrimSpace(b.HostPort) != "" {
				host := strings.TrimSpace(b.HostIP)
				if host == "" || host == "0.0.0.0" || host == "::" {
					host = "127.0.0.1"
				}
				return net.JoinHostPort(host, b.HostPort), true
			}
		}
	}
	// 回退到项目桥接网络 IP（控制面运行在容器内时直连）。
	if netw, ok := info.NetworkSettings.Networks[spec.NetworkName]; ok && netw != nil && strings.TrimSpace(netw.IPAddress) != "" {
		return net.JoinHostPort(netw.IPAddress, "9000"), true
	}
	for _, netw := range info.NetworkSettings.Networks {
		if netw != nil && strings.TrimSpace(netw.IPAddress) != "" {
			return net.JoinHostPort(netw.IPAddress, "9000"), true
		}
	}
	return "", false
}

func sanitizeExportSegment(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.ReplaceAll(s, "\\", "_")
	if s == "" || s == "." || s == ".." {
		return ""
	}
	return s
}
