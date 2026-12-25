package agent

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"matrix/internal/agent/harness"
	"matrix/internal/domain"
	"matrix/internal/llm"
	"matrix/internal/sandbox"
)

const (
	defaultReadMaxLines   = 400
	defaultFindMaxResults = 200
	defaultGrepMaxResults = 80
	maxGrepFileSizeBytes  = 512 * 1024
	defaultCmdTimeoutSec  = 300
	maxCmdTimeoutSec      = 600
	cmdOutputHeadLines    = 30
	cmdOutputTailLines    = 120
)

// codingToolState 记录编码会话中跨工具共享的变更追踪状态（线程安全）。
type codingToolState struct {
	mu          sync.Mutex
	fileChanges map[string]domain.FileChange
}

func newCodingToolState() *codingToolState {
	return &codingToolState{
		fileChanges: make(map[string]domain.FileChange),
	}
}

func (s *codingToolState) recordChange(fc domain.FileChange) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.fileChanges[fc.Path]; ok && prev.ChangeType == "added" {
		fc.ChangeType = "added"
	}
	s.fileChanges[fc.Path] = fc
}

func (s *codingToolState) snapshot() []domain.FileChange {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.FileChange, 0, len(s.fileChanges))
	for _, fc := range s.fileChanges {
		out = append(out, fc)
	}
	slices.SortFunc(out, func(a, b domain.FileChange) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

// buildCodingToolRegistry 构建 Coding Profile 的 6 个正交沙箱原语：
// read_file / edit_file / write_file / find_files / grep_search / run_command。
func buildCodingToolRegistry(sbx sandbox.Provider, sandboxID string, state *codingToolState) *harness.Registry {
	reg := harness.NewRegistry()

	// 1. read_file：支持分段读取与行号输出。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "read_file",
			Description: "读取沙箱内指定文件的内容（带行号）。大文件可通过 start_line 和 end_line 分段读取，默认单次最多返回 400 行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"path":       map[string]any{"type": "string", "description": "相对工作区的文件路径"},
					"start_line": map[string]any{"type": "integer", "description": "起始行号（从 1 开始，默认 1）"},
					"end_line":   map[string]any{"type": "integer", "description": "结束行号（含，默认 start_line + 399）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			relPath := strings.TrimSpace(strArg(args, "path"))
			if relPath == "" {
				return harness.ToolResult{Output: "error: path 不能为空", IsError: true}
			}
			data, err := sbx.ReadFile(ctx, sandboxID, relPath)
			if err != nil {
				return harness.ToolResult{Output: "error: 读取文件失败: " + err.Error(), IsError: true}
			}
			lines := slices.Collect(strings.SplitSeq(string(data), "\n"))
			total := len(lines)
			startLine := max(intArg(args, "start_line", 1), 1)
			endLine := max(intArg(args, "end_line", startLine+defaultReadMaxLines-1), startLine)
			if endLine-startLine+1 > defaultReadMaxLines {
				endLine = startLine + defaultReadMaxLines - 1
			}
			if startLine > total {
				return harness.ToolResult{
					Output: fmt.Sprintf("文件 %s 共 %d 行，请求的 start_line=%d 超出范围。", relPath, total, startLine),
				}
			}
			if endLine > total {
				endLine = total
			}

			emit(harness.Event{
				Kind: "read",
				Text: fmt.Sprintf("读取文件 %s（L%d-L%d / 共 %d 行）", relPath, startLine, endLine, total),
			})

			var sb strings.Builder
			fmt.Fprintf(&sb, "文件: %s（显示第 %d-%d 行，共 %d 行）\n", relPath, startLine, endLine, total)
			for idx := startLine - 1; idx < endLine; idx++ {
				fmt.Fprintf(&sb, "%d: %s\n", idx+1, lines[idx])
			}
			if endLine < total {
				fmt.Fprintf(&sb, "... 还有 %d 行未显示，可传入 start_line=%d 继续读取。\n", total-endLine, endLine+1)
			}
			return harness.ToolResult{Output: sb.String()}
		},
	})

	// 2. edit_file：精确锚点局部替换，支持单处或多处原子编辑并生成行级 Unified Diff。
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "edit_file",
			Description: "对沙箱内已有文件执行精确局部替换（原子生效）。支持传入 old_text/new_text 单处修改，或传入 edits 数组一次完成多处独立修改。old_text 必须在文件中唯一匹配。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"path":     map[string]any{"type": "string", "description": "相对工作区的文件路径"},
					"old_text": map[string]any{"type": "string", "description": "单处修改时：文件中待替换的精确原文片段"},
					"new_text": map[string]any{"type": "string", "description": "单处修改时：替换后的新内容"},
					"edits": map[string]any{
						"type":        "array",
						"description": "多处修改列表，每项包含 old_text 和 new_text",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"old_text", "new_text"},
							"properties": map[string]any{
								"old_text": map[string]any{"type": "string"},
								"new_text": map[string]any{"type": "string"},
							},
						},
					},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			relPath := strings.TrimSpace(strArg(args, "path"))
			if relPath == "" {
				return harness.ToolResult{Output: "error: path 不能为空", IsError: true}
			}
			edits, err := parseEditPairs(args)
			if err != nil {
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}
			raw, err := sbx.ReadFile(ctx, sandboxID, relPath)
			if err != nil {
				return harness.ToolResult{Output: "error: 无法读取待编辑文件: " + err.Error(), IsError: true}
			}
			before := string(raw)
			updated, err := applyExactEdits(before, edits)
			if err != nil {
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}
			if err := sbx.WriteFile(ctx, sandboxID, relPath, []byte(updated)); err != nil {
				emit(harness.Event{Kind: "err", Text: fmt.Sprintf("局部编辑写入 %s 失败: %v", relPath, err)})
				return harness.ToolResult{Output: "error: 写入文件失败: " + err.Error(), IsError: true}
			}

			patch, adds, dels := buildUnifiedDiff(relPath, before, updated)
			state.recordChange(domain.FileChange{
				Path:       relPath,
				ChangeType: "modified",
				Additions:  adds,
				Deletions:  dels,
				Patch:      patch,
				IsCorePath: domain.IsCorePath(relPath),
			})
			emit(harness.Event{
				Kind: "edit",
				Text: fmt.Sprintf("%s (+%d -%d)", relPath, adds, dels),
			})
			return harness.ToolResult{
				Output: fmt.Sprintf("ok: 已对 %s 应用 %d 处精确编辑 (+%d -%d)", relPath, len(edits), adds, dels),
			}
		},
	})

	// 3. write_file：创建新文件或显式整文件写入。
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "write_file",
			Description: "创建新文件或整文件覆写沙箱内的代码文件。修改大型已有文件时请优先使用 edit_file。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path", "content"},
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "相对工作区的文件路径"},
					"content": map[string]any{"type": "string", "description": "完整文件内容"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			relPath := strings.TrimSpace(strArg(args, "path"))
			if relPath == "" {
				return harness.ToolResult{Output: "error: path 不能为空", IsError: true}
			}
			content := strArg(args, "content")
			prev, prevErr := sbx.ReadFile(ctx, sandboxID, relPath)
			changeType := "modified"
			before := string(prev)
			if prevErr != nil {
				changeType = "added"
				before = ""
			}
			if err := sbx.WriteFile(ctx, sandboxID, relPath, []byte(content)); err != nil {
				emit(harness.Event{Kind: "err", Text: fmt.Sprintf("写入 %s 失败: %v", relPath, err)})
				return harness.ToolResult{Output: "error: 写入文件失败: " + err.Error(), IsError: true}
			}
			patch, adds, dels := buildUnifiedDiff(relPath, before, content)
			state.recordChange(domain.FileChange{
				Path:       relPath,
				ChangeType: changeType,
				Additions:  adds,
				Deletions:  dels,
				Patch:      patch,
				IsCorePath: domain.IsCorePath(relPath),
			})
			kind := "edit"
			if changeType == "added" {
				kind = "create"
			}
			emit(harness.Event{
				Kind: kind,
				Text: fmt.Sprintf("%s (+%d -%d)", relPath, adds, dels),
			})
			return harness.ToolResult{
				Output: fmt.Sprintf("ok: wrote %d bytes to %s (+%d -%d)", len(content), relPath, adds, dels),
			}
		},
	})

	// 4. find_files：跨平台文件查找。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "find_files",
			Description: "在沙箱工作区按目录、glob 模式与深度查找文件（自动忽略 .git/node_modules/dist 等产物目录）。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir":         map[string]any{"type": "string", "description": "相对目录，默认 '.'"},
					"pattern":     map[string]any{"type": "string", "description": "可选 glob 文件名模式，如 '*.go' 或 '*router*'"},
					"max_depth":   map[string]any{"type": "integer", "description": "可选最大目录深度（0 表示不限）"},
					"max_results": map[string]any{"type": "integer", "description": "最大返回条目数，默认 200"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			dir := strings.TrimSpace(strArg(args, "dir"))
			if dir == "" {
				dir = "."
			}
			pattern := strings.TrimSpace(strArg(args, "pattern"))
			maxDepth := intArg(args, "max_depth", 0)
			maxRes := intArg(args, "max_results", defaultFindMaxResults)
			if maxRes <= 0 {
				maxRes = defaultFindMaxResults
			}

			entries, err := sbx.ListFiles(ctx, sandboxID, dir)
			if err != nil {
				return harness.ToolResult{Output: "error: 列目录失败: " + err.Error(), IsError: true}
			}

			basePrefix := ""
			if dir != "." && dir != "" {
				basePrefix = strings.Trim(strings.ReplaceAll(dir, "\\", "/"), "/") + "/"
			}

			matched := make([]string, 0, min(len(entries), maxRes))
			truncated := false
			for _, e := range entries {
				norm := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
				if shouldIgnorePath(norm) {
					continue
				}
				rel := norm
				if basePrefix != "" {
					if !strings.HasPrefix(norm, basePrefix) {
						continue
					}
					rel = strings.TrimPrefix(norm, basePrefix)
				}
				if maxDepth > 0 && strings.Count(rel, "/")+1 > maxDepth {
					continue
				}
				if pattern != "" && !matchGlob(norm, pattern) {
					continue
				}
				if len(matched) >= maxRes {
					truncated = true
					break
				}
				if e.IsDir {
					matched = append(matched, norm+"/")
				} else {
					matched = append(matched, norm)
				}
			}

			emit(harness.Event{
				Kind: "search",
				Text: fmt.Sprintf("查找文件 %s（pattern=%q，命中 %d 项）", dir, pattern, len(matched)),
			})
			if len(matched) == 0 {
				return harness.ToolResult{Output: "未找到匹配的文件。"}
			}
			var sb strings.Builder
			sb.WriteString(strings.Join(matched, "\n"))
			if truncated {
				fmt.Fprintf(&sb, "\n... 已达到上限 %d 项，可缩小 dir 或增加 pattern 进一步筛选。", maxRes)
			}
			return harness.ToolResult{Output: sb.String()}
		},
	})

	// 5. grep_search：跨平台代码内容检索。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "grep_search",
			Description: "在沙箱工作区代码中按关键字或正则表达式搜索内容，返回匹配的文件路径、行号与代码行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"query":       map[string]any{"type": "string", "description": "要搜索的字符串或正则表达式"},
					"dir":         map[string]any{"type": "string", "description": "搜索目录，默认 '.'"},
					"glob":        map[string]any{"type": "string", "description": "可选文件过滤模式，如 '*.go'、'*.ts'"},
					"is_regex":    map[string]any{"type": "boolean", "description": "是否按正则匹配，默认 false（字面量大小写敏感）"},
					"max_results": map[string]any{"type": "integer", "description": "最大返回匹配行数，默认 80"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			query := strArg(args, "query")
			if query == "" {
				return harness.ToolResult{Output: "error: query 不能为空", IsError: true}
			}
			dir := strings.TrimSpace(strArg(args, "dir"))
			if dir == "" {
				dir = "."
			}
			globPat := strings.TrimSpace(strArg(args, "glob"))
			isRegex, _ := args["is_regex"].(bool)
			maxRes := intArg(args, "max_results", defaultGrepMaxResults)
			if maxRes <= 0 {
				maxRes = defaultGrepMaxResults
			}

			var re *regexp.Regexp
			if isRegex {
				var err error
				re, err = regexp.Compile(query)
				if err != nil {
					return harness.ToolResult{Output: "error: 无效的正则表达式: " + err.Error(), IsError: true}
				}
			}

			entries, err := sbx.ListFiles(ctx, sandboxID, dir)
			if err != nil {
				return harness.ToolResult{Output: "error: 扫描搜索目录失败: " + err.Error(), IsError: true}
			}

			var hits []string
			truncated := false
			for _, e := range entries {
				if ctx.Err() != nil {
					break
				}
				if e.IsDir || e.Size > maxGrepFileSizeBytes {
					continue
				}
				norm := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
				if shouldIgnorePath(norm) {
					continue
				}
				if globPat != "" && !matchGlob(norm, globPat) {
					continue
				}
				raw, rerr := sbx.ReadFile(ctx, sandboxID, norm)
				if rerr != nil || len(raw) > maxGrepFileSizeBytes || isBinaryBytes(raw) {
					continue
				}
				lineNo := 0
				for line := range strings.SplitSeq(string(raw), "\n") {
					lineNo++
					matched := false
					if isRegex {
						matched = re.MatchString(line)
					} else {
						matched = strings.Contains(line, query)
					}
					if !matched {
						continue
					}
					trimmed := strings.TrimRight(line, "\r")
					if len(trimmed) > 300 {
						trimmed = trimmed[:300] + "..."
					}
					hits = append(hits, fmt.Sprintf("%s:%d: %s", norm, lineNo, trimmed))
					if len(hits) >= maxRes {
						truncated = true
						break
					}
				}
				if truncated {
					break
				}
			}

			emit(harness.Event{
				Kind: "search",
				Text: fmt.Sprintf("搜索代码 %q（dir=%s，命中 %d 处）", query, dir, len(hits)),
			})
			if len(hits) == 0 {
				return harness.ToolResult{Output: fmt.Sprintf("在 %s 中未搜索到 %q。", dir, query)}
			}
			var sb strings.Builder
			sb.WriteString(strings.Join(hits, "\n"))
			if truncated {
				fmt.Fprintf(&sb, "\n... 已达到上限 %d 条匹配，可缩小 dir 或添加 glob 过滤。", maxRes)
			}
			return harness.ToolResult{Output: sb.String()}
		},
	})

	// 6. run_command：通用终端原语，流式日志 + 智能头尾截断。
	reg.Register(harness.Tool{
		ReadOnly: false,
		Def: llm.ToolDef{
			Name:        "run_command",
			Description: "在沙箱工作区内执行任意 Shell 命令（构建、测试、安装依赖、Git、删除/移动文件等）。返回退出码与智能截断后的输出。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"command"},
				"properties": map[string]any{
					"command":     map[string]any{"type": "string", "description": "要执行的 Shell 命令"},
					"work_dir":    map[string]any{"type": "string", "description": "可选相对工作目录"},
					"timeout_sec": map[string]any{"type": "integer", "description": "可选超时秒数（默认 300，上限 600）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			command := strings.TrimSpace(strArg(args, "command"))
			if command == "" {
				return harness.ToolResult{Output: "error: command 不能为空", IsError: true}
			}
			workDir := strings.TrimSpace(strArg(args, "work_dir"))
			timeoutSec := intArg(args, "timeout_sec", defaultCmdTimeoutSec)
			if timeoutSec <= 0 {
				timeoutSec = defaultCmdTimeoutSec
			}
			if timeoutSec > maxCmdTimeoutSec {
				timeoutSec = maxCmdTimeoutSec
			}

			// 首次安装依赖（如浏览器二进制下载）可能在结束前长时间无输出，
			// 定时心跳让前端与模型区分「正在安装」和「命令卡死」。
			var emitMu sync.Mutex
			emitSafe := func(ev harness.Event) {
				emitMu.Lock()
				defer emitMu.Unlock()
				emit(ev)
			}
			emitSafe(harness.Event{Kind: "cmd", Text: "$ " + command})
			heartbeatStop := make(chan struct{})
			var heartbeat sync.WaitGroup
			heartbeat.Go(func() {
				ticker := time.NewTicker(30 * time.Second)
				defer ticker.Stop()
				for elapsed := 30; ; elapsed += 30 {
					select {
					case <-heartbeatStop:
						return
					case <-ticker.C:
						emitSafe(harness.Event{
							Kind: "info",
							Text: fmt.Sprintf("命令仍在执行中（已耗时 %ds，超时上限 %ds）", elapsed, timeoutSec),
						})
					}
				}
			})
			res, err := sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{
				Command: command,
				WorkDir: workDir,
				Timeout: time.Duration(timeoutSec) * time.Second,
			}, nil)
			close(heartbeatStop)
			heartbeat.Wait()
			if err != nil {
				emitSafe(harness.Event{Kind: "err", Text: "命令执行失败: " + err.Error()})
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}

			rawOut := strings.TrimSpace(strings.TrimSpace(res.Stdout) + "\n" + strings.TrimSpace(res.Stderr))
			clipped := harness.TruncateLinesHeadTail(rawOut, cmdOutputHeadLines, cmdOutputTailLines)
			if res.ExitCode == 0 {
				emitSafe(harness.Event{
					Kind: "ok",
					Text: fmt.Sprintf("命令退出码 0（耗时 %s）", res.Duration.Round(time.Millisecond)),
				})
				return harness.ToolResult{
					Output: fmt.Sprintf("exit_code=0\n%s", clipped),
				}
			}
			emitSafe(harness.Event{
				Kind: "err",
				Text: fmt.Sprintf("命令退出码 %d（耗时 %s）: %s", res.ExitCode, res.Duration.Round(time.Second), harness.TruncateHeadTail(rawOut, 500)),
			})
			return harness.ToolResult{
				Output:  fmt.Sprintf("exit_code=%d\n%s", res.ExitCode, clipped),
				IsError: true,
			}
		},
	})

	return reg
}

