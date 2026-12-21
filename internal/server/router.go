// Package server 提供 Matrix 控制面全部 REST API、SSE 实时日志流、健康检查端点与嵌入式 SPA 路由。
package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/notify"
	"matrix/internal/onboarding"
	"matrix/internal/preview"
	"matrix/internal/store"
	"matrix/internal/style"
	"matrix/internal/worker"
)

// Server 封装 HTTP 路由与所有领域服务依赖。
type Server struct {
	cfg      config.Config
	logger   *slog.Logger
	repo     store.Repository
	authSvc  *auth.Service
	billSvc  *billing.Service
	preview  *preview.Proxy
	gateway  *llm.Gateway
	cipher   *crypto.Cipher
	worker   *worker.Worker
	notifier *notify.Service
	spaFS    fs.FS
	mux      *http.ServeMux
}

// New 创建并注册完整 HTTP 路由表。
func New(
	cfg config.Config,
	logger *slog.Logger,
	repo store.Repository,
	authSvc *auth.Service,
	billSvc *billing.Service,
	px *preview.Proxy,
	spaFS fs.FS,
) *Server {
	s := &Server{
		cfg:      cfg,
		logger:   logger,
		repo:     repo,
		authSvc:  authSvc,
		billSvc:  billSvc,
		preview:  px,
		gateway:  llm.NewGateway(),
		notifier: notify.NewService(repo, logger),
		spaFS:    spaFS,
		mux:      http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// AttachRuntime 注入后台异步流水线 Worker、LLM 网关与密钥加密器。
func (s *Server) AttachRuntime(w *worker.Worker, gw *llm.Gateway, c *crypto.Cipher) {
	s.worker = w
	if gw != nil {
		s.gateway = gw
	}
	s.cipher = c
}

// Handler 返回支持泛域名预览隔离与主控制面路由的根处理器。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.preview != nil {
			if _, isPreview := s.preview.ExtractSandboxID(r.Host); isPreview {
				s.preview.ServeHTTP(w, r)
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes() {
	// 健康检查
	s.mux.HandleFunc("GET /api/health", s.handleHealth)

	// 认证与组织（无需前置登录态的入口）
	s.mux.HandleFunc("POST /api/v1/auth/register", s.wrap(s.handleRegister))
	s.mux.HandleFunc("POST /api/v1/auth/login", s.wrap(s.handleLogin))
	s.mux.HandleFunc("POST /api/v1/auth/logout", s.wrap(s.handleLogout))
	s.mux.HandleFunc("GET /api/v1/auth/me", s.requireAuth(s.handleMe))

	// 工作台
	s.mux.HandleFunc("GET /api/v1/dashboard", s.requireAuth(s.handleDashboard))

	// 项目与资源
	s.mux.HandleFunc("GET /api/v1/projects", s.requireAuth(s.handleListProjects))
	s.mux.HandleFunc("POST /api/v1/projects", s.requireAuth(s.handleCreateProject))
	s.mux.HandleFunc("POST /api/v1/projects/test-repo", s.requireAuth(s.handleTestRepo))
	s.mux.HandleFunc("POST /api/v1/projects/test-ssh", s.requireAuth(s.handleTestSSH))
	s.mux.HandleFunc("GET /api/v1/projects/{id}", s.requireAuth(s.handleGetProject))
	s.mux.HandleFunc("PATCH /api/v1/projects/{id}", s.requireAuth(s.handleUpdateProject))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/repositories", s.requireAuth(s.handleAddProjectRepository))
	s.mux.HandleFunc("PUT /api/v1/projects/{id}/repositories", s.requireAuth(s.handleReplaceProjectRepositories))
	s.mux.HandleFunc("DELETE /api/v1/projects/{id}/repositories/{repoId}", s.requireAuth(s.handleDeleteProjectRepository))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/resources", s.requireAuth(s.handleCreateResource))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/env-vars", s.requireAuth(s.handleCreateEnvVar))
	s.mux.HandleFunc("PUT /api/v1/projects/{id}/deploy-target", s.requireAuth(s.handleUpdateDeployTarget))

	// 需求与验收
	s.mux.HandleFunc("GET /api/v1/projects/{id}/requirements", s.requireAuth(s.handleListRequirements))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/requirements", s.requireAuth(s.handleCreateRequirement))
	s.mux.HandleFunc("GET /api/v1/requirements/{id}", s.requireAuth(s.handleGetRequirement))
	s.mux.HandleFunc("POST /api/v1/requirements/{id}/transition", s.requireAuth(s.handleTransitionRequirement))
	s.mux.HandleFunc("PATCH /api/v1/check-items/{id}", s.requireAuth(s.handleToggleCheckItem))

	// 任务中心与 SSE 日志流
	s.mux.HandleFunc("GET /api/v1/jobs", s.requireAuth(s.handleListJobs))
	s.mux.HandleFunc("GET /api/v1/jobs/{id}", s.requireAuth(s.handleGetJob))
	s.mux.HandleFunc("POST /api/v1/jobs/{id}/cancel", s.requireAuth(s.handleCancelJob))
	s.mux.HandleFunc("GET /api/v1/jobs/{id}/events", s.requireAuth(s.handleJobSSE))

	// 通用 AI Agent Session 控制面（Coding / Deploy / 未来任意任务共用）
	s.mux.HandleFunc("GET /api/v1/agent-sessions/by-scope", s.requireAuth(s.handleGetAgentSessionByScope))
	s.mux.HandleFunc("GET /api/v1/agent-sessions/{id}", s.requireAuth(s.handleGetAgentSession))
	s.mux.HandleFunc("POST /api/v1/agent-sessions/{id}/approve-plan", s.requireAuth(s.handleApproveAgentPlan))
	s.mux.HandleFunc("POST /api/v1/agent-sessions/{id}/revise-plan", s.requireAuth(s.handleReviseAgentPlan))
	s.mux.HandleFunc("POST /api/v1/agent-sessions/{id}/answer", s.requireAuth(s.handleAnswerAgentQuestion))
	s.mux.HandleFunc("POST /api/v1/agent-sessions/{id}/steer", s.requireAuth(s.handleSteerAgentSession))
	s.mux.HandleFunc("POST /api/v1/agent-sessions/{id}/stop", s.requireAuth(s.handleStopAgentSession))

	// 部署中心（生产发布需要 admin 及以上角色）
	s.mux.HandleFunc("GET /api/v1/projects/{id}/deployments", s.requireAuth(s.handleListDeployments))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/deployments", s.requireRole("admin", s.handleTriggerDeployment))

	// 组织设置、BYOK、密钥库与 Credits 账本
	s.mux.HandleFunc("GET /api/v1/org/settings", s.requireAuth(s.handleGetOrgSettings))
	s.mux.HandleFunc("PATCH /api/v1/org/settings", s.requireRole("admin", s.handleUpdateOrgSettings))
	s.mux.HandleFunc("GET /api/v1/org/llm-providers", s.requireAuth(s.handleListLLMProviders))
	s.mux.HandleFunc("POST /api/v1/org/llm-providers", s.requireRole("admin", s.handleCreateLLMProvider))
	s.mux.HandleFunc("POST /api/v1/org/llm-providers/test", s.requireAuth(s.handleTestLLMProvider))
	s.mux.HandleFunc("DELETE /api/v1/org/llm-providers/{id}", s.requireRole("admin", s.handleDeleteLLMProvider))
	s.mux.HandleFunc("GET /api/v1/org/secrets", s.requireAuth(s.handleListSecrets))
	s.mux.HandleFunc("POST /api/v1/org/secrets", s.requireRole("admin", s.handleCreateSecret))
	s.mux.HandleFunc("GET /api/v1/org/members", s.requireAuth(s.handleListMembers))
	s.mux.HandleFunc("GET /api/v1/org/ledger", s.requireAuth(s.handleGetLedger))
	s.mux.HandleFunc("POST /api/v1/org/credits/topup", s.requireAuth(s.handleTopUp))

	// 需求协作、项目运维治理、Git PR 交付、MCP 外部工具与产品风格路由
	s.registerRequirementCollabRoutes()
	s.registerProjectGovernanceAndPRRoutes()
	s.registerStyleRoutes()

	// AI 研发助手实时对话端点（流式 SSE + 兼容非流式）
	s.mux.HandleFunc("POST /api/v1/ai/assist", s.requireAuth(s.handleAIAssist))
	s.mux.HandleFunc("POST /api/v1/ai/assist/stream", s.requireAuth(s.handleAIAssistStream))

	// 实时隔离预览（优先代理沙箱真实应用或静态 HTML 目录，未注册时回退未就绪提示）
	s.mux.HandleFunc("GET /preview/{id}", s.handlePreviewRoute)
	s.mux.HandleFunc("GET /preview/{id}/{rest...}", s.handlePreviewRoute)

	// 本平台托管已发布静态应用访问入口（持久化卷 /tmp/matrix-sandboxes/live/{slug}）
	s.mux.HandleFunc("GET /apps/{slug}", s.handleHostedAppRoute)
	s.mux.HandleFunc("GET /apps/{slug}/{rest...}", s.handleHostedAppRoute)

	// 嵌入式 Lit 3 SPA 静态资源与前端 History 路由回退
	s.mux.HandleFunc("GET /", s.handleSPA)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	dbMode := "memory"
	if s.cfg.DatabaseURL != "" {
		dbMode = "postgres"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"version":    s.cfg.Version,
		"slot":       s.cfg.Slot,
		"go_version": runtime.Version(),
		"db":         dbMode,
	}, "")
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request, reqID string) error {
	var body struct {
		Email       string `json:"email"`
		Password    string `json:"password"`
		DisplayName string `json:"display_name"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	orgCtx, rawToken, err := s.authSvc.Register(r.Context(), body.Email, body.Password, body.DisplayName)
	if err != nil {
		return err
	}
	setSessionCookie(w, rawToken)
	writeJSON(w, http.StatusCreated, orgCtx, reqID)
	return nil
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request, reqID string) error {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	orgCtx, rawToken, err := s.authSvc.Login(r.Context(), body.Email, body.Password, r.UserAgent(), r.RemoteAddr)
	if err != nil {
		return err
	}
	setSessionCookie(w, rawToken)
	writeJSON(w, http.StatusOK, orgCtx, reqID)
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, reqID string) error {
	http.SetCookie(w, &http.Cookie{Name: auth.SessionCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	writeJSON(w, http.StatusOK, org, reqID)
	return nil
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
	sum, err := s.repo.GetDashboard(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sum, reqID)
	return nil
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListProjects(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func probeGitRemote(ctx context.Context, repoURL, token string) ([]byte, error) {
	runProbe := func(header string) ([]byte, error) {
		args := []string{"-c", "credential.helper="}
		if header != "" {
			args = append(args, "-c", "http.extraHeader="+header)
		}
		args = append(args, "ls-remote", "--heads", repoURL)
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		return cmd.CombinedOutput()
	}

	if token == "" {
		return runProbe("")
	}
	// 先尝试 Gitea/GitHub Token 头，失败则自动回退到全平台通用的 Basic (oauth2:token)
	if out, err := runProbe("Authorization: token " + token); err == nil {
		return out, nil
	}
	basic := base64.StdEncoding.EncodeToString([]byte("oauth2:" + token))
	return runProbe("Authorization: Basic " + basic)
}

func (s *Server) handleTestRepo(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProjectID      string `json:"project_id"`
		RepoURL        string `json:"repo_url"`
		RepoAuthType   string `json:"repo_auth_type"`
		RepoCredential string `json:"repo_credential"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	repoURL := strings.TrimSpace(body.RepoURL)
	if repoURL == "" {
		return apperr.Validation("仓库地址不能为空", map[string]string{"repo_url": "必填"})
	}
	token := strings.TrimSpace(body.RepoCredential)
	if token == "" && strings.TrimSpace(body.ProjectID) != "" && org != nil && s.cipher != nil {
		// 从项目已加密保存的 git_token 密钥中自动读取令牌
		if secrets, err := s.repo.ListSecrets(r.Context(), org.OrganizationID); err == nil {
			for _, sec := range secrets {
				if sec.ProjectID == strings.TrimSpace(body.ProjectID) && sec.Kind == "git_credential" {
					if ct, nonce, gerr := s.repo.GetEncryptedSecret(r.Context(), org.OrganizationID, sec.ID); gerr == nil {
						if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
							token = strings.TrimSpace(raw)
							break
						}
					}
				}
			}
		}
	}

	probeCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	out, err := probeGitRemote(probeCtx, repoURL, token)
	if err != nil && (strings.Contains(repoURL, "://localhost") || strings.Contains(repoURL, "://127.0.0.1")) {
		// 容器内部访问宿主机 localhost 服务时自动回退 host.docker.internal，并保留回退后的真实报错
		altURL := strings.Replace(strings.Replace(repoURL, "://localhost", "://host.docker.internal", 1), "://127.0.0.1", "://host.docker.internal", 1)
		altOut, altErr := probeGitRemote(probeCtx, altURL, token)
		if altErr == nil || !strings.Contains(string(altOut), "Could not connect to server") {
			out = altOut
			err = altErr
		}
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":    false,
			"message":      "无法连接仓库: " + strings.TrimSpace(string(out)),
			"branch_count": 0,
		}, reqID)
		return nil
	}

	lines := 0
	defaultBranch := "main"
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines++
		if strings.HasSuffix(line, "refs/heads/master") && lines == 1 {
			defaultBranch = "master"
		}
	}
	msg := fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支", lines)
	if lines == 0 {
		msg = "仓库连通成功（当前为空仓库，待 AI 初始化）"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":      true,
		"default_branch": defaultBranch,
		"message":        msg,
		"tech_stack":     []string{},
		"branch_count":   lines,
	}, reqID)
	return nil
}

