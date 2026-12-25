package server

import (
	"context"

	"matrix/internal/llm"
)

// resolveOrgLLMRequest 解析指定组织可用的大模型调用配置（优先平台内置引擎，回退组织 BYOK 渠道）。
func (s *Server) resolveOrgLLMRequest(ctx context.Context, orgID string) llm.ChatRequest {
	req := llm.ChatRequest{ProviderType: "mock", Model: "matrix-default"}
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
	providers, err := s.repo.ListLLMProviders(ctx, orgID)
	if err != nil {
		return req
	}
	for _, p := range providers {
		if p.Enabled && p.IsDefault && p.SecretID != "" && s.cipher != nil {
			if ct, nonce, err := s.repo.GetEncryptedSecret(ctx, orgID, p.SecretID); err == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && raw != "" {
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
