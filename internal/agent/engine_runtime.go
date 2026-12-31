package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"pine/internal/apperr"
	"pine/internal/domain"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// EngineConfig 描述系统级 AI 引擎的统一配置：
// builtin（Pine 内置 Thin Harness）、codex（OpenAI Codex）与 antigravity（Google Antigravity）三者平级，可互相替换。
type EngineConfig struct {
	// Type 为系统 AI 引擎类型：builtin | codex | antigravity。
	Type string
	// AuthMode 为引擎认证方式：
	// - codex: oauth | api_key
	// - antigravity: oauth_bundle | adc | api_key
	AuthMode string
	// CredentialsPayload 为解密后的敏感凭据内容（仅在执行期间临时注入隔离环境并立即销毁）。
	CredentialsPayload string
	// Model 为可选覆盖模型名称，留空使用引擎默认模型。
	Model string
}

// EffectiveType 返回规范化后的系统 AI 引擎类型（默认 builtin）。
func (c EngineConfig) EffectiveType() string {
	if norm := domain.NormalizeSystemEngine(c.Type); norm != "" {
		return norm
	}
	return domain.SystemEngineBuiltin
}

// IsExternal 判断当前系统 AI 引擎是否为独立外部运行时（codex / antigravity）。
func (c EngineConfig) IsExternal() bool {
	t := c.EffectiveType()
	return t == domain.SystemEngineCodex || t == domain.SystemEngineAntigravity
}

// IsReady 判断当前系统 AI 引擎是否已具备可执行凭据（内置引擎看 LLM 渠道，外部引擎看托管凭据）。
func (c EngineConfig) IsReady(llmReq llm.ChatRequest) bool {
	if c.IsExternal() {
		return strings.TrimSpace(c.CredentialsPayload) != ""
	}
	return strings.TrimSpace(llmReq.ProviderType) != "" && !strings.EqualFold(llmReq.ProviderType, "mock")
}

// DisplayLabel 返回面向界面与日志的系统引擎名称。
func (c EngineConfig) DisplayLabel() string {
	switch c.EffectiveType() {
	case domain.SystemEngineCodex:
		return "OpenAI Codex"
	case domain.SystemEngineAntigravity:
		return "Google Antigravity"
	default:
		return "Pine 内置 Harness"
	}
}

// ValidateAntigravityBundle 校验用户上传的 Antigravity 订阅凭据归档（Base64 编码的 tar.gz 或 JSON）：
// 严格阻断路径穿越、绝对路径、符号链接及 .gemini 之外的任意路径，防止解压污染容器文件系统。
func ValidateAntigravityBundle(raw string) (kind string, normalized string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("Antigravity 凭据内容不能为空")
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if jerr := json.Unmarshal([]byte(trimmed), &obj); jerr != nil {
			return "", "", fmt.Errorf("JSON 凭据格式无效: %w", jerr)
		}
		if len(obj) == 0 {
			return "", "", errors.New("JSON 凭据内容为空")
		}
		return "json", trimmed, nil
	}

	cleanB64 := trimmed
	if idx := strings.Index(cleanB64, ","); strings.HasPrefix(cleanB64, "data:") && idx >= 0 {
		cleanB64 = cleanB64[idx+1:]
	}
	cleanB64 = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, cleanB64)

	archiveBytes, derr := base64.StdEncoding.DecodeString(cleanB64)
	if derr != nil {
		return "", "", fmt.Errorf("凭据包不是有效的 Base64 编码或 JSON: %w", derr)
	}
	const maxArchiveBytes = 4 * 1024 * 1024
	if len(archiveBytes) == 0 || len(archiveBytes) > maxArchiveBytes {
		return "", "", fmt.Errorf("凭据包大小不合法（允许 1B ~ 4MB，当前 %dB）", len(archiveBytes))
	}

	gzr, gerr := gzip.NewReader(bytes.NewReader(archiveBytes))
	if gerr != nil {
		return "", "", fmt.Errorf("凭据包不是有效的 tar.gz 归档（请使用页面引导命令生成）: %w", gerr)
	}
	defer func() { _ = gzr.Close() }()

	tr := tar.NewReader(gzr)
	fileCount := 0
	var totalSize int64
	for {
		hdr, terr := tr.Next()
		if errors.Is(terr, io.EOF) {
			break
		}
		if terr != nil {
			return "", "", fmt.Errorf("解析凭据归档失败: %w", terr)
		}
		cleanName := strings.TrimPrefix(path.Clean(strings.ReplaceAll(hdr.Name, "\\", "/")), "./")
		if cleanName == "" || cleanName == "." {
			continue
		}
		if strings.HasPrefix(cleanName, "/") || strings.HasPrefix(cleanName, "..") || strings.Contains(cleanName, "/../") {
			return "", "", fmt.Errorf("凭据归档包含非法路径: %s", hdr.Name)
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return "", "", fmt.Errorf("凭据归档不允许包含链接文件: %s", hdr.Name)
		}
		if cleanName != ".gemini" && !strings.HasPrefix(cleanName, ".gemini/") {
			return "", "", fmt.Errorf("凭据归档仅允许包含 .gemini/ 目录内的文件，发现异常条目: %s", cleanName)
		}
		totalSize += hdr.Size
		if totalSize > 16*1024*1024 {
			return "", "", errors.New("凭据归档解压后超过 16MB 安全上限")
		}
		if hdr.Typeflag == tar.TypeReg {
			fileCount++
		}
	}
	if fileCount == 0 {
		return "", "", errors.New("凭据归档中未找到任何有效文件，请确认本机已完成 agy 登录")
	}
	return "tar_gz_b64", cleanB64, nil
}

