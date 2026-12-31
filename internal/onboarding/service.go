// Package onboarding 提供双轨项目冷启动能力：零配置平台托管项目初始化与外部 Git 仓库 AI 自动探测。
package onboarding

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/storage"
)

// DetectResult 表示对外部 Git 仓库自动扫描与 AI 分析后得到的技术栈与运行配置。
type DetectResult struct {
	TechStack       []string `json:"tech_stack"`
	InstallCmd      string   `json:"install_cmd"`
	BuildCmd        string   `json:"build_cmd"`
	TestCmd         string   `json:"test_cmd"`
	StartCmd        string   `json:"start_cmd"`
	AppPort         int      `json:"app_port"`
	HealthPath      string   `json:"health_path"`
	DetectedSummary string   `json:"detected_summary"`
	KeyFeatures     []string `json:"key_features"`
	TopFiles        []string `json:"top_files"`
}

// InitManagedRepository 为选择平台托管源码的项目在本地创建独立 Git 仓库与极简起步文件，返回本地仓库路径。
// 目录解析与路径段校验统一复用 storage 包（组织、slug 白名单与越界防护），避免与存储层校验规则出现双轨。
func InitManagedRepository(ctx context.Context, orgID, baseDir, slug, name, description, projectType string) (string, error) {
	rawType := strings.TrimSpace(projectType)
	projectType = domain.NormalizeProjectType(rawType)
	if projectType == "" {
		return "", fmt.Errorf("项目类型必须明确为 web / backend / desktop / cli，收到无效值: %q", rawType)
	}
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		// 默认落盘到持久化数据根目录（PINE_DATA_DIR），不再使用操作系统临时目录。
		baseDir = storage.RepositoriesDir()
	}
	repoDir, err := storage.RepositoryDirIn(baseDir, orgID, slug)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		return "", fmt.Errorf("创建托管仓库目录失败: %w", err)
	}

	readme := fmt.Sprintf("# %s\n\n%s\n\n- 源码存储：平台托管仓库\n- 项目形态：%s\n", name, description, projectType)
	writeFile := func(rel, content string) error {
		if err := os.WriteFile(filepath.Join(repoDir, filepath.FromSlash(rel)), []byte(content), 0o644); err != nil {
			return fmt.Errorf("写入起步工程文件 %s 失败: %w", rel, err)
		}
		return nil
	}
	switch projectType {
	case "cli":
		if err := writeFile("go.mod", "module app\n\ngo 1.27\n"); err != nil {
			return "", err
		}
		if err := writeFile("main.go", buildStarterCLIMain(name, description)); err != nil {
			return "", err
		}
		if err := writeFile("main_test.go", buildStarterCLITest()); err != nil {
			return "", err
		}
	case "backend":
		if err := writeFile("go.mod", "module app\n\ngo 1.27\n"); err != nil {
			return "", err
		}
		if err := writeFile("main.go", buildStarterBackendMain(name, description)); err != nil {
			return "", err
		}
		if err := writeFile("main_test.go", buildStarterBackendTest()); err != nil {
			return "", err
		}
	case "desktop":
		if err := writeFile("package.json", buildStarterDesktopPackage(name)); err != nil {
			return "", err
		}
		if err := writeFile("main.js", buildStarterDesktopMain()); err != nil {
			return "", err
		}
		if err := writeFile("index.html", buildStarterHTML(name, description)); err != nil {
			return "", err
		}
	case "web":
		if err := writeFile("index.html", buildStarterHTML(name, description)); err != nil {
			return "", err
		}
	}
	if err := writeFile("README.md", readme); err != nil {
		return "", err
	}

	// 初始化 Git 仓库并完成首次提交，以便后续复用统一 Git 分支与验收流。
	runGit := func(args ...string) error {
		fullArgs := append([]string{"-c", "safe.directory=*"}, args...)
		cmd := exec.CommandContext(ctx, "git", fullArgs...)
		cmd.Dir = repoDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s 失败: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); err != nil {
		if err := runGit("init", "-b", "main"); err != nil {
			return "", err
		}
		if err := runGit("add", "-A"); err != nil {
			return "", err
		}
		if err := runGit("-c", "user.name=Pine Bot", "-c", "user.email=bot@pine.local", "commit", "-m", "chore: init managed project"); err != nil {
			return "", err
		}
	}
	// 允许验收通过时从临时合并工作区直接推送合并后的默认分支（如 main），并原子同步更新托管仓库工作树，
	// 避免 Git 拒绝向当前检出分支 push 且保证源码导出始终为已验收的最新主分支内容。
	if err := runGit("config", "receive.denyCurrentBranch", "updateInstead"); err != nil {
		return "", err
	}
	return repoDir, nil
}

