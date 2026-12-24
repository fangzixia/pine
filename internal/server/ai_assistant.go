package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"matrix/internal/agent/harness"
	"matrix/internal/auth"
	"matrix/internal/authz"
	"matrix/internal/domain"
	"matrix/internal/llm"
)

type assistantRunOutput struct {
	Reply       string
	Provider    string
	Model       string
	TokenInput  int64
	TokenOutput int64
	Mutated     bool
}

// runAIAssistant 基于统一 Thin Harness 运行产品级 AI 助手：
// 1. 面向业务用户解答平台使用与状态问题，严格不暴露底层技术实现细节；
// 2. 集成租户隔离的项目/需求/部署/Token 数据查询与受控系统操作能力，作为辅助用户的智能入口。
func (s *Server) runAIAssistant(
	ctx context.Context,
	org *auth.OrgContext,
	projectID string,
	prompt string,
	history []llm.Message,
	onDelta func(kind, text string),
) (*assistantRunOutput, error) {
	req := s.resolveOrgLLMRequest(ctx, org.OrganizationID)
	if req.ProviderType == "mock" {
		// 未配置真实大模型时，也提供基于真实数据的友好引导回复。
		summary := s.buildOfflineAssistantReply(ctx, org.OrganizationID, projectID)
		if onDelta != nil {
			onDelta("text", summary)
		}
		return &assistantRunOutput{
			Reply:    summary,
			Provider: req.ProviderType,
			Model:    req.Model,
		}, nil
	}

	var mutated atomic.Bool
	tools := s.buildAssistantTools(org, projectID, &mutated, onDelta)
	sysPrompt := s.buildAssistantSystemPrompt(ctx, org.OrganizationID, projectID)

	// 仅保留最近 10 条历史对话，避免无关冗余。
	msgs := make([]llm.Message, 0, min(len(history), 10)+1)
	startIdx := max(0, len(history)-10)
	for _, h := range history[startIdx:] {
		if h.Role == "user" || h.Role == "assistant" {
			msgs = append(msgs, llm.Message{Role: h.Role, Content: h.Content})
		}
	}
	msgs = append(msgs, llm.Message{Role: "user", Content: prompt})

	runner := harness.NewRunner(s.gateway)
	var finalText strings.Builder
	assistCtx := llm.WithUsageScope(ctx, llm.UsageScope{
		OrganizationID: org.OrganizationID,
		ProjectID:      projectID,
		Phase:          "assistant",
	})
	res, err := runner.Run(assistCtx, harness.RunRequest{
		AgentID:      "assistant",
		LLMRequest:   req,
		SystemPrompt: sysPrompt,
		Messages:     msgs,
		Tools:        tools,
		Timeout:      3 * time.Minute,
		OnEvent: func(ev harness.Event) {
			if onDelta == nil {
				return
			}
			// 严禁把底层推理或原始工具名暴露给业务用户，只透传面向用户的中文正文。
			if ev.Kind == "ai" && strings.HasPrefix(ev.Text, "✦ ") && !strings.HasPrefix(ev.Text, "✦ 第 ") {
				clean := strings.TrimPrefix(ev.Text, "✦ ")
				if finalText.Len() > 0 {
					finalText.WriteString("\n")
				}
				finalText.WriteString(clean)
				onDelta("text", clean+"\n")
			}
		},
	})
	if err != nil {
		return nil, err
	}
	reply := strings.TrimSpace(res.Summary)
	if reply == "" {
		reply = strings.TrimSpace(finalText.String())
	}
	if reply == "" {
		reply = "已完成处理，请问还有什么我可以帮你的？"
	}
	return &assistantRunOutput{
		Reply:       reply,
		Provider:    req.ProviderType,
		Model:       req.Model,
		TokenInput:  res.TokenInput,
		TokenOutput: res.TokenOutput,
		Mutated:     mutated.Load(),
	}, nil
}

