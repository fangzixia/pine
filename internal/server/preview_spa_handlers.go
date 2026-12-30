// 实时预览路由、静态回填、托管应用与嵌入式 SPA 静态资源处理器。
package server

import (
	"context"
	"fmt"
	"html"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/auth"
	"pine/internal/gitops"
	"pine/internal/preview"
	"pine/internal/storage"
)

// handlePreviewRouteAuth 校验登录态与需求组织归属后提供实时预览，防止拿到需求 UUID 即可免登录访问租户验收环境。
func (s *Server) handlePreviewRouteAuth(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	id := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, id); err != nil {
		// 不属于当前组织的需求统一返回“预览未就绪”占位页，不泄露资源是否存在。
		s.handlePreviewNotReady(w, id)
		return nil
	}
	s.servePreviewRoute(w, r, id, r.PathValue("rest"))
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
	primaryRepo, hasRepo := projDet.Project.PrimaryRepository()
	if !hasRepo || primaryRepo.RepoURL == "" {
		return false
	}
	if err := gitClient.Clone(cloneCtx, primaryRepo.RepoURL, branch, previewDir, token); err != nil {
		if err2 := gitClient.Clone(cloneCtx, primaryRepo.RepoURL, projDet.Project.DefaultBranch, previewDir, token); err2 != nil {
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

func (s *Server) handleHostedAppRoute(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	rest := r.PathValue("rest")
	if rest == "" && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, r.URL.Path+"/", http.StatusFound)
		return
	}
	// 防止通过 ../ 等构造访问托管目录之外的任意文件。
	if !isValidProjectSlug(slug) {
		http.NotFound(w, r)
		return
	}
	// 公开托管入口按全平台唯一 slug 反查项目所属租户，再按 live/<orgID>/<slug> 提供文件，杜绝跨租户串站。
	proj, perr := s.repo.GetProjectBySlug(r.Context(), slug)
	if perr != nil {
		s.handlePreviewNotReady(w, "app/"+slug)
		return
	}
	liveDir, ok := preview.HostedLiveDir(proj.OrganizationID, slug)
	if !ok {
		s.handlePreviewNotReady(w, "app/"+slug)
		return
	}
	key := preview.HostedAppKey(proj.OrganizationID, slug)
	if s.preview != nil && s.preview.ServeByKey(w, r, key, "/"+rest) {
		return
	}
	// 容器重启或路由表缓存缺失时，自动从持久化托管目录恢复已发布的静态应用。
	if info, err := os.Stat(filepath.Join(liveDir, "index.html")); err == nil && !info.IsDir() {
		if s.preview != nil {
			if rerr := s.preview.RegisterLiveDir(r.Context(), proj.OrganizationID, key, liveDir); rerr != nil {
				if s.logger != nil {
					s.logger.WarnContext(r.Context(), "恢复托管应用预览路由失败", "slug", slug, "error", rerr)
				}
				s.handlePreviewNotReady(w, "app/"+slug)
				return
			}
			if s.preview.ServeByKey(w, r, key, "/"+rest) {
				return
			}
		}
	}
	s.handlePreviewNotReady(w, "app/"+slug)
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
