// LLM 档位与凭据解析、运行时启动探测、自动修复轮次与验收上下文构建辅助函数。
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/antigravity"
	"pine/internal/engine/codebuddy"
	"pine/internal/llm"
	"pine/internal/mcp"
	"pine/internal/sandbox"
	"pine/internal/store"
	"pine/internal/testgate"
)

// resolveLLMRequest 解析本次调用使用的模型渠道：优先平台内置引擎（标准档），其次组织自有模型渠道，最后回退模拟引擎。
func (w *Worker) resolveLLMRequest(ctx context.Context, orgID string, proj domain.Project) llm.ChatRequest {
	return w.resolveLLMRequestTier(ctx, orgID, proj, "standard")
}

// resolveLLMRequestTier 按期望档位选择平台内置引擎；若组织已触及平台日 Token 配额则跳过内置引擎，回退组织自有模型渠道，均不可用时回退 mock。
func (w *Worker) resolveLLMRequestTier(ctx context.Context, orgID string, proj domain.Project, preferTier string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "mock-coder"}
	// 1. 平台内置多引擎目录：先检查组织每日 Token 配额，未超限时按档位与排序选择已启用且已配置密钥的引擎。
	allowPlatformEngine := true
	if quotas, qerr := w.deps.Repo.GetOrgQuotas(ctx, orgID); qerr == nil && quotas.DailyTokenLimit > 0 {
		if todayUsed, uerr := w.deps.Repo.GetOrgTodayTokens(ctx, orgID); uerr == nil && todayUsed >= quotas.DailyTokenLimit {
			allowPlatformEngine = false
		}
	}
	if allowPlatformEngine {
		if engines, err := w.deps.Repo.ListAIEngines(ctx); err == nil {
			if engine, apiKey, ok := llm.SelectPlatformEngine(engines, preferTier); ok {
				return llm.ChatRequest{
					EngineCode:   engine.Code,
					ProviderType: engine.ProviderType,
					BaseURL:      engine.BaseURL,
					Model:        engine.Model,
					APIKey:       apiKey,
				}
			}
		}
	}
	// 2. 组织自有模型渠道。
	providers, err := w.deps.Repo.ListLLMProviders(ctx, orgID)
	if err != nil {
		return req
	}
	var chosen *domain.OrgLLMProvider
	for i := range providers {
		p := providers[i]
		if !p.Enabled {
			continue
		}
		if proj.LLMProviderID != "" && p.ID == proj.LLMProviderID {
			chosen = &p
			break
		}
		if chosen == nil && p.IsDefault {
			chosen = &p
		}
	}
	if chosen == nil {
		return req
	}
	var apiKey string
	if chosen.SecretID != "" && w.deps.Cipher != nil {
		if ct, nonce, err := w.deps.Repo.GetEncryptedSecret(ctx, orgID, chosen.SecretID); err == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
				apiKey = raw
			}
		}
	}
	baseURL := llm.RewriteLocalEndpointForContainer(chosen.BaseURL)
	if strings.TrimSpace(apiKey) == "" && !llm.IsLocalEndpoint(baseURL) {
		return req
	}
	model := chosen.DefaultModel
	if proj.LLMModelOverride != "" {
		model = proj.LLMModelOverride
	}
	return llm.ChatRequest{
		ProviderType:    chosen.ProviderType,
		BaseURL:         baseURL,
		Model:           model,
		APIKey:          apiKey,
		EnableWebSearch: chosen.EnableWebSearch,
	}
}

// refreshCodexSecret 解析并在临近过期时并发安全刷新 Codex 订阅 OAuth 令牌，成功后原子写回加密密钥库。
func (w *Worker) refreshCodexSecret(ctx context.Context, orgID, secretID, rawCred string) (llm.CodexTokenPayload, error) {
	if w.codexRefresher == nil {
		return llm.ParseCodexCredential(rawCred)
	}
	persist := func(pCtx context.Context, encoded string, expiresAt *time.Time) error {
		if secretID == "" || w.deps.Cipher == nil {
			return nil
		}
		ct, nonce, err := w.deps.Cipher.EncryptSecret(encoded)
		if err != nil {
			return err
		}
		return w.deps.Repo.UpdateEncryptedSecret(pCtx, orgID, secretID, ct, nonce, expiresAt)
	}
	return w.codexRefresher.EnsureFresh(ctx, orgID+":"+secretID, rawCred, persist)
}

