// Package deploy 提供受控部署目标适配器（Docker 本地与纯 Go golang.org/x/crypto/ssh 远程宿主机部署），不包含 Vercel/Cloudflare。
package deploy

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"pine/internal/netguard"
)

// Request 描述一次向目标环境发起的部署请求。
type Request struct {
	OrganizationID string            `json:"organization_id"`
	DeploymentID   string            `json:"deployment_id"`
	ProjectSlug    string            `json:"project_slug"`
	RepoURL        string            `json:"repo_url"`
	CommitSHA      string            `json:"commit_sha"`
	VersionTag     string            `json:"version_tag"`
	Environment    string            `json:"environment"`
	TargetURL      string            `json:"target_url,omitempty"`
	Image          string            `json:"image,omitempty"`
	ContextDir     string            `json:"context_dir,omitempty"`
	AppPort        int               `json:"app_port,omitempty"`
	HealthPath     string            `json:"health_path"`
	BuildCmd       string            `json:"build_cmd"`
	StartCmd       string            `json:"start_cmd"`
	Network        string            `json:"network,omitempty"`
	EnvVars        map[string]string `json:"-"`
	SSHPort        string            `json:"ssh_port,omitempty"`
	SSHKey         string            `json:"-"`
}

// Result 记录部署适配器执行结果。
type Result struct {
	Status     string `json:"status"` // active | rolled_back | failed
	Slot       string `json:"slot,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	HostPort   int    `json:"host_port,omitempty"`
	Message    string `json:"message"`
	DurationMS int64  `json:"duration_ms"`
}

// LocalContainerName 按组织哈希、项目 slug 与环境名生成租户隔离的本地部署容器名，杜绝跨租户命名冲突。
func LocalContainerName(orgID, slug, env string) string {
	orgPrefix := orgShortHash(orgID)
	if env == "" {
		env = "production"
	}
	return fmt.Sprintf("pine-%s-%s-%s", orgPrefix, sanitizeToken(slug), sanitizeToken(env))
}

func orgShortHash(orgID string) string {
	trimmed := strings.TrimSpace(orgID)
	if trimmed == "" {
		return "default"
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])[:8]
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
func NewRegistry() *Registry {
	return &Registry{
		providers: map[string]Provider{
			"docker_local": NewDockerSSHProvider("docker_local"),
			"docker_ssh":   NewDockerSSHProvider("docker_ssh"),
		},
	}
}

// Resolve 根据部署目标名称返回对应部署适配器。
func (r *Registry) Resolve(name string) Provider {
	if p, ok := r.providers[name]; ok {
		return p
	}
	return r.providers["docker_local"]
}

// DockerSSHProvider 实现标准 Docker 本地或纯 Go SSH 远程宿主机真实部署适配器。
type DockerSSHProvider struct {
	mode string // docker_local | docker_ssh
}

// NewDockerSSHProvider 创建 Docker/SSH 部署适配器。
func NewDockerSSHProvider(mode string) *DockerSSHProvider {
	return &DockerSSHProvider{mode: mode}
}

// Name 返回适配器名称。
func (d *DockerSSHProvider) Name() string { return d.mode }

// Deploy 执行容器化镜像构建/拉取（或历史版本镜像直启回滚）、旧容器替换与健康探活。
func (d *DockerSSHProvider) Deploy(ctx context.Context, req Request) (*Result, error) {
	start := time.Now()
	containerName := LocalContainerName(req.OrganizationID, req.ProjectSlug, req.Environment)
	image := req.Image
	if image == "" {
		image = fmt.Sprintf("pine/%s-%s:%s", orgShortHash(req.OrganizationID), sanitizeToken(req.ProjectSlug), sanitizeToken(req.VersionTag))
	}
	port := req.AppPort
	if port <= 0 {
		port = 8080
	}

	if d.mode == "docker_ssh" {
		return d.deployViaSSH(ctx, start, req, containerName, image, port)
	}

	// docker_local 模式：若指定了构建目录则先构建镜像（回滚时 ContextDir 为空，直接复用历史镜像标签）。
	if req.ContextDir != "" {
		if out, err := runCmd(ctx, "docker", "build", "-t", image, req.ContextDir); err != nil {
			return &Result{Status: "failed", Message: out, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("构建本地 Docker 镜像失败: %w", err)
		}
	}
	_, _ = runCmd(ctx, "docker", "rm", "-f", containerName)
	// 绑定 127.0.0.1 随机临时宿主端口，彻底消除多租户项目在宿主机 8080 等固定端口上的碰撞，同时打上组织归属标签。
	runArgs := []string{
		"run", "-d", "--restart=unless-stopped",
		"--name", containerName,
		"--label", "pine.managed=true",
		"--label", "pine.deploy=true",
		"--label", "pine.organization_id=" + strings.TrimSpace(req.OrganizationID),
		"--label", "pine.project_slug=" + sanitizeToken(req.ProjectSlug),
		"--security-opt", "no-new-privileges:true",
		"-p", fmt.Sprintf("127.0.0.1:0:%d", port),
	}
	if netName := strings.TrimSpace(req.Network); netName != "" {
		runArgs = append(runArgs, "--network", netName)
	}
	for k, v := range req.EnvVars {
		if strings.TrimSpace(k) != "" {
			runArgs = append(runArgs, "-e", k+"="+v)
		}
	}
	runArgs = append(runArgs, image)
	if out, err := runCmd(ctx, "docker", runArgs...); err != nil {
		return &Result{Status: "failed", Message: out, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("启动本地 Docker 容器失败: %w", err)
	}

	hostPort, perr := resolveMappedHostPort(ctx, containerName, port)
	if perr != nil {
		return &Result{Status: "failed", Message: perr.Error(), DurationMS: time.Since(start).Milliseconds()}, perr
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", hostPort)
	healthPath := req.HealthPath
	if healthPath == "" {
		healthPath = "/api/health"
	}
	if err := pollHealth(ctx, endpoint+healthPath, 10*time.Second); err != nil {
		return &Result{Status: "failed", Message: err.Error(), DurationMS: time.Since(start).Milliseconds()}, err
	}

	return &Result{
		Status:     "active",
		Endpoint:   endpoint,
		HostPort:   hostPort,
		Message:    fmt.Sprintf("[docker_local] 容器 %s 健康就绪（内部端口 %d，%s）", containerName, hostPort, req.VersionTag),
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

func resolveMappedHostPort(ctx context.Context, containerName string, containerPort int) (int, error) {
	out, err := runCmd(ctx, "docker", "port", containerName, fmt.Sprintf("%d/tcp", containerPort))
	if err != nil {
		return 0, fmt.Errorf("解析本地部署容器端口映射失败: %w", err)
	}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		_, portStr, splitErr := net.SplitHostPort(line)
		if splitErr != nil {
			continue
		}
		if p, aerr := strconv.Atoi(portStr); aerr == nil && p > 0 {
			return p, nil
		}
	}
	return 0, fmt.Errorf("未能从 docker port 输出解析宿主机端口: %s", strings.TrimSpace(out))
}

func (d *DockerSSHProvider) deployViaSSH(ctx context.Context, start time.Time, req Request, containerName, image string, port int) (*Result, error) {
	sshHost := strings.TrimSpace(req.TargetURL)
	if sshHost == "" {
		return nil, fmt.Errorf("docker_ssh 部署缺少目标主机地址 (DEPLOY_SSH_HOST)")
	}
	runner, err := NewSSHRunner(sshHost, req.SSHPort, "root", req.SSHKey)
	if err != nil {
		return nil, err
	}
	defer runner.Close()

	containerPort := port
	safeImage := shellSingleQuote(sanitizeImageRef(image))
	envFlags := buildSSHEnvFlags(req.EnvVars)
	var out string
	if req.ContextDir != "" {
		// 若静态 HTML 仓库缺少 Dockerfile，自动生成轻量 nginx:alpine 容器镜像定义。
		dockerfilePath := filepath.Join(req.ContextDir, "Dockerfile")
		if _, statErr := os.Stat(dockerfilePath); statErr != nil {
			if _, htmlErr := os.Stat(filepath.Join(req.ContextDir, "index.html")); htmlErr == nil {
				const nginxDF = "FROM nginx:alpine\nCOPY . /usr/share/nginx/html\nEXPOSE 80\n"
				if werr := os.WriteFile(dockerfilePath, []byte(nginxDF), 0o644); werr != nil {
					return nil, fmt.Errorf("生成静态站点 Dockerfile 失败: %w", werr)
				}
				containerPort = 80
			}
		}

		remoteDir := fmt.Sprintf("/tmp/pine-deploy-%s", sanitizeToken(req.ProjectSlug))
		if upOut, uerr := runner.UploadDir(ctx, req.ContextDir, remoteDir); uerr != nil {
			return &Result{Status: "failed", Message: upOut, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("SSH 上传构建目录失败: %w", uerr)
		}
		remoteCmd := fmt.Sprintf(
			"set -e; docker build -t %s %s && (docker rm -f %s >/dev/null 2>&1 || true) && docker run -d --restart=unless-stopped --name %s -p %d:%d%s %s",
			safeImage, shellSingleQuote(remoteDir), shellSingleQuote(containerName), shellSingleQuote(containerName), port, containerPort, envFlags, safeImage,
		)
		out, err = runner.Run(ctx, remoteCmd)
	} else {
		// 回滚或直接拉起已有镜像
		remoteCmd := fmt.Sprintf(
			"set -e; (docker rm -f %s >/dev/null 2>&1 || true) && docker run -d --restart=unless-stopped --name %s -p %d:%d%s %s",
			shellSingleQuote(containerName), shellSingleQuote(containerName), port, containerPort, envFlags, safeImage,
		)
		out, err = runner.Run(ctx, remoteCmd)
	}
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		} else if len(msg) > 800 {
			msg = msg[len(msg)-800:]
		}
		return &Result{Status: "failed", Message: msg, DurationMS: time.Since(start).Milliseconds()}, fmt.Errorf("SSH Docker 部署失败: %s", msg)
	}

	return &Result{
		Status:     "active",
		Message:    fmt.Sprintf("[docker_ssh:%s] 容器 %s 已上线，访问地址：http://%s:%d (%s)", runner.Target(), containerName, runner.HostOnly(), port, req.VersionTag),
		DurationMS: time.Since(start).Milliseconds(),
	}, nil
}

// TestSSH 使用纯 Go golang.org/x/crypto/ssh 探测远程主机连通性与 Docker 版本（零外部 ssh/sshpass CLI 依赖）。
func TestSSH(ctx context.Context, host, port, user, credential string) (dockerVersion string, err error) {
	runner, err := NewSSHRunner(host, port, user, credential)
	if err != nil {
		return "", err
	}
	defer runner.Close()

	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out, rerr := runner.Run(probeCtx, "echo PINE_SSH_OK && (docker --version 2>/dev/null || echo NO_DOCKER)")
	if rerr != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = rerr.Error()
		} else if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return "", fmt.Errorf("%s", msg)
	}
	for line := range strings.SplitSeq(out, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "Docker version") {
			return l, nil
		}
	}
	return "", nil
}

// SSHRunner 基于官方 golang.org/x/crypto/ssh 实现纯 Go 远程命令执行与流式 tar.gz 上传，无需临时私钥文件或 sshpass。
type SSHRunner struct {
	addr     string
	target   string
	hostOnly string
	cfg      *ssh.ClientConfig
}

// NewSSHRunner 初始化纯 Go SSH 执行器（支持 PEM 私钥或密码认证）。
func NewSSHRunner(host, port, user, credential string) (*SSHRunner, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil, fmt.Errorf("SSH 主机地址不能为空")
	}
	user = strings.TrimSpace(user)
	if user == "" {
		user = "root"
	}
	hostOnly := host
	if u, h, ok := strings.Cut(host, "@"); ok {
		if strings.TrimSpace(u) != "" {
			user = strings.TrimSpace(u)
		}
		hostOnly = strings.TrimSpace(h)
	}
	p := strings.TrimSpace(port)
	if p == "" {
		p = "22"
	}
	addr := net.JoinHostPort(hostOnly, p)

	var authMethods []ssh.AuthMethod
	rawCred := strings.TrimSpace(strings.ReplaceAll(credential, "\r\n", "\n"))
	if rawCred != "" {
		if strings.Contains(rawCred, "-----BEGIN") {
			signer, err := ssh.ParsePrivateKey([]byte(rawCred))
			if err != nil {
				return nil, fmt.Errorf("解析 SSH 私钥失败: %w", err)
			}
			authMethods = append(authMethods, ssh.PublicKeys(signer))
		} else {
			authMethods = append(authMethods,
				ssh.Password(rawCred),
				ssh.KeyboardInteractive(func(_, _ string, questions []string, _ []bool) ([]string, error) {
					ans := make([]string, len(questions))
					for i := range questions {
						ans[i] = rawCred
					}
					return ans, nil
				}),
			)
		}
	}

	// 强制校验远程主机身份：必须配置 PINE_SSH_KNOWN_HOSTS 指向 known_hosts 文件，
	// 未配置或文件不可读时直接拒绝建连，绝不退回 InsecureIgnoreHostKey 导致中间人攻击风险。
	khPath := strings.TrimSpace(os.Getenv("PINE_SSH_KNOWN_HOSTS"))
	if khPath == "" {
		return nil, fmt.Errorf("未配置 PINE_SSH_KNOWN_HOSTS（known_hosts 文件），无法校验远程主机身份，已拒绝建立 SSH 连接")
	}
	hostKeyCallback, kerr := knownhosts.New(khPath)
	if kerr != nil {
		return nil, fmt.Errorf("加载 SSH known_hosts 文件失败: %w", kerr)
	}

	return &SSHRunner{
		addr:     addr,
		target:   user + "@" + hostOnly,
		hostOnly: hostOnly,
		cfg: &ssh.ClientConfig{
			User:            user,
			Auth:            authMethods,
			HostKeyCallback: hostKeyCallback,
			Timeout:         12 * time.Second,
		},
	}, nil
}

// HostOnly 返回不含用户名的远程主机地址。
func (r *SSHRunner) HostOnly() string { return r.hostOnly }

// Target 返回 user@host 格式的 SSH 目标。
func (r *SSHRunner) Target() string { return r.target }

// Close 保持接口兼容（纯 Go 内存签名无需清理磁盘临时私钥文件）。
func (r *SSHRunner) Close() {}

func (r *SSHRunner) dial(ctx context.Context) (*ssh.Client, error) {
	host, port, err := net.SplitHostPort(r.addr)
	if err != nil {
		return nil, fmt.Errorf("无效的 SSH 目标地址 %s: %w", r.addr, err)
	}
	allowPrivate := netguard.AllowPrivate()
	var targetAddr string
	if ip := net.ParseIP(host); ip != nil {
		if netguard.IsBlockedIP(ip, allowPrivate) {
			return nil, fmt.Errorf("SSH 目标地址 %s 属于受限网络（回环/内网/链路本地/元数据地址），已拒绝连接", host)
		}
		targetAddr = net.JoinHostPort(ip.String(), port)
	} else {
		lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		addrs, rerr := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
		cancel()
		if rerr != nil || len(addrs) == 0 {
			return nil, fmt.Errorf("无法解析 SSH 宿主机 %s: %v", host, rerr)
		}
		for _, a := range addrs {
			if netguard.IsBlockedIP(a.IP, allowPrivate) {
				return nil, fmt.Errorf("SSH 宿主机 %s 解析到受限网络地址 %s，已拒绝连接", host, a.IP.String())
			}
		}
		targetAddr = net.JoinHostPort(addrs[0].IP.String(), port)
	}

	dialer := net.Dialer{Timeout: 12 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", targetAddr)
	if err != nil {
		return nil, fmt.Errorf("连接 SSH 宿主机 %s 失败: %w", r.addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, r.addr, r.cfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH 认证握手失败: %w", err)
	}
	return ssh.NewClient(c, chans, reqs), nil
}

// Run 在远程主机执行 Shell 命令并返回合并输出。
func (r *SSHRunner) Run(ctx context.Context, remoteCmd string) (string, error) {
	client, err := r.dial(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = client.Close() }()

	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("创建 SSH 会话失败: %w", err)
	}
	defer func() { _ = sess.Close() }()

	var buf bytes.Buffer
	sess.Stdout = &buf
	sess.Stderr = &buf

	done := make(chan error, 1)
	go func() {
		done <- sess.Run(remoteCmd)
	}()
	select {
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		return strings.TrimSpace(buf.String()), ctx.Err()
	case err := <-done:
		return strings.TrimSpace(buf.String()), err
	}
}

// UploadDir 使用纯 Go archive/tar + compress/gzip 通过流式管道将本地目录上传并解压至远程目录（排除 .git），
// 避免大项目整包缓存在控制面内存导致 OOM。
func (r *SSHRunner) UploadDir(ctx context.Context, localDir, remoteDir string) (string, error) {
	remoteDir = strings.TrimSpace(remoteDir)
	if remoteDir == "" || remoteDir == "/" {
		return "", fmt.Errorf("无效的远程部署目录")
	}

	client, err := r.dial(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = client.Close() }()

	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("创建 SSH 上传会话失败: %w", err)
	}
	defer func() { _ = sess.Close() }()

	pr, pw := io.Pipe()
	packErrCh := make(chan error, 1)
	go func() {
		perr := packTarGz(localDir, pw)
		_ = pw.CloseWithError(perr)
		packErrCh <- perr
	}()

	var outBuf bytes.Buffer
	sess.Stdin = pr
	sess.Stdout = &outBuf
	sess.Stderr = &outBuf

	cmd := fmt.Sprintf("set -e; mkdir -p %q && rm -rf %q/* && tar -xzf - -C %q", remoteDir, remoteDir, remoteDir)
	runErr := sess.Run(cmd)
	_ = pr.Close()
	packErr := <-packErrCh
	if packErr != nil {
		return strings.TrimSpace(outBuf.String()), fmt.Errorf("打包发布目录失败: %w", packErr)
	}
	return strings.TrimSpace(outBuf.String()), runErr
}

func packTarGz(srcDir string, dst io.Writer) error {
	gz := gzip.NewWriter(dst)
	tw := tar.NewWriter(gz)

	walkErr := filepath.WalkDir(srcDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// 跳过符号链接与设备文件，避免链接目标泄漏到远端部署包。
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if !d.IsDir() && !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil || rel == "." {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !d.IsDir() && info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(tw, f)
		_ = f.Close()
		return copyErr
	})
	if walkErr != nil {
		_ = tw.Close()
		_ = gz.Close()
		return walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		return err
	}
	return gz.Close()
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sanitizeImageRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "pine/app:latest"
	}
	var b strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '/' || r == ':' || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "pine/app:latest"
	}
	return b.String()
}

func buildSSHEnvFlags(envVars map[string]string) string {
	if len(envVars) == 0 {
		return ""
	}
	var b strings.Builder
	for k, v := range envVars {
		key := strings.TrimSpace(k)
		if key == "" || strings.ContainsAny(key, "=\r\n\x00 ") {
			continue
		}
		b.WriteString(" -e ")
		b.WriteString(shellSingleQuote(key + "=" + v))
	}
	return b.String()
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
