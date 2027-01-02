package builtin

import (
	"context"
	"fmt"
	"strings"
	"time"

	"pine/internal/engine"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
)

const (
	defaultMemoryExtractMaxTurns   = 5
	defaultMemoryExtractTimeout    = 45 * time.Second
	defaultMemoryExtractMaxTokens  = 200_000
)

// MemoryExtractRequest 描述一次基于父会话热缓存快照的独立后台记忆提取请求（对标 Claude Code extractMemories.ts）。
type MemoryExtractRequest struct {
	SourcePhase string                // develop | verify
	Snapshot    *harness.ForkSnapshot // 父会话结束瞬间冻结的字节级缓存安全快照
	MaxTurns    int
	Timeout     time.Duration
	OnEvent     func(engine.Event)
}

// MemoryExtractResult 记录单次热缓存后台记忆提取的执行结果与缓存命中统计。
type MemoryExtractResult struct {
	Summary           string
	Turns             int
	ToolCalls         int
	TokenInput        int64
	CachedInputTokens int64
	CacheHitRate      float64
	TokenOutput       int64
	DurationMS        int64
}

// MemoryExtractor 封装与主流程解耦的热缓存独立记忆提取代理：
// 在内置 Harness 编码或深度验收刚结束时，通过 RunForked 字节级复用父会话 Prompt Cache 前缀，
// 在严格隔离的只读记忆权限边界内提炼经本次执行证实的长期项目记忆，不污染父会话上下文与工作区。
type MemoryExtractor struct {
	runner *harness.Runner
}

// NewMemoryExtractor 创建热缓存后台记忆提取代理。
func NewMemoryExtractor(gw *llm.Gateway) *MemoryExtractor {
	return &MemoryExtractor{
		runner: harness.NewRunner(gw),
	}
}

// Extract 基于父会话热缓存快照运行一次隔离的记忆提取，最多执行限定轮次并自动收敛退出。
func (e *MemoryExtractor) Extract(ctx context.Context, req MemoryExtractRequest) (*MemoryExtractResult, error) {
	start := time.Now()
	if req.Snapshot == nil || len(req.Snapshot.Messages) == 0 {
		return &MemoryExtractResult{DurationMS: time.Since(start).Milliseconds()}, nil
	}
	if req.Snapshot.LLMRequest.ProviderType == "" || req.Snapshot.LLMRequest.ProviderType == "mock" {
		return &MemoryExtractResult{DurationMS: time.Since(start).Milliseconds()}, nil
	}

	maxTurns := req.MaxTurns
	if maxTurns <= 0 {
		maxTurns = defaultMemoryExtractMaxTurns
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultMemoryExtractTimeout
	}

	runRes, err := e.runner.RunForked(ctx, harness.ForkRunRequest{
		AgentID:        "memory-extractor",
		ParentAgentID:  req.SourcePhase,
		Snapshot:       req.Snapshot,
		Directive:      buildMemoryExtractDirective(req.SourcePhase, time.Now().Format("2006-01-02")),
		CanUseTool:     MemoryExtractorToolGate(),
		MaxTurns:       maxTurns,
		Timeout:        timeout,
		MaxTotalTokens: defaultMemoryExtractMaxTokens,
		OnEvent: func(ev harness.Event) {
			if req.OnEvent != nil && strings.TrimSpace(ev.Text) != "" {
				req.OnEvent(engine.Event{
					Kind:          ev.Kind,
					Text:          ev.Text,
					AgentID:       ev.AgentID,
					ParentAgentID: ev.ParentAgentID,
					ToolName:      ev.ToolName,
					Meta:          ev.Meta,
				})
			}
		},
	})

	res := &MemoryExtractResult{DurationMS: time.Since(start).Milliseconds()}
	if runRes != nil {
		res.Summary = strings.TrimSpace(runRes.Summary)
		res.Turns = runRes.Turns
		res.ToolCalls = runRes.ToolCalls
		res.TokenInput = runRes.TokenInput
		res.CachedInputTokens = runRes.Metrics.CachedInputTokens
		res.CacheHitRate = runRes.Metrics.CacheHitRate
		res.TokenOutput = runRes.TokenOutput
	}
	return res, err
}

func buildMemoryExtractDirective(sourcePhase, currentDate string) string {
	phaseLabel := "编码执行"
	if strings.EqualFold(strings.TrimSpace(sourcePhase), "verify") {
		phaseLabel = "独立验收核验"
	}
	return fmt.Sprintf(`<memory_extraction>
你是从上方刚刚完成的「%s」会话分叉出的独立后台长期记忆提取代理（当前日期：%s）。

【现实状态】
- 你完整继承了上方会话的执行过程、报错排查、代码事实与用户纠偏上下文；你的全部输出不会写入父会话记录，也不会影响当前交付结果。
- 你的工具权限已被严格收敛为仅可调用 memory_read、memory_write、memory_delete（仅维护 project 级项目记忆），其余代码与命令工具均已禁用。

【期望目标】
- 保持项目长期记忆库极简、高信噪比且与最新代码事实一致。
- 仅沉淀上方会话中经实际运行、测试或验收真实证实、非显而易见、且对后续需求具有长期复用价值的客观项目经验（如环境与构建/测试约束、反复触发的根因与避坑点、关键架构不变量、用户在对话或纠偏中明确表达的长期偏好）。
- 写入前先对相关已有主题调用 memory_read 核对旧内容，优先复写原有 topic_key 原地合并更新；若上方执行已证实某条旧记忆过时或与当前代码矛盾，调用 memory_delete 淘汰或覆盖修正。
- 凡涉及时间节点均记录绝对日期（%s），不使用“今天/刚才/最近”等相对时间；严禁记录临时任务进度、单次需求的一次性实现细节或可直接从项目清单文件一眼读出的常规信息。
- 若上方会话没有产生值得长期保留的新经验，无需强行调用任何工具，直接用一句话简明说明“本次无新增长期记忆”即可结束。
</memory_extraction>`, phaseLabel, currentDate, currentDate)
}