// resolveSystemEngine 解析当前组织与项目生效的系统级 AI 引擎配置（builtin | codex | antigravity | codebuddy | cursor）。
// 项目显式指定了非 builtin 引擎时优先使用项目覆盖，否则使用组织默认系统引擎 ai_engine。
func (w *Worker) resolveSystemEngine(ctx context.Context, orgID string, proj domain.Project) engine.Config {
	settings, _ := w.deps.Repo.GetOrgSettings(ctx, orgID)

	engineType := domain.NormalizeSystemEngine(proj.AgentMode)
	if engineType == "" && strings.EqualFold(strings.TrimSpace(proj.AgentMode), "cli") {
		engineType = domain.NormalizeSystemEngine(proj.AgentCLIDriver)
	}
	if engineType == "" || engineType == domain.SystemEngineBuiltin {
		if orgEngine, ok := settings["ai_engine"].(string); ok {
			if norm := domain.NormalizeSystemEngine(orgEngine); norm != "" {
				engineType = norm
			}
		}
	}
	if engineType == "" {
		engineType = domain.SystemEngineBuiltin
	}

	cfg := engine.Config{Type: engineType}
	switch engineType {
	case domain.SystemEngineCodex:
		if am, ok := settings["codex_auth_mode"].(string); ok && strings.TrimSpace(am) != "" {
			cfg.AuthMode = strings.ToLower(strings.TrimSpace(am))
		} else {
			cfg.AuthMode = "oauth"
		}
		if m, ok := settings["codex_model"].(string); ok {
			cfg.Model = strings.TrimSpace(m)
		}
		if proj.LLMModelOverride != "" {
			cfg.Model = proj.LLMModelOverride
		}
		if u, ok := settings["codex_base_url"].(string); ok {
			cfg.BaseURL = strings.TrimSpace(u)
		}
		if o, ok := settings["codex_openai_org"].(string); ok {
			cfg.OpenAIOrg = strings.TrimSpace(o)
		}
		if p, ok := settings["codex_openai_project"].(string); ok {
			cfg.OpenAIProject = strings.TrimSpace(p)
		}
		if v, ok := settings["codex_azure_api_version"].(string); ok {
			cfg.AzureAPIVersion = strings.TrimSpace(v)
		}
		if eff, ok := settings["codex_reasoning_effort"].(string); ok {
			cfg.ReasoningEffort = engine.NormalizeReasoningEffort(domain.SystemEngineCodex, eff)
		}
		secretID, raw := w.resolveLatestSecretWithIDByKind(ctx, orgID, "engine_codex_creds")
		if raw != "" {
			if cfg.AuthMode == "oauth" {
				if refreshed, rerr := w.refreshCodexSecret(ctx, orgID, secretID, raw); rerr == nil {
					if b, merr := json.Marshal(refreshed); merr == nil {
						cfg.CredentialsPayload = string(b)
					} else {
						cfg.CredentialsPayload = raw
					}
				} else {
					cfg.CredentialsPayload = raw
				}
			} else {
				cfg.CredentialsPayload = raw
			}
		}
	case domain.SystemEngineAntigravity:
		if am, ok := settings["antigravity_auth_mode"].(string); ok && strings.TrimSpace(am) != "" {
			cfg.AuthMode = strings.ToLower(strings.TrimSpace(am))
		} else {
			cfg.AuthMode = "oauth_bundle"
		}
		if m, ok := settings["antigravity_model"].(string); ok {
			cfg.Model = strings.TrimSpace(m)
		}
		if p, ok := settings["antigravity_gcp_project"].(string); ok {
			cfg.GCPProject = strings.TrimSpace(p)
		}
		if loc, ok := settings["antigravity_gcp_location"].(string); ok {
			cfg.GCPLocation = antigravity.NormalizeGCPLocation(loc)
		}
		if eff, ok := settings["antigravity_reasoning_effort"].(string); ok {
			cfg.ReasoningEffort = engine.NormalizeReasoningEffort(domain.SystemEngineAntigravity, eff)
		}
		if proj.LLMModelOverride != "" {
			cfg.Model = proj.LLMModelOverride
		}
		_, cfg.CredentialsPayload = w.resolveLatestSecretWithIDByKind(ctx, orgID, "engine_antigravity_creds")
		// 当认证方式为 api_key 且未单独托管 Antigravity 密钥时，自动复用组织已配置的 Gemini API Key 渠道。
		if cfg.CredentialsPayload == "" && cfg.AuthMode == "api_key" {
			if providers, err := w.deps.Repo.ListLLMProviders(ctx, orgID); err == nil {
				for _, p := range providers {
					if p.Enabled && strings.EqualFold(p.ProviderType, "gemini") && p.SecretID != "" && w.deps.Cipher != nil {
						if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, p.SecretID); gerr == nil {
							if plain, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(plain) != "" {
								cfg.CredentialsPayload = strings.TrimSpace(plain)
								break
							}
						}
					}
				}
			}
		}
	case domain.SystemEngineCodeBuddy:
		if am, ok := settings["codebuddy_auth_mode"].(string); ok && strings.TrimSpace(am) != "" {
			cfg.AuthMode = strings.ToLower(strings.TrimSpace(am))
		} else {
			cfg.AuthMode = "api_key"
		}
		if m, ok := settings["codebuddy_model"].(string); ok {
			cfg.Model = strings.TrimSpace(m)
		}
		if env, ok := settings["codebuddy_internet_env"].(string); ok {
			cfg.CodeBuddyInternetEnv = codebuddy.NormalizeInternetEnv(env)
		}
		if cfg.CodeBuddyInternetEnv == "" {
			cfg.CodeBuddyInternetEnv = "internal"
		}
		if u, ok := settings["codebuddy_base_url"].(string); ok {
			cfg.BaseURL = strings.TrimSpace(u)
		}
		if eff, ok := settings["codebuddy_reasoning_effort"].(string); ok {
			cfg.ReasoningEffort = engine.NormalizeReasoningEffort(domain.SystemEngineCodeBuddy, eff)
		}
		if proj.LLMModelOverride != "" {
			cfg.Model = proj.LLMModelOverride
		}
		_, cfg.CredentialsPayload = w.resolveLatestSecretWithIDByKind(ctx, orgID, "engine_codebuddy_creds")
	case domain.SystemEngineCursor:
		if am, ok := settings["cursor_auth_mode"].(string); ok && strings.TrimSpace(am) != "" {
			cfg.AuthMode = strings.ToLower(strings.TrimSpace(am))
		} else {
			cfg.AuthMode = "api_key"
		}
		if m, ok := settings["cursor_model"].(string); ok {
			cfg.Model = strings.TrimSpace(m)
		}
		if eff, ok := settings["cursor_reasoning_effort"].(string); ok {
			cfg.ReasoningEffort = engine.NormalizeReasoningEffort(domain.SystemEngineCursor, eff)
		}
		if proj.LLMModelOverride != "" {
			cfg.Model = proj.LLMModelOverride
		}
		_, cfg.CredentialsPayload = w.resolveLatestSecretWithIDByKind(ctx, orgID, "engine_cursor_creds")
	}

	// 外部系统引擎同步注入当前组织与项目启用的 MCP 外部工具（凭据实时解密，仅在隔离沙箱内使用）。
	if cfg.IsExternal() {
		cfg.MCPServers = w.resolveEngineMCPServers(ctx, orgID, proj.ID)
	}
	return cfg
}

