package domain

import "time"

// ServerMetricSample 表示一次 Pine 平台自身与受管容器资源汇总采样点（用于持久化与趋势曲线）。
type ServerMetricSample struct {
	ID                int64     `json:"id,omitempty"`
	CollectedAt       time.Time `json:"collected_at"`
	CPUPercent        float64   `json:"cpu_percent"`
	MemoryUsedBytes   uint64    `json:"memory_used_bytes"`
	MemoryTotalBytes  uint64    `json:"memory_total_bytes"`
	MemoryPercent     float64   `json:"memory_percent"`
	DiskUsedBytes     uint64    `json:"disk_used_bytes"`
	DiskTotalBytes    uint64    `json:"disk_total_bytes"`
	DiskPercent       float64   `json:"disk_percent"`
	ContainersRunning int       `json:"containers_running"`
	ContainersTotal   int       `json:"containers_total"`
	SandboxesRunning  int       `json:"sandboxes_running"`
	GoGoroutines      int       `json:"go_goroutines"`
	GoHeapBytes       uint64    `json:"go_heap_bytes"`
	SelfCPUPercent    float64   `json:"self_cpu_percent"`
	SelfMemoryBytes   uint64    `json:"self_memory_bytes"`
	DBSizeBytes       uint64    `json:"db_size_bytes"`
	DBConnections     int       `json:"db_connections"`
}

// DataDirUsage 表示 Pine 业务持久化数据根目录各子目录的磁盘占用估算。
type DataDirUsage struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Path      string `json:"path"`
	SizeBytes uint64 `json:"size_bytes"`
	FileCount int64  `json:"file_count"`
}

// ProcessRuntimeSnapshot 描述 Pine 控制面自身容器/进程与 Go 运行时指标。
type ProcessRuntimeSnapshot struct {
	Version          string  `json:"version"`
	Mode             string  `json:"mode"`
	InContainer      bool    `json:"in_container"`
	ContainerID      string  `json:"container_id,omitempty"`
	ContainerName    string  `json:"container_name,omitempty"`
	GoVersion        string  `json:"go_version"`
	Goroutines       int     `json:"goroutines"`
	SelfCPUPercent   float64 `json:"self_cpu_percent"`
	SelfMemoryBytes  uint64  `json:"self_memory_bytes"`
	SelfMemoryLimit  uint64  `json:"self_memory_limit_bytes"`
	HeapAllocBytes   uint64  `json:"heap_alloc_bytes"`
	HeapSysBytes     uint64  `json:"heap_sys_bytes"`
	NumGC            uint32  `json:"num_gc"`
	ProcessUptimeS   int64   `json:"process_uptime_seconds"`
	DataDir          string  `json:"data_dir"`
}

// DatabaseRuntimeSnapshot 描述 Pine 平台 PostgreSQL 数据库运行态与体积指标。
type DatabaseRuntimeSnapshot struct {
	SizeBytes         uint64 `json:"size_bytes"`
	ActiveConnections int    `json:"active_connections"`
	TotalConnections  int    `json:"total_connections"`
	MaxConnections    int    `json:"max_connections"`
}

// DockerSummarySnapshot 描述容器引擎容量参考线与 Pine 受管容器资源汇总（不统计宿主机无关容器）。
type DockerSummarySnapshot struct {
	Available             bool    `json:"available"`
	Error                 string  `json:"error,omitempty"`
	ServerVersion         string  `json:"server_version,omitempty"`
	StorageDriver         string  `json:"storage_driver,omitempty"`
	EngineCPUs            int     `json:"engine_cpus"`
	EngineMemTotalBytes   uint64  `json:"engine_mem_total_bytes"`
	ContainersTotal       int     `json:"containers_total"`
	ContainersRunning     int     `json:"containers_running"`
	ContainersStopped     int     `json:"containers_stopped"`
	PlatformRunning       int     `json:"platform_running"`
	SandboxesRunning      int     `json:"sandboxes_running"`
	SandboxesStopped      int     `json:"sandboxes_stopped"`
	ManagedStorageRunning int     `json:"managed_storage_running"`
	DeployedAppsRunning   int     `json:"deployed_apps_running"`
	WorkloadCPUPercent    float64 `json:"workload_cpu_percent"`
	WorkloadMemoryBytes   uint64  `json:"workload_memory_bytes"`
	WorkloadMemoryPercent float64 `json:"workload_memory_percent"`
	ManagedImagesCount    int     `json:"managed_images_count"`
	ManagedImagesBytes    int64   `json:"managed_images_bytes"`
	DanglingImagesCount   int     `json:"dangling_images_count"`
	ManagedVolumesCount   int     `json:"managed_volumes_count"`
}

