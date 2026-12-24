package testgate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// DesktopDeliverable 表示桌面端项目产出的单个安装包或可执行产物信息。
type DesktopDeliverable struct {
	Name      string `json:"name"`
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
	Platform  string `json:"platform"`
	// Valid 表示文件大小与文件头（PE/ELF 等）静态校验是否通过。
	Valid bool   `json:"valid"`
	Issue string `json:"issue,omitempty"`
}

// DesktopVerifyResult 汇总桌面端项目的框架识别与构建产物检查结果。
type DesktopVerifyResult struct {
	Check     GateCheck            `json:"check"`
	Framework string               `json:"framework"`
	Artifacts []DesktopDeliverable `json:"artifacts,omitempty"`
}

// GeneralDeliverableSummary 描述通用软件项目的文档、测试与交付产物概览。
type GeneralDeliverableSummary struct {
	HasReadme     bool     `json:"has_readme"`
	ReadmeFile    string   `json:"readme_file,omitempty"`
	ReadmeChars   int      `json:"readme_chars,omitempty"`
	ReadmeValid   bool     `json:"readme_valid,omitempty"`
	TestFileCount int      `json:"test_file_count"`
	DocCount      int      `json:"doc_count"`
	OutputCount   int      `json:"output_count"`
	DocFiles      []string `json:"doc_files,omitempty"`
	OutputFiles   []string `json:"output_files,omitempty"`
}

// GeneralVerifyResult 汇总通用软件项目的交付物完整性检查结果。
type GeneralVerifyResult struct {
	Check   GateCheck                 `json:"check"`
	Summary GeneralDeliverableSummary `json:"summary"`
}

// RunDesktopArtifactCheck 识别桌面端框架（Electron/Tauri/Wails/通用），校验项目入口结构完整性，
// 并检查构建安装包与可执行产物的大小及文件头（PE "MZ"、ELF 等）。
// 通过仅代表产物静态结构核验通过，实际安装与启动仍需在目标桌面系统上验证。
func RunDesktopArtifactCheck(workDir string) DesktopVerifyResult {
	started := time.Now()
	framework := detectDesktopFramework(workDir)
	structureOK, structureDetail := verifyDesktopStructure(workDir, framework)
	artifacts := discoverDesktopDeliverables(workDir)
	dur := time.Since(started).Milliseconds()

	if len(artifacts) == 0 {
		summary := "未检测到已打包的桌面端安装文件，请先完成打包构建或导出源码在本地运行验收。"
		if !structureOK {
			summary += "另：" + structureDetail
		}
		return DesktopVerifyResult{
			Framework: framework,
			Check: GateCheck{
				ID:         "desktop_artifact",
				Title:      "桌面端构建产物与安装包体检",
				Category:   "quality",
				Status:     "skipped",
				Summary:    summary,
				DurationMS: dur,
				Output:     structureDetail,
			},
		}
	}

	var invalid []string
	for _, a := range artifacts {
		if !a.Valid {
			invalid = append(invalid, fmt.Sprintf("%s（%s）", a.RelPath, a.Issue))
		}
	}
	if !structureOK {
		return DesktopVerifyResult{
			Framework: framework,
			Artifacts: artifacts,
			Check: GateCheck{
				ID:         "desktop_artifact",
				Title:      "桌面端构建产物与安装包体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "检测到桌面端产物，但项目入口结构不完整：" + structureDetail,
				DurationMS: dur,
				Output:     structureDetail + "\n已发现产物：\n" + describeDesktopArtifacts(artifacts),
			},
		}
	}
	if len(invalid) > 0 {
		return DesktopVerifyResult{
			Framework: framework,
			Artifacts: artifacts,
			Check: GateCheck{
				ID:         "desktop_artifact",
				Title:      "桌面端构建产物与安装包体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    fmt.Sprintf("检测到 %d 个无效的桌面端产物（空文件或文件头不合法），无法作为可用安装包验收。", len(invalid)),
				DurationMS: dur,
				Output:     "无效产物：\n" + strings.Join(invalid, "\n") + "\n全部产物：\n" + describeDesktopArtifacts(artifacts),
			},
		}
	}

	return DesktopVerifyResult{
		Framework: framework,
		Artifacts: artifacts,
		Check: GateCheck{
			ID:         "desktop_artifact",
			Title:      "桌面端构建产物与安装包体检",
			Category:   "quality",
			Status:     "passed",
			Summary:    fmt.Sprintf("桌面端产物静态结构核验通过（%s；共 %d 个产物，入口结构与文件头合法），实际安装与启动需在目标桌面系统上验证。", structureDetail, len(artifacts)),
			DurationMS: dur,
			Output:     describeDesktopArtifacts(artifacts),
		},
	}
}

