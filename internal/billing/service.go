// Package billing 提供面向非技术客户的 Plan + Usage 计费：套餐权益、用量计量、
// 预算护栏、订阅管理与执行前配额校验。Credits 体系已下线，历史账本接口仅保留只读兼容。
package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// MicrosPerCredit 保留用于兼容历史账本常量（1 Credit = 1 元 = 1_000_000 微元）。
const MicrosPerCredit int64 = 1_000_000

// ErrNotFound 表示套餐、订阅、价格或引擎记录不存在。
var ErrNotFound = errors.New("billing: not found")

// Store 定义计费服务所需的消费侧持久化接口。
type Store interface {
	// 历史 Credits 账本接口：仅用于只读兼容与存量迁移展示。
	GetOrgCreditsBalance(ctx context.Context, orgID string) (int64, error)
	AppendLedgerEntry(ctx context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error)
	ListLedgerEntries(ctx context.Context, orgID string, limit int) ([]domain.UsageLedgerEntry, error)

	ListBillingPlans(ctx context.Context) ([]domain.BillingPlan, error)
	GetBillingPlan(ctx context.Context, code string) (domain.BillingPlan, error)
	GetOrgSubscription(ctx context.Context, orgID string) (domain.OrgSubscription, error)
	UpsertOrgSubscription(ctx context.Context, sub domain.OrgSubscription) (domain.OrgSubscription, error)
	SumUsageCharges(ctx context.Context, orgID string, from, to time.Time) (int64, error)
	SumUsageChargesByJob(ctx context.Context, orgID, jobID string) (int64, error)
	ListUsageCharges(ctx context.Context, orgID string, limit int) ([]domain.UsageCharge, error)
	AppendUsageCharge(ctx context.Context, charge domain.UsageCharge) (domain.UsageCharge, error)
	ListAIEngines(ctx context.Context) ([]domain.AIEngine, error)
	GetAIEnginePrice(ctx context.Context, engineID string, at time.Time) (domain.EnginePrice, error)
}

// UsageInput 是一次 AI 调用产生的原始用量，由网关观察者回传。
type UsageInput struct {
	OrganizationID string
	ProjectID      string
	RequirementID  string
	JobID          string
	Phase          string
	Provider       string
	Model          string
	EngineCode     string
	IsBYOK         bool
	TokenInput     int64
	TokenOutput    int64
	OccurredAt     time.Time
}

// SubscriptionChange 描述组织套餐或预算护栏的变更请求。
type SubscriptionChange struct {
	PlanCode         string
	AutoOverage      *bool
	MonthlyCapMicros *int64
}

// Service 封装套餐配额校验、用量计量与订阅管理逻辑。
type Service struct {
	store Store
	now   func() time.Time
}

// NewService 创建计费服务实例。
func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

// CheckQuota 在执行 AI 或沙箱任务前校验套餐状态与剩余可用额度。
func (s *Service) CheckQuota(ctx context.Context, orgID string, minRequiredMicros int64) error {
	if minRequiredMicros < 0 {
		minRequiredMicros = 0
	}
	summary, err := s.Summary(ctx, orgID)
	if err != nil {
		return fmt.Errorf("查询组织套餐用量失败: %w", err)
	}
	now := s.now().UTC()
	switch summary.Subscription.Status {
	case "canceled":
		return apperr.New(402, "PLAN_CANCELED", "当前套餐已取消，请重新订阅后继续使用")
	case "past_due":
		return apperr.New(402, "PLAN_PAST_DUE", "当前套餐存在欠费，请结清账单后继续使用")
	case "trialing":
		if !summary.Subscription.PeriodEnd.IsZero() && now.After(summary.Subscription.PeriodEnd) {
			return apperr.New(402, "TRIAL_EXPIRED", "体验期已结束，请选择正式套餐继续使用")
		}
	}
	if isContractUnlimited(summary) {
		return nil
	}
	projected := summary.UsedMicros + minRequiredMicros
	if projected <= summary.IncludedMicros {
		return nil
	}
	if !summary.AutoOverage {
		return apperr.New(402, "PLAN_USAGE_EXCEEDED", "本期套餐包含用量已用完，请升级套餐或开启超量后付")
	}
	if summary.MonthlyCapMicros > 0 && projected > summary.MonthlyCapMicros {
		return apperr.New(402, "PLAN_BUDGET_CAP_REACHED", "本期用量已达到月度预算上限，请调整上限或升级套餐")
	}
	return nil
}

