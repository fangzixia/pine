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

	"matrix/internal/agent"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/config"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/deploy"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/netguard"
	"matrix/internal/preview"
	"matrix/internal/queue"
	"matrix/internal/sandbox"
	"matrix/internal/sandbox/cloud"
	"matrix/internal/sandbox/docker"
	"matrix/internal/sandbox/local"
	"matrix/internal/server"
	"matrix/internal/storage"
	"matrix/internal/store"
	"matrix/internal/testgate"
	"matrix/internal/worker"
	"matrix/web"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 配置加载阶段统一校验并初始化持久化数据根目录（MATRIX_DATA_DIR / 平台默认根目录）。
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
	repo := store.NewPGStore(pool)
	repo.SetCipher(cipher)
	pgQueue := queue.NewPGQueue(pool, logger)
	logger.Info("已连接 PostgreSQL 并完成迁移")

	// 运维子命令：matrix admin list|grant|revoke（不启动 HTTP 服务）。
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
	// 不再在启动时自动创建硬编码默认管理员账号；首个账号请通过注册接口或运维脚本显式创建。
	billSvc := billing.NewService(repo)
	px := preview.NewProxy(cipher, cfg.PreviewBaseDomain)
	// 预览路由注入持久化仓储：重启或多副本下仍可按路由键恢复实时端点、静态预览与已发布托管应用。
	px.SetRouteStore(repo)
	deployReg := deploy.NewRegistry()

	sbxDir := storage.SandboxesDir()
	// 沙箱驱动注册表按运行环境收敛：local 驱动会让 AI 生成的命令直接在控制面宿主机执行，
	// 仅允许在显式 MATRIX_ENV=development 的开发环境注册；生产环境只注册容器/远程集群驱动。
	sbxProviders := []sandbox.Provider{docker.NewDriver(), cloud.NewDriver()}
	if !cfg.IsProduction() {
		sbxProviders = append(sbxProviders, local.NewDriver(sbxDir))
	}
	sbxMgr := sandbox.NewManager(cfg.SandboxDriver, sbxProviders...)
	gw := llm.NewGateway()
	// 注册全局 AI 用量遥测观察者：所有阶段的大模型调用自动按组织/项目/需求/阶段入库，并向关联 Job 实时推送 SSE 用量。
	gw.SetUsageObserver(func(obsCtx context.Context, ev llm.UsageEvent) {
		_ = repo.RecordAIUsage(obsCtx, domain.AIUsageEvent{
			OrganizationID: ev.Scope.OrganizationID,
			ProjectID:      ev.Scope.ProjectID,
			RequirementID:  ev.Scope.RequirementID,
			JobID:          ev.Scope.JobID,
			Phase:          ev.Scope.Phase,
			Provider:       ev.Provider,
			Model:          ev.Model,
			EngineCode:     ev.EngineCode,
			IsBYOK:         ev.IsBYOK,
			TokenInput:     ev.TokenInput,
			TokenOutput:    ev.TokenOutput,
			DurationMS:     ev.DurationMS,
		})
		// Plan + Usage 计量：平台内置引擎的每次调用按当时生效的价格版本逐条记账；
		// BYOK 与 Mock 调用不计入客户用量。即使请求上下文已取消也需完成落账，避免漏计费。
		if ev.EngineCode != "" && !ev.IsBYOK && (ev.TokenInput > 0 || ev.TokenOutput > 0) {
			chargeCtx, cancelCharge := context.WithTimeout(context.WithoutCancel(obsCtx), 5*time.Second)
			_, rerr := billSvc.RecordAIUsage(chargeCtx, billing.UsageInput{
				OrganizationID: ev.Scope.OrganizationID,
				ProjectID:      ev.Scope.ProjectID,
				RequirementID:  ev.Scope.RequirementID,
				JobID:          ev.Scope.JobID,
				Phase:          ev.Scope.Phase,
				Provider:       ev.Provider,
				Model:          ev.Model,
				EngineCode:     ev.EngineCode,
				IsBYOK:         ev.IsBYOK,
				TokenInput:     ev.TokenInput,
				TokenOutput:    ev.TokenOutput,
				OccurredAt:     ev.OccurredAt,
			})
			cancelCharge()
			if rerr != nil {
				logger.WarnContext(obsCtx, "记录 AI 用量计费失败", "error", rerr, "engine", ev.EngineCode, "org_id", ev.Scope.OrganizationID)
			}
		}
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

	wk := worker.New(worker.Deps{
		Repo:          repo,
		PGQueue:       pgQueue,
		Cipher:        cipher,
		Sandbox:       sbxMgr,
		Gateway:       gw,
		Executor:      agent.NewDualExecutor(gw),
		Gate:          testgate.NewGate(),
		Git:           gitops.NewClient(),
		Deployers:     deployReg,
		Billing:       billSvc,
		Preview:       px,
		Logger:        logger,
		Workers:       cfg.WorkerConcurrency,
		SandboxDriver: cfg.SandboxDriver,
	})
	wk.Start(ctx)

	srv := server.New(cfg, logger, repo, authSvc, billSvc, px, web.DistFS)
	srv.AttachRuntime(wk, gw, cipher)

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("控制面已启动", "addr", cfg.ListenAddr, "mode", cfg.Mode, "slot", cfg.Slot)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP 服务异常退出", "error", err)
			stop()
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	logger.Info("控制面已优雅退出")
}
