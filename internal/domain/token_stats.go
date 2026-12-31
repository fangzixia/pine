package domain

import "time"

// AIEngine 表示平台内置 AI 引擎（供应商 + 模型 + 能力）。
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

// TokenUsageEvent 表示一次 AI 调用的 Token 统计明细（归属组织/项目/需求/阶段）。
type TokenUsageEvent struct {
	ID             string    `json:"id"`
	OrganizationID string    `json:"organization_id"`
	ProjectID      string    `json:"project_id,omitempty"`
	RequirementID  string    `json:"requirement_id,omitempty"`
	JobID          string    `json:"job_id,omitempty"`
	Phase          string    `json:"phase"`
	Provider       string    `json:"provider"`
	Model          string    `json:"model"`
	TokenInput     int64     `json:"token_input"`
	TokenOutput    int64     `json:"token_output"`
	DurationMS     int64     `json:"duration_ms"`
	CreatedAt      time.Time `json:"created_at"`
}

// TokenPhaseStat 按执行阶段汇总 Token 统计。
type TokenPhaseStat struct {
	Phase       string `json:"phase"`
	Calls       int    `json:"calls"`
	TokenInput  int64  `json:"token_input"`
	TokenOutput int64  `json:"token_output"`
	TokenTotal  int64  `json:"token_total"`
}

// TokenDailyStat 按自然日汇总 Token 统计。
type TokenDailyStat struct {
	Date        string `json:"date"` // YYYY-MM-DD
	Calls       int    `json:"calls"`
	TokenInput  int64  `json:"token_input"`
	TokenOutput int64  `json:"token_output"`
	TokenTotal  int64  `json:"token_total"`
}

// TokenStatsAggregate 表示仓储侧对全量 AI 调用事件聚合出的统计结果，不受明细条数上限影响。
type TokenStatsAggregate struct {
	TotalInput  int64
	TotalOutput int64
	CallCount   int
	DailyTrend  []TokenDailyStat
	ByPhase     []TokenPhaseStat
}

// TokenSummary 汇总指定时间范围（默认近 7 天，按平台本地时区 UTC+8 自然日切分）的 Token 统计与调用明细。
type TokenSummary struct {
	PeriodStart string            `json:"period_start"` // 统计起始日期 YYYY-MM-DD（含）
	PeriodEnd   string            `json:"period_end"`   // 统计结束日期 YYYY-MM-DD（含）
	TotalInput  int64             `json:"total_input"`
	TotalOutput int64             `json:"total_output"`
	TotalTokens int64             `json:"total_tokens"`
	CallCount   int               `json:"call_count"`
	DailyTrend  []TokenDailyStat  `json:"daily_trend"`
	ByPhase     []TokenPhaseStat  `json:"by_phase"`
	Events      []TokenUsageEvent `json:"events"`
}
