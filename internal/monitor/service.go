// Package monitor 提供收敛于「Pine 控制面自身 + 受管容器工作负载 + 平台数据卷 + 数据库」边界的
// 实时资源监控、历史趋势采样、受控运维清理与阈值告警评估能力，避免过度采集宿主机无关硬件与外部容器信息。
package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	imagetypes "github.com/docker/docker/api/types/image"
	"github.com/docker/docker/api/types/volume"
	"github.com/docker/docker/client"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/process"

	"pine/internal/apperr"
	"pine/internal/config"
	"pine/internal/crypto"
	"pine/internal/timeutil"
	"pine/internal/domain"
	"pine/internal/mail"
	"pine/internal/netguard"
	"pine/internal/storage"
)

const (
	sampleInterval    = 30 * time.Second
	retentionDuration = 7 * 24 * time.Hour
	dataDirCacheTTL   = 60 * time.Second
	maxStatsWorkers   = 8
	maxWalkEntries    = 50000
)

// Store 定义监控服务所需的最小持久化仓储契约。
type Store interface {
	InsertServerMetricSample(ctx context.Context, sample domain.ServerMetricSample) error
	PruneServerMetricSamples(ctx context.Context, before time.Time) (int64, error)
	ListServerMetricSamples(ctx context.Context, since time.Time, maxPoints int) ([]domain.ServerMetricSample, error)
	ListServerAlertRules(ctx context.Context) ([]domain.ServerAlertRule, error)
	GetServerAlertRule(ctx context.Context, ruleID string) (*domain.ServerAlertRule, error)
	CreateServerAlertRule(ctx context.Context, rule domain.ServerAlertRule, actorUserID string) (*domain.ServerAlertRule, error)
	UpdateServerAlertRule(ctx context.Context, rule domain.ServerAlertRule, actorUserID string) (*domain.ServerAlertRule, error)
	DeleteServerAlertRule(ctx context.Context, ruleID string) error
	ListServerAlertEvents(ctx context.Context, limit int) ([]domain.ServerAlertEvent, error)
	CountFiringServerAlerts(ctx context.Context) (int, error)
	GetOpenServerAlertByRule(ctx context.Context, ruleID string) (*domain.ServerAlertEvent, error)
	CreateServerAlertEvent(ctx context.Context, ev domain.ServerAlertEvent) (*domain.ServerAlertEvent, error)
	UpdateServerAlertEvent(ctx context.Context, eventID string, currentValue float64, summary string, notifiedAt *time.Time) error
	ResolveServerAlertEvent(ctx context.Context, eventID string, resolvedAt time.Time, summary string) error
	ListAdminOrgs(ctx context.Context, q string, limit int) ([]domain.AdminOrg, error)
	ListSystemAdminEmails(ctx context.Context) ([]string, error)
	GetDatabaseRuntimeSnapshot(ctx context.Context) (domain.DatabaseRuntimeSnapshot, error)
	ListSandboxRuntimeBindings(ctx context.Context) (map[string]domain.SandboxRuntimeBinding, error)
	ListHostedAppRouteTargets(ctx context.Context) ([]domain.HostedAppRouteTarget, error)
}

// Service 封装 Pine 自身与受管容器资源监控、历史采样、受控清理与阈值告警调度。
type Service struct {
	cfg             config.Config
	store           Store
	cipher          *crypto.Cipher
	mailer          mail.Sender
	httpClient      *http.Client
	logger          *slog.Logger
	startedAt       time.Time
	inContainer     bool
	selfHostToken   string
	selfProcMu      sync.Mutex
	selfProc        *process.Process
	lastSelfCPU     float64
	lastSelfCPUAt   time.Time

	dockerMu  sync.Mutex
	dockerCli *client.Client

	dirMu        sync.Mutex
	lastDirAt    time.Time
	lastDirCache []domain.DataDirUsage

	alertMu     sync.Mutex
	breachSince map[string]time.Time
}

// NewService 创建资源监控服务实例并预热当前进程 CPU 采样基线。
func NewService(cfg config.Config, store Store, cipher *crypto.Cipher, mailer mail.Sender, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	hostname, _ := os.Hostname()
	inContainer := detectInContainer()
	proc, _ := process.NewProcess(int32(os.Getpid()))
	if proc != nil {
		// 预热一次基线，避免首次非阻塞读取返回异常峰值或 0。
		_, _ = proc.Percent(0)
	}
	return &Service{
		cfg:           cfg,
		store:         store,
		cipher:        cipher,
		mailer:        mailer,
		httpClient:    netguard.NewClient(8 * time.Second),
		logger:        logger,
		startedAt:     time.Now(),
		inContainer:   inContainer,
		selfHostToken: strings.ToLower(strings.TrimSpace(hostname)),
		selfProc:      proc,
		breachSince:   make(map[string]time.Time),
	}
}

// Start 启动后台定时采样与告警评估循环，随 ctx 取消自动优雅退出。
func (s *Service) Start(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	go func() {
		initTimer := time.NewTimer(3 * time.Second)
		select {
		case <-ctx.Done():
			initTimer.Stop()
			return
		case <-initTimer.C:
			s.collectAndEvaluate(ctx)
		}

		sampleTicker := time.NewTicker(sampleInterval)
		pruneTicker := time.NewTicker(1 * time.Hour)
		defer sampleTicker.Stop()
		defer pruneTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-sampleTicker.C:
				s.collectAndEvaluate(ctx)
			case <-pruneTicker.C:
				pruneCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				if _, err := s.store.PruneServerMetricSamples(pruneCtx, time.Now().Add(-retentionDuration)); err != nil {
					s.logger.WarnContext(pruneCtx, "清理过期资源监控采样失败", "error", err)
				}
				cancel()
			}
		}
	}()
}

// CollectOverview 采集 Pine 控制面自身、受管容器工作负载、平台数据卷与数据库运行态总览。
func (s *Service) CollectOverview(ctx context.Context) (domain.ServerMonitorOverview, error) {
	now := timeutil.Now()
	out := domain.ServerMonitorOverview{
		CollectedAt: now,
		DataDirs:    []domain.DataDirUsage{},
	}

	// 仅探测 PINE_DATA_DIR 所在单一数据卷的空间水位，不扫描宿主机其他无关分区。
	dataRoot := storage.Root(ctx)
	if du, err := disk.UsageWithContext(ctx, dataRoot); err == nil && du != nil {
		out.DiskUsedBytes = du.Used
		out.DiskTotalBytes = du.Total
		out.DiskFreeBytes = du.Free
		out.DiskPercent = round2(du.UsedPercent)
	}

	out.DataDirs = s.collectDataDirs(ctx)
	if s.store != nil {
		if dbSnap, err := s.store.GetDatabaseRuntimeSnapshot(ctx); err == nil {
			out.Database = dbSnap
		}
		if firing, err := s.store.CountFiringServerAlerts(ctx); err == nil {
			out.FiringAlerts = firing
		}
	}

	snap := s.collectManagedDockerSnapshot(ctx, true)
	out.Docker = snap.summary
	out.Runtime = s.collectProcessRuntime(ctx, snap.selfContainer)
	s.mergeSelfIntoDockerSummary(&out.Docker, out.Runtime, snap.selfContainer != nil)

	return out, nil
}

