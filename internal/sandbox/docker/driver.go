// Package docker 实现标准 Docker 容器沙箱驱动，支持专属网络与预览期 PostgreSQL/Redis/MinIO Sidecar 自动拉起。
package docker

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os/exec"
	"strings"
	"time"

	"matrix/internal/sandbox"
)

// Driver 封装基于 Docker CLI 的隔离容器沙箱实现。
type Driver struct{}

// NewDriver 创建 Docker 沙箱驱动。
func NewDriver() *Driver { return &Driver{} }

// Name 返回驱动标识。
func (d *Driver) Name() string { return "docker" }

// Create 创建专属隔离 Bridge 网络、按需拉起资源 Sidecar 并启动工作容器。
func (d *Driver) Create(ctx context.Context, spec sandbox.CreateSpec) (*sandbox.Instance, error) {
	shortID := spec.SandboxID[:min(12, len(spec.SandboxID))]
	netName := "mx-net-" + shortID
	containerName := "mx-sbx-" + shortID

	if _, err := runDocker(ctx, "network", "create", netName); err != nil {
		return nil, fmt.Errorf("创建 Docker 隔离网络失败: %w", err)
	}

	envMap := make(map[string]string, len(spec.EnvVars))
	maps.Copy(envMap, spec.EnvVars)

	// 根据项目资源声明拉起隔离 Sidecar 并注入连接环境变量。
	for _, res := range spec.Resources {
		if res.ProvisionMode == "external_byo" {
			continue
		}
		switch strings.ToLower(res.Engine) {
		case "postgres", "postgresql":
			scName := "mx-pg-" + shortID
			if _, err := runDocker(ctx, "run", "-d", "--name", scName, "--network", netName,
				"-e", "POSTGRES_USER=matrix", "-e", "POSTGRES_PASSWORD=matrix", "-e", "POSTGRES_DB=app",
				"postgres:17-alpine"); err != nil {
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
			if _, err := runDocker(ctx, "run", "-d", "--name", scName, "--network", netName, "redis:7-alpine"); err != nil {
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
			if _, err := runDocker(ctx, "run", "-d", "--name", scName, "--network", netName,
				"-e", "MINIO_ROOT_USER=minioadmin", "-e", "MINIO_ROOT_PASSWORD=minioadmin",
				"minio/minio:latest", "server", "/data"); err != nil {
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

	image := spec.RuntimeImage
	if image == "" {
		image = "golang:1.27-bookworm"
	}

	args := []string{"run", "-d", "--name", containerName, "--network", netName, "-w", "/workspace"}
	for k, v := range envMap {
		args = append(args, "-e", k+"="+v)
	}
	args = append(args, image, "sleep", "infinity")

	out, err := runDocker(ctx, args...)
	if err != nil {
		_ = d.Destroy(ctx, spec.SandboxID)
		return nil, fmt.Errorf("启动沙箱容器失败: %w", err)
	}

	return &sandbox.Instance{
		ID:         spec.SandboxID,
		Driver:     d.Name(),
		ExternalID: strings.TrimSpace(out),
		WorkDir:    "/workspace",
		Status:     "running",
		StartedAt:  time.Now(),
	}, nil
}

// Exec 在运行中的容器内执行命令。
func (d *Driver) Exec(ctx context.Context, id string, cmdSpec sandbox.ExecCmd, onOutput func(stream, chunk string)) (*sandbox.ExecResult, error) {
	containerName := "mx-sbx-" + id[:min(12, len(id))]
	start := time.Now()
	out, err := runDocker(ctx, "exec", containerName, "sh", "-c", cmdSpec.Command)
	dur := time.Since(start)
	if onOutput != nil && out != "" {
		onOutput("stdout", out)
	}
	code := 0
	stderr := ""
	if err != nil {
		code = 1
		stderr = err.Error()
	}
	return &sandbox.ExecResult{ExitCode: code, Stdout: out, Stderr: stderr, Duration: dur}, nil
}

// ReadFile 读取容器内文件内容。
func (d *Driver) ReadFile(ctx context.Context, id, relPath string) ([]byte, error) {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(relPath, "/"))
	if err != nil {
		return nil, err
	}
	res, err := d.Exec(ctx, id, sandbox.ExecCmd{Command: "cat " + safe}, nil)
	if err != nil {
		return nil, err
	}
	return []byte(res.Stdout), nil
}

// WriteFile 将内容写入容器工作区文件。
func (d *Driver) WriteFile(ctx context.Context, id, relPath string, data []byte) error {
	safe, err := sandbox.SafeRelPath(strings.TrimPrefix(relPath, "/"))
	if err != nil {
		return err
	}
	containerName := "mx-sbx-" + id[:min(12, len(id))]
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", containerName, "sh", "-c", "mkdir -p $(dirname "+safe+") && cat > "+safe)
	cmd.Stdin = bytes.NewReader(data)
	return cmd.Run()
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
	containerName := "mx-sbx-" + id[:min(12, len(id))]
	if _, err := runDocker(ctx, "exec", "-d", containerName, "sh", "-c", spec.StartCmd); err != nil {
		return "", err
	}
	port := spec.AppPort
	if port <= 0 {
		port = 8080
	}
	return fmt.Sprintf("http://%s:%d", containerName, port), nil
}

// Destroy 删除沙箱容器、关联 Sidecar 与专属网络。
func (d *Driver) Destroy(ctx context.Context, id string) error {
	shortID := id[:min(12, len(id))]
	for _, prefix := range []string{"mx-sbx-", "mx-pg-", "mx-redis-", "mx-minio-"} {
		_, _ = runDocker(ctx, "rm", "-f", prefix+shortID)
	}
	_, _ = runDocker(ctx, "network", "rm", "mx-net-"+shortID)
	return nil
}

func runDocker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
