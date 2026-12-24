package testgate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func hasEndpoint(endpoints []APIEndpointSample, method, path string) bool {
	for _, ep := range endpoints {
		if ep.Method == method && ep.Path == path {
			return true
		}
	}
	return false
}

func findEndpoint(t *testing.T, endpoints []APIEndpointSample, method, path string) APIEndpointSample {
	t.Helper()
	for _, ep := range endpoints {
		if ep.Method == method && ep.Path == path {
			return ep
		}
	}
	t.Fatalf("endpoint %s %s not found in %+v", method, path, endpoints)
	return APIEndpointSample{}
}

func TestDiscoverBackendEndpointsFrameworks(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "internal/api/routes.go", `package api

func register(r *gin.Engine, mux *http.ServeMux) {
	// r.GET("/commented/gin", h)
	/* api.GET("/commented/block", h) */
	doc := "r.GET(\"/string/example\", h)"
	_ = doc
	api := r.Group("/api")
	v1 := api.Group("/v1")
	api.GET("/orders", listOrders)
	v1.GET("/users/:id", getUser)
	r.POST("/api/items", createItem)
	r.GET("/assets/app.js", staticFiles)
	mux.HandleFunc("/healthz", health)
	mux.Handle("/static/logo.png", files)
	r.Handle("GET /api/v1/orders", listOrders)
}
`)
	writeTestFile(t, dir, "web/routes.ts", `// app.get('/commented/express', handler)
const sample = "app.get('/string/express', handler)";
app.get('/express/orders', listOrders);
app.post('/express/orders', createOrder);
`)
	writeTestFile(t, dir, "app/main.py", `# @app.get("/commented/py")
doc = """
@app.get("/docstring/py")
"""
@app.get("/py/items/{item_id}")
def get_item():
    pass

@app.route("/flask/orders", methods=["GET", "POST"])
def orders():
    pass

@app.route("/flask/health")
def health():
    pass

router = APIRouter(prefix="/v2")

@router.get("/widgets")
def widgets():
    pass
`)
	writeTestFile(t, dir, "internal/api/routes_test.go", "package api\nfunc t(r *gin.Engine) { r.GET(\"/from/test/file\", h) }\n")

	endpoints := discoverBackendEndpoints(dir)
	expected := [][2]string{
		{"GET", "/api/orders"},
		{"GET", "/api/v1/users/:id"},
		{"POST", "/api/items"},
		{"GET", "/healthz"},
		{"GET", "/api/v1/orders"},
		{"GET", "/express/orders"},
		{"POST", "/express/orders"},
		{"GET", "/py/items/{item_id}"},
		{"GET", "/flask/orders"},
		{"POST", "/flask/orders"},
		{"GET", "/flask/health"},
		{"GET", "/v2/widgets"},
	}
	// 最多 12 条，允许因文件遍历顺序或上限截断，但前 12 条内必须覆盖核心框架模式。
	for _, want := range expected {
		if !hasEndpoint(endpoints, want[0], want[1]) {
			t.Errorf("missing expected endpoint %s %s in %+v", want[0], want[1], endpoints)
		}
	}
	mustNotHave := [][2]string{
		{"GET", "/commented/gin"},
		{"GET", "/commented/block"},
		{"GET", "/string/example"},
		{"GET", "/commented/express"},
		{"GET", "/string/express"},
		{"GET", "/commented/py"},
		{"GET", "/docstring/py"},
		{"GET", "/assets/app.js"},
		{"GET", "/static/logo.png"},
		{"GET", "/from/test/file"},
		{"GET", "/widgets"},
	}
	for _, bad := range mustNotHave {
		if hasEndpoint(endpoints, bad[0], bad[1]) {
			t.Errorf("unexpected endpoint %s %s discovered in %+v", bad[0], bad[1], endpoints)
		}
	}
	if len(endpoints) > 12 {
		t.Fatalf("endpoint count must be capped at 12, got %d", len(endpoints))
	}
	if !hasEndpoint(endpoints, "GET", "/api/v1/users/:id") {
		t.Fatalf("gin nested group prefix not resolved: %+v", endpoints)
	}
	if !hasEndpoint(endpoints, "GET", "/v2/widgets") || !hasEndpoint(endpoints, "GET", "/flask/orders") || !hasEndpoint(endpoints, "POST", "/flask/orders") {
		t.Fatalf("python framework endpoints missing: %+v", endpoints)
	}
}