// ServerMonitorOverview 聚合系统管理员资源监控总览数据（收敛至平台自身 + 受管容器 + 平台数据卷 + 数据库）。
type ServerMonitorOverview struct {
	CollectedAt    time.Time               `json:"collected_at"`
	DiskUsedBytes  uint64                  `json:"disk_used_bytes"`
	DiskTotalBytes uint64                  `json:"disk_total_bytes"`
	DiskFreeBytes  uint64                  `json:"disk_free_bytes"`
	DiskPercent    float64                 `json:"disk_percent"`
	DataDirs       []DataDirUsage          `json:"data_dirs"`
	Runtime        ProcessRuntimeSnapshot  `json:"runtime"`
	Database       DatabaseRuntimeSnapshot `json:"database"`
	Docker         DockerSummarySnapshot   `json:"docker"`
	FiringAlerts   int                     `json:"firing_alerts"`
}

// SandboxRuntimeBinding 表示沙箱容器在平台运行期的脱敏绑定状态（严守多租户隐私边界，不含项目名与需求标题）。
type SandboxRuntimeBinding struct {
	SandboxID         string
	JobKind           string
	JobStatus         string
	JobProgress       int
	RequirementStatus string
	LeaseExpiresAt    *time.Time
}

// HostedAppRouteTarget 表示平台已发布动态托管应用的代理目标（仅含组织归属与内部访问地址，用于精准认领已发布应用容器）。
type HostedAppRouteTarget struct {
	OrganizationID string
	Target         string
}

// ContainerMetric 表示单个 Pine 受管或平台核心容器的实时运行状态与资源占用。
// 仅向系统管理员暴露基础设施元数据与资源指标，不包含租户业务项目名、需求标题、环境变量、密钥或日志，也不暴露宿主机无关第三方容器。
type ContainerMetric struct {
	ID               string     `json:"id"`
	ShortID          string     `json:"short_id"`
	Name             string     `json:"name"`
	Image            string     `json:"image"`
	State            string     `json:"state"`
	Status           string     `json:"status"`
	Category         string     `json:"category"` // sandbox | managed_storage | deployed_app | platform
	Managed          bool       `json:"managed"`
	OrganizationID   string     `json:"organization_id,omitempty"`
	OrganizationName string     `json:"organization_name,omitempty"`
	OrganizationSlug string     `json:"organization_slug,omitempty"`
	Engine           string     `json:"engine,omitempty"`
	RoleTitle        string     `json:"role_title"`
	RoleDescription  string     `json:"role_description"`
	LifecycleState   string     `json:"lifecycle_state"` // core | busy | preview_lease | waiting_review | persistent | serving | idle_orphan | exited
	LeaseExpiresAt   *time.Time `json:"lease_expires_at,omitempty"`
	CPUPercent       float64    `json:"cpu_percent"`
	MemoryUsedBytes  uint64     `json:"memory_used_bytes"`
	MemoryLimitBytes uint64     `json:"memory_limit_bytes"`
	MemoryPercent    float64    `json:"memory_percent"`
	NetRxBytes       uint64     `json:"net_rx_bytes"`
	NetTxBytes       uint64     `json:"net_tx_bytes"`
	BlockReadBytes   uint64     `json:"block_read_bytes"`
	BlockWriteBytes  uint64     `json:"block_write_bytes"`
	PIDs             uint64     `json:"pids"`
	CreatedAt        time.Time  `json:"created_at"`
	CanStop          bool       `json:"can_stop"`
	CanRemove        bool       `json:"can_remove"`
}