type editPair struct {
	OldText string
	NewText string
}

func parseEditPairs(args map[string]any) ([]editPair, error) {
	if rawEdits, ok := args["edits"].([]any); ok && len(rawEdits) > 0 {
		pairs := make([]editPair, 0, len(rawEdits))
		for i, item := range rawEdits {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("edits[%d] 格式无效，应为包含 old_text/new_text 的对象", i)
			}
			oldText, _ := m["old_text"].(string)
			newText, _ := m["new_text"].(string)
			if oldText == "" {
				return nil, fmt.Errorf("edits[%d].old_text 不能为空", i)
			}
			pairs = append(pairs, editPair{OldText: oldText, NewText: newText})
		}
		return pairs, nil
	}
	oldText, _ := args["old_text"].(string)
	newText, _ := args["new_text"].(string)
	if oldText == "" {
		return nil, fmt.Errorf("必须提供 old_text/new_text 或非空 edits 数组")
	}
	return []editPair{{OldText: oldText, NewText: newText}}, nil
}

// applyExactEdits 对原文本执行原子精确替换：先全部校验存在且唯一，再按顺序替换。
func applyExactEdits(before string, edits []editPair) (string, error) {
	for i, ed := range edits {
		count := strings.Count(before, ed.OldText)
		if count == 0 {
			return "", fmt.Errorf("第 %d 处编辑未找到精确匹配的 old_text，请先 read_file 确认最新行内容与缩进", i+1)
		}
		if count > 1 {
			return "", fmt.Errorf("第 %d 处编辑的 old_text 在文件中匹配到 %d 处，请补充更多前后文确保唯一性", i+1, count)
		}
	}
	current := before
	for i, ed := range edits {
		if strings.Count(current, ed.OldText) != 1 {
			return "", fmt.Errorf("第 %d 处编辑与其他编辑存在重叠冲突，请合并为单处编辑", i+1)
		}
		current = strings.Replace(current, ed.OldText, ed.NewText, 1)
	}
	return current, nil
}

