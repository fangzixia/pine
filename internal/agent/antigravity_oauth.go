package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
)

const (
	agOAuthSessionTTL       = 8 * time.Minute
	agOAuthURLWaitTimeout   = 45 * time.Second
	agOAuthCompleteTimeout  = 45 * time.Second
	agOAuthPrepareTimeout   = 4 * time.Minute
	agOAuthContainerHome    = "/tmp/agy-auth"
	agOAuthFallbackImage    = "debian:bookworm-slim"
	agOAuthPreferredImage   = "pine-sbx/base"
	agOAuthMaxOutputBufSize = 64 * 1024
)

var agOAuthURLRe = regexp.MustCompile(`https://accounts\.google\.com/o/oauth2/auth\S+`)

// AntigravityOAuthStartResult 描述发起一次无头 Google Antigravity 订阅授权后返回给前端的会话信息。
type AntigravityOAuthStartResult struct {
	SessionID string `json:"session_id"`
	AuthURL   string `json:"auth_url"`
	ExpiresIn int    `json:"expires_in"`
}

type agOAuthSession struct {
	id          string
	orgID       string
	containerID string
	execID      string
	hijack      types.HijackedResponse
	doneCh      chan struct{}
	outMu       sync.Mutex
	outBuf      bytes.Buffer
	expiresAt   time.Time
	cleanupOnce sync.Once
	cli         *client.Client
}

func (s *agOAuthSession) appendOutput(b []byte) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if s.outBuf.Len() < agOAuthMaxOutputBufSize {
		remain := agOAuthMaxOutputBufSize - s.outBuf.Len()
		if len(b) > remain {
			b = b[:remain]
		}
		_, _ = s.outBuf.Write(b)
	}
}

func (s *agOAuthSession) outputSnapshot() string {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	return strings.TrimSpace(s.outBuf.String())
}

func (s *agOAuthSession) outputLen() int {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	return s.outBuf.Len()
}

func (s *agOAuthSession) outputSince(offset int) string {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	raw := s.outBuf.String()
	if offset < 0 || offset >= len(raw) {
		return ""
	}
	return strings.TrimSpace(raw[offset:])
}

// extractAntigravityOAuthError 从 agy login --no-browser 输出中剔除前置授权 URL 提示，
// 优先提取提交授权码之后的真实报错行（避免头部截断把真正的 Error 信息吞掉）。
func extractAntigravityOAuthError(fullOut, postCodeOut string) string {
	candidate := strings.TrimSpace(postCodeOut)
	if candidate == "" {
		candidate = strings.TrimSpace(fullOut)
	}
	var kept []string
	for line := range strings.SplitSeq(candidate, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "Open this URL in a browser") ||
			strings.HasPrefix(t, "https://accounts.google.com/o/oauth2/auth") ||
			strings.HasPrefix(t, "Paste the authorization code") {
			continue
		}
		kept = append(kept, t)
	}
	detail := strings.TrimSpace(strings.Join(kept, " | "))
	if detail == "" {
		detail = candidate
	}
	// 取尾部而非头部，确保最后的 Error: ... 行始终完整保留。
	if runes := []rune(detail); len(runes) > 360 {
		detail = "..." + string(runes[len(runes)-360:])
	}
	lower := strings.ToLower(detail)
	switch {
	case strings.Contains(lower, "invalid_grant"):
		return detail + "（授权码无效、已过期或与当前会话链接不匹配，请重新点击「开始 Google 订阅授权」）"
	case strings.Contains(lower, "keyring") || strings.Contains(lower, "freedesktop/secrets") || strings.Contains(lower, "secret service"):
		return detail + "（无头容器缺少系统密钥环无法保存个人 OAuth 令牌，建议改用「Google Cloud ADC」或手动导入凭据）"
	case strings.Contains(lower, "x509") || strings.Contains(lower, "tls"):
		return detail + "（容器 TLS 证书校验失败，请检查代理证书或 CA 配置）"
	default:
		return detail
	}
}

func (s *agOAuthSession) cleanup() {
	s.cleanupOnce.Do(func() {
		s.hijack.Close()
		if s.cli != nil && s.containerID != "" {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = s.cli.ContainerRemove(cleanCtx, s.containerID, container.RemoveOptions{Force: true, RemoveVolumes: true})
		}
	})
}

