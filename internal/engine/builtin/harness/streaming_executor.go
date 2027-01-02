package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"pine/internal/llm"
)

type preExecEntry struct {
	done     chan struct{}
	result   ToolResult
	duration time.Duration
}

// streamingToolExecutor 在大模型流式输出期间提前并发执行已就绪的只读/并发安全工具调用，
// 将文件读取与检索 I/O 隐藏在后续 token 生成时间里；流结束后按声明顺序汇合结果，
// 并在同批 run_command 失败时立即级联取消后续有依赖关系的命令。
type streamingToolExecutor struct {
	ctx  context.Context
	reg  *Registry
	emit func(Event)

	mu        sync.Mutex
	inFlight  map[string]*preExecEntry
	preExecOK int
	discarded bool
}

func newStreamingToolExecutor(ctx context.Context, reg *Registry, emit func(Event)) *streamingToolExecutor {
	return &streamingToolExecutor{
		ctx:      ctx,
		reg:      reg,
		emit:     emit,
		inFlight: make(map[string]*preExecEntry),
	}
}

// OnToolCallReady 在流式响应中单条工具调用参数完整到达时触发。
// 仅对明确并发安全且无副作用的工具提前启动后台执行；有副作用工具等待完整批次按序执行。
func (e *streamingToolExecutor) OnToolCallReady(tc llm.ToolCall) {
	if e == nil || e.reg == nil || tc.ID == "" || tc.Name == "" {
		return
	}
	if e.ctx.Err() != nil {
		return
	}
	t, ok := e.reg.Get(tc.Name)
	if !ok || !canExecuteInParallel(t, tc.Arguments) {
		return
	}
	if rt := runtimeContextFrom(e.ctx); rt != nil && rt.canUseTool != nil {
		if allowed, _ := rt.canUseTool(tc.Name, tc.Arguments); !allowed {
			return
		}
	}

	e.mu.Lock()
	if e.discarded {
		e.mu.Unlock()
		return
	}
	if _, exists := e.inFlight[tc.ID]; exists {
		e.mu.Unlock()
		return
	}
	entry := &preExecEntry{done: make(chan struct{})}
	e.inFlight[tc.ID] = entry
	e.mu.Unlock()

	go func() {
		defer close(entry.done)
		start := time.Now()
		entry.result = execSingleTool(e.ctx, e.reg, tc, e.emit)
		entry.duration = time.Since(start)
	}()
}

// Discard 在流式重试或降级非流式前调用，丢弃前一次失败流中已预启动的工具句柄，防止孤儿结果混入。
func (e *streamingToolExecutor) Discard() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.discarded = true
	clear(e.inFlight)
	e.mu.Unlock()
}

// Reset 重置执行器以准备承接新一次流式尝试。
func (e *streamingToolExecutor) Reset() {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.discarded = false
	clear(e.inFlight)
	e.mu.Unlock()
}

// PreExecHits 返回本轮实际命中流式预执行复用的工具次数。
func (e *streamingToolExecutor) PreExecHits() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.preExecOK
}

// ResolveBatch 按 calls 的原始声明顺序完成本轮全部工具执行与结果汇合：
// 1）已预执行的只读工具直接等待收割结果，避免重复执行；
// 2）连续可并发工具并发执行，连续互不冲突路径的 edit_file / write_file 并发落盘；
// 3）同批 run_command 失败时通过子 context 级联取消同批后续尚未开始或运行中的命令，只读工具不受影响。
func (e *streamingToolExecutor) ResolveBatch(calls []llm.ToolCall) ([]ToolResult, []time.Duration) {
	results := make([]ToolResult, len(calls))
	durations := make([]time.Duration, len(calls))
	if e.reg == nil {
		for i, tc := range calls {
			results[i] = ToolResult{Output: "error: unknown tool " + tc.Name, IsError: true}
		}
		return results, durations
	}

	cmdBatchCtx, cancelCmdBatch := context.WithCancel(e.ctx)
	defer cancelCmdBatch()
	var (
		cmdFailMu      sync.Mutex
		cmdBatchFailed bool
		failedCmdDesc  string
	)

	takePreExec := func(id string) *preExecEntry {
		if e == nil || id == "" {
			return nil
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.discarded {
			return nil
		}
		entry := e.inFlight[id]
		if entry != nil {
			delete(e.inFlight, id)
			e.preExecOK++
		}
		return entry
	}

	runOne := func(idx int, tc llm.ToolCall) {
		if entry := takePreExec(tc.ID); entry != nil {
			<-entry.done
			results[idx] = entry.result
			durations[idx] = entry.duration
			return
		}
		execCtx := e.ctx
		if tc.Name == "run_command" {
			cmdFailMu.Lock()
			failed := cmdBatchFailed
			desc := failedCmdDesc
			cmdFailMu.Unlock()
			if failed {
				results[idx] = ToolResult{
					Output:  fmt.Sprintf("<tool_use_error>因同批前序命令（%s）执行失败，本条命令已自动取消，请先定位前序命令报错。</tool_use_error>", desc),
					IsError: true,
				}
				return
			}
			execCtx = cmdBatchCtx
		}
		start := time.Now()
		res := execSingleTool(execCtx, e.reg, tc, e.emit)
		dur := time.Since(start)
		results[idx] = res
		durations[idx] = dur

		if tc.Name == "run_command" && res.IsError {
			cmdFailMu.Lock()
			if !cmdBatchFailed {
				cmdBatchFailed = true
				failedCmdDesc = summarizeCmdForCancel(tc)
			}
			cmdFailMu.Unlock()
			cancelCmdBatch()
		}
	}

	i := 0
	for i < len(calls) {
		t, ok := e.reg.Get(calls[i].Name)
		if !ok {
			runOne(i, calls[i])
			i++
			continue
		}
		if canExecuteInParallel(t, calls[i].Arguments) {
			j := i
			for j < len(calls) {
				nextT, nextOK := e.reg.Get(calls[j].Name)
				if !nextOK || !canExecuteInParallel(nextT, calls[j].Arguments) {
					break
				}
				j++
			}
			if j-i == 1 {
				runOne(i, calls[i])
			} else {
				var wg sync.WaitGroup
				for idx := i; idx < j; idx++ {
					callIdx := idx
					tc := calls[idx]
					wg.Go(func() {
						runOne(callIdx, tc)
					})
				}
				wg.Wait()
			}
			i = j
			continue
		}
		if pathKey, canParallel := parallelWriteTargetPath(calls[i]); canParallel {
			seenPaths := map[string]bool{pathKey: true}
			j := i + 1
			for j < len(calls) {
				nextPath, okNext := parallelWriteTargetPath(calls[j])
				if !okNext || seenPaths[nextPath] {
					break
				}
				seenPaths[nextPath] = true
				j++
			}
			if j-i == 1 {
				runOne(i, calls[i])
			} else {
				var wg sync.WaitGroup
				for idx := i; idx < j; idx++ {
					callIdx := idx
					tc := calls[idx]
					wg.Go(func() {
						runOne(callIdx, tc)
					})
				}
				wg.Wait()
			}
			i = j
			continue
		}
		runOne(i, calls[i])
		i++
	}
	return results, durations
}

func summarizeCmdForCancel(tc llm.ToolCall) string {
	if tc.Arguments != nil {
		if c, ok := tc.Arguments["command"].(string); ok {
			c = strings.TrimSpace(c)
			if len([]rune(c)) > 48 {
				c = string([]rune(c)[:48]) + "…"
			}
			if c != "" {
				return c
			}
		}
	}
	return tc.Name
}