func deriveProjectNameFromRepo(repoURL string) string {
	trimmed := strings.TrimSpace(strings.TrimSuffix(repoURL, "/"))
	trimmed = strings.TrimSuffix(trimmed, ".git")
	if idx := strings.LastIndexAny(trimmed, "/:"); idx >= 0 && idx+1 < len(trimmed) {
		if candidate := strings.TrimSpace(trimmed[idx+1:]); candidate != "" {
			return candidate
		}
	}
	return "web-app"
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Name            string `json:"name"`
		Slug            string `json:"slug"`
		Description     string `json:"description"`
		AvatarColor     string `json:"avatar_color"`
		ManagedMode     bool   `json:"managed_mode"`
		TemplateID      string `json:"template_id"`
		DetectedSummary string `json:"detected_summary"`
		RepoProvider    string `json:"repo_provider"`
		RepoURL         string `json:"repo_url"`
		Repositories    []struct {
			Name      string `json:"name"`
			RepoURL   string `json:"repo_url"`
			MountPath string `json:"mount_path"`
			IsPrimary bool   `json:"is_primary"`
		} `json:"repositories"`
		RepoAuthType   string   `json:"repo_auth_type"`
		RepoCredential string   `json:"repo_credential"`
		DefaultBranch  string   `json:"default_branch"`
		TechStack      []string `json:"tech_stack"`
		InstallCmd     string   `json:"install_cmd"`
		BuildCmd       string   `json:"build_cmd"`
		TestCmd        string   `json:"test_cmd"`
		StartCmd       string   `json:"start_cmd"`
		AppPort        int      `json:"app_port"`
		HealthPath     string   `json:"health_path"`
		DeployProvider string   `json:"deploy_provider"`
		DeployConfig   struct {
			Host       string `json:"host"`
			Port       int    `json:"port"`
			User       string `json:"user"`
			Credential string `json:"credential"`
		} `json:"deploy_config"`
		Resources []struct {
			ResourceType  string `json:"resource_type"`
			Name          string `json:"name"`
			Engine        string `json:"engine"`
			ProvisionMode string `json:"provision_mode"`
			EnvInjectKey  string `json:"env_inject_key"`
			ExternalURL   string `json:"external_url"`
		} `json:"resources"`
		StylePresetID        string `json:"style_preset_id"`
		StyleBrandColor      string `json:"style_brand_color"`
		StyleDensity         string `json:"style_density"`
		StylePreferenceNote  string `json:"style_preference_note"`
		StyleSourceProjectID string `json:"style_source_project_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	repos := make([]domain.ProjectRepository, 0, max(1, len(body.Repositories)))
	for _, rItem := range body.Repositories {
		u := strings.TrimSpace(rItem.RepoURL)
		if u == "" {
			continue
		}
		mp := domain.NormalizeMountPath(rItem.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(u, rItem.Name)
		}
		repos = append(repos, domain.ProjectRepository{
			Name:      strings.TrimSpace(rItem.Name),
			RepoURL:   u,
			MountPath: mp,
			IsPrimary: rItem.IsPrimary,
		})
	}
	if len(repos) == 0 {
		if legacyURL := strings.TrimSpace(body.RepoURL); legacyURL != "" {
			mp := domain.DeriveRepoMountPath(legacyURL, body.Slug)
			repos = append(repos, domain.ProjectRepository{
				Name:      mp,
				RepoURL:   legacyURL,
				MountPath: mp,
				IsPrimary: true,
			})
		}
	}
	if len(repos) == 0 && body.ManagedMode {
		name := strings.TrimSpace(body.Name)
		if name == "" {
			name = "新建全托管应用"
		}
		slug := strings.TrimSpace(body.Slug)
		if slug == "" {
			slug = "app-" + strconv.FormatInt(time.Now().Unix()%100000, 10)
			body.Slug = slug
		}
		if localRepo, initErr := onboarding.InitManagedRepository(r.Context(), "", slug, name, body.Description, body.TemplateID); initErr == nil {
			repos = append(repos, domain.ProjectRepository{
				Name:      slug,
				RepoURL:   localRepo,
				MountPath: slug,
				IsPrimary: true,
			})
			body.RepoProvider = "managed"
			body.RepoAuthType = "none"
		}
	}
	if len(repos) == 0 {
		return apperr.Validation("至少需要配置一个 Git 仓库地址，或开启零配置全托管创建", map[string]string{"repositories": "至少填写 1 个仓库"})
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = deriveProjectNameFromRepo(repos[0].RepoURL)
	}
	if body.AppPort <= 0 {
		body.AppPort = 8080
	}
	if body.HealthPath == "" {
		body.HealthPath = "/api/health"
	}
	if body.AvatarColor == "" {
		body.AvatarColor = "indigo"
	}
	defaultBranch := strings.TrimSpace(body.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = "main"
	}
	repoProvider := strings.TrimSpace(body.RepoProvider)
	if repoProvider == "" {
		repoProvider = "github"
	}
	repoAuthType := strings.TrimSpace(body.RepoAuthType)
	switch repoAuthType {
	case "token", "ssh", "none":
	default:
		repoAuthType = "none"
	}
	created, err := s.repo.CreateProject(r.Context(), domain.Project{
		OrganizationID:  org.OrganizationID,
		Slug:            body.Slug,
		Name:            name,
		Description:     body.Description,
		AvatarColor:     body.AvatarColor,
		RepoProvider:    repoProvider,
		Repositories:    repos,
		RepoAuthType:    repoAuthType,
		TechStack:       body.TechStack,
		InstallCmd:      body.InstallCmd,
		BuildCmd:        body.BuildCmd,
		TestCmd:         body.TestCmd,
		StartCmd:        body.StartCmd,
		AppPort:         body.AppPort,
		HealthPath:      body.HealthPath,
		ManagedMode:     body.ManagedMode,
		TemplateID:      strings.TrimSpace(body.TemplateID),
		DetectedSummary: strings.TrimSpace(body.DetectedSummary),
		DefaultBranch:   defaultBranch,
		BranchPrefix:    "matrix/req-",
		AgentMode:       "builtin",
	}, nil, nil, nil)
	if err != nil {
		return err
	}

	// 可选：加密保存仓库凭证
	if cred := strings.TrimSpace(body.RepoCredential); cred != "" {
		_, _ = s.authSvc.StoreSecret(r.Context(), org, created.ID, "project", "git_credential", "GIT_CRED_"+created.Slug, cred, nil)
	}

	// 可选：设置部署目标（本平台 Docker 或远程 SSH）
	dp := strings.TrimSpace(body.DeployProvider)
	if dp == "docker_local" || dp == "docker_ssh" {
		_ = s.repo.UpdateDeployTarget(r.Context(), org.OrganizationID, created.ID, dp)
	}
	if dp == "docker_ssh" && strings.TrimSpace(body.DeployConfig.Host) != "" {
		_, _ = s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
			OrganizationID: org.OrganizationID,
			ProjectID:      created.ID,
			Key:            "DEPLOY_SSH_HOST",
			Value:          strings.TrimSpace(body.DeployConfig.Host),
			IsSecret:       false,
		})
		if strings.TrimSpace(body.DeployConfig.User) != "" {
			_, _ = s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            "DEPLOY_SSH_USER",
				Value:          strings.TrimSpace(body.DeployConfig.User),
				IsSecret:       false,
			})
		}
		if strings.TrimSpace(body.DeployConfig.Credential) != "" {
			_, _ = s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            "DEPLOY_SSH_KEY",
				Value:          strings.TrimSpace(body.DeployConfig.Credential),
				IsSecret:       true,
			})
		}
	}

	// 可选：初始化存储与中间件资源（本平台自动供给或外部接入）
	for _, res := range body.Resources {
		if strings.TrimSpace(res.Name) == "" {
			continue
		}
		mode := strings.TrimSpace(res.ProvisionMode)
		if mode == "external" || mode == "external_byo" {
			mode = "external_byo"
		} else {
			mode = "sandbox_sidecar"
		}
		_, _ = s.repo.CreateResource(r.Context(), domain.ProjectResource{
			OrganizationID: org.OrganizationID,
			ProjectID:      created.ID,
			ResourceType:   res.ResourceType,
			Name:           strings.TrimSpace(res.Name),
			Engine:         strings.TrimSpace(res.Engine),
			ProvisionMode:  mode,
			EnvInjectKey:   strings.TrimSpace(res.EnvInjectKey),
			Health:         "healthy",
		})
		if mode == "external_byo" && strings.TrimSpace(res.ExternalURL) != "" && strings.TrimSpace(res.EnvInjectKey) != "" {
			_, _ = s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            strings.TrimSpace(res.EnvInjectKey),
				Value:          strings.TrimSpace(res.ExternalURL),
				IsSecret:       true,
			})
		}
	}

	// 自动初始化项目级企业产品风格（支持复制已有项目、选用预置样板或默认清爽企业中后台）。
	if srcID := strings.TrimSpace(body.StyleSourceProjectID); srcID != "" {
		if srcStyle, serr := s.repo.GetProjectStyle(r.Context(), org.OrganizationID, srcID); serr == nil && srcStyle != nil {
			cp := *srcStyle
			cp.ProjectID = created.ID
			cp.OrganizationID = org.OrganizationID
			cp.SourceProjectID = srcID
			_, _ = s.repo.UpsertProjectStyle(r.Context(), cp)
		}
	} else {
		preset := style.GetPreset(body.StylePresetID)
		brandColor := strings.TrimSpace(body.StyleBrandColor)
		if brandColor == "" {
			brandColor = preset.DefaultColor
		}
		density := body.StyleDensity
		if strings.TrimSpace(density) == "" {
			density = preset.DefaultDensity
		}
		st := domain.ProjectStyle{
			ProjectID:       created.ID,
			OrganizationID:  org.OrganizationID,
			PresetID:        preset.ID,
			BrandColor:      brandColor,
			Density:         style.NormalizeDensity(density),
			PreferenceNote:  strings.TrimSpace(body.StylePreferenceNote),
			ReferenceImages: []domain.StyleReferenceImage{},
		}
		st.StyleSummary = style.DefaultStyleSummary(st)
		st.CompiledSpecMD = style.DefaultCompiledSpec(created.Name, st)
		_, _ = s.repo.UpsertProjectStyle(r.Context(), st)
	}

	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, det, reqID)
	return nil
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var patch map[string]any
	if err := decodeJSON(r, &patch); err != nil {
		return err
	}
	if authType, ok := patch["repo_auth_type"].(string); ok {
		switch strings.TrimSpace(authType) {
		case "token", "ssh", "none":
		default:
			patch["repo_auth_type"] = "none"
		}
	}
	var newRepoCred string
	if cred, ok := patch["repo_credential"].(string); ok {
		newRepoCred = strings.TrimSpace(cred)
		delete(patch, "repo_credential")
	}
	if rawRepos, ok := patch["repositories"]; ok {
		b, _ := json.Marshal(rawRepos)
		var parsed []domain.ProjectRepository
		if json.Unmarshal(b, &parsed) == nil {
			patch["repositories"] = parsed
		} else {
			delete(patch, "repositories")
		}
	}
	updated, err := s.repo.UpdateProject(r.Context(), org.OrganizationID, r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	if newRepoCred != "" && s.authSvc != nil {
		_, _ = s.authSvc.StoreSecret(r.Context(), org, updated.ID, "project", "git_credential", "GIT_CRED_"+updated.Slug, newRepoCred, nil)
	}
	writeJSON(w, http.StatusOK, updated, reqID)
	return nil
}

func (s *Server) handleAddProjectRepository(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Name      string `json:"name"`
		RepoURL   string `json:"repo_url"`
		MountPath string `json:"mount_path"`
		IsPrimary bool   `json:"is_primary"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	repoURL := strings.TrimSpace(body.RepoURL)
	if repoURL == "" {
		return apperr.Validation("仓库地址不能为空", map[string]string{"repo_url": "必填"})
	}
	created, err := s.repo.AddProjectRepository(r.Context(), domain.ProjectRepository{
		OrganizationID: org.OrganizationID,
		ProjectID:      r.PathValue("id"),
		Name:           strings.TrimSpace(body.Name),
		RepoURL:        repoURL,
		MountPath:      domain.NormalizeMountPath(body.MountPath),
		IsPrimary:      body.IsPrimary,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleReplaceProjectRepositories(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Repositories []domain.ProjectRepository `json:"repositories"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if len(body.Repositories) == 0 {
		return apperr.Validation("至少需要保留一个 Git 仓库", map[string]string{"repositories": "不能为空"})
	}
	replaced, err := s.repo.ReplaceProjectRepositories(r.Context(), org.OrganizationID, r.PathValue("id"), body.Repositories)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, replaced, reqID)
	return nil
}

func (s *Server) handleDeleteProjectRepository(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if err := s.repo.DeleteProjectRepository(r.Context(), org.OrganizationID, r.PathValue("id"), r.PathValue("repoId")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
	return nil
}

func (s *Server) handleCreateResource(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body domain.ProjectResource
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.OrganizationID = org.OrganizationID
	body.ProjectID = r.PathValue("id")
	if body.ProvisionMode == "external" || body.ProvisionMode == "external_byo" {
		body.ProvisionMode = "external_byo"
	} else {
		body.ProvisionMode = "sandbox_sidecar"
	}
	res, err := s.repo.CreateResource(r.Context(), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, res, reqID)
	return nil
}

func (s *Server) handleCreateEnvVar(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body domain.ProjectEnvVar
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.OrganizationID = org.OrganizationID
	body.ProjectID = r.PathValue("id")
	ev, err := s.repo.CreateEnvVar(r.Context(), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, ev, reqID)
	return nil
}

func (s *Server) handleUpdateDeployTarget(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Provider string `json:"provider"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Provider != "docker_local" && body.Provider != "docker_ssh" {
		return apperr.BadRequest("INVALID_DEPLOY_PROVIDER", "不支持的部署目标类型")
	}
	if err := s.repo.UpdateDeployTarget(r.Context(), org.OrganizationID, r.PathValue("id"), body.Provider); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"provider": body.Provider}, reqID)
	return nil
}

// handleTestSSH 真实测试远程 SSH 主机连接与 Docker 运行环境可用性。
func (s *Server) handleTestSSH(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProjectID  string `json:"project_id"`
		Host       string `json:"host"`
		Port       string `json:"port"`
		User       string `json:"user"`
		Credential string `json:"credential"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	host := strings.TrimSpace(body.Host)
	if host == "" {
		return apperr.Validation("请填写远程 SSH 主机地址", map[string]string{"host": "必填"})
	}
	cred := strings.TrimSpace(body.Credential)
	if cred == "" && strings.TrimSpace(body.ProjectID) != "" {
		if plainVal, secID, err := s.repo.GetProjectEnvVarRaw(r.Context(), org.OrganizationID, strings.TrimSpace(body.ProjectID), "DEPLOY_SSH_KEY"); err == nil {
			if secID != "" && s.cipher != nil {
				if ct, nonce, serr := s.repo.GetEncryptedSecret(r.Context(), org.OrganizationID, secID); serr == nil {
					if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
						cred = raw
					}
				}
			} else {
				cred = plainVal
			}
		}
	}

	dockerVer, err := deploy.TestSSH(r.Context(), host, body.Port, body.User, cred)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":    false,
			"docker_ready": false,
			"message":      "SSH 连接失败：" + err.Error(),
		}, reqID)
		return nil
	}
	if dockerVer != "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"connected":      true,
			"docker_ready":   true,
			"docker_version": dockerVer,
			"message":        "SSH 连通成功 · " + dockerVer,
		}, reqID)
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":    true,
		"docker_ready": false,
		"message":      "SSH 连通成功，但远端未检测到 Docker，请先安装 Docker 后再发布",
	}, reqID)
	return nil
}

func (s *Server) handleListRequirements(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
	items, err := s.repo.ListRequirements(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Title       string   `json:"title"`
		Description string   `json:"description"`
		Priority    string   `json:"priority"`
		Criteria    []string `json:"criteria"`
		StartNow    bool     `json:"start_now"`
		Attachments []struct {
			Name          string `json:"name"`
			MimeType      string `json:"mime_type"`
			Kind          string `json:"kind"`
			SizeBytes     int64  `json:"size_bytes"`
			ContentBase64 string `json:"content_base64"`
			ExtractedText string `json:"extracted_text"`
		} `json:"attachments"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Title) == "" {
		return apperr.Validation("需求标题不能为空", map[string]string{"title": "必填"})
	}
	if body.Priority == "" {
		body.Priority = "P1"
	}
	req, jobID, err := s.repo.CreateRequirement(r.Context(), domain.Requirement{
		OrganizationID: org.OrganizationID,
		ProjectID:      r.PathValue("id"),
		Title:          body.Title,
		Description:    body.Description,
		Priority:       body.Priority,
	}, body.Criteria, body.StartNow)
	if err != nil {
		return err
	}
	// 在入队 AI 分析任务前先保存所有参考附件，确保分析与编码阶段第一时间可读取。
	for i, att := range body.Attachments {
		if i >= 5 || strings.TrimSpace(att.Name) == "" || len(att.ContentBase64) > 5*1024*1024 {
			continue
		}
		_, _ = s.repo.CreateRequirementAttachment(r.Context(), domain.RequirementAttachment{
			OrganizationID: org.OrganizationID,
			RequirementID:  req.ID,
			Name:           strings.TrimSpace(att.Name),
			MimeType:       att.MimeType,
			Kind:           att.Kind,
			SizeBytes:      att.SizeBytes,
			ContentBase64:  att.ContentBase64,
			ExtractedText:  att.ExtractedText,
		})
	}
	if jobID != "" && s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"requirement": req, "job_id": jobID}, reqID)
	return nil
}

