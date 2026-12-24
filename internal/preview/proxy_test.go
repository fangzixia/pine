package preview_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"matrix/internal/crypto"
	"matrix/internal/domain"
	"matrix/internal/preview"
	"matrix/internal/store"
)

const (
	testOrgID  = "01940000-0000-7000-8000-000000000010"
	testOrgID2 = "01940000-0000-7000-8000-000000000011"
)

func newTestCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	return cipher
}

func TestWildcardPreviewProxyAuth(t *testing.T) {
	cipher := newTestCipher(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-from-sandbox"))
	}))
	defer upstream.Close()

	px := preview.NewProxy(cipher, "preview.matrix.local")
	if err := px.Register(t.Context(), testOrgID, "sbx-24", upstream.URL); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	// 未携带令牌访问应被拒绝。
	reqUnauth := httptest.NewRequest(http.MethodGet, "http://sbx-24.preview.matrix.local/", nil)
	recUnauth := httptest.NewRecorder()
	px.ServeHTTP(recUnauth, reqUnauth)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", recUnauth.Code)
	}

	// 携带合法 _matrix_pt 令牌应种下子域 Cookie 并重定向。
	tok, _ := cipher.SignPreviewToken("org-1", "sbx-24", 10*time.Minute)
	reqToken := httptest.NewRequest(http.MethodGet, "http://sbx-24.preview.matrix.local/?_matrix_pt="+tok, nil)
	recToken := httptest.NewRecorder()
	px.ServeHTTP(recToken, reqToken)
	if recToken.Code != http.StatusFound {
		t.Fatalf("token redirect status = %d, want 302", recToken.Code)
	}
	cookies := recToken.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected preview session cookie")
	}

	// 携带子域 Cookie 访问应成功反代到沙箱。
	reqProxy := httptest.NewRequest(http.MethodGet, "http://sbx-24.preview.matrix.local/", nil)
	reqProxy.AddCookie(cookies[0])
	recProxy := httptest.NewRecorder()
	px.ServeHTTP(recProxy, reqProxy)
	if recProxy.Code != http.StatusOK || recProxy.Body.String() != "hello-from-sandbox" {
		t.Fatalf("proxied response = (%d, %q)", recProxy.Code, recProxy.Body.String())
	}
}