// GetHistory 按时间窗口查询资源历史趋势点（长窗口在数据库侧直接时间桶聚合）。
func (s *Service) GetHistory(ctx context.Context, rangeKey string) ([]domain.ServerMetricSample, error) {
	if s.store == nil {
		return []domain.ServerMetricSample{}, nil
	}
	var window time.Duration
	maxPoints := 120
	switch strings.ToLower(strings.TrimSpace(rangeKey)) {
	case "1h", "":
		window = 1 * time.Hour
		maxPoints = 120
	case "6h":
		window = 6 * time.Hour
		maxPoints = 120
	case "24h":
		window = 24 * time.Hour
		maxPoints = 144
	case "7d":
		window = 7 * 24 * time.Hour
		maxPoints = 168
	default:
		return nil, apperr.Validation("不支持的时间窗口，仅支持 1h / 6h / 24h / 7d", map[string]string{"range": "非法值"})
	}
	items, err := s.store.ListServerMetricSamples(ctx, time.Now().Add(-window), maxPoints)
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []domain.ServerMetricSample{}
	}
	return items, nil
}

// CollectContainers 采集 Pine 平台核心组件与受管容器实时指标及按组织聚合排行（自动过滤宿主机无关第三方容器）。
func (s *Service) CollectContainers(ctx context.Context) (domain.ServerContainersReport, error) {
	report := domain.ServerContainersReport{
		CollectedAt:  timeutil.Now(),
		Containers:   []domain.ContainerMetric{},
		OrgSummaries: []domain.OrgResourceSummary{},
	}

	orgMap := make(map[string]domain.AdminOrg)
	if s.store != nil {
		if orgs, err := s.store.ListAdminOrgs(ctx, "", 500); err == nil {
			for _, o := range orgs {
				orgMap[o.ID] = o
			}
		}
	}

	snap := s.collectManagedDockerSnapshot(ctx, true)
	report.Docker = snap.summary
	if !snap.summary.Available {
		return report, nil
	}

	bindings := map[string]domain.SandboxRuntimeBinding{}
	if s.store != nil {
		if bmap, err := s.store.ListSandboxRuntimeBindings(ctx); err == nil {
			bindings = bmap
		}
	}

	// 回填组织名称、slug 与脱敏后的容器作用/实时生命周期描述
	metrics := snap.containers
	for i := range metrics {
		if org, ok := orgMap[metrics[i].OrganizationID]; ok {
			metrics[i].OrganizationName = org.Name
			metrics[i].OrganizationSlug = org.Slug
		}
		sbxID := snap.sandboxIDs[metrics[i].ID]
		var binding *domain.SandboxRuntimeBinding
		if sbxID != "" {
			if b, ok := bindings[sbxID]; ok {
				cp := b
				binding = &cp
			}
		}
		s.enrichContainerPurpose(&metrics[i], binding)
	}
	report.Containers = metrics

	// 按组织维度聚合资源占用与活跃沙箱配额水位。
	orgAgg := make(map[string]*domain.OrgResourceSummary)
	for _, o := range orgMap {
		orgAgg[o.ID] = &domain.OrgResourceSummary{
			OrganizationID:     o.ID,
			OrganizationName:   o.Name,
			OrganizationSlug:   o.Slug,
			OrganizationStatus: o.Status,
			MaxActiveSandboxes: o.MaxActiveSandboxes,
			VolumeCount:        snap.orgVolumeCounts[o.ID],
		}
	}
	for _, m := range metrics {
		if m.OrganizationID == "" {
			continue
		}
		agg, ok := orgAgg[m.OrganizationID]
		if !ok {
			agg = &domain.OrgResourceSummary{
				OrganizationID:     m.OrganizationID,
				OrganizationName:   firstNonEmpty(m.OrganizationName, m.OrganizationID),
				OrganizationSlug:   m.OrganizationSlug,
				OrganizationStatus: "unknown",
				VolumeCount:        snap.orgVolumeCounts[m.OrganizationID],
			}
			orgAgg[m.OrganizationID] = agg
		}
		agg.TotalContainers++
		isRunning := strings.EqualFold(m.State, "running")
		switch m.Category {
		case "sandbox":
			if isRunning {
				agg.RunningSandboxes++
			} else {
				agg.StoppedSandboxes++
			}
		case "managed_storage":
			agg.ManagedStorageCount++
		case "deployed_app":
			agg.DeployedAppCount++
		}
		if isRunning {
			agg.TotalCPUPercent = round2(agg.TotalCPUPercent + m.CPUPercent)
			agg.TotalMemoryUsedBytes += m.MemoryUsedBytes
			agg.TotalMemoryLimitBytes += m.MemoryLimitBytes
		}
	}

	summaries := make([]domain.OrgResourceSummary, 0, len(orgAgg))
	for _, v := range orgAgg {
		summaries = append(summaries, *v)
	}
	slices.SortFunc(summaries, func(a, b domain.OrgResourceSummary) int {
		if a.TotalMemoryUsedBytes != b.TotalMemoryUsedBytes {
			if a.TotalMemoryUsedBytes > b.TotalMemoryUsedBytes {
				return -1
			}
			return 1
		}
		if a.TotalCPUPercent != b.TotalCPUPercent {
			if a.TotalCPUPercent > b.TotalCPUPercent {
				return -1
			}
			return 1
		}
		if a.RunningSandboxes != b.RunningSandboxes {
			if a.RunningSandboxes > b.RunningSandboxes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.OrganizationName, b.OrganizationName)
	})
	report.OrgSummaries = summaries
	return report, nil
}

// ContainerAction 对 Pine 受管容器执行安全运维操作（stop / remove），严格保护非受管容器、平台组件与托管存储持久化容器。
func (s *Service) ContainerAction(ctx context.Context, containerID, action string) (domain.ContainerMetric, error) {
	containerID = strings.TrimSpace(containerID)
	action = strings.ToLower(strings.TrimSpace(action))
	if containerID == "" {
		return domain.ContainerMetric{}, apperr.Validation("容器 ID 不能为空", map[string]string{"id": "必填"})
	}
	if action != "stop" && action != "remove" {
		return domain.ContainerMetric{}, apperr.Validation("仅支持 stop 或 remove 操作", map[string]string{"action": "非法操作"})
	}

	cli, err := s.getDockerClient(ctx)
	if err != nil {
		return domain.ContainerMetric{}, apperr.New(http.StatusServiceUnavailable, "DOCKER_UNAVAILABLE", "无法连接容器引擎: "+err.Error())
	}

	info, err := cli.ContainerInspect(ctx, containerID)
	if err != nil {
		return domain.ContainerMetric{}, apperr.NotFound("目标容器不存在或已销毁")
	}

	labels := map[string]string{}
	if info.Config != nil && info.Config.Labels != nil {
		labels = info.Config.Labels
	}
	name := strings.TrimPrefix(info.Name, "/")
	category, inScope := s.classifyPineContainer(info.ID, name, labels)
	managed := strings.EqualFold(labels["pine.managed"], "true")
	orgID := strings.TrimSpace(labels["pine.organization_id"])
	if !inScope {
		// 兼容历史由 AI 自主部署拉起、未打 pine.managed 标签但已注册在平台托管路由表中的应用容器。
		if routeOrg, ok := s.matchInspectHostedAppRoute(ctx, info); ok {
			category = "deployed_app"
			inScope = true
			managed = true
			if orgID == "" {
				orgID = routeOrg
			}
		}
	}

	if !inScope || !managed {
		return domain.ContainerMetric{}, apperr.Forbidden("禁止操作非 Pine 平台受管容器")
	}
	if category == "platform" {
		return domain.ContainerMetric{}, apperr.Forbidden("禁止通过控制台停止或删除平台核心组件容器")
	}
	if action == "remove" && category == "managed_storage" {
		return domain.ContainerMetric{}, apperr.Forbidden("禁止直接删除项目托管存储容器，请先停止或在项目存储页规范清理")
	}

	timeout := 10
	switch action {
	case "stop":
		if err := cli.ContainerStop(ctx, info.ID, container.StopOptions{Timeout: &timeout}); err != nil {
			return domain.ContainerMetric{}, fmt.Errorf("停止容器 %s 失败: %w", name, err)
		}
	case "remove":
		if err := cli.ContainerRemove(ctx, info.ID, container.RemoveOptions{Force: true, RemoveVolumes: false}); err != nil {
			return domain.ContainerMetric{}, fmt.Errorf("删除容器 %s 失败: %w", name, err)
		}
	}

	return domain.ContainerMetric{
		ID:             info.ID,
		ShortID:        shortContainerID(info.ID),
		Name:           name,
		Category:       category,
		Managed:        managed,
		OrganizationID: orgID,
	}, nil
}

