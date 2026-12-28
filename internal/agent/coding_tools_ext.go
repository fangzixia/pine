package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"strings"
	"time"

	"matrix/internal/agent/harness"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
)

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// runPostEditDiagnostics 在文件落盘后按后缀执行 50ms 级只读静态语法体检，
// 让语法错误与明显拼写失误当轮即暴露给模型，省去额外一轮“跑命令报错→定位→再改”的往返。
func runPostEditDiagnostics(ctx context.Context, sbx sandbox.Provider, sandboxID, relPath, content string) string {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(relPath)))
	switch ext {
	case ".json":
		if !json.Valid([]byte(content)) {
			var v any
			err := json.Unmarshal([]byte(content), &v)
			return fmt.Sprintf("[即时诊断] JSON 语法错误：%v", err)
		}
		return ""
	case ".go":
		fset := token.NewFileSet()
		if _, err := parser.ParseFile(fset, relPath, content, parser.AllErrors); err != nil {
			return fmt.Sprintf("[即时诊断] Go 语法错误：%v", err)
		}
		return ""
	case ".js", ".mjs", ".cjs":
		if sbx == nil || sandboxID == "" {
			return ""
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := sbx.Exec(dctx, sandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf("if command -v node >/dev/null 2>&1; then node --check %s; fi", shellSingleQuote(relPath)),
			Timeout: 5 * time.Second,
		}, nil)
		if err == nil && res != nil && res.ExitCode != 0 {
			out := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
			return fmt.Sprintf("[即时诊断] JS 语法错误：\n%s", harness.TruncateHeadTail(out, 600))
		}
		return ""
	case ".py":
		if sbx == nil || sandboxID == "" {
			return ""
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res, err := sbx.Exec(dctx, sandboxID, sandbox.ExecCmd{
			Command: fmt.Sprintf("python3 -m py_compile %s", shellSingleQuote(relPath)),
			Timeout: 5 * time.Second,
		}, nil)
		if err == nil && res != nil && res.ExitCode != 0 {
			out := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
			return fmt.Sprintf("[即时诊断] Python 语法错误：\n%s", harness.TruncateHeadTail(out, 600))
		}
		return ""
	default:
		return ""
	}
}

// execSandboxGrep 直接调用沙箱内预装的 ripgrep (rg) 单次完成代码内容检索（无双轨回退）。
func execSandboxGrep(ctx context.Context, sbx sandbox.Provider, sandboxID, query, dir, globPat string, isRegex bool, contextLines, maxRes int) ([]string, bool, error) {
	var args []string
	args = append(args, "rg", "--line-number", "--no-heading", "--color=never", "--max-columns=300", "--max-columns-preview")
	args = append(args, "--glob", "!.git", "--glob", "!node_modules", "--glob", "!vendor", "--glob", "!dist", "--glob", "!build", "--glob", "!target", "--glob", "!.next", "--glob", "!__pycache__")
	if !isRegex {
		args = append(args, "-F")
	}
	if globPat != "" {
		args = append(args, "--glob", shellSingleQuote(globPat))
	}
	if contextLines > 0 {
		args = append(args, fmt.Sprintf("-C%d", min(contextLines, 5)))
	}
	args = append(args, "-e", shellSingleQuote(query), shellSingleQuote(dir))

	// 请求比上限多 1 行用于判断是否发生截断。
	cmd := fmt.Sprintf("%s | head -n %d", strings.Join(args, " "), maxRes+1)
	gctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := sbx.Exec(gctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 15 * time.Second}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("执行 rg 搜索失败: %w", err)
	}
	if res == nil {
		return nil, false, fmt.Errorf("执行 rg 搜索无返回结果")
	}
	// rg 退出码 0（命中）或 1（未命中）均属正常；head 提前截断可能返回 141（SIGPIPE）。
	if res.ExitCode != 0 && res.ExitCode != 1 && res.ExitCode != 141 && strings.TrimSpace(res.Stdout) == "" {
		errMsg := strings.TrimSpace(res.Stderr)
		if errMsg == "" {
			errMsg = fmt.Sprintf("rg 退出码 %d", res.ExitCode)
		}
		if isRegex && res.ExitCode == 2 {
			return nil, false, fmt.Errorf("rg 正则搜索失败（若需按纯字面量搜索请设 is_regex=false）: %s", errMsg)
		}
		return nil, false, fmt.Errorf("rg 搜索失败: %s", errMsg)
	}
	raw := strings.TrimSpace(res.Stdout)
	if raw == "" {
		return nil, false, nil
	}
	lines := strings.Split(raw, "\n")
	truncated := false
	if len(lines) > maxRes {
		lines = lines[:maxRes]
		truncated = true
	}
	for i := range lines {
		lines[i] = strings.TrimPrefix(strings.TrimRight(lines[i], "\r"), "./")
	}
	return lines, truncated, nil
}

