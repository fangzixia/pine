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

// CLIConfig 描述外部官方订阅制 Coding CLI（Antigravity / Codex）的运行参数与托管凭据。
type CLIConfig struct {
	// Driver 指定 CLI 驱动类型：antigravity | codex。
	Driver string
	// AuthMode 指定认证方式：
	// - antigravity: oauth_bundle | adc | api_key
	// - codex: oauth | api_key
	AuthMode string
	// CredentialsPayload 为解密后的敏感凭据内容（tar.gz base64、JSON 或 API Key），仅临时注入隔离沙箱后立即销毁。
	CredentialsPayload string
	// Model 可选指定覆盖模型名称，留空使用对应 CLI 订阅默认模型。
	Model string
	// BaseURL 可选自定义端点地址。
	BaseURL string
}

// ValidateAntigravityBundle 校验用户上传的 Antigravity 订阅凭据归档（Base64 编码的 tar.gz 或 JSON）：
// 严格阻断路径穿越、绝对路径、符号链接及 .gemini 之外的任意路径，防止解压污染容器文件系统。
func ValidateAntigravityBundle(raw string) (kind string, normalized string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", errors.New("Antigravity 凭据内容不能为空")
	}
	// 支持直接粘贴 JSON（例如 GCP ADC 或 OAuth 凭据 JSON）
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

	// 兼容带 data URL 前缀或换行的 Base64 字符串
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

// executeCLI 在隔离沙箱内通过官方 Coding CLI（Antigravity `agy` 或 OpenAI `codex`）执行编码任务，
// 凭据仅释放到临时受限目录并随执行结束立即销毁，实时流式回传事件与 Token 用量。
func (d *DualExecutor) executeCLI(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error) {
	driver := strings.ToLower(strings.TrimSpace(req.CLIConfig.Driver))
	if driver == "" {
		driver = strings.ToLower(strings.TrimSpace(req.CLIDriver))
	}
	switch driver {
	case "antigravity", "codex":
	default:
		return nil, apperr.New(
			http.StatusBadRequest,
			"CLI_DRIVER_UNSUPPORTED",
			fmt.Sprintf("不支持的外部 CLI 引擎（%s），当前支持 antigravity 与 codex", driver),
		)
	}

	emit := func(ev Event) {
		if req.OnEvent != nil {
			req.OnEvent(ev)
		}
	}

	start := time.Now()
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// 在 /tmp 下创建独立受限 HOME，绝不把凭据、提示词或会话缓存写入 /workspace 源码仓库。
	cliHome := "/tmp/pine-cli-home-" + randomHex(8)
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cleanCancel()
		_, _ = sbx.Exec(cleanCtx, req.SandboxID, sandbox.ExecCmd{
			Command: "rm -rf -- " + shellQuote(cliHome),
			Timeout: 8 * time.Second,
		}, nil)
	}()

	initRes, err := sbx.Exec(runCtx, req.SandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf("mkdir -p %s %s %s && chmod 700 %s",
			shellQuote(cliHome),
			shellQuote(cliHome+"/.gemini/antigravity-cli"),
			shellQuote(cliHome+"/.codex"),
			shellQuote(cliHome),
		),
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (initRes != nil && initRes.ExitCode != 0) {
		return nil, fmt.Errorf("初始化隔离 CLI 临时目录失败: %v", firstErr(err, initRes))
	}

	// 将目标驱动任务提示词写入临时文件，避免长文本和特殊字符破坏 shell 参数。
	promptText := buildCLITaskPrompt(req)
	promptB64 := base64.StdEncoding.EncodeToString([]byte(promptText))
	promptWriteRes, err := sbx.Exec(runCtx, req.SandboxID, sandbox.ExecCmd{
		Command: fmt.Sprintf(`printf '%%s' "$PINE_PROMPT_B64" | base64 -d > %s && chmod 600 %s`,
			shellQuote(cliHome+"/prompt.md"), shellQuote(cliHome+"/prompt.md")),
		Env:     map[string]string{"PINE_PROMPT_B64": promptB64},
		Timeout: 15 * time.Second,
	}, nil)
	if err != nil || (promptWriteRes != nil && promptWriteRes.ExitCode != 0) {
		return nil, fmt.Errorf("写入 CLI 任务提示词失败: %v", firstErr(err, promptWriteRes))
	}

	switch driver {
	case "antigravity":
		return d.runAntigravityCLI(runCtx, sbx, req, cliHome, start, emit)
	case "codex":
		return d.runCodexCLI(runCtx, sbx, req, cliHome, start, emit)
	default:
		return nil, fmt.Errorf("未实现的 CLI 驱动: %s", driver)
	}
}

