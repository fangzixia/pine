// Package codex 实现 OpenAI Codex CLI（@openai/codex）的系统 AI 引擎驱动、配置生成与 JSONL 流式解析。
package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

// Driver 为 OpenAI Codex 系统引擎驱动（无状态，可安全复用）。
type Driver struct{}

// New 创建 OpenAI Codex 系统引擎驱动实例。
func New() *Driver { return &Driver{} }

// Name 返回规范引擎标识。
func (*Driver) Name() string { return domain.SystemEngineCodex }

// DisplayName 返回面向界面与日志的引擎名称。
func (*Driver) DisplayName() string { return "OpenAI Codex" }

// NormalizeBaseURL 校验并规范化 Codex 的自定义 API 网关或 Azure OpenAI 端点地址：
// 当 azure=true 且仅填写了标准 Azure 根域名时自动补齐 `/openai/v1`。
func NormalizeBaseURL(raw string, azure bool) (string, error) {
	norm, err := engine.NormalizeHTTPBaseURL(raw, azure)
	if err != nil || norm == "" || !azure {
		if err != nil && azure && strings.Contains(err.Error(), "https://") {
			return "", errors.New("Azure OpenAI 端点必须使用 https:// 协议")
		}
		return norm, err
	}
	u, err := url.Parse(norm)
	if err != nil {
		return norm, nil
	}
	if strings.TrimRight(u.Path, "/") == "" {
		host := strings.ToLower(u.Hostname())
		if strings.HasSuffix(host, ".openai.azure.com") ||
			strings.HasSuffix(host, ".services.ai.azure.com") ||
			strings.HasSuffix(host, ".cognitiveservices.azure.com") {
			u.Path = "/openai/v1"
			return strings.TrimRight(u.String(), "/"), nil
		}
	}
	return norm, nil
}

// ValidateIdentifier 校验 OpenAI Organization ID / Project ID / Azure API Version 等非敏感标识符。
func ValidateIdentifier(raw, fieldLabel string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > 120 {
		return "", fmt.Errorf("%s 长度不能超过 120", fieldLabel)
	}
	for _, r := range trimmed {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return "", fmt.Errorf("%s 仅支持字母、数字及 - _ . 字符", fieldLabel)
		}
	}
	return trimmed, nil
}

