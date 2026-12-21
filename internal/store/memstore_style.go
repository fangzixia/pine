package store

import (
	"context"
	"slices"
	"time"

	"matrix/internal/domain"
)

// GetProjectStyle 返回内存仓储中指定项目的产品风格配置（仅供单元测试）。
func (m *MemStore) GetProjectStyle(_ context.Context, orgID, projectID string) (*domain.ProjectStyle, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.styles == nil {
		return nil, nil
	}
	st, ok := m.styles[projectID]
	if !ok || st.OrganizationID != orgID {
		return nil, nil
	}
	cp := st
	cp.ReferenceImages = slices.Clone(st.ReferenceImages)
	return &cp, nil
}

// UpsertProjectStyle 在内存仓储中写入或更新项目的产品风格配置（仅供单元测试）。
func (m *MemStore) UpsertProjectStyle(_ context.Context, style domain.ProjectStyle) (domain.ProjectStyle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.styles == nil {
		m.styles = make(map[string]domain.ProjectStyle)
	}
	if style.ReferenceImages == nil {
		style.ReferenceImages = []domain.StyleReferenceImage{}
	}
	style.UpdatedAt = time.Now().UTC()
	cp := style
	cp.ReferenceImages = slices.Clone(style.ReferenceImages)
	m.styles[style.ProjectID] = cp
	return style, nil
}
