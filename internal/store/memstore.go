package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/billing"
	"matrix/internal/crypto"
	"matrix/internal/db"
	"matrix/internal/domain"
	"matrix/internal/pipeline"
)

type memUser struct {
	user         domain.User
	passwordHash string
}

type memSession struct {
	userID string
	orgID  string
	exp    time.Time
}

type memAccountToken struct {
	userID    string
	purpose   string
	expiresAt time.Time
	usedAt    time.Time
}

type memSecret struct {
	meta       domain.SecretMeta
	ciphertext []byte
	nonce      []byte
}

type memJobSchedule struct {
	jobID         string
	orgID         string
	projectID     string
	requirementID string
	kind          string
	round         int
	logs          []domain.JobLog
	finishAt      time.Time
	testPass      bool
}

// MemStore 提供线程安全的内存仓储与完整演示种子数据，便于单测及无本地 PostgreSQL 时的开发联调。
type MemStore struct {
	mu            sync.RWMutex
	runner        pipeline.JobRunner
	cipher        *crypto.Cipher
	users         map[string]memUser
	usersByEmail  map[string]string
	orgs          map[string]domain.Organization
	members       map[string][]auth.OrgMember
	sessions      map[string]memSession
	secrets       map[string]memSecret
	llmProviders  map[string][]domain.OrgLLMProvider
	ledger        map[string][]domain.UsageLedgerEntry
	ledgerSeen    map[string]domain.UsageLedgerEntry
	projects      map[string]domain.Project
	envs          map[string]domain.ProjectEnvironment
	resources     map[string]domain.ProjectResource
	targets       map[string]domain.ProjectDeployTarget
	envVars       map[string]domain.ProjectEnvVar
	activities    map[string][]domain.ProjectActivity
	requirements  map[string]domain.Requirement
	runs          map[string][]domain.RequirementRun
	fileChanges   map[string][]domain.FileChange
	testRuns      map[string][]domain.TestRun
	reports       map[string][]domain.AcceptanceReport
	checkItems    map[string][]domain.AcceptanceCheckItem
	deployments   map[string]domain.Deployment
	jobs          map[string]domain.Job
	jobLogs       map[string][]domain.JobLog
	agentSessions map[string]domain.AgentSession
	schedules     map[string]*memJobSchedule
	attachments   map[string][]domain.RequirementAttachment
	artifacts     map[string][]domain.AcceptanceArtifact
	annotations   map[string][]domain.PreviewAnnotation
	shareLinks    map[string]domain.PreviewShareLink
	notifications map[string][]domain.Notification
	notifChannels map[string][]domain.NotificationChannel
	memories      map[string][]domain.ProjectMemory
	domains       map[string][]domain.ProjectDomain
	invitations   map[string]domain.OrgInvitation
	auditLogs     map[string][]domain.AuditLog
	mcpServers    map[string][]domain.MCPServer
	styles        map[string]domain.ProjectStyle
	aiUsage       []domain.AIUsageEvent
	plans         map[string]domain.BillingPlan
	subscriptions map[string]domain.OrgSubscription
	engines       []domain.AIEngine
	enginePrices  map[string][]domain.EnginePrice
	usageCharges  []domain.UsageCharge
	chargeSeen    map[string]domain.UsageCharge
	nextLogID     int64
	realWorker    bool

	accountTokens  map[string]memAccountToken
	platformRoles  map[string]string
	platformAudits []domain.PlatformAuditLog
	authzRoles     []domain.AuthzRole
	authzPerms     []domain.AuthzPermission
	authzDirect    map[string][]string
	authzVersion   int
	authzRevisions []domain.AuthzRevision
	previewRoutes  map[string]domain.PreviewRoute
	sandboxLeases  map[string]domain.SandboxLease
}

// NewMemStore 初始化内存仓储并写入与设计稿一致的演示种子数据。
func NewMemStore(runner pipeline.JobRunner) *MemStore {
	if runner == nil {
		runner = pipeline.NewMockRunner()
	}
	m := &MemStore{
		runner:        runner,
		users:         make(map[string]memUser),
		usersByEmail:  make(map[string]string),
		orgs:          make(map[string]domain.Organization),
		members:       make(map[string][]auth.OrgMember),
		sessions:      make(map[string]memSession),
		secrets:       make(map[string]memSecret),
		llmProviders:  make(map[string][]domain.OrgLLMProvider),
		ledger:        make(map[string][]domain.UsageLedgerEntry),
		ledgerSeen:    make(map[string]domain.UsageLedgerEntry),
		projects:      make(map[string]domain.Project),
		envs:          make(map[string]domain.ProjectEnvironment),
		resources:     make(map[string]domain.ProjectResource),
		targets:       make(map[string]domain.ProjectDeployTarget),
		envVars:       make(map[string]domain.ProjectEnvVar),
		activities:    make(map[string][]domain.ProjectActivity),
		requirements:  make(map[string]domain.Requirement),
		runs:          make(map[string][]domain.RequirementRun),
		fileChanges:   make(map[string][]domain.FileChange),
		testRuns:      make(map[string][]domain.TestRun),
		reports:       make(map[string][]domain.AcceptanceReport),
		checkItems:    make(map[string][]domain.AcceptanceCheckItem),
		deployments:   make(map[string]domain.Deployment),
		jobs:          make(map[string]domain.Job),
		jobLogs:       make(map[string][]domain.JobLog),
		agentSessions: make(map[string]domain.AgentSession),
		schedules:     make(map[string]*memJobSchedule),
		attachments:   make(map[string][]domain.RequirementAttachment),
		artifacts:     make(map[string][]domain.AcceptanceArtifact),
		annotations:   make(map[string][]domain.PreviewAnnotation),
		shareLinks:    make(map[string]domain.PreviewShareLink),
		notifications: make(map[string][]domain.Notification),
		notifChannels: make(map[string][]domain.NotificationChannel),
		memories:      make(map[string][]domain.ProjectMemory),
		domains:       make(map[string][]domain.ProjectDomain),
		invitations:   make(map[string]domain.OrgInvitation),
		auditLogs:     make(map[string][]domain.AuditLog),
		mcpServers:    make(map[string][]domain.MCPServer),
		accountTokens: make(map[string]memAccountToken),
		plans:         make(map[string]domain.BillingPlan),
		subscriptions: make(map[string]domain.OrgSubscription),
		enginePrices:  make(map[string][]domain.EnginePrice),
		chargeSeen:    make(map[string]domain.UsageCharge),
		nextLogID:     1,
		platformRoles: make(map[string]string),
		authzDirect:   make(map[string][]string),
		previewRoutes: make(map[string]domain.PreviewRoute),
		sandboxLeases: make(map[string]domain.SandboxLease),
	}
	m.seed()
	// 内存存储仅用于单测/本地演示：预置演示账号为系统管理员，便于联调平台管理端。
	m.platformRoles["01940000-0000-7000-8000-000000000001"] = "system_admin"
	return m
}

// EnableRealWorker 启用真实异步流水线模式，新建任务将直接进入 queued 状态由 Worker 处理。
func (m *MemStore) EnableRealWorker() {
	m.mu.Lock()
	m.realWorker = true
	m.mu.Unlock()
}

