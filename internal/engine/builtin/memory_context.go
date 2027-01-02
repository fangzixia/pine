package builtin

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"pine/internal/domain"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
)

const (
	maxMemoryIndexLines    = 200
	maxMemoryIndexChars    = 3500
	maxMemorySummaryRunes  = 160
	maxMemoryContentRunes  = 4000
	maxProjectMemoryTopics = 20
	maxOrgMemoryTopics     = 25
)

var validTopicKeyRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// MemoryStore 定义智能体读写双层长期记忆所需的最小存储契约，解耦 agent 与具体数据库实现。
type MemoryStore interface {
	ListAgentMemories(ctx context.Context, orgID, scopeType, projectID string) ([]domain.AgentMemory, error)
	GetAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (*domain.AgentMemory, error)
	UpsertAgentMemory(ctx context.Context, mem domain.AgentMemory) (domain.AgentMemory, error)
	DeleteAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (bool, error)
	TouchAgentMemoryHit(ctx context.Context, orgID, memID string) error
	PruneAgentMemories(ctx context.Context, orgID, scopeType, projectID string, maxTopics int) (int64, error)
}

// MemoryToolOptions 描述注册记忆工具时的租户、项目、来源需求与读写权限边界。
type MemoryToolOptions struct {
	OrganizationID string
	ProjectID      string
	RequirementID  string
	ReadOnly       bool // true 时仅注册 memory_read（用于只读 analyze 阶段）
	AllowOrgWrite  bool // 是否允许写入组织级通用经验（通常由后台整理或跨项目总结使用）
}

// BuildMemoryIndex 生成常驻上下文的极简记忆索引（渐进式披露，仅展示一行摘要与 topic_key，不灌入主题全文）。
// 严格限制最大行数与字符预算，确保多轮迭代中提示词精炼可控。
func BuildMemoryIndex(ctx context.Context, store MemoryStore, orgID, projectID, phase string) string {
	if store == nil || strings.TrimSpace(orgID) == "" {
		return ""
	}
	var projMems, orgMems []domain.AgentMemory
	if strings.TrimSpace(projectID) != "" {
		if items, err := store.ListAgentMemories(ctx, orgID, "project", projectID); err == nil {
			projMems = filterMemoriesForPhase(items, phase)
		}
	}
	if items, err := store.ListAgentMemories(ctx, orgID, "org", ""); err == nil {
		orgMems = filterMemoriesForPhase(items, phase)
	}
	if len(projMems) == 0 && len(orgMems) == 0 {
		return ""
	}

	var sb strings.Builder
	lines := 0
	appendLine := func(line string) bool {
		if lines >= maxMemoryIndexLines || sb.Len()+len(line)+1 > maxMemoryIndexChars {
			return false
		}
		sb.WriteString(line)
		sb.WriteByte('\n')
		lines++
		return true
	}

	if len(projMems) > 0 {
		appendLine("### 项目经验索引（scope: project）")
		for _, m := range projMems {
			if !appendLine(formatMemoryIndexRow("project", m)) {
				break
			}
		}
	}
	if len(orgMems) > 0 && lines < maxMemoryIndexLines {
		if sb.Len() > 0 {
			appendLine("")
		}
		appendLine("### 组织通用经验索引（scope: org）")
		for _, m := range orgMems {
			if !appendLine(formatMemoryIndexRow("org", m)) {
				break
			}
		}
	}
	return strings.TrimSpace(sb.String())
}

// FormatMemoryPromptSection 将紧凑索引封装为统一的只读渐进式记忆上下文片段，并明确核验优先与后台维护分工。
func FormatMemoryPromptSection(memoryIndex string) string {
	idx := strings.TrimSpace(memoryIndex)
	var sb strings.Builder
	sb.WriteString("\n【长期工程记忆索引（渐进式披露）】\n")
	if idx == "" {
		sb.WriteString("（当前尚无已沉淀的项目或组织记忆主题。）\n")
	} else {
		sb.WriteString(idx)
		sb.WriteByte('\n')
	}
	sb.WriteString("- 记忆仅作为历史经验线索，当前真实代码与运行结果始终高于记忆。\n")
	if idx != "" {
		sb.WriteString("- 需要了解某主题详情时，调用 memory_read(scope, topic_key) 按需读取。\n")
	}
	sb.WriteString("- 长期记忆的新增、更新与淘汰由独立后台记忆代理在任务结束后自动完成，当前主流程专注任务本身，无需调用 memory_write 或 memory_delete。\n")
	return sb.String()
}

