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

// AuthzPermissionNode 表示角色权限矩阵中的树形节点：
// kind="group" 表示模块或子领域分组节点；kind="permission" 表示具体权限点叶子节点。
type AuthzPermissionNode struct {
	Key            string                `json:"key"`
	Kind           string                `json:"kind"`
	Label          string                `json:"label"`
	PermissionCode string                `json:"permission_code,omitempty"`
	Children       []AuthzPermissionNode `json:"children,omitempty"`
}

// AuthzMatrix 表示角色权限矩阵的完整视图（直接授权、生效授权与权限层级树）。
type AuthzMatrix struct {
	Roles          []AuthzRole           `json:"roles"`
	Permissions    []AuthzPermission     `json:"permissions"`
	PermissionTree []AuthzPermissionNode `json:"permission_tree"`
	Direct         map[string][]string   `json:"direct"`
	Effective      map[string][]string   `json:"effective"`
	LockedOwner    []string              `json:"locked_owner"`
	Version        int                   `json:"version"`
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
	OrganizationCount int   `json:"organization_count"`
	ActiveOrgs        int   `json:"active_orgs"`
	SuspendedOrgs     int   `json:"suspended_orgs"`
	UserCount         int   `json:"user_count"`
	SystemAdminCount  int   `json:"system_admin_count"`
	ProjectCount      int   `json:"project_count"`
	TokenTotal        int64 `json:"token_total"`
}

// AdminOrg 表示平台管理端可见的组织元数据视图（不含租户项目/需求/密钥内容）。
type AdminOrg struct {
	ID                 string    `json:"id"`
	Slug               string    `json:"slug"`
	Name               string    `json:"name"`
	Status             string    `json:"status"`
	SuspendedReason    string    `json:"suspended_reason,omitempty"`
	MemberCount        int       `json:"member_count"`
	ProjectCount       int       `json:"project_count"`
	MaxProjects        int       `json:"max_projects"`
	DailyTokenLimit    int64     `json:"daily_token_limit"`
	MaxActiveSandboxes int       `json:"max_active_sandboxes"`
	CreatedAt          time.Time `json:"created_at"`
	// OwnerPendingActivation 仅在创建组织的响应中返回：表示本次创建为未注册的所有者邮箱
	// 自动新建了待激活账号（已发送激活邮件，由本人在激活链接中设置密码）。
	OwnerPendingActivation bool `json:"owner_pending_activation,omitempty"`
}

// OrgQuotas 表示平台管理员为租户配置的资源与 AI Token 配额（0 表示不限）。
type OrgQuotas struct {
	MaxProjects        int   `json:"max_projects"`
	DailyTokenLimit    int64 `json:"daily_token_limit"`
	MaxActiveSandboxes int   `json:"max_active_sandboxes"`
}

// UpdateAdminOrgPatch 表示系统管理员可修改的组织元数据与配额字段。
type UpdateAdminOrgPatch struct {
	Name               *string `json:"name"`
	Slug               *string `json:"slug"`
	Status             *string `json:"status"`
	MaxProjects        *int    `json:"max_projects"`
	DailyTokenLimit    *int64  `json:"daily_token_limit"`
	MaxActiveSandboxes *int    `json:"max_active_sandboxes"`
	Reason             string  `json:"reason"`
}

// CreateAdminOrgInput 表示系统管理员创建组织的请求参数。
type CreateAdminOrgInput struct {
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	OwnerEmail string `json:"owner_email,omitempty"`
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

// BootstrapAdminInput 表示空库首次引导创建系统管理员与初始团队组织的参数（由运维 CLI 执行）。
type BootstrapAdminInput struct {
	Email        string
	DisplayName  string
	PasswordHash string
	OrgName      string
	OrgSlug      string
}

// OrgInvitation 表示跨组织成员加入邀请：已有账号需经本人同意接受邀请后才加入目标组织，防止任意组织强行拉人或枚举账号。
type OrgInvitation struct {
	ID               string    `json:"id"`
	OrganizationID   string    `json:"organization_id"`
	OrganizationName string    `json:"organization_name,omitempty"`
	OrganizationSlug string    `json:"organization_slug,omitempty"`
	Email            string    `json:"email"`
	Role             string    `json:"role"`
	InviteCode       string    `json:"invite_code"`
	Status           string    `json:"status"` // pending | accepted | declined | revoked
	InvitedBy        string    `json:"invited_by"`
	ExpiresAt        time.Time `json:"expires_at"`
	CreatedAt        time.Time `json:"created_at"`
}

// CreateOrgMemberAccountInput 表示组织所有者/管理员按邮箱为本组织新增成员的请求参数。
// 若邮箱尚未注册，创建全局待激活账号并直接加入；若邮箱已注册，则创建组织加入邀请由本人同意后加入。
type CreateOrgMemberAccountInput struct {
	OrganizationID string `json:"-"`
	Email          string `json:"email"`
	DisplayName    string `json:"display_name,omitempty"`
	Role           string `json:"role,omitempty"`
	Reason         string `json:"reason,omitempty"`
	// CreatedBy 由服务端从当前组织管理员会话注入。
	CreatedBy string `json:"-"`
}
