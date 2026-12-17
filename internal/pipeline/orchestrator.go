// Package pipeline 定义需求研发流水线执行器契约，统一支持脚本化 MockRunner 与真实沙箱 Agent/门禁执行。
package pipeline

import (
	"fmt"
	"time"

	"matrix/internal/domain"
)

// ScriptLog 定义模拟或真实执行过程中产生的一条带时间戳增量日志。
type ScriptLog struct {
	Offset time.Duration
	Kind   string
	Text   string
}

// JobRunner 定义异步研发任务执行接口，实现第一阶段 Mock 与第二阶段真实 Worker 的无缝替换。
type JobRunner interface {
	Mode() string
	BuildDevelopScript(req domain.Requirement, round int, instruction string) []ScriptLog
	BuildTestScript(req domain.Requirement, round int) (logs []ScriptLog, passed bool)
	BuildDeployScript(version, slot string) []ScriptLog
}

// MockRunner 提供脚本化的确定性研发流水线模拟执行器，用于无外部依赖的端到端演示与基线测试。
type MockRunner struct{}

// NewMockRunner 创建模拟执行器实例。
func NewMockRunner() *MockRunner { return &MockRunner{} }

// Mode 返回执行器模式标识。
func (m *MockRunner) Mode() string { return "mock" }

// BuildDevelopScript 生成贴合真实研发过程的 AI 开发增量日志序列。
func (m *MockRunner) BuildDevelopScript(req domain.Requirement, round int, instruction string) []ScriptLog {
	return []ScriptLog{
		{Offset: 200 * time.Millisecond, Kind: "ai", Text: fmt.Sprintf("✦ 理解第 %d 轮需求 #%d：%s", round, req.SeqNumber, req.Title)},
		{Offset: 600 * time.Millisecond, Kind: "read", Text: "读取项目仓库 AGENTS.md 与编码规范"},
		{Offset: 1000 * time.Millisecond, Kind: "read", Text: "分析关联路由与领域模型文件"},
		{Offset: 1500 * time.Millisecond, Kind: "ai", Text: "✦ 制定实施计划并开始增量修改（指令：" + instruction + "）"},
		{Offset: 2100 * time.Millisecond, Kind: "edit", Text: "更新核心业务实现与单元测试文件 (+48 -6)"},
		{Offset: 2600 * time.Millisecond, Kind: "ok", Text: "✓ 本轮代码变更已提交至分支 " + req.BranchName},
	}
}

// BuildTestScript 生成自动化门禁测试日志，首轮演示失败回流、第 2 轮起全部通过。
func (m *MockRunner) BuildTestScript(_ domain.Requirement, round int) ([]ScriptLog, bool) {
	if round <= 1 {
		return []ScriptLog{
			{Offset: 200 * time.Millisecond, Kind: "cmd", Text: "$ go vet ./... && go test -race ./..."},
			{Offset: 600 * time.Millisecond, Kind: "ok", Text: "  ✓ 17 tests passed"},
			{Offset: 900 * time.Millisecond, Kind: "err", Text: "  ✗ 1 test failed（边界条件校验未通过，准备交给 AI 自动修复）"},
		}, false
	}
	return []ScriptLog{
		{Offset: 200 * time.Millisecond, Kind: "cmd", Text: "$ go vet ./... && go test -race ./..."},
		{Offset: 600 * time.Millisecond, Kind: "ok", Text: "  ✓ 18 / 18 单元测试全部通过"},
		{Offset: 1000 * time.Millisecond, Kind: "cmd", Text: "$ npx playwright test"},
		{Offset: 1400 * time.Millisecond, Kind: "ok", Text: "  ✓ 6 / 6 E2E 校验通过，已采集预览截图与健康探活快照"},
	}, true
}

// BuildDeployScript 生成蓝绿发布流水线日志。
func (m *MockRunner) BuildDeployScript(version, slot string) []ScriptLog {
	return []ScriptLog{
		{Offset: 200 * time.Millisecond, Kind: "cmd", Text: fmt.Sprintf("[deployer] 构建 %s 并启动 %s 槽位", version, slot)},
		{Offset: 600 * time.Millisecond, Kind: "ok", Text: "✓ GET /api/health -> 200 OK (3/3)"},
		{Offset: 900 * time.Millisecond, Kind: "ok", Text: fmt.Sprintf("✓ 入口流量已零中断切换至 %s 槽位", slot)},
	}
}
