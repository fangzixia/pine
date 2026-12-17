// Package preview 实现独立泛域名反向代理，校验 HMAC 短时令牌并将流量安全转发至隔离沙箱。
package preview

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"matrix/internal/crypto"
)

const previewCookieName = "_matrix_preview_session"

// Proxy 管理泛域名预览路由表与 HMAC 鉴权反代。
type Proxy struct {
	cipher     *crypto.Cipher
	baseDomain string
	mu         sync.RWMutex
	targets    map[string]*url.URL // sandboxID -> internal endpoint
}

// NewProxy 创建预览反向代理实例。
func NewProxy(cipher *crypto.Cipher, baseDomain string) *Proxy {
	hostOnly, _, _ := strings.Cut(strings.ToLower(baseDomain), ":")
	return &Proxy{
		cipher:     cipher,
		baseDomain: hostOnly,
		targets:    make(map[string]*url.URL),
	}
}

// Register 绑定沙箱 ID 到内部预览端点地址。
func (p *Proxy) Register(sandboxID, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.targets[sandboxID] = u
	p.mu.Unlock()
	return nil
}

// Unregister 移除已销毁沙箱的预览路由。
func (p *Proxy) Unregister(sandboxID string) {
	p.mu.Lock()
	delete(p.targets, sandboxID)
	p.mu.Unlock()
}

// ExtractSandboxID 判断当前请求的 Host 是否属于预览泛域名，并解析出对应的沙箱 ID。
func (p *Proxy) ExtractSandboxID(host string) (string, bool) {
	hostOnly, _, _ := strings.Cut(strings.ToLower(host), ":")
	// 支持 <sandboxID>.preview.<base> 或 <sandboxID>.lvh.me 本地回退域名。
	for _, suffix := range []string{"." + p.baseDomain, ".preview." + p.baseDomain, ".lvh.me"} {
		if sub, ok := strings.CutSuffix(hostOnly, suffix); ok {
			if sub != "" && !strings.Contains(sub, ".") {
				return sub, true
			}
		}
	}
	return "", false
}

// ServeHTTP 校验短时预览令牌或子域 Cookie 后，将请求（含 WebSocket Upgrade）反代至沙箱应用。
func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sandboxID, ok := p.ExtractSandboxID(r.Host)
	if !ok {
		http.Error(w, "无效的预览域名", http.StatusBadRequest)
		return
	}

	// 首次通过 URL 参数 _matrix_pt 携带短时签名令牌时，验证通过后种下子域隔离 Cookie 并剥离参数重定向。
	if pt := r.URL.Query().Get("_matrix_pt"); pt != "" {
		if _, err := p.cipher.VerifyPreviewToken(pt, sandboxID); err != nil {
			http.Error(w, "预览令牌无效或已过期", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     previewCookieName,
			Value:    pt,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
			MaxAge:   int((30 * time.Minute).Seconds()),
		})
		q := r.URL.Query()
		q.Del("_matrix_pt")
		cleanURL := r.URL.Path
		if enc := q.Encode(); enc != "" {
			cleanURL += "?" + enc
		}
		http.Redirect(w, r, cleanURL, http.StatusFound)
		return
	}

	cookie, err := r.Cookie(previewCookieName)
	if err != nil || cookie.Value == "" {
		http.Error(w, "缺少预览鉴权凭证", http.StatusUnauthorized)
		return
	}
	if _, err := p.cipher.VerifyPreviewToken(cookie.Value, sandboxID); err != nil {
		http.Error(w, "预览凭证无效或已过期", http.StatusUnauthorized)
		return
	}

	p.mu.RLock()
	target, exists := p.targets[sandboxID]
	p.mu.RUnlock()
	if !exists {
		http.Error(w, "预览沙箱未运行或已回收", http.StatusBadGateway)
		return
	}

	rp := httputil.NewSingleHostReverseProxy(target)
	rp.ServeHTTP(w, r)
}
