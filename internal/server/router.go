// Package server 提供控制面全部 REST API、SSE 实时日志流、健康检查端点与嵌入式 SPA 路由。
package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/config"
	"pine/internal/crypto"
	"pine/internal/db"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/eventbus"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/mail"
	"pine/internal/notify"
	"pine/internal/onboarding"
	"pine/internal/preview"
	"pine/internal/storage"
	"pine/internal/store"
	"pine/internal/tokens"
	"pine/internal/worker"
)

// Server 封装 HTTP 路由与所有领域服务依赖。
type Server struct {
	cfg      config.Config
	logger   *slog.Logger
	repo     store.Repository
	authSvc  *auth.Service
	tokenSvc *tokens.Service
	preview  *preview.Proxy
	gateway  *llm.Gateway
	cipher   *crypto.Cipher
	worker   *worker.Worker
	notifier *notify.Service
	bus      *eventbus.Bus
	spaFS    fs.FS
	engine   *gin.Engine
	authz    *authz.Service
	mailer   mail.Sender

	// 路由权限登记表：供路由覆盖测试确保每条受保护路由都显式声明权限。
	protectedRoutes map[string]string
	authOnlyRoutes  map[string]bool
	adminRoutes     map[string]bool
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
) *Server {
	if px != nil && repo != nil {
		// 注入预览路由持久化仓储，保证控制面与 Worker 注册的路由在重启与多副本下可恢复。
		px.SetRouteStore(repo)
	}
	s := &Server{
		cfg:             cfg,
		logger:          logger,
		repo:            repo,
		authSvc:         authSvc,
		tokenSvc:        tokenSvc,
		preview:         px,
		gateway:         llm.NewGateway(),
		notifier:        notify.NewService(repo, logger),
		spaFS:           spaFS,
		mailer:          mail.New(cfg, logger),
		protectedRoutes: make(map[string]string),
		authOnlyRoutes:  make(map[string]bool),
		adminRoutes:     make(map[string]bool),
	}
	az, err := authz.NewService(context.Background(), repo)
	if err != nil {
		logger.Error("初始化权限服务失败", "error", err)
		panic("初始化权限服务失败: " + err.Error())
	}
	s.authz = az
	s.engine = newGinEngine(s)
	s.registerRoutes()
	return s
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
	if gw != nil {
		s.gateway = gw
	}
	s.cipher = c
}

// SetEventBus 注入实时领域事件总线，供组织级概览流与单任务详情流统一订阅。
func (s *Server) SetEventBus(bus *eventbus.Bus) {
	s.bus = bus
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
	s.api("POST /api/v1/projects/{id}/env-vars", authz.PermProjectManage, s.handleCreateEnvVar)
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
	s.api("POST /api/v1/org/llm-providers/test", authz.PermOrgManage, s.handleTestLLMProvider)
	s.api("DELETE /api/v1/org/llm-providers/{id}", authz.PermOrgManage, s.handleDeleteLLMProvider)
	s.api("GET /api/v1/org/secrets", authz.PermSecretManage, s.handleListSecrets)
	s.api("POST /api/v1/org/secrets", authz.PermSecretManage, s.handleCreateSecret)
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
	s.raw("GET /apps/{slug}", s.handleHostedAppRoute)
	s.raw("GET /apps/{slug}/{rest...}", s.handleHostedAppRoute)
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
	// 返回当前角色的生效权限列表与策略版本，前端只据此控制界面显隐；后端仍以接口鉴权为准。
	out := *org
	out.Permissions = s.authz.Permissions(org.Role)
	out.AuthzVersion = s.authz.Version()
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
		args = append(args, "ls-remote", "--symref", repoURL, "HEAD", "refs/heads/*")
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

// parseGitRemoteRefs 解析 `git ls-remote --symref <repo> HEAD refs/heads/*` 输出，
// 提取仓库真实分支列表与默认分支。若无法从远端 HEAD 确定默认分支则返回空串，交由用户从分支列表中选取。
func parseGitRemoteRefs(out string) (defaultBranch string, branches []string) {
	var symrefBranch string
	var headSHA string
	branchSHA := make(map[string]string)

	for rawLine := range strings.SplitSeq(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		left, right, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		left = strings.TrimSpace(left)
		right = strings.TrimSpace(right)
		switch {
		case right == "HEAD":
			if branch, isSymref := strings.CutPrefix(left, "ref: refs/heads/"); isSymref {
				symrefBranch = strings.TrimSpace(branch)
			} else if !strings.HasPrefix(left, "ref:") && left != "" {
				headSHA = left
			}
		case strings.HasPrefix(right, "refs/heads/"):
			branch := strings.TrimSpace(strings.TrimPrefix(right, "refs/heads/"))
			if branch == "" {
				continue
			}
			if _, exists := branchSHA[branch]; !exists {
				branches = append(branches, branch)
			}
			branchSHA[branch] = left
		}
	}

	slices.Sort(branches)
	if branches == nil {
		branches = []string{}
	}

	if symrefBranch != "" && slices.Contains(branches, symrefBranch) {
		return symrefBranch, branches
	}
	if headSHA != "" && len(branches) > 0 {
		var matched []string
		for _, b := range branches {
			if branchSHA[b] == headSHA {
				matched = append(matched, b)
			}
		}
		if len(matched) == 1 {
			return matched[0], branches
		}
	}
	return "", branches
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
			"connected":      false,
			"default_branch": "",
			"branches":       []string{},
			"message":        "无法连接仓库: " + strings.TrimSpace(string(out)),
			"branch_count":   0,
		}, reqID)
		return nil
	}

	defaultBranch, branches := parseGitRemoteRefs(string(out))
	msg := fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支", len(branches))
	if len(branches) == 0 {
		msg = "仓库连通成功（当前为空仓库，待 AI 初始化）"
	} else if defaultBranch != "" {
		msg = fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支（默认分支：%s）", len(branches), defaultBranch)
	} else {
		msg = fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支（未识别默认分支，请从列表选取）", len(branches))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connected":      true,
		"default_branch": defaultBranch,
		"branches":       branches,
		"message":        msg,
		"tech_stack":     []string{},
		"branch_count":   len(branches),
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

// slugPattern 约束项目标识仅包含小写字母、数字与中划线，并限制长度，防止路径穿越与非法目录名。
var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)