// AntigravityOAuthManager 管理平台设置页内嵌的无头 Google Antigravity 订阅 OAuth 授权会话。
// 通过官方 Docker SDK 启动一次性最小权限容器执行 `agy login --no-browser`，
// 引导用户在浏览器完成官方授权并粘贴授权码，校验通过后打包 `.gemini` 凭据目录并立即销毁临时容器。
type AntigravityOAuthManager struct {
	mu       sync.Mutex
	sessions map[string]*agOAuthSession
	cli      *client.Client
}

// NewAntigravityOAuthManager 创建无头 Antigravity 订阅授权会话管理器（实例注入，无全局状态）。
func NewAntigravityOAuthManager() *AntigravityOAuthManager {
	return &AntigravityOAuthManager{
		sessions: make(map[string]*agOAuthSession),
	}
}

func (m *AntigravityOAuthManager) dockerClient() (*client.Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cli != nil {
		return m.cli, nil
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("初始化 Docker SDK 客户端失败（请确认本机 Docker 已启动）: %w", err)
	}
	m.cli = cli
	return m.cli, nil
}

// Start 为指定组织启动一次性无头 Antigravity OAuth 容器，返回官方 Google 授权 URL 与短期会话 ID。
func (m *AntigravityOAuthManager) Start(ctx context.Context, orgID string) (AntigravityOAuthStartResult, error) {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return AntigravityOAuthStartResult{}, errors.New("缺少组织上下文")
	}
	m.gcExpired()

	cli, err := m.dockerClient()
	if err != nil {
		return AntigravityOAuthStartResult{}, err
	}

	image, err := ensureOAuthContainerImage(ctx, cli)
	if err != nil {
		return AntigravityOAuthStartResult{}, err
	}

	// 复用该组织的 /opt/pine-cli 工具缓存卷，避免重复下载 agy 且使后续项目沙箱直接命中已缓存的 agy 二进制。
	cacheSuffix := "shared"
	if orgID != "" {
		sum := sha256.Sum256([]byte(orgID))
		cacheSuffix = hex.EncodeToString(sum[:])[:16]
	}
	envSlice := buildOAuthContainerEnv()

	pidsLimit := int64(128)
	ctrName := "pine-agy-oauth-" + randomHex(6)
	created, err := cli.ContainerCreate(ctx,
		&container.Config{
			Image: image,
			Env:   envSlice,
			Cmd:   []string{"sleep", "600"},
			Labels: map[string]string{
				"pine.managed":         "true",
				"pine.sandbox":         "true",
				"pine.organization_id": orgID,
				"pine.purpose":         "antigravity_oauth",
			},
		},
		&container.HostConfig{
			Mounts: []mount.Mount{
				{Type: mount.TypeVolume, Source: "pine-cache-cli-" + cacheSuffix, Target: "/opt/pine-cli"},
			},
			Resources: container.Resources{
				Memory:    512 * 1024 * 1024,
				NanoCPUs:  1_000_000_000,
				PidsLimit: &pidsLimit,
			},
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
			SecurityOpt: []string{"no-new-privileges:true"},
			ExtraHosts:  []string{"host.docker.internal:host-gateway"},
		},
		nil, nil, ctrName,
	)
	if err != nil {
		return AntigravityOAuthStartResult{}, fmt.Errorf("创建临时 Antigravity 授权容器失败: %w", err)
	}

	cleanupContainer := func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = cli.ContainerRemove(cleanCtx, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}

	if err := cli.ContainerStart(ctx, created.ID, container.StartOptions{}); err != nil {
		cleanupContainer()
		return AntigravityOAuthStartResult{}, fmt.Errorf("启动临时 Antigravity 授权容器失败: %w", err)
	}

	// 1. 准备 agy 运行时（走 HTTP/1.1 + 自动重试 + flock，确保下载稳定不冲突）。
	prepCtx, prepCancel := context.WithTimeout(ctx, agOAuthPrepareTimeout)
	defer prepCancel()
	prepScript := fmt.Sprintf(`
set -e
mkdir -p %s /opt/pine-cli/bin "$HOME/.local/bin"
chmod 700 %s
if ! command -v curl >/dev/null 2>&1 || ! command -v tar >/dev/null 2>&1 || [ ! -s /etc/ssl/certs/ca-certificates.crt ]; then
  apt-get update -qq >/dev/null 2>&1
  apt-get install -y -qq --no-install-recommends curl ca-certificates tar >/dev/null 2>&1
fi
cat > %s/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
export CURL_HOME=%s
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
if ! command -v agy >/dev/null 2>&1; then
  install_agy() {
    if command -v agy >/dev/null 2>&1; then return 0; fi
    curl -fsSL https://antigravity.google/cli/install.sh | bash -s -- -d %s/agy-stage
    src=""
    if [ -x %s/agy-stage/agy ]; then
      src=%s/agy-stage/agy
    elif [ -x "$HOME/.local/bin/agy" ]; then
      src="$HOME/.local/bin/agy"
    elif command -v agy >/dev/null 2>&1; then
      src="$(command -v agy)"
    fi
    if [ -n "$src" ] && [ "$src" != "/opt/pine-cli/bin/agy" ]; then
      cp -f "$src" "/opt/pine-cli/bin/agy.tmp.$$" && chmod +x "/opt/pine-cli/bin/agy.tmp.$$" && mv -f "/opt/pine-cli/bin/agy.tmp.$$" /opt/pine-cli/bin/agy
    fi
  }
  if command -v flock >/dev/null 2>&1; then
    (flock -x 9; install_agy) 9>/opt/pine-cli/.agy-install.lock
  else
    install_agy
  fi
fi
command -v agy >/dev/null 2>&1
`,
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
		shellQuote(agOAuthContainerHome),
	)
	prepOut, prepExit, err := runDockerExecSimple(prepCtx, cli, created.ID, prepScript, envSlice)
	if err != nil || prepExit != 0 {
		cleanupContainer()
		return AntigravityOAuthStartResult{}, fmt.Errorf("准备 Antigravity CLI 失败，请检查 Docker 宿主机网络或代理配置: %s",
			truncateCLIText(strings.TrimSpace(prepOut+" "+errString(err)), 320))
	}

	// 2. 在容器内交互式启动 `agy login --no-browser`，捕获其打印的 Google OAuth 链接并保持 stdin 打开等待授权码。
	execResp, err := cli.ContainerExecCreate(ctx, created.ID, container.ExecOptions{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Env:          append(append([]string(nil), envSlice...), "PATH=/opt/pine-cli/bin:"+agOAuthContainerHome+"/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"),
		Cmd:          []string{"/opt/pine-cli/bin/agy", "login", "--no-browser"},
	})
	if err != nil {
		cleanupContainer()
		return AntigravityOAuthStartResult{}, fmt.Errorf("创建 agy login 会话失败: %w", err)
	}
	hijack, err := cli.ContainerExecAttach(ctx, execResp.ID, container.ExecAttachOptions{})
	if err != nil {
		cleanupContainer()
		return AntigravityOAuthStartResult{}, fmt.Errorf("连接 agy login 交互流失败: %w", err)
	}

	sess := &agOAuthSession{
		id:          "agy-" + randomHex(12),
		orgID:       orgID,
		containerID: created.ID,
		execID:      execResp.ID,
		hijack:      hijack,
		doneCh:      make(chan struct{}),
		expiresAt:   time.Now().Add(agOAuthSessionTTL),
		cli:         cli,
	}

	urlCh := make(chan string, 1)
	pr, pw := io.Pipe()

	// Docker 非 TTY attach 流采用 8 字节多路复用帧头，需使用 stdcopy.StdCopy 正确解复用；
	// doneCh 必须在 scanner 读完全部管道数据后再关闭，防止尾部 Error 行在退出瞬间丢失。
	go func() {
		defer func() { _ = pw.Close() }()
		_, _ = stdcopy.StdCopy(pw, pw, hijack.Reader)
	}()

	go func() {
		defer close(sess.doneCh)
		scanner := bufio.NewScanner(pr)
		scanner.Buffer(make([]byte, 0, 8*1024), 64*1024)
		sentURL := false
		for scanner.Scan() {
			line := scanner.Text()
			sess.appendOutput([]byte(line + "\n"))
			if !sentURL {
				if match := agOAuthURLRe.FindString(line); match != "" {
					sentURL = true
					select {
					case urlCh <- match:
					default:
					}
				}
			}
		}
		_, _ = io.Copy(io.Discard, pr)
	}()

	waitTimer := time.NewTimer(agOAuthURLWaitTimeout)
	defer waitTimer.Stop()
	var authURL string
	select {
	case u := <-urlCh:
		authURL = strings.TrimSpace(u)
	case <-sess.doneCh:
		detail := sess.outputSnapshot()
		sess.cleanup()
		return AntigravityOAuthStartResult{}, fmt.Errorf("agy login 提前退出，未获取到授权链接: %s", truncateCLIText(detail, 300))
	case <-waitTimer.C:
		detail := sess.outputSnapshot()
		sess.cleanup()
		return AntigravityOAuthStartResult{}, fmt.Errorf("等待 agy login 输出授权链接超时: %s", truncateCLIText(detail, 300))
	case <-ctx.Done():
		sess.cleanup()
		return AntigravityOAuthStartResult{}, ctx.Err()
	}

	// 同组织如已有未完成旧会话，先替换清理避免容器堆积。
	m.mu.Lock()
	for id, prev := range m.sessions {
		if prev.orgID == orgID {
			delete(m.sessions, id)
			go prev.cleanup()
		}
	}
	m.sessions[sess.id] = sess
	m.mu.Unlock()

	// 到期自动回收临时容器。
	go func(id string, target *agOAuthSession) {
		timer := time.NewTimer(agOAuthSessionTTL)
		defer timer.Stop()
		select {
		case <-timer.C:
			m.mu.Lock()
			if cur, ok := m.sessions[id]; ok && cur == target {
				delete(m.sessions, id)
			}
			m.mu.Unlock()
			target.cleanup()
		case <-target.doneCh:
		}
	}(sess.id, sess)

	return AntigravityOAuthStartResult{
		SessionID: sess.id,
		AuthURL:   authURL,
		ExpiresIn: int(agOAuthSessionTTL.Seconds()),
	}, nil
}

