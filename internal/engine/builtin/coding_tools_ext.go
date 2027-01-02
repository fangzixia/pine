package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"pine/internal/domain"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/sandbox"
	"pine/internal/timeutil"
)

// FileOnlyWorkspaceDriverName 标识纯文件工作区适配器（不支持 Exec）。
const FileOnlyWorkspaceDriverName = "deploy-workspace-fs"

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isFileOnlyWorkspace 判断当前工作区是否为 DeployAgent 使用的纯文件适配器（不支持 Exec），
// 此类场景自动走纯 Go 遍历/检索并跳过依赖容器 Exec 的静态诊断。
func isFileOnlyWorkspace(sbx sandbox.Provider) bool {
	return sbx != nil && sbx.Name() == FileOnlyWorkspaceDriverName
}

// formatEditMismatchHint 在 edit_file / apply_patch 未找到精确匹配时，按首非空行与空白归一化扫描候选位置，
// 返回最接近的行号与原文片段，帮模型一轮直接修正而无需重读整文件。
func formatEditMismatchHint(content, oldText string) string {
	var anchor string
	for line := range strings.SplitSeq(oldText, "\n") {
		if t := strings.TrimSpace(line); len(t) >= 4 {
			anchor = t
			break
		}
	}
	if anchor == "" {
		return ""
	}
	lines := slices.Collect(strings.SplitSeq(content, "\n"))
	var hits []string
	for idx, line := range lines {
		if strings.Contains(strings.TrimSpace(line), anchor) {
			snippet := strings.TrimSpace(line)
			if len(snippet) > 120 {
				snippet = snippet[:120] + "…"
			}
			hits = append(hits, fmt.Sprintf("L%d: %s", idx+1, snippet))
			if len(hits) >= 3 {
				break
			}
		}
	}
	if len(hits) == 0 {
		return ""
	}
	return "候选相近位置：" + strings.Join(hits, " | ")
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
	case ".yaml", ".yml":
		var node yaml.Node
		if err := yaml.Unmarshal([]byte(content), &node); err != nil {
			return fmt.Sprintf("[即时诊断] YAML 语法错误：%v", err)
		}
		return ""
	case ".go":
		fset := token.NewFileSet()
		if _, err := parser.ParseFile(fset, relPath, content, parser.AllErrors); err != nil {
			return fmt.Sprintf("[即时诊断] Go 语法错误：%v", err)
		}
		return ""
	case ".js", ".mjs", ".cjs":
		if sbx == nil || sandboxID == "" || isFileOnlyWorkspace(sbx) {
			return ""
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := fmt.Sprintf("if command -v node >/dev/null 2>&1; then node --check %s; fi", shellSingleQuote(relPath))
		res, err := sbx.Exec(dctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 5 * time.Second}, nil)
		if err == nil && res != nil && res.ExitCode != 0 {
			out := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
			return fmt.Sprintf("[即时诊断] JS 语法错误：\n%s", harness.TruncateHeadTail(out, 600))
		}
		return ""
	case ".ts", ".tsx":
		if sbx == nil || sandboxID == "" || isFileOnlyWorkspace(sbx) {
			return ""
		}
		loader := "ts"
		if ext == ".tsx" {
			loader = "tsx"
		}
		// 仅在工作区存在本地 esbuild 时用毫秒级语法解析校验（避免拉起慢速 tsc 或联网下载）。
		dctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		cmd := fmt.Sprintf("for b in ./node_modules/.bin/esbuild ./web/node_modules/.bin/esbuild; do if [ -x \"$b\" ]; then \"$b\" %s --loader=%s --outfile=/dev/null 2>&1; exit $?; fi; done",
			shellSingleQuote(relPath), loader)
		res, err := sbx.Exec(dctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 4 * time.Second}, nil)
		if err == nil && res != nil && res.ExitCode != 0 {
			out := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
			if out != "" {
				return fmt.Sprintf("[即时诊断] TypeScript 语法错误：\n%s", harness.TruncateHeadTail(out, 600))
			}
		}
		return ""
	case ".py":
		if sbx == nil || sandboxID == "" || isFileOnlyWorkspace(sbx) {
			return ""
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := fmt.Sprintf("python3 -m py_compile %s", shellSingleQuote(relPath))
		res, err := sbx.Exec(dctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 5 * time.Second}, nil)
		if err == nil && res != nil && res.ExitCode != 0 {
			out := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
			return fmt.Sprintf("[即时诊断] Python 语法错误：\n%s", harness.TruncateHeadTail(out, 600))
		}
		return ""
	default:
		return ""
	}
}