func TestDiscoverBackendEndpointsCapAndGroupOnlyFile(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString(`package api
func register(r *gin.Engine, j *gin.Engine) {
	// 注释中的路由不能计入：r.GET("/commented/only", h)
	g := j.Group("/group")
`)
	for i := range 20 {
		b.WriteString("	g.GET(\"/r" + string(rune('a'+i)) + "\", h)\n")
	}
	b.WriteString("}\n")
	writeTestFile(t, dir, "routes.go", b.String())
	endpoints := discoverBackendEndpoints(dir)
	if len(endpoints) != 12 {
		t.Fatalf("expected endpoint cap 12, got %d: %+v", len(endpoints), endpoints)
	}
	if !hasEndpoint(endpoints, "GET", "/group/ra") {
		t.Fatalf("group prefix missing: %+v", endpoints)
	}
	if hasEndpoint(endpoints, "GET", "/commented/only") {
		t.Fatal("comment route must not be discovered")
	}
}

func TestBackendProbeWithoutBaseURLDoesNotFakePass(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "routes.go", `package api
func register(r *gin.Engine) {
	r.GET("/api/orders", listOrders)
	r.POST("/api/orders", createOrder)
}
`)
	res := RunBackendProbeCheck(context.Background(), dir, "", true)
	if res.Check.Status != "skipped" {
		t.Fatalf("missing baseURL must degrade to skipped, got %+v", res.Check)
	}
	if !strings.Contains(res.Check.Summary, "未提供运行中服务地址，未执行真实接口探测") {
		t.Fatalf("summary must state no real probe: %q", res.Check.Summary)
	}
	if !strings.Contains(res.Check.Output, "所有接口均未发送真实请求") {
		t.Fatalf("output must explain no requests were sent: %q", res.Check.Output)
	}
	if len(res.Endpoints) != 2 {
		t.Fatalf("expected 2 endpoints, got %+v", res.Endpoints)
	}
	for _, ep := range res.Endpoints {
		if ep.Passed {
			t.Fatalf("endpoint must not be marked passed without real probe: %+v", ep)
		}
		if ep.StatusCode != 0 {
			t.Fatalf("endpoint must not carry a status code without probe: %+v", ep)
		}
	}
	post := findEndpoint(t, res.Endpoints, "POST", "/api/orders")
	if !strings.Contains(post.Description, "需人工或专项验证") {
		t.Fatalf("non-GET endpoint should be marked for manual verification: %+v", post)
	}
}

