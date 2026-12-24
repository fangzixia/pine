package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"matrix/internal/apperr"
	"matrix/internal/domain"
)

func normalizePreviewRoute(orgID, key, kind, target string) (string, string, string, string, error) {
	orgID = strings.TrimSpace(orgID)
	key = strings.TrimSpace(key)
	kind = strings.TrimSpace(kind)
	target = strings.TrimSpace(target)
	if orgID == "" || key == "" || target == "" {
		return "", "", "", "", apperr.Validation("预览路由参数不完整", map[string]string{"route": "组织、路由键与目标均不能为空"})
	}
	switch kind {
	case "target", "static", "live":
	default:
		return "", "", "", "", apperr.Validation("预览路由类型不合法", map[string]string{"kind": "仅支持 target / static / live"})
	}
	return orgID, key, kind, target, nil
}

// UpsertPreviewRoute 写入或更新预览路由；同一路由键只允许归属同一组织，防止跨租户覆盖。
func (p *PGStore) UpsertPreviewRoute(ctx context.Context, orgID, key, kind, target string) error {
	orgID, key, kind, target, err := normalizePreviewRoute(orgID, key, kind, target)
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO preview_routes (route_key, organization_id, kind, target, updated_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (route_key) DO UPDATE SET
			kind = EXCLUDED.kind,
			target = EXCLUDED.target,
			updated_at = NOW()
		WHERE preview_routes.organization_id = EXCLUDED.organization_id
	`, key, orgID, kind, target)
	if err != nil {
		return fmt.Errorf("保存预览路由失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("PREVIEW_ROUTE_TENANT_CONFLICT", "该预览路由键已被其他组织占用")
	}
	return nil
}

// GetPreviewRoute 按路由键读取预览路由；供反向代理在内存缓存未命中时回查恢复。
func (p *PGStore) GetPreviewRoute(ctx context.Context, key string) (domain.PreviewRoute, error) {
	var route domain.PreviewRoute
	err := p.pool.QueryRow(ctx, `
		SELECT route_key, organization_id, kind, target, updated_at
		FROM preview_routes WHERE route_key = $1
	`, strings.TrimSpace(key)).Scan(&route.RouteKey, &route.OrganizationID, &route.Kind, &route.Target, &route.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.PreviewRoute{}, apperr.NotFound("预览路由不存在")
		}
		return domain.PreviewRoute{}, fmt.Errorf("查询预览路由失败: %w", err)
	}
	return route, nil
}

// DeletePreviewRoute 按组织归属删除预览路由，避免跨租户删除他人路由。
func (p *PGStore) DeletePreviewRoute(ctx context.Context, orgID, key string) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM preview_routes WHERE route_key = $1 AND organization_id = $2
	`, strings.TrimSpace(key), strings.TrimSpace(orgID))
	if err != nil {
		return fmt.Errorf("删除预览路由失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("预览路由不存在")
	}
	return nil
}

// ListPreviewRoutes 列出指定组织下的全部预览路由，供管理与测试核对持久化结果。
func (p *PGStore) ListPreviewRoutes(ctx context.Context, orgID string) ([]domain.PreviewRoute, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT route_key, organization_id, kind, target, updated_at
		FROM preview_routes WHERE organization_id = $1 ORDER BY updated_at DESC
	`, strings.TrimSpace(orgID))
	if err != nil {
		return nil, fmt.Errorf("查询预览路由列表失败: %w", err)
	}
	defer rows.Close()
	out := make([]domain.PreviewRoute, 0)
	for rows.Next() {
		var route domain.PreviewRoute
		if err := rows.Scan(&route.RouteKey, &route.OrganizationID, &route.Kind, &route.Target, &route.UpdatedAt); err != nil {
			return nil, fmt.Errorf("读取预览路由记录失败: %w", err)
		}
		out = append(out, route)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历预览路由记录失败: %w", err)
	}
	return out, nil
}

// UpsertSandboxLease 写入或延长沙箱保活租约；同一沙箱只允许归属同一组织，且到期时间只增不减。
func (p *PGStore) UpsertSandboxLease(ctx context.Context, lease domain.SandboxLease) error {
	sbxID := strings.TrimSpace(lease.SandboxID)
	orgID := strings.TrimSpace(lease.OrganizationID)
	reqID := strings.TrimSpace(lease.RequirementID)
	if sbxID == "" || orgID == "" || reqID == "" || lease.ExpiresAt.IsZero() {
		return apperr.Validation("沙箱保活租约参数不完整", map[string]string{"sandbox_lease": "沙箱、组织、需求与到期时间均不能为空"})
	}
	tag, err := p.pool.Exec(ctx, `
		INSERT INTO sandbox_leases (sandbox_id, organization_id, requirement_id, expires_at, created_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (sandbox_id) DO UPDATE SET
			requirement_id = EXCLUDED.requirement_id,
			expires_at = GREATEST(sandbox_leases.expires_at, EXCLUDED.expires_at)
		WHERE sandbox_leases.organization_id = EXCLUDED.organization_id
	`, sbxID, orgID, reqID, lease.ExpiresAt)
	if err != nil {
		return fmt.Errorf("保存沙箱保活租约失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("SANDBOX_LEASE_TENANT_CONFLICT", "该沙箱保活租约已被其他组织占用")
	}
	return nil
}

// ListSandboxLeases 列出全部沙箱保活租约（供 Worker 启动恢复与 GC 巡检，不按单一租户过滤）。
func (p *PGStore) ListSandboxLeases(ctx context.Context) ([]domain.SandboxLease, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT sandbox_id, organization_id, requirement_id, expires_at, created_at
		FROM sandbox_leases ORDER BY expires_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("查询沙箱保活租约列表失败: %w", err)
	}
	defer rows.Close()
	out := make([]domain.SandboxLease, 0)
	for rows.Next() {
		var lease domain.SandboxLease
		if err := rows.Scan(&lease.SandboxID, &lease.OrganizationID, &lease.RequirementID, &lease.ExpiresAt, &lease.CreatedAt); err != nil {
			return nil, fmt.Errorf("读取沙箱保活租约记录失败: %w", err)
		}
		out = append(out, lease)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历沙箱保活租约记录失败: %w", err)
	}
	return out, nil
}

// DeleteSandboxLease 删除指定沙箱的保活租约，租约不存在时返回明确 NotFound 错误。
func (p *PGStore) DeleteSandboxLease(ctx context.Context, sandboxID string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM sandbox_leases WHERE sandbox_id = $1`, strings.TrimSpace(sandboxID))
	if err != nil {
		return fmt.Errorf("删除沙箱保活租约失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("沙箱保活租约不存在")
	}
	return nil
}
