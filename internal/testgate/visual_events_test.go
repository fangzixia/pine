package testgate

import (
	"strings"
	"testing"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
)

func TestVisualNetworkAndConsoleClassification(t *testing.T) {
	if got := classifyNetworkResponse(200, "http://example.test/index.html"); got != "" {
		t.Fatalf("2xx must be ignored, got %q", got)
	}
	if got := classifyNetworkResponse(302, "http://example.test/redirect"); got != "" {
		t.Fatalf("3xx must be treated as reachable/ignored, got %q", got)
	}
	if got := classifyNetworkResponse(404, "http://example.test/assets/app.js"); !strings.Contains(got, "HTTP 404") || !strings.Contains(got, "/assets/app.js") {
		t.Fatalf("404 resource failure must be reported, got %q", got)
	}
	if got := classifyNetworkResponse(500, "http://example.test/api/orders"); !strings.Contains(got, "HTTP 500") {
		t.Fatalf("500 must be reported, got %q", got)
	}
	if got := classifyNetworkResponse(404, "http://example.test/favicon.ico"); got != "" {
		t.Fatalf("favicon 404 should be ignored, got %q", got)
	}

	if got := classifyLoadingFailed("http://example.test/main.js", "net::ERR_CONNECTION_REFUSED"); !strings.Contains(got, "main.js") || !strings.Contains(got, "ERR_CONNECTION_REFUSED") {
		t.Fatalf("loading failure must be reported, got %q", got)
	}
	if got := classifyLoadingFailed("http://example.test/favicon.ico", "net::ERR_ABORTED"); got != "" {
		t.Fatalf("favicon loading failure should be ignored, got %q", got)
	}
	if got := classifyLoadingFailed("", ""); !strings.Contains(got, "未知资源") || !strings.Contains(got, "加载失败") {
		t.Fatalf("empty failure details should fall back to readable text, got %q", got)
	}
	if !isFaviconURL("http://example.test/favicon.ico") || !isFaviconURL("/favicon.ico") || isFaviconURL("http://example.test/app.js") {
		t.Fatal("isFaviconURL classification is wrong")
	}

	// 控制台错误：仅 type=error 计入异常，其余级别忽略；字符串参数可正确解引用。
	if got := consoleErrorText(&runtime.EventConsoleAPICalled{Type: runtime.ConsoleAPICalledTypeWarning}); got != "" {
		t.Fatalf("console warning must be ignored, got %q", got)
	}
	if got := consoleErrorText(nil); got != "" {
		t.Fatalf("nil console event must be ignored, got %q", got)
	}
	if got := consoleErrorText(&runtime.EventConsoleAPICalled{Type: runtime.ConsoleAPICalledTypeError}); !strings.Contains(got, "无参数") {
		t.Fatalf("empty console error should be described, got %q", got)
	}
	ev := &runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeError,
		Args: []*runtime.RemoteObject{
			{Type: runtime.RemoteObjectTypeString, Value: []byte(`"console boom"`)},
			{Type: runtime.RemoteObjectTypeObject, Description: "TypeError: x is not a function"},
		},
	}
	if got := consoleErrorText(ev); !strings.Contains(got, "console boom") || !strings.Contains(got, "TypeError") {
		t.Fatalf("console error args not rendered: %q", got)
	}

	// 未捕获异常：优先使用 Exception.Description。
	exc := &runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{
		Text:      "Uncaught",
		Exception: &runtime.RemoteObject{Description: "ReferenceError: foo is not defined"},
	}}
	if got := exceptionMessage(exc); got != "ReferenceError: foo is not defined" {
		t.Fatalf("exceptionMessage = %q", got)
	}
	if got := exceptionMessage(&runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{Text: "Uncaught (in promise)"}}); got != "Uncaught (in promise)" {
		t.Fatalf("exceptionMessage fallback = %q", got)
	}
}