// isContractUnlimited 表示企业定制套餐未配置包含额度时按合同约定放行，不做硬性拦截。
func isContractUnlimited(summary domain.BillingSummary) bool {
	return summary.Plan.Code == "enterprise" && summary.IncludedMicros <= 0 && !summary.AutoOverage
}

// Summary 汇总组织当前套餐、周期内用量、超量金额与近期消耗明细。
func (s *Service) Summary(ctx context.Context, orgID string) (domain.BillingSummary, error) {
	sub, err := s.ensureSubscription(ctx, orgID)
	if err != nil {
		return domain.BillingSummary{}, err
	}
	plan, err := s.store.GetBillingPlan(ctx, sub.PlanCode)
	if err != nil {
		return domain.BillingSummary{}, fmt.Errorf("查询套餐 %s 失败: %w", sub.PlanCode, err)
	}
	used, err := s.store.SumUsageCharges(ctx, orgID, sub.PeriodStart, sub.PeriodEnd)
	if err != nil {
		return domain.BillingSummary{}, fmt.Errorf("汇总周期用量失败: %w", err)
	}
	charges, err := s.store.ListUsageCharges(ctx, orgID, 50)
	if err != nil {
		return domain.BillingSummary{}, fmt.Errorf("查询用量明细失败: %w", err)
	}
	summary := domain.BillingSummary{
		Plan:             plan,
		Subscription:     sub,
		PeriodStart:      sub.PeriodStart,
		PeriodEnd:        sub.PeriodEnd,
		UsedMicros:       used,
		IncludedMicros:   plan.IncludedUsageMicros,
		AutoOverage:      sub.AutoOverage,
		MonthlyCapMicros: sub.MonthlyCapMicros,
		Charges:          charges,
	}
	if used > plan.IncludedUsageMicros {
		summary.OverageMicros = used - plan.IncludedUsageMicros
	}
	if plan.IncludedUsageMicros > used {
		summary.RemainingMicros = plan.IncludedUsageMicros - used
	}
	switch {
	case plan.IncludedUsageMicros > 0:
		summary.UsagePercent = float64(used) * 100 / float64(plan.IncludedUsageMicros)
	case used > 0:
		summary.UsagePercent = 100
	}
	return summary, nil
}

// AcceptanceRetention 返回组织套餐约定的人工验收环境最短保活期（按套餐分别为 3/7/14/30 天）。
func (s *Service) AcceptanceRetention(ctx context.Context, orgID string) time.Duration {
	summary, err := s.Summary(ctx, orgID)
	if err != nil {
		return 7 * 24 * time.Hour
	}
	days := summary.Plan.AcceptanceRetentionDays
	if days <= 0 {
		days = 7
	}
	return time.Duration(days) * 24 * time.Hour
}

// ListPlans 返回平台对客户公开的套餐目录。
func (s *Service) ListPlans(ctx context.Context) ([]domain.BillingPlan, error) {
	return s.store.ListBillingPlans(ctx)
}

// RecordAIUsage 将一次平台内置引擎调用按当时生效的价格版本计量并落账。
// BYOK、Mock、无引擎编码或无 Token 的调用不产生客户侧费用。
func (s *Service) RecordAIUsage(ctx context.Context, in UsageInput) (domain.UsageCharge, error) {
	if in.OrganizationID == "" || in.IsBYOK || in.EngineCode == "" || in.Provider == "mock" {
		return domain.UsageCharge{}, nil
	}
	if in.TokenInput <= 0 && in.TokenOutput <= 0 {
		return domain.UsageCharge{}, nil
	}
	engines, err := s.store.ListAIEngines(ctx)
	if err != nil {
		return domain.UsageCharge{}, fmt.Errorf("查询引擎目录失败: %w", err)
	}
	var engine domain.AIEngine
	for _, candidate := range engines {
		if strings.EqualFold(candidate.Code, in.EngineCode) {
			engine = candidate
			break
		}
	}
	if engine.ID == "" {
		return domain.UsageCharge{}, fmt.Errorf("未找到引擎 %s", in.EngineCode)
	}
	at := in.OccurredAt.UTC()
	if in.OccurredAt.IsZero() {
		at = s.now().UTC()
	}
	price, err := s.store.GetAIEnginePrice(ctx, engine.ID, at)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			// 调用时间早于首个价格版本生效时间时，回退到当前生效版本。
			price, err = s.store.GetAIEnginePrice(ctx, engine.ID, s.now().UTC())
		}
		if err != nil {
			return domain.UsageCharge{}, fmt.Errorf("查询引擎 %s 价格版本失败: %w", engine.Code, err)
		}
	}
	charge := domain.UsageCharge{
		ID:                 db.NewUUIDv7(),
		OrganizationID:     in.OrganizationID,
		ProjectID:          in.ProjectID,
		RequirementID:      in.RequirementID,
		JobID:              in.JobID,
		EngineCode:         engine.Code,
		EngineID:           engine.ID,
		Phase:              in.Phase,
		Model:              firstNonEmpty(in.Model, engine.Model),
		TokenInput:         in.TokenInput,
		TokenOutput:        in.TokenOutput,
		InputPrice:         price.InputPriceMicrosPerMillion,
		OutputPrice:        price.OutputPriceMicrosPerMillion,
		AmountMicros:       tokenCostMicros(in.TokenInput, price.InputPriceMicrosPerMillion, in.TokenOutput, price.OutputPriceMicrosPerMillion),
		PlatformCostMicros: tokenCostMicros(in.TokenInput, price.CostInputMicrosPerMillion, in.TokenOutput, price.CostOutputMicrosPerMillion),
		IdempotencyKey:     "usage:" + db.NewUUIDv7(),
		CreatedAt:          at,
	}
	return s.store.AppendUsageCharge(ctx, charge)
}

