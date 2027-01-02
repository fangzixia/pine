// 组织设置、LLM 渠道配置、密钥库、组织成员与 Token 统计接口处理器。
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/engine"
	"pine/internal/engine/antigravity"
	"pine/internal/engine/codebuddy"
	"pine/internal/engine/codex"
	"pine/internal/llm"
	"pine/internal/tokens"
)

// allowedOrgSettingKeys 定义租户管理员可自行修改且在执行链路真实生效的组织设置白名单。
// 沙箱隔离级别（sandbox_mode）等平台级安全配置只能由部署环境变量 PINE_SANDBOX_DRIVER 决定；
// 系统 AI 引擎（ai_engine）支持 builtin / codex / antigravity / codebuddy / cursor 五者平级互换。
var allowedOrgSettingKeys = map[string]struct{}{
	"auto_fix_tests":               {},
	"auto_preview":                 {},
	"task_timeout_min":             {},
	"max_concurrency":              {},
	"ai_engine":                    {},
	"codex_auth_mode":              {},
	"codex_model":                  {},
	"codex_reasoning_effort":       {},
	"codex_base_url":               {},
	"codex_openai_org":             {},
	"codex_openai_project":         {},
	"codex_azure_api_version":      {},
	"antigravity_auth_mode":        {},
	"antigravity_model":            {},
	"antigravity_reasoning_effort": {},
	"antigravity_gcp_project":      {},
	"antigravity_gcp_location":     {},
	"codebuddy_auth_mode":          {},
	"codebuddy_model":              {},
	"codebuddy_reasoning_effort":   {},
	"codebuddy_internet_env":       {},
	"codebuddy_base_url":           {},
	"cursor_auth_mode":             {},
	"cursor_model":                 {},
	"cursor_reasoning_effort":      {},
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
		case "ai_engine":
			s, ok := v.(string)
			norm := domain.NormalizeSystemEngine(s)
			if !ok || norm == "" {
				return nil, apperr.Validation("ai_engine 仅支持 builtin | codex | antigravity | codebuddy | cursor", map[string]string{k: "无效值"})
			}
			v = norm
		case "codex_auth_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "oauth" && s != "api_key" && s != "azure") {
				return nil, apperr.Validation("codex_auth_mode 仅支持 oauth | api_key | azure", map[string]string{k: "无效值"})
			}
			v = s
		case "codex_base_url":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("codex_base_url 必须为字符串", map[string]string{k: "格式不合法"})
			}
			isAzure := false
			if am, ok := in["codex_auth_mode"].(string); ok && strings.EqualFold(strings.TrimSpace(am), "azure") {
				isAzure = true
			}
			norm, err := codex.NormalizeBaseURL(s, isAzure)
			if err != nil {
				return nil, apperr.Validation(err.Error(), map[string]string{k: err.Error()})
			}
			v = norm
		case "codex_openai_org", "codex_openai_project", "codex_azure_api_version":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation(k+" 必须为字符串", map[string]string{k: "格式不合法"})
			}
			norm, err := codex.ValidateIdentifier(s, k)
			if err != nil {
				return nil, apperr.Validation(err.Error(), map[string]string{k: err.Error()})
			}
			v = norm
		case "antigravity_auth_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "oauth_bundle" && s != "adc" && s != "api_key") {
				return nil, apperr.Validation("antigravity_auth_mode 仅支持 oauth_bundle | adc | api_key", map[string]string{k: "无效值"})
			}
			v = s
		case "antigravity_model", "codex_model", "codebuddy_model", "cursor_model":
			s, ok := v.(string)
			if !ok || len(strings.TrimSpace(s)) > 120 {
				return nil, apperr.Validation(k+" 必须为长度不超过 120 的字符串", map[string]string{k: "格式不合法"})
			}
			v = strings.TrimSpace(s)
		case "codex_reasoning_effort":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("codex_reasoning_effort 必须为字符串", map[string]string{k: "格式不合法"})
			}
			raw := strings.TrimSpace(s)
			norm := engine.NormalizeReasoningEffort(domain.SystemEngineCodex, raw)
			if raw != "" && !strings.EqualFold(raw, "default") && !strings.EqualFold(raw, "auto") && norm == "" {
				return nil, apperr.Validation("codex_reasoning_effort 仅支持留空 | low | medium | high", map[string]string{k: "无效值"})
			}
			v = norm
		case "antigravity_reasoning_effort":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("antigravity_reasoning_effort 必须为字符串", map[string]string{k: "格式不合法"})
			}
			raw := strings.TrimSpace(s)
			norm := engine.NormalizeReasoningEffort(domain.SystemEngineAntigravity, raw)
			if raw != "" && !strings.EqualFold(raw, "default") && !strings.EqualFold(raw, "auto") && norm == "" {
				return nil, apperr.Validation("antigravity_reasoning_effort 仅支持留空 | low | medium | high | max", map[string]string{k: "无效值"})
			}
			v = norm
		case "codebuddy_reasoning_effort":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("codebuddy_reasoning_effort 必须为字符串", map[string]string{k: "格式不合法"})
			}
			raw := strings.TrimSpace(s)
			norm := engine.NormalizeReasoningEffort(domain.SystemEngineCodeBuddy, raw)
			if raw != "" && !strings.EqualFold(raw, "default") && !strings.EqualFold(raw, "auto") && norm == "" {
				return nil, apperr.Validation("codebuddy_reasoning_effort 仅支持留空 | low | medium | high", map[string]string{k: "无效值"})
			}
			v = norm
		case "codebuddy_auth_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || (s != "api_key" && s != "auth_token") {
				return nil, apperr.Validation("codebuddy_auth_mode 仅支持 api_key | auth_token", map[string]string{k: "无效值"})
			}
			v = s
		case "codebuddy_internet_env":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("codebuddy_internet_env 必须为字符串", map[string]string{k: "格式不合法"})
			}
			norm := codebuddy.NormalizeInternetEnv(s)
			if norm == "" {
				return nil, apperr.Validation("codebuddy_internet_env 仅支持 internal | global | cloudhosted | selfhosted | ioa", map[string]string{k: "无效值"})
			}
			v = norm
		case "codebuddy_base_url":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("codebuddy_base_url 必须为字符串", map[string]string{k: "格式不合法"})
			}
			norm, err := codebuddy.NormalizeBaseURL(s)
			if err != nil {
				return nil, apperr.Validation(err.Error(), map[string]string{k: err.Error()})
			}
			v = norm
		case "cursor_auth_mode":
			s, ok := v.(string)
			s = strings.ToLower(strings.TrimSpace(s))
			if !ok || s != "api_key" {
				return nil, apperr.Validation("cursor_auth_mode 仅支持 api_key", map[string]string{k: "无效值"})
			}
			v = s
		case "cursor_reasoning_effort":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("cursor_reasoning_effort 必须为字符串", map[string]string{k: "格式不合法"})
			}
			raw := strings.TrimSpace(s)
			norm := engine.NormalizeReasoningEffort(domain.SystemEngineCursor, raw)
			if raw != "" && !strings.EqualFold(raw, "default") && !strings.EqualFold(raw, "auto") && norm == "" {
				return nil, apperr.Validation("cursor_reasoning_effort 仅支持留空 | low | medium | high | xhigh | max", map[string]string{k: "无效值"})
			}
			v = norm
		case "antigravity_gcp_project":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("antigravity_gcp_project 必须为字符串", map[string]string{k: "格式不合法"})
			}
			s = strings.TrimSpace(s)
			if len(s) > 120 {
				return nil, apperr.Validation("antigravity_gcp_project 长度不能超过 120", map[string]string{k: "格式不合法"})
			}
			if s != "" {
				for _, r := range s {
					if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == ':' || r == '.') {
						return nil, apperr.Validation("Google Cloud Project ID 仅支持小写字母、数字、连字符及域名分隔符", map[string]string{k: "格式不合法"})
					}
				}
			}
			v = s
		case "antigravity_gcp_location":
			s, ok := v.(string)
			if !ok {
				return nil, apperr.Validation("antigravity_gcp_location 必须为字符串", map[string]string{k: "格式不合法"})
			}
			norm := antigravity.NormalizeGCPLocation(s)
			if norm == "" {
				return nil, apperr.Validation("antigravity_gcp_location 仅支持 global | us | eu", map[string]string{k: "无效值"})
			}
			v = norm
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
		ProviderType    string `json:"provider_type"`
		DisplayName     string `json:"display_name"`
		BaseURL         string `json:"base_url"`
		DefaultModel    string `json:"default_model"`
		APIKey          string `json:"api_key"`
		IsDefault       bool   `json:"is_default"`
		EnableWebSearch *bool  `json:"enable_web_search"`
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
	case "openai_compat", "openai_chat", "anthropic", "gemini":
	default:
		return apperr.Validation("不支持的模型协议类型："+body.ProviderType, map[string]string{"provider_type": "无效的协议类型"})
	}
	trimmedKey := strings.TrimSpace(body.APIKey)
	if trimmedKey == "" && !llm.IsLocalEndpoint(body.BaseURL) {
		return apperr.Validation("远端模型渠道必须填写 API Key（仅本地 Ollama 等回环端点允许留空）", map[string]string{"api_key": "必填"})
	}
	enableWebSearch := llm.ResolveWebSearchCapability(body.ProviderType, body.BaseURL, body.DefaultModel).DefaultEnabled
	if body.EnableWebSearch != nil {
		enableWebSearch = *body.EnableWebSearch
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
		OrganizationID:  org.OrganizationID,
		ProviderType:    body.ProviderType,
		DisplayName:     body.DisplayName,
		BaseURL:         body.BaseURL,
		DefaultModel:    body.DefaultModel,
		SecretID:        secretID,
		IsDefault:       body.IsDefault,
		EnableWebSearch: enableWebSearch,
		Enabled:         true,
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "llm_provider.create", "llm_provider", created.ID,
		"新增自有模型渠道 "+created.DisplayName, map[string]any{
			"provider_type":     created.ProviderType,
			"default_model":     created.DefaultModel,
			"enable_web_search": created.EnableWebSearch,
		})
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleUpdateLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		EnableWebSearch *bool `json:"enable_web_search"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.EnableWebSearch == nil {
		return apperr.Validation("请提供需要更新的配置字段", map[string]string{"enable_web_search": "必填"})
	}
	providerID := strings.TrimSpace(r.PathValue("id"))
	updated, err := s.repo.UpdateLLMProviderWebSearch(r.Context(), org.OrganizationID, providerID, *body.EnableWebSearch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("模型渠道不存在")
		}
		return err
	}
	s.recordAudit(r.Context(), org, "llm_provider.update", "llm_provider", updated.ID,
		fmt.Sprintf("更新模型渠道 %s 联网搜索开关", updated.DisplayName),
		map[string]any{"enable_web_search": updated.EnableWebSearch})
	writeJSON(w, http.StatusOK, updated, reqID)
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

// handleListLLMProviderModels 实时查询指定模型渠道端点当前可用的对话/编程模型列表（供内置 Harness 添加渠道自动拉取）。
func (s *Server) handleListLLMProviderModels(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	var body struct {
		ProviderType string `json:"provider_type"`
		BaseURL      string `json:"base_url"`
		APIKey       string `json:"api_key"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	models, err := llm.ListProviderModels(r.Context(), body.ProviderType, body.BaseURL, body.APIKey)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     false,
			"models": []llm.DiscoveredModel{},
			"error":  err.Error(),
		}, reqID)
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"models": models,
	}, reqID)
	return nil
}

