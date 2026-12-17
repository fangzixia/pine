// Package domain 定义 Matrix 平台的核心领域实体、声明式 Manifest 结构以及需求状态机规则。
package domain

import "time"

// RequirementStatus 定义需求研发与验收流水线中的全部合法状态。
type RequirementStatus string

const (
	StatusDraft      RequirementStatus = "draft"
	StatusPlanning   RequirementStatus = "planning"
	StatusPlanReview RequirementStatus = "plan_review"
	StatusDeveloping RequirementStatus = "developing"
	StatusTesting    RequirementStatus = "testing"
	StatusReviewing  RequirementStatus = "reviewing"
	StatusAccepted   RequirementStatus = "accepted"
	StatusDeploying  RequirementStatus = "deploying"
	StatusDeployed   RequirementStatus = "deployed"
	StatusFailed     RequirementStatus = "failed"
	StatusCancelled  RequirementStatus = "cancelled"
)

// Organization 表示多租户组织实体。
type Organization struct {
	ID                   string         `json:"id"`
	Slug                 string         `json:"slug"`
	Name                 string         `json:"name"`
	CreditsBalanceMicros int64          `json:"credits_balance_micros"`
	Settings             map[string]any `json:"settings"`
	CreatedAt            time.Time      `json:"created_at"`
}

// User 表示平台用户实体。
type User struct {
	ID          string    `json:"id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	AvatarURL   string    `json:"avatar_url"`
	CreatedAt   time.Time `json:"created_at"`
}

// SecretMeta 表示脱敏后的密钥库元数据（绝不返回明文与密文）。
type SecretMeta struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	ProjectID      string     `json:"project_id,omitempty"`
	Scope          string     `json:"scope"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// OrgLLMProvider 表示组织级 BYOK 模型渠道配置。
type OrgLLMProvider struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ProviderType   string    `json:"provider_type"` // openai_compat | anthropic | gemini
	DisplayName    string    `json:"display_name"`
	BaseURL        string    `json:"base_url"`
	DefaultModel   string    `json:"default_model"`
	SecretID       string    `json:"secret_id"`
	IsDefault      bool      `json:"is_default"`
	Enabled        bool      `json:"enabled"`
	CreatedAt      time.Time `json:"created_at"`
}

