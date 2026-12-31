package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"
	"pine/internal/netguard"
)

const (
	// CodexOAuthClientID 是 OpenAI Codex 官方公开 OAuth 客户端 ID。
	CodexOAuthClientID = "app_EMoamEEZ73f0CkXaXp7hrann"
	// CodexAuthIssuer 是 OpenAI Codex OAuth 认证服务根地址。
	CodexAuthIssuer = "https://auth.openai.com"
	// CodexDeviceVerifyURL 是用户在浏览器输入设备码完成 ChatGPT 订阅授权的页面地址。
	CodexDeviceVerifyURL = "https://auth.openai.com/codex/device"
	// CodexDefaultBaseURL 是 ChatGPT 订阅 Codex Responses 后端默认基地址。
	CodexDefaultBaseURL = "https://chatgpt.com/backend-api/codex"
)

// CodexTokenPayload 表示加密托管的 ChatGPT/Codex 订阅 OAuth 凭据载荷。
type CodexTokenPayload struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	IDToken      string    `json:"id_token,omitempty"`
	AccountID    string    `json:"account_id,omitempty"`
	Email        string    `json:"email,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

// NeedsRefresh 判断当前访问令牌是否已过期或将在指定缓冲窗口内过期。
func (p CodexTokenPayload) NeedsRefresh(margin time.Duration) bool {
	if strings.TrimSpace(p.RefreshToken) == "" {
		return false
	}
	if strings.TrimSpace(p.AccessToken) == "" {
		return true
	}
	if p.ExpiresAt.IsZero() {
		return false
	}
	return time.Now().UTC().Add(margin).After(p.ExpiresAt.UTC())
}

// ToCodexAuthJSON 导出为官方 Codex CLI 识别的 ~/.codex/auth.json 结构，供隔离沙箱内临时挂载使用。
func (p CodexTokenPayload) ToCodexAuthJSON() ([]byte, error) {
	lastRefresh := p.UpdatedAt
	if lastRefresh.IsZero() {
		lastRefresh = time.Now().UTC()
	}
	doc := map[string]any{
		"auth_mode": "chatgpt",
		"tokens": map[string]any{
			"id_token":      p.IDToken,
			"access_token":  p.AccessToken,
			"refresh_token": p.RefreshToken,
			"account_id":    p.AccountID,
		},
		"last_refresh": lastRefresh.UTC().Format(time.RFC3339),
	}
	return json.MarshalIndent(doc, "", "  ")
}

// ParseCodexCredential 解析用户导入的 ~/.codex/auth.json、托管 JSON 载荷或原始 JWT 令牌。
func ParseCodexCredential(raw string) (CodexTokenPayload, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return CodexTokenPayload{}, errors.New("Codex 订阅凭据内容不能为空")
	}

	var payload CodexTokenPayload
	if strings.HasPrefix(trimmed, "{") {
		var wrapper struct {
			AccessToken  string    `json:"access_token"`
			RefreshToken string    `json:"refresh_token"`
			IDToken      string    `json:"id_token"`
			AccountID    string    `json:"account_id"`
			Email        string    `json:"email"`
			ExpiresAt    time.Time `json:"expires_at"`
			UpdatedAt    time.Time `json:"updated_at"`
			Tokens       *struct {
				AccessToken  string `json:"access_token"`
				RefreshToken string `json:"refresh_token"`
				IDToken      string `json:"id_token"`
				AccountID    string `json:"account_id"`
			} `json:"tokens"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return CodexTokenPayload{}, fmt.Errorf("解析 Codex auth.json 失败: %w", err)
		}
		if wrapper.Tokens != nil {
			payload.AccessToken = strings.TrimSpace(wrapper.Tokens.AccessToken)
			payload.RefreshToken = strings.TrimSpace(wrapper.Tokens.RefreshToken)
			payload.IDToken = strings.TrimSpace(wrapper.Tokens.IDToken)
			payload.AccountID = strings.TrimSpace(wrapper.Tokens.AccountID)
		}
		if payload.AccessToken == "" {
			payload.AccessToken = strings.TrimSpace(wrapper.AccessToken)
		}
		if payload.RefreshToken == "" {
			payload.RefreshToken = strings.TrimSpace(wrapper.RefreshToken)
		}
		if payload.IDToken == "" {
			payload.IDToken = strings.TrimSpace(wrapper.IDToken)
		}
		if payload.AccountID == "" {
			payload.AccountID = strings.TrimSpace(wrapper.AccountID)
		}
		payload.Email = strings.TrimSpace(wrapper.Email)
		payload.ExpiresAt = wrapper.ExpiresAt
		payload.UpdatedAt = wrapper.UpdatedAt
	} else {
		payload.AccessToken = trimmed
	}

	if payload.AccessToken == "" && payload.RefreshToken == "" {
		return CodexTokenPayload{}, errors.New("未在凭据中找到有效的 access_token 或 refresh_token")
	}

	enrichCodexClaims(&payload)
	if payload.UpdatedAt.IsZero() {
		payload.UpdatedAt = time.Now().UTC()
	}
	return payload, nil
}

