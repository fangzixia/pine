package preview_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"matrix/internal/crypto"
	"matrix/internal/preview"
)

func TestWildcardPreviewProxyAuth(t *testing.T) {
	cipher, err := crypto.NewCipher("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("hello-from-sandbox"))
	}))
	defer upstream.Close()

	px := preview.NewProxy(cipher, "preview.matrix.local")
	if err := px.Register("sbx-24", upstream.URL); err != nil {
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