func describeDesktopArtifacts(artifacts []DesktopDeliverable) string {
	lines := make([]string, 0, len(artifacts))
	for _, a := range artifacts {
		state := "校验通过"
		if !a.Valid {
			state = "无效: " + a.Issue
		}
		lines = append(lines, fmt.Sprintf("- %s（%s，%d 字节）%s", a.RelPath, a.Platform, a.SizeBytes, state))
	}
	return strings.Join(lines, "\n")
}

// verifyDesktopStructure 校验桌面框架入口结构：Electron 需 main 入口文件存在且非空，
// Tauri 需 src-tauri 下的 tauri.conf.json 配置存在且非空，Wails 需 wails.json 存在且非空。
func verifyDesktopStructure(workDir, framework string) (bool, string) {
	if strings.TrimSpace(workDir) == "" {
		return false, "未提供项目工作目录，无法核验桌面端入口结构"
	}
	switch framework {
	case "Electron":
		raw, err := os.ReadFile(filepath.Join(workDir, "package.json"))
		if err != nil {
			return false, "Electron 项目缺少 package.json"
		}
		var pkg struct {
			Main string `json:"main"`
		}
		if json.Unmarshal(raw, &pkg) != nil {
			return false, "Electron 项目 package.json 无法解析"
		}
		mainRel := strings.TrimSpace(strings.ReplaceAll(pkg.Main, "\\", "/"))
		mainRel = strings.TrimPrefix(mainRel, "./")
		if mainRel == "" {
			return false, "Electron 项目 package.json 缺少 main 入口字段"
		}
		if strings.HasPrefix(mainRel, "/") || strings.Contains(mainRel, "..") {
			return false, "Electron 项目 main 入口路径非法: " + pkg.Main
		}
		full := filepath.Join(workDir, filepath.FromSlash(mainRel))
		info, statErr := os.Stat(full)
		if statErr != nil || info.IsDir() {
			return false, "Electron 项目 main 入口文件不存在: " + mainRel
		}
		if info.Size() == 0 {
			return false, "Electron 项目 main 入口文件为空: " + mainRel
		}
		return true, "Electron main 入口存在且非空（" + mainRel + "）"
	case "Tauri":
		if info, err := os.Stat(filepath.Join(workDir, "src-tauri")); err != nil || !info.IsDir() {
			return false, "Tauri 项目缺少 src-tauri 目录"
		}
		for _, rel := range []string{"src-tauri/tauri.conf.json", "src-tauri/tauri.conf.json5"} {
			p := filepath.Join(workDir, filepath.FromSlash(rel))
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				if info.Size() == 0 {
					return false, "Tauri 配置文件为空: " + rel
				}
				return true, "Tauri 配置存在且非空（" + rel + "）"
			}
		}
		return false, "Tauri 项目缺少 src-tauri/tauri.conf.json 配置"
	case "Wails":
		p := filepath.Join(workDir, "wails.json")
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			return false, "Wails 项目缺少 wails.json 配置"
		}
		if info.Size() == 0 {
			return false, "Wails 配置文件 wails.json 为空"
		}
		return true, "Wails 配置存在且非空（wails.json）"
	default:
		// 未识别出主流框架时，尝试用通用入口（package.json main、Go main.go、Rust src/main.rs、.csproj）证明项目结构。
		if raw, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
			var pkg struct {
				Main string `json:"main"`
			}
			if json.Unmarshal(raw, &pkg) == nil {
				mainRel := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(pkg.Main, "\\", "/")), "./")
				if mainRel != "" && !strings.Contains(mainRel, "..") {
					if ok, detail := nonEmptyFile(filepath.Join(workDir, filepath.FromSlash(mainRel))); ok {
						return true, "通用桌面入口存在且非空（" + mainRel + "）"
					} else {
						return false, "桌面入口文件无效: " + detail
					}
				}
			}
		}
		for _, rel := range []string{"main.go", "src/main.rs"} {
			if _, err := os.Stat(filepath.Join(workDir, filepath.FromSlash(rel))); err == nil {
				if ok, detail := nonEmptyFile(filepath.Join(workDir, filepath.FromSlash(rel))); ok {
					return true, "通用桌面入口存在且非空（" + rel + "）"
				} else {
					return false, "桌面入口文件无效: " + detail
				}
			}
		}
		if hasFileWithSuffix(workDir, ".csproj") {
			return true, "检测到 .NET 桌面项目文件（.csproj）"
		}
		return false, "未识别到可用的桌面应用入口结构（需提供 Electron main、Tauri src-tauri/tauri.conf.json、Wails wails.json 或可执行入口）"
	}
}

