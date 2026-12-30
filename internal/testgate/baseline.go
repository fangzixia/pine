package testgate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"pine/internal/sandbox"
)

// baselineCheckResult 汇总基线保护检查的违规明细与哈希校验统计。
type baselineCheckResult struct {
	violations  []string
	hashChecked int
}

// normalizeRelPath 把相对路径规范化为 POSIX 风格：去除首尾空白、统一反斜杠、去掉重复的 ./ 前缀并折叠 ..。
func normalizeRelPath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.ReplaceAll(p, "\\", "/")
	for strings.HasPrefix(p, "./") {
		p = p[2:]
	}
	if p == "" {
		return ""
	}
	cleaned := path.Clean(p)
	if cleaned == "." {
		return ""
	}
	return cleaned
}

// baselinePathHit 判断变更路径是否命中受保护的 tests/baseline/ 目录。
// 兼容 ./ 前缀、Windows 反斜杠、大小写差异、多仓库挂载子目录与 "old -> new" 形式的改名表达。
func baselinePathHit(raw string) bool {
	segments := []string{raw}
	for _, sep := range []string{" -> ", " => "} {
		if before, after, ok := strings.Cut(raw, sep); ok {
			segments = append(segments, strings.TrimSpace(before), strings.TrimSpace(after))
		}
	}
	for _, seg := range segments {
		n := normalizeRelPath(seg)
		if n == "" {
			continue
		}
		lower := strings.ToLower(n)
		if lower == "tests/baseline" ||
			strings.HasPrefix(lower, "tests/baseline/") ||
			strings.Contains(lower, "/tests/baseline/") ||
			strings.HasSuffix(lower, "/tests/baseline") {
			return true
		}
	}
	return false
}

// evaluateBaselineCheck 同时执行路径规则与可选的内容哈希校验：
// 路径规则拦截 tests/baseline/ 下任何改动（含移出与改名）；
// 提供 BaselineHashes 时进一步读取工作目录（支持宿主机与 Docker 容器沙箱）中的实际文件计算 SHA-256。
func evaluateBaselineCheck(ctx context.Context, sbx sandbox.Provider, spec GateSpec) baselineCheckResult {
	var res baselineCheckResult
	for _, fc := range spec.Changed {
		if !baselinePathHit(fc.Path) {
			continue
		}
		rule := "路径位于受保护的 tests/baseline/ 目录"
		if ct := strings.TrimSpace(fc.ChangeType); ct != "" {
			rule += "，变更类型：" + ct
		}
		res.violations = append(res.violations, fmt.Sprintf(
			"受保护基线测试被改动: %s（命中规则：%s；已按 ./、反斜杠与大小写归一化匹配）", fc.Path, rule))
		if len(res.violations) >= 5 {
			break
		}
	}
	wfs := newWorkspaceFS(ctx, spec.WorkDir, sbx, spec.SandboxID)
	hashViolations, checked := verifyBaselineHashes(wfs, spec.BaselineHashes)
	res.hashChecked = checked
	res.violations = append(res.violations, hashViolations...)
	return res
}

// verifyBaselineHashes 按 BaselineHashes（相对路径 → 期望 SHA-256 十六进制摘要）逐个校验工作区中的文件内容。
func verifyBaselineHashes(wfs *workspaceFS, hashes map[string]string) ([]string, int) {
	if len(hashes) == 0 {
		return nil, 0
	}
	if wfs == nil || !wfs.available() {
		return []string{"已配置基线文件哈希但未提供可读工作目录或沙箱，无法校验基线内容"}, 0
	}
	var violations []string
	checked := 0
	for _, rawPath := range slices.Sorted(maps.Keys(hashes)) {
		rel := normalizeRelPath(rawPath)
		if rel == "" || rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
			violations = append(violations, fmt.Sprintf("基线哈希路径非法: %s", rawPath))
			continue
		}
		expected := strings.ToLower(strings.TrimSpace(hashes[rawPath]))
		got, err := wfs.fileSHA256(rel)
		checked++
		if err != nil {
			violations = append(violations, fmt.Sprintf("受保护基线文件缺失或不可读: %s（%v）", rel, err))
			continue
		}
		if expected == "" || got != expected {
			violations = append(violations, fmt.Sprintf(
				"受保护基线文件内容与基线哈希不一致: %s（期望 SHA-256 %s，实际 %s）",
				rel, compactHash(expected), compactHash(got)))
		}
	}
	return violations, checked
}

func compactHash(h string) string {
	if h == "" {
		return "空"
	}
	if len(h) > 16 {
		return h[:16] + "…"
	}
	return h
}

func fileSHA256(fullPath string) (string, error) {
	info, err := os.Stat(fullPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("目标为目录而非文件")
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