// execSandboxFind 直接调用沙箱内预装的 fd 单次完成文件查找（无双轨回退）。
func execSandboxFind(ctx context.Context, sbx sandbox.Provider, sandboxID, dir, pattern string, maxDepth, maxRes int) ([]string, bool, error) {
	var args []string
	args = append(args, "fd", "--type", "f", "--color=never",
		"--exclude", ".git", "--exclude", "node_modules", "--exclude", "vendor",
		"--exclude", "dist", "--exclude", "build", "--exclude", "target", "--exclude", ".next", "--exclude", "__pycache__")
	if maxDepth > 0 {
		args = append(args, "--max-depth", fmt.Sprintf("%d", maxDepth))
	}
	if pattern != "" {
		args = append(args, "--glob", shellSingleQuote(pattern))
	} else {
		args = append(args, ".")
	}
	args = append(args, shellSingleQuote(dir))

	cmd := fmt.Sprintf("%s | head -n %d", strings.Join(args, " "), maxRes+1)
	fctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	res, err := sbx.Exec(fctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 10 * time.Second}, nil)
	if err != nil {
		return nil, false, fmt.Errorf("执行 fd 查找失败: %w", err)
	}
	if res == nil {
		return nil, false, fmt.Errorf("执行 fd 查找无返回结果")
	}
	if res.ExitCode != 0 && res.ExitCode != 141 && strings.TrimSpace(res.Stdout) == "" {
		errMsg := strings.TrimSpace(res.Stderr)
		if errMsg == "" {
			errMsg = fmt.Sprintf("fd 退出码 %d", res.ExitCode)
		}
		return nil, false, fmt.Errorf("fd 查找失败: %s", errMsg)
	}
	raw := strings.TrimSpace(res.Stdout)
	if raw == "" {
		return nil, false, nil
	}
	lines := strings.Split(raw, "\n")
	truncated := false
	if len(lines) > maxRes {
		lines = lines[:maxRes]
		truncated = true
	}
	for i := range lines {
		lines[i] = strings.TrimPrefix(strings.TrimRight(lines[i], "\r"), "./")
	}
	return lines, truncated, nil
}

// smartClipCommandOutput 对超长构建/测试命令输出进行故障聚焦裁剪：
// 优先保留首部环境行、全部失败/错误/异常断言上下文以及尾部汇总，折叠中间大段冗余 PASS 日志。
func smartClipCommandOutput(raw string, exitCode int) string {
	lines := strings.Split(raw, "\n")
	if len(lines) <= cmdOutputHeadLines+cmdOutputTailLines {
		return raw
	}
	// 非零退出或存在明显测试失败关键字时，提取失败块上下文而非机械只留头尾。
	isFailureLine := func(line string) bool {
		low := strings.ToLower(line)
		return strings.Contains(low, "fail") ||
			strings.Contains(low, "error:") ||
			strings.Contains(low, "assertionerror") ||
			strings.Contains(low, "referenceerror") ||
			strings.Contains(low, "typeerror") ||
			strings.Contains(low, "syntaxerror") ||
			strings.Contains(low, "panic:") ||
			strings.Contains(low, "traceback") ||
			strings.Contains(low, "exception")
	}

	var failBlocks []string
	if exitCode != 0 {
		seen := make(map[int]bool)
		const maxFailLines = 60
		for i := cmdOutputHeadLines; i < len(lines)-cmdOutputTailLines && len(failBlocks) < maxFailLines; i++ {
			if !isFailureLine(lines[i]) {
				continue
			}
			from := max(cmdOutputHeadLines, i-1)
			to := min(len(lines)-cmdOutputTailLines-1, i+2)
			for k := from; k <= to && len(failBlocks) < maxFailLines; k++ {
				if !seen[k] {
					seen[k] = true
					failBlocks = append(failBlocks, lines[k])
				}
			}
		}
	}

	head := strings.Join(lines[:cmdOutputHeadLines], "\n")
	tail := strings.Join(lines[len(lines)-cmdOutputTailLines:], "\n")
	omitted := len(lines) - cmdOutputHeadLines - cmdOutputTailLines
	if len(failBlocks) > 0 {
		return fmt.Sprintf("%s\n\n... [已折叠中间 %d 行常规输出，以下为聚焦提取的错误/失败片段] ...\n%s\n\n... [尾部输出] ...\n%s",
			head, omitted, strings.Join(failBlocks, "\n"), tail)
	}
	return fmt.Sprintf("%s\n\n... [已折叠中间 %d 行输出] ...\n\n%s", head, omitted, tail)
}

