package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"matrix/internal/billing"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// seedBilling 写入与迁移 0010 一致的内存套餐、内置引擎、价格版本与种子组织订阅。
func (m *MemStore) seedBilling(orgID string, now time.Time) {
	m.plans["trial"] = domain.BillingPlan{
		Code: "trial", Name: "体验版", Description: "首次注册或售前试用，含一次完整需求与人工验收体验",
		MonthlyPriceMicros: 0, IncludedUsageMicros: 50_000_000, MaxApps: 1, MaxMembers: 2, MaxConcurrency: 1, TrialDays: 30, AcceptanceRetentionDays: 3,
		Features: []string{"核心构建流程", "模板起步", "人工验收环境", "预置分享链接", "社区支持"}, SortOrder: 1,
	}
	m.plans["lite"] = domain.BillingPlan{
		Code: "lite", Name: "轻量版", Description: "适合个体经营者、小微团队与单一业务部门",
		MonthlyPriceMicros: 399_000_000, IncludedUsageMicros: 200_000_000, MaxApps: 3, MaxMembers: 3, MaxConcurrency: 2, AcceptanceRetentionDays: 7,
		Features: []string{"完整构建与验收", "自定义域名与 HTTPS", "月度用量账单", "工单支持"}, SortOrder: 2,
	}
	m.plans["team"] = domain.BillingPlan{
		Code: "team", Name: "团队版", Description: "适合成长型企业与多业务线部门",
		MonthlyPriceMicros: 1_299_000_000, IncludedUsageMicros: 800_000_000, MaxApps: 10, MaxMembers: 10, MaxConcurrency: 5, AcceptanceRetentionDays: 14,
		Features: []string{"更高并发", "成员角色与预算管理", "验收记录归档", "优先支持"}, SortOrder: 3,
	}
	m.plans["enterprise"] = domain.BillingPlan{
		Code: "enterprise", Name: "企业版", Description: "适合中大型企业与受监管行业，按年签合同",
		MonthlyPriceMicros: 0, IncludedUsageMicros: 0, MaxApps: 999, MaxMembers: 999, MaxConcurrency: 99, AcceptanceRetentionDays: 30,
		Features: []string{"SSO 与审计导出", "专属交付与验收顾问", "可选私有化或专属引擎", "SLA 99.9%", "对公转账与专票"}, SortOrder: 4,
	}

	standardID := "01940000-0000-7000-8000-00000000e001"
	enhancedID := "01940000-0000-7000-8000-00000000e002"
	m.engines = []domain.AIEngine{
		{
			ID: standardID, Code: "standard", DisplayName: "标准引擎", Tier: "standard", ProviderType: "openai_compat",
			BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", ApiKeyEnv: "MATRIX_ENGINE_STANDARD_API_KEY",
			Capabilities: []string{"requirement_understanding", "code_generation", "summarization", "structured_output"},
			Enabled:      true, SortOrder: 1, CreatedAt: now,
		},
		{
			ID: enhancedID, Code: "enhanced", DisplayName: "增强引擎", Tier: "enhanced", ProviderType: "openai_compat",
			BaseURL: "https://api.openai.com/v1", Model: "gpt-4o", ApiKeyEnv: "MATRIX_ENGINE_ENHANCED_API_KEY",
			Capabilities: []string{"code_generation", "complex_planning", "long_context", "vision"},
			Enabled:      true, SortOrder: 2, CreatedAt: now,
		},
	}
	effective := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	m.enginePrices[standardID] = []domain.EnginePrice{{
		ID: "01940000-0000-7000-8000-00000000f001", EngineID: standardID, Version: 1, EffectiveFrom: effective,
		InputPriceMicrosPerMillion: 1_500_000, OutputPriceMicrosPerMillion: 6_000_000,
		CostInputMicrosPerMillion: 750_000, CostOutputMicrosPerMillion: 3_000_000, Currency: "CNY", CreatedAt: now,
	}}
	m.enginePrices[enhancedID] = []domain.EnginePrice{{
		ID: "01940000-0000-7000-8000-00000000f002", EngineID: enhancedID, Version: 1, EffectiveFrom: effective,
		InputPriceMicrosPerMillion: 15_000_000, OutputPriceMicrosPerMillion: 60_000_000,
		CostInputMicrosPerMillion: 8_000_000, CostOutputMicrosPerMillion: 32_000_000, Currency: "CNY", CreatedAt: now,
	}}

	m.subscriptions[orgID] = domain.OrgSubscription{
		ID:             "01940000-0000-7000-8000-00000000c001",
		OrganizationID: orgID,
		PlanCode:       "team",
		Status:         "active",
		PeriodStart:    now.Add(-10 * 24 * time.Hour),
		PeriodEnd:      now.Add(20 * 24 * time.Hour),
		AutoOverage:    false,
		CreatedAt:      now.Add(-10 * 24 * time.Hour),
		UpdatedAt:      now.Add(-10 * 24 * time.Hour),
	}
}

