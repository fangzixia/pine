// Package preview 实现独立泛域名反向代理，校验 HMAC 短时令牌并将流量安全转发至隔离沙箱。
package preview

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"pine/internal/apperr"
	"pine/internal/crypto"
	"pine/internal/domain"
	"pine/internal/storage"
)

const (
	routeKindTarget = "target"
	routeKindStatic = "static"
	routeKindLive   = "live"

	// routeProbeTimeout 是代理命中实时目标前的短超时 TCP 探测上限；
	// 探测失败仅回退给调用方，不删除可能只是瞬时不可达的路由。
	routeProbeTimeout = 300 * time.Millisecond
)

// RouteStore 定义预览路由持久化与组织状态校验所需的最小存储契约（由 store.Repository 实现）；
// 内存 map 仅作为读缓存，未命中时从持久化存储回查并回填，保证重启与多副本下路由可用。
type RouteStore interface {
	UpsertPreviewRoute(ctx context.Context, orgID, key, kind, target string) error
	GetPreviewRoute(ctx context.Context, key string) (domain.PreviewRoute, error)
	DeletePreviewRoute(ctx context.Context, orgID, key string) error
	IsOrgActive(ctx context.Context, orgID string) (bool, error)
}

// HostedAppKey 返回平台托管静态应用的路由键（带组织 ID，避免不同租户同名 slug 共用同一缓存键）。
func HostedAppKey(orgID, slug string) string {
	return "app:" + orgID + ":" + slug
}

// HostedLiveDir 返回按租户隔离的托管静态应用发布目录：<数据根>/live-apps/<orgID>/<slug>。
// orgID 与 slug 都必须通过安全目录段校验，杜绝路径穿越。
func HostedLiveDir(orgID, slug string) (string, bool) {
	return storage.LiveAppDir(orgID, slug)
}

