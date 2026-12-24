// Package authz 提供基于 Casbin 的角色权限决策服务：权限目录由代码声明，
// 角色直接授权存放于数据库（管理端可配置），生效权限按 owner -> admin -> member 继承。
package authz

import (
	"matrix/internal/domain"
)

// Permission 表示一个权限点编码，格式为 module:action（例如 project:manage）。
type Permission string

// 权限点目录：路由与处理器统一引用这些常量，禁止散落字符串。
const (
	PermMemberRead        Permission = "member:read"
	PermProjectRead       Permission = "project:read"
	PermProjectWrite      Permission = "project:write"
	PermMemberInvite      Permission = "member:invite"
	PermMemberAccount     Permission = "member:account"
	PermRequirementAccept Permission = "requirement:accept"
	PermRequirementReview Permission = "requirement:review"
	PermProjectManage     Permission = "project:manage"
	PermProjectDeploy     Permission = "project:deploy"
	PermOrgManage         Permission = "org:manage"
	PermSecretManage      Permission = "secret:manage"
	PermMCPStdio          Permission = "mcp:stdio"
	PermAuditRead         Permission = "audit:read"
	PermBillingRead       Permission = "billing:read"
	PermBillingManage     Permission = "billing:manage"
	PermMemberManage      Permission = "member:manage"
)

// Catalog 返回全部权限点目录（按管理端矩阵展示顺序排列）。
func Catalog() []domain.AuthzPermission {
	return []domain.AuthzPermission{
		{Code: string(PermMemberRead), Module: "organization", Label: "查看成员与组织", Description: "查看组织信息、成员列表、邀请与角色说明", Risk: "normal", SortOrder: 10},
		{Code: string(PermProjectRead), Module: "project", Label: "查看项目与需求", Description: "查看项目、需求、部署记录、运行日志、预览与审计产物", Risk: "normal", SortOrder: 20},
		{Code: string(PermProjectWrite), Module: "project", Label: "协作与需求变更", Description: "创建/编辑项目、提交需求、澄清、附件、标注、风格与 AI 协作", Risk: "normal", SortOrder: 30},
		{Code: string(PermMemberInvite), Module: "organization", Label: "邀请成员", Description: "创建与撤销组织成员邀请", Risk: "normal", SortOrder: 40},
		{Code: string(PermMemberAccount), Module: "organization", Label: "成员开户与激活", Description: "为未注册邮箱开户并建立本组织成员关系（账号待激活，密码由账号本人通过激活邮件设置），以及重新发送激活邮件；不能修改账号凭证、资料或删除账号", Risk: "high", SortOrder: 45},
		{Code: string(PermRequirementAccept), Module: "project", Label: "验收通过与上线", Description: "将需求推进到验收通过或上线状态（会合并分支并打版本标签）", Risk: "high", SortOrder: 50},
		{Code: string(PermRequirementReview), Module: "project", Label: "高风险技术复核", Description: "对高风险需求执行管理员技术复核", Risk: "normal", SortOrder: 60},
		{Code: string(PermProjectManage), Module: "project", Label: "管理资源与交付配置", Description: "管理资源、环境变量、部署目标、仓库、域名、记忆与源码导出", Risk: "normal", SortOrder: 70},
		{Code: string(PermProjectDeploy), Module: "project", Label: "发布与回滚", Description: "触发生产部署、合并发布 PR、续跑部署会话", Risk: "high", SortOrder: 80},
		{Code: string(PermOrgManage), Module: "organization", Label: "管理组织设置与集成", Description: "修改组织设置、LLM 提供商、通知渠道与 MCP 服务", Risk: "normal", SortOrder: 90},
		{Code: string(PermSecretManage), Module: "organization", Label: "管理密钥", Description: "查看元数据与创建组织/项目密钥", Risk: "high", SortOrder: 100},
		{Code: string(PermMCPStdio), Module: "project", Label: "本地命令模式 MCP", Description: "配置 stdio 本地命令模式的 MCP 服务，权限较高", Risk: "high", SortOrder: 110},
		{Code: string(PermAuditRead), Module: "organization", Label: "查看审计日志", Description: "查看组织级操作审计日志", Risk: "normal", SortOrder: 120},
		{Code: string(PermBillingRead), Module: "billing", Label: "查看套餐与用量", Description: "查看套餐、账单摘要与用量流水", Risk: "normal", SortOrder: 130},
		{Code: string(PermBillingManage), Module: "billing", Label: "修改套餐与预算", Description: "变更套餐、自动超额与月度预算上限；同时禁止取消 owner 的该权限", Risk: "high", LockOwner: true, SortOrder: 140},
		{Code: string(PermMemberManage), Module: "organization", Label: "管理成员与角色", Description: "调整成员角色、移除成员与所有权转让；同时禁止取消 owner 的该权限", Risk: "high", LockOwner: true, SortOrder: 150},
	}
}

// Roles 返回系统内置的三个组织角色及其继承关系（owner -> admin -> member）。
func Roles() []domain.AuthzRole {
	return []domain.AuthzRole{
		{Code: "member", Name: "成员", Description: "基础协作与验收", Rank: 1, IsSystem: true},
		{Code: "admin", Name: "管理员", Description: "日常运营，继承成员权限", Rank: 2, ParentCode: "member", IsSystem: true},
		{Code: "owner", Name: "所有者", Description: "最终责任人，含锁定核心权限", Rank: 3, ParentCode: "admin", IsSystem: true},
	}
}

// DefaultDirectPermissions 返回首次初始化时各角色的直接授权。
func DefaultDirectPermissions() map[string][]string {
	return map[string][]string{
		"member": {
			string(PermMemberRead),
			string(PermProjectRead),
			string(PermProjectWrite),
		},
		"admin": {
			string(PermMemberInvite),
			string(PermMemberAccount),
			string(PermRequirementAccept),
			string(PermRequirementReview),
			string(PermProjectManage),
			string(PermProjectDeploy),
			string(PermOrgManage),
			string(PermSecretManage),
			string(PermAuditRead),
			string(PermBillingRead),
		},
		"owner": {
			string(PermBillingManage),
			string(PermMemberManage),
			string(PermMCPStdio),
		},
	}
}

// ModuleLabels 返回权限模块的中文展示名。
func ModuleLabels() map[string]string {
	return map[string]string{
		"organization": "组织与成员",
		"project":      "项目与交付",
		"billing":      "计费与预算",
	}
}
