// Package antigravity 实现 Google Antigravity CLI（agy）的系统 AI 引擎驱动、凭据校验、无头 OAuth 授权与 NDJSON 解析。
package antigravity

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/sandbox"
)

// Driver 为 Google Antigravity 系统引擎驱动（无状态，可安全复用）。
type Driver struct{}

// New 创建 Google Antigravity 系统引擎驱动实例。
func New() *Driver { return &Driver{} }

// Name 返回规范引擎标识。
func (*Driver) Name() string { return domain.SystemEngineAntigravity }

// DisplayName 返回面向界面与日志的引擎名称。
func (*Driver) DisplayName() string { return "Google Antigravity" }

// ADCMeta 描述从 Google Cloud ADC JSON 提取的非敏感元数据，用于状态展示与运行时路由。
type ADCMeta struct {
	Type        string // service_account | authorized_user | external_account | impersonated_service_account
	ProjectID   string // 最终生效的 GCP Project ID（显式覆盖 > quota_project_id > project_id）
	ClientEmail string // 服务账号邮箱（仅 service_account 非空，脱敏展示用）
}

// NormalizeGCPLocation 规范化 Google Cloud 多区域端点，支持 global / us / eu，缺省返回 global。
func NormalizeGCPLocation(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "us", "united states":
		return "us"
	case "eu", "europe":
		return "eu"
	case "", "global":
		return "global"
	default:
		return ""
	}
}

// ValidateBundle 校验用户上传的 Antigravity 订阅凭据归档（Base64 编码的 tar.gz 或 JSON）：
// 严格阻断路径穿越、绝对路径、符号链接及 .gemini 之外的任意路径，防止解压污染容器文件系统。
func ValidateBundle(raw string) (kind string, normalized string, err error) {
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

// ValidateADC 严格校验 Google Cloud ADC JSON（支持 service_account、authorized_user、external_account 与模拟服务账号），
// 并提取非敏感项目/账号元数据；若显式传入 projectOverride，则覆盖作为最终计费与配额项目 ID。
func ValidateADC(raw, projectOverride string) (ADCMeta, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ADCMeta{}, "", errors.New("Google Cloud ADC 凭据内容不能为空")
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return ADCMeta{}, "", fmt.Errorf("Google Cloud ADC 必须为有效 JSON: %w", err)
	}
	credType, _ := obj["type"].(string)
	credType = strings.TrimSpace(credType)
	if credType == "" {
		return ADCMeta{}, "", errors.New("ADC JSON 缺少 type 字段，请确认上传的是服务账号 JSON 或 application_default_credentials.json")
	}

	strField := func(k string) string {
		s, _ := obj[k].(string)
		return strings.TrimSpace(s)
	}

	switch credType {
	case "service_account":
		if strField("client_email") == "" || strField("private_key") == "" {
			return ADCMeta{}, "", errors.New("GCP Service Account JSON 缺少 client_email 或 private_key 字段")
		}
	case "authorized_user":
		if strField("client_id") == "" || strField("refresh_token") == "" {
			return ADCMeta{}, "", errors.New("authorized_user ADC JSON 缺少 client_id 或 refresh_token 字段")
		}
	case "external_account", "impersonated_service_account":
	default:
		return ADCMeta{}, "", fmt.Errorf("不支持的 Google Cloud ADC 凭据类型: %s", credType)
	}

	projectID := strings.TrimSpace(projectOverride)
	if projectID == "" {
		projectID = strField("quota_project_id")
	}
	if projectID == "" {
		projectID = strField("project_id")
	}

	return ADCMeta{
		Type:        credType,
		ProjectID:   projectID,
		ClientEmail: strField("client_email"),
	}, trimmed, nil
}

