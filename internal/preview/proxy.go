// Package preview 实现独立泛域名反向代理，校验 HMAC 短时令牌并将流量安全转发至隔离沙箱。
package preview

import (
	"bytes"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"matrix/internal/crypto"
)

var (
	tenantDirPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
	appSlugPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,40}$`)
)

// HostedAppKey 返回平台托管静态应用的路由键（带组织 ID，避免不同租户同名 slug 共用同一缓存键）。
func HostedAppKey(orgID, slug string) string {
	return "app:" + orgID + ":" + slug
}

// HostedLiveDir 返回按租户隔离的托管静态应用发布目录：<TempDir>/matrix-sandboxes/live/<orgID>/<slug>。
// orgID 与 slug 都必须通过安全目录段校验，杜绝路径穿越。
func HostedLiveDir(orgID, slug string) (string, bool) {
	orgID = strings.TrimSpace(orgID)
	slug = strings.TrimSpace(slug)
	if !tenantDirPattern.MatchString(orgID) || !appSlugPattern.MatchString(slug) {
		return "", false
	}
	return filepath.Join(os.TempDir(), "matrix-sandboxes", "live", orgID, slug), true
}

// visualInspectorScript 注入到 ?mx_inspect=1 预览页面中的轻量 DOM 点选标注脚本（悬停高亮 + 点击 postMessage 回传）。
const visualInspectorScript = `<script data-matrix-inspector="1">
(function(){
  if (window.__mxInspectorLoaded) return;
  window.__mxInspectorLoaded = true;
  var box = document.createElement('div');
  box.style.cssText = 'position:fixed;pointer-events:none;z-index:2147483647;border:2px solid #4F46E5;background:rgba(79,70,229,0.08);border-radius:4px;display:none;transition:all 60ms ease;';
  document.documentElement.appendChild(box);
  function cssPath(el){
    if (!el || el.nodeType !== 1) return '';
    if (el.id) return '#' + el.id;
    var parts = [];
    while (el && el.nodeType === 1 && parts.length < 4) {
      var seg = el.tagName.toLowerCase();
      if (el.className && typeof el.className === 'string') {
        var cls = el.className.trim().split(/\s+/).filter(Boolean).slice(0,2);
        if (cls.length) seg += '.' + cls.join('.');
      }
      parts.unshift(seg);
      el = el.parentElement;
    }
    return parts.join(' > ');
  }
  document.addEventListener('mousemove', function(e){
    var t = e.target;
    if (!t || t === box || !t.getBoundingClientRect) return;
    var r = t.getBoundingClientRect();
    box.style.display = 'block';
    box.style.left = r.left + 'px';
    box.style.top = r.top + 'px';
    box.style.width = r.width + 'px';
    box.style.height = r.height + 'px';
  }, true);
  document.addEventListener('click', function(e){
    e.preventDefault();
    e.stopPropagation();
    var t = e.target;
    var r = t && t.getBoundingClientRect ? t.getBoundingClientRect() : {left:0,top:0};
    var label = (t && (t.innerText || t.getAttribute('aria-label') || t.tagName) || '元素').trim().slice(0, 48);
    window.parent.postMessage({
      type: 'mx-inspect-select',
      selector: cssPath(t),
      element_label: label,
      page_url: window.location.pathname,
      pos_x: Math.round(((r.left + (r.width||0)/2) / Math.max(window.innerWidth, 1)) * 100),
      pos_y: Math.round(((r.top + (r.height||0)/2) / Math.max(window.innerHeight, 1)) * 100)
    }, '*');
  }, true);
})();
</script>`

type htmlInjectWriter struct {
	http.ResponseWriter
	buf        bytes.Buffer
	statusCode int
}

func (w *htmlInjectWriter) WriteHeader(code int) {
	w.statusCode = code
}

func (w *htmlInjectWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

func (w *htmlInjectWriter) flush() {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	body := w.buf.Bytes()
	ct := strings.ToLower(w.Header().Get("Content-Type"))
	if strings.Contains(ct, "text/html") {
		if idx := bytes.LastIndex(bytes.ToLower(body), []byte("</body>")); idx >= 0 {
			var out bytes.Buffer
			out.Write(body[:idx])
			out.WriteString(visualInspectorScript)
			out.Write(body[idx:])
			body = out.Bytes()
		} else {
			body = append(body, []byte(visualInspectorScript)...)
		}
		w.Header().Del("Content-Encoding")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	}
	w.ResponseWriter.WriteHeader(w.statusCode)
	_, _ = w.ResponseWriter.Write(body)
}

const previewCookieName = "_matrix_preview_session"

// Proxy 管理泛域名预览路由表、路径级静态目录直出与 HMAC 鉴权反代。
type Proxy struct {
	cipher     *crypto.Cipher
	baseDomain string
	mu         sync.RWMutex
	targets    map[string]*url.URL // key (sandboxID / requirementID) -> internal endpoint
	staticDirs map[string]string   // key (sandboxID / requirementID) -> local static root dir
}

// NewProxy 创建预览反向代理实例。
func NewProxy(cipher *crypto.Cipher, baseDomain string) *Proxy {
	hostOnly, _, _ := strings.Cut(strings.ToLower(baseDomain), ":")
	return &Proxy{
		cipher:     cipher,
		baseDomain: hostOnly,
		targets:    make(map[string]*url.URL),
		staticDirs: make(map[string]string),
	}
}

// Register 绑定沙箱或需求 ID 到内部预览端点地址。
func (p *Proxy) Register(key, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.targets[key] = u
	delete(p.staticDirs, key)
	p.mu.Unlock()
	return nil
}

// RegisterStaticDir 绑定需求或沙箱 ID 到本地静态文件目录（适用于纯 HTML/前端构建产物预览）。
func (p *Proxy) RegisterStaticDir(key, dir string) {
	p.mu.Lock()
	p.staticDirs[key] = dir
	delete(p.targets, key)
	p.mu.Unlock()
}

// ServeByKey 按路径键（requirementID 或 sandboxID）直接代理实时应用或静态目录，未注册返回 false。
func (p *Proxy) ServeByKey(w http.ResponseWriter, r *http.Request, key, subPath string) bool {
	p.mu.RLock()
	target, hasTarget := p.targets[key]
	staticDir, hasStatic := p.staticDirs[key]
	p.mu.RUnlock()

	inspect := r.URL.Query().Get("mx_inspect") == "1"
	if hasTarget {
		r2 := r.Clone(r.Context())
		if !strings.HasPrefix(subPath, "/") {
			subPath = "/" + subPath
		}
		r2.URL.Path = subPath
		if inspect {
			r2.Header.Del("Accept-Encoding")
			iw := &htmlInjectWriter{ResponseWriter: w}
			httputil.NewSingleHostReverseProxy(target).ServeHTTP(iw, r2)
			iw.flush()
			return true
		}
		httputil.NewSingleHostReverseProxy(target).ServeHTTP(w, r2)
		return true
	}
	if hasStatic {
		r2 := r.Clone(r.Context())
		if !strings.HasPrefix(subPath, "/") {
			subPath = "/" + subPath
		}
		r2.URL.Path = subPath
		if inspect {
			iw := &htmlInjectWriter{ResponseWriter: w}
			http.FileServer(http.Dir(staticDir)).ServeHTTP(iw, r2)
			iw.flush()
			return true
		}
		http.FileServer(http.Dir(staticDir)).ServeHTTP(w, r2)
		return true
	}
	return false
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
