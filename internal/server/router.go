// Package server 提供控制面全部 REST API、SSE 实时日志流、健康检查端点与嵌入式 SPA 路由。
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/config"
	"pine/internal/crypto"
	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/antigravity"
	"pine/internal/eventbus"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/mail"
	"pine/internal/monitor"
	"pine/internal/notify"
	"pine/internal/preview"
	"pine/internal/store"
	"pine/internal/tokens"
	"pine/internal/worker"
)

type cachedDomainEntry struct {
	proj      domain.Project
	found     bool
	expiresAt time.Time
}

// Server 封装 HTTP 路由与所有领域服务依赖。
type Server struct {
	cfg            config.Config
	logger         *slog.Logger
	repo           store.Repository
	authSvc        *auth.Service
	tokenSvc       *tokens.Service
	preview        *preview.Proxy
	gateway        *llm.Gateway
	cipher         *crypto.Cipher
	git            *gitops.Client
	worker         *worker.Worker
	notifier       *notify.Service
	bus            *eventbus.Bus
	spaFS          fs.FS
	engine         *gin.Engine
	authz          *authz.Service
	mailer         mail.Sender
	orgLimiter     *orgRateLimiter
	codexRefresher *llm.CodexTokenRefresher
	agOAuth        *antigravity.OAuthManager
	engineProber   *engine.VersionProber
	monitor        *monitor.Service
	controlHost    string
	domainMu       sync.RWMutex
	domainCache    map[string]cachedDomainEntry
}

// New 创建并注册完整 HTTP 路由表。
func New(
	cfg config.Config,
	logger *slog.Logger,
	repo store.Repository,
	authSvc *auth.Service,
	tokenSvc *tokens.Service,
	px *preview.Proxy,
	spaFS fs.FS,
) (*Server, error) {
	if px != nil && repo != nil {
		// 注入预览路由持久化仓储，保证控制面与 Worker 注册的路由在重启与多副本下可恢复。
		px.SetRouteStore(repo)
	}
	var controlHost string
	if u, perr := url.Parse(strings.TrimSpace(cfg.PublicBaseURL)); perr == nil {
		controlHost = strings.ToLower(strings.TrimSpace(u.Hostname()))
	}
	s := &Server{
		cfg:            cfg,
		logger:         logger,
		repo:           repo,
		authSvc:        authSvc,
		tokenSvc:       tokenSvc,
		preview:        px,
		gateway:        llm.NewGateway(),
		git:            gitops.NewClient(),
		notifier:       notify.NewService(repo, logger),
		spaFS:          spaFS,
		mailer:         mail.New(cfg, logger),
		orgLimiter:     newOrgRateLimiter(),
		codexRefresher: llm.NewCodexTokenRefresher(),
		agOAuth:        antigravity.NewOAuthManager(),
		engineProber:   engine.NewVersionProber(cfg.SandboxDriver),
		controlHost:    controlHost,
		domainCache:    make(map[string]cachedDomainEntry),
	}
	az, err := authz.NewService(context.Background(), repo)
	if err != nil {
		return nil, fmt.Errorf("初始化权限服务失败: %w", err)
	}
	s.authz = az
	s.engine = newGinEngine(s)
	s.registerRoutes()
	return s, nil
}

// SetMailer 替换事务邮件发送器（供测试注入捕获实现）。
func (s *Server) SetMailer(m mail.Sender) {
	if m != nil {
		s.mailer = m
	}
}

// AttachRuntime 注入后台异步流水线 Worker、LLM 网关与密钥加密器。
func (s *Server) AttachRuntime(w *worker.Worker, gw *llm.Gateway, c *crypto.Cipher) {
	s.worker = w
	if w != nil && w.Git() != nil {
		s.git = w.Git()
	}
	if gw != nil {
		s.gateway = gw
	}
	s.cipher = c
}

// gitClient 返回与后台 Worker 共用的 Git 客户端实例，确保同一进程内按仓库串行化锁生效。
func (s *Server) gitClient() *gitops.Client {
	if s.git == nil {
		s.git = gitops.NewClient()
	}
	return s.git
}

// SetEventBus 注入实时领域事件总线，供组织级概览流与单任务详情流统一订阅。
func (s *Server) SetEventBus(bus *eventbus.Bus) {
	s.bus = bus
}

// SetMonitor 注入服务器与容器资源监控服务，供系统管理员控制台接口使用。
func (s *Server) SetMonitor(m *monitor.Service) {
	s.monitor = m
}