func (s *Server) handleGetRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, det, reqID)
	return nil
}

func (s *Server) handleTransitionRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		TargetStatus domain.RequirementStatus `json:"target_status"`
		Note         string                   `json:"note"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	updated, jobID, err := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, r.PathValue("id"), body.TargetStatus, body.Note)
	if err != nil {
		return err
	}

	// 人工验收通过（accepted）时自动执行代码合并至主分支与不可变版本标签（Tag）操作，与后续纯发布部署解耦。
	if body.TargetStatus == domain.StatusAccepted {
		releaseTag := fmt.Sprintf("v1.0.%d-r%d", updated.SeqNumber, max(1, updated.CurrentRound))
		mergedSHA := updated.LatestCommitSHA
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, updated.ProjectID); perr == nil && len(projDet.Project.Repositories) > 0 {
			gitToken := s.resolveProjectGitToken(r.Context(), org.OrganizationID, updated.ProjectID)
			defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
			if defBranch == "" {
				defBranch = "main"
			}
			gc := gitops.NewClient()
			mergeCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			for _, repoItem := range projDet.Project.Repositories {
				if sha, merr := gc.MergeAndTag(mergeCtx, repoItem.RepoURL, defBranch, updated.BranchName, releaseTag, gitToken); merr == nil && sha != "" {
					if repoItem.IsPrimary || mergedSHA == "" {
						mergedSHA = sha
					}
				}
			}
			cancel()
		}
		if refreshed, uerr := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, updated.ID, map[string]any{
			"release_tag":       releaseTag,
			"merged_commit_sha": mergedSHA,
		}); uerr == nil {
			updated = refreshed
		}
		s.recordAudit(r.Context(), org, "requirement.accept_release", "requirement", updated.ID,
			fmt.Sprintf("需求 #%d 验收通过，已合并主分支并打版本标签 %s", updated.SeqNumber, releaseTag),
			map[string]any{"release_tag": releaseTag, "merged_commit_sha": mergedSHA})
	}

	// 当需求从 accepted 跃迁至 deploying 时，自动创建真实部署记录并入队纯发布 deploy 流水线任务。
	if body.TargetStatus == domain.StatusDeploying && s.worker != nil {
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, updated.ProjectID); perr == nil {
			envID, envKind := "", "production"
			for _, e := range projDet.Environments {
				if e.Kind == "production" {
					envID = e.ID
					envKind = e.Kind
					break
				}
			}
			if envID == "" && len(projDet.Environments) > 0 {
				envID = projDet.Environments[0].ID
				envKind = projDet.Environments[0].Kind
			}
			providerName := "docker_local"
			targetURL := ""
			for _, t := range projDet.DeployTargets {
				if t.IsActive {
					providerName = t.Provider
					if u, ok := t.Config["target_url"].(string); ok {
						targetURL = u
					}
					break
				}
			}
			// 若为 docker_ssh 且环境变量存有主机信息，自动组装 user@host。
			if providerName == "docker_ssh" && targetURL == "" {
				var sshHost, sshUser string
				for _, ev := range projDet.EnvVars {
					switch ev.Key {
					case "DEPLOY_SSH_HOST":
						sshHost = strings.TrimSpace(ev.Value)
					case "DEPLOY_SSH_USER":
						sshUser = strings.TrimSpace(ev.Value)
					}
				}
				if sshHost != "" {
					if sshUser != "" {
						targetURL = sshUser + "@" + sshHost
					} else {
						targetURL = sshHost
					}
				}
			}

			versionTag := strings.TrimSpace(updated.ReleaseTag)
			if versionTag == "" {
				versionTag = fmt.Sprintf("v1.0.%d-r%d", updated.SeqNumber, max(1, updated.CurrentRound))
			}
			dep, derr := s.repo.TriggerDeployment(r.Context(), org.OrganizationID, updated.ProjectID, envID, versionTag, []string{updated.ID}, "")
			if derr == nil {
				if j, jerr := s.repo.CreateJob(r.Context(), domain.Job{
					OrganizationID: org.OrganizationID,
					ProjectID:      updated.ProjectID,
					RequirementID:  updated.ID,
					Kind:           "deploy",
					Title:          fmt.Sprintf("部署发布 · #%d %s (%s)", updated.SeqNumber, updated.Title, versionTag),
					Payload: map[string]any{
						"deployment_id":  dep.ID,
						"requirement_id": updated.ID,
						"branch_name":    updated.BranchName,
						"provider":       providerName,
						"version_tag":    versionTag,
						"environment":    envKind,
						"target_url":     targetURL,
					},
				}); jerr == nil {
					jobID = j.ID
				}
			}
		}
	}

	if jobID != "" && s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requirement": updated, "job_id": jobID}, reqID)
	return nil
}

func (s *Server) handleToggleCheckItem(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Confirmed bool `json:"confirmed"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	item, err := s.repo.UpdateCheckItem(r.Context(), org.OrganizationID, r.PathValue("id"), body.Confirmed)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, item, reqID)
	return nil
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
	jobs, err := s.repo.ListJobs(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, jobs, reqID)
	return nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
	sinceID, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	job, logs, err := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, r.PathValue("id"), sinceID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job, "logs": logs}, reqID)
	return nil
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if err := s.repo.CancelJob(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"canceled": true}, reqID)
	return nil
}

