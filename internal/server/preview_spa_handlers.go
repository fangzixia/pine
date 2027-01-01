// 实时预览路由、静态回填、托管应用与嵌入式 SPA 静态资源处理器。
package server

import (
	"context"
	"fmt"
	"html"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/preview"
	"pine/internal/storage"
)

// handlePreviewRouteAuth 校验登录态与需求组织归属后提供实时预览，防止拿到需求 UUID 即可免登录访问租户验收环境。
// 顶层新标签页访问时优先签发短时 HMAC 令牌重定向到独立预览子域（如 <id>.preview.localhost），
// 使应用在跨源安全上下文下免除 CSP sandbox，支持麦克风、localStorage 等完整浏览器能力。
func (s *Server) handlePreviewRouteAuth(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	id := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, id); err != nil {
		// 不属于当前组织的需求统一返回“预览未就绪”占位页，不泄露资源是否存在。
		s.handlePreviewNotReady(w, id)
		return nil
	}
	rest := r.PathValue("rest")
	// 仅对顶层文档导航升级到跨源预览子域；iframe 内嵌受第三方 Cookie 限制，仍由同源路径稳定承载。
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) &&
		!strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Dest")), "iframe") &&
		s.preview != nil && s.cipher != nil {
		if targetURL := s.buildIsolatedPreviewURL(r, org.OrganizationID, id, rest); targetURL != "" {
			if s.preview.HasRoute(r.Context(), id) || s.hydrateStaticPreview(r.Context(), r, id) {
				http.Redirect(w, r, targetURL, http.StatusFound)
				return nil
			}
		}
	}
	s.servePreviewRoute(w, r, id, rest)
	return nil
}

// servePreviewRoute 是预览路由的核心实现；调用方必须已完成身份与组织归属校验（登录会话或有效分享令牌）。
func (s *Server) servePreviewRoute(w http.ResponseWriter, r *http.Request, id, rest string) {
	// 无尾斜杠访问根路径时重定向加斜杠，确保 HTML 内相对路径 JS/CSS 正确解析。
	if rest == "" && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	if s.preview != nil && s.preview.ServeByKey(w, r, id, "/"+rest) {
		return
	}
	// 容器重启或内存路由表为空时，按需从需求分支拉取真实静态页面并注册预览。
	if s.preview != nil && s.hydrateStaticPreview(r.Context(), r, id) {
		if s.preview.ServeByKey(w, r, id, "/"+rest) {
			return
		}
	}
	s.handlePreviewNotReady(w, id)
}

func (s *Server) hydrateStaticPreview(ctx context.Context, r *http.Request, reqID string) bool {
	org, err := s.authSvc.ResolveRequest(ctx, r)
	if err != nil {
		return false
	}
	reqDet, err := s.repo.GetRequirementDetail(ctx, org.OrganizationID, reqID)
	if err != nil {
		return false
	}
	projDet, err := s.repo.GetProjectDetail(ctx, org.OrganizationID, reqDet.Requirement.ProjectID)
	if err != nil {
		return false
	}
	previewDir, dirErr := storage.PreviewDir(org.OrganizationID, reqID)
	if dirErr != nil {
		return false
	}
	findStatic := func(base string) string {
		for _, sub := range []string{"dist", "build", "public", "."} {
			cand := filepath.Join(base, sub)
			if info, serr := os.Stat(filepath.Join(cand, "index.html")); serr == nil && !info.IsDir() {
				return cand
			}
		}
		return ""
	}
	if dir := findStatic(previewDir); dir != "" {
		if rerr := s.preview.RegisterStaticDir(ctx, org.OrganizationID, reqID, dir); rerr != nil {
			return false
		}
		return true
	}

	token := ""
	if s.cipher != nil {
		if secrets, serr := s.repo.ListSecrets(ctx, org.OrganizationID); serr == nil {
			for _, sec := range secrets {
				if sec.ProjectID == projDet.Project.ID && sec.Kind == "git_credential" {
					if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, org.OrganizationID, sec.ID); gerr == nil {
						if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
							token = strings.TrimSpace(raw)
							break
						}
					}
				}
			}
		}
	}

	_ = os.RemoveAll(previewDir)
	branch := reqDet.Requirement.BranchName
	if branch == "" {
		branch = projDet.Project.DefaultBranch
	}
	cloneCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	gitClient := gitops.NewClient()
	var repoTarget string
	cloneToken := token
	if projDet.Project.IsManaged() {
		repoDir, rerr := storage.ResolveManagedRepoDir(projDet.Project.OrganizationID, projDet.Project.Slug)
		if rerr != nil {
			return false
		}
		repoTarget = repoDir
		cloneToken = ""
	} else {
		primaryRepo, hasRepo := projDet.Project.PrimaryRepository()
		if !hasRepo || primaryRepo.RepoURL == "" {
			return false
		}
		repoTarget = primaryRepo.RepoURL
	}
	if err := gitClient.Clone(cloneCtx, repoTarget, branch, previewDir, cloneToken); err != nil {
		if err2 := gitClient.Clone(cloneCtx, repoTarget, projDet.Project.DefaultBranch, previewDir, cloneToken); err2 != nil {
			return false
		}
	}
	if dir := findStatic(previewDir); dir != "" {
		if rerr := s.preview.RegisterStaticDir(ctx, org.OrganizationID, reqID, dir); rerr != nil {
			return false
		}
		return true
	}
	return false
}

