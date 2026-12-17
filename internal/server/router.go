// Package server 提供 Matrix 控制面全部 REST API、SSE 实时日志流、健康检查端点与嵌入式 SPA 路由。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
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
	"matrix/internal/llm"
	"matrix/internal/preview"
	"matrix/internal/store"
	"matrix/internal/worker"
)

// Server 封装 HTTP 路由与所有领域服务依赖。
type Server struct {
	cfg       config.Config
	logger    *slog.Logger
	repo      store.Repository
	authSvc   *auth.Service
	billSvc   *billing.Service
	preview   *preview.Proxy
	deploy    deploy.Provider
	deployers *deploy.Registry
	gateway   *llm.Gateway
	cipher    *crypto.Cipher
	worker    *worker.Worker
	spaFS     fs.FS
	mux       *http.ServeMux
}

// New 创建并注册完整 HTTP 路由表。
func New(
	cfg config.Config,
	logger *slog.Logger,
	repo store.Repository,
	authSvc *auth.Service,
	billSvc *billing.Service,
	px *preview.Proxy,
	dep deploy.Provider,
	spaFS fs.FS,
) *Server {
	s := &Server{
		cfg:     cfg,
		logger:  logger,
		repo:    repo,
		authSvc: authSvc,
		billSvc: billSvc,
		preview: px,
		deploy:  dep,
		gateway: llm.NewGateway(),
		spaFS:   spaFS,
		mux:     http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// AttachRuntime 注入后台异步流水线 Worker、部署注册表、LLM 网关与密钥加密器。
func (s *Server) AttachRuntime(w *worker.Worker, reg *deploy.Registry, gw *llm.Gateway, c *crypto.Cipher) {
	s.worker = w
	s.deployers = reg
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
	// 健康检查（供独立 cmd/deployer 蓝绿守卫探活）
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
	s.mux.HandleFunc("GET /api/v1/projects/{id}", s.requireAuth(s.handleGetProject))
	s.mux.HandleFunc("PATCH /api/v1/projects/{id}", s.requireAuth(s.handleUpdateProject))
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

	// 部署中心
	s.mux.HandleFunc("GET /api/v1/projects/{id}/deployments", s.requireAuth(s.handleListDeployments))
	s.mux.HandleFunc("POST /api/v1/projects/{id}/deployments", s.requireAuth(s.handleTriggerDeployment))

	// 组织设置、BYOK、密钥库与 Credits 账本
	s.mux.HandleFunc("GET /api/v1/org/settings", s.requireAuth(s.handleGetOrgSettings))
	s.mux.HandleFunc("PATCH /api/v1/org/settings", s.requireAuth(s.handleUpdateOrgSettings))
	s.mux.HandleFunc("GET /api/v1/org/llm-providers", s.requireAuth(s.handleListLLMProviders))
	s.mux.HandleFunc("POST /api/v1/org/llm-providers", s.requireAuth(s.handleCreateLLMProvider))
	s.mux.HandleFunc("DELETE /api/v1/org/llm-providers/{id}", s.requireAuth(s.handleDeleteLLMProvider))
	s.mux.HandleFunc("GET /api/v1/org/secrets", s.requireAuth(s.handleListSecrets))
	s.mux.HandleFunc("POST /api/v1/org/secrets", s.requireAuth(s.handleCreateSecret))
	s.mux.HandleFunc("GET /api/v1/org/members", s.requireAuth(s.handleListMembers))
	s.mux.HandleFunc("GET /api/v1/org/ledger", s.requireAuth(s.handleGetLedger))
	s.mux.HandleFunc("POST /api/v1/org/credits/topup", s.requireAuth(s.handleTopUp))

	// AI 研发助手实时对话端点
	s.mux.HandleFunc("POST /api/v1/ai/assist", s.requireAuth(s.handleAIAssist))

	// 模拟隔离预览示例页（第一阶段无 Docker 时用于验收预览窗格展示）
	s.mux.HandleFunc("GET /preview/{id}", s.handleSimulatedPreview)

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

func (s *Server) handleTestRepo(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	var body struct {
		RepoURL string `json:"repo_url"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	repoURL := strings.TrimSpace(body.RepoURL)
	if repoURL == "" {
		return apperr.Validation("仓库地址不能为空", map[string]string{"repo_url": "必填"})
	}

	probeCtx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "git", "ls-remote", "--heads", repoURL)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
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
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":      true,
		"default_branch": defaultBranch,
		"message":        fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支", lines),
		"tech_stack":     []string{"Go 1.27", "Lit 3", "PostgreSQL"},
		"install_cmd":    "npm --prefix web ci && go mod download",
		"build_cmd":      "npm --prefix web run build && go build ./...",
		"test_cmd":       "go test ./...",
		"start_cmd":      "./bin/app --addr :8080",
		"app_port":       8080,
		"health_path":    "/api/health",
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
		Name           string   `json:"name"`
		Slug           string   `json:"slug"`
		Description    string   `json:"description"`
		AvatarColor    string   `json:"avatar_color"`
		RepoProvider   string   `json:"repo_provider"`
		RepoURL        string   `json:"repo_url"`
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
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	repoURL := strings.TrimSpace(body.RepoURL)
	if repoURL == "" {
		return apperr.Validation("仓库地址不能为空", map[string]string{"repo_url": "必填"})
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = deriveProjectNameFromRepo(repoURL)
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
	if repoAuthType == "" {
		repoAuthType = "public"
	}
	created, err := s.repo.CreateProject(r.Context(), domain.Project{
		OrganizationID: org.OrganizationID,
		Slug:           body.Slug,
		Name:           name,
		Description:    body.Description,
		AvatarColor:    body.AvatarColor,
		RepoProvider:   repoProvider,
		RepoURL:        repoURL,
		RepoAuthType:   repoAuthType,
		TechStack:      body.TechStack,
		InstallCmd:     body.InstallCmd,
		BuildCmd:       body.BuildCmd,
		TestCmd:        body.TestCmd,
		StartCmd:       body.StartCmd,
		AppPort:        body.AppPort,
		HealthPath:     body.HealthPath,
		DefaultBranch:  defaultBranch,
		BranchPrefix:   "matrix/req-",
		AgentMode:      "builtin",
	}, nil, nil, nil)
	if err != nil {
		return err
	}

	// 可选：加密保存仓库凭证
	if cred := strings.TrimSpace(body.RepoCredential); cred != "" {
		_, _ = s.authSvc.StoreSecret(r.Context(), org, created.ID, "project", "git_token", "GIT_CRED_"+created.Slug, cred, nil)
	}

	// 可选：设置部署目标（本平台资源或外部 SSH）
	dp := strings.TrimSpace(body.DeployProvider)
	if dp == "deployer_bluegreen" || dp == "docker_local" || dp == "docker_ssh" {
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
		if mode != "external" {
			mode = "platform"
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
		if mode == "external" && strings.TrimSpace(res.ExternalURL) != "" && strings.TrimSpace(res.EnvInjectKey) != "" {
			_, _ = s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            strings.TrimSpace(res.EnvInjectKey),
				Value:          strings.TrimSpace(res.ExternalURL),
				IsSecret:       true,
			})
		}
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
	updated, err := s.repo.UpdateProject(r.Context(), org.OrganizationID, r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, updated, reqID)
	return nil
}

func (s *Server) handleCreateResource(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body domain.ProjectResource
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.OrganizationID = org.OrganizationID
	body.ProjectID = r.PathValue("id")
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
	if body.Provider != "deployer_bluegreen" && body.Provider != "docker_local" && body.Provider != "docker_ssh" {
		return apperr.BadRequest("INVALID_DEPLOY_PROVIDER", "不支持的部署目标类型")
	}
	if err := s.repo.UpdateDeployTarget(r.Context(), org.OrganizationID, r.PathValue("id"), body.Provider); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"provider": body.Provider}, reqID)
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
	if s.worker != nil {
		providerName := "deployer_bluegreen"
		envKind := "production"
		targetURL := ""
		if pDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id")); perr == nil {
			for _, t := range pDet.DeployTargets {
				if t.IsActive {
					providerName = t.Provider
					if u, ok := t.Config["target_url"].(string); ok {
						targetURL = u
					}
					break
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

	req := llm.ChatRequest{ProviderType: "mock", Model: "matrix-assistant"}
	if providers, err := s.repo.ListLLMProviders(r.Context(), org.OrganizationID); err == nil {
		for _, p := range providers {
			if p.Enabled && p.IsDefault && p.SecretID != "" && s.cipher != nil {
				if ct, nonce, err := s.repo.GetEncryptedSecret(r.Context(), org.OrganizationID, p.SecretID); err == nil {
					if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && raw != "" {
						req = llm.ChatRequest{
							ProviderType: p.ProviderType,
							BaseURL:      p.BaseURL,
							Model:        p.DefaultModel,
							APIKey:       raw,
							IsBYOK:       true,
						}
					}
				}
				break
			}
		}
	}

	sysPrompt := "你是 Matrix AI Web 应用研发平台助手，协助用户拆解需求验收标准、定位测试门禁报错与制定蓝绿发布方案，回答精炼专业。"
	if body.ProjectID != "" {
		if det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, body.ProjectID); err == nil {
			sysPrompt += fmt.Sprintf("\n当前项目：%s（仓库：%s，技术栈：%v）", det.Project.Name, det.Project.RepoURL, det.Project.TechStack)
		}
	}
	msgs := append([]llm.Message{{Role: "system", Content: sysPrompt}}, body.History...)
	msgs = append(msgs, llm.Message{Role: "user", Content: body.Prompt})
	req.Messages = msgs

	resp, err := s.gateway.Chat(r.Context(), req)
	if err != nil {
		return apperr.BadRequest("LLM_ERROR", err.Error())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reply":        resp.Content,
		"provider":     req.ProviderType,
		"model":        req.Model,
		"token_input":  resp.TokenInput,
		"token_output": resp.TokenOutput,
	}, reqID)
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

func (s *Server) handleSimulatedPreview(w http.ResponseWriter, r *http.Request) {
	reqID := r.PathValue("id")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>预览环境</title>
<style>body{font-family:system-ui,sans-serif;margin:0;padding:24px;background:#f7f7fa;color:#18181b}.card{max-width:340px;margin:16px auto;background:#fff;border:1px solid #ececf0;border-radius:16px;padding:22px;box-shadow:0 6px 20px rgba(16,24,40,.06)}input{width:100%%;box-sizing:border-box;padding:10px 12px;border-radius:8px;border:1px solid #e4e4e7;margin-top:10px}button{width:100%%;margin-top:14px;padding:10px;border:0;border-radius:8px;background:#f97316;color:#fff;font-weight:600;cursor:pointer}</style>
</head><body><div class="card"><div style="font-size:12px;color:#71717a;font-family:monospace">预览实例 · %s</div>
<h2 style="margin:8px 0 4px">欢迎来到 ACME 商城</h2><p style="margin:0;font-size:12px;color:#71717a">未注册手机号验证后将自动创建账号</p>
<input value="+86 138 0013 8000" /><input value="4 8 2 _" /><button onclick="this.textContent='登录成功 ✓'">登录</button></div></body></html>`, reqID)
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