func (s *Server) handleJobSSE(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return apperr.BadRequest("SSE_UNSUPPORTED", "当前连接不支持流式响应")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	jobID := r.PathValue("id")
	var cursor int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		cursor, _ = strconv.ParseInt(raw, 10, 64)
	}

	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()

	for {
		_ = s.repo.AdvanceMockJobs(r.Context(), time.Now())
		job, logs, err := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, jobID, cursor)
		if err != nil {
			return nil
		}
		for _, l := range logs {
			b, _ := json.Marshal(l)
			fmt.Fprintf(w, "id: %d\nevent: log\ndata: %s\n\n", l.ID, b)
			cursor = l.ID
		}
		flusher.Flush()
		if job.Status != "running" && job.Status != "queued" {
			b, _ := json.Marshal(job)
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", b)
			flusher.Flush()
			return nil
		}
		select {
		case <-r.Context().Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *Server) handleListDeployments(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListDeployments(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleTriggerDeployment(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		EnvironmentID  string   `json:"environment_id"`
		VersionTag     string   `json:"version_tag"`
		RequirementIDs []string `json:"requirement_ids"`
		RollbackOf     string   `json:"rollback_of"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.VersionTag == "" {
		body.VersionTag = "v1.9.0"
	}
	dep, err := s.repo.TriggerDeployment(r.Context(), org.OrganizationID, r.PathValue("id"), body.EnvironmentID, body.VersionTag, body.RequirementIDs, body.RollbackOf)
	if err != nil {
		return err
	}
	auditAction := "deployment.trigger"
	auditSummary := "触发环境发布 " + dep.VersionTag
	if body.RollbackOf != "" {
		auditAction = "deployment.rollback"
		auditSummary = "触发一键回滚至历史版本 " + dep.VersionTag
	}
	s.recordAudit(r.Context(), org, auditAction, "deployment", dep.ID, auditSummary, map[string]any{"rollback_of": body.RollbackOf})
	if s.worker != nil {
		providerName := "docker_local"
		envKind := "production"
		targetURL := ""
		branchName := "main"
		if pDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id")); perr == nil {
			if pDet.Project.DefaultBranch != "" {
				branchName = pDet.Project.DefaultBranch
			}
			for _, t := range pDet.DeployTargets {
				if t.IsActive {
					providerName = t.Provider
					if u, ok := t.Config["target_url"].(string); ok {
						targetURL = u
					}
					break
				}
			}
			if providerName == "docker_ssh" && targetURL == "" {
				var sshHost, sshUser string
				for _, ev := range pDet.EnvVars {
					if ev.Key == "DEPLOY_SSH_HOST" {
						sshHost = ev.Value
					} else if ev.Key == "DEPLOY_SSH_USER" {
						sshUser = ev.Value
					}
				}
				if sshHost != "" {
					if sshUser != "" {
						targetURL = sshUser + "@" + sshHost
					} else {
						targetURL = sshHost
					}
				}
			}
			for _, e := range pDet.Environments {
				if e.ID == dep.EnvironmentID {
					envKind = e.Kind
					break
				}
			}
		}
		if j, jerr := s.repo.CreateJob(r.Context(), domain.Job{
			OrganizationID: org.OrganizationID,
			ProjectID:      r.PathValue("id"),
			Kind:           "deploy",
			Title:          "部署发布 · " + dep.VersionTag,
			Payload: map[string]any{
				"deployment_id": dep.ID,
				"provider":      providerName,
				"version_tag":   dep.VersionTag,
				"environment":   envKind,
				"target_url":    targetURL,
				"branch_name":   branchName,
				"rollback_of":   body.RollbackOf,
			},
		}); jerr == nil {
			s.worker.Enqueue(r.Context(), j.ID)
		}
	}
	writeJSON(w, http.StatusCreated, dep, reqID)
	return nil
}

func (s *Server) handleGetOrgSettings(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	settings, err := s.repo.GetOrgSettings(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, settings, reqID)
	return nil
}

func (s *Server) handleUpdateOrgSettings(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var settings map[string]any
	if err := decodeJSON(r, &settings); err != nil {
		return err
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, settings); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, settings, reqID)
	return nil
}

func (s *Server) handleListLLMProviders(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListLLMProviders(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProviderType string `json:"provider_type"`
		DisplayName  string `json:"display_name"`
		BaseURL      string `json:"base_url"`
		DefaultModel string `json:"default_model"`
		APIKey       string `json:"api_key"`
		IsDefault    bool   `json:"is_default"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.DisplayName) == "" || strings.TrimSpace(body.DefaultModel) == "" {
		return apperr.Validation("渠道名称与默认模型不能为空", map[string]string{"display_name": "必填", "default_model": "必填"})
	}
	if body.ProviderType == "" {
		body.ProviderType = "openai_compat"
	}
	var secretID string
	if strings.TrimSpace(body.APIKey) != "" {
		meta, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "llm_byok", body.DisplayName+" Key", body.APIKey, nil)
		if err != nil {
			return err
		}
		secretID = meta.ID
	}
	created, err := s.repo.CreateLLMProvider(r.Context(), domain.OrgLLMProvider{
		OrganizationID: org.OrganizationID,
		ProviderType:   body.ProviderType,
		DisplayName:    body.DisplayName,
		BaseURL:        body.BaseURL,
		DefaultModel:   body.DefaultModel,
		SecretID:       secretID,
		IsDefault:      body.IsDefault,
		Enabled:        true,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleDeleteLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if err := s.repo.DeleteLLMProvider(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
	return nil
}

func (s *Server) handleTestLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProviderID   string `json:"provider_id"`
		ProviderType string `json:"provider_type"`
		BaseURL      string `json:"base_url"`
		DefaultModel string `json:"default_model"`
		APIKey       string `json:"api_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}

	pType := strings.TrimSpace(body.ProviderType)
	baseURL := strings.TrimSpace(body.BaseURL)
	model := strings.TrimSpace(body.DefaultModel)
	apiKey := strings.TrimSpace(body.APIKey)

	if pid := strings.TrimSpace(body.ProviderID); pid != "" {
		providers, err := s.repo.ListLLMProviders(r.Context(), org.OrganizationID)
		if err != nil {
			return err
		}
		var found *domain.OrgLLMProvider
		for i := range providers {
			if providers[i].ID == pid {
				found = &providers[i]
				break
			}
		}
		if found == nil {
			return apperr.NotFound("模型渠道不存在")
		}
		if pType == "" {
			pType = found.ProviderType
		}
		if baseURL == "" {
			baseURL = found.BaseURL
		}
		if model == "" {
			model = found.DefaultModel
		}
		if apiKey == "" && found.SecretID != "" && s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(r.Context(), org.OrganizationID, found.SecretID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
					apiKey = strings.TrimSpace(raw)
				}
			}
		}
	}

	if pType == "" {
		pType = "openai_compat"
	}
	if model == "" {
		return apperr.Validation("默认模型不能为空", map[string]string{"default_model": "必填"})
	}
	if apiKey == "" && !strings.Contains(strings.ToLower(baseURL), "localhost") && !strings.Contains(strings.ToLower(baseURL), "127.0.0.1") && !strings.Contains(strings.ToLower(baseURL), "host.docker.internal") {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": 0,
			"model":      model,
			"message":    "缺少 API Key，请先填写有效的 API Key 后再测试",
		}, reqID)
		return nil
	}

	// 容器内部访问宿主机 Ollama / 本地兼容网关时自动回退 host.docker.internal
	if strings.Contains(baseURL, "://localhost") || strings.Contains(baseURL, "://127.0.0.1") {
		baseURL = strings.Replace(strings.Replace(baseURL, "://localhost", "://host.docker.internal", 1), "://127.0.0.1", "://host.docker.internal", 1)
	}

	testCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := s.gateway.Chat(testCtx, llm.ChatRequest{
		ProviderType: pType,
		BaseURL:      baseURL,
		Model:        model,
		APIKey:       apiKey,
		IsBYOK:       true,
		Messages:     []llm.Message{{Role: "user", Content: "Reply with OK only."}},
	})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latency,
			"model":      model,
			"message":    "连接失败: " + err.Error(),
		}, reqID)
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"model":      model,
		"reply":      strings.TrimSpace(resp.Content),
		"message":    fmt.Sprintf("模型 %s 连通成功（耗时 %dms）", model, latency),
	}, reqID)
	return nil
}

func (s *Server) handleAIAssist(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Prompt    string        `json:"prompt"`
		ProjectID string        `json:"project_id"`
		History   []llm.Message `json:"history"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return apperr.Validation("请输入对话内容", map[string]string{"prompt": "必填"})
	}

	out, err := s.runAIAssistant(r.Context(), org, body.ProjectID, body.Prompt, body.History, nil)
	if err != nil {
		return apperr.BadRequest("LLM_ERROR", err.Error())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reply":        out.Reply,
		"provider":     out.Provider,
		"model":        out.Model,
		"token_input":  out.TokenInput,
		"token_output": out.TokenOutput,
		"mutated":      out.Mutated,
	}, reqID)
	return nil
}

