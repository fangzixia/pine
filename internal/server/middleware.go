package server

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/db"
)

const ctxReqIDKey = "pine.reqID"

var (
	ginWildcardRe = regexp.MustCompile(`\{([A-Za-z0-9_]+)\.\.\.\}`)
	ginParamRe    = regexp.MustCompile(`\{([A-Za-z0-9_]+)\}`)
)

func newGinEngine(s *Server) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	e := gin.New()
	e.RedirectTrailingSlash = false
	e.HandleMethodNotAllowed = true
	// 默认不信任任何代理转发头；部署在反向代理后时应显式配置受信代理地址。
	_ = e.SetTrustedProxies(nil)
	e.Use(s.ginRequestID(), s.ginSecurityHeaders(), s.ginRecovery())
	e.NoRoute(s.handleNoRoute)
	return e
}

// ginSecurityHeaders 为控制面接口与 SPA 统一注入基础安全响应头；
// 对 /preview/、/share/、/apps/ 这类代理用户应用路径仅附加 nosniff，避免误伤被预览应用自身的脚本与嵌入行为。
func (s *Server) ginSecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		isUserAppPath := p == "/preview" || strings.HasPrefix(p, "/preview/") ||
			p == "/share" || strings.HasPrefix(p, "/share/") ||
			p == "/apps" || strings.HasPrefix(p, "/apps/")
		if !isUserAppPath {
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("X-Frame-Options", "SAMEORIGIN")
			// 保留 camera/microphone 为浏览器默认 'self'，使控制台内嵌的跨源应用预览 iframe
			// 可以通过 allow="microphone; camera" 显式申请麦克风与摄像头权限。
			h.Set("Permissions-Policy", "geolocation=()")
		}
		c.Next()
	}
}

func (s *Server) ginRequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := db.NewUUIDv7()
		c.Header("X-Request-ID", reqID)
		c.Set(ctxReqIDKey, reqID)
		c.Next()
	}
}

func (s *Server) ginRecovery() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if rec := recover(); rec != nil {
				reqID := c.GetString(ctxReqIDKey)
				s.logger.ErrorContext(c.Request.Context(), "HTTP 处理器发生 panic", "request_id", reqID, "panic", rec)
				if !c.Writer.Written() {
					s.writeError(c.Writer, c.Request, apperr.New(http.StatusInternalServerError, "INTERNAL_ERROR", "系统繁忙，请稍后重试"), reqID)
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

// checkCSRF 校验 Cookie 会话写请求的 CSRF 令牌，并在读请求时补齐双提交 Cookie。
// 纯 Bearer 调用不依赖浏览器自动携带凭据，不做 CSRF 校验。
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) error {
	sessionCookie, cerr := r.Cookie(auth.SessionCookieName)
	if cerr != nil || sessionCookie.Value == "" {
		return nil
	}
	if isMutatingMethod(r.Method) {
		expected := auth.CSRFForSession(sessionCookie.Value)
		provided := strings.TrimSpace(r.Header.Get(auth.CSRFHeaderName))
		if provided == "" || subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			return apperr.New(http.StatusForbidden, "CSRF_TOKEN_INVALID", "请求缺少或携带了无效的 CSRF 校验令牌，请刷新页面后重试")
		}
		return nil
	}
	if c, err := r.Cookie(auth.CSRFCookieName); err != nil || c.Value != auth.CSRFForSession(sessionCookie.Value) {
		setCSRFCookie(w, r, sessionCookie.Value)
	}
	return nil
}

// isSuspendedOrgAllowedPath 判断组织被停用时仍应放行的个人账号、组织切换与待接受邀请自服务接口路径。
func isSuspendedOrgAllowedPath(fullPath string) bool {
	switch fullPath {
	case "/api/v1/auth/me",
		"/api/v1/auth/orgs",
		"/api/v1/auth/switch-org",
		"/api/v1/auth/invitations",
		"/api/v1/auth/invitations/:code/accept",
		"/api/v1/auth/invitations/:code/decline",
		"/api/v1/auth/logout",
		"/api/v1/auth/profile",
		"/api/v1/auth/password/change":
		return true
	default:
		return false
	}
}

func (s *Server) ginRequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := c.GetString(ctxReqIDKey)
		org, err := s.authSvc.ResolveRequest(c.Request.Context(), c.Request)
		if err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
			c.Abort()
			return
		}
		// 组织被停用后拒绝所有租户业务接口，但放行个人账号与组织切换等自服务接口，
		// 避免多组织成员被锁死在停用组织内无法切换到其他正常组织或修改个人密码。
		if org.OrgStatus != "" && org.OrgStatus != "active" && !isSuspendedOrgAllowedPath(c.FullPath()) {
			s.writeError(c.Writer, c.Request, apperr.New(http.StatusForbidden, "ORG_SUSPENDED", "当前组织已被平台管理员停用，请联系平台管理员恢复"), reqID)
			c.Abort()
			return
		}
		if err := s.checkCSRF(c.Writer, c.Request); err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
			c.Abort()
			return
		}
		// 按组织维度实施令牌桶限流（写请求权重 2、读请求权重 1），防止单一租户刷爆控制面。
		if s.orgLimiter != nil && !isSuspendedOrgAllowedPath(c.FullPath()) {
			cost := 1.0
			if isMutatingMethod(c.Request.Method) {
				cost = 2.0
			}
			if ok, retrySec := s.orgLimiter.Allow(org.OrganizationID, cost); !ok {
				c.Header("Retry-After", strconv.Itoa(retrySec))
				s.writeError(c.Writer, c.Request, apperr.New(http.StatusTooManyRequests, "ORG_RATE_LIMITED", "当前组织请求过于频繁，请稍后重试"), reqID)
				c.Abort()
				return
			}
		}
		ctx := auth.WithOrgContext(c.Request.Context(), org)
		c.Request = c.Request.WithContext(ctx)
		c.Set("org", org)
		c.Next()
	}
}

