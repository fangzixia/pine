// Codex OAuth 设备码授权 / auth.json 导入，以及 Antigravity / Codex CLI 订阅凭据托管接口处理器。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pine/internal/agent"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/llm"
)

// handleCodexDeviceStart 启动 OpenAI ChatGPT / Codex 订阅的设备码 OAuth 授权流程（无需 localhost 回调）。
func (s *Server) handleCodexDeviceStart(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	res, err := llm.StartCodexDeviceAuth(ctx, nil)
	if err != nil {
		return apperr.BadRequest("CODEX_DEVICE_START_FAILED", err.Error())
	}
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

// handleCodexDevicePoll 轮询 OpenAI 设备码授权状态；授权成功后立即加密落库并自动创建 openai_codex 模型渠道。
func (s *Server) handleCodexDevicePoll(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		DeviceAuthID string `json:"device_auth_id"`
		UserCode     string `json:"user_code"`
		DisplayName  string `json:"display_name"`
		DefaultModel string `json:"default_model"`
		IsDefault    bool   `json:"is_default"`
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

	created, err := s.storeCodexSubscriptionProvider(r.Context(), org, pollRes.Payload, body.DisplayName, body.DefaultModel, body.IsDefault, "device_auth")
	if err != nil {
		return err
	}
	var expStr string
	if !pollRes.Payload.ExpiresAt.IsZero() {
		expStr = pollRes.Payload.ExpiresAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":        "authorized",
		"message":       "ChatGPT / Codex 订阅授权成功并已加密托管",
		"provider":      created,
		"account_email": pollRes.Payload.Email,
		"account_id":    pollRes.Payload.AccountID,
		"expires_at":    expStr,
	}, reqID)
	return nil
}