func (s *Server) handleAIAssistStream(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	var body struct {
		Prompt    string        `json:"prompt"`
		ProjectID string        `json:"project_id"`
		History   []llm.Message `json:"history"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Prompt) == "" {
		return apperr.Validation("请输入对话内容", map[string]string{"prompt": "必填"})
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	rc := http.NewResponseController(w)
	sendSSE := func(event string, payload any) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		_ = rc.Flush()
	}

	out, err := s.runAIAssistant(r.Context(), org, body.ProjectID, body.Prompt, body.History, func(kind, text string) {
		if text != "" {
			sendSSE("delta", map[string]string{"kind": kind, "text": text})
		}
	})
	if err != nil {
		sendSSE("error", map[string]string{"message": err.Error()})
		return nil
	}
	sendSSE("done", map[string]any{
		"provider":     out.Provider,
		"model":        out.Model,
		"token_input":  out.TokenInput,
		"token_output": out.TokenOutput,
		"mutated":      out.Mutated,
	})
	return nil
}

func (s *Server) handleListSecrets(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListSecrets(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateSecret(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProjectID string `json:"project_id"`
		Scope     string `json:"scope"`
		Kind      string `json:"kind"`
		Name      string `json:"name"`
		Value     string `json:"value"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Scope == "" {
		body.Scope = "org"
	}
	if body.Kind == "" {
		body.Kind = "env_secret"
	}
	meta, err := s.authSvc.StoreSecret(r.Context(), org, body.ProjectID, body.Scope, body.Kind, body.Name, body.Value, nil)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, meta, reqID)
	return nil
}

