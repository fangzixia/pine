// 项目、Git 仓库、资源、环境变量、部署目标与 SSH 连通性接口处理器。
package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/db"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/netguard"
	"pine/internal/onboarding"
	"pine/internal/storage"
	"pine/internal/store"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListProjects(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func probeGitRemote(ctx context.Context, repoURL, token string) ([]byte, error) {
	if err := gitops.ValidateRemoteURL(ctx, repoURL); err != nil {
		return nil, err
	}
	runProbe := func(header string) ([]byte, error) {
		args := []string{"-c", "credential.helper="}
		if header != "" {
			args = append(args, "-c", "http.extraHeader="+header)
		}
		args = append(args, "ls-remote", "--symref", "--", repoURL, "HEAD", "refs/heads/*")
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
	if err := gitops.ValidateRemoteURL(r.Context(), repoURL); err != nil {
		return apperr.Validation(err.Error(), map[string]string{"repo_url": "无效或受限的仓库地址"})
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
	if err != nil && netguard.AllowPrivate() && (strings.Contains(repoURL, "://localhost") || strings.Contains(repoURL, "://127.0.0.1")) {
		// 开发期容器内部访问宿主机 localhost 服务时自动回退 host.docker.internal，并保留回退后的真实报错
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
	var msg string
	switch {
	case len(branches) == 0:
		msg = "仓库连通成功（当前为空仓库，待 AI 初始化）"
	case defaultBranch != "":
		msg = fmt.Sprintf("仓库连通成功，检测到 %d 个远程分支（默认分支：%s）", len(branches), defaultBranch)
	default:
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
	// 租户配额校验：若平台管理员为本组织配置了活跃项目数上限，超限时拒绝创建。
	if quotas, qerr := s.repo.GetOrgQuotas(r.Context(), org.OrganizationID); qerr == nil && quotas.MaxProjects > 0 {
		if count, cerr := s.repo.CountOrgProjects(r.Context(), org.OrganizationID); cerr == nil && count >= quotas.MaxProjects {
			return apperr.New(http.StatusUnprocessableEntity, "ORG_PROJECT_QUOTA_EXCEEDED",
				fmt.Sprintf("当前组织活跃项目数已达配额上限（%d 个），请联系平台管理员扩容或归档旧项目", quotas.MaxProjects))
		}
	}
	repos := make([]domain.ProjectRepository, 0, max(1, len(body.Repositories)))
	for _, rItem := range body.Repositories {
		u := strings.TrimSpace(rItem.RepoURL)
		if u == "" {
			continue
		}
		if err := gitops.ValidateRemoteURL(r.Context(), u); err != nil {
			return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repositories": "无效的仓库地址"})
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
			if err := gitops.ValidateRemoteURL(r.Context(), legacyURL); err != nil {
				return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repo_url": "无效的仓库地址"})
			}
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
		if _, initErr := onboarding.InitManagedRepository(r.Context(), org.OrganizationID, "", slug, name, body.Description, projectType); initErr != nil {
			return fmt.Errorf("初始化平台托管仓库失败: %w", initErr)
		}
		managedRef := storage.ManagedRepoRef(org.OrganizationID, slug)
		repos = append(repos, domain.ProjectRepository{
			Name:      slug,
			RepoURL:   managedRef,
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
	if am, ok := patch["agent_mode"].(string); ok {
		normalized := domain.NormalizeSystemEngine(am)
		if normalized == "" {
			return apperr.Validation("无效的系统 AI 引擎，仅支持 builtin | codex | antigravity | codebuddy | cursor", map[string]string{"agent_mode": "无效值"})
		}
		patch["agent_mode"] = normalized
	}
	if drv, ok := patch["agent_cli_driver"].(string); ok {
		normalized := domain.NormalizeSystemEngine(drv)
		if strings.TrimSpace(drv) != "" && normalized == "" {
			return apperr.Validation("无效的系统 AI 引擎标识，仅支持 builtin | codex | antigravity | codebuddy | cursor", map[string]string{"agent_cli_driver": "无效值"})
		}
		patch["agent_cli_driver"] = normalized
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
	// 防止租户通过 PATCH 任意绑定其他组织的密钥 UUID：若显式传入 git_secret_id，必须先校验归属当前组织。
	if rawSID, hasSID := patch["git_secret_id"]; hasSID {
		sid := strings.TrimSpace(fmt.Sprint(rawSID))
		if sid == "" {
			patch["git_secret_id"] = ""
		} else if _, _, serr := s.repo.GetEncryptedSecret(r.Context(), org.OrganizationID, sid); serr != nil {
			return apperr.Validation("指定的 Git 密钥不存在或不属于当前组织", map[string]string{"git_secret_id": "无效密钥"})
		} else {
			patch["git_secret_id"] = sid
		}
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
			if _, initErr := onboarding.InitManagedRepository(r.Context(), org.OrganizationID, "", curProj.Slug, targetName, targetDesc, targetType); initErr != nil {
				return fmt.Errorf("初始化平台托管仓库失败: %w", initErr)
			}
			managedRef := storage.ManagedRepoRef(org.OrganizationID, curProj.Slug)
			patch["managed_mode"] = true
			patch["repo_provider"] = "managed"
			patch["repo_auth_type"] = "none"
			patch["repo_url"] = managedRef
			if branch, ok := patch["default_branch"].(string); !ok || branch == "" {
				patch["default_branch"] = "main"
			}
			newRepoCred = ""
			reposToReplace = []domain.ProjectRepository{{
				Name:      curProj.Slug,
				RepoURL:   managedRef,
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
					if err := gitops.ValidateRemoteURL(r.Context(), u); err != nil {
						return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repositories": "无效的仓库地址"})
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
			} else if rawURL, ok := patch["repo_url"].(string); ok && strings.TrimSpace(rawURL) != "" {
				if err := gitops.ValidateRemoteURL(r.Context(), strings.TrimSpace(rawURL)); err != nil {
					return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repo_url": "无效的仓库地址"})
				}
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
	projectID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if det.Project.IsManaged() {
		return apperr.Validation("当前项目为平台托管源码模式，请先切换为外部 Git 仓库再添加外部仓库地址", map[string]string{"repo_url": "托管项目不可直接添加外部仓库"})
	}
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
	if err := gitops.ValidateRemoteURL(r.Context(), repoURL); err != nil {
		return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repo_url": "无效的仓库地址"})
	}
	created, err := s.repo.AddProjectRepository(r.Context(), domain.ProjectRepository{
		OrganizationID: org.OrganizationID,
		ProjectID:      projectID,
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
	projectID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if det.Project.IsManaged() {
		return apperr.Validation("当前项目为平台托管源码模式，请先切换为外部 Git 仓库再修改仓库列表", map[string]string{"repositories": "托管项目不可直接修改外部仓库列表"})
	}
	var body struct {
		Repositories []domain.ProjectRepository `json:"repositories"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if len(body.Repositories) == 0 {
		return apperr.Validation("至少需要保留一个 Git 仓库", map[string]string{"repositories": "不能为空"})
	}
	for i := range body.Repositories {
		u := strings.TrimSpace(body.Repositories[i].RepoURL)
		if err := gitops.ValidateRemoteURL(r.Context(), u); err != nil {
			return apperr.Validation("外部 Git 仓库地址不合法："+err.Error(), map[string]string{"repositories": "无效的仓库地址"})
		}
		body.Repositories[i].RepoURL = u
	}
	replaced, err := s.repo.ReplaceProjectRepositories(r.Context(), org.OrganizationID, projectID, body.Repositories)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, replaced, reqID)
	return nil
}

func (s *Server) handleDeleteProjectRepository(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if det.Project.IsManaged() {
		return apperr.Validation("当前项目为平台托管源码模式，不能删除内置托管仓库记录", map[string]string{"repositories": "托管项目不可删除内置仓库"})
	}
	if err := s.repo.DeleteProjectRepository(r.Context(), org.OrganizationID, projectID, r.PathValue("repoId")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
	return nil
}

func projectHasEnvironment(det *store.ProjectDetail, envID string) bool {
	if det == nil || strings.TrimSpace(envID) == "" {
		return false
	}
	for _, env := range det.Environments {
		if env.ID == envID {
			return true
		}
	}
	return false
}

func (s *Server) handleCreateResource(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	var body domain.ProjectResource
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.EnvironmentID = strings.TrimSpace(body.EnvironmentID)
	if body.EnvironmentID != "" && !projectHasEnvironment(det, body.EnvironmentID) {
		return apperr.Validation("指定的运行环境不存在或不属于当前项目", map[string]string{"environment_id": "无效环境"})
	}
	body.OrganizationID = org.OrganizationID
	body.ProjectID = projectID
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
	projectID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	var body domain.ProjectEnvVar
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	body.EnvironmentID = strings.TrimSpace(body.EnvironmentID)
	body.Key = strings.TrimSpace(body.Key)
	body.SecretID = strings.TrimSpace(body.SecretID)
	if body.Key == "" {
		return apperr.Validation("环境变量名不能为空", map[string]string{"key": "必填"})
	}
	if body.EnvironmentID != "" && !projectHasEnvironment(det, body.EnvironmentID) {
		return apperr.Validation("指定的运行环境不存在或不属于当前项目", map[string]string{"environment_id": "无效环境"})
	}
	if body.SecretID != "" {
		secrets, serr := s.repo.ListSecrets(r.Context(), org.OrganizationID)
		if serr != nil {
			return serr
		}
		var matched *domain.SecretMeta
		for i := range secrets {
			if secrets[i].ID == body.SecretID && secrets[i].Scope == "org" && secrets[i].Kind == "env_secret" {
				matched = &secrets[i]
				break
			}
		}
		if matched == nil {
			return apperr.Validation("所引用的组织共享密钥不存在或不可用于项目环境变量", map[string]string{"secret_id": "无效密钥"})
		}
		body.IsSecret = true
		body.Value = ""
		body.SecretName = matched.Name
	}
	body.OrganizationID = org.OrganizationID
	body.ProjectID = projectID
	ev, err := s.repo.CreateEnvVar(r.Context(), body)
	if err != nil {
		return err
	}
	// 审计仅记录变量名、是否加密与引用的组织密钥 ID，绝不记录任何明文值。
	s.recordAudit(r.Context(), org, "env_var.create", "project_env_var", ev.ID,
		fmt.Sprintf("保存项目环境变量 %s", ev.Key), map[string]any{
			"key":        ev.Key,
			"is_secret":  ev.IsSecret,
			"secret_id":  ev.SecretID,
			"project_id": ev.ProjectID,
		})
	writeJSON(w, http.StatusCreated, ev, reqID)
	return nil
}

func (s *Server) handleDeleteEnvVar(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := strings.TrimSpace(r.PathValue("id"))
	envID := strings.TrimSpace(r.PathValue("envId"))
	if err := s.repo.DeleteEnvVar(r.Context(), org.OrganizationID, projectID, envID); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "env_var.delete", "project_env_var", envID,
		"删除项目环境变量", map[string]any{"project_id": projectID})
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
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

// resolveProjectActiveDeployTarget 解析项目当前生效的部署目标（优先 is_active=true）。
func (s *Server) resolveProjectActiveDeployTarget(ctx context.Context, orgID, projectID string) (*domain.ProjectDeployTarget, error) {
	det, err := s.repo.GetProjectDetail(ctx, orgID, projectID)
	if err != nil {
		return nil, err
	}
	for i := range det.DeployTargets {
		if det.DeployTargets[i].IsActive {
			return &det.DeployTargets[i], nil
		}
	}
	if len(det.DeployTargets) > 0 {
		return &det.DeployTargets[0], nil
	}
	return nil, nil
}

// handleGetDeployScript 读取当前项目活跃部署目标的可复用部署脚本（项目部署经验）。
func (s *Server) handleGetDeployScript(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := r.PathValue("id")
	target, err := s.resolveProjectActiveDeployTarget(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if target == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"deploy_target_id": "",
			"provider":         "docker_local",
			"script":           nil,
		}, reqID)
		return nil
	}
	provider := strings.TrimSpace(target.Provider)
	if provider == "" {
		provider = "docker_local"
	}
	ds, err := s.repo.GetProjectDeployScript(r.Context(), org.OrganizationID, projectID, target.ID, provider)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deploy_target_id": target.ID,
		"provider":         provider,
		"script":           ds,
	}, reqID)
	return nil
}

// handleUpsertDeployScript 人工保存或微调当前项目活跃部署目标的部署脚本。
func (s *Server) handleUpsertDeployScript(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := r.PathValue("id")
	var body struct {
		Script string `json:"script"`
		Notes  string `json:"notes"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	script := deploy.NormalizeScript(body.Script)
	if err := deploy.ValidateDeployScript(script, nil); err != nil {
		return apperr.Validation(err.Error(), map[string]string{"script": err.Error()})
	}
	target, err := s.resolveProjectActiveDeployTarget(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if target == nil {
		return apperr.BadRequest("NO_DEPLOY_TARGET", "项目尚未配置部署目标")
	}
	provider := strings.TrimSpace(target.Provider)
	if provider == "" {
		provider = "docker_local"
	}
	saved, err := s.repo.UpsertProjectDeployScript(r.Context(), domain.ProjectDeployScript{
		OrganizationID: org.OrganizationID,
		ProjectID:      projectID,
		DeployTargetID: target.ID,
		Provider:       provider,
		Script:         script,
		Notes:          strings.TrimSpace(body.Notes),
		UpdatedBy:      "user",
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "deploy_script.update", "project", projectID,
		fmt.Sprintf("更新项目部署脚本（%s）", provider),
		map[string]any{"deploy_target_id": target.ID, "provider": provider, "script_bytes": len(script)})
	writeJSON(w, http.StatusOK, saved, reqID)
	return nil
}

// handleDeleteDeployScript 重置并清空当前项目活跃部署目标的部署脚本，下次部署将重新由 AI 探索生成。
func (s *Server) handleDeleteDeployScript(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := r.PathValue("id")
	target, err := s.resolveProjectActiveDeployTarget(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	if target != nil {
		provider := strings.TrimSpace(target.Provider)
		if provider == "" {
			provider = "docker_local"
		}
		if err := s.repo.DeleteProjectDeployScript(r.Context(), org.OrganizationID, projectID, target.ID, provider); err != nil {
			return err
		}
		s.recordAudit(r.Context(), org, "deploy_script.delete", "project", projectID,
			fmt.Sprintf("重置项目部署脚本（%s）", provider),
			map[string]any{"deploy_target_id": target.ID, "provider": provider})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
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
