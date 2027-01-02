// Package store 定义业务数据仓储接口与 PostgreSQL 仓储实现。
package store

import (
	"context"
	"time"

	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/tokens"
)

// AutoDreamGateStats 描述单个项目用于后台 Auto-Dream 记忆巩固三道门禁决策的活跃度与并发状态。
type AutoDreamGateStats struct {
	HasActiveLearnJob      bool
	LastConsolidatedAt     *time.Time
	CompletedSessionsSince int
}

// DashboardTrendPoint 表示工作台按天聚合的交付与验收趋势点。
type DashboardTrendPoint struct {
	Date           string `json:"date"`
	CompletedCount int    `json:"completed_count"`
	DeliveryCount  int    `json:"delivery_count"`
}

// DashboardSummary 汇总工作台首页所需的统计、趋势图表与列表数据。
type DashboardSummary struct {
	ProjectCount         int                   `json:"project_count"`
	ActiveReqCount       int                   `json:"active_req_count"`
	PendingReviewCount   int                   `json:"pending_review_count"`
	TodayDeployCount     int                   `json:"today_deploy_count"`
	DeliverySuccessCount int                   `json:"delivery_success_count"`
	DeliveryFailedCount  int                   `json:"delivery_failed_count"`
	AvgDeliverySeconds   int                   `json:"avg_delivery_seconds"`
	DailyTrend           []DashboardTrendPoint `json:"daily_trend"`
	PendingReviewItems   []domain.Requirement  `json:"pending_review_items"`
	InProgressItems      []domain.Requirement  `json:"in_progress_items"`
	RecentDeployments    []domain.Deployment   `json:"recent_deployments"`
	ActiveJobs           []domain.Job          `json:"active_jobs"`
}

// RequirementDetail 聚合需求详情页 5 个 Tab 所需的完整视图数据。
type RequirementDetail struct {
	Requirement      domain.Requirement             `json:"requirement"`
	Actions          []domain.ActionDescriptor      `json:"actions"`
	Runs             []domain.RequirementRun        `json:"runs"`
	FileChanges      []domain.FileChange            `json:"file_changes"`
	TestRuns         []domain.TestRun               `json:"test_runs"`
	Reports          []domain.AcceptanceReport      `json:"reports"`
	Artifacts        []domain.AcceptanceArtifact    `json:"artifacts"`
	Attachments      []domain.RequirementAttachment `json:"attachments"`
	Annotations      []domain.PreviewAnnotation     `json:"annotations"`
	Deployments      []domain.Deployment            `json:"deployments"`
	ReleaseInfo      *domain.RequirementReleaseInfo `json:"release_info,omitempty"`
	ProjectAccessURL string                         `json:"project_access_url,omitempty"`
	ActiveJobID      string                         `json:"active_job_id,omitempty"`
	LatestJobID      string                         `json:"latest_job_id,omitempty"`
	LatestJobKind    string                         `json:"latest_job_kind,omitempty"`
	LatestJobStatus  string                         `json:"latest_job_status,omitempty"`
	LatestJobError   string                         `json:"latest_job_error,omitempty"`
}

// ProjectDetail 聚合项目概览与资源配置所需的数据。
type ProjectDetail struct {
	Project                    domain.Project               `json:"project"`
	Environments               []domain.ProjectEnvironment  `json:"environments"`
	Resources                  []domain.ProjectResource     `json:"resources"`
	DeployTargets              []domain.ProjectDeployTarget `json:"deploy_targets"`
	EnvVars                    []domain.ProjectEnvVar       `json:"env_vars"`
	Activities                 []domain.ProjectActivity     `json:"activities"`
	Requirements               []domain.Requirement         `json:"requirements"`
	PendingReleaseRequirements []domain.Requirement         `json:"pending_release_requirements"`
	Deployments                []domain.Deployment          `json:"deployments"`
	Domains                    []domain.ProjectDomain       `json:"domains"`
	Style                      *domain.ProjectStyle         `json:"style,omitempty"`
}

