package testgate

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"matrix/internal/domain"
)

// VisualVerifyResult 保存无头浏览器运行时校验的检查项、截图产物与本地文件路径。
type VisualVerifyResult struct {
	Check           GateCheck
	Artifacts       []domain.AcceptanceArtifact
	ScreenshotPaths []string
}

// visualContentMetrics 表示页面可见内容规模、可视媒体元素与视口几何信息。
type visualContentMetrics struct {
	TextLen     int `json:"textLen"`
	Interactive int `json:"interactive"`
	VisualMedia int `json:"visualMedia"`
	ScrollWidth int `json:"scrollWidth"`
	InnerWidth  int `json:"innerWidth"`
}

// visualEventSnapshot 保存监听到的页面运行期异常快照。
type visualEventSnapshot struct {
	jsErrors      []string
	consoleErrors []string
	httpErrors    []string
	netErrors     []string
}

// visualMetricsJS 采集页面可见文本长度、交互元素数量、可视画布/图形媒体元素与视口滚动宽度。
const visualMetricsJS = `(() => {
  const bodyText = ((document.body && document.body.innerText) || '').trim();
  const visualMedia = Array.from(document.querySelectorAll('canvas,svg,img,video')).filter((el) => {
    const r = el.getBoundingClientRect();
    const st = window.getComputedStyle(el);
    return r.width >= 64 && r.height >= 64 && st.visibility !== 'hidden' && st.display !== 'none' && parseFloat(st.opacity || '1') > 0;
  }).length;
  return {
    textLen: bodyText.length,
    interactive: document.querySelectorAll('button,a,input,form,select,textarea,[role="button"]').length,
    visualMedia,
    scrollWidth: (document.documentElement && document.documentElement.scrollWidth) || 0,
    innerWidth: window.innerWidth || 0
  };
})()`

// scrollToBottomJS 滚动到页面底部以触发懒加载内容。
const scrollToBottomJS = `(() => {
  const h = Math.max((document.body && document.body.scrollHeight) || 0, (document.documentElement && document.documentElement.scrollHeight) || 0);
  window.scrollTo(0, h);
  return true;
})()`

// scrollToTopJS 滚动回页面顶部，保证截图从首屏开始。
const scrollToTopJS = `(() => { window.scrollTo(0, 0); return true; })()`

// evaluateVisualContent 判断页面是否存在有效可见内容：
// 可见文本长度 >= 10、存在交互元素、或存在有效渲染尺寸的 Canvas/SVG/图片/视频元素，均视为有效非空白页面。
func evaluateVisualContent(m visualContentMetrics) (bool, string) {
	if m.TextLen >= 10 || m.Interactive > 0 || m.VisualMedia > 0 {
		return true, ""
	}
	return false, fmt.Sprintf("疑似空白/占位页（可见文本 %d 个字符，交互元素 %d 个，可视画布/图形元素 %d 个）", m.TextLen, m.Interactive, m.VisualMedia)
}

// evaluateMobileOverflow 判断移动端视口是否出现明显横向溢出（滚动宽度超过视口宽度 2px 以上）。
func evaluateMobileOverflow(m visualContentMetrics) (bool, string) {
	if m.InnerWidth > 0 && m.ScrollWidth > m.InnerWidth+2 {
		return true, fmt.Sprintf("移动端存在横向溢出：页面滚动宽度 %dpx 超过视口宽度 %dpx", m.ScrollWidth, m.InnerWidth)
	}
	return false, ""
}

// isFaviconURL 判断请求是否为浏览器自动发起的 favicon.ico，此类 404/失败不计入页面资源异常。
func isFaviconURL(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
		return strings.EqualFold(u.Path, "/favicon.ico")
	}
	return strings.HasSuffix(strings.ToLower(rawURL), "/favicon.ico")
}

// classifyNetworkResponse 把 HTTP 响应事件归类为页面异常；状态码 < 400 或 favicon 返回空字符串表示忽略。
func classifyNetworkResponse(status int, rawURL string) string {
	if status < 400 || status == 0 {
		return ""
	}
	if isFaviconURL(rawURL) {
		return ""
	}
	if rawURL == "" {
		return fmt.Sprintf("HTTP %d（未知地址）", status)
	}
	return fmt.Sprintf("HTTP %d %s", status, rawURL)
}

