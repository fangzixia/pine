package builtin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"pine/internal/engine/builtin/harness"
	"pine/internal/sandbox"
)

const (
	fileStateCacheMaxEntries        = 100
	fileStateCacheMaxBytes          = 16 * 1024 * 1024
	postCompactMaxFilesToRestore    = 5
	postCompactMaxBytesPerFile      = 15_000 // ~5K tokens
	postCompactTotalRestoreMaxBytes = 72_000 // ~24K tokens
	persistedToolResultDir          = "/tmp/pine-tool-results"
	bgTaskDir                       = "/tmp/pine-bg"
)

var (
	safePersistedResultFileRe = regexp.MustCompile(`^/tmp/pine-tool-results/[a-zA-Z0-9._-]{1,120}\.txt$`)
	safeIdentifierRe          = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
)

type fileReadRecord struct {
	path       string
	sha256Hex  string
	startLine  int
	endLine    int
	totalLines int
	isFullRead bool
	fromEdit   bool // 写操作更新的记录不可触发 read_file 去重存根，防止误把旧读取当最新内容
	sizeBytes  int
	accessedAt time.Time
}

// fileStateCache 维护单次 Agent 会话已读取/编辑过的文件状态缓存（并发安全 LRU）：
// 1）read_file 同范围且内容未变时直接返回轻量去重存根，减少重复上下文膨胀与缓存写入；
// 2）edit_file / write_file（覆写已有文件）/ apply_patch 写入前校验文件是否已读且未被外部修改，防止陈旧视图盲覆盖；
// 3）上下文压缩后按最近访问顺序自动从沙箱恢复 Top-N 活跃文件，消除压缩失忆。
type fileStateCache struct {
	mu         sync.Mutex
	records    map[string]*fileReadRecord
	totalBytes int
}

func newFileStateCache() *fileStateCache {
	return &fileStateCache{
		records: make(map[string]*fileReadRecord),
	}
}

func normalizeCachePath(relPath string) string {
	clean := strings.TrimSpace(strings.ReplaceAll(relPath, "\\", "/"))
	clean = strings.TrimPrefix(clean, "./")
	if clean == "" {
		return ""
	}
	return path.Clean(clean)
}

func hashContentBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// checkUnchangedRead 判断同路径、同范围的重复读取是否内容未变且仍位于当前上下文中。
func (c *fileStateCache) checkUnchangedRead(relPath string, current []byte, startLine, endLine int) bool {
	if c == nil {
		return false
	}
	key := normalizeCachePath(relPath)
	if key == "" {
		return false
	}
	curHash := hashContentBytes(current)

	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.records[key]
	if !ok || rec.fromEdit || rec.sha256Hex != curHash {
		return false
	}
	if rec.isFullRead || (rec.startLine <= startLine && rec.endLine >= endLine) {
		rec.accessedAt = time.Now()
		return true
	}
	return false
}

// recordRead 记录一次成功的 read_file 视图。
func (c *fileStateCache) recordRead(relPath string, content []byte, startLine, endLine, totalLines int) {
	if c == nil {
		return
	}
	key := normalizeCachePath(relPath)
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if prev, ok := c.records[key]; ok {
		c.totalBytes -= prev.sizeBytes
	}
	rec := &fileReadRecord{
		path:       key,
		sha256Hex:  hashContentBytes(content),
		startLine:  startLine,
		endLine:    endLine,
		totalLines: totalLines,
		isFullRead: startLine <= 1 && endLine >= totalLines,
		fromEdit:   false,
		sizeBytes:  len(content),
		accessedAt: time.Now(),
	}
	c.records[key] = rec
	c.totalBytes += rec.sizeBytes
	c.evictLocked()
}

// recordWrite 在文件写入成功后同步刷新哈希与访问时间（不作为 read 去重依据）。
func (c *fileStateCache) recordWrite(relPath string, content []byte) {
	if c == nil {
		return
	}
	key := normalizeCachePath(relPath)
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if prev, ok := c.records[key]; ok {
		c.totalBytes -= prev.sizeBytes
	}
	rec := &fileReadRecord{
		path:       key,
		sha256Hex:  hashContentBytes(content),
		fromEdit:   true,
		sizeBytes:  len(content),
		accessedAt: time.Now(),
	}
	c.records[key] = rec
	c.totalBytes += rec.sizeBytes
	c.evictLocked()
}

// validateBeforeModify 校验待修改的已有文件是否已读取且自上次读写后未被外部修改。
func (c *fileStateCache) validateBeforeModify(relPath string, current []byte) (bool, string) {
	if c == nil {
		return true, ""
	}
	key := normalizeCachePath(relPath)
	if key == "" {
		return true, ""
	}
	curHash := hashContentBytes(current)

	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.records[key]
	if !ok {
		return false, fmt.Sprintf("修改已有文件 %s 前请先调用 read_file 读取最新内容，避免基于过时假设盲目覆盖。", relPath)
	}
	if rec.sha256Hex != curHash {
		return false, fmt.Sprintf("文件 %s 自上次读取或编辑后已被外部命令或其他操作修改，请先重新调用 read_file 确认最新内容后再修改。", relPath)
	}
	return true, ""
}

