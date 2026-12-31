package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"pine/internal/llm"
)

const (
	// cacheBreakMinDropTokens 是触发非预期 Prompt Cache 击穿告警的最小 Token 降幅。
	cacheBreakMinDropTokens int64 = 2000
)

// promptCacheMonitor 追踪相邻轮次的 System Prompt 哈希、工具 Schema 哈希与模型名称，
// 结合服务端返回的 cached_input_tokens 检测非预期 Prompt Cache 击穿并定位具体原因。
type promptCacheMonitor struct {
	initialized         bool
	prevSystemHash      string
	prevToolsHash       string
	prevModel           string
	prevCachedTokens    int64
	expectNextDrop      bool
	pendingReason       string
	breakCount          int
	lastBreakDiagnostic string
}

func newPromptCacheMonitor() *promptCacheMonitor {
	return &promptCacheMonitor{}
}

// notifyExpectedDrop 标记下一轮的缓存下降属于预期行为（如主动压缩、冷恢复清理或降级切换），不记为异常击穿。
func (m *promptCacheMonitor) notifyExpectedDrop() {
	if m == nil {
		return
	}
	m.expectNextDrop = true
}

// recordBeforeCall 在发起单轮模型调用前采样前缀指纹并识别客户端侧变化。
func (m *promptCacheMonitor) recordBeforeCall(model string, msgs []llm.Message, toolDefs []llm.ToolDef) {
	if m == nil {
		return
	}
	var sysBuf strings.Builder
	for _, msg := range msgs {
		if msg.Role == "system" {
			sysBuf.WriteString(msg.Content)
			sysBuf.WriteByte('\n')
		}
	}
	sysHash := sha256HexString(sysBuf.String())
	toolsRaw, _ := json.Marshal(toolDefs)
	toolsHash := sha256HexString(string(toolsRaw))

	if !m.initialized {
		m.initialized = true
		m.prevSystemHash = sysHash
		m.prevToolsHash = toolsHash
		m.prevModel = model
		return
	}

	var reasons []string
	if sysHash != m.prevSystemHash {
		reasons = append(reasons, "system_prompt_changed")
	}
	if toolsHash != m.prevToolsHash {
		reasons = append(reasons, "tool_schemas_changed")
	}
	if model != m.prevModel {
		reasons = append(reasons, fmt.Sprintf("model_changed(%s->%s)", m.prevModel, model))
	}
	m.pendingReason = strings.Join(reasons, ",")
	m.prevSystemHash = sysHash
	m.prevToolsHash = toolsHash
	m.prevModel = model
}

// recordAfterCall 在收到本轮真实 Usage 后判断缓存命中是否发生非预期骤降。
func (m *promptCacheMonitor) recordAfterCall(cachedInputTokens int64) (broke bool, diagnostic string) {
	if m == nil {
		return false, ""
	}
	defer func() {
		m.prevCachedTokens = cachedInputTokens
		m.expectNextDrop = false
		m.pendingReason = ""
	}()

	if m.expectNextDrop || m.prevCachedTokens <= 0 {
		return false, ""
	}
	drop := m.prevCachedTokens - cachedInputTokens
	if drop >= cacheBreakMinDropTokens && drop*100 >= m.prevCachedTokens*30 {
		m.breakCount++
		reason := m.pendingReason
		if reason == "" {
			reason = "ttl_or_server_eviction"
		}
		diag := fmt.Sprintf("Prompt Cache 非预期回落（%d → %d tokens，降幅 %d，归因：%s）",
			m.prevCachedTokens, cachedInputTokens, drop, reason)
		m.lastBreakDiagnostic = diag
		return true, diag
	}
	return false, ""
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
