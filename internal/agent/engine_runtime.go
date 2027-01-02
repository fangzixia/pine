package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/antigravity"
	"pine/internal/engine/builtin"
	"pine/internal/engine/builtin/harness"
	"pine/internal/engine/codebuddy"
	"pine/internal/engine/codex"
	"pine/internal/engine/cursor"
	"pine/internal/llm"
	"pine/internal/sandbox"
)

type systemEngineRunOpts struct {
	Prompt          string
	ReadOnly        bool
	Timeout         time.Duration
	SteerProvider   harness.SteerProvider
	OnEvent         func(Event)
	OnTodosUpdate   func([]domain.AgentTodo)
	ResumeSessionID string
	SystemAppendix  string
	Attachments     []engine.AttachmentFile
	Builtin         *builtin.RunSpec
}

// newSystemEngineRegistry 构造包含全部五大平级系统 AI 引擎驱动的注册表
// （Pine 自研内置 Harness + Codex + Antigravity + CodeBuddy Code + Cursor），无包级全局状态或 init 副作用。
func newSystemEngineRegistry() *engine.Registry {
	return engine.NewRegistry(
		builtin.New(),
		codex.New(),
		antigravity.New(),
		codebuddy.New(),
		cursor.New(),
	)
}

// runSystemEngine 通过统一五引擎注册表在隔离沙箱中执行当前选定的系统 AI 引擎，
// 支撑需求分析（只读）、编码开发（读写）、合并冲突与独立验收（只读）全阶段，并统一贯通实时 SteerProvider。
func runSystemEngine(
	ctx context.Context,
	gw *llm.Gateway,
	sbx sandbox.Provider,
	sandboxID string,
	cfg engine.Config,
	opts systemEngineRunOpts,
) (*engine.RunResult, error) {
	var onEvent func(engine.Event)
	if opts.OnEvent != nil {
		onEvent = func(ev engine.Event) {
			opts.OnEvent(Event{
				Kind:          ev.Kind,
				ToolName:      ev.ToolName,
				Text:          ev.Text,
				AgentID:       ev.AgentID,
				ParentAgentID: ev.ParentAgentID,
				Meta:          ev.Meta,
			})
		}
	}
	var steerFn engine.SteerProvider
	if opts.SteerProvider != nil {
		steerFn = engine.SteerProvider(opts.SteerProvider)
	}
	var builtinSpec any
	if opts.Builtin != nil {
		builtinSpec = opts.Builtin
	}
	return newSystemEngineRegistry().Run(ctx, gw, sbx, sandboxID, cfg, engine.RunOpts{
		Prompt:          opts.Prompt,
		ReadOnly:        opts.ReadOnly,
		Timeout:         opts.Timeout,
		SteerProvider:   steerFn,
		OnEvent:         onEvent,
		OnTodosUpdate:   opts.OnTodosUpdate,
		ResumeSessionID: opts.ResumeSessionID,
		SystemAppendix:  opts.SystemAppendix,
		Attachments:     opts.Attachments,
		Builtin:         builtinSpec,
	})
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
	for _, candidate := range slices.Backward(candidates) {
		if json.Unmarshal([]byte(candidate), dst) == nil {
			return nil
		}
	}
	return fmt.Errorf("未在引擎输出中解析到合法 JSON 结构（原文片段：%s）", engine.TruncateText(trimmed, 240))
}

// buildCodingTaskPrompt 构造以客观现实与目标结果为核心的编码任务上下文。
func buildCodingTaskPrompt(req ExecuteRequest) string {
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

func strArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func intArg(args map[string]any, key string, def int) int {
	if args == nil {
		return def
	}
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return def
	}
}
