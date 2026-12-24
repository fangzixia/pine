package domain

import "time"

// PreviewRoute 表示一条持久化的预览路由：将预览键映射到实时服务端点或本地静态/托管目录。
type PreviewRoute struct {
	RouteKey       string    `json:"route_key"`
	OrganizationID string    `json:"organization_id"`
	Kind           string    `json:"kind"` // target（实时服务反代端点）| static（需求静态目录）| live（平台托管发布目录）
	Target         string    `json:"target"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SandboxLease 表示验收期沙箱保活租约：在 ExpiresAt 之前沙箱不会被空闲 GC 回收。
type SandboxLease struct {
	SandboxID      string    `json:"sandbox_id"`
	OrganizationID string    `json:"organization_id"`
	RequirementID  string    `json:"requirement_id"`
	ExpiresAt      time.Time `json:"expires_at"`
	CreatedAt      time.Time `json:"created_at"`
}