// Complete 向运行中的 `agy login --no-browser` 会话提交用户粘贴的授权码或回调 URL，
// 校验登录状态成功后将干净的 `.gemini` 凭据目录打包为 Base64 tar.gz 返回，并立即销毁临时容器。
func (m *AntigravityOAuthManager) Complete(ctx context.Context, orgID, sessionID, authCode string) (string, error) {
	orgID = strings.TrimSpace(orgID)
	sessionID = strings.TrimSpace(sessionID)
	authCode = strings.TrimSpace(authCode)
	if sessionID == "" || authCode == "" {
		return "", errors.New("缺少授权会话 ID 或授权码")
	}

	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if ok && sess.orgID == orgID {
		delete(m.sessions, sessionID)
	} else {
		ok = false
	}
	m.mu.Unlock()
	if !ok || sess == nil {
		return "", errors.New("授权会话不存在或已过期，请重新点击「开始 Google 订阅授权」")
	}
	defer sess.cleanup()

	if time.Now().After(sess.expiresAt) {
		return "", errors.New("授权会话已过期，请重新发起授权")
	}

	postCodeOffset := sess.outputLen()
	if _, err := io.WriteString(sess.hijack.Conn, authCode+"\n"); err != nil {
		return "", fmt.Errorf("提交授权码失败: %w", err)
	}
	_ = sess.hijack.CloseWrite()

	compTimer := time.NewTimer(agOAuthCompleteTimeout)
	defer compTimer.Stop()
	select {
	case <-sess.doneCh:
	case <-compTimer.C:
		return "", errors.New("等待 Google OAuth 换取令牌超时，请检查网络或代理后重试")
	case <-ctx.Done():
		return "", ctx.Err()
	}

	inspectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	insp, ierr := sess.cli.ContainerExecInspect(inspectCtx, sess.execID)
	if ierr != nil || insp.ExitCode != 0 {
		out := extractAntigravityOAuthError(sess.outputSnapshot(), sess.outputSince(postCodeOffset))
		if out == "" && ierr != nil {
			out = ierr.Error()
		}
		return "", fmt.Errorf("Google 订阅授权校验未通过: %s", out)
	}

	// 验证 `agy login --status`（输出重定向至 stderr，避免状态文案混入 stdout 的 Base64 归档流），
	// 并打包干净的 `.gemini` 目录（仅包含凭据与配置，排除任何临时文件）。
	exportCtx, exportCancel := context.WithTimeout(ctx, 20*time.Second)
	defer exportCancel()
	exportScript := fmt.Sprintf(`
set -e
export HOME=%s
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
agy login --status >&2
if [ ! -d "$HOME/.gemini" ]; then
  echo "未在容器内检测到已保存的 .gemini 凭据目录" >&2
  exit 1
fi
tar -czf - -C "$HOME" .gemini | base64 -w 0
`, shellQuote(agOAuthContainerHome))
	rawB64, exitCode, err := runDockerExecSimple(exportCtx, sess.cli, sess.containerID, exportScript, buildOAuthContainerEnv())
	if err != nil || exitCode != 0 {
		return "", fmt.Errorf("导出 Antigravity 订阅凭据失败: %s", truncateCLIText(strings.TrimSpace(rawB64+" "+errString(err)), 320))
	}

	_, normalized, verr := ValidateAntigravityBundle(strings.TrimSpace(rawB64))
	if verr != nil {
		return "", fmt.Errorf("导出的 Antigravity 订阅凭据校验失败（可能当前 CLI 版本依赖系统密钥环未能落盘）: %w", verr)
	}
	return normalized, nil
}

