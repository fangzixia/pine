// Matrix Blue-Green Deployer Watchdog 守护进程。
// 独立于主应用运行，负责对外反向代理流量分发、Blue/Green 槽位切换、健康检查与异常自动回滚。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// SlotState 描述单个部署槽位（blue 或 green）的运行状态。
type SlotState struct {
	Name       string `json:"name"`
	TargetURL  string `json:"target_url"`
	VersionTag string `json:"version_tag"`
	Status     string `json:"status"`
	UpdatedAt  string `json:"updated_at"`
}

// DeployRequest 表示触发蓝绿部署的内部控制指令。
type DeployRequest struct {
	VersionTag string `json:"version_tag"`
	TargetSlot string `json:"target_slot,omitempty"`
	TargetURL  string `json:"target_url,omitempty"`
	HealthPath string `json:"health_path,omitempty"`
	BinaryPath string `json:"binary_path,omitempty"`
	Image      string `json:"image,omitempty"`
}

// Watchdog 管理蓝绿双槽位状态、反向代理与健康探测回滚。
type Watchdog struct {
	mu           sync.RWMutex
	mode         string // mock | process | docker
	activeSlot   string
	previousSlot string
	slots        map[string]*SlotState
	controlToken string
	httpClient   *http.Client
	logger       *slog.Logger
}

// NewWatchdog 初始化蓝绿守护进程控制器。
func NewWatchdog(logger *slog.Logger) *Watchdog {
	blueURL := envOr("MATRIX_BLUE_URL", "http://127.0.0.1:18081")
	greenURL := envOr("MATRIX_GREEN_URL", "http://127.0.0.1:18082")
	mode := envOr("MATRIX_DEPLOYER_MODE", "mock")
	token := os.Getenv("MATRIX_DEPLOYER_TOKEN")

	now := time.Now().UTC().Format(time.RFC3339)
	return &Watchdog{
		mode:         mode,
		activeSlot:   "blue",
		previousSlot: "green",
		controlToken: token,
		httpClient:   &http.Client{Timeout: 3 * time.Second},
		logger:       logger,
		slots: map[string]*SlotState{
			"blue": {
				Name:       "blue",
				TargetURL:  blueURL,
				VersionTag: "v1.0.0",
				Status:     "active",
				UpdatedAt:  now,
			},
			"green": {
				Name:       "green",
				TargetURL:  greenURL,
				VersionTag: "standby",
				Status:     "standby",
				UpdatedAt:  now,
			},
		},
	}
}

func envOr(k, fallback string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fallback
}

// PublicHandler 返回面向外部流量的反向代理处理器，自动路由至当前活跃槽位。
func (w *Watchdog) PublicHandler() http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.RLock()
		slot := w.slots[w.activeSlot]
		target := ""
		if slot != nil {
			target = slot.TargetURL
		}
		w.mu.RUnlock()

		u, err := url.Parse(target)
		if err != nil || target == "" {
			http.Error(rw, "no active upstream slot", http.StatusBadGateway)
			return
		}
		proxy := httputil.NewSingleHostReverseProxy(u)
		proxy.ErrorHandler = func(res http.ResponseWriter, _ *http.Request, proxyErr error) {
			w.logger.Warn("upstream proxy error", "slot", w.activeSlot, "err", proxyErr)
			http.Error(res, "upstream unavailable", http.StatusBadGateway)
		}
		proxy.ServeHTTP(rw, r)
	})
}

// ControlHandler 返回内部控制面路由（仅建议绑定 127.0.0.1 或内网并配置 Token）。
func (w *Watchdog) ControlHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /internal/status", w.withAuth(w.handleStatus))
	mux.HandleFunc("POST /internal/deploy", w.withAuth(w.handleDeploy))
	mux.HandleFunc("POST /internal/rollback", w.withAuth(w.handleRollback))
	return mux
}

func (w *Watchdog) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		if w.controlToken != "" && r.Header.Get("X-Deployer-Token") != w.controlToken {
			writeJSON(rw, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next(rw, r)
	}
}

func (w *Watchdog) handleStatus(rw http.ResponseWriter, _ *http.Request) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	writeJSON(rw, http.StatusOK, map[string]any{
		"mode":          w.mode,
		"active_slot":   w.activeSlot,
		"previous_slot": w.previousSlot,
		"slots":         w.slots,
	})
}

