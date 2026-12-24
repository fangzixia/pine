package testgate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	DurationMS int64  `json:"duration_ms"`
	Passed     bool   `json:"passed"`
}

// CLIVerifyResult 汇总 CLI 项目专项运行体检结果与试跑样例输出。
type CLIVerifyResult struct {
	Check   GateCheck      `json:"check"`
	Samples []CLISampleRun `json:"samples,omitempty"`
}

// RunCLISmokeCheck 针对 CLI 项目自动探测可执行入口并运行 `--help` 真实运行冒烟测试，
// 验证工具可正常启动、输出清晰用法说明且退出码为 0。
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

	helpCmd := detectCLIHelpCommand(workDir)
	if helpCmd == "" {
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

	started := time.Now()
	res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
		Command: helpCmd,
		Timeout: 20 * time.Second,
	}, nil)
	dur := time.Since(started).Milliseconds()
	exitCode := -1
	if res != nil {
		exitCode = res.ExitCode
	}
	out := evidenceExcerpt(res)
	passed := err == nil && res != nil && res.ExitCode == 0 && strings.TrimSpace(out) != ""

	sample := CLISampleRun{
		Label:      "帮助说明检查 (--help)",
		Command:    helpCmd,
		ExitCode:   exitCode,
		Output:     out,
		DurationMS: dur,
		Passed:     passed,
	}

	if !passed {
		errDetail := out
		if err != nil {
			errDetail = fmt.Sprintf("%v\n%s", err, out)
		}
		return CLIVerifyResult{
			Check: GateCheck{
				ID:         "cli_smoke",
				Title:      "命令行运行与帮助说明体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "命令行工具启动或输出帮助信息失败，请交由 AI 修复入口与参数解析。",
				DurationMS: dur,
				Command:    helpCmd,
				Output:     strings.TrimSpace(errDetail),
			},
			Samples: []CLISampleRun{sample},
		}
	}

	return CLIVerifyResult{
		Check: GateCheck{
			ID:         "cli_smoke",
			Title:      "命令行运行与帮助说明体检",
			Category:   "quality",
			Status:     "passed",
			Summary:    "命令行工具可正常启动并输出清晰的帮助用法，退出状态正常。",
			DurationMS: dur,
			Command:    helpCmd,
			Output:     out,
		},
		Samples: []CLISampleRun{sample},
	}
}

// detectCLIHelpCommand 从工作目录自动探测常见 CLI 项目的可执行帮助命令。
func detectCLIHelpCommand(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	// 1. Go CLI：优先探测 cmd/<name> 或根目录 main.go
	if _, err := os.Stat(filepath.Join(workDir, "go.mod")); err == nil {
		if entries, err := os.ReadDir(filepath.Join(workDir, "cmd")); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					return fmt.Sprintf("go run ./cmd/%s --help", e.Name())
				}
			}
		}
		if _, err := os.Stat(filepath.Join(workDir, "main.go")); err == nil {
			return "go run . --help"
		}
	}
	// 2. Node CLI：读取 package.json 的 bin 字段
	if raw, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
		var pkg struct {
			Bin any `json:"bin"`
		}
		if json.Unmarshal(raw, &pkg) == nil && pkg.Bin != nil {
			switch v := pkg.Bin.(type) {
			case string:
				if s := strings.TrimSpace(v); s != "" {
					return "node " + s + " --help"
				}
			case map[string]any:
				for _, val := range v {
					if s, ok := val.(string); ok && strings.TrimSpace(s) != "" {
						return "node " + strings.TrimSpace(s) + " --help"
					}
				}
			}
		}
	}
	// 3. Python CLI：常见 cli.py / main.py
	for _, py := range []string{"cli.py", "main.py"} {
		if _, err := os.Stat(filepath.Join(workDir, py)); err == nil {
			return "python " + py + " --help"
		}
	}
	return ""
}