// registerApplyPatchTool 注册跨多文件原子精确补丁工具（对标 Codex CLI apply_patch），
// 单次工具调用即可完成多个文件、多个区块的修改并统一返回即时语法诊断，大幅减少串行往返轮次。
func registerApplyPatchTool(reg *harness.Registry, sbx sandbox.Provider, sandboxID string, state *codingToolState) {
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "apply_patch",
			Description: "单次原子批量修改多个文件的多个精确片段（全部预校验通过后统一写入），修改后自动附带语法诊断。适合同时修改实现文件、测试文件与文档。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"files"},
				"properties": map[string]any{
					"files": map[string]any{
						"type":        "array",
						"description": "待批量修改的文件列表",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"path", "edits"},
							"properties": map[string]any{
								"path": map[string]any{"type": "string", "description": "相对工作区的文件路径"},
								"edits": map[string]any{
									"type": "array",
									"items": map[string]any{
										"type":     "object",
										"required": []string{"old_text", "new_text"},
										"properties": map[string]any{
											"old_text":    map[string]any{"type": "string", "description": "文件中待替换的精确原文片段"},
											"new_text":    map[string]any{"type": "string", "description": "替换后的新内容"},
											"replace_all": map[string]any{"type": "boolean"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			rawFiles, ok := args["files"].([]any)
			if !ok || len(rawFiles) == 0 {
				return harness.ToolResult{Output: "error: files 必须是非空数组", IsError: true}
			}
			type stagedFile struct {
				path    string
				before  string
				after   string
				editCnt int
			}
			staged := make([]stagedFile, 0, len(rawFiles))
			// 阶段一：全量读取与精确匹配预校验，任一文件不匹配则整批中止，避免半截脏写。
			for idx, item := range rawFiles {
				fm, ok := item.(map[string]any)
				if !ok {
					return harness.ToolResult{Output: fmt.Sprintf("error: files[%d] 必须是对象", idx), IsError: true}
				}
				relPath := strings.TrimSpace(strArg(fm, "path"))
				if relPath == "" {
					return harness.ToolResult{Output: fmt.Sprintf("error: files[%d].path 不能为空", idx), IsError: true}
				}
				rawEdits, ok := fm["edits"].([]any)
				if !ok || len(rawEdits) == 0 {
					return harness.ToolResult{Output: fmt.Sprintf("error: files[%d].edits 不能为空", idx), IsError: true}
				}
				rawBytes, err := sbx.ReadFile(ctx, sandboxID, relPath)
				if err != nil {
					return harness.ToolResult{Output: fmt.Sprintf("error: 读取 %s 失败: %v", relPath, err), IsError: true}
				}
				before := string(rawBytes)
				updated := before
				for eidx, eItem := range rawEdits {
					em, ok := eItem.(map[string]any)
					if !ok {
						return harness.ToolResult{Output: fmt.Sprintf("error: %s edits[%d] 非法", relPath, eidx), IsError: true}
					}
					oldStr := strArg(em, "old_text")
					newStr := strArg(em, "new_text")
					replaceAll, _ := em["replace_all"].(bool)
					if oldStr == "" {
						return harness.ToolResult{Output: fmt.Sprintf("error: %s edits[%d].old_text 不能为空", relPath, eidx), IsError: true}
					}
					cnt := strings.Count(updated, oldStr)
					if cnt == 0 {
						return harness.ToolResult{Output: fmt.Sprintf("error: %s 中未找到 edits[%d].old_text（已中止整批补丁）", relPath, eidx), IsError: true}
					}
					if cnt > 1 && !replaceAll {
						return harness.ToolResult{Output: fmt.Sprintf("error: %s 中 edits[%d].old_text 命中 %d 处，请补充上下文或设 replace_all=true（已中止整批补丁）", relPath, eidx, cnt), IsError: true}
					}
					if replaceAll {
						updated = strings.ReplaceAll(updated, oldStr, newStr)
					} else {
						updated = strings.Replace(updated, oldStr, newStr, 1)
					}
				}
				staged = append(staged, stagedFile{path: relPath, before: before, after: updated, editCnt: len(rawEdits)})
			}

			// 阶段二：统一落盘 + 记录变更 + 同步执行即时静态语法诊断。
			var summary strings.Builder
			var diagNotes []string
			for _, sf := range staged {
				if err := sbx.WriteFile(ctx, sandboxID, sf.path, []byte(sf.after)); err != nil {
					emit(harness.Event{Kind: "err", ToolName: "apply_patch", Text: fmt.Sprintf("写入 %s 失败: %v", sf.path, err)})
					return harness.ToolResult{Output: fmt.Sprintf("error: 写入 %s 失败: %v", sf.path, err), IsError: true}
				}
				patch, adds, dels := buildUnifiedDiff(sf.path, sf.before, sf.after)
				state.recordChange(domain.FileChange{
					Path:       sf.path,
					ChangeType: "modified",
					Additions:  adds,
					Deletions:  dels,
					Patch:      patch,
					IsCorePath: domain.IsCorePath(sf.path),
				})
				emit(harness.Event{Kind: "edit", ToolName: "apply_patch", Text: fmt.Sprintf("%s (+%d -%d)", sf.path, adds, dels)})
				fmt.Fprintf(&summary, "- %s：应用 %d 处编辑 (+%d -%d)\n", sf.path, sf.editCnt, adds, dels)
				if diag := runPostEditDiagnostics(ctx, sbx, sandboxID, sf.path, sf.after); diag != "" {
					diagNotes = append(diagNotes, fmt.Sprintf("%s: %s", sf.path, diag))
				}
			}
			out := fmt.Sprintf("ok: 已原子更新 %d 个文件：\n%s", len(staged), summary.String())
			if len(diagNotes) > 0 {
				out += "\n" + strings.Join(diagNotes, "\n")
			}
			return harness.ToolResult{Output: out}
		},
	})
}
