package domain

import "strings"

// 组织内置角色编码与等级：owner > admin > member。
const (
	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"
)

// RoleRank 返回组织角色等级，用于“目标角色不得高于操作者”的领域不变量。
func RoleRank(role string) int {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case RoleOwner:
		return 3
	case RoleAdmin:
		return 2
	case RoleMember:
		return 1
	default:
		return 0
	}
}

// IsOrgRole 判断是否为合法的组织内置角色。
func IsOrgRole(role string) bool {
	return RoleRank(role) > 0
}

// CanManageMember 判断操作者是否可以管理（调整角色/移除）目标成员：
// 所有者可管理任意成员（最后一名所有者与自我移除由处理器额外保护）；其他角色只能管理等级更低的成员。
func CanManageMember(actorRole, targetRole string) bool {
	actor := strings.ToLower(strings.TrimSpace(actorRole))
	target := strings.ToLower(strings.TrimSpace(targetRole))
	if actor == RoleOwner {
		return IsOrgRole(target)
	}
	return RoleRank(actor) > RoleRank(target) && RoleRank(target) > 0
}

// CanAssignRole 判断操作者是否可以把成员调整为 newRole：
// 所有者可任免 owner/admin/member；其他角色只能授予低于自身等级的角色（管理员仅可授予 member）。
func CanAssignRole(actorRole, targetRole, newRole string) bool {
	actor := strings.ToLower(strings.TrimSpace(actorRole))
	newRole = strings.ToLower(strings.TrimSpace(newRole))
	if !IsOrgRole(newRole) || !CanManageMember(actor, targetRole) {
		return false
	}
	if actor == RoleOwner {
		return true
	}
	return RoleRank(newRole) < RoleRank(actor)
}

// CanCreateMemberRole 判断操作者是否可以创建或添加指定角色的成员：所有者可添加 admin/member，管理员仅可添加 member。
func CanCreateMemberRole(actorRole, targetRole string) bool {
	actor := strings.ToLower(strings.TrimSpace(actorRole))
	targetRole = strings.ToLower(strings.TrimSpace(targetRole))
	if !IsOrgRole(targetRole) {
		return false
	}
	if actor == RoleOwner {
		return targetRole == RoleAdmin || targetRole == RoleMember
	}
	if actor == RoleAdmin {
		return targetRole == RoleMember
	}
	return false
}