type sandboxEngineRunOpts struct {
	Prompt        string
	ReadOnly      bool
	Timeout       time.Duration
	OnEvent       func(Event)
	OnTodosUpdate func([]domain.AgentTodo)
}

type sandboxEngineRunResult struct {
	Output       string
	Turns        int
	ToolCalls    int
	TokenInput   int64
	CachedTokens int64
	TokenOutput  int64
	StopReason   string // completed | canceled | timeout
}

// runSandboxEngine 在隔离沙箱中统一运行外部系统 AI 引擎（OpenAI Codex / Google Antigravity），
// 同时支撑需求分析（只读）、编码开发（读写）与独立验收（只读）三个核心阶段。
func runSandboxEngine(
	ctx context.Context,
	gw *llm.Gateway,
	sbx sandbox.Provider,
	sandboxID string,
	engine EngineConfig,
	opts sandboxEngineRunOpts,
) (*sandboxEngineRunResult, error) {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return nil, errors.New("缺少可用的隔离沙箱实例，无法运行系统 AI 引擎")
	}
	engineType := engine.EffectiveType()
	switch engineType {
	case domain.SystemEngineCodex, domain.SystemEngineAntigravity:
	default:
		return nil, apperr.New(http.StatusBadRequest, "UNSUPPORTED_SYSTEM_ENGINE", "不支持的系统 AI 引擎："+engineType)
	}

	emit := func(ev Event) {
		if opts.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			opts.OnEvent(ev)
		}
	}

	start := time.Now()
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 在 /tmp 下创建独立受限 HOME，绝不把凭据、提示词或会话缓存写入 /workspace 代码仓库。
	cliHome := "/tmp/pine-engine-home-" + randomHex(8)
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cleanCancel()
		_, _ = sbx.Exec(cleanCtx, sandboxID, sandbox.ExecCmd{
			Command: "rm -rf -- " + shellQuote(cliHome),
			Timeout: 8 * time.Second,
		}, nil)
	}()

	initRes, err := sbx.Exec(runCtx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("mkdir -p %s %s %s && chmod 700 %s",
			shellQuote(cliHome),
			shellQuote(cliHome+"/.gemini/antigravity-cli"),
			shellQuote(cliHome+"/.codex"),
			shellQuote(cliHome),
		),
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (initRes != nil && initRes.ExitCode != 0) {
		return nil, fmt.Errorf("初始化引擎隔离临时目录失败: %v", firstErr(err, initRes))
	}

	promptB64 := base64.StdEncoding.EncodeToString([]byte(opts.Prompt))
	promptWriteRes, err := sbx.Exec(runCtx, sandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf(`printf '%%s' "$PINE_PROMPT_B64" | base64 -d > %s && chmod 600 %s`,
			shellQuote(cliHome+"/prompt.md"), shellQuote(cliHome+"/prompt.md")),
		Env:     map[string]string{"PINE_PROMPT_B64": promptB64},
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (promptWriteRes != nil && promptWriteRes.ExitCode != 0) {
		return nil, fmt.Errorf("写入引擎任务上下文失败: %v", firstErr(err, promptWriteRes))
	}

	switch engineType {
	case domain.SystemEngineAntigravity:
		return runAntigravityEngine(runCtx, gw, sbx, sandboxID, engine, cliHome, opts, start, emit)
	case domain.SystemEngineCodex:
		return runCodexEngine(runCtx, gw, sbx, sandboxID, engine, cliHome, opts, start, emit)
	default:
		return nil, fmt.Errorf("未实现的系统引擎: %s", engineType)
	}
}

func runAntigravityEngine(
	ctx context.Context,
	gw *llm.Gateway,
	sbx sandbox.Provider,
	sandboxID string,
	engine EngineConfig,
	cliHome string,
	opts sandboxEngineRunOpts,
	start time.Time,
	emit func(Event),
) (*sandboxEngineRunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(engine.AuthMode))
	if authMode == "" {
		authMode = "oauth_bundle"
	}
	cred := strings.TrimSpace(engine.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 Google Antigravity 凭据，请先在「平台设置 → AI 引擎」完成配置")
	}

	emit(Event{Kind: "info", Text: "正在隔离沙箱中准备 Google Antigravity 系统引擎（agy）..."})

	execEnv := map[string]string{
		"HOME": cliHome,
		"PATH": "/opt/pine-cli/bin:" + cliHome + "/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}

	switch authMode {
	case "oauth_bundle":
		kind, normalized, verr := ValidateAntigravityBundle(cred)
		if verr != nil {
			return nil, fmt.Errorf("Antigravity 订阅凭据包校验失败: %w", verr)
		}
		if kind == "tar_gz_b64" {
			res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
				Command: fmt.Sprintf(`printf '%%s' "$PINE_CRED_B64" | base64 -d | tar -xzf - -C %s && chmod -R go-rwx %s/.gemini`,
					shellQuote(cliHome), shellQuote(cliHome)),
				Env:     map[string]string{"PINE_CRED_B64": normalized},
				Timeout: 20 * time.Second,
			}, nil)
			if err != nil || (res != nil && res.ExitCode != 0) {
				return nil, fmt.Errorf("注入 Antigravity 订阅凭据失败: %v", firstErr(err, res))
			}
		} else {
			credB64 := base64.StdEncoding.EncodeToString([]byte(normalized))
			res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
				Command: fmt.Sprintf(`printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s`,
					shellQuote(cliHome+"/.gemini/oauth_creds.json"), shellQuote(cliHome+"/.gemini/oauth_creds.json")),
				Env:     map[string]string{"PINE_CRED_B64": credB64},
				Timeout: 15 * time.Second,
			}, nil)
			if err != nil || (res != nil && res.ExitCode != 0) {
				return nil, fmt.Errorf("写入 Antigravity OAuth 凭据失败: %v", firstErr(err, res))
			}
		}
	case "adc":
		adcDir := cliHome + "/.config/gcloud"
		adcPath := adcDir + "/application_default_credentials.json"
		credB64 := base64.StdEncoding.EncodeToString([]byte(cred))
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s`,
				shellQuote(adcDir), shellQuote(adcPath), shellQuote(adcPath)),
			Env:     map[string]string{"PINE_CRED_B64": credB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Google Cloud ADC 凭据失败: %v", firstErr(err, res))
		}
		execEnv["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
		execEnv["AGY_ADC_AUTH"] = "true"
	case "api_key":
		settingsBytes, _ := json.Marshal(map[string]any{"modelProvider": "gemini"})
		settingsB64 := base64.StdEncoding.EncodeToString(settingsBytes)
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`printf '%%s' "$PINE_SET_B64" | base64 -d > %s`, shellQuote(cliHome+"/.gemini/antigravity-cli/settings.json")),
			Env:     map[string]string{"PINE_SET_B64": settingsB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Antigravity 引擎配置失败: %v", firstErr(err, res))
		}
		execEnv["GEMINI_API_KEY"] = cred
	default:
		return nil, fmt.Errorf("不支持的 Antigravity 认证方式: %s", authMode)
	}

	installCmd := `
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
if ! command -v agy >/dev/null 2>&1; then
  echo "[pine-engine] 正在安装官方 Antigravity 运行时 (agy)..."
  mkdir -p /opt/pine-cli/bin "$HOME/.local/bin"
  curl -fsSL https://antigravity.google/cli/install.sh | bash
  if [ -x "$HOME/.local/bin/agy" ]; then
    cp -f "$HOME/.local/bin/agy" /opt/pine-cli/bin/agy && chmod +x /opt/pine-cli/bin/agy
  elif command -v agy >/dev/null 2>&1; then
    cp -f "$(command -v agy)" /opt/pine-cli/bin/agy && chmod +x /opt/pine-cli/bin/agy
  fi