func (s *Server) handleListMembers(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	members, err := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, members, reqID)
	return nil
}

func (s *Server) handleGetLedger(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	bal, items, err := s.billSvc.ListLedger(r.Context(), org.OrganizationID, 50)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"balance_micros": bal, "entries": items}, reqID)
	return nil
}

func (s *Server) handleTopUp(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Credits int64 `json:"credits"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Credits <= 0 {
		body.Credits = 5000
	}
	entry, err := s.billSvc.TopUpCredits(r.Context(), org.OrganizationID, org.UserID, body.Credits, "topup:"+db.NewUUIDv7())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, entry, reqID)
	return nil
}

func (s *Server) handlePreviewRoute(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rest := r.PathValue("rest")
	// 无尾斜杠访问根路径时重定向加斜杠，确保 HTML 内相对路径 JS/CSS 正确解析。
	if rest == "" && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	if s.preview != nil && s.preview.ServeByKey(w, r, id, "/"+rest) {
		return
	}
	// 容器重启或内存路由表为空时，按需从需求分支拉取真实静态页面并注册预览。
	if s.preview != nil && s.hydrateStaticPreview(r.Context(), r, id) {
		if s.preview.ServeByKey(w, r, id, "/"+rest) {
			return
		}
	}
	s.handlePreviewNotReady(w, id)
}

func (s *Server) hydrateStaticPreview(ctx context.Context, r *http.Request, reqID string) bool {
	org, err := s.authSvc.ResolveRequest(ctx, r)
	if err != nil {
		return false
	}
	reqDet, err := s.repo.GetRequirementDetail(ctx, org.OrganizationID, reqID)
	if err != nil {
		return false
	}
	projDet, err := s.repo.GetProjectDetail(ctx, org.OrganizationID, reqDet.Requirement.ProjectID)
	if err != nil {
		return false
	}
	previewDir := filepath.Join("/tmp/matrix-sandboxes", "preview-"+reqID)
	findStatic := func(base string) string {
		for _, sub := range []string{"dist", "build", "public", "."} {
			cand := filepath.Join(base, sub)
			if info, serr := os.Stat(filepath.Join(cand, "index.html")); serr == nil && !info.IsDir() {
				return cand
			}
		}
		return ""
	}
	if dir := findStatic(previewDir); dir != "" {
		s.preview.RegisterStaticDir(reqID, dir)
		return true
	}

	token := ""
	if s.cipher != nil {
		if secrets, serr := s.repo.ListSecrets(ctx, org.OrganizationID); serr == nil {
			for _, sec := range secrets {
				if sec.ProjectID == projDet.Project.ID && sec.Kind == "git_credential" {
					if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, org.OrganizationID, sec.ID); gerr == nil {
						if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
							token = strings.TrimSpace(raw)
							break
						}
					}
				}
			}
		}
	}

	_ = os.RemoveAll(previewDir)
	branch := reqDet.Requirement.BranchName
	if branch == "" {
		branch = projDet.Project.DefaultBranch
	}
	cloneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	gitClient := gitops.NewClient()
	primaryRepo, hasRepo := projDet.Project.PrimaryRepository()
	if !hasRepo || primaryRepo.RepoURL == "" {
		return false
	}
	if err := gitClient.Clone(cloneCtx, primaryRepo.RepoURL, branch, previewDir, token); err != nil {
		if err2 := gitClient.Clone(cloneCtx, primaryRepo.RepoURL, projDet.Project.DefaultBranch, previewDir, token); err2 != nil {
			return false
		}
	}
	if dir := findStatic(previewDir); dir != "" {
		s.preview.RegisterStaticDir(reqID, dir)
		return true
	}
	return false
}

func (s *Server) handleHostedAppRoute(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	rest := r.PathValue("rest")
	if rest == "" && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	key := "app:" + slug
	if s.preview != nil && s.preview.ServeByKey(w, r, key, "/"+rest) {
		return
	}
	// 容器重启后自动从持久化卷恢复已发布的静态应用目录。
	liveDir := filepath.Join("/tmp/matrix-sandboxes", "live", slug)
	if info, err := os.Stat(filepath.Join(liveDir, "index.html")); err == nil && !info.IsDir() {
		if s.preview != nil {
			s.preview.RegisterStaticDir(key, liveDir)
			if s.preview.ServeByKey(w, r, key, "/"+rest) {
				return
			}
		}
	}
	s.handlePreviewNotReady(w, "app/"+slug)
}

func (s *Server) handlePreviewNotReady(w http.ResponseWriter, reqID string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>预览未就绪</title>
<style>body{font-family:Inter,system-ui,sans-serif;margin:0;background:#f7f7fa;color:#18181b;display:grid;place-items:center;min-height:100vh}
.card{background:#fff;border:1px solid #ececf0;border-radius:14px;padding:28px 32px;max-width:440px;text-align:center;box-shadow:0 4px 16px rgba(16,24,40,.06)}
h1{font-size:16px;margin:0 0 8px}p{font-size:13px;color:#71717a;margin:0;line-height:1.6}code{font-family:monospace;font-size:11px;color:#4f46e5}</style></head>
<body><div class="card"><h1>实时预览尚未就绪</h1><p>当前需求 <code>%s</code> 暂无运行中的预览服务或已推送的静态页面（<code>index.html</code>），请等待 AI 编码完成并推送分支后刷新。</p></div></body></html>`, reqID)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if s.spaFS == nil {
		http.NotFound(w, r)
		return
	}
	sub, err := fs.Sub(s.spaFS, "dist")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	if _, err := fs.Stat(sub, path); err != nil {
		path = "index.html"
	}
	http.ServeFileFS(w, r, sub, path)
}