func tomlStringLiteral(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// BuildConfigTOML 为 Codex 企业端点模式（Azure OpenAI 或自定义 OpenAI 兼容网关）生成托管 config.toml；
// 密钥本身绝不写入 TOML，仅通过 env_key 引用运行时环境变量。返回空字符串表示无需写入托管配置。
func BuildConfigTOML(authMode, baseURL, azureAPIVersion string) string {
	mode := strings.ToLower(strings.TrimSpace(authMode))
	endpoint := strings.TrimSpace(baseURL)
	switch mode {
	case "azure":
		if endpoint == "" {
			return ""
		}
		var sb strings.Builder
		sb.WriteString("# managed-by: pine\n")
		sb.WriteString("model_provider = \"azure\"\n\n")
		sb.WriteString("[model_providers.azure]\n")
		sb.WriteString("name = \"Azure OpenAI\"\n")
		fmt.Fprintf(&sb, "base_url = %s\n", tomlStringLiteral(endpoint))
		sb.WriteString("env_key = \"AZURE_OPENAI_API_KEY\"\n")
		sb.WriteString("wire_api = \"responses\"\n")
		if ver := strings.TrimSpace(azureAPIVersion); ver != "" {
			fmt.Fprintf(&sb, "query_params = { api-version = %s }\n", tomlStringLiteral(ver))
		}
		return sb.String()
	case "api_key":
		if endpoint == "" {
			return ""
		}
		var sb strings.Builder
		sb.WriteString("# managed-by: pine\n")
		sb.WriteString("model_provider = \"pine_gateway\"\n\n")
		sb.WriteString("[model_providers.pine_gateway]\n")
		sb.WriteString("name = \"OpenAI Compatible Gateway\"\n")
		fmt.Fprintf(&sb, "base_url = %s\n", tomlStringLiteral(endpoint))
		sb.WriteString("env_key = \"OPENAI_API_KEY\"\n")
		sb.WriteString("wire_api = \"responses\"\n")
		return sb.String()
	default:
		return ""
	}
}

// Run 在隔离沙箱中准备 OpenAI Codex 运行时并执行任务。
func (d *Driver) Run(ctx context.Context, env *engine.ExecEnv, cfg engine.Config, opts engine.RunOpts) (*engine.RunResult, error) {
	authMode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if authMode == "" {
		authMode = "oauth"
	}
	cred := strings.TrimSpace(cfg.CredentialsPayload)
	if cred == "" {
		return nil, errors.New("未配置 OpenAI Codex 凭据，请先在「平台设置 → AI 引擎」完成订阅授权或配置 API Key / Azure OpenAI")
	}
	if err := env.PrepareTempPrompt(ctx, opts.Prompt); err != nil {
		return nil, err
	}

	codexHome, isProjVol := env.ProbeProjectHome(ctx, sandbox.ProjectCodexHomeDir, ".codex")
	if isProjVol {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备项目专属 OpenAI Codex 实例（codex）..."})
	} else {
		env.Emit(engine.Event{Kind: "info", Text: "正在隔离沙箱中准备 OpenAI Codex 系统引擎（codex）..."})
	}

	codexDir := codexHome + "/.codex"
	execEnv := map[string]string{
		"HOME":       codexHome,
		"CODEX_HOME": codexDir,
		"PATH":       "/opt/pine-cli/bin:/opt/pine-cli/npm/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
	}

	lockFile := codexHome + "/.pine-codex-init.lock"

	// 清理项目卷中残留的 auth.json，避免切换至 API Key / Azure OpenAI 后被历史 ChatGPT OAuth 会话劫持。
	clearCodexAuthFile := func() {
		body := "rm -f -- " + engine.ShellQuote(codexDir+"/auth.json")
		_, _ = env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Timeout: 10 * time.Second,
		}, nil)
	}

	// 仅清理 Pine 托管生成的 config.toml（首行含 # managed-by: pine），避免切回标准 OpenAI 或 OAuth 时残留旧网关配置。
	clearPineManagedConfig := func() {
		cfgPath := engine.ShellQuote(codexDir + "/config.toml")
		body := fmt.Sprintf(`if [ -f %s ] && head -n 1 %s | grep -q "managed-by: pine"; then rm -f -- %s; fi`, cfgPath, cfgPath, cfgPath)
		_, _ = env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Timeout: 10 * time.Second,
		}, nil)
	}

	writePineManagedConfig := func(content string) error {
		cfgB64 := base64.StdEncoding.EncodeToString([]byte(content))
		dst := engine.ShellQuote(codexDir + "/config.toml")
		tmp := engine.ShellQuote(codexDir + "/config.toml.tmp.$$")
		body := fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_CFG_B64" | base64 -d > %s && chmod 600 %s && mv -f %s %s`,
			engine.ShellQuote(codexDir), tmp, tmp, tmp, dst)
		res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Env:     map[string]string{"PINE_CFG_B64": cfgB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return fmt.Errorf("写入 Codex config.toml 失败: %v", engine.FirstErr(err, res))
		}
		return nil
	}

	var providerTOML string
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
		dst := engine.ShellQuote(codexDir + "/auth.json")
		tmp := engine.ShellQuote(codexDir + "/auth.json.tmp.$$")
		body := fmt.Sprintf(`mkdir -p %s && printf '%%s' "$PINE_CRED_B64" | base64 -d > %s && chmod 600 %s && mv -f %s %s`,
			engine.ShellQuote(codexDir), tmp, tmp, tmp, dst)
		res, err := env.Sandbox.Exec(ctx, env.SandboxID, sandbox.ExecCmd{
			Command: engine.WrapFileLock(lockFile, body),
			Env:     map[string]string{"PINE_CRED_B64": authB64},
			Timeout: 15 * time.Second,
		}, nil)
		if err != nil || (res != nil && res.ExitCode != 0) {
			return nil, fmt.Errorf("写入 Codex auth.json 失败: %v", engine.FirstErr(err, res))
		}
	case "api_key":
		clearCodexAuthFile()
		execEnv["CODEX_API_KEY"] = cred
		execEnv["OPENAI_API_KEY"] = cred
		if orgHeader := strings.TrimSpace(cfg.OpenAIOrg); orgHeader != "" {
			execEnv["OPENAI_ORGANIZATION"] = orgHeader
		}
		if projHeader := strings.TrimSpace(cfg.OpenAIProject); projHeader != "" {
			execEnv["OPENAI_PROJECT"] = projHeader
		}
		baseURL, berr := NormalizeBaseURL(cfg.BaseURL, false)
		if berr != nil {
			return nil, fmt.Errorf("Codex API 网关地址无效: %w", berr)
		}
		if baseURL != "" {
			baseURL = llm.RewriteLocalEndpointForContainer(baseURL)
			execEnv["OPENAI_BASE_URL"] = baseURL
			providerTOML = BuildConfigTOML("api_key", baseURL, "")
		}
	case "azure":
		clearCodexAuthFile()
		baseURL, berr := NormalizeBaseURL(cfg.BaseURL, true)
		if berr != nil || baseURL == "" {
			return nil, fmt.Errorf("Azure OpenAI 端点地址无效或未配置: %v", berr)
		}
		if strings.TrimSpace(cfg.Model) == "" {
			return nil, errors.New("Azure OpenAI 模式必须填写模型部署名（Deployment Name）")
		}
		providerTOML = BuildConfigTOML("azure", baseURL, cfg.AzureAPIVersion)
		execEnv["AZURE_OPENAI_API_KEY"] = cred
	default:
		return nil, fmt.Errorf("不支持的 Codex 认证方式: %s", authMode)
	}

	// 将企业模型端点配置与组织级 MCP 外部工具配置合并写入托管 config.toml。
	mcpTOML, mcpEnv := engine.BuildCodexMCPTOML(cfg.MCPServers)
	maps.Copy(execEnv, mcpEnv)
	combinedTOML := providerTOML
	if mcpTOML != "" {
		if combinedTOML == "" {
			combinedTOML = "# managed-by: pine\n"
		}
		combinedTOML += mcpTOML
	}
	if combinedTOML != "" {
		if err := writePineManagedConfig(combinedTOML); err != nil {
			return nil, err
		}
	} else {
		clearPineManagedConfig()
	}

	installCmd := `
export PATH="/opt/pine-cli/bin:/opt/pine-cli/npm/bin:$PATH"
if ! command -v codex >/dev/null 2>&1; then
  mkdir -p /opt/pine-cli/npm /opt/pine-cli/bin
  install_codex() {
    if command -v codex >/dev/null 2>&1; then return 0; fi
    echo "[pine-engine] 正在安装官方 OpenAI Codex 运行时 (@openai/codex)..."
    if ! command -v npm >/dev/null 2>&1; then
      echo "当前沙箱镜像缺少 Node.js/npm，无法自动安装 @openai/codex（请使用包含 Node.js 的运行镜像或预装 codex）" >&2
      exit 1
    fi
    npm install -g --prefix /opt/pine-cli/npm @openai/codex
  }
  if command -v flock >/dev/null 2>&1; then
    (flock -x 9; install_codex) 9>/opt/pine-cli/.codex-install.lock
  else
    install_codex
  fi
fi
command -v codex >/dev/null 2>&1
`
	if err := env.EnsureInstalled(ctx, installCmd, execEnv, 4*time.Minute); err != nil {
		return nil, fmt.Errorf("隔离沙箱准备 OpenAI Codex 运行时失败: %v", err)
	}

	imgPaths, allPaths := env.StageAttachments(ctx, opts.Attachments)
	if len(allPaths) > 0 {
		env.AppendPromptPaths(ctx, allPaths)
	}

	modelArg := ""
	if m := strings.TrimSpace(cfg.Model); m != "" {
		modelArg = " -m " + engine.ShellQuote(m)
	}
	effortArg := ""
	if eff := engine.NormalizeReasoningEffort(domain.SystemEngineCodex, cfg.ReasoningEffort); eff != "" {
		effortArg = " -c " + engine.ShellQuote("model_reasoning_effort="+eff)
	}
	var imgArgs strings.Builder
	for _, img := range imgPaths {
		imgArgs.WriteString(" --image ")
		imgArgs.WriteString(engine.ShellQuote(img))
	}
	sandboxFlag := "--dangerously-bypass-approvals-and-sandbox"
	if opts.ReadOnly {
		sandboxFlag = "--sandbox read-only"
	}
	resumeID := strings.TrimSpace(opts.ResumeSessionID)
	runCmd := fmt.Sprintf(`codex exec --json %s --skip-git-repo-check%s%s%s - < %s`,
		sandboxFlag, modelArg, effortArg, imgArgs.String(), engine.ShellQuote(env.PromptFile))
	if resumeID != "" {
		runCmd = fmt.Sprintf(`codex exec --json %s --skip-git-repo-check%s%s%s resume %s - < %s`,
			sandboxFlag, modelArg, effortArg, imgArgs.String(), engine.ShellQuote(resumeID), engine.ShellQuote(env.PromptFile))
	}
	resumeCmd := func(sessionID, steerFile string) string {
		if strings.TrimSpace(sessionID) != "" {
			return fmt.Sprintf(`codex exec --json %s --skip-git-repo-check%s%s resume %s - < %s`,
				sandboxFlag, modelArg, effortArg, engine.ShellQuote(sessionID), engine.ShellQuote(steerFile))
		}
		return fmt.Sprintf(`codex exec --json %s --skip-git-repo-check%s%s resume --last - < %s`,
			sandboxFlag, modelArg, effortArg, engine.ShellQuote(steerFile))
	}

	env.Emit(engine.Event{Kind: "info", Text: "已启动 OpenAI Codex 引擎执行任务..."})

	return env.RunStreamingCommand(ctx, engine.StreamRunSpec{
		EngineType:       domain.SystemEngineCodex,
		EngineLabel:      d.DisplayName(),
		DefaultModelName: "codex",
		ModelOverride:    cfg.Model,
		Command:          runCmd,
		ResumeCommand:    resumeCmd,
		InitialSessionID: resumeID,
		Env:              execEnv,
		AccumulateTokens: true,
		SteerProvider:    opts.SteerProvider,
		ParseLine:        ParseStreamLine,
	})
}

