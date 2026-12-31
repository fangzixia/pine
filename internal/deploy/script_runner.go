// Package deploy 提供受控部署目标适配器与统一的参数化 POSIX sh 部署脚本执行引擎。
package deploy

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultKeepImages 是同一项目成功部署后保留用于一键回滚的历史镜像标签上限。
	DefaultKeepImages = 3

	outputMarkerBegin = "__PINE_DEPLOY_OUTPUT_BEGIN__"
	outputMarkerEnd   = "__PINE_DEPLOY_OUTPUT_END__"
)

// ImageRepo 返回按组织哈希与项目 slug 隔离的规范 Docker 镜像仓库名（与回滚逻辑保持一致）。
func ImageRepo(orgID, slug string) string {
	return fmt.Sprintf("pine/%s-%s", orgShortHash(orgID), sanitizeToken(slug))
}

// ImageRef 返回按组织哈希、项目 slug 与版本标签拼装的规范 Docker 镜像引用。
func ImageRef(orgID, slug, versionTag string) string {
	tag := sanitizeToken(versionTag)
	if tag == "" {
		tag = "latest"
	}
	return fmt.Sprintf("%s:%s", ImageRepo(orgID, slug), tag)
}

// ScriptRunRequest 描述一次通过统一参数化 POSIX sh 引擎执行部署脚本的完整上下文。
type ScriptRunRequest struct {
	OrganizationID string
	ProjectName    string
	ProjectSlug    string
	Environment    string
	Provider       string // docker_local | docker_ssh
	VersionTag     string
	WorkDir        string // 本地只读发布源码目录
	Network        string // 可选：平台托管存储网络名
	EnvVars        map[string]string
	RedactSecrets  []string
	SSHRunner      *SSHRunner // docker_ssh 模式传入已初始化的纯 Go SSH 执行器
	Script         string
	Timeout        time.Duration
}

// ScriptRunResult 记录部署脚本执行的退出状态、脱敏输出、耗时与解析出的服务访问信息。
type ScriptRunResult struct {
	Output        string
	AccessURL     string
	HostPort      int
	ContainerName string
	ImageRef      string
	DurationMS    int64
}

// NormalizeScript 归一化脚本换行符（CRLF -> LF）并去除首尾多余空白，防止 Windows 编辑引入 \r 导致 sh 语法失败。
func NormalizeScript(script string) string {
	s := strings.ReplaceAll(script, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.TrimSpace(s)
}

// ValidateDeployScript 对部署脚本执行基础静态安全检查（拦截高危根路径破坏与硬编码私钥/敏感凭据）。
func ValidateDeployScript(script string, secrets []string) error {
	norm := NormalizeScript(script)
	if norm == "" {
		return fmt.Errorf("部署脚本不能为空")
	}
	if len(norm) > 64*1024 {
		return fmt.Errorf("部署脚本超过 64KB 上限")
	}
	low := strings.ToLower(strings.Join(strings.Fields(norm), " "))
	if strings.Contains(low, "rm -rf / ") ||
		strings.HasSuffix(low, "rm -rf /") ||
		strings.Contains(low, "rm -rf /*") ||
		strings.Contains(low, "mkfs.") ||
		strings.Contains(low, "dd if=/dev/zero of=/dev/") {
		return fmt.Errorf("命中物理防误删保护，部署脚本包含高危系统破坏命令")
	}
	if strings.Contains(norm, "-----BEGIN ") && strings.Contains(norm, "PRIVATE KEY-----") {
		return fmt.Errorf("部署脚本禁止硬编码明文私钥，请通过运行时环境变量注入凭据")
	}
	for _, sec := range secrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 8 && strings.Contains(norm, s) {
			return fmt.Errorf("部署脚本禁止包含明文密钥，请改为引用运行时环境变量")
		}
	}
	return nil
}