func (d *DualExecutor) runAntigravityCLI(
	ctx context.Context,
	sbx sandbox.Provider,
	req ExecuteRequest,
	cliHome string,
	start time.Time,
	emit func(Event),
) (*ExecuteResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(req.CLIConfig.AuthMode))
	if authMode == "" {
		authMode = "oauth_bundle"
	}
	cred := strings.TrimSpace(req.CLIConfig.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 Antigravity 凭据，请先在「平台设置 → AI 引擎」完成 Antigravity 订阅或凭据配置")
	}

	emit(Event{Kind: "info", Text: "正在隔离沙箱中准备 Google Antigravity CLI（agy）运行环境..."})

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
			res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
			res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
		res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
		res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`printf '%%s' "$PINE_SET_B64" | base64 -d > %s`, shellQuote(cliHome+"/.gemini/antigravity-cli/settings.json")),
			Env:     map[string]string{"PINE_SET_B64": settingsB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Antigravity CLI 配置失败: %v", firstErr(err, res))
		}
		execEnv["GEMINI_API_KEY"] = cred
	default:
		return nil, fmt.Errorf("不支持的 Antigravity 认证方式: %s", authMode)
	}

	// 检查并按需安装官方 agy CLI 到按租户隔离的持久缓存目录 /opt/pine-cli/bin，避免后续任务重复下载。
	installCmd := `
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
if ! command -v agy >/dev/null 2>&1; then
  echo "[pine-cli] 正在安装官方 Antigravity CLI (agy)..."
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
	instRes, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
		Command: installCmd,
		Env:     execEnv,
		Timeout: 4 * time.Minute,
	}, func(_, chunk string) {
		for line := range strings.SplitSeq(strings.TrimSpace(chunk), "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "[pine-cli]"); ok {
				emit(Event{Kind: "info", Text: strings.TrimSpace(msg)})
			}
		}
	})
	if err != nil || (instRes != nil && instRes.ExitCode != 0) {
		return nil, fmt.Errorf("隔离沙箱中未找到且自动安装 Antigravity CLI (agy) 失败，请检查沙箱网络连通性: %v", firstErr(err, instRes))
	}

	modelArg := ""
	if m := strings.TrimSpace(req.CLIConfig.Model); m != "" {
		modelArg = " --model " + shellQuote(m)
	}
	runCmd := fmt.Sprintf(`agy -p "$(cat %s)" --output-format stream-json --dangerously-skip-permissions%s`,
		shellQuote(cliHome+"/prompt.md"), modelArg)

	emit(Event{Kind: "info", Text: "已启动 Google Antigravity CLI（agy）执行自主编码与验证..."})

	var (
		mu          sync.Mutex
		lineBuf     strings.Builder
		textBuf     strings.Builder
		lastText    string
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
		evOut, summaryChunk, isTool, inT, cInT, outT := parseAntigravityStreamLine(line)
		mu.Lock()
		if isTool {
			toolCalls++
		}
		if summaryChunk != "" {
			textBuf.WriteString(summaryChunk)
			lastText = textBuf.String()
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

	execRes, execErr := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
		return &ExecuteResult{
			Summary:     strings.TrimSpace(lastText),
			ToolCalls:   toolCalls,
			TokenInput:  tokIn,
			TokenOutput: tokOut,
			StopReason:  reason,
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
		return nil, fmt.Errorf("Antigravity CLI 执行失败: %s", truncateCLIText(errDetail, 400))
	}

	if d.gateway != nil && (tokIn > 0 || tokOut > 0) {
		modelName := strings.TrimSpace(req.CLIConfig.Model)
		if modelName == "" {
			modelName = "antigravity-subscription"
		}
		d.gateway.RecordExternalUsage(ctx, "cli_antigravity", modelName, tokIn, cachedIn, tokOut, time.Since(start).Milliseconds())
	}

	summary := strings.TrimSpace(lastText)
	if summary == "" {
		summary = "Google Antigravity CLI 已完成编码与自检任务。"
	}
	return &ExecuteResult{
		Summary:     summary,
		Turns:       1,
		ToolCalls:   toolCalls,
		TokenInput:  tokIn,
		TokenOutput: tokOut,
		StopReason:  "completed",
	}, nil
}

func (d *DualExecutor) runCodexCLI(
	ctx context.Context,
	sbx sandbox.Provider,
	req ExecuteRequest,
	cliHome string,
	start time.Time,
	emit func(Event),
) (*ExecuteResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(req.CLIConfig.AuthMode))
	if authMode == "" {
		authMode = "oauth"
	}
	cred := strings.TrimSpace(req.CLIConfig.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 Codex 凭据，请先在「平台设置 → 模型渠道」完成 Codex 订阅授权或导入 auth.json")
	}

	emit(Event{Kind: "info", Text: "正在隔离沙箱中准备 OpenAI Codex CLI（codex）运行环境..."})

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
		res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
		return nil, fmt.Errorf("不支持的 Codex CLI 认证方式: %s", authMode)
	}

	installCmd := `
export PATH="/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$PATH"
if ! command -v codex >/dev/null 2>&1; then
  echo "[pine-cli] 正在安装官方 OpenAI Codex CLI (@openai/codex)..."
  mkdir -p /opt/pine-cli/npm /opt/pine-cli/bin
  if ! command -v npm >/dev/null 2>&1; then
    echo "沙箱镜像缺少 Node.js/npm，无法自动安装 @openai/codex（请改用 Codex 订阅模型渠道 + Pine 内置引擎，或在沙箱镜像预装 codex）" >&2
    exit 1
  fi
  npm install -g --prefix /opt/pine-cli/npm @openai/codex
