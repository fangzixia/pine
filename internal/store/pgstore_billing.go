package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"matrix/internal/billing"
	"matrix/internal/db"
	"matrix/internal/domain"
)

// ListBillingPlans 返回上架的套餐目录。
func (p *PGStore) ListBillingPlans(ctx context.Context) ([]domain.BillingPlan, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT code, name, description, monthly_price_micros, included_usage_micros,
		       max_apps, max_members, max_concurrency, trial_days, acceptance_retention_days, features, sort_order
		FROM billing_plans WHERE active = TRUE ORDER BY sort_order, code
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.BillingPlan, 0)
	for rows.Next() {
		plan, err := scanBillingPlan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, plan)
	}
	return out, rows.Err()
}

// GetBillingPlan 按编码查询套餐。
func (p *PGStore) GetBillingPlan(ctx context.Context, code string) (domain.BillingPlan, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT code, name, description, monthly_price_micros, included_usage_micros,
		       max_apps, max_members, max_concurrency, trial_days, acceptance_retention_days, features, sort_order
		FROM billing_plans WHERE code = $1
	`, code)
	plan, err := scanBillingPlan(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.BillingPlan{}, billing.ErrNotFound
		}
		return domain.BillingPlan{}, err
	}
	return plan, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanBillingPlan(row rowScanner) (domain.BillingPlan, error) {
	var (
		plan     domain.BillingPlan
		features []byte
	)
	if err := row.Scan(
		&plan.Code, &plan.Name, &plan.Description, &plan.MonthlyPriceMicros, &plan.IncludedUsageMicros,
		&plan.MaxApps, &plan.MaxMembers, &plan.MaxConcurrency, &plan.TrialDays, &plan.AcceptanceRetentionDays, &features, &plan.SortOrder,
	); err != nil {
		return domain.BillingPlan{}, err
	}
	if len(features) > 0 {
		_ = json.Unmarshal(features, &plan.Features)
	}
	if plan.Features == nil {
		plan.Features = []string{}
	}
	return plan, nil
}

// GetOrgSubscription 查询组织当前订阅。
func (p *PGStore) GetOrgSubscription(ctx context.Context, orgID string) (domain.OrgSubscription, error) {
	var sub domain.OrgSubscription
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, plan_code, status, period_start, period_end,
		       auto_overage, monthly_cap_micros, created_at, updated_at
		FROM org_subscriptions WHERE organization_id = $1::uuid
	`, orgID).Scan(
		&sub.ID, &sub.OrganizationID, &sub.PlanCode, &sub.Status, &sub.PeriodStart, &sub.PeriodEnd,
		&sub.AutoOverage, &sub.MonthlyCapMicros, &sub.CreatedAt, &sub.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.OrgSubscription{}, billing.ErrNotFound
		}
		return domain.OrgSubscription{}, err
	}
	return sub, nil
}

// UpsertOrgSubscription 按组织维度写入或更新订阅。
func (p *PGStore) UpsertOrgSubscription(ctx context.Context, sub domain.OrgSubscription) (domain.OrgSubscription, error) {
	var (
		out     domain.OrgSubscription
		now     = time.Now().UTC()
		id      = sub.ID
		created = sub.CreatedAt
		updated = sub.UpdatedAt
	)
	if id == "" {
		id = db.NewUUIDv7()
	}
	if created.IsZero() {
		created = now
	}
	if updated.IsZero() {
		updated = now
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO org_subscriptions (
			id, organization_id, plan_code, status, period_start, period_end,
			auto_overage, monthly_cap_micros, created_at, updated_at
		) VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (organization_id) DO UPDATE SET
			plan_code = EXCLUDED.plan_code,
			status = EXCLUDED.status,
			period_start = EXCLUDED.period_start,
			period_end = EXCLUDED.period_end,
			auto_overage = EXCLUDED.auto_overage,
			monthly_cap_micros = EXCLUDED.monthly_cap_micros,
			updated_at = EXCLUDED.updated_at
		RETURNING id::text, organization_id::text, plan_code, status, period_start, period_end,
		          auto_overage, monthly_cap_micros, created_at, updated_at
	`, id, sub.OrganizationID, sub.PlanCode, sub.Status, sub.PeriodStart, sub.PeriodEnd,
		sub.AutoOverage, sub.MonthlyCapMicros, created, updated).Scan(
		&out.ID, &out.OrganizationID, &out.PlanCode, &out.Status, &out.PeriodStart, &out.PeriodEnd,
		&out.AutoOverage, &out.MonthlyCapMicros, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.OrgSubscription{}, err
	}
	return out, nil
}

// SumUsageCharges 汇总组织在 [from, to) 周期内的客户侧用量金额（微元）。
func (p *PGStore) SumUsageCharges(ctx context.Context, orgID string, from, to time.Time) (int64, error) {
	var total int64
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_micros), 0) FROM usage_charges
		WHERE organization_id = $1::uuid AND created_at >= $2 AND created_at < $3
	`, orgID, from, to).Scan(&total)
	return total, err
}