fi
command -v agy >/dev/null 2>&1
`
	instRes, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: installCmd,
		Env:     execEnv,
		Timeout: 4 * time.Minute,
	}, func(_, chunk string) {
		for line := range strings.SplitSeq(strings.TrimSpace(chunk), "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "[pine-engine]"); ok {
				emit(Event{Kind: "info", Text: strings.TrimSpace(msg)})
			}
		}
	})
	if err != nil || (instRes != nil && instRes.ExitCode != 0) {
		return nil, fmt.Errorf("隔离沙箱准备 Antigravity 运行时（agy）失败，请检查沙箱网络连通性: %v", firstErr(err, instRes))
	}

	modelArg := ""
	if m := strings.TrimSpace(engine.Model); m != "" {
		modelArg = " --model " + shellQuote(m)
	}
	runCmd := fmt.Sprintf(`agy -p "$(cat %s)" --output-format stream-json --dangerously-skip-permissions%s`,
		shellQuote(cliHome+"/prompt.md"), modelArg)

	emit(Event{Kind: "info", Text: "已启动 Google Antigravity 引擎执行任务..."})

	var (
		mu          sync.Mutex
		lineBuf     strings.Builder
		textBuf     strings.Builder
		resultText  string
		toolCalls   int
		tokIn       int64
		cachedIn    int64
		tokOut      int64
		stderrLines []string
	)

	handleLine := func(rawLine string) {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			return
		}
		evOut, summaryChunk, fullResult, isTool, inT, cInT, outT := parseAntigravityStreamLine(line)
		mu.Lock()
		if isTool {
			toolCalls++
		}
		if summaryChunk != "" {
			textBuf.WriteString(summaryChunk)
		}
		if fullResult != "" {
			resultText = fullResult
		}
		if inT > 0 {
			tokIn = inT
		}
		if cInT > 0 {
			cachedIn = cInT
		}
		if outT > 0 {
			tokOut = outT
		}
		mu.Unlock()
		if evOut != nil {
			emit(*evOut)
		}
	}

	execRes, execErr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: runCmd,
		WorkDir: "/workspace",
		Env:     execEnv,
	}, func(stream, chunk string) {
		if stream == "stderr" {
			mu.Lock()
			for l := range strings.SplitSeq(chunk, "\n") {
				if t := strings.TrimSpace(l); t != "" {
					stderrLines = append(stderrLines, t)
					if len(stderrLines) > 30 {
						stderrLines = stderrLines[len(stderrLines)-30:]
					}
				}
			}
			mu.Unlock()
			return
		}
		mu.Lock()
		lineBuf.WriteString(chunk)
		data := lineBuf.String()
		parts := strings.Split(data, "\n")
		lineBuf.Reset()
		if len(parts) > 0 {
			lineBuf.WriteString(parts[len(parts)-1])
		}
		mu.Unlock()
		for _, p := range parts[:max(0, len(parts)-1)] {
			handleLine(p)
		}
	})

	mu.Lock()
	rem := lineBuf.String()
	lineBuf.Reset()
	mu.Unlock()
	if strings.TrimSpace(rem) != "" {
		handleLine(rem)
	}

	finalOut := strings.TrimSpace(resultText)
	if finalOut == "" {
		finalOut = strings.TrimSpace(textBuf.String())
	}

	if ctx.Err() != nil {
		reason := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
		}
		return &sandboxEngineRunResult{
			Output:       finalOut,
			Turns:        1,
			ToolCalls:    toolCalls,
			TokenInput:   tokIn,
			CachedTokens: cachedIn,
			TokenOutput:  tokOut,
			StopReason:   reason,
		}, nil
	}
	if execErr != nil || (execRes != nil && execRes.ExitCode != 0) {
		errDetail := strings.Join(stderrLines, " | ")
		if errDetail == "" && execRes != nil {
			errDetail = strings.TrimSpace(execRes.Stderr)
		}
		if errDetail == "" && execErr != nil {
			errDetail = execErr.Error()
		}
		return nil, fmt.Errorf("Google Antigravity 引擎执行失败: %s", truncateCLIText(errDetail, 400))
	}

	if gw != nil && (tokIn > 0 || tokOut > 0) {
		modelName := strings.TrimSpace(engine.Model)
		if modelName == "" {
			modelName = "antigravity"
		}
		gw.RecordExternalUsage(ctx, domain.SystemEngineAntigravity, modelName, tokIn, cachedIn, tokOut, time.Since(start).Milliseconds())
	}

	return &sandboxEngineRunResult{
		Output:       finalOut,
		Turns:        1,
		ToolCalls:    toolCalls,
		TokenInput:   tokIn,
		CachedTokens: cachedIn,
		TokenOutput:  tokOut,
		StopReason:   "completed",
	}, nil
}

func runCodexEngine(
	ctx context.Context,
	gw *llm.Gateway,
	sbx sandbox.Provider,
	sandboxID string,
	engine EngineConfig,
	cliHome string,
	opts sandboxEngineRunOpts,
	start time.Time,
	emit func(Event),
) (*sandboxEngineRunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(engine.AuthMode))
	if authMode == "" {
		authMode = "oauth"
	}
	cred := strings.TrimSpace(engine.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 OpenAI Codex 凭据，请先在「平台设置 → AI 引擎」完成设备码授权、导入 auth.json 或填写 API Key")
	}

	emit(Event{Kind: "info", Text: "正在隔离沙箱中准备 OpenAI Codex 系统引擎（codex）..."})

	execEnv := map[string]string{
		"HOME":       cliHome,
		"CODEX_HOME": cliHome + "/.codex",
		"PATH":       "/opt/pine-cli/bin:/opt/pine-cli/npm/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}

	switch authMode {
	case "oauth":
		parsed, perr := llm.ParseCodexCredential(cred)
		if perr != nil {
			return nil, fmt.Errorf("解析 Codex 订阅凭据失败: %w", perr)
		}
		authJSON, merr := parsed.ToCodexAuthJSON()
		if merr != nil {
			return nil, fmt.Errorf("生成 Codex auth.json 失败: %w", merr)
		}
		authB64 := base64.StdEncoding.EncodeToString(authJSON)
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s`,
				shellQuote(cliHome+"/.codex/auth.json"), shellQuote(cliHome+"/.codex/auth.json")),
			Env:     map[string]string{"PINE_CRED_B64": authB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Codex auth.json 失败: %v", firstErr(err, res))
		}
	case "api_key":
		execEnv["OPENAI_API_KEY"] = cred
	default:
		return nil, fmt.Errorf("不支持的 Codex 认证方式: %s", authMode)
	}

	installCmd := `
export PATH="/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$PATH"
if ! command -v codex >/dev/null 2>&1; then
  echo "[pine-engine] 正在安装官方 OpenAI Codex 运行时 (@openai/codex)..."
  mkdir -p /opt/pine-cli/npm /opt/pine-cli/bin
  if ! command -v npm >/dev/null 2>&1; then
    echo "当前沙箱镜像缺少 Node.js/npm，无法自动安装 @openai/codex（请使用包含 Node.js 的运行镜像或预装 codex）" >&2
    exit 1
  fi
  npm install -g --prefix /opt/pine-cli/npm @openai/codex
fi
command -v codex >/dev/null 2>&1
`
	instRes, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: installCmd,
		Env:     execEnv,
		Timeout: 4 * time.Minute,
	}, func(_, chunk string) {
		for line := range strings.SplitSeq(strings.TrimSpace(chunk), "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "[pine-engine]"); ok {
				emit(Event{Kind: "info", Text: strings.TrimSpace(msg)})
			}
		}
	})
	if err != nil || (instRes != nil && instRes.ExitCode != 0) {
		return nil, fmt.Errorf("隔离沙箱准备 OpenAI Codex 运行时失败: %v", firstErr(err, instRes))
	}

	modelArg := ""
	if m := strings.TrimSpace(engine.Model); m != "" {
		modelArg = " -m " + shellQuote(m)
	}
	sandboxFlag := "--dangerously-bypass-approvals-and-sandbox"
	if opts.ReadOnly {
		sandboxFlag = "--sandbox read-only"
	}
	runCmd := fmt.Sprintf(`codex exec --json %s --skip-git-repo-check%s - < %s`,
		sandboxFlag, modelArg, shellQuote(cliHome+"/prompt.md"))

	emit(Event{Kind: "info", Text: "已启动 OpenAI Codex 引擎执行任务..."})

	var (
		mu          sync.Mutex
		lineBuf     strings.Builder
		finalMsg    string
		turns       int
		toolCalls   int
		tokIn       int64
		cachedIn    int64
		tokOut      int64
		fatalErr    string
		stderrLines []string
	)

	handleLine := func(rawLine string) {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			return
		}
		parsed := parseCodexCLIStreamLine(line)
		mu.Lock()
		if parsed.TurnDone {
			turns++
		}
		if parsed.IsTool {
			toolCalls++
		}
		if parsed.AgentMessage != "" {
			finalMsg = parsed.AgentMessage
		}
		if parsed.InputTokens > 0 {
			tokIn += parsed.InputTokens
		}
		if parsed.CachedTokens > 0 {
			cachedIn += parsed.CachedTokens
		}
		if parsed.OutputTokens > 0 {
			tokOut += parsed.OutputTokens
		}
		if parsed.FatalError != "" {
			fatalErr = parsed.FatalError
		}
		mu.Unlock()

		if parsed.Event != nil {
			emit(*parsed.Event)
		}
		if len(parsed.Todos) > 0 && opts.OnTodosUpdate != nil {
			opts.OnTodosUpdate(parsed.Todos)
		}
	}

	execRes, execErr := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: runCmd,
		WorkDir: "/workspace",
		Env:     execEnv,
	}, func(stream, chunk string) {
		if stream == "stderr" {
			mu.Lock()
			for l := range strings.SplitSeq(chunk, "\n") {
				if t := strings.TrimSpace(l); t != "" {
					stderrLines = append(stderrLines, t)
					if len(stderrLines) > 30 {
						stderrLines = stderrLines[len(stderrLines)-30:]
					}
				}
			}
			mu.Unlock()
			return
		}
		mu.Lock()
		lineBuf.WriteString(chunk)
		data := lineBuf.String()
		parts := strings.Split(data, "\n")
		lineBuf.Reset()
		if len(parts) > 0 {
			lineBuf.WriteString(parts[len(parts)-1])
		}
		mu.Unlock()
		for _, p := range parts[:max(0, len(parts)-1)] {
			handleLine(p)
		}
	})

	mu.Lock()
	rem := lineBuf.String()
	lineBuf.Reset()
	mu.Unlock()
	if strings.TrimSpace(rem) != "" {
		handleLine(rem)
	}

	if ctx.Err() != nil {
		reason := "canceled"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			reason = "timeout"
		}
		return &sandboxEngineRunResult{
			Output:       strings.TrimSpace(finalMsg),
			Turns:        max(1, turns),
			ToolCalls:    toolCalls,
			TokenInput:   tokIn,
			CachedTokens: cachedIn,
			TokenOutput:  tokOut,
			StopReason:   reason,
		}, nil
	}
	if execErr != nil || (execRes != nil && execRes.ExitCode != 0) || fatalErr != "" {
		errDetail := fatalErr
		if errDetail == "" {
			errDetail = strings.Join(stderrLines, " | ")
		}
		if errDetail == "" && execRes != nil {
			errDetail = strings.TrimSpace(execRes.Stderr)
		}
		if errDetail == "" && execErr != nil {
			errDetail = execErr.Error()
		}
		return nil, fmt.Errorf("OpenAI Codex 引擎执行失败: %s", truncateCLIText(errDetail, 400))
	}

	if gw != nil && (tokIn > 0 || tokOut > 0) {
		modelName := strings.TrimSpace(engine.Model)
		if modelName == "" {
			modelName = "codex"
		}
		gw.RecordExternalUsage(ctx, domain.SystemEngineCodex, modelName, tokIn, cachedIn, tokOut, time.Since(start).Milliseconds())
	}

	return &sandboxEngineRunResult{
		Output:       strings.TrimSpace(finalMsg),
		Turns:        max(1, turns),
		ToolCalls:    toolCalls,
		TokenInput:   tokIn,
		CachedTokens: cachedIn,
		TokenOutput:  tokOut,
		StopReason:   "completed",
	}, nil
}