// UsageLedgerEntry 表示不可变幂等用量与 Credits 账本记录。
type UsageLedgerEntry struct {
	ID                 string         `json:"id"`
	OrganizationID     string         `json:"organization_id"`
	ProjectID          string         `json:"project_id,omitempty"`
	RequirementID      string         `json:"requirement_id,omitempty"`
	RunID              string         `json:"run_id,omitempty"`
	SandboxID          string         `json:"sandbox_id,omitempty"`
	EntryType          string         `json:"entry_type"`
	AmountMicros       int64          `json:"amount_micros"`
	BalanceAfterMicros int64          `json:"balance_after_micros"`
	IsBYOK             bool           `json:"is_byok"`
	Provider           string         `json:"provider,omitempty"`
	Model              string         `json:"model,omitempty"`
	Quantity           int64          `json:"quantity"`
	Unit               string         `json:"unit"`
	IdempotencyKey     string         `json:"idempotency_key"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
}

// Project 表示受管 Web 应用项目实体。
type Project struct {
	ID               string     `json:"id"`
	OrganizationID   string     `json:"organization_id"`
	Slug             string     `json:"slug"`
	Name             string     `json:"name"`
	Description      string     `json:"description"`
	AvatarColor      string     `json:"avatar_color"`
	TechStack        []string   `json:"tech_stack"`
	RepoProvider     string     `json:"repo_provider"`
	RepoURL          string     `json:"repo_url"`
	DefaultBranch    string     `json:"default_branch"`
	BranchPrefix     string     `json:"branch_prefix"`
	RepoAuthType     string     `json:"repo_auth_type"`
	GitSecretID      string     `json:"git_secret_id,omitempty"`
	LastCommitSHA    string     `json:"last_commit_sha"`
	LastSyncedAt     *time.Time `json:"last_synced_at,omitempty"`
	RuntimeImage     string     `json:"runtime_image"`
	InstallCmd       string     `json:"install_cmd"`
	BuildCmd         string     `json:"build_cmd"`
	TestCmd          string     `json:"test_cmd"`
	E2ECmd           string     `json:"e2e_cmd"`
	StartCmd         string     `json:"start_cmd"`
	AppPort          int        `json:"app_port"`
	HealthPath       string     `json:"health_path"`
	DockerfileMode   string     `json:"dockerfile_mode"`
	CodingGuidelines string     `json:"coding_guidelines"`
	AgentMode        string     `json:"agent_mode"`
	AgentCLIDriver   string     `json:"agent_cli_driver,omitempty"`
	LLMProviderID    string     `json:"llm_provider_id,omitempty"`
	LLMModelOverride string     `json:"llm_model_override,omitempty"`
	CommitSpark      []int      `json:"commit_spark,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ProjectEnvironment 表示项目的运行环境（preview / staging / production）。
type ProjectEnvironment struct {
	ID                  string    `json:"id"`
	OrganizationID      string    `json:"organization_id"`
	ProjectID           string    `json:"project_id"`
	Name                string    `json:"name"`
	Kind                string    `json:"kind"`
	URL                 string    `json:"url"`
	Port                int       `json:"port"`
	Replicas            int       `json:"replicas"`
	CPU                 string    `json:"cpu"`
	MemoryMB            int       `json:"memory_mb"`
	Status              string    `json:"status"`
	CurrentDeploymentID string    `json:"current_deployment_id,omitempty"`
	CreatedAt           time.Time `json:"created_at"`
}

// ProjectResource 表示项目绑定的存储或缓存资源（PostgreSQL / Redis / MinIO 等）。
type ProjectResource struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	ProjectID      string         `json:"project_id"`
	EnvironmentID  string         `json:"environment_id,omitempty"`
	Name           string         `json:"name"`
	ResourceType   string         `json:"resource_type"`
	Engine         string         `json:"engine"`
	Purpose        string         `json:"purpose"`
	Version        string         `json:"version"`
	ProvisionMode  string         `json:"provision_mode"`
	EnvInjectKey   string         `json:"env_inject_key"`
	MigrateCmd     string         `json:"migrate_cmd"`
	Config         map[string]any `json:"config,omitempty"`
	SecretID       string         `json:"secret_id,omitempty"`
	Health         string         `json:"health"`
	CreatedAt      time.Time      `json:"created_at"`
}

// ProjectDeployTarget 表示项目的受控部署目标（Blue-Green Deployer / Docker 本地 / Docker SSH）。
type ProjectDeployTarget struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	ProjectID      string         `json:"project_id"`
	EnvironmentID  string         `json:"environment_id"`
	Name           string         `json:"name"`
	Provider       string         `json:"provider"` // deployer_bluegreen | docker_local | docker_ssh
	Config         map[string]any `json:"config"`
	SecretID       string         `json:"secret_id,omitempty"`
	IsActive       bool           `json:"is_active"`
	CreatedAt      time.Time      `json:"created_at"`
}

