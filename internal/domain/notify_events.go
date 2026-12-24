package domain

// 通知事件类型统一定义（站内通知、外部渠道订阅与前端默认订阅共用同一字典，避免发送方与订阅方事件名错位）。
const (
	NotifyEventAIWaiting       = "ai_waiting"       // AI 挂起追问 / 待人工确认
	NotifyEventReviewReady     = "review_ready"     // 门禁就绪，待人工验收
	NotifyEventDeploySucceeded = "deploy_succeeded" // 发布成功（含静态托管 / 容器 / 回滚）
	NotifyEventDeployFailed    = "deploy_failed"    // 发布失败
	NotifyEventSystem          = "system"           // 系统通知 / 渠道连通性测试
)

// DefaultNotificationEvents 返回新建外部通知渠道时默认订阅的核心事件。
func DefaultNotificationEvents() []string {
	return []string{NotifyEventAIWaiting, NotifyEventReviewReady, NotifyEventDeploySucceeded, NotifyEventDeployFailed}
}
