package domain

import (
	"strings"
	"time"
)

// AuthzPermission 表示权限点目录中的一项权限定义（由代码声明，启动时同步入库）。
type AuthzPermission struct {
	Code        string `json:"code"`
	Module      string `json:"module"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Risk        string `json:"risk"` // normal | high
	LockOwner   bool   `json:"lock_owner"`
	SortOrder   int    `json:"sort_order"`
}

// AuthzRole 表示系统内置组织角色及其继承关系。
type AuthzRole struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Rank        int    `json:"rank"`
	ParentCode  string `json:"parent_code,omitempty"`
	IsSystem    bool   `json:"is_system"`
}

// AuthzMatrix 表示角色权限矩阵的完整视图（直接授权与生效授权）。
type AuthzMatrix struct {
	Roles        []AuthzRole         `json:"roles"`
	Permissions  []AuthzPermission   `json:"permissions"`
	Direct       map[string][]string `json:"direct"`
	Effective    map[string][]string `json:"effective"`
	LockedOwner  []string            `json:"locked_owner"`
	Version      int                 `json:"version"`
	ModuleLabels map[string]string   `json:"module_labels,omitempty"`
}

// AuthzRevision 表示一次权限策略变更的快照。
type AuthzRevision struct {
	ID          string              `json:"id"`
	Version     int                 `json:"version"`
	Snapshot    map[string][]string `json:"snapshot"`
	Reason      string              `json:"reason"`
	ActorUserID string              `json:"actor_user_id"`
	ActorEmail  string              `json:"actor_email"`
	CreatedAt   time.Time           `json:"created_at"`
}

// PlatformAuditLog 表示平台管理端的不可变审计日志。
type PlatformAuditLog struct {
	ID          string         `json:"id"`
	ActorUserID string         `json:"actor_user_id"`
	ActorEmail  string         `json:"actor_email"`
	Action      string         `json:"action"`
	TargetType  string         `json:"target_type"`
	TargetID    string         `json:"target_id"`
	Summary     string         `json:"summary"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

// AdminOverview 表示平台管理端概览统计。
type AdminOverview struct {
	OrganizationCount int         `json:"organization_count"`
	ActiveOrgs        int         `json:"active_orgs"`
	SuspendedOrgs     int         `json:"suspended_orgs"`
	UserCount         int         `json:"user_count"`
	SystemAdminCount  int         `json:"system_admin_count"`
	ProjectCount      int         `json:"project_count"`
	PlanDistribution  []PlanCount `json:"plan_distribution"`
}

// PlanCount 表示某个套餐下的组织数量。
type PlanCount struct {
	PlanCode string `json:"plan_code"`
	Count    int    `json:"count"`
}

// AdminOrg 表示平台管理端可见的组织元数据视图（不含租户项目/需求/密钥内容）。
type AdminOrg struct {
	ID               string    `json:"id"`
	Slug             string    `json:"slug"`
	Name             string    `json:"name"`
	Status           string    `json:"status"`
	SuspendedReason  string    `json:"suspended_reason,omitempty"`
	PlanCode         string    `json:"plan_code"`
	SubscriptionStat string    `json:"subscription_status,omitempty"`
	AutoOverage      bool      `json:"auto_overage"`
	MonthlyCapMicros int64     `json:"monthly_cap_micros"`
	MemberCount      int       `json:"member_count"`
	ProjectCount     int       `json:"project_count"`
	CreatedAt        time.Time `json:"created_at"`
	// OwnerPendingActivation 仅在创建组织的响应中返回：表示本次创建为未注册的所有者邮箱
	// 自动新建了待激活账号（已发送激活邮件，由本人在激活链接中设置密码）。
	OwnerPendingActivation bool `json:"owner_pending_activation,omitempty"`
}

// UpdateAdminOrgPatch 表示系统管理员可修改的组织元数据字段。
type UpdateAdminOrgPatch struct {
	Name             *string `json:"name"`
	Slug             *string `json:"slug"`
	Status           *string `json:"status"`
	Reason           string  `json:"reason"`
	PlanCode         *string `json:"plan_code"`
	AutoOverage      *bool   `json:"auto_overage"`
	MonthlyCapMicros *int64  `json:"monthly_cap_micros"`
}

// CreateAdminOrgInput 表示系统管理员创建组织的请求参数。
type CreateAdminOrgInput struct {
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	OwnerEmail string `json:"owner_email,omitempty"`
	PlanCode   string `json:"plan_code,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// CreatedBy 由服务端从当前系统管理员会话注入，用于记录组织创建者。
	CreatedBy string `json:"-"`
}

// AdminUser 表示平台管理端可见的用户元数据视图。
type AdminUser struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	PlatformRole string `json:"platform_role"`
	OrgCount     int    `json:"org_count"`
	// AdminOrgCount 表示用户担任所有者/管理员的团队组织数量（不含个人工作区）。
	AdminOrgCount int `json:"admin_org_count"`
	// AdminAccount 表示该账号是否属于平台系统管理员可管理的“管理员账号”。
	AdminAccount bool `json:"admin_account"`
	// PendingActivation 表示账号尚未激活：密码由账号本人通过激活邮件设置前不可登录。
	PendingActivation bool      `json:"pending_activation"`
	CreatedAt         time.Time `json:"created_at"`
}

// IsAdminAccount 判断账号是否为平台系统管理员可管理的“管理员账号”：
// 系统管理员，或至少在一个非个人工作区的团队组织中担任所有者/管理员。
// 普通成员账号（含仅拥有个人工作区的自助注册用户）由所属组织管理员管理。
func IsAdminAccount(platformRole string, teamAdminOrgCount int) bool {
	return strings.EqualFold(strings.TrimSpace(platformRole), "system_admin") || teamAdminOrgCount > 0
}

// PlatformManagesUser 判断账号是否在平台系统管理员的管理范围内：
// 管理员账号（见 IsAdminAccount），以及当前不属于任何有效组织（含个人工作区）的无组织账号。
// 无组织账号不在任何组织管理员的管理范围内，只能由平台查看并在清理时删除以释放邮箱。
func PlatformManagesUser(platformRole string, teamAdminOrgCount, activeOrgCount int) bool {
	return IsAdminAccount(platformRole, teamAdminOrgCount) || activeOrgCount == 0
}

// CreateAdminUserInput 表示系统管理员创建管理员账号的请求参数。
// 账号本身为全局账号（不归属任何组织），密码由账号本人通过激活邮件设置，平台管理员不设定初始密码。
// 平台端创建的账号固定为非系统管理员，并仅在指定的团队组织中担任所有者（owner）；
// 系统管理员角色需在创建后通过账号调整单独授予，组织管理员与普通成员账号由组织端开户创建。
type CreateAdminUserInput struct {
	Email          string `json:"email"`
	DisplayName    string `json:"display_name,omitempty"`
	OrganizationID string `json:"organization_id"`
	Reason         string `json:"reason,omitempty"`
	// CreatedBy 由服务端从当前系统管理员会话注入。
	CreatedBy string `json:"-"`
}

// UpdateAdminUserPatch 表示系统管理员可修改的管理员账号字段；nil 表示不修改。
// 账号资料（邮箱/显示名）与密码归账号本人管理，平台端仅可调整平台角色与发送重置密码邮件。
type UpdateAdminUserPatch struct {
	PlatformRole *string `json:"platform_role"`
	Reason       string  `json:"reason"`
}

// UpdateAdminUserInput 表示传入存储层的管理员账号更新。
type UpdateAdminUserInput struct {
	PlatformRole *string
}

// CreateOrgMemberAccountInput 表示组织所有者/管理员为未注册邮箱开户并建立组织成员关系的请求参数。
// 账号为全局账号且初始无密码（待激活），由账号本人通过激活邮件设置密码；不创建个人工作区。
// Role 为开户时分配的组织角色（admin 或 member，默认 member），权限随角色由权限矩阵自动授予。
type CreateOrgMemberAccountInput struct {
	OrganizationID string `json:"-"`
	Email          string `json:"email"`
	DisplayName    string `json:"display_name,omitempty"`
	Role           string `json:"role,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// CreatedBy 由服务端从当前组织管理员会话注入。
	CreatedBy string `json:"-"`
}