type authedHandler func(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error
type appHandler func(w http.ResponseWriter, r *http.Request, reqID string) error

func (s *Server) wrap(fn appHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := db.NewUUIDv7()
		if err := fn(w, r, reqID); err != nil {
			s.writeError(w, r, err, reqID)
		}
	}
}

func (s *Server) requireAuth(fn authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		reqID := db.NewUUIDv7()
		org, err := s.authSvc.ResolveRequest(r.Context(), r)
		if err != nil {
			// 本地无 Cookie 开发预览时自动回退至默认演示组织（生产环境需显式登录）。
			if s.cfg.DatabaseURL == "" && r.Header.Get("X-Require-Auth") != "1" {
				org = &auth.OrgContext{
					UserID:         "01940000-0000-7000-8000-000000000001",
					Email:          "yaoji@acme.dev",
					DisplayName:    "yaoji",
					OrganizationID: "01940000-0000-7000-8000-000000000010",
					OrgName:        "Acme Cloud Labs",
					Role:           "owner",
				}
			} else {
				s.writeError(w, r, err, reqID)
				return
			}
		}
		ctx := auth.WithOrgContext(r.Context(), org)
		if err := fn(w, r.WithContext(ctx), org, reqID); err != nil {
			s.writeError(w, r, err, reqID)
		}
	}
}

func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error, reqID string) {
	if appErr, ok := apperr.AsAppError(err); ok {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(appErr.HTTPStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"code":       appErr.Code,
				"message":    appErr.Message,
				"details":    appErr.Details,
				"request_id": reqID,
			},
		})
		return
	}
	s.logger.ErrorContext(r.Context(), "未处理的服务端错误", "request_id", reqID, "error", err)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":       "INTERNAL_ERROR",
			"message":    "系统繁忙，请稍后重试",
			"request_id": reqID,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, data any, reqID string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"data": data,
		"meta": map[string]any{"request_id": reqID},
	})
}

func decodeJSON(r *http.Request, dst any) error {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		return apperr.BadRequest("INVALID_JSON", "请求体 JSON 格式错误")
	}
	return nil
}

func setSessionCookie(w http.ResponseWriter, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
}

func formatProjectReposSummary(repos []domain.ProjectRepository) string {
	if len(repos) == 0 {
		return "未绑定仓库"
	}
	parts := make([]string, 0, len(repos))
	for _, r := range repos {
		parts = append(parts, fmt.Sprintf("%s/ -> %s", r.MountPath, r.RepoURL))
	}
	return strings.Join(parts, "; ")
}
