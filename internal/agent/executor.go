// Package agent 定义双模式 AI 编码执行器（内置 Go Agent Runtime 多轮工具调用闭环与外部 Coding CLI 驱动）。
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
)

// Event 表示 Agent 执行过程中的一条流式事件。
type Event struct {
	Kind string `json:"kind"` // ai | read | search | edit | create | cmd | ok | err
	Text string `json:"text"`
}

// ExecuteRequest 描述一次需求开发或追改执行请求。
type ExecuteRequest struct {
	SandboxID        string
	AgentMode        string // builtin | cli
	CLIDriver        string // claude | codex | opencode
	Title            string
	Description      string
	Instruction      string
	CodingGuidelines string
	LLMRequest       llm.ChatRequest
	OnEvent          func(Event)
}

// ExecuteResult 记录本轮执行统计、变更文件明细与摘要。
type ExecuteResult struct {
	Summary     string
	ToolCalls   int
	Additions   int
	Deletions   int
	TokenInput  int64
	TokenOutput int64
	FileChanges []domain.FileChange
}

// Executor 定义 AI 编码执行器统一接口。
type Executor interface {
	Execute(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error)
}

// DualExecutor 依据项目或需求配置调度 Built-in Go Agent 或外部 Coding CLI。
type DualExecutor struct {
	gateway *llm.Gateway
}

// NewDualExecutor 创建双模式执行器。
func NewDualExecutor(gateway *llm.Gateway) *DualExecutor {
	return &DualExecutor{gateway: gateway}
}

func sandboxTools() []llm.ToolDef {
	return []llm.ToolDef{
		{
			Name:        "list_files",
			Description: "列出沙箱工作区内的文件列表",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{"type": "string", "description": "相对目录，默认 '.'"},
				},
			},
		},
		{
			Name:        "read_file",
			Description: "读取沙箱内指定文件的内容",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "相对工作区的文件路径"},
				},
			},
		},
		{
			Name:        "write_file",
			Description: "创建或覆写沙箱内的代码文件",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path", "content"},
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "相对工作区的文件路径"},
					"content": map[string]any{"type": "string", "description": "完整文件内容"},
				},
			},
		},
		{
			Name:        "run_command",
			Description: "在沙箱工作区内执行构建、测试或检查命令",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"command"},
				"properties": map[string]any{
					"command": map[string]any{"type": "string", "description": "要执行的 Shell 命令"},
				},
			},
		},
	}
}

// Execute 在隔离沙箱内执行编码与自测任务。
func (d *DualExecutor) Execute(ctx context.Context, sbx sandbox.Provider, req ExecuteRequest) (*ExecuteResult, error) {
	emit := func(kind, text string) {
		if req.OnEvent != nil {
			req.OnEvent(Event{Kind: kind, Text: text})
		}
	}

	if req.AgentMode == "cli" {
		driver := req.CLIDriver
		if driver == "" {
			driver = "claude"
		}
		emit("ai", fmt.Sprintf("调度外部 Coding CLI (%s) 在沙箱内执行任务", driver))
		prompt := strings.ReplaceAll(req.Title+"\n"+req.Instruction, `"`, `'`)
		res, err := sbx.Exec(ctx, req.SandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf(`%s -p "%s"`, driver, prompt),
		}, func(_, chunk string) {
			emit("cmd", strings.TrimSpace(chunk))
		})
		if err != nil {
			return nil, err
		}
		if res.ExitCode != 0 {
			return nil, fmt.Errorf("外部 CLI 执行失败 (exit=%d): %s", res.ExitCode, res.Stderr)
		}
		return &ExecuteResult{Summary: "外部 Coding CLI 已完成变更", ToolCalls: 1}, nil
	}

	// 内置 Go Agent Runtime：加载仓库规范、扫描目录，并通过多轮工具调用闭环读写沙箱文件与执行验证。
	emit("ai", "加载仓库 AGENTS.md 与项目 AI 编码规范")
	files, _ := sbx.ListFiles(ctx, req.SandboxID, ".")
	emit("read", fmt.Sprintf("已扫描沙箱工作区 %d 个文件", len(files)))

	chatReq := req.LLMRequest
	chatReq.Tools = sandboxTools()
	chatReq.Messages = append([]llm.Message{
		{
			Role:    "system",
			Content: "你是一名严谨的软件工程师，可以通过 list_files/read_file/write_file/run_command 工具在沙箱内直接读写代码并运行测试。请严格遵守项目规范：\n" + req.CodingGuidelines,
		},
		{
			Role:    "user",
			Content: fmt.Sprintf("需求：%s\n描述：%s\n本轮指令：%s\n当前文件数：%d", req.Title, req.Description, req.Instruction, len(files)),
		},
	}, chatReq.Messages...)

	result := &ExecuteResult{}
	changedMap := make(map[string]domain.FileChange)

	const maxTurns = 12
	for range maxTurns {
		resp, err := d.gateway.Chat(ctx, chatReq)
		if err != nil {
			emit("err", "调用大模型失败: "+err.Error())
			return nil, err
		}
		result.TokenInput += resp.TokenInput
		result.TokenOutput += resp.TokenOutput

		if len(resp.ToolCalls) == 0 {
			result.Summary = resp.Content
			if resp.Content != "" {
				emit("ai", resp.Content)
			}
			break
		}

		chatReq.Messages = append(chatReq.Messages, llm.Message{
			Role:      "assistant",
			Content:   resp.Content,
			ToolCalls: resp.ToolCalls,
		})

		for _, tc := range resp.ToolCalls {
			result.ToolCalls++
			outText := d.dispatchTool(ctx, sbx, req.SandboxID, tc, emit, changedMap)
			chatReq.Messages = append(chatReq.Messages, llm.Message{
				Role:       "tool",
				ToolCallID: tc.ID,
				Content:    outText,
			})
		}
	}

	for _, fc := range changedMap {
		result.Additions += fc.Additions
		result.Deletions += fc.Deletions
		result.FileChanges = append(result.FileChanges, fc)
	}
	if result.Summary == "" {
		result.Summary = fmt.Sprintf("已完成 %d 次工具调用，变更 %d 个文件", result.ToolCalls, len(result.FileChanges))
	}
	return result, nil
}

