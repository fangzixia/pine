package store

import (
	"context"
	"time"

	"matrix/internal/db"
	"matrix/internal/domain"
)

// RecordAIUsage 在内存仓储中记录单次 AI 遥测事件（仅供单元测试）。
func (m *MemStore) RecordAIUsage(_ context.Context, ev domain.AIUsageEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ev.ID == "" {
		ev.ID = db.NewUUIDv7()
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	m.aiUsage = append(m.aiUsage, ev)
	return nil
}

// GetRequirementTokenTotal 返回内存仓储中指定需求的累计输入/输出 Token（仅供单元测试）。
func (m *MemStore) GetRequirementTokenTotal(_ context.Context, orgID, reqID string) (int64, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var inSum, outSum int64
	for _, ev := range m.aiUsage {
		if ev.OrganizationID == orgID && ev.RequirementID == reqID {
			inSum += ev.TokenInput
			outSum += ev.TokenOutput
		}
	}
	return inSum, outSum, nil
}
