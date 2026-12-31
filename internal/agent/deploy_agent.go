// Package agent 提供基于统一 Thin Harness 的 AI 自主部署 Profile：
// 复用内核级无固定轮次循环、物理兜底压缩、协作原语（update_plan/ask_user/request_plan_review/spawn_subagent）、
// 实时纠偏与完整 Token 统计，同时在工具层守住防误删与密钥脱敏底线。
package agent

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pine/internal/agent/harness"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/llm"
)

// DeployAgentRequest 描述一次交由统一 Thin Harness 自主控制执行的部署请求。
type DeployAgentRequest struct {
	ProjectName          string
	ProjectSlug          string
	VersionTag           string
	Provider             string // docker_ssh | docker_local
	WorkDir              string
	Repositories         []domain.ProjectRepository
	DeployNotes          string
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
	OrganizationID       string
	ProjectID            string
	MemoryIndex          string
	MemoryStore          MemoryStore
	LLMRequest           llm.ChatRequest
	CompactionLLMRequest *llm.ChatRequest
	OnEvent              func(Event)
}

// DeployAgentResult 记录 AI 自主部署的最终结论、挂起状态、Token 用量与真实访问信息。
type DeployAgentResult struct {
	Success          bool
	AccessURL        string
	HostPort         int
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

// Execute 通过统一 Thin Harness 执行自主部署、排错重试与健康验证，支持挂起确认与会话续跑。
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

	remoteDir := fmt.Sprintf("/tmp/pine-deploy-%s", sanitizeDeployName(req.ProjectSlug))

	targetDesc := "本机环境 (docker_local)"
	hostDisplay := "127.0.0.1"
	if req.Provider == "docker_ssh" && sshRunner != nil {
		hostDisplay = sshRunner.HostOnly()
		targetDesc = fmt.Sprintf("远程 SSH 服务器 %s（对外宿主机地址 %s）", sshRunner.Target(), hostDisplay)
	}

	// 将待发布工作区包装为仅支持文件读写的适配器，复用 Coding Profile 的文件原语（read_file/edit_file/write_file/find_files/grep_search）。
	wsSbx := newDeployWorkspaceFS(req.WorkDir)
	wsState := newCodingToolState()
	baseTools := buildCodingToolRegistry(wsSbx, deployWorkspaceFSName, wsState)
	// 部署工作区不需要本地 run_command（统一由 run_target_cmd 明确区分目标宿主机执行）。
	tools := baseTools.CloneExcluding("run_command")

	// 注册 Deploy Profile 专属原语：upload_workspace / run_target_cmd / finish_deploy。
	var finalOutcome atomic.Pointer[DeployAgentResult]
	registerDeployTools(tools, req, sshRunner, remoteDir, &finalOutcome)
	if req.MemoryStore != nil {
		RegisterMemoryTools(tools, req.MemoryStore, MemoryToolOptions{
			OrganizationID: req.OrganizationID,
			ProjectID:      req.ProjectID,
			ReadOnly:       false,
			AllowOrgWrite:  false,
		})
	}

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
		BaseSystemHint:       fmt.Sprintf("部署目标：%s，本地工作区：%s", targetDesc, req.WorkDir),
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
		userMsg := fmt.Sprintf("请将项目 %s（版本 %s）部署到 %s，并完成真实健康验证。", req.ProjectName, req.VersionTag, targetDesc)
		if ins := strings.TrimSpace(req.Instruction); ins != "" {
			userMsg += "\n附加指令：" + ins
		}
		initialMsgs = []llm.Message{{Role: "user", Content: userMsg}}
	}

	emit(Event{Kind: "ai", Text: fmt.Sprintf("统一 Thin Harness 部署代理已启动（模型：%s），正在接管发布流程...", deployLLM.Model)})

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
			return wsState.fileCache.buildPostCompactRestore(ctx, wsSbx, deployWorkspaceFSName)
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
	defaultRemoteDir string,
	finalOutcome *atomic.Pointer[DeployAgentResult],
) {
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "upload_workspace",
			Description: "将本地待发布工作区（排除 .git）打包上传并解压到远程 SSH 服务器目录。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"remote_dir": map[string]any{
						"type":        "string",
						"description": "远端目标目录，留空则默认使用 " + defaultRemoteDir,
					},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			if sshRunner == nil {
				return harness.ToolResult{Output: "当前为本地部署模式，无需通过 SSH 上传，可直接在工作区 " + req.WorkDir + " 构建。"}
			}
			rdir := strings.TrimSpace(strArg(args, "remote_dir"))
			if rdir == "" {
				rdir = defaultRemoteDir
			}
			if rdir == "/" || rdir == "." || strings.Contains(rdir, "..") {
				return harness.ToolResult{Output: "error: 拒绝向不安全的远端目录上传: " + rdir, IsError: true}
			}
			emit(harness.Event{Kind: "cmd", Text: fmt.Sprintf("$ upload %s -> %s:%s", req.WorkDir, sshRunner.Target(), rdir)})
			upCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
			out, err := sshRunner.UploadDir(upCtx, req.WorkDir, rdir)
			if err != nil {
				msg := sanitizeDeployOutput(strings.TrimSpace(out), req.SSHKey)
				if msg == "" {
					msg = sanitizeDeployOutput(err.Error(), req.SSHKey)
				}
				emit(harness.Event{Kind: "err", Text: "上传失败: " + harness.TruncateHeadTail(msg, 400)})
				return harness.ToolResult{Output: "error: 上传失败: " + harness.TruncateHeadTail(msg, 2000), IsError: true}
			}
			emit(harness.Event{Kind: "ok", Text: "✓ 已上传发布目录至 " + rdir})
			return harness.ToolResult{Output: "ok: 上传成功，远端目录为 " + rdir}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "run_target_cmd",
			Description: "在部署目标主机（远程 SSH 或本机）执行 Shell 命令，用于检查端口、构建镜像、启动容器、查看日志与健康验证。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"command"},
				"properties": map[string]any{
					"command":     map[string]any{"type": "string", "description": "要执行的 Shell 命令"},
					"timeout_sec": map[string]any{"type": "integer", "description": "可选超时秒数（默认 180，上限 600）"},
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
			timeoutSec := intArg(args, "timeout_sec", 180)
			if timeoutSec <= 0 {
				timeoutSec = 180
			}
			timeoutSec = min(timeoutSec, maxCmdTimeoutSec)

			emit(harness.Event{Kind: "cmd", Text: "$ " + sanitizeDeployOutput(command, req.SSHKey)})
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

			cleanOut := sanitizeDeployOutput(out, req.SSHKey)
			clipped := harness.TruncateLinesHeadTail(cleanOut, cmdOutputHeadLines, cmdOutputTailLines)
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
			Description: "在部署成功并完成真实健康验证，或确认存在无法绕过的环境障碍时调用此工具结束部署。",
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

			res := &DeployAgentResult{
				Success:       success,
				AccessURL:     accessURL,
				HostPort:      hostPort,
				Summary:       summary,
				FailureReason: failReason,
			}
			if success {
				if res.Summary == "" {
					res.Summary = fmt.Sprintf("AI 已完成部署并验证健康（%s）", res.AccessURL)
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
	base := fmt.Sprintf(`你是研发平台内的自治部署工程师，运行在统一 Thin Harness 上。你的目标是把已通过验收的项目可靠地部署到目标环境，并完成真实可访问性验证。

【客观信息】
- 项目：%s（标识：%s，版本：%s）
- 部署目标：%s%s
- 用户部署说明：
%s

【期望目标】
- 自主决定发布方式并完成部署，确保服务真实健康可访问；遇高风险操作或缺失必要外部凭据时，通过 ask_user 或 request_plan_review 请求用户确认。
- 运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），便于用户实时理解部署进展。
- 验证服务健康可访问后调用 finish_deploy(success=true, access_url="http://%s:<端口或路径>", host_port=<端口>, summary="简明中文总结")；若存在无法绕过的环境障碍，则调用 finish_deploy(success=false, failure_reason="明确原因")。`,
		req.ProjectName, req.ProjectSlug, req.VersionTag,
		targetDesc, reposBlock.String(), notesBlock, hostDisplay,
	)
	if req.MemoryStore != nil || strings.TrimSpace(req.MemoryIndex) != "" {
		base += "\n" + FormatMemoryPromptSection(req.MemoryIndex, false)
	}
	return base
}

func isDestructiveRootCmd(command string) bool {
	low := strings.ToLower(strings.Join(strings.Fields(command), " "))
	return strings.Contains(low, "rm -rf / ") ||
		strings.HasSuffix(low, "rm -rf /") ||
		strings.Contains(low, "rm -rf /*") ||
		strings.Contains(low, "mkfs.") ||
		strings.Contains(low, "dd if=/dev/zero of=/dev/")
}

func sanitizeDeployOutput(text, secret string) string {
	if secret != "" && len(secret) >= 6 {
		text = strings.ReplaceAll(text, secret, "***REDACTED***")
	}
	return text
}

func sanitizeDeployName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "app"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