// classifyLoadingFailed 把网络加载失败事件归类为页面异常；favicon 失败忽略，其余资源失败均记录。
func classifyLoadingFailed(rawURL, errorText string) string {
	if isFaviconURL(rawURL) {
		return ""
	}
	target := rawURL
	if target == "" {
		target = "未知资源"
	}
	detail := strings.TrimSpace(errorText)
	if detail == "" {
		detail = "加载失败"
	}
	return fmt.Sprintf("资源加载失败: %s（%s）", target, detail)
}

// exceptionMessage 从运行时异常事件中提取可读的错误描述。
func exceptionMessage(ev *runtime.EventExceptionThrown) string {
	if ev == nil || ev.ExceptionDetails == nil {
		return ""
	}
	msg := strings.TrimSpace(ev.ExceptionDetails.Text)
	if ex := ev.ExceptionDetails.Exception; ex != nil && ex.Description != "" {
		msg = ex.Description
	}
	return strings.TrimSpace(msg)
}

// remoteObjectText 把控制台参数对象转换为可读文本（优先描述，其次 JSON 字面量解引用）。
func remoteObjectText(arg *runtime.RemoteObject) string {
	if arg == nil {
		return ""
	}
	if arg.Description != "" {
		return arg.Description
	}
	if len(arg.Value) > 0 {
		raw := strings.TrimSpace(string(arg.Value))
		if unquoted, err := strconv.Unquote(raw); err == nil {
			return unquoted
		}
		return raw
	}
	return string(arg.Type)
}

// consoleErrorText 仅对 type=error 的控制台调用生成可读描述，其余日志级别返回空字符串。
func consoleErrorText(ev *runtime.EventConsoleAPICalled) string {
	if ev == nil || ev.Type != runtime.ConsoleAPICalledTypeError {
		return ""
	}
	parts := make([]string, 0, len(ev.Args))
	for _, arg := range ev.Args {
		if t := remoteObjectText(arg); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return "console.error（无参数）"
	}
	return "console.error: " + strings.Join(parts, " ")
}

// visualDiagnostics 汇总无头浏览器监听期间捕获的脚本异常、控制台错误、HTTP 异常响应与资源加载失败。
type visualDiagnostics struct {
	mu            sync.Mutex
	requests      map[network.RequestID]string
	jsErrors      []string
	consoleErrors []string
	httpErrors    []string
	netErrors     []string
}

func newVisualDiagnostics() *visualDiagnostics {
	return &visualDiagnostics{requests: map[network.RequestID]string{}}
}

func (d *visualDiagnostics) lookupRequest(id network.RequestID) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.requests[id]
}

// handleEvent 处理单条 CDP 事件并按类别归档，纯数据逻辑可脱离真实浏览器单测。
func (d *visualDiagnostics) handleEvent(ev any) {
	switch e := ev.(type) {
	case *runtime.EventExceptionThrown:
		if msg := exceptionMessage(e); msg != "" {
			d.mu.Lock()
			d.jsErrors = append(d.jsErrors, msg)
			d.mu.Unlock()
		}
	case *runtime.EventConsoleAPICalled:
		if msg := consoleErrorText(e); msg != "" {
			d.mu.Lock()
			d.consoleErrors = append(d.consoleErrors, msg)
			d.mu.Unlock()
		}
	case *network.EventRequestWillBeSent:
		if e.Request != nil && e.Request.URL != "" {
			d.mu.Lock()
			d.requests[e.RequestID] = e.Request.URL
			d.mu.Unlock()
		}
	case *network.EventResponseReceived:
		if e.Response == nil {
			return
		}
		rawURL := e.Response.URL
		if rawURL == "" {
			rawURL = d.lookupRequest(e.RequestID)
		}
		if msg := classifyNetworkResponse(int(e.Response.Status), rawURL); msg != "" {
			d.mu.Lock()
			d.httpErrors = append(d.httpErrors, msg)
			d.mu.Unlock()
		}
	case *network.EventLoadingFailed:
		// 页面跳转导致的浏览器取消请求不算页面资源故障。
		if e.Canceled {
			return
		}
		rawURL := d.lookupRequest(e.RequestID)
		if msg := classifyLoadingFailed(rawURL, e.ErrorText); msg != "" {
			d.mu.Lock()
			d.netErrors = append(d.netErrors, msg)
			d.mu.Unlock()
		}
	}
}

