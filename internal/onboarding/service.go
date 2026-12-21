// Package onboarding 提供双轨项目冷启动能力：零配置平台托管项目初始化与外部 Git 仓库 AI 自动探测。
package onboarding

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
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

// BuiltinTemplates 返回从 0 创建全托管项目时可选的内置业务模板。
func BuiltinTemplates() []domain.ProjectTemplate {
	return []domain.ProjectTemplate{
		{
			ID:          "blank",
			Name:        "空白全托管 Web 应用",
			Description: "极简 HTML/CSS/JS 或轻量前端起步，适合用自然语言从 0 快速生成交互原型与工具页。",
			TechStack:   []string{"HTML5", "CSS3", "TypeScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "crm",
			Name:        "客户跟进与业务看板",
			Description: "内置仪表盘、筛选表格与详情抽屉骨架，适合 CRM、工单、销售线索与运营后台。",
			TechStack:   []string{"HTML5", "Tailwind-style CSS", "TypeScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "portal",
			Name:        "内部协作与审批门户",
			Description: "适合表单申报、流程审批、数据汇总与部门协作工具，内置响应式侧边栏布局。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
		{
			ID:          "landing",
			Name:        "品牌官网与活动落地页",
			Description: "包含 Hero 区、特性卡片、定价表与留资表单结构，适合产品发布与营销活动页。",
			TechStack:   []string{"HTML5", "CSS3", "JavaScript"},
			AppPort:     8080,
			HealthPath:  "/",
		},
	}
}

// InitManagedRepository 为零配置全托管项目在本地创建独立 Git 仓库与起步模板文件，返回本地仓库路径。
func InitManagedRepository(ctx context.Context, baseDir, slug, name, description, templateID string) (string, error) {
	if strings.TrimSpace(baseDir) == "" {
		baseDir = filepath.Join(os.TempDir(), "matrix-managed-repos")
	}
	safeSlug := strings.TrimSpace(slug)
	if safeSlug == "" {
		safeSlug = "app"
	}
	repoDir := filepath.Join(baseDir, safeSlug)
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		return "", fmt.Errorf("创建托管仓库目录失败: %w", err)
	}

	indexHTML := buildStarterHTML(name, description, templateID)
	readme := fmt.Sprintf("# %s\n\n%s\n\n- 模板：`%s`\n- 模式：Matrix 零配置全托管\n", name, description, templateID)
	if err := os.WriteFile(filepath.Join(repoDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		return "", fmt.Errorf("写入起步页面失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte(readme), 0o644); err != nil {
		return "", fmt.Errorf("写入 README 失败: %w", err)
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
		if err := runGit("-c", "user.name=Matrix Bot", "-c", "user.email=bot@matrix.local", "commit", "-m", "chore: init managed project template"); err != nil {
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

func buildStarterHTML(name, description, templateID string) string {
	if strings.TrimSpace(description) == "" {
		description = "由 Matrix 零配置全托管创建，可随时通过自然语言需求持续迭代。"
	}
	badge := "Matrix 全托管应用"
	if templateID != "" {
		badge = "模板：" + templateID
	}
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
`, name, badge, name, description)
}
