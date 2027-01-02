// Package agent 提供基于统一 Thin Harness 的 AI 自主部署 Profile：
// 部署代理通过编写并实测参数化 POSIX sh 部署脚本完成首次探索与故障自愈，
// 验证通过后沉淀为项目级可复用部署脚本，同时在工具层收回业务源码写权限并守住防误删与密钥脱敏底线。
package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/engine/builtin"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/timeutil"
)

const (
	deployMaxCmdTimeoutSec   = 600
	deployCmdOutputHeadLines = 30
	deployCmdOutputTailLines = 90
)

// DeployScriptStore 定义部署代理读写项目级部署脚本（部署经验）所需的最小存储契约。
type DeployScriptStore interface {
	GetProjectDeployScript(ctx context.Context, orgID, projectID, deployTargetID, provider string) (*domain.ProjectDeployScript, error)
	UpsertProjectDeployScript(ctx context.Context, ds domain.ProjectDeployScript) (domain.ProjectDeployScript, error)
}

// DeployAgentRequest 描述一次交由统一 Thin Harness 自主控制执行的部署请求。
type DeployAgentRequest struct {
	OrganizationID       string
	ProjectID            string
	ProjectName          string
	ProjectSlug          string
	Environment          string
	DeployTargetID       string
	VersionTag           string
	Provider             string // docker_local | docker_ssh
	WorkDir              string
	Repositories         []domain.ProjectRepository
	Network              string
	EnvVars              map[string]string
	RedactSecrets        []string
	DeployNotes          string
	PreviousScriptError  string // 快路径脚本执行失败转交 AI 自愈时的错误摘要
	SSHHost              string
	SSHPort              string
	SSHUser              string
	SSHKey               string
	Instruction          string        // 审批/提问恢复或追改指令
	ResumeMessages       []llm.Message // 若从挂起的部署 AgentSession 续跑，传入历史消息
	LastActivityAt       time.Time     // 可选：会话检查点上次活跃时间，用于冷缓存恢复微压缩
	Timeout              time.Duration
	MaxTotalTokens       int64  // 可选部署阶段 Token 预算上限，<=0 时默认 2,000,000
	PromptCacheKey       string // 可选稳定缓存路由键
	SteerProvider        harness.SteerProvider
	OnTodosUpdate        func([]domain.AgentTodo)
	OnTurnComplete       func(turn int, toolCalls int, msgs []llm.Message, totalIn, totalOut, lastIn int64)
	DeployScriptStore    DeployScriptStore
	LLMRequest           llm.ChatRequest
	CompactionLLMRequest *llm.ChatRequest
	OnEvent              func(Event)
}

// DeployAgentResult 记录 AI 自主部署的最终结论、挂起状态、Token 用量与真实访问信息。
type DeployAgentResult struct {
	Success          bool
	AccessURL        string
	HostPort         int
	ScriptSaved      bool
	Summary          string
	CompactedSummary string
	FailureReason    string
	Messages         []llm.Message
	Rounds           int
	ToolCalls        int
	TokenInput       int64
	TokenOutput      int64
	LastInputTokens  int64
	StopReason       string // completed | tool_stop | suspended | canceled | timeout
	SuspendKind      string // approval | question
	SuspendData      map[string]any
	DurationMS       int64
}

// deployScriptRuntimeState 在单次部署会话内追踪最近一次实测通过的脚本与保存状态，
// 确保只能固化已经过真实执行验证的部署脚本。
type deployScriptRuntimeState struct {
	mu               sync.Mutex
	lastPassedScript string
	lastAccessURL    string
	lastHostPort     int
	scriptSaved      bool
}

// DeployAgent 封装运行在统一 Thin Harness 上的 Deploy Profile。
type DeployAgent struct {
	runner *harness.Runner
}

// NewDeployAgent 创建基于统一 Harness 的 AI 部署代理。
func NewDeployAgent(gw *llm.Gateway) *DeployAgent {
	return &DeployAgent{
		runner: harness.NewRunner(gw),
	}
}