fi
command -v codex >/dev/null 2>&1
`
	instRes, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
		Command: installCmd,
		Env:     execEnv,
		Timeout: 4 * time.Minute,
	}, func(_, chunk string) {
		for line := range strings.SplitSeq(strings.TrimSpace(chunk), "\n") {
			if msg, ok := strings.CutPrefix(strings.TrimSpace(line), "[pine-cli]"); ok {
				emit(Event{Kind: "info", Text: strings.TrimSpace(msg)})
			}
		}
	})
	if err != nil || (instRes != nil && instRes.ExitCode != 0) {
		return nil, fmt.Errorf("隔离沙箱准备 OpenAI Codex CLI 失败: %v", firstErr(err, instRes))
	}

	modelArg := ""
	if m := strings.TrimSpace(req.CLIConfig.Model); m != "" {
		modelArg = " -m " + shellQuote(m)
	}
	runCmd := fmt.Sprintf(`codex exec --json --dangerously-bypass-approvals-and-sandbox --skip-git-repo-check%s - < %s`,
		modelArg, shellQuote(cliHome+"/prompt.md"))

	emit(Event{Kind: "info", Text: "已启动 OpenAI Codex CLI（codex exec）执行自主编码与验证..."})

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
		if len(parsed.Todos) > 0 && req.OnTodosUpdate != nil {
			req.OnTodosUpdate(parsed.Todos)
		}
	}

	execRes, execErr := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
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
		return &ExecuteResult{
			Summary:     strings.TrimSpace(finalMsg),
			Turns:       max(1, turns),
			ToolCalls:   toolCalls,
			TokenInput:  tokIn,
			TokenOutput: tokOut,
			StopReason:  reason,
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
		return nil, fmt.Errorf("Codex CLI 执行失败: %s", truncateCLIText(errDetail, 400))
	}

	if d.gateway != nil && (tokIn > 0 || tokOut > 0) {
		modelName := strings.TrimSpace(req.CLIConfig.Model)
		if modelName == "" {
			modelName = "codex-subscription"
		}
		d.gateway.RecordExternalUsage(ctx, "cli_codex", modelName, tokIn, cachedIn, tokOut, time.Since(start).Milliseconds())
	}

	summary := strings.TrimSpace(finalMsg)
	if summary == "" {
		summary = "OpenAI Codex CLI 已完成编码与自检任务。"
	}
	return &ExecuteResult{
		Summary:     summary,
		Turns:       max(1, turns),
		ToolCalls:   toolCalls,
		TokenInput:  tokIn,
		TokenOutput: tokOut,
		StopReason:  "completed",
	}, nil
}

// buildCLITaskPrompt 构造以客观现实与目标结果为核心的 CLI 任务上下文（不限制具体工具实现路径）。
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
func parseAntigravityStreamLine(line string) (ev *Event, summaryChunk string, isTool bool, tokIn, cachedIn, tokOut int64) {
	if !strings.HasPrefix(line, "{") {
		return &Event{Kind: "ai", Text: truncateCLIText(line, 400)}, line + "\n", false, 0, 0, 0
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return nil, "", false, 0, 0, 0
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
				return &Event{Kind: "ai", Text: delta}, delta, false, 0, 0, 0
			}
			if thought, _ := su["thought_delta"].(string); thought != "" {
				return &Event{Kind: "info", Text: truncateCLIText(thought, 300)}, "", false, 0, 0, 0
			}
			if tc, ok := su["tool_call"].(map[string]any); ok {
				name, _ := tc["name"].(string)
				if name == "" {
					name = "tool"
				}
				return &Event{Kind: "cmd", ToolName: name, Text: fmt.Sprintf("Antigravity 调用工具：%s", name)}, "", true, 0, 0, 0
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
				return &Event{Kind: "ok", Text: "Antigravity 执行完成"}, txt, false, tokIn, cachedIn, tokOut
			}
			return &Event{Kind: "ok", Text: "Antigravity 执行完成"}, "", false, tokIn, cachedIn, tokOut
		}
	case "tool_call", "tool_use":
		name, _ := raw["name"].(string)
		if name == "" {
			name = "tool"
		}
		return &Event{Kind: "cmd", ToolName: name, Text: fmt.Sprintf("Antigravity 调用工具：%s", name)}, "", true, 0, 0, 0
	case "text", "message", "assistant":
		if txt, _ := raw["text"].(string); txt != "" {
			return &Event{Kind: "ai", Text: txt}, txt, false, 0, 0, 0
		}
		if content, _ := raw["content"].(string); content != "" {
			return &Event{Kind: "ai", Text: content}, content, false, 0, 0, 0
		}
	case "error":
		msg, _ := raw["message"].(string)
		if msg == "" {
			msg, _ = raw["error"].(string)
		}
		if msg != "" {
			return &Event{Kind: "err", Text: msg}, "", false, 0, 0, 0
		}
	}
	return nil, "", false, 0, 0, 0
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