const customDomainCacheTTL = 15 * time.Second

// splitHostPortLower 拆解 HTTP Host 头中的主机名（小写、去除 IPv6 方括号）与端口。
func splitHostPortLower(rawHost string) (host, port string) {
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		return "", ""
	}
	if h, p, err := net.SplitHostPort(rawHost); err == nil {
		return strings.ToLower(strings.Trim(h, "[]")), p
	}
	return strings.ToLower(strings.Trim(rawHost, "[]")), ""
}

// isLoopbackHost 判断主机名是否为本机回环地址。
func isLoopbackHost(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// extractHostedAppSlug 判断当前 Host 是否属于独立托管应用子域（<slug>.localhost 或 <slug>.<AppBaseDomain>）。
func (s *Server) extractHostedAppSlug(rawHost string) (string, bool) {
	hostOnly, _ := splitHostPortLower(rawHost)
	if hostOnly == "" {
		return "", false
	}
	if slug, ok := strings.CutSuffix(hostOnly, ".localhost"); ok {
		if slug != "" && slug != "preview" && !strings.Contains(slug, ".") && isValidProjectSlug(slug) {
			return slug, true
		}
	}
	if appBase, _ := splitHostPortLower(s.cfg.AppBaseDomain); appBase != "" && appBase != "localhost" {
		if slug, ok := strings.CutSuffix(hostOnly, "."+appBase); ok {
			if slug != "" && slug != "preview" && !strings.Contains(slug, ".") && isValidProjectSlug(slug) {
				return slug, true
			}
		}
	}
	return "", false
}

// resolveCustomDomainProject 按请求 Host 匹配已验证激活的自定义项目域名，带短时内存缓存避免静态资源放大数据库查询。
func (s *Server) resolveCustomDomainProject(ctx context.Context, rawHost string) (domain.Project, bool) {
	if s.repo == nil {
		return domain.Project{}, false
	}
	hostOnly, _ := splitHostPortLower(rawHost)
	if hostOnly == "" || hostOnly == "localhost" || strings.HasSuffix(hostOnly, ".localhost") || hostOnly == s.controlHost {
		return domain.Project{}, false
	}
	if net.ParseIP(hostOnly) != nil {
		return domain.Project{}, false
	}
	now := time.Now()
	s.domainMu.RLock()
	cached, ok := s.domainCache[hostOnly]
	s.domainMu.RUnlock()
	if ok && now.Before(cached.expiresAt) {
		return cached.proj, cached.found
	}
	proj, err := s.repo.GetProjectByActiveDomain(ctx, hostOnly)
	entry := cachedDomainEntry{
		proj:      proj,
		found:     err == nil,
		expiresAt: now.Add(customDomainCacheTTL),
	}
	s.domainMu.Lock()
	s.domainCache[hostOnly] = entry
	s.domainMu.Unlock()
	return entry.proj, entry.found
}

// invalidateDomainCache 在自定义域名激活或解绑后立即失效对应主机名缓存。
func (s *Server) invalidateDomainCache(hostname string) {
	hostOnly, _ := splitHostPortLower(hostname)
	if hostOnly == "" {
		return
	}
	s.domainMu.Lock()
	delete(s.domainCache, hostOnly)
	s.domainMu.Unlock()
}

// buildIsolatedHostedAppURL 为 /apps/{slug}/{rest} 构造跨源独立访问地址；
// 优先使用配置的 PINE_APP_BASE_DOMAIN，其次在本地回环请求下自动升级到 http://<slug>.localhost[:port]/，
// 使 Web 应用拥有真实 Secure Context 与独立 origin（支持麦克风、摄像头与 localStorage）。
func (s *Server) buildIsolatedHostedAppURL(r *http.Request, slug, rest string) string {
	pathPart := "/" + strings.TrimLeft(rest, "/")
	queryPart := ""
	if r.URL.RawQuery != "" {
		queryPart = "?" + r.URL.RawQuery
	}
	if rawBase := strings.TrimSpace(s.cfg.AppBaseDomain); rawBase != "" {
		scheme := "http"
		if isHTTPSRequest(r) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.cfg.PublicBaseURL)), "https://") {
			scheme = "https"
		}
		return fmt.Sprintf("%s://%s.%s%s%s", scheme, slug, strings.Trim(rawBase, "."), pathPart, queryPart)
	}
	hostOnly, port := splitHostPortLower(r.Host)
	if !isLoopbackHost(hostOnly) {
		return ""
	}
	targetHost := slug + ".localhost"
	if port != "" {
		targetHost += ":" + port
	}
	return fmt.Sprintf("http://%s%s%s", targetHost, pathPart, queryPart)
}

