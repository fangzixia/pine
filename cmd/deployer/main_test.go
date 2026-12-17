package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestWatchdogDeployAndAutoRollback(t *testing.T) {
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		_, _ = w.Write([]byte("slot-v2"))
	}))
	defer healthySrv.Close()

	unhealthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer unhealthySrv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	wd := NewWatchdog(logger)
	ctl := httptest.NewServer(wd.ControlHandler())
	defer ctl.Close()

	// 1. 部署健康的 green 槽位并验证切换成功
	body, _ := json.Marshal(DeployRequest{
		VersionTag: "v2.0.0",
		TargetSlot: "green",
		TargetURL:  healthySrv.URL,
	})
	resp, err := http.Post(ctl.URL+"/internal/deploy", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("deploy request failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for healthy deploy, got %d", resp.StatusCode)
	}

	// 验证公共代理流量已路由到 green
	pub := httptest.NewServer(wd.PublicHandler())
	defer pub.Close()
	pResp, err := http.Get(pub.URL + "/hello")
	if err != nil {
		t.Fatalf("proxy get failed: %v", err)
	}
	pBody, _ := io.ReadAll(pResp.Body)
	_ = pResp.Body.Close()
	if string(pBody) != "slot-v2" {
		t.Fatalf("expected slot-v2 from active green proxy, got %q", string(pBody))
	}

	// 2. 部署不健康的 blue 槽位，应自动拒绝切换并保留 green 为活跃槽位
	badBody, _ := json.Marshal(DeployRequest{
		VersionTag: "v2.1.0-bad",
		TargetSlot: "blue",
		TargetURL:  unhealthySrv.URL,
	})
	badResp, err := http.Post(ctl.URL+"/internal/deploy", "application/json", bytes.NewReader(badBody))
	if err != nil {
		t.Fatalf("bad deploy request failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for unhealthy deploy, got %d", badResp.StatusCode)
	}
	if wd.activeSlot != "green" {
		t.Fatalf("expected activeSlot to remain green, got %s", wd.activeSlot)
	}

	// 3. 手动回滚应切回 blue
	rbResp, err := http.Post(ctl.URL+"/internal/rollback", "application/json", nil)
	if err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	_ = rbResp.Body.Close()
	if rbResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for rollback, got %d", rbResp.StatusCode)
	}
	if wd.activeSlot != "blue" {
		t.Fatalf("expected activeSlot to roll back to blue, got %s", wd.activeSlot)
	}
}