// Cleanup 执行平台级安全资源清理（exited_sandboxes：清理已退出的沙箱容器；dangling_images：清理悬空镜像）。
func (s *Service) Cleanup(ctx context.Context, action string) (domain.ServerCleanupResult, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	cli, err := s.getDockerClient(ctx)
	if err != nil {
		return domain.ServerCleanupResult{}, apperr.New(http.StatusServiceUnavailable, "DOCKER_UNAVAILABLE", "无法连接容器引擎: "+err.Error())
	}

	switch action {
	case "exited_sandboxes":
		args := filters.NewArgs(
			filters.Arg("label", "pine.managed=true"),
			filters.Arg("label", "pine.sandbox=true"),
		)
		list, err := cli.ContainerList(ctx, container.ListOptions{All: true, Filters: args})
		if err != nil {
			return domain.ServerCleanupResult{}, fmt.Errorf("列出沙箱容器失败: %w", err)
		}
		removed := make([]string, 0)
		for _, c := range list {
			if strings.EqualFold(c.State, "running") {
				continue
			}
			if rerr := cli.ContainerRemove(ctx, c.ID, container.RemoveOptions{Force: true, RemoveVolumes: false}); rerr == nil {
				name := shortContainerID(c.ID)
				if len(c.Names) > 0 {
					name = strings.TrimPrefix(c.Names[0], "/")
				}
				removed = append(removed, name)
			}
		}
		return domain.ServerCleanupResult{
			Action:           action,
			RemovedCount:     len(removed),
			RemovedResources: removed,
		}, nil

	case "dangling_images":
		rep, err := cli.ImagesPrune(ctx, filters.NewArgs(filters.Arg("dangling", "true")))
		if err != nil {
			return domain.ServerCleanupResult{}, fmt.Errorf("清理悬空镜像失败: %w", err)
		}
		removed := make([]string, 0, len(rep.ImagesDeleted))
		for _, item := range rep.ImagesDeleted {
			if item.Deleted != "" {
				removed = append(removed, item.Deleted)
			} else if item.Untagged != "" {
				removed = append(removed, item.Untagged)
			}
		}
		return domain.ServerCleanupResult{
			Action:           action,
			RemovedCount:     len(removed),
			ReclaimedBytes:   rep.SpaceReclaimed,
			RemovedResources: removed,
		}, nil

	default:
		return domain.ServerCleanupResult{}, apperr.Validation("不支持的清理动作，仅支持 exited_sandboxes / dangling_images", map[string]string{"action": "非法动作"})
	}
}

// EncryptWebhook 使用 AES-256-GCM 加密告警 Webhook 地址并生成脱敏展示串。
func (s *Service) EncryptWebhook(rawURL string) (ciphertext, nonce []byte, masked string, err error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, nil, "", nil
	}
	u, perr := url.Parse(trimmed)
	if perr != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(u.Host) == "" {
		return nil, nil, "", apperr.Validation("Webhook 地址必须是合法的 http(s) URL", map[string]string{"webhook_url": "格式无效"})
	}
	if s.cipher == nil {
		return nil, nil, "", fmt.Errorf("服务端主加密器未初始化")
	}
	ct, nc, cerr := s.cipher.EncryptSecret(trimmed)
	if cerr != nil {
		return nil, nil, "", cerr
	}
	masked = maskWebhookURL(u)
	return ct, nc, masked, nil
}

type managedDockerSnapshot struct {
	summary         domain.DockerSummarySnapshot
	containers      []domain.ContainerMetric
	selfContainer   *domain.ContainerMetric
	orgVolumeCounts map[string]int
	sandboxIDs      map[string]string
}

