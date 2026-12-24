package domain

import "time"

// BillingPlan 描述面向非技术客户的套餐权益与包含用量。
// 平台对客户只暴露 Plan + Usage 两种价格语言，不再使用 Credits。
type BillingPlan struct {
	Code                    string   `json:"code"`
	Name                    string   `json:"name"`
	Description             string   `json:"description"`
	MonthlyPriceMicros      int64    `json:"monthly_price_micros"`
	IncludedUsageMicros     int64    `json:"included_usage_micros"`
	MaxApps                 int      `json:"max_apps"`
	MaxMembers              int      `json:"max_members"`
	MaxConcurrency          int      `json:"max_concurrency"`
	TrialDays               int      `json:"trial_days"`
	AcceptanceRetentionDays int      `json:"acceptance_retention_days"`
	Features                []string `json:"features"`
	SortOrder               int      `json:"sort_order"`
}

// OrgSubscription 表示组织当前生效的套餐订阅与预算保护设置。
type OrgSubscription struct {
	ID               string    `json:"id"`
	OrganizationID   string    `json:"organization_id"`
	PlanCode         string    `json:"plan_code"`
	Status           string    `json:"status"` // trialing | active | past_due | canceled
	PeriodStart      time.Time `json:"period_start"`
	PeriodEnd        time.Time `json:"period_end"`
	AutoOverage      bool      `json:"auto_overage"`
	MonthlyCapMicros int64     `json:"monthly_cap_micros"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// AIEngine 表示平台内置 AI 引擎（供应商 + 模型 + 能力 + 计费入口）。
// API Key 不落库，通过 ApiKeyEnv 指向部署环境变量，避免平台密钥进入业务数据库。
type AIEngine struct {
	ID           string    `json:"id"`
	Code         string    `json:"code"`
	DisplayName  string    `json:"display_name"`
	Tier         string    `json:"tier"` // standard | enhanced
	ProviderType string    `json:"provider_type"`
	BaseURL      string    `json:"base_url"`
	Model        string    `json:"model"`
	ApiKeyEnv    string    `json:"api_key_env"`
	Capabilities []string  `json:"capabilities"`
	Enabled      bool      `json:"enabled"`
	SortOrder    int       `json:"sort_order"`
	CreatedAt    time.Time `json:"created_at"`
}

// EnginePrice 表示某个引擎在某一生效时间之后的价格版本，成本价与客户售价分离。
type EnginePrice struct {
	ID                          string    `json:"id"`
	EngineID                    string    `json:"engine_id"`
	Version                     int       `json:"version"`
	EffectiveFrom               time.Time `json:"effective_from"`
	InputPriceMicrosPerMillion  int64     `json:"input_price_micros_per_million"`
	OutputPriceMicrosPerMillion int64     `json:"output_price_micros_per_million"`
	CostInputMicrosPerMillion   int64     `json:"cost_input_micros_per_million"`
	CostOutputMicrosPerMillion  int64     `json:"cost_output_micros_per_million"`
	Currency                    string    `json:"currency"`
	CreatedAt                   time.Time `json:"created_at"`
}

// UsageCharge 表示一次 AI 调用在客户侧与平台成本侧的计量记录。
type UsageCharge struct {
	ID                 string    `json:"id"`
	OrganizationID     string    `json:"organization_id"`
	ProjectID          string    `json:"project_id,omitempty"`
	RequirementID      string    `json:"requirement_id,omitempty"`
	JobID              string    `json:"job_id,omitempty"`
	EngineCode         string    `json:"engine_code"`
	EngineID           string    `json:"engine_id,omitempty"`
	Phase              string    `json:"phase"`
	Model              string    `json:"model"`
	TokenInput         int64     `json:"token_input"`
	TokenOutput        int64     `json:"token_output"`
	InputPrice         int64     `json:"input_price_micros_per_million"`
	OutputPrice        int64     `json:"output_price_micros_per_million"`
	AmountMicros       int64     `json:"amount_micros"`
	PlatformCostMicros int64     `json:"platform_cost_micros"`
	IdempotencyKey     string    `json:"idempotency_key"`
	CreatedAt          time.Time `json:"created_at"`
}

// BillingSummary 汇总当前组织套餐、当月用量与近期消耗明细。
type BillingSummary struct {
	Plan             BillingPlan     `json:"plan"`
	Subscription     OrgSubscription `json:"subscription"`
	PeriodStart      time.Time       `json:"period_start"`
	PeriodEnd        time.Time       `json:"period_end"`
	UsedMicros       int64           `json:"used_micros"`
	IncludedMicros   int64           `json:"included_micros"`
	OverageMicros    int64           `json:"overage_micros"`
	RemainingMicros  int64           `json:"remaining_micros"`
	UsagePercent     float64         `json:"usage_percent"`
	AutoOverage      bool            `json:"auto_overage"`
	MonthlyCapMicros int64           `json:"monthly_cap_micros"`
	Charges          []UsageCharge   `json:"charges"`
}