func nonEmptyFile(fullPath string) (bool, string) {
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		return false, filepath.Base(fullPath) + " 不存在"
	}
	if info.Size() == 0 {
		return false, filepath.Base(fullPath) + " 为空文件"
	}
	return true, filepath.Base(fullPath)
}

func detectDesktopFramework(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return "桌面端应用"
	}
	if info, err := os.Stat(filepath.Join(workDir, "src-tauri")); err == nil && info.IsDir() {
		return "Tauri"
	}
	if info, err := os.Stat(filepath.Join(workDir, "wails.json")); err == nil && !info.IsDir() {
		return "Wails"
	}
	if raw, err := os.ReadFile(filepath.Join(workDir, "package.json")); err == nil {
		if strings.Contains(strings.ToLower(string(raw)), "electron") {
			return "Electron"
		}
	}
	return "桌面端应用"
}

func discoverDesktopDeliverables(workDir string) []DesktopDeliverable {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	platformByExt := map[string]string{
		".exe":      "Windows",
		".msi":      "Windows",
		".dmg":      "macOS",
		".appimage": "Linux",
		".deb":      "Linux",
	}
	var out []DesktopDeliverable
	_ = filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(out) >= 8 {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		plat, ok := platformByExt[ext]
		if !ok {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(workDir, p)
		valid, issue := validateDesktopArtifact(p, ext, info.Size())
		out = append(out, DesktopDeliverable{
			Name:      d.Name(),
			RelPath:   filepath.ToSlash(rel),
			SizeBytes: info.Size(),
			Platform:  plat,
			Valid:     valid,
			Issue:     issue,
		})
		return nil
	})
	return out
}

// validateDesktopArtifact 校验安装包文件大小与可执行文件头，拦截空文件或伪造扩展名的产物。
func validateDesktopArtifact(fullPath, ext string, size int64) (bool, string) {
	if size <= 0 {
		return false, "文件大小为 0 字节"
	}
	var magic []byte
	switch ext {
	case ".exe":
		magic = []byte("MZ")
	case ".appimage":
		magic = []byte{0x7f, 'E', 'L', 'F'}
	case ".deb":
		magic = []byte("!<arch>")
	default:
		return true, ""
	}
	f, err := os.Open(fullPath)
	if err != nil {
		return false, "无法读取文件头: " + err.Error()
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(magic))
	n, readErr := f.Read(head)
	if readErr != nil || n < len(magic) {
		return false, "文件过短，缺少有效文件头"
	}
	for i := range magic {
		if head[i] != magic[i] {
			switch ext {
			case ".exe":
				return false, "缺少 PE 可执行文件头（MZ）"
			case ".appimage":
				return false, "缺少 ELF 文件头"
			case ".deb":
				return false, "缺少 Debian 包文件头（!<arch>）"
			default:
				return false, "文件头不合法"
			}
		}
	}
	return true, ""
}