func isValidProjectSlug(slug string) bool {
	if !slugPattern.MatchString(slug) {
		return false
	}
	// 预留名称不可作为项目标识，避免与托管路由、静态资源冲突。
	switch slug {
	case "api", "apps", "preview", "assets", "static", "live":
		return false
	}
	return true
}

func generateProjectSlug() string {
	raw := strings.ToLower(strings.ReplaceAll(db.NewUUIDv7(), "-", ""))
	if len(raw) > 10 {
		raw = raw[:10]
	}
	return "app-" + raw
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Name            string `json:"name"`
		Slug            string `json:"slug"`
		Description     string `json:"description"`
		ProjectType     string `json:"project_type"`
		AvatarColor     string `json:"avatar_color"`
		ManagedMode     bool   `json:"managed_mode"`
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
	rawType := strings.TrimSpace(body.ProjectType)
	if rawType == "" {
		return apperr.Validation("请明确选择项目类型（web / backend / desktop / cli）", map[string]string{"project_type": "必填"})
	}
	projectType := domain.NormalizeProjectType(rawType)
	if projectType == "" {
		return apperr.Validation("无效的项目类型，仅支持 web / backend / desktop / cli", map[string]string{"project_type": "无效的项目类型"})
	}
	// 部署配置仅对 web 与 backend 生效：在写入项目前拦截 CLI/桌面端的部署目标，避免产生无效部署配置。
	dp := strings.TrimSpace(body.DeployProvider)
	if dp != "" {
		profile, _ := domain.ProfileForProjectType(projectType)
		if !profile.SupportsHostedDeployment() {
			return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"deploy_provider": "无需部署"})
		}
	}
	slugChecked := false
	isManagedRepo := body.ManagedMode || strings.TrimSpace(body.RepoProvider) == "managed"
	if isManagedRepo && len(repos) > 0 {
		return apperr.Validation("平台托管源码与外部 Git 仓库不能同时指定", map[string]string{"repositories": "请二选一"})
	}
	if len(repos) == 0 && isManagedRepo {
		name := strings.TrimSpace(body.Name)
		if name == "" {
			return apperr.Validation("选择平台托管源码时请填写项目名称", map[string]string{"name": "必填"})
		}
		slug := strings.TrimSpace(body.Slug)
		if slug == "" {
			// 使用随机后缀而非时间戳取模，避免并发/同秒创建冲突与可预测的目录名。
			slug = generateProjectSlug()
		}
		if !isValidProjectSlug(slug) {
			return apperr.Validation("项目标识（slug）格式不合法：仅允许小写字母、数字与中划线，长度 2-41，且以字母或数字开头", map[string]string{"slug": "格式不合法"})
		}
		// 项目 slug 全平台唯一：/apps/{slug} 公开入口与托管发布目录需唯一定位租户项目。
		exists, serr := s.repo.ProjectSlugExists(r.Context(), slug)
		if serr != nil {
			return serr
		}
		if exists {
			return apperr.Validation("项目标识（slug）已被其他项目占用，请更换", map[string]string{"slug": "已存在"})
		}
		slugChecked = true
		body.Slug = slug
		localRepo, initErr := onboarding.InitManagedRepository(r.Context(), org.OrganizationID, "", slug, name, body.Description, projectType)
		if initErr != nil {
			return fmt.Errorf("初始化平台托管仓库失败: %w", initErr)
		}
		repos = append(repos, domain.ProjectRepository{
			Name:      slug,
			RepoURL:   localRepo,
			MountPath: slug,
			IsPrimary: true,
		})
		body.ManagedMode = true
		body.RepoProvider = "managed"
		body.RepoAuthType = "none"
	}
	if len(repos) == 0 {
		return apperr.Validation("至少需要配置一个 Git 仓库地址，或选择平台托管源码", map[string]string{"repositories": "至少填写 1 个仓库"})
	}
	if !slugChecked {
		slug := strings.TrimSpace(body.Slug)
		if slug == "" {
			slug = generateProjectSlug()
		}
		if !isValidProjectSlug(slug) {
			return apperr.Validation("项目标识（slug）格式不合法：仅允许小写字母、数字与中划线，长度 2-41，且以字母或数字开头", map[string]string{"slug": "格式不合法"})
		}
		exists, serr := s.repo.ProjectSlugExists(r.Context(), slug)
		if serr != nil {
			return serr
		}
		if exists {
			return apperr.Validation("项目标识（slug）已被其他项目占用，请更换", map[string]string{"slug": "已存在"})
		}
		body.Slug = slug
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = deriveProjectNameFromRepo(repos[0].RepoURL)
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
	switch repoProvider {
	case "managed", "github", "gitlab", "gitee", "gitea", "generic":
	default:
		return apperr.Validation("不支持的源码托管平台", map[string]string{"repo_provider": "无效值"})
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
		ProjectType:     projectType,
		AvatarColor:     body.AvatarColor,
		RepoProvider:    repoProvider,
		Repositories:    repos,
		RepoAuthType:    repoAuthType,
		TechStack:       body.TechStack,
		InstallCmd:      body.InstallCmd,
		BuildCmd:        body.BuildCmd,
		TestCmd:         body.TestCmd,
		ManagedMode:     body.ManagedMode,
		DetectedSummary: strings.TrimSpace(body.DetectedSummary),
		DefaultBranch:   defaultBranch,
		BranchPrefix:    "pine/req-",
		AgentMode:       "builtin",
	}, nil, nil, nil)
	if err != nil {
		return err
	}

	// 可选：加密保存仓库凭证（失败必须显式返回，不得静默丢失凭证）
	if cred := strings.TrimSpace(body.RepoCredential); cred != "" {
		if _, serr := s.authSvc.StoreSecret(r.Context(), org, created.ID, "project", "git_credential", "GIT_CRED_"+created.Slug, cred, nil); serr != nil {
			return fmt.Errorf("保存仓库凭证失败: %w", serr)
		}
	}

	// 可选：设置部署目标（仅 web 与 backend 部署到外部服务器或平台本地托管）
	if dp == "docker_local" || dp == "docker_ssh" {
		if derr := s.repo.UpdateDeployTarget(r.Context(), org.OrganizationID, created.ID, dp); derr != nil {
			return fmt.Errorf("保存部署目标失败: %w", derr)
		}
	}
	if dp == "docker_ssh" && strings.TrimSpace(body.DeployConfig.Host) != "" {
		if _, eerr := s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
			OrganizationID: org.OrganizationID,
			ProjectID:      created.ID,
			Key:            "DEPLOY_SSH_HOST",
			Value:          strings.TrimSpace(body.DeployConfig.Host),
			IsSecret:       false,
		}); eerr != nil {
			return fmt.Errorf("保存部署主机配置失败: %w", eerr)
		}
		if body.DeployConfig.Port > 0 {
			if _, eerr := s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            "DEPLOY_SSH_PORT",
				Value:          fmt.Sprintf("%d", body.DeployConfig.Port),
				IsSecret:       false,
			}); eerr != nil {
				return fmt.Errorf("保存部署端口配置失败: %w", eerr)
			}
		}
		if strings.TrimSpace(body.DeployConfig.User) != "" {
			if _, eerr := s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            "DEPLOY_SSH_USER",
				Value:          strings.TrimSpace(body.DeployConfig.User),
				IsSecret:       false,
			}); eerr != nil {
				return fmt.Errorf("保存部署用户配置失败: %w", eerr)
			}
		}
		if strings.TrimSpace(body.DeployConfig.Credential) != "" {
			if _, eerr := s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            "DEPLOY_SSH_KEY",
				Value:          strings.TrimSpace(body.DeployConfig.Credential),
				IsSecret:       true,
			}); eerr != nil {
				return fmt.Errorf("保存部署 SSH 密钥失败: %w", eerr)
			}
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
		if _, rerr := s.repo.CreateResource(r.Context(), domain.ProjectResource{
			OrganizationID: org.OrganizationID,
			ProjectID:      created.ID,
			ResourceType:   res.ResourceType,
			Name:           strings.TrimSpace(res.Name),
			Engine:         strings.TrimSpace(res.Engine),
			ProvisionMode:  mode,
			EnvInjectKey:   strings.TrimSpace(res.EnvInjectKey),
			Health:         "healthy",
		}); rerr != nil {
			return fmt.Errorf("保存项目资源失败: %w", rerr)
		}
		if mode == "external_byo" && strings.TrimSpace(res.ExternalURL) != "" && strings.TrimSpace(res.EnvInjectKey) != "" {
			if _, eerr := s.repo.CreateEnvVar(r.Context(), domain.ProjectEnvVar{
				OrganizationID: org.OrganizationID,
				ProjectID:      created.ID,
				Key:            strings.TrimSpace(res.EnvInjectKey),
				Value:          strings.TrimSpace(res.ExternalURL),
				IsSecret:       true,
			}); eerr != nil {
				return fmt.Errorf("保存外部资源连接串失败: %w", eerr)
			}
		}
	}

	// 若用户指定了复用的项目约束或填写了自然语言项目约束，则保存为项目级约束与参考；否则留空由 AI 按项目实际形态自主决定。
	if srcID := strings.TrimSpace(body.StyleSourceProjectID); srcID != "" {
		if srcStyle, serr := s.repo.GetProjectStyle(r.Context(), org.OrganizationID, srcID); serr == nil && srcStyle != nil {
			cp := *srcStyle
			cp.ProjectID = created.ID
			cp.OrganizationID = org.OrganizationID
			cp.SourceProjectID = srcID
			_, _ = s.repo.UpsertProjectStyle(r.Context(), cp)
		}
	} else if note := strings.TrimSpace(body.StylePreferenceNote); note != "" {
		st := domain.ProjectStyle{
			ProjectID:       created.ID,
			OrganizationID:  org.OrganizationID,
			PreferenceNote:  note,
			ReferenceImages: []domain.StyleReferenceImage{},
			StyleSummary:    note,
		}
		_, _ = s.repo.UpsertProjectStyle(r.Context(), st)
	}

	s.recordAudit(r.Context(), org, "project.create", "project", created.ID,
		fmt.Sprintf("创建项目「%s」（slug：%s，源码托管：%s）", created.Name, created.Slug, created.RepoProvider),
		map[string]any{"slug": created.Slug, "repo_provider": created.RepoProvider, "managed_mode": created.ManagedMode})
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
	projectID := r.PathValue("id")
	var patch map[string]any
	if err := decodeJSON(r, &patch); err != nil {
		return err
	}
	if pt, ok := patch["project_type"].(string); ok {
		normalized := domain.NormalizeProjectType(pt)
		if normalized == "" {
			return apperr.Validation("无效的项目类型，仅支持 web / backend / desktop / cli", map[string]string{"project_type": "无效的项目类型"})
		}
		patch["project_type"] = normalized
	}
	if db, ok := patch["default_branch"].(string); ok {
		patch["default_branch"] = strings.TrimSpace(db)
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
	var parsedRepos []domain.ProjectRepository
	hasReposPatch := false
	if rawRepos, ok := patch["repositories"]; ok {
		delete(patch, "repositories")
		b, _ := json.Marshal(rawRepos)
		var parsed []domain.ProjectRepository
		if json.Unmarshal(b, &parsed) == nil {
			parsedRepos = parsed
			hasReposPatch = true
		}
	}

	_, hasManagedPatch := patch["managed_mode"]
	rawProvider, hasProviderPatch := patch["repo_provider"].(string)
	_, hasRepoURLPatch := patch["repo_url"]
	_, hasAuthTypePatch := patch["repo_auth_type"]
	touchesRepoConfig := hasManagedPatch || hasProviderPatch || hasReposPatch || hasRepoURLPatch || hasAuthTypePatch || newRepoCred != ""

	var reposToReplace []domain.ProjectRepository
	if touchesRepoConfig {
		if !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectManage) {
			return apperr.Forbidden("修改代码仓库配置需要 project:manage 权限")
		}
		curDet, cerr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
		if cerr != nil {
			return cerr
		}
		curProj := curDet.Project
		provider := strings.TrimSpace(rawProvider)
		wantManaged := curProj.ManagedMode || curProj.RepoProvider == "managed"
		if mm, ok := patch["managed_mode"].(bool); ok {
			wantManaged = mm
		} else if hasProviderPatch {
			wantManaged = provider == "managed"
		} else if hasReposPatch && len(parsedRepos) > 0 {
			wantManaged = false
		}

		if wantManaged {
			targetName := curProj.Name
			if n, ok := patch["name"].(string); ok && strings.TrimSpace(n) != "" {
				targetName = strings.TrimSpace(n)
			}
			targetDesc := curProj.Description
			if d, ok := patch["description"].(string); ok {
				targetDesc = d
			}
			targetType := curProj.ProjectType
			if pt, ok := patch["project_type"].(string); ok && pt != "" {
				targetType = pt
			}
			localRepo, initErr := onboarding.InitManagedRepository(r.Context(), org.OrganizationID, "", curProj.Slug, targetName, targetDesc, targetType)
			if initErr != nil {
				return fmt.Errorf("初始化平台托管仓库失败: %w", initErr)
			}
			patch["managed_mode"] = true
			patch["repo_provider"] = "managed"
			patch["repo_auth_type"] = "none"
			patch["repo_url"] = localRepo
			if branch, ok := patch["default_branch"].(string); !ok || branch == "" {
				patch["default_branch"] = "main"
			}
			newRepoCred = ""
			reposToReplace = []domain.ProjectRepository{{
				Name:      curProj.Slug,
				RepoURL:   localRepo,
				MountPath: curProj.Slug,
				IsPrimary: true,
			}}
		} else {
			if provider == "" {
				provider = curProj.RepoProvider
			}
			if provider == "" || provider == "managed" {
				provider = "github"
			}
			switch provider {
			case "github", "gitlab", "gitee", "gitea", "generic":
			default:
				return apperr.Validation("不支持的外部代码托管平台", map[string]string{"repo_provider": "无效值"})
			}
			patch["managed_mode"] = false
			patch["repo_provider"] = provider

			if hasReposPatch {
				cleanRepos := make([]domain.ProjectRepository, 0, len(parsedRepos))
				for _, item := range parsedRepos {
					u := strings.TrimSpace(item.RepoURL)
					if u == "" {
						continue
					}
					if !isRemoteRepoURL(u) {
						return apperr.Validation("外部 Git 仓库地址必须是有效的远端地址（http/https/ssh/git@）", map[string]string{"repositories": "无效的仓库地址"})
					}
					mp := domain.NormalizeMountPath(item.MountPath)
					if mp == "" {
						mp = domain.DeriveRepoMountPath(u, item.Name)
					}
					cleanRepos = append(cleanRepos, domain.ProjectRepository{
						Name:      strings.TrimSpace(item.Name),
						RepoURL:   u,
						MountPath: mp,
						IsPrimary: item.IsPrimary,
					})
				}
				if len(cleanRepos) == 0 {
					return apperr.Validation("接入外部 Git 仓库时至少需要填写一个有效仓库地址", map[string]string{"repositories": "至少填写 1 个仓库"})
				}
				reposToReplace = cleanRepos
				patch["repo_url"] = cleanRepos[0].RepoURL
			} else if curProj.ManagedMode || curProj.RepoProvider == "managed" {
				return apperr.Validation("切换为外部 Git 仓库时请填写至少一个外部仓库地址", map[string]string{"repositories": "必填"})
			}
		}
	}

	if newRepoCred != "" && s.authSvc != nil {
		curDet, cerr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
		if cerr != nil {
			return cerr
		}
		meta, serr := s.authSvc.StoreSecret(r.Context(), org, curDet.Project.ID, "project", "git_credential", "GIT_CRED_"+curDet.Project.Slug, newRepoCred, nil)
		if serr != nil {
			return fmt.Errorf("保存仓库凭证失败: %w", serr)
		}
		patch["git_secret_id"] = meta.ID
	}
	if len(reposToReplace) > 0 {
		if _, rerr := s.repo.ReplaceProjectRepositories(r.Context(), org.OrganizationID, projectID, reposToReplace); rerr != nil {
			return fmt.Errorf("更新项目仓库列表失败: %w", rerr)
		}
	}
	updated, err := s.repo.UpdateProject(r.Context(), org.OrganizationID, projectID, patch)
	if err != nil {
		return err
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
	// 审计仅记录变量名与是否加密，不记录任何明文值。
	s.recordAudit(r.Context(), org, "env_var.create", "project_env_var", ev.ID,
		fmt.Sprintf("新增项目环境变量 %s", ev.Key), map[string]any{"key": ev.Key, "is_secret": ev.IsSecret, "project_id": ev.ProjectID})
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
	s.recordAudit(r.Context(), org, "deploy_target.update", "project", r.PathValue("id"), "更新部署目标为 "+body.Provider, map[string]any{"provider": body.Provider})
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
	items, err := s.repo.ListRequirements(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		StartNow    bool   `json:"start_now"`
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
	firstAttName := ""
	if len(body.Attachments) > 0 {
		firstAttName = strings.TrimSpace(body.Attachments[0].Name)
	}
	resolvedTitle := deriveRequirementTitle(body.Title, body.Description, firstAttName)
	if resolvedTitle == "" {
		return apperr.Validation("请输入需求描述或标题", map[string]string{"description": "必填"})
	}
	body.Title = resolvedTitle
	projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if perr != nil {
		return perr
	}
	if _, ok := domain.ProfileForProjectType(projDet.Project.ProjectType); !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	attachments := make([]domain.RequirementAttachment, 0, min(len(body.Attachments), 5))
	for i, att := range body.Attachments {
		if i >= 5 || strings.TrimSpace(att.Name) == "" || len(att.ContentBase64) > 5*1024*1024 {
			continue
		}
		attachments = append(attachments, domain.RequirementAttachment{
			Name:          strings.TrimSpace(att.Name),
			MimeType:      att.MimeType,
			Kind:          att.Kind,
			SizeBytes:     att.SizeBytes,
			ContentBase64: att.ContentBase64,
			ExtractedText: att.ExtractedText,
		})
	}
	req, jobID, err := s.repo.CreateRequirement(r.Context(), domain.Requirement{
		OrganizationID: org.OrganizationID,
		ProjectID:      r.PathValue("id"),
		CreatedBy:      org.UserID,
		Title:          body.Title,
		Description:    body.Description,
	}, attachments, body.StartNow)
	if err != nil {
		return err
	}
	if jobID != "" && s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"requirement": req, "job_id": jobID}, reqID)
	return nil
}