func (s *Server) resolveOrgLLMRequest(ctx context.Context, orgID string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "matrix-assistant"}
	// 优先使用平台内置 AI 引擎（用量按套餐计量）；平台引擎不可用时回退组织 BYOK 渠道。
	if engines, err := s.repo.ListAIEngines(ctx); err == nil {
		if engine, apiKey, ok := llm.SelectPlatformEngine(engines, "standard"); ok {
			return llm.ChatRequest{
				EngineCode:   engine.Code,
				ProviderType: engine.ProviderType,
				BaseURL:      engine.BaseURL,
				Model:        engine.Model,
				APIKey:       apiKey,
				IsBYOK:       false,
			}
		}
	}
	providers, err := s.repo.ListLLMProviders(ctx, orgID)
	if err != nil {
		return req
	}
	for _, p := range providers {
		if p.Enabled && p.IsDefault && p.SecretID != "" && s.cipher != nil {
			if ct, nonce, err := s.repo.GetEncryptedSecret(ctx, orgID, p.SecretID); err == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && raw != "" {
					return llm.ChatRequest{
						ProviderType: p.ProviderType,
						BaseURL:      p.BaseURL,
						Model:        p.DefaultModel,
						APIKey:       raw,
						IsBYOK:       true,
					}
				}
			}
			break
		}
	}
	return req
}

func (s *Server) buildAssistantSystemPrompt(ctx context.Context, orgID, projectID string) string {
	var sb strings.Builder
	sb.WriteString(`你是研发平台的智能产品助手，面向团队业务与产品成员，提供两类核心帮助：
1. **平台问答与引导**：用通俗易懂的中文解释平台功能（如项目管理、需求全流程、验收预览、一键发布、多仓库绑定、Token 用量统计等），帮助用户快速上手。
2. **实时数据查询与快捷操作入口**：你可以直接查询当前团队的真实项目、需求、部署记录、任务进度与 Token 用量，也可以按用户要求代为创建需求、启动开发、通过/退回验收、触发发布或回复 AI 的确认提问。

【必须严格遵守的沟通规范】
- **严禁暴露任何系统底层实现细节**：绝对不要提及或猜测平台的编程语言、前端框架、数据库表名/字段名、接口路径、容器/服务器架构、源码文件名、或你内部调用的工具函数名。
- **全部使用业务语言**：把状态、进度、用量与操作结果转化为非技术人员一眼能懂的清晰中文（可使用简洁的 Markdown 列表或表格排版）。
- **数据必须真实**：回答项目、需求、部署、Token 用量等问题前，务必先查询真实数据，绝不编造。
- **操作准确透明**：执行创建需求、推进状态、触发发布等操作后，清晰告知用户已完成的具体结果（如需求编号、项目名、当前状态）。
`)
	if projectID != "" {
		if det, err := s.repo.GetProjectDetail(ctx, orgID, projectID); err == nil {
			fmt.Fprintf(&sb, "\n【用户当前所在项目】\n- 项目名称：%s（ID: %s）\n- 累计 Token 用量：%d（输入 %d / 输出 %d）\n",
				det.Project.Name, det.Project.ID, det.Project.TokenTotal, det.Project.TokenInput, det.Project.TokenOutput)
		}
	}
	return sb.String()
}