// collectManagedDockerSnapshot 仅采集 Pine 平台核心组件与 pine.managed=true 受管容器；
// includeInventory 为 false 时跳过镜像与数据卷列表查询（供后台 30 秒轻量采样使用）。
func (s *Service) collectManagedDockerSnapshot(ctx context.Context, includeInventory bool) managedDockerSnapshot {
	snap := managedDockerSnapshot{
		containers:      []domain.ContainerMetric{},
		orgVolumeCounts: map[string]int{},
		sandboxIDs:      map[string]string{},
	}

	cli, err := s.getDockerClient(ctx)
	if err != nil {
		snap.summary = domain.DockerSummarySnapshot{Available: false, Error: err.Error()}
		return snap
	}

	sum := domain.DockerSummarySnapshot{Available: true}
	if info, ierr := cli.Info(ctx); ierr == nil {
		sum.ServerVersion = info.ServerVersion
		sum.StorageDriver = info.Driver
		sum.EngineCPUs = info.NCPU
		if info.MemTotal > 0 {
			sum.EngineMemTotalBytes = uint64(info.MemTotal)
		}
	}

	rawList, err := cli.ContainerList(ctx, container.ListOptions{All: true})
	if err != nil {
		sum.Available = false
		sum.Error = fmt.Sprintf("列出容器失败: %v", err)
		snap.summary = sum
		return snap
	}

	// 读取平台已注册动态托管应用路由端口，精准认领历史未打标签的已发布应用容器（不扩大至宿主机无关容器）。
	routeMatchers := s.loadHostedAppRouteMatchers(ctx)

	// 严格过滤，只保留 Pine 平台自身、pine.managed=true 受管容器以及命中托管路由表的已发布应用容器。
	scoped := make([]container.Summary, 0, len(rawList))
	categories := make([]string, 0, len(rawList))
	overrideOrgs := make([]string, 0, len(rawList))
	overrideManaged := make([]bool, 0, len(rawList))
	for _, c := range rawList {
		name := shortContainerID(c.ID)
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		cat, ok := s.classifyPineContainer(c.ID, name, c.Labels)
		matchedOrg := ""
		forceManaged := false
		if !ok {
			if orgID, matched := routeMatchers.matchSummary(c); matched {
				cat = "deployed_app"
				ok = true
				matchedOrg = orgID
				forceManaged = true
			}
		}
		if !ok {
			continue
		}
		scoped = append(scoped, c)
		categories = append(categories, cat)
		overrideOrgs = append(overrideOrgs, matchedOrg)
		overrideManaged = append(overrideManaged, forceManaged)
		if sid := strings.TrimSpace(c.Labels["pine.sandbox_id"]); sid != "" {
			snap.sandboxIDs[c.ID] = sid
		}
	}

	metrics := make([]domain.ContainerMetric, len(scoped))
	sem := make(chan struct{}, maxStatsWorkers)
	var wg sync.WaitGroup
	for i, c := range scoped {
		idx := i
		ctr := c
		cat := categories[i]
		ovOrg := overrideOrgs[i]
		ovManaged := overrideManaged[i]
		wg.Go(func() {
			m := buildContainerBaseMetric(ctr, cat, ovOrg, ovManaged)
			if strings.EqualFold(ctr.State, "running") {
				sem <- struct{}{}
				populateContainerStats(ctx, cli, ctr.ID, &m)
				<-sem
			}
			metrics[idx] = m
		})
	}
	wg.Wait()

	// 聚合受管工作负载实时指标与自身容器识别。
	var rawCPUSum float64
	var memSum uint64
	for i := range metrics {
		m := metrics[i]
		sum.ContainersTotal++
		running := strings.EqualFold(m.State, "running")
		if running {
			sum.ContainersRunning++
			rawCPUSum += m.CPUPercent
			memSum += m.MemoryUsedBytes
		} else {
			sum.ContainersStopped++
		}
		switch m.Category {
		case "platform":
			if running {
				sum.PlatformRunning++
			}
		case "sandbox":
			if running {
				sum.SandboxesRunning++
			} else {
				sum.SandboxesStopped++
			}
		case "managed_storage":
			if running {
				sum.ManagedStorageRunning++
			}
		case "deployed_app":
			if running {
				sum.DeployedAppsRunning++
			}
		}
		if s.isSelfContainer(m.ID) {
			cp := m
			snap.selfContainer = &cp
		}
	}

	engineCPUs := float64(max(1, sum.EngineCPUs))
	sum.WorkloadCPUPercent = round2(clamp(rawCPUSum/engineCPUs, 0, 100))
	sum.WorkloadMemoryBytes = memSum
	if sum.EngineMemTotalBytes > 0 {
		sum.WorkloadMemoryPercent = round2(clamp(float64(memSum)/float64(sum.EngineMemTotalBytes)*100, 0, 100))
	}

	if includeInventory {
		if imgs, ierr := cli.ImageList(ctx, imagetypes.ListOptions{All: false}); ierr == nil {
			for _, img := range imgs {
				isDangling := len(img.RepoTags) == 0 || (len(img.RepoTags) == 1 && img.RepoTags[0] == "<none>:<none>")
				if isDangling {
					sum.DanglingImagesCount++
					continue
				}
				if isPineManagedImage(img.RepoTags) {
					sum.ManagedImagesCount++
					sum.ManagedImagesBytes += img.Size
				}
			}
		}
		if vols, verr := cli.VolumeList(ctx, volume.ListOptions{}); verr == nil {
			for _, v := range vols.Volumes {
				if v == nil {
					continue
				}
				if isPineManagedVolume(v) {
					sum.ManagedVolumesCount++
					if oid := strings.TrimSpace(v.Labels["pine.organization_id"]); oid != "" {
						snap.orgVolumeCounts[oid]++
					}
				}
			}
		}
	}

	// 运行中优先，再按 CPU、内存倒序。
	slices.SortFunc(metrics, func(a, b domain.ContainerMetric) int {
		aRun := strings.EqualFold(a.State, "running")
		bRun := strings.EqualFold(b.State, "running")
		if aRun != bRun {
			if aRun {
				return -1
			}
			return 1
		}
		if a.CPUPercent != b.CPUPercent {
			if a.CPUPercent > b.CPUPercent {
				return -1
			}
			return 1
		}
		if a.MemoryUsedBytes != b.MemoryUsedBytes {
			if a.MemoryUsedBytes > b.MemoryUsedBytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})

	snap.summary = sum
	snap.containers = metrics
	return snap
}

func (s *Service) mergeSelfIntoDockerSummary(sum *domain.DockerSummarySnapshot, rt domain.ProcessRuntimeSnapshot, selfCountedInDocker bool) {
	if selfCountedInDocker {
		return
	}
	// Pine 以本地进程模式运行时（未作为 Docker 容器运行），把控制面自身进程资源并入平台总负载参考。
	engineCPUs := float64(max(1, sum.EngineCPUs))
	if sum.EngineCPUs <= 0 {
		engineCPUs = float64(max(1, runtime.NumCPU()))
	}
	sum.WorkloadCPUPercent = round2(clamp(sum.WorkloadCPUPercent+rt.SelfCPUPercent/engineCPUs, 0, 100))
	sum.WorkloadMemoryBytes += rt.SelfMemoryBytes
	if sum.EngineMemTotalBytes > 0 {
		sum.WorkloadMemoryPercent = round2(clamp(float64(sum.WorkloadMemoryBytes)/float64(sum.EngineMemTotalBytes)*100, 0, 100))
	}
}

func (s *Service) collectSample(ctx context.Context) domain.ServerMetricSample {
	now := timeutil.Now()
	sample := domain.ServerMetricSample{
		CollectedAt: now,
	}

	// 仅读取 PINE_DATA_DIR 所在单一数据卷的容量。
	dataRoot := storage.Root(ctx)
	if du, err := disk.UsageWithContext(ctx, dataRoot); err == nil && du != nil {
		sample.DiskUsedBytes = du.Used
		sample.DiskTotalBytes = du.Total
		sample.DiskPercent = round2(du.UsedPercent)
	}

	// 后台轻量采样跳过镜像/卷枚举，只采集 Pine 受管容器状态与资源消耗。
	snap := s.collectManagedDockerSnapshot(ctx, false)
	rt := s.collectProcessRuntime(ctx, snap.selfContainer)
	s.mergeSelfIntoDockerSummary(&snap.summary, rt, snap.selfContainer != nil)

	sample.CPUPercent = snap.summary.WorkloadCPUPercent
	sample.MemoryUsedBytes = snap.summary.WorkloadMemoryBytes
	sample.MemoryTotalBytes = snap.summary.EngineMemTotalBytes
	sample.MemoryPercent = snap.summary.WorkloadMemoryPercent
	sample.ContainersRunning = snap.summary.ContainersRunning
	sample.ContainersTotal = snap.summary.ContainersTotal
	sample.SandboxesRunning = snap.summary.SandboxesRunning
	sample.GoGoroutines = rt.Goroutines
	sample.GoHeapBytes = rt.HeapAllocBytes
	sample.SelfCPUPercent = rt.SelfCPUPercent
	sample.SelfMemoryBytes = rt.SelfMemoryBytes

	if s.store != nil {
		if dbSnap, err := s.store.GetDatabaseRuntimeSnapshot(ctx); err == nil {
			sample.DBSizeBytes = dbSnap.SizeBytes
			sample.DBConnections = dbSnap.TotalConnections
		}
	}
	return sample
}

func (s *Service) collectAndEvaluate(parentCtx context.Context) {
	ctx, cancel := context.WithTimeout(parentCtx, 15*time.Second)
	defer cancel()

	sample := s.collectSample(ctx)
	if err := s.store.InsertServerMetricSample(ctx, sample); err != nil {
		s.logger.WarnContext(ctx, "写入资源监控采样失败", "error", err)
	}

	s.evaluateAlerts(ctx, sample)
}

func (s *Service) evaluateAlerts(ctx context.Context, sample domain.ServerMetricSample) {
	rules, err := s.store.ListServerAlertRules(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "读取资源告警规则失败", "error", err)
		return
	}
	now := timeutil.Now()

	for _, rule := range rules {
		if !rule.Enabled {
			s.clearBreach(rule.ID)
			continue
		}
		currentVal, unit, ok := extractSampleMetricValue(sample, rule.Metric)
		if !ok {
			continue
		}

		openEv, err := s.store.GetOpenServerAlertByRule(ctx, rule.ID)
		if err != nil {
			s.logger.WarnContext(ctx, "查询活跃资源告警失败", "rule_id", rule.ID, "error", err)
			continue
		}

		if currentVal >= rule.Threshold {
			firstSeen := s.markBreach(rule.ID, now)
			if now.Sub(firstSeen) < time.Duration(rule.DurationSeconds)*time.Second {
				continue
			}
			summary := fmt.Sprintf("%s 当前值 %.1f%s 已达到或超过阈值 %.1f%s",
				metricDisplayName(rule.Metric), currentVal, unit, rule.Threshold, unit)

			if openEv == nil {
				ev, cerr := s.store.CreateServerAlertEvent(ctx, domain.ServerAlertEvent{
					RuleID:       rule.ID,
					RuleName:     rule.Name,
					Metric:       rule.Metric,
					Severity:     rule.Severity,
					Status:       "firing",
					CurrentValue: round2(currentVal),
					Threshold:    rule.Threshold,
					Summary:      summary,
					FiredAt:      now,
					NotifiedAt:   &now,
				})
				if cerr != nil {
					s.logger.WarnContext(ctx, "创建资源告警事件失败", "rule_id", rule.ID, "error", cerr)
					continue
				}
				s.dispatchAlertNotification(ctx, rule, *ev, false)
				continue
			}

			var notifiedAt *time.Time
			cooldown := time.Duration(max(1, rule.CooldownMinutes)) * time.Minute
			if openEv.NotifiedAt == nil || now.Sub(*openEv.NotifiedAt) >= cooldown {
				notifiedAt = &now
				openEv.CurrentValue = round2(currentVal)
				openEv.Summary = summary
				s.dispatchAlertNotification(ctx, rule, *openEv, false)
			}
			_ = s.store.UpdateServerAlertEvent(ctx, openEv.ID, round2(currentVal), summary, notifiedAt)
			continue
		}

		s.clearBreach(rule.ID)
		if openEv != nil {
			summary := fmt.Sprintf("%s 已恢复正常，当前值 %.1f%s（阈值 %.1f%s）",
				metricDisplayName(rule.Metric), currentVal, unit, rule.Threshold, unit)
			if rerr := s.store.ResolveServerAlertEvent(ctx, openEv.ID, now, summary); rerr != nil {
				s.logger.WarnContext(ctx, "自动恢复资源告警事件失败", "event_id", openEv.ID, "error", rerr)
				continue
			}
			openEv.Status = "resolved"
			openEv.CurrentValue = round2(currentVal)
			openEv.Summary = summary
			openEv.ResolvedAt = &now
			s.dispatchAlertNotification(ctx, rule, *openEv, true)
		}
	}
}