func (m *MemStore) seed() {
	now := time.Now()
	hash, _ := auth.HashPassword("matrix2026")
	uid := "01940000-0000-7000-8000-000000000001"
	oid := "01940000-0000-7000-8000-000000000010"

	m.users[uid] = memUser{
		user:         domain.User{ID: uid, Email: "yaoji@acme.dev", DisplayName: "yaoji", CreatedAt: now.Add(-15 * 24 * time.Hour)},
		passwordHash: hash,
	}
	m.usersByEmail["yaoji@acme.dev"] = uid

	m.orgs[oid] = domain.Organization{
		ID:                   oid,
		Slug:                 "acme-cloud",
		Name:                 "Acme Cloud Labs",
		CreditsBalanceMicros: 12_480 * billing.MicrosPerCredit,
		Settings: map[string]any{
			"ai_engine":            "builtin",
			"default_model":        "gemini-3-pro",
			"auto_fix_retries":     3,
			"task_timeout_minutes": 30,
			"plan_before_code":     true,
			"queue_paused":         false,
			"worker_concurrency":   4,
		},
		CreatedAt: now.Add(-15 * 24 * time.Hour),
	}
	m.members[oid] = []auth.OrgMember{
		{UserID: uid, Email: "yaoji@acme.dev", DisplayName: "yaoji", Role: "owner", JoinedAt: now.Add(-15 * 24 * time.Hour)},
		{UserID: "01940000-0000-7000-8000-000000000002", Email: "lin@acme.dev", DisplayName: "Lin Chen", Role: "admin", JoinedAt: now.Add(-10 * 24 * time.Hour)},
	}

	m.llmProviders[oid] = []domain.OrgLLMProvider{
		{ID: db.NewUUIDv7(), OrganizationID: oid, ProviderType: "gemini", DisplayName: "Google Gemini Primary", DefaultModel: "gemini-3-pro", IsDefault: true, Enabled: true, CreatedAt: now},
		{ID: db.NewUUIDv7(), OrganizationID: oid, ProviderType: "openai_compat", DisplayName: "OpenRouter / DeepSeek", BaseURL: "https://openrouter.ai/api/v1", DefaultModel: "deepseek-r1", Enabled: true, CreatedAt: now},
	}

	m.ledger[oid] = []domain.UsageLedgerEntry{
		{ID: db.NewUUIDv7(), OrganizationID: oid, EntryType: "credit_grant", AmountMicros: 12_500 * billing.MicrosPerCredit, BalanceAfterMicros: 12_500 * billing.MicrosPerCredit, Quantity: 12500, Unit: "credits", IdempotencyKey: "seed-grant", CreatedAt: now.Add(-10 * 24 * time.Hour)},
		{ID: db.NewUUIDv7(), OrganizationID: oid, EntryType: "sandbox_usage", AmountMicros: -20 * billing.MicrosPerCredit, BalanceAfterMicros: 12_480 * billing.MicrosPerCredit, Quantity: 600, Unit: "seconds", IdempotencyKey: "seed-sbx", CreatedAt: now.Add(-2 * time.Hour)},
	}

	p1ID := "01940000-0000-7000-8000-000000000101"
	p2ID := "01940000-0000-7000-8000-000000000102"
	p3ID := "01940000-0000-7000-8000-000000000103"

	m.projects[p1ID] = domain.Project{
		ID: p1ID, OrganizationID: oid, Slug: "shop-web", Name: "商城前台", Description: "面向 C 端用户的电商前台，包含商品浏览、购物车、下单支付与会员中心。",
		AvatarColor: "indigo", TechStack: []string{"Go 1.27", "Lit 3", "PostgreSQL"},
		RepoProvider: "github",
		Repositories: []domain.ProjectRepository{
			{ID: "01940000-0000-7000-8000-000000001101", OrganizationID: oid, ProjectID: p1ID, Name: "shop-web", RepoURL: "https://github.com/acme/shop-web.git", MountPath: "shop-web", IsPrimary: true, LastCommitSHA: "a3f9c21", CreatedAt: now, UpdatedAt: now},
			{ID: "01940000-0000-7000-8000-000000001102", OrganizationID: oid, ProjectID: p1ID, Name: "shop-api", RepoURL: "https://github.com/acme/shop-api.git", MountPath: "shop-api", IsPrimary: false, LastCommitSHA: "b7e2d10", CreatedAt: now, UpdatedAt: now},
		},
		DefaultBranch: "main", BranchPrefix: "matrix/req-", ProjectType: "web",
		RepoAuthType: "token", LastCommitSHA: "a3f9c21", InstallCmd: "npm --prefix shop-web/web ci && go mod download",
		BuildCmd: "npm --prefix shop-web/web run build && go build ./...", TestCmd: "go test -race ./...",
		DockerfileMode: "auto", AgentMode: "builtin",
		CodingGuidelines: "# 项目约定\n- 严格使用 Go 1.27 现代语法\n- Lit 组件使用 mx- 前缀与 --mx-* 令牌",
		CommitSpark:      []int{2, 4, 3, 6, 4, 5, 8}, CreatedAt: now.Add(-14 * 24 * time.Hour), UpdatedAt: now,
	}
	m.projects[p2ID] = domain.Project{
		ID: p2ID, OrganizationID: oid, Slug: "admin-console", Name: "运营后台", Description: "内部运营管理系统：商品、订单、营销活动与权限管理。",
		AvatarColor: "emerald", TechStack: []string{"Go 1.27", "TypeScript", "PostgreSQL"},
		RepoProvider: "gitlab",
		Repositories: []domain.ProjectRepository{
			{ID: "01940000-0000-7000-8000-000000001103", OrganizationID: oid, ProjectID: p2ID, Name: "admin-console", RepoURL: "https://gitlab.acme.internal/ops/admin-console.git", MountPath: "admin-console", IsPrimary: true, CreatedAt: now, UpdatedAt: now},
		},
		DefaultBranch: "main", BranchPrefix: "matrix/req-", ProjectType: "web",
		DockerfileMode: "auto", AgentMode: "builtin",
		CommitSpark: []int{4, 3, 7, 5, 8, 6, 9}, CreatedAt: now.Add(-12 * 24 * time.Hour), UpdatedAt: now,
	}
	m.projects[p3ID] = domain.Project{
		ID: p3ID, OrganizationID: oid, Slug: "bi-dashboard", Name: "数据看板", Description: "经营数据可视化大屏，汇总销售、流量与用户增长指标。",
		AvatarColor: "amber", TechStack: []string{"Lit 3", "Go 1.27", "PostgreSQL"},
		RepoProvider: "github",
		Repositories: []domain.ProjectRepository{
			{ID: "01940000-0000-7000-8000-000000001104", OrganizationID: oid, ProjectID: p3ID, Name: "bi-dashboard", RepoURL: "https://github.com/acme/bi-dashboard.git", MountPath: "bi-dashboard", IsPrimary: true, CreatedAt: now, UpdatedAt: now},
		},
		DefaultBranch: "main", BranchPrefix: "matrix/req-", ProjectType: "web",
		DockerfileMode: "auto", AgentMode: "cli", AgentCLIDriver: "codex",
		CommitSpark: []int{1, 2, 1, 4, 2, 6, 4}, CreatedAt: now.Add(-8 * 24 * time.Hour), UpdatedAt: now,
	}

	envProdID := "01940000-0000-7000-8000-000000000201"
	envStgID := "01940000-0000-7000-8000-000000000202"
	m.envs[envProdID] = domain.ProjectEnvironment{ID: envProdID, OrganizationID: oid, ProjectID: p1ID, Name: "生产", Kind: "production", URL: "https://shop.acme.local", Port: 8080, Replicas: 2, CPU: "1 CPU", MemoryMB: 1024, Status: "running", CreatedAt: now}
	m.envs[envStgID] = domain.ProjectEnvironment{ID: envStgID, OrganizationID: oid, ProjectID: p1ID, Name: "预发", Kind: "staging", URL: "https://staging.acme.local", Port: 4100, Replicas: 1, CPU: "0.5 CPU", MemoryMB: 512, Status: "running", CreatedAt: now}

	resPG := "01940000-0000-7000-8000-000000000301"
	resS3 := "01940000-0000-7000-8000-000000000302"
	m.resources[resPG] = domain.ProjectResource{ID: resPG, OrganizationID: oid, ProjectID: p1ID, Name: "PostgreSQL", ResourceType: "database", Engine: "postgres", Purpose: "主数据库", Version: "16.4", ProvisionMode: "sandbox_sidecar", EnvInjectKey: "DATABASE_URL", MigrateCmd: "go run ./cmd/migrate", Health: "healthy", CreatedAt: now}
	m.resources[resS3] = domain.ProjectResource{ID: resS3, OrganizationID: oid, ProjectID: p1ID, Name: "MinIO / S3", ResourceType: "object_storage", Engine: "minio", Purpose: "对象存储", Version: "2026.1", ProvisionMode: "sandbox_sidecar", EnvInjectKey: "S3_ENDPOINT", Health: "healthy", CreatedAt: now}

	tgtBG := "01940000-0000-7000-8000-000000000401"
	m.targets[tgtBG] = domain.ProjectDeployTarget{ID: tgtBG, OrganizationID: oid, ProjectID: p1ID, EnvironmentID: envProdID, Name: "Docker 本地容器", Provider: "docker_local", Config: map[string]any{}, IsActive: true, CreatedAt: now}

	m.envVars["ev1"] = domain.ProjectEnvVar{ID: "ev1", OrganizationID: oid, ProjectID: p1ID, Key: "DATABASE_URL", IsSecret: true, Value: "postgres://••••••@db:5432/shop_db", SourceResourceID: resPG, CreatedAt: now}
	m.envVars["ev2"] = domain.ProjectEnvVar{ID: "ev2", OrganizationID: oid, ProjectID: p1ID, Key: "S3_ENDPOINT", IsSecret: false, Value: "http://minio:9000", SourceResourceID: resS3, CreatedAt: now}

	// 需求种子（覆盖草稿、开发中、测试中、待验收、已验收、已部署全部 6 列）
	req24ID := "01940000-0000-7000-8000-000000000524"
	req27ID := "01940000-0000-7000-8000-000000000527"
	req25ID := "01940000-0000-7000-8000-000000000525"
	req33ID := "01940000-0000-7000-8000-000000000533"
	req26ID := "01940000-0000-7000-8000-000000000526"
	req23ID := "01940000-0000-7000-8000-000000000523"

	m.requirements[req33ID] = domain.Requirement{ID: req33ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 33, Title: "商品收藏夹支持分组", Priority: "P2", Status: domain.StatusDraft, BranchName: "matrix/req-33", CreatedAt: now.Add(-24 * time.Hour), UpdatedAt: now}
	m.requirements[req27ID] = domain.Requirement{ID: req27ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 27, Title: "购物车优惠券叠加", Description: "支持满减券与折扣券叠加，同类券自动互斥选最优。", Priority: "P0", Status: domain.StatusDeveloping, BranchName: "matrix/req-27", CurrentRound: 1, CreatedAt: now.Add(-15 * time.Minute), UpdatedAt: now}
	m.requirements[req26ID] = domain.Requirement{ID: req26ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 26, Title: "订单列表分页与筛选", Priority: "P1", Status: domain.StatusTesting, BranchName: "matrix/req-26", CurrentRound: 2, CreatedAt: now.Add(-30 * time.Minute), UpdatedAt: now}
	m.requirements[req24ID] = domain.Requirement{ID: req24ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 24, Title: "手机号验证码登录", Description: "支持 11 位手机号验证码登录、60s 倒计时恢复及错误提示。", Priority: "P0", Status: domain.StatusReviewing, BranchName: "matrix/req-24", CurrentRound: 2, LatestCommitSHA: "7c3e91b", CreatedAt: now.Add(-5 * time.Hour), UpdatedAt: now}
	m.requirements[req25ID] = domain.Requirement{ID: req25ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 25, Title: "地址簿默认地址设置", Priority: "P1", Status: domain.StatusAccepted, BranchName: "matrix/req-25", CurrentRound: 1, CreatedAt: now.Add(-8 * time.Hour), UpdatedAt: now}
	m.requirements[req23ID] = domain.Requirement{ID: req23ID, OrganizationID: oid, ProjectID: p1ID, SeqNumber: 23, Title: "商品搜索联想词", Priority: "P1", Status: domain.StatusDeployed, BranchName: "matrix/req-23", CurrentRound: 1, CreatedAt: now.Add(-48 * time.Hour), UpdatedAt: now}

	run27ID := db.NewUUIDv7()
	m.runs[req27ID] = []domain.RequirementRun{{
		ID: run27ID, OrganizationID: oid, RequirementID: req27ID, RoundNo: 1, Phase: "develop",
		CurrentAction: "编辑 internal/cart/coupon.go", AgentMode: "builtin", LLMProvider: "gemini", LLMModel: "gemini-3-pro",
		Status: "running", ToolCalls: 23, Additions: 126, Deletions: 18, CreatedAt: now.Add(-3 * time.Minute),
	}}
	m.fileChanges[run27ID] = []domain.FileChange{
		{ID: db.NewUUIDv7(), RunID: run27ID, Path: "internal/cart/coupon.go", ChangeType: "modified", Additions: 22, Deletions: 9, Patch: "@@ -41,4 +41,6 @@\n- return applySingle(subtotal, coupons[0])\n+ stack := ResolveStack(coupons)\n+ return ApplyStack(subtotal, stack)"},
		{ID: db.NewUUIDv7(), RunID: run27ID, Path: "internal/cart/stack.go", ChangeType: "added", Additions: 84, Deletions: 0, Patch: "+func ResolveStack(coupons []Coupon) Stack { ... }"},
	}

	run24ID := db.NewUUIDv7()
	m.runs[req24ID] = []domain.RequirementRun{{
		ID: run24ID, OrganizationID: oid, RequirementID: req24ID, RoundNo: 2, Phase: "refine",
		Instruction: "验证码倒计时结束后按钮未恢复", AgentMode: "builtin", LLMProvider: "gemini", LLMModel: "gemini-3-pro",
		Status: "succeeded", CommitSHA: "7c3e91b", ToolCalls: 14, Additions: 38, Deletions: 12,
		Summary: "已修复倒计时器状态清理与按钮禁用恢复逻辑，18/18 自动化测试通过。", CreatedAt: now.Add(-2 * time.Hour),
	}}
	m.testRuns[req24ID] = []domain.TestRun{{ID: db.NewUUIDv7(), RequirementID: req24ID, RunID: run24ID, Attempt: 2, Status: "passed", Passed: 18, Failed: 0, Total: 18, DurationMS: 48000, CreatedAt: now.Add(-2 * time.Hour)}}
	m.reports[req24ID] = []domain.AcceptanceReport{{
		ID: db.NewUUIDv7(), OrganizationID: oid, RequirementID: req24ID, RunID: run24ID, RoundNo: 2,
		GitCommitSHA: "7c3e91b", PreviewURL: "/preview/" + req24ID,
		AIChangeSummary: "根据上轮驳回反馈修复倒计时结束后重发按钮恢复问题，并补充 Playwright E2E 验证。",
		Decision:        "pending", CreatedAt: now.Add(-2 * time.Hour),
	}}
	fixedRound := 2
	m.checkItems[req24ID] = []domain.AcceptanceCheckItem{
		{ID: db.NewUUIDv7(), RequirementID: req24ID, SortOrder: 1, Title: "输入 11 位手机号后可获取验证码", AIStatus: "done", Confirmed: true},
		{ID: db.NewUUIDv7(), RequirementID: req24ID, SortOrder: 2, Title: "倒计时 60 秒，结束后按钮恢复可点击", AIStatus: "done", Confirmed: true, FixedInRound: &fixedRound},
		{ID: db.NewUUIDv7(), RequirementID: req24ID, SortOrder: 3, Title: "验证码错误时给出明确提示，不清空手机号", AIStatus: "done", Confirmed: false},
	}

	dep1ID := db.NewUUIDv7()
	m.deployments[dep1ID] = domain.Deployment{
		ID: dep1ID, OrganizationID: oid, ProjectID: p1ID, EnvironmentID: envProdID, DeployTargetID: tgtBG,
		RequirementIDs: []string{req23ID}, CommitSHA: "e71b0d4", VersionTag: "v1.8.2", Slot: "green", Status: "active",
		Steps: []domain.DeploymentStep{
			{Name: "拉取合并分支", Status: "done", DurationMS: 3000},
			{Name: "构建 Go 1.27 + Lit 3 产物", Status: "done", DurationMS: 34000},
			{Name: "轮询 /api/health (3/3)", Status: "done", DurationMS: 6000},
			{Name: "健康检查与路由生效", Status: "done", DurationMS: 100},
		},
		DurationMS: 98000, CreatedAt: now.Add(-2 * time.Hour),
	}

	job27ID := "job_8f2a91"
	m.jobs[job27ID] = domain.Job{
		ID: job27ID, OrganizationID: oid, ProjectID: p1ID, RequirementID: req27ID, Kind: "develop",
		Title: "AI 开发 · #27 购物车优惠券叠加", Status: "running", Progress: 65, StartedAt: &now, CreatedAt: now.Add(-3 * time.Minute),
	}
	for _, l := range m.runner.BuildDevelopScript(m.requirements[req27ID], 1, "支持满减与折扣叠加") {
		m.jobLogs[job27ID] = append(m.jobLogs[job27ID], domain.JobLog{ID: m.nextLogID, JobID: job27ID, TS: now, Kind: l.Kind, Text: l.Text})
		m.nextLogID++
	}

	m.activities[p1ID] = []domain.ProjectActivity{
		{ID: db.NewUUIDv7(), OrganizationID: oid, ProjectID: p1ID, ActivityType: "deploy", Summary: "v1.8.2 已部署到生产，包含 #23", CreatedAt: now.Add(-2 * time.Hour)},
		{ID: db.NewUUIDv7(), OrganizationID: oid, ProjectID: p1ID, ActivityType: "review", Summary: "#24 手机号验证码登录 进入待验收，预览地址已生成", CreatedAt: now.Add(-5 * time.Hour)},
	}

	m.seedBilling(oid, now)
}

