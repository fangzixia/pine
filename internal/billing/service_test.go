package billing

import (
	"context"
	"testing"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/domain"
)

type fakeBillingStore struct {
	plans   map[string]domain.BillingPlan
	subs    map[string]domain.OrgSubscription
	engines []domain.AIEngine
	prices  map[string][]domain.EnginePrice
	charges []domain.UsageCharge
	seen    map[string]domain.UsageCharge
}

func newFakeBillingStore() *fakeBillingStore {
	standardID := "engine-standard"
	enhancedID := "engine-enhanced"
	effective := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return &fakeBillingStore{
		plans: map[string]domain.BillingPlan{
			"trial": {Code: "trial", Name: "体验版", IncludedUsageMicros: 50_000_000, TrialDays: 30, SortOrder: 1},
			"lite":  {Code: "lite", Name: "轻量版", MonthlyPriceMicros: 399_000_000, IncludedUsageMicros: 200_000_000, SortOrder: 2},
			"team":  {Code: "team", Name: "团队版", MonthlyPriceMicros: 1_299_000_000, IncludedUsageMicros: 800_000_000, SortOrder: 3},
		},
		subs: map[string]domain.OrgSubscription{},
		engines: []domain.AIEngine{
			{ID: standardID, Code: "standard", DisplayName: "标准引擎", Tier: "standard", Enabled: true, SortOrder: 1},
			{ID: enhancedID, Code: "enhanced", DisplayName: "增强引擎", Tier: "enhanced", Enabled: true, SortOrder: 2},
		},
		prices: map[string][]domain.EnginePrice{
			standardID: {{
				ID: "price-standard-1", EngineID: standardID, Version: 1, EffectiveFrom: effective,
				InputPriceMicrosPerMillion: 1_500_000, OutputPriceMicrosPerMillion: 6_000_000,
				CostInputMicrosPerMillion: 750_000, CostOutputMicrosPerMillion: 3_000_000, Currency: "CNY",
			}},
			enhancedID: {{
				ID: "price-enhanced-1", EngineID: enhancedID, Version: 1, EffectiveFrom: effective,
				InputPriceMicrosPerMillion: 15_000_000, OutputPriceMicrosPerMillion: 60_000_000,
				CostInputMicrosPerMillion: 8_000_000, CostOutputMicrosPerMillion: 32_000_000, Currency: "CNY",
			}},
		},
		seen: map[string]domain.UsageCharge{},
	}
}

func (f *fakeBillingStore) GetOrgCreditsBalance(context.Context, string) (int64, error) {
	return 0, nil
}
func (f *fakeBillingStore) AppendLedgerEntry(context.Context, domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error) {
	return domain.UsageLedgerEntry{}, nil
}
func (f *fakeBillingStore) ListLedgerEntries(context.Context, string, int) ([]domain.UsageLedgerEntry, error) {
	return nil, nil
}
func (f *fakeBillingStore) ListBillingPlans(context.Context) ([]domain.BillingPlan, error) {
	out := make([]domain.BillingPlan, 0, len(f.plans))
	for _, p := range f.plans {
		out = append(out, p)
	}
	return out, nil
}
func (f *fakeBillingStore) GetBillingPlan(_ context.Context, code string) (domain.BillingPlan, error) {
	p, ok := f.plans[code]
	if !ok {
		return domain.BillingPlan{}, ErrNotFound
	}
	return p, nil
}
func (f *fakeBillingStore) GetOrgSubscription(_ context.Context, orgID string) (domain.OrgSubscription, error) {
	s, ok := f.subs[orgID]
	if !ok {
		return domain.OrgSubscription{}, ErrNotFound
	}
	return s, nil
}
func (f *fakeBillingStore) UpsertOrgSubscription(_ context.Context, sub domain.OrgSubscription) (domain.OrgSubscription, error) {
	f.subs[sub.OrganizationID] = sub
	return sub, nil
}
func (f *fakeBillingStore) SumUsageCharges(_ context.Context, orgID string, from, to time.Time) (int64, error) {
	var total int64
	for _, c := range f.charges {
		if c.OrganizationID == orgID && !c.CreatedAt.Before(from) && c.CreatedAt.Before(to) {
			total += c.AmountMicros
		}
	}
	return total, nil
}
func (f *fakeBillingStore) SumUsageChargesByJob(_ context.Context, orgID, jobID string) (int64, error) {
	var total int64
	for _, c := range f.charges {
		if c.OrganizationID == orgID && c.JobID == jobID {
			total += c.AmountMicros
		}
	}
	return total, nil
}
func (f *fakeBillingStore) ListUsageCharges(_ context.Context, orgID string, limit int) ([]domain.UsageCharge, error) {
	out := make([]domain.UsageCharge, 0, len(f.charges))
	for i := len(f.charges) - 1; i >= 0 && len(out) < limit; i-- {
		if f.charges[i].OrganizationID == orgID {
			out = append(out, f.charges[i])
		}
	}
	return out, nil
}
func (f *fakeBillingStore) AppendUsageCharge(_ context.Context, charge domain.UsageCharge) (domain.UsageCharge, error) {
	if existing, ok := f.seen[charge.IdempotencyKey]; ok {
		return existing, nil
	}
	f.seen[charge.IdempotencyKey] = charge
	f.charges = append(f.charges, charge)
	return charge, nil
}
func (f *fakeBillingStore) ListAIEngines(context.Context) ([]domain.AIEngine, error) {
	return f.engines, nil
}
func (f *fakeBillingStore) GetAIEnginePrice(_ context.Context, engineID string, at time.Time) (domain.EnginePrice, error) {
	var best domain.EnginePrice
	found := false
	for _, p := range f.prices[engineID] {
		if p.EffectiveFrom.After(at) {
			continue
		}
		if !found || p.EffectiveFrom.After(best.EffectiveFrom) {
			best = p
			found = true
		}
	}
	if !found {
		return domain.EnginePrice{}, ErrNotFound
	}
	return best, nil
}

func errCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	appErr, ok := apperr.AsAppError(err)
	if !ok {
		t.Fatalf("expected app error, got %T: %v", err, err)
	}
	return appErr.Code
}

func TestRecordAIUsageAndPlanQuota(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	store := newFakeBillingStore()
	store.subs["org-1"] = domain.OrgSubscription{
		ID: "sub-1", OrganizationID: "org-1", PlanCode: "lite", Status: "active",
		PeriodStart: now.Add(-24 * time.Hour), PeriodEnd: now.Add(29 * 24 * time.Hour),
	}
	svc := NewService(store)
	svc.now = func() time.Time { return now }

	// 1M 输入 + 0.5M 输出：客户侧 1.5 + 3 = 4.5 元，平台成本 0.75 + 1.5 = 2.25 元。
	charge, err := svc.RecordAIUsage(ctx, UsageInput{
		OrganizationID: "org-1", ProjectID: "p-1", RequirementID: "r-1", JobID: "job-1",
		Phase: "develop", Provider: "openai_compat", Model: "gpt-4o-mini", EngineCode: "standard",
		TokenInput: 1_000_000, TokenOutput: 500_000, OccurredAt: now.Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("RecordAIUsage() error = %v", err)
	}
	if charge.AmountMicros != 4_500_000 {
		t.Fatalf("AmountMicros = %d, want 4500000", charge.AmountMicros)
	}
	if charge.PlatformCostMicros != 2_250_000 {
		t.Fatalf("PlatformCostMicros = %d, want 2250000", charge.PlatformCostMicros)
	}
	if charge.EngineCode != "standard" || charge.IdempotencyKey == "" {
		t.Fatalf("unexpected charge: %+v", charge)
	}

	// BYOK、mock、无引擎编码均不计入客户用量。
	for _, in := range []UsageInput{
		{OrganizationID: "org-1", EngineCode: "standard", IsBYOK: true, TokenInput: 1_000_000},
		{OrganizationID: "org-1", EngineCode: "standard", Provider: "mock", TokenInput: 1_000_000},
		{OrganizationID: "org-1", TokenInput: 1_000_000},
	} {
		zero, rerr := svc.RecordAIUsage(ctx, in)
		if rerr != nil || zero.AmountMicros != 0 {
			t.Fatalf("non-billable usage should be zero: charge=%+v err=%v", zero, rerr)
		}
	}

	summary, err := svc.Summary(ctx, "org-1")
	if err != nil {
		t.Fatalf("Summary() error = %v", err)
	}
	if summary.UsedMicros != 4_500_000 || summary.RemainingMicros != 195_500_000 {
		t.Fatalf("unexpected summary usage: used=%d remaining=%d", summary.UsedMicros, summary.RemainingMicros)
	}
	if len(summary.Charges) != 1 {
		t.Fatalf("charges len = %d, want 1", len(summary.Charges))
	}

	// 套餐内剩余足够 → 放行；超出且未开启后付 → 402 PLAN_USAGE_EXCEEDED。
	if err := svc.CheckQuota(ctx, "org-1", 100_000_000); err != nil {
		t.Fatalf("CheckQuota() within plan error = %v", err)
	}
	if code := errCode(t, svc.CheckQuota(ctx, "org-1", 195_600_000)); code != "PLAN_USAGE_EXCEEDED" {
		t.Fatalf("code = %s, want PLAN_USAGE_EXCEEDED", code)
	}

	// 预算护栏：开启后付但上限不高于包含额度 → 拒绝。
	autoOverage := true
	lowCap := int64(150_000_000)
	_, lowCapErr := svc.ChangeSubscription(ctx, "org-1", SubscriptionChange{AutoOverage: &autoOverage, MonthlyCapMicros: &lowCap})
	if code := errCode(t, lowCapErr); code != "INVALID_MONTHLY_CAP" {
		t.Fatalf("code = %s, want INVALID_MONTHLY_CAP", code)
	}

	// 上限 210 元：预计用量 206 元（已用 4.5 + 201.5）不超上限但超过包含额度 → 放行；
	// 预计用量 211 元 → 402 PLAN_BUDGET_CAP_REACHED。
	highCap := int64(210_000_000)
	if _, err := svc.ChangeSubscription(ctx, "org-1", SubscriptionChange{AutoOverage: &autoOverage, MonthlyCapMicros: &highCap}); err != nil {
		t.Fatalf("ChangeSubscription(auto overage) error = %v", err)
	}
	if err := svc.CheckQuota(ctx, "org-1", 201_500_000); err != nil {
		t.Fatalf("CheckQuota() within cap error = %v", err)
	}
	if code := errCode(t, svc.CheckQuota(ctx, "org-1", 206_000_000)); code != "PLAN_BUDGET_CAP_REACHED" {
		t.Fatalf("code = %s, want PLAN_BUDGET_CAP_REACHED", code)
	}

	// 升级到团队版：开启新周期、用量清零、后付护栏恢复默认关闭。
	upgraded, err := svc.ChangeSubscription(ctx, "org-1", SubscriptionChange{PlanCode: "team"})
	if err != nil {
		t.Fatalf("ChangeSubscription(team) error = %v", err)
	}
	if upgraded.Plan.Code != "team" || upgraded.AutoOverage || upgraded.UsedMicros != 0 || !upgraded.PeriodStart.Equal(now) {
		t.Fatalf("unexpected upgraded summary: %+v", upgraded)
	}

	// 预算估算与任务维度汇总。
	if est := svc.EstimateUsageMicros(ctx, "standard", 1000); est != 6000 {
		t.Fatalf("EstimateUsageMicros() = %d, want 6000", est)
	}
	if sum := svc.SumJobUsageMicros(ctx, "org-1", "job-1"); sum != 4_500_000 {
		t.Fatalf("SumJobUsageMicros() = %d, want 4500000", sum)
	}
}

func TestTrialLifecycleAndExpiry(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	store := newFakeBillingStore()
	svc := NewService(store)
	svc.now = func() time.Time { return now }

	// 未初始化订阅的组织自动创建 30 天体验期。
	summary, err := svc.Summary(ctx, "org-new")
	if err != nil {
		t.Fatalf("Summary() error = %v", err)
	}
	if summary.Plan.Code != "trial" || summary.Subscription.Status != "trialing" {
		t.Fatalf("expected trial subscription, got plan=%s status=%s", summary.Plan.Code, summary.Subscription.Status)
	}
	if err := svc.CheckQuota(ctx, "org-new", 0); err != nil {
		t.Fatalf("CheckQuota() during trial error = %v", err)
	}

	// 体验期结束后拦截新任务。
	svc.now = func() time.Time { return now.Add(31 * 24 * time.Hour) }
	if code := errCode(t, svc.CheckQuota(ctx, "org-new", 0)); code != "TRIAL_EXPIRED" {
		t.Fatalf("code = %s, want TRIAL_EXPIRED", code)
	}

	// 正式套餐到期自动顺延一个月（重置时间基准，避免受上一段体验期推进影响）。
	svc.now = func() time.Time { return now }
	store.subs["org-paid"] = domain.OrgSubscription{
		ID: "sub-paid", OrganizationID: "org-paid", PlanCode: "lite", Status: "active",
		PeriodStart: now.Add(-40 * 24 * time.Hour), PeriodEnd: now.Add(-10 * 24 * time.Hour),
	}
	if err := svc.CheckQuota(ctx, "org-paid", 1_000_000); err != nil {
		t.Fatalf("CheckQuota() after rollover error = %v", err)
	}
	rolled := store.subs["org-paid"]
	if !rolled.PeriodStart.Equal(now.Add(-10*24*time.Hour)) || !rolled.PeriodEnd.After(now) {
		t.Fatalf("unexpected rolled period: %s ~ %s", rolled.PeriodStart, rolled.PeriodEnd)
	}

	// 已取消订阅拦截。
	store.subs["org-canceled"] = domain.OrgSubscription{
		ID: "sub-canceled", OrganizationID: "org-canceled", PlanCode: "lite", Status: "canceled",
		PeriodStart: now, PeriodEnd: now.Add(30 * 24 * time.Hour),
	}
	if code := errCode(t, svc.CheckQuota(ctx, "org-canceled", 0)); code != "PLAN_CANCELED" {
		t.Fatalf("code = %s, want PLAN_CANCELED", code)
	}
}