// buildIsolatedPreviewURL 为顶层打开的 /preview/{id}/{rest} 构造带短时 HMAC 令牌的跨源预览地址。
func (s *Server) buildIsolatedPreviewURL(r *http.Request, orgID, id, rest string) string {
	if s.cipher == nil {
		return ""
	}
	hostOnly, port := splitHostPortLower(r.Host)
	var scheme, targetHost string
	if isLoopbackHost(hostOnly) {
		scheme = "http"
		targetHost = id + ".preview.localhost"
		if port != "" {
			targetHost += ":" + port
		}
	} else if baseHost, basePort := splitHostPortLower(s.cfg.PreviewBaseDomain); baseHost != "" && baseHost != "localhost" && isHTTPSRequest(r) {
		scheme = "https"
		if strings.HasPrefix(baseHost, "preview.") {
			targetHost = id + "." + baseHost
		} else {
			targetHost = id + ".preview." + baseHost
		}
		if basePort != "" {
			targetHost += ":" + basePort
		}
	} else {
		return ""
	}
	token, err := s.cipher.SignPreviewToken(orgID, id, 30*time.Minute)
	if err != nil {
		return ""
	}
	q := url.Values{}
	for k, vals := range r.URL.Query() {
		if k == "_pine_pt" {
			continue
		}
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	q.Set("_pine_pt", token)
	pathPart := "/" + strings.TrimLeft(rest, "/")
	return fmt.Sprintf("%s://%s%s?%s", scheme, targetHost, pathPart, q.Encode())
}

// handleIsolatedHostedAppBySlug 响应来自 <slug>.localhost 或 <slug>.<AppBaseDomain> 的跨源托管应用请求。
func (s *Server) handleIsolatedHostedAppBySlug(w http.ResponseWriter, r *http.Request, slug string) {
	proj, perr := s.repo.GetProjectBySlug(r.Context(), slug)
	if perr != nil {
		s.handleHostedAppNotReady(w, nil, slug)
		return
	}
	s.serveHostedApp(w, r, proj, r.URL.Path, true)
}

func (s *Server) handleHostedAppRoute(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	rest := r.PathValue("rest")
	// 防止通过 ../ 等构造访问托管目录之外的任意文件。
	if !isValidProjectSlug(slug) {
		http.NotFound(w, r)
		return
	}
	// 公开托管入口按全平台唯一 slug 反查项目所属租户，再按组织与项目路由键转发，杜绝跨租户串站。
	proj, perr := s.repo.GetProjectBySlug(r.Context(), slug)
	if perr != nil {
		s.handleHostedAppNotReady(w, nil, slug)
		return
	}
	// Web 项目在幂等读请求下优先重定向到独立跨源域名（如 <slug>.localhost:<port> 或 <slug>.<AppBaseDomain>），
	// 摆脱同源路径的 CSP sandbox 限制，使麦克风、摄像头与本地存储等浏览器能力正常工作。
	if domain.NormalizeProjectType(proj.ProjectType) == "web" &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if isolatedURL := s.buildIsolatedHostedAppURL(r, proj.Slug, rest); isolatedURL != "" {
			http.Redirect(w, r, isolatedURL, http.StatusFound)
			return
		}
	}
	// 仅对幂等读请求补齐根路径尾斜杠，避免 POST/PUT 等后端接口调用因 302 重定向丢失请求体。
	if rest == "" && !strings.HasSuffix(r.URL.Path, "/") && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	s.serveHostedApp(w, r, proj, "/"+rest, false)
}