// resolveEngineMCPServers 加载并解密当前组织与项目启用的 MCP 外部工具配置，供外部系统引擎统一挂载。
func (w *Worker) resolveEngineMCPServers(ctx context.Context, orgID, projectID string) []engine.MCPServerConfig {
	servers, err := w.deps.Repo.ListMCPServers(ctx, orgID, projectID)
	if err != nil || len(servers) == 0 {
		return nil
	}
	out := make([]engine.MCPServerConfig, 0, len(servers))
	for _, srv := range servers {
		if !srv.Enabled {
			continue
		}
		var creds mcp.Credentials
		if srv.SecretID != "" && w.deps.Cipher != nil {
			if ct, nonce, serr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, srv.SecretID); serr == nil {
				if plain, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
					creds = mcp.ParseCredentials(plain)
				}
			}
		}
		authRaw := creds.AuthHeader
		if authRaw == "" {
			authRaw = srv.AuthHeader
		}
		hdrName, hdrVal := engine.SplitAuthHeader(authRaw)
		endpoint := strings.TrimSpace(srv.EndpointURL)
		if endpoint != "" {
			endpoint = llm.RewriteLocalEndpointForContainer(endpoint)
		}
		out = append(out, engine.MCPServerConfig{
			Name:           srv.Name,
			Transport:      srv.Transport,
			EndpointURL:    endpoint,
			AuthHeaderName: hdrName,
			AuthHeaderVal:  hdrVal,
			Command:        srv.Command,
			Args:           srv.Args,
			Env:            creds.Env,
		})
	}
	return out
}

// resolveLLMRequestForEngine 为需要直接调用 LLM 网关的阶段（内置引擎、控制面部署/记忆整理等）解析模型请求：
// 当当前系统引擎为 codex（OAuth / API Key）或 antigravity（API Key）时自动派生可用网关请求，否则走标准模型渠道解析。
func (w *Worker) resolveLLMRequestForEngine(ctx context.Context, orgID string, proj domain.Project, cfg engine.Config, preferTier string) llm.ChatRequest {
	switch cfg.EffectiveType() {
	case domain.SystemEngineCodex:
		if cred := strings.TrimSpace(cfg.CredentialsPayload); cred != "" {
			model := strings.TrimSpace(cfg.Model)
			if model == "" {
				model = "gpt-5.3-codex"
			}
			if cfg.AuthMode == "api_key" {
				return llm.ChatRequest{
					ProviderType: "openai_compat",
					Model:        model,
					APIKey:       cred,
				}
			}
			if parsed, err := llm.ParseCodexCredential(cred); err == nil && strings.TrimSpace(parsed.AccessToken) != "" {
				return llm.ChatRequest{
					ProviderType: "openai_codex",
					BaseURL:      llm.CodexDefaultBaseURL,
					Model:        model,
					APIKey:       parsed.AccessToken,
					AccountID:    parsed.AccountID,
				}
			}
		}
	case domain.SystemEngineAntigravity:
		if cfg.AuthMode == "api_key" && strings.TrimSpace(cfg.CredentialsPayload) != "" {
			model := strings.TrimSpace(cfg.Model)
			if model == "" {
				model = "gemini-2.5-pro"
			}
			return llm.ChatRequest{
				ProviderType: "gemini",
				Model:        model,
				APIKey:       strings.TrimSpace(cfg.CredentialsPayload),
			}
		}
	}
	return w.resolveLLMRequestTier(ctx, orgID, proj, preferTier)
}