// buildPostCompactRestore 在上下文压缩后按最近访问顺序从沙箱恢复 Top-N 活跃文件片段，
// 并重置旧的读取去重标记，确保模型在压缩后既立即可见正在编辑的关键文件，又不会命中过期的去重存根。
func (c *fileStateCache) buildPostCompactRestore(ctx context.Context, sbx sandbox.Provider, sandboxID string) string {
	if c == nil || sbx == nil || strings.TrimSpace(sandboxID) == "" {
		return ""
	}

	c.mu.Lock()
	snapshot := make([]fileReadRecord, 0, len(c.records))
	for _, rec := range c.records {
		if strings.HasPrefix(rec.path, persistedToolResultDir) {
			continue
		}
		snapshot = append(snapshot, *rec)
	}
	// 清空旧去重记录：历史中的 read_file 已被压缩摘要替换，后续再次 read_file 不应返回“仍在上下文中”。
	clear(c.records)
	c.totalBytes = 0
	c.mu.Unlock()

	if len(snapshot) == 0 {
		return ""
	}
	slices.SortFunc(snapshot, func(a, b fileReadRecord) int {
		if a.accessedAt.After(b.accessedAt) {
			return -1
		}
		if b.accessedAt.After(a.accessedAt) {
			return 1
		}
		return strings.Compare(a.path, b.path)
	})

	var sb strings.Builder
	restoredFiles := 0
	usedBytes := 0
	for _, item := range snapshot {
		if restoredFiles >= postCompactMaxFilesToRestore || usedBytes >= postCompactTotalRestoreMaxBytes {
			break
		}
		raw, err := sbx.ReadFile(ctx, sandboxID, item.path)
		if err != nil || len(raw) == 0 {
			continue
		}
		// 跳过二进制文件
		if strings.IndexByte(string(raw[:min(len(raw), 512)]), 0) >= 0 {
			continue
		}
		lines := slices.Collect(strings.SplitSeq(string(raw), "\n"))
		total := len(lines)
		startLine := 1
		endLine := total
		if item.startLine > 1 && item.endLine >= item.startLine && item.startLine <= total {
			startLine = item.startLine
			endLine = min(item.endLine, total)
		}

		var fileBuf strings.Builder
		fmt.Fprintf(&fileBuf, "#### 文件：%s（L%d-L%d / 共 %d 行）\n", item.path, startLine, endLine, total)
		budget := min(postCompactMaxBytesPerFile, postCompactTotalRestoreMaxBytes-usedBytes)
		truncated := false
		for idx := startLine - 1; idx < endLine; idx++ {
			line := fmt.Sprintf("%d: %s\n", idx+1, strings.TrimRight(lines[idx], "\r"))
			if fileBuf.Len()+len(line) > budget {
				truncated = true
				endLine = idx
				break
			}
			fileBuf.WriteString(line)
		}
		if truncated {
			fileBuf.WriteString("... [该文件片段已按压缩恢复预算截断，可按需使用 read_file 读取其余行]\n")
		}
		fileBuf.WriteByte('\n')

		sb.WriteString(fileBuf.String())
		usedBytes += fileBuf.Len()
		restoredFiles++
		// 同步刷新缓存，使模型在压缩后直接编辑刚恢复的文件时无需二次重读。
		c.recordRead(item.path, raw, startLine, max(startLine, endLine), total)
	}
	if restoredFiles == 0 {
		return ""
	}
	return fmt.Sprintf("### 压缩后自动恢复的最近活跃文件（共 %d 个，已同步沙箱最新内容）\n\n%s", restoredFiles, strings.TrimSpace(sb.String()))
}

func (c *fileStateCache) evictLocked() {
	for len(c.records) > fileStateCacheMaxEntries || (c.totalBytes > fileStateCacheMaxBytes && len(c.records) > 1) {
		var oldestKey string
		var oldestTime time.Time
		for k, rec := range c.records {
			if oldestKey == "" || rec.accessedAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = rec.accessedAt
			}
		}
		if oldestKey == "" {
			break
		}
		c.totalBytes -= c.records[oldestKey].sizeBytes
		delete(c.records, oldestKey)
	}
}

