package harness

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"pine/internal/llm"
)

// Tool 定义注册到 Harness 的一个可执行工具原语。
type Tool struct {
	Def         llm.ToolDef
	ReadOnly    bool                           // 只读工具支持同轮并发执行（sync.WaitGroup.Go）
	CanParallel func(args map[string]any) bool // 可选动态并发判定（设置后优先于 ReadOnly 决定同轮并发性）
	Deferred    bool                           // 延迟加载工具：未激活时不出现在每轮工具 Schema 中，需通过 tool_search 按需激活
	SearchHint  string                         // 可选搜索提示词，提高 tool_search 关键词匹配准确度
	Execute     func(ctx context.Context, args map[string]any, emit func(Event)) ToolResult
}

// Registry 维护单次运行可用的工具原语集合，保持注册顺序以生成稳定的 Prompt 工具定义，
// 并原生支持延迟工具（Deferred Tools）的按需搜索与激活，控制大量 MCP 工具接入时的 Schema 体积。
type Registry struct {
	mu         sync.RWMutex
	order      []string
	tools      map[string]Tool
	discovered map[string]bool
}

// NewRegistry 创建空工具注册表。
func NewRegistry() *Registry {
	return &Registry{
		tools:      make(map[string]Tool),
		discovered: make(map[string]bool),
	}
}

// Register 注册或覆盖一个工具原语。
func (r *Registry) Register(t Tool) {
	if r == nil || t.Def.Name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.tools[t.Def.Name]; !exists {
		r.order = append(r.order, t.Def.Name)
	}
	r.tools[t.Def.Name] = t
}

// Get 按名称查找工具（无论是否处于延迟状态，均允许按名称执行）。
func (r *Registry) Get(name string) (Tool, bool) {
	if r == nil {
		return Tool{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

// Defs 按注册顺序返回当前对模型可见的 LLM Tool Schema 定义（非延迟工具 + 已激活的延迟工具）。
func (r *Registry) Defs() []llm.ToolDef {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	defs := make([]llm.ToolDef, 0, len(r.order))
	for _, name := range r.order {
		t := r.tools[name]
		if t.Deferred && !r.discovered[name] {
			continue
		}
		defs = append(defs, t.Def)
	}
	return defs
}

// HasDeferred 返回注册表中是否包含延迟加载工具。
func (r *Registry) HasDeferred() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tools {
		if t.Deferred {
			return true
		}
	}
	return false
}

// Activate 激活指定名称的延迟工具，使其从下一轮起进入 Defs() Schema；返回本次实际存在的匹配名称。
func (r *Registry) Activate(names ...string) []string {
	if r == nil || len(names) == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	activated := make([]string, 0, len(names))
	for _, name := range names {
		t, ok := r.tools[name]
		if !ok {
			continue
		}
		if t.Deferred {
			r.discovered[name] = true
		}
		activated = append(activated, name)
	}
	return activated
}

// ActivatedDeferredNames 返回当前已激活的延迟工具名称列表（按注册顺序稳定输出）。
func (r *Registry) ActivatedDeferredNames() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []string
	for _, name := range r.order {
		if t := r.tools[name]; t.Deferred && r.discovered[name] {
			out = append(out, name)
		}
	}
	return out
}

// DeferredCatalog 返回所有延迟工具的名称与简短描述目录，用于向模型提示可检索工具范围。
func (r *Registry) DeferredCatalog() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []string
	for _, name := range r.order {
		t := r.tools[name]
		if !t.Deferred {
			continue
		}
		desc := strings.TrimSpace(strings.ReplaceAll(t.Def.Description, "\n", " "))
		if len([]rune(desc)) > 90 {
			desc = string([]rune(desc)[:90]) + "…"
		}
		if desc != "" {
			out = append(out, fmt.Sprintf("- %s: %s", name, desc))
		} else {
			out = append(out, "- "+name)
		}
	}
	return out
}

// FilterReadOnly 返回仅包含只读工具的新注册表（供只读 Subagent 使用）。
func (r *Registry) FilterReadOnly() *Registry {
	out := NewRegistry()
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range r.order {
		if t := r.tools[name]; t.ReadOnly {
			out.Register(t)
			if r.discovered[name] {
				out.discovered[name] = true
			}
		}
	}
	return out
}