// Handler 返回支持泛域名预览隔离、独立托管应用域名、自定义域名与主控制面路由的根处理器。
// 命中隔离域名的请求不会落入 s.engine 控制面，从根源阻断托管应用访问控制台 API 与会话 Cookie。
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.preview != nil {
			if _, isPreview := s.preview.ExtractSandboxID(r.Host); isPreview {
				s.preview.ServeHTTP(w, r)
				return
			}
		}
		if slug, ok := s.extractHostedAppSlug(r.Host); ok {
			s.handleIsolatedHostedAppBySlug(w, r, slug)
			return
		}
		if proj, ok := s.resolveCustomDomainProject(r.Context(), r.Host); ok {
			s.serveHostedApp(w, r, proj, r.URL.Path, true)
			return
		}
		s.engine.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes() {
	// 健康检查与认证入口（平台统一由管理员开户，不开放公开自助注册）
	s.raw("GET /api/health", s.handleHealth)
	s.public("POST /api/v1/auth/login", s.handleLogin)
	s.public("POST /api/v1/auth/logout", s.handleLogout)
	s.public("POST /api/v1/auth/password/forgot", s.handleForgotPassword)
	s.public("POST /api/v1/auth/password/reset", s.handleResetPassword)
	s.authOnly("GET /api/v1/auth/me", s.handleMe)
	s.authOnly("POST /api/v1/auth/password/change", s.handleChangePassword)
	s.authOnly("PATCH /api/v1/auth/profile", s.handleUpdateProfile)

	// 工作台与实时领域事件订阅流
	s.api("GET /api/v1/dashboard", authz.PermProjectRead, s.handleDashboard)
	s.api("GET /api/v1/events/live", authz.PermProjectRead, s.handleLiveEventsSSE)

	// 项目与资源
	s.api("GET /api/v1/projects", authz.PermProjectRead, s.handleListProjects)
	s.api("POST /api/v1/projects", authz.PermProjectWrite, s.handleCreateProject)
	s.api("POST /api/v1/projects/test-repo", authz.PermProjectWrite, s.handleTestRepo)
	s.api("POST /api/v1/projects/test-ssh", authz.PermProjectWrite, s.handleTestSSH)
	s.api("GET /api/v1/projects/{id}", authz.PermProjectRead, s.handleGetProject)
	s.api("PATCH /api/v1/projects/{id}", authz.PermProjectWrite, s.handleUpdateProject)
	s.api("POST /api/v1/projects/{id}/repositories", authz.PermProjectManage, s.handleAddProjectRepository)
	s.api("PUT /api/v1/projects/{id}/repositories", authz.PermProjectManage, s.handleReplaceProjectRepositories)
	s.api("DELETE /api/v1/projects/{id}/repositories/{repoId}", authz.PermProjectManage, s.handleDeleteProjectRepository)
	s.api("POST /api/v1/projects/{id}/resources", authz.PermProjectManage, s.handleCreateResource)
	s.api("GET /api/v1/projects/{id}/deploy-script", authz.PermProjectRead, s.handleGetDeployScript)
	s.api("PUT /api/v1/projects/{id}/deploy-script", authz.PermProjectManage, s.handleUpsertDeployScript)
	s.api("DELETE /api/v1/projects/{id}/deploy-script", authz.PermProjectManage, s.handleDeleteDeployScript)
	s.api("POST /api/v1/projects/{id}/env-vars", authz.PermProjectManage, s.handleCreateEnvVar)
	s.api("DELETE /api/v1/projects/{id}/env-vars/{envId}", authz.PermProjectManage, s.handleDeleteEnvVar)
	s.api("PUT /api/v1/projects/{id}/deploy-target", authz.PermProjectManage, s.handleUpdateDeployTarget)

	// 需求与验收
	s.api("GET /api/v1/projects/{id}/requirements", authz.PermProjectRead, s.handleListRequirements)
	s.api("POST /api/v1/projects/{id}/requirements", authz.PermProjectWrite, s.handleCreateRequirement)
	s.api("GET /api/v1/requirements/{id}", authz.PermProjectRead, s.handleGetRequirement)
	// 验收通过与上线状态在处理器内按 requirement:accept / project:deploy 做细分校验。
	s.api("POST /api/v1/requirements/{id}/transition", authz.PermProjectWrite, s.handleTransitionRequirement)

	// 任务中心
	s.api("GET /api/v1/jobs", authz.PermProjectRead, s.handleListJobs)
	s.api("GET /api/v1/jobs/{id}", authz.PermProjectRead, s.handleGetJob)
	s.api("POST /api/v1/jobs/{id}/cancel", authz.PermProjectWrite, s.handleCancelJob)
	s.api("GET /api/v1/jobs/{id}/events", authz.PermProjectRead, s.handleJobSSE)

	// AI 代理会话
	s.api("GET /api/v1/agent-sessions/by-scope", authz.PermProjectRead, s.handleGetAgentSessionByScope)
	s.api("GET /api/v1/agent-sessions/{id}", authz.PermProjectRead, s.handleGetAgentSession)
	s.api("POST /api/v1/agent-sessions/{id}/approve-plan", authz.PermProjectWrite, s.handleApproveAgentPlan)
	s.api("POST /api/v1/agent-sessions/{id}/revise-plan", authz.PermProjectWrite, s.handleReviseAgentPlan)
	s.api("POST /api/v1/agent-sessions/{id}/answer", authz.PermProjectWrite, s.handleAnswerAgentQuestion)
	s.api("POST /api/v1/agent-sessions/{id}/steer", authz.PermProjectWrite, s.handleSteerAgentSession)
	s.api("POST /api/v1/agent-sessions/{id}/stop", authz.PermProjectWrite, s.handleStopAgentSession)

	// 部署中心
	s.api("GET /api/v1/projects/{id}/deployments", authz.PermProjectRead, s.handleListDeployments)
	s.api("POST /api/v1/projects/{id}/deployments", authz.PermProjectDeploy, s.handleTriggerDeployment)

	// 组织设置、LLM 提供商与密钥
	s.api("GET /api/v1/org/settings", authz.PermMemberRead, s.handleGetOrgSettings)
	s.api("PATCH /api/v1/org/settings", authz.PermOrgManage, s.handleUpdateOrgSettings)
	s.api("GET /api/v1/org/llm-providers", authz.PermMemberRead, s.handleListLLMProviders)
	s.api("POST /api/v1/org/llm-providers", authz.PermOrgManage, s.handleCreateLLMProvider)
	s.api("PATCH /api/v1/org/llm-providers/{id}", authz.PermOrgManage, s.handleUpdateLLMProvider)
	s.api("POST /api/v1/org/llm-providers/test", authz.PermOrgManage, s.handleTestLLMProvider)
	s.api("POST /api/v1/org/llm-providers/models", authz.PermOrgManage, s.handleListLLMProviderModels)
	s.api("DELETE /api/v1/org/llm-providers/{id}", authz.PermOrgManage, s.handleDeleteLLMProvider)
	s.api("GET /api/v1/org/ai-engines/status", authz.PermMemberRead, s.handleGetAIEnginesStatus)
	s.api("POST /api/v1/org/ai-engines/{engine}/install", authz.PermOrgManage, s.handleInstallAIEngineCLI)
	s.api("POST /api/v1/org/ai-engines/codex/device/start", authz.PermOrgManage, s.handleCodexEngineDeviceStart)
	s.api("POST /api/v1/org/ai-engines/codex/device/poll", authz.PermOrgManage, s.handleCodexEngineDevicePoll)
	s.api("POST /api/v1/org/ai-engines/codex/credentials", authz.PermOrgManage, s.handleSaveCodexEngineCredentials)
	s.api("POST /api/v1/org/ai-engines/antigravity/oauth/start", authz.PermOrgManage, s.handleAntigravityOAuthStart)
	s.api("POST /api/v1/org/ai-engines/antigravity/oauth/complete", authz.PermOrgManage, s.handleAntigravityOAuthComplete)
	s.api("POST /api/v1/org/ai-engines/antigravity/oauth/cancel", authz.PermOrgManage, s.handleAntigravityOAuthCancel)
	s.api("POST /api/v1/org/ai-engines/antigravity/credentials", authz.PermOrgManage, s.handleSaveAntigravityEngineCredentials)
	s.api("POST /api/v1/org/ai-engines/codebuddy/credentials", authz.PermOrgManage, s.handleSaveCodeBuddyEngineCredentials)
	s.api("POST /api/v1/org/ai-engines/cursor/credentials", authz.PermOrgManage, s.handleSaveCursorEngineCredentials)
	s.api("DELETE /api/v1/org/ai-engines/{engine}/credentials", authz.PermOrgManage, s.handleDeleteAIEngineCredentials)
	s.api("GET /api/v1/org/secrets", authz.PermSecretManage, s.handleListSecrets)
	s.api("GET /api/v1/org/secrets/shared", authz.PermProjectManage, s.handleListSharedOrgSecrets)
	s.api("POST /api/v1/org/secrets", authz.PermSecretManage, s.handleCreateSecret)
	s.api("DELETE /api/v1/org/secrets/{id}", authz.PermSecretManage, s.handleDeleteSecret)
	s.api("GET /api/v1/org/members", authz.PermMemberRead, s.handleListMembers)
	s.api("GET /api/v1/tokens/summary", authz.PermTokenStatsRead, s.handleGetTokenSummary)

	// 模块路由
	s.registerRequirementCollabRoutes()
	s.registerProjectGovernanceAndPRRoutes()
	s.registerStyleRoutes()
	s.registerAdminRoutes()

	// 预览与公开访问
	s.api("GET /preview/{id}", authz.PermProjectRead, s.handlePreviewRouteAuth)
	s.api("GET /preview/{id}/{rest...}", authz.PermProjectRead, s.handlePreviewRouteAuth)
	s.rawAny("/apps/{slug}", s.handleHostedAppRoute)
	s.rawAny("/apps/{slug}/{rest...}", s.handleHostedAppRoute)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":     "ok",
		"version":    s.cfg.Version,
		"slot":       s.cfg.Slot,
		"go_version": runtime.Version(),
		"db":         "postgres",
	}, "")
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request, reqID string) error {
	var body struct {
		Email          string `json:"email"`
		Password       string `json:"password"`
		OrganizationID string `json:"organization_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	orgCtx, rawToken, options, err := s.authSvc.Login(r.Context(), body.Email, body.Password, body.OrganizationID, r.UserAgent(), clientIP(r))
	if err != nil {
		return err
	}
	if len(options) > 0 {
		// 账号属于多个组织：先验证密码，再由登录页选择本次进入的组织（不创建会话）。
		writeJSON(w, http.StatusOK, map[string]any{
			"requires_org_selection": true,
			"organizations":          options,
		}, reqID)
		return nil
	}
	setSessionCookie(w, r, rawToken)
	writeJSON(w, http.StatusOK, orgCtx, reqID)
	return nil
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request, reqID string) error {
	// 先吊销服务端会话记录，再清理浏览器 Cookie，确保旧令牌立即失效而非仅前端隐藏。
	if err := s.authSvc.Logout(r.Context(), r); err != nil {
		s.logger.WarnContext(r.Context(), "吊销会话失败", "error", err)
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	// 返回当前角色在当前组织内生效的权限列表、策略版本与托管应用基础域名；前端只据此控制界面显隐与拼接访问链接。
	out := *org
	out.Permissions = s.authz.PermissionsForOrg(org.Role, org.OrganizationID)
	out.AuthzVersion = s.authz.Version()
	out.AppBaseDomain = s.cfg.AppBaseDomain
	writeJSON(w, http.StatusOK, &out, reqID)
	return nil
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	sum, err := s.repo.GetDashboard(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sum, reqID)
	return nil
}

type authedHandler func(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error
type appHandler func(w http.ResponseWriter, r *http.Request, reqID string) error

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

// clientIP 提取客户端主机地址（去除端口），用于登录失败限流分桶。
func clientIP(r *http.Request) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return host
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

const maxJSONBodyBytes = 16 << 20 // 单次 JSON 请求体上限 16 MiB（兼顾多模态附件上传并防止 OOM DoS）

func decodeJSON(r *http.Request, dst any) error {
	limited := http.MaxBytesReader(nil, r.Body, maxJSONBodyBytes)
	if err := json.NewDecoder(limited).Decode(dst); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			return apperr.New(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "请求体体积超过上限（16MB）")
		}
		return apperr.BadRequest("INVALID_JSON", "请求体 JSON 格式错误")
	}
	return nil
}

// isHTTPSRequest 判断请求是否经 HTTPS（或反向代理 HTTPS 终结）到达，用于决定 Cookie 的 Secure 属性。
func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    rawToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
	// CSRF 双提交 Cookie：由前端读取后写入 X-CSRF-Token 请求头，非 HttpOnly。
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CSRFCookieName,
		Value:    auth.CSRFForSession(rawToken),
		Path:     "/",
		HttpOnly: false,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
}

func setCSRFCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CSRFCookieName,
		Value:    auth.CSRFForSession(rawToken),
		Path:     "/",
		HttpOnly: false,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   7 * 24 * 3600,
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CSRFCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: false,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}