func (s *Service) markBreach(ruleID string, now time.Time) time.Time {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if t, ok := s.breachSince[ruleID]; ok {
		return t
	}
	s.breachSince[ruleID] = now
	return now
}

func (s *Service) clearBreach(ruleID string) {
	s.alertMu.Lock()
	delete(s.breachSince, ruleID)
	s.alertMu.Unlock()
}

func (s *Service) dispatchAlertNotification(ctx context.Context, rule domain.ServerAlertRule, ev domain.ServerAlertEvent, resolved bool) {
	stateLabel := "告警触发"
	if resolved {
		stateLabel = "告警恢复"
	}
	subject := fmt.Sprintf("[Pine 资源监控][%s] %s", stateLabel, rule.Name)
	body := fmt.Sprintf("规则：%s\n级别：%s\n状态：%s\n详情：%s\n时间：%s\n控制台：%s/admin/monitor/alerts",
		rule.Name, rule.Severity, stateLabel, ev.Summary, time.Now().Format(time.RFC3339), s.cfg.PublicBaseURL)

	if rule.NotifyEmail && s.mailer != nil {
		if emails, err := s.store.ListSystemAdminEmails(ctx); err == nil {
			for _, addr := range emails {
				to := addr
				go func() {
					mCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					if err := s.mailer.Send(mCtx, mail.Message{To: to, Subject: subject, Text: body}); err != nil {
						s.logger.Warn("发送资源告警邮件失败", "to", to, "error", err)
					}
				}()
			}
		}
	}

	if len(rule.WebhookCiphertext) > 0 && len(rule.WebhookNonce) > 0 && s.cipher != nil {
		rawURL, err := s.cipher.DecryptSecret(rule.WebhookCiphertext, rule.WebhookNonce)
		if err != nil {
			s.logger.WarnContext(ctx, "解密告警 Webhook 失败", "rule_id", rule.ID, "error", err)
			return
		}
		go func() {
			wCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			payload, _ := json.Marshal(map[string]any{
				"event":         "server_resource_alert",
				"status":        ev.Status,
				"severity":      ev.Severity,
				"rule_name":     rule.Name,
				"metric":        ev.Metric,
				"current_value": ev.CurrentValue,
				"threshold":     ev.Threshold,
				"summary":       ev.Summary,
				"text":          subject + "\n" + body,
				"msg_type":      "text",
				"content":       map[string]string{"text": subject + "\n" + body},
			})
			req, rerr := http.NewRequestWithContext(wCtx, http.MethodPost, rawURL, bytes.NewReader(payload))
			if rerr != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, derr := s.httpClient.Do(req)
			if derr != nil {
				s.logger.Warn("推送资源告警 Webhook 失败", "rule_id", rule.ID, "error", derr)
				return
			}
			_ = resp.Body.Close()
		}()
	}
}

func (s *Service) getDockerClient(ctx context.Context) (*client.Client, error) {
	s.dockerMu.Lock()
	defer s.dockerMu.Unlock()
	if s.dockerCli == nil {
		cli, err := client.NewClientWithOpts(client.FromEnv, client.WithAPIVersionNegotiation())
		if err != nil {
			return nil, fmt.Errorf("初始化 Docker SDK 失败: %w", err)
		}
		s.dockerCli = cli
	}
	pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := s.dockerCli.Ping(pingCtx); err != nil {
		return nil, fmt.Errorf("容器引擎不可达: %w", err)
	}
	return s.dockerCli, nil
}

