package domain

import (
	"fmt"
	"slices"
	"strings"
)

// ActionDescriptor 描述当前需求状态允许执行的操作，用于服务端校验与前端主按钮渲染。
type ActionDescriptor struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	Style  string `json:"style"` // primary | outline | danger
}

var allowedTransitions = map[RequirementStatus][]RequirementStatus{
	StatusDraft:      {StatusPlanning, StatusDeveloping, StatusCancelled},
	StatusPlanning:   {StatusPlanReview, StatusDeveloping, StatusFailed, StatusCancelled},
	StatusPlanReview: {StatusPlanning, StatusDeveloping, StatusCancelled},
	StatusDeveloping: {StatusTesting, StatusFailed, StatusCancelled},
	StatusTesting:    {StatusReviewing, StatusDeveloping, StatusFailed},
	StatusReviewing:  {StatusDeveloping, StatusAccepted, StatusCancelled},
	StatusAccepted:   {StatusDeploying, StatusDeveloping},
	StatusDeploying:  {StatusDeployed, StatusAccepted, StatusFailed},
	StatusDeployed:   {StatusDeveloping},
	StatusFailed:     {StatusDeveloping, StatusCancelled},
	StatusCancelled:  {StatusDraft},
}

// CanTransition 判断需求状态从 from 跃迁到 to 是否符合状态机规则。
func CanTransition(from, to RequirementStatus) bool {
	targets, ok := allowedTransitions[from]
	if !ok {
		return false
	}
	return slices.Contains(targets, to)
}

// ValidateTransition 校验状态跃迁并在非法时返回明确中文错误。
func ValidateTransition(from, to RequirementStatus) error {
	if !CanTransition(from, to) {
		return fmt.Errorf("需求状态不允许从 %s 跃迁至 %s", from, to)
	}
	return nil
}

// AvailableActions 根据当前状态返回可执行操作列表，防止前端跳过测试或人工验收。
func AvailableActions(status RequirementStatus) []ActionDescriptor {
	switch status {
	case StatusDraft:
		return []ActionDescriptor{
			{Action: "start_develop", Label: "开始 AI 开发", Style: "primary"},
		}
	case StatusPlanReview:
		return []ActionDescriptor{
			{Action: "approve_plan", Label: "确认方案并开发", Style: "primary"},
			{Action: "revise_plan", Label: "调整方案", Style: "outline"},
		}
	case StatusDeveloping:
		return []ActionDescriptor{
			{Action: "stop", Label: "停止", Style: "danger"},
		}
	case StatusTesting:
		return []ActionDescriptor{
			{Action: "view_logs", Label: "查看测试日志", Style: "outline"},
		}
	case StatusReviewing:
		return []ActionDescriptor{
			{Action: "approve", Label: "验收通过", Style: "primary"},
			{Action: "reject", Label: "驳回", Style: "danger"},
		}
	case StatusAccepted:
		return []ActionDescriptor{
			{Action: "deploy", Label: "部署", Style: "primary"},
		}
	case StatusFailed:
		return []ActionDescriptor{
			{Action: "ai_fix", Label: "让 AI 修复", Style: "primary"},
		}
	default:
		return nil
	}
}

// IsCorePath 判断文件路径是否命中核心高风险路径（迁移、加密、执行器、部署守卫），命中时验收页置顶提示。
func IsCorePath(relPath string) bool {
	norm := strings.ToLower(strings.ReplaceAll(relPath, "\\", "/"))
	corePrefixes := []string{
		"internal/db/migrations/",
		"internal/crypto/",
		"internal/agent/",
		"internal/pipeline/",
		"cmd/deployer/",
		"tests/baseline/",
	}
	for _, prefix := range corePrefixes {
		if strings.HasPrefix(norm, prefix) || strings.Contains(norm, "/"+prefix) {
			return true
		}
	}
	return false
}
