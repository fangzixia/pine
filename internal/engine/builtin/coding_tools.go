package builtin

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	udiff "github.com/aymanbagabas/go-udiff"
	"pine/internal/domain"
	"pine/internal/engine/builtin/harness"
	"pine/internal/llm"
	"pine/internal/sandbox"
	"pine/internal/testgate"
)

const (
	defaultReadMaxLines      = 800
	defaultFindMaxResults    = 200
	defaultGrepMaxResults    = 80
	defaultCmdTimeoutSec     = 300
	defaultCmdIdleTimeoutSec = 90
	maxCmdTimeoutSec         = 600
	cmdOutputHeadLines       = 30
	cmdOutputTailLines       = 90
	maxCapturedIdleTailBytes = 8 * 1024
)

// CodingToolState 记录编码会话中跨工具共享的变更、文件读取缓存、后台任务与截图追踪状态（线程安全）。
type CodingToolState struct {
	mu                   sync.Mutex
	fileChanges          map[string]domain.FileChange
	fileCache            *fileStateCache
	bgTasks              map[string]bgTaskRecord
	bgTaskSeq            int
	screenshotCount      int
	cleanScreenshotCount int
}

// NewCodingToolState 创建内置引擎编码工具共享状态实例。
func NewCodingToolState() *CodingToolState {
	return &CodingToolState{
		fileChanges: make(map[string]domain.FileChange),
		fileCache:   newFileStateCache(),
		bgTasks:     make(map[string]bgTaskRecord),
	}
}

func (s *CodingToolState) nextBGTask(command, workDir string) bgTaskRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bgTaskSeq++
	id := fmt.Sprintf("bg-%d", s.bgTaskSeq)
	rec := bgTaskRecord{
		ID:        id,
		Command:   command,
		WorkDir:   workDir,
		LogPath:   fmt.Sprintf("%s/%s.log", bgTaskDir, id),
		PIDPath:   fmt.Sprintf("%s/%s.pid", bgTaskDir, id),
		StartedAt: time.Now(),
	}
	s.bgTasks[id] = rec
	return rec
}

func (s *CodingToolState) getBGTask(id string) (bgTaskRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.bgTasks[id]
	return rec, ok
}

func (s *CodingToolState) listBGTasks() []bgTaskRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]bgTaskRecord, 0, len(s.bgTasks))
	for _, rec := range s.bgTasks {
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b bgTaskRecord) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// StopBGTasks 温和终止会话期间登记的全部托管后台任务。
func (s *CodingToolState) StopBGTasks(ctx context.Context, sbx sandbox.Provider, sandboxID string) {
	if s == nil || sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return
	}
	for _, task := range s.listBGTasks() {
		cmd := fmt.Sprintf("if [ -f %s ]; then pid=$(cat %s 2>/dev/null); [ -n \"$pid\" ] && kill -TERM \"$pid\" 2>/dev/null || true; fi",
			shellSingleQuote(task.PIDPath), shellSingleQuote(task.PIDPath))
		_, _ = sbx.Exec(ctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 4 * time.Second}, nil)
	}
}

// BuildPostCompactRestore 在上下文压缩后从沙箱按最近访问顺序恢复 Top-N 活跃文件内容。
func (s *CodingToolState) BuildPostCompactRestore(ctx context.Context, sbx sandbox.Provider, sandboxID string) string {
	if s == nil || s.fileCache == nil {
		return ""
	}
	return s.fileCache.buildPostCompactRestore(ctx, sbx, sandboxID)
}

func (s *CodingToolState) recordScreenshot(clean bool) (int, int) {
	if s == nil {
		if clean {
			return 1, 1
		}
		return 1, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.screenshotCount++
	if clean {
		s.cleanScreenshotCount++
	}
	return s.screenshotCount, s.cleanScreenshotCount
}

func (s *CodingToolState) recordChange(fc domain.FileChange) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev, ok := s.fileChanges[fc.Path]; ok && prev.ChangeType == "added" {
		fc.ChangeType = "added"
	}
	s.fileChanges[fc.Path] = fc
}