func (s *Service) collectProcessRuntime(ctx context.Context, selfContainer *domain.ContainerMetric) domain.ProcessRuntimeSnapshot {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rt := domain.ProcessRuntimeSnapshot{
		Version:        s.cfg.Version,
		Mode:           s.cfg.Mode,
		InContainer:    s.inContainer || selfContainer != nil,
		GoVersion:      runtime.Version(),
		Goroutines:     runtime.NumGoroutine(),
		HeapAllocBytes: ms.HeapAlloc,
		HeapSysBytes:   ms.HeapSys,
		NumGC:          ms.NumGC,
		ProcessUptimeS: int64(time.Since(s.startedAt).Seconds()),
		DataDir:        storage.Root(ctx),
	}
	if selfContainer != nil {
		rt.ContainerID = selfContainer.ShortID
		rt.ContainerName = selfContainer.Name
		rt.SelfCPUPercent = selfContainer.CPUPercent
		rt.SelfMemoryBytes = selfContainer.MemoryUsedBytes
		rt.SelfMemoryLimit = selfContainer.MemoryLimitBytes
		return rt
	}
	rt.SelfCPUPercent, rt.SelfMemoryBytes = s.sampleSelfProcess(ctx)
	return rt
}

// sampleSelfProcess 采用非阻塞差分采样读取 Pine 自身进程 CPU 与 RSS 内存，避免短窗抖动与接口阻塞。
func (s *Service) sampleSelfProcess(ctx context.Context) (cpuPct float64, memRSS uint64) {
	s.selfProcMu.Lock()
	defer s.selfProcMu.Unlock()
	if s.selfProc == nil {
		return 0, 0
	}
	if mi, err := s.selfProc.MemoryInfoWithContext(ctx); err == nil && mi != nil {
		memRSS = mi.RSS
	}
	// 距离上次采样不足 1 秒时复用上次平滑结果，防止高频刷新导致极短窗口 CPU 抖动。
	if !s.lastSelfCPUAt.IsZero() && time.Since(s.lastSelfCPUAt) < time.Second {
		return s.lastSelfCPU, memRSS
	}
	if pct, err := s.selfProc.PercentWithContext(ctx, 0); err == nil && !math.IsNaN(pct) && !math.IsInf(pct, 0) {
		s.lastSelfCPU = round2(max(0, pct))
		s.lastSelfCPUAt = time.Now()
	}
	return s.lastSelfCPU, memRSS
}

func (s *Service) collectDataDirs(ctx context.Context) []domain.DataDirUsage {
	s.dirMu.Lock()
	if !s.lastDirAt.IsZero() && time.Since(s.lastDirAt) < dataDirCacheTTL && len(s.lastDirCache) > 0 {
		cached := slices.Clone(s.lastDirCache)
		s.dirMu.Unlock()
		return cached
	}
	s.dirMu.Unlock()

	root := storage.Root(ctx)
	targets := []struct {
		name  string
		label string
		path  string
	}{
		{"repositories", "托管代码仓库", storage.RepositoriesDir()},
		{"live-apps", "已发布静态应用", storage.LiveAppsDir()},
		{"artifacts", "验收截图与产物", storage.ArtifactsDir()},
		{"exports", "项目导出归档", storage.ExportsDir()},
		{"work", "临时检出与发布工作区", storage.WorkDir()},
	}

	out := make([]domain.DataDirUsage, 0, len(targets))
	for _, t := range targets {
		sizeBytes, fileCount := measureDirSize(ctx, t.path)
		out = append(out, domain.DataDirUsage{
			Name:      t.name,
			Label:     t.label,
			Path:      t.path,
			SizeBytes: sizeBytes,
			FileCount: fileCount,
		})
	}
	if len(out) == 0 {
		out = append(out, domain.DataDirUsage{Name: "root", Label: "数据根目录", Path: root})
	}

	s.dirMu.Lock()
	s.lastDirAt = time.Now()
	s.lastDirCache = slices.Clone(out)
	s.dirMu.Unlock()
	return out
}

func (s *Service) isSelfContainer(containerID string) bool {
	if !s.inContainer || s.selfHostToken == "" {
		return false
	}
	cid := strings.ToLower(strings.TrimSpace(containerID))
	return cid != "" && (cid == s.selfHostToken || strings.HasPrefix(cid, s.selfHostToken))
}

// classifyPineContainer 判定容器是否属于 Pine 平台管辖边界，并返回分类（sandbox / managed_storage / deployed_app / platform）。
// 宿主机上与 Pine 无关的其他业务容器直接返回 false，绝不采集与暴露。
func (s *Service) classifyPineContainer(containerID, name string, labels map[string]string) (string, bool) {
	if s.isSelfContainer(containerID) {
		return "platform", true
	}
	if strings.EqualFold(labels["pine.managed"], "true") {
		if strings.EqualFold(labels["pine.sandbox"], "true") {
			return "sandbox", true
		}
		if strings.EqualFold(labels["pine.deploy"], "true") {
			return "deployed_app", true
		}
		if strings.TrimSpace(labels["pine.engine"]) != "" || strings.HasPrefix(name, "pine-svc-") {
			return "managed_storage", true
		}
		return "platform", true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	composeProj := strings.ToLower(strings.TrimSpace(labels["com.docker.compose.project"]))
	composeSvc := strings.ToLower(strings.TrimSpace(labels["com.docker.compose.service"]))
	if composeProj == "pine" || composeProj == "deploy" && (composeSvc == "pine" || composeSvc == "postgres") {
		return "platform", true
	}
	if lower == "pine" || strings.HasPrefix(lower, "pine-postgres") || strings.HasPrefix(lower, "pine_postgres") {
		return "platform", true
	}
	return "", false
}

func buildContainerBaseMetric(c container.Summary, category, overrideOrgID string, forceManaged bool) domain.ContainerMetric {
	name := shortContainerID(c.ID)
	if len(c.Names) > 0 {
		name = strings.TrimPrefix(c.Names[0], "/")
	}
	managed := forceManaged || strings.EqualFold(c.Labels["pine.managed"], "true")
	orgID := strings.TrimSpace(c.Labels["pine.organization_id"])
	if orgID == "" {
		orgID = strings.TrimSpace(overrideOrgID)
	}
	isRunning := strings.EqualFold(c.State, "running")
	canStop := managed && isRunning && category != "platform"
	canRemove := managed && category != "platform" && category != "managed_storage"

	return domain.ContainerMetric{
		ID:             c.ID,
		ShortID:        shortContainerID(c.ID),
		Name:           name,
		Image:          c.Image,
		State:          c.State,
		Status:         c.Status,
		Category:       category,
		Managed:        managed,
		OrganizationID: orgID,
		Engine:         strings.TrimSpace(c.Labels["pine.engine"]),
		CreatedAt:      timeutil.InLocal(time.Unix(c.Created, 0)),
		CanStop:        canStop,
		CanRemove:      canRemove,
	}
}

func populateContainerStats(ctx context.Context, cli *client.Client, id string, out *domain.ContainerMetric) {
	statCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := cli.ContainerStatsOneShot(statCtx, id)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()

	var stats container.StatsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&stats); err != nil {
		return
	}

	out.CPUPercent = round2(calculateDockerCPUPercent(stats))

	memUsed := stats.MemoryStats.Usage
	// 扣除可回收文件页缓存（兼容 cgroup v1 cache 与 cgroup v2 inactive_file），贴近真实工作集内存。
	if cache, ok := stats.MemoryStats.Stats["inactive_file"]; ok && memUsed > cache {
		memUsed -= cache
	} else if cache, ok := stats.MemoryStats.Stats["cache"]; ok && memUsed > cache {
		memUsed -= cache
	}
	out.MemoryUsedBytes = memUsed
	out.MemoryLimitBytes = stats.MemoryStats.Limit
	if stats.MemoryStats.Limit > 0 {
		out.MemoryPercent = round2(float64(memUsed) / float64(stats.MemoryStats.Limit) * 100)
	}

	for _, nw := range stats.Networks {
		out.NetRxBytes += nw.RxBytes
		out.NetTxBytes += nw.TxBytes
	}
	for _, blk := range stats.BlkioStats.IoServiceBytesRecursive {
		switch strings.ToLower(blk.Op) {
		case "read":
			out.BlockReadBytes += blk.Value
		case "write":
			out.BlockWriteBytes += blk.Value
		}
	}
	out.PIDs = stats.PidsStats.Current
}