func (s *Server) ginRequirePlatformAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := c.GetString(ctxReqIDKey)
		org, err := s.authSvc.ResolvePlatformRequest(c.Request.Context(), c.Request)
		if err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
			c.Abort()
			return
		}
		if err := s.checkCSRF(c.Writer, c.Request); err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
			c.Abort()
			return
		}
		if !org.IsSystemAdmin() {
			s.writeError(c.Writer, c.Request, apperr.Forbidden("需要系统管理员权限"), reqID)
			c.Abort()
			return
		}
		ctx := auth.WithOrgContext(c.Request.Context(), org)
		c.Request = c.Request.WithContext(ctx)
		c.Set("org", org)
		c.Next()
	}
}

func (s *Server) ginRequirePermission(perm authz.Permission) gin.HandlerFunc {
	return func(c *gin.Context) {
		reqID := c.GetString(ctxReqIDKey)
		org := auth.OrgContextFrom(c.Request.Context())
		if org == nil {
			s.writeError(c.Writer, c.Request, apperr.Unauthorized("请先登录"), reqID)
			c.Abort()
			return
		}
		if !s.authz.Can(org.Role, org.OrganizationID, perm) {
			s.writeError(c.Writer, c.Request, apperr.Forbidden(fmt.Sprintf("当前角色（%s）缺少权限：%s", org.Role, perm)), reqID)
			c.Abort()
			return
		}
		c.Next()
	}
}

func splitRoutePattern(pattern string) (method, path string) {
	method, path, _ = strings.Cut(strings.TrimSpace(pattern), " ")
	return strings.ToUpper(strings.TrimSpace(method)), strings.TrimSpace(path)
}

func toGinPath(path string) string {
	path = ginWildcardRe.ReplaceAllString(path, "*$1")
	return ginParamRe.ReplaceAllString(path, ":$1")
}

func setPathValues(c *gin.Context) {
	for _, p := range c.Params {
		// Gin 通配参数含前导斜杠，而旧 ServeMux 的 {rest...} 不含；统一去掉前导斜杠以保持处理器兼容。
		c.Request.SetPathValue(p.Key, strings.TrimPrefix(p.Value, "/"))
	}
}

// api 注册受保护租户路由：RequireAuth -> CSRF -> RequirePermission -> 处理器适配器。
func (s *Server) api(pattern string, perm authz.Permission, h authedHandler) {
	method, path := splitRoutePattern(pattern)
	gp := toGinPath(path)
	s.engine.Handle(method, gp, s.ginRequireAuth(), s.ginRequirePermission(perm), s.adaptAuthed(h))
}

// authOnly 注册仅要求登录的租户路由（如 /auth/me、通知已读、接受邀请）。
func (s *Server) authOnly(pattern string, h authedHandler) {
	method, path := splitRoutePattern(pattern)
	gp := toGinPath(path)
	s.engine.Handle(method, gp, s.ginRequireAuth(), s.adaptAuthed(h))
}

// adminAPI 注册系统管理员路由：RequirePlatformAuth（不要求组织成员关系）-> 处理器适配器。
func (s *Server) adminAPI(pattern string, h authedHandler) {
	method, path := splitRoutePattern(pattern)
	gp := toGinPath(path)
	s.engine.Handle(method, gp, s.ginRequirePlatformAuth(), s.adaptAuthed(h))
}

// public 注册无需登录的应用处理器（登录/注册/登出等）。
func (s *Server) public(pattern string, h appHandler) {
	method, path := splitRoutePattern(pattern)
	s.engine.Handle(method, toGinPath(path), s.adaptApp(h))
}

// raw 注册无需登录或自行处理鉴权的标准 HTTP 处理器（健康检查、分享页、托管应用）。
func (s *Server) raw(pattern string, h http.HandlerFunc) {
	method, path := splitRoutePattern(pattern)
	s.engine.Handle(method, toGinPath(path), s.adaptRaw(h))
}

// rawAny 注册接受任意 HTTP 方法的标准处理器，供平台托管反代路由转发 REST API 请求。
func (s *Server) rawAny(path string, h http.HandlerFunc) {
	s.engine.Any(toGinPath(path), s.adaptRaw(h))
}

func (s *Server) adaptAuthed(h authedHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		setPathValues(c)
		reqID := c.GetString(ctxReqIDKey)
		org := auth.OrgContextFrom(c.Request.Context())
		if err := h(c.Writer, c.Request, org, reqID); err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
		}
	}
}

func (s *Server) adaptApp(h appHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		setPathValues(c)
		reqID := c.GetString(ctxReqIDKey)
		if err := h(c.Writer, c.Request, reqID); err != nil {
			s.writeError(c.Writer, c.Request, err, reqID)
		}
	}
}

func (s *Server) adaptRaw(h http.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		setPathValues(c)
		h(c.Writer, c.Request)
	}
}

func (s *Server) handleNoRoute(c *gin.Context) {
	reqID := c.GetString(ctxReqIDKey)
	path := c.Request.URL.Path
	if strings.HasPrefix(path, "/api/") || path == "/api" {
		setPathValues(c)
		s.writeError(c.Writer, c.Request, apperr.NotFound("接口不存在"), reqID)
		return
	}
	if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
		setPathValues(c)
		s.handleSPA(c.Writer, c.Request)
		return
	}
	s.writeError(c.Writer, c.Request, apperr.NotFound("资源不存在"), reqID)
}