func (m *MemStore) RegisterUserWithDefaultOrg(_ context.Context, email, passwordHash, displayName, orgName, orgSlug string, initialCreditsMicros int64) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.usersByEmail[email]; exists {
		return "", "", apperr.Conflict("EMAIL_EXISTS", "该邮箱已被注册")
	}
	uid := db.NewUUIDv7()
	oid := db.NewUUIDv7()
	now := time.Now()
	m.users[uid] = memUser{user: domain.User{ID: uid, Email: email, DisplayName: displayName, CreatedAt: now}, passwordHash: passwordHash}
	m.usersByEmail[email] = uid
	m.orgs[oid] = domain.Organization{ID: oid, Slug: orgSlug, Name: orgName, CreditsBalanceMicros: initialCreditsMicros, Settings: map[string]any{"ai_engine": "builtin"}, IsPersonal: true, CreatedAt: now}
	m.members[oid] = []auth.OrgMember{{UserID: uid, Email: email, DisplayName: displayName, Role: "owner", JoinedAt: now}}
	return uid, oid, nil
}

func (m *MemStore) FindUserByEmail(_ context.Context, email string) (string, string, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	uid, ok := m.usersByEmail[email]
	if !ok {
		return "", "", "", apperr.NotFound("用户不存在")
	}
	u := m.users[uid]
	return u.user.ID, u.passwordHash, u.user.DisplayName, nil
}

func (m *MemStore) CreateSession(_ context.Context, userID, orgID string, tokenHash []byte, _, _ string, expiresAt time.Time) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sid := db.NewUUIDv7()
	m.sessions[string(tokenHash)] = memSession{userID: userID, orgID: orgID, exp: expiresAt}
	return sid, nil
}