func (s *Server) handleTestLLMProvider(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProviderID      string `json:"provider_id"`
		ProviderType    string `json:"provider_type"`
		BaseURL         string `json:"base_url"`
		DefaultModel    string `json:"default_model"`
		APIKey          string `json:"api_key"`
		EnableWebSearch *bool  `json:"enable_web_search"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}

	pType := strings.TrimSpace(body.ProviderType)
	baseURL := strings.TrimSpace(body.BaseURL)
	model := strings.TrimSpace(body.DefaultModel)
	apiKey := strings.TrimSpace(body.APIKey)
	enableWebSearch := false
	if body.EnableWebSearch != nil {
		enableWebSearch = *body.EnableWebSearch
	}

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
		if body.EnableWebSearch == nil {
			enableWebSearch = found.EnableWebSearch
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
	case "openai_compat", "openai_chat", "anthropic", "gemini":
	default:
		return apperr.Validation("不支持的模型协议类型："+pType, map[string]string{"provider_type": "无效的协议类型"})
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
		ProviderType:    pType,
		BaseURL:         baseURL,
		Model:           model,
		APIKey:          apiKey,
		EnableWebSearch: enableWebSearch,
		Messages:        []llm.Message{{Role: "user", Content: "Reply with OK only."}},
	})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		msg := "连接失败: " + err.Error()
		if enableWebSearch && llm.IsWebSearchUnsupportedError(err) {
			msg = "该模型或网关不支持内置联网搜索（建议关闭联网搜索开关）: " + err.Error()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latency,
			"model":      model,
			"message":    msg,
		}, reqID)
		return nil
	}
	msg := fmt.Sprintf("模型 %s 连通成功（耗时 %dms）", model, latency)
	if enableWebSearch {
		msg = fmt.Sprintf("模型 %s 连通成功，内置联网搜索已验证（耗时 %dms）", model, latency)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"model":      model,
		"reply":      strings.TrimSpace(resp.Content),
		"message":    msg,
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

// handleListSharedOrgSecrets 返回组织级共享密钥池（scope=org, kind=env_secret）的脱敏元数据，
// 供具备项目配置权限的成员在「项目设置 → 环境变量」中按需引用（绝不回显明文）。
func (s *Server) handleListSharedOrgSecrets(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListSecrets(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	shared := make([]domain.SecretMeta, 0)
	for _, it := range items {
		if it.Scope == "org" && it.Kind == "env_secret" {
			shared = append(shared, it)
		}
	}
	writeJSON(w, http.StatusOK, shared, reqID)
	return nil
}

// handleDeleteSecret 软删除指定组织级通用密钥（kind=env_secret）并写入审计日志。
func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	secretID := strings.TrimSpace(r.PathValue("id"))
	if secretID == "" {
		return apperr.Validation("缺少密钥 ID", map[string]string{"id": "必填"})
	}
	if err := s.repo.DeleteSecret(r.Context(), org.OrganizationID, secretID); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "secret.delete", "secret", secretID, "删除组织共享密钥", nil)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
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

// handleGetTokenSummary 返回组织 AI 调用 Token 统计汇总、每日趋势、阶段分布与近期明细，支持 start/end 自定义自然日范围（YYYY-MM-DD）。
func (s *Server) handleGetTokenSummary(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	q := r.URL.Query()
	summary, err := s.tokenSvc.Summary(r.Context(), org.OrganizationID, tokens.SummaryRange{
		StartDate: q.Get("start"),
		EndDate:   q.Get("end"),
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, summary, reqID)
	return nil
}
