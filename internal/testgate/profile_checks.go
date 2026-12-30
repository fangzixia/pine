package testgate

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"pine/internal/sandbox"
)

// APIEndpointSample 表示后端服务项目自动识别或验证的单个业务接口摘要。
type APIEndpointSample struct {
	Method          string `json:"method"`
	Path            string `json:"path"`
	Description     string `json:"description,omitempty"`
	StatusCode      int    `json:"status_code,omitempty"`
	LatencyMS       int64  `json:"latency_ms,omitempty"`
	ResponsePreview string `json:"response_preview,omitempty"`
	Passed          bool   `json:"passed"`
}

// BackendVerifyResult 汇总后端服务项目的接口探测与契约体检结果。
type BackendVerifyResult struct {
	Check     GateCheck           `json:"check"`
	Endpoints []APIEndpointSample `json:"endpoints,omitempty"`
}

var (
	// ginRouteRe 匹配 Gin 风格路由声明：r.GET("/x", handler)。
	ginRouteRe = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*\.\s*(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s*\(\s*["\x60]([^"\x60\s]+)["\x60]`)
	// ginGroupRe 匹配 Gin 路由分组：group := r.Group("/api")。
	ginGroupRe = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*:?=\s*([A-Za-z_]\w*)\s*\.\s*Group\s*\(\s*["\x60]([^"\x60]+)["\x60]`)
	// expressRouteRe 匹配 Express/Koa/Hono 风格路由声明：app.get('/x', handler)；
	// 前缀排除 @ 符号，避免把 Python 装饰器 @app.get(...) 重复识别为非前缀路径。
	expressRouteRe = regexp.MustCompile(`(?:^|[^\w@$])[A-Za-z_$][\w$]*\s*\.\s*(get|post|put|patch|delete)\s*\(\s*['"\x60](/[^'"\x60\s]*)['"\x60]`)
	// pyRouteRe 匹配 FastAPI 等装饰器路由：@app.get("/x")。
	pyRouteRe = regexp.MustCompile(`@\s*([A-Za-z_]\w*)\s*\.\s*(get|post|put|patch|delete)\s*\(\s*['"]([^'"]+)['"]`)
	// pyFlaskRouteRe 匹配 Flask 装饰器路由：@app.route("/x", methods=[...])。
	pyFlaskRouteRe = regexp.MustCompile(`@\s*([A-Za-z_]\w*)\s*\.\s*route\s*\(\s*['"]([^'"]+)['"]([^)]*)\)`)
	pyMethodsRe    = regexp.MustCompile(`(?i)methods\s*=\s*\[([^\]]*)\]`)
	pyMethodRe     = regexp.MustCompile(`['"](\w+)['"]`)
	// pyPrefixRe 匹配 FastAPI APIRouter / Flask Blueprint 的路由前缀声明。
	pyPrefixRe = regexp.MustCompile(`\b([A-Za-z_]\w*)\s*=\s*(?:APIRouter|Blueprint)\s*\([^)]*(?:url_)?prefix\s*=\s*['"]([^'"]+)['"]`)
	// muxHandleRe 匹配 Go 标准库 mux/http 路由注册：mux.HandleFunc("/x", handler)、r.Handle("GET /x", handler)。
	muxHandleRe = regexp.MustCompile(`\b(?:[A-Za-z_]\w*\s*\.\s*)?(?:HandleFunc|Handle)\s*\(\s*["\x60]([^"\x60]+)["\x60]`)
)

// staticAssetExts 为静态资源扩展名集合，带这些扩展名的路径不会被当作业务接口路由。
var staticAssetExts = map[string]struct{}{
	".js": {}, ".mjs": {}, ".cjs": {}, ".css": {}, ".map": {},
	".png": {}, ".jpg": {}, ".jpeg": {}, ".gif": {}, ".svg": {}, ".ico": {}, ".webp": {}, ".avif": {}, ".bmp": {},
	".woff": {}, ".woff2": {}, ".ttf": {}, ".otf": {}, ".eot": {},
	".html": {}, ".htm": {}, ".mp4": {}, ".mp3": {}, ".webm": {}, ".wasm": {},
}

func isHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

func isStaticAssetPath(p string) bool {
	trimmed := p
	if i := strings.IndexAny(trimmed, "?#"); i >= 0 {
		trimmed = trimmed[:i]
	}
	last := trimmed
	if i := strings.LastIndex(last, "/"); i >= 0 {
		last = last[i+1:]
	}
	ext := strings.ToLower(path.Ext(last))
	if ext == "" {
		return false
	}
	_, ok := staticAssetExts[ext]
	return ok
}

// RunBackendSmokeCheck 兼容旧调用：仅静态识别接口清单并记录单测状态，不发送任何真实请求。
// 由于未提供运行中的服务地址，所有接口 Passed 均为 false 且结论为 skipped，不会复制 testOK 作为接口通过。
func RunBackendSmokeCheck(workDir string, testOK bool) BackendVerifyResult {
	return RunBackendProbeCheck(context.Background(), nil, "", workDir, "", testOK)
}

// RunBackendProbeCheck 扫描后端项目路由声明（兼容本地与 Docker 容器工作区），并在提供运行中服务地址时对 GET 路由发起真实 HTTP 探测：
//   - 状态码小于 500 且非连接失败视为可达（2xx/3xx/400/401/403/405 等说明路由真实存在）；
//   - 404 记为不可达/未通过，5xx 记为服务端错误/未通过；
//   - 非 GET 路由不自动探测，Passed 保持 false 并标注需人工或专项验证；
//   - baseURL 为空时不发请求，所有接口 Passed=false，结论为 skipped 并明确说明未执行真实接口探测。
//
// testOK 仅作为自动化测试背景记录在 Output 中，绝不作为接口可达或契约正确的替代证据。
func RunBackendProbeCheck(ctx context.Context, sbx sandbox.Provider, sbxID, workDir, baseURL string, testOK bool) BackendVerifyResult {
	started := time.Now()
	endpoints := discoverBackendEndpoints(newWorkspaceFS(ctx, workDir, sbx, sbxID))
	for i := range endpoints {
		if strings.EqualFold(endpoints[i].Method, http.MethodGet) {
			continue
		}
		endpoints[i].Passed = false
		endpoints[i].Description = "非 GET 路由，未自动探测，需人工或专项验证"
	}
	testNote := "自动化测试：未运行或未通过（仅作背景，不替代真实接口探测）"
	if testOK {
		testNote = "自动化测试：已通过（仅作背景，不替代真实接口探测）"
	}
	baseURL = strings.TrimSpace(baseURL)

	// 未提供服务地址：不发送请求，所有接口保持未通过并明确说明未探测。
	if baseURL == "" {
		dur := time.Since(started).Milliseconds()
		summary := "未提供运行中服务地址，未执行真实接口探测，请在服务运行时于接口验收台手动试调验证。"
		status := "skipped"
		if len(endpoints) == 0 {
			summary = "未提供运行中服务地址，且未在源码中识别到 HTTP 路由声明，未执行真实接口探测。"
		}
		return BackendVerifyResult{
			Check: GateCheck{
				ID:         "api_smoke",
				Title:      "后端接口契约与服务体检",
				Category:   "quality",
				Status:     status,
				Summary:    summary,
				DurationMS: dur,
				Output:     fmt.Sprintf("%s；已识别 %d 条路由声明，所有接口均未发送真实请求，不能作为可达性证据。", testNote, len(endpoints)),
			},
			Endpoints: endpoints,
		}
	}

	if len(endpoints) == 0 {
		return BackendVerifyResult{
			Check: GateCheck{
				ID:         "api_smoke",
				Title:      "后端接口契约与服务体检",
				Category:   "quality",
				Status:     "skipped",
				Summary:    "未在源码中自动识别到 HTTP 路由声明，未执行真实接口探测，请在接口验收台手动填写路径试调。",
				DurationMS: time.Since(started).Milliseconds(),
				Output:     testNote,
			},
		}
	}

	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return BackendVerifyResult{
			Check: GateCheck{
				ID:         "api_smoke",
				Title:      "后端接口契约与服务体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "运行中服务地址无效，无法执行真实接口探测，请提供服务启动后的 HTTP 地址。",
				DurationMS: time.Since(started).Milliseconds(),
				Output:     fmt.Sprintf("baseURL=%q 无法解析为 http/https 地址；%s", baseURL, testNote),
			},
			Endpoints: endpoints,
		}
	}

	var probeOrder []int
	for i := range endpoints {
		if strings.EqualFold(endpoints[i].Method, http.MethodGet) {
			probeOrder = append(probeOrder, i)
		}
	}
	if len(probeOrder) == 0 {
		return BackendVerifyResult{
			Check: GateCheck{
				ID:         "api_smoke",
				Title:      "后端接口契约与服务体检",
				Category:   "quality",
				Status:     "skipped",
				Summary:    "仅识别到非 GET 接口，未自动执行探测，需人工或专项验证。",
				DurationMS: time.Since(started).Milliseconds(),
				Output:     fmt.Sprintf("%s；共识别 %d 条非 GET 路由，未发送真实请求。", testNote, len(endpoints)),
			},
			Endpoints: endpoints,
		}
	}
	// 根路径与健康检查接口优先探测，便于快速判断服务是否已启动。
	slices.SortStableFunc(probeOrder, func(a, b int) int {
		return probePriority(endpoints[a].Path) - probePriority(endpoints[b].Path)
	})

	client := &http.Client{
		// 不跟随重定向，保留 3xx 原始状态码作为路由存在的证据。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	base := strings.TrimRight(baseURL, "/")
	reachable, notFound, serverErrors := 0, 0, 0
	var outputLines []string
	for _, idx := range probeOrder {
		ep := &endpoints[idx]
		target := base + concretizeProbePath(ep.Path)
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		req, reqErr := http.NewRequestWithContext(probeCtx, http.MethodGet, target, nil)
		if reqErr != nil {
			cancel()
			ep.Passed = false
			ep.Description = "请求构造失败: " + reqErr.Error()
			outputLines = append(outputLines, fmt.Sprintf("GET %s -> 请求构造失败: %v", ep.Path, reqErr))
			continue
		}
		startedAt := time.Now()
		resp, doErr := client.Do(req)
		latency := time.Since(startedAt).Milliseconds()
		ep.LatencyMS = latency
		if doErr != nil {
			cancel()
			ep.Passed = false
			ep.Description = "连接失败: " + trimForLine(doErr.Error(), 160)
			outputLines = append(outputLines, fmt.Sprintf("GET %s -> 连接失败: %s", ep.Path, trimForLine(doErr.Error(), 160)))
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		cancel()
		ep.StatusCode = resp.StatusCode
		ep.ResponsePreview = truncateRunes(string(body), 200)
		switch {
		case resp.StatusCode >= 500:
			ep.Passed = false
			serverErrors++
			ep.Description = fmt.Sprintf("服务端错误（HTTP %d）", resp.StatusCode)
			outputLines = append(outputLines, fmt.Sprintf("GET %s -> %d（%dms）服务端错误", ep.Path, resp.StatusCode, latency))
		case resp.StatusCode == http.StatusNotFound:
			ep.Passed = false
			notFound++
			ep.Description = "路由未命中（HTTP 404）"
			outputLines = append(outputLines, fmt.Sprintf("GET %s -> 404（%dms）路由未命中", ep.Path, latency))
		default:
			ep.Passed = true
			reachable++
			ep.Description = fmt.Sprintf("HTTP %d，路由可达", resp.StatusCode)
			outputLines = append(outputLines, fmt.Sprintf("GET %s -> %d（%dms）可达", ep.Path, resp.StatusCode, latency))
		}
	}
	for _, ep := range endpoints {
		if strings.EqualFold(ep.Method, http.MethodGet) {
			continue
		}
		outputLines = append(outputLines, fmt.Sprintf("%s %s -> 非 GET，未自动探测，需人工或专项验证", ep.Method, ep.Path))
	}
	outputLines = append(outputLines, testNote)

	dur := time.Since(started).Milliseconds()
	status := "passed"
	summary := ""
	switch {
	case serverErrors > 0:
		status = "failed"
		summary = fmt.Sprintf("真实接口探测发现 %d 个 GET 接口返回 5xx 服务端错误（共探测 %d 个），需要修复后再验收。", serverErrors, len(probeOrder))
	case reachable > 0:
		status = "passed"
		summary = fmt.Sprintf("已对 %d 个 GET 接口发起真实 HTTP 探测，其中 %d 个可达且无 5xx 异常。", len(probeOrder), reachable)
	default:
		status = "failed"
		summary = fmt.Sprintf("真实接口探测未发现可达接口（共探测 %d 个，全部 404 或连接失败），请确认服务已启动且路由前缀正确。", len(probeOrder))
	}
	nonGET := len(endpoints) - len(probeOrder)
	if nonGET > 0 {
		summary += fmt.Sprintf(" 另有 %d 个非 GET 接口需人工或专项验证。", nonGET)
	}
	return BackendVerifyResult{
		Check: GateCheck{
			ID:         "api_smoke",
			Title:      "后端接口契约与服务体检",
			Category:   "quality",
			Status:     status,
			Summary:    summary,
			DurationMS: dur,
			Output:     strings.Join(outputLines, "\n"),
		},
		Endpoints: endpoints,
	}
}

func probePriority(route string) int {
	lower := strings.ToLower(route)
	if route == "/" || strings.Contains(lower, "health") || strings.Contains(lower, "ping") ||
		strings.Contains(lower, "ready") || strings.Contains(lower, "status") {
		return 0
	}
	return 1
}

// concretizeProbePath 把路由参数占位符（:id、{id}、<id>、*）替换为探测样例值，避免请求到字面量参数路径。
func concretizeProbePath(route string) string {
	segs := strings.Split(route, "/")
	for i, s := range segs {
		if s == "" {
			continue
		}
		switch {
		case strings.HasPrefix(s, ":"):
			segs[i] = "1"
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}"):
			segs[i] = "1"
		case strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">"):
			segs[i] = "1"
		case strings.HasPrefix(s, "*"):
			trimmed := strings.TrimPrefix(s, "*")
			if trimmed == "" {
				trimmed = "1"
			}
			segs[i] = trimmed
		}
	}
	out := strings.Join(segs, "/")
	if !strings.HasPrefix(out, "/") {
		out = "/" + out
	}
	return out
}

func trimForLine(s string, max int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// endpointCollector 收集去重后的接口清单，最多保留 12 条。
type endpointCollector struct {
	seen map[string]struct{}
	out  []APIEndpointSample
}

func (c *endpointCollector) full() bool { return len(c.out) >= 12 }

func (c *endpointCollector) add(method, route string) {
	if c.full() {
		return
	}
	method = strings.ToUpper(strings.TrimSpace(method))
	route = strings.TrimSpace(route)
	if method == "" || !strings.HasPrefix(route, "/") || !isHTTPMethod(method) {
		return
	}
	if route != "/" && isStaticAssetPath(route) {
		return
	}
	key := method + " " + route
	if _, ok := c.seen[key]; ok {
		return
	}
	c.seen[key] = struct{}{}
	c.out = append(c.out, APIEndpointSample{Method: method, Path: route})
}

func skipBackendDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch strings.ToLower(name) {
	case "node_modules", "vendor", "dist", "build", "coverage", "__pycache__", "venv",
		"testdata", "tests", "test", "__tests__", "e2e":
		return true
	}
	return false
}

func isBackendSourceFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return false
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, "_test.go") || strings.Contains(lower, ".test.") || strings.Contains(lower, ".spec.") ||
		strings.HasPrefix(lower, "test_") || strings.HasSuffix(lower, "_test.py") || strings.HasSuffix(lower, ".d.ts") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py":
		return true
	default:
		return false
	}
}

