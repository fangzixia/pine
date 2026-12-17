// Package deploy 提供受控部署目标适配器（Blue-Green Deployer 守卫、Docker 本地与远程 SSH 宿主机），不包含 Vercel/Cloudflare。
package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// Request 描述一次向目标环境发起的部署请求。
type Request struct {
	DeploymentID string `json:"deployment_id"`
	ProjectSlug  string `json:"project_slug"`
	RepoURL      string `json:"repo_url"`
	CommitSHA    string `json:"commit_sha"`
	VersionTag   string `json:"version_tag"`
	Environment  string `json:"environment"`
	TargetURL    string `json:"target_url,omitempty"`
	Image        string `json:"image,omitempty"`
	ContextDir   string `json:"context_dir,omitempty"`
	AppPort      int    `json:"app_port,omitempty"`
	HealthPath   string `json:"health_path"`
	BuildCmd     string `json:"build_cmd"`
	StartCmd     string `json:"start_cmd"`
}

// Result 记录部署适配器执行结果。
type Result struct {
	Status     string `json:"status"` // active | rolled_back | failed
	Slot       string `json:"slot,omitempty"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
}

// Provider 定义所有部署适配器必须实现的统一接口。
type Provider interface {
	Name() string
	Deploy(ctx context.Context, req Request) (*Result, error)
}

// Registry 统一管理并按名称解析项目配置的部署适配器。
type Registry struct {
	providers map[string]Provider
}

// NewRegistry 创建部署适配器注册表。
func NewRegistry(deployerURL, deployerToken string) *Registry {
	return &Registry{
		providers: map[string]Provider{
			"deployer_bluegreen": NewBlueGreenDeployerProvider(deployerURL, deployerToken),
			"docker_local":       NewDockerSSHProvider("docker_local"),
			"docker_ssh":         NewDockerSSHProvider("docker_ssh"),
		},
	}
}

// Resolve 根据部署目标名称返回对应部署适配器。
func (r *Registry) Resolve(name string) Provider {
	if p, ok := r.providers[name]; ok {
		return p
	}
	return r.providers["deployer_bluegreen"]
}

// BlueGreenDeployerProvider 对接独立 cmd/deployer 蓝绿发布守卫。
type BlueGreenDeployerProvider struct {
	deployerURL string
	token       string
	httpClient  *http.Client
}

// NewBlueGreenDeployerProvider 创建蓝绿守卫部署适配器。
func NewBlueGreenDeployerProvider(deployerURL, token string) *BlueGreenDeployerProvider {
	return &BlueGreenDeployerProvider{
		deployerURL: strings.TrimRight(deployerURL, "/"),
		token:       token,
		httpClient:  &http.Client{Timeout: 90 * time.Second},
	}
}

// Name 返回适配器名称。
func (b *BlueGreenDeployerProvider) Name() string { return "deployer_bluegreen" }

// Deploy 向独立 cmd/deployer 发送受控发布请求，由守卫执行构建、/api/health 探活与原子切流或回滚。
func (b *BlueGreenDeployerProvider) Deploy(ctx context.Context, req Request) (*Result, error) {
	payload, _ := json.Marshal(req)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, b.deployerURL+"/internal/deploy", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	if b.token != "" {
		httpReq.Header.Set("X-Deployer-Token", b.token)
		httpReq.Header.Set("Authorization", "Bearer "+b.token)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := b.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("连接蓝绿发布守卫失败: %w", err)
	}
	defer resp.Body.Close()

	var parsed struct {
		Status     string `json:"status"`
		ActiveSlot string `json:"active_slot"`
		Slot       string `json:"slot"`
		Error      string `json:"error"`
		Message    string `json:"message"`
		RolledBack bool   `json:"rolled_back"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("解析发布守卫响应失败: %w", err)
	}
	slot := parsed.Slot
	if slot == "" {
		slot = parsed.ActiveSlot
	}
	msg := parsed.Message
	if msg == "" {
		msg = parsed.Error
	}
	if resp.StatusCode >= 300 || parsed.RolledBack {
		status := "failed"
		if parsed.RolledBack {
			status = "rolled_back"
		}
		return &Result{
			Status:     status,
			Slot:       slot,
			Message:    msg,
			DurationMS: time.Since(start).Milliseconds(),
		}, fmt.Errorf("发布守卫返回异常 (%d): %s", resp.StatusCode, msg)
	}
	return &Result{
		Status:     "active",
		Slot:       slot,
		Message:    fmt.Sprintf("已切换至 %s 槽位 (%s)", slot, req.VersionTag),
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

// DockerSSHProvider 实现标准 Docker 本地或远程 SSH 宿主机真实部署适配器。
type DockerSSHProvider struct {
	mode string // docker_local | docker_ssh
}

// NewDockerSSHProvider 创建 Docker/SSH 部署适配器。
func NewDockerSSHProvider(mode string) *DockerSSHProvider {
	return &DockerSSHProvider{mode: mode}
}

// Name 返回适配器名称。
func (d *DockerSSHProvider) Name() string { return d.mode }

// Deploy 执行容器化镜像构建/拉取、旧容器替换与健康探活。
func (d *DockerSSHProvider) Deploy(ctx context.Context, req Request) (*Result, error) {
	start := time.Now()
	containerName := fmt.Sprintf("mx-%s-%s", sanitizeToken(req.ProjectSlug), sanitizeToken(req.Environment))
	image := req.Image
	if image == "" {
		image = fmt.Sprintf("matrix/%s:%s", sanitizeToken(req.ProjectSlug), sanitizeToken(req.VersionTag))
	}
	port := req.AppPort
	if port <= 0 {
		port = 8080
	}

	if d.mode == "docker_ssh" {
		sshHost := strings.TrimSpace(req.TargetURL)
		if sshHost == "" {
			return nil, fmt.Errorf("docker_ssh 部署缺少目标主机地址 (target_url)")
		}
		remoteCmd := fmt.Sprintf(
			"docker rm -f %s >/dev/null 2>&1 || true; docker run -d --restart=unless-stopped --name %s -p %d:%d %s",
			containerName, containerName, port, port, image,
		)
		if out, err := runCmd(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", sshHost, remoteCmd); err != nil {
			return &Result{Status: "failed", Message: out, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("SSH Docker 部署失败: %w", err)
		}
		return &Result{
			Status:     "active",
			Message:    fmt.Sprintf("[docker_ssh:%s] 容器 %s 已启动 (%s)", sshHost, containerName, req.VersionTag),
			DurationMS: time.Since(start).Milliseconds(),
		}, nil
	}

	// docker_local 模式：若指定了构建目录则先构建镜像，随后重建容器并探测健康端点。
	if req.ContextDir != "" {
		if out, err := runCmd(ctx, "docker", "build", "-t", image, req.ContextDir); err != nil {
			return &Result{Status: "failed", Message: out, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("构建本地 Docker 镜像失败: %w", err)
		}
	}
	_, _ = runCmd(ctx, "docker", "rm", "-f", containerName)
	if out, err := runCmd(ctx, "docker", "run", "-d", "--restart=unless-stopped", "--name", containerName, "-p", fmt.Sprintf("%d:%d", port, port), image); err != nil {
		return &Result{Status: "failed", Message: out, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("启动本地 Docker 容器失败: %w", err)
	}

	healthPath := req.HealthPath
	if healthPath == "" {
		healthPath = "/api/health"
	}
	if err := pollHealth(ctx, fmt.Sprintf("http://127.0.0.1:%d%s", port, healthPath), 10*time.Second); err != nil {
		return &Result{Status: "failed", Message: err.Error(), DurationMS: time.Since(start).Milliseconds()}, err
	}

	return &Result{
		Status:     "active",
		Message:    fmt.Sprintf("[docker_local] 容器 %s 健康就绪 (%s)", containerName, req.VersionTag),
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

func runCmd(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

func pollHealth(ctx context.Context, targetURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	return fmt.Errorf("容器健康检查超时: %s", targetURL)
}

func sanitizeToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "app"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