// executeWithEngine 调度外部系统 AI 引擎（Codex / Antigravity）完成沙箱编码与自检任务。
func (d *DualExecutor) executeWithEngine(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error) {
	runRes, err := runSandboxEngine(ctx, d.gateway, sbx, req.SandboxID, req.Engine, sandboxEngineRunOpts{
		Prompt:        buildCLITaskPrompt(req),
		ReadOnly:      false,
		Timeout:       req.Timeout,
		OnEvent:       req.OnEvent,
		OnTodosUpdate: req.OnTodosUpdate,
	})
	if err != nil {
		return nil, err
	}
	summary := strings.TrimSpace(runRes.Output)
	if summary == "" {
		summary = req.Engine.DisplayLabel() + " 已完成编码与自检任务。"
	}
	return &ExecuteResult{
		Summary:     summary,
		Turns:       max(1, runRes.Turns),
		ToolCalls:   runRes.ToolCalls,
		TokenInput:  runRes.TokenInput,
		TokenOutput: runRes.TokenOutput,
		StopReason:  runRes.StopReason,
	}, nil
}

// extractStructuredJSON 从引擎自由回复文本中提取并反序列化最后一个合法 JSON 对象（兼容 ```json 代码块与前后解释文本）。
func extractStructuredJSON(raw string, dst any) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("引擎返回内容为空")
	}
	if json.Unmarshal([]byte(trimmed), dst) == nil {
		return nil
	}
	// 优先检查 Markdown 代码块（从最后一个开始，避免前面举例块干扰）
	if idx := strings.LastIndex(trimmed, "```"); idx > 0 {
		rest := trimmed[:idx]
		if open := strings.LastIndex(rest, "```"); open >= 0 {
			block := strings.TrimSpace(rest[open+3:])
			if nl := strings.IndexByte(block, '\n'); nl >= 0 && !strings.HasPrefix(block, "{") {
				block = strings.TrimSpace(block[nl+1:])
			}
			if json.Unmarshal([]byte(block), dst) == nil {
				return nil
			}
		}
	}
	// 扫描所有外层大括号平衡片段，优先反序列化末尾结构化结果
	var candidates []string
	depth := 0
	start := -1
	inStr := false
	escaped := false
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					candidates = append(candidates, trimmed[start:i+1])
					start = -1
				}
			}
		}
	}
	for i := len(candidates) - 1; i >= 0; i-- {
		if json.Unmarshal([]byte(candidates[i]), dst) == nil {
			return nil
		}
	}
	return fmt.Errorf("未在引擎输出中解析到合法 JSON 结构（原文片段：%s）", truncateCLIText(trimmed, 240))
}