// Execute 通过统一 Thin Harness 执行脚本化自主部署、排错重试与健康验证，支持挂起确认与会话续跑。
func (d *DeployAgent) Execute(ctx context.Context, req DeployAgentRequest) (*DeployAgentResult, error) {
	start := time.Now()
	emit := func(ev Event) {
		if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
			req.OnEvent(ev)
		}
	}

	var sshRunner *deploy.SSHRunner
	if req.Provider == "docker_ssh" {
		var err error
		sshRunner, err = deploy.NewSSHRunner(req.SSHHost, req.SSHPort, req.SSHUser, req.SSHKey)
		if err != nil {
			return nil, err
		}
		defer sshRunner.Close()
	}

	targetDesc := "本机环境 (docker_local)"
	hostDisplay := "127.0.0.1"
	if req.Provider == "docker_ssh" && sshRunner != nil {
		hostDisplay = sshRunner.HostOnly()
		targetDesc = fmt.Sprintf("远程 SSH 服务器 %s（对外宿主机地址 %s）", sshRunner.Target(), hostDisplay)
	}

	// 将待发布工作区包装为严格只读适配器，仅复用只读查看原语（read_file/find_files/grep_search），
	// 明确收回业务代码编辑与写入权限（排除 edit_file/write_file/apply_patch/run_command）。
	wsSbx := newDeployWorkspaceFS(req.WorkDir)
	wsState := builtin.NewCodingToolState()
	baseTools := builtin.BuildCodingToolRegistry(wsSbx, deployWorkspaceFSName, wsState)
	tools := baseTools.CloneExcluding("run_command", "edit_file", "write_file", "apply_patch")

	// 注册 Deploy Profile 专属原语：read_deploy_script / run_deploy_script / save_deploy_script / run_target_cmd / finish_deploy。
	// 部署阶段不再挂载通用开发记忆工具，确保项目部署脚本是部署经验的唯一权威载体。
	var finalOutcome atomic.Pointer[DeployAgentResult]
	scriptState := &deployScriptRuntimeState{}
	registerDeployTools(tools, req, sshRunner, scriptState, &finalOutcome)

	sysPrompt := buildDeploySystemPrompt(req, targetDesc, hostDisplay)
	deployLLM := req.LLMRequest
	if strings.TrimSpace(req.PromptCacheKey) != "" && strings.TrimSpace(deployLLM.PromptCacheKey) == "" {
		deployLLM.PromptCacheKey = strings.TrimSpace(req.PromptCacheKey)
	}
	maxTokens := req.MaxTotalTokens
	if maxTokens <= 0 {
		maxTokens = 2_000_000
	}
	var todosMu sync.Mutex
	var latestTodos []domain.AgentTodo
	harness.RegisterCollabTools(tools, harness.CollabOptions{
		Runner:               d.runner,
		ParentAgentID:        "main",
		CurrentDepth:         0,
		BaseLLMRequest:       deployLLM,
		CompactionLLMRequest: req.CompactionLLMRequest,
		ParentMaxTokens:      maxTokens,
		BaseSystemHint:       fmt.Sprintf("部署目标：%s，只读发布源码目录：%s", targetDesc, req.WorkDir),
		OnTodosUpdate: func(todos []domain.AgentTodo) {
			todosMu.Lock()
			latestTodos = append([]domain.AgentTodo(nil), todos...)
			todosMu.Unlock()
			if req.OnTodosUpdate != nil {
				req.OnTodosUpdate(todos)
			}
		},
	})

	stateAnchorProvider := func() string {
		todosMu.Lock()
		todosSnap := append([]domain.AgentTodo(nil), latestTodos...)
		todosMu.Unlock()
		if len(todosSnap) == 0 {
			return ""
		}
		var sb strings.Builder
		sb.WriteString("当前部署任务清单（TodoList）：\n")
		for _, td := range todosSnap {
			fmt.Fprintf(&sb, "- [%s] %s\n", td.Status, td.Title)
		}
		return strings.TrimSpace(sb.String())
	}

	var initialMsgs []llm.Message
	if len(req.ResumeMessages) > 0 {
		initialMsgs = append(initialMsgs, req.ResumeMessages...)
		if ins := strings.TrimSpace(req.Instruction); ins != "" {
			initialMsgs = append(initialMsgs, llm.Message{Role: "user", Content: ins})
		}
	} else {
		userMsg := fmt.Sprintf("请通过可复用的部署脚本将项目 %s（版本 %s）部署到 %s，完成真实健康验证并沉淀该项目的部署脚本。", req.ProjectName, req.VersionTag, targetDesc)
		if prevErr := strings.TrimSpace(req.PreviousScriptError); prevErr != "" {
			userMsg += "\n\n上次已沉淀部署脚本直接执行失败，报错信息如下，请读取现有脚本排错修复后重新验证并更新：\n" + prevErr
		}
		if ins := strings.TrimSpace(req.Instruction); ins != "" {
			userMsg += "\n附加指令：" + ins
		}
		initialMsgs = []llm.Message{{Role: "user", Content: userMsg}}
	}

	emit(Event{Kind: "ai", Text: fmt.Sprintf("统一 Thin Harness 部署代理已启动（模型：%s），正在通过脚本化流程接管发布...", deployLLM.Model)})

	runRes, err := d.runner.Run(ctx, harness.RunRequest{
		AgentID:              "main",
		ContextWindowTokens:  llm.ResolveContextWindowTokens(deployLLM.Model),
		LLMRequest:           deployLLM,
		CompactionLLMRequest: req.CompactionLLMRequest,
		SystemPrompt:         sysPrompt,
		Messages:             initialMsgs,
		LastActivityAt:       req.LastActivityAt,
		Tools:                tools,
		Timeout:              req.Timeout,
		MaxTotalTokens:       maxTokens,
		SteerProvider:        req.SteerProvider,
		StateAnchorProvider:  stateAnchorProvider,
		PostCompactRestoreProvider: func() string {
			return wsState.BuildPostCompactRestore(ctx, wsSbx, deployWorkspaceFSName)
		},
		OnTurnComplete: req.OnTurnComplete,
		OnEvent: func(ev harness.Event) {
			emit(Event{
				Kind:          ev.Kind,
				Text:          ev.Text,
				AgentID:       ev.AgentID,
				ParentAgentID: ev.ParentAgentID,
				ToolName:      ev.ToolName,
				Meta:          ev.Meta,
			})
		},
	})

	durMS := time.Since(start).Milliseconds()
	var totalIn, totalOut, lastIn int64
	var turns, toolCalls int
	var msgs []llm.Message
	var compactedSummary, stopReason, suspendKind string
	var suspendData map[string]any
	if runRes != nil {
		totalIn = runRes.TokenInput
		totalOut = runRes.TokenOutput
		lastIn = runRes.LastInputTokens
		turns = runRes.Turns
		toolCalls = runRes.ToolCalls
		msgs = runRes.Messages
		compactedSummary = runRes.CompactedSummary
		stopReason = runRes.StopReason
		suspendKind = runRes.SuspendKind
		suspendData = runRes.SuspendData
	}

	if err != nil {
		return &DeployAgentResult{
			Success:          false,
			FailureReason:    err.Error(),
			Messages:         msgs,
			CompactedSummary: compactedSummary,
			Rounds:           turns,
			ToolCalls:        toolCalls,
			TokenInput:       totalIn,
			TokenOutput:      totalOut,
			LastInputTokens:  lastIn,
			StopReason:       stopReason,
			DurationMS:       durMS,
		}, err
	}

	// 若模型通过 ask_user / request_plan_review 主动挂起等待人工确认，透传挂起状态由上层持久化恢复。
	if stopReason == "suspended" {
		return &DeployAgentResult{
			Success:          false,
			Summary:          "部署代理已挂起，等待人工确认或回复后继续",
			CompactedSummary: compactedSummary,
			Messages:         msgs,
			Rounds:           turns,
			ToolCalls:        toolCalls,
			TokenInput:       totalIn,
			TokenOutput:      totalOut,
			LastInputTokens:  lastIn,
			StopReason:       "suspended",
			SuspendKind:      suspendKind,
			SuspendData:      suspendData,
			DurationMS:       durMS,
		}, nil
	}

	if outcome := finalOutcome.Load(); outcome != nil {
		outcome.Messages = msgs
		outcome.CompactedSummary = compactedSummary
		outcome.Rounds = turns
		outcome.ToolCalls = toolCalls
		outcome.TokenInput = totalIn
		outcome.TokenOutput = totalOut
		outcome.LastInputTokens = lastIn
		outcome.StopReason = stopReason
		outcome.DurationMS = durMS
		if !outcome.Success {
			if outcome.FailureReason == "" {
				outcome.FailureReason = outcome.Summary
			}
			if outcome.FailureReason == "" {
				outcome.FailureReason = "AI 判定当前环境无法完成部署"
			}
			return outcome, fmt.Errorf("%s", outcome.FailureReason)
		}
		return outcome, nil
	}

	// 若模型未显式调用 finish_deploy 而直接输出了总结，按失败或未确认处理以守住客观验收底线。
	summary := ""
	if runRes != nil {
		summary = strings.TrimSpace(runRes.Summary)
	}
	return &DeployAgentResult{
		Success:          false,
		Summary:          summary,
		CompactedSummary: compactedSummary,
		FailureReason:    "AI 部署代理结束循环但未调用 finish_deploy 确认健康探活结果",
		Messages:         msgs,
		Rounds:           turns,
		ToolCalls:        toolCalls,
		TokenInput:       totalIn,
		TokenOutput:      totalOut,
		LastInputTokens:  lastIn,
		StopReason:       stopReason,
		DurationMS:       durMS,
	}, fmt.Errorf("AI 部署代理未调用 finish_deploy 确认健康探活结果")
}

