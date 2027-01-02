// 系统 AI 引擎（builtin | codex | antigravity 三者平级）状态查询、Codex 设备码授权与托管凭据管理接口。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/antigravity"
	"pine/internal/engine/codebuddy"
	"pine/internal/engine/codex"
	"pine/internal/llm"
	"pine/internal/timeutil"
)

// handleGetAIEnginesStatus 返回当前组织五个平级系统 AI 引擎（builtin / codex / antigravity / codebuddy / cursor）的激活状态、真实 CLI 版本与可选模型列表。
func (s *Server) handleGetAIEnginesStatus(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	rawRefresh := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	forceRefresh := rawRefresh == "1" || rawRefresh == "true"
	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID, forceRefresh)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

func (s *Server) buildAIEnginesStatus(ctx context.Context, orgID string, forceRefresh ...bool) (map[string]any, error) {
	refresh := len(forceRefresh) > 0 && forceRefresh[0]
	var verSnap engine.OrgVersionsSnapshot
	if s.engineProber != nil {
		verSnap = s.engineProber.Probe(ctx, orgID, refresh)
	}
	verOf := func(key string) engine.EngineVersionInfo {
		if verSnap.Engines == nil {
			return engine.EngineVersionInfo{}
		}
		return verSnap.Engines[key]
	}
	settings, _ := s.repo.GetOrgSettings(ctx, orgID)
	secrets, _ := s.repo.ListSecrets(ctx, orgID)
	providers, _ := s.repo.ListLLMProviders(ctx, orgID)

	activeEngine := domain.SystemEngineBuiltin
	if raw, ok := settings["ai_engine"].(string); ok {
		if norm := domain.NormalizeSystemEngine(raw); norm != "" {
			activeEngine = norm
		}
	}

	// 1. 内置 Thin Harness 就绪态（平台内置引擎或组织已启用模型渠道）
	builtinReady := false
	builtinProviderName := ""
	builtinModel := ""
	if engines, err := s.repo.ListAIEngines(ctx); err == nil {
		if eng, _, ok := llm.SelectPlatformEngine(engines, "standard"); ok {
			builtinReady = true
			builtinProviderName = "平台内置引擎 (" + eng.Code + ")"
			builtinModel = eng.Model
		}
	}
	enabledProviders := 0
	hasGeminiProvider := false
	for i := range providers {
		p := providers[i]
		if !p.Enabled {
			continue
		}
		enabledProviders++
		if strings.EqualFold(p.ProviderType, "gemini") && p.SecretID != "" {
			hasGeminiProvider = true
		}
		if p.IsDefault && (p.SecretID != "" || llm.IsLocalEndpoint(p.BaseURL)) {
			builtinReady = true
			builtinProviderName = p.DisplayName
			builtinModel = p.DefaultModel
		}
	}
	if !builtinReady && enabledProviders > 0 {
		for i := range providers {
			p := providers[i]
			if p.Enabled && (p.SecretID != "" || llm.IsLocalEndpoint(p.BaseURL)) {
				builtinReady = true
				builtinProviderName = p.DisplayName
				builtinModel = p.DefaultModel
				break
			}
		}
	}

	// 2. 独立系统 AI 引擎（Codex / Antigravity / CodeBuddy / Cursor）托管凭据状态
	var codexSecret, agSecret, codebuddySecret, cursorSecret *domain.SecretMeta
	for i := range secrets {
		switch secrets[i].Kind {
		case "engine_codex_creds":
			if codexSecret == nil {
				codexSecret = &secrets[i]
			}
		case "engine_antigravity_creds":
			if agSecret == nil {
				agSecret = &secrets[i]
			}
		case "engine_codebuddy_creds":
			if codebuddySecret == nil {
				codebuddySecret = &secrets[i]
			}
		case "engine_cursor_creds":
			if cursorSecret == nil {
				cursorSecret = &secrets[i]
			}
		}
	}

	codexAuthMode, _ := settings["codex_auth_mode"].(string)
	if codexAuthMode == "" {
		codexAuthMode = "oauth"
	}
	codexModel, _ := settings["codex_model"].(string)
	codexEffortRaw, _ := settings["codex_reasoning_effort"].(string)
	codexEffort := engine.NormalizeReasoningEffort(domain.SystemEngineCodex, codexEffortRaw)
	codexBaseURL, _ := settings["codex_base_url"].(string)
	codexOpenAIOrg, _ := settings["codex_openai_org"].(string)
	codexOpenAIProject, _ := settings["codex_openai_project"].(string)
	codexAzureAPIVersion, _ := settings["codex_azure_api_version"].(string)
	codexEmail := ""
	codexExpiresAt := ""
	codexUpdatedAt := ""
	codexPlainCred := ""
	if codexSecret != nil {
		codexUpdatedAt = timeutil.InLocal(codexSecret.CreatedAt).Format(time.RFC3339)
		if codexSecret.ExpiresAt != nil {
			codexExpiresAt = timeutil.InLocal(*codexSecret.ExpiresAt).Format(time.RFC3339)
		}
		if s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, codexSecret.ID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
					codexPlainCred = strings.TrimSpace(raw)
					if codexAuthMode == "oauth" {
						if parsed, perr := llm.ParseCodexCredential(raw); perr == nil {
							codexEmail = parsed.Email
							if !parsed.ExpiresAt.IsZero() {
								codexExpiresAt = timeutil.InLocal(parsed.ExpiresAt).Format(time.RFC3339)
							}
						}
					}
				}
			}
		}
	}

	agAuthMode, _ := settings["antigravity_auth_mode"].(string)
	if agAuthMode == "" {
		agAuthMode = "oauth_bundle"
	}
	agModel, _ := settings["antigravity_model"].(string)
	agEffortRaw, _ := settings["antigravity_reasoning_effort"].(string)
	agEffort := engine.NormalizeReasoningEffort(domain.SystemEngineAntigravity, agEffortRaw)
	agGCPProject, _ := settings["antigravity_gcp_project"].(string)
	agGCPProject = strings.TrimSpace(agGCPProject)
	agGCPLocationRaw, _ := settings["antigravity_gcp_location"].(string)
	agGCPLocation := antigravity.NormalizeGCPLocation(agGCPLocationRaw)
	if agGCPLocation == "" {
		agGCPLocation = "global"
	}
	agADCType := ""
	agADCAccount := ""
	agReady := agSecret != nil || (agAuthMode == "api_key" && hasGeminiProvider)
	agSource := ""
	agUpdatedAt := ""
	agPlainCred := ""
	if agSecret != nil {
		agSource = agAuthMode
		agUpdatedAt = timeutil.InLocal(agSecret.CreatedAt).Format(time.RFC3339)
		if s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, agSecret.ID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
					agPlainCred = strings.TrimSpace(raw)
					if agAuthMode == "adc" {
						if meta, _, verr := antigravity.ValidateADC(raw, agGCPProject); verr == nil {
							agADCType = meta.Type
							agADCAccount = meta.ClientEmail
							if agGCPProject == "" {
								agGCPProject = meta.ProjectID
							}
						}
					}
				}
			}
		}
	} else if agAuthMode == "api_key" && hasGeminiProvider {
		agSource = "reused_gemini_provider"
		if s.cipher != nil {
			for i := range providers {
				p := providers[i]
				if p.Enabled && strings.EqualFold(p.ProviderType, "gemini") && p.SecretID != "" {
					if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, p.SecretID); gerr == nil {
						if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
							agPlainCred = strings.TrimSpace(raw)
							break
						}
					}
				}
			}
		}
	}

	cbAuthMode, _ := settings["codebuddy_auth_mode"].(string)
	if cbAuthMode == "" {
		cbAuthMode = "api_key"
	}
	cbModel, _ := settings["codebuddy_model"].(string)
	cbEffortRaw, _ := settings["codebuddy_reasoning_effort"].(string)
	cbEffort := engine.NormalizeReasoningEffort(domain.SystemEngineCodeBuddy, cbEffortRaw)
	cbInternetEnvRaw, _ := settings["codebuddy_internet_env"].(string)
	cbInternetEnv := codebuddy.NormalizeInternetEnv(cbInternetEnvRaw)
	if cbInternetEnv == "" {
		cbInternetEnv = "internal"
	}
	cbBaseURL, _ := settings["codebuddy_base_url"].(string)
	cbUpdatedAt := ""
	if codebuddySecret != nil {
		cbUpdatedAt = timeutil.InLocal(codebuddySecret.CreatedAt).Format(time.RFC3339)
	}

	cursorAuthMode, _ := settings["cursor_auth_mode"].(string)
	if cursorAuthMode == "" {
		cursorAuthMode = "api_key"
	}
	cursorModel, _ := settings["cursor_model"].(string)
	cursorEffortRaw, _ := settings["cursor_reasoning_effort"].(string)
	cursorEffort := engine.NormalizeReasoningEffort(domain.SystemEngineCursor, cursorEffortRaw)
	cursorUpdatedAt := ""
	cursorPlainCred := ""
	if cursorSecret != nil {
		cursorUpdatedAt = timeutil.InLocal(cursorSecret.CreatedAt).Format(time.RFC3339)
		if s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, cursorSecret.ID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
					cursorPlainCred = strings.TrimSpace(raw)
				}
			}
		}
	}

	codexVer := verOf(domain.SystemEngineCodex)
	agVer := verOf(domain.SystemEngineAntigravity)
	cbVer := verOf(domain.SystemEngineCodeBuddy)
	curVer := verOf(domain.SystemEngineCursor)

	// 并发自动拉取已就绪外部引擎的真实可用模型列表（命中缓存零开销，不可达时静默降级推荐目录）。
	codexModels := engine.ModelsForEngine(domain.SystemEngineCodex, codexAuthMode)
	codexModelsSource := "catalog"
	agModels := engine.ModelsForEngine(domain.SystemEngineAntigravity, agAuthMode)
	agModelsSource := "catalog"
	cursorModels := engine.ModelsForEngine(domain.SystemEngineCursor, cursorAuthMode)
	cursorModelsSource := "catalog"
	if s.engineProber != nil {
		var wg sync.WaitGroup
		wg.Go(func() {
			codexModels, codexModelsSource = s.engineProber.DiscoverModels(ctx, engine.LiveModelQuery{
				OrgID:        orgID,
				EngineType:   domain.SystemEngineCodex,
				AuthMode:     codexAuthMode,
				BaseURL:      strings.TrimSpace(codexBaseURL),
				Credentials:  codexPlainCred,
				Installed:    codexVer.Installed,
				ForceRefresh: refresh,
			}, codexAuthMode)
		})
		wg.Go(func() {
			agModels, agModelsSource = s.engineProber.DiscoverModels(ctx, engine.LiveModelQuery{
				OrgID:        orgID,
				EngineType:   domain.SystemEngineAntigravity,
				AuthMode:     agAuthMode,
				Credentials:  agPlainCred,
				GCPProject:   agGCPProject,
				GCPLocation:  agGCPLocation,
				Installed:    agVer.Installed,
				ForceRefresh: refresh,
			}, agAuthMode)
		})
		wg.Go(func() {
			cursorModels, cursorModelsSource = s.engineProber.DiscoverModels(ctx, engine.LiveModelQuery{
				OrgID:        orgID,
				EngineType:   domain.SystemEngineCursor,
				AuthMode:     cursorAuthMode,
				Credentials:  cursorPlainCred,
				Installed:    curVer.Installed,
				ForceRefresh: refresh,
			}, cursorAuthMode)
		})
		wg.Wait()
	}

	return map[string]any{
		"active_engine": activeEngine,
		"builtin": map[string]any{
			"ready":          builtinReady,
			"provider_name":  builtinProviderName,
			"model":          builtinModel,
			"provider_count": enabledProviders,
		},
		"codex": map[string]any{
			"ready":              codexSecret != nil,
			"auth_mode":          codexAuthMode,
			"account_email":      codexEmail,
			"expires_at":         codexExpiresAt,
			"updated_at":         codexUpdatedAt,
			"model":              codexModel,
			"reasoning_effort":   codexEffort,
			"base_url":           strings.TrimSpace(codexBaseURL),
			"openai_org":         strings.TrimSpace(codexOpenAIOrg),
			"openai_project":     strings.TrimSpace(codexOpenAIProject),
			"azure_api_version":  strings.TrimSpace(codexAzureAPIVersion),
			"installed":          codexVer.Installed,
			"cli_version":        codexVer.Version,
			"version_checked_at": codexVer.CheckedAt,
			"available_models":   codexModels,
			"models_source":      codexModelsSource,
		},
		"antigravity": map[string]any{
			"ready":              agReady,
			"auth_mode":          agAuthMode,
			"source":             agSource,
			"model":              agModel,
			"reasoning_effort":   agEffort,
			"updated_at":         agUpdatedAt,
			"has_gemini_api_key": hasGeminiProvider,
			"gcp_project":        agGCPProject,
			"gcp_location":       agGCPLocation,
			"adc_type":           agADCType,
			"adc_account":        agADCAccount,
			"installed":          agVer.Installed,
			"cli_version":        agVer.Version,
			"version_checked_at": agVer.CheckedAt,
			"available_models":   agModels,
			"models_source":      agModelsSource,
		},
		"codebuddy": map[string]any{
			"ready":                   codebuddySecret != nil,
			"auth_mode":               cbAuthMode,
			"internet_env":            cbInternetEnv,
			"base_url":                strings.TrimSpace(cbBaseURL),
			"model":                   strings.TrimSpace(cbModel),
			"reasoning_effort":        cbEffort,
			"updated_at":              cbUpdatedAt,
			"installed":               cbVer.Installed,
			"cli_version":             cbVer.Version,
			"version_checked_at":      cbVer.CheckedAt,
			"available_models":        engine.ModelsForEngine(domain.SystemEngineCodeBuddy, cbInternetEnv),
			"models_source":           "catalog",
			"available_models_by_env": map[string]any{
				"internal": engine.ModelsForEngine(domain.SystemEngineCodeBuddy, "internal"),
				"global":   engine.ModelsForEngine(domain.SystemEngineCodeBuddy, "global"),
			},
		},
		"cursor": map[string]any{
			"ready":              cursorSecret != nil,
			"auth_mode":          cursorAuthMode,
			"model":              strings.TrimSpace(cursorModel),
			"reasoning_effort":   cursorEffort,
			"updated_at":         cursorUpdatedAt,
			"installed":          curVer.Installed,
			"cli_version":        curVer.Version,
			"version_checked_at": curVer.CheckedAt,
			"available_models":   cursorModels,
			"models_source":      cursorModelsSource,
		},
	}, nil
}