func (d *visualDiagnostics) snapshot() visualEventSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	return visualEventSnapshot{
		jsErrors:      append([]string(nil), d.jsErrors...),
		consoleErrors: append([]string(nil), d.consoleErrors...),
		httpErrors:    append([]string(nil), d.httpErrors...),
		netErrors:     append([]string(nil), d.netErrors...),
	}
}

// execAllocatorOptions 返回适配容器与宿主机的 chromedp 启动参数（优先使用 CHROME_BIN，禁用 /dev/shm 限制）。
func execAllocatorOptions() []chromedp.ExecAllocatorOption {
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-dev-shm-usage", true),
	)
	for _, candidate := range []string{strings.TrimSpace(os.Getenv("CHROME_BIN")), "/usr/bin/chromium-browser", "/usr/bin/chromium"} {
		if candidate != "" {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				opts = append(opts, chromedp.ExecPath(candidate))
				break
			}
		}
	}
	return opts
}

// PageCaptureResult 保存单次页面渲染截图与运行时诊断摘要，供 AI 编码与独立验收按需查看真实画面。
type PageCaptureResult struct {
	PNG           []byte
	URL           string
	Width         int
	Height        int
	TextLen       int
	Interactive   int
	VisualMedia   int
	ScrollWidth   int
	InnerWidth    int
	JSErrors      []string
	ConsoleErrors []string
	HTTPErrors    []string
	NetErrors     []string
}

// CapturePageScreenshot 使用 chromedp 打开目标页面并采集指定视口的真实 PNG 截图与控制台/网络异常。
func CapturePageScreenshot(ctx context.Context, targetURL string, width, height, waitMS int) (*PageCaptureResult, error) {
	urlToVisit := strings.TrimSpace(targetURL)
	if urlToVisit == "" {
		return nil, fmt.Errorf("未提供可访问的页面 URL")
	}
	if width <= 0 {
		width = 1280
	}
	if height <= 0 {
		height = 800
	}
	if waitMS <= 0 {
		waitMS = 500
	}
	if waitMS > 5000 {
		waitMS = 5000
	}

	runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	allocCtx, allocCancel := chromedp.NewExecAllocator(runCtx, execAllocatorOptions()...)
	defer allocCancel()

	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	diag := newVisualDiagnostics()
	_ = chromedp.Listen(browserCtx, diag.handleEvent)

	var metrics visualContentMetrics
	var pngBuf []byte
	err := chromedp.Do(browserCtx,
		chromedp.EmulateViewport(int64(width), int64(height)),
		chromedp.Navigate(urlToVisit),
		chromedp.WaitReady("body"),
		chromedp.Sleep(time.Duration(waitMS)*time.Millisecond),
	)
	if err == nil {
		metrics, err = chromedp.Run(browserCtx, chromedp.Evaluate[visualContentMetrics](visualMetricsJS))
	}
	if err == nil {
		pngBuf, err = chromedp.Run(browserCtx, chromedp.CaptureScreenshot())
	}
	if err != nil {
		return nil, fmt.Errorf("无头浏览器渲染截图失败: %w", err)
	}
	snap := diag.snapshot()
	return &PageCaptureResult{
		PNG:           pngBuf,
		URL:           urlToVisit,
		Width:         width,
		Height:        height,
		TextLen:       metrics.TextLen,
		Interactive:   metrics.Interactive,
		VisualMedia:   metrics.VisualMedia,
		ScrollWidth:   metrics.ScrollWidth,
		InnerWidth:    metrics.InnerWidth,
		JSErrors:      snap.jsErrors,
		ConsoleErrors: snap.consoleErrors,
		HTTPErrors:    snap.httpErrors,
		NetErrors:     snap.netErrors,
	}, nil
}