func (m *MemStore) ResolveSession(_ context.Context, tokenHash []byte) (*auth.OrgContext, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.sessions[string(tokenHash)]
	if !ok || time.Now().After(sess.exp) {
		return nil, apperr.Unauthorized("会话无效")
	}
	u := m.users[sess.userID].user
	org, ok := m.orgs[sess.orgID]
	if !ok {
		return nil, apperr.Unauthorized("会话无效")
	}
	role := ""
	for _, mem := range m.members[sess.orgID] {
		if mem.UserID == sess.userID {
			role = mem.Role
			break
		}
	}
	if role == "" {
		return nil, apperr.Unauthorized("会话无效")
	}
	status := org.Status
	if status == "" {
		status = "active"
	}
	return &auth.OrgContext{UserID: u.ID, Email: u.Email, DisplayName: u.DisplayName, OrganizationID: org.ID, OrgName: org.Name, Role: role, PlatformRole: m.platformRoles[sess.userID], OrgStatus: status}, nil
}

func (m *MemStore) SwitchSessionOrg(_ context.Context, tokenHash []byte, orgID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.sessions[string(tokenHash)]
	if !ok || time.Now().After(sess.exp) {
		return apperr.Unauthorized("会话无效")
	}
	if _, ok := m.orgs[orgID]; !ok {
		return apperr.Forbidden("您不是目标组织的成员，无法切换")
	}
	isMember := false
	for _, mem := range m.members[orgID] {
		if mem.UserID == sess.userID {
			isMember = true
			break
		}
	}
	if !isMember {
		return apperr.Forbidden("您不是目标组织的成员，无法切换")
	}
	sess.orgID = orgID
	m.sessions[string(tokenHash)] = sess
	return nil
}

func (m *MemStore) DeleteSession(_ context.Context, tokenHash []byte) error {
	m.mu.Lock()
	delete(m.sessions, string(tokenHash))
	m.mu.Unlock()
	return nil
}

func (m *MemStore) ListUserOrgs(_ context.Context, userID string) ([]domain.Organization, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Organization
	for oid, list := range m.members {
		for _, mem := range list {
			if mem.UserID == userID {
				out = append(out, m.orgs[oid])
			}
		}
	}
	return out, nil
}

func (m *MemStore) ListOrgMembers(_ context.Context, orgID string) ([]auth.OrgMember, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.members[orgID]
	out := make([]auth.OrgMember, len(src))
	copy(out, src)
	for i := range out {
		if mu, ok := m.users[out[i].UserID]; ok {
			out[i].Email = mu.user.Email
			out[i].DisplayName = mu.user.DisplayName
			out[i].PendingActivation = mu.passwordHash == ""
		}
	}
	return out, nil
}

func (m *MemStore) SaveSecret(_ context.Context, orgID, projectID, scope, kind, name string, ciphertext, nonce []byte, expiresAt *time.Time, _ string) (domain.SecretMeta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := db.NewUUIDv7()
	meta := domain.SecretMeta{ID: id, OrganizationID: orgID, ProjectID: projectID, Scope: scope, Kind: kind, Name: name, ExpiresAt: expiresAt, CreatedAt: time.Now()}
	m.secrets[id] = memSecret{meta: meta, ciphertext: ciphertext, nonce: nonce}
	return meta, nil
}

func (m *MemStore) ListSecrets(_ context.Context, orgID string) ([]domain.SecretMeta, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.SecretMeta
	for _, s := range m.secrets {
		if s.meta.OrganizationID == orgID {
			out = append(out, s.meta)
		}
	}
	return out, nil
}

func (m *MemStore) GetEncryptedSecret(_ context.Context, orgID, secretID string) ([]byte, []byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.secrets[secretID]
	if !ok || s.meta.OrganizationID != orgID {
		return nil, nil, apperr.NotFound("密钥不存在")
	}
	return s.ciphertext, s.nonce, nil
}

func (m *MemStore) GetOrgCreditsBalance(_ context.Context, orgID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	org, ok := m.orgs[orgID]
	if !ok {
		return 0, apperr.NotFound("组织不存在")
	}
	return org.CreditsBalanceMicros, nil
}

func (m *MemStore) AppendLedgerEntry(_ context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.ledgerSeen[entry.IdempotencyKey]; ok {
		return prev, nil
	}
	org, ok := m.orgs[entry.OrganizationID]
	if !ok {
		return domain.UsageLedgerEntry{}, apperr.NotFound("组织不存在")
	}
	org.CreditsBalanceMicros += entry.AmountMicros
	m.orgs[entry.OrganizationID] = org
	entry.ID = db.NewUUIDv7()
	entry.BalanceAfterMicros = org.CreditsBalanceMicros
	entry.CreatedAt = time.Now()
	m.ledgerSeen[entry.IdempotencyKey] = entry
	m.ledger[entry.OrganizationID] = append([]domain.UsageLedgerEntry{entry}, m.ledger[entry.OrganizationID]...)
	return entry, nil
}

func (m *MemStore) ListLedgerEntries(_ context.Context, orgID string, limit int) ([]domain.UsageLedgerEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.ledger[orgID]
	if len(list) > limit {
		list = list[:limit]
	}
	return slices.Clone(list), nil
}

func (m *MemStore) GetDashboard(_ context.Context, orgID string) (DashboardSummary, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var sum DashboardSummary
	for _, p := range m.projects {
		if p.OrganizationID == orgID {
			sum.ProjectCount++
		}
	}
	for _, r := range m.requirements {
		if r.OrganizationID != orgID {
			continue
		}
		if r.Status == domain.StatusReviewing {
			sum.PendingReviewCount++
			sum.PendingReviewItems = append(sum.PendingReviewItems, r)
		} else if r.Status == domain.StatusDeveloping || r.Status == domain.StatusTesting || r.Status == domain.StatusFailed {
			sum.ActiveReqCount++
			sum.InProgressItems = append(sum.InProgressItems, r)
		}
	}
	for _, d := range m.deployments {
		if d.OrganizationID == orgID {
			sum.TodayDeployCount++
			sum.RecentDeployments = append(sum.RecentDeployments, d)
		}
	}
	for _, j := range m.jobs {
		if j.OrganizationID == orgID && j.Status == "running" {
			sum.ActiveJobs = append(sum.ActiveJobs, j)
		}
	}
	return sum, nil
}

func (m *MemStore) enrichRequirementTokensLocked(r *domain.Requirement) {
	var runIn, runOut int64
	for _, run := range m.runs[r.ID] {
		runIn += run.TokenInput
		runOut += run.TokenOutput
	}
	var sessIn, sessOut int64
	for _, sess := range m.agentSessions {
		if sess.OrganizationID == r.OrganizationID && sess.ScopeType == "requirement" && sess.ScopeID == r.ID {
			sessIn = max(sessIn, sess.TotalInputTokens)
			sessOut = max(sessOut, sess.TotalOutputTokens)
		}
	}
	r.TokenInput = max(runIn, sessIn)
	r.TokenOutput = max(runOut, sessOut)
	r.TokenTotal = r.TokenInput + r.TokenOutput
}

func (m *MemStore) enrichProjectTokensLocked(p *domain.Project) {
	var totalIn, totalOut int64
	for _, req := range m.requirements {
		if req.OrganizationID == p.OrganizationID && req.ProjectID == p.ID {
			r := req
			m.enrichRequirementTokensLocked(&r)
			totalIn += r.TokenInput
			totalOut += r.TokenOutput
		}
	}
	for _, sess := range m.agentSessions {
		if sess.OrganizationID == p.OrganizationID && sess.ProjectID == p.ID && sess.ScopeType == "deployment" {
			totalIn += sess.TotalInputTokens
			totalOut += sess.TotalOutputTokens
		}
	}
	p.TokenInput = totalIn
	p.TokenOutput = totalOut
	p.TokenTotal = totalIn + totalOut
}

func (m *MemStore) ListProjects(_ context.Context, orgID string) ([]domain.Project, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Project
	for _, p := range m.projects {
		if p.OrganizationID == orgID {
			proj := p
			m.enrichProjectTokensLocked(&proj)
			out = append(out, proj)
		}
	}
	return out, nil
}