// DetectExternalRepository 浅克隆外部 Git 仓库并自动分析技术栈、构建/测试/启动命令及业务功能摘要。
func DetectExternalRepository(ctx context.Context, gitClient *gitops.Client, gw *llm.Gateway, llmReq llm.ChatRequest, repoURL, branch, token string) (*DetectResult, error) {
	if gitClient == nil {
		gitClient = gitops.NewClient()
	}
	tmpDir, err := os.MkdirTemp("", "pine-detect-*")
	if err != nil {
		return nil, fmt.Errorf("创建临时探测目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := gitClient.Clone(ctx, repoURL, branch, tmpDir, token); err != nil {
		return nil, fmt.Errorf("克隆外部仓库失败: %w", err)
	}

	res := &DetectResult{
		AppPort:    8080,
		HealthPath: "/",
	}

	entries, _ := os.ReadDir(tmpDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		res.TopFiles = append(res.TopFiles, e.Name())
	}

	// 1. 基于常见清单文件执行确定性静态探测。
	var contextSnippets []string
	if raw, err := os.ReadFile(filepath.Join(tmpDir, "package.json")); err == nil {
		contextSnippets = append(contextSnippets, "package.json:\n"+truncateText(string(raw), 1800))
		var pkg struct {
			Scripts         map[string]string `json:"scripts"`
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal(raw, &pkg) == nil {
			res.TechStack = appendUnique(res.TechStack, "Node.js")
			res.InstallCmd = "npm install"
			if _, ok := pkg.Dependencies["react"]; ok {
				res.TechStack = appendUnique(res.TechStack, "React")
			}
			if _, ok := pkg.Dependencies["vue"]; ok {
				res.TechStack = appendUnique(res.TechStack, "Vue")
			}
			if _, ok := pkg.Dependencies["next"]; ok {
				res.TechStack = appendUnique(res.TechStack, "Next.js")
				res.AppPort = 3000
			}
			if _, ok := pkg.Dependencies["lit"]; ok {
				res.TechStack = appendUnique(res.TechStack, "Lit")
			}
			if _, ok := pkg.DevDependencies["typescript"]; ok {
				res.TechStack = appendUnique(res.TechStack, "TypeScript")
			}
			if _, ok := pkg.DevDependencies["vite"]; ok {
				res.TechStack = appendUnique(res.TechStack, "Vite")
				res.AppPort = 5173
			}
			if _, ok := pkg.Scripts["build"]; ok {
				res.BuildCmd = "npm run build"
			}
			if _, ok := pkg.Scripts["test"]; ok {
				res.TestCmd = "npm test"
			}
			if _, ok := pkg.Scripts["start"]; ok {
				res.StartCmd = "npm run start"
			} else if _, ok := pkg.Scripts["dev"]; ok {
				res.StartCmd = "npm run dev"
			}
		}
	}

	if raw, err := os.ReadFile(filepath.Join(tmpDir, "go.mod")); err == nil {
		contextSnippets = append(contextSnippets, "go.mod:\n"+truncateText(string(raw), 1000))
		res.TechStack = appendUnique(res.TechStack, "Go")
		if res.BuildCmd == "" {
			res.BuildCmd = "go build ./..."
		}
		if res.TestCmd == "" {
			res.TestCmd = "go test ./..."
		}
		if res.StartCmd == "" {
			res.StartCmd = "go run ./..."
		}
		res.HealthPath = "/api/health"
	}

	if raw, err := os.ReadFile(filepath.Join(tmpDir, "pyproject.toml")); err == nil {
		contextSnippets = append(contextSnippets, "pyproject.toml:\n"+truncateText(string(raw), 1000))
		res.TechStack = appendUnique(res.TechStack, "Python")
		if res.TestCmd == "" {
			res.TestCmd = "pytest"
		}
	} else if _, err := os.Stat(filepath.Join(tmpDir, "requirements.txt")); err == nil {
		res.TechStack = appendUnique(res.TechStack, "Python")
		if res.InstallCmd == "" {
			res.InstallCmd = "pip install -r requirements.txt"
		}
	}

	if _, err := os.Stat(filepath.Join(tmpDir, "Dockerfile")); err == nil {
		res.TechStack = appendUnique(res.TechStack, "Docker")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "index.html")); err == nil && len(res.TechStack) == 0 {
		res.TechStack = appendUnique(res.TechStack, "HTML5", "Static Web")
	}
	if raw, err := os.ReadFile(filepath.Join(tmpDir, "README.md")); err == nil {
		contextSnippets = append(contextSnippets, "README.md:\n"+truncateText(string(raw), 1500))
	}

	// 2. 若组织已配置真实 LLM，则补充面向业务人员的架构与核心功能解读。
	if gw != nil && llmReq.ProviderType != "" && llmReq.ProviderType != "mock" {
		prompt := fmt.Sprintf(
			"请阅读以下外部 Git 仓库的顶层文件与配置，用简明中文总结：\n1) 该项目是做什么的（2句话以内）\n2) 列出 3-5 个核心业务功能点（每行以 - 开头）\n\n顶层目录：%s\n\n%s",
			strings.Join(res.TopFiles, ", "),
			strings.Join(contextSnippets, "\n\n---\n\n"),
		)
		reqCopy := llmReq
		reqCopy.Messages = []llm.Message{
			{Role: "system", Content: "你是资深产品技术架构师，请用业务人员也能看懂的中文总结仓库功能。"},
			{Role: "user", Content: prompt},
		}
		if chatRes, cerr := gw.Chat(ctx, reqCopy); cerr == nil && strings.TrimSpace(chatRes.Content) != "" {
			res.DetectedSummary = strings.TrimSpace(chatRes.Content)
			for line := range strings.SplitSeq(res.DetectedSummary, "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") {
					res.KeyFeatures = append(res.KeyFeatures, strings.TrimSpace(trimmed[2:]))
				}
			}
		}
	}

	if res.DetectedSummary == "" {
		stack := "Web 应用"
		if len(res.TechStack) > 0 {
			stack = strings.Join(res.TechStack, " / ")
		}
		res.DetectedSummary = fmt.Sprintf("已自动识别仓库技术栈为 %s，包含顶层文件：%s。", stack, strings.Join(res.TopFiles[:min(len(res.TopFiles), 8)], "、"))
	}
	return res, nil
}

