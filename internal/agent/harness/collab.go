package harness

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"pine/internal/domain"
	"pine/internal/llm"
)

const (
	maxSubagentDepth       = 2
	subagentReadOnlyMaxDur = 3 * time.Minute
	subagentWritableMaxDur = 8 * time.Minute
	subagentDefaultTokens  = 600_000
)

// CollabOptions 配置 4 个内核级协作原语（update_plan / ask_user / request_plan_review / spawn_subagent）的回调与上下文。
type CollabOptions struct {
	Runner               *Runner
	ParentAgentID        string
	CurrentDepth         int
	BaseLLMRequest       llm.ChatRequest
	ReadOnlyLLMRequest   *llm.ChatRequest // 可选：只读探索子 Agent 路由至更轻量的 standard 档模型
	CompactionLLMRequest *llm.ChatRequest // 可选：子 Agent 上下文压缩使用的轻量模型
	BaseSystemHint       string
	ParentMaxTokens      int64 // 可选：父会话总 Token 预算，用于推算子 Agent 单次配额
	OnTodosUpdate        func([]domain.AgentTodo)
	OnSubagentUsage      func(tokIn, tokOut int64)
}

// RegisterCollabTools 将 4 个内核级协作原语注册到任意任务 Profile 的工具表中。
// 所有接入 Thin Harness 的任务（Coding、Deploy 及未来任务）均可直接复用。
func RegisterCollabTools(reg *Registry, opts CollabOptions) {
	if reg == nil {
		return
	}

	// 1. update_plan：结构化 TodoList 实时进度维护。
	reg.Register(Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "update_plan",
			Description: "实时维护当前任务的结构化子任务清单（TodoList）并同步展示给用户。每开始一个子任务时将其设为 in_progress，每完成一个子任务后必须立即调用本工具将其设为 done 并把下一项设为 in_progress，严禁等到整个任务结束时才一次性批量标记完成。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"todos"},
				"properties": map[string]any{
					"todos": map[string]any{
						"type":        "array",
						"description": "完整有序的子任务列表",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"title", "status"},
							"properties": map[string]any{
								"id":     map[string]any{"type": "string", "description": "可选子任务 ID"},
								"title":  map[string]any{"type": "string", "description": "简短中文任务标题"},
								"status": map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "done", "failed", "skipped"}},
								"note":   map[string]any{"type": "string", "description": "可选补充说明"},
							},
						},
					},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(Event)) ToolResult {
			rawList, _ := args["todos"].([]any)
			todos := make([]domain.AgentTodo, 0, len(rawList))
			doneCount := 0
			for i, item := range rawList {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				id, _ := m["id"].(string)
				if strings.TrimSpace(id) == "" {
					id = fmt.Sprintf("step-%d", i+1)
				}
				title, _ := m["title"].(string)
				status, _ := m["status"].(string)
				note, _ := m["note"].(string)
				if strings.TrimSpace(title) == "" {
					continue
				}
				if status == "" {
					status = "pending"
				}
				if status == "done" {
					doneCount++
				}
				todos = append(todos, domain.AgentTodo{
					ID:     id,
					Title:  strings.TrimSpace(title),
					Status: status,
					Note:   strings.TrimSpace(note),
				})
			}
			if opts.OnTodosUpdate != nil {
				opts.OnTodosUpdate(todos)
			}
			emit(Event{
				Kind: "todo",
				Text: fmt.Sprintf("已更新任务清单（%d/%d 已完成）", doneCount, len(todos)),
				Meta: map[string]any{"todos": todos},
			})
			return ToolResult{Output: fmt.Sprintf("ok: 已更新 %d 项任务清单（%d 已完成）", len(todos), doneCount)}
		},
	})

	// 2. ask_user：遇到关键歧义、缺少必要外部配置或高风险变更确认时挂起等待用户回复。
	reg.Register(Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "ask_user",
			Description: "当需求存在关键歧义、缺少用户自有的外部服务密钥，或即将执行高风险操作需要用户确认时调用此工具向用户提问并暂停等待答复；平台托管的代码仓库与 Git 凭据已由平台自动配置，禁止向用户索要。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"question"},
				"properties": map[string]any{
					"question": map[string]any{"type": "string", "description": "需要用户明确回答的中文问题"},
					"options": map[string]any{
						"type":        "array",
						"description": "可选建议选项列表，便于用户一键点击；每项应为 30 字以内的简短结论，详细背景放到 context 字段，避免超长选项撑破侧栏",
						"items":       map[string]any{"type": "string"},
					},
					"context": map[string]any{"type": "string", "description": "可选背景说明，帮助用户做决策"},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(Event)) ToolResult {
			question, _ := args["question"].(string)
			question = strings.TrimSpace(question)
			if question == "" {
				return ToolResult{Output: "error: question 不能为空", IsError: true}
			}
			ctxNote, _ := args["context"].(string)
			var options []string
			if rawOpts, ok := args["options"].([]any); ok {
				for _, o := range rawOpts {
					if s, ok := o.(string); ok && strings.TrimSpace(s) != "" {
						options = append(options, strings.TrimSpace(s))
					}
				}
			}
			data := map[string]any{
				"kind":     "question",
				"question": question,
				"options":  options,
				"context":  strings.TrimSpace(ctxNote),
			}
			emit(Event{
				Kind: "question",
				Text: "等待用户答复：" + question,
				Meta: data,
			})
			return ToolResult{
				Output:      "已向用户发起提问并挂起当前会话，等待用户回复后继续执行。",
				Suspend:     true,
				SuspendKind: "question",
				SuspendData: data,
			}
		},
	})

	// 3. request_plan_review：提交实施方案 Markdown 并挂起等待用户确认或调整。
	reg.Register(Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "request_plan_review",
			Description: "在复杂改造、架构变更或高风险部署前，提交结构化 Markdown 实施方案并挂起等待用户审批；用户确认或提出调整意见后将在当前会话无缝继续。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"plan_markdown"},
				"properties": map[string]any{
					"plan_title":    map[string]any{"type": "string", "description": "可选方案标题"},
					"plan_markdown": map[string]any{"type": "string", "description": "完整的 Markdown 实施方案（包含目标、改动范围、验证方式与风险点）"},
					"context":       map[string]any{"type": "string", "description": "可选补充说明"},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(Event)) ToolResult {
			planMD, _ := args["plan_markdown"].(string)
			planMD = strings.TrimSpace(planMD)
			if planMD == "" {
				return ToolResult{Output: "error: plan_markdown 不能为空", IsError: true}
			}
			title, _ := args["plan_title"].(string)
			if strings.TrimSpace(title) == "" {
				title = "实施方案待确认"
			}
			ctxNote, _ := args["context"].(string)
			data := map[string]any{
				"kind":          "approval",
				"plan_title":    strings.TrimSpace(title),
				"plan_markdown": planMD,
				"context":       strings.TrimSpace(ctxNote),
			}
			emit(Event{
				Kind: "plan",
				Text: "已提交实施方案《" + strings.TrimSpace(title) + "》，等待用户确认",
				Meta: data,
			})
			return ToolResult{
				Output:      "实施方案已提交，当前会话已挂起等待用户确认。",
				Suspend:     true,
				SuspendKind: "approval",
				SuspendData: data,
			}
		},
	})

	// 4. spawn_subagent：通用子 Agent 委派（仅 read_only=true 允许单轮并发，写权限子 Agent 严格串行避免同沙箱踩踏）。
	if opts.Runner != nil && opts.CurrentDepth < maxSubagentDepth {
		var seq atomic.Int32
		reg.Register(Tool{
			ReadOnly: false,
			CanParallel: func(args map[string]any) bool {
				ro, _ := args["read_only"].(bool)
				return ro
			},
			Def: llm.ToolDef{
				Name:        "spawn_subagent",
				Description: "派生一个拥有独立上下文的子 Agent 协同处理调研、代码分析或独立子模块实现，并在完成后返回精炼结果。只读调研子 Agent 支持单轮并发执行；写权限子 Agent 按序执行以保护工作区一致性。",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"role", "task"},
					"properties": map[string]any{
						"role":      map[string]any{"type": "string", "description": "自定义子 Agent 角色名，如 '认证模块调研'、'前端组件测试编写'"},
						"task":      map[string]any{"type": "string", "description": "清晰的任务目标、上下文范围与期望返回内容"},
						"read_only": map[string]any{"type": "boolean", "description": "是否仅授予只读工具（调研/代码分析建议 true，独立编码任务可设 false）"},
					},
				},
			},
			Execute: func(ctx context.Context, args map[string]any, emit func(Event)) ToolResult {
				role, _ := args["role"].(string)
				task, _ := args["task"].(string)
				readOnly, _ := args["read_only"].(bool)
				role = strings.TrimSpace(role)
				task = strings.TrimSpace(task)
				if role == "" || task == "" {
					return ToolResult{Output: "error: role 和 task 均不能为空", IsError: true}
				}

				subID := fmt.Sprintf("sub-%d", seq.Add(1))
				parentID := opts.ParentAgentID
				if parentID == "" {
					parentID = "main"
				}
				nextDepth := opts.CurrentDepth + 1

				emit(Event{
					Kind:          "subagent_start",
					Text:          fmt.Sprintf("派生子 Agent [%s]（read_only=%v）：%s", role, readOnly, TruncateHeadTail(task, 160)),
					AgentID:       subID,
					ParentAgentID: parentID,
					Meta: map[string]any{
						"role":      role,
						"read_only": readOnly,
					},
				})

				var childTools *Registry
				if readOnly {
					childTools = reg.FilterReadOnly()
				} else {
					childTools = reg.CloneExcluding("ask_user", "request_plan_review", "update_plan")
				}
				// 仅在已达最大递归深度时移除 spawn_subagent，保持 maxSubagentDepth 语义一致。
				if nextDepth >= maxSubagentDepth {
					childTools = childTools.CloneExcluding("spawn_subagent")
				}

				childSys := fmt.Sprintf("你是受主 Agent 委派的子 Agent，角色为「%s」。请专注完成交付给你的子任务，运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），并在最后输出精炼、准确的中文结论（包含关键文件路径、行号、变更或验证结果）。", role)
				if opts.BaseSystemHint != "" {
					childSys += "\n\n" + opts.BaseSystemHint
				}

				childLLM := opts.BaseLLMRequest
				if readOnly && opts.ReadOnlyLLMRequest != nil && opts.ReadOnlyLLMRequest.Model != "" {
					childLLM = *opts.ReadOnlyLLMRequest
				}
				if childLLM.PromptCacheKey != "" {
					childLLM.PromptCacheKey = childLLM.PromptCacheKey + ":" + subID
				}

				// 为子 Agent 分配独立的合理超时与 Token 配额，避免单个子任务耗尽整个父会话预算。
				subTimeout := subagentWritableMaxDur
				if readOnly {
					subTimeout = subagentReadOnlyMaxDur
				}
				if dl, hasDL := ctx.Deadline(); hasDL {
					rem := time.Until(dl)
					if rem > 30*time.Second {
						capDur := rem * 2 / 3
						if readOnly {
							capDur = rem / 2
						}
						subTimeout = min(subTimeout, max(30*time.Second, capDur))
					}
				}
				subMaxTokens := int64(subagentDefaultTokens)
				if opts.ParentMaxTokens > 0 {
					subMaxTokens = max(int64(200_000), opts.ParentMaxTokens/3)
				}

				subRes, err := opts.Runner.Run(ctx, RunRequest{
					AgentID:              subID,
					ParentAgentID:        parentID,
					Depth:                nextDepth,
					LLMRequest:           childLLM,
					CompactionLLMRequest: opts.CompactionLLMRequest,
					SystemPrompt:         childSys,
					Messages:             []llm.Message{{Role: "user", Content: task}},
					Tools:                childTools,
					Timeout:              subTimeout,
					MaxTotalTokens:       subMaxTokens,
					OnEvent:              emit,
				})
				if subRes != nil && opts.OnSubagentUsage != nil && (subRes.TokenInput > 0 || subRes.TokenOutput > 0) {
					opts.OnSubagentUsage(subRes.TokenInput, subRes.TokenOutput)
				}
				if err != nil {
					emit(Event{
						Kind:          "subagent_end",
						Text:          fmt.Sprintf("子 Agent [%s] 执行失败: %v", role, err),
						AgentID:       subID,
						ParentAgentID: parentID,
						Meta:          map[string]any{"role": role, "status": "failed"},
					})
					return ToolResult{Output: fmt.Sprintf("error: 子 Agent [%s] 失败: %v", role, err), IsError: true}
				}
				summary := strings.TrimSpace(subRes.Summary)
				if summary == "" {
					summary = fmt.Sprintf("子 Agent [%s] 已完成 %d 轮、%d 次工具调用。", role, subRes.Turns, subRes.ToolCalls)
				}
				emit(Event{
					Kind:          "subagent_end",
					Text:          fmt.Sprintf("✓ 子 Agent [%s] 已完成（%d 轮，%d 次工具调用）", role, subRes.Turns, subRes.ToolCalls),
					AgentID:       subID,
					ParentAgentID: parentID,
					Meta:          map[string]any{"role": role, "status": "completed", "turns": subRes.Turns, "tool_calls": subRes.ToolCalls},
				})
				return ToolResult{Output: fmt.Sprintf("[子 Agent %s 返回结果]\n%s", role, summary)}
			},
		})
	}
}