// Cancel 主动中止并清理指定组织的未完成 Antigravity OAuth 授权会话。
func (m *AntigravityOAuthManager) Cancel(orgID, sessionID string) {
	orgID = strings.TrimSpace(orgID)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if ok && sess.orgID == orgID {
		delete(m.sessions, sessionID)
	} else {
		sess = nil
	}
	m.mu.Unlock()
	if sess != nil {
		sess.cleanup()
	}
}

func (m *AntigravityOAuthManager) gcExpired() {
	now := time.Now()
	var expired []*agOAuthSession
	m.mu.Lock()
	for id, s := range m.sessions {
		if now.After(s.expiresAt) {
			delete(m.sessions, id)
			expired = append(expired, s)
		}
	}
	m.mu.Unlock()
	for _, s := range expired {
		go s.cleanup()
	}
}

func ensureOAuthContainerImage(ctx context.Context, cli *client.Client) (string, error) {
	if _, err := cli.ImageInspect(ctx, agOAuthPreferredImage); err == nil {
		return agOAuthPreferredImage, nil
	}
	if _, err := cli.ImageInspect(ctx, agOAuthFallbackImage); err == nil {
		return agOAuthFallbackImage, nil
	}
	pullCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	rc, err := cli.ImagePull(pullCtx, agOAuthFallbackImage, imagetypes.PullOptions{})
	if err != nil {
		return "", fmt.Errorf("拉取临时授权镜像 %s 失败: %w", agOAuthFallbackImage, err)
	}
	defer func() { _ = rc.Close() }()
	_, _ = io.Copy(io.Discard, rc)
	return agOAuthFallbackImage, nil
}

