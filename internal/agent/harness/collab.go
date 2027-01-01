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
	forkPlaceholderResult  = "Fork started — processing in subagent"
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

	// 4. spawn_subagent：通用子 Agent 委派（支持实时递归深度守卫、父预算实时闭环与缓存共享 Fork 模式）。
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
				Description: "派生子 Agent 协同处理调研、代码分析或独立子模块实现，并在完成后返回精炼结果。只读调研子 Agent 支持单轮并发执行；写权限子 Agent 按序执行以保护工作区一致性。若子任务需要复用当前已读上下文并共享服务端 Prompt Cache，可设 inherit_context=true。",
				Parameters: map[string]any{
					"type":     "object",
					"required": []string{"role", "task"},
					"properties": map[string]any{
						"role":            map[string]any{"type": "string", "description": "自定义子 Agent 角色名，如 '认证模块调研'、'前端组件测试编写'"},
						"task":            map[string]any{"type": "string", "description": "清晰的任务目标、上下文范围与期望返回内容"},
						"read_only":       map[string]any{"type": "boolean", "description": "是否仅授予只读工具（调研/代码分析建议 true，独立编码任务可设 false）"},
						"inherit_context": map[string]any{"type": "boolean", "description": "是否以缓存共享 Fork 模式继承父会话完整对话上下文（适合基于已读代码并行拆解调研，避免子 Agent 重复读文件）"},
					},
				},
			},
			Execute: func(ctx context.Context, args map[string]any, emit func(Event)) ToolResult {
				role, _ := args["role"].(string)
				task, _ := args["task"].(string)
				readOnly, _ := args["read_only"].(bool)
				inheritCtx, _ := args["inherit_context"].(bool)
				role = strings.TrimSpace(role)
				task = strings.TrimSpace(task)
				if role == "" || task == "" {
					return ToolResult{Output: "error: role 和 task 均不能为空", IsError: true}
				}

				// 从运行期 Context 动态读取真实递归深度与父级身份，杜绝闭包捕获 depth=0 导致无限递归。
				rt := runtimeContextFrom(ctx)
				curDepth := opts.CurrentDepth
				parentID := opts.ParentAgentID
				if rt != nil {
					curDepth = rt.depth
					if rt.agentID != "" {
						parentID = rt.agentID
					}
					if rt.isForkChild {
						return ToolResult{Output: "error: Fork 子 Agent 禁止继续派生子 Agent，请直接执行当前子任务", IsError: true}
					}
				}
				if parentID == "" {
					parentID = "main"
				}
				if curDepth >= maxSubagentDepth {
					return ToolResult{
						Output:  fmt.Sprintf("error: 已达到子 Agent 最大递归深度上限（%d），请直接完成当前子任务", maxSubagentDepth),
						IsError: true,
					}
				}

				subID := fmt.Sprintf("sub-%d", seq.Add(1))
				nextDepth := curDepth + 1

				modeTag := "isolated"
				if inheritCtx {
					modeTag = "fork"
				}
				emit(Event{
					Kind:          "subagent_start",
					Text:          fmt.Sprintf("派生子 Agent [%s]（read_only=%v, mode=%s, depth=%d）：%s", role, readOnly, modeTag, nextDepth, TruncateHeadTail(task, 160)),
					AgentID:       subID,
					ParentAgentID: parentID,
					Meta: map[string]any{
						"role":            role,
						"read_only":       readOnly,
						"inherit_context": inheritCtx,
						"depth":           nextDepth,
					},
				})

				var (
					childTools  *Registry
					childSys    string
					childMsgs   []llm.Message
					childLLM    = opts.BaseLLMRequest
					isForkChild bool
				)

				if inheritCtx && rt != nil && rt.forkSnapshot != nil {
					// 缓存共享 Fork 模式（对标 Claude Code forkSubagent.ts）：
					// 保留父级完全一致的系统提示、工具定义前缀、模型与 PromptCacheKey，并用统一占位 tool_result
					// 补齐当前轮次后追加子任务指令；运行时通过 isForkChild 拦截递归与挂起/写操作。
					parentSys, parentMsgs, parentReg := rt.forkSnapshot()
					isForkChild = true
					childSys = parentSys
					childTools = parentReg.Clone()
					childMsgs = buildForkedChildMessages(parentMsgs, role, task, readOnly)
				} else {
					if readOnly {
						childTools = reg.FilterReadOnly()
					} else {
						childTools = reg.CloneExcluding("ask_user", "request_plan_review", "update_plan", "memory_write", "memory_delete")
					}
					if nextDepth >= maxSubagentDepth {
						childTools = childTools.CloneExcluding("spawn_subagent")
					}
					childSys = fmt.Sprintf("你是受主 Agent 委派的子 Agent，角色为「%s」。请专注完成交付给你的子任务，运行时的思考、推理过程与过程说明统一使用中文（代码标识符、路径与命令除外），并在最后输出精炼、准确的中文结论（包含关键文件路径、行号、变更或验证结果）。", role)
					if opts.BaseSystemHint != "" {
						childSys += "\n\n" + opts.BaseSystemHint
					}
					childMsgs = []llm.Message{{Role: "user", Content: task}}
					if readOnly && opts.ReadOnlyLLMRequest != nil && opts.ReadOnlyLLMRequest.Model != "" {
						childLLM = *opts.ReadOnlyLLMRequest
					}
					if childLLM.PromptCacheKey != "" {
						childLLM.PromptCacheKey = childLLM.PromptCacheKey + ":" + subID
					}
				}

				// 为子 Agent 分配独立超时与单次配额，同时接入父级共享原子 Token 计数器实现预算闭环。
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

				var sharedBudget *sharedTokenBudget
				var persister ToolResultPersister
				var ctxWindow int64
				var canUseTool func(name string, args map[string]any) (bool, string)
				if rt != nil {
					sharedBudget = rt.sharedBudget
					persister = rt.toolResultPersister
					ctxWindow = rt.contextWindowTokens
					canUseTool = rt.canUseTool
				}

				subRes, err := opts.Runner.Run(ctx, RunRequest{
					AgentID:              subID,
					ParentAgentID:        parentID,
					Depth:                nextDepth,
					ContextWindowTokens:  ctxWindow,
					LLMRequest:           childLLM,
					CompactionLLMRequest: opts.CompactionLLMRequest,
					SystemPrompt:         childSys,
					Messages:             childMsgs,
					Tools:                childTools,
					CanUseTool:           canUseTool,
					Timeout:              subTimeout,
					MaxTotalTokens:       subMaxTokens,
					ToolResultPersister:  persister,
					OnEvent:              emit,
					isForkChild:          isForkChild,
					forkReadOnly:         isForkChild && readOnly,
					sharedBudget:         sharedBudget,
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

// buildForkedChildMessages 构造缓存共享 Fork 子 Agent 消息序列：
// 保留父级完整前缀（包含末尾 assistant 的全部 tool_calls），对所有未闭合 tool_calls 填入完全一致的占位 tool_result，
// 再在末尾追加当前子任务指令，确保同轮并发派生的多个 Fork 子 Agent 共享同一份服务端 Prompt Cache 前缀。
func buildForkedChildMessages(parentMsgs []llm.Message, role, task string, readOnly bool) []llm.Message {
	out := make([]llm.Message, 0, len(parentMsgs)+4)
	out = append(out, parentMsgs...)

	if len(out) > 0 {
		last := out[len(out)-1]
		if last.Role == "assistant" && len(last.ToolCalls) > 0 {
			for _, tc := range last.ToolCalls {
				out = append(out, llm.Message{
					Role:       "tool",
					ToolCallID: tc.ID,
					ToolName:   tc.Name,
					Content:    forkPlaceholderResult,
				})
			}
		}
	}

	permNote := "你可以直接读写文件或执行必要验证命令。"
	if readOnly {
		permNote = "你处于只读调研模式，仅允许调用只读工具，严禁修改任何文件。"
	}
	directive := fmt.Sprintf(`<fork_worker>
你是由父 Agent 派生的 Fork 子任务执行器，角色为「%s」。你已继承上方完整会话上下文，请严格遵守以下规则：
1. 禁止再次派生子 Agent，禁止调用 ask_user / request_plan_review / update_plan。
2. %s
3. 直接基于已继承上下文与必要工具调用完成子任务，不要重复读取上方已经完整阅读过的未变更文件。
4. 完成后输出精炼、客观的中文结论（包含：结论摘要、关键文件路径与行号、若改动代码则说明改动与验证结果）。
</fork_worker>

子任务目标：
%s`, role, permNote, task)

	out = append(out, llm.Message{
		Role:    "user",
		Content: directive,
	})
	return out
}