// Run 在隔离沙箱中准备 Google Antigravity 运行时并执行任务。
func (d *Driver) Run(ctx context.Context, env *engine.ExecEnv, cfg engine.Config, opts engine.RunOpts) (*engine.RunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if authMode == "" {
		authMode = "oauth_bundle"
	}
	cred := strings.TrimSpace(cfg.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 Google Antigravity 凭据，请先在「平台设置 → AI 引擎」完成配置")
	}
	if err := env.PrepareTempPrompt(ctx, opts.Prompt); err != nil {
		return nil, err
	}

	agyHome, isProjVol := env.ProbeProjectHome(ctx, sandbox.ProjectAntigravityHomeDir, ".gemini/antigravity-cli")
	if isProjVol {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备项目专属 Google Antigravity 实例（agy）..."})
	} else {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备 Google Antigravity 系统引擎（agy）..."})
	}

	execEnv := map[string]string{
		"HOME": agyHome,
		"PATH": "/opt/pine-cli/bin:" + agyHome + "/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}

	lockFile := agyHome + "/.pine-agy-init.lock"

	// 从 api_key 切换回 oauth_bundle 或 adc 时，清理项目卷 settings.json 中可能残留的 modelProvider="gemini"。
	clearGeminiModelProvider := func() {
		settingsPath := engine.ShellQuote(agyHome + "/.gemini/antigravity-cli/settings.json")
		settingsTmp := engine.ShellQuote(agyHome + "/.gemini/antigravity-cli/settings.json.tmp.$$")
		body := fmt.Sprintf(`if [ -s %s ] && command -v jq >/dev/null 2>&1; then jq 'del(.modelProvider)' %s > %s && mv -f %s %s; fi`,
			settingsPath, settingsPath, settingsTmp, settingsTmp, settingsPath)
		_, _ = env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Timeout: 10 * time.Second,
		}, nil)
	}

	switch authMode {
	case "oauth_bundle":
		clearGeminiModelProvider()
		kind, normalized, verr := ValidateBundle(cred)
		if verr != nil {
			return nil, fmt.Errorf("Antigravity 订阅凭据包校验失败: %w", verr)
		}
		if kind == "tar_gz_b64" {
			body := fmt.Sprintf(`printf '%%s' "$PINE_CRED_B64" | base64 -d | tar -xzf - -C %s && chmod -R go-rwx %s/.gemini`,
				engine.ShellQuote(agyHome), engine.ShellQuote(agyHome))
			res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
				Command: engine.WrapFileLock(lockFile, body),
				Env:     map[string]string{"PINE_CRED_B64": normalized},
				Timeout: 20 * time.Second,
			}, nil)
			if err != nil || (res != nil && res.ExitCode != 0) {
				return nil, fmt.Errorf("注入 Antigravity 订阅凭据失败: %v", engine.FirstErr(err, res))
			}
		} else {
			credB64 := base64.StdEncoding.EncodeToString([]byte(normalized))
			dst := engine.ShellQuote(agyHome + "/.gemini/oauth_creds.json")
			tmp := engine.ShellQuote(agyHome + "/.gemini/oauth_creds.json.tmp.$$")
			body := fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s && mv -f %s %s`,
				engine.ShellQuote(agyHome+"/.gemini"), tmp, tmp, tmp, dst)
			res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
				Command: engine.WrapFileLock(lockFile, body),
				Env:     map[string]string{"PINE_CRED_B64": credB64},
				Timeout: 15 * time.Second,
			}, nil)
			if err != nil || (res != nil && res.ExitCode != 0) {
				return nil, fmt.Errorf("写入 Antigravity OAuth 凭据失败: %v", engine.FirstErr(err, res))
			}
		}
	case "adc":
		clearGeminiModelProvider()
		adcMeta, normalizedADC, verr := ValidateADC(cred, cfg.GCPProject)
		if verr != nil {
			return nil, fmt.Errorf("Google Cloud ADC 凭据校验失败: %w", verr)
		}
		location := NormalizeGCPLocation(cfg.GCPLocation)
		if location == "" {
			location = "global"
		}
		adcDir := env.RunTmpDir + "/.config/gcloud"
		adcPath := adcDir + "/application_default_credentials.json"
		credB64 := base64.StdEncoding.EncodeToString([]byte(normalizedADC))
		res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s`,
				engine.ShellQuote(adcDir), engine.ShellQuote(adcPath), engine.ShellQuote(adcPath)),
			Env:     map[string]string{"PINE_CRED_B64": credB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Google Cloud ADC 凭据失败: %v", engine.FirstErr(err, res))
		}
		execEnv["GOOGLE_APPLICATION_CREDENTIALS"] = adcPath
		execEnv["AGY_ADC_AUTH"] = "true"
		execEnv["GOOGLE_CLOUD_LOCATION"] = location
		if adcMeta.ProjectID != "" {
			execEnv["GOOGLE_CLOUD_QUOTA_PROJECT"] = adcMeta.ProjectID
			execEnv["GOOGLE_CLOUD_PROJECT"] = adcMeta.ProjectID
		}
	case "api_key":
		settingsPath := engine.ShellQuote(agyHome + "/.gemini/antigravity-cli/settings.json")
		settingsTmp := engine.ShellQuote(agyHome + "/.gemini/antigravity-cli/settings.json.tmp.$$")
		settingsBytes, _ := json.Marshal(map[string]any{"modelProvider": "gemini"})
		settingsB64 := base64.StdEncoding.EncodeToString(settingsBytes)
		body := fmt.Sprintf(`mkdir -p %s; if [ -s %s ] && command -v jq >/dev/null 2>&1; then jq '.modelProvider = "gemini"' %s > %s && mv -f %s %s; else printf '%%s' "$PINE_SET_B64" | base64 -d > %s && mv -f %s %s; fi`,
			engine.ShellQuote(agyHome+"/.gemini/antigravity-cli"),
			settingsPath, settingsPath, settingsTmp, settingsTmp, settingsPath,
			settingsTmp, settingsTmp, settingsPath,
		)
		res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Env:     map[string]string{"PINE_SET_B64": settingsB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Antigravity 引擎配置失败: %v", engine.FirstErr(err, res))
		}
		execEnv["GEMINI_API_KEY"] = cred
	default:
		return nil, fmt.Errorf("不支持的 Antigravity 认证方式: %s", authMode)
	}

	// 将组织级启用的 MCP 外部工具同步至 Antigravity CLI 的全局配置目录（无配置时清空旧托管条目）。
	mcpJSON, _, merr := engine.BuildJSONMCPConfig(cfg.MCPServers, "antigravity")
	if merr != nil {
		return nil, fmt.Errorf("生成 Antigravity MCP 配置失败: %w", merr)
	}
	if err := engine.WriteSandboxFile(ctx, env, agyHome+"/.gemini/config/mcp_config.json", mcpJSON, lockFile); err != nil {
		return nil, err
	}

	quotedTmp := engine.ShellQuote(env.RunTmpDir)
	installCmd := fmt.Sprintf(`
export PATH="/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
if ! command -v agy >/dev/null 2>&1; then
  mkdir -p /opt/pine-cli/bin "$HOME/.local/bin" %s
  cat > %s/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
  export CURL_HOME=%s
  install_agy() {
    if command -v agy >/dev/null 2>&1; then return 0; fi
    echo "[pine-engine] 正在安装官方 Antigravity 运行时 (agy)..."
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
`, quotedTmp, quotedTmp, quotedTmp, quotedTmp, quotedTmp, quotedTmp)

	if err := env.EnsureInstalled(ctx, installCmd, execEnv, 4*time.Minute); err != nil {
		return nil, fmt.Errorf("隔离沙箱准备 Antigravity 运行时（agy）失败，请检查沙箱网络连通性: %v", err)
	}

	if _, allPaths := env.StageAttachments(ctx, opts.Attachments); len(allPaths) > 0 {
		env.AppendPromptPaths(ctx, allPaths)
	}

	modelArg := ""
	if m := strings.TrimSpace(cfg.Model); m != "" {
		modelArg = " --model " + engine.ShellQuote(m)
	}
	effortArg := ""
	if eff := engine.NormalizeReasoningEffort(domain.SystemEngineAntigravity, cfg.ReasoningEffort); eff != "" {
		effortArg = " --effort " + engine.ShellQuote(eff)
	}
	permFlag := "--dangerously-skip-permissions"
	if opts.ReadOnly {
		permFlag = "--mode plan"
	}
	resumeID := strings.TrimSpace(opts.ResumeSessionID)
	runCmd := fmt.Sprintf(`agy -p "$(cat %s)" --output-format stream-json %s%s%s`,
		engine.ShellQuote(env.PromptFile), permFlag, modelArg, effortArg)
	if resumeID != "" {
		runCmd = fmt.Sprintf(`agy --conversation %s -p "$(cat %s)" --output-format stream-json %s%s%s`,
			engine.ShellQuote(resumeID), engine.ShellQuote(env.PromptFile), permFlag, modelArg, effortArg)
	}
	resumeCmd := func(sessionID, steerFile string) string {
		if strings.TrimSpace(sessionID) != "" {
			return fmt.Sprintf(`agy --conversation %s -p "$(cat %s)" --output-format stream-json %s%s%s`,
				engine.ShellQuote(sessionID), engine.ShellQuote(steerFile), permFlag, modelArg, effortArg)
		}
		return fmt.Sprintf(`agy --continue -p "$(cat %s)" --output-format stream-json %s%s%s`,
			engine.ShellQuote(steerFile), permFlag, modelArg, effortArg)
	}

	env.Emit(engine.Event{Kind: "info", Text: "已启动 Google Antigravity 引擎执行任务..."})

	return env.RunStreamingCommand(ctx, engine.StreamRunSpec{
		EngineType:       domain.SystemEngineAntigravity,
		EngineLabel:      d.DisplayName(),
		DefaultModelName: "antigravity",
		ModelOverride:    cfg.Model,
		Command:          runCmd,
		ResumeCommand:    resumeCmd,
		InitialSessionID: resumeID,
		Env:              execEnv,
		AccumulateTokens: false,
		SteerProvider:    opts.SteerProvider,
		ParseLine:        ParseStreamLine,
	})
}