// handleCodexEngineDeviceStart 启动 OpenAI Codex 系统引擎的设备码 OAuth 授权流程（无需本机回环回调）。
func (s *Server) handleCodexEngineDeviceStart(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := llm.StartCodexDeviceAuth(ctx, nil)
	if err != nil {
		return apperr.BadRequest("CODEX_DEVICE_START_FAILED", err.Error())
	}
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

// handleCodexEngineDevicePoll 轮询 Codex 设备码授权状态；授权成功后加密托管凭据并返回三引擎最新状态。
func (s *Server) handleCodexEngineDevicePoll(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		DeviceAuthID string `json:"device_auth_id"`
		UserCode     string `json:"user_code"`
		Model        string `json:"model"`
		Activate     bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.DeviceAuthID) == "" || strings.TrimSpace(body.UserCode) == "" {
		return apperr.Validation("缺少设备授权标识或用户验证码", map[string]string{"device_auth_id": "必填", "user_code": "必填"})
	}

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	pollRes, err := llm.PollCodexDeviceAuth(ctx, nil, body.DeviceAuthID, body.UserCode)
	if err != nil {
		return apperr.BadRequest("CODEX_DEVICE_POLL_FAILED", err.Error())
	}
	if pollRes.Status != "authorized" {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":  "pending",
			"message": pollRes.Message,
		}, reqID)
		return nil
	}

	encoded, err := json.Marshal(pollRes.Payload)
	if err != nil {
		return err
	}
	var exp *time.Time
	if !pollRes.Payload.ExpiresAt.IsZero() {
		t := timeutil.InLocal(pollRes.Payload.ExpiresAt)
		exp = &t
	}
	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_codex_creds", "Codex Engine Credentials", string(encoded), exp); err != nil {
		return err
	}

	patch := map[string]any{"codex_auth_mode": "oauth"}
	if strings.TrimSpace(body.Model) != "" {
		patch["codex_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineCodex
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.codex_connect", "org", org.OrganizationID,
		"通过设备码授权绑定 OpenAI Codex 系统引擎",
		map[string]any{"auth_mode": "oauth", "model": strings.TrimSpace(body.Model), "activate": body.Activate})

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "authorized",
		"message":       "OpenAI Codex 订阅授权成功并已加密托管",
		"account_email": pollRes.Payload.Email,
		"engines":       status,
	}, reqID)
	return nil
}