// RunVisualSmokeCheck 使用官方 chromedp 对静态站点目录或目标预览地址执行真实无头浏览器体检：
//  1. 监听未捕获脚本异常、console.error、资源加载失败与 HTTP >= 400 响应；
//  2. 页面就绪后滚动到底部触发懒加载再回到顶部，采集桌面端（1280×800）与移动端（390×844）两张真实截图；
//  3. 校验页面存在有效可见内容（文本长度 >= 10 或存在交互元素），并检测移动端视口横向溢出。
//
// 若宿主机未安装 Chrome/Chromium/Edge，则优雅降级为 skipped，不阻断主流程。
func RunVisualSmokeCheck(ctx context.Context, targetURL, staticDir, artifactDir, requirementID string) VisualVerifyResult {
	started := time.Now()
	urlToVisit := strings.TrimSpace(targetURL)

	// 若未提供远程预览 URL 但提供了静态产物目录，则起一个临时回环 HTTP 服务供无头浏览器真实访问。
	var srv *http.Server
	if urlToVisit == "" && strings.TrimSpace(staticDir) != "" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return skippedVisualCheck("临时预览服务启动失败，已跳过无头浏览器截图体检", err.Error())
		}
		srv = &http.Server{Handler: http.FileServer(http.Dir(staticDir))}
		go func() { _ = srv.Serve(ln) }()
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = srv.Shutdown(shutCtx)
			cancel()
		}()
		urlToVisit = "http://" + ln.Addr().String() + "/"
	}
	if urlToVisit == "" {
		return skippedVisualCheck("当前非可预览 Web 界面，已跳过浏览器界面截图体检", "")
	}

	runCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()

	allocCtx, allocCancel := chromedp.NewExecAllocator(runCtx, execAllocatorOptions()...)
	defer allocCancel()

	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	diag := newVisualDiagnostics()
	_ = chromedp.Listen(browserCtx, diag.handleEvent)

	err := chromedp.Do(browserCtx,
		chromedp.EmulateViewport(1280, 800),
		chromedp.Navigate(urlToVisit),
		chromedp.WaitReady("body"),
		chromedp.Sleep(600*time.Millisecond),
	)

	var (
		desktopMetrics visualContentMetrics
		mobileMetrics  visualContentMetrics
		desktopPNG     []byte
		mobilePNG      []byte
	)
	// 滚动到底部触发懒加载，再回到顶部等待布局稳定后采集桌面端指标与截图。
	if err == nil {
		_, err = chromedp.Run(browserCtx, chromedp.Evaluate[bool](scrollToBottomJS))
	}
	if err == nil {
		err = chromedp.Do(browserCtx, chromedp.Sleep(400*time.Millisecond))
	}
	if err == nil {
		_, err = chromedp.Run(browserCtx, chromedp.Evaluate[bool](scrollToTopJS))
	}
	if err == nil {
		err = chromedp.Do(browserCtx, chromedp.Sleep(250*time.Millisecond))
	}
	if err == nil {
		desktopMetrics, err = chromedp.Run(browserCtx, chromedp.Evaluate[visualContentMetrics](visualMetricsJS))
	}
	if err == nil {
		desktopPNG, err = chromedp.Run(browserCtx, chromedp.CaptureScreenshot())
	}
	if err == nil {
		err = chromedp.Do(browserCtx,
			chromedp.EmulateViewport(390, 844),
			chromedp.Sleep(500*time.Millisecond),
		)
	}
	if err == nil {
		mobileMetrics, err = chromedp.Run(browserCtx, chromedp.Evaluate[visualContentMetrics](visualMetricsJS))
	}
	if err == nil {
		mobilePNG, err = chromedp.Run(browserCtx, chromedp.CaptureScreenshot())
	}
	dur := time.Since(started).Milliseconds()
	if err != nil {
		// 宿主机缺少 Chrome/Edge 可执行文件时友好降级，避免误报业务代码故障。
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "executable file not found") || strings.Contains(lower, "chrome") || strings.Contains(lower, "cannot find") {
			return skippedVisualCheck("当前服务器未安装无头浏览器，已跳过自动截图（您仍可在下方实时预览中体验）", err.Error())
		}
		return VisualVerifyResult{
			Check: GateCheck{
				ID:         "visual_runtime",
				Title:      "真实浏览器打开与渲染体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "应用页面在真实浏览器中未能正常打开，请交由 AI 修复后再验收。",
				DurationMS: dur,
				Output:     err.Error(),
			},
		}
	}

	var artifacts []domain.AcceptanceArtifact
	var savedPaths []string
	if strings.TrimSpace(artifactDir) != "" && requirementID != "" {
		_ = os.MkdirAll(artifactDir, 0o755)
		ts := time.Now().Format("20060102-150405")
		saveShot := func(suffix, label string, data []byte) {
			if len(data) == 0 {
				return
			}
			fname := fmt.Sprintf("%s-%s-%s.png", requirementID, ts, suffix)
			fullPath := filepath.Join(artifactDir, fname)
			if werr := os.WriteFile(fullPath, data, 0o644); werr == nil {
				savedPaths = append(savedPaths, fullPath)
				artifacts = append(artifacts, domain.AcceptanceArtifact{
					Kind:         "screenshot",
					Name:         fname,
					RouteOrLabel: label,
					MimeType:     "image/png",
					SizeBytes:    int64(len(data)),
					StoragePath:  "/api/v1/artifacts/file/" + fname,
				})
			}
		}
		saveShot("desktop", "桌面端预览截图 (1280×800)", desktopPNG)
		saveShot("mobile", "移动端预览截图 (390×844)", mobilePNG)
	}

	snap := diag.snapshot()
	issues := make([]string, 0, len(snap.jsErrors)+len(snap.consoleErrors)+len(snap.netErrors)+len(snap.httpErrors))
	for _, e := range snap.jsErrors {
		issues = append(issues, "脚本异常: "+e)
	}
	for _, e := range snap.consoleErrors {
		issues = append(issues, e)
	}
	for _, e := range snap.netErrors {
		issues = append(issues, e)
	}
	for _, e := range snap.httpErrors {
		issues = append(issues, e)
	}

	if len(issues) > 0 {
		return VisualVerifyResult{
			Check: GateCheck{
				ID:       "visual_runtime",
				Title:    "真实浏览器打开与渲染体检",
				Category: "quality",
				Status:   "failed",
				Summary: fmt.Sprintf("页面运行期检测到 %d 处异常（脚本异常 %d、控制台错误 %d、资源加载失败 %d、HTTP 异常响应 %d），已采集截图并记录明细供 AI 修复。",
					len(issues), len(snap.jsErrors), len(snap.consoleErrors), len(snap.netErrors), len(snap.httpErrors)),
				DurationMS: dur,
				Output:     limitVisualIssues(issues),
			},
			Artifacts:       artifacts,
			ScreenshotPaths: savedPaths,
		}
	}

	if ok, reason := evaluateVisualContent(desktopMetrics); !ok {
		return VisualVerifyResult{
			Check: GateCheck{
				ID:         "visual_runtime",
				Title:      "真实浏览器打开与渲染体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "页面打开后" + reason + "，请检查页面渲染逻辑。",
				DurationMS: dur,
				Output:     fmt.Sprintf("可见文本 %d 字符，交互元素 %d 个，页面尺寸 %d×%d", desktopMetrics.TextLen, desktopMetrics.Interactive, desktopMetrics.InnerWidth, 800),
			},
			Artifacts:       artifacts,
			ScreenshotPaths: savedPaths,
		}
	}

	if overflow, detail := evaluateMobileOverflow(mobileMetrics); overflow {
		return VisualVerifyResult{
			Check: GateCheck{
				ID:         "visual_runtime",
				Title:      "真实浏览器打开与渲染体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "页面在移动端视口（390×844）存在横向溢出，请修复响应式布局后重新验收。",
				DurationMS: dur,
				Output:     detail,
			},
			Artifacts:       artifacts,
			ScreenshotPaths: savedPaths,
		}
	}

	return VisualVerifyResult{
		Check: GateCheck{
			ID:         "visual_runtime",
			Title:      "真实浏览器打开与渲染体检",
			Category:   "quality",
			Status:     "passed",
			Summary:    "桌面端与移动端均可正常渲染打开，无脚本报错、无失败请求、无移动端横向溢出，已自动采集真实界面快照供您核对。",
			DurationMS: dur,
		},
		Artifacts:       artifacts,
		ScreenshotPaths: savedPaths,
	}
}

func limitVisualIssues(issues []string) string {
	const maxIssues = 50
	if len(issues) > maxIssues {
		issues = issues[:maxIssues]
	}
	out := strings.Join(issues, "\n")
	runes := []rune(out)
	if len(runes) > 4000 {
		return string(runes[:4000]) + "…"
	}
	return out
}

func skippedVisualCheck(summary, output string) VisualVerifyResult {
	return VisualVerifyResult{
		Check: GateCheck{
			ID:       "visual_runtime",
			Title:    "真实浏览器打开与渲染体检",
			Category: "quality",
			Status:   "skipped",
			Summary:  summary,
			Output:   output,
		},
	}
}
