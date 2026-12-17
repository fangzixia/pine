// Package billing 提供多租户组织的 Credits 配额校验、幂等账本扣费以及可扩展的支付充值适配器。
package billing

import (
	"context"
	"fmt"

	"matrix/internal/apperr"
	"matrix/internal/domain"
)

// MicrosPerCredit 定义 1 Credit 对应的微单位数量，避免浮点精度误差。
const MicrosPerCredit int64 = 1_000_000

// Store 定义账本服务所需的消费侧持久化接口。
type Store interface {
	GetOrgCreditsBalance(ctx context.Context, orgID string) (int64, error)
	AppendLedgerEntry(ctx context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error)
	ListLedgerEntries(ctx context.Context, orgID string, limit int) ([]domain.UsageLedgerEntry, error)
}

// BillingProvider 定义充值支付通道适配器接口（首期内置 ManualProvider，预留 Stripe 扩展）。
type BillingProvider interface {
	Name() string
	CreateTopUp(ctx context.Context, orgID string, credits int64) (idempotencyKey string, err error)
}

// ManualProvider 实现开发/测试及手动入账的模拟充值通道。
type ManualProvider struct{}

// Name 返回适配器名称。
func (ManualProvider) Name() string { return "manual" }

// CreateTopUp 生成一次手动充值的幂等凭证。
func (ManualProvider) CreateTopUp(_ context.Context, orgID string, credits int64) (string, error) {
	if credits <= 0 {
		return "", apperr.BadRequest("INVALID_TOPUP", "充值额度必须大于 0")
	}
	return fmt.Sprintf("manual:%s:%d", orgID, credits), nil
}

// Service 封装组织 Credits 账本与用量扣费逻辑。
type Service struct {
	store Store
}

// NewService 创建账本服务实例。
func NewService(store Store) *Service {
	return &Service{store: store}
}

// CheckQuota 校验组织是否有足够 Credits 执行下一阶段 AI 或沙箱任务。
func (s *Service) CheckQuota(ctx context.Context, orgID string, minRequiredMicros int64) error {
	balance, err := s.store.GetOrgCreditsBalance(ctx, orgID)
	if err != nil {
		return fmt.Errorf("查询组织额度失败: %w", err)
	}
	if balance < minRequiredMicros {
		return apperr.New(402, "ORG_QUOTA_EXCEEDED", "组织 Credits 余额不足，请先充值或配置组织 BYOK 密钥")
	}
	return nil
}

// ChargeUsage 记录一次 LLM Token 或沙箱时长消耗；若使用 BYOK，费用记 0 但仍保留 Token 审计流水。
func (s *Service) ChargeUsage(ctx context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error) {
	if entry.IdempotencyKey == "" {
		return domain.UsageLedgerEntry{}, apperr.BadRequest("MISSING_IDEMPOTENCY_KEY", "账本写入必须提供幂等键")
	}
	if entry.IsBYOK {
		entry.AmountMicros = 0
	} else if entry.AmountMicros > 0 {
		// 扣费流水必须以负数入账。
		entry.AmountMicros = -entry.AmountMicros
	}
	return s.store.AppendLedgerEntry(ctx, entry)
}

// TopUpCredits 向组织账户充值 Credits 并写入不可变账本。
func (s *Service) TopUpCredits(ctx context.Context, orgID, userID string, credits int64, idempotencyKey string) (domain.UsageLedgerEntry, error) {
	if credits <= 0 {
		return domain.UsageLedgerEntry{}, apperr.BadRequest("INVALID_TOPUP", "充值额度必须大于 0")
	}
	entry := domain.UsageLedgerEntry{
		OrganizationID: orgID,
		EntryType:      "credit_topup",
		AmountMicros:   credits * MicrosPerCredit,
		Quantity:       credits,
		Unit:           "credits",
		IdempotencyKey: idempotencyKey,
		Metadata:       map[string]any{"source": "manual_topup", "user_id": userID},
	}
	return s.store.AppendLedgerEntry(ctx, entry)
}

// ListLedger 查询组织用量账本明细与当前余额。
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