// ListBillingPlans 返回内存仓储中的套餐目录（按 sort_order 排序）。
func (m *MemStore) ListBillingPlans(_ context.Context) ([]domain.BillingPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.BillingPlan, 0, len(m.plans))
	for _, plan := range m.plans {
		out = append(out, plan)
	}
	slices.SortFunc(out, func(a, b domain.BillingPlan) int {
		if a.SortOrder != b.SortOrder {
			return a.SortOrder - b.SortOrder
		}
		return strings.Compare(a.Code, b.Code)
	})
	return out, nil
}

// GetBillingPlan 按编码查询套餐。
func (m *MemStore) GetBillingPlan(_ context.Context, code string) (domain.BillingPlan, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	plan, ok := m.plans[code]
	if !ok {
		return domain.BillingPlan{}, billing.ErrNotFound
	}
	return plan, nil
}

// GetOrgSubscription 查询组织当前订阅。
func (m *MemStore) GetOrgSubscription(_ context.Context, orgID string) (domain.OrgSubscription, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sub, ok := m.subscriptions[orgID]
	if !ok {
		return domain.OrgSubscription{}, billing.ErrNotFound
	}
	return sub, nil
}

// UpsertOrgSubscription 按组织维度写入或更新订阅。
func (m *MemStore) UpsertOrgSubscription(_ context.Context, sub domain.OrgSubscription) (domain.OrgSubscription, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	if sub.ID == "" {
		sub.ID = db.NewUUIDv7()
	}
	if sub.CreatedAt.IsZero() {
		if existing, ok := m.subscriptions[sub.OrganizationID]; ok && !existing.CreatedAt.IsZero() {
			sub.CreatedAt = existing.CreatedAt
		} else {
			sub.CreatedAt = now
		}
	}
	if sub.UpdatedAt.IsZero() {
		sub.UpdatedAt = now
	}
	m.subscriptions[sub.OrganizationID] = sub
	return sub, nil
}

// SumUsageCharges 汇总组织在 [from, to) 周期内的客户侧用量金额。
func (m *MemStore) SumUsageCharges(_ context.Context, orgID string, from, to time.Time) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var total int64
	for _, charge := range m.usageCharges {
		if charge.OrganizationID != orgID {
			continue
		}
		if charge.CreatedAt.Before(from) || !charge.CreatedAt.Before(to) {
			continue
		}
		total += charge.AmountMicros
	}
	return total, nil
}

// SumUsageChargesByJob 汇总单个任务在内存仓储中已落账的客户侧用量金额。
func (m *MemStore) SumUsageChargesByJob(_ context.Context, orgID, jobID string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var total int64
	for _, charge := range m.usageCharges {
		if charge.OrganizationID == orgID && charge.JobID == jobID {
			total += charge.AmountMicros
		}
	}
	return total, nil
}

// ListUsageCharges 返回组织最近的用量扣费明细（按时间倒序）。
func (m *MemStore) ListUsageCharges(_ context.Context, orgID string, limit int) ([]domain.UsageCharge, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 {
		limit = 50
	}
	out := make([]domain.UsageCharge, 0, limit)
	for i := len(m.usageCharges) - 1; i >= 0 && len(out) < limit; i-- {
		if m.usageCharges[i].OrganizationID == orgID {
			out = append(out, m.usageCharges[i])
		}
	}
	return out, nil
}

// AppendUsageCharge 幂等追加一条用量扣费记录。
func (m *MemStore) AppendUsageCharge(_ context.Context, charge domain.UsageCharge) (domain.UsageCharge, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.chargeSeen[charge.IdempotencyKey]; ok {
		return existing, nil
	}
	if charge.ID == "" {
		charge.ID = db.NewUUIDv7()
	}
	if charge.CreatedAt.IsZero() {
		charge.CreatedAt = time.Now().UTC()
	}
	m.chargeSeen[charge.IdempotencyKey] = charge
	m.usageCharges = append(m.usageCharges, charge)
	return charge, nil
}

// ListAIEngines 返回内存仓储中的平台内置引擎目录。
func (m *MemStore) ListAIEngines(_ context.Context) ([]domain.AIEngine, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.AIEngine, len(m.engines))
	copy(out, m.engines)
	return out, nil
}

// GetAIEnginePrice 返回引擎在 at 时刻生效的价格版本（取 effective_from 最新且不超过 at 的版本）。
func (m *MemStore) GetAIEnginePrice(_ context.Context, engineID string, at time.Time) (domain.EnginePrice, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	versions := m.enginePrices[engineID]
	var (
		best  domain.EnginePrice
		found bool
	)
	for _, price := range versions {
		if price.EffectiveFrom.After(at) {
			continue
		}
		if !found || price.EffectiveFrom.After(best.EffectiveFrom) || (price.EffectiveFrom.Equal(best.EffectiveFrom) && price.Version > best.Version) {
			best = price
			found = true
		}
	}
	if !found {
		return domain.EnginePrice{}, billing.ErrNotFound
	}
	return best, nil
}
