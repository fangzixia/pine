// Package codebuddy 实现腾讯云 CodeBuddy Code（WorkBuddy Code）无头 CLI 驱动、环境配置校验与 NDJSON 解析。
package codebuddy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// Driver 为 CodeBuddy Code 系统引擎驱动（无状态，可安全复用）。
type Driver struct{}

// New 创建 CodeBuddy Code 系统引擎驱动实例。
func New() *Driver { return &Driver{} }

// Name 返回规范引擎标识。
func (*Driver) Name() string { return domain.SystemEngineCodeBuddy }

// DisplayName 返回面向界面与日志的引擎名称。
func (*Driver) DisplayName() string { return "CodeBuddy Code" }

// NormalizeInternetEnv 规范化 CodeBuddy Code 运行环境标识：
// 支持 internal（国内版，默认）/ global（海外版）/ cloudhosted（企业专属版）/ selfhosted（私有化部署）/ ioa（企业 iOA 版）。
func NormalizeInternetEnv(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "internal", "cn", "china":
		return "internal"
	case "global", "overseas", "international":
		return "global"
	case "cloudhosted":
		return "cloudhosted"
	case "selfhosted":
		return "selfhosted"
	case "ioa":
		return "ioa"
	default:
		return ""
	}
}

// NormalizeBaseURL 校验并规范化 CodeBuddy 企业专属版/私有化部署的服务端点 URL。
func NormalizeBaseURL(raw string) (string, error) {
	return engine.NormalizeHTTPBaseURL(raw, false)
}

