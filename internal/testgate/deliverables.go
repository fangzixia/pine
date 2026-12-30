package testgate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/sandbox"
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

// BuildDeliverable 表示 CLI 项目可供用户直接下载的单个构建产物。
type BuildDeliverable struct {
	Name      string `json:"name"`
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
}

// RunDesktopArtifactCheck 识别桌面端框架（Electron/Tauri/Wails/通用），校验项目入口结构完整性，
// 并检查构建安装包与可执行产物的大小及文件头（PE "MZ"、ELF 等）；同时兼容本地与 Docker 容器工作区。
// 通过仅代表产物静态结构核验通过，实际安装与启动仍需在目标桌面系统上验证。
func RunDesktopArtifactCheck(ctx context.Context, sbx sandbox.Provider, sbxID, workDir string) DesktopVerifyResult {
	started := time.Now()
	wfs := newWorkspaceFS(ctx, workDir, sbx, sbxID)
	framework := detectDesktopFramework(wfs)
	structureOK, structureDetail := verifyDesktopStructure(wfs, framework)
	artifacts := discoverDesktopDeliverables(wfs)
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
func verifyDesktopStructure(wfs *workspaceFS, framework string) (bool, string) {
	if wfs == nil || !wfs.available() {
		return false, "未提供项目工作目录，无法核验桌面端入口结构"
	}
	switch framework {
	case "Electron":
		raw, err := wfs.readFile("package.json")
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
		size, ok := wfs.fileSize(mainRel)
		if !ok {
			return false, "Electron 项目 main 入口文件不存在: " + mainRel
		}
		if size == 0 {
			return false, "Electron 项目 main 入口文件为空: " + mainRel
		}
		return true, "Electron main 入口存在且非空（" + mainRel + "）"
	case "Tauri":
		if !wfs.dirExists("src-tauri") {
			return false, "Tauri 项目缺少 src-tauri 目录"
		}
		for _, rel := range []string{"src-tauri/tauri.conf.json", "src-tauri/tauri.conf.json5"} {
			if size, ok := wfs.fileSize(rel); ok {
				if size == 0 {
					return false, "Tauri 配置文件为空: " + rel
				}
				return true, "Tauri 配置存在且非空（" + rel + "）"
			}
		}
		return false, "Tauri 项目缺少 src-tauri/tauri.conf.json 配置"
	case "Wails":
		size, ok := wfs.fileSize("wails.json")
		if !ok {
			return false, "Wails 项目缺少 wails.json 配置"
		}
		if size == 0 {
			return false, "Wails 配置文件 wails.json 为空"
		}
		return true, "Wails 配置存在且非空（wails.json）"
	default:
		// 未识别出主流框架时，尝试用通用入口（package.json main、Go main.go、Rust src/main.rs、.csproj）证明项目结构。
		if raw, err := wfs.readFile("package.json"); err == nil {
			var pkg struct {
				Main string `json:"main"`
			}
			if json.Unmarshal(raw, &pkg) == nil {
				mainRel := strings.TrimPrefix(strings.TrimSpace(strings.ReplaceAll(pkg.Main, "\\", "/")), "./")
				if mainRel != "" && !strings.Contains(mainRel, "..") {
					if ok, detail := nonEmptyWorkspaceFile(wfs, mainRel); ok {
						return true, "通用桌面入口存在且非空（" + mainRel + "）"
					} else {
						return false, "桌面入口文件无效: " + detail
					}
				}
			}
		}
		for _, rel := range []string{"main.go", "src/main.rs"} {
			if size, ok := wfs.fileSize(rel); ok {
				if size > 0 {
					return true, "通用桌面入口存在且非空（" + rel + "）"
				}
				return false, "桌面入口文件无效: " + path.Base(rel) + " 为空文件"
			}
		}
		if wfs.hasFileWithSuffix(".csproj") {
			return true, "检测到 .NET 桌面项目文件（.csproj）"
		}
		return false, "未识别到可用的桌面应用入口结构（需提供 Electron main、Tauri src-tauri/tauri.conf.json、Wails wails.json 或可执行入口）"
	}
}

func nonEmptyWorkspaceFile(wfs *workspaceFS, rel string) (bool, string) {
	size, ok := wfs.fileSize(rel)
	if !ok {
		return false, path.Base(rel) + " 不存在"
	}
	if size == 0 {
		return false, path.Base(rel) + " 为空文件"
	}
	return true, path.Base(rel)
}

func detectDesktopFramework(wfs *workspaceFS) string {
	if wfs == nil || !wfs.available() {
		return "桌面端应用"
	}
	if wfs.dirExists("src-tauri") {
		return "Tauri"
	}
	if _, ok := wfs.fileSize("wails.json"); ok {
		return "Wails"
	}
	if raw, err := wfs.readFile("package.json"); err == nil {
		if strings.Contains(strings.ToLower(string(raw)), "electron") {
			return "Electron"
		}
	}
	return "桌面端应用"
}

func discoverDesktopDeliverables(wfs *workspaceFS) []DesktopDeliverable {
	if wfs == nil || !wfs.available() {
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
	if wfs.hostReadable {
		_ = filepath.WalkDir(wfs.workDir, func(p string, d os.DirEntry, err error) error {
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
			if !ok || !d.Type().IsRegular() {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil
			}
			rel, _ := filepath.Rel(wfs.workDir, p)
			relSlash := filepath.ToSlash(rel)
			valid, issue := validateDesktopArtifact(wfs, relSlash, ext, info.Size())
			out = append(out, DesktopDeliverable{
				Name:      d.Name(),
				RelPath:   relSlash,
				SizeBytes: info.Size(),
				Platform:  plat,
				Valid:     valid,
				Issue:     issue,
			})
			return nil
		})
		return out
	}

	for _, e := range wfs.listContainerEntries() {
		if len(out) >= 8 || e.IsDir {
			continue
		}
		relSlash := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
		name := path.Base(relSlash)
		ext := strings.ToLower(path.Ext(name))
		plat, ok := platformByExt[ext]
		if !ok {
			continue
		}
		size := e.Size
		if size <= 0 {
			size = wfs.statContainerFileSize(relSlash)
		}
		valid, issue := validateDesktopArtifact(wfs, relSlash, ext, size)
		out = append(out, DesktopDeliverable{
			Name:      name,
			RelPath:   relSlash,
			SizeBytes: size,
			Platform:  plat,
			Valid:     valid,
			Issue:     issue,
		})
	}
	return out
}

// validateDesktopArtifact 校验安装包文件大小与可执行文件头，拦截空文件或伪造扩展名的产物。
func validateDesktopArtifact(wfs *workspaceFS, relPath, ext string, size int64) (bool, string) {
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
	head, readErr := wfs.readHead(relPath, len(magic))
	if readErr != nil {
		return false, "无法读取文件头: " + readErr.Error()
	}
	if len(head) < len(magic) {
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

// DiscoverCLIDeliverables 扫描 CLI 项目常见构建输出目录（bin / dist / build / out / release），
// 收集可直接分发的构建产物（可执行文件、压缩包、安装包等），最多返回 8 个，兼容本地与 Docker 容器工作区。
func DiscoverCLIDeliverables(ctx context.Context, sbx sandbox.Provider, sbxID, workDir string) []BuildDeliverable {
	wfs := newWorkspaceFS(ctx, workDir, sbx, sbxID)
	if !wfs.available() {
		return nil
	}
	outputDirs := []string{"bin", "dist", "build", "out", "release"}
	var out []BuildDeliverable
	if wfs.hostReadable {
		for _, dir := range outputDirs {
			root := filepath.Join(workDir, dir)
			if info, err := os.Stat(root); err != nil || !info.IsDir() {
				continue
			}
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || len(out) >= 8 {
					return nil
				}
				if d.IsDir() {
					if name := d.Name(); name == "node_modules" || strings.HasPrefix(name, ".") {
						return filepath.SkipDir
					}
					return nil
				}
				if !d.Type().IsRegular() {
					return nil
				}
				info, infoErr := d.Info()
				if infoErr != nil || info.Size() <= 0 {
					return nil
				}
				rel, relErr := filepath.Rel(workDir, p)
				if relErr != nil {
					return nil
				}
				out = append(out, BuildDeliverable{
					Name:      d.Name(),
					RelPath:   filepath.ToSlash(rel),
					SizeBytes: info.Size(),
				})
				return nil
			})
			if len(out) >= 8 {
				break
			}
		}
		return out
	}

	isOutputPath := func(rel string) bool {
		parts := strings.Split(rel, "/")
		if len(parts) < 2 {
			return false
		}
		for _, d := range outputDirs {
			if parts[0] == d || (len(parts) >= 3 && parts[1] == d) {
				return true
			}
		}
		return false
	}
	for _, e := range wfs.listContainerEntries() {
		if len(out) >= 8 || e.IsDir {
			continue
		}
		relSlash := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
		if !isOutputPath(relSlash) {
			continue
		}
		size := e.Size
		if size <= 0 {
			size = wfs.statContainerFileSize(relSlash)
		}
		if size <= 0 {
			continue
		}
		out = append(out, BuildDeliverable{
			Name:      path.Base(relSlash),
			RelPath:   relSlash,
			SizeBytes: size,
		})
	}
	return out
}