// CloneExcluding 复制注册表并排除指定工具名（供 Subagent 继承领域工具但屏蔽人工挂起原语）。
func (r *Registry) CloneExcluding(exclude ...string) *Registry {
	out := NewRegistry()
	if r == nil {
		return out
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range r.order {
		if slices.Contains(exclude, name) {
			continue
		}
		out.Register(r.tools[name])
		if r.discovered[name] {
			out.discovered[name] = true
		}
	}
	return out
}

// Clone 复制完整注册表（保留全部延迟与已激活状态，供缓存共享 Fork 子 Agent 使用）。
func (r *Registry) Clone() *Registry {
	return r.CloneExcluding()
}

// RegisterToolSearchTool 注册只读并发安全的 tool_search 原语，用于按需检索并激活延迟加载的扩展/MCP 工具。
func (r *Registry) RegisterToolSearchTool() {
	if r == nil || !r.HasDeferred() {
		return
	}
	r.Register(Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "tool_search",
			Description: "搜索并按需激活延迟加载的外部扩展/MCP 工具。支持 'select:<工具名>' 精确加载（可用逗号分隔多个），或输入空格分隔的关键词检索；激活后即可在下一轮直接调用对应工具。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "搜索关键词（如 'github pull request'、'notion'）或精确选择语法 'select:mcp_server_tool'",
					},
					"max_results": map[string]any{
						"type":        "integer",
						"description": "最大返回并激活的匹配工具数量（默认 5，上限 12）",
					},
				},
			},
		},
		Execute: func(_ context.Context, args map[string]any, emit func(Event)) ToolResult {
			query, _ := args["query"].(string)
			query = strings.TrimSpace(query)
			if query == "" {
				return ToolResult{Output: "error: query 不能为空", IsError: true}
			}
			maxRes := 5
			if v, ok := args["max_results"].(float64); ok && int(v) > 0 {
				maxRes = min(int(v), 12)
			}

			matches := r.searchAndActivateDeferred(query, maxRes)
			if len(matches) == 0 {
				return ToolResult{
					Output: fmt.Sprintf("未找到匹配 %q 的延迟工具。请换用更通用的服务名或动作关键词重试。", query),
				}
			}

			emit(Event{
				Kind:     "search",
				ToolName: "tool_search",
				Text:     fmt.Sprintf("已按需激活 %d 个扩展工具：%s", len(matches), strings.Join(matches, ", ")),
			})

			var sb strings.Builder
			fmt.Fprintf(&sb, "已激活以下 %d 个工具（从下一轮起可直接调用）：\n", len(matches))
			for _, name := range matches {
				if t, ok := r.Get(name); ok {
					fmt.Fprintf(&sb, "- %s: %s\n", name, strings.TrimSpace(t.Def.Description))
				}
			}
			return ToolResult{Output: sb.String()}
		},
	})
}

func (r *Registry) searchAndActivateDeferred(query string, maxResults int) []string {
	qLow := strings.ToLower(strings.TrimSpace(query))

	// 1. 精确选择模式：select:toolA,toolB
	if rawSel, ok := strings.CutPrefix(qLow, "select:"); ok {
		var wanted []string
		for part := range strings.SplitSeq(rawSel, ",") {
			name := strings.TrimSpace(part)
			if name == "" {
				continue
			}
			r.mu.RLock()
			for _, cand := range r.order {
				if strings.ToLower(cand) == name {
					wanted = append(wanted, cand)
					break
				}
			}
			r.mu.RUnlock()
		}
		if len(wanted) > 0 {
			return r.Activate(wanted...)
		}
	}

	r.mu.RLock()
	type candidate struct {
		name  string
		score int
	}
	var cands []candidate

	// 2. 精确工具名直出
	for _, name := range r.order {
		if strings.ToLower(name) == qLow {
			r.mu.RUnlock()
			return r.Activate(name)
		}
	}

	terms := strings.Fields(qLow)
	for _, name := range r.order {
		t := r.tools[name]
		if !t.Deferred {
			continue
		}
		nameLow := strings.ToLower(name)
		nameParts := strings.FieldsFunc(nameLow, func(ch rune) bool {
			return ch == '_' || ch == '-' || ch == '.' || ch == '/'
		})
		descLow := strings.ToLower(t.Def.Description)
		hintLow := strings.ToLower(t.SearchHint)

		score := 0
		for _, term := range terms {
			if slices.Contains(nameParts, term) {
				score += 12
			} else if strings.Contains(nameLow, term) {
				score += 6
			}
			if hintLow != "" && strings.Contains(hintLow, term) {
				score += 4
			}
			if strings.Contains(descLow, term) {
				score += 2
			}
		}
		if score > 0 {
			cands = append(cands, candidate{name: name, score: score})
		}
	}
	r.mu.RUnlock()

	if len(cands) == 0 {
		return nil
	}
	slices.SortStableFunc(cands, func(a, b candidate) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.name, b.name)
	})
	if len(cands) > maxResults {
		cands = cands[:maxResults]
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		names[i] = c.name
	}
	return r.Activate(names...)
}