// serveHostedApp 统一承载已发布托管应用的代理转发、容器端点自愈与静态目录恢复；
// isolated=true 时走独立跨源无沙箱下发，isolated=false 时走控制台同源 CSP sandbox 隔离下发。
func (s *Server) serveHostedApp(w http.ResponseWriter, r *http.Request, proj domain.Project, subPath string, isolated bool) {
	liveDir, ok := preview.HostedLiveDir(proj.OrganizationID, proj.Slug)
	if !ok {
		s.handleHostedAppNotReady(w, &proj, proj.Slug)
		return
	}
	key := preview.HostedAppKey(proj.OrganizationID, proj.Slug)
	serve := func() bool {
		if s.preview == nil {
			return false
		}
		if isolated {
			return s.preview.ServeIsolatedByKey(w, r, key, subPath)
		}
		return s.preview.ServeByKey(w, r, key, subPath)
	}
	if serve() {
		return
	}
	// 控制面重启、网络尚未接入或历史路由记录为宿主机回环地址时，按受管部署标签自动重新解析可达容器端点并刷新路由。
	if s.preview != nil && s.worker != nil {
		hintURL, _ := s.preview.ResolveTarget(r.Context(), key)
		if endpoint, resolved := s.worker.ResolveHostedAppEndpoint(r.Context(), proj.OrganizationID, proj.Slug, hintURL); resolved {
			if rerr := s.preview.Register(r.Context(), proj.OrganizationID, key, endpoint); rerr == nil {
				if serve() {
					return
				}
			} else if s.logger != nil {
				s.logger.WarnContext(r.Context(), "刷新托管容器反代路由失败", "slug", proj.Slug, "endpoint", endpoint, "error", rerr)
			}
		}
	}
	// 仅 Web 项目在路由表缓存缺失时尝试从持久化静态托管目录恢复 index.html。
	if domain.NormalizeProjectType(proj.ProjectType) == "web" {
		if info, err := os.Stat(filepath.Join(liveDir, "index.html")); err == nil && !info.IsDir() {
			if s.preview != nil {
				if rerr := s.preview.RegisterLiveDir(r.Context(), proj.OrganizationID, key, liveDir); rerr != nil {
					if s.logger != nil {
						s.logger.WarnContext(r.Context(), "恢复托管应用预览路由失败", "slug", proj.Slug, "error", rerr)
					}
					s.handleHostedAppNotReady(w, &proj, proj.Slug)
					return
				}
				if serve() {
					return
				}
			}
		}
	}
	s.handleHostedAppNotReady(w, &proj, proj.Slug)
}