// handleCodexImport 校验并加密托管用户本机 ~/.codex/auth.json（或令牌 JSON），同时自动创建 openai_codex 模型渠道。
func (s *Server) handleCodexImport(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthJSON     string `json:"auth_json"`
		DisplayName  string `json:"display_name"`
		DefaultModel string `json:"default_model"`
		IsDefault    bool   `json:"is_default"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	payload, err := llm.ParseCodexCredential(body.AuthJSON)
	if err != nil {
		return apperr.Validation("Codex 凭据格式无效："+err.Error(), map[string]string{"auth_json": err.Error()})
	}
	created, err := s.storeCodexSubscriptionProvider(r.Context(), org, payload, body.DisplayName, body.DefaultModel, body.IsDefault, "import_auth_json")
	if err != nil {
		return err
	}
	var expStr string
	if !payload.ExpiresAt.IsZero() {
		expStr = payload.ExpiresAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"provider":      created,
		"account_email": payload.Email,
		"account_id":    payload.AccountID,
		"expires_at":    expStr,
	}, reqID)
	return nil
}

func (s *Server) storeCodexSubscriptionProvider(
	ctx context.Context,
	org *auth.OrgContext,
	payload llm.CodexTokenPayload,
	displayName, defaultModel string,
	isDefault bool,
	source string,
) (domain.OrgLLMProvider, error) {
	name := strings.TrimSpace(displayName)
	if name == "" {
		if payload.Email != "" {
			name = "Codex 订阅 (" + payload.Email + ")"
		} else {
			name = "OpenAI Codex 订阅"
		}
	}
	model := strings.TrimSpace(defaultModel)
	if model == "" {
		model = "gpt-5.3-codex"
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return domain.OrgLLMProvider{}, err
	}
	var exp *time.Time
	if !payload.ExpiresAt.IsZero() {
		t := payload.ExpiresAt.UTC()
		exp = &t
	}
	meta, err := s.authSvc.StoreSecret(ctx, org, "", "org", "llm_codex_oauth", name+" OAuth", string(encoded), exp)
	if err != nil {
		return domain.OrgLLMProvider{}, err
	}
	created, err := s.repo.CreateLLMProvider(ctx, domain.OrgLLMProvider{
		OrganizationID: org.OrganizationID,
		ProviderType:   "openai_codex",
		DisplayName:    name,
		BaseURL:        llm.CodexDefaultBaseURL,
		DefaultModel:   model,
		SecretID:       meta.ID,
		IsDefault:      isDefault,
		Enabled:        true,
	})
	if err != nil {
		return domain.OrgLLMProvider{}, err
	}
	s.recordAudit(ctx, org, "llm_provider.codex_connect", "llm_provider", created.ID,
		"绑定 Codex 订阅渠道 "+created.DisplayName,
		map[string]any{"source": source, "default_model": created.DefaultModel, "has_refresh_token": payload.RefreshToken != ""})
	return created, nil
}

// handleGetCLIEnginesStatus 返回当前组织的 Antigravity 与 Codex CLI 引擎凭据就绪状态与脱敏元数据（绝不回显明文）。
func (s *Server) handleGetCLIEnginesStatus(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	status, err := s.buildCLIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

func (s *Server) buildCLIEnginesStatus(ctx context.Context, orgID string) (map[string]any, error) {
	settings, _ := s.repo.GetOrgSettings(ctx, orgID)
	secrets, _ := s.repo.ListSecrets(ctx, orgID)
	providers, _ := s.repo.ListLLMProviders(ctx, orgID)

	agAuthMode, _ := settings["antigravity_auth_mode"].(string)
	if agAuthMode == "" {
		agAuthMode = "oauth_bundle"
	}
	agModel, _ := settings["antigravity_model"].(string)
	codexModel, _ := settings["codex_cli_model"].(string)

	var agSecret *domain.SecretMeta
	var codexCLISecret *domain.SecretMeta
	for i := range secrets {
		switch secrets[i].Kind {
		case "cli_antigravity_creds":
			if agSecret == nil {
				agSecret = &secrets[i]
			}
		case "cli_codex_creds":
			if codexCLISecret == nil {
				codexCLISecret = &secrets[i]
			}
		}
	}

	hasGeminiProvider := false
	var codexProvider *domain.OrgLLMProvider
	for i := range providers {
		if !providers[i].Enabled {
			continue
		}
		if strings.EqualFold(providers[i].ProviderType, "gemini") && providers[i].SecretID != "" {
			hasGeminiProvider = true
		}
		if strings.EqualFold(providers[i].ProviderType, "openai_codex") && providers[i].SecretID != "" && codexProvider == nil {
			codexProvider = &providers[i]
		}
	}

	agConfigured := agSecret != nil || (agAuthMode == "api_key" && hasGeminiProvider)
	agSource := ""
	var agUpdatedAt string
	if agSecret != nil {
		agSource = agAuthMode
		agUpdatedAt = agSecret.CreatedAt.UTC().Format(time.RFC3339)
	} else if agAuthMode == "api_key" && hasGeminiProvider {
		agSource = "reused_gemini_provider"
	}

	codexConfigured := codexProvider != nil || codexCLISecret != nil
	codexSource := ""
	codexAccountEmail := ""
	codexProviderName := ""
	var codexExpiresAt string
	if codexProvider != nil {
		codexSource = "codex_provider"
		codexProviderName = codexProvider.DisplayName
		if s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, codexProvider.SecretID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
					if parsed, perr := llm.ParseCodexCredential(raw); perr == nil {
						codexAccountEmail = parsed.Email
						if !parsed.ExpiresAt.IsZero() {
							codexExpiresAt = parsed.ExpiresAt.UTC().Format(time.RFC3339)
						}
					}
				}
			}
		}
	} else if codexCLISecret != nil {
		codexSource = "cli_secret"
	}

	return map[string]any{
		"antigravity": map[string]any{
			"configured":            agConfigured,
			"auth_mode":             agAuthMode,
			"source":                agSource,
			"model":                 agModel,
			"updated_at":            agUpdatedAt,
			"has_gemini_api_key":    hasGeminiProvider,
		},
		"codex": map[string]any{
			"configured":    codexConfigured,
			"source":        codexSource,
			"provider_name": codexProviderName,
			"account_email": codexAccountEmail,
			"expires_at":    codexExpiresAt,
			"model":         codexModel,
		},
	}, nil
}

// handleSaveAntigravityCredentials 校验并加密托管 Antigravity 订阅凭据包（tar.gz Base64 / JSON / GCP ADC / Gemini API Key）。
func (s *Server) handleSaveAntigravityCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		AuthMode    string `json:"auth_mode"`
		Credentials string `json:"credentials"`
		Model       string `json:"model"`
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
	switch authMode {
	case "oauth_bundle":
		_, normalized, err := agent.ValidateAntigravityBundle(trimmed)
		if err != nil {
			return apperr.Validation(err.Error(), map[string]string{"credentials": err.Error()})
		}
		toStore = normalized
	case "adc":
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
			return apperr.Validation("Google Cloud ADC 凭据必须为有效 JSON（application_default_credentials.json）", map[string]string{"credentials": "JSON 格式无效"})
		}
		if _, hasType := obj["type"]; !hasType {
			return apperr.Validation("ADC JSON 缺少 type 字段，请确认上传的是 application_default_credentials.json", map[string]string{"credentials": "缺少 type 字段"})
		}
	case "api_key":
		if len(trimmed) < 10 {
			return apperr.Validation("Gemini API Key 长度无效", map[string]string{"credentials": "无效密钥"})
		}
	}

	if _, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", "cli_antigravity_creds", "Antigravity CLI Credentials", toStore, nil); err != nil {
		return err
	}
	settingsPatch := map[string]any{"antigravity_auth_mode": authMode}
	if strings.TrimSpace(body.Model) != "" {
		settingsPatch["antigravity_model"] = strings.TrimSpace(body.Model)
	}
	if err := s.repo.UpdateOrgSettings(r.Context(), org.OrganizationID, settingsPatch); err != nil {
		return err
	}

	s.recordAudit(r.Context(), org, "cli_engine.antigravity_credentials", "org", org.OrganizationID,
		fmt.Sprintf("更新 Antigravity CLI 托管凭据（认证方式：%s）", authMode),
		map[string]any{"auth_mode": authMode, "model": strings.TrimSpace(body.Model)})

	status, err := s.buildCLIEnginesStatus(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status, reqID)
	return nil
}

// handleDeleteCLIEngineCredentials 解绑并软删除指定 CLI 引擎的托管凭据。
func (s *Server) handleDeleteCLIEngineCredentials(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	driver := strings.ToLower(strings.TrimSpace(r.PathValue("driver")))
	var kind string
	switch driver {
	case "antigravity":
		kind = "cli_antigravity_creds"
	case "codex":
		kind = "cli_codex_creds"
	default:
		return apperr.Validation("不支持的 CLI 引擎标识："+driver, map[string]string{"driver": "仅支持 antigravity | codex"})
	}
	if err := s.repo.DeleteSecretsByKind(r.Context(), org.OrganizationID, kind); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "cli_engine.delete_credentials", "org", org.OrganizationID,
		"解绑 "+driver+" CLI 托管凭据", map[string]any{"driver": driver})
	status, err := s.buildCLIEnginesStatus(r.Context(), org.OrganizationID)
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