var ignoredSearchDirs = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	"vendor":       {},
	"dist":         {},
	"build":        {},
	"target":       {},
	".next":        {},
	"__pycache__":  {},
}

func walkSandboxFilesGo(ctx context.Context, sbx sandbox.Provider, sandboxID, startDir, globPattern string, maxDepth, maxRes int) ([]string, bool, error) {
	normStart := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(startDir), "\\", "/"), "./")
	if normStart == "." {
		normStart = ""
	}
	entries, err := sbx.ListFiles(ctx, sandboxID, normStart)
	if err != nil {
		return nil, false, err
	}
	baseDepth := 0
	if normStart != "" {
		baseDepth = strings.Count(strings.Trim(normStart, "/"), "/") + 1
	}
	var out []string
	truncated := false
	for _, ent := range entries {
		if ctx.Err() != nil {
			return out, truncated, ctx.Err()
		}
		if ent.IsDir {
			continue
		}
		rel := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(ent.Path), "\\", "/"), "./")
		if rel == "" {
			continue
		}
		// 过滤产物与依赖目录
		skip := false
		for seg := range strings.SplitSeq(rel, "/") {
			if _, ok := ignoredSearchDirs[seg]; ok {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		if maxDepth > 0 {
			depth := strings.Count(rel, "/") + 1 - baseDepth
			if depth > maxDepth {
				continue
			}
		}
		if globPattern != "" {
			base := path.Base(rel)
			matched, _ := filepath.Match(globPattern, base)
			if !matched {
				matched, _ = filepath.Match(globPattern, rel)
			}
			if !matched {
				continue
			}
		}
		out = append(out, rel)
		if len(out) >= maxRes {
			truncated = true
			break
		}
	}
	return out, truncated, nil
}