// MainFlowMemoryReadOnlyGate 返回主流程（编码/验收）使用的运行时工具拦截器：
// 在保留 memory_write / memory_delete 工具 Schema 以保障后续热缓存 Fork 复用 Prompt Cache 的前提下，
// 强制禁止主流程直接修改或删除长期记忆。
func MainFlowMemoryReadOnlyGate() func(name string, args map[string]any) (bool, string) {
	return func(name string, _ map[string]any) (bool, string) {
		switch name {
		case "memory_write", "memory_delete":
			return false, "长期记忆维护由独立后台记忆代理在任务结束后自动执行，主流程仅允许通过 memory_read 读取记忆"
		default:
			return true, ""
		}
	}
}

// MemoryExtractorToolGate 返回后台热缓存记忆提取代理（MemoryExtractor）使用的运行时工具拦截器：
// 严格仅放行 memory_read / memory_write / memory_delete，杜绝任何代码、命令或交互工具副作用。
func MemoryExtractorToolGate() func(name string, args map[string]any) (bool, string) {
	return func(name string, _ map[string]any) (bool, string) {
		switch name {
		case "memory_read", "memory_write", "memory_delete":
			return true, ""
		default:
			return false, fmt.Sprintf("后台记忆提取代理仅允许调用 memory_read / memory_write / memory_delete，禁止调用 %s", name)
		}
	}
}

