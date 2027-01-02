// 控制面入口程序：负责配置加载、依赖装配、异步研发 Worker 启动、HTTP/SSE 服务启动与信号优雅退出。
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"pine/internal/agent"
	"pine/internal/auth"
	"pine/internal/config"
	"pine/internal/crypto"
	"pine/internal/db"
	"pine/internal/deploy"
	"pine/internal/domain"
	"pine/internal/eventbus"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/mail"
	"pine/internal/monitor"
	"pine/internal/netguard"
	"pine/internal/preview"
	"pine/internal/queue"
	"pine/internal/sandbox"
	"pine/internal/sandbox/cloud"
	"pine/internal/sandbox/docker"
	"pine/internal/server"
	"pine/internal/store"
	"pine/internal/testgate"
	"pine/internal/timeutil"
	"pine/internal/tokens"
	"pine/internal/worker"
	"pine/web"
)

func main() {
	// 启动入口统一校准进程默认时区为项目本地时区基准（默认 Asia/Shanghai，UTC+8），
	// 使结构化日志、pgx 扫描时间与定时调度均保持同一时区基准。
	time.Local = timeutil.Location()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 配置加载阶段统一校验并初始化持久化数据根目录（PINE_DATA_DIR / 平台默认根目录）。
	cfg, err := config.Load(ctx)
	if err != nil {
		logger.Error("加载配置失败", "error", err)
		os.Exit(1)
	}
	// 生产环境下所有出站请求（LLM、MCP、Webhook）默认禁止访问回环/内网/链路本地地址，防止 SSRF 与云元数据探测。
	netguard.SetProduction(cfg.IsProduction())

	cipher, err := crypto.NewCipher(cfg.MasterKeyHex)
	if err != nil {
		logger.Error("初始化加密器失败", "error", err)
		os.Exit(1)
	}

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
	bus := eventbus.New()
	repo := store.NewPGStore(pool)
	repo.SetCipher(cipher)
	repo.SetEventBus(bus)
	pgQueue := queue.NewPGQueue(pool, logger)
	logger.Info("已连接 PostgreSQL 并完成迁移")

	// 运维子命令：pine admin bootstrap|list|grant|revoke（不启动 HTTP 服务）。
	if len(os.Args) > 1 && os.Args[1] == "admin" {
		if err := runAdminCommand(ctx, repo, os.Args[2:]); err != nil {
			logger.Error("平台管理员命令执行失败", "error", err)
			os.Exit(1)
		}
		return
	}

	authSvc := auth.NewService(repo, cipher)
	// 系统管理员引导：环境变量名单内的已注册用户幂等授予 system_admin；新注册命中名单时由 auth 服务自动授予。
	authSvc.SetPlatformAdminEmails(cfg.SystemAdminEmails)
	for _, email := range cfg.SystemAdminEmails {
		if err := repo.SetUserPlatformRoleByEmail(ctx, email, "system_admin"); err != nil {
			logger.WarnContext(ctx, "同步系统管理员引导名单失败", "email", email, "error", err)
		}
	}
	if len(cfg.SystemAdminEmails) > 0 {
		logger.Info("已同步系统管理员引导名单", "count", len(cfg.SystemAdminEmails))
	}
	// 不在启动时自动创建硬编码默认管理员账号；首个系统管理员与初始组织请通过 pine admin bootstrap 显式引导创建。
	tokenSvc := tokens.NewService(repo)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	// 预览路由注入持久化仓储：重启或多副本下仍可按路由键恢复实时端点、静态预览与已发布托管应用。
	px.SetRouteStore(repo)
	deployReg := deploy.NewRegistry()

	// 沙箱驱动统一收敛为容器与远程云端隔离执行（docker / cloud），不再支持在控制面宿主机直接运行 AI 命令。
	dockerDrv := docker.NewDriver()
	dockerDrv.SetCredentialDeriver(cipher.DeriveCredential)
	sbxMgr := sandbox.NewManager(cfg.SandboxDriver, dockerDrv, cloud.NewDriver())
	gw := llm.NewGateway()
	// 注册全局 AI 用量遥测观察者：所有阶段的大模型调用自动按组织/项目/需求/阶段入库，并向关联 Job 实时推送 SSE 用量。
	gw.SetUsageObserver(func(obsCtx context.Context, ev llm.UsageEvent) {
		_ = repo.RecordAIUsage(obsCtx, domain.AIUsageEvent{
			OrganizationID:    ev.Scope.OrganizationID,
			ProjectID:         ev.Scope.ProjectID,
			RequirementID:     ev.Scope.RequirementID,
			JobID:             ev.Scope.JobID,
			Phase:             ev.Scope.Phase,
			Provider:          ev.Provider,
			Model:             ev.Model,
			EngineCode:        ev.EngineCode,
			TokenInput:        ev.TokenInput,
			CachedInputTokens: ev.CachedInputTokens,
			TokenOutput:       ev.TokenOutput,
			DurationMS:        ev.DurationMS,
		})
		if ev.Scope.JobID != "" && ev.Scope.RequirementID != "" {
			if totIn, totOut, err := repo.GetRequirementTokenTotal(obsCtx, ev.Scope.OrganizationID, ev.Scope.RequirementID); err == nil {
				_, _ = repo.AppendJobLogWithMeta(obsCtx, ev.Scope.JobID, "usage",
					"Token 实时统计", map[string]any{
						"token_input":  totIn,
						"token_output": totOut,
						"token_total":  totIn + totOut,
						"phase":        ev.Scope.Phase,
					})
			}
		}
	})

	var wk *worker.Worker
	if cfg.Mode == "all" || cfg.Mode == "worker" {
		wk = worker.New(worker.Deps{
			Repo:          repo,
			PGQueue:       pgQueue,
			Cipher:        cipher,
			Sandbox:       sbxMgr,
			Gateway:       gw,
			Executor:      agent.NewSystemEngineExecutor(gw),
			Gate:          testgate.NewGate(),
			Git:           gitops.NewClient(),
			Deployers:     deployReg,
			Preview:       px,
			Logger:        logger,
			Workers:       cfg.WorkerConcurrency,
			SandboxDriver: cfg.SandboxDriver,
		})
		wk.Start(ctx)
	}

	var httpSrv *http.Server
	switch cfg.Mode {
	case "all", "api":
		srv, serr := server.New(cfg, logger, repo, authSvc, tokenSvc, px, web.DistFS)
		if serr != nil {
			logger.Error("初始化控制面 HTTP 服务失败", "error", serr)
			os.Exit(1)
		}
		srv.SetEventBus(bus)
		srv.AttachRuntime(wk, gw, cipher)
		monSvc := monitor.NewService(cfg, repo, cipher, mail.New(cfg, logger), logger)
		monSvc.Start(ctx)
		srv.SetMonitor(monSvc)
		httpSrv = &http.Server{
			Addr:              cfg.ListenAddr,
			Handler:           srv.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
	case "proxy":
		httpSrv = &http.Server{
			Addr:              cfg.ListenAddr,
			Handler:           px,
			ReadHeaderTimeout: 10 * time.Second,
		}
	}

	if httpSrv != nil {
		go func() {
			logger.Info("控制面已启动", "addr", cfg.ListenAddr, "mode", cfg.Mode, "slot", cfg.Slot)
			if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("HTTP 服务异常退出", "error", err)
				stop()
			}
		}()
	} else {
		logger.Info("后台 Worker 节点已启动", "mode", cfg.Mode, "workers", cfg.WorkerConcurrency)
	}

	<-ctx.Done()
	if httpSrv != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = httpSrv.Shutdown(shutdownCtx)
		cancel()
	}
	if wk != nil {
		done := make(chan struct{})
		go func() {
			wk.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			logger.Warn("等待 Worker 协程优雅退出超时，强制退出")
		}
	}
	logger.Info("控制面已优雅退出")
}