func (w *Watchdog) handleDeploy(rw http.ResponseWriter, r *http.Request) {
	var req DeployRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(rw, http.StatusBadRequest, map[string]any{"error": "invalid json payload"})
		return
	}
	if req.VersionTag == "" {
		req.VersionTag = fmt.Sprintf("v%d", time.Now().Unix())
	}

	w.mu.Lock()
	candidate := req.TargetSlot
	if candidate == "" {
		if w.activeSlot == "blue" {
			candidate = "green"
		} else {
			candidate = "blue"
		}
	}
	slot, ok := w.slots[candidate]
	if !ok {
		w.mu.Unlock()
		writeJSON(rw, http.StatusBadRequest, map[string]any{"error": "invalid target_slot"})
		return
	}
	if req.TargetURL != "" {
		slot.TargetURL = req.TargetURL
	}
	slot.Status = "verifying"
	slot.VersionTag = req.VersionTag
	slot.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	targetURL := slot.TargetURL
	w.mu.Unlock()

	if err := w.startCandidate(r.Context(), candidate, req); err != nil {
		w.markFailed(candidate)
		writeJSON(rw, http.StatusBadGateway, map[string]any{
			"error":       err.Error(),
			"rolled_back": true,
			"active_slot": w.activeSlot,
		})
		return
	}

	healthPath := req.HealthPath
	if healthPath == "" {
		healthPath = "/api/health"
	}
	if err := w.verifyHealth(r.Context(), targetURL+healthPath); err != nil {
		w.markFailed(candidate)
		w.logger.Warn("candidate health check failed, keeping active slot", "slot", candidate, "err", err)
		writeJSON(rw, http.StatusBadGateway, map[string]any{
			"error":       "health check failed: " + err.Error(),
			"rolled_back": true,
			"active_slot": w.activeSlot,
		})
		return
	}

	w.mu.Lock()
	oldActive := w.activeSlot
	if prev := w.slots[oldActive]; prev != nil && oldActive != candidate {
		prev.Status = "standby"
	}
	w.previousSlot = oldActive
	w.activeSlot = candidate
	w.slots[candidate].Status = "active"
	w.slots[candidate].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	w.mu.Unlock()

	w.logger.Info("blue-green promotion succeeded", "active_slot", candidate, "version", req.VersionTag)
	writeJSON(rw, http.StatusOK, map[string]any{
		"status":        "active",
		"active_slot":   candidate,
		"previous_slot": oldActive,
		"version_tag":   req.VersionTag,
	})
}

func (w *Watchdog) handleRollback(rw http.ResponseWriter, _ *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.previousSlot == "" || w.slots[w.previousSlot] == nil {
		writeJSON(rw, http.StatusConflict, map[string]any{"error": "no previous slot available"})
		return
	}
	cur := w.activeSlot
	target := w.previousSlot
	if s := w.slots[cur]; s != nil {
		s.Status = "rolled_back"
		s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	w.slots[target].Status = "active"
	w.slots[target].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	w.activeSlot = target
	w.previousSlot = cur

	w.logger.Warn("manual rollback executed", "active_slot", w.activeSlot, "rolled_back_slot", cur)
	writeJSON(rw, http.StatusOK, map[string]any{
		"status":        "rolled_back",
		"active_slot":   w.activeSlot,
		"previous_slot": w.previousSlot,
	})
}

func (w *Watchdog) markFailed(slot string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.slots[slot]; s != nil {
		s.Status = "failed"
		s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
}

func (w *Watchdog) startCandidate(ctx context.Context, slot string, req DeployRequest) error {
	switch w.mode {
	case "mock":
		return nil
	case "process":
		if req.BinaryPath == "" {
			return nil
		}
		cmd := exec.CommandContext(ctx, req.BinaryPath)
		return cmd.Start()
	case "docker":
		if req.Image == "" {
			return nil
		}
		containerName := "matrix-" + slot
		_ = exec.CommandContext(ctx, "docker", "rm", "-f", containerName).Run()
		return exec.CommandContext(ctx, "docker", "run", "-d", "--name", containerName, req.Image).Run()
	default:
		return fmt.Errorf("unsupported deployer mode: %s", w.mode)
	}
}

func (w *Watchdog) verifyHealth(ctx context.Context, healthURL string) error {
	if w.mode == "mock" && healthURL == "" {
		return nil
	}
	// 在未指定外部真实实例的本地 mock 默认地址时，直接视为就绪以便单机演练
	if w.mode == "mock" && (healthURL == "http://127.0.0.1:18081/api/health" || healthURL == "http://127.0.0.1:18082/api/health") {
		return nil
	}

	deadline := time.Now().Add(8 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return err
		}
		resp, err := w.httpClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("timeout")
	}
	return lastErr
}

func writeJSON(rw http.ResponseWriter, status int, payload any) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(payload)
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	wd := NewWatchdog(logger)

	publicAddr := envOr("MATRIX_DEPLOYER_PUBLIC_ADDR", ":8090")
	controlAddr := envOr("MATRIX_DEPLOYER_CONTROL_ADDR", "127.0.0.1:8091")

	pubSrv := &http.Server{Addr: publicAddr, Handler: wd.PublicHandler(), ReadHeaderTimeout: 10 * time.Second}
	ctlSrv := &http.Server{Addr: controlAddr, Handler: wd.ControlHandler(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		logger.Info("deployer public proxy listening", "addr", publicAddr)
		if err := pubSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("public proxy stopped", "err", err)
		}
	}()
	go func() {
		logger.Info("deployer control api listening", "addr", controlAddr)
		if err := ctlSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("control api stopped", "err", err)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()

	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = pubSrv.Shutdown(shutCtx)
	_ = ctlSrv.Shutdown(shutCtx)
}
