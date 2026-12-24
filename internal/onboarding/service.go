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

	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/storage"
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

// BuiltinTemplates 返回从 0 创建全托管项目时可选的内置业务模板，按项目形态分组，不同形态提供不同的真实起步工程。
func BuiltinTemplates() []domain.ProjectTemplate {
	web := []domain.ProjectTemplate{
		{
			ID:          "crm",
			Name:        "客户跟进与业务看板",
			ProjectType: "web",
			Description: "内置仪表盘、筛选表格与详情抽屉骨架，适合 CRM、工单、销售线索与运营后台。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "portal",
			Name:        "内部协作与审批门户",
			ProjectType: "web",
			Description: "适合表单申报、流程审批、数据汇总与部门协作工具，内置响应式侧边栏布局。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "landing",
			Name:        "品牌官网与活动落地页",
			ProjectType: "web",
			Description: "包含 Hero 区、特性卡片、定价表与留资表单结构，适合产品发布与营销活动页。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "blank",
			Name:        "空白 Web 应用",
			ProjectType: "web",
			Description: "极简起点页，适合用自然语言从 0 快速生成交互原型与工具页。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
	}
	return append(web, []domain.ProjectTemplate{
		{
			ID:          "cli-tool",
			Name:        "命令行工具起步工程",
			ProjectType: "cli",
			Description: "Go 单文件命令行工具，内置 --help、清晰中文报错与单元测试，可立即构建运行。",
			TechStack:   []string{"Go"},
			AppPort:     0,
			HealthPath:  "",
		},
		{
			ID:          "backend-api",
			Name:        "后端接口服务起步工程",
			ProjectType: "backend",
			Description: "Go 标准库 HTTP 服务，内置健康检查接口与可运行测试，启动即可联调试跑。",
			TechStack:   []string{"Go"},
			AppPort:     8080,
			HealthPath:  "/api/health",
		},
		{
			ID:          "desktop-app",
			Name:        "桌面应用起步工程",
			ProjectType: "desktop",
			Description: "Electron 桌面应用骨架，包含主进程窗口入口、页面与打包说明。",
			TechStack:   []string{"Electron", "JavaScript"},
			AppPort:     0,
			HealthPath:  "",
		},
		{
			ID:          "general-tool",
			Name:        "通用脚本工具起步工程",
			ProjectType: "general",
			Description: "Python 脚本工具，内置命令行入口、异常提示与标准库单元测试。",
			TechStack:   []string{"Python"},
			AppPort:     0,
			HealthPath:  "",
		},
	}...)
}

// InitManagedRepository 为零配置全托管项目在本地创建独立 Git 仓库与起步模板文件，返回本地仓库路径。
// 目录解析与路径段校验统一复用 storage 包（组织、slug 白名单与越界防护），避免与存储层校验规则出现双轨。
func InitManagedRepository(ctx context.Context, orgID, baseDir, slug, name, description, projectType, templateID string) (string, error) {
	baseDir = strings.TrimSpace(baseDir)
	if baseDir == "" {
		// 默认落盘到持久化数据根目录（MATRIX_DATA_DIR），不再使用操作系统临时目录。
		baseDir = storage.RepositoriesDir()
	}
	repoDir, err := storage.RepositoryDirIn(baseDir, orgID, slug)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		return "", fmt.Errorf("创建托管仓库目录失败: %w", err)
	}

	projectType = domain.NormalizeProjectType(projectType)
	readme := fmt.Sprintf("# %s\n\n%s\n\n- 模板：`%s`\n- 模式：平台零配置全托管\n- 项目形态：%s\n", name, description, templateID, projectType)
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
		if err := writeFile("index.html", buildStarterHTML(name, description, templateID)); err != nil {
			return "", err
		}
	case "general":
		if err := writeFile("main.py", buildStarterGeneralPython(name, description)); err != nil {
			return "", err
		}
		if err := writeFile("test_main.py", buildStarterGeneralTest()); err != nil {
			return "", err
		}
	default:
		if err := writeFile("index.html", buildStarterHTML(name, description, templateID)); err != nil {
			return "", err
		}
	}
	if err := writeFile("README.md", readme); err != nil {
		return "", err
	}

	// 初始化 Git 仓库并完成首次提交，以便后续复用统一 Git 分支与验收流。
	runGit := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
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
		if err := runGit("-c", "user.name=Platform Bot", "-c", "user.email=bot@platform.local", "commit", "-m", "chore: init managed project template"); err != nil {
			return "", err
		}
	}
	return repoDir, nil
}

