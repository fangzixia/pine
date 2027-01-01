package server

import (
	"context"
	"strings"

	"pine/internal/domain"
	"pine/internal/llm"
)

// resolveOrgLLMRequest 解析指定组织在控制面可用的大模型调用配置：
// 当组织激活了 codex 或 antigravity(api_key) 系统引擎时优先派生其模型请求；否则走平台内置引擎或组织自有模型渠道。
func (s *Server) resolveOrgLLMRequest(ctx context.Context, orgID string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "pine-default"}

	// 若组织已将系统 AI 引擎切换为 codex 或 antigravity(api_key)，控制面轻调用直接复用当前系统引擎凭据。
	if settings, serr := s.repo.GetOrgSettings(ctx, orgID); serr == nil && s.cipher != nil {
		active, _ := settings["ai_engine"].(string)
		switch domain.NormalizeSystemEngine(active) {
		case domain.SystemEngineCodex:
			authMode, _ := settings["codex_auth_mode"].(string)
			if authMode == "" {
				authMode = "oauth"
			}
			model, _ := settings["codex_model"].(string)
			if strings.TrimSpace(model) == "" {
				model = "gpt-5.3-codex"
			}
			if secID, raw := s.findOrgSecretPlainByKind(ctx, orgID, "engine_codex_creds"); raw != "" {
				baseURL, _ := settings["codex_base_url"].(string)
				baseURL = strings.TrimSpace(baseURL)
				switch authMode {
				case "api_key":
					if baseURL != "" {
						baseURL = llm.RewriteLocalEndpointForContainer(baseURL)
					}
					return llm.ChatRequest{ProviderType: "openai_compat", BaseURL: baseURL, Model: model, APIKey: raw}
				case "azure":
					// Azure OpenAI v1 端点（.../openai/v1）兼容标准 OpenAI 协议；若使用旧版 query api-version 路径则回退平台/组织模型渠道。
					apiVer, _ := settings["codex_azure_api_version"].(string)
					if baseURL != "" && strings.TrimSpace(apiVer) == "" {
						return llm.ChatRequest{ProviderType: "openai_compat", BaseURL: baseURL, Model: model, APIKey: raw}
					}
				default:
					if payload, rerr := s.resolveCodexAccessToken(ctx, orgID, secID, raw); rerr == nil && payload.AccessToken != "" {
						return llm.ChatRequest{
							ProviderType: "openai_codex",
							BaseURL:      llm.CodexDefaultBaseURL,
							Model:        model,
							APIKey:       payload.AccessToken,
							AccountID:    payload.AccountID,
						}
					}
				}
			}
		case domain.SystemEngineAntigravity:
			authMode, _ := settings["antigravity_auth_mode"].(string)
			if authMode == "api_key" {
				if _, raw := s.findOrgSecretPlainByKind(ctx, orgID, "engine_antigravity_creds"); raw != "" {
					model, _ := settings["antigravity_model"].(string)
					if strings.TrimSpace(model) == "" {
						model = "gemini-2.5-pro"
					}
					return llm.ChatRequest{ProviderType: "gemini", Model: model, APIKey: raw}
				}
			}
		}
	}

	allowPlatformEngine := true
	if quotas, qerr := s.repo.GetOrgQuotas(ctx, orgID); qerr == nil && quotas.DailyTokenLimit > 0 {
		if todayUsed, uerr := s.repo.GetOrgTodayTokens(ctx, orgID); uerr == nil && todayUsed >= quotas.DailyTokenLimit {
			allowPlatformEngine = false
		}
	}
	if allowPlatformEngine {
		if engines, err := s.repo.ListAIEngines(ctx); err == nil {
			if engine, apiKey, ok := llm.SelectPlatformEngine(engines, "standard"); ok {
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
	providers, err := s.repo.ListLLMProviders(ctx, orgID)
	if err != nil {
		return req
	}
	for _, p := range providers {
		if p.Enabled && p.IsDefault && (p.SecretID != "" || llm.IsLocalEndpoint(p.BaseURL)) {
			var apiKey string
			if p.SecretID != "" && s.cipher != nil {
				if ct, nonce, err := s.repo.GetEncryptedSecret(ctx, orgID, p.SecretID); err == nil {
					if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
						apiKey = raw
					}
				}
			}
			baseURL := llm.RewriteLocalEndpointForContainer(p.BaseURL)
			if strings.TrimSpace(apiKey) != "" || llm.IsLocalEndpoint(baseURL) {
				return llm.ChatRequest{
					ProviderType:    p.ProviderType,
					BaseURL:         baseURL,
					Model:           p.DefaultModel,
					APIKey:          apiKey,
					EnableWebSearch: p.EnableWebSearch,
				}
			}
			break
		}
	}
	return req
}

func (s *Server) findOrgSecretPlainByKind(ctx context.Context, orgID, kind string) (string, string) {
	if s.cipher == nil {
		return "", ""
	}
	secrets, err := s.repo.ListSecrets(ctx, orgID)
	if err != nil {
		return "", ""
	}
	for _, sec := range secrets {
		if sec.Kind == kind {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, sec.ID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return sec.ID, strings.TrimSpace(raw)
				}
			}
		}
	}
	return "", ""
}