// visualInspectorScript 注入到 ?pine_inspect=1 预览页面中的轻量 DOM 点选标注脚本（悬停高亮 + 点击 postMessage 回传）。
const visualInspectorScript = `<script data-pine-inspector="1">
(function(){
  if (window.__pineInspectorLoaded) return;
  window.__pineInspectorLoaded = true;
  var box = document.createElement('div');
  box.style.cssText = 'position:fixed;pointer-events:none;z-index:2147483647;border:2px solid #1f5a8a;background:rgba(31,90,138,0.08);border-radius:4px;display:none;transition:all 60ms ease;';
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
      type: 'pine-inspect-select',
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

const previewCookieName = "_pine_preview_session"

// Proxy 管理泛域名预览路由表、路径级静态目录直出与 HMAC 鉴权反代。
type Proxy struct {
	cipher        *crypto.Cipher
	baseDomain    string
	mu            sync.RWMutex
	targets       map[string]*url.URL  // key (sandboxID / requirementID) -> internal endpoint
	staticDirs    map[string]string    // key (sandboxID / requirementID / 托管应用键) -> local static root dir
	routeOrgs     map[string]string    // key -> organizationID（用于跨租户校验与停用/删除组织时的内存缓存驱逐）
	routeExpiries map[string]time.Time // 可选过期时间（外部分享链接等临时路由），到期后自动清理且不再命中
	store         RouteStore           // 预览路由持久化存储；未注入时仅使用进程内缓存
}

// NewProxy 创建预览反向代理实例。
func NewProxy(cipher *crypto.Cipher, baseDomain string) *Proxy {
	hostOnly, _, _ := strings.Cut(strings.ToLower(baseDomain), ":")
	return &Proxy{
		cipher:        cipher,
		baseDomain:    hostOnly,
		targets:       make(map[string]*url.URL),
		staticDirs:    make(map[string]string),
		routeOrgs:     make(map[string]string),
		routeExpiries: make(map[string]time.Time),
	}
}

// SetRouteStore 注入预览路由持久化存储，使注册的路由在进程重启与多副本间可恢复。
func (p *Proxy) SetRouteStore(store RouteStore) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.store = store
	p.mu.Unlock()
}

// Register 绑定需求、沙箱或托管应用路由键到内部实时服务端点地址；先写入持久化存储，再更新内存缓存。
func (p *Proxy) Register(ctx context.Context, orgID, key, endpoint string) error {
	orgID = strings.TrimSpace(orgID)
	key = strings.TrimSpace(key)
	endpoint = strings.TrimSpace(endpoint)
	if orgID == "" || key == "" || endpoint == "" {
		return fmt.Errorf("预览路由的组织 ID、路由键与端点地址均不能为空")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("解析预览端点失败: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("预览端点必须是合法的 http/https 地址")
	}
	return p.registerRoute(ctx, orgID, key, routeKindTarget, u.String())
}

// RegisterStaticDir 绑定需求或沙箱 ID 到本地静态文件目录（适用于纯 HTML/前端构建产物预览）。
func (p *Proxy) RegisterStaticDir(ctx context.Context, orgID, key, dir string) error {
	return p.registerDir(ctx, orgID, key, routeKindStatic, dir)
}

// RegisterLiveDir 绑定平台已发布静态应用的路由键到持久化托管发布目录，便于重启后按库恢复。
func (p *Proxy) RegisterLiveDir(ctx context.Context, orgID, key, dir string) error {
	return p.registerDir(ctx, orgID, key, routeKindLive, dir)
}

// RegisterLiveDirUntil 仅在进程内缓存托管静态目录路由并绑定绝对过期时间，供外部分享链接等按令牌临时生成的入口使用：
// 每次访问分享链接都会按持久化的分享链接记录重新登记，无需把一次性令牌键写入持久化路由表，避免令牌过期后残留无限增长；
// 到期后解析与访问均视为未命中并自动清理内存条目。
func (p *Proxy) RegisterLiveDirUntil(ctx context.Context, orgID, key, dir string, expiresAt time.Time) error {
	if p == nil {
		return fmt.Errorf("预览代理未初始化")
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("登记临时预览路由已取消: %w", err)
	}
	orgID = strings.TrimSpace(orgID)
	key = strings.TrimSpace(key)
	dir = strings.TrimSpace(dir)
	if orgID == "" || key == "" || dir == "" {
		return fmt.Errorf("预览路由的组织 ID、路由键与目录路径均不能为空")
	}
	now := time.Now()
	if !expiresAt.After(now) {
		return fmt.Errorf("临时预览路由已过期")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("解析预览目录失败: %w", err)
	}
	p.mu.Lock()
	p.purgeExpiredRoutesLocked(now)
	p.staticDirs[key] = abs
	p.routeOrgs[key] = orgID
	delete(p.targets, key)
	p.routeExpiries[key] = expiresAt
	p.mu.Unlock()
	return nil
}

// purgeExpiredRoutesLocked 清理已到期的临时路由条目；调用方必须持有 p.mu 写锁。
func (p *Proxy) purgeExpiredRoutesLocked(now time.Time) {
	for key, until := range p.routeExpiries {
		if now.Before(until) {
			continue
		}
		delete(p.routeExpiries, key)
		delete(p.targets, key)
		delete(p.staticDirs, key)
		delete(p.routeOrgs, key)
	}
}

// EvictOrg 立即驱逐指定组织在进程内缓存的全部预览与托管路由（用于组织停用或删除时立刻止流）。
func (p *Proxy) EvictOrg(orgID string) {
	if p == nil {
		return
	}
	orgID = strings.TrimSpace(orgID)
	if orgID == "" {
		return
	}
	p.mu.Lock()
	for key, owner := range p.routeOrgs {
		if owner == orgID {
			delete(p.routeOrgs, key)
			delete(p.targets, key)
			delete(p.staticDirs, key)
			delete(p.routeExpiries, key)
		}
	}
	p.mu.Unlock()
}

func (p *Proxy) registerDir(ctx context.Context, orgID, key, kind, dir string) error {
	orgID = strings.TrimSpace(orgID)
	key = strings.TrimSpace(key)
	dir = strings.TrimSpace(dir)
	if orgID == "" || key == "" || dir == "" {
		return fmt.Errorf("预览路由的组织 ID、路由键与目录路径均不能为空")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("解析预览目录失败: %w", err)
	}
	return p.registerRoute(ctx, orgID, key, kind, abs)
}

func (p *Proxy) registerRoute(ctx context.Context, orgID, key, kind, target string) error {
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store != nil {
		if err := store.UpsertPreviewRoute(ctx, orgID, key, kind, target); err != nil {
			return fmt.Errorf("持久化预览路由 %s 失败: %w", key, err)
		}
	}
	if kind == routeKindTarget {
		u, err := url.Parse(target)
		if err != nil {
			return fmt.Errorf("解析预览端点失败: %w", err)
		}
		p.mu.Lock()
		p.purgeExpiredRoutesLocked(time.Now())
		delete(p.routeExpiries, key)
		p.targets[key] = u
		p.routeOrgs[key] = orgID
		delete(p.staticDirs, key)
		p.mu.Unlock()
		return nil
	}
	p.mu.Lock()
	p.purgeExpiredRoutesLocked(time.Now())
	delete(p.routeExpiries, key)
	p.staticDirs[key] = target
	p.routeOrgs[key] = orgID
	delete(p.targets, key)
	p.mu.Unlock()
	return nil
}

// Unregister 删除指定路由键的持久化记录与内存缓存，用于沙箱回收或路由失效清理；记录不存在时视为已清理。
// 先删持久化存储，成功或记录不存在后再清内存缓存；持久化删除失败时保留缓存避免调用方误以为路由已失效。
func (p *Proxy) Unregister(ctx context.Context, orgID, key string) error {
	if p == nil {
		return nil
	}
	orgID = strings.TrimSpace(orgID)
	key = strings.TrimSpace(key)
	if key == "" {
		return nil
	}
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store != nil && orgID != "" {
		if err := store.DeletePreviewRoute(ctx, orgID, key); err != nil {
			if appErr, ok := apperr.AsAppError(err); !ok || appErr.Code != "NOT_FOUND" {
				return fmt.Errorf("删除预览路由 %s 失败: %w", key, err)
			}
		}
	}
	p.mu.Lock()
	delete(p.targets, key)
	delete(p.staticDirs, key)
	delete(p.routeOrgs, key)
	delete(p.routeExpiries, key)
	p.mu.Unlock()
	return nil
}

// RouteOrganization 返回路由键在持久化存储中的归属组织 ID；未注入存储或路由不存在时返回空字符串。
func (p *Proxy) RouteOrganization(ctx context.Context, key string) string {
	if p == nil {
		return ""
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store == nil {
		return ""
	}
	route, err := store.GetPreviewRoute(ctx, key)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(route.OrganizationID)
}

// ResolveTarget 返回路由键当前生效的目标（实时服务端点 URL 或本地静态/托管目录绝对路径），
// 内存未命中时回查持久化路由表并回填缓存，供试跑台等按路由键解析目标。
func (p *Proxy) ResolveTarget(ctx context.Context, key string) (string, bool) {
	_, target, ok := p.resolveRoute(ctx, strings.TrimSpace(key))
	if !ok {
		return "", false
	}
	return target, true
}

// resolveRouteWithOrg 优先从内存缓存解析路由及所属组织，未命中时从持久化存储加载并回填缓存。
func (p *Proxy) resolveRouteWithOrg(ctx context.Context, key string) (kind, target, orgID string, ok bool) {
	if p == nil || key == "" {
		return "", "", "", false
	}
	now := time.Now()
	p.mu.RLock()
	if until, hasExpiry := p.routeExpiries[key]; hasExpiry && !now.Before(until) {
		p.mu.RUnlock()
		// 临时路由已过期：清理内存条目并视为未命中，不回退到持久化存储，避免过期令牌入口复活。
		p.mu.Lock()
		if cur, exists := p.routeExpiries[key]; exists && !time.Now().Before(cur) {
			delete(p.routeExpiries, key)
			delete(p.targets, key)
			delete(p.staticDirs, key)
			delete(p.routeOrgs, key)
		}
		p.mu.Unlock()
		return "", "", "", false
	}
	if u, exists := p.targets[key]; exists {
		owner := p.routeOrgs[key]
		p.mu.RUnlock()
		return routeKindTarget, u.String(), owner, true
	}
	if dir, exists := p.staticDirs[key]; exists {
		owner := p.routeOrgs[key]
		p.mu.RUnlock()
		return routeKindStatic, dir, owner, true
	}
	store := p.store
	p.mu.RUnlock()
	if store == nil {
		return "", "", "", false
	}
	route, err := store.GetPreviewRoute(ctx, key)
	if err != nil {
		return "", "", "", false
	}
	owner := strings.TrimSpace(route.OrganizationID)
	switch route.Kind {
	case routeKindTarget:
		u, perr := url.Parse(strings.TrimSpace(route.Target))
		if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", "", "", false
		}
		p.mu.Lock()
		delete(p.routeExpiries, key)
		p.targets[key] = u
		p.routeOrgs[key] = owner
		delete(p.staticDirs, key)
		p.mu.Unlock()
		return routeKindTarget, u.String(), owner, true
	case routeKindStatic, routeKindLive:
		dir := strings.TrimSpace(route.Target)
		if dir == "" || !filepath.IsAbs(dir) {
			return "", "", "", false
		}
		info, serr := os.Stat(dir)
		if serr != nil || !info.IsDir() {
			return "", "", "", false
		}
		p.mu.Lock()
		delete(p.routeExpiries, key)
		p.staticDirs[key] = dir
		p.routeOrgs[key] = owner
		delete(p.targets, key)
		p.mu.Unlock()
		return route.Kind, dir, owner, true
	default:
		return "", "", "", false
	}
}

func (p *Proxy) resolveRoute(ctx context.Context, key string) (kind, target string, ok bool) {
	kind, target, _, ok = p.resolveRouteWithOrg(ctx, key)
	return kind, target, ok
}

// applySameOriginSandboxHeaders 为挂载在控制台同源路径（/preview/*、/apps/*、/share/*）下的租户内容
// 强制下发 CSP sandbox（不含 allow-same-origin），即使新标签页打开也会落入不透明隔离源（null origin），
// 防止租户页面脚本读取控制台 pine_csrf Cookie 或携带会话 Cookie 越权调用 /api/v1/*。
func applySameOriginSandboxHeaders(h http.Header) {
	h.Del("Set-Cookie")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals")
}

// applyIsolatedOriginHeaders 为独立跨源域名（<slug>.localhost、<slug>.<AppBaseDomain>、已验证自定义域名、
// <id>.preview.localhost 等）下服务的租户应用设置基础防嗅探头；由于已与控制台严格跨源隔离且控制面路由不可达，
// 不再注入 CSP sandbox，从而允许麦克风/摄像头、localStorage、IndexedDB 等完整浏览器能力正常工作。
func applyIsolatedOriginHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
}

// HasRoute 判断指定路由键是否存在活跃且所属组织为 active 的实时端点或静态目录路由。
func (p *Proxy) HasRoute(ctx context.Context, key string) bool {
	if p == nil {
		return false
	}
	kind, target, ownerOrg, ok := p.resolveRouteWithOrg(ctx, strings.TrimSpace(key))
	if !ok {
		return false
	}
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store != nil && ownerOrg != "" {
		active, err := store.IsOrgActive(ctx, ownerOrg)
		if err != nil || !active {
			p.EvictOrg(ownerOrg)
			return false
		}
	}
	if kind == routeKindTarget {
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return false
		}
		return hostReachable(ctx, u)
	}
	return target != ""
}

// ServeByKey 按路径键（requirementID、sandboxID 或托管应用键）在控制台同源路径下代理实时应用或静态目录，
// 始终附带 CSP sandbox 隔离头；未注册或所属组织非 active 时返回 false。
func (p *Proxy) ServeByKey(w http.ResponseWriter, r *http.Request, key, subPath string) bool {
	return p.serveByKey(w, r, key, subPath, false)
}

// ServeIsolatedByKey 按路径键在独立跨源域名下代理实时应用或静态目录（不注入 CSP sandbox），
// 调用方必须已确保请求 Host 与控制台严格跨源隔离；未注册或所属组织非 active 时返回 false。
func (p *Proxy) ServeIsolatedByKey(w http.ResponseWriter, r *http.Request, key, subPath string) bool {
	return p.serveByKey(w, r, key, subPath, true)
}

func (p *Proxy) serveByKey(w http.ResponseWriter, r *http.Request, key, subPath string, isolated bool) bool {
	kind, target, ownerOrg, ok := p.resolveRouteWithOrg(r.Context(), strings.TrimSpace(key))
	if !ok {
		return false
	}
	// 二次校验归属组织是否处于 active 状态，防止组织被停用或删除后内存缓存继续对外放行。
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store != nil && ownerOrg != "" {
		active, err := store.IsOrgActive(r.Context(), ownerOrg)
		if err != nil || !active {
			p.EvictOrg(ownerOrg)
			return false
		}
	}
	inspect := r.URL.Query().Get("pine_inspect") == "1"
	if !strings.HasPrefix(subPath, "/") {
		subPath = "/" + subPath
	}
	applyHeaders := applySameOriginSandboxHeaders
	if isolated {
		applyHeaders = applyIsolatedOriginHeaders
	}
	if kind == routeKindTarget {
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return false
		}
		// 目标瞬时不可达时不删除路由，只返回 false 交由调用方回退（如静态预览接管）。
		if !hostReachable(r.Context(), u) {
			return false
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = subPath
		rp := httputil.NewSingleHostReverseProxy(u)
		rp.ModifyResponse = func(resp *http.Response) error {
			applyHeaders(resp.Header)
			return nil
		}
		if inspect {
			r2.Header.Del("Accept-Encoding")
			iw := &htmlInjectWriter{ResponseWriter: w}
			rp.ServeHTTP(iw, r2)
			iw.flush()
			return true
		}
		rp.ServeHTTP(w, r2)
		return true
	}
	applyHeaders(w.Header())
	r2 := r.Clone(r.Context())
	r2.URL.Path = subPath
	if inspect {
		iw := &htmlInjectWriter{ResponseWriter: w}
		http.FileServer(http.Dir(target)).ServeHTTP(iw, r2)
		iw.flush()
		return true
	}
	http.FileServer(http.Dir(target)).ServeHTTP(w, r2)
	return true
}

// hostReachable 在 routeProbeTimeout 内探测目标主机 TCP 端口是否可连接，用于代理回退决策。
func hostReachable(ctx context.Context, u *url.URL) bool {
	if u == nil || u.Host == "" {
		return false
	}
	host := u.Host
	if _, _, err := net.SplitHostPort(host); err != nil {
		port := "80"
		if strings.EqualFold(u.Scheme, "https") {
			port = "443"
		}
		host = net.JoinHostPort(strings.Trim(host, "[]"), port)
	}
	probeCtx, cancel := context.WithTimeout(ctx, routeProbeTimeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(probeCtx, "tcp", host)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ExtractSandboxID 判断当前请求的 Host 是否属于预览泛域名，并解析出对应的沙箱/需求 ID。
// 本地统一使用 <id>.preview.localhost（保留 <slug>.localhost 给已发布托管应用），
// 线上可配置 <id>.preview.<base> 或独立非 localhost 泛域名 <id>.<base>。
func (p *Proxy) ExtractSandboxID(host string) (string, bool) {
	hostOnly, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(host)), ":")
	suffixes := []string{".preview.localhost"}
	if p.baseDomain != "" && p.baseDomain != "localhost" {
		suffixes = append(suffixes, ".preview."+p.baseDomain, "."+p.baseDomain)
	}
	for _, suffix := range suffixes {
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

	// 首次通过 URL 参数 _pine_pt 携带短时签名令牌时，验证通过后种下子域隔离 Cookie 并剥离参数重定向。
	if pt := r.URL.Query().Get("_pine_pt"); pt != "" {
		if _, err := p.cipher.VerifyPreviewToken(pt, sandboxID); err != nil {
			http.Error(w, "预览令牌无效或已过期", http.StatusUnauthorized)
			return
		}
		isHTTPS := r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
		sameSite := http.SameSiteLaxMode
		if isHTTPS {
			// HTTPS 跨源子域内嵌 iframe 场景下使用 SameSite=None; Secure，兼容控制台与预览域名跨站部署。
			sameSite = http.SameSiteNoneMode
		}
		http.SetCookie(w, &http.Cookie{
			Name:     previewCookieName,
			Value:    pt,
			Path:     "/",
			HttpOnly: true,
			Secure:   isHTTPS,
			SameSite: sameSite,
			MaxAge:   int((30 * time.Minute).Seconds()),
		})
		q := r.URL.Query()
		q.Del("_pine_pt")
		// 折叠前导多重斜杠，杜绝 //evil.com 等协议相对 Open Redirect。
		cleanPath := "/" + strings.TrimLeft(r.URL.Path, "/\\")
		cleanURL := cleanPath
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
	claims, err := p.cipher.VerifyPreviewToken(cookie.Value, sandboxID)
	if err != nil {
		http.Error(w, "预览凭证无效或已过期", http.StatusUnauthorized)
		return
	}

	// 内存缓存未命中时回查持久化路由表，并严格校验令牌归属组织与路由归属组织一致、且组织处于 active 状态。
	kind, target, routeOrg, exists := p.resolveRouteWithOrg(r.Context(), sandboxID)
	if !exists {
		http.Error(w, "预览沙箱未运行或已回收", http.StatusBadGateway)
		return
	}
	if routeOrg != "" && claims.OrganizationID != routeOrg {
		http.Error(w, "预览凭证与目标组织不匹配", http.StatusForbidden)
		return
	}
	p.mu.RLock()
	store := p.store
	p.mu.RUnlock()
	if store != nil && routeOrg != "" {
		active, aerr := store.IsOrgActive(r.Context(), routeOrg)
		if aerr != nil || !active {
			p.EvictOrg(routeOrg)
			http.Error(w, "所属组织已停用或不可用", http.StatusForbidden)
			return
		}
	}
	inspect := r.URL.Query().Get("pine_inspect") == "1"
	if kind == routeKindTarget {
		u, err := url.Parse(target)
		if err != nil {
			http.Error(w, "预览沙箱地址无效", http.StatusBadGateway)
			return
		}
		rp := httputil.NewSingleHostReverseProxy(u)
		rp.ModifyResponse = func(resp *http.Response) error {
			applyIsolatedOriginHeaders(resp.Header)
			return nil
		}
		if inspect {
			r2 := r.Clone(r.Context())
			r2.Header.Del("Accept-Encoding")
			iw := &htmlInjectWriter{ResponseWriter: w}
			rp.ServeHTTP(iw, r2)
			iw.flush()
			return
		}
		rp.ServeHTTP(w, r)
		return
	}
	applyIsolatedOriginHeaders(w.Header())
	if inspect {
		iw := &htmlInjectWriter{ResponseWriter: w}
		http.FileServer(http.Dir(target)).ServeHTTP(iw, r)
		iw.flush()
		return
	}
	http.FileServer(http.Dir(target)).ServeHTTP(w, r)
}