// RunGeneralDeliverableCheck 检查通用软件项目的 README 有效内容、测试文件数量与构建产物完整性。
// 仅当 README 存在且去除空白后超过 20 个字符，同时存在至少一个测试文件或构建产物时才判定通过。
func RunGeneralDeliverableCheck(workDir string) GeneralVerifyResult {
	started := time.Now()
	summary := GeneralDeliverableSummary{}
	var readmePath string
	var readmeContentLen int
	if strings.TrimSpace(workDir) != "" {
		_ = filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				name := d.Name()
				if name == ".git" || name == "node_modules" || name == "vendor" {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(workDir, p)
			relSlash := filepath.ToSlash(rel)
			lower := strings.ToLower(d.Name())
			if isReadmeName(lower) && !strings.Contains(relSlash, "/") && readmePath == "" {
				readmePath = p
				summary.HasReadme = true
				summary.ReadmeFile = relSlash
				if raw, readErr := os.ReadFile(p); readErr == nil {
					trimmed := strings.TrimSpace(string(raw))
					readmeContentLen = utf8.RuneCountInString(trimmed)
					summary.ReadmeChars = readmeContentLen
				}
			}
			if strings.HasSuffix(lower, ".md") || isReadmeName(lower) {
				summary.DocCount++
				if len(summary.DocFiles) < 6 {
					summary.DocFiles = append(summary.DocFiles, relSlash)
				}
			}
			if isTestFileName(lower) {
				summary.TestFileCount++
			}
			if strings.HasPrefix(relSlash, "dist/") || strings.HasPrefix(relSlash, "bin/") ||
				strings.HasPrefix(relSlash, "build/") || strings.HasPrefix(relSlash, "out/") {
				summary.OutputCount++
				if len(summary.OutputFiles) < 8 {
					summary.OutputFiles = append(summary.OutputFiles, relSlash)
				}
			}
			return nil
		})
	}
	summary.ReadmeValid = summary.HasReadme && readmeContentLen > 20
	dur := time.Since(started).Milliseconds()

	hasTests := summary.TestFileCount > 0
	hasOutputs := summary.OutputCount > 0
	status := "passed"
	var msg string
	switch {
	case !summary.HasReadme && !hasTests && !hasOutputs:
		status = "skipped"
		msg = "未检测到 README 文档、自动化测试文件或构建产物，建议核对交付清单或导出源码确认。"
	case !summary.HasReadme:
		status = "failed"
		msg = fmt.Sprintf("缺少 README 使用说明文档（已发现 %d 个测试文件、%d 个产物文件），交付物说明不完整。", summary.TestFileCount, summary.OutputCount)
	case !summary.ReadmeValid:
		status = "failed"
		msg = fmt.Sprintf("README 文档内容为空或过短（仅 %d 个字符，需超过 20 个字符），不能作为有效使用说明。", summary.ReadmeChars)
	case !hasTests && !hasOutputs:
		status = "failed"
		msg = "README 文档有效，但未检测到自动化测试文件或构建产物，交付完整性不足。"
	default:
		msg = fmt.Sprintf("交付物结构完整：README 文档有效（%d 个字符），文档 %d 个、测试文件 %d 个、构建产物 %d 个。",
			summary.ReadmeChars, summary.DocCount, summary.TestFileCount, summary.OutputCount)
	}
	outputLines := []string{
		fmt.Sprintf("README: %s（%d 字符）", summary.ReadmeFile, summary.ReadmeChars),
		fmt.Sprintf("文档文件数: %d；测试文件数: %d；产物文件数: %d", summary.DocCount, summary.TestFileCount, summary.OutputCount),
	}
	if len(summary.DocFiles) > 0 {
		outputLines = append(outputLines, "文档: "+strings.Join(summary.DocFiles, ", "))
	}
	if len(summary.OutputFiles) > 0 {
		outputLines = append(outputLines, "产物: "+strings.Join(summary.OutputFiles, ", "))
	}
	return GeneralVerifyResult{
		Summary: summary,
		Check: GateCheck{
			ID:         "general_deliverable",
			Title:      "通用软件交付物与文档完整性体检",
			Category:   "quality",
			Status:     status,
			Summary:    msg,
			DurationMS: dur,
			Output:     strings.Join(outputLines, "\n"),
		},
	}
}

func isReadmeName(lower string) bool {
	switch lower {
	case "readme", "readme.md", "readme.markdown", "readme.txt", "readme.rst":
		return true
	default:
		return false
	}
}

func isTestFileName(lower string) bool {
	return strings.Contains(lower, "_test.") || strings.Contains(lower, ".test.") ||
		strings.Contains(lower, ".spec.") || strings.HasPrefix(lower, "test_")
}