// DetectExternalRepository 浅克隆外部 Git 仓库并自动分析技术栈、构建/测试/启动命令及业务功能摘要。
func DetectExternalRepository(ctx context.Context, gitClient *gitops.Client, gw *llm.Gateway, llmReq llm.ChatRequest, repoURL, branch, token string) (*DetectResult, error) {
	if gitClient == nil {
		gitClient = gitops.NewClient()
	}
	tmpDir, err := os.MkdirTemp("", "matrix-detect-*")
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
  "name": "matrix-desktop-app",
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

func buildStarterGeneralPython(name, description string) string {
	if strings.TrimSpace(description) == "" {
		description = "由平台创建的通用工具，可通过自然语言需求持续迭代。"
	}
	return fmt.Sprintf(`"""%s - %s"""
import sys


def main(argv: list[str]) -> int:
    if not argv or argv[0] in ("-h", "--help"):
        print("%s\n用法：python main.py <输入>")
        return 0
    print(f"已处理：{argv[0]}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
`, name, description, name)
}

func buildStarterGeneralTest() string {
	return `import main


def test_help_exits_zero():
    assert main.main(["--help"]) == 0
`
}

func buildStarterHTML(name, description, templateID string) string {
	if strings.TrimSpace(description) == "" {
		description = "由平台零配置全托管创建，可随时通过自然语言需求持续迭代。"
	}
	safeName := html.EscapeString(name)
	safeDesc := html.EscapeString(description)
	baseStyle := `body{margin:0;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:#f8fafc;color:#0f172a}*{box-sizing:border-box}`
	badge := "全托管应用"
	if templateID != "" {
		badge = "模板：" + templateID
	}
	safeBadge := html.EscapeString(badge)

	switch templateID {
	case "crm":
		// CRM / 业务看板骨架：侧边导航 + 指标卡 + 可筛选表格 + 详情抽屉占位。
		return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s · 客户跟进与业务看板</title>
<style>%s
body{display:flex;min-height:100vh}aside{width:216px;background:#0f172a;color:#cbd5e1;padding:24px 16px;flex-shrink:0}aside h2{font-size:15px;color:#fff;margin:0 0 24px}aside a{display:block;padding:8px 10px;border-radius:8px;color:#cbd5e1;text-decoration:none;font-size:13px;margin-bottom:4px}aside a.active{background:#4f46e5;color:#fff}main{flex:1;padding:28px 32px;min-width:0}.top{display:flex;justify-content:space-between;align-items:center;margin-bottom:20px}.tag{display:inline-block;padding:4px 10px;border-radius:999px;background:#eef2ff;color:#4f46e5;font-size:12px;font-weight:600}.cards{display:grid;grid-template-columns:repeat(3,1fr);gap:16px;margin-bottom:20px}.card{background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:18px}.card small{color:#64748b;font-size:12px}.card strong{display:block;font-size:26px;margin-top:6px}.panel{background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:18px}.bar{display:flex;gap:10px;margin-bottom:14px}.bar input,.bar select{height:36px;border:1px solid #e2e8f0;border-radius:8px;padding:0 10px;font-size:13px}table{width:100%%;border-collapse:collapse;font-size:13px}th,td{padding:10px 8px;text-align:left;border-bottom:1px solid #f1f5f9}th{color:#64748b;font-weight:600}tbody tr{cursor:pointer}tbody tr:hover{background:#f8fafc}.drawer{position:fixed;right:0;top:0;width:360px;max-width:92vw;height:100vh;background:#fff;border-left:1px solid #e2e8f0;box-shadow:-12px 0 30px rgba(15,23,42,.08);padding:24px;transform:translateX(110%%) ;transition:transform .2s ease}.drawer.open{transform:none}.drawer h3{margin:0 0 6px}.drawer p{color:#475569;font-size:13px;line-height:1.7}
</style></head>
<body>
<aside><h2>%s</h2><a class="active" href="#">客户看板</a><a href="#">跟进记录</a><a href="#">团队业绩</a><a href="#">设置</a></aside>
<main>
  <div class="top"><div><span class="tag">%s</span><h1 style="margin:10px 0 4px;font-size:22px">%s</h1><p style="margin:0;color:#64748b;font-size:13px">%s</p></div><button style="height:36px;padding:0 16px;border:0;border-radius:8px;background:#4f46e5;color:#fff;font-size:13px">+ 新建客户</button></div>
  <div class="cards"><div class="card"><small>客户总数</small><strong>128</strong></div><div class="card"><small>本月新增线索</small><strong>24</strong></div><div class="card"><small>预计成交金额</small><strong>¥86,400</strong></div></div>
  <div class="panel">
    <div class="bar"><input placeholder="搜索客户 / 联系人" /><select><option>全部阶段</option><option>初步接洽</option><option>方案报价</option><option>已成交</option></select></div>
    <table><thead><tr><th>客户名称</th><th>联系人</th><th>阶段</th><th>负责人</th><th>最近跟进</th></tr></thead>
    <tbody>
      <tr data-name="星河科技"><td>星河科技</td><td>林女士</td><td>方案报价</td><td>王敏</td><td>今天 10:20</td></tr>
      <tr data-name="远山贸易"><td>远山贸易</td><td>陈先生</td><td>初步接洽</td><td>李强</td><td>昨天 16:45</td></tr>
      <tr data-name="禾木餐饮"><td>禾木餐饮</td><td>赵女士</td><td>已成交</td><td>王敏</td><td>3 天前</td></tr>
    </tbody></table>
  </div>
</main>
<div class="drawer" id="drawer"><h3 id="dTitle">客户详情</h3><p id="dBody">点击表格中的客户行，在这里查看跟进记录与合同信息。</p></div>
<script>
document.querySelectorAll('tbody tr').forEach(function(row){row.addEventListener('click',function(){document.getElementById('dTitle').textContent=row.dataset.name;document.getElementById('drawer').classList.add('open');});});
document.getElementById('drawer').addEventListener('click',function(){this.classList.remove('open');});
</script>
</body></html>`, safeName, baseStyle, safeName, safeBadge, safeName, safeDesc)

	case "portal":
		// 内部协作与审批门户骨架：侧边栏 + 申报表单 + 审批进度列表。
		return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s · 内部协作与审批门户</title>
<style>%s
.layout{display:flex;min-height:100vh}nav{width:200px;background:#fff;border-right:1px solid #e2e8f0;padding:24px 14px}nav h2{font-size:15px;margin:0 0 20px}nav a{display:block;padding:9px 10px;border-radius:8px;font-size:13px;color:#475569;text-decoration:none;margin-bottom:4px}nav a.active{background:#ecfdf5;color:#047857;font-weight:600}.content{flex:1;padding:28px 32px}.tag{display:inline-block;padding:4px 10px;border-radius:999px;background:#ecfdf5;color:#047857;font-size:12px;font-weight:600}.grid{display:grid;grid-template-columns:1.2fr 1fr;gap:20px;margin-top:18px}@media(max-width:820px){.grid{grid-template-columns:1fr}.layout{display:block}nav{width:auto;border-right:0;border-bottom:1px solid #e2e8f0}}.card{background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:20px}.field{margin-bottom:12px}.field label{display:block;font-size:12px;color:#64748b;margin-bottom:5px}.field input,.field select,.field textarea{width:100%%;border:1px solid #e2e8f0;border-radius:8px;padding:9px 10px;font-size:13px;font-family:inherit}.btn{height:38px;width:100%%;border:0;border-radius:8px;background:#059669;color:#fff;font-size:13px;font-weight:600;cursor:pointer}.list{list-style:none;padding:0;margin:0}.list li{padding:12px 0;border-bottom:1px solid #f1f5f9;font-size:13px}.status{font-size:11px;padding:2px 8px;border-radius:999px;margin-left:6px}.pending{background:#fef3c7;color:#92400e}.done{background:#d1fae5;color:#065f46}
</style></head>
<body>
<div class="layout">
  <nav><h2>%s</h2><a class="active" href="#">发起申报</a><a href="#">我的申请</a><a href="#">待我审批</a><a href="#">数据汇总</a></nav>
  <div class="content">
    <span class="tag">%s</span>
    <h1 style="margin:10px 0 4px;font-size:22px">%s</h1>
    <p style="margin:0;color:#64748b;font-size:13px">%s</p>
    <div class="grid">
      <div class="card">
        <h3 style="margin:0 0 14px;font-size:15px">新建申请</h3>
        <form id="applyForm">
          <div class="field"><label>申请类型</label><select><option>费用报销</option><option>用印申请</option><option>采购申请</option><option>请假审批</option></select></div>
          <div class="field"><label>申请事由</label><textarea rows="3" placeholder="请说明用途与金额"></textarea></div>
          <div class="field"><label>期望完成日期</label><input type="date" /></div>
          <button class="btn" type="submit">提交申请</button>
        </form>
      </div>
      <div class="card">
        <h3 style="margin:0 0 8px;font-size:15px">审批进度</h3>
        <ul class="list" id="flow"><li>费用报销 · 张伟 <span class="status pending">待审批</span></li><li>采购申请 · 李娜 <span class="status done">已通过</span></li><li>用印申请 · 王磊 <span class="status pending">待审批</span></li></ul>
      </div>
    </div>
  </div>
</div>
<script>
document.getElementById('applyForm').addEventListener('submit',function(e){e.preventDefault();var li=document.createElement('li');li.innerHTML='新申请 · 刚刚提交 <span class="status pending">待审批</span>';document.getElementById('flow').prepend(li);this.reset();});
</script>
</body></html>`, safeName, baseStyle, safeName, safeBadge, safeName, safeDesc)

	case "landing":
		// 品牌官网 / 活动落地页骨架：Hero + 特性卡片 + 定价表 + 留资表单。
		return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8" /><meta name="viewport" content="width=device-width, initial-scale=1.0" />
<title>%s</title>
<style>%s
header{display:flex;justify-content:space-between;align-items:center;padding:18px 6vw;background:#fff;border-bottom:1px solid #e2e8f0}header b{font-size:15px}header a{color:#475569;text-decoration:none;font-size:13px;margin-left:18px}.hero{padding:72px 6vw 56px;text-align:center;background:linear-gradient(180deg,#eef2ff 0%%,#fff 100%%)}.tag{display:inline-block;padding:4px 12px;border-radius:999px;background:#e0e7ff;color:#4338ca;font-size:12px;font-weight:600}.hero h1{font-size:38px;margin:18px 0 12px;line-height:1.25}.hero p{color:#475569;max-width:600px;margin:0 auto 24px;line-height:1.8}.cta{display:inline-block;padding:12px 26px;border-radius:10px;background:#4f46e5;color:#fff;text-decoration:none;font-size:14px;font-weight:600}.section{padding:48px 6vw;max-width:1080px;margin:0 auto}.features{display:grid;grid-template-columns:repeat(3,1fr);gap:18px}.feature{background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:22px}.feature h3{margin:0 0 8px;font-size:15px}.feature p{color:#64748b;font-size:13px;line-height:1.7;margin:0}.pricing{display:grid;grid-template-columns:repeat(3,1fr);gap:18px}.price{background:#fff;border:1px solid #e2e8f0;border-radius:14px;padding:24px;text-align:center}.price strong{font-size:26px}.price ul{list-style:none;padding:0;color:#475569;font-size:13px;line-height:2}.signup{max-width:480px;margin:0 auto;background:#fff;border:1px solid #e2e8f0;border-radius:16px;padding:26px}.signup input{width:100%%;height:40px;border:1px solid #e2e8f0;border-radius:8px;padding:0 12px;margin-bottom:12px;font-size:13px}.signup button{width:100%%;height:40px;border:0;border-radius:8px;background:#4f46e5;color:#fff;font-weight:600;cursor:pointer}@media(max-width:760px){.features,.pricing{grid-template-columns:1fr}.hero h1{font-size:28px}}
</style></head>
<body>
<header><b>%s</b><div><a href="#features">产品特性</a><a href="#pricing">价格</a><a href="#signup">预约体验</a></div></header>
<section class="hero">
  <span class="tag">%s</span>
  <h1>%s</h1>
  <p>%s</p>
  <a class="cta" href="#signup">立即预约体验</a>
</section>
<section class="section" id="features"><div class="features">
  <div class="feature"><h3>更快上线</h3><p>用自然语言描述需求，平台自动完成构建、验证与发布。</p></div>
  <div class="feature"><h3>稳定可靠</h3><p>每一条需求都经过自动化门禁与人工验收环境逐项确认。</p></div>
  <div class="feature"><h3>成本透明</h3><p>套餐 + 用量计费，执行前有预估、执行后有明细。</p></div>
</div></section>
<section class="section" id="pricing"><div class="pricing">
  <div class="price"><h3>体验版</h3><strong>¥0</strong><ul><li>30 天体验</li><li>1 个应用</li><li>含 50 元用量</li></ul></div>
  <div class="price"><h3>轻量版</h3><strong>¥399/月</strong><ul><li>3 个应用</li><li>含 200 元用量</li><li>自定义域名</li></ul></div>
  <div class="price"><h3>团队版</h3><strong>¥1,299/月</strong><ul><li>10 个应用</li><li>含 800 元用量</li><li>优先支持</li></ul></div>
</div></section>
<section class="section" id="signup"><form class="signup" id="leadForm">
  <h2 style="margin:0 0 16px;font-size:18px;text-align:center">预约产品演示</h2>
  <input required placeholder="您的姓名" /><input required type="tel" placeholder="联系电话" /><input placeholder="公司名称" />
  <button type="submit">提交预约</button>
  <p id="leadMsg" style="display:none;color:#059669;font-size:13px;text-align:center;margin:12px 0 0">提交成功，我们会在 1 个工作日内联系您。</p>
</form></section>
<script>
document.getElementById('leadForm').addEventListener('submit',function(e){e.preventDefault();document.getElementById('leadMsg').style.display='block';this.reset();});
</script>
</body></html>`, safeName, baseStyle, safeName, safeBadge, safeName, safeDesc)
	}

	// blank 或其他模板：极简起点页。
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
    <span class="badge">%s</span>
    <h1>%s</h1>
    <p>%s</p>
  </main>
</body>
</html>
`, safeName, safeBadge, safeName, safeDesc)
}