func (w *Worker) hasReadySystemEngine(ctx context.Context, orgID string, proj domain.Project) bool {
	engine := w.resolveSystemEngine(ctx, orgID, proj)
	llmReq := w.resolveLLMRequestForEngine(ctx, orgID, proj, engine, "standard")
	return engine.IsReady(llmReq)
}

func (w *Worker) resolveLatestSecretWithIDByKind(ctx context.Context, orgID, kind string) (string, string) {
	if w.deps.Cipher == nil {
		return "", ""
	}
	secrets, err := w.deps.Repo.ListSecrets(ctx, orgID)
	if err != nil {
		return "", ""
	}
	for _, s := range secrets {
		if s.Kind == kind {
			if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, s.ID); gerr == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return s.ID, strings.TrimSpace(raw)
				}
			}
		}
	}
	return "", ""
}

// resolveSandboxDriver 统一返回平台部署配置的隔离沙箱驱动（docker / cloud）。
func (w *Worker) resolveSandboxDriver(_ context.Context, _ string) string {
	driver := strings.ToLower(strings.TrimSpace(w.deps.SandboxDriver))
	if driver == "" {
		return "docker"
	}
	return driver
}

// resolveProjectRuntimeEnv 统一解析项目运行时所需的应用环境变量（排除控制面保留键 DEPLOY_SSH_* / DEPLOY_NOTES / PINE_* / GIT_TOKEN）：
// - 明文变量直接使用；
// - 引用组织共享密钥池（SecretID 非空）时实时从加密密钥库解密并刷新 last_used_at；
// - 项目本地加密密文通过 GetProjectEnvVarRaw 解密还原。
// 返回注入进程的环境变量映射以及需要做日志脱敏的敏感值清单。
func (w *Worker) resolveProjectRuntimeEnv(ctx context.Context, orgID, projectID string, projectVars []domain.ProjectEnvVar) (map[string]string, []string) {
	out := make(map[string]string, len(projectVars))
	var secrets []string
	for _, ev := range projectVars {
		key := strings.TrimSpace(ev.Key)
		if key == "" || strings.HasPrefix(key, "DEPLOY_SSH_") || key == "DEPLOY_NOTES" || strings.HasPrefix(key, "PINE_") || key == "GIT_TOKEN" {
			continue
		}
		var val string
		isSec := ev.IsSecret || ev.SecretID != ""
		switch {
		case ev.SecretID != "":
			if w.deps.Cipher == nil {
				continue
			}
			ct, nonce, err := w.deps.Repo.GetEncryptedSecret(ctx, orgID, ev.SecretID)
			if err != nil {
				continue
			}
			raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce)
			if derr != nil {
				continue
			}
			val = raw
			_ = w.deps.Repo.TouchSecretUsed(ctx, orgID, ev.SecretID)
		case ev.IsSecret:
			plain, secID, err := w.deps.Repo.GetProjectEnvVarRaw(ctx, orgID, projectID, key)
			if err != nil {
				continue
			}
			if secID != "" && w.deps.Cipher != nil {
				if ct, nonce, serr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, secID); serr == nil {
					if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
						plain = raw
						_ = w.deps.Repo.TouchSecretUsed(ctx, orgID, secID)
					}
				}
			}
			val = plain
		default:
			val = ev.Value
		}
		out[key] = val
		if isSec && len(strings.TrimSpace(val)) >= 6 {
			secrets = append(secrets, val)
		}
	}
	return out, secrets
}

func (w *Worker) resolveProjectSecretOrPlain(ctx context.Context, orgID, projectID, key string) string {
	plain, secretID, err := w.deps.Repo.GetProjectEnvVarRaw(ctx, orgID, projectID, key)
	if err != nil {
		return ""
	}
	if plain != "" {
		return plain
	}
	if secretID != "" && w.deps.Cipher != nil {
		if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, secretID); gerr == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil {
				return raw
			}
		}
	}
	return ""
}