// buildUnifiedDiff 计算真实的行级 Unified Diff 并返回增量行与删除行统计。
func buildUnifiedDiff(relPath, before, after string) (string, int, int) {
	if before == "" && after == "" {
		return "", 0, 0
	}
	oldLines := splitLinesForDiff(before)
	newLines := splitLinesForDiff(after)

	// 公共前缀与公共后缀裁剪，避免全文件标红标绿，同时保持 O(N) 高效。
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	dels := oldEnd - prefix
	adds := newEnd - prefix

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	ctxStart := max(0, prefix-3)
	ctxOldEnd := min(len(oldLines), oldEnd+3)
	ctxNewEnd := min(len(newLines), newEnd+3)
	fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, ctxOldEnd-ctxStart, ctxStart+1, ctxNewEnd-ctxStart)

	for i := ctxStart; i < prefix; i++ {
		sb.WriteString(" " + oldLines[i] + "\n")
	}
	for i := prefix; i < oldEnd; i++ {
		sb.WriteString("-" + oldLines[i] + "\n")
	}
	for i := prefix; i < newEnd; i++ {
		sb.WriteString("+" + newLines[i] + "\n")
	}
	for i := oldEnd; i < ctxOldEnd; i++ {
		sb.WriteString(" " + oldLines[i] + "\n")
	}
	return sb.String(), adds, dels
}

func splitLinesForDiff(s string) []string {
	if s == "" {
		return nil
	}
	return slices.Collect(strings.SplitSeq(s, "\n"))
}

func shouldIgnorePath(normPath string) bool {
	for p := range strings.SplitSeq(normPath, "/") {
		switch p {
		case ".git", "node_modules", "dist", "bin", ".next", "vendor", "__pycache__", ".venv":
			return true
		}
	}
	return false
}

func matchGlob(normPath, pattern string) bool {
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	if ok, _ := path.Match(pattern, path.Base(normPath)); ok {
		return true
	}
	if ok, _ := path.Match(pattern, normPath); ok {
		return true
	}
	// 支持常见 "**/*.ext" 简写。
	if sub, ok := strings.CutPrefix(pattern, "**/"); ok {
		if ok, _ := path.Match(sub, path.Base(normPath)); ok {
			return true
		}
		if ok, _ := path.Match(sub, normPath); ok {
			return true
		}
	}
	return false
}

func isBinaryBytes(data []byte) bool {
	sample := data
	if len(sample) > 8000 {
		sample = sample[:8000]
	}
	return bytes.IndexByte(sample, 0) >= 0
}

func strArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func intArg(args map[string]any, key string, def int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	default:
		return def
	}
}
