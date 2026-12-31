package server

import (
	"context"
	"strings"

	"pine/internal/llm"
)

// resolveOrgLLMRequest 解析指定组织可用的大模型调用配置（优先平台内置引擎，回退组织 BYOK/订阅渠道）。
// 若平台管理员为该组织设置了每日 Token 上限且今日已耗尽，则不再使用平台内置引擎，仅允许回退到组织自有渠道。
func (s *Server) resolveOrgLLMRequest(ctx context.Context, orgID string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "pine-default"}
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
		if p.Enabled && p.IsDefault && p.SecretID != "" && s.cipher != nil {
			if ct, nonce, err := s.repo.GetEncryptedSecret(ctx, orgID, p.SecretID); err == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && raw != "" {
					if strings.EqualFold(p.ProviderType, "openai_codex") {
						if payload, rerr := s.resolveCodexAccessToken(ctx, orgID, p.SecretID, raw); rerr == nil && payload.AccessToken != "" {
							baseURL := p.BaseURL
							if strings.TrimSpace(baseURL) == "" {
								baseURL = llm.CodexDefaultBaseURL
							}
							return llm.ChatRequest{
								ProviderType: p.ProviderType,
								BaseURL:      baseURL,
								Model:        p.DefaultModel,
								APIKey:       payload.AccessToken,
								AccountID:    payload.AccountID,
							}
						}
						break
					}
					return llm.ChatRequest{
						ProviderType: p.ProviderType,
						BaseURL:      p.BaseURL,
						Model:        p.DefaultModel,
						APIKey:       raw,
					}
				}
			}
			break
		}
	}
	return req
}
