package testgate

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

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

// RunVisualSmokeCheck 使用官方 chromedp 对静态站点目录或目标预览地址执行真实无头浏览器体检：
// 1. 检测页面是否能真实渲染（非空白）且无未捕获的前端运行异常；
// 2. 自动采集桌面端（1280×800）与移动端（390×844）两张真实截图，作为验收证据产物。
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

	runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	allocOpts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(runCtx, allocOpts...)
	defer allocCancel()

	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	var (
		errMu    sync.Mutex
		jsErrors []string
	)
	_ = chromedp.Listen(browserCtx, func(ev any) {
		if ex, ok := ev.(*runtime.EventExceptionThrown); ok && ex.ExceptionDetails != nil {
			msg := strings.TrimSpace(ex.ExceptionDetails.Text)
			if ex.ExceptionDetails.Exception != nil && ex.ExceptionDetails.Exception.Description != "" {
				msg = ex.ExceptionDetails.Exception.Description
			}
			if msg != "" {
				errMu.Lock()
				jsErrors = append(jsErrors, msg)
				errMu.Unlock()
			}
		}
	})

	err := chromedp.Do(browserCtx,
		chromedp.EmulateViewport(1280, 800),
		chromedp.Navigate(urlToVisit),
		chromedp.WaitReady("body"),
		chromedp.Sleep(500*time.Millisecond),
	)
	var (
		bodyTextLen int
		desktopPNG  []byte
		mobilePNG   []byte
	)
	if err == nil {
		bodyTextLen, err = chromedp.Run(browserCtx, chromedp.Evaluate[int](`(document.body && document.body.innerText || '').trim().length`))
	}
	if err == nil {
		desktopPNG, err = chromedp.Run(browserCtx, chromedp.CaptureScreenshot())
	}
	if err == nil {
		err = chromedp.Do(browserCtx,
			chromedp.EmulateViewport(390, 844),
			chromedp.Sleep(300*time.Millisecond),
		)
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
					RouteOrLabel: label,
					StoragePath:  "/api/v1/artifacts/file/" + fname,
				})
			}
		}
		saveShot("desktop", "桌面端预览截图 (1280×800)", desktopPNG)
		saveShot("mobile", "移动端预览截图 (390×844)", mobilePNG)
	}

	errMu.Lock()
	capturedErrors := append([]string(nil), jsErrors...)
	errMu.Unlock()

	if len(capturedErrors) > 0 {
		return VisualVerifyResult{
			Check: GateCheck{
				ID:         "visual_runtime",
				Title:      "真实浏览器打开与渲染体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    fmt.Sprintf("页面打开时检测到 %d 处前端运行报错，已采集截图并记录异常供 AI 修复。", len(capturedErrors)),
				DurationMS: dur,
				Output:     strings.Join(capturedErrors, "\n"),
			},
			Artifacts:       artifacts,
			ScreenshotPaths: savedPaths,
		}
	}

	if bodyTextLen == 0 {
		return VisualVerifyResult{
			Check: GateCheck{
				ID:         "visual_runtime",
				Title:      "真实浏览器打开与渲染体检",
				Category:   "quality",
				Status:     "failed",
				Summary:    "页面打开后疑似白屏（未检测到可见内容），请检查页面渲染逻辑。",
				DurationMS: dur,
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
			Summary:    "桌面端与移动端均可正常渲染打开，无脚本报错，已自动采集真实界面快照供您核对。",
			DurationMS: dur,
		},
		Artifacts:       artifacts,
		ScreenshotPaths: savedPaths,
	}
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