// handleHostedAppNotReady 为 /apps/{slug} 已发布托管入口输出按项目形态分流的不可达提示页，
// 避免非 Web 后端服务误显示需求开发阶段的静态页面（index.html）预览文案。
func (s *Server) handleHostedAppNotReady(w http.ResponseWriter, proj *domain.Project, slug string) {
	setHTMLSecurityHeaders(w)
	w.WriteHeader(http.StatusServiceUnavailable)
	title := "服务暂不可用"
	body := fmt.Sprintf("托管应用 <code>%s</code> 当前无运行中的服务实例，请确认部署状态后重试。", html.EscapeString(slug))
	if proj != nil {
		name := html.EscapeString(proj.Name)
		switch domain.NormalizeProjectType(proj.ProjectType) {
		case "backend":
			title = "后端服务暂不可用"
			body = fmt.Sprintf("后端服务 <strong>%s</strong>（<code>%s</code>）当前未运行或暂不可达，服务基地址为 <code>/apps/%s/</code>。请在上线发布页面确认服务容器处于运行状态后重试。", name, html.EscapeString(slug), html.EscapeString(slug))
		case "web":
			title = "应用尚未就绪"
			body = fmt.Sprintf("Web 应用 <strong>%s</strong>（<code>%s</code>）当前无运行中的服务实例或已发布的静态页面，请在上线发布页面触发部署后刷新。", name, html.EscapeString(slug))
		default:
			title = "该项目不提供在线访问入口"
			body = fmt.Sprintf("项目 <strong>%s</strong>（<code>%s</code>）为非服务器托管形态，请在需求验收台下载构建产物。", name, html.EscapeString(slug))
		}
	}
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#0d2237"><title>%s</title>
<link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
<style>body{font-family:Inter,system-ui,sans-serif;margin:0;background:#f7f7fa;color:#18181b;display:grid;place-items:center;min-height:100vh}
.card{background:#fff;border:1px solid #ececf0;border-radius:14px;padding:28px 32px;max-width:460px;text-align:center;box-shadow:0 4px 16px rgba(16,24,40,.06)}
.brand{width:44px;height:44px;border-radius:12px;display:block;margin:0 auto 14px}
h1{font-size:16px;margin:0 0 8px}p{font-size:13px;color:#71717a;margin:0;line-height:1.6}code{font-family:monospace;font-size:11px;color:#4f46e5}</style></head>
<body><div class="card"><img class="brand" src="/pine-icon.png" alt=""><h1>%s</h1><p>%s</p></div></body></html>`, title, title, body)
}

// setHTMLSecurityHeaders 为平台自渲染的 HTML 页面附加基础安全响应头（CSP 禁止外部脚本与内嵌对象）。
func setHTMLSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'self'")
}

func (s *Server) handlePreviewNotReady(w http.ResponseWriter, reqID string) {
	setHTMLSecurityHeaders(w)
	w.WriteHeader(http.StatusNotFound)
	// reqID 来自 URL 路径参数，必须转义后再写入 HTML，避免反射型 XSS。
	_, _ = fmt.Fprintf(w, `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="theme-color" content="#0d2237"><title>预览未就绪</title>
<link rel="icon" href="/favicon.ico"><link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
<style>body{font-family:Inter,system-ui,sans-serif;margin:0;background:#f7f7fa;color:#18181b;display:grid;place-items:center;min-height:100vh}
.card{background:#fff;border:1px solid #ececf0;border-radius:14px;padding:28px 32px;max-width:440px;text-align:center;box-shadow:0 4px 16px rgba(16,24,40,.06)}
.brand{width:44px;height:44px;border-radius:12px;display:block;margin:0 auto 14px}
h1{font-size:16px;margin:0 0 8px}p{font-size:13px;color:#71717a;margin:0;line-height:1.6}code{font-family:monospace;font-size:11px;color:#4f46e5}</style></head>
<body><div class="card"><img class="brand" src="/pine-icon.png" alt=""><h1>实时预览尚未就绪</h1><p>当前需求 <code>%s</code> 暂无运行中的预览服务或已推送的静态页面（<code>index.html</code>），请等待 AI 编码完成并推送分支后刷新。</p></div></body></html>`, html.EscapeString(reqID))
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if s.spaFS == nil {
		http.NotFound(w, r)
		return
	}
	sub, err := fs.Sub(s.spaFS, "dist")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path == "" {
		path = "index.html"
	}
	if _, err := fs.Stat(sub, path); err != nil {
		path = "index.html"
	}
	// Go 标准库未内置 .webmanifest 的 MIME 类型，显式声明以便浏览器正确识别 PWA 清单。
	if strings.HasSuffix(path, ".webmanifest") {
		w.Header().Set("Content-Type", "application/manifest+json")
	}
	// SPA 入口 HTML 禁止强缓存并注入控制面 CSP，确保发版更新立即生效且防 XSS/点击劫持；带内容哈希的静态资产允许长期缓存。
	if path == "index.html" {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; frame-src 'self' http: https:; frame-ancestors 'self'; object-src 'none'; base-uri 'self'")
	} else if strings.HasPrefix(path, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, sub, path)
}