// EstimateUsageMicros 按引擎当前生效价格保守估算 tokens 个 Token 可能产生的客户侧费用，
// 仅用于执行过程中的预算护栏预检；实际计费始终以 RecordAIUsage 逐次落账为准。
func (s *Service) EstimateUsageMicros(ctx context.Context, engineCode string, tokens int64) int64 {
	if engineCode == "" || tokens <= 0 {
		return 0
	}
	engines, err := s.store.ListAIEngines(ctx)
	if err != nil {
		return 0
	}
	var engine domain.AIEngine
	for _, candidate := range engines {
		if strings.EqualFold(candidate.Code, engineCode) {
			engine = candidate
			break
		}
	}
	if engine.ID == "" {
		return 0
	}
	price, err := s.store.GetAIEnginePrice(ctx, engine.ID, s.now().UTC())
	if err != nil {
		return 0
	}
	// 取输入/输出单价中的较高者作为保守估算。
	perMillion := max(price.OutputPriceMicrosPerMillion, price.InputPriceMicrosPerMillion)
	if perMillion <= 0 {
		return 0
	}
	estimated := (tokens*perMillion + 999_999) / 1_000_000
	if estimated <= 0 {
		estimated = 1
	}
	return estimated
}

// SumJobUsageMicros 返回单个任务已落账的客户侧用量金额（微元）。
func (s *Service) SumJobUsageMicros(ctx context.Context, orgID, jobID string) int64 {
	if orgID == "" || jobID == "" {
		return 0
	}
	total, err := s.store.SumUsageChargesByJob(ctx, orgID, jobID)
	if err != nil {
		return 0
	}
	return total
}

// ChangeSubscription 切换组织套餐或调整自动后付/月度上限，并返回最新用量汇总。
func (s *Service) ChangeSubscription(ctx context.Context, orgID string, change SubscriptionChange) (domain.BillingSummary, error) {
	sub, err := s.ensureSubscription(ctx, orgID)
	if err != nil {
		return domain.BillingSummary{}, err
	}
	targetCode := strings.TrimSpace(change.PlanCode)
	if targetCode == "" {
		targetCode = sub.PlanCode
	}
	now := s.now().UTC()
	if targetCode != sub.PlanCode {
		if targetCode == "trial" {
			return domain.BillingSummary{}, apperr.BadRequest("PLAN_NOT_SWITCHABLE", "不能切换回体验套餐")
		}
		if _, err := s.store.GetBillingPlan(ctx, targetCode); err != nil {
			if errors.Is(err, ErrNotFound) {
				return domain.BillingSummary{}, apperr.BadRequest("PLAN_NOT_FOUND", "套餐不存在或已下架")
			}
			return domain.BillingSummary{}, fmt.Errorf("查询套餐失败: %w", err)
		}
		// 切换套餐后开启新的计费周期，预算护栏恢复默认关闭。
		sub.PlanCode = targetCode
		sub.Status = "active"
		sub.PeriodStart = now
		sub.PeriodEnd = now.AddDate(0, 1, 0)
		sub.AutoOverage = false
		sub.MonthlyCapMicros = 0
	}
	plan, err := s.store.GetBillingPlan(ctx, sub.PlanCode)
	if err != nil {
		return domain.BillingSummary{}, fmt.Errorf("查询套餐失败: %w", err)
	}
	if change.AutoOverage != nil {
		sub.AutoOverage = *change.AutoOverage
	}
	if change.MonthlyCapMicros != nil {
		sub.MonthlyCapMicros = *change.MonthlyCapMicros
	}
	if sub.AutoOverage {
		if sub.MonthlyCapMicros <= 0 {
			return domain.BillingSummary{}, apperr.BadRequest("INVALID_MONTHLY_CAP", "开启超量后付时必须设置大于 0 的月度上限")
		}
		if sub.MonthlyCapMicros <= plan.IncludedUsageMicros {
			return domain.BillingSummary{}, apperr.BadRequest("INVALID_MONTHLY_CAP", "开启超量后付时月度上限必须高于套餐包含额度")
		}
	} else {
		sub.MonthlyCapMicros = 0
	}
	sub.UpdatedAt = now
	if _, err := s.store.UpsertOrgSubscription(ctx, sub); err != nil {
		return domain.BillingSummary{}, fmt.Errorf("保存订阅失败: %w", err)
	}
	return s.Summary(ctx, orgID)
}