func TestVisualDiagnosticsHandleEvent(t *testing.T) {
	diag := newVisualDiagnostics()
	diag.handleEvent(&network.EventRequestWillBeSent{RequestID: "req-api", Request: &network.Request{URL: "http://example.test/api/data"}})
	diag.handleEvent(&network.EventRequestWillBeSent{RequestID: "req-broken", Request: &network.Request{URL: "http://example.test/main.js"}})
	diag.handleEvent(&network.EventResponseReceived{RequestID: "req-api", Response: &network.Response{Status: 502}})
	diag.handleEvent(&network.EventResponseReceived{RequestID: "req-fav", Response: &network.Response{Status: 404, URL: "http://example.test/favicon.ico"}})
	diag.handleEvent(&network.EventResponseReceived{RequestID: "req-ok", Response: &network.Response{Status: 200, URL: "http://example.test/index.html"}})
	diag.handleEvent(&network.EventLoadingFailed{RequestID: "req-broken", ErrorText: "net::ERR_FAILED"})
	diag.handleEvent(&network.EventLoadingFailed{RequestID: "req-cancel", ErrorText: "net::ERR_ABORTED", Canceled: true})
	diag.handleEvent(&runtime.EventConsoleAPICalled{
		Type: runtime.ConsoleAPICalledTypeError,
		Args: []*runtime.RemoteObject{{Type: runtime.RemoteObjectTypeString, Value: []byte(`"console boom"`)}},
	})
	diag.handleEvent(&runtime.EventExceptionThrown{ExceptionDetails: &runtime.ExceptionDetails{Text: "uncaught error"}})

	snap := diag.snapshot()
	if len(snap.jsErrors) != 1 || !strings.Contains(snap.jsErrors[0], "uncaught error") {
		t.Fatalf("unexpected jsErrors: %v", snap.jsErrors)
	}
	if len(snap.consoleErrors) != 1 || !strings.Contains(snap.consoleErrors[0], "console boom") {
		t.Fatalf("unexpected consoleErrors: %v", snap.consoleErrors)
	}
	if len(snap.httpErrors) != 1 || !strings.Contains(snap.httpErrors[0], "HTTP 502") || !strings.Contains(snap.httpErrors[0], "/api/data") {
		t.Fatalf("unexpected httpErrors: %v", snap.httpErrors)
	}
	if len(snap.netErrors) != 1 || !strings.Contains(snap.netErrors[0], "/main.js") || !strings.Contains(snap.netErrors[0], "ERR_FAILED") {
		t.Fatalf("unexpected netErrors: %v", snap.netErrors)
	}
}

func TestVisualContentAndOverflowEvaluation(t *testing.T) {
	cases := []struct {
		name string
		m    visualContentMetrics
		ok   bool
	}{
		{"blank page", visualContentMetrics{}, false},
		{"loading placeholder", visualContentMetrics{TextLen: 4}, false},
		{"short text", visualContentMetrics{TextLen: 9}, false},
		{"enough text", visualContentMetrics{TextLen: 10}, true},
		{"interactive only", visualContentMetrics{TextLen: 0, Interactive: 1}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, reason := evaluateVisualContent(tc.m)
			if ok != tc.ok {
				t.Fatalf("evaluateVisualContent(%+v) = %v, want %v", tc.m, ok, tc.ok)
			}
			if !tc.ok && !strings.Contains(reason, "疑似空白/占位页") {
				t.Fatalf("failure reason must mention placeholder page, got %q", reason)
			}
		})
	}

	if overflow, _ := evaluateMobileOverflow(visualContentMetrics{ScrollWidth: 390, InnerWidth: 390}); overflow {
		t.Fatal("equal widths must not be treated as overflow")
	}
	if overflow, _ := evaluateMobileOverflow(visualContentMetrics{ScrollWidth: 392, InnerWidth: 390}); overflow {
		t.Fatal("2px tolerance must be allowed")
	}
	if overflow, detail := evaluateMobileOverflow(visualContentMetrics{ScrollWidth: 460, InnerWidth: 390}); !overflow || !strings.Contains(detail, "横向溢出") {
		t.Fatalf("expected mobile overflow detection, got overflow=%v detail=%q", overflow, detail)
	}
	if overflow, _ := evaluateMobileOverflow(visualContentMetrics{ScrollWidth: 460, InnerWidth: 0}); overflow {
		t.Fatal("unknown viewport width must not trigger overflow")
	}
}
