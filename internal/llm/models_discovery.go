package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"pine/internal/netguard"
)

// DiscoveredModel 描述从上游模型厂商或本地运行时实时拉取到的单个模型项。
type DiscoveredModel struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// ListProviderModels 实时查询 OpenAI/兼容网关、Anthropic、Gemini 或本地 Ollama 端点当前可用的对话/编程模型列表。
func ListProviderModels(ctx context.Context, providerType, baseURL, apiKey string) ([]DiscoveredModel, error) {
	pType := strings.ToLower(strings.TrimSpace(providerType))
	if pType == "" {
		pType = "openai_compat"
	}
	key := strings.TrimSpace(apiKey)
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if endpoint != "" {
		endpoint = RewriteLocalEndpointForContainer(endpoint)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	httpCli := &http.Client{
		Timeout:   8 * time.Second,
		Transport: netguard.NewTransport(netguard.AllowPrivate()),
	}

	switch pType {
	case "anthropic":
		if key == "" {
			return nil, fmt.Errorf("缺少 Anthropic API Key")
		}
		if endpoint == "" {
			endpoint = "https://api.anthropic.com"
		}
		u := endpoint + "/v1/models?limit=100"
		if strings.HasSuffix(endpoint, "/v1") {
			u = endpoint + "/models?limit=100"
		}
		return fetchAnthropicModels(reqCtx, httpCli, u, key)

	case "gemini":
		if key == "" {
			return nil, fmt.Errorf("缺少 Gemini API Key")
		}
		if endpoint == "" {
			endpoint = "https://generativelanguage.googleapis.com"
		}
		base := endpoint
		if !strings.Contains(base, "/v1") {
			base += "/v1beta"
		}
		u := base + "/models?pageSize=100&key=" + url.QueryEscape(key)
		return fetchGeminiModels(reqCtx, httpCli, u)

	default: // openai_compat | openai_chat | ollama
		if endpoint == "" {
			endpoint = "https://api.openai.com/v1"
		}
		// 本地 Ollama 端点优先尝试原生 /api/tags（无需 Key 且返回真实已拉取镜像名）。
		if isOllamaEndpoint(endpoint) {
			if models, err := fetchOllamaModels(reqCtx, httpCli, endpoint); err == nil && len(models) > 0 {
				return models, nil
			}
		}
		if key == "" && !IsLocalEndpoint(endpoint) {
			return nil, fmt.Errorf("缺少 API Key")
		}
		u := endpoint + "/models"
		models, err := fetchOpenAIModels(reqCtx, httpCli, u, key)
		if err != nil && IsLocalEndpoint(endpoint) {
			if ollamaModels, oerr := fetchOllamaModels(reqCtx, httpCli, endpoint); oerr == nil && len(ollamaModels) > 0 {
				return ollamaModels, nil
			}
		}
		return models, err
	}
}

func isOllamaEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Port() == "11434"
}

func fetchOpenAIModels(ctx context.Context, cli *http.Client, targetURL, apiKey string) ([]DiscoveredModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(payload.Data))
	out := make([]DiscoveredModel, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] || isNonChatModelID(id) {
			continue
		}
		seen[id] = true
		out = append(out, DiscoveredModel{ID: id, Label: id})
	}
	slices.SortFunc(out, func(a, b DiscoveredModel) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

func fetchAnthropicModels(ctx context.Context, cli *http.Client, targetURL, apiKey string) ([]DiscoveredModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(payload.Data))
	out := make([]DiscoveredModel, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(item.DisplayName)
		if label == "" {
			label = id
		}
		out = append(out, DiscoveredModel{ID: id, Label: label})
	}
	return out, nil
}

func fetchGeminiModels(ctx context.Context, cli *http.Client, targetURL string) ([]DiscoveredModel, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(payload.Models))
	out := make([]DiscoveredModel, 0, len(payload.Models))
	for _, item := range payload.Models {
		if len(item.SupportedGenerationMethods) > 0 && !slices.Contains(item.SupportedGenerationMethods, "generateContent") {
			continue
		}
		id := strings.TrimPrefix(strings.TrimSpace(item.Name), "models/")
		if id == "" || seen[id] || isNonChatModelID(id) {
			continue
		}
		seen[id] = true
		label := strings.TrimSpace(item.DisplayName)
		if label == "" {
			label = id
		}
		out = append(out, DiscoveredModel{ID: id, Label: label})
	}
	return out, nil
}

func fetchOllamaModels(ctx context.Context, cli *http.Client, endpoint string) ([]DiscoveredModel, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	tagsURL := u.Scheme + "://" + u.Host + "/api/tags"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tagsURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	out := make([]DiscoveredModel, 0, len(payload.Models))
	seen := make(map[string]bool, len(payload.Models))
	for _, m := range payload.Models {
		id := strings.TrimSpace(m.Name)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, DiscoveredModel{ID: id, Label: id})
	}
	return out, nil
}

// isNonChatModelID 过滤明显不属于文本/代码对话生成的专用模型（向量、语音、图像、审核等）。
func isNonChatModelID(id string) bool {
	low := strings.ToLower(id)
	for _, bad := range []string{
		"embedding", "embed-", "text-embedding",
		"whisper", "tts-", "dall-e", "gpt-image", "imagen",
		"moderation", "omni-moderation", "babbage", "davinci",
		"realtime", "audio-preview", "transcribe", "aqa",
	} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}