func calculateDockerCPUPercent(stats container.StatsResponse) float64 {
	cpuDelta := float64(stats.CPUStats.CPUUsage.TotalUsage) - float64(stats.PreCPUStats.CPUUsage.TotalUsage)
	sysDelta := float64(stats.CPUStats.SystemUsage) - float64(stats.PreCPUStats.SystemUsage)
	if cpuDelta <= 0 || sysDelta <= 0 {
		return 0
	}
	onlineCPUs := float64(stats.CPUStats.OnlineCPUs)
	if onlineCPUs == 0 {
		onlineCPUs = float64(len(stats.CPUStats.CPUUsage.PercpuUsage))
	}
	if onlineCPUs == 0 {
		onlineCPUs = 1
	}
	return (cpuDelta / sysDelta) * onlineCPUs * 100.0
}

func isPineManagedImage(repoTags []string) bool {
	for _, tag := range repoTags {
		lower := strings.ToLower(strings.TrimSpace(tag))
		if strings.HasPrefix(lower, "pine-sbx/") || strings.HasPrefix(lower, "pine/") || strings.HasPrefix(lower, "deploy-pine:") {
			return true
		}
	}
	return false
}

func isPineManagedVolume(v *volume.Volume) bool {
	if v == nil {
		return false
	}
	if strings.EqualFold(v.Labels["pine.managed"], "true") {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(v.Name))
	return strings.HasPrefix(lower, "pine-") || strings.HasPrefix(lower, "pine_") || strings.HasSuffix(lower, "_pinedata") || strings.HasSuffix(lower, "_pgdata")
}

func detectInContainer() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if raw, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		text := strings.ToLower(string(raw))
		return strings.Contains(text, "docker") || strings.Contains(text, "containerd") || strings.Contains(text, "kubepods")
	}
	return false
}

func measureDirSize(ctx context.Context, dir string) (uint64, int64) {
	var total uint64
	var files int64
	visited := 0
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		visited++
		if visited > maxWalkEntries {
			return filepath.SkipAll
		}
		if d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += uint64(max(0, info.Size()))
			files++
		}
		return nil
	})
	return total, files
}

func extractSampleMetricValue(sample domain.ServerMetricSample, metric string) (float64, string, bool) {
	switch metric {
	case "cpu_percent":
		return sample.CPUPercent, "%", true
	case "memory_percent":
		return sample.MemoryPercent, "%", true
	case "disk_percent":
		return sample.DiskPercent, "%", true
	case "sandboxes_running":
		return float64(sample.SandboxesRunning), " 个", true
	case "containers_running":
		return float64(sample.ContainersRunning), " 个", true
	default:
		return 0, "", false
	}
}

func metricDisplayName(metric string) string {
	switch metric {
	case "cpu_percent":
		return "受管工作负载 CPU 占比"
	case "memory_percent":
		return "受管工作负载内存占比"
	case "disk_percent":
		return "平台数据卷使用率"
	case "sandboxes_running":
		return "运行中 AI 沙箱数"
	case "containers_running":
		return "运行中受管容器数"
	default:
		return metric
	}
}

func maskWebhookURL(u *url.URL) string {
	pathSeg := u.Path
	if len(pathSeg) > 16 {
		pathSeg = pathSeg[:12] + "/***"
	} else if pathSeg != "" && pathSeg != "/" {
		pathSeg = "/***"
	}
	return u.Scheme + "://" + u.Host + pathSeg
}

func shortContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

// enrichContainerPurpose 在严守多租户隐私边界的前提下，为每个受管/平台容器推导易读的角色用途与实时生命周期状态。
func (s *Service) enrichContainerPurpose(m *domain.ContainerMetric, binding *domain.SandboxRuntimeBinding) {
	running := strings.EqualFold(m.State, "running")
	lowerName := strings.ToLower(m.Name)
	lowerImg := strings.ToLower(m.Image)

	switch m.Category {
	case "platform":
		m.LifecycleState = "core"
		switch {
		case strings.Contains(lowerName, "postgres") || strings.HasPrefix(lowerImg, "postgres:"):
			m.RoleTitle = "Pine 平台主数据库"
			m.RoleDescription = "存储平台组织、账号、任务队列与监控数据，核心依赖不可停止"
		case s.isSelfContainer(m.ID) || lowerName == "pine" || strings.HasSuffix(lowerName, "-pine-1"):
			m.RoleTitle = "Pine 控制面服务"
			m.RoleDescription = "承载控制面 API、任务调度与预览反向代理，核心服务不可停止"
		default:
			m.RoleTitle = "Pine 平台核心组件"
			m.RoleDescription = "支撑平台基础运行，受保护不可直接停止或删除"
		}

	case "managed_storage":
		m.LifecycleState = "persistent"
		engineLabel := storageEngineLabel(m.Engine, lowerImg)
		m.RoleTitle = "项目托管 " + engineLabel
		if running {
			m.RoleDescription = "为租户项目提供持久化数据存储，挂载独立数据卷（禁止直接删除）"
		} else {
			m.RoleDescription = "已停止的项目持久化存储实例，数据卷仍保留"
		}

	case "deployed_app":
		envLabel := inferDeployEnvLabel(lowerName)
		if envLabel != "" {
			m.RoleTitle = "租户托管应用（" + envLabel + "）"
		} else {
			m.RoleTitle = "租户托管应用"
		}
		if running {
			m.LifecycleState = "serving"
			m.RoleDescription = "对外提供预览或正式访问的托管服务，停止将导致服务访问中断"
		} else {
			m.LifecycleState = "exited"
			m.RoleDescription = "已停止的托管应用容器，可按需清理"
		}

	case "sandbox":
		stack := inferSandboxStackLabel(m.Image)
		if stack != "" {
			m.RoleTitle = "AI 研发沙箱（" + stack + "）"
		} else {
			m.RoleTitle = "AI 研发沙箱"
		}
		if !running {
			m.LifecycleState = "exited"
			m.RoleDescription = "已退出的历史研发沙箱，无运行任务，可安全清理释放空间"
			return
		}
		if binding != nil && (binding.JobStatus == "running" || binding.JobStatus == "queued") {
			m.LifecycleState = "busy"
			taskName := jobKindLabel(binding.JobKind)
			if binding.JobProgress > 0 && binding.JobProgress < 100 {
				m.RoleDescription = fmt.Sprintf("正在执行 %s（进度 %d%%），停止将中断当前研发任务", taskName, binding.JobProgress)
			} else {
				m.RoleDescription = fmt.Sprintf("正在执行 %s，停止将中断当前研发任务", taskName)
			}
			return
		}
		if binding != nil && binding.LeaseExpiresAt != nil && binding.LeaseExpiresAt.After(time.Now()) {
			m.LifecycleState = "preview_lease"
			m.LeaseExpiresAt = binding.LeaseExpiresAt
			m.RoleDescription = fmt.Sprintf("验收预览保活中，约 %s 后自动回收，停止将中断页面预览", formatRemainingDuration(time.Until(*binding.LeaseExpiresAt)))
			return
		}
		if binding != nil && (binding.RequirementStatus == "plan_review" || binding.RequirementStatus == "reviewing") {
			m.LifecycleState = "waiting_review"
			if binding.RequirementStatus == "plan_review" {
				m.RoleDescription = "需求处于方案待确认阶段，保留工作区供确认后继续研发"
			} else {
				m.RoleDescription = "需求处于待验收阶段，保留沙箱工作区供复测或预览"
			}
			return
		}
		m.LifecycleState = "idle_orphan"
		m.RoleDescription = "当前无运行任务且无活跃保活租约，疑似空闲或孤儿沙箱，可安全清理"
	}
}