// buildCLITaskPrompt 构造以客观现实与目标结果为核心的编码任务上下文。
func buildCLITaskPrompt(req ExecuteRequest) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# 任务目标：%s\n\n", strings.TrimSpace(req.Title))
	if pt := strings.TrimSpace(req.ProjectType); pt != "" {
		fmt.Fprintf(&sb, "- 项目类型：%s\n", pt)
	}
	if len(req.TechStack) > 0 {
		fmt.Fprintf(&sb, "- 已知技术栈：%s\n", strings.Join(req.TechStack, ", "))
	}
	if len(req.Repositories) > 0 {
		var repos []string
		for _, r := range req.Repositories {
			repos = append(repos, r.MountPath)
		}
		fmt.Fprintf(&sb, "- 工作区仓库目录：%s（位于当前工作目录 /workspace 下）\n", strings.Join(repos, ", "))
	}
	if strings.TrimSpace(req.InstallCmd) != "" {
		fmt.Fprintf(&sb, "- 依赖安装命令参考：`%s`\n", strings.TrimSpace(req.InstallCmd))
	}
	if strings.TrimSpace(req.BuildCmd) != "" {
		fmt.Fprintf(&sb, "- 构建命令参考：`%s`\n", strings.TrimSpace(req.BuildCmd))
	}
	if strings.TrimSpace(req.TestCmd) != "" {
		fmt.Fprintf(&sb, "- 测试命令参考：`%s`\n", strings.TrimSpace(req.TestCmd))
	}
	sb.WriteString("\n")

	if body := strings.TrimSpace(req.ClarifiedPRD); body != "" {
		sb.WriteString("## 需求说明\n\n" + body + "\n\n")
	} else if desc := strings.TrimSpace(req.Description); desc != "" {
		sb.WriteString("## 需求说明\n\n" + desc + "\n\n")
	}
	if ac := strings.TrimSpace(req.AcceptanceCriteria); ac != "" {
		sb.WriteString("## 验收标准\n\n" + ac + "\n\n")
	}
	if instr := strings.TrimSpace(req.Instruction); instr != "" {
		sb.WriteString("## 本轮补充指令\n\n" + instr + "\n\n")
	}
	if handoff := strings.TrimSpace(req.CodebaseHandoff); handoff != "" {
		sb.WriteString("## 代码库分析摘要\n\n" + handoff + "\n\n")
	}
	if guide := strings.TrimSpace(req.CodingGuidelines); guide != "" {
		sb.WriteString("## 项目规范与约束\n\n" + guide + "\n\n")
	}
	if att := strings.TrimSpace(req.AttachmentsSummary); att != "" {
		sb.WriteString("## 参考附件摘要\n\n" + att + "\n\n")
	}
	sb.WriteString("请在当前工作区完成全部代码实现与必要验证，确保构建与测试通过，不要将任何临时调试文件或密钥留存在代码仓库中，最后用简洁中文汇报完成情况与验证结果。\n")
	return sb.String()
}