// RegisterMemoryTools 向工具注册表挂载渐进式记忆读写工具，确保租户与项目边界严格收敛在调用方上下文中。
func RegisterMemoryTools(reg *harness.Registry, store MemoryStore, opts MemoryToolOptions) {
	if reg == nil || store == nil || strings.TrimSpace(opts.OrganizationID) == "" {
		return
	}

	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "memory_read",
			Description: "按需读取长期记忆中指定主题（topic_key）的完整 Markdown 正文。若不传 topic_key，则返回当前项目与组织的全部主题索引列表。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"scope":     map[string]any{"type": "string", "description": "project（项目级，默认）或 org（组织级）"},
					"topic_key": map[string]any{"type": "string", "description": "主题标识；留空时列出当前可用主题索引"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			scope := normalizeMemoryScope(strArg(args, "scope"))
			topic := normalizeTopicKey(strArg(args, "topic_key"))
			if topic == "" {
				idx := BuildMemoryIndex(ctx, store, opts.OrganizationID, opts.ProjectID, "")
				if idx == "" {
					return harness.ToolResult{Output: "当前尚无已保存的项目或组织长期记忆主题。"}
				}
				return harness.ToolResult{Output: idx}
			}
			if scope == "project" && strings.TrimSpace(opts.ProjectID) == "" {
				return harness.ToolResult{Output: "当前任务未绑定项目上下文，无法读取 project 级记忆", IsError: true}
			}
			mem, err := store.GetAgentMemoryByTopic(ctx, opts.OrganizationID, scope, opts.ProjectID, topic)
			if err != nil {
				return harness.ToolResult{Output: "读取记忆失败: " + err.Error(), IsError: true}
			}
			if mem == nil {
				return harness.ToolResult{Output: fmt.Sprintf("未找到记忆主题 [%s/%s]", scope, topic), IsError: true}
			}
			_ = store.TouchAgentMemoryHit(ctx, opts.OrganizationID, mem.ID)
			emit(harness.Event{Kind: "read", ToolName: "memory_read", Text: fmt.Sprintf("读取长期记忆 [%s/%s] %s", scope, mem.TopicKey, mem.Title)})
			var sb strings.Builder
			fmt.Fprintf(&sb, "# [%s/%s] %s\n", scope, mem.TopicKey, mem.Title)
			if mem.Summary != "" {
				fmt.Fprintf(&sb, "摘要：%s\n", mem.Summary)
			}
			if len(mem.ScopePhases) > 0 {
				fmt.Fprintf(&sb, "适用阶段：%s\n", strings.Join(mem.ScopePhases, ", "))
			}
			sb.WriteString("\n")
			sb.WriteString(mem.ContentMarkdown)
			return harness.ToolResult{Output: sb.String()}
		},
	})

	if opts.ReadOnly {
		return
	}

	scopeDesc := "project（项目专属经验）"
	if opts.AllowOrgWrite {
		scopeDesc = "project（项目专属经验）或 org（跨项目通用的组织级工程经验）"
	}

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "memory_write",
			Description: "【仅供后台记忆维护代理调用】新建或合并更新一条长期记忆主题（Markdown）。仅沉淀经实际验证、非显而易见且对后续需求有长期复用价值的客观事实与教训，同类主题应先核对后复写原 topic_key 避免碎片化。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"topic_key", "title", "summary", "content_markdown"},
				"properties": map[string]any{
					"scope":            map[string]any{"type": "string", "description": scopeDesc},
					"topic_key":        map[string]any{"type": "string", "description": "简短小写英文/数字/下划线主题键，如 build_and_test、pitfalls、architecture、verification"},
					"title":            map[string]any{"type": "string", "description": "简明中文标题"},
					"summary":          map[string]any{"type": "string", "description": "一句话客观摘要（≤160字），用于常驻索引展示"},
					"content_markdown": map[string]any{"type": "string", "description": "精炼的结构化 Markdown 正文（≤4000字），只写已验证的客观事实与教训"},
					"scope_phases": map[string]any{
						"type":        "array",
						"items":       map[string]any{"type": "string"},
						"description": "可选适用阶段数组（analyze / develop / verify / deploy），留空表示全阶段适用",
					},
					"confidence": map[string]any{"type": "number", "description": "可信度 0.5-1.0，默认 0.85"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			scope := normalizeMemoryScope(strArg(args, "scope"))
			if scope == "org" && !opts.AllowOrgWrite {
				scope = "project"
			}
			if scope == "project" && strings.TrimSpace(opts.ProjectID) == "" {
				return harness.ToolResult{Output: "当前上下文未绑定项目，无法写入 project 级记忆", IsError: true}
			}
			topic := normalizeTopicKey(strArg(args, "topic_key"))
			if topic == "" {
				return harness.ToolResult{Output: "topic_key 不能为空（请使用小写字母/数字/下划线）", IsError: true}
			}
			title := strings.TrimSpace(strArg(args, "title"))
			summary := truncateMemoryRunes(strings.TrimSpace(strArg(args, "summary")), maxMemorySummaryRunes)
			content := truncateMemoryRunes(strings.TrimSpace(strArg(args, "content_markdown")), maxMemoryContentRunes)
			if title == "" || content == "" {
				return harness.ToolResult{Output: "title 与 content_markdown 均不能为空", IsError: true}
			}
			if summary == "" {
				summary = truncateMemoryRunes(strings.ReplaceAll(content, "\n", " "), maxMemorySummaryRunes)
			}
			phases := parseScopePhases(args["scope_phases"])
			conf := 0.85
			if v, ok := args["confidence"].(float64); ok && v > 0 {
				conf = max(0.3, min(1.0, v))
			}

			saved, err := store.UpsertAgentMemory(ctx, domain.AgentMemory{
				OrganizationID:      opts.OrganizationID,
				ScopeType:           scope,
				ProjectID:           opts.ProjectID,
				TopicKey:            topic,
				Title:               title,
				Summary:             summary,
				ContentMarkdown:     content,
				ScopePhases:         phases,
				Confidence:          conf,
				SourceRequirementID: opts.RequirementID,
			})
			if err != nil {
				return harness.ToolResult{Output: "写入长期记忆失败: " + err.Error(), IsError: true}
			}
			maxTopics := maxProjectMemoryTopics
			if scope == "org" {
				maxTopics = maxOrgMemoryTopics
			}
			_, _ = store.PruneAgentMemories(ctx, opts.OrganizationID, scope, opts.ProjectID, maxTopics)
			emit(harness.Event{Kind: "ok", ToolName: "memory_write", Text: fmt.Sprintf("已更新长期记忆 [%s/%s] %s", scope, saved.TopicKey, saved.Title)})
			return harness.ToolResult{Output: fmt.Sprintf("ok: 已保存记忆主题 [%s/%s]（%s）", scope, saved.TopicKey, saved.Title)}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "memory_delete",
			Description: "【仅供后台记忆维护代理调用】删除已过时、已被代码重构证伪或重复冗余的长期记忆主题。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"topic_key"},
				"properties": map[string]any{
					"scope":     map[string]any{"type": "string", "description": scopeDesc},
					"topic_key": map[string]any{"type": "string", "description": "待删除的主题标识"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			scope := normalizeMemoryScope(strArg(args, "scope"))
			if scope == "org" && !opts.AllowOrgWrite {
				return harness.ToolResult{Output: "当前阶段仅允许维护 project 级记忆，不允许删除 org 级记忆", IsError: true}
			}
			topic := normalizeTopicKey(strArg(args, "topic_key"))
			if topic == "" {
				return harness.ToolResult{Output: "topic_key 不能为空", IsError: true}
			}
			deleted, err := store.DeleteAgentMemoryByTopic(ctx, opts.OrganizationID, scope, opts.ProjectID, topic)
			if err != nil {
				return harness.ToolResult{Output: "删除长期记忆失败: " + err.Error(), IsError: true}
			}
			if !deleted {
				return harness.ToolResult{Output: fmt.Sprintf("记忆主题 [%s/%s] 不存在，无需删除", scope, topic)}
			}
			emit(harness.Event{Kind: "ok", ToolName: "memory_delete", Text: fmt.Sprintf("已淘汰过时记忆 [%s/%s]", scope, topic)})
			return harness.ToolResult{Output: fmt.Sprintf("ok: 已删除记忆主题 [%s/%s]", scope, topic)}
		},
	})
}