// TestPreviewRoutesSurviveRestart 验证进程重启（新建 Proxy 仅注入同一持久化仓储、内存缓存为空）后，
// 实时端点路由与静态目录路由仍可从数据库恢复并正常提供访问。
func TestPreviewRoutesSurviveRestart(t *testing.T) {
	cipher := newTestCipher(t)
	mem := store.NewMemStore(nil)
	ctx := t.Context()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-after-restart"))
	}))
	defer upstream.Close()

	const targetKey = "sbx-persist-1"
	proxy1 := preview.NewProxy(cipher, "preview.matrix.local")
	proxy1.SetRouteStore(mem)
	if err := proxy1.Register(ctx, testOrgID, targetKey, upstream.URL); err != nil {
		t.Fatalf("Register() error = %v", err)
	}
	route, err := mem.GetPreviewRoute(ctx, targetKey)
	if err != nil {
		t.Fatalf("GetPreviewRoute() error = %v", err)
	}
	if route.Kind != "target" || route.OrganizationID != testOrgID || route.Target != upstream.URL {
		t.Fatalf("persisted route = %+v", route)
	}

	// 丢弃 proxy1 的内存缓存，模拟重启后新建实例。
	proxy2 := preview.NewProxy(cipher, "preview.matrix.local")
	proxy2.SetRouteStore(mem)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://sbx-persist-1.preview.matrix.local/", nil)
	if !proxy2.ServeByKey(rec, req, targetKey, "/") {
		t.Fatal("ServeByKey() should recover persisted target route")
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "hello-after-restart" {
		t.Fatalf("restored proxy response = (%d, %q)", rec.Code, rec.Body.String())
	}
	if target, ok := proxy2.ResolveTarget(ctx, targetKey); !ok || target != upstream.URL {
		t.Fatalf("ResolveTarget() = (%q, %v), want (%q, true)", target, ok, upstream.URL)
	}

	// 静态预览目录路由同样在重启后从数据库恢复。
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<html><body>restored-static-page</body></html>"), 0o644); err != nil {
		t.Fatalf("write static index.html: %v", err)
	}
	const staticKey = "req-persist-static-1"
	staticProxy := preview.NewProxy(cipher, "preview.matrix.local")
	staticProxy.SetRouteStore(mem)
	if err := staticProxy.RegisterStaticDir(ctx, testOrgID, staticKey, staticDir); err != nil {
		t.Fatalf("RegisterStaticDir() error = %v", err)
	}
	restarted := preview.NewProxy(cipher, "preview.matrix.local")
	restarted.SetRouteStore(mem)
	recStatic := httptest.NewRecorder()
	reqStatic := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	if !restarted.ServeByKey(recStatic, reqStatic, staticKey, "/") {
		t.Fatal("ServeByKey() should recover persisted static route")
	}
	if recStatic.Code != http.StatusOK || !strings.Contains(recStatic.Body.String(), "restored-static-page") {
		t.Fatalf("restored static response = (%d, %q)", recStatic.Code, recStatic.Body.String())
	}

	// 平台已发布托管应用以 live 类型持久化，供重启后按 /apps 由库恢复。
	liveKey := preview.HostedAppKey(testOrgID, "demo-app")
	if err := staticProxy.RegisterLiveDir(ctx, testOrgID, liveKey, staticDir); err != nil {
		t.Fatalf("RegisterLiveDir() error = %v", err)
	}
	liveRoute, err := mem.GetPreviewRoute(ctx, liveKey)
	if err != nil || liveRoute.Kind != "live" {
		t.Fatalf("persisted live route = (%+v, %v)", liveRoute, err)
	}

	// 清理路由后内存与数据库均不再命中。
	if err := restarted.Unregister(ctx, testOrgID, targetKey); err != nil {
		t.Fatalf("Unregister() error = %v", err)
	}
	if _, ok := restarted.ResolveTarget(ctx, targetKey); ok {
		t.Fatal("ResolveTarget() should miss after Unregister")
	}
	if _, err := mem.GetPreviewRoute(ctx, targetKey); err == nil {
		t.Fatal("persisted route should be deleted after Unregister")
	}
}

// TestPreviewRouteTenantIsolation 验证预览路由按组织隔离：跨租户覆盖、删除均被拒绝且列表互不可见。
func TestPreviewRouteTenantIsolation(t *testing.T) {
	cipher := newTestCipher(t)
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	const key = "route-tenant-shared-key"
	if err := mem.UpsertPreviewRoute(ctx, testOrgID, key, "target", "http://127.0.0.1:9001"); err != nil {
		t.Fatalf("UpsertPreviewRoute(orgA) error = %v", err)
	}
	if err := mem.UpsertPreviewRoute(ctx, testOrgID2, key, "target", "http://127.0.0.1:9002"); err == nil {
		t.Fatal("cross-tenant overwrite should be rejected")
	}
	if err := mem.DeletePreviewRoute(ctx, testOrgID2, key); err == nil {
		t.Fatal("cross-tenant delete should be rejected")
	}
	route, err := mem.GetPreviewRoute(ctx, key)
	if err != nil || route.OrganizationID != testOrgID || route.Target != "http://127.0.0.1:9001" {
		t.Fatalf("route after cross-tenant attempts = (%+v, %v)", route, err)
	}
	own, err := mem.ListPreviewRoutes(ctx, testOrgID)
	if err != nil || len(own) != 1 {
		t.Fatalf("ListPreviewRoutes(orgA) = (%d, %v), want 1", len(own), err)
	}
	other, err := mem.ListPreviewRoutes(ctx, testOrgID2)
	if err != nil || len(other) != 0 {
		t.Fatalf("ListPreviewRoutes(orgB) = (%d, %v), want 0", len(other), err)
	}

	// Proxy 以组织身份注入同一存储时，其他组织的路由不会被其删除。
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Unregister(ctx, testOrgID2, key); err != nil {
		t.Fatalf("Unregister(other org) should be idempotent, got %v", err)
	}
	if _, err := mem.GetPreviewRoute(ctx, key); err != nil {
		t.Fatalf("orgA route should remain after orgB Unregister: %v", err)
	}
}

