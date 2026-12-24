package domain

import "strings"

// highRiskKeywords 定义需要强制技术复核的高风险需求特征词（支付、认证权限、个人敏感信息、外部集成、数据删除/迁移/批量操作、审批流等）。
var highRiskKeywords = []string{
	"支付", "付款", "退款", "结算", "充值", "发票",
	"登录", "认证", "鉴权", "权限", "角色", "密码", "密钥", "oauth", "单点登录", "sso",
	"身份证", "护照", "实名", "银行卡", "手机号", "住址", "隐私", "个人信息",
	"删除", "清空", "迁移", "导入", "导出", "批量", "批处理",
	"短信", "邮件", "第三方", "外部系统", "webhook", "回调", "开放接口",
	"审批流", "多级审批", "财务", "合同", "订单",
}

// AssessRequirementRisk 根据需求标题、描述与验收项评估是否为高风险需求（L 级）。
// 命中任意高风险特征即返回 "high" 及命中原因，否则返回 "standard"。
func AssessRequirementRisk(title, description string, checkTitles []string) (string, []string) {
	text := strings.ToLower(strings.Join([]string{title, description, strings.Join(checkTitles, " ")}, "\n"))
	reasons := make([]string, 0, 4)
	seen := make(map[string]bool)
	for _, kw := range highRiskKeywords {
		if strings.Contains(text, kw) && !seen[kw] {
			seen[kw] = true
			reasons = append(reasons, kw)
		}
	}
	if len(reasons) > 0 {
		return "high", reasons
	}
	return "standard", nil
}
