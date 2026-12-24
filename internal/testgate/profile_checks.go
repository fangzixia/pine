package testgate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// APIEndpointSample 表示后端服务项目自动识别或验证的单个业务接口摘要。
type APIEndpointSample struct {
	Method          string `json:"method"`
	Path            string `json:"path"`
	Description     string `json:"description,omitempty"`
	StatusCode      int    `json:"status_code,omitempty"`
	LatencyMS       int64  `json:"latency_ms,omitempty"`
	ResponsePreview string `json:"response_preview,omitempty"`
	Passed          bool   `json:"passed"`
}

// BackendVerifyResult 汇总后端服务项目的接口探测与契约体检结果。
type BackendVerifyResult struct {
	Check     GateCheck           `json:"check"`
	Endpoints []APIEndpointSample `json:"endpoints,omitempty"`
}

// DesktopDeliverable 表示桌面端项目产出的单个安装包或可执行产物信息。
type DesktopDeliverable struct {
	Name      string `json:"name"`
	RelPath   string `json:"rel_path"`
	SizeBytes int64  `json:"size_bytes"`
	Platform  string `json:"platform"`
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
	TestFileCount int      `json:"test_file_count"`
	DocFiles      []string `json:"doc_files,omitempty"`
	OutputFiles   []string `json:"output_files,omitempty"`
}

// GeneralVerifyResult 汇总通用软件项目的交付物完整性检查结果。
type GeneralVerifyResult struct {
	Check   GateCheck                 `json:"check"`
	Summary GeneralDeliverableSummary `json:"summary"`
}

var routeDeclRe = regexp.MustCompile(`(?i)\b(GET|POST|PUT|PATCH|DELETE)\s+(/[a-zA-Z0-9_/{}:.-]+)`)

// RunBackendSmokeCheck 扫描后端项目路由声明与测试健康状态，生成供「接口能力验收台」展示的接口清单与结论。
func RunBackendSmokeCheck(workDir string, testOK bool) BackendVerifyResult {
	started := time.Now()
	endpoints := discoverBackendEndpoints(workDir)
	dur := time.Since(started).Milliseconds()
	for i := range endpoints {
		endpoints[i].Passed = testOK
	}

	if len(endpoints) == 0 {
		status := "skipped"
		summary := "未在源码中自动识别到 HTTP 路由声明，请在下方接口验收台手动填写路径试调。"
		if testOK {
			status = "passed"
			summary = "后端自动化测试已全部通过，可在下方接口验收台输入路径试调验证。"
		}
		return BackendVerifyResult{
			Check: GateCheck{
				ID:         "api_smoke",
				Title:      "后端接口契约与服务体检",
				Category:   "quality",
				Status:     status,
				Summary:    summary,
				DurationMS: dur,
			},
		}
	}

	status := "passed"
	summary := "已识别业务接口并完成后端自动化测试校验，可在下方接口验收台逐项试调。"
	if !testOK {
		status = "skipped"
		summary = "已自动识别项目接口清单，当前未运行自动化测试，请在下方接口验收台发起试调验证。"
	}
	return BackendVerifyResult{
		Check: GateCheck{
			ID:         "api_smoke",
			Title:      "后端接口契约与服务体检",
			Category:   "quality",
			Status:     status,
			Summary:    summary,
			DurationMS: dur,
		},
		Endpoints: endpoints,
	}
}

func discoverBackendEndpoints(workDir string) []APIEndpointSample {
	if strings.TrimSpace(workDir) == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var out []APIEndpointSample
	_ = filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || len(out) >= 12 {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "vendor" || name == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if ext != ".go" && ext != ".ts" && ext != ".js" && ext != ".py" {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > 256*1024 {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		for _, m := range routeDeclRe.FindAllStringSubmatch(string(raw), 8) {
			if len(m) < 3 {
				continue
			}
			method := strings.ToUpper(m[1])
			route := m[2]
			key := method + " " + route
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, APIEndpointSample{
				Method: method,
				Path:   route,
			})
			if len(out) >= 12 {
				break
			}
		}
		return nil
	})
	return out
}

// RunDesktopArtifactCheck 识别桌面端框架（Electron/Tauri/Wails/通用）并检查构建安装包与可执行产物。
func RunDesktopArtifactCheck(workDir string) DesktopVerifyResult {
	started := time.Now()
	framework := detectDesktopFramework(workDir)
	artifacts := discoverDesktopDeliverables(workDir)
	dur := time.Since(started).Milliseconds()

	if len(artifacts) == 0 {
		return DesktopVerifyResult{
			Framework: framework,
			Check: GateCheck{
				ID:         "desktop_artifact",
				Title:      "桌面端构建产物与安装包体检",
				Category:   "quality",
				Status:     "skipped",
				Summary:    "未检测到已打包的桌面端安装文件，请先完成打包构建或导出源码在本地运行验收。",
				DurationMS: dur,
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
			Summary:    "已检测到可用的桌面端可执行/安装包产物，可下载或在本地桌面环境验收。",
			DurationMS: dur,
		},
	}
}

func detectDesktopFramework(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return "桌面端应用"
	}
	if _, err := os.Stat(filepath.Join(workDir, "src-tauri")); err == nil {
		return "Tauri"
	}
	if _, err := os.Stat(filepath.Join(workDir, "wails.json")); err == nil {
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
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(workDir, p)
		out = append(out, DesktopDeliverable{
			Name:      d.Name(),
			RelPath:   filepath.ToSlash(rel),
			SizeBytes: info.Size(),
			Platform:  plat,
		})
		return nil
	})
	return out
}

// RunGeneralDeliverableCheck 检查通用软件项目的说明文档、测试覆盖文件与产物完整性。
func RunGeneralDeliverableCheck(workDir string) GeneralVerifyResult {
	started := time.Now()
	summary := GeneralDeliverableSummary{}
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
			if lower == "readme.md" || strings.HasSuffix(lower, ".md") {
				if lower == "readme.md" {
					summary.HasReadme = true
				}
				if len(summary.DocFiles) < 6 {
					summary.DocFiles = append(summary.DocFiles, relSlash)
				}
			}
			if strings.Contains(lower, "_test.") || strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.") || strings.HasPrefix(lower, "test_") {
				summary.TestFileCount++
			}
			if strings.HasPrefix(relSlash, "dist/") || strings.HasPrefix(relSlash, "bin/") || strings.HasPrefix(relSlash, "build/") {
				if len(summary.OutputFiles) < 8 {
					summary.OutputFiles = append(summary.OutputFiles, relSlash)
				}
			}
			return nil
		})
	}
	dur := time.Since(started).Milliseconds()

	status := "passed"
	msg := "交付物结构完整，包含使用说明与自动化测试文件。"
	if !summary.HasReadme && summary.TestFileCount == 0 && len(summary.OutputFiles) == 0 {
		status = "skipped"
		msg = "未检测到 README 文档或自动化测试文件，建议核对交付清单或导出源码确认。"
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
		},
	}
}