// parseAntigravityStreamLine 解析 `agy -p --output-format stream-json` 输出的单行 NDJSON 事件。
func parseAntigravityStreamLine(line string) (ev *Event, summaryChunk, fullResult string, isTool bool, tokIn, cachedIn, tokOut int64) {
	if !strings.HasPrefix(line, "{") {
		return &Event{Kind: "ai", Text: truncateCLIText(line, 400)}, line + "\n", "", false, 0, 0, 0
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, "", "", false, 0, 0, 0
	}

	evName, _ := raw["event"].(string)
	typeName, _ := raw["type"].(string)
	tag := evName
	if tag == "" {
		tag = typeName
	}

	switch tag {
	case "step_update":
		if su, ok := raw["step_update"].(map[string]any); ok {
			if delta, _ := su["text_delta"].(string); delta != "" {
				return &Event{Kind: "ai", Text: delta}, delta, "", false, 0, 0, 0
			}
			if thought, _ := su["thought_delta"].(string); thought != "" {
				return &Event{Kind: "info", Text: truncateCLIText(thought, 300)}, "", "", false, 0, 0, 0
			}
			if tc, ok := su["tool_call"].(map[string]any); ok {
				name, _ := tc["name"].(string)
				if name == "" {
					name = "tool"
				}
				return &Event{Kind: "cmd", ToolName: name, Text: fmt.Sprintf("Antigravity 调用工具：%s", name)}, "", "", true, 0, 0, 0
			}
		}
	case "result":
		if resObj, ok := raw["result"].(map[string]any); ok {
			if usage, ok := resObj["usage"].(map[string]any); ok {
				tokIn = anyToInt64(usage["input_tokens"])
				if tokIn == 0 {
					tokIn = anyToInt64(usage["prompt_tokens"])
				}
				cachedIn = anyToInt64(usage["cached_input_tokens"])
				tokOut = anyToInt64(usage["output_tokens"])
				if tokOut == 0 {
					tokOut = anyToInt64(usage["completion_tokens"])
				}
			}
			if txt, _ := resObj["text"].(string); strings.TrimSpace(txt) != "" {
				return &Event{Kind: "ok", Text: "Antigravity 执行完成"}, "", txt, false, tokIn, cachedIn, tokOut
			}
			return &Event{Kind: "ok", Text: "Antigravity 执行完成"}, "", "", false, tokIn, cachedIn, tokOut
		}
	case "tool_call", "tool_use":
		name, _ := raw["name"].(string)
		if name == "" {
			name = "tool"
		}
		return &Event{Kind: "cmd", ToolName: name, Text: fmt.Sprintf("Antigravity 调用工具：%s", name)}, "", "", true, 0, 0, 0
	case "text", "message", "assistant":
		if txt, _ := raw["text"].(string); txt != "" {
			return &Event{Kind: "ai", Text: txt}, txt, "", false, 0, 0, 0
		}
		if content, _ := raw["content"].(string); content != "" {
			return &Event{Kind: "ai", Text: content}, content, "", false, 0, 0, 0
		}
	case "error":
		msg, _ := raw["message"].(string)
		if msg == "" {
			msg, _ = raw["error"].(string)
		}
		if msg != "" {
			return &Event{Kind: "err", Text: msg}, "", "", false, 0, 0, 0
		}
	}
	return nil, "", "", false, 0, 0, 0
}