func (d *DualExecutor) dispatchTool(
	ctx context.Context,
	sbx sandbox.Provider,
	sandboxID string,
	tc llm.ToolCall,
	emit func(string, string),
	changed map[string]domain.FileChange,
) string {
	switch tc.Name {
	case "list_files":
		dir, _ := tc.Arguments["dir"].(string)
		if dir == "" {
			dir = "."
		}
		entries, err := sbx.ListFiles(ctx, sandboxID, dir)
		if err != nil {
			return "error: " + err.Error()
		}
		emit("search", fmt.Sprintf("列出目录 %s（%d 项）", dir, len(entries)))
		b, _ := json.Marshal(entries)
		return string(b)

	case "read_file":
		path, _ := tc.Arguments["path"].(string)
		data, err := sbx.ReadFile(ctx, sandboxID, path)
		if err != nil {
			return "error: " + err.Error()
		}
		emit("read", "读取文件 "+path)
		return string(data)

	case "write_file":
		path, _ := tc.Arguments["path"].(string)
		content, _ := tc.Arguments["content"].(string)
		prev, prevErr := sbx.ReadFile(ctx, sandboxID, path)
		changeType := "modified"
		delLines := 0
		if prevErr != nil {
			changeType = "added"
		} else {
			delLines = len(strings.Split(string(prev), "\n"))
		}
		if err := sbx.WriteFile(ctx, sandboxID, path, []byte(content)); err != nil {
			emit("err", fmt.Sprintf("写入 %s 失败: %v", path, err))
			return "error: " + err.Error()
		}
		addLines := len(strings.Split(content, "\n"))
		patch := buildSimplePatch(path, string(prev), content)
		changed[path] = domain.FileChange{
			Path:       path,
			ChangeType: changeType,
			Additions:  addLines,
			Deletions:  delLines,
			Patch:      patch,
			IsCorePath: domain.IsCorePath(path),
		}
		kind := "edit"
		if changeType == "added" {
			kind = "create"
		}
		emit(kind, fmt.Sprintf("%s (+%d -%d)", path, addLines, delLines))
		return fmt.Sprintf("ok: wrote %d bytes to %s", len(content), path)

	case "run_command":
		command, _ := tc.Arguments["command"].(string)
		emit("cmd", "$ "+command)
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: command}, nil)
		if err != nil {
			emit("err", "命令执行失败: "+err.Error())
			return "error: " + err.Error()
		}
		out := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
		if res.ExitCode == 0 {
			emit("ok", fmt.Sprintf("命令退出码 0（耗时 %s）", res.Duration.Round(1000000)))
		} else {
			emit("err", fmt.Sprintf("命令退出码 %d: %s", res.ExitCode, out))
		}
		return fmt.Sprintf("exit_code=%d\n%s", res.ExitCode, out)

	default:
		return "error: unknown tool " + tc.Name
	}
}

func buildSimplePatch(path, before, after string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n@@\n", path, path)
	if before != "" {
		for line := range strings.SplitSeq(before, "\n") {
			sb.WriteString("- " + line + "\n")
		}
	}
	for line := range strings.SplitSeq(after, "\n") {
		sb.WriteString("+ " + line + "\n")
	}
	return sb.String()
}