func registerDeployTools(
	reg *harness.Registry,
	req DeployAgentRequest,
	sshRunner *deploy.SSHRunner,
	scriptState *deployScriptRuntimeState,
	finalOutcome *atomic.Pointer[DeployAgentResult],
) {
	allSecrets := append([]string(nil), req.RedactSecrets...)
	if strings.TrimSpace(req.SSHKey) != "" {
		allSecrets = append(allSecrets, req.SSHKey)
	}

	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "read_deploy_script",
			Description: "读取当前项目与部署目标已沉淀的可复用部署脚本（项目部署经验）及注意事项；首次部署或尚未保存时返回空。",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		Execute: func(ctx context.Context, _ map[string]any, emit func(harness.Event)) harness.ToolResult {
			if req.DeployScriptStore == nil || strings.TrimSpace(req.DeployTargetID) == "" {
				return harness.ToolResult{Output: "当前部署目标未启用脚本持久化存储，尚无已保存的部署脚本。"}
			}
			ds, err := req.DeployScriptStore.GetProjectDeployScript(ctx, req.OrganizationID, req.ProjectID, req.DeployTargetID, req.Provider)
			if err != nil {
				return harness.ToolResult{Output: "error: 读取项目部署脚本失败: " + err.Error(), IsError: true}
			}
			if ds == nil || strings.TrimSpace(ds.Script) == "" {
				emit(harness.Event{Kind: "read", Text: "项目尚无已沉淀的部署脚本，需要首次编写并验证"})
				return harness.ToolResult{Output: "当前项目在该部署目标下尚无已保存的部署脚本（首次部署）。"}
			}
			emit(harness.Event{Kind: "read", Text: fmt.Sprintf("读取项目部署脚本（最近验证版本：%s，来源：%s）", ds.LastVersionTag, ds.UpdatedBy)})
			var sb strings.Builder
			fmt.Fprintf(&sb, "目标类型：%s\n修改来源：%s\n", ds.Provider, ds.UpdatedBy)
			if ds.LastVersionTag != "" {
				fmt.Fprintf(&sb, "最近验证版本：%s\n", ds.LastVersionTag)
			}
			if ds.LastVerifiedAt != nil {
				fmt.Fprintf(&sb, "最近验证时间：%s\n", timeutil.InLocal(*ds.LastVerifiedAt).Format(time.RFC3339))
			}
			if strings.TrimSpace(ds.Notes) != "" {
				fmt.Fprintf(&sb, "部署说明：\n%s\n", strings.TrimSpace(ds.Notes))
			}
			sb.WriteString("\n```sh\n")
			sb.WriteString(ds.Script)
			sb.WriteString("\n```")
			return harness.ToolResult{Output: sb.String()}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "run_deploy_script",
			Description: "使用平台统一执行引擎在目标环境真实执行参数化 POSIX sh 部署脚本（自动注入 PINE_* 环境变量与运行时项目环境变量，并在结束后自动清理临时构建目录）。部署必须通过本工具执行脚本完成。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"script"},
				"properties": map[string]any{
					"script":      map[string]any{"type": "string", "description": "完整的 POSIX sh 部署脚本正文（引用 PINE_WORK_DIR / PINE_BUILD_DIR / PINE_IMAGE_REF / PINE_CONTAINER_NAME / PINE_DOCKER_LABELS 等变量）"},
					"timeout_sec": map[string]any{"type": "integer", "description": "可选超时秒数（默认 300，上限 600）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			script := deploy.NormalizeScript(strArg(args, "script"))
			if script == "" {
				return harness.ToolResult{Output: "error: script 不能为空", IsError: true}
			}
			timeoutSec := intArg(args, "timeout_sec", 300)
			if timeoutSec <= 0 {
				timeoutSec = 300
			}
			timeoutSec = min(timeoutSec, deployMaxCmdTimeoutSec)

			emit(harness.Event{Kind: "cmd", Text: fmt.Sprintf("$ run_deploy_script (%d 字节，%s)", len(script), req.Provider)})
			res, err := deploy.RunDeployScript(ctx, deploy.ScriptRunRequest{
				OrganizationID: req.OrganizationID,
				ProjectName:    req.ProjectName,
				ProjectSlug:    req.ProjectSlug,
				Environment:    req.Environment,
				Provider:       req.Provider,
				VersionTag:     req.VersionTag,
				WorkDir:        req.WorkDir,
				Network:        req.Network,
				EnvVars:        req.EnvVars,
				RedactSecrets:  allSecrets,
				SSHRunner:      sshRunner,
				Script:         script,
				Timeout:        time.Duration(timeoutSec) * time.Second,
			})
			if err != nil {
				out := ""
				if res != nil {
					out = harness.TruncateLinesHeadTail(res.Output, deployCmdOutputHeadLines, deployCmdOutputTailLines)
				}
				emit(harness.Event{Kind: "err", Text: "部署脚本执行失败：" + harness.TruncateHeadTail(err.Error()+"\n"+out, 500)})
				return harness.ToolResult{
					Output:  fmt.Sprintf("error: %v\noutput:\n%s", err, out),
					IsError: true,
				}
			}

			scriptState.mu.Lock()
			scriptState.lastPassedScript = script
			if res.AccessURL != "" {
				scriptState.lastAccessURL = res.AccessURL
			}
			if res.HostPort > 0 {
				scriptState.lastHostPort = res.HostPort
			}
			scriptState.mu.Unlock()

			clipped := harness.TruncateLinesHeadTail(res.Output, deployCmdOutputHeadLines, deployCmdOutputTailLines)
			emit(harness.Event{Kind: "ok", Text: fmt.Sprintf("✓ 部署脚本执行成功（耗时 %dms，容器 %s）", res.DurationMS, res.ContainerName)})
			var sb strings.Builder
			fmt.Fprintf(&sb, "exit_code=0\ncontainer_name=%s\nimage_ref=%s\nduration_ms=%d\n", res.ContainerName, res.ImageRef, res.DurationMS)
			if res.AccessURL != "" {
				fmt.Fprintf(&sb, "access_url=%s\n", res.AccessURL)
			}
			if res.HostPort > 0 {
				fmt.Fprintf(&sb, "host_port=%d\n", res.HostPort)
			}
			sb.WriteString("output:\n")
			sb.WriteString(clipped)
			return harness.ToolResult{Output: sb.String()}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "save_deploy_script",
			Description: "将已通过 run_deploy_script 真实执行并完成健康验证的参数化部署脚本保存为本项目的部署经验，供后续常规发布直接 0 Token 确定性复用。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"script"},
				"properties": map[string]any{
					"script": map[string]any{"type": "string", "description": "与最近一次 run_deploy_script 验证通过完全一致的部署脚本正文"},
					"notes":  map[string]any{"type": "string", "description": "简明中文部署说明与环境注意事项（可选）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			script := deploy.NormalizeScript(strArg(args, "script"))
			notes := strings.TrimSpace(strArg(args, "notes"))
			if err := deploy.ValidateDeployScript(script, allSecrets); err != nil {
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}

			scriptState.mu.Lock()
			passed := scriptState.lastPassedScript
			scriptState.mu.Unlock()
			if passed == "" || passed != script {
				return harness.ToolResult{
					Output:  "error: 只能保存已经通过 run_deploy_script 真实执行成功的完全一致脚本；请先调用 run_deploy_script 验证当前脚本后再保存。",
					IsError: true,
				}
			}

			if req.DeployScriptStore == nil || strings.TrimSpace(req.DeployTargetID) == "" {
				scriptState.mu.Lock()
				scriptState.scriptSaved = true
				scriptState.mu.Unlock()
				return harness.ToolResult{Output: "ok: 脚本已通过验证（当前目标未挂载持久化存储，跳过落库）"}
			}

			now := time.Now()
			saved, err := req.DeployScriptStore.UpsertProjectDeployScript(ctx, domain.ProjectDeployScript{
				OrganizationID: req.OrganizationID,
				ProjectID:      req.ProjectID,
				DeployTargetID: req.DeployTargetID,
				Provider:       req.Provider,
				Script:         script,
				Notes:          notes,
				LastVerifiedAt: &now,
				LastVersionTag: req.VersionTag,
				UpdatedBy:      "ai",
			})
			if err != nil {
				return harness.ToolResult{Output: "error: 保存项目部署脚本失败: " + err.Error(), IsError: true}
			}
			scriptState.mu.Lock()
			scriptState.scriptSaved = true
			scriptState.mu.Unlock()
			emit(harness.Event{Kind: "ok", Text: fmt.Sprintf("✓ 已沉淀项目部署脚本（目标类型：%s，版本：%s）", saved.Provider, req.VersionTag)})
			return harness.ToolResult{Output: fmt.Sprintf("ok: 已保存项目部署脚本（id=%s），后续常规发布将优先直接执行该脚本。", saved.ID)}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "run_target_cmd",
			Description: "在部署目标主机（远程 SSH 或本机）执行轻量探查或验证命令（查看环境、容器状态、日志与健康探测）；正式构建与启动应编写脚本并通过 run_deploy_script 执行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"command"},
				"properties": map[string]any{
					"command":     map[string]any{"type": "string", "description": "要执行的 Shell 命令"},
					"timeout_sec": map[string]any{"type": "integer", "description": "可选超时秒数（默认 120，上限 600）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			command := strings.TrimSpace(strArg(args, "command"))
			if command == "" {
				return harness.ToolResult{Output: "error: command 不能为空", IsError: true}
			}
			if isDestructiveRootCmd(command) {
				return harness.ToolResult{Output: "error: 命中物理防误删保护，已拦截高危根路径破坏命令", IsError: true}
			}
			timeoutSec := intArg(args, "timeout_sec", 120)
			if timeoutSec <= 0 {
				timeoutSec = 120
			}
			timeoutSec = min(timeoutSec, deployMaxCmdTimeoutSec)

			emit(harness.Event{Kind: "cmd", Text: "$ " + redactSecrets(command, allSecrets)})
			cmdCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
			defer cancel()

			var out string
			var err error
			if sshRunner != nil {
				out, err = sshRunner.Run(cmdCtx, command)
			} else {
				var cmd *exec.Cmd
				if runtime.GOOS == "windows" {
					cmd = exec.CommandContext(cmdCtx, "powershell", "-NoProfile", "-Command", command)
				} else {
					cmd = exec.CommandContext(cmdCtx, "sh", "-c", command)
				}
				cmd.Dir = req.WorkDir
				var buf bytes.Buffer
				cmd.Stdout = &buf
				cmd.Stderr = &buf
				err = cmd.Run()
				out = strings.TrimSpace(buf.String())
			}

			cleanOut := redactSecrets(out, allSecrets)
			clipped := harness.TruncateLinesHeadTail(cleanOut, deployCmdOutputHeadLines, deployCmdOutputTailLines)
			if err != nil {
				emit(harness.Event{Kind: "info", Text: fmt.Sprintf("命令退出异常 (%v)：%s", err, harness.TruncateHeadTail(cleanOut, 500))})
				return harness.ToolResult{
					Output:  fmt.Sprintf("exit_error: %v\noutput:\n%s", err, clipped),
					IsError: true,
				}
			}
			if cleanOut != "" {
				emit(harness.Event{Kind: "info", Text: harness.TruncateHeadTail(cleanOut, 500)})
			}
			return harness.ToolResult{Output: "exit_code=0\noutput:\n" + clipped}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "finish_deploy",
			Description: "在通过 run_deploy_script 部署成功、完成真实健康验证并调用 save_deploy_script 沉淀脚本后，或确认存在无法绕过的环境障碍时调用此工具结束部署。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"success"},
				"properties": map[string]any{
					"success":        map[string]any{"type": "boolean", "description": "是否部署成功并通过健康验证"},
					"access_url":     map[string]any{"type": "string", "description": "部署成功后的真实访问地址"},
					"host_port":      map[string]any{"type": "integer", "description": "最终映射到宿主机的端口号"},
					"summary":        map[string]any{"type": "string", "description": "部署结果中文总结"},
					"failure_reason": map[string]any{"type": "string", "description": "若失败，填写明确失败原因"},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			success, _ := args["success"].(bool)
			accessURL := strings.TrimSpace(strArg(args, "access_url"))
			summary := strings.TrimSpace(strArg(args, "summary"))
			failReason := strings.TrimSpace(strArg(args, "failure_reason"))
			hostPort := intArg(args, "host_port", 0)

			scriptState.mu.Lock()
			saved := scriptState.scriptSaved
			lastURL := scriptState.lastAccessURL
			lastPort := scriptState.lastHostPort
			scriptState.mu.Unlock()

			if success && req.DeployScriptStore != nil && strings.TrimSpace(req.DeployTargetID) != "" && !saved {
				return harness.ToolResult{
					Output:  "error: 尚未将已验证通过的部署脚本沉淀为项目部署经验。请确保通过 run_deploy_script 跑通部署并调用 save_deploy_script 保存后，再调用 finish_deploy。",
					IsError: true,
				}
			}
			if accessURL == "" {
				accessURL = lastURL
			}
			if hostPort <= 0 {
				hostPort = lastPort
			}

			res := &DeployAgentResult{
				Success:       success,
				AccessURL:     accessURL,
				HostPort:      hostPort,
				ScriptSaved:   saved,
				Summary:       summary,
				FailureReason: failReason,
			}
			if success {
				if res.Summary == "" {
					res.Summary = fmt.Sprintf("AI 已通过项目部署脚本完成发布并验证健康（%s）", res.AccessURL)
				}
				emit(harness.Event{Kind: "ok", Text: "✓ " + res.Summary})
			} else {
				emit(harness.Event{Kind: "err", Text: "部署未完成：" + failReason})
			}
			finalOutcome.Store(res)
			return harness.ToolResult{
				Output:     "ok: 已记录最终部署结论",
				StopLoop:   true,
				StopReason: "tool_stop",
				Summary:    res.Summary,
			}
		},
	})
}

func buildDeploySystemPrompt(req DeployAgentRequest, targetDesc, hostDisplay string) string {
	notesBlock := "无。"
	if strings.TrimSpace(req.DeployNotes) != "" {
		notesBlock = strings.TrimSpace(req.DeployNotes)
	}
	var reposBlock strings.Builder
	if len(req.Repositories) > 0 {
		reposBlock.WriteString("\n- 工作区仓库子目录：\n")
		for _, r := range req.Repositories {
			fmt.Fprintf(&reposBlock, "  - %s/ -> %s\n", r.MountPath, r.RepoURL)
		}
	}
	envKind := strings.TrimSpace(req.Environment)
	if envKind == "" {
		envKind = "production"
	}
	containerName := deploy.LocalContainerName(req.OrganizationID, req.ProjectSlug, envKind)
	imageRef := deploy.ImageRef(req.OrganizationID, req.ProjectSlug, req.VersionTag)
	runtimeEnvFact := ""
	if (req.Provider == "" || req.Provider == "docker_local") && isRunningInLinuxContainer() {
		runtimeEnvFact = "\n- 执行环境事实：当前命令与脚本运行在 Linux 容器内（挂载宿主机 Docker Socket），容器内无法直连宿主机 127.0.0.1 映射端口；健康探活可直接采用容器内探测或容器 IP 访问。"
	}

	return fmt.Sprintf(`你是研发平台内的自治部署工程师，运行在统一 Thin Harness 上。你的唯一职责是将平台已拉取到只读工作区的待发布版本，通过编写并实测可复用的参数化 POSIX sh 部署脚本可靠部署到目标环境，完成基础健康验证并沉淀该脚本供后续常规发布直接确定性复用。

【客观信息】
- 项目：%s（标识：%s，环境：%s，版本：%s）
- 部署目标：%s%s%s
- 工作区源码为只读不可变发布快照（已通过验收并完成合并与打标）。
- 规范容器名：%s；规范镜像名：%s
- run_deploy_script 执行脚本时由平台统一注入的标准环境变量（脚本必须引用这些变量，严禁硬编码版本号、临时路径或明文密钥）：
  - PINE_ORG_ID：当前组织 ID
  - PINE_PROJECT_SLUG：当前项目标识
  - PINE_WORK_DIR：本次只读发布源码目录（当前工作目录）
  - PINE_BUILD_DIR：本次专属临时构建目录（用于生成 Dockerfile 等临时构建文件，结束后由平台自动清理）
  - PINE_VERSION_TAG：发布版本号
  - PINE_IMAGE_REF：规范镜像名（用于 docker build -t "$PINE_IMAGE_REF" 与一键回滚）
  - PINE_CONTAINER_NAME：规范单活容器名（用于替换同项目旧实例）
  - PINE_DOCKER_LABELS：平台受管归属标签（--label pine.managed=true --label pine.deploy=true --label pine.organization_id=... --label pine.project_slug=...）
  - PINE_NETWORK：若项目配置了托管存储，则为专属 Docker 网络名（非空时加入 --network "$PINE_NETWORK"）
  - PINE_HOST_DISPLAY：目标宿主机对外地址（%s）
  - PINE_OUTPUT_FILE：可选输出文件路径（也可在标准输出打印 PINE_ACCESS_URL=... 与 PINE_HOST_PORT=...）
  - 项目自身配置的环境变量与托管存储连接变量已直接注入执行进程环境
- 用户部署说明：
%s

【期望目标】
- 专注脚本化部署：先用 read_deploy_script 查看该项目是否已有部署脚本；直接基于工作区现有发布代码编写或修复可复用的 POSIX sh 脚本（set -eu 兼容），不核查业务需求范围、不比对历史需求或分支差异、不修改任何业务源码。
- 同项目单活替换：脚本中通过 "$PINE_CONTAINER_NAME" 与 "$PINE_DOCKER_LABELS" 构建并替换当前项目的运行实例；清理本项目旧部署容器时必须同时匹配 label pine.deploy=true、pine.organization_id="$PINE_ORG_ID" 与 pine.project_slug="$PINE_PROJECT_SLUG"，确保同一项目只保留最新部署实例且绝不误删托管存储/沙箱容器、其他项目或平台自身容器。
- 健康验证聚焦存活：部署脚本只验证服务进程存活与基础健康可达性（如容器 healthy 状态、健康检查端点或监听端口响应），不将易变的业务接口返回细节或具体业务断言写死在长期复用的部署脚本中。
- 先实测再固化：通过 run_deploy_script 真实执行部署脚本并完成基础健康验证后，直接调用 save_deploy_script 沉淀为本项目部署脚本并调用 finish_deploy 结束（避免多余等待与重复复核）；遇高风险操作或缺失外部凭据时通过 ask_user 或 request_plan_review 请求用户确认。
- 运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），便于用户实时理解部署进展。
- 完成后调用 finish_deploy(success=true, access_url="http://%s:<端口或路径>", host_port=<端口>, summary="简明中文总结")；若存在无法绕过的环境障碍，则调用 finish_deploy(success=false, failure_reason="明确原因")。`,
		req.ProjectName, req.ProjectSlug, envKind, req.VersionTag,
		targetDesc, reposBlock.String(), runtimeEnvFact,
		containerName, imageRef, hostDisplay,
		notesBlock, hostDisplay,
	)
}

func isRunningInLinuxContainer() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	return false
}

func isDestructiveRootCmd(command string) bool {
	low := strings.ToLower(strings.Join(strings.Fields(command), " "))
	return strings.Contains(low, "rm -rf / ") ||
		strings.HasSuffix(low, "rm -rf /") ||
		strings.Contains(low, "rm -rf /*") ||
		strings.Contains(low, "mkfs.") ||
		strings.Contains(low, "dd if=/dev/zero of=/dev/")
}

func redactSecrets(text string, secrets []string) string {
	out := text
	for _, sec := range secrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 6 {
			out = strings.ReplaceAll(out, s, "***REDACTED***")
		}
	}
	return out
}