// deriveRequirementTitle 根据用户输入提炼需求标题：显式填写时直接保留；留空时从需求正文首句或首个附件名自动提炼。
func deriveRequirementTitle(title, description, firstAttachmentName string) string {
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		return trimmed
	}
	for rawLine := range strings.SplitSeq(description, "\n") {
		line := strings.TrimSpace(rawLine)
		line = strings.TrimLeft(line, "#-*•>0123456789.、) ")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		if len(runes) > 36 {
			return string(runes[:36]) + "…"
		}
		return line
	}
	if firstAttachmentName != "" {
		return "基于附件「" + firstAttachmentName + "」的需求"
	}
	return ""
}

func (s *Server) handleGetRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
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
	// 验收通过会合并主分支并打版本标签，上线发布（deploying）会触发生产部署，分别按权限点校验。
	if body.TargetStatus == domain.StatusAccepted && !s.authz.Can(org.Role, org.OrganizationID, authz.PermRequirementAccept) {
		return apperr.Forbidden("验收通过需要 requirement:accept 权限")
	}
	if body.TargetStatus == domain.StatusDeploying && !s.authz.Can(org.Role, org.OrganizationID, authz.PermProjectDeploy) {
		return apperr.Forbidden("上线发布需要 project:deploy 权限")
	}
	curDet, detErr := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if detErr != nil {
		return detErr
	}
	if body.TargetStatus == domain.StatusDeploying {
		projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, curDet.Requirement.ProjectID)
		if perr != nil {
			return perr
		}
		profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
		if !ok {
			return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
		}
		if !profile.SupportsHostedDeployment() {
			return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
		}
	}
	// 职责分离：多人组织中，验收人不能是需求提交人本人；单人工作区允许自验（并在审计元数据中标注）。
	selfAccepted := false
	if body.TargetStatus == domain.StatusAccepted {
		if curDet.Requirement.CreatedBy != "" && curDet.Requirement.CreatedBy == org.UserID {
			members, merr := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
			if merr == nil && len(members) > 1 {
				return apperr.Forbidden("需求提交人不能验收自己提交的需求，请由其他管理员执行验收")
			}
			selfAccepted = true
		}
	}
	updated, jobID, err := s.repo.TransitionRequirement(r.Context(), org.OrganizationID, r.PathValue("id"), body.TargetStatus, body.Note)
	if err != nil {
		return err
	}

	// 退回修改进入新一轮 AI 分析优化时：记录本轮验收报告结论为 rejected，并触发后台自主记忆整理沉淀用户纠偏。
	if body.TargetStatus == domain.StatusPlanning && curDet.Requirement.Status == domain.StatusReviewing {
		if derr := s.repo.RecordAcceptanceDecision(r.Context(), org.OrganizationID, updated.ID, "rejected", body.Note, time.Now()); derr != nil {
			s.logger.WarnContext(r.Context(), "记录验收驳回结论失败", "requirement_id", updated.ID, "error", derr)
		}
		if s.worker != nil {
			s.worker.EnqueueLearn(r.Context(), org.OrganizationID, updated.ProjectID, updated.ID, "review_rejected", body.Note)
		}
	}
	// 取消或停止进行中的分析/开发任务时，一并通知运行中 AgentSession 停止并取消在途 Job。
	if body.TargetStatus == domain.StatusCancelled && s.worker != nil {
		if sess, serr := s.repo.GetAgentSessionByScope(r.Context(), org.OrganizationID, "requirement", updated.ID); serr == nil {
			s.worker.Controls().Stop(sess.ID)
			sess.Status = "stopped"
			sess.PendingInteraction = nil
			_, _ = s.repo.UpsertAgentSession(r.Context(), sess)
		}
		if curDet.ActiveJobID != "" {
			_ = s.repo.CancelJob(r.Context(), org.OrganizationID, curDet.ActiveJobID)
		}
	}

	// 人工验收通过（accepted）时自动执行代码合并至主分支与不可变版本标签（Tag）操作，与后续纯发布部署解耦。
	if body.TargetStatus == domain.StatusAccepted {
		releaseTag := fmt.Sprintf("v1.0.%d-r%d", updated.SeqNumber, max(1, updated.CurrentRound))
		mergedSHA := updated.LatestCommitSHA
		var mergeFailures []string
		if projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, updated.ProjectID); perr != nil {
			mergeFailures = append(mergeFailures, "读取项目仓库配置失败: "+perr.Error())
		} else if len(projDet.Project.Repositories) > 0 {
			gitToken := s.resolveProjectGitToken(r.Context(), org.OrganizationID, updated.ProjectID)
			defBranch := strings.TrimSpace(projDet.Project.DefaultBranch)
			if defBranch == "" {
				defBranch = "main"
			}
			gc := gitops.NewClient()
			mergeCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			for _, repoItem := range projDet.Project.Repositories {
				sha, merr := gc.MergeAndTag(mergeCtx, repoItem.RepoURL, defBranch, updated.BranchName, releaseTag, gitToken)
				if merr != nil {
					mergeFailures = append(mergeFailures, fmt.Sprintf("%s: %v", repoItem.Name, merr))
					continue
				}
				if sha != "" && (repoItem.IsPrimary || mergedSHA == "") {
					mergedSHA = sha
				}
			}
			cancel()
		}
		if len(mergeFailures) > 0 {
			// 合并或打标失败时不得吞错：回退需求至待验收，避免出现“已验收但主分支未合并、无版本标签”的假成功。
			_ = s.repo.UpdateRequirementRuntime(r.Context(), org.OrganizationID, updated.ID, domain.StatusReviewing, "", "")
			s.recordAudit(r.Context(), org, "requirement.accept_release_failed", "requirement", updated.ID,
				fmt.Sprintf("需求 #%d 验收后合并主分支或打版本标签 %s 失败，已退回待验收", updated.SeqNumber, releaseTag),
				map[string]any{"release_tag": releaseTag, "errors": mergeFailures})
			return apperr.New(http.StatusBadGateway, "RELEASE_MERGE_FAILED", "验收后合并主分支或打版本标签失败，需求已退回待验收："+strings.Join(mergeFailures, "; "))
		}
		if refreshed, uerr := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, updated.ID, map[string]any{
			"release_tag":       releaseTag,
			"merged_commit_sha": mergedSHA,
		}); uerr == nil {
			updated = refreshed
		} else {
			return fmt.Errorf("保存发布标签信息失败: %w", uerr)
		}
		acceptNote := strings.TrimSpace(body.Note)
		if acceptNote == "" {
			acceptNote = "验收通过"
		}
		if derr := s.repo.RecordAcceptanceDecision(r.Context(), org.OrganizationID, updated.ID, "approved", acceptNote, time.Now()); derr != nil {
			s.logger.WarnContext(r.Context(), "记录验收通过结论失败", "requirement_id", updated.ID, "error", derr)
		}
		s.recordAudit(r.Context(), org, "requirement.accept_release", "requirement", updated.ID,
			fmt.Sprintf("需求 #%d 验收通过，已合并主分支并打版本标签 %s", updated.SeqNumber, releaseTag),
			map[string]any{"release_tag": releaseTag, "merged_commit_sha": mergedSHA, "self_accepted": selfAccepted})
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
					_ = s.repo.BindDeploymentJob(r.Context(), dep.ID, j.ID)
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

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	jobs, err := s.repo.ListJobs(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, jobs, reqID)
	return nil
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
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
	projDet, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, r.PathValue("id"))
	if perr != nil {
		return perr
	}
	profile, ok := domain.ProfileForProjectType(projDet.Project.ProjectType)
	if !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	if !profile.SupportsHostedDeployment() {
		return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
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
		if projDet.Project.DefaultBranch != "" {
			branchName = projDet.Project.DefaultBranch
		}
		for _, t := range projDet.DeployTargets {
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
			for _, ev := range projDet.EnvVars {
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
		for _, e := range projDet.Environments {
			if e.ID == dep.EnvironmentID {
				envKind = e.Kind
				break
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
			_ = s.repo.BindDeploymentJob(r.Context(), dep.ID, j.ID)
			s.worker.Enqueue(r.Context(), j.ID)
		}
	}
	writeJSON(w, http.StatusCreated, dep, reqID)
	return nil
}

// allowedOrgSettingKeys 定义租户管理员可自行修改且在执行链路真实生效的组织设置白名单。
// 沙箱隔离级别（sandbox_mode）等平台级安全配置只能由部署环境变量 PINE_SANDBOX_DRIVER 决定，
// 编码引擎当前统一使用内置 Thin Harness（builtin），不暴露未实现的占位引擎选项。
var allowedOrgSettingKeys = map[string]struct{}{
	"auto_fix_tests":   {},
	"auto_preview":     {},
	"task_timeout_min": {},
	"max_concurrency":  {},
}

// filterOrgSettings 仅保留白名单内的设置项（GET 返回时剔除历史遗留的 sandbox_mode / ai_engine 等字段）。
func filterOrgSettings(in map[string]any) map[string]any {
	out := make(map[string]any, len(allowedOrgSettingKeys))
	for k, v := range in {
		if _, ok := allowedOrgSettingKeys[k]; ok {
			out[k] = v
		}
	}
	return out
}

// validateOrgSettings 拒绝白名单之外的设置项并校验值类型与范围。
func validateOrgSettings(in map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if _, ok := allowedOrgSettingKeys[k]; !ok {
			return nil, apperr.Validation("包含不支持的组织设置项："+k, map[string]string{"settings": "不允许设置字段 " + k})
		}
		switch k {
		case "auto_fix_tests", "auto_preview":
			if _, ok := v.(bool); !ok {
				return nil, apperr.Validation(k+" 必须为布尔值", map[string]string{k: "类型不合法"})
			}
		case "task_timeout_min":
			n, ok := v.(float64)
			if !ok || n < 5 || n > 60 {
				return nil, apperr.Validation("task_timeout_min 取值范围为 5-60", map[string]string{k: "超出范围"})
			}
		case "max_concurrency":
			n, ok := v.(float64)
			if !ok || n < 1 || n > 5 || n != float64(int(n)) {
				return nil, apperr.Validation("max_concurrency 取值范围为 1-5 的整数", map[string]string{k: "超出范围"})
			}
		}
		out[k] = v
	}
	return out, nil
}

func (s *Server) handleGetOrgSettings(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	settings, err := s.repo.GetOrgSettings(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, filterOrgSettings(settings), reqID)
	return nil
}

func (s *Server) handleUpdateOrgSettings(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var settings map[string]any
	if err := decodeJSON(r, &settings); err != nil {
		return err
	}
	clean, err := validateOrgSettings(settings)
	if err != nil {
		return err
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, clean); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, clean, reqID)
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
	trimmedKey := strings.TrimSpace(body.APIKey)
	if trimmedKey == "" && !llm.IsLocalEndpoint(body.BaseURL) {
		return apperr.Validation("远端模型渠道必须填写 API Key（仅本地 Ollama 等回环端点允许留空）", map[string]string{"api_key": "必填"})
	}
	var secretID string
	if trimmedKey != "" {
		meta, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "llm_byok", body.DisplayName+" Key", trimmedKey, nil)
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
	s.recordAudit(r.Context(), org, "llm_provider.create", "llm_provider", created.ID,
		"新增自有模型渠道 "+created.DisplayName, map[string]any{"provider_type": created.ProviderType, "default_model": created.DefaultModel})
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleDeleteLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if err := s.repo.DeleteLLMProvider(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "llm_provider.delete", "llm_provider", r.PathValue("id"), "删除自有模型渠道", nil)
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
	if apiKey == "" && !llm.IsLocalEndpoint(baseURL) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": 0,
			"model":      model,
			"message":    "缺少 API Key，请先填写有效的 API Key 后再测试",
		}, reqID)
		return nil
	}

	// 容器内部访问宿主机 Ollama / 本地兼容网关时自动回退 host.docker.internal
	baseURL = llm.RewriteLocalEndpointForContainer(baseURL)

	testCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	start := time.Now()
	resp, err := s.gateway.Chat(testCtx, llm.ChatRequest{
		ProviderType: pType,
		BaseURL:      baseURL,
		Model:        model,
		APIKey:       apiKey,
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
	// 审计仅记录密钥元信息（名称/作用域/类型），绝不记录密文或明文。
	s.recordAudit(r.Context(), org, "secret.create", "secret", meta.ID,
		fmt.Sprintf("新增%s级密钥 %s", body.Scope, meta.Name), map[string]any{"scope": body.Scope, "kind": body.Kind, "project_id": body.ProjectID})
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

// handleGetTokenSummary 返回组织 AI 调用 Token 统计汇总、近 7 天趋势、阶段分布与近期明细。
func (s *Server) handleGetTokenSummary(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	summary, err := s.tokenSvc.Summary(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, summary, reqID)
	return nil
}

// handlePreviewRouteAuth 校验登录态与需求组织归属后提供实时预览，防止拿到需求 UUID 即可免登录访问租户验收环境。
func (s *Server) handlePreviewRouteAuth(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	id := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, id); err != nil {
		// 不属于当前组织的需求统一返回“预览未就绪”占位页，不泄露资源是否存在。
		s.handlePreviewNotReady(w, id)
		return nil
	}
	s.servePreviewRoute(w, r, id, r.PathValue("rest"))
	return nil
}

// servePreviewRoute 是预览路由的核心实现；调用方必须已完成身份与组织归属校验（登录会话或有效分享令牌）。
func (s *Server) servePreviewRoute(w http.ResponseWriter, r *http.Request, id, rest string) {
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
	previewDir, dirErr := storage.PreviewDir(reqID)
	if dirErr != nil {
		return false
	}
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
		if rerr := s.preview.RegisterStaticDir(ctx, org.OrganizationID, reqID, dir); rerr != nil {
			return false
		}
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
		if rerr := s.preview.RegisterStaticDir(ctx, org.OrganizationID, reqID, dir); rerr != nil {
			return false
		}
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
	// 防止通过 ../ 等构造访问托管目录之外的任意文件。
	if !isValidProjectSlug(slug) {
		http.NotFound(w, r)
		return
	}
	// 公开托管入口按全平台唯一 slug 反查项目所属租户，再按 live/<orgID>/<slug> 提供文件，杜绝跨租户串站。
	proj, perr := s.repo.GetProjectBySlug(r.Context(), slug)
	if perr != nil {
		s.handlePreviewNotReady(w, "app/"+slug)
		return
	}
	liveDir, ok := preview.HostedLiveDir(proj.OrganizationID, slug)
	if !ok {
		s.handlePreviewNotReady(w, "app/"+slug)
		return
	}
	key := preview.HostedAppKey(proj.OrganizationID, slug)
	if s.preview != nil && s.preview.ServeByKey(w, r, key, "/"+rest) {
		return
	}
	// 容器重启或路由表缓存缺失时，自动从持久化托管目录恢复已发布的静态应用。
	if info, err := os.Stat(filepath.Join(liveDir, "index.html")); err == nil && !info.IsDir() {
		if s.preview != nil {
			if rerr := s.preview.RegisterLiveDir(r.Context(), proj.OrganizationID, key, liveDir); rerr != nil {
				if s.logger != nil {
					s.logger.WarnContext(r.Context(), "恢复托管应用预览路由失败", "slug", slug, "error", rerr)
				}
				s.handlePreviewNotReady(w, "app/"+slug)
				return
			}
			if s.preview.ServeByKey(w, r, key, "/"+rest) {
				return
			}
		}
	}
	s.handlePreviewNotReady(w, "app/"+slug)
}

// setHTMLSecurityHeaders 为平台自渲染的 HTML 页面附加基础安全响应头（CSP 禁止外部脚本与内嵌对象）。
func setHTMLSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")
}