// discoverBackendEndpoints 静态扫描后端源码，识别 Gin、Go mux、Express、FastAPI、Flask 等框架的路由声明。
// 会跳过注释行、字符串示例、测试文件与静态资源路径，并按方法与路径去重，最多返回 12 条；兼容本地与 Docker 容器工作区。
func discoverBackendEndpoints(wfs *workspaceFS) []APIEndpointSample {
	if wfs == nil || !wfs.available() {
		return nil
	}
	collector := &endpointCollector{seen: map[string]struct{}{}}
	if wfs.hostReadable {
		_ = filepath.WalkDir(wfs.workDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if collector.full() {
				return filepath.SkipAll
			}
			if d.IsDir() {
				if p != wfs.workDir && skipBackendDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			if !isBackendSourceFile(d.Name()) {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil || info.Size() > 256*1024 {
				return nil
			}
			raw, readErr := os.ReadFile(p)
			if readErr != nil {
				return nil
			}
			collectEndpointsFromSource(collector, string(raw), strings.ToLower(filepath.Ext(d.Name())))
			return nil
		})
		return collector.out
	}

	for _, e := range wfs.listContainerEntries() {
		if collector.full() {
			break
		}
		if e.IsDir || e.Size > 256*1024 {
			continue
		}
		relSlash := strings.TrimPrefix(strings.ReplaceAll(e.Path, "\\", "/"), "./")
		skip := false
		for seg := range strings.SplitSeq(relSlash, "/") {
			if skipBackendDir(seg) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		base := filepath.Base(relSlash)
		if !isBackendSourceFile(base) {
			continue
		}
		raw, readErr := wfs.readFile(relSlash)
		if readErr != nil || len(raw) > 256*1024 {
			continue
		}
		collectEndpointsFromSource(collector, string(raw), strings.ToLower(filepath.Ext(base)))
	}
	return collector.out
}

// collectEndpointsFromSource 从单个源码文件中提取路由声明，按框架模式匹配并过滤注释与字符串示例中的伪路由。
func collectEndpointsFromSource(c *endpointCollector, src, ext string) {
	python := ext == ".py"
	masked, spans := sanitizeSource(src, python)

	// 1. 解析 Gin / FastAPI 路由分组前缀，支持基于父分组的多层前缀拼接。
	var groupDefs []groupDef
	eachCodeMatch(ginGroupRe, masked, spans, func(g []string) {
		groupDefs = append(groupDefs, groupDef{name: g[1], parent: g[2], prefix: g[3]})
	})
	ginGroups := resolveGroupPrefixes(groupDefs)
	var pyDefs []groupDef
	eachCodeMatch(pyPrefixRe, masked, spans, func(g []string) {
		pyDefs = append(pyDefs, groupDef{name: g[1], prefix: g[2]})
	})
	pyPrefixes := resolveGroupPrefixes(pyDefs)

	// 2. Gin：r.GET("/x")、group.GET("/x")。
	eachCodeMatch(ginRouteRe, masked, spans, func(g []string) {
		route := g[3]
		if prefix, ok := ginGroups[g[1]]; ok {
			route = joinRoutePath(prefix, route)
		}
		c.add(strings.ToUpper(g[2]), route)
	})

	// 3. Go 标准库 mux：mux.HandleFunc("/x", h) 默认 GET；兼容 r.Handle("GET /x", h) 的显式方法写法。
	eachCodeMatch(muxHandleRe, masked, spans, func(g []string) {
		raw := strings.TrimSpace(g[1])
		if raw == "" {
			return
		}
		if method, route, ok := splitMethodPrefixedRoute(raw); ok {
			c.add(method, route)
			return
		}
		c.add(http.MethodGet, raw)
	})

	// 4. Express / Koa / Hono：app.get('/x', handler)。
	eachCodeMatch(expressRouteRe, masked, spans, func(g []string) {
		c.add(strings.ToUpper(g[1]), g[2])
	})

	// 5. FastAPI 风格装饰器：@app.get("/x")。
	eachCodeMatch(pyRouteRe, masked, spans, func(g []string) {
		route := ensureLeadingSlash(g[3])
		if prefix, ok := pyPrefixes[g[1]]; ok {
			route = joinRoutePath(prefix, route)
		}
		c.add(strings.ToUpper(g[2]), route)
	})

	// 6. Flask：@app.route("/x", methods=['GET', 'POST'])；未声明 methods 时默认 GET。
	eachCodeMatch(pyFlaskRouteRe, masked, spans, func(g []string) {
		route := ensureLeadingSlash(g[2])
		if prefix, ok := pyPrefixes[g[1]]; ok {
			route = joinRoutePath(prefix, route)
		}
		methods := []string{http.MethodGet}
		if m := pyMethodsRe.FindStringSubmatch(g[3]); len(m) >= 2 {
			var parsed []string
			for _, mm := range pyMethodRe.FindAllStringSubmatch(m[1], -1) {
				if len(mm) >= 2 {
					up := strings.ToUpper(mm[1])
					if isHTTPMethod(up) {
						parsed = appendUnique(parsed, up)
					}
				}
			}
			if len(parsed) > 0 {
				methods = parsed
			}
		}
		for _, method := range methods {
			c.add(method, route)
		}
	})
}

func ensureLeadingSlash(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		return "/" + p
	}
	return p
}

func splitMethodPrefixedRoute(raw string) (string, string, bool) {
	fields := strings.Fields(raw)
	if len(fields) != 2 {
		return "", "", false
	}
	method := strings.ToUpper(fields[0])
	if !isHTTPMethod(method) || !strings.HasPrefix(fields[1], "/") {
		return "", "", false
	}
	return method, fields[1], true
}

type groupDef struct {
	name   string
	parent string
	prefix string
}

// resolveGroupPrefixes 迭代解析路由分组前缀，支持子分组引用父分组（如 api.Group("/v1")）。
func resolveGroupPrefixes(defs []groupDef) map[string]string {
	nameSet := map[string]struct{}{}
	for _, d := range defs {
		nameSet[d.name] = struct{}{}
	}
	resolved := map[string]string{}
	for range len(defs) + 1 {
		changed := false
		for _, d := range defs {
			if _, ok := resolved[d.name]; ok || d.name == "" {
				continue
			}
			if _, parentIsGroup := nameSet[d.parent]; parentIsGroup {
				parentPrefix, ok := resolved[d.parent]
				if !ok {
					continue
				}
				resolved[d.name] = joinRoutePath(parentPrefix, d.prefix)
			} else {
				resolved[d.name] = d.prefix
			}
			changed = true
		}
		if !changed {
			break
		}
	}
	return resolved
}

func joinRoutePath(prefix, route string) string {
	prefix = strings.TrimRight(strings.TrimSpace(prefix), "/")
	route = ensureLeadingSlash(route)
	if prefix == "" {
		return route
	}
	if route == "/" {
		return prefix
	}
	return prefix + route
}

// sanitizeSource 把注释替换为等长空格（保留字符偏移），并返回字符串字面量的区间（含引号）。
// 路由正则匹配时会跳过起始位置落在字符串区间内的结果，从而过滤掉文档字符串、示例字符串中的伪路由。
func sanitizeSource(src string, python bool) (string, [][2]int) {
	b := []byte(src)
	n := len(b)
	var spans [][2]int
	var quote byte
	triple := false
	spanStart := -1
	for i := 0; i < n; {
		c := b[i]
		if quote != 0 {
			if triple {
				if c == quote && i+2 < n && b[i+1] == quote && b[i+2] == quote {
					i += 3
					spans = append(spans, [2]int{spanStart, i})
					spanStart = -1
					quote = 0
					triple = false
					continue
				}
				i++
				continue
			}
			if c == '\\' && quote != '`' && i+1 < n {
				i += 2
				continue
			}
			if c == quote {
				i++
				spans = append(spans, [2]int{spanStart, i})
				spanStart = -1
				quote = 0
				continue
			}
			i++
			continue
		}
		// 注释：替换为空格以保持偏移不变（Python 中 // 是整除运算符，不能按行注释处理）。
		if c == '/' && i+1 < n && b[i+1] == '/' && !python {
			for i < n && b[i] != '\n' {
				b[i] = ' '
				i++
			}
			continue
		}
		if c == '/' && i+1 < n && b[i+1] == '*' && !python {
			b[i], b[i+1] = ' ', ' '
			i += 2
			for i < n {
				if b[i] == '*' && i+1 < n && b[i+1] == '/' {
					b[i], b[i+1] = ' ', ' '
					i += 2
					break
				}
				if b[i] != '\n' {
					b[i] = ' '
				}
				i++
			}
			continue
		}
		if c == '#' && python {
			for i < n && b[i] != '\n' {
				b[i] = ' '
				i++
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			if c == '`' && python {
				i++
				continue
			}
			spanStart = i
			quote = c
			triple = python && (c == '"' || c == '\'') && i+2 < n && b[i+1] == c && b[i+2] == c
			if triple {
				i += 3
			} else {
				i++
			}
			continue
		}
		i++
	}
	if spanStart >= 0 {
		spans = append(spans, [2]int{spanStart, n})
	}
	return string(b), spans
}

func insideSpans(pos int, spans [][2]int) bool {
	if len(spans) == 0 {
		return false
	}
	i := sort.Search(len(spans), func(i int) bool { return spans[i][1] > pos })
	return i < len(spans) && spans[i][0] <= pos && pos < spans[i][1]
}

func eachCodeMatch(re *regexp.Regexp, text string, spans [][2]int, fn func(groups []string)) {
	for _, loc := range re.FindAllStringSubmatchIndex(text, -1) {
		if len(loc) < 2 || insideSpans(loc[0], spans) {
			continue
		}
		groups := make([]string, len(loc)/2)
		for i := 0; i+1 < len(loc); i += 2 {
			if loc[i] >= 0 && loc[i+1] >= 0 {
				groups[i/2] = text[loc[i]:loc[i+1]]
			}
		}
		fn(groups)
	}
}