// Run 在隔离沙箱中准备 CodeBuddy Code 运行时并执行任务。
func (d *Driver) Run(ctx context.Context, env *engine.ExecEnv, cfg engine.Config, opts engine.RunOpts) (*engine.RunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if authMode == "" {
		authMode = "api_key"
	}
	cred := strings.TrimSpace(cfg.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 CodeBuddy Code 凭据，请先在「平台设置 → AI 引擎」完成配置")
	}
	if err := env.PrepareTempPrompt(ctx, opts.Prompt); err != nil {
		return nil, err
	}

	internetEnv := NormalizeInternetEnv(cfg.CodeBuddyInternetEnv)
	if internetEnv == "" {
		internetEnv = "internal"
	}

	cbHome, isProjVol := env.ProbeProjectHome(ctx, sandbox.ProjectCodeBuddyHomeDir, ".codebuddy")
	if isProjVol {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备项目专属 CodeBuddy Code 实例（codebuddy）..."})
	} else {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备 CodeBuddy Code 系统引擎（codebuddy）..."})
	}

	execEnv := map[string]string{
		"HOME":                 cbHome,
		"CODEBUDDY_IS_SANDBOX": "1",
		"PATH":                 "/opt/pine-cli/codebuddy-root/.local/bin:/opt/pine-cli/bin:/opt/pine-cli/npm/bin:" + cbHome + "/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}

	switch authMode {
	case "api_key":
		execEnv["CODEBUDDY_API_KEY"] = cred
	case "auth_token":
		execEnv["CODEBUDDY_AUTH_TOKEN"] = cred
	default:
		return nil, fmt.Errorf("不支持的 CodeBuddy Code 认证方式: %s", authMode)
	}

	if internetEnv != "global" {
		execEnv["CODEBUDDY_INTERNET_ENVIRONMENT"] = internetEnv
	}

	lockFile := cbHome + "/.pine-codebuddy-init.lock"
	settingsPath := engine.ShellQuote(cbHome + "/.codebuddy/settings.json")
	settingsTmp := engine.ShellQuote(cbHome + "/.codebuddy/settings.json.tmp.$$")
	if internetEnv == "cloudhosted" || internetEnv == "selfhosted" {
		baseURL, berr := NormalizeBaseURL(cfg.BaseURL)
		if berr != nil {
			return nil, fmt.Errorf("CodeBuddy 企业服务端点地址无效: %w", berr)
		}
		if baseURL != "" {
			baseURL = llm.RewriteLocalEndpointForContainer(baseURL)
			cfgBytes, _ := json.Marshal(map[string]any{"endpoint": baseURL})
			cfgB64 := base64.StdEncoding.EncodeToString(cfgBytes)
			body := fmt.Sprintf(
				`mkdir -p %s; if [ -s %s ] && command -v jq >/dev/null 2>&1; then jq --arg ep %s '.endpoint = $ep' %s > %s && mv -f %s %s; else printf '%%s' "$PINE_CB_CFG_B64" | base64 -d > %s && mv -f %s %s; fi`,
				engine.ShellQuote(cbHome+"/.codebuddy"),
				settingsPath, engine.ShellQuote(baseURL), settingsPath, settingsTmp, settingsTmp, settingsPath,
				settingsTmp, settingsTmp, settingsPath,
			)
			res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
				Command: engine.WrapFileLock(lockFile, body),
				Env:     map[string]string{"PINE_CB_CFG_B64": cfgB64},
				Timeout: 15 * time.Second,
			}, nil)
			if err != nil || (res != nil && res.ExitCode != 0) {
				return nil, fmt.Errorf("写入 CodeBuddy 企业端点配置失败: %v", engine.FirstErr(err, res))
			}
		}
	} else {
		body := fmt.Sprintf(`if [ -s %s ] && command -v jq >/dev/null 2>&1; then jq 'del(.endpoint)' %s > %s && mv -f %s %s; fi`,
			settingsPath, settingsPath, settingsTmp, settingsTmp, settingsPath)
		_, _ = env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Timeout: 10 * time.Second,
		}, nil)
	}

	quotedTmp := engine.ShellQuote(env.RunTmpDir)
	installCmd := fmt.Sprintf(`
export PATH="/opt/pine-cli/codebuddy-root/.local/bin:/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$HOME/.local/bin:$PATH"
if ! command -v codebuddy >/dev/null 2>&1; then
  mkdir -p /opt/pine-cli/codebuddy-root/.local/bin /opt/pine-cli/bin /opt/pine-cli/npm %s
  cat > %s/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
  export CURL_HOME=%s
  install_codebuddy() {
    if command -v codebuddy >/dev/null 2>&1; then return 0; fi
    echo "[pine-engine] 正在安装官方 CodeBuddy Code 运行时 (codebuddy)..."
    HOME=/opt/pine-cli/codebuddy-root curl -fsSL https://copilot.tencent.com/cli/install.sh | HOME=/opt/pine-cli/codebuddy-root bash || true
    if ! command -v codebuddy >/dev/null 2>&1 && command -v npm >/dev/null 2>&1; then
      echo "[pine-engine] 独立安装未命中，回退使用 npm 安装 @tencent-ai/codebuddy-code..."
      npm install -g --prefix /opt/pine-cli/npm @tencent-ai/codebuddy-code
    fi
  }
  if command -v flock >/dev/null 2>&1; then
    (flock -x 9; install_codebuddy) 9>/opt/pine-cli/.codebuddy-install.lock
  else
    install_codebuddy
  fi
fi
command -v codebuddy >/dev/null 2>&1
`, quotedTmp, quotedTmp, quotedTmp)

	if err := env.EnsureInstalled(ctx, installCmd, execEnv, 4*time.Minute); err != nil {
		return nil, fmt.Errorf("隔离沙箱准备 CodeBuddy Code 运行时失败，请检查沙箱网络连通性: %v", err)
	}

	if _, allPaths := env.StageAttachments(ctx, opts.Attachments); len(allPaths) > 0 {
		env.AppendPromptPaths(ctx, allPaths)
	}

	modelArg := ""
	if m := strings.TrimSpace(cfg.Model); m != "" {
		modelArg = " --model " + engine.ShellQuote(m)
	}
	effortArg := ""
	if eff := engine.NormalizeReasoningEffort(domain.SystemEngineCodeBuddy, cfg.ReasoningEffort); eff != "" {
		effortArg = " --effort " + engine.ShellQuote(eff)
	}
	mcpArg := ""
	if len(cfg.MCPServers) > 0 {
		mcpJSON, _, merr := engine.BuildJSONMCPConfig(cfg.MCPServers, "codebuddy")
		if merr != nil {
			return nil, fmt.Errorf("生成 CodeBuddy MCP 配置失败: %w", merr)
		}
		mcpFile := env.RunTmpDir + "/mcp.json"
		if err := engine.WriteSandboxFile(ctx, env, mcpFile, mcpJSON, ""); err != nil {
			return nil, err
		}
		mcpArg = " --strict-mcp-config --mcp-config " + engine.ShellQuote(mcpFile)
	}
	sysArg := ""
	if appendix := strings.TrimSpace(opts.SystemAppendix); appendix != "" {
		if sysFile, serr := env.WriteTempFile(ctx, "system-appendix.md", []byte(appendix)); serr == nil {
			sysArg = fmt.Sprintf(` --append-system-prompt "$(cat %s)"`, engine.ShellQuote(sysFile))
		}
	}
	permFlag := "--dangerously-skip-permissions"
	if opts.ReadOnly {
		permFlag = "--permission-mode plan"
	}
	resumeID := strings.TrimSpace(opts.ResumeSessionID)
	resumePrefix := ""
	if resumeID != "" {
		resumePrefix = " --resume " + engine.ShellQuote(resumeID)
	}
	env.Emit(engine.Event{Kind: "info", Text: "已启动 CodeBuddy Code 引擎执行任务..."})

	// 当调用方提供运行中 SteerProvider 且沙箱支持双向 stdin 时，启用官方 `--input-format stream-json` 长连接，
	// 实现同一进程内实时注入人工纠偏指令，无需中断重启进程。
	if opts.SteerProvider != nil {
		if _, supportsInteractive := env.Sandbox.(sandbox.InteractiveExecProvider); supportsInteractive {
			interactiveCmd := fmt.Sprintf(`codebuddy%s -p --input-format stream-json --output-format stream-json --include-partial-messages %s%s%s%s%s`,
				resumePrefix, permFlag, modelArg, effortArg, mcpArg, sysArg)
			return env.RunInteractiveStreamJSON(ctx, engine.InteractiveStreamSpec{
				EngineType:       domain.SystemEngineCodeBuddy,
				EngineLabel:      d.DisplayName(),
				DefaultModelName: "codebuddy",
				ModelOverride:    cfg.Model,
				Command:          interactiveCmd,
				InitialSessionID: resumeID,
				Env:              execEnv,
				InitialPrompt:    opts.Prompt,
				AccumulateTokens: false,
				SteerProvider:    opts.SteerProvider,
				FormatInputLine:  FormatStreamInputLine,
				ParseLine:        ParseStreamLine,
			})
		}
	}

	runCmd := fmt.Sprintf(`codebuddy%s -p "$(cat %s)" --output-format stream-json --include-partial-messages %s%s%s%s%s`,
		resumePrefix, engine.ShellQuote(env.PromptFile), permFlag, modelArg, effortArg, mcpArg, sysArg)
	resumeCmd := func(sessionID, steerFile string) string {
		if strings.TrimSpace(sessionID) != "" {
			return fmt.Sprintf(`codebuddy --resume %s -p "$(cat %s)" --output-format stream-json --include-partial-messages %s%s%s%s%s`,
				engine.ShellQuote(sessionID), engine.ShellQuote(steerFile), permFlag, modelArg, effortArg, mcpArg, sysArg)
		}
		return fmt.Sprintf(`codebuddy --continue -p "$(cat %s)" --output-format stream-json --include-partial-messages %s%s%s%s%s`,
			engine.ShellQuote(steerFile), permFlag, modelArg, effortArg, mcpArg, sysArg)
	}

	return env.RunStreamingCommand(ctx, engine.StreamRunSpec{
		EngineType:       domain.SystemEngineCodeBuddy,
		EngineLabel:      d.DisplayName(),
		DefaultModelName: "codebuddy",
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

// FormatStreamInputLine 将单条用户输入编码为 CodeBuddy `--input-format stream-json` 要求的单行 NDJSON 消息。
func FormatStreamInputLine(prompt string) ([]byte, error) {
	b, err := json.Marshal(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": prompt,
		},
	})
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseStreamLine 解析 `codebuddy -p --output-format stream-json` 输出的单行 NDJSON 事件。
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

	typeName, _ := raw["type"].(string)
	subtype, _ := raw["subtype"].(string)
	sid, _ := raw["session_id"].(string)
	sid = strings.TrimSpace(sid)

	switch typeName {
	case "system":
		if subtype == "usage_update" {
			inT, cT, outT := engine.ExtractUsageFromMap(raw)
			return engine.ParsedLine{SessionID: sid, InputTokens: inT, CachedTokens: cT, OutputTokens: outT}
		}
		if subtype == "task_started" || subtype == "task_progress" || subtype == "task_updated" {
			if msg, _ := raw["message"].(string); strings.TrimSpace(msg) != "" {
				return engine.ParsedLine{SessionID: sid, Event: &engine.Event{Kind: "info", Text: engine.TruncateText(msg, 300)}}
			}
		}
		if sid != "" {
			return engine.ParsedLine{SessionID: sid}
		}
	case "stream_event", "stream":
		evObj, _ := raw["event"].(map[string]any)
		if evObj == nil {
			evObj = raw
		}
		evType, _ := evObj["type"].(string)
		if delta, ok := evObj["delta"].(map[string]any); ok {
			if txt, _ := delta["text"].(string); txt != "" {
				return engine.ParsedLine{Event: &engine.Event{Kind: "ai", Text: txt}, SummaryChunk: txt}
			}
			if thinking, _ := delta["thinking"].(string); thinking != "" {
				return engine.ParsedLine{Event: &engine.Event{Kind: "info", Text: engine.TruncateText(thinking, 300)}}
			}
		}
		if evType == "content_block_start" {
			if cb, ok := evObj["content_block"].(map[string]any); ok {
				if cbType, _ := cb["type"].(string); cbType == "tool_use" {
					name, _ := cb["name"].(string)
					if name == "" {
						name = "tool"
					}
					return engine.ParsedLine{
						Event:  &engine.Event{Kind: "cmd", ToolName: name, Text: "CodeBuddy 调用工具：" + name},
						IsTool: true,
					}
				}
			}
		}
		if txt, _ := evObj["text"].(string); txt != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "ai", Text: txt}, SummaryChunk: txt}
		}
	case "assistant":
		var txt, toolName string
		var inT, cT, outT int64
		if msgObj, ok := raw["message"].(map[string]any); ok {
			txt, toolName = engine.ExtractAssistantContentBlocks(msgObj)
			inT, cT, outT = engine.ExtractUsageFromMap(msgObj)
		} else {
			txt, _ = raw["text"].(string)
			if txt == "" {
				txt, _ = raw["content"].(string)
			}
		}
		if inT == 0 && outT == 0 {
			inT, cT, outT = engine.ExtractUsageFromMap(raw)
		}
		if toolName != "" {
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "cmd", ToolName: toolName, Text: "CodeBuddy 调用工具：" + toolName},
				SummaryChunk: txt,
				IsTool:       true,
				InputTokens:  inT,
				CachedTokens: cT,
				OutputTokens: outT,
			}
		}
		if txt != "" {
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "ai", Text: txt},
				SummaryChunk: txt,
				InputTokens:  inT,
				CachedTokens: cT,
				OutputTokens: outT,
			}
		}
		if inT > 0 || outT > 0 {
			return engine.ParsedLine{InputTokens: inT, CachedTokens: cT, OutputTokens: outT}
		}
	case "tool_use", "tool_call":
		name, _ := raw["name"].(string)
		if name == "" {
			name, _ = raw["tool_name"].(string)
		}
		if name == "" {
			name = "tool"
		}
		return engine.ParsedLine{
			Event:  &engine.Event{Kind: "cmd", ToolName: name, Text: "CodeBuddy 调用工具：" + name},
			IsTool: true,
		}
	case "result":
		inT, cT, outT := engine.ExtractUsageFromMap(raw)
		if inT == 0 && outT == 0 {
			if meta, ok := raw["_meta"].(map[string]any); ok {
				if tu, ok := meta["codebuddy.ai/turnUsage"].(map[string]any); ok {
					inT, cT, outT = engine.ExtractUsageFromMap(tu)
				}
			}
		}
		isErr, _ := raw["is_error"].(bool)
		if isErr || strings.EqualFold(subtype, "error") {
			msg, _ := raw["error"].(string)
			if msg == "" {
				msg, _ = raw["result"].(string)
			}
			if msg == "" {
				msg = "CodeBuddy Code 执行返回错误状态"
			}
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "err", Text: msg},
				FatalError:   msg,
				TurnDone:     true,
				InputTokens:  inT,
				CachedTokens: cT,
				OutputTokens: outT,
			}
		}
		txt, _ := raw["result"].(string)
		if strings.TrimSpace(txt) == "" {
			txt, _ = raw["text"].(string)
		}
		return engine.ParsedLine{
			Event:        &engine.Event{Kind: "ok", Text: "CodeBuddy Code 执行完成"},
			FullResult:   txt,
			TurnDone:     true,
			InputTokens:  inT,
			CachedTokens: cT,
			OutputTokens: outT,
		}
	case "error":
		msg, _ := raw["message"].(string)
		if msg == "" {
			msg, _ = raw["error"].(string)
		}
		if msg != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "err", Text: msg}, FatalError: msg}
		}
	}
	return engine.ParsedLine{}
}