func (s *Server) handlePreviewNotReady(w http.ResponseWriter, reqID string) {
	setHTMLSecurityHeaders(w)
	w.WriteHeader(http.StatusNotFound)
	// reqID 来自 URL 路径参数，必须转义后再写入 HTML，避免反射型 XSS。
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#183426"><title>预览未就绪</title>
<link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
<style>body{font-family:Inter,system-ui,sans-serif;margin:0;background:#f7f7fa;color:#18181b;display:grid;place-items:center;min-height:100vh}
.card{background:#fff;border:1px solid #ececf0;border-radius:14px;padding:28px 32px;max-width:440px;text-align:center;box-shadow:0 4px 16px rgba(16,24,40,.06)}
.brand{width:44px;height:44px;border-radius:12px;display:block;margin:0 auto 14px}
h1{font-size:16px;margin:0 0 8px}p{font-size:13px;color:#71717a;margin:0;line-height:1.6}code{font-family:monospace;font-size:11px;color:#4f46e5}</style></head>
<body><div class="card"><img class="brand" src="/pine-icon.png" alt=""><h1>实时预览尚未就绪</h1><p>当前需求 <code>%s</code> 暂无运行中的预览服务或已推送的静态页面（<code>index.html</code>），请等待 AI 编码完成并推送分支后刷新。</p></div></body></html>`, html.EscapeString(reqID))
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
	// Go 标准库未内置 .webmanifest 的 MIME 类型，显式声明以便浏览器正确识别 PWA 清单。
	if strings.HasSuffix(path, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	// SPA 入口 HTML 禁止强缓存，确保发版更新后浏览器立即加载最新前端资源；带内容哈希的静态资产允许长期缓存。
	if path == "index.html" {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	} else if strings.HasPrefix(path, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, sub, path)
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

func decodeJSON(r *http.Request, dst any) error {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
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
