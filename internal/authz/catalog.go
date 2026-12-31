// Package authz 提供基于 Casbin 的角色权限决策服务：权限目录由代码声明，
// 角色直接授权存放于数据库（管理端可配置），生效权限按 owner -> admin -> member 继承。
package authz

import (
	"pine/internal/domain"
)

// Permission 表示一个权限点编码，格式为 module:action（例如 project:manage）。
type Permission string

// 权限点目录：路由与处理器统一引用这些常量，禁止散落字符串。
const (
	PermMemberRead        Permission = "member:read"
	PermProjectRead       Permission = "project:read"
	PermProjectWrite      Permission = "project:write"
	PermMemberAccount     Permission = "member:account"
	PermRequirementAccept Permission = "requirement:accept"
	PermProjectManage     Permission = "project:manage"
	PermProjectDeploy     Permission = "project:deploy"
	PermOrgManage         Permission = "org:manage"
	PermSecretManage      Permission = "secret:manage"
	PermMCPStdio          Permission = "mcp:stdio"
	PermAuditRead         Permission = "audit:read"
	PermTokenStatsRead    Permission = "tokens:read"
	PermMemberManage      Permission = "member:manage"
)

// Catalog 返回全部权限点目录（按权限层级树的展示顺序排列）。
func Catalog() []domain.AuthzPermission {
	return []domain.AuthzPermission{
		{Code: string(PermMemberRead), Module: "organization", Label: "查看成员与组织", Description: "查看组织信息、成员列表与角色说明", Risk: "normal", SortOrder: 10},
		{Code: string(PermMemberAccount), Module: "organization", Label: "成员开户与激活", Description: "按邮箱为本组织新增成员（新邮箱自动开户并发送激活邮件，已有邮箱直接加入本组织），以及重新发送激活邮件；不能修改账号凭证、资料或删除账号", Risk: "high", SortOrder: 20},
		{Code: string(PermMemberManage), Module: "organization", Label: "管理成员与角色", Description: "调整成员角色、移除成员与所有权转让；同时禁止取消 owner 的该权限", Risk: "high", LockOwner: true, SortOrder: 30},
		{Code: string(PermOrgManage), Module: "organization", Label: "管理组织设置与集成", Description: "修改组织设置、LLM 提供商、通知渠道与 MCP 服务", Risk: "normal", SortOrder: 40},
		{Code: string(PermSecretManage), Module: "organization", Label: "管理密钥", Description: "查看元数据与创建组织/项目密钥", Risk: "high", SortOrder: 50},
		{Code: string(PermAuditRead), Module: "organization", Label: "查看审计日志", Description: "查看组织级操作审计日志", Risk: "normal", SortOrder: 60},
		{Code: string(PermProjectRead), Module: "project", Label: "查看项目与需求", Description: "查看项目、需求、部署记录、运行日志、预览与审计产物", Risk: "normal", SortOrder: 70},
		{Code: string(PermProjectWrite), Module: "project", Label: "协作与需求变更", Description: "创建/编辑项目、提交需求、澄清、附件、标注、风格与 AI 协作", Risk: "normal", SortOrder: 80},
		{Code: string(PermRequirementAccept), Module: "project", Label: "验收通过与上线", Description: "将需求推进到验收通过或上线状态（会合并分支并打版本标签）", Risk: "high", SortOrder: 90},
		{Code: string(PermProjectManage), Module: "project", Label: "管理资源与交付配置", Description: "管理资源、环境变量、部署目标、仓库、域名、记忆与项目导出", Risk: "normal", SortOrder: 100},
		{Code: string(PermProjectDeploy), Module: "project", Label: "发布与回滚", Description: "触发生产部署、合并发布 PR、续跑部署会话", Risk: "high", SortOrder: 110},
		{Code: string(PermMCPStdio), Module: "project", Label: "本地命令模式 MCP", Description: "配置 stdio 本地命令模式的 MCP 服务，权限较高", Risk: "high", SortOrder: 120},
		{Code: string(PermTokenStatsRead), Module: "tokens", Label: "查看 Token 统计", Description: "查看组织 AI 调用 Token 累计用量、趋势与明细", Risk: "normal", SortOrder: 130},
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
			string(PermMemberAccount),
			string(PermRequirementAccept),
			string(PermProjectManage),
			string(PermProjectDeploy),
			string(PermOrgManage),
			string(PermSecretManage),
			string(PermAuditRead),
			string(PermTokenStatsRead),
		},
		"owner": {
			string(PermMemberManage),
		},
	}
}