func (m *MemStore) GetProjectDetail(_ context.Context, orgID, projectID string) (*ProjectDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.projects[projectID]
	if !ok || p.OrganizationID != orgID {
		return nil, apperr.NotFound("项目不存在")
	}
	m.enrichProjectTokensLocked(&p)
	det := &ProjectDetail{Project: p, Activities: slices.Clone(m.activities[projectID])}
	for _, e := range m.envs {
		if e.ProjectID == projectID {
			det.Environments = append(det.Environments, e)
		}
	}
	for _, r := range m.resources {
		if r.ProjectID == projectID {
			det.Resources = append(det.Resources, r)
		}
	}
	for _, t := range m.targets {
		if t.ProjectID == projectID {
			det.DeployTargets = append(det.DeployTargets, t)
		}
	}
	for _, v := range m.envVars {
		if v.ProjectID == projectID {
			det.EnvVars = append(det.EnvVars, v)
		}
	}
	for _, req := range m.requirements {
		if req.ProjectID == projectID {
			r := req
			m.enrichRequirementTokensLocked(&r)
			det.Requirements = append(det.Requirements, r)
		}
	}
	for _, d := range m.deployments {
		if d.ProjectID == projectID {
			det.Deployments = append(det.Deployments, d)
		}
	}
	det.Memories = slices.Clone(m.memories[projectID])
	det.Domains = slices.Clone(m.domains[projectID])
	if st, ok := m.styles[projectID]; ok && st.OrganizationID == orgID {
		cp := st
		cp.ReferenceImages = slices.Clone(st.ReferenceImages)
		det.Style = &cp
	}
	return det, nil
}

// ProjectSlugExists 检查活跃项目 slug 是否已在全平台被占用。
func (m *MemStore) ProjectSlugExists(_ context.Context, slug string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.projects {
		if p.Slug == slug {
			return true, nil
		}
	}
	return false, nil
}

// GetProjectBySlug 按全平台唯一的活跃项目 slug 定位项目。
func (m *MemStore) GetProjectBySlug(_ context.Context, slug string) (domain.Project, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.projects {
		if p.Slug == slug {
			cp := p
			m.enrichProjectTokensLocked(&cp)
			return cp, nil
		}
	}
	return domain.Project{}, apperr.NotFound("项目不存在")
}

func (m *MemStore) CreateProject(_ context.Context, p domain.Project, envs []domain.ProjectEnvironment, res []domain.ProjectResource, targets []domain.ProjectDeployTarget) (domain.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID == "" {
		p.ID = db.NewUUIDv7()
	}
	for _, ex := range m.projects {
		if ex.ID != p.ID && ex.Slug == p.Slug && p.Slug != "" {
			return domain.Project{}, fmt.Errorf("项目标识（%s）已被其他项目占用，请更换 slug", p.Slug)
		}
	}
	now := time.Now()
	p.CreatedAt = now
	p.UpdatedAt = now
	p.Repositories = normalizeProjectRepos(p.OrganizationID, p.ID, p.Repositories)
	if len(envs) == 0 {
		envs = []domain.ProjectEnvironment{
			{ID: db.NewUUIDv7(), OrganizationID: p.OrganizationID, ProjectID: p.ID, Name: "preview", Kind: "preview", Status: "stopped", CreatedAt: now},
			{ID: db.NewUUIDv7(), OrganizationID: p.OrganizationID, ProjectID: p.ID, Name: "production", Kind: "production", Status: "stopped", CreatedAt: now},
		}
	}
	m.projects[p.ID] = p
	for _, e := range envs {
		if e.ID == "" {
			e.ID = db.NewUUIDv7()
		}
		e.OrganizationID = p.OrganizationID
		e.ProjectID = p.ID
		m.envs[e.ID] = e
	}
	for _, r := range res {
		if r.ID == "" {
			r.ID = db.NewUUIDv7()
		}
		r.OrganizationID = p.OrganizationID
		r.ProjectID = p.ID
		m.resources[r.ID] = r
	}
	for _, t := range targets {
		if t.ID == "" {
			t.ID = db.NewUUIDv7()
		}
		t.OrganizationID = p.OrganizationID
		t.ProjectID = p.ID
		m.targets[t.ID] = t
	}
	return p, nil
}

func (m *MemStore) UpdateProject(_ context.Context, orgID, projectID string, patch map[string]any) (domain.Project, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[projectID]
	if !ok || p.OrganizationID != orgID {
		return domain.Project{}, apperr.NotFound("项目不存在")
	}
	if v, ok := patch["name"].(string); ok {
		p.Name = v
	}
	if v, ok := patch["description"].(string); ok {
		p.Description = v
	}
	if v, ok := patch["project_type"].(string); ok && strings.TrimSpace(v) != "" {
		p.ProjectType = v
	}
	if v, ok := patch["repo_provider"].(string); ok {
		p.RepoProvider = v
	}
	if v, ok := patch["repo_auth_type"].(string); ok {
		p.RepoAuthType = v
	}
	if repos, ok := patch["repositories"].([]domain.ProjectRepository); ok {
		p.Repositories = normalizeProjectRepos(orgID, projectID, repos)
	}
	if v, ok := patch["default_branch"].(string); ok {
		p.DefaultBranch = v
	}
	if v, ok := patch["agent_mode"].(string); ok {
		p.AgentMode = v
	}
	if v, ok := patch["install_cmd"].(string); ok {
		p.InstallCmd = v
	}
	if v, ok := patch["build_cmd"].(string); ok {
		p.BuildCmd = v
	}
	if v, ok := patch["test_cmd"].(string); ok {
		p.TestCmd = v
	}
	if v, ok := patch["coding_guidelines"].(string); ok {
		p.CodingGuidelines = v
	}
	if v, ok := patch["runtime_image"].(string); ok {
		p.RuntimeImage = v
	}
	if ts, ok := patch["tech_stack"].([]string); ok {
		p.TechStack = ts
	}
	p.UpdatedAt = time.Now()
	m.projects[projectID] = p
	return p, nil
}

func (m *MemStore) AddProjectRepository(_ context.Context, repo domain.ProjectRepository) (domain.ProjectRepository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[repo.ProjectID]
	if !ok || p.OrganizationID != repo.OrganizationID {
		return domain.ProjectRepository{}, apperr.NotFound("项目不存在")
	}
	now := time.Now()
	if repo.ID == "" {
		repo.ID = db.NewUUIDv7()
	}
	repo.MountPath = domain.DeriveRepoMountPath(repo.RepoURL, repo.MountPath)
	if repo.Name == "" {
		repo.Name = repo.MountPath
	}
	for _, existing := range p.Repositories {
		if existing.MountPath == repo.MountPath {
			return domain.ProjectRepository{}, apperr.Conflict("MOUNT_PATH_CONFLICT", "挂载子目录已存在: "+repo.MountPath)
		}
	}
	if len(p.Repositories) == 0 {
		repo.IsPrimary = true
	}
	repo.CreatedAt = now
	repo.UpdatedAt = now
	p.Repositories = append(p.Repositories, repo)
	p.UpdatedAt = now
	m.projects[p.ID] = p
	return repo, nil
}

func (m *MemStore) DeleteProjectRepository(_ context.Context, orgID, projectID, repoID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[projectID]
	if !ok || p.OrganizationID != orgID {
		return apperr.NotFound("项目不存在")
	}
	filtered := make([]domain.ProjectRepository, 0, len(p.Repositories))
	removed := false
	for _, r := range p.Repositories {
		if r.ID == repoID {
			removed = true
			continue
		}
		filtered = append(filtered, r)
	}
	if !removed {
		return apperr.NotFound("仓库记录不存在")
	}
	if len(filtered) > 0 {
		hasPrimary := false
		for _, r := range filtered {
			if r.IsPrimary {
				hasPrimary = true
				break
			}
		}
		if !hasPrimary {
			filtered[0].IsPrimary = true
		}
	}
	p.Repositories = filtered
	p.UpdatedAt = time.Now()
	m.projects[p.ID] = p
	return nil
}

func (m *MemStore) ReplaceProjectRepositories(_ context.Context, orgID, projectID string, repos []domain.ProjectRepository) ([]domain.ProjectRepository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.projects[projectID]
	if !ok || p.OrganizationID != orgID {
		return nil, apperr.NotFound("项目不存在")
	}
	norm := normalizeProjectRepos(orgID, projectID, repos)
	p.Repositories = norm
	p.UpdatedAt = time.Now()
	m.projects[p.ID] = p
	return norm, nil
}

func normalizeProjectRepos(orgID, projectID string, repos []domain.ProjectRepository) []domain.ProjectRepository {
	now := time.Now()
	seenMount := make(map[string]int, len(repos))
	out := make([]domain.ProjectRepository, 0, len(repos))
	hasPrimary := false
	for _, r := range repos {
		urlStr := strings.TrimSpace(r.RepoURL)
		if urlStr == "" {
			continue
		}
		if r.ID == "" {
			r.ID = db.NewUUIDv7()
		}
		r.OrganizationID = orgID
		r.ProjectID = projectID
		r.RepoURL = urlStr
		mp := domain.NormalizeMountPath(r.MountPath)
		if mp == "" {
			mp = domain.DeriveRepoMountPath(urlStr, r.Name)
		}
		if count := seenMount[mp]; count > 0 {
			mp = fmt.Sprintf("%s-%d", mp, count+1)
		}
		seenMount[mp]++
		r.MountPath = mp
		if strings.TrimSpace(r.Name) == "" {
			r.Name = mp
		}
		if r.IsPrimary {
			hasPrimary = true
		}
		if r.CreatedAt.IsZero() {
			r.CreatedAt = now
		}
		r.UpdatedAt = now
		out = append(out, r)
	}
	if len(out) > 0 && !hasPrimary {
		out[0].IsPrimary = true
	}
	return out
}