// buildSandboxToolResultPersister 构造将超大工具输出写入沙箱 /tmp/pine-tool-results/ 的落盘回调，
// 避免污染工作区 git 状态，同时允许模型通过 read_file 或 run_command 按需精准回查任意片段。
// BuildSandboxToolResultPersister 返回将超大工具输出写入沙箱 /tmp/pine-tool-results/ 的持久化函数。
func BuildSandboxToolResultPersister(sbx sandbox.Provider, sandboxID string) harness.ToolResultPersister {
	if sbx == nil || strings.TrimSpace(sandboxID) == "" || isFileOnlyWorkspace(sbx) {
		return nil
	}
	return func(ctx context.Context, toolCallID, toolName, content string) (string, error) {
		safeID := safeIdentifierRe.ReplaceAllString(strings.TrimSpace(toolCallID), "_")
		if safeID == "" {
			safeID = fmt.Sprintf("call_%d", time.Now().UnixNano())
		}
		if len(safeID) > 64 {
			safeID = safeID[:64]
		}
		safeName := safeIdentifierRe.ReplaceAllString(strings.TrimSpace(toolName), "_")
		if len(safeName) > 32 {
			safeName = safeName[:32]
		}
		fileName := safeID
		if safeName != "" {
			fileName = safeName + "_" + safeID
		}
		targetPath := fmt.Sprintf("%s/%s.txt", persistedToolResultDir, fileName)
		b64 := base64.StdEncoding.EncodeToString([]byte(content))
		cmd := fmt.Sprintf("mkdir -p %s && printf '%%s' %s | base64 -d > %s",
			shellSingleQuote(persistedToolResultDir), shellSingleQuote(b64), shellSingleQuote(targetPath))
		pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		res, err := sbx.Exec(pctx, sandboxID, sandbox.ExecCmd{Command: cmd, Timeout: 10 * time.Second}, nil)
		if err != nil {
			return "", err
		}
		if res == nil || res.ExitCode != 0 {
			errMsg := ""
			if res != nil {
				errMsg = strings.TrimSpace(res.Stderr)
			}
			return "", fmt.Errorf("写入持久化工具输出失败: %s", errMsg)
		}
		return targetPath, nil
	}
}

func isPersistedToolResultPath(p string) bool {
	return safePersistedResultFileRe.MatchString(strings.TrimSpace(p))
}

// isReadOnlyShellCommand 静态判断 run_command 是否属于无副作用的纯只读查询命令，
// 仅在严格确认无重定向、无命令替换、无写型子命令时返回 true，允许与 read_file / grep_search 同轮并发。
func isReadOnlyShellCommand(args map[string]any) bool {
	if args == nil {
		return false
	}
	if bg, _ := args["background"].(bool); bg {
		return false
	}
	raw, _ := args["command"].(string)
	cmd := strings.TrimSpace(raw)
	if cmd == "" {
		return false
	}
	// 包含重定向、命令替换、换行多语句或后台运行符的一律保守按写命令串行处理。
	forbidden := []string{">", ">>", "<", "$(", "`", "\n", ";", "&", "||"}
	for _, tok := range forbidden {
		if strings.Contains(cmd, tok) {
			return false
		}
	}
	// 允许纯只读命令通过单管道组合（如 git log | head -n 20），逐段校验均必须为只读白名单。
	segments := strings.SplitSeq(cmd, "|")
	for seg := range segments {
		if !isSingleReadOnlySegment(strings.TrimSpace(seg)) {
			return false
		}
	}
	return true
}

func isSingleReadOnlySegment(seg string) bool {
	fields := strings.Fields(seg)
	if len(fields) == 0 {
		return false
	}
	bin := fields[0]
	switch bin {
	case "ls", "ll", "pwd", "cat", "head", "tail", "wc", "which", "type", "uname", "id", "whoami", "date", "printenv", "env", "stat", "file", "du", "df", "realpath", "dirname", "basename", "rg", "fd", "grep", "egrep", "fgrep", "diff", "sort", "uniq", "cut", "tr", "tree", "ps", "ss", "lsof":
		// 禁止原地编辑或写文件标志
		for _, f := range fields[1:] {
			if f == "-i" || f == "--in-place" || f == "-o" || strings.HasPrefix(f, "--output") {
				return false
			}
		}
		return true
	case "sed":
		for _, f := range fields[1:] {
			if f == "-i" || strings.HasPrefix(f, "-i") || f == "--in-place" {
				return false
			}
		}
		return true
	case "git":
		if len(fields) < 2 {
			return false
		}
		sub := fields[1]
		switch sub {
		case "status", "diff", "log", "show", "rev-parse", "ls-files", "blame", "describe", "shortlog":
			return true
		case "branch":
			// 仅允许查询分支，拦截删除/创建/重命名
			for _, f := range fields[2:] {
				if f == "-d" || f == "-D" || f == "-m" || f == "-M" || f == "-f" || !strings.HasPrefix(f, "-") {
					return false
				}
			}
			return true
		default:
			return false
		}
	case "go":
		if len(fields) >= 2 && (fields[1] == "version" || fields[1] == "env" || fields[1] == "list" || fields[1] == "doc") {
			return true
		}
		return false
	case "node", "npm", "pnpm", "yarn", "python", "python3", "pip", "pip3", "rustc", "cargo":
		return len(fields) == 2 && (fields[1] == "-v" || fields[1] == "--version")
	default:
		return false
	}
}

type bgTaskRecord struct {
	ID        string
	Command   string
	WorkDir   string
	LogPath   string
	PIDPath   string
	StartedAt time.Time
}