// resolveProjectGitToken 解析项目 Git 访问令牌：优先取最新的 git_credential 密钥，
// 其次回退项目显式绑定的 git_secret_id，最后兼容项目环境变量 GIT_TOKEN（与设置页连通性测试、PR 推码保持一致）。
func (w *Worker) resolveProjectGitToken(ctx context.Context, orgID, projectID string) string {
	if w.deps.Cipher == nil || projectID == "" {
		return ""
	}
	if secrets, err := w.deps.Repo.ListSecrets(ctx, orgID); err == nil {
		var latestID string
		var latestAt time.Time
		for _, sec := range secrets {
			if sec.ProjectID == projectID && sec.Kind == "git_credential" {
				if latestID == "" || sec.CreatedAt.After(latestAt) {
					latestID = sec.ID
					latestAt = sec.CreatedAt
				}
			}
		}
		if latestID != "" {
			if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, latestID); gerr == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
			}
		}
	}
	if det, derr := w.deps.Repo.GetProjectDetail(ctx, orgID, projectID); derr == nil && det != nil && det.Project.GitSecretID != "" {
		if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, det.Project.GitSecretID); gerr == nil {
			if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	plain, secretID, err := w.deps.Repo.GetProjectEnvVarRaw(ctx, orgID, projectID, "GIT_TOKEN")
	if err == nil {
		if strings.TrimSpace(plain) != "" {
			return strings.TrimSpace(plain)
		}
		if secretID != "" {
			if ct, nonce, gerr := w.deps.Repo.GetEncryptedSecret(ctx, orgID, secretID); gerr == nil {
				if raw, derr := w.deps.Cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
			}
		}
	}
	return ""
}

func (w *Worker) shouldAutoFix(ctx context.Context, orgID string) bool {
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return true
	}
	if v, ok := settings["auto_fix_tests"].(bool); ok {
		return v
	}
	return true
}

func (w *Worker) shouldAutoPreview(ctx context.Context, orgID string) bool {
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return true
	}
	if v, ok := settings["auto_preview"].(bool); ok {
		return v
	}
	return true
}

func (w *Worker) orgTaskTimeout(ctx context.Context, orgID string) time.Duration {
	const defaultTimeout = 20 * time.Minute
	settings, err := w.deps.Repo.GetOrgSettings(ctx, orgID)
	if err != nil {
		return defaultTimeout
	}
	if raw, ok := settings["task_timeout_min"]; ok {
		switch v := raw.(type) {
		case float64:
			if v >= 5 && v <= 60 {
				return time.Duration(v) * time.Minute
			}
		case int:
			if v >= 5 && v <= 60 {
				return time.Duration(v) * time.Minute
			}
		}
	}
	return defaultTimeout
}