type permissionTreeSpec struct {
	key      string
	label    string
	children []permissionTreeSpec
	codes    []Permission
}

// PermissionTree 将权限目录组织为保持业务领域层级的树形结构（模块 -> 子领域 -> 权限点）。
// 若目录中存在未显式归组的权限点，会自动挂接到对应模块节点下，确保不会遗漏。
func PermissionTree(perms []domain.AuthzPermission) []domain.AuthzPermissionNode {
	byCode := make(map[string]domain.AuthzPermission, len(perms))
	for _, p := range perms {
		byCode[p.Code] = p
	}
	placed := make(map[string]bool, len(perms))

	specs := []permissionTreeSpec{
		{
			key:   "organization",
			label: "组织与成员",
			children: []permissionTreeSpec{
				{
					key:   "organization.members",
					label: "成员治理",
					codes: []Permission{PermMemberRead, PermMemberAccount, PermMemberManage},
				},
				{
					key:   "organization.governance",
					label: "组织配置与安全",
					codes: []Permission{PermOrgManage, PermSecretManage, PermAuditRead},
				},
			},
		},
		{
			key:   "project",
			label: "项目与交付",
			children: []permissionTreeSpec{
				{
					key:   "project.collab",
					label: "项目与需求协作",
					codes: []Permission{PermProjectRead, PermProjectWrite, PermRequirementAccept},
				},
				{
					key:   "project.delivery",
					label: "资源配置与发布",
					codes: []Permission{PermProjectManage, PermProjectDeploy, PermMCPStdio},
				},
			},
		},
		{
			key:   "tokens",
			label: "Token 统计",
			codes: []Permission{PermTokenStatsRead},
		},
	}

	var build func(spec permissionTreeSpec) (domain.AuthzPermissionNode, bool)
	build = func(spec permissionTreeSpec) (domain.AuthzPermissionNode, bool) {
		node := domain.AuthzPermissionNode{
			Key:   spec.key,
			Kind:  "group",
			Label: spec.label,
		}
		for _, childSpec := range spec.children {
			if childNode, ok := build(childSpec); ok {
				node.Children = append(node.Children, childNode)
			}
		}
		for _, code := range spec.codes {
			p, ok := byCode[string(code)]
			if !ok {
				continue
			}
			placed[p.Code] = true
			node.Children = append(node.Children, domain.AuthzPermissionNode{
				Key:            p.Code,
				Kind:           "permission",
				Label:          p.Label,
				PermissionCode: p.Code,
			})
		}
		return node, len(node.Children) > 0
	}

	roots := make([]domain.AuthzPermissionNode, 0, len(specs))
	rootIndex := make(map[string]int, len(specs))
	for _, spec := range specs {
		if node, ok := build(spec); ok {
			rootIndex[node.Key] = len(roots)
			roots = append(roots, node)
		}
	}

	// 将任何新增但尚未在层级声明中单独归组的权限点自动附加到所属模块节点。
	for _, p := range perms {
		if placed[p.Code] {
			continue
		}
		leaf := domain.AuthzPermissionNode{
			Key:            p.Code,
			Kind:           "permission",
			Label:          p.Label,
			PermissionCode: p.Code,
		}
		modKey := p.Module
		if modKey == "" {
			modKey = "other"
		}
		if idx, ok := rootIndex[modKey]; ok {
			roots[idx].Children = append(roots[idx].Children, leaf)
		} else {
			rootIndex[modKey] = len(roots)
			roots = append(roots, domain.AuthzPermissionNode{
				Key:      modKey,
				Kind:     "group",
				Label:    modKey,
				Children: []domain.AuthzPermissionNode{leaf},
			})
		}
	}
	return roots
}
