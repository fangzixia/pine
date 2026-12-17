// Matrix 控制面入口程序：负责配置加载、依赖装配、异步研发 Worker 启动、HTTP/SSE 服务启动与信号优雅退出。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"matrix/internal/agent"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/deploy"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/preview"
	"matrix/internal/queue"
	"matrix/internal/sandbox"
	"matrix/internal/sandbox/cloud"
	"matrix/internal/sandbox/docker"
	"matrix/internal/sandbox/local"
	"matrix/internal/server"
	"matrix/internal/store"
	mgate "matrix/internal/testing"
	"matrix/internal/worker"
	"matrix/web"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("加载配置失败", "error", err)
		os.Exit(1)
	}

	cipher, err := crypto.NewCipher(cfg.MasterKeyHex)
	if err != nil {
		logger.Error("初始化加密器失败", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var (
		repo    store.Repository
		pgQueue *queue.PGQueue
	)
	if cfg.DatabaseURL != "" {
		pool, err := db.Connect(ctx, cfg.DatabaseURL)
		if err != nil {
			logger.Error("连接 PostgreSQL 失败", "error", err)
			os.Exit(1)
		}
		defer pool.Close()
		if err := db.Migrate(ctx, pool); err != nil {
			logger.Error("执行数据库迁移失败", "error", err)
			os.Exit(1)
		}
		repo = store.NewPGStore(pool)
		pgQueue = queue.NewPGQueue(pool, logger)
		logger.Info("已连接 PostgreSQL 并完成迁移")
	} else {
		mem := store.NewMemStore(nil)
		mem.EnableRealWorker()
		repo = mem
		logger.Warn("未设置 MATRIX_DATABASE_URL，当前以内存真实流水线模式启动")
	}

	authSvc := auth.NewService(repo, cipher)
	if cfg.DatabaseURL != "" {
		// 首次初始化 PostgreSQL 时自动确保演示账号可用（已存在则静默忽略）。
		_, _, _ = authSvc.Register(ctx, "yaoji@acme.dev", "matrix2026", "yaoji")
	}
	billSvc := billing.NewService(repo)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	deployReg := deploy.NewRegistry(cfg.DeployerURL, cfg.DeployerToken)
	depProvider := deployReg.Resolve("deployer_bluegreen")

	sbxDir := filepath.Join(os.TempDir(), "matrix-sandboxes")
	sbxMgr := sandbox.NewManager("local", local.NewDriver(sbxDir), docker.NewDriver(), cloud.NewDriver())
	gw := llm.NewGateway()

	wk := worker.New(worker.Deps{
		Repo:      repo,
		PGQueue:   pgQueue,
		Cipher:    cipher,
		Sandbox:   sbxMgr,
		Gateway:   gw,
		Executor:  agent.NewDualExecutor(gw),
		Gate:      mgate.NewGate(),
		Git:       gitops.NewClient(),
		Deployers: deployReg,
		Billing:   billSvc,
		Preview:   px,
		Logger:    logger,
		Workers:   2,
	})
	wk.Start(ctx)

	srv := server.New(cfg, logger, repo, authSvc, billSvc, px, depProvider, web.DistFS)
	srv.AttachRuntime(wk, deployReg, gw, cipher)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("Matrix 控制面已启动", "addr", cfg.ListenAddr, "mode", cfg.Mode, "slot", cfg.Slot)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP 服务异常退出", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	logger.Info("Matrix 控制面已优雅退出")
}