// Snapshot 返回本次会话全部文件变更的有序快照。
func (s *CodingToolState) Snapshot() []domain.FileChange {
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

// BuildCodingToolRegistry 构建内置引擎的沙箱编码工具集：
// read_file / edit_file / write_file / apply_patch / find_files / grep_search / run_command / task_output / task_stop。
func BuildCodingToolRegistry(sbx sandbox.Provider, sandboxID string, state *CodingToolState) *harness.Registry {
	reg := harness.NewRegistry()

	// 1. read_file：支持分段读取与行号输出。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "read_file",
			Description: "读取沙箱内指定文件的内容（带行号）。大文件可通过 start_line 和 end_line 分段读取，默认单次最多返回 800 行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"path":       map[string]any{"type": "string", "description": "相对工作区的文件路径"},
					"start_line": map[string]any{"type": "integer", "description": "起始行号（从 1 开始，默认 1）"},
					"end_line":   map[string]any{"type": "integer", "description": "结束行号（含，默认 start_line + 799）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			relPath := strings.TrimSpace(strArg(args, "path"))
			if relPath == "" {
				return harness.ToolResult{Output: "error: path 不能为空", IsError: true}
			}
			var data []byte
			var err error
			if isPersistedToolResultPath(relPath) && !isFileOnlyWorkspace(sbx) {
				rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				res, execErr := sbx.Exec(rctx, sandboxID, sandbox.ExecCmd{Command: "cat -- " + shellSingleQuote(relPath), Timeout: 10 * time.Second}, nil)
				cancel()
				if execErr != nil {
					err = execErr
				} else if res == nil || res.ExitCode != 0 {
					err = fmt.Errorf("无法读取持久化工具输出文件 %s", relPath)
				} else {
					data = []byte(res.Stdout)
				}
			} else {
				data, err = sbx.ReadFile(ctx, sandboxID, relPath)
			}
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

			// 未变更重读去重：若同一路径和行区间自上次读取后未变化，直接返回轻量存根，避免重复填充上下文。
			if state != nil && state.fileCache != nil && state.fileCache.checkUnchangedRead(relPath, data, startLine, endLine) {
				emit(harness.Event{
					Kind: "read",
					Text: fmt.Sprintf("读取文件 %s（内容未变更，已命中去重存根）", relPath),
				})
				return harness.ToolResult{
					Output: fmt.Sprintf("[文件 %s（L%d-L%d / 共 %d 行）自上次读取后未发生变更，内容仍在当前对话上下文中；无需重复读取。]", relPath, startLine, endLine, total),
				}
			}
			if state != nil && state.fileCache != nil {
				state.fileCache.recordRead(relPath, data, startLine, endLine, total)
			}

			emit(harness.Event{
				Kind: "read",
				Text: fmt.Sprintf("读取文件 %s（L%d-L%d / 共 %d 行）", relPath, startLine, endLine, total),
			})

			var sb strings.Builder
			fmt.Fprintf(&sb, "文件: %s（显示第 %d-%d 行，共 %d 行）\n", relPath, startLine, endLine, total)
			for idx := startLine - 1; idx < endLine; idx++ {
				fmt.Fprintf(&sb, "%d: %s\n", idx+1, strings.TrimRight(lines[idx], "\r"))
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
			if state != nil && state.fileCache != nil {
				if ok, reason := state.fileCache.validateBeforeModify(relPath, raw); !ok {
					return harness.ToolResult{Output: "error: " + reason, IsError: true}
				}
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
			if state != nil && state.fileCache != nil {
				state.fileCache.recordWrite(relPath, []byte(updated))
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
			outMsg := fmt.Sprintf("ok: 已对 %s 应用 %d 处精确编辑 (+%d -%d)", relPath, len(edits), adds, dels)
			if diag := runPostEditDiagnostics(ctx, sbx, sandboxID, relPath, updated); diag != "" {
				outMsg += "\n" + diag
			}
			return harness.ToolResult{
				Output: outMsg,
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
			} else if len(prev) > 0 && state != nil && state.fileCache != nil {
				// 覆写非空已有文件前校验读后改与外部变更，新建文件或空文件直接放行。
				if ok, reason := state.fileCache.validateBeforeModify(relPath, prev); !ok {
					return harness.ToolResult{Output: "error: " + reason, IsError: true}
				}
			}
			if err := sbx.WriteFile(ctx, sandboxID, relPath, []byte(content)); err != nil {
				emit(harness.Event{Kind: "err", Text: fmt.Sprintf("写入 %s 失败: %v", relPath, err)})
				return harness.ToolResult{Output: "error: 写入文件失败: " + err.Error(), IsError: true}
			}
			if state != nil && state.fileCache != nil {
				state.fileCache.recordWrite(relPath, []byte(content))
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
			outMsg := fmt.Sprintf("ok: wrote %d bytes to %s (+%d -%d)", len(content), relPath, adds, dels)
			if diag := runPostEditDiagnostics(ctx, sbx, sandboxID, relPath, content); diag != "" {
				outMsg += "\n" + diag
			}
			return harness.ToolResult{
				Output: outMsg,
			}
		},
	})

	// 4. find_files：直接调用沙箱内预装的 fd 单次高速查找文件。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "find_files",
			Description: "在沙箱工作区按目录、glob 模式与深度查找文件（基于预装 fd，自动忽略 .git/node_modules/dist 等产物目录）。",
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

			matched, truncated, err := execSandboxFind(ctx, sbx, sandboxID, dir, pattern, maxDepth, maxRes)
			if err != nil {
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}

			emit(harness.Event{
				Kind: "search",
				Text: fmt.Sprintf("查找文件 %s（pattern=%q，命中 %d 项）", dir, pattern, len(matched)),
			})
			if len(matched) == 0 {
				return harness.ToolResult{Output: fmt.Sprintf("在 %s 下未找到匹配文件。", dir)}
			}
			var sb strings.Builder
			sb.WriteString(strings.Join(matched, "\n"))
			if truncated {
				fmt.Fprintf(&sb, "\n... 已达到上限 %d 项，可缩小 dir 或增加 pattern 进一步筛选。", maxRes)
			}
			return harness.ToolResult{Output: sb.String()}
		},
	})

	// 5. grep_search：直接调用沙箱内预装的 ripgrep (rg) 单次高速检索代码内容。
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "grep_search",
			Description: "在沙箱工作区代码中按关键字或正则表达式搜索内容（基于预装 rg），返回匹配的文件路径、行号、可选上下文行与代码行。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]any{
					"query":         map[string]any{"type": "string", "description": "要搜索的字符串或正则表达式"},
					"dir":           map[string]any{"type": "string", "description": "搜索目录，默认 '.'"},
					"glob":          map[string]any{"type": "string", "description": "可选文件过滤模式，如 '*.go'、'*.ts'"},
					"is_regex":      map[string]any{"type": "boolean", "description": "是否按正则表达式匹配，默认 true；若搜索含特殊符号的纯字面量可设 false"},
					"context_lines": map[string]any{"type": "integer", "description": "可选匹配行前后上下文行数（0-5，默认 0）"},
					"max_results":   map[string]any{"type": "integer", "description": "最大返回匹配行数，默认 80"},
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
			isRegex := true
			if rawRegex, exists := args["is_regex"]; exists {
				if b, ok := rawRegex.(bool); ok {
					isRegex = b
				}
			}
			ctxLines := intArg(args, "context_lines", 0)
			maxRes := intArg(args, "max_results", defaultGrepMaxResults)
			if maxRes <= 0 {
				maxRes = defaultGrepMaxResults
			}

			hits, truncated, err := execSandboxGrep(ctx, sbx, sandboxID, query, dir, globPat, isRegex, ctxLines, maxRes)
			if err != nil {
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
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

	// 6. run_command：通用终端原语，支持只读命令并发、流式日志、智能头尾截断与受控后台任务启动。
	reg.Register(harness.Tool{
		ReadOnly:    false,
		CanParallel: isReadOnlyShellCommand,
		Def: llm.ToolDef{
			Name:        "run_command",
			Description: "在沙箱工作区内执行任意 Shell 命令（构建、测试、安装依赖、Git、删除/移动文件等）。纯只读查询命令支持同轮并发；启动常驻服务或长耗时后台进程时可设 background=true，随后通过 task_output / task_stop 查看日志或安全终止。",
			Parameters: map[string]any{
				"type":     "object",
				"required": []string{"command"},
				"properties": map[string]any{
					"command":          map[string]any{"type": "string", "description": "要执行的 Shell 命令"},
					"work_dir":         map[string]any{"type": "string", "description": "可选相对工作目录"},
					"timeout_sec":      map[string]any{"type": "integer", "description": "可选总超时秒数（默认 300，上限 600）"},
					"idle_timeout_sec": map[string]any{"type": "integer", "description": "可选无输出静默超时秒数（默认 90，防止测试挂死或交互等待空耗；设为 0 可关闭静默检测）"},
					"background":       map[string]any{"type": "boolean", "description": "是否以后台托管进程方式启动（立即返回 task_id，用于开发服务器等常驻进程）"},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			command := strings.TrimSpace(strArg(args, "command"))
			if command == "" {
				return harness.ToolResult{Output: "error: command 不能为空", IsError: true}
			}
			workDir := strings.TrimSpace(strArg(args, "work_dir"))
			if bg, _ := args["background"].(bool); bg {
				if isFileOnlyWorkspace(sbx) {
					return harness.ToolResult{Output: "error: 当前工作区不支持后台进程", IsError: true}
				}
				return startSandboxBackgroundTask(ctx, sbx, sandboxID, state, command, workDir, emit)
			}
			timeoutSec := intArg(args, "timeout_sec", defaultCmdTimeoutSec)
			if timeoutSec <= 0 {
				timeoutSec = defaultCmdTimeoutSec
			}
			if timeoutSec > maxCmdTimeoutSec {
				timeoutSec = maxCmdTimeoutSec
			}
			idleTimeoutSec := intArg(args, "idle_timeout_sec", defaultCmdIdleTimeoutSec)
			if idleTimeoutSec < 0 {
				idleTimeoutSec = 0
			}
			if idleTimeoutSec > timeoutSec {
				idleTimeoutSec = timeoutSec
			}

			// 首次安装依赖或长构建期间实时节流推送增量输出；无新输出时每 28 秒发心跳，持续静默超阈值则主动终止挂死命令。
			var emitMu sync.Mutex
			emitSafe := func(ev harness.Event) {
				emitMu.Lock()
				defer emitMu.Unlock()
				emit(ev)
			}
			emitSafe(harness.Event{Kind: "cmd", Text: "$ " + command})

			var (
				streamMu       sync.Mutex
				streamBuf      strings.Builder
				capturedTail   strings.Builder
				lastOutputTime = time.Now()
				streamFlushes  int
			)
			const maxStreamFlushes = 24
			flushStream := func(force bool) {
				streamMu.Lock()
				if streamBuf.Len() == 0 || streamFlushes >= maxStreamFlushes {
					streamMu.Unlock()
					return
				}
				if !force && streamBuf.Len() < 900 {
					streamMu.Unlock()
					return
				}
				chunk := strings.TrimSpace(streamBuf.String())
				streamBuf.Reset()
				streamFlushes++
				streamMu.Unlock()
				if chunk != "" {
					emitSafe(harness.Event{Kind: "cmd", Text: harness.TruncateHeadTail(chunk, 900)})
				}
			}
			onOutput := func(_ string, chunk string) {
				if strings.TrimSpace(chunk) == "" {
					return
				}
				streamMu.Lock()
				lastOutputTime = time.Now()
				// 保留最近 8KB 原始输出用于静默超时提前终止时定位挂起位置。
				if capturedTail.Len()+len(chunk) > maxCapturedIdleTailBytes {
					combined := capturedTail.String() + chunk
					if len(combined) > maxCapturedIdleTailBytes {
						combined = combined[len(combined)-maxCapturedIdleTailBytes:]
					}
					capturedTail.Reset()
					capturedTail.WriteString(combined)
				} else {
					capturedTail.WriteString(chunk)
				}
				if streamFlushes < maxStreamFlushes {
					if streamBuf.Len() > 0 && !strings.HasSuffix(streamBuf.String(), "\n") {
						streamBuf.WriteByte('\n')
					}
					streamBuf.WriteString(chunk)
				}
				shouldFlush := streamBuf.Len() >= 900
				streamMu.Unlock()
				if shouldFlush {
					flushStream(false)
				}
			}

			execCtx, cancelExec := context.WithCancel(ctx)
			defer cancelExec()
			var idleTimedOut atomic.Bool

			heartbeatStop := make(chan struct{})
			var heartbeat sync.WaitGroup
			heartbeat.Go(func() {
				flushTicker := time.NewTicker(2 * time.Second)
				defer flushTicker.Stop()
				started := time.Now()
				lastBeat := started
				idleLimit := time.Duration(idleTimeoutSec) * time.Second
				for {
					select {
					case <-heartbeatStop:
						return
					case now := <-flushTicker.C:
						flushStream(true)
						streamMu.Lock()
						idle := now.Sub(lastOutputTime)
						streamMu.Unlock()
						if idleLimit > 0 && idle >= idleLimit {
							idleTimedOut.Store(true)
							cancelExec()
							return
						}
						if idle >= 28*time.Second && now.Sub(lastBeat) >= 28*time.Second {
							lastBeat = now
							emitSafe(harness.Event{
								Kind: "info",
								Text: fmt.Sprintf("命令仍在执行中（已耗时 %ds，静默 %ds / 上限 %ds）",
									int(now.Sub(started).Seconds()), int(idle.Seconds()), timeoutSec),
							})
						}
					}
				}
			})
			res, err := sbx.Exec(execCtx, sandboxID, sandbox.ExecCmd{
				Command: command,
				WorkDir: workDir,
				Timeout: time.Duration(timeoutSec) * time.Second,
			}, onOutput)
			close(heartbeatStop)
			heartbeat.Wait()
			flushStream(true)
			if idleTimedOut.Load() {
				streamMu.Lock()
				tailOut := strings.TrimSpace(capturedTail.String())
				streamMu.Unlock()
				msg := fmt.Sprintf("命令已连续 %ds 无任何输出，已按静默超时提前终止（请检查是否存在挂起的测试定时器/常驻进程/交互输入等待或死锁；若确属静默长构建可传入更大的 idle_timeout_sec）", idleTimeoutSec)
				emitSafe(harness.Event{Kind: "err", Text: msg})
				if tailOut != "" {
					msg += "\n\n中止前最后捕获的输出：\n" + harness.TruncateHeadTail(tailOut, 2400)
				}
				return harness.ToolResult{Output: "error: " + msg, IsError: true}
			}
			if err != nil {
				emitSafe(harness.Event{Kind: "err", Text: "命令执行失败: " + err.Error()})
				return harness.ToolResult{Output: "error: " + err.Error(), IsError: true}
			}

			rawOut := strings.TrimSpace(strings.TrimSpace(res.Stdout) + "\n" + strings.TrimSpace(res.Stderr))
			clipped := smartClipCommandOutput(rawOut, res.ExitCode)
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

	// 7. apply_patch：跨多文件原子精确补丁工具。
	registerApplyPatchTool(reg, sbx, sandboxID, state)

	// 8. task_output / task_stop：沙箱受控后台进程观测与终止原语（仅支持 Exec 的沙箱挂载）。
	if !isFileOnlyWorkspace(sbx) {
		registerBackgroundTaskTools(reg, sbx, sandboxID, state)
	}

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

// adaptLineEndingsForEdit 当目标文件使用 CRLF 而模型传入 LF 片段（或反之）导致精确匹配失败时，
// 透明对齐换行符并保留原文件换行风格，避免 Windows 仓库编辑无谓失败重试。
func adaptLineEndingsForEdit(content, oldText, newText string) (string, string) {
	if strings.Count(content, oldText) > 0 {
		return oldText, newText
	}
	if strings.Contains(content, "\r\n") && !strings.Contains(oldText, "\r\n") && strings.Contains(oldText, "\n") {
		crlfOld := strings.ReplaceAll(oldText, "\n", "\r\n")
		if strings.Count(content, crlfOld) > 0 {
			crlfNew := strings.ReplaceAll(strings.ReplaceAll(newText, "\r\n", "\n"), "\n", "\r\n")
			return crlfOld, crlfNew
		}
	}
	if !strings.Contains(content, "\r\n") && strings.Contains(oldText, "\r\n") {
		lfOld := strings.ReplaceAll(oldText, "\r\n", "\n")
		if strings.Count(content, lfOld) > 0 {
			lfNew := strings.ReplaceAll(newText, "\r\n", "\n")
			return lfOld, lfNew
		}
	}
	return oldText, newText
}

// applyExactEdits 对原文本执行原子精确替换：先全部校验存在且唯一，再按顺序替换；
// 兼容 Windows CRLF 与 LF 换行符差异，未命中时附带候选行号提示，减少模型额外 read_file 往返。
func applyExactEdits(before string, edits []editPair) (string, error) {
	resolved := make([]editPair, len(edits))
	for i, ed := range edits {
		oldStr, newStr := adaptLineEndingsForEdit(before, ed.OldText, ed.NewText)
		count := strings.Count(before, oldStr)
		if count == 0 {
			hint := formatEditMismatchHint(before, ed.OldText)
			if hint != "" {
				return "", fmt.Errorf("第 %d 处编辑未找到精确匹配的 old_text。%s", i+1, hint)
			}
			return "", fmt.Errorf("第 %d 处编辑未找到精确匹配的 old_text，请先 read_file 确认最新行内容与缩进", i+1)
		}
		if count > 1 {
			return "", fmt.Errorf("第 %d 处编辑的 old_text 在文件中匹配到 %d 处，请补充更多前后文确保唯一性", i+1, count)
		}
		resolved[i] = editPair{OldText: oldStr, NewText: newStr}
	}
	current := before
	for i, ed := range resolved {
		if strings.Count(current, ed.OldText) != 1 {
			return "", fmt.Errorf("第 %d 处编辑与其他编辑存在重叠冲突，请合并为单处编辑", i+1)
		}
		current = strings.Replace(current, ed.OldText, ed.NewText, 1)
	}
	return current, nil
}

// buildUnifiedDiff 基于标准 Myers 差分算法生成真实多 Hunk Unified Diff 并统计精确增删行数。
func buildUnifiedDiff(relPath, before, after string) (string, int, int) {
	if before == after {
		return "", 0, 0
	}
	patch := udiff.Unified("a/"+relPath, "b/"+relPath, before, after)
	var adds, dels int
	for line := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			adds++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			dels++
		}
	}
	return patch, adds, dels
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

// RegisterVisualScreenshotTool 为 Web 项目的独立验收阶段注册基于控制面 chromedp 的真实无头截图工具。
// 仅访问当前隔离沙箱内的运行服务端口，严禁访问外部任意主机；截图通过多模态图片载荷返回给模型（纯文本模型自动降级）。
func RegisterVisualScreenshotTool(reg *harness.Registry, sbx sandbox.Provider, sandboxID, defaultBaseURL string, state *CodingToolState) {
	if reg == nil || sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return
	}
	reg.Register(harness.Tool{
		ReadOnly: true,
		Def: llm.ToolDef{
			Name:        "capture_screenshot",
			Description: "使用真实无头 Chromium 打开隔离沙箱内已启动的 Web 服务页面，支持可选前置初始化脚本（init_script）与交互动作序列（actions：click/fill/wait/scroll/eval），截取 PNG 画面并返回视口尺寸、DOM 文本量与浏览器控制台/网络报错。仅接受相对路径与沙箱监听端口。",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":        map[string]any{"type": "string", "description": "页面相对路径，默认 /"},
					"port":        map[string]any{"type": "integer", "description": "沙箱内应用监听端口（省略时优先使用已就绪预览服务地址，否则默认 8080）"},
					"width":       map[string]any{"type": "integer", "description": "视口宽度像素（320-1920，默认 1280）"},
					"height":      map[string]any{"type": "integer", "description": "视口高度像素（320-1600，默认 800）"},
					"wait_ms":     map[string]any{"type": "integer", "description": "页面就绪后额外等待毫秒数（100-5000，默认 600）"},
					"init_script": map[string]any{"type": "string", "description": "可选：在页面自身脚本执行前注入的 JS（可用于预置 localStorage/登录态或 Mock 浏览器能力，无需另起临时代理页）"},
					"actions": map[string]any{
						"type":        "array",
						"description": "可选：页面就绪后按序执行的交互动作列表（最多 12 步）",
						"items": map[string]any{
							"type":     "object",
							"required": []string{"type"},
							"properties": map[string]any{
								"type":     map[string]any{"type": "string", "description": "动作类型：click | fill | wait | scroll | eval"},
								"selector": map[string]any{"type": "string", "description": "click / fill / scroll 目标 CSS 选择器"},
								"value":    map[string]any{"type": "string", "description": "fill 填充内容"},
								"script":   map[string]any{"type": "string", "description": "eval 执行的 JS 函数体"},
								"wait_ms":  map[string]any{"type": "integer", "description": "wait 等待毫秒数或动作后额外等待"},
								"scroll_y": map[string]any{"type": "integer", "description": "scroll 纵向像素偏移（未指定 selector 时生效）"},
							},
						},
					},
				},
			},
		},
		Execute: func(ctx context.Context, args map[string]any, emit func(harness.Event)) harness.ToolResult {
			relPath := strings.TrimSpace(strArg(args, "path"))
			if relPath == "" {
				relPath = "/"
			}
			if strings.Contains(relPath, "://") || strings.HasPrefix(relPath, "//") {
				return harness.ToolResult{Output: "path 参数仅允许沙箱站内相对路径（如 / 或 /index.html），不允许外部 URL", IsError: true}
			}
			if !strings.HasPrefix(relPath, "/") {
				relPath = "/" + relPath
			}
			port := intArg(args, "port", 0)
			width := max(320, min(1920, intArg(args, "width", 1280)))
			height := max(320, min(1600, intArg(args, "height", 800)))
			waitMS := max(100, min(5000, intArg(args, "wait_ms", 600)))
			initScript := strArg(args, "init_script")
			actions := parseCaptureActions(args["actions"])

			baseURL := strings.TrimRight(strings.TrimSpace(defaultBaseURL), "/")
			if port > 0 || !strings.HasPrefix(strings.ToLower(baseURL), "http") {
				if port <= 0 {
					port = 8080
				}
				if res, ok := sbx.(sandbox.EndpointResolver); ok {
					u, err := res.ResolveEndpoint(ctx, sandboxID, port)
					if err != nil {
						return harness.ToolResult{Output: "解析沙箱访问地址失败: " + err.Error(), IsError: true}
					}
					baseURL = strings.TrimRight(u, "/")
				} else {
					baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
				}
			}

			targetURL := baseURL + relPath
			emit(harness.Event{Kind: "read", ToolName: "capture_screenshot", Text: fmt.Sprintf("无头浏览器渲染截图 %s（%d×%d）", relPath, width, height)})
			capRes, err := testgate.CapturePageScreenshot(ctx, testgate.PageCaptureOptions{
				URL:        targetURL,
				Width:      width,
				Height:     height,
				WaitMS:     waitMS,
				InitScript: initScript,
				Actions:    actions,
			})
			if err != nil {
				emit(harness.Event{Kind: "err", ToolName: "capture_screenshot", Text: "页面截图失败: " + err.Error()})
				return harness.ToolResult{Output: fmt.Sprintf("访问 %s 截图失败（请确认沙箱内服务已监听对应端口且绑定 0.0.0.0）: %v", relPath, err), IsError: true}
			}

			var sb strings.Builder
			fmt.Fprintf(&sb, "已采集页面真实渲染截图：%s（视口 %d×%d，PNG %d 字节）\n", relPath, capRes.Width, capRes.Height, len(capRes.PNG))
			fmt.Fprintf(&sb, "页面指标：可见文本 %d 字符 · 交互元素 %d 个 · 可视画布/图形元素 %d 个 · 滚动宽度 %dpx / 视口宽度 %dpx\n",
				capRes.TextLen, capRes.Interactive, capRes.VisualMedia, capRes.ScrollWidth, capRes.InnerWidth)
			if len(capRes.ActionLogs) > 0 {
				fmt.Fprintf(&sb, "交互动作记录：%s\n", strings.Join(capRes.ActionLogs, " ; "))
			}
			if len(capRes.JSErrors) > 0 {
				fmt.Fprintf(&sb, "JS 未捕获异常（%d）：%s\n", len(capRes.JSErrors), strings.Join(capRes.JSErrors, " | "))
			}
			if len(capRes.ConsoleErrors) > 0 {
				fmt.Fprintf(&sb, "Console Error（%d）：%s\n", len(capRes.ConsoleErrors), strings.Join(capRes.ConsoleErrors, " | "))
			}
			if len(capRes.HTTPErrors) > 0 {
				fmt.Fprintf(&sb, "HTTP 资源异常（%d）：%s\n", len(capRes.HTTPErrors), strings.Join(capRes.HTTPErrors, " | "))
			}
			if len(capRes.NetErrors) > 0 {
				fmt.Fprintf(&sb, "网络加载失败（%d）：%s\n", len(capRes.NetErrors), strings.Join(capRes.NetErrors, " | "))
			}
			errTotal := len(capRes.JSErrors) + len(capRes.ConsoleErrors) + len(capRes.HTTPErrors) + len(capRes.NetErrors)
			if errTotal == 0 {
				sb.WriteString("运行期异常：无（JS/Console/HTTP/网络均正常）\n")
			}
			shotTotal, cleanShotTotal := state.recordScreenshot(errTotal == 0)
			fmt.Fprintf(&sb, "会话截图统计：本会话已采集 %d 次页面截图（其中无运行异常 %d 次）\n", shotTotal, cleanShotTotal)

			var imgs []llm.ImagePart
			if len(capRes.PNG) > 0 {
				imgs = append(imgs, llm.ImagePart{
					MimeType:   "image/png",
					DataBase64: base64.StdEncoding.EncodeToString(capRes.PNG),
				})
			}
			emit(harness.Event{Kind: "ok", ToolName: "capture_screenshot", Text: fmt.Sprintf("已完成页面截图（%d×%d，异常 %d 项）", capRes.Width, capRes.Height, errTotal)})
			return harness.ToolResult{
				Output: sb.String(),
				Images: imgs,
			}
		},
	})
}

func parseCaptureActions(raw any) []testgate.PageCaptureAction {
	items, ok := raw.([]any)
	if !ok || len(items) == 0 {
		return nil
	}
	out := make([]testgate.PageCaptureAction, 0, min(len(items), 12))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		actType := strings.TrimSpace(strArg(m, "type"))
		if actType == "" {
			continue
		}
		out = append(out, testgate.PageCaptureAction{
			Type:     actType,
			Selector: strings.TrimSpace(strArg(m, "selector")),
			Value:    strArg(m, "value"),
			Script:   strArg(m, "script"),
			WaitMS:   intArg(m, "wait_ms", 0),
			ScrollY:  intArg(m, "scroll_y", 0),
		})
		if len(out) >= 12 {
			break
		}
	}
	return out
}