// Repository 定义控制面全量持久化契约，同时满足 auth.Store 与 tokens.Store。
type Repository interface {
	auth.Store
	tokens.Store

	GetDashboard(ctx context.Context, orgID string) (DashboardSummary, error)
	ListProjects(ctx context.Context, orgID string) ([]domain.Project, error)
	GetProjectDetail(ctx context.Context, orgID, projectID string) (*ProjectDetail, error)
	// GetProjectBySlug 按全平台唯一的活跃项目 slug 定位项目（公开托管入口使用）。
	GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error)
	// GetProjectByActiveDomain 按已通过归属验证且激活的自定义域名定位所属活跃项目。
	GetProjectByActiveDomain(ctx context.Context, hostname string) (domain.Project, error)
	// ProjectSlugExists 判断某个 slug 是否已被任一活跃项目占用。
	ProjectSlugExists(ctx context.Context, slug string) (bool, error)
	CreateProject(ctx context.Context, p domain.Project, envs []domain.ProjectEnvironment, res []domain.ProjectResource, targets []domain.ProjectDeployTarget) (domain.Project, error)
	UpdateProject(ctx context.Context, orgID, projectID string, patch map[string]any) (domain.Project, error)
	AddProjectRepository(ctx context.Context, repo domain.ProjectRepository) (domain.ProjectRepository, error)
	DeleteProjectRepository(ctx context.Context, orgID, projectID, repoID string) error
	ReplaceProjectRepositories(ctx context.Context, orgID, projectID string, repos []domain.ProjectRepository) ([]domain.ProjectRepository, error)

	CreateResource(ctx context.Context, r domain.ProjectResource) (domain.ProjectResource, error)
	CreateEnvVar(ctx context.Context, v domain.ProjectEnvVar) (domain.ProjectEnvVar, error)
	DeleteEnvVar(ctx context.Context, orgID, projectID, envID string) error
	GetProjectEnvVarRaw(ctx context.Context, orgID, projectID, key string) (plainValue string, secretID string, err error)
	UpdateDeployTarget(ctx context.Context, orgID, projectID, provider string) error

	ListRequirements(ctx context.Context, orgID, projectID string) ([]domain.Requirement, error)
	CreateRequirement(ctx context.Context, r domain.Requirement, attachments []domain.RequirementAttachment, startNow bool) (domain.Requirement, string, error)
	GetRequirementDetail(ctx context.Context, orgID, reqID string) (*RequirementDetail, error)
	TransitionRequirement(ctx context.Context, orgID, reqID string, target domain.RequirementStatus, note string) (domain.Requirement, string, error)

	ListJobs(ctx context.Context, orgID string) ([]domain.Job, error)
	GetJobByID(ctx context.Context, jobID string) (domain.Job, error)
	GetJobWithLogs(ctx context.Context, orgID, jobID string, sinceID int64) (domain.Job, []domain.JobLog, error)
	CancelJob(ctx context.Context, orgID, jobID string) error
	CancelActiveJobsByRequirement(ctx context.Context, orgID, reqID string) ([]string, error)
	CreateJob(ctx context.Context, job domain.Job) (domain.Job, error)
	AppendJobLog(ctx context.Context, jobID, kind, text string) (domain.JobLog, error)
	AppendJobLogWithMeta(ctx context.Context, jobID, kind, text string, meta map[string]any) (domain.JobLog, error)
	UpdateJobState(ctx context.Context, jobID, status string, progress int, errMsg string) error

	UpsertAgentSession(ctx context.Context, sess domain.AgentSession) (domain.AgentSession, error)
	GetAgentSessionByID(ctx context.Context, orgID, sessionID string) (domain.AgentSession, error)
	GetAgentSessionByScope(ctx context.Context, orgID, scopeType, scopeID string) (domain.AgentSession, error)

	CreateRun(ctx context.Context, run domain.RequirementRun) (domain.RequirementRun, error)
	FinishRun(ctx context.Context, runID, status, summary, errMsg, commitSHA string, toolCalls, additions, deletions int, tokIn, tokOut int64) error
	CloseStaleRuns(ctx context.Context, orgID, requirementID, phase, reason string) error
	SaveFileChanges(ctx context.Context, orgID, reqID, runID string, changes []domain.FileChange) error
	SaveTestRun(ctx context.Context, tr domain.TestRun) (domain.TestRun, error)
	SaveAcceptanceReport(ctx context.Context, report domain.AcceptanceReport) (domain.AcceptanceReport, error)
	UpdateRequirementRuntime(ctx context.Context, orgID, reqID string, status domain.RequirementStatus, commitSHA, sandboxID string) error

	ListDeployments(ctx context.Context, orgID, projectID string) ([]domain.Deployment, error)
	TriggerDeployment(ctx context.Context, orgID, projectID, envID, versionTag string, reqIDs []string, rollbackOf string) (domain.Deployment, error)
	BindDeploymentJob(ctx context.Context, depID, jobID string) error
	UpdateDeploymentStatus(ctx context.Context, depID, status, slot string, steps []domain.DeploymentStep, durationMS int64) error
	UpdateProjectEnvironmentURL(ctx context.Context, orgID, projectID, envKind, accessURL string) error
	GetProjectDeployScript(ctx context.Context, orgID, projectID, deployTargetID, provider string) (*domain.ProjectDeployScript, error)
	UpsertProjectDeployScript(ctx context.Context, ds domain.ProjectDeployScript) (domain.ProjectDeployScript, error)
	DeleteProjectDeployScript(ctx context.Context, orgID, projectID, deployTargetID, provider string) error

	ListLLMProviders(ctx context.Context, orgID string) ([]domain.OrgLLMProvider, error)
	CreateLLMProvider(ctx context.Context, p domain.OrgLLMProvider) (domain.OrgLLMProvider, error)
	UpdateLLMProviderWebSearch(ctx context.Context, orgID, providerID string, enabled bool) (domain.OrgLLMProvider, error)
	DeleteLLMProvider(ctx context.Context, orgID, providerID string) error
	UpdateEncryptedSecret(ctx context.Context, orgID, secretID string, ciphertext, nonce []byte, expiresAt *time.Time) error
	TouchSecretUsed(ctx context.Context, orgID, secretID string) error
	DeleteSecret(ctx context.Context, orgID, secretID string) error
	DeleteSecretsByKind(ctx context.Context, orgID, kind string) error
	GetOrgSettings(ctx context.Context, orgID string) (map[string]any, error)
	UpdateOrgSettings(ctx context.Context, orgID string, settings map[string]any) error

	// 需求协作、外部分享、通知、项目记忆/域名、组织治理与 MCP 仓储契约
	CreateRequirementAttachment(ctx context.Context, att domain.RequirementAttachment) (domain.RequirementAttachment, error)
	ListRequirementAttachments(ctx context.Context, orgID, reqID string) ([]domain.RequirementAttachment, error)
	DeleteRequirementAttachment(ctx context.Context, orgID, attID string) error
	UpdateRequirementMeta(ctx context.Context, orgID, reqID string, patch map[string]any) (domain.Requirement, error)
	SaveAcceptanceArtifact(ctx context.Context, orgID string, art domain.AcceptanceArtifact) (domain.AcceptanceArtifact, error)
	// GetAcceptanceArtifact 按组织归属查询验收产物记录，用于产物下载接口的租户隔离校验。
	GetAcceptanceArtifact(ctx context.Context, orgID, name string) (domain.AcceptanceArtifact, error)

	CreatePreviewAnnotation(ctx context.Context, ann domain.PreviewAnnotation) (domain.PreviewAnnotation, error)
	ListPreviewAnnotations(ctx context.Context, orgID, reqID string) ([]domain.PreviewAnnotation, error)
	UpdatePreviewAnnotationStatus(ctx context.Context, orgID, annID, status string) error
	CreatePreviewShareLink(ctx context.Context, link domain.PreviewShareLink) (domain.PreviewShareLink, error)
	ListPreviewShareLinks(ctx context.Context, orgID, projectID string) ([]domain.PreviewShareLink, error)
	GetPreviewShareLinkByToken(ctx context.Context, token string) (domain.PreviewShareLink, error)
	DeletePreviewShareLink(ctx context.Context, orgID, linkID string) error

	CreateNotification(ctx context.Context, n domain.Notification) (domain.Notification, error)
	ListNotifications(ctx context.Context, orgID, userID string, limit int) ([]domain.Notification, int, error)
	MarkNotificationRead(ctx context.Context, orgID, userID, notifID string) error
	ListNotificationChannels(ctx context.Context, orgID string) ([]domain.NotificationChannel, error)
	CreateNotificationChannel(ctx context.Context, ch domain.NotificationChannel) (domain.NotificationChannel, error)
	DeleteNotificationChannel(ctx context.Context, orgID, channelID string) error
	UpdateNotificationChannelDelivery(ctx context.Context, orgID, channelID, status, errMsg string) error

	ListAgentMemories(ctx context.Context, orgID, scopeType, projectID string) ([]domain.AgentMemory, error)
	GetAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (*domain.AgentMemory, error)
	UpsertAgentMemory(ctx context.Context, mem domain.AgentMemory) (domain.AgentMemory, error)
	DeleteAgentMemoryByTopic(ctx context.Context, orgID, scopeType, projectID, topicKey string) (bool, error)
	TouchAgentMemoryHit(ctx context.Context, orgID, memID string) error
	PruneAgentMemories(ctx context.Context, orgID, scopeType, projectID string, maxTopics int) (int64, error)
	GetAutoDreamGateStats(ctx context.Context, orgID, projectID string) (AutoDreamGateStats, error)

	ListProjectDomains(ctx context.Context, orgID, projectID string) ([]domain.ProjectDomain, error)
	CreateProjectDomain(ctx context.Context, d domain.ProjectDomain) (domain.ProjectDomain, error)
	DeleteProjectDomain(ctx context.Context, orgID, domainID string) error
	MarkProjectDomainVerified(ctx context.Context, orgID, domainID string) error

	UpdateOrgMemberRole(ctx context.Context, orgID, userID, role string) error
	RemoveOrgMember(ctx context.Context, orgID, userID string) error
	CreateOrgMemberAccount(ctx context.Context, input domain.CreateOrgMemberAccountInput) (*auth.OrgMember, error)
	ListUserPendingInvitations(ctx context.Context, email string) ([]domain.OrgInvitation, error)
	AcceptOrgInvitation(ctx context.Context, userID, email, inviteCode string) (*domain.OrgInvitation, error)
	DeclineOrgInvitation(ctx context.Context, email, inviteCode string) error
	// 账号自助：一次性令牌（激活/重置密码）、本人改密与资料更新；账号不归属任何组织。
	CreateAccountToken(ctx context.Context, userID, purpose string, tokenHash []byte, expiresAt time.Time) error
	ConsumeAccountToken(ctx context.Context, tokenHash []byte, newPasswordHash string, now time.Time) (string, error)
	GetUserPasswordHash(ctx context.Context, userID string) (string, error)
	UpdateUserPassword(ctx context.Context, userID, passwordHash string, keepSessionTokenHash []byte) error
	UpdateUserProfile(ctx context.Context, userID string, displayName, email *string) (string, string, error)
	AppendAuditLog(ctx context.Context, entry domain.AuditLog) (domain.AuditLog, error)
	ListAuditLogs(ctx context.Context, orgID string, limit int) ([]domain.AuditLog, error)

	ListMCPServers(ctx context.Context, orgID, projectID string) ([]domain.MCPServer, error)
	CreateMCPServer(ctx context.Context, srv domain.MCPServer) (domain.MCPServer, error)
	UpdateMCPServerCapabilities(ctx context.Context, orgID, serverID string, tools []domain.MCPToolMeta, resources []domain.MCPResourceMeta, checkedAt time.Time) error
	DeleteMCPServer(ctx context.Context, orgID, serverID string) error

	GetProjectStyle(ctx context.Context, orgID, projectID string) (*domain.ProjectStyle, error)
	UpsertProjectStyle(ctx context.Context, style domain.ProjectStyle) (domain.ProjectStyle, error)
	// RecordAcceptanceDecision 将本轮验收报告的结论（approved / rejected）与评语落库，报告无记录时忽略。
	RecordAcceptanceDecision(ctx context.Context, orgID, reqID, decision, note string, reviewedAt time.Time) error

	RecordAIUsage(ctx context.Context, ev domain.AIUsageEvent) error
	GetRequirementTokenTotal(ctx context.Context, orgID, reqID string) (tokIn, tokOut int64, err error)
	ListAIEngines(ctx context.Context) ([]domain.AIEngine, error)

	// 平台管理端与可配置 RBAC 权限策略
	SetUserPlatformRoleByEmail(ctx context.Context, email, role string) error
	SetUserPlatformRole(ctx context.Context, userID, role string) (domain.AdminUser, error)
	ListConsoleUsers(ctx context.Context, q string, limit int) ([]domain.AdminUser, error)
	GetAdminUser(ctx context.Context, userID string) (*domain.AdminUser, error)
	CreateAdminUser(ctx context.Context, input domain.CreateAdminUserInput) (*domain.AdminUser, error)
	UpdateAdminUser(ctx context.Context, userID string, input domain.UpdateAdminUserInput) (*domain.AdminUser, error)
	DeleteAdminUser(ctx context.Context, userID string) (*domain.AdminUser, error)
	ListAdminOrgs(ctx context.Context, q string, limit int) ([]domain.AdminOrg, error)
	GetAdminOrg(ctx context.Context, orgID string) (*domain.AdminOrg, error)
	// CreateAdminOrg 创建组织；若 OwnerEmail 尚未注册，则同时新建待激活的所有者账号（返回值第二项非 nil）。
	CreateAdminOrg(ctx context.Context, input domain.CreateAdminOrgInput) (*domain.AdminOrg, *domain.AdminUser, error)
	UpdateAdminOrgProfile(ctx context.Context, orgID string, name, slug *string) error
	UpdateAdminOrgQuotas(ctx context.Context, orgID string, maxProjects *int, dailyTokenLimit *int64, maxActiveSandboxes *int) error
	DeleteAdminOrg(ctx context.Context, orgID string) error
	UpdateOrgStatus(ctx context.Context, orgID, status, reason string) error
	IsOrgActive(ctx context.Context, orgID string) (bool, error)
	GetOrgQuotas(ctx context.Context, orgID string) (domain.OrgQuotas, error)
	CountOrgProjects(ctx context.Context, orgID string) (int, error)
	GetOrgTodayTokens(ctx context.Context, orgID string) (int64, error)
	CountOrgActiveSandboxLeases(ctx context.Context, orgID string) (int, error)
	GetAdminOverview(ctx context.Context) (domain.AdminOverview, error)
	AppendPlatformAuditLog(ctx context.Context, entry domain.PlatformAuditLog) error
	ListPlatformAuditLogs(ctx context.Context, limit int) ([]domain.PlatformAuditLog, error)
	EnsureAuthzCatalog(ctx context.Context, roles []domain.AuthzRole, perms []domain.AuthzPermission, defaultDirect map[string][]string) error
	GetAuthzPolicy(ctx context.Context) (roles []domain.AuthzRole, perms []domain.AuthzPermission, direct map[string][]string, version int, err error)
	SaveAuthzPolicy(ctx context.Context, expectedVersion int, direct map[string][]string, actorID, actorEmail, reason, action, summary string) (newVersion int, err error)
	ListOrgAuthzOverrides(ctx context.Context) (map[string]map[string][]string, error)
	SaveOrgAuthzPolicy(ctx context.Context, orgID string, direct map[string][]string, actorID, actorEmail, reason, summary string) error
	DeleteOrgAuthzPolicy(ctx context.Context, orgID, actorID, actorEmail, reason string) error
	ListAuthzRevisions(ctx context.Context, limit int) ([]domain.AuthzRevision, error)
	GetAuthzRevision(ctx context.Context, revisionID string) (*domain.AuthzRevision, error)

	// 预览路由与沙箱保活租约持久化：内存缓存之外落库，保证重启与多副本下预览可用、保活不丢。
	UpsertPreviewRoute(ctx context.Context, orgID, key, kind, target string) error
	GetPreviewRoute(ctx context.Context, key string) (domain.PreviewRoute, error)
	DeletePreviewRoute(ctx context.Context, orgID, key string) error
	ListPreviewRoutes(ctx context.Context, orgID string) ([]domain.PreviewRoute, error)
	UpsertSandboxLease(ctx context.Context, lease domain.SandboxLease) error
	ListSandboxLeases(ctx context.Context) ([]domain.SandboxLease, error)
	DeleteSandboxLease(ctx context.Context, sandboxID string) error

	// 项目异步导出任务与临时归档元数据管理
	CreateProjectExport(ctx context.Context, exp domain.ProjectExport, jobTitle string) (domain.ProjectExport, string, error)
	GetProjectExport(ctx context.Context, orgID, exportID string) (domain.ProjectExport, error)
	ListProjectExports(ctx context.Context, orgID, projectID string, limit int) ([]domain.ProjectExport, error)
	UpdateProjectExportState(ctx context.Context, exportID, status string, manifest domain.ProjectExportManifest, filename, storagePath string, sizeBytes int64, errMsg string, expiresAt *time.Time) error
	ListExpiredProjectExports(ctx context.Context, now time.Time) ([]domain.ProjectExport, error)
	MarkProjectExportExpired(ctx context.Context, exportID string) error

	// 平台级服务器资源监控采样与告警持久化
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
	ListSystemAdminEmails(ctx context.Context) ([]string, error)
	GetDatabaseRuntimeSnapshot(ctx context.Context) (domain.DatabaseRuntimeSnapshot, error)
	ListSandboxRuntimeBindings(ctx context.Context) (map[string]domain.SandboxRuntimeBinding, error)
	ListHostedAppRouteTargets(ctx context.Context) ([]domain.HostedAppRouteTarget, error)
}