func execSandboxGrepGo(ctx context.Context, sbx sandbox.Provider, sandboxID, query, dir, globPat string, isRegex bool, contextLines, maxRes int) ([]string, bool, error) {
	var re *regexp.Regexp
	if isRegex {
		var err error
		re, err = regexp.Compile(query)
		if err != nil {
			return nil, false, fmt.Errorf("正则编译失败（若需按纯字面量搜索请设 is_regex=false）: %w", err)
		}
	}
	files, _, err := walkSandboxFilesGo(ctx, sbx, sandboxID, dir, globPat, 0, 2000)
	if err != nil {
		return nil, false, err
	}
	ctxLines := min(max(contextLines, 0), 5)
	var hits []string
	truncated := false
	for _, f := range files {
		if ctx.Err() != nil {
			return hits, truncated, ctx.Err()
		}
		raw, rerr := sbx.ReadFile(ctx, sandboxID, f)
		if rerr != nil || len(raw) == 0 || len(raw) > 2<<20 {
			continue
		}
		// 跳过明显二进制文件
		if strings.IndexByte(string(raw[:min(len(raw), 512)]), 0) >= 0 {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		emitted := make(map[int]bool)
		for idx, line := range lines {
			clean := strings.TrimRight(line, "\r")
			matched := false
			if isRegex {
				matched = re.MatchString(clean)
			} else {
				matched = strings.Contains(clean, query)
			}
			if !matched {
				continue
			}
			from := max(0, idx-ctxLines)
			to := min(len(lines)-1, idx+ctxLines)
			for k := from; k <= to; k++ {
				if emitted[k] {
					continue
				}
				emitted[k] = true
				sep := ":"
				if k != idx {
					sep = "-"
				}
				text := strings.TrimRight(lines[k], "\r")
				if len(text) > 300 {
					text = text[:300] + "…"
				}
				hits = append(hits, fmt.Sprintf("%s%s%d%s%s", f, sep, k+1, sep, text))
				if len(hits) >= maxRes {
					truncated = true
					return hits, truncated, nil
				}
			}
		}
	}
	return hits, truncated, nil
}

// execSandboxGrep 在容器/云端沙箱中调用预装 ripgrep (rg)，在 DeployAgent 纯文件工作区中走纯 Go 检索。
func execSandboxGrep(ctx context.Context, sbx sandbox.Provider, sandboxID, query, dir, globPat string, isRegex bool, contextLines, maxRes int) ([]string, bool, error) {
	if isFileOnlyWorkspace(sbx) {
		return execSandboxGrepGo(ctx, sbx, sandboxID, query, dir, globPat, isRegex, contextLines, maxRes)
	}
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

// execSandboxFind 在容器/云端沙箱中调用预装 fd，在 DeployAgent 纯文件工作区中走纯 Go 目录遍历。
func execSandboxFind(ctx context.Context, sbx sandbox.Provider, sandboxID, dir, pattern string, maxDepth, maxRes int) ([]string, bool, error) {
	if isFileOnlyWorkspace(sbx) {
		return walkSandboxFilesGo(ctx, sbx, sandboxID, dir, pattern, maxDepth, maxRes)
	}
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
func registerApplyPatchTool(reg *harness.Registry, sbx sandbox.Provider, sandboxID string, state *CodingToolState) {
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
				if state != nil && state.fileCache != nil {
					if ok, reason := state.fileCache.validateBeforeModify(relPath, rawBytes); !ok {
						return harness.ToolResult{Output: fmt.Sprintf("error: %s（已中止整批补丁）", reason), IsError: true}
					}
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
					oldStr, newStr = adaptLineEndingsForEdit(updated, oldStr, newStr)
					cnt := strings.Count(updated, oldStr)
					if cnt == 0 {
						hint := formatEditMismatchHint(updated, oldStr)
						if hint != "" {
							return harness.ToolResult{Output: fmt.Sprintf("error: %s 中未找到 edits[%d].old_text（已中止整批补丁）。%s", relPath, eidx, hint), IsError: true}
						}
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

			// 阶段二：统一落盘（任一写入失败时自动尽力回滚前序已写文件）+ 记录变更 + 即时静态语法诊断。
			var summary strings.Builder
			var diagNotes []string
			written := make([]stagedFile, 0, len(staged))
			for _, sf := range staged {
				if err := sbx.WriteFile(ctx, sandboxID, sf.path, []byte(sf.after)); err != nil {
					for i := len(written) - 1; i >= 0; i-- {
						_ = sbx.WriteFile(ctx, sandboxID, written[i].path, []byte(written[i].before))
					}
					emit(harness.Event{Kind: "err", ToolName: "apply_patch", Text: fmt.Sprintf("写入 %s 失败（已回滚 %d 个前序文件）: %v", sf.path, len(written), err)})
					return harness.ToolResult{Output: fmt.Sprintf("error: 写入 %s 失败（已尽力回滚前序已写文件）: %v", sf.path, err), IsError: true}
				}
				written = append(written, sf)
				if state != nil && state.fileCache != nil {
					state.fileCache.recordWrite(sf.path, []byte(sf.after))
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

// startSandboxBackgroundTask 在隔离沙箱内托管启动后台进程，记录 PID 与独立日志路径，避免孤儿进程与阻塞等待。
func startSandboxBackgroundTask(ctx context.Context, sbx sandbox.Provider, sandboxID string, state *CodingToolState, command, workDir string, emit func(harness.Event)) harness.ToolResult {
	if state == nil {
		return harness.ToolResult{Output: "error: 后台任务状态未初始化", IsError: true}
	}
	rec := state.nextBGTask(command, workDir)
	emit(harness.Event{Kind: "cmd", ToolName: "run_command", Text: fmt.Sprintf("$ [bg:%s] %s", rec.ID, command)})

	// 使用 nohup + 独立日志与 PID 文件启动，短暂等待 400ms 采样初始输出以便尽早暴露立即启动失败。
	launchCmd := fmt.Sprintf(
		"mkdir -p %s && nohup sh -c %s > %s 2>&1 < /dev/null & pid=$!; echo \"$pid\" > %s; sleep 0.4; if kill -0 \"$pid\" 2>/dev/null; then echo \"RUNNING:$pid\"; else echo \"EXITED:$pid\"; fi; tail -n 30 %s 2>/dev/null || true",
		shellSingleQuote(bgTaskDir),
		shellSingleQuote(command),
		shellSingleQuote(rec.LogPath),
		shellSingleQuote(rec.PIDPath),
		shellSingleQuote(rec.LogPath),
	)
	lctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := sbx.Exec(lctx, sandboxID, sandbox.ExecCmd{Command: launchCmd, WorkDir: workDir, Timeout: 15 * time.Second}, nil)
	if err != nil {
		return harness.ToolResult{Output: "error: 启动后台任务失败: " + err.Error(), IsError: true}
	}
	rawOut := strings.TrimSpace(res.Stdout)
	statusLine, preview, _ := strings.Cut(rawOut, "\n")
	statusLine = strings.TrimSpace(statusLine)
	preview = strings.TrimSpace(preview)

	var sb strings.Builder
	fmt.Fprintf(&sb, "已启动后台任务 task_id=%s（状态：%s，日志：%s）\n", rec.ID, statusLine, rec.LogPath)
	if preview != "" {
		sb.WriteString("初始输出：\n")
		sb.WriteString(harness.TruncateHeadTail(preview, 2000))
		sb.WriteByte('\n')
	}
	sb.WriteString("可使用 task_output(task_id) 查看最新输出与存活状态，使用 task_stop(task_id) 安全终止。")
	return harness.ToolResult{Output: sb.String()}
}

func registerBackgroundTaskTools(reg *harness.Registry, sbx sandbox.Provider, sandboxID string, state *CodingToolState) {
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "task_output",
			Description: "查看由 run_command(background=true) 启动的后台任务运行状态与最新日志输出；不传 task_id 时列出当前会话全部后台任务。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task_id":    map[string]any{"type": "string", "description": "后台任务 ID（如 bg-1），留空列出全部后台任务"},
					"tail_lines": map[string]any{"type": "integer", "description": "返回最新日志行数（默认 80，上限 300）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			if state == nil {
				return harness.ToolResult{Output: "当前无后台任务。"}
			}
			taskID := strings.TrimSpace(strArg(args, "task_id"))
			if taskID == "" {
				tasks := state.listBGTasks()
				if len(tasks) == 0 {
					return harness.ToolResult{Output: "当前会话尚未启动任何后台任务。"}
				}
				var sb strings.Builder
				sb.WriteString("当前会话后台任务列表：\n")
				for _, t := range tasks {
					fmt.Fprintf(&sb, "- %s（启动于 %s）：%s\n", t.ID, timeutil.InLocal(t.StartedAt).Format("15:04:05"), t.Command)
				}
				return harness.ToolResult{Output: sb.String()}
			}
			rec, ok := state.getBGTask(taskID)
			if !ok {
				return harness.ToolResult{Output: fmt.Sprintf("error: 未找到后台任务 %s", taskID), IsError: true}
			}
			tailLines := max(10, min(300, intArg(args, "tail_lines", 80)))
			cmd := fmt.Sprintf(
				"pid=$(cat %s 2>/dev/null || true); if [ -n \"$pid\" ] && kill -0 \"$pid\" 2>/dev/null; then echo \"STATUS:running PID:$pid\"; else echo \"STATUS:exited PID:$pid\"; fi; tail -n %d %s 2>/dev/null || true",
				shellSingleQuote(rec.PIDPath), tailLines, shellSingleQuote(rec.LogPath),
			)
			octx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			res, err := sbx.Exec(octx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 10 * time.Second}, nil)
			if err != nil {
				return harness.ToolResult{Output: "error: 读取后台任务日志失败: " + err.Error(), IsError: true}
			}
			emit(harness.Event{Kind: "read", ToolName: "task_output", Text: fmt.Sprintf("查看后台任务 %s 日志（最新 %d 行）", rec.ID, tailLines)})
			return harness.ToolResult{Output: strings.TrimSpace(res.Stdout)}
		},
	})

	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "task_stop",
			Description: "安全停止由 run_command(background=true) 启动的后台任务进程及其子进程。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"task_id"},
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string", "description": "待停止的后台任务 ID（如 bg-1）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			if state == nil {
				return harness.ToolResult{Output: "error: 后台任务状态未初始化", IsError: true}
			}
			taskID := strings.TrimSpace(strArg(args, "task_id"))
			rec, ok := state.getBGTask(taskID)
			if !ok {
				return harness.ToolResult{Output: fmt.Sprintf("error: 未找到后台任务 %s", taskID), IsError: true}
			}
			cmd := fmt.Sprintf(
				"pid=$(cat %s 2>/dev/null || true); if [ -n \"$pid\" ]; then pkill -TERM -P \"$pid\" 2>/dev/null || true; kill -TERM \"$pid\" 2>/dev/null || true; sleep 0.3; if kill -0 \"$pid\" 2>/dev/null; then pkill -KILL -P \"$pid\" 2>/dev/null || true; kill -KILL \"$pid\" 2>/dev/null || true; fi; echo \"stopped:$pid\"; else echo \"no_pid\"; fi",
				shellSingleQuote(rec.PIDPath),
			)
			sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			res, err := sbx.Exec(sctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 10 * time.Second}, nil)
			if err != nil {
				return harness.ToolResult{Output: "error: 停止后台任务失败: " + err.Error(), IsError: true}
			}
			emit(harness.Event{Kind: "ok", ToolName: "task_stop", Text: fmt.Sprintf("已停止后台任务 %s（%s）", rec.ID, strings.TrimSpace(res.Stdout))})
			return harness.ToolResult{Output: fmt.Sprintf("ok: 已停止后台任务 %s（%s）", rec.ID, strings.TrimSpace(res.Stdout))}
		},
	})
}