// enrichCodexClaims 从 JWT 载荷中无验证解析账户 ID、邮箱与过期时间元数据（仅用于展示与路由头填充）。
func enrichCodexClaims(p *CodexTokenPayload) {
	for _, tok := range []string{p.IDToken, p.AccessToken} {
		claims, ok := decodeJWTPayload(tok)
		if !ok {
			continue
		}
		if p.Email == "" {
			if em, ok := claims["email"].(string); ok && strings.TrimSpace(em) != "" {
				p.Email = strings.TrimSpace(em)
			}
		}
		if p.AccountID == "" {
			if authObj, ok := claims["https://api.openai.com/auth"].(map[string]any); ok {
				if accID, ok := authObj["chatgpt_account_id"].(string); ok && strings.TrimSpace(accID) != "" {
					p.AccountID = strings.TrimSpace(accID)
				}
			}
			if p.AccountID == "" {
				if accID, ok := claims["chatgpt_account_id"].(string); ok && strings.TrimSpace(accID) != "" {
					p.AccountID = strings.TrimSpace(accID)
				}
			}
		}
		if tok == p.AccessToken && p.ExpiresAt.IsZero() {
			if exp, ok := claims["exp"].(float64); ok && exp > 0 {
				p.ExpiresAt = time.Unix(int64(exp), 0).UTC()
			}
		}
	}
}

func decodeJWTPayload(token string) (map[string]any, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	out := make(map[string]any)
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, false
	}
	return out, true
}