func TestBackendProbeHttptestServer(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("/api/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok-body")
	})
	mux.HandleFunc("/api/forbidden", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	mux.HandleFunc("/api/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/api/ok", http.StatusFound)
	})
	mux.HandleFunc("/api/missing", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	mux.HandleFunc("/api/boom", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "panic: boom")
	})
	mux.HandleFunc("/api/users/1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "user-1")
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	t.Run("reachable routes pass and non-GET stays manual", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(r *gin.Engine, mux *http.ServeMux) {
	r.GET("/health", health)
	r.GET("/api/ok", ok)
	r.GET("/api/forbidden", forbidden)
	r.GET("/api/redirect", redirect)
	r.GET("/api/users/:id", user)
	r.POST("/api/create", create)
	mux.HandleFunc("/api/not-registered", missing)
}
`)
		res := RunBackendProbeCheck(context.Background(), dir, srv.URL, true)
		okEp := findEndpoint(t, res.Endpoints, "GET", "/api/ok")
		if !okEp.Passed || okEp.StatusCode != 200 || !strings.Contains(okEp.ResponsePreview, "ok-body") {
			t.Fatalf("expected reachable endpoint pass, got %+v", okEp)
		}
		if okEp.LatencyMS < 0 {
			t.Fatalf("latency should be non-negative: %+v", okEp)
		}
		for _, path := range []string{"/health", "/api/forbidden", "/api/redirect"} {
			ep := findEndpoint(t, res.Endpoints, "GET", path)
			if !ep.Passed {
				t.Fatalf("endpoint %s should be considered reachable: %+v", path, ep)
			}
			if path == "/api/forbidden" && ep.StatusCode != 403 {
				t.Fatalf("403 must be recorded as reachable status: %+v", ep)
			}
			if path == "/api/redirect" && ep.StatusCode != 302 {
				t.Fatalf("redirect must keep original 3xx status instead of following: %+v", ep)
			}
			if path == "/health" && ep.StatusCode != 200 {
				t.Fatalf("health must be 200: %+v", ep)
			}
		}
		userEp := findEndpoint(t, res.Endpoints, "GET", "/api/users/:id")
		if !userEp.Passed || userEp.StatusCode != 200 || !strings.Contains(userEp.ResponsePreview, "user-1") {
			t.Fatalf("path params should be concretized for probing: %+v", userEp)
		}
		postEp := findEndpoint(t, res.Endpoints, "POST", "/api/create")
		if postEp.Passed || postEp.StatusCode != 0 || !strings.Contains(postEp.Description, "需人工或专项验证") {
			t.Fatalf("non-GET endpoint must stay unverified: %+v", postEp)
		}
		// /api/not-registered 在 httptest 中返回 404：记为不可达，但不影响其它可达接口的 passed 结论。
		missingEp := findEndpoint(t, res.Endpoints, "GET", "/api/not-registered")
		if missingEp.Passed || missingEp.StatusCode != 404 {
			t.Fatalf("404 must be recorded as unreachable: %+v", missingEp)
		}
		if res.Check.Status != "passed" {
			t.Fatalf("expected passed when some GET routes reachable and no 5xx, got %+v", res.Check)
		}
		if !strings.Contains(res.Check.Output, "POST /api/create") || !strings.Contains(res.Check.Output, "非 GET") {
			t.Fatalf("output should list non-GET routes: %q", res.Check.Output)
		}
		if !strings.Contains(res.Check.Output, "自动化测试：已通过") {
			t.Fatalf("output should record test status as background: %q", res.Check.Output)
		}
	})

	t.Run("5xx fails the check", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(mux *http.ServeMux) {
	mux.HandleFunc("/api/ok", ok)
	mux.HandleFunc("/api/boom", boom)
}
`)
		res := RunBackendProbeCheck(context.Background(), dir, srv.URL, true)
		boom := findEndpoint(t, res.Endpoints, "GET", "/api/boom")
		if boom.Passed || boom.StatusCode != 500 {
			t.Fatalf("5xx must fail endpoint: %+v", boom)
		}
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "5xx") {
			t.Fatalf("check with 5xx must fail even if other routes pass: %+v", res.Check)
		}
	})

	t.Run("all 404 fails the check", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(mux *http.ServeMux) {
	mux.HandleFunc("/api/missing", missing)
	mux.HandleFunc("/api/also-missing", missing2)
}
`)
		res := RunBackendProbeCheck(context.Background(), dir, srv.URL, true)
		for _, ep := range res.Endpoints {
			if ep.Passed || ep.StatusCode != 404 {
				t.Fatalf("expected 404 endpoints unreachable: %+v", ep)
			}
		}
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "未发现可达接口") {
			t.Fatalf("all-404 check must fail: %+v", res.Check)
		}
	})

	t.Run("connection failure fails without panic", func(t *testing.T) {
		closed := httptest.NewServer(http.NotFoundHandler())
		closedURL := closed.URL
		closed.Close()
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(mux *http.ServeMux) {
	mux.HandleFunc("/health", health)
}
`)
		res := RunBackendProbeCheck(context.Background(), dir, closedURL, false)
		ep := findEndpoint(t, res.Endpoints, "GET", "/health")
		if ep.Passed || !strings.Contains(ep.Description, "连接失败") {
			t.Fatalf("connection failure should mark endpoint failed: %+v", ep)
		}
		if res.Check.Status != "failed" {
			t.Fatalf("connection failure must fail check: %+v", res.Check)
		}
		if !strings.Contains(res.Check.Output, "自动化测试：未运行或未通过") {
			t.Fatalf("output should record test background status: %q", res.Check.Output)
		}
	})

	t.Run("invalid baseURL fails honestly", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(mux *http.ServeMux) { mux.HandleFunc("/health", health) }
`)
		res := RunBackendProbeCheck(context.Background(), dir, "ftp://example.test", true)
		if res.Check.Status != "failed" || !strings.Contains(res.Check.Summary, "服务地址无效") {
			t.Fatalf("invalid baseURL should fail: %+v", res.Check)
		}
	})

	t.Run("non-GET only routes are skipped", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, dir, "routes.go", `package api
func register(r *gin.Engine) { r.POST("/api/only", create) }
`)
		res := RunBackendProbeCheck(context.Background(), dir, srv.URL, true)
		if res.Check.Status != "skipped" || !strings.Contains(res.Check.Summary, "非 GET") {
			t.Fatalf("non-GET only should be skipped: %+v", res.Check)
		}
		if len(res.Endpoints) != 1 || res.Endpoints[0].Passed {
			t.Fatalf("non-GET endpoint must stay unverified: %+v", res.Endpoints)
		}
	})
}
