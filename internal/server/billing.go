package server

import (
	"net/http"
	"os"
	"strings"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/billing"
)

// handleListBillingPlans 返回对客户公开的套餐目录与平台内置 AI 引擎概况（不含任何密钥）。
func (s *Server) handleListBillingPlans(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	plans, err := s.billSvc.ListPlans(r.Context())
	if err != nil {
		return err
	}
	engines, err := s.repo.ListAIEngines(r.Context())
	if err != nil {
		return err
	}
	engineViews := make([]map[string]any, 0, len(engines))
	for _, engine := range engines {
		keyEnv := strings.TrimSpace(engine.ApiKeyEnv)
		if keyEnv == "" {
			keyEnv = "MATRIX_ENGINE_" + strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(engine.Code)) + "_API_KEY"
		}
		engineViews = append(engineViews, map[string]any{
			"code":         engine.Code,
			"display_name": engine.DisplayName,
			"tier":         engine.Tier,
			"enabled":      engine.Enabled,
			"configured":   strings.TrimSpace(os.Getenv(keyEnv)) != "",
			"capabilities": engine.Capabilities,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans, "engines": engineViews}, reqID)
	return nil
}

// handleGetBillingSummary 返回当前组织套餐、本期用量、剩余额度与近期消耗明细。
func (s *Server) handleGetBillingSummary(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	summary, err := s.billSvc.Summary(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, summary, reqID)
	return nil
}

// handleChangeSubscription 供管理员切换套餐或调整超量后付与月度预算上限。
func (s *Server) handleChangeSubscription(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		PlanCode         string `json:"plan_code"`
		AutoOverage      *bool  `json:"auto_overage"`
		MonthlyCapMicros *int64 `json:"monthly_cap_micros"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.PlanCode) == "" && body.AutoOverage == nil && body.MonthlyCapMicros == nil {
		return apperr.BadRequest("EMPTY_SUBSCRIPTION_CHANGE", "请至少提供 plan_code、auto_overage 或 monthly_cap_micros 中的一项")
	}
	summary, err := s.billSvc.ChangeSubscription(r.Context(), org.OrganizationID, billing.SubscriptionChange{
		PlanCode:         body.PlanCode,
		AutoOverage:      body.AutoOverage,
		MonthlyCapMicros: body.MonthlyCapMicros,
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "billing.subscription_changed", "organization", org.OrganizationID,
		"调整套餐或预算护栏为 "+summary.Plan.Name,
		map[string]any{
			"plan_code":          summary.Plan.Code,
			"auto_overage":       summary.AutoOverage,
			"monthly_cap_micros": summary.MonthlyCapMicros,
		})
	writeJSON(w, http.StatusOK, summary, reqID)
	return nil
}