type codexParsedLine struct {
	Event        *Event
	AgentMessage string
	Todos        []domain.AgentTodo
	IsTool       bool
	TurnDone     bool
	InputTokens  int64
	CachedTokens int64
	OutputTokens int64
	FatalError   string
}

// parseCodexCLIStreamLine 解析 `codex exec --json` 输出的单行 JSONL 事件。
func parseCodexCLIStreamLine(line string) codexParsedLine {
	if !strings.HasPrefix(line, "{") {
		return codexParsedLine{}
	}
	var env struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		Error   *struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage *struct {
			InputTokens       int64 `json:"input_tokens"`
			CachedInputTokens int64 `json:"cached_input_tokens"`
			OutputTokens      int64 `json:"output_tokens"`
		} `json:"usage"`
		Item *struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Text    string `json:"text"`
			Command string `json:"command"`
			Status  string `json:"status"`
			Tool    string `json:"tool"`
			Changes []struct {
				Path string `json:"path"`
				Kind string `json:"kind"`
			} `json:"changes"`
			Items []struct {
				Text      string `json:"text"`
				Completed bool   `json:"completed"`
			} `json:"items"`
		} `json:"item"`
	}
	if err := json.Unmarshal([]byte(line), &env); err != nil {
		return codexParsedLine{}
	}

	switch env.Type {
	case "turn.completed":
		res := codexParsedLine{TurnDone: true}
		if env.Usage != nil {
			res.InputTokens = env.Usage.InputTokens
			res.CachedTokens = env.Usage.CachedInputTokens
			res.OutputTokens = env.Usage.OutputTokens
		}
		return res
	case "turn.failed":
		msg := env.Message
		if msg == "" && env.Error != nil {
			msg = env.Error.Message
		}
		if msg == "" {
			msg = "Codex 执行轮次失败"
		}
		return codexParsedLine{
			Event:      &Event{Kind: "err", Text: msg},
			FatalError: msg,
		}
	case "error":
		msg := env.Message
		if msg == "" && env.Error != nil {
			msg = env.Error.Message
		}
		if msg != "" {
			return codexParsedLine{Event: &Event{Kind: "err", Text: msg}}
		}
	case "item.started", "item.updated", "item.completed":
		if env.Item == nil {
			return codexParsedLine{}
		}
		switch env.Item.Type {
		case "agent_message":
			if env.Type == "item.completed" && strings.TrimSpace(env.Item.Text) != "" {
				return codexParsedLine{
					Event:        &Event{Kind: "ai", Text: env.Item.Text},
					AgentMessage: env.Item.Text,
				}
			}
		case "reasoning":
			if env.Type == "item.completed" && strings.TrimSpace(env.Item.Text) != "" {
				return codexParsedLine{
					Event: &Event{Kind: "info", Text: truncateCLIText(env.Item.Text, 300)},
				}
			}
		case "command_execution":
			if env.Type == "item.started" {
				return codexParsedLine{
					Event:  &Event{Kind: "cmd", ToolName: "shell", Text: "执行命令: " + truncateCLIText(env.Item.Command, 220)},
					IsTool: true,
				}
			}
		case "file_change":
			if env.Type == "item.completed" {
				var paths []string
				for _, ch := range env.Item.Changes {
					if ch.Path != "" {
						paths = append(paths, ch.Path)
					}
				}
				label := "更新代码文件"
				if len(paths) > 0 {
					label = "变更文件: " + strings.Join(paths, ", ")
				}
				return codexParsedLine{
					Event:  &Event{Kind: "edit", ToolName: "file_change", Text: truncateCLIText(label, 240)},
					IsTool: true,
				}
			}
		case "mcp_tool_call":
			if env.Type == "item.started" {
				name := env.Item.Tool
				if name == "" {
					name = "mcp"
				}
				return codexParsedLine{
					Event:  &Event{Kind: "cmd", ToolName: name, Text: "调用 MCP 工具: " + name},
					IsTool: true,
				}
			}
		case "todo_list":
			if len(env.Item.Items) > 0 {
				todos := make([]domain.AgentTodo, 0, len(env.Item.Items))
				for idx, it := range env.Item.Items {
					st := "pending"
					if it.Completed {
						st = "done"
					}
					todos = append(todos, domain.AgentTodo{
						ID:     fmt.Sprintf("codex-todo-%d", idx+1),
						Title:  it.Text,
						Status: st,
					})
				}
				return codexParsedLine{
					Event: &Event{Kind: "todo", Text: fmt.Sprintf("Codex 更新任务清单（%d 项）", len(todos))},
					Todos: todos,
				}
			}
		}
	}
	return codexParsedLine{}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func anyToInt64(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	default:
		return 0
	}
}

func firstErr(err error, res *sandbox.ExecResult) error {
	if err != nil {
		return err
	}
	if res != nil {
		if msg := strings.TrimSpace(res.Stderr); msg != "" {
			return errors.New(msg)
		}
		if msg := strings.TrimSpace(res.Stdout); msg != "" {
			return errors.New(msg)
		}
		return fmt.Errorf("退出码 %d", res.ExitCode)
	}
	return errors.New("未知错误")
}

func truncateCLIText(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