// detectRuntimeStartSpec 根据项目显式配置与沙箱工作区（含多仓库 mount_path 子目录）的真实清单推断可执行的启动命令、端口与健康检查路径，
// 供动态应用及 Docker 沙箱中的静态 Web 项目在验收期真正启动可达服务。
func detectRuntimeStartSpec(ctx context.Context, sbx sandbox.Provider, sbxID string, projDet *store.ProjectDetail, profile domain.ProjectProfile) (startCmd string, appPort int, healthPath string) {
	appPort = 8080
	healthPath = "/"
	if profile.Type == "backend" {
		healthPath = "/api/health"
	}
	if projDet != nil {
		for _, env := range projDet.Environments {
			if env.Port > 0 {
				appPort = env.Port
				break
			}
		}
	}

	// 依次检查工作区根与各仓库 mount_path（含单托管仓库目录）。
	dirs := []string{""}
	seen := map[string]bool{"": true}
	addDir := func(d string) {
		d = strings.Trim(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(d), "\\", "/"), "./"), "/")
		if d == "." {
			d = ""
		}
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	if projDet != nil {
		for _, repo := range projDet.Project.Repositories {
			mp := domain.NormalizeMountPath(repo.MountPath)
			if mp == "" {
				mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
			}
			addDir(mp)
		}
		if slug := strings.TrimSpace(projDet.Project.Slug); slug != "" {
			addDir(slug)
		}
	}
	wrapDir := func(dir, cmd string) string {
		if dir == "" {
			return cmd
		}
		return "cd " + shellQuote(dir) + " && " + cmd
	}
	joinRel := func(dir, file string) string {
		if dir == "" {
			return file
		}
		return dir + "/" + file
	}

	for _, dir := range dirs {
		if raw, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "package.json")); err == nil {
			var pkg struct {
				Scripts      map[string]string `json:"scripts"`
				Dependencies map[string]string `json:"dependencies"`
			}
			if json.Unmarshal(raw, &pkg) == nil {
				if _, ok := pkg.Scripts["start"]; ok {
					return wrapDir(dir, "npm run start"), appPort, healthPath
				}
				if _, ok := pkg.Scripts["serve"]; ok {
					return wrapDir(dir, "npm run serve"), appPort, healthPath
				}
				if _, ok := pkg.Scripts["dev"]; ok {
					port := appPort
					if _, isVite := pkg.Dependencies["vite"]; isVite || strings.Contains(strings.ToLower(pkg.Scripts["dev"]), "vite") {
						if port == 8080 {
							port = 5173
						}
					}
					return wrapDir(dir, fmt.Sprintf("npm run dev -- --host 0.0.0.0 --port %d", port)), port, healthPath
				}
			}
		}
		if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "go.mod")); err == nil {
			if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, "main.go")); err == nil {
				return wrapDir(dir, "go run ."), appPort, healthPath
			}
			if entries, lerr := sbx.ListFiles(ctx, sbxID, joinRel(dir, "cmd")); lerr == nil {
				prefix := joinRel(dir, "cmd") + "/"
				for _, e := range entries {
					name := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(e.Path), "\\", "/"), "./")
					if rest, ok := strings.CutPrefix(name, prefix); ok {
						parts := strings.Split(rest, "/")
						if len(parts) >= 1 && parts[0] != "" {
							return wrapDir(dir, "go run ./cmd/"+parts[0]), appPort, healthPath
						}
					}
				}
			}
			return wrapDir(dir, "go run ./..."), appPort, healthPath
		}
		for _, candidate := range []string{"app.py", "main.py", "server.py"} {
			if _, err := sbx.ReadFile(ctx, sbxID, joinRel(dir, candidate)); err == nil {
				return wrapDir(dir, "python3 "+candidate), appPort, healthPath
			}
		}
	}

	// Docker 沙箱中的纯静态 Web 页面兜底：探测到 index.html 后在容器内起轻量子进程，供控制面预览与 chromedp 访问。
	if profile.SupportsWebPreview {
		for _, dir := range dirs {
			for _, sub := range []string{"dist", "build", "public", ""} {
				targetDir := dir
				if sub != "" {
					targetDir = joinRel(dir, sub)
				}
				if _, err := sbx.ReadFile(ctx, sbxID, joinRel(targetDir, "index.html")); err == nil {
					staticCmd := fmt.Sprintf(
						`if command -v python3 >/dev/null 2>&1; then exec python3 -m http.server %d --bind 0.0.0.0; `+
							`elif command -v node >/dev/null 2>&1; then exec node -e "const http=require('http'),fs=require('fs'),path=require('path');const mime={'.html':'text/html;charset=utf-8','.js':'application/javascript;charset=utf-8','.css':'text/css;charset=utf-8','.json':'application/json','.svg':'image/svg+xml','.png':'image/png','.jpg':'image/jpeg','.ico':'image/x-icon'};http.createServer((req,res)=>{const u=(req.url||'/').split('?')[0];let p=path.resolve('.',u==='/'?'index.html':u.replace(/^\/+/, ''));if(!p.startsWith(process.cwd())){res.writeHead(403);return res.end();}fs.readFile(p,(e,d)=>{if(e){res.writeHead(404);return res.end('Not Found');}res.writeHead(200,{'Content-Type':mime[path.extname(p).toLowerCase()]||'application/octet-stream'});res.end(d);});}).listen(%d,'0.0.0.0');"; fi`,
						appPort, appPort,
					)
					return wrapDir(targetDir, staticCmd), appPort, "/"
				}
			}
		}
	}
	return "", appPort, healthPath
}

func findStaticPreviewDir(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	for _, sub := range []string{"dist", "build", "public", "."} {
		dir := filepath.Join(workDir, sub)
		if info, err := os.Stat(filepath.Join(dir, "index.html")); err == nil && !info.IsDir() {
			return dir
		}
	}
	return ""
}

// findWorkspaceStaticPreviewDir 在沙箱根及各仓库 mount_path 子目录中查找静态入口，
// 避免多仓库工作区（如 /workspace/<mount_path>/index.html）遗漏可预览页面。
func findWorkspaceStaticPreviewDir(workDir string, repos []domain.ProjectRepository) string {
	if dir := findStaticPreviewDir(workDir); dir != "" {
		return dir
	}
	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		if dir := findStaticPreviewDir(filepath.Join(workDir, filepath.FromSlash(mp))); dir != "" {
			return dir
		}
	}
	return ""
}

// findWorkspaceDockerfileDir 在发布根目录及各仓库 mount_path 子目录中查找 Dockerfile 所在目录。
func findWorkspaceDockerfileDir(workDir string, repos []domain.ProjectRepository) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	if info, err := os.Stat(filepath.Join(workDir, "Dockerfile")); err == nil && !info.IsDir() {
		return workDir
	}
	for _, repo := range repos {
		mp := domain.NormalizeMountPath(repo.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
		}
		subDir := filepath.Join(workDir, filepath.FromSlash(mp))
		if info, err := os.Stat(filepath.Join(subDir, "Dockerfile")); err == nil && !info.IsDir() {
			return subDir
		}
	}
	return ""
}

