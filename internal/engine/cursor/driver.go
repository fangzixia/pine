// Package cursor 实现 Grok Build（原 Cursor）官方统一 CLI（grok）的系统 AI 引擎驱动与 NDJSON 流式解析。
package cursor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/sandbox"
)

// Driver 为 Grok Build（原 Cursor）系统引擎驱动（无状态，可安全复用）。
type Driver struct{}

// New 创建 Grok Build 系统引擎驱动实例。
func New() *Driver { return &Driver{} }

// Name 返回规范引擎标识（保持与持久化存储键 cursor 兼容）。
func (*Driver) Name() string { return domain.SystemEngineCursor }

// DisplayName 返回面向界面与日志的引擎名称。
func (*Driver) DisplayName() string { return "Grok Build" }

// Run 在隔离沙箱中准备 Grok Build 统一 CLI（grok）运行时并执行任务。
func (d *Driver) Run(ctx context.Context, env *engine.ExecEnv, cfg engine.Config, opts engine.RunOpts) (*engine.RunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if authMode == "" {
		authMode = "api_key"
	}
	if authMode != "api_key" {
		return nil, fmt.Errorf("不支持的 Grok Build 认证方式: %s", authMode)
	}
	cred := strings.TrimSpace(cfg.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 Grok Build API Key，请先在「平台设置 → AI 引擎」完成配置")
	}
	if err := env.PrepareTempPrompt(ctx, opts.Prompt); err != nil {
		return nil, err
	}

	grokHome, isProjVol := env.ProbeProjectHome(ctx, sandbox.ProjectCursorHomeDir, ".grok")
	if isProjVol {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备项目专属 Grok Build 实例（grok）..."})
	} else {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备 Grok Build 系统引擎（grok）..."})
	}

	execEnv := map[string]string{
		"HOME":              grokHome,
		"GROK_FOLDER_TRUST": "0",
		"PATH":              "/opt/pine-cli/grok-root/.local/bin:/opt/pine-cli/grok-root/.grok/bin:/opt/pine-cli/bin:" + grokHome + "/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}
	// 兼容新版 xAI Console API Key（xai-... → XAI_API_KEY）与原 Cursor User API Key（key_... → CURSOR_API_KEY）。
	if strings.HasPrefix(cred, "key_") {
		execEnv["CURSOR_API_KEY"] = cred
	} else {
		execEnv["XAI_API_KEY"] = cred
	}

	// 将组织级启用的 MCP 外部工具同步至 ~/.grok/mcp.json 与 ~/.cursor/mcp.json（认证头通过环境变量占位引用，避免密钥明文落盘）。
	lockFile := grokHome + "/.pine-grok-init.lock"
	mcpJSON, mcpEnv, merr := engine.BuildJSONMCPConfig(cfg.MCPServers, "cursor")
	if merr != nil {
		return nil, fmt.Errorf("生成 Grok Build MCP 配置失败: %w", merr)
	}
	maps.Copy(execEnv, mcpEnv)
	if err := engine.WriteSandboxFile(ctx, env, grokHome+"/.grok/mcp.json", mcpJSON, lockFile); err != nil {
		return nil, err
	}
	if err := engine.WriteSandboxFile(ctx, env, grokHome+"/.cursor/mcp.json", mcpJSON, lockFile); err != nil {
		return nil, err
	}

	// 安装期固定 HOME=/opt/pine-cli/grok-root 使核心二进制与软链完整保存在组织共享缓存卷内，避免跨容器断链。
	quotedTmp := engine.ShellQuote(env.RunTmpDir)
	installCmd := fmt.Sprintf(`
export PATH="/opt/pine-cli/grok-root/.local/bin:/opt/pine-cli/grok-root/.grok/bin:/opt/pine-cli/bin:$HOME/.local/bin:$PATH"
if ! command -v grok >/dev/null 2>&1; then
  mkdir -p /opt/pine-cli/grok-root/.local/bin /opt/pine-cli/bin %s
  cat > %s/.curlrc <<'EOF'
http1.1
retry = 4
retry-delay = 2
retry-all-errors
EOF
  export CURL_HOME=%s
  install_grok() {
    if command -v grok >/dev/null 2>&1; then return 0; fi
    echo "[pine-engine] 正在安装官方 Grok Build 统一 CLI (grok)..."
    HOME=/opt/pine-cli/grok-root curl -fsSL https://x.ai/cli/unified/install.sh | HOME=/opt/pine-cli/grok-root bash
  }
  if command -v flock >/dev/null 2>&1; then
    (flock -x 9; install_grok) 9>/opt/pine-cli/.grok-install.lock
  else
    install_grok
  fi
fi
command -v grok >/dev/null 2>&1
`, quotedTmp, quotedTmp, quotedTmp)

	if err := env.EnsureInstalled(ctx, installCmd, execEnv, 4*time.Minute); err != nil {
		return nil, fmt.Errorf("隔离沙箱准备 Grok Build CLI 运行时失败，请检查沙箱网络连通性: %v", err)
	}

	if _, allPaths := env.StageAttachments(ctx, opts.Attachments); len(allPaths) > 0 {
		env.AppendPromptPaths(ctx, allPaths)
	}

	modelArg := ""
	if m := strings.TrimSpace(cfg.Model); m != "" {
		modelArg = " -m " + engine.ShellQuote(m)
	}
	effortArg := ""
	if eff := engine.NormalizeReasoningEffort(domain.SystemEngineCursor, cfg.ReasoningEffort); eff != "" {
		effortArg = " --effort " + engine.ShellQuote(eff)
	}
	rulesArg := ""
	if appendix := strings.TrimSpace(opts.SystemAppendix); appendix != "" {
		if rulesFile, rerr := env.WriteTempFile(ctx, "rules.md", []byte(appendix)); rerr == nil {
			rulesArg = fmt.Sprintf(` --rules "$(cat %s)"`, engine.ShellQuote(rulesFile))
		}
	}
	permFlags := "--permission-mode bypassPermissions --always-approve"
	if opts.ReadOnly {
		permFlags = "--permission-mode plan"
	}
	resumeID := strings.TrimSpace(opts.ResumeSessionID)
	runCmd := fmt.Sprintf(`grok --prompt-file %s --output-format stream-json --include-partial-messages --sandbox disabled --no-auto-update %s%s%s%s`,
		engine.ShellQuote(env.PromptFile), permFlags, modelArg, effortArg, rulesArg)
	if resumeID != "" {
		runCmd = fmt.Sprintf(`grok -r %s --prompt-file %s --output-format stream-json --include-partial-messages --sandbox disabled --no-auto-update %s%s%s%s`,
			engine.ShellQuote(resumeID), engine.ShellQuote(env.PromptFile), permFlags, modelArg, effortArg, rulesArg)
	}
	resumeCmd := func(sessionID, steerFile string) string {
		if strings.TrimSpace(sessionID) != "" {
			return fmt.Sprintf(`grok -r %s --prompt-file %s --output-format stream-json --include-partial-messages --sandbox disabled --no-auto-update %s%s%s%s`,
				engine.ShellQuote(sessionID), engine.ShellQuote(steerFile), permFlags, modelArg, effortArg, rulesArg)
		}
		return fmt.Sprintf(`grok -c --prompt-file %s --output-format stream-json --include-partial-messages --sandbox disabled --no-auto-update %s%s%s%s`,
			engine.ShellQuote(steerFile), permFlags, modelArg, effortArg, rulesArg)
	}

	env.Emit(engine.Event{Kind: "info", Text: "已启动 Grok Build 引擎执行任务..."})

	return env.RunStreamingCommand(ctx, engine.StreamRunSpec{
		EngineType:       domain.SystemEngineCursor,
		EngineLabel:      d.DisplayName(),
		DefaultModelName: "grok-build",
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

func extractToolName(raw map[string]any) string {
	if name, _ := raw["tool_name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if name, _ := raw["name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	if tc, ok := raw["tool_call"].(map[string]any); ok {
		if name, _ := tc["name"].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		for k := range tc {
			if strings.TrimSpace(k) != "" {
				return strings.TrimSuffix(k, "ToolCall")
			}
		}
	}
	return "tool"
}

// ParseStreamLine 解析 `grok --output-format stream-json` 输出的单行 NDJSON 事件。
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
	if sid == "" {
		sid, _ = raw["chat_id"].(string)
	}
	sid = strings.TrimSpace(sid)

	switch typeName {
	case "system":
		if sid != "" {
			return engine.ParsedLine{SessionID: sid}
		}
	case "thinking":
		txt, _ := raw["text"].(string)
		if txt == "" {
			txt, _ = raw["delta"].(string)
		}
		if strings.TrimSpace(txt) != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "info", Text: engine.TruncateText(txt, 300)}}
		}
	case "assistant":
		var txt, toolName string
		if msgObj, ok := raw["message"].(map[string]any); ok {
			txt, toolName = engine.ExtractAssistantContentBlocks(msgObj)
		} else {
			txt, _ = raw["text"].(string)
			if txt == "" {
				txt, _ = raw["delta"].(string)
			}
		}
		if toolName != "" {
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "cmd", ToolName: toolName, Text: "Grok Build 调用工具：" + toolName},
				SummaryChunk: txt,
				IsTool:       true,
			}
		}
		if txt != "" {
			return engine.ParsedLine{
				Event:        &engine.Event{Kind: "ai", Text: txt},
				SummaryChunk: txt,
			}
		}
	case "tool_call", "tool_use":
		countTool := subtype == "" || strings.EqualFold(subtype, "started")
		name := extractToolName(raw)
		if countTool {
			return engine.ParsedLine{
				Event:  &engine.Event{Kind: "cmd", ToolName: name, Text: "Grok Build 调用工具：" + name},
				IsTool: true,
			}
		}
	case "result":
		inT, cT, outT := engine.ExtractUsageFromMap(raw)
		isErr, _ := raw["is_error"].(bool)
		if isErr || strings.EqualFold(subtype, "error") {
			msg, _ := raw["error"].(string)
			if msg == "" {
				msg, _ = raw["result"].(string)
			}
			if msg == "" {
				msg = "Grok Build 执行返回错误状态"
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
			Event:        &engine.Event{Kind: "ok", Text: "Grok Build 执行完成"},
			FullResult:   txt,
			SessionID:    sid,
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