func (s *Server) buildAssistantTools(
	org *auth.OrgContext,
	currentProjectID string,
	mutated *atomic.Bool,
	onDelta func(kind, text string),
) *harness.Registry {
	reg := harness.NewRegistry()
	notify := func(text string) {
		if onDelta != nil && text != "" {
			onDelta("status", text)
		}
	}

	// 1. 获取工作台总览
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "get_workspace_summary",
			Description: "获取当前团队工作台总览：项目总数、进行中需求、待验收需求、今日发布次数及活跃任务。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Execute: func(ctx context.Context, _ map[string]any, _ func(harness.Event)) harness.ToolResult {
			notify("正在查看工作台概览数据...")
			dash, err := s.repo.GetDashboard(ctx, org.OrganizationID)
			if err != nil {
				return harness.ToolResult{Output: "查询工作台概览失败: " + err.Error(), IsError: true}
			}
			b, _ := json.Marshal(dash)
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 2. 列出所有项目
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "list_projects",
			Description: "列出当前团队的全部项目，包含项目 ID、名称、简介、仓库数量与累计 Token 用量。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Execute: func(ctx context.Context, _ map[string]any, _ func(harness.Event)) harness.ToolResult {
			notify("正在获取项目列表...")
			list, err := s.repo.ListProjects(ctx, org.OrganizationID)
			if err != nil {
				return harness.ToolResult{Output: "查询项目列表失败: " + err.Error(), IsError: true}
			}
			type projBrief struct {
				ID          string `json:"id"`
				Name        string `json:"name"`
				Description string `json:"description,omitempty"`
				RepoCount   int    `json:"repo_count"`
				TokenInput  int64  `json:"token_input"`
				TokenOutput int64  `json:"token_output"`
				TokenTotal  int64  `json:"token_total"`
				UpdatedAt   string `json:"updated_at"`
			}
			briefs := make([]projBrief, 0, len(list))
			for _, p := range list {
				briefs = append(briefs, projBrief{
					ID: p.ID, Name: p.Name, Description: p.Description,
					RepoCount: len(p.Repositories), TokenInput: p.TokenInput,
					TokenOutput: p.TokenOutput, TokenTotal: p.TokenTotal,
					UpdatedAt: p.UpdatedAt.Format(time.RFC3339),
				})
			}
			b, _ := json.Marshal(briefs)
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 3. 查询指定项目详情
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "get_project_overview",
			Description: "查看指定项目的需求清单、最近发布记录、环境状态与 Token 用量统计。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id": map[string]any{"type": "string", "description": "项目 ID；留空则默认使用当前所在项目"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			pid, _ := args["project_id"].(string)
			pid = strings.TrimSpace(pid)
			if pid == "" {
				pid = currentProjectID
			}
			if pid == "" {
				return harness.ToolResult{Output: "请先指定 project_id（可先列出项目获取）", IsError: true}
			}
			notify("正在读取项目详情与需求进度...")
			det, err := s.repo.GetProjectDetail(ctx, org.OrganizationID, pid)
			if err != nil {
				return harness.ToolResult{Output: "查询项目详情失败: " + err.Error(), IsError: true}
			}
			payload := map[string]any{
				"project": map[string]any{
					"id":           det.Project.ID,
					"name":         det.Project.Name,
					"description":  det.Project.Description,
					"repo_count":   len(det.Project.Repositories),
					"token_input":  det.Project.TokenInput,
					"token_output": det.Project.TokenOutput,
					"token_total":  det.Project.TokenTotal,
				},
				"requirements": det.Requirements,
				"deployments":  det.Deployments,
				"environments": det.Environments,
			}
			b, _ := json.Marshal(payload)
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 4. 查询单条需求详细状态（含挂起交互与 Token）
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "get_requirement_status",
			Description: "查看指定需求的当前阶段、验收标准、Token 用量以及是否有待用户确认的方案或提问。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"requirement_id"},
				"properties": map[string]any{
					"requirement_id": map[string]any{"type": "string", "description": "需求 ID"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			rid, _ := args["requirement_id"].(string)
			rid = strings.TrimSpace(rid)
			if rid == "" {
				return harness.ToolResult{Output: "requirement_id 不能为空", IsError: true}
			}
			notify("正在查看需求最新状态...")
			det, err := s.repo.GetRequirementDetail(ctx, org.OrganizationID, rid)
			if err != nil {
				return harness.ToolResult{Output: "查询需求详情失败: " + err.Error(), IsError: true}
			}
			out := map[string]any{
				"requirement": det.Requirement,
				"actions":     det.Actions,
				"check_items": det.CheckItems,
				"deployments": det.Deployments,
			}
			if sess, serr := s.repo.GetAgentSessionByScope(ctx, org.OrganizationID, "requirement", rid); serr == nil {
				out["coding_session"] = map[string]any{
					"id":                  sess.ID,
					"status":              sess.Status,
					"pending_interaction": sess.PendingInteraction,
					"todos":               sess.Todos,
				}
			}
			if len(det.Deployments) > 0 {
				if dsess, serr := s.repo.GetAgentSessionByScope(ctx, org.OrganizationID, "deployment", det.Deployments[0].ID); serr == nil {
					out["deploy_session"] = map[string]any{
						"id":                  dsess.ID,
						"status":              dsess.Status,
						"pending_interaction": dsess.PendingInteraction,
					}
				}
			}
			b, _ := json.Marshal(out)
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 5. 查询任务中心最近任务
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "list_recent_tasks",
			Description: "查看当前团队正在运行或最近完成的任务状态。",
			Parameters:  map[string]any{"type": "object", "properties": map[string]any{}},
		},
		Execute: func(ctx context.Context, _ map[string]any, _ func(harness.Event)) harness.ToolResult {
			notify("正在查询最近任务进展...")
			jobs, err := s.repo.ListJobs(ctx, org.OrganizationID)
			if err != nil {
				return harness.ToolResult{Output: "查询任务失败: " + err.Error(), IsError: true}
			}
			if len(jobs) > 15 {
				jobs = jobs[:15]
			}
			b, _ := json.Marshal(jobs)
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 6. 业务操作：创建新需求
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "create_requirement",
			Description: "在指定项目中创建一条新需求，并可选择是否立即启动 AI 开发。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]any{
					"project_id":          map[string]any{"type": "string", "description": "项目 ID；留空使用当前所在项目"},
					"title":               map[string]any{"type": "string", "description": "需求标题"},
					"description":         map[string]any{"type": "string", "description": "详细需求说明"},
					"priority":            map[string]any{"type": "string", "enum": []string{"P0", "P1", "P2"}, "description": "优先级，默认 P1"},
					"acceptance_criteria": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "可选验收标准列表"},
					"start_now":           map[string]any{"type": "boolean", "description": "是否创建后立即启动 AI 开发"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			pid, _ := args["project_id"].(string)
			pid = strings.TrimSpace(pid)
			if pid == "" {
				pid = currentProjectID
			}
			if pid == "" {
				return harness.ToolResult{Output: "缺少项目信息，请先确认要在哪个项目中创建需求", IsError: true}
			}
			title, _ := args["title"].(string)
			title = strings.TrimSpace(title)
			if title == "" {
				return harness.ToolResult{Output: "需求标题不能为空", IsError: true}
			}
			desc, _ := args["description"].(string)
			prio, _ := args["priority"].(string)
			if prio != "P0" && prio != "P1" && prio != "P2" {
				prio = "P1"
			}
			startNow, _ := args["start_now"].(bool)
			var criteria []string
			if raw, ok := args["acceptance_criteria"].([]any); ok {
				for _, item := range raw {
					if cs, ok := item.(string); ok && strings.TrimSpace(cs) != "" {
						criteria = append(criteria, strings.TrimSpace(cs))
					}
				}
			}

			notify("正在为你创建新需求...")
			created, jobID, err := s.repo.CreateRequirement(ctx, domain.Requirement{
				OrganizationID: org.OrganizationID,
				ProjectID:      pid,
				Title:          title,
				Description:    strings.TrimSpace(desc),
				Priority:       prio,
			}, criteria, startNow)
			if err != nil {
				return harness.ToolResult{Output: "创建需求失败: " + err.Error(), IsError: true}
			}
			if startNow && jobID != "" && s.worker != nil {
				s.worker.Enqueue(ctx, jobID)
			}
			mutated.Store(true)
			b, _ := json.Marshal(map[string]any{
				"id":          created.ID,
				"seq_number":  created.SeqNumber,
				"title":       created.Title,
				"status":      created.Status,
				"started_now": startNow,
			})
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 7. 业务操作：推进需求状态（开始开发 / 通过验收 / 退回修改）
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "update_requirement_stage",
			Description: "推进指定需求的流程状态（如开始开发 developing、验收通过 accepted、取消 cancelled）。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"requirement_id", "target_status"},
				"properties": map[string]any{
					"requirement_id": map[string]any{"type": "string", "description": "需求 ID"},
					"target_status":  map[string]any{"type": "string", "enum": []string{"developing", "accepted", "cancelled"}, "description": "目标状态"},
					"note":           map[string]any{"type": "string", "description": "可选备注或退回修改意见"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			rid, _ := args["requirement_id"].(string)
			target, _ := args["target_status"].(string)
			note, _ := args["note"].(string)
			if strings.TrimSpace(rid) == "" || strings.TrimSpace(target) == "" {
				return harness.ToolResult{Output: "requirement_id 与 target_status 不能为空", IsError: true}
			}
			// 与 REST 接口保持同一权限边界：验收通过（合并主分支并打版本标签）需要 requirement:accept 权限。
			if target == string(domain.StatusAccepted) && !s.authz.Can(org.Role, org.OrganizationID, authz.PermRequirementAccept) {
				return harness.ToolResult{Output: "验收通过需要 requirement:accept 权限，请邀请管理员确认，或由你直接提交验收意见后由管理员操作", IsError: true}
			}
			if target == string(domain.StatusDeploying) && !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectDeploy) {
				return harness.ToolResult{Output: "上线发布需要 project:deploy 权限，请邀请管理员操作", IsError: true}
			}
			notify("正在更新需求进度...")
			updated, jobID, err := s.repo.TransitionRequirement(ctx, org.OrganizationID, strings.TrimSpace(rid), domain.RequirementStatus(target), strings.TrimSpace(note))
			if err != nil {
				return harness.ToolResult{Output: "更新需求状态失败: " + err.Error(), IsError: true}
			}
			if jobID != "" && s.worker != nil {
				s.worker.Enqueue(ctx, jobID)
			}
			mutated.Store(true)
			b, _ := json.Marshal(map[string]any{
				"id":         updated.ID,
				"seq_number": updated.SeqNumber,
				"title":      updated.Title,
				"status":     updated.Status,
			})
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 8. 业务操作：触发项目部署发布
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "trigger_project_deploy",
			Description: "为指定项目发起一次正式发布部署。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"project_id":  map[string]any{"type": "string", "description": "项目 ID；留空使用当前项目"},
					"version_tag": map[string]any{"type": "string", "description": "可选版本号，留空则自动生成"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			pid, _ := args["project_id"].(string)
			pid = strings.TrimSpace(pid)
			if pid == "" {
				pid = currentProjectID
			}
			if pid == "" {
				return harness.ToolResult{Output: "缺少项目信息，请先确认要发布哪个项目", IsError: true}
			}
			// 触发生产发布与 REST 接口保持同一权限边界，需要 project:deploy 权限。
			if !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectDeploy) {
				return harness.ToolResult{Output: "触发正式发布需要 project:deploy 权限，你可以告知管理员，或让我帮你查看当前发布状态", IsError: true}
			}
			ver, _ := args["version_tag"].(string)
			ver = strings.TrimSpace(ver)
			if ver == "" {
				ver = "v" + time.Now().Format("20060102-1504")
			}
			notify("正在触发项目发布部署...")
			dep, err := s.repo.TriggerDeployment(ctx, org.OrganizationID, pid, "", ver, nil, "")
			if err != nil {
				return harness.ToolResult{Output: "触发发布失败: " + err.Error(), IsError: true}
			}
			if dep.JobID != "" && s.worker != nil {
				s.worker.Enqueue(ctx, dep.JobID)
			}
			mutated.Store(true)
			b, _ := json.Marshal(map[string]any{
				"deployment_id": dep.ID,
				"version_tag":   dep.VersionTag,
				"status":        dep.Status,
			})
			return harness.ToolResult{Output: string(b)}
		},
	})

	// 9. 业务操作：代用户回复挂起的确认或审批
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "respond_pending_confirmation",
			Description: "当开发或部署任务正处于等待用户确认方案或回答问题时，代用户提交回复并恢复执行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"session_id", "reply"},
				"properties": map[string]any{
					"session_id": map[string]any{"type": "string", "description": "待确认会话 ID"},
					"reply":      map[string]any{"type": "string", "description": "用户的确认意见或答复内容"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, _ func(harness.Event)) harness.ToolResult {
			sid, _ := args["session_id"].(string)
			reply, _ := args["reply"].(string)
			sid = strings.TrimSpace(sid)
			reply = strings.TrimSpace(reply)
			if sid == "" || reply == "" {
				return harness.ToolResult{Output: "session_id 与 reply 不能为空", IsError: true}
			}
			sess, err := s.repo.GetAgentSessionByID(ctx, org.OrganizationID, sid)
			if err != nil {
				return harness.ToolResult{Output: "未找到待确认的任务会话", IsError: true}
			}
			notify("正在提交你的确认意见并恢复任务...")
			var job domain.Job
			switch sess.ScopeType {
			case "requirement":
				_ = s.repo.UpdateRequirementRuntime(ctx, org.OrganizationID, sess.ScopeID, domain.StatusDeveloping, "", sess.SandboxID)
				job, err = s.repo.CreateJob(ctx, domain.Job{
					OrganizationID: org.OrganizationID,
					ProjectID:      sess.ProjectID,
					RequirementID:  sess.ScopeID,
					Kind:           "develop",
					Title:          "AI 续跑会话",
					Payload:        map[string]any{"instruction": reply, "resume_session_id": sess.ID},
				})
			case "deployment":
				payload := map[string]any{"deployment_id": sess.ScopeID, "instruction": reply, "resume_session_id": sess.ID}
				var reqRef string
				if sess.JobID != "" {
					if prev, jerr := s.repo.GetJobByID(ctx, sess.JobID); jerr == nil {
						reqRef = prev.RequirementID
						for k, v := range prev.Payload {
							if _, exists := payload[k]; !exists {
								payload[k] = v
							}
						}
					}
				}
				job, err = s.repo.CreateJob(ctx, domain.Job{
					OrganizationID: org.OrganizationID,
					ProjectID:      sess.ProjectID,
					RequirementID:  reqRef,
					Kind:           "deploy",
					Title:          "AI 续跑发布",
					Payload:        payload,
				})
			default:
				return harness.ToolResult{Output: "暂不支持恢复该类任务", IsError: true}
			}
			if err != nil {
				return harness.ToolResult{Output: "恢复任务失败: " + err.Error(), IsError: true}
			}
			sess.Status = "running"
			sess.PendingInteraction = nil
			sess.JobID = job.ID
			_, _ = s.repo.UpsertAgentSession(ctx, sess)
			if s.worker != nil {
				s.worker.Enqueue(ctx, job.ID)
			}
			mutated.Store(true)
			return harness.ToolResult{Output: "ok: 已提交回复并恢复执行"}
		},
	})

	return reg
}

func (s *Server) buildOfflineAssistantReply(ctx context.Context, orgID, projectID string) string {
	dash, err := s.repo.GetDashboard(ctx, orgID)
	if err != nil {
		return "你好！我是平台智能助手。我可以帮你解答平台使用问题、查看项目与需求进度，或代你创建需求和触发发布。当前尚未配置大模型渠道，请先前往「平台设置」配置模型后即可开启完整智能对话与快捷操作。"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "当前团队工作台共有 **%d 个项目**、**%d 条进行中需求**、**%d 条待验收需求**，今日发布 **%d 次**。\n\n",
		dash.ProjectCount, dash.ActiveReqCount, dash.PendingReviewCount, dash.TodayDeployCount)
	if projectID != "" {
		if det, derr := s.repo.GetProjectDetail(ctx, orgID, projectID); derr == nil {
			fmt.Fprintf(&sb, "你当前正在查看项目 **%s**（累计 Token 用量 `%d`）。\n\n", det.Project.Name, det.Project.TokenTotal)
		}
	}
	sb.WriteString("如需开启完整的智能问答与快捷操作（如帮我新建需求、查询进展、触发发布），请前往「平台设置」配置默认模型。")
	return sb.String()
}
