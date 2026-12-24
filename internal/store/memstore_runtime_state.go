package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/domain"
)

// UpsertPreviewRoute 写入或更新预览路由；同一路由键只允许归属同一组织，防止跨租户覆盖。
func (m *MemStore) UpsertPreviewRoute(_ context.Context, orgID, key, kind, target string) error {
	orgID, key, kind, target, err := normalizePreviewRoute(orgID, key, kind, target)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if prev, exists := m.previewRoutes[key]; exists && prev.OrganizationID != orgID {
		return apperr.Conflict("PREVIEW_ROUTE_TENANT_CONFLICT", "该预览路由键已被其他组织占用")
	}
	m.previewRoutes[key] = domain.PreviewRoute{
		RouteKey:       key,
		OrganizationID: orgID,
		Kind:           kind,
		Target:         target,
		UpdatedAt:      time.Now(),
	}
	return nil
}

// GetPreviewRoute 按路由键读取预览路由，不存在时返回 NotFound 错误。
func (m *MemStore) GetPreviewRoute(_ context.Context, key string) (domain.PreviewRoute, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	route, ok := m.previewRoutes[strings.TrimSpace(key)]
	if !ok {
		return domain.PreviewRoute{}, apperr.NotFound("预览路由不存在")
	}
	return route, nil
}

// DeletePreviewRoute 按组织归属删除预览路由，路由不存在或不属于该组织时返回 NotFound 错误。
func (m *MemStore) DeletePreviewRoute(_ context.Context, orgID, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key = strings.TrimSpace(key)
	route, ok := m.previewRoutes[key]
	if !ok || route.OrganizationID != strings.TrimSpace(orgID) {
		return apperr.NotFound("预览路由不存在")
	}
	delete(m.previewRoutes, key)
	return nil
}

// ListPreviewRoutes 列出指定组织下的全部预览路由，按更新时间倒序返回副本。
func (m *MemStore) ListPreviewRoutes(_ context.Context, orgID string) ([]domain.PreviewRoute, error) {
	orgID = strings.TrimSpace(orgID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.PreviewRoute, 0)
	for _, route := range m.previewRoutes {
		if route.OrganizationID == orgID {
			out = append(out, route)
		}
	}
	slices.SortFunc(out, func(a, b domain.PreviewRoute) int {
		if a.UpdatedAt.Equal(b.UpdatedAt) {
			return strings.Compare(a.RouteKey, b.RouteKey)
		}
		if a.UpdatedAt.After(b.UpdatedAt) {
			return -1
		}
		return 1
	})
	return out, nil
}

// UpsertSandboxLease 写入或延长沙箱保活租约；同一沙箱只允许归属同一组织，且到期时间只增不减。
func (m *MemStore) UpsertSandboxLease(_ context.Context, lease domain.SandboxLease) error {
	sbxID := strings.TrimSpace(lease.SandboxID)
	orgID := strings.TrimSpace(lease.OrganizationID)
	reqID := strings.TrimSpace(lease.RequirementID)
	if sbxID == "" || orgID == "" || reqID == "" || lease.ExpiresAt.IsZero() {
		return apperr.Validation("沙箱保活租约参数不完整", map[string]string{"sandbox_lease": "沙箱、组织、需求与到期时间均不能为空"})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next := domain.SandboxLease{
		SandboxID:      sbxID,
		OrganizationID: orgID,
		RequirementID:  reqID,
		ExpiresAt:      lease.ExpiresAt,
		CreatedAt:      time.Now(),
	}
	if prev, exists := m.sandboxLeases[sbxID]; exists {
		if prev.OrganizationID != orgID {
			return apperr.Conflict("SANDBOX_LEASE_TENANT_CONFLICT", "该沙箱保活租约已被其他组织占用")
		}
		next.CreatedAt = prev.CreatedAt
		if prev.ExpiresAt.After(next.ExpiresAt) {
			next.ExpiresAt = prev.ExpiresAt
		}
	}
	m.sandboxLeases[sbxID] = next
	return nil
}

// ListSandboxLeases 列出全部沙箱保活租约，按到期时间升序返回副本。
func (m *MemStore) ListSandboxLeases(_ context.Context) ([]domain.SandboxLease, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.SandboxLease, 0, len(m.sandboxLeases))
	for _, lease := range m.sandboxLeases {
		out = append(out, lease)
	}
	slices.SortFunc(out, func(a, b domain.SandboxLease) int {
		if a.ExpiresAt.Equal(b.ExpiresAt) {
			return strings.Compare(a.SandboxID, b.SandboxID)
		}
		if a.ExpiresAt.Before(b.ExpiresAt) {
			return -1
		}
		return 1
	})
	return out, nil
}

// DeleteSandboxLease 删除指定沙箱的保活租约，租约不存在时返回 NotFound 错误。
func (m *MemStore) DeleteSandboxLease(_ context.Context, sandboxID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	sbxID := strings.TrimSpace(sandboxID)
	if _, ok := m.sandboxLeases[sbxID]; !ok {
		return apperr.NotFound("沙箱保活租约不存在")
	}
	delete(m.sandboxLeases, sbxID)
	return nil
}
