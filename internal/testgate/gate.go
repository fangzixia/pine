// Package testgate 实现通用自动化自测门禁：受保护基线测试校验、零配置项目自动探测、
// 构建与自动化测试执行，以及面向非技术用户的结构化中文自测体检报告生成。
package testgate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"matrix/internal/domain"
	"matrix/internal/sandbox"
)

// GateSpec 描述自动化自测门禁所需的沙箱、工作目录、可选命令与代码变更清单。
type GateSpec struct {
	SandboxID string
	WorkDir   string
	BuildCmd  string
	TestCmd   string
	Changed   []domain.FileChange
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

// Gate 执行沙箱内自动化自测门禁检查。
type Gate struct{}

// NewGate 创建自动化自测门禁执行器。
func NewGate() *Gate { return &Gate{} }

// Run 按顺序执行基线保护校验、自动探测（当未显式配置命令时）、构建校验与自动化功能自测。
// 未配置命令且无法探测到可验证项目结构时不会空转判通过，而是标记为 Unverified，交由人工验收环境兜底核验。
func (g *Gate) Run(ctx context.Context, sbx sandbox.Provider, spec GateSpec, onLog func(kind, text string)) (*GateReport, error) {
	report := &GateReport{
		BaselineOK: true,
		Details:    map[string]any{},
	}

	// 1. 基线保护：禁止 AI 修改 tests/baseline/ 下（含多仓库挂载子目录内）的受保护测试文件。
	for _, fc := range spec.Changed {
		normalized := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(fc.Path), "\\", "/"), "./")
		if strings.HasPrefix(normalized, "tests/baseline/") || strings.Contains("/"+normalized, "/tests/baseline/") {
			report.BaselineOK = false
			report.ErrorOutput = fmt.Sprintf("检测到受保护基线测试被修改: %s", fc.Path)
			report.addCheck(GateCheck{
				ID:       "baseline",
				Title:    "核心基线保护检查",
				Category: "baseline",
				Status:   "failed",
				Summary:  fmt.Sprintf("检测到受保护的核心回归测试被改动（%s），已自动拦截。", fc.Path),
				Output:   report.ErrorOutput,
			})
			report.finalize("核心基线保护未通过，为避免破坏既有功能已阻止发布。")
			return report, nil
		}
	}
	report.addCheck(GateCheck{
		ID:       "baseline",
		Title:    "核心基线保护检查",
		Category: "baseline",
		Status:   "passed",
		Summary:  "未触碰受保护的核心基线测试，既有功能边界安全。",
	})

	buildCmd := strings.TrimSpace(spec.BuildCmd)
	testCmd := strings.TrimSpace(spec.TestCmd)
	staticHTMLPath := ""

	// 2. 零配置自动探测：当项目未显式填写构建/测试命令时，根据工作区实际工程结构自动推导。
	if buildCmd == "" && testCmd == "" && strings.TrimSpace(spec.WorkDir) != "" {
		detected := detectWorkspaceCommands(spec.WorkDir)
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

	// 纯静态 Web 项目结构完整性自检。
	if buildCmd == "" && testCmd == "" && staticHTMLPath != "" {
		started := time.Now()
		raw, err := os.ReadFile(staticHTMLPath)
		dur := time.Since(started).Milliseconds()
		content := strings.TrimSpace(string(raw))
		if err != nil || len(content) == 0 {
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
		report.ErrorOutput = "项目未配置构建命令或测试命令，自动化门禁无法验证，请在人工验收环境中逐项确认"
		report.addCheck(GateCheck{
			ID:       "unverified",
			Title:    "自动化构建与测试",
			Category: "test",
			Status:   "skipped",
			Summary:  "当前项目未配置且未探测到自动化构建或测试脚本，建议在下方实时预览中亲自体验核对。",
		})
		report.finalize("基线保护通过，但项目暂无自动化测试脚本，请在验收台逐项体验确认。")
		return report, nil
	}

	// 3. 应用构建检查
	if buildCmd != "" {
		if onLog != nil {
			onLog("cmd", "$ "+buildCmd)
		}
		started := time.Now()
		res, err := sbx.Exec(ctx, spec.SandboxID, sandbox.ExecCmd{Command: buildCmd}, nil)
		dur := time.Since(started).Milliseconds()
		exitCode := -1
		if res != nil {
			exitCode = res.ExitCode
		}
		outExcerpt := evidenceExcerpt(res)
		report.Details["build"] = map[string]any{
			"command":     buildCmd,
			"exit_code":   exitCode,
			"duration_ms": dur,
			"error":       errString(err),
			"output":      outExcerpt,
		}
		if err != nil || res == nil || res.ExitCode != 0 {
			report.ErrorOutput = fmt.Sprintf("构建失败: %v %s", err, resStderr(res))
			report.addCheck(GateCheck{
				ID:         "build",
				Title:      "应用构建与打包检查",
				Category:   "build",
				Status:     "failed",
				Summary:    "应用构建未通过，可能存在语法或依赖问题，AI 可根据下方报错自动修复。",
				DurationMS: dur,
				Command:    buildCmd,
				Output:     outExcerpt,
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
			DurationMS: dur,
			Command:    buildCmd,
			Output:     outExcerpt,
		})
	}
	report.BuildOK = true

	// 4. 自动化功能自测
	if testCmd != "" {
		if onLog != nil {
			onLog("cmd", "$ "+testCmd)
		}
		started := time.Now()
		res, err := sbx.Exec(ctx, spec.SandboxID, sandbox.ExecCmd{Command: testCmd}, nil)
		dur := time.Since(started).Milliseconds()
		exitCode := -1
		if res != nil {
			exitCode = res.ExitCode
		}
		outExcerpt := evidenceExcerpt(res)
		report.Details["test"] = map[string]any{
			"command":     testCmd,
			"exit_code":   exitCode,
			"duration_ms": dur,
			"error":       errString(err),
			"output":      outExcerpt,
		}
		if err != nil || res == nil || res.ExitCode != 0 {
			report.ErrorOutput = fmt.Sprintf("测试门禁失败: %v %s", err, resStderr(res))
			report.addCheck(GateCheck{
				ID:         "unit_test",
				Title:      "自动化功能自测",
				Category:   "test",
				Status:     "failed",
				Summary:    "部分自动化功能测试用例未通过，系统已记录失败细节供 AI 定位修复。",
				DurationMS: dur,
				Command:    testCmd,
				Output:     outExcerpt,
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
			DurationMS: dur,
			Command:    testCmd,
			Output:     outExcerpt,
		})
		report.TestOK = true
		report.Passed = true
		report.finalize("全部自动化自测项均已通过，应用已就绪，请进入验收台体验确认。")
		return report, nil
	}

	// 仅配置或探测到构建命令、尚未包含自动化测试脚本时，如实记录并提示人工重点体验。
	report.addCheck(GateCheck{
		ID:       "unit_test",
		Title:    "自动化功能自测",
		Category: "test",
		Status:   "skipped",
		Summary:  "应用构建已通过，但当前项目尚未包含自动化测试脚本，建议在下方实时预览中逐项体验确认。",
	})
	report.Passed = true
	report.finalize("应用构建与基线保护均已通过，请在下方实时预览中亲自体验并核对验收清单。")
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

type detectedCommands struct {
	buildCmd   string
	testCmd    string
	staticHTML string
	stackHint  string
}

// detectWorkspaceCommands 扫描工作区根目录及一层子目录，自动探测常见技术栈的构建与测试命令。
func detectWorkspaceCommands(workDir string) detectedCommands {
	candidates := []string{workDir}
	if entries, err := os.ReadDir(workDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			candidates = append(candidates, filepath.Join(workDir, e.Name()))
		}
	}

	for _, dir := range candidates {
		relPrefix := ""
		if dir != workDir {
			if rel, err := filepath.Rel(workDir, dir); err == nil && rel != "." {
				relPrefix = filepath.ToSlash(rel)
			}
		}
		wrap := func(cmd string) string {
			if cmd == "" || relPrefix == "" {
				return cmd
			}
			return fmt.Sprintf("cd %s && %s", relPrefix, cmd)
		}

		// Node.js / 前端项目
		if raw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
			var pkg struct {
				Scripts map[string]string `json:"scripts"`
			}
			if json.Unmarshal(raw, &pkg) == nil {
				var bCmd, tCmd string
				if strings.TrimSpace(pkg.Scripts["build"]) != "" {
					bCmd = wrap("npm run build")
				}
				if ts := strings.TrimSpace(pkg.Scripts["test"]); ts != "" && !strings.Contains(ts, "no test specified") {
					tCmd = wrap("npm test")
				}
				if bCmd != "" || tCmd != "" {
					return detectedCommands{buildCmd: bCmd, testCmd: tCmd, stackHint: "Node.js / Web"}
				}
			}
		}

		// Go 项目
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return detectedCommands{
				buildCmd:  wrap("go build ./..."),
				testCmd:   wrap("go test ./..."),
				stackHint: "Go",
			}
		}

		// Python 项目
		if hasAnyFile(dir, "pytest.ini", "pyproject.toml") {
			if hasAnyFile(dir, "tests", "test") {
				return detectedCommands{
					testCmd:   wrap("pytest"),
					stackHint: "Python",
				}
			}
		}

		// Rust 项目
		if _, err := os.Stat(filepath.Join(dir, "Cargo.toml")); err == nil {
			return detectedCommands{
				buildCmd:  wrap("cargo check"),
				testCmd:   wrap("cargo test"),
				stackHint: "Rust",
			}
		}
	}

	// 纯静态 Web 页面兜底探测
	for _, dir := range candidates {
		for _, sub := range []string{"", "dist", "public", "build"} {
			p := filepath.Join(dir, sub, "index.html")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return detectedCommands{staticHTML: p, stackHint: "Static Web"}
			}
		}
	}
	return detectedCommands{}
}

func hasAnyFile(dir string, names ...string) bool {
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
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