// ParseStreamLine 解析 `agy -p --output-format stream-json` 输出的单行 NDJSON 事件。
func ParseStreamLine(line string) engine.ParsedLine {
	if !strings.HasPrefix(line, "{") {
		return engine.ParsedLine{
			Event:        &engine.Event{Kind: "ai", Text: engine.TruncateText(line, 400)},
			SummaryChunk: line + "\n",
		}
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		return engine.ParsedLine{}
	}

	tag, _ := raw["event"].(string)
	if tag == "" {
		tag, _ = raw["type"].(string)
	}
	sid, _ := raw["session_id"].(string)
	if sid == "" {
		sid, _ = raw["conversation_id"].(string)
	}

	sid = strings.TrimSpace(sid)
	var parsed engine.ParsedLine
	switch tag {
	case "step_update":
		if su, ok := raw["step_update"].(map[string]any); ok {
			inT, cInT, outT := engine.ExtractUsageFromMap(su)
			if delta, _ := su["text_delta"].(string); delta != "" {
				return engine.ParsedLine{
					Event:        &engine.Event{Kind: "ai", Text: delta},
					SummaryChunk: delta,
					SessionID:    sid,
					InputTokens:  inT,
					CachedTokens: cInT,
					OutputTokens: outT,
				}
			}
			if thought, _ := su["thought_delta"].(string); thought != "" {
				return engine.ParsedLine{
					Event:        &engine.Event{Kind: "info", Text: engine.TruncateText(thought, 300)},
					SessionID:    sid,
					InputTokens:  inT,
					CachedTokens: cInT,
					OutputTokens: outT,
				}
			}
			stepType, _ := su["step_type"].(string)
			state, _ := su["state"].(string)
			toolName, _ := su["tool_name"].(string)
			if toolName == "" {
				if ti, ok := su["tool_info"].(map[string]any); ok {
					toolName, _ = ti["name"].(string)
				}
			}
			if toolName == "" {
				if tc, ok := su["tool_call"].(map[string]any); ok {
					toolName, _ = tc["name"].(string)
				}
			}
			if stepType == "tool" || toolName != "" {
				if toolName == "" {
					toolName = "tool"
				}
				countTool := state == "" || strings.EqualFold(state, "DONE")
				return engine.ParsedLine{
					Event:        &engine.Event{Kind: "cmd", ToolName: toolName, Text: fmt.Sprintf("Antigravity 调用工具：%s", toolName)},
					SessionID:    sid,
					IsTool:       countTool,
					InputTokens:  inT,
					CachedTokens: cInT,
					OutputTokens: outT,
				}
			}
			if inT > 0 || outT > 0 || sid != "" {
				return engine.ParsedLine{SessionID: sid, InputTokens: inT, CachedTokens: cInT, OutputTokens: outT}
			}
		}
	case "result":
		if resObj, ok := raw["result"].(map[string]any); ok {
			tokIn, cachedIn, tokOut := engine.ExtractUsageFromMap(resObj)
			status, _ := resObj["status"].(string)
			if strings.EqualFold(status, "ERROR") {
				msg, _ := resObj["error"].(string)
				if msg == "" {
					msg = "Antigravity 执行返回 ERROR 状态"
				}
				return engine.ParsedLine{
					Event:        &engine.Event{Kind: "err", Text: msg},
					FatalError:   msg,
					TurnDone:     true,
					InputTokens:  tokIn,
					CachedTokens: cachedIn,
					OutputTokens: tokOut,
				}
			}
			txt, _ := resObj["response"].(string)
			if strings.TrimSpace(txt) == "" {
				txt, _ = resObj["text"].(string)
			}
			if sid == "" {
				if s, _ := resObj["session_id"].(string); s != "" {
					sid = s
				} else if s, _ := resObj["conversation_id"].(string); s != "" {
					sid = s
				}
			}
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "ok", Text: "Antigravity 执行完成"},
				FullResult:   txt,
				SessionID:    strings.TrimSpace(sid),
				TurnDone:     true,
				InputTokens:  tokIn,
				CachedTokens: cachedIn,
				OutputTokens: tokOut,
			}
		}
	case "tool_call", "tool_use":
		name, _ := raw["name"].(string)
		if name == "" {
			name = "tool"
		}
		return engine.ParsedLine{
			Event:     &engine.Event{Kind: "cmd", ToolName: name, Text: fmt.Sprintf("Antigravity 调用工具：%s", name)},
			SessionID: strings.TrimSpace(sid),
			IsTool:    true,
		}
	case "text", "message", "assistant":
		if txt, _ := raw["text"].(string); txt != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "ai", Text: txt}, SummaryChunk: txt, SessionID: strings.TrimSpace(sid)}
		}
		if content, _ := raw["content"].(string); content != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "ai", Text: content}, SummaryChunk: content, SessionID: strings.TrimSpace(sid)}
		}
	case "error":
		msg, _ := raw["message"].(string)
		if msg == "" {
			msg, _ = raw["error"].(string)
		}
		if msg != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "err", Text: msg}, FatalError: msg, SessionID: strings.TrimSpace(sid)}
		}
	}
	parsed.SessionID = strings.TrimSpace(sid)
	return parsed
}
