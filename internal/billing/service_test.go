package billing_test

import (
	"context"
	"sync"
	"testing"

	"matrix/internal/billing"
	"matrix/internal/domain"
)

type memLedgerStore struct {
	mu      sync.Mutex
	balance int64
	entries []domain.UsageLedgerEntry
	seen    map[string]domain.UsageLedgerEntry
}

func (m *memLedgerStore) GetOrgCreditsBalance(_ context.Context, _ string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.balance, nil
}

func (m *memLedgerStore) AppendLedgerEntry(_ context.Context, entry domain.UsageLedgerEntry) (domain.UsageLedgerEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, ok := m.seen[entry.IdempotencyKey]; ok {
		return prev, nil
	}
	m.balance += entry.AmountMicros
	entry.BalanceAfterMicros = m.balance
	m.seen[entry.IdempotencyKey] = entry
	m.entries = append(m.entries, entry)
	return entry, nil
}

func (m *memLedgerStore) ListLedgerEntries(_ context.Context, _ string, _ int) ([]domain.UsageLedgerEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entries, nil
}

func TestBillingQuotaAndIdempotency(t *testing.T) {
	ctx := context.Background()
	store := &memLedgerStore{balance: 100 * billing.MicrosPerCredit, seen: map[string]domain.UsageLedgerEntry{}}
	svc := billing.NewService(store)

	if err := svc.CheckQuota(ctx, "org-1", 50*billing.MicrosPerCredit); err != nil {
		t.Fatalf("CheckQuota() unexpected error: %v", err)
	}

	// 重复幂等键不应重复扣费。
	for range 3 {
		_, err := svc.ChargeUsage(ctx, domain.UsageLedgerEntry{
			OrganizationID: "org-1",
			EntryType:      "llm_usage",
			AmountMicros:   10 * billing.MicrosPerCredit,
			Quantity:       1000,
			Unit:           "tokens",
			IdempotencyKey: "run-1-step-1",
		})
		if err != nil {
			t.Fatalf("ChargeUsage() error = %v", err)
		}
	}

	bal, _, _ := svc.ListLedger(ctx, "org-1", 10)
	if bal != 90*billing.MicrosPerCredit {
		t.Fatalf("balance = %d, want %d", bal, 90*billing.MicrosPerCredit)
	}

	// BYOK 调用不扣减平台 Credits。
	_, err := svc.ChargeUsage(ctx, domain.UsageLedgerEntry{
		OrganizationID: "org-1",
		EntryType:      "llm_usage",
		AmountMicros:   25 * billing.MicrosPerCredit,
		IsBYOK:         true,
		Quantity:       2500,
		Unit:           "tokens",
		IdempotencyKey: "run-1-byok",
	})
	if err != nil {
		t.Fatalf("ChargeUsage(BYOK) error = %v", err)
	}
	bal, _, _ = svc.ListLedger(ctx, "org-1", 10)
	if bal != 90*billing.MicrosPerCredit {
		t.Fatalf("BYOK should not deduct credits: balance = %d", bal)
	}
}