// failingDeleteRouteStore 为删除预览路由注入持久化失败，用于验证 Unregister 的缓存保留语义。
type failingDeleteRouteStore struct {
	*store.MemStore
	deleteErr error
}

func (s *failingDeleteRouteStore) DeletePreviewRoute(ctx context.Context, orgID, key string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.MemStore.DeletePreviewRoute(ctx, orgID, key)
}

// fixedRouteStore 始终返回预置路由，用于模拟库中历史/异常路由记录。
type fixedRouteStore struct {
	route domain.PreviewRoute
}

func (s fixedRouteStore) UpsertPreviewRoute(context.Context, string, string, string, string) error {
	return nil
}

func (s fixedRouteStore) GetPreviewRoute(context.Context, string) (domain.PreviewRoute, error) {
	return s.route, nil
}

func (s fixedRouteStore) DeletePreviewRoute(context.Context, string, string) error {
	return nil
}

// TestUnregisterPreservesCacheOnStoreFailure 验证删除持久化路由失败（非 NOT_FOUND）时保留内存缓存并返回错误。
func TestUnregisterPreservesCacheOnStoreFailure(t *testing.T) {
	cipher := newTestCipher(t)
	mem := store.NewMemStore(nil)
	ctx := t.Context()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("cached-route"))
	}))
	defer upstream.Close()

	const key = "sbx-unregister-fail"
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Register(ctx, testOrgID, key, upstream.URL); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	dbDown := &failingDeleteRouteStore{MemStore: mem, deleteErr: errors.New("database unavailable")}
	px.SetRouteStore(dbDown)
	if err := px.Unregister(ctx, testOrgID, key); err == nil {
		t.Fatal("Unregister() error = nil, want 持久化删除失败错误")
	}
	// 持久化删除失败时不得清内存缓存，路由仍应可解析与访问。
	if target, ok := px.ResolveTarget(ctx, key); !ok || target != upstream.URL {
		t.Fatalf("ResolveTarget() after failed Unregister = (%q, %v), want (%q, true)", target, ok, upstream.URL)
	}
	if _, err := mem.GetPreviewRoute(ctx, key); err != nil {
		t.Fatalf("persisted route should remain after failed Unregister: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	if !px.ServeByKey(rec, req, key, "/") {
		t.Fatal("ServeByKey() should still serve cached target after failed Unregister")
	}

	// 存储恢复后 Unregister 成功才清理内存与数据库。
	px.SetRouteStore(mem)
	if err := px.Unregister(ctx, testOrgID, key); err != nil {
		t.Fatalf("Unregister() after recovery error = %v", err)
	}
	if _, ok := px.ResolveTarget(ctx, key); ok {
		t.Fatal("ResolveTarget() should miss after successful Unregister")
	}
	if _, err := mem.GetPreviewRoute(ctx, key); err == nil {
		t.Fatal("persisted route should be deleted after successful Unregister")
	}
}