// CodexDeviceStartResult 描述 Codex OAuth 设备码授权启动响应。
type CodexDeviceStartResult struct {
	DeviceAuthID    string `json:"device_auth_id"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	IntervalSeconds int    `json:"interval_seconds"`
	ExpiresIn       int    `json:"expires_in"`
}

// StartCodexDeviceAuth 发起 OpenAI Codex 设备码授权流程（RFC 8628 风格，无需 localhost 回调）。
func StartCodexDeviceAuth(ctx context.Context, httpClient *http.Client) (*CodexDeviceStartResult, error) {
	if httpClient == nil {
		httpClient = netguard.NewClient(30 * time.Second)
	}
	bodyBytes, _ := json.Marshal(map[string]string{
		"client_id": CodexOAuthClientID,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, CodexAuthIssuer+"/api/accounts/deviceauth/usercode", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pine-codex-oauth/1.0")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接 OpenAI 授权服务失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("OpenAI 设备码登录未启用或被拒绝（HTTP %d）：请先在 ChatGPT 设置 → Security 中开启 Device Code Authorization，或改用导入 ~/.codex/auth.json", resp.StatusCode)
		}
		return nil, fmt.Errorf("申请 Codex 设备码失败（HTTP %d）: %s", resp.StatusCode, truncateString(msg, 240))
	}

	var parsed struct {
		DeviceAuthID string          `json:"device_auth_id"`
		UserCode     string          `json:"user_code"`
		UserCodeAlt  string          `json:"usercode"`
		Interval     json.RawMessage `json:"interval"`
		ExpiresIn    json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 Codex 设备码响应失败: %w", err)
	}
	userCode := strings.TrimSpace(parsed.UserCode)
	if userCode == "" {
		userCode = strings.TrimSpace(parsed.UserCodeAlt)
	}
	if strings.TrimSpace(parsed.DeviceAuthID) == "" || userCode == "" {
		return nil, errors.New("OpenAI 授权服务未返回有效的设备授权码")
	}
	interval := parseFlexInt(parsed.Interval, 5)
	if interval < 3 {
		interval = 5
	}
	expiresIn := parseFlexInt(parsed.ExpiresIn, 900)
	if expiresIn <= 0 {
		expiresIn = 900
	}
	return &CodexDeviceStartResult{
		DeviceAuthID:    strings.TrimSpace(parsed.DeviceAuthID),
		UserCode:        userCode,
		VerificationURL: CodexDeviceVerifyURL,
		IntervalSeconds: interval,
		ExpiresIn:       expiresIn,
	}, nil
}

// CodexDevicePollResult 表示一次设备码轮询状态：pending（待确认）| authorized（已授权并换取令牌）。
type CodexDevicePollResult struct {
	Status  string
	Payload CodexTokenPayload
	Message string
}

// PollCodexDeviceAuth 轮询 OpenAI 设备授权状态；用户确认后自动使用 authorization_code 换取完整 OAuth 令牌。
func PollCodexDeviceAuth(ctx context.Context, httpClient *http.Client, deviceAuthID, userCode string) (*CodexDevicePollResult, error) {
	if httpClient == nil {
		httpClient = netguard.NewClient(30 * time.Second)
	}
	bodyBytes, _ := json.Marshal(map[string]string{
		"device_auth_id": strings.TrimSpace(deviceAuthID),
		"user_code":      strings.TrimSpace(userCode),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, CodexAuthIssuer+"/api/accounts/deviceauth/token", bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pine-codex-oauth/1.0")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("轮询 Codex 设备授权失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))

	// 403/404/429 在 OpenAI 设备码轮询接口中均表示用户尚未在浏览器完成确认。
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusTooManyRequests {
		return &CodexDevicePollResult{
			Status:  "pending",
			Message: "等待在浏览器完成 ChatGPT 授权确认...",
		}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		low := strings.ToLower(string(raw))
		if strings.Contains(low, "authorization_pending") || strings.Contains(low, "slow_down") {
			return &CodexDevicePollResult{
				Status:  "pending",
				Message: "等待在浏览器完成 ChatGPT 授权确认...",
			}, nil
		}
		return nil, fmt.Errorf("Codex 设备授权轮询失败（HTTP %d）: %s", resp.StatusCode, truncateString(strings.TrimSpace(string(raw)), 240))
	}

	var authResp struct {
		AuthorizationCode string `json:"authorization_code"`
		CodeVerifier      string `json:"code_verifier"`
	}
	if err := json.Unmarshal(raw, &authResp); err != nil {
		return nil, fmt.Errorf("解析 Codex 设备授权响应失败: %w", err)
	}
	if strings.TrimSpace(authResp.AuthorizationCode) == "" {
		return &CodexDevicePollResult{
			Status:  "pending",
			Message: "等待在浏览器完成 ChatGPT 授权确认...",
		}, nil
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {strings.TrimSpace(authResp.AuthorizationCode)},
		"redirect_uri":  {CodexAuthIssuer + "/deviceauth/callback"},
		"client_id":     {CodexOAuthClientID},
		"code_verifier": {strings.TrimSpace(authResp.CodeVerifier)},
	}
	payload, err := exchangeCodexOAuthForm(ctx, httpClient, form)
	if err != nil {
		return nil, err
	}
	return &CodexDevicePollResult{
		Status:  "authorized",
		Payload: payload,
		Message: "ChatGPT / Codex 订阅授权成功",
	}, nil
}

// RefreshCodexToken 使用 refresh_token 向 OpenAI OAuth 端点刷新访问令牌。
func RefreshCodexToken(ctx context.Context, httpClient *http.Client, current CodexTokenPayload) (CodexTokenPayload, error) {
	if strings.TrimSpace(current.RefreshToken) == "" {
		return current, errors.New("缺少 refresh_token，无法自动刷新 Codex 订阅令牌，请重新授权")
	}
	if httpClient == nil {
		httpClient = netguard.NewClient(30 * time.Second)
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {strings.TrimSpace(current.RefreshToken)},
		"client_id":     {CodexOAuthClientID},
	}
	next, err := exchangeCodexOAuthForm(ctx, httpClient, form)
	if err != nil {
		return current, err
	}
	if next.RefreshToken == "" {
		next.RefreshToken = current.RefreshToken
	}
	if next.IDToken == "" {
		next.IDToken = current.IDToken
	}
	if next.AccountID == "" {
		next.AccountID = current.AccountID
	}
	if next.Email == "" {
		next.Email = current.Email
	}
	enrichCodexClaims(&next)
	return next, nil
}

func exchangeCodexOAuthForm(ctx context.Context, httpClient *http.Client, form url.Values) (CodexTokenPayload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, CodexAuthIssuer+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return CodexTokenPayload{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "pine-codex-oauth/1.0")

	resp, err := httpClient.Do(req)
	if err != nil {
		return CodexTokenPayload{}, fmt.Errorf("换取 Codex OAuth 令牌失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return CodexTokenPayload{}, fmt.Errorf("Codex OAuth 令牌接口返回错误（HTTP %d）: %s", resp.StatusCode, truncateString(strings.TrimSpace(string(raw)), 240))
	}

	var tokenResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tokenResp); err != nil {
		return CodexTokenPayload{}, fmt.Errorf("解析 Codex OAuth 令牌响应失败: %w", err)
	}
	if strings.TrimSpace(tokenResp.AccessToken) == "" {
		return CodexTokenPayload{}, errors.New("Codex OAuth 响应缺少 access_token")
	}

	now := time.Now().UTC()
	payload := CodexTokenPayload{
		AccessToken:  strings.TrimSpace(tokenResp.AccessToken),
		RefreshToken: strings.TrimSpace(tokenResp.RefreshToken),
		IDToken:      strings.TrimSpace(tokenResp.IDToken),
		UpdatedAt:    now,
	}
	if tokenResp.ExpiresIn > 0 {
		payload.ExpiresAt = now.Add(time.Duration(tokenResp.ExpiresIn) * time.Second)
	}
	enrichCodexClaims(&payload)
	return payload, nil
}

// CodexTokenRefresher 使用 singleflight 按 secretID 合并并发刷新请求，
// 防止多 Worker 或子代理同时使用一次性 refresh_token 刷新造成令牌互相踢掉失效。
type CodexTokenRefresher struct {
	group      singleflight.Group
	httpClient *http.Client
}

// NewCodexTokenRefresher 创建并发安全的 Codex 订阅令牌刷新器。
func NewCodexTokenRefresher() *CodexTokenRefresher {
	return &CodexTokenRefresher{
		httpClient: netguard.NewClient(30 * time.Second),
	}
}

// EnsureFresh 检查并在临近过期时单飞刷新指定密钥对应的 Codex 订阅令牌，刷新后通过 persist 回调原子回写加密库。
func (r *CodexTokenRefresher) EnsureFresh(
	ctx context.Context,
	secretKey string,
	rawCredential string,
	persist func(ctx context.Context, encoded string, expiresAt *time.Time) error,
) (CodexTokenPayload, error) {
	payload, err := ParseCodexCredential(rawCredential)
	if err != nil {
		return CodexTokenPayload{}, err
	}
	if !payload.NeedsRefresh(5 * time.Minute) {
		return payload, nil
	}
	if r == nil {
		return payload, nil
	}
	sfKey := strings.TrimSpace(secretKey)
	if sfKey == "" {
		sfKey = "codex-default"
	}
	val, err, _ := r.group.Do(sfKey, func() (any, error) {
		refreshed, rerr := RefreshCodexToken(ctx, r.httpClient, payload)
		if rerr != nil {
			return payload, rerr
		}
		if persist != nil {
			if encoded, merr := json.Marshal(refreshed); merr == nil {
				var exp *time.Time
				if !refreshed.ExpiresAt.IsZero() {
					t := refreshed.ExpiresAt
					exp = &t
				}
				_ = persist(ctx, string(encoded), exp)
			}
		}
		return refreshed, nil
	})
	if err != nil {
		// 若已有未完全过期的 access_token，刷新偶发网络抖动时仍可降级尝试使用现有令牌。
		if payload.AccessToken != "" && (payload.ExpiresAt.IsZero() || time.Now().UTC().Before(payload.ExpiresAt)) {
			return payload, nil
		}
		return payload, err
	}
	return val.(CodexTokenPayload), nil
}

func parseFlexInt(raw json.RawMessage, fallback int) int {
	if len(raw) == 0 {
		return fallback
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil && n > 0 {
		return n
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(s)); err == nil && v > 0 {
			return v
		}
	}
	return fallback
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