// ensureSubscription 读取组织订阅；未初始化时按体验套餐兜底创建，并对已到期的正式套餐自动续期。
func (s *Service) ensureSubscription(ctx context.Context, orgID string) (domain.OrgSubscription, error) {
	sub, err := s.store.GetOrgSubscription(ctx, orgID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return domain.OrgSubscription{}, fmt.Errorf("查询组织订阅失败: %w", err)
	}
	now := s.now().UTC()
	if errors.Is(err, ErrNotFound) {
		sub = domain.OrgSubscription{
			ID:             db.NewUUIDv7(),
			OrganizationID: orgID,
			PlanCode:       "trial",
			Status:         "trialing",
			PeriodStart:    now,
			PeriodEnd:      now.AddDate(0, 0, 30),
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		created, createErr := s.store.UpsertOrgSubscription(ctx, sub)
		if createErr != nil {
			// 并发初始化时复用已有记录。
			if existing, getErr := s.store.GetOrgSubscription(ctx, orgID); getErr == nil {
				return s.rollPeriod(ctx, existing, now)
			}
			return domain.OrgSubscription{}, fmt.Errorf("初始化组织订阅失败: %w", createErr)
		}
		return created, nil
	}
	return s.rollPeriod(ctx, sub, now)
}

// rollPeriod 对已过期的正式套餐按月顺延计费周期；体验套餐不强制定期，过期后由 CheckQuota 提示升级。
func (s *Service) rollPeriod(ctx context.Context, sub domain.OrgSubscription, now time.Time) (domain.OrgSubscription, error) {
	if sub.Status != "active" || sub.PeriodEnd.IsZero() || now.Before(sub.PeriodEnd) {
		return sub, nil
	}
	start := sub.PeriodEnd
	end := start.AddDate(0, 1, 0)
	for !now.Before(end) {
		start = end
		end = start.AddDate(0, 1, 0)
	}
	sub.PeriodStart = start
	sub.PeriodEnd = end
	sub.UpdatedAt = now
	updated, err := s.store.UpsertOrgSubscription(ctx, sub)
	if err != nil {
		return domain.OrgSubscription{}, fmt.Errorf("顺延订阅周期失败: %w", err)
	}
	return updated, nil
}

// ListLedger 查询组织历史 Credits 账本明细与余额（只读兼容旧客户端）。
func (s *Service) ListLedger(ctx context.Context, orgID string, limit int) (int64, []domain.UsageLedgerEntry, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	bal, err := s.store.GetOrgCreditsBalance(ctx, orgID)
	if err != nil {
		return 0, nil, err
	}
	items, err := s.store.ListLedgerEntries(ctx, orgID, limit)
	if err != nil {
		return 0, nil, err
	}
	return bal, items, nil
}

// tokenCostMicros 按每百万 Token 单价计算微元费用，结果四舍五入到微元。
func tokenCostMicros(inTokens, inPricePerMillion, outTokens, outPricePerMillion int64) int64 {
	if inTokens < 0 {
		inTokens = 0
	}
	if outTokens < 0 {
		outTokens = 0
	}
	inCost := (inTokens*inPricePerMillion + 500_000) / 1_000_000
	outCost := (outTokens*outPricePerMillion + 500_000) / 1_000_000
	return inCost + outCost
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