// TestResolveRouteRejectsNonHTTPSchemeFromStore 验证从持久化回源时只接受 http/https 且 Host 非空的目标地址。
func TestResolveRouteRejectsNonHTTPSchemeFromStore(t *testing.T) {
	cipher := newTestCipher(t)
	ctx := t.Context()
	cases := []struct {
		name   string
		target string
	}{
		{name: "javascript scheme", target: "javascript:alert(1)"},
		{name: "ftp scheme", target: "ftp://127.0.0.1:21"},
		{name: "file scheme", target: "file:///etc/passwd"},
		{name: "missing scheme", target: "//127.0.0.1:8080"},
		{name: "missing host", target: "http://"},
	}
	for _, tc := range cases {
		px := preview.NewProxy(cipher, "preview.matrix.local")
		px.SetRouteStore(fixedRouteStore{route: domain.PreviewRoute{
			RouteKey:       "route-bad-scheme",
			OrganizationID: testOrgID,
			Kind:           "target",
			Target:         tc.target,
		}})
		if target, ok := px.ResolveTarget(ctx, "route-bad-scheme"); ok {
			t.Fatalf("%s: ResolveTarget() = (%q, true), want miss", tc.name, target)
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
		if px.ServeByKey(rec, req, "route-bad-scheme", "/") {
			t.Fatalf("%s: ServeByKey() = true, want false", tc.name)
		}
	}
}

// TestServeByKeyFallsBackWhenTargetUnreachable 验证实时目标 TCP 探测不可达时 ServeByKey 返回 false 且保留路由。
func TestServeByKeyFallsBackWhenTargetUnreachable(t *testing.T) {
	cipher := newTestCipher(t)
	mem := store.NewMemStore(nil)
	ctx := t.Context()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen() error = %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	const key = "sbx-unreachable"
	unreachableURL := "http://" + closedAddr
	px := preview.NewProxy(cipher, "preview.matrix.local")
	px.SetRouteStore(mem)
	if err := px.Register(ctx, testOrgID, key, unreachableURL); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	start := time.Now()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	if px.ServeByKey(rec, req, key, "/") {
		t.Fatal("ServeByKey() = true, want false when target unreachable")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("ServeByKey() 探测耗时过长: %v", elapsed)
	}
	// 不可达不应删除路由：内存解析与持久化记录都保留，便于瞬时故障恢复后继续代理。
	if target, ok := px.ResolveTarget(ctx, key); !ok || target != unreachableURL {
		t.Fatalf("ResolveTarget() after unreachable = (%q, %v), want (%q, true)", target, ok, unreachableURL)
	}
	if route, err := mem.GetPreviewRoute(ctx, key); err != nil || route.Target != unreachableURL {
		t.Fatalf("persisted route after unreachable = (%+v, %v)", route, err)
	}
}

// TestRegisterLiveDirUntilExpires 验证带过期时间的临时路由（外部分享链接）到期后自动失效并清理。
func TestRegisterLiveDirUntilExpires(t *testing.T) {
	cipher := newTestCipher(t)
	ctx := t.Context()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html><body>share-live</body></html>"), 0o644); err != nil {
		t.Fatalf("write index.html: %v", err)
	}
	px := preview.NewProxy(cipher, "preview.matrix.local")
	const key = "share:token-1"
	if err := px.RegisterLiveDirUntil(ctx, testOrgID, key, dir, time.Now().Add(120*time.Millisecond)); err != nil {
		t.Fatalf("RegisterLiveDirUntil() error = %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	if !px.ServeByKey(rec, req, key, "/") || rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "share-live") {
		t.Fatalf("ServeByKey() before expiry = (%v, %d, %q)", true, rec.Code, rec.Body.String())
	}
	if _, ok := px.ResolveTarget(ctx, key); !ok {
		t.Fatal("ResolveTarget() should hit before expiry")
	}

	time.Sleep(200 * time.Millisecond)
	if target, ok := px.ResolveTarget(ctx, key); ok {
		t.Fatalf("ResolveTarget() after expiry = (%q, true), want miss", target)
	}
	recLate := httptest.NewRecorder()
	reqLate := httptest.NewRequest(http.MethodGet, "http://app.local/", nil)
	if px.ServeByKey(recLate, reqLate, key, "/") {
		t.Fatal("ServeByKey() after expiry = true, want false")
	}

	// 已过期的绝对时间不得登记成功。
	if err := px.RegisterLiveDirUntil(ctx, testOrgID, "share:token-expired", dir, time.Now().Add(-time.Second)); err == nil {
		t.Fatal("RegisterLiveDirUntil(expired) error = nil, want 过期错误")
	}
}
