// 组织设置、LLM 渠道配置、密钥库、组织成员与 Token 统计接口处理器。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/llm"
)

// allowedOrgSettingKeys 定义租户管理员可自行修改且在执行链路真实生效的组织设置白名单。
// 沙箱隔离级别（sandbox_mode）等平台级安全配置只能由部署环境变量 PINE_SANDBOX_DRIVER 决定；
// 编码引擎支持内置 Thin Harness（builtin）与外部官方订阅制 CLI（antigravity / codex）。
var allowedOrgSettingKeys = map[string]struct{}{
	"auto_fix_tests":        {},
	"auto_preview":          {},
	"task_timeout_min":      {},
	"max_concurrency":       {},
	"agent_mode":            {},
	"agent_cli_driver":      {},
	"antigravity_auth_mode": {},
	"antigravity_model":     {},
	"codex_cli_model":       {},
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
		case "agent_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "builtin" && s != "cli") {
				return nil, apperr.Validation("agent_mode 仅支持 builtin 或 cli", map[string]string{k: "无效值"})
			}
			v = s
		case "agent_cli_driver":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "" && s != "antigravity" && s != "codex") {
				return nil, apperr.Validation("agent_cli_driver 仅支持 antigravity 或 codex", map[string]string{k: "无效值"})
			}
			v = s
		case "antigravity_auth_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "oauth_bundle" && s != "adc" && s != "api_key") {
				return nil, apperr.Validation("antigravity_auth_mode 仅支持 oauth_bundle | adc | api_key", map[string]string{k: "无效值"})
			}
			v = s
		case "antigravity_model", "codex_cli_model":
			s, ok := v.(string)
			if !ok || len(strings.TrimSpace(s)) > 120 {
				return nil, apperr.Validation(k+" 必须为长度不超过 120 的字符串", map[string]string{k: "格式不合法"})
			}
			v = strings.TrimSpace(s)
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
	switch body.ProviderType {
	case "openai_compat", "openai_chat", "openai_codex", "anthropic", "gemini":
	default:
		return apperr.Validation("不支持的模型协议类型："+body.ProviderType, map[string]string{"provider_type": "无效的协议类型"})
	}
	trimmedKey := strings.TrimSpace(body.APIKey)
	if body.ProviderType == "openai_codex" {
		payload, perr := llm.ParseCodexCredential(trimmedKey)
		if perr != nil {
			return apperr.Validation("Codex 订阅凭据无效："+perr.Error(), map[string]string{"api_key": perr.Error()})
		}
		encoded, _ := json.Marshal(payload)
		trimmedKey = string(encoded)
		if strings.TrimSpace(body.BaseURL) == "" {
			body.BaseURL = llm.CodexDefaultBaseURL
		}
	} else if trimmedKey == "" && !llm.IsLocalEndpoint(body.BaseURL) {
		return apperr.Validation("远端模型渠道必须填写 API Key（仅本地 Ollama 等回环端点允许留空）", map[string]string{"api_key": "必填"})
	}
	var secretID string
	if trimmedKey != "" {
		kind := "llm_byok"
		var exp *time.Time
		if body.ProviderType == "openai_codex" {
			kind = "llm_codex_oauth"
			if parsed, perr := llm.ParseCodexCredential(trimmedKey); perr == nil && !parsed.ExpiresAt.IsZero() {
				t := parsed.ExpiresAt.UTC()
				exp = &t
			}
		}
		meta, err := s.authSvc.StoreSecret(r.Context(), org, "", "org", kind, body.DisplayName+" Key", trimmedKey, exp)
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
	var savedSecretID string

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
		savedSecretID = found.SecretID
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
	switch pType {
	case "openai_compat", "openai_chat", "openai_codex", "anthropic", "gemini":
	default:
		return apperr.Validation("不支持的模型协议类型："+pType, map[string]string{"provider_type": "无效的协议类型"})
	}
	if model == "" {
		return apperr.Validation("默认模型不能为空", map[string]string{"default_model": "必填"})
	}
	var accountID string
	if pType == "openai_codex" {
		if apiKey == "" {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         false,
				"latency_ms": 0,
				"model":      model,
				"message":    "缺少 Codex 订阅凭据，请先完成设备码授权或导入 ~/.codex/auth.json",
			}, reqID)
			return nil
		}
		payload, rerr := s.resolveCodexAccessToken(r.Context(), org.OrganizationID, savedSecretID, apiKey)
		if rerr != nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":         false,
				"latency_ms": 0,
				"model":      model,
				"message":    "Codex 订阅令牌解析或刷新失败：" + rerr.Error(),
			}, reqID)
			return nil
		}
		apiKey = payload.AccessToken
		accountID = payload.AccountID
		if baseURL == "" {
			baseURL = llm.CodexDefaultBaseURL
		}
	} else if apiKey == "" && !llm.IsLocalEndpoint(baseURL) {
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
		AccountID:    accountID,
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
	body.ProjectID = strings.TrimSpace(body.ProjectID)
	if body.ProjectID != "" {
		if _, perr := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, body.ProjectID); perr != nil {
			return apperr.Validation("指定的项目不存在或不属于当前组织", map[string]string{"project_id": "无效项目"})
		}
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