func storageEngineLabel(engine, lowerImg string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "postgres", "postgresql":
		return "PostgreSQL 数据库"
	case "redis":
		return "Redis 缓存"
	case "minio", "s3":
		return "MinIO 对象存储"
	default:
		switch {
		case strings.Contains(lowerImg, "postgres"):
			return "PostgreSQL 数据库"
		case strings.Contains(lowerImg, "redis"):
			return "Redis 缓存"
		case strings.Contains(lowerImg, "minio"):
			return "MinIO 对象存储"
		default:
			return "持久化存储"
		}
	}
}

func inferSandboxStackLabel(image string) string {
	img := strings.TrimSpace(image)
	if idx := strings.LastIndex(img, "/"); idx >= 0 {
		img = img[idx+1:]
	}
	name, tag, hasTag := strings.Cut(img, ":")
	switch strings.ToLower(name) {
	case "go", "golang":
		if hasTag && tag != "" {
			return "Go " + tag
		}
		return "Go"
	case "node":
		if hasTag && tag != "" {
			return "Node.js " + tag
		}
		return "Node.js"
	case "python":
		if hasTag && tag != "" {
			return "Python " + tag
		}
		return "Python"
	case "maven":
		if hasTag && tag != "" {
			return "Java/Maven " + tag
		}
		return "Java/Maven"
	case "gradle":
		if hasTag && tag != "" {
			return "Java/Gradle " + tag
		}
		return "Java/Gradle"
	case "rust":
		if hasTag && tag != "" {
			return "Rust " + tag
		}
		return "Rust"
	case "base":
		return "通用 Linux"
	default:
		return ""
	}
}

func inferDeployEnvLabel(lowerName string) string {
	switch {
	case strings.HasSuffix(lowerName, "-production") || strings.HasSuffix(lowerName, "-prod"):
		return "生产环境"
	case strings.HasSuffix(lowerName, "-staging"):
		return "预发环境"
	case strings.HasSuffix(lowerName, "-preview"):
		return "预览环境"
	default:
		return ""
	}
}

func jobKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "analyze":
		return "AI 需求分析"
	case "develop":
		return "AI 编码研发"
	case "test":
		return "自动门禁测试"
	case "preview":
		return "沙箱预览启动"
	case "deploy":
		return "应用发布部署"
	case "build":
		return "产物构建"
	case "learn":
		return "研发记忆整理"
	case "export":
		return "项目归档导出"
	default:
		return "研发任务"
	}
}

type hostedAppRouteMatchers struct {
	localPortToOrg map[uint16]string
	ipPortToOrg    map[string]string
}

func (s *Service) loadHostedAppRouteMatchers(ctx context.Context) hostedAppRouteMatchers {
	m := hostedAppRouteMatchers{
		localPortToOrg: map[uint16]string{},
		ipPortToOrg:    map[string]string{},
	}
	if s.store == nil {
		return m
	}
	routes, err := s.store.ListHostedAppRouteTargets(ctx)
	if err != nil {
		return m
	}
	for _, r := range routes {
		u, perr := url.Parse(strings.TrimSpace(r.Target))
		if perr != nil || u.Host == "" {
			continue
		}
		host := strings.ToLower(strings.TrimSpace(u.Hostname()))
		portNum, _ := strconv.Atoi(u.Port())
		if portNum <= 0 || portNum > 65535 {
			continue
		}
		if host == "127.0.0.1" || host == "localhost" || host == "host.docker.internal" || host == "::1" {
			m.localPortToOrg[uint16(portNum)] = r.OrganizationID
		} else if host != "" {
			m.ipPortToOrg[fmt.Sprintf("%s:%d", host, portNum)] = r.OrganizationID
		}
	}
	return m
}

func (m hostedAppRouteMatchers) matchSummary(c container.Summary) (string, bool) {
	if len(m.localPortToOrg) == 0 && len(m.ipPortToOrg) == 0 {
		return "", false
	}
	for _, p := range c.Ports {
		if p.PublicPort > 0 {
			if orgID, ok := m.localPortToOrg[p.PublicPort]; ok {
				return orgID, true
			}
		}
	}
	if c.NetworkSettings != nil {
		for _, nw := range c.NetworkSettings.Networks {
			if nw == nil || nw.IPAddress == "" {
				continue
			}
			for _, p := range c.Ports {
				if p.PrivatePort > 0 {
					if orgID, ok := m.ipPortToOrg[fmt.Sprintf("%s:%d", nw.IPAddress, p.PrivatePort)]; ok {
						return orgID, true
					}
				}
			}
		}
	}
	return "", false
}

func (s *Service) matchInspectHostedAppRoute(ctx context.Context, info container.InspectResponse) (string, bool) {
	m := s.loadHostedAppRouteMatchers(ctx)
	if len(m.localPortToOrg) == 0 && len(m.ipPortToOrg) == 0 || info.NetworkSettings == nil {
		return "", false
	}
	for _, bindings := range info.NetworkSettings.Ports {
		for _, b := range bindings {
			if p, err := strconv.Atoi(strings.TrimSpace(b.HostPort)); err == nil && p > 0 && p <= 65535 {
				if orgID, ok := m.localPortToOrg[uint16(p)]; ok {
					return orgID, true
				}
			}
		}
	}
	for _, nw := range info.NetworkSettings.Networks {
		if nw == nil || nw.IPAddress == "" {
			continue
		}
		for portSpec := range info.NetworkSettings.Ports {
			pStr, _, _ := strings.Cut(string(portSpec), "/")
			if orgID, ok := m.ipPortToOrg[nw.IPAddress+":"+pStr]; ok {
				return orgID, true
			}
		}
	}
	return "", false
}

func formatRemainingDuration(d time.Duration) string {
	totalMin := max(1, int(math.Ceil(d.Minutes())))
	if totalMin < 60 {
		return fmt.Sprintf("%d 分钟", totalMin)
	}
	hours := totalMin / 60
	mins := totalMin % 60
	if hours < 24 {
		if mins == 0 {
			return fmt.Sprintf("%d 小时", hours)
		}
		return fmt.Sprintf("%d 小时 %d 分钟", hours, mins)
	}
	days := hours / 24
	remHours := hours % 24
	if remHours == 0 {
		return fmt.Sprintf("%d 天", days)
	}
	return fmt.Sprintf("%d 天 %d 小时", days, remHours)
}

func round2(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*100) / 100
}

func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
