// Package store 定义业务数据仓储接口、基于内存的完整演示/测试仓储（带设计稿一致的种子数据）以及 PostgreSQL 仓储实现。
package store

import (
	"context"
	"time"

	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/domain"
)

// DashboardSummary 汇总工作台首页所需的统计与列表数据。
type DashboardSummary struct {
	ProjectCount       int                  `json:"project_count"`
	ActiveReqCount     int                  `json:"active_req_count"`
	PendingReviewCount int                  `json:"pending_review_count"`
	TodayDeployCount   int                  `json:"today_deploy_count"`
	PendingReviewItems []domain.Requirement `json:"pending_review_items"`
	InProgressItems    []domain.Requirement `json:"in_progress_items"`
	RecentDeployments  []domain.Deployment  `json:"recent_deployments"`
	ActiveJobs         []domain.Job         `json:"active_jobs"`
}

// RequirementDetail 聚合需求详情页 5 个 Tab 所需的完整视图数据。
type RequirementDetail struct {
	Requirement domain.Requirement           `json:"requirement"`
	Actions     []domain.ActionDescriptor    `json:"actions"`
	Runs        []domain.RequirementRun      `json:"runs"`
	FileChanges []domain.FileChange          `json:"file_changes"`
	TestRuns    []domain.TestRun             `json:"test_runs"`
	Reports     []domain.AcceptanceReport    `json:"reports"`
	CheckItems  []domain.AcceptanceCheckItem `json:"check_items"`
	Artifacts   []domain.AcceptanceArtifact  `json:"artifacts"`
	Deployments []domain.Deployment          `json:"deployments"`
	ActiveJobID string                       `json:"active_job_id,omitempty"`
}

// ProjectDetail 聚合项目概览与资源配置所需的数据。
type ProjectDetail struct {
	Project       domain.Project               `json:"project"`
	Environments  []domain.ProjectEnvironment  `json:"environments"`
	Resources     []domain.ProjectResource     `json:"resources"`
	DeployTargets []domain.ProjectDeployTarget `json:"deploy_targets"`
	EnvVars       []domain.ProjectEnvVar       `json:"env_vars"`
	Activities    []domain.ProjectActivity     `json:"activities"`
	Requirements  []domain.Requirement         `json:"requirements"`
	Deployments   []domain.Deployment          `json:"deployments"`
}

// Repository 定义控制面全量持久化契约，同时满足 auth.Store 与 billing.Store。
type Repository interface {
	auth.Store
	billing.Store

	GetDashboard(ctx context.Context, orgID string) (DashboardSummary, error)
	ListProjects(ctx context.Context, orgID string) ([]domain.Project, error)
	GetProjectDetail(ctx context.Context, orgID, projectID string) (*ProjectDetail, error)
	CreateProject(ctx context.Context, p domain.Project, envs []domain.ProjectEnvironment, res []domain.ProjectResource, targets []domain.ProjectDeployTarget) (domain.Project, error)
	UpdateProject(ctx context.Context, orgID, projectID string, patch map[string]any) (domain.Project, error)

	CreateResource(ctx context.Context, r domain.ProjectResource) (domain.ProjectResource, error)
	CreateEnvVar(ctx context.Context, v domain.ProjectEnvVar) (domain.ProjectEnvVar, error)
	UpdateDeployTarget(ctx context.Context, orgID, projectID, provider string) error

	ListRequirements(ctx context.Context, orgID, projectID string) ([]domain.Requirement, error)
	CreateRequirement(ctx context.Context, r domain.Requirement, criteria []string, startNow bool) (domain.Requirement, string, error)
	GetRequirementDetail(ctx context.Context, orgID, reqID string) (*RequirementDetail, error)
	UpdateCheckItem(ctx context.Context, orgID, itemID string, confirmed bool) (domain.AcceptanceCheckItem, error)
	TransitionRequirement(ctx context.Context, orgID, reqID string, target domain.RequirementStatus, note string) (domain.Requirement, string, error)

	ListJobs(ctx context.Context, orgID string) ([]domain.Job, error)
	GetJobByID(ctx context.Context, jobID string) (domain.Job, error)
	GetJobWithLogs(ctx context.Context, orgID, jobID string, sinceID int64) (domain.Job, []domain.JobLog, error)
	CancelJob(ctx context.Context, orgID, jobID string) error
	CreateJob(ctx context.Context, job domain.Job) (domain.Job, error)
	AppendJobLog(ctx context.Context, jobID, kind, text string) (domain.JobLog, error)
	UpdateJobState(ctx context.Context, jobID, status string, progress int, errMsg string) error

	CreateRun(ctx context.Context, run domain.RequirementRun) (domain.RequirementRun, error)
	FinishRun(ctx context.Context, runID, status, summary, errMsg, commitSHA string, toolCalls, additions, deletions int, tokIn, tokOut, costMicros int64) error
	SaveFileChanges(ctx context.Context, orgID, reqID, runID string, changes []domain.FileChange) error
	SaveTestRun(ctx context.Context, tr domain.TestRun) (domain.TestRun, error)
	SaveAcceptanceReport(ctx context.Context, report domain.AcceptanceReport) (domain.AcceptanceReport, error)
	UpdateRequirementRuntime(ctx context.Context, orgID, reqID string, status domain.RequirementStatus, commitSHA, sandboxID string) error

	ListDeployments(ctx context.Context, orgID, projectID string) ([]domain.Deployment, error)
	TriggerDeployment(ctx context.Context, orgID, projectID, envID, versionTag string, reqIDs []string, rollbackOf string) (domain.Deployment, error)
	UpdateDeploymentStatus(ctx context.Context, depID, status, slot string, steps []domain.DeploymentStep, durationMS int64) error

	ListLLMProviders(ctx context.Context, orgID string) ([]domain.OrgLLMProvider, error)
	CreateLLMProvider(ctx context.Context, p domain.OrgLLMProvider) (domain.OrgLLMProvider, error)
	DeleteLLMProvider(ctx context.Context, orgID, providerID string) error
	GetOrgSettings(ctx context.Context, orgID string) (map[string]any, error)
	UpdateOrgSettings(ctx context.Context, orgID string, settings map[string]any) error

	// AdvanceMockJobs 用于在无后台常驻循环时惰性推进模拟任务日志并触发状态机跃迁。
	AdvanceMockJobs(ctx context.Context, now time.Time) error
}