func inferStackFromChanges(changes []domain.FileChange) ([]string, string) {
	hasHTML, hasJS, hasTS, hasGo, hasPy := false, false, false, false, false
	for _, fc := range changes {
		p := strings.ToLower(fc.Path)
		switch {
		case strings.HasSuffix(p, ".html"):
			hasHTML = true
		case strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx"):
			hasTS = true
		case strings.HasSuffix(p, ".js") || strings.HasSuffix(p, ".jsx") || strings.HasSuffix(p, "package.json"):
			hasJS = true
		case strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "go.mod"):
			hasGo = true
		case strings.HasSuffix(p, ".py") || strings.HasSuffix(p, "requirements.txt"):
			hasPy = true
		}
	}
	var stack []string
	var img string
	if hasGo {
		stack = append(stack, "Go 1.27")
		img = "pine-sbx/go:1.27"
	}
	if hasTS {
		stack = append(stack, "TypeScript")
		if img == "" {
			img = "pine-sbx/node:22"
		}
	} else if hasJS {
		stack = append(stack, "JavaScript")
		if img == "" {
			img = "pine-sbx/node:22"
		}
	}
	if hasPy {
		stack = append(stack, "Python")
		if img == "" {
			img = "pine-sbx/python:3.12"
		}
	}
	if hasHTML {
		stack = append(stack, "HTML5")
		if img == "" {
			img = "nginx:alpine"
		}
	}
	return stack, img
}

// payloadAutoFixRound 从任务 payload 解析自动修复轮次 verify_autofix_round。
// 任务经 JSON 反序列化时数字为 float64，内存构造时为 int 或 int64，缺失或非法值统一视为 0。
func payloadAutoFixRound(payload map[string]any) int {
	if payload == nil {
		return 0
	}
	switch v := payload["verify_autofix_round"].(type) {
	case int:
		if v > 0 {
			return v
		}
	case int32:
		if v > 0 {
			return int(v)
		}
	case int64:
		if v > 0 {
			return int(v)
		}
	case float64:
		if v > 0 {
			return int(v)
		}
	case json.Number:
		if n, err := v.Int64(); err == nil && n > 0 {
			return int(n)
		}
	}
	return 0
}

// nextAutoFixRound 根据当前已触发的自动修复轮次计算下一轮编号。
// 仅当当前轮次小于统一上限 maxAutoFixRounds 时允许继续自动修复，返回 (下一轮编号, true)；
// 达到上限时返回 (当前轮次, false)，调用方必须停止自动回炉并交人工处理。
func nextAutoFixRound(current int) (int, bool) {
	if current < 0 {
		current = 0
	}
	if current >= maxAutoFixRounds {
		return current, false
	}
	return current + 1, true
}

// autoFixLimitMessage 生成自动修复达到轮次上限后的失败说明，并保留最近一次失败原因供人工排查。
func autoFixLimitMessage(detail string) string {
	msg := fmt.Sprintf("自动修复已达轮次上限（%d 轮），已停止继续自动回炉，请人工介入排查", maxAutoFixRounds)
	if d := strings.TrimSpace(detail); d != "" {
		if runes := []rune(d); len(runes) > 1500 {
			d = string(runes[:1500]) + "…"
		}
		msg += "。最后一次失败原因：" + d
	}
	return msg
}

// buildVerifyDiffContext 从当前开发轮次的 FileChanges 提取变更文件清单、内联 Unified Diff 与风险特征，
// 供独立验收智能体直接审阅（避免重复跑 git diff）并决定走 Tier 1 快速审阅或 Tier 2 深度核验。
// 对各语言生态通用的依赖锁文件与大体积构建/压缩生成物执行路径保留但 Diff 折叠，
// 防止非手写变更误触发 Diff 截断或行数超限而绕过 Tier 1 快速审阅。
func buildVerifyDiffContext(fileChanges []domain.FileChange, runID string, maxRunes int) ([]string, string, bool, int, bool) {
	selected := make([]domain.FileChange, 0, len(fileChanges))
	if runID != "" {
		for _, fc := range fileChanges {
			if fc.RunID == runID {
				selected = append(selected, fc)
			}
		}
	}
	if len(selected) == 0 {
		selected = fileChanges
	}

	changedPaths := make([]string, 0, len(selected))
	var diffSB strings.Builder
	usedRunes := 0
	truncated := false
	changedLines := 0
	hasCorePath := false

	for _, fc := range selected {
		changedPaths = append(changedPaths, fmt.Sprintf("%s (+%d/-%d)", fc.Path, fc.Additions, fc.Deletions))
		if fc.IsCorePath {
			hasCorePath = true
		}
		patch := strings.TrimSpace(fc.Patch)
		if isGeneratedOrLockFile(fc.Path, patch, fc.Additions+fc.Deletions) {
			foldNote := fmt.Sprintf("=== %s (%s, +%d/-%d，锁文件或大体积生成物已折叠) ===\n\n", fc.Path, fc.ChangeType, fc.Additions, fc.Deletions)
			foldRunes := len([]rune(foldNote))
			if maxRunes <= 0 || usedRunes+foldRunes <= maxRunes {
				diffSB.WriteString(foldNote)
				usedRunes += foldRunes
			}
			continue
		}
		changedLines += fc.Additions + fc.Deletions
		if patch == "" || truncated {
			if patch != "" && truncated {
				truncated = true
			}
			continue
		}
		header := fmt.Sprintf("=== %s (%s, +%d/-%d) ===\n", fc.Path, fc.ChangeType, fc.Additions, fc.Deletions)
		block := header + patch + "\n\n"
		blockRunes := []rune(block)
		if maxRunes > 0 && usedRunes+len(blockRunes) > maxRunes {
			remain := max(0, maxRunes-usedRunes)
			if remain > 0 {
				diffSB.WriteString(string(blockRunes[:remain]))
				diffSB.WriteString("\n...（Diff 已截断）\n")
			}
			truncated = true
			continue
		}
		diffSB.WriteString(block)
		usedRunes += len(blockRunes)
	}
	return changedPaths, strings.TrimSpace(diffSB.String()), truncated, changedLines, hasCorePath
}