func buildOAuthContainerEnv() []string {
	env := []string{
		"HOME=" + agOAuthContainerHome,
		"DEBIAN_FRONTEND=noninteractive",
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" || strings.Contains(val, "@") {
			continue
		}
		env = append(env, key+"="+rewriteLocalProxyForContainer(val))
	}
	return env
}

// rewriteLocalProxyForContainer 当宿主机代理配置为 127.0.0.1 / localhost 时，
// 在容器内将其改写为 host.docker.internal 以便容器可访问宿主机代理端口。
func rewriteLocalProxyForContainer(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return raw
	}
	if p := u.Port(); p != "" {
		u.Host = "host.docker.internal:" + p
	} else {
		u.Host = "host.docker.internal"
	}
	return u.String()
}

func runDockerExecSimple(ctx context.Context, cli *client.Client, containerID, script string, env []string) (string, int, error) {
	created, err := cli.ContainerExecCreate(ctx, containerID, container.ExecOptions{
		AttachStdout: true,
		AttachStderr: true,
		Env:          env,
		Cmd:          []string{"bash", "-c", script},
	})
	if err != nil {
		return "", -1, err
	}
	resp, err := cli.ContainerExecAttach(ctx, created.ID, container.ExecAttachOptions{})
	if err != nil {
		return "", -1, err
	}
	defer resp.Close()

	var stdout, stderr bytes.Buffer
	copyDone := make(chan error, 1)
	go func() {
		_, cerr := stdcopy.StdCopy(&stdout, &stderr, resp.Reader)
		copyDone <- cerr
	}()

	select {
	case <-ctx.Done():
		return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), -1, ctx.Err()
	case <-copyDone:
	}

	insp, err := cli.ContainerExecInspect(ctx, created.ID)
	if err != nil {
		return strings.TrimSpace(stdout.String() + "\n" + stderr.String()), -1, err
	}
	if insp.ExitCode == 0 {
		return strings.TrimSpace(stdout.String()), 0, nil
	}
	out := strings.TrimSpace(stderr.String())
	if out == "" {
		out = strings.TrimSpace(stdout.String())
	}
	return out, insp.ExitCode, nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
