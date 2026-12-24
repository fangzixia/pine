package testgate

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"matrix/internal/sandbox"
)

// CLISampleRun 记录 CLI 工具单次真实试跑的命令、退出码与输出，供验收台向用户展示。
type CLISampleRun struct {
	Label      string `json:"label"`
	Command    string `json:"command"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Passed     bool   `json:"passed"`
}

// CLIVerifyResult 汇总 CLI 项目专项运行体检结果与试跑样例输出。
type CLIVerifyResult struct {
	Check   GateCheck      `json:"check"`
	Samples []CLISampleRun `json:"samples,omitempty"`
}

// cliEntry 描述探测到的 CLI 入口命令与版本命令能力。
type cliEntry struct {
	helpCmd    string
	versionCmd string
	hasVersion bool
}

// scriptFileRefRe 从 npm 脚本命令中提取可能实现 CLI 的脚本文件路径，用于静态判断版本命令能力。
var scriptFileRefRe = regexp.MustCompile(`[A-Za-z0-9_./@-]+\.(?:js|mjs|cjs|ts|mts|cts)`)

// RunCLISmokeCheck 针对 CLI 项目自动探测可执行入口并执行真实运行冒烟体检：
//  1. 依次执行帮助命令（--help），要求退出码为 0 且输出非空；
//  2. 当源码具备版本信息能力（含 --version / version 关键字）时追加执行 --version，记录为第二条样例，
//     版本命令失败则整体判定 failed 并说明版本命令异常。
//
// 最多执行 2 条样例；无可用入口或缺少运行环境时返回 skipped。
func RunCLISmokeCheck(ctx context.Context, sbx sandbox.Provider, sandboxID, workDir string) CLIVerifyResult {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return CLIVerifyResult{
			Check: GateCheck{
				ID:       "cli_smoke",
				Title:    "命令行运行与帮助说明体检",
				Category: "quality",
				Status:   "skipped",
				Summary:  "当前无运行中的隔离环境，已跳过命令行试跑体检。",
			},
		}
	}

	entry := detectCLIEntry(workDir)
	if entry.helpCmd == "" {
		return CLIVerifyResult{
			Check: GateCheck{
				ID:       "cli_smoke",
				Title:    "命令行运行与帮助说明体检",
				Category: "quality",
				Status:   "skipped",
				Summary:  "未自动识别到 CLI 入口命令，请在下方试跑台中手动输入命令体验。",
			},
		}
	}

	runSample := func(label, cmd string) CLISampleRun {
		startedAt := time.Now()
		res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
			Command: cmd,
			Timeout: 20 * time.Second,
		}, nil)
		dur := time.Since(startedAt).Milliseconds()
		exitCode := -1
		if res != nil {
			exitCode = res.ExitCode
		}
		out := evidenceExcerpt(res)
		passed := err == nil && res != nil && res.ExitCode == 0 && strings.TrimSpace(out) != ""
		return CLISampleRun{
			Label:      label,
			Command:    cmd,
			ExitCode:   exitCode,
			Output:     out,
			Error:      errString(err),
			DurationMS: dur,
			Passed:     passed,
		}
	}

	started := time.Now()
	helpSample := runSample("帮助说明检查 (--help)", entry.helpCmd)
	samples := []CLISampleRun{helpSample}
	if !helpSample.Passed {
		errDetail := helpSample.Output
		if helpSample.Error != "" {
			errDetail = fmt.Sprintf("%s\n%s", helpSample.Error, helpSample.Output)
		}
		return CLIVerifyResult{
			Check: GateCheck{
				ID:         "cli_smoke",
				Title:      "命令行运行与帮助说明体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "命令行工具启动或输出帮助信息失败，请交由 AI 修复入口与参数解析。",
				DurationMS: time.Since(started).Milliseconds(),
				Command:    entry.helpCmd,
				Output:     strings.TrimSpace(errDetail),
			},
			Samples: samples,
		}
	}

	outputParts := []string{"$ " + entry.helpCmd + "\n" + helpSample.Output}
	if entry.hasVersion {
		versionSample := runSample("版本信息检查 (--version)", entry.versionCmd)
		samples = append(samples, versionSample)
		if !versionSample.Passed {
			detail := versionSample.Output
			if versionSample.Error != "" {
				detail = fmt.Sprintf("%s\n%s", versionSample.Error, versionSample.Output)
			}
			return CLIVerifyResult{
				Check: GateCheck{
					ID:         "cli_smoke",
					Title:      "命令行运行与帮助说明体检",
					Category:   "quality",
					Status:     "failed",
					Summary:    fmt.Sprintf("帮助信息输出正常，但版本命令（--version）执行异常（退出码 %d），请检查版本信息实现。", versionSample.ExitCode),
					DurationMS: time.Since(started).Milliseconds(),
					Command:    entry.versionCmd,
					Output:     strings.TrimSpace(detail),
				},
				Samples: samples,
			}
		}
		outputParts = append(outputParts, "$ "+entry.versionCmd+"\n"+versionSample.Output)
		return CLIVerifyResult{
			Check: GateCheck{
				ID:         "cli_smoke",
				Title:      "命令行运行与帮助说明体检",
				Category:   "quality",
				Status:     "passed",
				Summary:    "命令行工具可正常启动，帮助说明与版本信息（--version）均正常输出，退出状态正常。",
				DurationMS: time.Since(started).Milliseconds(),
				Command:    entry.helpCmd,
				Output:     strings.Join(outputParts, "\n\n"),
			},
			Samples: samples,
		}
	}

	return CLIVerifyResult{
		Check: GateCheck{
			ID:         "cli_smoke",
			Title:      "命令行运行与帮助说明体检",
			Category:   "quality",
			Status:     "passed",
			Summary:    "命令行工具可正常启动并输出清晰的帮助用法，退出状态正常。",
			DurationMS: time.Since(started).Milliseconds(),
			Command:    entry.helpCmd,
			Output:     helpSample.Output,
		},
		Samples: samples,
	}
}

// detectCLIHelpCommand 从工作目录自动探测常见 CLI 项目的可执行帮助命令（内部委托 detectCLIEntry）。
func detectCLIHelpCommand(workDir string) string {
	return detectCLIEntry(workDir).helpCmd
}

// detectCLIEntry 静态探测 CLI 入口：
//   - Go：扫描 cmd/ 下首个入口目录（多入口时按目录名排序确定性选择），无 cmd 时回退根目录 main.go；
//   - Node：读取 package.json 的 bin 字段（字符串或对象，对象按 key 排序取首个），无 bin 时回退 demo/example 等演示脚本；
//   - Python：探测 cli.py / main.py。
func detectCLIEntry(workDir string) cliEntry {
	if strings.TrimSpace(workDir) == "" {
		return cliEntry{}
	}
	// 1. Go CLI
	if fileExists(workDir, "go.mod") {
		if entries, err := os.ReadDir(filepath.Join(workDir, "cmd")); err == nil {
			// 多入口场景下优先选择包含 main.go 的 cmd 子目录，避免把非可执行辅助目录误当 CLI 入口。
			firstDir := ""
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				if firstDir == "" {
					firstDir = e.Name()
				}
				if fileExists(filepath.Join(workDir, "cmd", e.Name()), "main.go") {
					firstDir = e.Name()
					break
				}
			}
			if firstDir != "" {
				helpCmd := "go run ./cmd/" + firstDir + " --help"
				return cliEntry{
					helpCmd:    helpCmd,
					versionCmd: versionCommandFor(helpCmd),
					hasVersion: goSourceHasVersion(filepath.Join(workDir, "cmd", firstDir), true),
				}
			}
		}
		if fileExists(workDir, "main.go") {
			helpCmd := "go run . --help"
			return cliEntry{
				helpCmd:    helpCmd,
				versionCmd: versionCommandFor(helpCmd),
				// 根目录入口只扫描同目录 Go 源码，避免仓库内其它模块的 version 字样误触发版本命令。
				hasVersion: goSourceHasVersion(workDir, false),
			}
		}
	}

	// 2. Node CLI
	if raw, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
		var pkg struct {
			Bin     json.RawMessage   `json:"bin"`
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			binPath := ""
			if len(pkg.Bin) > 0 {
				var single string
				if json.Unmarshal(pkg.Bin, &single) == nil {
					binPath = strings.TrimSpace(single)
				}
				if binPath == "" {
					var multi map[string]string
					if json.Unmarshal(pkg.Bin, &multi) == nil {
						for _, k := range slices.Sorted(maps.Keys(multi)) {
							if s := strings.TrimSpace(multi[k]); s != "" {
								binPath = s
								break
							}
						}
					}
				}
			}
			if binPath != "" {
				rel := strings.TrimPrefix(strings.ReplaceAll(binPath, "\\", "/"), "./")
				helpCmd := "node " + rel + " --help"
				return cliEntry{
					helpCmd:    helpCmd,
					versionCmd: versionCommandFor(helpCmd),
					hasVersion: filesContainVersion(workDir, []string{rel}),
				}
			}
			// 无 bin 字段时，从 package.json 的演示/示例脚本推导真实试跑命令。
			for _, name := range []string{"demo", "example", "sample", "cli", "demo:cli"} {
				script, ok := pkg.Scripts[name]
				if !ok || isPlaceholderScript(script) {
					continue
				}
				helpCmd := fmt.Sprintf("npm run %s -- --help", name)
				refs := scriptFileRefRe.FindAllString(script, -1)
				return cliEntry{
					helpCmd:    helpCmd,
					versionCmd: versionCommandFor(helpCmd),
					hasVersion: filesContainVersion(workDir, refs),
				}
			}
		}
	}

	// 3. Python CLI
	for _, py := range []string{"cli.py", "main.py"} {
		if fileExists(workDir, py) {
			helpCmd := "python " + py + " --help"
			return cliEntry{
				helpCmd:    helpCmd,
				versionCmd: versionCommandFor(helpCmd),
				hasVersion: fileContains(workDir, py, "--version") || fileContains(workDir, py, "version"),
			}
		}
	}
	return cliEntry{}
}

func versionCommandFor(helpCmd string) string {
	if before, ok := strings.CutSuffix(helpCmd, " --help"); ok {
		return before + " --version"
	}
	return helpCmd + " --version"
}

// goSourceHasVersion 检查 Go 入口目录中非测试源码是否声明了版本能力（--version 或 version 关键字）。
func goSourceHasVersion(dir string, recursive bool) bool {
	hasKeyword := func(p string) bool {
		raw, err := os.ReadFile(p)
		if err != nil {
			return false
		}
		lower := strings.ToLower(string(raw))
		return strings.Contains(lower, "--version") || strings.Contains(lower, "version")
	}
	if !recursive {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			if hasKeyword(filepath.Join(dir, e.Name())) {
				return true
			}
		}
		return false
	}
	found := false
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.IsDir() {
			if p != dir && skipScanDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go") && hasKeyword(p) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// filesContainVersion 检查相对工作区的源码文件是否包含版本相关关键字（--version 或 version）。
func filesContainVersion(workDir string, relPaths []string) bool {
	for _, rel := range relPaths {
		rel = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(rel, "\\", "/"), "./"))
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		lower := strings.ToLower(string(raw))
		if strings.Contains(lower, "--version") || strings.Contains(lower, "version") {
			return true
		}
	}
	return false
}