// isGeneratedOrLockFile 按跨语言通用特征识别依赖锁文件、编译/打包生成物与超长压缩单行文件，
// 避免此类非手写内容占据验证上下文预算或误触发深度核验。
func isGeneratedOrLockFile(relPath, patch string, totalLines int) bool {
	norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "./"))
	base := filepath.Base(norm)
	switch base {
	case "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb",
		"go.sum", "cargo.lock", "poetry.lock", "pipfile.lock", "uv.lock",
		"composer.lock", "gemfile.lock", "pubspec.lock", "podfile.lock", "flake.lock":
		return true
	}
	for _, suffix := range []string{".min.js", ".min.css", ".map", ".pb.go", "_generated.go", ".snap", ".wasm"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	for seg := range strings.SplitSeq(norm, "/") {
		switch seg {
		case "dist", "build", "vendor", "node_modules", ".next", "target":
			return true
		}
	}
	// 大体积压缩或内联生成物（单份补丁超过 16KB 且包含超长压缩单行或大段机器生成内容）自动折叠。
	if len(patch) > 16*1024 {
		for line := range strings.SplitSeq(patch, "\n") {
			if len(line) > 1500 {
				return true
			}
		}
		if totalLines > 1000 && (strings.HasSuffix(base, ".html") || strings.HasSuffix(base, ".svg") || strings.HasSuffix(base, ".json")) {
			return true
		}
	}
	return false
}

// buildVerifyGateSummary 汇总自动化门禁已执行的客观检查项，供独立验收智能体快速了解已验证事实、避免重复执行相同测试。
func buildVerifyGateSummary(report *testgate.GateReport) string {
	if report == nil || len(report.Checks) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, ck := range report.Checks {
		meta := ck.Status
		if ck.DurationMS > 0 {
			meta = fmt.Sprintf("%s · %dms", ck.Status, ck.DurationMS)
		}
		if cmd := strings.TrimSpace(ck.Command); cmd != "" {
			fmt.Fprintf(&sb, "- [%s] %s（命令：%s）：%s\n", meta, ck.Title, cmd, ck.Summary)
		} else {
			fmt.Fprintf(&sb, "- [%s] %s：%s\n", meta, ck.Title, ck.Summary)
		}
	}
	return strings.TrimSpace(sb.String())
}

// backendProbeBaseURL 选择后端体检可真实访问的 http(s) 服务地址：
// 优先使用沙箱 StartApp 返回的内部服务地址，其次仅在报告中的预览地址本身以 http(s) 开头时使用；
// 相对路由（如 /preview/...）或空地址返回空串，由体检按“未执行真实接口探测”诚实降级，不伪造通过。
func backendProbeBaseURL(previewServiceURL, previewURL string) string {
	for _, candidate := range []string{previewServiceURL, previewURL} {
		u := strings.TrimSpace(candidate)
		lower := strings.ToLower(u)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return u
		}
	}
	return ""
}

// buildGateSpec 由项目配置与需求上下文构建门禁规格：
// 显式安装命令取项目 InstallCmd（留空时由门禁自动探测）；基线哈希来自可信 Git 基线，缺失时退回路径规则。
func buildGateSpec(sandboxID, workDir string, projDet *store.ProjectDetail, reqDet *store.RequirementDetail, baselineHashes map[string]string) testgate.GateSpec {
	spec := testgate.GateSpec{
		SandboxID:      sandboxID,
		WorkDir:        workDir,
		BaselineHashes: baselineHashes,
	}
	if projDet != nil {
		spec.InstallCmd = projDet.Project.InstallCmd
		spec.BuildCmd = projDet.Project.BuildCmd
		spec.TestCmd = projDet.Project.TestCmd
	}
	if reqDet != nil {
		spec.Changed = reqDet.FileChanges
	}
	return spec
}