func appendUnique(dst []string, items ...string) []string {
	for _, it := range items {
		if !slices.Contains(dst, it) {
			dst = append(dst, it)
		}
	}
	return dst
}

func truncateText(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "\n... (已截断)"
}

// buildStarterCLIMain 生成可立即构建运行的命令行工具起步代码（含 --help 与友好中文错误提示）。
func buildStarterCLIMain(name, description string) string {
	if strings.TrimSpace(description) == "" {
		description = "由平台创建的命令行工具，可通过自然语言需求持续迭代。"
	}
	return fmt.Sprintf(`package main

import (
	"fmt"
	"os"
)

const appName = %q

func main() {
	args := os.Args[1:]
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Printf("%%s\n\n用法：\n  %%s [参数]\n\n功能：%%s\n", appName, appName, %q)
		return
	}
	if len(args) > 0 && args[0] == "--version" {
		fmt.Println(appName + " 0.1.0")
		return
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "缺少参数：请使用 --help 查看用法")
		os.Exit(2)
	}
	fmt.Printf("%%s 已处理：%%s\n", appName, args[0])
}
`, name, description)
}

func buildStarterCLITest() string {
	return `package main

import "testing"

func TestHelpFlagConstant(t *testing.T) {
	if appName == "" {
		t.Fatal("appName should not be empty")
	}
}
`
}

// buildStarterBackendMain 生成带健康检查与基础接口的可运行 HTTP 服务。
func buildStarterBackendMain(name, description string) string {
	if strings.TrimSpace(description) == "" {
		description = "由平台创建的后端服务，可通过自然语言需求持续迭代。"
	}
	return fmt.Sprintf(`package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
)

const appName = %q
const appDescription = %q

func newMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "app": appName})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"app": appName, "description": appDescription})
	})
	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	addr := ":" + port
	fmt.Printf("%%s 已启动：http://127.0.0.1%%s\n", appName, addr)
	if err := http.ListenAndServe(addr, newMux()); err != nil {
		log.Fatal(err)
	}
}
`, name, description)
}

func buildStarterBackendTest() string {
	return `package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthEndpoint(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	newMux().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
}
`
}

func buildStarterDesktopPackage(name string) string {
	return fmt.Sprintf(`{
  "name": "pine-desktop-app",
  "version": "0.1.0",
  "description": %q,
  "main": "main.js",
  "scripts": {
    "start": "electron ."
  },
  "devDependencies": {
    "electron": "^33.0.0"
  }
}
`, name)
}

func buildStarterDesktopMain() string {
	return `const { app, BrowserWindow } = require('electron');
const path = require('path');

function createWindow() {
  const win = new BrowserWindow({ width: 1080, height: 720, title: '桌面应用' });
  win.loadFile(path.join(__dirname, 'index.html'));
}

app.whenReady().then(() => {
  createWindow();
  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) createWindow();
  });
});

app.on('window-all-closed', () => {
  if (process.platform !== 'darwin') app.quit();
});
`
}

func buildStarterHTML(name, description string) string {
	if strings.TrimSpace(description) == "" {
		description = "由平台托管源码仓库初始化，可随时通过需求持续迭代。"
	}
	safeName := html.EscapeString(name)
	safeDesc := html.EscapeString(description)

	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
  <meta charset="UTF-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>%s</title>
  <style>
    body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif; background: #f8fafc; color: #0f172a; }
    .wrap { max-width: 880px; margin: 72px auto; padding: 32px; background: #fff; border-radius: 16px; border: 1px solid #e2e8f0; box-shadow: 0 10px 30px rgba(15, 23, 42, 0.05); }
    .badge { display: inline-block; padding: 4px 10px; border-radius: 999px; background: #eef2ff; color: #4f46e5; font-size: 12px; font-weight: 600; }
    h1 { margin: 16px 0 10px; font-size: 28px; }
    p { color: #475569; line-height: 1.7; }
  </style>
</head>
<body>
  <main class="wrap">
    <span class="badge">平台托管应用</span>
    <h1>%s</h1>
    <p>%s</p>
  </main>
</body>
</html>
`, safeName, safeName, safeDesc)
}