func (m *MemStore) CreateResource(_ context.Context, r domain.ProjectResource) (domain.ProjectResource, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.ID == "" {
		r.ID = db.NewUUIDv7()
	}
	r.CreatedAt = time.Now()
	if r.Health == "" {
		r.Health = "healthy"
	}
	m.resources[r.ID] = r
	return r, nil
}

func (m *MemStore) CreateEnvVar(_ context.Context, v domain.ProjectEnvVar) (domain.ProjectEnvVar, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v = encryptEnvVarSecret(m.cipher, v)
	for id, existing := range m.envVars {
		if existing.OrganizationID == v.OrganizationID && existing.ProjectID == v.ProjectID && existing.Key == v.Key {
			existing.IsSecret = v.IsSecret
			existing.Value = v.Value
			m.envVars[id] = existing
			return maskEnvVarSecret(existing), nil
		}
	}
	if v.ID == "" {
		v.ID = db.NewUUIDv7()
	}
	v.CreatedAt = time.Now()
	m.envVars[v.ID] = v
	return maskEnvVarSecret(v), nil
}

func (m *MemStore) GetProjectEnvVarRaw(_ context.Context, orgID, projectID, key string) (string, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, v := range m.envVars {
		if v.OrganizationID == orgID && v.ProjectID == projectID && v.Key == key {
			return revealEnvVarSecret(m.cipher, v.Value), v.SecretID, nil
		}
	}
	return "", "", apperr.NotFound("环境变量不存在")
}

func (m *MemStore) UpdateDeployTarget(_ context.Context, orgID, projectID, provider string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.targets {
		if t.OrganizationID == orgID && t.ProjectID == projectID {
			t.Provider = provider
			m.targets[id] = t
			return nil
		}
	}
	id := db.NewUUIDv7()
	m.targets[id] = domain.ProjectDeployTarget{ID: id, OrganizationID: orgID, ProjectID: projectID, Name: provider, Provider: provider, IsActive: true, CreatedAt: time.Now()}
	return nil
}

func (m *MemStore) ListRequirements(_ context.Context, orgID, projectID string) ([]domain.Requirement, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Requirement
	for _, r := range m.requirements {
		if r.OrganizationID == orgID && (projectID == "" || r.ProjectID == projectID) {
			req := r
			m.enrichRequirementTokensLocked(&req)
			out = append(out, req)
		}
	}
	return out, nil
}

func (m *MemStore) CreateRequirement(_ context.Context, r domain.Requirement, criteria []string, startNow bool) (domain.Requirement, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	maxSeq := 0
	for _, existing := range m.requirements {
		if existing.ProjectID == r.ProjectID && existing.SeqNumber > maxSeq {
			maxSeq = existing.SeqNumber
		}
	}
	r.ID = db.NewUUIDv7()
	r.SeqNumber = maxSeq + 1
	r.BranchName = fmt.Sprintf("matrix/req-%d", r.SeqNumber)
	r.Status = domain.StatusDraft
	r.CreatedAt = time.Now()
	r.UpdatedAt = r.CreatedAt

	for idx, title := range criteria {
		m.checkItems[r.ID] = append(m.checkItems[r.ID], domain.AcceptanceCheckItem{
			ID: db.NewUUIDv7(), RequirementID: r.ID, SortOrder: idx + 1, Title: title, AIStatus: "pending",
		})
	}

	var jobID string
	if startNow {
		if m.realWorker {
			r.Status = domain.StatusPlanning
			r.CurrentRound = 1
			jobID = m.scheduleJobLocked(r, "analyze", 1, "")
		} else {
			r.Status = domain.StatusDeveloping
			r.CurrentRound = 1
			jobID = m.scheduleJobLocked(r, "develop", 1, r.Description)
		}
	}
	m.requirements[r.ID] = r
	return r, jobID, nil
}

func (m *MemStore) GetRequirementDetail(_ context.Context, orgID, reqID string) (*RequirementDetail, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.requirements[reqID]
	if !ok || r.OrganizationID != orgID {
		return nil, apperr.NotFound("需求不存在")
	}
	m.enrichRequirementTokensLocked(&r)
	det := &RequirementDetail{
		Requirement: r,
		Actions:     domain.AvailableActions(r.Status),
		Runs:        slices.Clone(m.runs[reqID]),
		TestRuns:    slices.Clone(m.testRuns[reqID]),
		Reports:     slices.Clone(m.reports[reqID]),
		CheckItems:  slices.Clone(m.checkItems[reqID]),
		Attachments: slices.Clone(m.attachments[reqID]),
		Annotations: slices.Clone(m.annotations[reqID]),
	}
	for _, rep := range det.Reports {
		det.Artifacts = append(det.Artifacts, m.artifacts[rep.ID]...)
	}
	for _, run := range det.Runs {
		det.FileChanges = append(det.FileChanges, m.fileChanges[run.ID]...)
	}
	for _, j := range m.jobs {
		if j.RequirementID == reqID && j.Status == "running" {
			det.ActiveJobID = j.ID
			break
		}
	}
	return det, nil
}

// UpsertCheckItems 批量写入或更新需求的验收标准条目及其 AI 核验状态与证据。
func (m *MemStore) UpsertCheckItems(_ context.Context, orgID, reqID string, items []domain.AcceptanceCheckItem) ([]domain.AcceptanceCheckItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requirements[reqID]
	if !ok || req.OrganizationID != orgID {
		return nil, apperr.NotFound("需求不存在")
	}
	existing := m.checkItems[reqID]
	byID := make(map[string]int, len(existing))
	for i, it := range existing {
		byID[it.ID] = i
	}
	out := make([]domain.AcceptanceCheckItem, 0, len(items))
	for i, it := range items {
		if strings.TrimSpace(it.Title) == "" {
			continue
		}
		if it.ID == "" {
			it.ID = db.NewUUIDv7()
		}
		if it.SortOrder <= 0 {
			it.SortOrder = i + 1
		}
		if strings.TrimSpace(it.AIStatus) == "" {
			it.AIStatus = "pending"
		}
		// 独立验收智能体只更新自检结论与证据，不得覆盖人工签核字段。
		it.Verdict = ""
		it.SignNote = ""
		it.SignedBy = ""
		it.CheckedAt = nil
		it.RequirementID = reqID
		if idx, found := byID[it.ID]; found {
			if it.Evidence == "" {
				it.Evidence = existing[idx].Evidence
			}
			it.Confirmed = existing[idx].Confirmed
			it.Verdict = existing[idx].Verdict
			it.SignNote = existing[idx].SignNote
			it.SignedBy = existing[idx].SignedBy
			it.CheckedAt = existing[idx].CheckedAt
			existing[idx] = it
		} else {
			if it.Verdict == "" {
				it.Verdict = "pending"
			}
			byID[it.ID] = len(existing)
			existing = append(existing, it)
		}
		out = append(out, it)
	}
	m.checkItems[reqID] = existing
	return out, nil
}

// ReplaceCheckItems 以给定顺序整表替换需求验收标准：已有条目保留 AI 证据与人工签核记录，未出现条目被删除。
func (m *MemStore) ReplaceCheckItems(_ context.Context, orgID, reqID string, items []domain.AcceptanceCheckItem) ([]domain.AcceptanceCheckItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requirements[reqID]
	if !ok || req.OrganizationID != orgID {
		return nil, apperr.NotFound("需求不存在")
	}
	old := m.checkItems[reqID]
	byID := make(map[string]domain.AcceptanceCheckItem, len(old))
	for _, it := range old {
		byID[it.ID] = it
	}
	next := make([]domain.AcceptanceCheckItem, 0, len(items))
	for _, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		var item domain.AcceptanceCheckItem
		if prev, found := byID[it.ID]; found && it.ID != "" {
			item = prev
		} else {
			item = domain.AcceptanceCheckItem{
				ID:       db.NewUUIDv7(),
				AIStatus: "pending",
				Verdict:  "pending",
			}
		}
		item.RequirementID = reqID
		item.Title = title
		item.SortOrder = len(next) + 1
		next = append(next, item)
	}
	m.checkItems[reqID] = next
	return slices.Clone(next), nil
}

// SignOffCheckItem 记录真人对某条验收标准的签核结论与说明，AI 自检状态保持不变。
func (m *MemStore) SignOffCheckItem(_ context.Context, orgID, reqID, itemID, verdict, note, signedBy string, checkedAt time.Time) (domain.AcceptanceCheckItem, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requirements[reqID]
	if !ok || req.OrganizationID != orgID {
		return domain.AcceptanceCheckItem{}, apperr.NotFound("需求不存在")
	}
	items := m.checkItems[reqID]
	for i := range items {
		if items[i].ID != itemID {
			continue
		}
		items[i].Verdict = verdict
		items[i].SignNote = strings.TrimSpace(note)
		if verdict == "pending" {
			items[i].Confirmed = false
			items[i].CheckedAt = nil
			items[i].SignedBy = ""
			items[i].SignNote = ""
		} else {
			items[i].Confirmed = verdict == "passed"
			t := checkedAt
			items[i].CheckedAt = &t
			items[i].SignedBy = signedBy
		}
		m.checkItems[reqID] = items
		return items[i], nil
	}
	return domain.AcceptanceCheckItem{}, apperr.NotFound("验收标准不存在")
}