// ParseStreamLine 解析 `codex exec --json` 输出的单行 JSONL 事件。
func ParseStreamLine(line string) engine.ParsedLine {
	if !strings.HasPrefix(line, "{") {
		return engine.ParsedLine{}
	}
	var env struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
		Message  string `json:"message"`
		Error    *struct {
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
		return engine.ParsedLine{}
	}

	switch env.Type {
	case "thread.started":
		return engine.ParsedLine{SessionID: strings.TrimSpace(env.ThreadID)}
	case "turn.completed":
		res := engine.ParsedLine{TurnDone: true}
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
		return engine.ParsedLine{
			Event:      &engine.Event{Kind: "err", Text: msg},
			FatalError: msg,
		}
	case "error":
		msg := env.Message
		if msg == "" && env.Error != nil {
			msg = env.Error.Message
		}
		if msg != "" {
			return engine.ParsedLine{Event: &engine.Event{Kind: "err", Text: msg}}
		}
	case "item.started", "item.updated", "item.completed":
		if env.Item == nil {
			return engine.ParsedLine{}
		}
		switch env.Item.Type {
		case "agent_message":
			if env.Type == "item.completed" && strings.TrimSpace(env.Item.Text) != "" {
				return engine.ParsedLine{
					Event:        &engine.Event{Kind: "ai", Text: env.Item.Text},
					AgentMessage: env.Item.Text,
				}
			}
		case "reasoning":
			if env.Type == "item.completed" && strings.TrimSpace(env.Item.Text) != "" {
				return engine.ParsedLine{
					Event: &engine.Event{Kind: "info", Text: engine.TruncateText(env.Item.Text, 300)},
				}
			}
		case "command_execution":
			if env.Type == "item.started" {
				return engine.ParsedLine{
					Event:  &engine.Event{Kind: "cmd", ToolName: "shell", Text: "执行命令: " + engine.TruncateText(env.Item.Command, 220)},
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
				return engine.ParsedLine{
					Event:  &engine.Event{Kind: "edit", ToolName: "file_change", Text: engine.TruncateText(label, 240)},
					IsTool: true,
				}
			}
		case "mcp_tool_call":
			if env.Type == "item.started" {
				name := env.Item.Tool
				if name == "" {
					name = "mcp"
				}
				return engine.ParsedLine{
					Event:  &engine.Event{Kind: "cmd", ToolName: name, Text: "调用 MCP 工具: " + name},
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
				return engine.ParsedLine{
					Event: &engine.Event{Kind: "todo", Text: fmt.Sprintf("Codex 更新任务清单（%d 项）", len(todos))},
					Todos: todos,
				}
			}
		}
	}
	return engine.ParsedLine{}
}
