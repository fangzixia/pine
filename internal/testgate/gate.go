// Package testgate 实现通用自动化自测门禁：受保护基线测试校验、零配置项目自动探测、
// 依赖安装与构建测试执行，以及面向非技术用户的结构化中文自测体检报告生成。
package testgate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/sandbox"
)

// GateSpec 描述自动化自测门禁所需的沙箱、工作目录、可选命令与代码变更清单。
type GateSpec struct {
	SandboxID string
	WorkDir   string
	// InstallCmd 显式依赖安装命令；留空时在探测到锁文件/依赖清单的项目中自动推导。
	InstallCmd string `json:"install_cmd,omitempty"`
	BuildCmd   string
	TestCmd    string
	Changed    []domain.FileChange
	// BaselineHashes 为受保护基线文件（相对工作目录路径 → 期望 SHA-256 十六进制摘要）映射；
	// 非空时 Gate.Run 会读取工作目录中的实际文件比对内容是否被篡改，未提供时退回路径规则检查。
	BaselineHashes map[string]string
}

// GateCheck 表示单条结构化自测检查项（同时服务非技术用户的中文结论与可折叠技术详情）。
type GateCheck struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Category   string `json:"category"` // baseline | build | test | quality
	Status     string `json:"status"`   // passed | failed | skipped
	Summary    string `json:"summary"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Command    string `json:"command,omitempty"`
	Output     string `json:"output,omitempty"`
}

// GateReport 汇总自动化自测门禁的整体结论、结构化检查项与证据。
type GateReport struct {
	Passed          bool                        `json:"passed"`
	Unverified      bool                        `json:"unverified,omitempty"`
	Verified        bool                        `json:"verified,omitempty"`
	AutoDetected    bool                        `json:"auto_detected,omitempty"`
	BuildOK         bool                        `json:"build_ok"`
	TestOK          bool                        `json:"test_ok"`
	BaselineOK      bool                        `json:"baseline_ok"`
	PassedCount     int                         `json:"passed_count"`
	FailedCount     int                         `json:"failed_count"`
	TotalCount      int                         `json:"total_count"`
	BusinessSummary string                      `json:"business_summary,omitempty"`
	Checks          []GateCheck                 `json:"checks,omitempty"`
	PreviewURL      string                      `json:"preview_url,omitempty"`
	Artifacts       []domain.AcceptanceArtifact `json:"artifacts,omitempty"`
	ErrorOutput     string                      `json:"error_output,omitempty"`
	Details         map[string]any              `json:"details"`
}

// FullyVerified 表示门禁确实执行了构建/测试（或静态完整性检查）且未处于未验证或失败状态，
// 用于与仅通过基线路径检查的 Unverified 结论明确区分。
func (r *GateReport) FullyVerified() bool {
	if r == nil {
		return false
	}
	return r.Passed && r.Verified && !r.Unverified
}

// Gate 执行沙箱内自动化自测门禁检查。
type Gate struct{}

// NewGate 创建自动化自测门禁执行器。
func NewGate() *Gate { return &Gate{} }

// cmdOutcome 记录单条沙箱命令的退出码、耗时与输出摘要。
type cmdOutcome struct {
	exitCode   int
	durMS      int64
	outExcerpt string
	res        *sandbox.ExecResult
	err        error
}

func (o cmdOutcome) succeeded() bool {
	return o.err == nil && o.res != nil && o.res.ExitCode == 0
}

// runSandboxCommand 在沙箱中执行单条命令，统一处理日志、耗时与错误摘要。
func runSandboxCommand(ctx context.Context, sbx sandbox.Provider, sandboxID, command string, onLog func(kind, text string)) cmdOutcome {
	if sbx == nil {
		return cmdOutcome{exitCode: -1, err: errors.New("未找到可用的隔离沙箱")}
	}
	if onLog != nil {
		onLog("cmd", "$ "+command)
	}
	started := time.Now()
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: command}, nil)
	dur := time.Since(started).Milliseconds()
	exitCode := -1
	if res != nil {
		exitCode = res.ExitCode
	}
	return cmdOutcome{
		exitCode:   exitCode,
		durMS:      dur,
		outExcerpt: evidenceExcerpt(res),
		res:        res,
		err:        err,
	}
}

// Run 按顺序执行基线保护校验、自动探测（当未显式配置命令时）、依赖安装、构建校验与自动化功能自测。
// 未配置命令且无法探测到可验证项目结构时不会空转判通过，而是标记为 Unverified 且 Passed=false，
// 并在业务摘要中明确「未经自动化测试验证，仅可人工验收」，交由人工验收环境兜底核验。
func (g *Gate) Run(ctx context.Context, sbx sandbox.Provider, spec GateSpec, onLog func(kind, text string)) (*GateReport, error) {
	report := &GateReport{
		BaselineOK: true,
		Details:    map[string]any{},
	}

	// 1. 基线保护：拦截 tests/baseline/ 下（含多仓库挂载子目录、改名与大小写变体）的任何改动，
	// 并在提供 BaselineHashes 时比对工作目录（含 Docker 容器内工作区）中基线文件的实际 SHA-256，防止只改内容不改路径的篡改。
	baseline := evaluateBaselineCheck(ctx, sbx, spec)
	report.Details["baseline"] = map[string]any{
		"hash_checked": baseline.hashChecked,
		"violations":   len(baseline.violations),
	}
	if len(baseline.violations) > 0 {
		report.BaselineOK = false
		report.ErrorOutput = "基线保护拦截: " + strings.Join(baseline.violations, "; ")
		report.addCheck(GateCheck{
			ID:       "baseline",
			Title:    "核心基线保护检查",
			Category: "baseline",
			Status:   "failed",
			Summary:  fmt.Sprintf("检测到受保护的核心基线测试被改动（%s），已自动拦截。", baseline.violations[0]),
			Output:   "命中基线保护规则：\n" + strings.Join(baseline.violations, "\n"),
		})
		report.finalize("核心基线保护未通过，为避免破坏既有功能已阻止发布。")
		return report, nil
	}
	baselineSummary := "未触碰受保护的核心基线测试，既有功能边界安全。"
	if baseline.hashChecked > 0 {
		baselineSummary = fmt.Sprintf("未触碰受保护的核心基线测试，且 %d 个基线文件 SHA-256 哈希校验一致。", baseline.hashChecked)
	}
	report.addCheck(GateCheck{
		ID:       "baseline",
		Title:    "核心基线保护检查",
		Category: "baseline",
		Status:   "passed",
		Summary:  baselineSummary,
	})

	buildCmd := strings.TrimSpace(spec.BuildCmd)
	testCmd := strings.TrimSpace(spec.TestCmd)
	installCmd := strings.TrimSpace(spec.InstallCmd)
	staticHTMLPath := ""
	var detected detectedCommands

	// 2. 零配置自动探测：优先扫描宿主机可直读目录；若为 Docker 等远程沙箱（宿主机路径不可读），则切至沙箱内单次轻量扫描。
	psMode := isWindowsPowerShellSandbox(sbx)
	if strings.TrimSpace(spec.WorkDir) != "" {
		if info, serr := os.Stat(spec.WorkDir); serr == nil && info.IsDir() {
			detected = detectWorkspaceCommands(spec.WorkDir, psMode)
		}
	}
	if !psMode && detected.buildCmd == "" && detected.testCmd == "" && detected.installCmd == "" && detected.staticHTML == "" &&
		sbx != nil && strings.TrimSpace(spec.SandboxID) != "" {
		detected = detectSandboxWorkspaceCommands(ctx, sbx, spec.SandboxID)
	}
	if buildCmd == "" && testCmd == "" {
		if detected.buildCmd != "" || detected.testCmd != "" {
			buildCmd = detected.buildCmd
			testCmd = detected.testCmd
			report.AutoDetected = true
			report.Details["auto_detected_stack"] = detected.stackHint
			if onLog != nil {
				onLog("info", fmt.Sprintf("自动识别项目类型（%s），已启用对应自测命令", detected.stackHint))
			}
		} else if detected.staticHTML != "" {
			staticHTMLPath = detected.staticHTML
			report.AutoDetected = true
			report.Details["auto_detected_stack"] = "static-web"
		}
	}
	if installCmd == "" && detected.installCmd != "" {
		installCmd = detected.installCmd
	}

	// 纯静态 Web 项目结构完整性自检。
	if buildCmd == "" && testCmd == "" && staticHTMLPath != "" {
		started := time.Now()
		valid := false
		if detected.staticHTMLChecked {
			valid = detected.staticHTMLValid
		} else {
			raw, err := os.ReadFile(staticHTMLPath)
			valid = err == nil && len(strings.TrimSpace(string(raw))) > 0
		}
		dur := time.Since(started).Milliseconds()
		if !valid {
			report.ErrorOutput = "静态入口页面 index.html 无法读取或为空"
			report.addCheck(GateCheck{
				ID:         "static_web",
				Title:      "页面结构完整性自检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "应用入口页面为空或损坏，无法正常打开预览。",
				DurationMS: dur,
				Output:     report.ErrorOutput,
			})
			report.finalize("静态页面完整性检查未通过，请让 AI 修复入口页面后再试。")
			return report, nil
		}
		report.BuildOK = true
		report.TestOK = true
		report.Passed = true
		report.Verified = true
		report.addCheck(GateCheck{
			ID:         "static_web",
			Title:      "页面结构完整性自检",
			Category:   "quality",
			Status:     "passed",
			Summary:    "入口页面结构完整、可直接渲染，已准备就绪供您实时预览体验。",
			DurationMS: dur,
		})
		report.finalize("全部基础自检已通过，应用可直接预览体验。")
		return report, nil
	}

	if buildCmd == "" && testCmd == "" {
		report.Unverified = true
		report.Passed = false
		report.Verified = false
		report.ErrorOutput = "项目未配置构建命令或测试命令，自动化门禁无法验证，请在人工验收环境中逐项确认"
		report.addCheck(GateCheck{
			ID:       "unverified",
			Title:    "自动化构建与测试",
			Category: "test",
			Status:   "skipped",
			Summary:  "当前项目未配置且未探测到自动化构建或测试脚本，未经自动化测试验证，仅可人工验收。",
		})
		report.finalize("基线保护通过，但项目暂无自动化测试脚本，未经自动化测试验证，仅可人工验收，请在验收台逐项体验确认。")
		return report, nil
	}

	// 3. 依赖安装检查：在构建与测试之前执行，失败时阻断后续步骤，避免在缺失依赖的环境中产生误导性结论。
	if installCmd != "" {
		outcome := runSandboxCommand(ctx, sbx, spec.SandboxID, installCmd, onLog)
		installed := outcome.succeeded()
		finalCommand := installCmd
		details := map[string]any{
			"command":     installCmd,
			"exit_code":   outcome.exitCode,
			"duration_ms": outcome.durMS,
			"error":       errString(outcome.err),
			"output":      outcome.outExcerpt,
		}
		// package-lock.json 场景探测出的 npm ci 失败时回退 npm install，覆盖锁文件与清单不一致的情况。
		if !installed && installCmd == "npm ci" {
			if onLog != nil {
				onLog("info", "npm ci 安装失败，回退尝试 npm install")
			}
			fallback := runSandboxCommand(ctx, sbx, spec.SandboxID, "npm install", onLog)
			details["fallback_command"] = "npm install"
			details["fallback_exit_code"] = fallback.exitCode
			details["fallback_output"] = fallback.outExcerpt
			if fallback.succeeded() {
				outcome = fallback
				installed = true
				finalCommand = "npm ci（失败回退 npm install）"
				details["command"] = finalCommand
				details["exit_code"] = outcome.exitCode
				details["duration_ms"] = outcome.durMS
				details["output"] = outcome.outExcerpt
			}
		}
		report.Details["install"] = details
		if !installed {
			report.ErrorOutput = fmt.Sprintf("依赖安装失败: %v %s", outcome.err, resStderr(outcome.res))
			report.addCheck(GateCheck{
				ID:         "install",
				Title:      "项目依赖安装检查",
				Category:   "build",
				Status:     "failed",
				Summary:    "项目依赖安装失败，构建与自动化测试无法继续，请依据下方日志修复依赖配置后重试。",
				DurationMS: outcome.durMS,
				Command:    installCmd,
				Output:     outcome.outExcerpt,
			})
			report.finalize("项目依赖安装未通过，构建与自动化测试未能执行，需要修复后再验收。")
			return report, nil
		}
		report.addCheck(GateCheck{
			ID:         "install",
			Title:      "项目依赖安装检查",
			Category:   "build",
			Status:     "passed",
			Summary:    "项目依赖已安装完成，构建与测试环境已就绪。",
			DurationMS: outcome.durMS,
			Command:    finalCommand,
			Output:     outcome.outExcerpt,
		})
	}

	// 4. 应用构建检查
	if buildCmd != "" {
		outcome := runSandboxCommand(ctx, sbx, spec.SandboxID, buildCmd, onLog)
		report.Details["build"] = map[string]any{
			"command":     buildCmd,
			"exit_code":   outcome.exitCode,
			"duration_ms": outcome.durMS,
			"error":       errString(outcome.err),
			"output":      outcome.outExcerpt,
		}
		if !outcome.succeeded() {
			report.ErrorOutput = fmt.Sprintf("构建失败: %v %s", outcome.err, resStderr(outcome.res))
			report.addCheck(GateCheck{
				ID:         "build",
				Title:      "应用构建与打包检查",
				Category:   "build",
				Status:     "failed",
				Summary:    "应用构建未通过，可能存在语法或依赖问题，AI 可根据下方报错自动修复。",
				DurationMS: outcome.durMS,
				Command:    buildCmd,
				Output:     outcome.outExcerpt,
			})
			report.finalize("应用构建未通过，需要修复后再进入验收。")
			return report, nil
		}
		report.addCheck(GateCheck{
			ID:         "build",
			Title:      "应用构建与打包检查",
			Category:   "build",
			Status:     "passed",
			Summary:    "应用已成功完成构建打包，页面与逻辑均可正常装配。",
			DurationMS: outcome.durMS,
			Command:    buildCmd,
			Output:     outcome.outExcerpt,
		})
	}
	report.BuildOK = true

	// 5. 自动化功能自测
	if testCmd != "" {
		outcome := runSandboxCommand(ctx, sbx, spec.SandboxID, testCmd, onLog)
		report.Details["test"] = map[string]any{
			"command":     testCmd,
			"exit_code":   outcome.exitCode,
			"duration_ms": outcome.durMS,
			"error":       errString(outcome.err),
			"output":      outcome.outExcerpt,
		}
		if !outcome.succeeded() {
			report.ErrorOutput = fmt.Sprintf("测试门禁失败: %v %s", outcome.err, resStderr(outcome.res))
			report.addCheck(GateCheck{
				ID:         "unit_test",
				Title:      "自动化功能自测",
				Category:   "test",
				Status:     "failed",
				Summary:    "部分自动化功能测试用例未通过，系统已记录失败细节供 AI 定位修复。",
				DurationMS: outcome.durMS,
				Command:    testCmd,
				Output:     outcome.outExcerpt,
			})
			report.finalize("构建已通过，但自动化功能自测发现问题，需要修复后再验收。")
			return report, nil
		}
		report.addCheck(GateCheck{
			ID:         "unit_test",
			Title:      "自动化功能自测",
			Category:   "test",
			Status:     "passed",
			Summary:    "自动化功能测试全部通过，核心逻辑符合预期。",
			DurationMS: outcome.durMS,
			Command:    testCmd,
			Output:     outcome.outExcerpt,
		})
		report.TestOK = true
		report.Passed = true
		report.Verified = true
		report.finalize("全部自动化自测项均已通过，应用已就绪，请进入验收台体验确认。")
		return report, nil
	}

	// 仅配置或探测到构建命令、尚未包含自动化测试脚本时，如实记录并提示人工重点体验。
	report.addCheck(GateCheck{
		ID:       "unit_test",
		Title:    "自动化功能自测",
		Category: "test",
		Status:   "skipped",
		Summary:  "应用构建已通过，但当前项目尚未包含自动化测试脚本，未经自动化测试验证，仅可人工验收。",
	})
	report.Passed = true
	report.Verified = true
	report.finalize("应用构建与基线保护均已通过，但未运行自动化测试，未经自动化测试验证，仅可人工验收；请在下方实时预览中亲自体验并核对验收清单。")
	return report, nil
}

func (r *GateReport) addCheck(c GateCheck) {
	r.Checks = append(r.Checks, c)
}

func (r *GateReport) finalize(summary string) {
	passed, failed := 0, 0
	for _, c := range r.Checks {
		switch c.Status {
		case "passed":
			passed++
		case "failed":
			failed++
		}
	}
	r.PassedCount = passed
	r.FailedCount = failed
	r.TotalCount = len(r.Checks)
	r.BusinessSummary = summary
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// evidenceExcerpt 生成命令输出的证据摘要（保留末尾 1200 个字符，便于定位失败原因）。
func evidenceExcerpt(res *sandbox.ExecResult) string {
	if res == nil {
		return ""
	}
	combined := strings.TrimSpace(res.Stdout + "\n" + res.Stderr)
	runes := []rune(combined)
	if len(runes) > 1200 {
		return "…" + string(runes[len(runes)-1200:])
	}
	return combined
}

func resStderr(res *sandbox.ExecResult) string {
	if res == nil {
		return ""
	}
	return res.Stderr + "\n" + res.Stdout
}