// handleSaveCodexEngineCredentials 校验并加密保存 OpenAI Codex 系统引擎凭据（ChatGPT auth.json / OpenAI API Key / Azure OpenAI）。
func (s *Server) handleSaveCodexEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthMode        string `json:"auth_mode"` // oauth | api_key | azure
		Credentials     string `json:"credentials"`
		Model           string `json:"model"`
		BaseURL         string `json:"base_url"`
		OpenAIOrg       string `json:"openai_org"`
		OpenAIProject   string `json:"openai_project"`
		AzureAPIVersion string `json:"azure_api_version"`
		Activate        bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	authMode := strings.ToLower(strings.TrimSpace(body.AuthMode))
	if authMode == "" {
		authMode = "oauth"
	}
	switch authMode {
	case "oauth", "api_key", "azure":
	default:
		return apperr.Validation("不支持的 Codex 认证方式："+authMode, map[string]string{"auth_mode": "仅支持 oauth | api_key | azure"})
	}
	trimmed := strings.TrimSpace(body.Credentials)
	if trimmed == "" {
		return apperr.Validation("凭据内容不能为空", map[string]string{"credentials": "必填"})
	}

	toStore := trimmed
	var exp *time.Time
	patch := map[string]any{"codex_auth_mode": authMode}
	auditMeta := map[string]any{"auth_mode": authMode, "model": strings.TrimSpace(body.Model)}

	switch authMode {
	case "oauth":
		payload, err := llm.ParseCodexCredential(trimmed)
		if err != nil {
			return apperr.Validation("Codex auth.json 凭据格式无效："+err.Error(), map[string]string{"credentials": err.Error()})
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		toStore = string(encoded)
		if !payload.ExpiresAt.IsZero() {
			t := timeutil.InLocal(payload.ExpiresAt)
			exp = &t
		}
	case "api_key":
		if len(trimmed) < 10 {
			return apperr.Validation("OpenAI API Key 长度无效", map[string]string{"credentials": "无效密钥"})
		}
		baseURL, berr := codex.NormalizeBaseURL(body.BaseURL, false)
		if berr != nil {
			return apperr.Validation(berr.Error(), map[string]string{"base_url": berr.Error()})
		}
		orgIDHeader, oerr := codex.ValidateIdentifier(body.OpenAIOrg, "OpenAI Organization ID")
		if oerr != nil {
			return apperr.Validation(oerr.Error(), map[string]string{"openai_org": oerr.Error()})
		}
		projIDHeader, perr := codex.ValidateIdentifier(body.OpenAIProject, "OpenAI Project ID")
		if perr != nil {
			return apperr.Validation(perr.Error(), map[string]string{"openai_project": perr.Error()})
		}
		patch["codex_base_url"] = baseURL
		patch["codex_openai_org"] = orgIDHeader
		patch["codex_openai_project"] = projIDHeader
		patch["codex_azure_api_version"] = ""
		if baseURL != "" {
			auditMeta["base_url"] = baseURL
		}
		if orgIDHeader != "" {
			auditMeta["openai_org"] = orgIDHeader
		}
		if projIDHeader != "" {
			auditMeta["openai_project"] = projIDHeader
		}
	case "azure":
		if len(trimmed) < 10 {
			return apperr.Validation("Azure OpenAI API Key 长度无效", map[string]string{"credentials": "无效密钥"})
		}
		baseURL, berr := codex.NormalizeBaseURL(body.BaseURL, true)
		if berr != nil {
			return apperr.Validation(berr.Error(), map[string]string{"base_url": berr.Error()})
		}
		if baseURL == "" {
			return apperr.Validation("请填写 Azure OpenAI 端点地址（例如 https://your-resource.openai.azure.com/openai/v1）", map[string]string{"base_url": "必填"})
		}
		if strings.TrimSpace(body.Model) == "" {
			return apperr.Validation("Azure OpenAI 模式必须填写模型部署名（Deployment Name）", map[string]string{"model": "必填"})
		}
		apiVer, verr := codex.ValidateIdentifier(body.AzureAPIVersion, "Azure API Version")
		if verr != nil {
			return apperr.Validation(verr.Error(), map[string]string{"azure_api_version": verr.Error()})
		}
		patch["codex_base_url"] = baseURL
		patch["codex_azure_api_version"] = apiVer
		patch["codex_openai_org"] = ""
		patch["codex_openai_project"] = ""
		auditMeta["base_url"] = baseURL
		if apiVer != "" {
			auditMeta["azure_api_version"] = apiVer
		}
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_codex_creds", "Codex Engine Credentials", toStore, exp); err != nil {
		return err
	}
	if strings.TrimSpace(body.Model) != "" {
		patch["codex_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineCodex
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.codex_credentials", "org", org.OrganizationID,
		fmt.Sprintf("更新 OpenAI Codex 系统引擎凭据（认证方式：%s）", authMode), auditMeta)

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleAntigravityOAuthStart 启动一次性无头容器执行 `agy login --no-browser`，返回官方 Google 订阅授权链接与短期会话 ID。
func (s *Server) handleAntigravityOAuthStart(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if s.agOAuth == nil {
		return apperr.New(http.StatusServiceUnavailable, "ANTIGRAVITY_OAUTH_UNAVAILABLE", "当前控制面未启用 Antigravity 无头授权管理器")
	}
	res, err := s.agOAuth.Start(r.Context(), org.OrganizationID)
	if err != nil {
		return apperr.BadRequest("ANTIGRAVITY_OAUTH_START_FAILED", err.Error())
	}
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

// handleAntigravityOAuthComplete 提交 Google OAuth 授权码（或完整回调 URL），校验登录成功后自动打包加密托管组织级订阅凭据。
func (s *Server) handleAntigravityOAuthComplete(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if s.agOAuth == nil {
		return apperr.New(http.StatusServiceUnavailable, "ANTIGRAVITY_OAUTH_UNAVAILABLE", "当前控制面未启用 Antigravity 无头授权管理器")
	}
	var body struct {
		SessionID string `json:"session_id"`
		Code      string `json:"code"`
		Model     string `json:"model"`
		Activate  bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.SessionID) == "" || strings.TrimSpace(body.Code) == "" {
		return apperr.Validation("请填写授权码或完整回调 URL", map[string]string{"session_id": "必填", "code": "必填"})
	}

	bundleB64, err := s.agOAuth.Complete(r.Context(), org.OrganizationID, body.SessionID, body.Code)
	if err != nil {
		return apperr.BadRequest("ANTIGRAVITY_OAUTH_COMPLETE_FAILED", err.Error())
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_antigravity_creds", "Antigravity Engine Credentials", bundleB64, nil); err != nil {
		return err
	}
	patch := map[string]any{"antigravity_auth_mode": "oauth_bundle"}
	if strings.TrimSpace(body.Model) != "" {
		patch["antigravity_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineAntigravity
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.antigravity_oauth_connect", "org", org.OrganizationID,
		"通过无头 OAuth 授权绑定 Google Antigravity 组织级订阅凭据",
		map[string]any{"auth_mode": "oauth_bundle", "model": strings.TrimSpace(body.Model), "activate": body.Activate})

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleAntigravityOAuthCancel 取消并立即销毁进行中的临时 Antigravity 授权容器。
func (s *Server) handleAntigravityOAuthCancel(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		SessionID string `json:"session_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if s.agOAuth != nil && strings.TrimSpace(body.SessionID) != "" {
		s.agOAuth.Cancel(org.OrganizationID, body.SessionID)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"canceled": true}, reqID)
	return nil
}

// handleSaveAntigravityEngineCredentials 校验并加密托管 Google Antigravity 系统引擎凭据（订阅凭据包 / GCP ADC / Gemini API Key）。
func (s *Server) handleSaveAntigravityEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthMode    string `json:"auth_mode"` // oauth_bundle | adc | api_key
		Credentials string `json:"credentials"`
		Model       string `json:"model"`
		GCPProject  string `json:"gcp_project"`
		GCPLocation string `json:"gcp_location"`
		Activate    bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	authMode := strings.ToLower(strings.TrimSpace(body.AuthMode))
	if authMode == "" {
		authMode = "oauth_bundle"
	}
	switch authMode {
	case "oauth_bundle", "adc", "api_key":
	default:
		return apperr.Validation("不支持的 Antigravity 认证方式："+authMode, map[string]string{"auth_mode": "仅支持 oauth_bundle | adc | api_key"})
	}
	trimmed := strings.TrimSpace(body.Credentials)
	if trimmed == "" {
		return apperr.Validation("凭据内容不能为空", map[string]string{"credentials": "必填"})
	}

	toStore := trimmed
	patch := map[string]any{"antigravity_auth_mode": authMode}
	auditMeta := map[string]any{"auth_mode": authMode, "model": strings.TrimSpace(body.Model)}

	switch authMode {
	case "oauth_bundle":
		_, normalized, err := antigravity.ValidateBundle(trimmed)
		if err != nil {
			return apperr.Validation(err.Error(), map[string]string{"credentials": err.Error()})
		}
		toStore = normalized
	case "adc":
		adcMeta, normalizedADC, err := antigravity.ValidateADC(trimmed, body.GCPProject)
		if err != nil {
			return apperr.Validation(err.Error(), map[string]string{"credentials": err.Error()})
		}
		if adcMeta.ProjectID == "" {
			return apperr.Validation("请填写 Google Cloud Project ID，或上传包含 project_id / quota_project_id 的 ADC JSON", map[string]string{"gcp_project": "必填"})
		}
		loc := antigravity.NormalizeGCPLocation(body.GCPLocation)
		if loc == "" {
			return apperr.Validation("antigravity_gcp_location 仅支持 global | us | eu", map[string]string{"gcp_location": "无效值"})
		}
		toStore = normalizedADC
		patch["antigravity_gcp_project"] = adcMeta.ProjectID
		patch["antigravity_gcp_location"] = loc
		auditMeta["gcp_project"] = adcMeta.ProjectID
		auditMeta["gcp_location"] = loc
		auditMeta["adc_type"] = adcMeta.Type
		if adcMeta.ClientEmail != "" {
			auditMeta["adc_account"] = adcMeta.ClientEmail
		}
	case "api_key":
		if len(trimmed) < 10 {
			return apperr.Validation("Gemini API Key 长度无效", map[string]string{"credentials": "无效密钥"})
		}
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_antigravity_creds", "Antigravity Engine Credentials", toStore, nil); err != nil {
		return err
	}
	if strings.TrimSpace(body.Model) != "" {
		patch["antigravity_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineAntigravity
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.antigravity_credentials", "org", org.OrganizationID,
		fmt.Sprintf("更新 Google Antigravity 系统引擎凭据（认证方式：%s）", authMode), auditMeta)

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleSaveCodeBuddyEngineCredentials 校验并加密托管 CodeBuddy Code 系统引擎凭据（API Key / OAuth Bearer Token）。
func (s *Server) handleSaveCodeBuddyEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthMode    string `json:"auth_mode"`    // api_key | auth_token
		Credentials string `json:"credentials"`
		InternetEnv string `json:"internet_env"` // internal | global | cloudhosted | selfhosted | ioa
		BaseURL     string `json:"base_url"`
		Model       string `json:"model"`
		Activate    bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	authMode := strings.ToLower(strings.TrimSpace(body.AuthMode))
	if authMode == "" {
		authMode = "api_key"
	}
	switch authMode {
	case "api_key", "auth_token":
	default:
		return apperr.Validation("不支持的 CodeBuddy Code 认证方式："+authMode, map[string]string{"auth_mode": "仅支持 api_key | auth_token"})
	}
	trimmed := strings.TrimSpace(body.Credentials)
	if len(trimmed) < 8 {
		return apperr.Validation("CodeBuddy Code 凭据内容无效", map[string]string{"credentials": "必填且长度不少于 8 位"})
	}
	internetEnv := codebuddy.NormalizeInternetEnv(body.InternetEnv)
	if internetEnv == "" {
		return apperr.Validation("codebuddy_internet_env 仅支持 internal | global | cloudhosted | selfhosted | ioa", map[string]string{"internet_env": "无效值"})
	}
	baseURL, berr := codebuddy.NormalizeBaseURL(body.BaseURL)
	if berr != nil {
		return apperr.Validation(berr.Error(), map[string]string{"base_url": berr.Error()})
	}
	if (internetEnv == "cloudhosted" || internetEnv == "selfhosted") && baseURL == "" {
		return apperr.Validation("企业专属版或私有化部署必须填写企业服务端点地址", map[string]string{"base_url": "必填"})
	}
	if internetEnv != "cloudhosted" && internetEnv != "selfhosted" {
		baseURL = ""
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_codebuddy_creds", "CodeBuddy Engine Credentials", trimmed, nil); err != nil {
		return err
	}
	patch := map[string]any{
		"codebuddy_auth_mode":    authMode,
		"codebuddy_internet_env": internetEnv,
		"codebuddy_base_url":     baseURL,
	}
	if strings.TrimSpace(body.Model) != "" {
		patch["codebuddy_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineCodeBuddy
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	auditMeta := map[string]any{
		"auth_mode":    authMode,
		"internet_env": internetEnv,
		"model":        strings.TrimSpace(body.Model),
	}
	if baseURL != "" {
		auditMeta["base_url"] = baseURL
	}
	s.recordAudit(r.Context(), org, "ai_engine.codebuddy_credentials", "org", org.OrganizationID,
		fmt.Sprintf("更新 CodeBuddy Code 系统引擎凭据（认证方式：%s，环境：%s）", authMode, internetEnv), auditMeta)

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleSaveCursorEngineCredentials 校验并加密托管 Cursor CLI 系统引擎凭据（CURSOR_API_KEY）。
func (s *Server) handleSaveCursorEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthMode    string `json:"auth_mode"` // api_key
		Credentials string `json:"credentials"`
		Model       string `json:"model"`
		Activate    bool   `json:"activate"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	authMode := strings.ToLower(strings.TrimSpace(body.AuthMode))
	if authMode == "" {
		authMode = "api_key"
	}
	if authMode != "api_key" {
		return apperr.Validation("不支持的 Cursor 认证方式："+authMode, map[string]string{"auth_mode": "仅支持 api_key"})
	}
	trimmed := strings.TrimSpace(body.Credentials)
	if len(trimmed) < 10 {
		return apperr.Validation("Grok Build API Key 长度无效", map[string]string{"credentials": "无效密钥"})
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "engine_cursor_creds", "Grok Build Engine Credentials", trimmed, nil); err != nil {
		return err
	}
	patch := map[string]any{"cursor_auth_mode": authMode}
	if strings.TrimSpace(body.Model) != "" {
		patch["cursor_model"] = strings.TrimSpace(body.Model)
	}
	if body.Activate {
		patch["ai_engine"] = domain.SystemEngineCursor
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, patch); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.cursor_credentials", "org", org.OrganizationID,
		"更新 Grok Build 系统引擎凭据（认证方式：api_key）",
		map[string]any{"auth_mode": authMode, "model": strings.TrimSpace(body.Model)})

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleDeleteAIEngineCredentials 解绑并软删除指定系统 AI 引擎（codex / antigravity / codebuddy / cursor）的托管凭据。
func (s *Server) handleDeleteAIEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	engine := strings.ToLower(strings.TrimSpace(r.PathValue("engine")))
	var kind string
	switch engine {
	case domain.SystemEngineCodex:
		kind = "engine_codex_creds"
	case domain.SystemEngineAntigravity:
		kind = "engine_antigravity_creds"
	case domain.SystemEngineCodeBuddy:
		kind = "engine_codebuddy_creds"
	case domain.SystemEngineCursor:
		kind = "engine_cursor_creds"
	default:
		return apperr.Validation("不支持解绑该引擎凭据："+engine, map[string]string{"engine": "仅支持 codex | antigravity | codebuddy | cursor"})
	}
	if err := s.repo.DeleteSecretsByKind(r.Context(), org.OrganizationID, kind); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "ai_engine.delete_credentials", "org", org.OrganizationID,
		"解绑 "+engine+" 系统引擎托管凭据", map[string]any{"engine": engine})
	if s.engineProber != nil {
		s.engineProber.InvalidateModels(org.OrganizationID, engine)
	}

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleInstallAIEngineCLI 在隔离沙箱容器内为当前组织预安装或升级指定外部系统 AI 引擎 CLI 至最新版本，并刷新版本与可用模型。
func (s *Server) handleInstallAIEngineCLI(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	if s.engineProber == nil {
		return apperr.New(http.StatusServiceUnavailable, "ENGINE_PROBER_UNAVAILABLE", "当前控制面未启用外部引擎 CLI 管理器")
	}
	eng := domain.NormalizeSystemEngine(r.PathValue("engine"))
	switch eng {
	case domain.SystemEngineCodex, domain.SystemEngineAntigravity, domain.SystemEngineCodeBuddy, domain.SystemEngineCursor:
	default:
		return apperr.Validation("不支持安装该引擎 CLI："+r.PathValue("engine"), map[string]string{"engine": "仅支持 codex | antigravity | codebuddy | cursor"})
	}
	ver, err := s.engineProber.InstallOrUpgradeCLI(r.Context(), org.OrganizationID, eng)
	if err != nil {
		return apperr.BadRequest("ENGINE_CLI_INSTALL_FAILED", err.Error())
	}
	s.recordAudit(r.Context(), org, "ai_engine.install_cli", "org", org.OrganizationID,
		fmt.Sprintf("安装/升级 %s 系统引擎 CLI（版本：%s）", eng, ver.Version),
		map[string]any{"engine": eng, "cli_version": ver.Version})

	status, err := s.buildAIEnginesStatus(r.Context(), org.OrganizationID, true)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// resolveCodexAccessToken 在控制面侧解析并按需并发安全刷新 Codex 订阅令牌，刷新后写回加密密钥库。
func (s *Server) resolveCodexAccessToken(ctx context.Context, orgID, secretID, rawCred string) (llm.CodexTokenPayload, error) {
	if s.codexRefresher == nil {
		return llm.ParseCodexCredential(rawCred)
	}
	persist := func(pCtx context.Context, encoded string, expiresAt *time.Time) error {
		if secretID == "" || s.cipher == nil {
			return nil
		}
		ct, nonce, err := s.cipher.EncryptSecret(encoded)
		if err != nil {
			return err
		}
		return s.repo.UpdateEncryptedSecret(pCtx, orgID, secretID, ct, nonce, expiresAt)
	}
	return s.codexRefresher.EnsureFresh(ctx, orgID+":"+secretID, rawCred, persist)
}