// OrgResourceSummary 表示按组织维度聚合的实时受管容器资源消耗与沙箱配额水位。
type OrgResourceSummary struct {
	OrganizationID        string  `json:"organization_id"`
	OrganizationName      string  `json:"organization_name"`
	OrganizationSlug      string  `json:"organization_slug"`
	OrganizationStatus    string  `json:"organization_status"`
	MaxActiveSandboxes    int     `json:"max_active_sandboxes"`
	RunningSandboxes      int     `json:"running_sandboxes"`
	StoppedSandboxes      int     `json:"stopped_sandboxes"`
	ManagedStorageCount   int     `json:"managed_storage_count"`
	DeployedAppCount      int     `json:"deployed_app_count"`
	TotalContainers       int     `json:"total_containers"`
	VolumeCount           int     `json:"volume_count"`
	TotalCPUPercent       float64 `json:"total_cpu_percent"`
	TotalMemoryUsedBytes  uint64  `json:"total_memory_used_bytes"`
	TotalMemoryLimitBytes uint64  `json:"total_memory_limit_bytes"`
}

// ServerContainersReport 汇总 Pine 受管容器实时指标明细与按组织资源排行。
type ServerContainersReport struct {
	CollectedAt  time.Time             `json:"collected_at"`
	Docker       DockerSummarySnapshot `json:"docker"`
	Containers   []ContainerMetric     `json:"containers"`
	OrgSummaries []OrgResourceSummary  `json:"org_summaries"`
}

// ServerAlertRule 表示平台级资源告警规则（对外响应仅包含脱敏 Webhook，永不回显密文或明文）。
type ServerAlertRule struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Metric            string    `json:"metric"` // cpu_percent | memory_percent | disk_percent | sandboxes_running | containers_running
	Threshold         float64   `json:"threshold"`
	DurationSeconds   int       `json:"duration_seconds"`
	Severity          string    `json:"severity"` // warning | critical
	Enabled           bool      `json:"enabled"`
	NotifyEmail       bool      `json:"notify_email"`
	HasWebhook        bool      `json:"has_webhook"`
	WebhookMasked     string    `json:"webhook_masked,omitempty"`
	CooldownMinutes   int       `json:"cooldown_minutes"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	WebhookCiphertext []byte    `json:"-"`
	WebhookNonce      []byte    `json:"-"`
}

// UpsertServerAlertRuleInput 表示新增或更新资源告警规则的输入参数。
type UpsertServerAlertRuleInput struct {
	Name            string  `json:"name"`
	Metric          string  `json:"metric"`
	Threshold       float64 `json:"threshold"`
	DurationSeconds int     `json:"duration_seconds"`
	Severity        string  `json:"severity"`
	Enabled         bool    `json:"enabled"`
	NotifyEmail     bool    `json:"notify_email"`
	// WebhookURL 可选：为空时不修改现有 Webhook；传 clear_webhook=true 时清空。
	WebhookURL      string `json:"webhook_url,omitempty"`
	ClearWebhook    bool   `json:"clear_webhook,omitempty"`
	CooldownMinutes int    `json:"cooldown_minutes"`
	Reason          string `json:"reason,omitempty"`
}

// ServerAlertEvent 表示一次资源告警触发或恢复记录。
type ServerAlertEvent struct {
	ID           string     `json:"id"`
	RuleID       string     `json:"rule_id,omitempty"`
	RuleName     string     `json:"rule_name"`
	Metric       string     `json:"metric"`
	Severity     string     `json:"severity"`
	Status       string     `json:"status"` // firing | resolved
	CurrentValue float64    `json:"current_value"`
	Threshold    float64    `json:"threshold"`
	Summary      string     `json:"summary"`
	FiredAt      time.Time  `json:"fired_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
	NotifiedAt   *time.Time `json:"notified_at,omitempty"`
}

// ServerAlertsPayload 聚合告警规则列表与告警事件历史。
type ServerAlertsPayload struct {
	Rules       []ServerAlertRule  `json:"rules"`
	Events      []ServerAlertEvent `json:"events"`
	FiringCount int                `json:"firing_count"`
}

// ServerCleanupResult 描述一次系统管理员容器或镜像清理操作的执行结果。
type ServerCleanupResult struct {
	Action           string   `json:"action"`
	RemovedCount     int      `json:"removed_count"`
	ReclaimedBytes   uint64   `json:"reclaimed_bytes"`
	RemovedResources []string `json:"removed_resources,omitempty"`
}