// SumUsageChargesByJob 汇总单个任务已落账的客户侧用量金额（微元）。
func (p *PGStore) SumUsageChargesByJob(ctx context.Context, orgID, jobID string) (int64, error) {
	var total int64
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_micros), 0) FROM usage_charges
		WHERE organization_id = $1::uuid AND job_id = $2::uuid
	`, orgID, jobID).Scan(&total)
	return total, err
}

// ListUsageCharges 返回组织最近的用量扣费明细。
func (p *PGStore) ListUsageCharges(ctx context.Context, orgID string, limit int) ([]domain.UsageCharge, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		       COALESCE(job_id::text, ''), engine_code, COALESCE(engine_id::text, ''), phase, model,
		       token_input, token_output, input_price_micros_per_million, output_price_micros_per_million,
		       amount_micros, platform_cost_micros, idempotency_key, created_at
		FROM usage_charges WHERE organization_id = $1::uuid
		ORDER BY created_at DESC LIMIT $2
	`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.UsageCharge, 0)
	for rows.Next() {
		var c domain.UsageCharge
		if err := rows.Scan(
			&c.ID, &c.OrganizationID, &c.ProjectID, &c.RequirementID, &c.JobID, &c.EngineCode, &c.EngineID,
			&c.Phase, &c.Model, &c.TokenInput, &c.TokenOutput, &c.InputPrice, &c.OutputPrice,
			&c.AmountMicros, &c.PlatformCostMicros, &c.IdempotencyKey, &c.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// AppendUsageCharge 幂等写入一条用量扣费记录。
func (p *PGStore) AppendUsageCharge(ctx context.Context, charge domain.UsageCharge) (domain.UsageCharge, error) {
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO usage_charges (
			id, organization_id, project_id, requirement_id, job_id, engine_code, engine_id,
			phase, model, token_input, token_output, input_price_micros_per_million,
			output_price_micros_per_million, amount_micros, platform_cost_micros, idempotency_key, created_at
		) VALUES (
			$1::uuid, $2::uuid, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, NULLIF($5, '')::uuid,
			$6, NULLIF($7, '')::uuid, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17
		) ON CONFLICT (idempotency_key) DO NOTHING
	`, charge.ID, charge.OrganizationID, charge.ProjectID, charge.RequirementID, charge.JobID,
		charge.EngineCode, charge.EngineID, charge.Phase, charge.Model, charge.TokenInput, charge.TokenOutput,
		charge.InputPrice, charge.OutputPrice, charge.AmountMicros, charge.PlatformCostMicros,
		charge.IdempotencyKey, charge.CreatedAt)
	if err != nil {
		return domain.UsageCharge{}, err
	}
	if tag.RowsAffected() == 0 && charge.IdempotencyKey != "" {
		existing, getErr := p.getUsageChargeByIdempotencyKey(ctx, charge.IdempotencyKey)
		if getErr == nil {
			return existing, nil
		}
	}
	return charge, nil
}

func (p *PGStore) getUsageChargeByIdempotencyKey(ctx context.Context, key string) (domain.UsageCharge, error) {
	var c domain.UsageCharge
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		       COALESCE(job_id::text, ''), engine_code, COALESCE(engine_id::text, ''), phase, model,
		       token_input, token_output, input_price_micros_per_million, output_price_micros_per_million,
		       amount_micros, platform_cost_micros, idempotency_key, created_at
		FROM usage_charges WHERE idempotency_key = $1
	`, key).Scan(
		&c.ID, &c.OrganizationID, &c.ProjectID, &c.RequirementID, &c.JobID, &c.EngineCode, &c.EngineID,
		&c.Phase, &c.Model, &c.TokenInput, &c.TokenOutput, &c.InputPrice, &c.OutputPrice,
		&c.AmountMicros, &c.PlatformCostMicros, &c.IdempotencyKey, &c.CreatedAt,
	)
	return c, err
}

// ListAIEngines 返回平台内置 AI 引擎目录。
func (p *PGStore) ListAIEngines(ctx context.Context) ([]domain.AIEngine, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, code, display_name, tier, provider_type, base_url, model, api_key_env,
		       capabilities, enabled, sort_order, created_at
		FROM ai_engines ORDER BY sort_order, code
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.AIEngine, 0)
	for rows.Next() {
		var (
			engine domain.AIEngine
			caps   []byte
		)
		if err := rows.Scan(
			&engine.ID, &engine.Code, &engine.DisplayName, &engine.Tier, &engine.ProviderType,
			&engine.BaseURL, &engine.Model, &engine.ApiKeyEnv, &caps, &engine.Enabled,
			&engine.SortOrder, &engine.CreatedAt,
		); err != nil {
			return nil, err
		}
		if len(caps) > 0 {
			_ = json.Unmarshal(caps, &engine.Capabilities)
		}
		out = append(out, engine)
	}
	return out, rows.Err()
}

// GetAIEnginePrice 返回引擎在 at 时刻生效的价格版本。
func (p *PGStore) GetAIEnginePrice(ctx context.Context, engineID string, at time.Time) (domain.EnginePrice, error) {
	var price domain.EnginePrice
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, engine_id::text, version, effective_from,
		       input_price_micros_per_million, output_price_micros_per_million,
		       cost_input_micros_per_million, cost_output_micros_per_million, currency, created_at
		FROM engine_price_versions
		WHERE engine_id = $1::uuid AND effective_from <= $2
		ORDER BY effective_from DESC, version DESC LIMIT 1
	`, engineID, at).Scan(
		&price.ID, &price.EngineID, &price.Version, &price.EffectiveFrom,
		&price.InputPriceMicrosPerMillion, &price.OutputPriceMicrosPerMillion,
		&price.CostInputMicrosPerMillion, &price.CostOutputMicrosPerMillion,
		&price.Currency, &price.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.EnginePrice{}, billing.ErrNotFound
		}
		return domain.EnginePrice{}, err
	}
	return price, nil
}