// ProjectEnvVar 表示项目环境变量配置。
type ProjectEnvVar struct {
	ID               string    `json:"id"`
	OrganizationID   string    `json:"organization_id"`
	ProjectID        string    `json:"project_id"`
	EnvironmentID    string    `json:"environment_id,omitempty"`
	Key              string    `json:"key"`
	IsSecret         bool      `json:"is_secret"`
	Value            string    `json:"value"`
	SecretID         string    `json:"secret_id,omitempty"`
	SourceResourceID string    `json:"source_resource_id,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// ProjectActivity 表示项目概览中的最近活动时间线记录。
type ProjectActivity struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ProjectID      string    `json:"project_id"`
	ActivityType   string    `json:"activity_type"`
	Summary        string    `json:"summary"`
	RefID          string    `json:"ref_id,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Requirement 表示项目研发需求单。
type Requirement struct {
	ID                string            `json:"id"`
	OrganizationID    string            `json:"organization_id"`
	ProjectID         string            `json:"project_id"`
	SeqNumber         int               `json:"seq_number"`
	Title             string            `json:"title"`
	Description       string            `json:"description"`
	Priority          string            `json:"priority"`
	Status            RequirementStatus `json:"status"`
	BranchName        string            `json:"branch_name"`
	BaseCommitSHA     string            `json:"base_commit_sha"`
	PRNumber          int               `json:"pr_number,omitempty"`
	PRURL             string            `json:"pr_url,omitempty"`
	PlanMarkdown      string            `json:"plan_markdown"`
	CurrentRound      int               `json:"current_round"`
	AgentModeOverride string            `json:"agent_mode_override,omitempty"`
	ActiveSandboxID   string            `json:"active_sandbox_id,omitempty"`
	LatestCommitSHA   string            `json:"latest_commit_sha"`
	AcceptedAt        *time.Time        `json:"accepted_at,omitempty"`
	DeployedAt        *time.Time        `json:"deployed_at,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
}

// RequirementRun 表示需求的一次 AI 开发或测试迭代轮次。
type RequirementRun struct {
	ID             string     `json:"id"`
	OrganizationID string     `json:"organization_id"`
	RequirementID  string     `json:"requirement_id"`
	SandboxID      string     `json:"sandbox_id,omitempty"`
	RoundNo        int        `json:"round_no"`
	Phase          string     `json:"phase"`
	Instruction    string     `json:"instruction"`
	CurrentAction  string     `json:"current_action"`
	AgentMode      string     `json:"agent_mode"`
	LLMProvider    string     `json:"llm_provider"`
	LLMModel       string     `json:"llm_model"`
	Status         string     `json:"status"`
	CommitSHA      string     `json:"commit_sha"`
	ToolCalls      int        `json:"tool_calls"`
	Additions      int        `json:"additions"`
	Deletions      int        `json:"deletions"`
	TokenInput     int64      `json:"token_input"`
	TokenOutput    int64      `json:"token_output"`
	CostMicros     int64      `json:"cost_micros"`
	Summary        string     `json:"summary"`
	ErrorMessage   string     `json:"error_message,omitempty"`
	StartedAt      *time.Time `json:"started_at,omitempty"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// FileChange 表示某轮开发的代码变更文件与统一 Diff。
type FileChange struct {
	ID         string    `json:"id"`
	RunID      string    `json:"run_id"`
	Path       string    `json:"path"`
	ChangeType string    `json:"change_type"`
	Additions  int       `json:"additions"`
	Deletions  int       `json:"deletions"`
	Patch      string    `json:"patch"`
	IsCorePath bool      `json:"is_core_path"`
	CreatedAt  time.Time `json:"created_at"`
}

// TestRun 表示一次自动化门禁测试执行结果。
type TestRun struct {
	ID            string         `json:"id"`
	RequirementID string         `json:"requirement_id"`
	RunID         string         `json:"run_id"`
	Attempt       int            `json:"attempt"`
	Status        string         `json:"status"`
	Passed        int            `json:"passed"`
	Failed        int            `json:"failed"`
	Total         int            `json:"total"`
	Suites        []map[string]any `json:"suites"`
	DurationMS    int64          `json:"duration_ms"`
	CreatedAt     time.Time      `json:"created_at"`
}

// AcceptanceReport 表示每轮门禁通过后生成的不可变验收快照。
type AcceptanceReport struct {
	ID              string         `json:"id"`
	OrganizationID  string         `json:"organization_id"`
	RequirementID   string         `json:"requirement_id"`
	RunID           string         `json:"run_id"`
	SandboxID       string         `json:"sandbox_id,omitempty"`
	RoundNo         int            `json:"round_no"`
	GitCommitSHA    string         `json:"git_commit_sha"`
	PreviewURL      string         `json:"preview_url"`
	AIChangeSummary string         `json:"ai_change_summary"`
	GateResults     map[string]any `json:"gate_results"`
	Decision        string         `json:"decision"`
	ReviewNote      string         `json:"review_note"`
	ReviewedAt      *time.Time     `json:"reviewed_at,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}

// AcceptanceCheckItem 表示可独立勾选的验收标准条目。
type AcceptanceCheckItem struct {
	ID            string     `json:"id"`
	RequirementID string     `json:"requirement_id"`
	ReportID      string     `json:"report_id,omitempty"`
	SortOrder     int        `json:"sort_order"`
	Title         string     `json:"title"`
	AIStatus      string     `json:"ai_status"`
	Confirmed     bool       `json:"confirmed"`
	FixedInRound  *int       `json:"fixed_in_round,omitempty"`
	CheckedAt     *time.Time `json:"checked_at,omitempty"`
}

// AcceptanceArtifact 表示 Playwright 视觉截图或日志产物。
type AcceptanceArtifact struct {
	ID           string    `json:"id"`
	ReportID     string    `json:"report_id"`
	Kind         string    `json:"kind"`
	Name         string    `json:"name"`
	RouteOrLabel string    `json:"route_or_label"`
	MimeType     string    `json:"mime_type"`
	SizeBytes    int64     `json:"size_bytes"`
	StoragePath  string    `json:"storage_path"`
	CreatedAt    time.Time `json:"created_at"`
}

// DeploymentStep 表示部署流水线中的一个阶段步骤。
type DeploymentStep struct {
	Name       string `json:"name"`
	Status     string `json:"status"` // pending | running | done | failed
	DurationMS int64  `json:"duration_ms"`
}

// Deployment 表示一次环境部署与回滚链记录。
type Deployment struct {
	ID                   string           `json:"id"`
	OrganizationID       string           `json:"organization_id"`
	ProjectID            string           `json:"project_id"`
	EnvironmentID        string           `json:"environment_id"`
	DeployTargetID       string           `json:"deploy_target_id"`
	RequirementIDs       []string         `json:"requirement_ids"`
	PreviousDeploymentID string           `json:"previous_deployment_id,omitempty"`
	CommitSHA            string           `json:"commit_sha"`
	VersionTag           string           `json:"version_tag"`
	Slot                 string           `json:"slot,omitempty"`
	Status               string           `json:"status"`
	Steps                []DeploymentStep `json:"steps"`
	DurationMS           int64            `json:"duration_ms"`
	JobID                string           `json:"job_id,omitempty"`
	StartedAt            *time.Time       `json:"started_at,omitempty"`
	FinishedAt           *time.Time       `json:"finished_at,omitempty"`
	CreatedAt            time.Time        `json:"created_at"`
}

// Job 表示任务中心的一条异步任务记录。
type Job struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	ProjectID      string         `json:"project_id,omitempty"`
	RequirementID  string         `json:"requirement_id,omitempty"`
	Kind           string         `json:"kind"`
	Title          string         `json:"title"`
	Status         string         `json:"status"`
	Progress       int            `json:"progress"`
	Payload        map[string]any `json:"payload,omitempty"`
	LastError      string         `json:"last_error,omitempty"`
	StartedAt      *time.Time     `json:"started_at,omitempty"`
	FinishedAt     *time.Time     `json:"finished_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

// JobLog 表示一条结构化增量任务日志。
type JobLog struct {
	ID    int64          `json:"id"`
	JobID string         `json:"job_id"`
	TS    time.Time      `json:"ts"`
	Kind  string         `json:"kind"`
	Text  string         `json:"text"`
	Meta  map[string]any `json:"meta,omitempty"`
}

// ProjectManifest 定义项目声明式资源配置导出/导入契约。
type ProjectManifest struct {
	Slug             string            `json:"slug"`
	Name             string            `json:"name"`
	RepoURL          string            `json:"repo_url"`
	DefaultBranch    string            `json:"default_branch"`
	RuntimeImage     string            `json:"runtime_image"`
	InstallCmd       string            `json:"install_cmd"`
	BuildCmd         string            `json:"build_cmd"`
	TestCmd          string            `json:"test_cmd"`
	StartCmd         string            `json:"start_cmd"`
	AppPort          int               `json:"app_port"`
	HealthPath       string            `json:"health_path"`
	Environments     []ProjectEnvironment `json:"environments"`
	Resources        []ProjectResource    `json:"resources"`
	DeployTargets    []ProjectDeployTarget `json:"deploy_targets"`
}