func filterMemoriesForPhase(items []domain.AgentMemory, phase string) []domain.AgentMemory {
	phase = strings.ToLower(strings.TrimSpace(phase))
	if phase == "" {
		return items
	}
	out := make([]domain.AgentMemory, 0, len(items))
	for _, m := range items {
		if len(m.ScopePhases) == 0 || slices.Contains(m.ScopePhases, phase) {
			out = append(out, m)
		}
	}
	return out
}

func formatMemoryIndexRow(scope string, m domain.AgentMemory) string {
	summary := strings.TrimSpace(strings.ReplaceAll(m.Summary, "\n", " "))
	if summary == "" {
		summary = truncateMemoryRunes(strings.ReplaceAll(m.ContentMarkdown, "\n", " "), maxMemorySummaryRunes)
	}
	return fmt.Sprintf("- [%s/%s] %s — %s", scope, m.TopicKey, strings.TrimSpace(m.Title), truncateMemoryRunes(summary, maxMemorySummaryRunes))
}

func normalizeMemoryScope(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), "org") {
		return "org"
	}
	return "project"
}

func normalizeTopicKey(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimSuffix(s, ".md")
	s = validTopicKeyRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_-")
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

func parseScopePhases(raw any) []string {
	allowed := []string{"analyze", "develop", "verify", "deploy"}
	var out []string
	arr, ok := raw.([]any)
	if !ok {
		return out
	}
	for _, item := range arr {
		s, ok := item.(string)
		if !ok {
			continue
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if slices.Contains(allowed, s) && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

func truncateMemoryRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