// RunDeployScript 在目标环境（docker_local 或 docker_ssh）执行参数化 POSIX sh 部署脚本，
// 自动注入标准 PINE_* 环境变量与运行时项目环境变量，并在执行结束后自动清理临时构建目录。
func RunDeployScript(ctx context.Context, req ScriptRunRequest) (*ScriptRunResult, error) {
	start := time.Now()
	script := NormalizeScript(req.Script)
	if err := ValidateDeployScript(script, req.RedactSecrets); err != nil {
		return nil, err
	}

	envKind := strings.TrimSpace(req.Environment)
	if envKind == "" {
		envKind = "production"
	}
	provider := strings.TrimSpace(req.Provider)
	if provider == "" {
		provider = "docker_local"
	}
	containerName := LocalContainerName(req.OrganizationID, req.ProjectSlug, envKind)
	imageRepo := ImageRepo(req.OrganizationID, req.ProjectSlug)
	imageRef := ImageRef(req.OrganizationID, req.ProjectSlug, req.VersionTag)
	dockerLabels := fmt.Sprintf(
		"--label pine.managed=true --label pine.deploy=true --label pine.organization_id=%s --label pine.project_slug=%s",
		strings.TrimSpace(req.OrganizationID), sanitizeToken(req.ProjectSlug),
	)
	hostDisplay := "127.0.0.1"
	if provider == "docker_ssh" && req.SSHRunner != nil {
		hostDisplay = req.SSHRunner.HostOnly()
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	baseVars := map[string]string{
		"PINE_ORG_ID":         strings.TrimSpace(req.OrganizationID),
		"PINE_PROJECT_SLUG":   strings.TrimSpace(req.ProjectSlug),
		"PINE_PROJECT_NAME":   strings.TrimSpace(req.ProjectName),
		"PINE_ENVIRONMENT":    envKind,
		"PINE_PROVIDER":       provider,
		"PINE_VERSION_TAG":    strings.TrimSpace(req.VersionTag),
		"PINE_IMAGE_REPO":     imageRepo,
		"PINE_IMAGE_REF":      imageRef,
		"PINE_CONTAINER_NAME": containerName,
		"PINE_DOCKER_LABELS":  dockerLabels,
		"PINE_NETWORK":        strings.TrimSpace(req.Network),
		"PINE_HOST_DISPLAY":   hostDisplay,
	}

	var (
		rawOut    string
		outputEnv string
		runErr    error
	)
	if provider == "docker_ssh" {
		if req.SSHRunner == nil {
			return nil, fmt.Errorf("docker_ssh 模式缺少 SSH 执行器")
		}
		rawOut, outputEnv, runErr = runDeployScriptSSH(runCtx, req, script, baseVars)
	} else {
		rawOut, outputEnv, runErr = runDeployScriptLocal(runCtx, req, script, baseVars)
	}

	cleanOut := redactDeploySecrets(rawOut, req.RedactSecrets)
	accessURL, hostPort := parseScriptOutputs(outputEnv, cleanOut)
	res := &ScriptRunResult{
		Output:        cleanOut,
		AccessURL:     accessURL,
		HostPort:      hostPort,
		ContainerName: containerName,
		ImageRef:      imageRef,
		DurationMS:    time.Since(start).Milliseconds(),
	}
	if runErr != nil {
		return res, fmt.Errorf("执行部署脚本失败: %w", runErr)
	}
	return res, nil
}

func runDeployScriptLocal(ctx context.Context, req ScriptRunRequest, script string, baseVars map[string]string) (string, string, error) {
	buildDir, err := os.MkdirTemp("", "pine-build-"+sanitizeToken(req.ProjectSlug)+"-*")
	if err != nil {
		return "", "", fmt.Errorf("创建临时构建目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(buildDir) }()

	outFile, err := os.CreateTemp("", "pine-deploy-out-*")
	if err != nil {
		return "", "", fmt.Errorf("创建部署输出文件失败: %w", err)
	}
	outPath := outFile.Name()
	_ = outFile.Close()
	defer func() { _ = os.Remove(outPath) }()

	absWorkDir := req.WorkDir
	if abs, aerr := filepath.Abs(req.WorkDir); aerr == nil {
		absWorkDir = abs
	}

	envList := append([]string(nil), os.Environ()...)
	// 先注入业务环境变量，再写入标准 PINE_* 契约变量，防止业务变量覆盖平台保留键。
	for k, v := range req.EnvVars {
		key := strings.TrimSpace(k)
		if key == "" || strings.HasPrefix(key, "PINE_") || strings.ContainsAny(key, "=\r\n\x00 ") {
			continue
		}
		envList = append(envList, key+"="+v)
	}
	for k, v := range baseVars {
		envList = append(envList, k+"="+v)
	}
	envList = append(envList,
		"PINE_WORK_DIR="+absWorkDir,
		"PINE_BUILD_DIR="+buildDir,
		"PINE_OUTPUT_FILE="+outPath,
	)

	cmd := exec.CommandContext(ctx, "sh", "-eu", "-s")
	cmd.Dir = absWorkDir
	cmd.Env = envList
	cmd.Stdin = strings.NewReader(script + "\n")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()

	outBytes, _ := os.ReadFile(outPath)
	return strings.TrimSpace(buf.String()), string(outBytes), runErr
}

func runDeployScriptSSH(ctx context.Context, req ScriptRunRequest, script string, baseVars map[string]string) (string, string, error) {
	randTag := randomHex4()
	remoteRoot := fmt.Sprintf("/tmp/pine-deploy-%s-%s", sanitizeToken(req.ProjectSlug), randTag)
	remoteSrc := remoteRoot + "/src"
	remoteBuild := remoteRoot + "/build"
	remoteOut := remoteRoot + "/output.env"

	// 无论上传、执行成功或失败，结束后始终清理远端本次临时源码与构建目录。
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cleanCancel()
		_, _ = req.SSHRunner.Run(cleanCtx, "rm -rf "+shellSingleQuote(remoteRoot))
	}()

	if upOut, err := req.SSHRunner.UploadDir(ctx, req.WorkDir, remoteSrc); err != nil {
		return upOut, "", fmt.Errorf("SSH 上传发布源码失败: %w", err)
	}

	var exports strings.Builder
	// 先导出业务环境变量，再导出平台保留 PINE_* 变量（按排序顺序稳定输出）。
	var userKeys []string
	for k := range req.EnvVars {
		key := strings.TrimSpace(k)
		if key == "" || strings.HasPrefix(key, "PINE_") || !isSafeShellIdent(key) {
			continue
		}
		userKeys = append(userKeys, key)
	}
	slices.Sort(userKeys)
	for _, k := range userKeys {
		fmt.Fprintf(&exports, "export %s=%s\n", k, shellSingleQuote(req.EnvVars[k]))
	}

	allBase := make(map[string]string, len(baseVars)+3)
	for k, v := range baseVars {
		allBase[k] = v
	}
	allBase["PINE_WORK_DIR"] = remoteSrc
	allBase["PINE_BUILD_DIR"] = remoteBuild
	allBase["PINE_OUTPUT_FILE"] = remoteOut

	var baseKeys []string
	for k := range allBase {
		baseKeys = append(baseKeys, k)
	}
	slices.Sort(baseKeys)
	for _, k := range baseKeys {
		fmt.Fprintf(&exports, "export %s=%s\n", k, shellSingleQuote(allBase[k]))
	}

	encodedScript := base64.StdEncoding.EncodeToString([]byte(script + "\n"))
	remoteCmd := fmt.Sprintf(
		"set -eu\nmkdir -p %s\n: > %s\n%scd %s\nset +e\nprintf '%%s' %s | base64 -d | sh -eu\nstatus=$?\nset -e\necho %s\ncat %s 2>/dev/null || true\necho %s\nexit $status",
		shellSingleQuote(remoteBuild),
		shellSingleQuote(remoteOut),
		exports.String(),
		shellSingleQuote(remoteSrc),
		shellSingleQuote(encodedScript),
		outputMarkerBegin,
		shellSingleQuote(remoteOut),
		outputMarkerEnd,
	)

	rawOut, runErr := req.SSHRunner.Run(ctx, remoteCmd)
	cleanOut, outEnv := splitMarkedOutput(rawOut)
	return cleanOut, outEnv, runErr
}

// CleanupStaleDeployResources 在新版本成功上线并健康就绪后，自动清理同一项目残留的历史旧容器
// （保留当前活跃容器）以及超出保留上限的历史镜像标签，防止容器与镜像长期膨胀。
func CleanupStaleDeployResources(ctx context.Context, req ScriptRunRequest, keepImages int) string {
	if keepImages <= 0 {
		keepImages = DefaultKeepImages
	}
	envKind := strings.TrimSpace(req.Environment)
	if envKind == "" {
		envKind = "production"
	}
	activeContainer := LocalContainerName(req.OrganizationID, req.ProjectSlug, envKind)
	imageRepo := ImageRepo(req.OrganizationID, req.ProjectSlug)
	activeImage := ImageRef(req.OrganizationID, req.ProjectSlug, req.VersionTag)

	cleanupScript := fmt.Sprintf(`set -u
ORG_ID=%s
SLUG=%s
ACTIVE_CTR=%s
IMAGE_REPO=%s
ACTIVE_IMG=%s
KEEP=%d

# 1. 清理同一项目下仍残留的非当前活跃受管部署容器
for cid in $(docker ps -aq --filter "label=pine.deploy=true" --filter "label=pine.organization_id=${ORG_ID}" --filter "label=pine.project_slug=${SLUG}" 2>/dev/null || true); do
  cname=$(docker inspect --format '{{.Name}}' "$cid" 2>/dev/null | sed 's#^/##' || true)
  if [ -n "$cname" ] && [ "$cname" != "$ACTIVE_CTR" ]; then
    docker rm -f "$cid" >/dev/null 2>&1 && echo "removed_stale_container:${cname}"
  fi
done

# 2. 按创建时间保留最近 KEEP 个版本镜像用于回滚，清理更早的陈旧镜像
count=0
for ref in $(docker images --format '{{.Repository}}:{{.Tag}}' "$IMAGE_REPO" 2>/dev/null | grep -v '<none>' || true); do
  if [ "$ref" = "$ACTIVE_IMG" ]; then
    count=$((count + 1))
    continue
  fi
  count=$((count + 1))
  if [ "$count" -gt "$KEEP" ]; then
    docker rmi "$ref" >/dev/null 2>&1 && echo "removed_stale_image:${ref}" || true
  fi
done
`,
		shellSingleQuote(strings.TrimSpace(req.OrganizationID)),
		shellSingleQuote(sanitizeToken(req.ProjectSlug)),
		shellSingleQuote(activeContainer),
		shellSingleQuote(imageRepo),
		shellSingleQuote(activeImage),
		keepImages,
	)

	cleanCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var out string
	if req.Provider == "docker_ssh" && req.SSHRunner != nil {
		out, _ = req.SSHRunner.Run(cleanCtx, cleanupScript)
	} else {
		cmd := exec.CommandContext(cleanCtx, "sh", "-c", cleanupScript)
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		_ = cmd.Run()
		out = strings.TrimSpace(buf.String())
	}
	return strings.TrimSpace(out)
}

func splitMarkedOutput(raw string) (stdout string, outputEnv string) {
	startIdx := strings.Index(raw, outputMarkerBegin)
	if startIdx < 0 {
		return strings.TrimSpace(raw), ""
	}
	before := strings.TrimSpace(raw[:startIdx])
	rest := raw[startIdx+len(outputMarkerBegin):]
	endIdx := strings.Index(rest, outputMarkerEnd)
	if endIdx < 0 {
		return before, strings.TrimSpace(rest)
	}
	return before, strings.TrimSpace(rest[:endIdx])
}

func parseScriptOutputs(outputEnv, stdout string) (accessURL string, hostPort int) {
	parseBlock := func(text string) {
		for line := range strings.SplitSeq(text, "\n") {
			l := strings.TrimSpace(strings.TrimRight(line, "\r"))
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok {
				continue
			}
			k = strings.ToUpper(strings.TrimSpace(k))
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			switch k {
			case "PINE_ACCESS_URL", "ACCESS_URL":
				if v != "" {
					accessURL = v
				}
			case "PINE_HOST_PORT", "HOST_PORT":
				if p, err := strconv.Atoi(v); err == nil && p > 0 {
					hostPort = p
				}
			}
		}
	}
	parseBlock(stdout)
	parseBlock(outputEnv)
	return accessURL, hostPort
}

func redactDeploySecrets(text string, secrets []string) string {
	out := text
	for _, sec := range secrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 6 {
			out = strings.ReplaceAll(out, s, "***REDACTED***")
		}
	}
	return out
}

func isSafeShellIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

func randomHex4() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano()&0xffffffff, 16)
	}
	return hex.EncodeToString(b[:])
}