// RecordAcceptanceDecision 将结论写入该需求最新一轮验收报告；尚未产出报告时保持无操作。
func (m *MemStore) RecordAcceptanceDecision(_ context.Context, orgID, reqID, decision, note string, reviewedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requirements[reqID]
	if !ok || req.OrganizationID != orgID {
		return apperr.NotFound("需求不存在")
	}
	reports := m.reports[reqID]
	if len(reports) == 0 {
		return nil
	}
	t := reviewedAt
	reports[0].Decision = decision
	reports[0].ReviewNote = strings.TrimSpace(note)
	reports[0].ReviewedAt = &t
	m.reports[reqID] = reports
	return nil
}

// ResetAcceptanceSignOffs 清空上一轮人工签核与报告结论，用于开始新一轮开发时重置验收状态。
func (m *MemStore) ResetAcceptanceSignOffs(_ context.Context, orgID, reqID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requirements[reqID]
	if !ok || req.OrganizationID != orgID {
		return apperr.NotFound("需求不存在")
	}
	items := m.checkItems[reqID]
	for i := range items {
		items[i].Verdict = "pending"
		items[i].SignNote = ""
		items[i].SignedBy = ""
		items[i].Confirmed = false
		items[i].CheckedAt = nil
	}
	m.checkItems[reqID] = items
	reports := m.reports[reqID]
	if len(reports) > 0 {
		reports[0].Decision = "pending"
		reports[0].ReviewNote = ""
		reports[0].ReviewedAt = nil
		m.reports[reqID] = reports
	}
	return nil
}

func (m *MemStore) TransitionRequirement(_ context.Context, orgID, reqID string, target domain.RequirementStatus, note string) (domain.Requirement, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requirements[reqID]
	if !ok || r.OrganizationID != orgID {
		return domain.Requirement{}, "", apperr.NotFound("需求不存在")
	}
	if err := domain.ValidateTransition(r.Status, target); err != nil {
		return domain.Requirement{}, "", apperr.Conflict("INVALID_STATE_TRANSITION", err.Error())
	}
	if r.Status == domain.StatusReviewing && target == domain.StatusDeveloping && note == "" {
		return domain.Requirement{}, "", apperr.Validation("驳回验收时必须填写反馈意见", map[string]string{"note": "必填"})
	}
	r.Status = target
	r.UpdatedAt = time.Now()
	var jobID string
	if target == domain.StatusDeveloping {
		r.CurrentRound++
		jobID = m.scheduleJobLocked(r, "develop", r.CurrentRound, note)
	} else if target == domain.StatusAccepted {
		now := time.Now()
		r.AcceptedAt = &now
	}
	m.requirements[reqID] = r
	return r, jobID, nil
}

func (m *MemStore) scheduleJobLocked(req domain.Requirement, kind string, round int, instruction string) string {
	jobID := db.NewUUIDv7()
	now := time.Now()
	if m.realWorker {
		m.jobs[jobID] = domain.Job{
			ID: jobID, OrganizationID: req.OrganizationID, ProjectID: req.ProjectID, RequirementID: req.ID,
			Kind: kind, Title: fmt.Sprintf("AI %s · #%d %s", kind, req.SeqNumber, req.Title),
			Status: "queued", Progress: 0,
			Payload:   map[string]any{"round": round, "instruction": instruction},
			CreatedAt: now,
		}
		return jobID
	}
	job := domain.Job{
		ID: jobID, OrganizationID: req.OrganizationID, ProjectID: req.ProjectID, RequirementID: req.ID,
		Kind: kind, Title: fmt.Sprintf("AI %s · #%d %s", kind, req.SeqNumber, req.Title),
		Status: "running", Progress: 15, StartedAt: &now, CreatedAt: now,
	}
	m.jobs[jobID] = job

	var scripted []pipeline.ScriptLog
	pass := true
	if kind == "develop" {
		scripted = m.runner.BuildDevelopScript(req, round, instruction)
	} else if kind == "test" {
		scripted, pass = m.runner.BuildTestScript(req, round)
	}

	var scheduledLogs []domain.JobLog
	var maxOff time.Duration
	for _, sl := range scripted {
		if sl.Offset > maxOff {
			maxOff = sl.Offset
		}
		scheduledLogs = append(scheduledLogs, domain.JobLog{
			ID: m.nextLogID, JobID: jobID, TS: now.Add(sl.Offset), Kind: sl.Kind, Text: sl.Text,
		})
		m.nextLogID++
	}
	m.schedules[jobID] = &memJobSchedule{
		jobID: jobID, orgID: req.OrganizationID, projectID: req.ProjectID, requirementID: req.ID,
		kind: kind, round: round, logs: scheduledLogs, finishAt: now.Add(maxOff + 200*time.Millisecond), testPass: pass,
	}
	return jobID
}

func (m *MemStore) AdvanceMockJobs(_ context.Context, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for jobID, sch := range m.schedules {
		job := m.jobs[jobID]
		if job.Status != "running" {
			delete(m.schedules, jobID)
			continue
		}
		existing := len(m.jobLogs[jobID])
		for idx, lg := range sch.logs {
			if idx >= existing && !lg.TS.After(now) {
				m.jobLogs[jobID] = append(m.jobLogs[jobID], lg)
			}
		}
		if !now.Before(sch.finishAt) {
			job.Status = "succeeded"
			job.Progress = 100
			job.FinishedAt = &now
			m.jobs[jobID] = job
			delete(m.schedules, jobID)

			if req, ok := m.requirements[sch.requirementID]; ok {
				if sch.kind == "develop" {
					req.Status = domain.StatusTesting
					m.requirements[req.ID] = req
					m.scheduleJobLocked(req, "test", sch.round, "")
				} else if sch.kind == "test" {
					if sch.testPass {
						req.Status = domain.StatusReviewing
					} else {
						req.Status = domain.StatusDeveloping
						req.CurrentRound++
						m.scheduleJobLocked(req, "develop", req.CurrentRound, "自动修复上一轮失败测试用例")
					}
					m.requirements[req.ID] = req
				}
			}
		}
	}
	return nil
}

func (m *MemStore) ListJobs(_ context.Context, orgID string) ([]domain.Job, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Job
	for _, j := range m.jobs {
		if j.OrganizationID == orgID {
			out = append(out, j)
		}
	}
	return out, nil
}

func (m *MemStore) GetJobWithLogs(_ context.Context, orgID, jobID string, sinceID int64) (domain.Job, []domain.JobLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[jobID]
	if !ok || j.OrganizationID != orgID {
		return domain.Job{}, nil, apperr.NotFound("任务不存在")
	}
	var logs []domain.JobLog
	for _, l := range m.jobLogs[jobID] {
		if l.ID > sinceID {
			logs = append(logs, l)
		}
	}
	return j, logs, nil
}

func (m *MemStore) CancelJob(_ context.Context, orgID, jobID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok || j.OrganizationID != orgID {
		return apperr.NotFound("任务不存在")
	}
	j.Status = "canceled"
	m.jobs[jobID] = j
	delete(m.schedules, jobID)
	return nil
}

func (m *MemStore) ListDeployments(_ context.Context, orgID, projectID string) ([]domain.Deployment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []domain.Deployment
	for _, d := range m.deployments {
		if d.OrganizationID == orgID && (projectID == "" || d.ProjectID == projectID) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *MemStore) TriggerDeployment(_ context.Context, orgID, projectID, envID, versionTag string, reqIDs []string, rollbackOf string) (domain.Deployment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	d := domain.Deployment{
		ID: db.NewUUIDv7(), OrganizationID: orgID, ProjectID: projectID, EnvironmentID: envID,
		RequirementIDs: reqIDs, PreviousDeploymentID: rollbackOf, CommitSHA: "9f4c2a1",
		VersionTag: versionTag, Slot: "green", Status: "active",
		Steps: []domain.DeploymentStep{
			{Name: "拉取合并分支", Status: "done", DurationMS: 2000},
			{Name: "构建单一产物", Status: "done", DurationMS: 18000},
			{Name: "健康检查 /api/health", Status: "done", DurationMS: 4000},
			{Name: "健康检查与路由生效", Status: "done", DurationMS: 100},
		},
		DurationMS: 24100, StartedAt: &now, FinishedAt: &now, CreatedAt: now,
	}
	m.deployments[d.ID] = d
	return d, nil
}

func (m *MemStore) ListLLMProviders(_ context.Context, orgID string) ([]domain.OrgLLMProvider, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.llmProviders[orgID]), nil
}

func (m *MemStore) GetOrgSettings(_ context.Context, orgID string) (map[string]any, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	org, ok := m.orgs[orgID]
	if !ok {
		return nil, apperr.NotFound("组织不存在")
	}
	return org.Settings, nil
}

