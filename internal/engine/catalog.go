package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/mount"
	"github.com/docker/docker/client"
	"github.com/docker/docker/pkg/stdcopy"
	"pine/internal/domain"
	"pine/internal/llm"
)

// ModelOption 描述单个系统 AI 引擎可选模型的展示选项。
type ModelOption struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// NormalizeReasoningEffort 规范化不同引擎支持的推理/思考深度档位。
// 返回 "" 表示使用引擎默认档位；传入非法值时同样安全归一化为空。
func NormalizeReasoningEffort(engineType, raw string) string {
	val := strings.ToLower(strings.TrimSpace(raw))
	if val == "" || val == "default" || val == "auto" {
		return ""
	}
	switch domain.NormalizeSystemEngine(engineType) {
	case domain.SystemEngineAntigravity:
		switch val {
		case "low", "medium", "high", "max":
			return val
		case "xhigh", "extra":
			return "max"
		}
	case domain.SystemEngineCursor:
		switch val {
		case "low", "medium", "high", "xhigh", "max":
			return val
		case "extra":
			return "xhigh"
		}
	case domain.SystemEngineCodex, domain.SystemEngineCodeBuddy:
		switch val {
		case "low", "medium", "high":
			return val
		}
	}
	return ""
}

// ModelsForEngine 按具体引擎与子模式（如 CodeBuddy 环境）返回内置推荐模型目录（用于未配置凭据或无实时接口时的降级列表）。
func ModelsForEngine(engineType, variant string) []ModelOption {
	switch domain.NormalizeSystemEngine(engineType) {
	case domain.SystemEngineCodex:
		return []ModelOption{
			{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", Description: "主力编程与重构模型"},
			{ID: "gpt-5.2-codex", Label: "GPT-5.2-Codex", Description: "稳定通用编程模型"},
			{ID: "gpt-5.1-codex-max", Label: "GPT-5.1-Codex-Max", Description: "长程深度推理模型"},
			{ID: "gpt-5.1-codex-mini", Label: "GPT-5.1-Codex-Mini", Description: "高性价比快速模型"},
			{ID: "o3", Label: "o3", Description: "深度推理模型"},
		}
	case domain.SystemEngineAntigravity:
		return []ModelOption{
			{ID: "gemini-4-neon", Label: "Gemini 4 Neon", Description: "主力推理与多步编码"},
			{ID: "gemini-4-carbon", Label: "Gemini 4 Carbon", Description: "深度架构与长程重构"},
			{ID: "gemini-4-hydrogen", Label: "Gemini 4 Hydrogen", Description: "高速高配额执行"},
			{ID: "gemini-helium", Label: "Gemini Helium", Description: "极速轻量任务"},
			{ID: "gemini-pro-orchestrator", Label: "Orchestrator", Description: "规划与执行混合编排"},
			{ID: "gemini-4-argon", Label: "Gemini 4 Argon", Description: "企业级深度推理"},
		}
	case domain.SystemEngineCodeBuddy:
		if strings.EqualFold(strings.TrimSpace(variant), "global") {
			return []ModelOption{
				{ID: "default-model", Label: "默认模型 (default-model)", Description: "官方默认路由"},
				{ID: "balanced-model", Label: "均衡模型 (balanced-model)", Description: "速度与质量均衡"},
				{ID: "primary-model", Label: "主力模型 (primary-model)", Description: "复杂任务主力模型"},
				{ID: "deep-model", Label: "深度推理 (deep-model)", Description: "深度思考与架构设计"},
				{ID: "claude-sonnet-4-5", Label: "Claude Sonnet 4.5", Description: "海外版 Anthropic 模型"},
				{ID: "gpt-5", Label: "GPT-5", Description: "海外版 OpenAI 模型"},
				{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Description: "海外版 Google 模型"},
			}
		}
		return []ModelOption{
			{ID: "default-model", Label: "默认模型 (default-model)", Description: "官方默认路由"},
			{ID: "balanced-model", Label: "均衡模型 (balanced-model)", Description: "速度与质量均衡"},
			{ID: "primary-model", Label: "主力模型 (primary-model)", Description: "复杂任务主力模型"},
			{ID: "deep-model", Label: "深度推理 (deep-model)", Description: "深度思考与架构设计"},
			{ID: "deepseek-v3.2", Label: "DeepSeek V3.2", Description: "高性价比通用编码"},
			{ID: "glm-5.3", Label: "智谱 GLM-5.3", Description: "国产主力编码模型"},
			{ID: "kimi-k3", Label: "Kimi K3", Description: "长上下文代码理解"},
		}
	case domain.SystemEngineCursor:
		return []ModelOption{
			{ID: "auto", Label: "Auto", Description: "Grok Build 智能自动路由"},
			{ID: "grok-4.7", Label: "Grok 4.7", Description: "xAI 旗舰长程推理与编程模型"},
			{ID: "grok-4.6", Label: "Grok 4.6", Description: "xAI 高阶编码推理模型"},
			{ID: "grok-4.5", Label: "Grok 4.5", Description: "xAI 通用混合专家模型"},
			{ID: "composer-2.5", Label: "Composer 2.5", Description: "高速交互式编程模型"},
			{ID: "claude-4.5-sonnet", Label: "Claude 4.5 Sonnet", Description: "Anthropic 编码主力"},
			{ID: "claude-4.5-opus", Label: "Claude 4.5 Opus", Description: "Anthropic 深度推理"},
			{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", Description: "OpenAI 编程主力"},
			{ID: "gemini-2.5-pro", Label: "Gemini 2.5 Pro", Description: "Google 长上下文模型"},
		}
	default:
		return nil
	}
}

// EngineVersionInfo 描述单个外部系统引擎在组织隔离缓存中的实际 CLI 安装态与版本号。
type EngineVersionInfo struct {
	Installed bool   `json:"installed"`
	Version   string `json:"cli_version"`
	CheckedAt string `json:"version_checked_at"`
}

// OrgVersionsSnapshot 汇总指定组织全部外部引擎 CLI 的探测结果。
type OrgVersionsSnapshot struct {
	Engines   map[string]EngineVersionInfo
	CheckedAt time.Time
}

const (
	versionCacheTTL = 5 * time.Minute
	modelCacheTTL   = 10 * time.Minute
)

var (
	versionTokenRe = regexp.MustCompile(`\bv?(\d+\.\d+(?:\.\d+)?(?:-[0-9A-Za-z._-]+)?)\b`)
	ansiEscapeRe   = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	cliModelLineRe = regexp.MustCompile(`^[\s•*\-▸>]*([A-Za-z0-9][A-Za-z0-9._:/-]{1,64})(?:\s+[-–—:]\s+|\s{2,})(.*)$`)
)

// ParseCLIVersion 从各外部引擎 `--version` 输出中提取简洁规范的版本号（不含冗余前后缀）。
func ParseCLIVersion(raw string) string {
	clean := ansiEscapeRe.ReplaceAllString(raw, "")
	for line := range strings.SplitSeq(clean, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if m := versionTokenRe.FindStringSubmatch(t); len(m) >= 2 {
			return m[1]
		}
		if len(t) <= 48 {
			return t
		}
		return t[:48]
	}
	return ""
}

// ParseCLIModelsOutput 从 `cursor-agent --list-models` 或 `agy models` 等 CLI 文本输出解析模型选项列表。
func ParseCLIModelsOutput(raw string) []ModelOption {
	clean := ansiEscapeRe.ReplaceAllString(raw, "")
	seen := make(map[string]bool)
	var out []ModelOption
	for line := range strings.SplitSeq(clean, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "─") || strings.HasPrefix(t, "=") {
			continue
		}
		low := strings.ToLower(t)
		if strings.HasPrefix(low, "available models") ||
			strings.HasPrefix(low, "usage:") ||
			strings.HasPrefix(low, "tip:") ||
			strings.HasPrefix(low, "error:") ||
			strings.HasPrefix(low, "warning:") ||
			strings.HasPrefix(low, "loading") ||
			strings.HasPrefix(low, "model ") && strings.Contains(low, "description") {
			continue
		}
		var id, desc string
		if m := cliModelLineRe.FindStringSubmatch(t); len(m) == 3 {
			id = strings.TrimSpace(m[1])
			desc = strings.TrimSpace(m[2])
		} else if fields := strings.Fields(t); len(fields) == 1 && len(fields[0]) >= 2 && len(fields[0]) <= 64 {
			cand := strings.Trim(fields[0], "•*-▸>:")
			if cand != "" && !strings.ContainsAny(cand, "()[]{}") {
				id = cand
			}
		}
		if id == "" || seen[id] {
			continue
		}
		// 跳过明显是英文标题或说明的词（如 "Current"、"Default" 等无连字符/数字的普通词，但保留 "auto" / "o3"）。
		lowID := strings.ToLower(id)
		if lowID != "auto" && lowID != "o3" && !strings.ContainsAny(id, "-._0123456789") {
			continue
		}
		seen[id] = true
		label := id
		if desc != "" && !strings.HasPrefix(desc, "(") {
			if idx := strings.Index(desc, "  "); idx > 0 {
				label = strings.TrimSpace(desc[:idx])
				desc = strings.TrimSpace(desc[idx:])
			}
		}
		out = append(out, ModelOption{ID: id, Label: label, Description: desc})
	}
	return out
}

func orgCLICacheVolumeName(orgID string) string {
	cacheSuffix := "shared"
	if orgID = strings.TrimSpace(orgID); orgID != "" {
		sum := sha256.Sum256([]byte(orgID))
		cacheSuffix = hex.EncodeToString(sum[:])[:16]
	}
	return "pine-cache-cli-" + cacheSuffix
}

// LiveModelQuery 描述向外部引擎自动拉取真实可用模型列表所需的运行期上下文。
type LiveModelQuery struct {
	OrgID          string
	EngineType     string
	AuthMode       string
	BaseURL        string
	Credentials    string
	GCPProject     string
	GCPLocation    string
	Installed      bool
	ForceRefresh   bool
}

type cachedModelsEntry struct {
	models      []ModelOption
	source      string // live | catalog
	fingerprint string
	expiresAt   time.Time
}

// VersionProber 负责按组织探测、安装/升级外部系统 AI 引擎 CLI 及自动发现真实可用模型列表（无包级全局状态）。
type VersionProber struct {
	sandboxDriver string
	mu            sync.Mutex
	cache         map[string]OrgVersionsSnapshot
	modelCache    map[string]cachedModelsEntry
	cli           *client.Client
}

// NewVersionProber 创建外部引擎 CLI 版本探测、安装升级与模型自动发现管理器。
func NewVersionProber(sandboxDriver string) *VersionProber {
	return &VersionProber{
		sandboxDriver: strings.ToLower(strings.TrimSpace(sandboxDriver)),
		cache:         make(map[string]OrgVersionsSnapshot),
		modelCache:    make(map[string]cachedModelsEntry),
	}
}

// InvalidateModels 清除指定组织（或指定引擎）的模型列表缓存，通常在凭据保存/解绑或 CLI 升级后调用。
func (p *VersionProber) InvalidateModels(orgID, engineType string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	prefix := strings.TrimSpace(orgID) + ":"
	if engineType != "" {
		delete(p.modelCache, prefix+domain.NormalizeSystemEngine(engineType))
		return
	}
	for k := range p.modelCache {
		if strings.HasPrefix(k, prefix) {
			delete(p.modelCache, k)
		}
	}
}

// DiscoverModels 按具体引擎与已配置凭据自动尝试拉取真实可用模型列表；失败或不支持时静默回退内置目录。
// 返回模型选项列表与来源标记（"live" 表示实时拉取，"catalog" 表示内置推荐目录）。
func (p *VersionProber) DiscoverModels(ctx context.Context, q LiveModelQuery, fallbackVariant string) ([]ModelOption, string) {
	eng := domain.NormalizeSystemEngine(q.EngineType)
	fallback := ModelsForEngine(eng, fallbackVariant)
	cred := strings.TrimSpace(q.Credentials)
	if cred == "" {
		return fallback, "catalog"
	}

	fpHash := sha256.Sum256([]byte(eng + "|" + q.AuthMode + "|" + q.BaseURL + "|" + q.GCPProject + "|" + cred))
	fp := hex.EncodeToString(fpHash[:8])
	cacheKey := strings.TrimSpace(q.OrgID) + ":" + eng

	p.mu.Lock()
	if !q.ForceRefresh {
		if entry, ok := p.modelCache[cacheKey]; ok && entry.fingerprint == fp && time.Now().Before(entry.expiresAt) {
			p.mu.Unlock()
			return entry.models, entry.source
		}
	}
	p.mu.Unlock()

	var live []ModelOption
	switch eng {
	case domain.SystemEngineCodex:
		if strings.EqualFold(q.AuthMode, "api_key") {
			if disc, err := llm.ListProviderModels(ctx, "openai_compat", q.BaseURL, cred); err == nil && len(disc) > 0 {
				live = make([]ModelOption, 0, len(disc))
				for _, m := range disc {
					live = append(live, ModelOption{ID: m.ID, Label: m.Label, Description: m.Description})
				}
			}
		}
	case domain.SystemEngineAntigravity:
		if q.Installed && p.sandboxDriver != "local" {
			live = p.probeAntigravityModelsDocker(ctx, q)
		}
		if len(live) == 0 && strings.EqualFold(q.AuthMode, "api_key") {
			if disc, err := llm.ListProviderModels(ctx, "gemini", "", cred); err == nil && len(disc) > 0 {
				live = make([]ModelOption, 0, len(disc))
				for _, m := range disc {
					live = append(live, ModelOption{ID: m.ID, Label: m.Label, Description: m.Description})
				}
			}
		}
	case domain.SystemEngineCursor:
		if q.Installed {
			live = p.probeGrokModels(ctx, q)
		}
		if len(live) == 0 && strings.HasPrefix(cred, "xai-") {
			if disc, err := llm.ListProviderModels(ctx, "openai_compat", "https://api.x.ai/v1", cred); err == nil && len(disc) > 0 {
				live = make([]ModelOption, 0, len(disc))
				for _, m := range disc {
					live = append(live, ModelOption{ID: m.ID, Label: m.Label, Description: m.Description})
				}
			}
		}
	}

	result := fallback
	source := "catalog"
	if len(live) > 0 {
		result = live
		source = "live"
	}

	p.mu.Lock()
	p.modelCache[cacheKey] = cachedModelsEntry{
		models:      result,
		source:      source,
		fingerprint: fp,
		expiresAt:   time.Now().Add(modelCacheTTL),
	}
	p.mu.Unlock()
	return result, source
}

// InstallOrUpgradeCLI 在隔离沙箱容器中安装或升级指定外部系统 AI 引擎 CLI 到组织共享缓存卷，并刷新版本缓存。
func (p *VersionProber) InstallOrUpgradeCLI(ctx context.Context, orgID, engineType string) (EngineVersionInfo, error) {
	eng := domain.NormalizeSystemEngine(engineType)
	switch eng {
	case domain.SystemEngineCodex, domain.SystemEngineAntigravity, domain.SystemEngineCodeBuddy, domain.SystemEngineCursor:
	default:
		return EngineVersionInfo{}, fmt.Errorf("不支持安装该引擎 CLI：%s", engineType)
	}
	if p.sandboxDriver == "local" {
		return EngineVersionInfo{}, errors.New("当前为本地沙箱模式（PINE_SANDBOX_DRIVER=local），请直接在宿主机终端安装或升级对应 CLI")
	}

	cli, err := p.dockerClient()
	if err != nil {
		return EngineVersionInfo{}, fmt.Errorf("连接 Docker 守护进程失败: %w", err)
	}
	image := p.pickProbeImage(ctx, cli)
	if image == "" {
		return EngineVersionInfo{}, errors.New("未找到可用的 Pine 沙箱基础镜像（如 pine-sbx/node:22 或 pine-sbx/base），请先构建沙箱镜像")
	}

	volName := orgCLICacheVolumeName(orgID)
	var script string
	switch eng {
	case domain.SystemEngineCodex:
		script = `
set -eu
export PATH="/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$PATH"
mkdir -p /opt/pine-cli/npm /opt/pine-cli/bin
if ! command -v npm >/dev/null 2>&1; then
  echo "当前沙箱镜像缺少 Node.js/npm，无法安装 @openai/codex" >&2
  exit 1
fi
npm install -g --prefix /opt/pine-cli/npm @openai/codex@latest
codex --version
`
	case domain.SystemEngineAntigravity:
		script = `
set -eu
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
mkdir -p /opt/pine-cli/bin /tmp/agy-stage
cat > /tmp/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
export CURL_HOME=/tmp
curl -fsSL https://antigravity.google/cli/install.sh | bash -s -- -d /tmp/agy-stage
src=""
if [ -x /tmp/agy-stage/agy ]; then src=/tmp/agy-stage/agy
elif [ -x "$HOME/.local/bin/agy" ]; then src="$HOME/.local/bin/agy"
elif command -v agy >/dev/null 2>&1; then src="$(command -v agy)"; fi
if [ -n "$src" ] && [ "$src" != "/opt/pine-cli/bin/agy" ]; then
  cp -f "$src" /opt/pine-cli/bin/agy.tmp.$$ && chmod +x /opt/pine-cli/bin/agy.tmp.$$ && mv -f /opt/pine-cli/bin/agy.tmp.$$ /opt/pine-cli/bin/agy
fi
/opt/pine-cli/bin/agy --version
`
	case domain.SystemEngineCodeBuddy:
		script = `
set -eu
export PATH="/opt/pine-cli/codebuddy-root/.local/bin:/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$PATH"
mkdir -p /opt/pine-cli/codebuddy-root/.local/bin /opt/pine-cli/bin /opt/pine-cli/npm
cat > /tmp/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
export CURL_HOME=/tmp
HOME=/opt/pine-cli/codebuddy-root curl -fsSL https://copilot.tencent.com/cli/install.sh | HOME=/opt/pine-cli/codebuddy-root bash || true
if ! command -v codebuddy >/dev/null 2>&1 && command -v npm >/dev/null 2>&1; then
  npm install -g --prefix /opt/pine-cli/npm @tencent-ai/codebuddy-code@latest
fi
codebuddy --version
`
	case domain.SystemEngineCursor:
		script = `
set -eu
export PATH="/opt/pine-cli/grok-root/.local/bin:/opt/pine-cli/grok-root/.grok/bin:/opt/pine-cli/bin:$PATH"
mkdir -p /opt/pine-cli/grok-root/.local/bin /opt/pine-cli/bin
cat > /tmp/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
export CURL_HOME=/tmp
HOME=/opt/pine-cli/grok-root curl -fsSL https://x.ai/cli/unified/install.sh | HOME=/opt/pine-cli/grok-root bash
GROK_BIN="$(command -v grok || command -v agent || command -v cursor-agent)"
"$GROK_BIN" --version
`
	}

	installCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()

	pidsLimit := int64(256)
	created, err := cli.ContainerCreate(installCtx,
		&container.Config{
			Image: image,
			Cmd:   []string{"bash", "-c", script},
			Labels: map[string]string{
				"pine.managed":         "true",
				"pine.organization_id": orgID,
				"pine.purpose":         "engine_cli_install",
			},
		},
		&container.HostConfig{
			Mounts: []mount.Mount{
				{Type: mount.TypeVolume, Source: volName, Target: "/opt/pine-cli"},
			},
			Resources: container.Resources{
				Memory:    1024 * 1024 * 1024,
				NanoCPUs:  2_000_000_000,
				PidsLimit: &pidsLimit,
			},
			SecurityOpt: []string{"no-new-privileges:true"},
			ExtraHosts:  []string{"host.docker.internal:host-gateway"},
		},
		nil, nil, "",
	)
	if err != nil {
		return EngineVersionInfo{}, fmt.Errorf("创建 CLI 安装容器失败: %w", err)
	}
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cleanCancel()
		_ = cli.ContainerRemove(cleanCtx, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}()

	if err := cli.ContainerStart(installCtx, created.ID, container.StartOptions{}); err != nil {
		return EngineVersionInfo{}, fmt.Errorf("启动 CLI 安装容器失败: %w", err)
	}
	statusCh, errCh := cli.ContainerWait(installCtx, created.ID, container.WaitConditionNotRunning)
	var exitCode int64
	select {
	case <-installCtx.Done():
		return EngineVersionInfo{}, errors.New("安装或升级 CLI 超时，请检查沙箱网络连通性")
	case werr := <-errCh:
		return EngineVersionInfo{}, fmt.Errorf("等待 CLI 安装结束失败: %w", werr)
	case st := <-statusCh:
		exitCode = st.StatusCode
	}

	var stdout, stderr bytes.Buffer
	if rc, lerr := cli.ContainerLogs(installCtx, created.ID, container.LogsOptions{ShowStdout: true, ShowStderr: true}); lerr == nil {
		_, _ = stdcopy.StdCopy(&stdout, &stderr, rc)
		_ = rc.Close()
	}
	if exitCode != 0 {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if len(detail) > 360 {
			detail = "..." + detail[len(detail)-360:]
		}
		return EngineVersionInfo{}, fmt.Errorf("安装或升级 %s CLI 失败（退出码 %d）：%s", eng, exitCode, detail)
	}

	p.InvalidateModels(orgID, eng)
	snap := p.Probe(ctx, orgID, true)
	return snap.Engines[eng], nil
}

// Probe 返回指定组织四个外部引擎的安装态与版本号；forceRefresh=false 时命中 5 分钟缓存直接返回。
func (p *VersionProber) Probe(ctx context.Context, orgID string, forceRefresh bool) OrgVersionsSnapshot {
	orgID = strings.TrimSpace(orgID)
	p.mu.Lock()
	if !forceRefresh {
		if snap, ok := p.cache[orgID]; ok && time.Since(snap.CheckedAt) < versionCacheTTL {
			p.mu.Unlock()
			return snap
		}
	}
	p.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	var versions map[string]EngineVersionInfo
	if p.sandboxDriver == "local" {
		versions = p.probeLocal(probeCtx)
	} else {
		versions = p.probeDockerVolume(probeCtx, orgID)
	}
	now := time.Now()
	checkedStr := now.Format(time.RFC3339)
	for _, key := range []string{
		domain.SystemEngineCodex,
		domain.SystemEngineAntigravity,
		domain.SystemEngineCodeBuddy,
		domain.SystemEngineCursor,
	} {
		v := versions[key]
		v.CheckedAt = checkedStr
		versions[key] = v
	}

	snap := OrgVersionsSnapshot{
		Engines:   versions,
		CheckedAt: now,
	}
	p.mu.Lock()
	p.cache[orgID] = snap
	p.mu.Unlock()
	return snap
}

func (p *VersionProber) dockerClient() (*client.Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cli != nil {
		return p.cli, nil
	}
	cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	p.cli = cli
	return cli, nil
}

func (p *VersionProber) pickProbeImage(ctx context.Context, cli *client.Client) string {
	candidates := []string{
		"pine-sbx/node:22",
		"pine-sbx/go:1.27",
		"pine-sbx/base",
		"pine-sbx/python:3.12",
		"debian:bookworm-slim",
	}
	for _, img := range candidates {
		if _, err := cli.ImageInspect(ctx, img); err == nil {
			return img
		}
	}
	return ""
}

func (p *VersionProber) runReadonlyCLICommand(ctx context.Context, orgID, script string, env []string, allowNet bool) string {
	cli, err := p.dockerClient()
	if err != nil {
		return ""
	}
	image := p.pickProbeImage(ctx, cli)
	if image == "" {
		return ""
	}
	volName := orgCLICacheVolumeName(orgID)
	if _, verr := cli.VolumeInspect(ctx, volName); verr != nil {
		return ""
	}

	runCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	pidsLimit := int64(64)
	hostCfg := &container.HostConfig{
		Mounts: []mount.Mount{
			{Type: mount.TypeVolume, Source: volName, Target: "/opt/pine-cli", ReadOnly: true},
		},
		Resources: container.Resources{
			Memory:    384 * 1024 * 1024,
			NanoCPUs:  1_000_000_000,
			PidsLimit: &pidsLimit,
		},
		SecurityOpt: []string{"no-new-privileges:true"},
		ExtraHosts:  []string{"host.docker.internal:host-gateway"},
	}
	if !allowNet {
		hostCfg.NetworkMode = "none"
	}

	created, err := cli.ContainerCreate(runCtx,
		&container.Config{
			Image: image,
			Env:   env,
			Cmd:   []string{"sh", "-c", script},
			Labels: map[string]string{
				"pine.managed":         "true",
				"pine.organization_id": orgID,
				"pine.purpose":         "engine_probe",
			},
		},
		hostCfg, nil, nil, "",
	)
	if err != nil {
		return ""
	}
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_ = cli.ContainerRemove(cleanCtx, created.ID, container.RemoveOptions{Force: true, RemoveVolumes: true})
	}()

	if err := cli.ContainerStart(runCtx, created.ID, container.StartOptions{}); err != nil {
		return ""
	}
	statusCh, errCh := cli.ContainerWait(runCtx, created.ID, container.WaitConditionNotRunning)
	select {
	case <-runCtx.Done():
		return ""
	case <-errCh:
		return ""
	case <-statusCh:
	}

	rc, err := cli.ContainerLogs(runCtx, created.ID, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	var stdout, stderr bytes.Buffer
	_, _ = stdcopy.StdCopy(&stdout, &stderr, rc)
	return stdout.String()
}

func (p *VersionProber) probeGrokModels(ctx context.Context, q LiveModelQuery) []ModelOption {
	credEnv := "XAI_API_KEY=" + q.Credentials
	if strings.HasPrefix(strings.TrimSpace(q.Credentials), "key_") {
		credEnv = "CURSOR_API_KEY=" + q.Credentials
	}
	if p.sandboxDriver == "local" {
		for _, bin := range []string{"grok", "agent", "cursor-agent"} {
			if binPath, err := exec.LookPath(bin); err == nil && binPath != "" {
				cmdCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
				args := []string{"models"}
				if bin == "cursor-agent" {
					args = []string{"--list-models"}
				}
				cmd := exec.CommandContext(cmdCtx, binPath, args...)
				cmd.Env = append(cmd.Environ(), credEnv, "GROK_FOLDER_TRUST=0")
				out, _ := cmd.CombinedOutput()
				cancel()
				if models := ParseCLIModelsOutput(string(out)); len(models) > 0 {
					return models
				}
			}
		}
		return nil
	}
	script := `
export PATH="/opt/pine-cli/grok-root/.local/bin:/opt/pine-cli/grok-root/.grok/bin:/opt/pine-cli/cursor-root/.local/bin:/opt/pine-cli/bin:$PATH"
if command -v grok >/dev/null 2>&1; then
  grok models 2>/dev/null || true
elif command -v cursor-agent >/dev/null 2>&1; then
  cursor-agent --list-models 2>/dev/null || cursor-agent models 2>/dev/null || true
elif command -v agent >/dev/null 2>&1; then
  agent models 2>/dev/null || agent --list-models 2>/dev/null || true
fi
`
	out := p.runReadonlyCLICommand(ctx, q.OrgID, script, []string{"HOME=/tmp", credEnv, "GROK_FOLDER_TRUST=0"}, true)
	return ParseCLIModelsOutput(out)
}

func (p *VersionProber) probeAntigravityModelsDocker(ctx context.Context, q LiveModelQuery) []ModelOption {
	env := []string{"HOME=/tmp/agy-probe"}
	var setup string
	switch strings.ToLower(strings.TrimSpace(q.AuthMode)) {
	case "api_key":
		env = append(env, "GEMINI_API_KEY="+q.Credentials)
		setup = `mkdir -p /tmp/agy-probe/.gemini/antigravity-cli && printf '{"modelProvider":"gemini"}' > /tmp/agy-probe/.gemini/antigravity-cli/settings.json`
	case "adc":
		b64 := base64.StdEncoding.EncodeToString([]byte(q.Credentials))
		env = append(env,
			"PINE_PROBE_CRED="+b64,
			"GOOGLE_APPLICATION_CREDENTIALS=/tmp/agy-probe/adc.json",
			"AGY_ADC_AUTH=true",
			"GOOGLE_CLOUD_LOCATION="+q.GCPLocation,
		)
		if q.GCPProject != "" {
			env = append(env, "GOOGLE_CLOUD_PROJECT="+q.GCPProject, "GOOGLE_CLOUD_QUOTA_PROJECT="+q.GCPProject)
		}
		setup = `mkdir -p /tmp/agy-probe && printf '%s' "$PINE_PROBE_CRED" | base64 -d > /tmp/agy-probe/adc.json && chmod 600 /tmp/agy-probe/adc.json`
	default: // oauth_bundle
		if strings.HasPrefix(strings.TrimSpace(q.Credentials), "{") {
			b64 := base64.StdEncoding.EncodeToString([]byte(q.Credentials))
			env = append(env, "PINE_PROBE_CRED="+b64)
			setup = `mkdir -p /tmp/agy-probe/.gemini && printf '%s' "$PINE_PROBE_CRED" | base64 -d > /tmp/agy-probe/.gemini/oauth_creds.json && chmod 600 /tmp/agy-probe/.gemini/oauth_creds.json`
		} else {
			env = append(env, "PINE_PROBE_CRED="+strings.TrimSpace(q.Credentials))
			setup = `mkdir -p /tmp/agy-probe && printf '%s' "$PINE_PROBE_CRED" | base64 -d | tar -xzf - -C /tmp/agy-probe 2>/dev/null`
		}
	}
	script := `
export PATH="/opt/pine-cli/bin:$PATH"
` + setup + `
if command -v agy >/dev/null 2>&1; then
  agy models 2>/dev/null || true
fi
`
	out := p.runReadonlyCLICommand(ctx, q.OrgID, script, env, true)
	return ParseCLIModelsOutput(out)
}

func (p *VersionProber) probeDockerVolume(ctx context.Context, orgID string) map[string]EngineVersionInfo {
	out := make(map[string]EngineVersionInfo, 4)
	probeScript := `
export PATH="/opt/pine-cli/bin:/opt/pine-cli/npm/bin:/opt/pine-cli/codebuddy-root/.local/bin:/opt/pine-cli/grok-root/.local/bin:/opt/pine-cli/grok-root/.grok/bin:/opt/pine-cli/cursor-root/.local/bin:$PATH"
probe_one() {
  key="$1"; shift
  for bin in "$@"; do
    if command -v "$bin" >/dev/null 2>&1; then
      ver="$("$bin" --version 2>&1 | head -n 2 | tr '\r\n' ' ')"
      printf 'PINE_VER:%s:1:%s\n' "$key" "$ver"
      return 0
    fi
  done
  printf 'PINE_VER:%s:0:\n' "$key"
}
probe_one codex codex
probe_one antigravity agy
probe_one codebuddy codebuddy
probe_one cursor grok cursor-agent agent
`
	stdout := p.runReadonlyCLICommand(ctx, orgID, probeScript, nil, false)
	for line := range strings.SplitSeq(stdout, "\n") {
		line = strings.TrimSpace(line)
		rest, ok := strings.CutPrefix(line, "PINE_VER:")
		if !ok {
			continue
		}
		parts := strings.SplitN(rest, ":", 3)
		if len(parts) < 3 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		installed := parts[1] == "1"
		ver := ParseCLIVersion(parts[2])
		out[key] = EngineVersionInfo{Installed: installed, Version: ver}
	}
	return out
}

func (p *VersionProber) probeLocal(ctx context.Context) map[string]EngineVersionInfo {
	out := make(map[string]EngineVersionInfo, 4)
	bins := map[string][]string{
		domain.SystemEngineCodex:       {"codex"},
		domain.SystemEngineAntigravity: {"agy"},
		domain.SystemEngineCodeBuddy:   {"codebuddy"},
		domain.SystemEngineCursor:      {"grok", "cursor-agent", "agent"},
	}
	for key, names := range bins {
		for _, bin := range names {
			path, err := exec.LookPath(bin)
			if err != nil || path == "" {
				continue
			}
			cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			b, _ := exec.CommandContext(cmdCtx, path, "--version").CombinedOutput()
			cancel()
			out[key] = EngineVersionInfo{
				Installed: true,
				Version:   ParseCLIVersion(string(b)),
			}
			break
		}
	}
	return out
}