func (m *MemStore) UpdateOrgSettings(_ context.Context, orgID string, settings map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	org, ok := m.orgs[orgID]
	if !ok {
		return apperr.NotFound("组织不存在")
	}
	if org.Settings == nil {
		org.Settings = make(map[string]any)
	}
	maps.Copy(org.Settings, settings)
	m.orgs[orgID] = org
	return nil
}

func (m *MemStore) GetJobByID(_ context.Context, jobID string) (domain.Job, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return domain.Job{}, apperr.NotFound("任务不存在")
	}
	return j, nil
}

func (m *MemStore) CreateJob(_ context.Context, job domain.Job) (domain.Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if job.ID == "" {
		job.ID = db.NewUUIDv7()
	}
	if job.Status == "" {
		job.Status = "queued"
	}
	job.CreatedAt = time.Now()
	m.jobs[job.ID] = job
	return job, nil
}

func (m *MemStore) AppendJobLog(ctx context.Context, jobID, kind, text string) (domain.JobLog, error) {
	return m.AppendJobLogWithMeta(ctx, jobID, kind, text, nil)
}

func (m *MemStore) AppendJobLogWithMeta(_ context.Context, jobID, kind, text string, meta map[string]any) (domain.JobLog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lg := domain.JobLog{
		ID:    m.nextLogID,
		JobID: jobID,
		TS:    time.Now(),
		Kind:  kind,
		Text:  text,
		Meta:  meta,
	}
	m.nextLogID++
	m.jobLogs[jobID] = append(m.jobLogs[jobID], lg)
	return lg, nil
}

func (m *MemStore) UpsertAgentSession(_ context.Context, sess domain.AgentSession) (domain.AgentSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	// 若按租户+scope 已存在会话，复用其 ID 并更新最新检查点。
	if sess.ID == "" {
		for _, existing := range m.agentSessions {
			if existing.OrganizationID == sess.OrganizationID && existing.ScopeType == sess.ScopeType && existing.ScopeID == sess.ScopeID {
				sess.ID = existing.ID
				sess.CreatedAt = existing.CreatedAt
				break
			}
		}
	}
	if sess.ID == "" {
		sess.ID = db.NewUUIDv7()
		sess.CreatedAt = now
	} else if prev, ok := m.agentSessions[sess.ID]; ok && !prev.CreatedAt.IsZero() {
		sess.CreatedAt = prev.CreatedAt
	}
	if sess.Status == "" {
		sess.Status = "running"
	}
	sess.UpdatedAt = now
	m.agentSessions[sess.ID] = sess

	// 同步反向绑定到需求或部署记录上，便于前端直接从详情页感知活跃 Session。
	if sess.ScopeType == "requirement" {
		if req, ok := m.requirements[sess.ScopeID]; ok && req.OrganizationID == sess.OrganizationID {
			req.ActiveSessionID = sess.ID
			if sess.PlanMarkdown != "" {
				req.PlanMarkdown = sess.PlanMarkdown
			}
			m.requirements[sess.ScopeID] = req
		}
	} else if sess.ScopeType == "deployment" {
		if dep, ok := m.deployments[sess.ScopeID]; ok && dep.OrganizationID == sess.OrganizationID {
			dep.ActiveSessionID = sess.ID
			m.deployments[sess.ScopeID] = dep
		}
	}
	return sess, nil
}

func (m *MemStore) GetAgentSessionByID(_ context.Context, orgID, sessionID string) (domain.AgentSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sess, ok := m.agentSessions[sessionID]
	if !ok || sess.OrganizationID != orgID {
		return domain.AgentSession{}, apperr.NotFound("Agent 会话不存在")
	}
	return sess, nil
}

func (m *MemStore) GetAgentSessionByScope(_ context.Context, orgID, scopeType, scopeID string) (domain.AgentSession, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, sess := range m.agentSessions {
		if sess.OrganizationID == orgID && sess.ScopeType == scopeType && sess.ScopeID == scopeID {
			return sess, nil
		}
	}
	return domain.AgentSession{}, apperr.NotFound("该业务域尚无 Agent 会话")
}

func (m *MemStore) UpdateJobState(_ context.Context, jobID, status string, progress int, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[jobID]
	if !ok {
		return apperr.NotFound("任务不存在")
	}
	now := time.Now()
	j.Status = status
	j.Progress = progress
	j.LastError = errMsg
	if status == "running" && j.StartedAt == nil {
		j.StartedAt = &now
	}
	if status == "succeeded" || status == "failed" || status == "canceled" {
		j.FinishedAt = &now
	}
	m.jobs[jobID] = j
	return nil
}

func (m *MemStore) CreateRun(_ context.Context, run domain.RequirementRun) (domain.RequirementRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run.ID == "" {
		run.ID = db.NewUUIDv7()
	}
	now := time.Now()
	run.CreatedAt = now
	if run.StartedAt == nil {
		run.StartedAt = &now
	}
	m.runs[run.RequirementID] = append([]domain.RequirementRun{run}, m.runs[run.RequirementID]...)
	return run, nil
}

func (m *MemStore) FinishRun(_ context.Context, runID, status, summary, errMsg, commitSHA string, toolCalls, additions, deletions int, tokIn, tokOut, costMicros int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for reqID, list := range m.runs {
		for i, r := range list {
			if r.ID == runID {
				r.Status = status
				r.Summary = summary
				r.ErrorMessage = errMsg
				r.CommitSHA = commitSHA
				r.ToolCalls = toolCalls
				r.Additions = additions
				r.Deletions = deletions
				r.TokenInput = tokIn
				r.TokenOutput = tokOut
				r.CostMicros = costMicros
				r.FinishedAt = &now
				list[i] = r
				m.runs[reqID] = list
				return nil
			}
		}
	}
	return nil
}

func (m *MemStore) SaveFileChanges(_ context.Context, _ string, _ string, runID string, changes []domain.FileChange) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for i := range changes {
		if changes[i].ID == "" {
			changes[i].ID = db.NewUUIDv7()
		}
		changes[i].RunID = runID
		changes[i].CreatedAt = now
		changes[i].IsCorePath = domain.IsCorePath(changes[i].Path)
	}
	m.fileChanges[runID] = append(m.fileChanges[runID], changes...)
	return nil
}

func (m *MemStore) SaveTestRun(_ context.Context, tr domain.TestRun) (domain.TestRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tr.ID == "" {
		tr.ID = db.NewUUIDv7()
	}
	tr.CreatedAt = time.Now()
	m.testRuns[tr.RequirementID] = append([]domain.TestRun{tr}, m.testRuns[tr.RequirementID]...)
	return tr, nil
}

func (m *MemStore) SaveAcceptanceReport(_ context.Context, report domain.AcceptanceReport) (domain.AcceptanceReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if report.ID == "" {
		report.ID = db.NewUUIDv7()
	}
	report.CreatedAt = time.Now()
	m.reports[report.RequirementID] = append([]domain.AcceptanceReport{report}, m.reports[report.RequirementID]...)
	return report, nil
}

func (m *MemStore) UpdateRequirementRuntime(_ context.Context, orgID, reqID string, status domain.RequirementStatus, commitSHA, sandboxID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requirements[reqID]
	if !ok || r.OrganizationID != orgID {
		return apperr.NotFound("需求不存在")
	}
	if status != "" {
		r.Status = status
	}
	if commitSHA != "" {
		r.LatestCommitSHA = commitSHA
	}
	if sandboxID != "" {
		r.ActiveSandboxID = sandboxID
	}
	r.UpdatedAt = time.Now()
	m.requirements[reqID] = r
	return nil
}

func (m *MemStore) UpdateDeploymentStatus(_ context.Context, depID, status, slot string, steps []domain.DeploymentStep, durationMS int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.deployments[depID]
	if !ok {
		return apperr.NotFound("部署记录不存在")
	}
	now := time.Now()
	d.Status = status
	if slot != "" {
		d.Slot = slot
	}
	if len(steps) > 0 {
		d.Steps = steps
	}
	if durationMS > 0 {
		d.DurationMS = durationMS
	}
	if status == "active" || status == "failed" || status == "rolled_back" {
		d.FinishedAt = &now
	}
	m.deployments[depID] = d
	return nil
}

func (m *MemStore) CreateLLMProvider(_ context.Context, p domain.OrgLLMProvider) (domain.OrgLLMProvider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.ID == "" {
		p.ID = db.NewUUIDv7()
	}
	p.CreatedAt = time.Now()
	if p.IsDefault {
		for i := range m.llmProviders[p.OrganizationID] {
			m.llmProviders[p.OrganizationID][i].IsDefault = false
		}
	}
	m.llmProviders[p.OrganizationID] = append(m.llmProviders[p.OrganizationID], p)
	return p, nil
}

func (m *MemStore) DeleteLLMProvider(_ context.Context, orgID, providerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.llmProviders[orgID]
	for i, p := range list {
		if p.ID == providerID {
			m.llmProviders[orgID] = slices.Delete(list, i, i+1)
			return nil
		}
	}
	return apperr.NotFound("模型渠道不存在")
}
