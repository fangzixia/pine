// Package notify 提供组织级站内异步通知写入与外部渠道（飞书/钉钉/企微/Slack/Webhook）推送能力。
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/netguard"
	"pine/internal/timeutil"
)

// Store 定义通知服务消费侧所需的最小仓储接口。
type Store interface {
	CreateNotification(ctx context.Context, n domain.Notification) (domain.Notification, error)
	ListNotificationChannels(ctx context.Context, orgID string) ([]domain.NotificationChannel, error)
	UpdateNotificationChannelDelivery(ctx context.Context, orgID, channelID, status, errMsg string) error
}

// Service 封装站内通知持久化与外部 Webhook 异步派发。
type Service struct {
	store      Store
	httpClient *http.Client
	logger     *slog.Logger
}

// NewService 创建通知服务实例。
func NewService(store Store, logger *slog.Logger) *Service {
	return &Service{
		store:      store,
		httpClient: netguard.NewClient(8 * time.Second),
		logger:     logger,
	}
}

// Send 写入站内通知并向所有已启用且订阅该事件类型的外部渠道推送消息。
func (s *Service) Send(ctx context.Context, orgID, kind, title, body, refType, refID string) {
	if s == nil || s.store == nil || strings.TrimSpace(orgID) == "" {
		return
	}
	_, err := s.store.CreateNotification(ctx, domain.Notification{
		OrganizationID: orgID,
		Kind:           kind,
		Title:          title,
		Body:           body,
		RefType:        refType,
		RefID:          refID,
	})
	if err != nil && s.logger != nil {
		s.logger.Warn("写入站内通知失败", "org_id", orgID, "kind", kind, "error", err)
	}

	channels, err := s.store.ListNotificationChannels(ctx, orgID)
	if err != nil || len(channels) == 0 {
		return
	}
	for _, ch := range channels {
		if !ch.Enabled || strings.TrimSpace(ch.WebhookURL) == "" {
			continue
		}
		if len(ch.Events) > 0 && !slices.Contains(ch.Events, kind) && !slices.Contains(ch.Events, "*") {
			continue
		}
		go func(target domain.NotificationChannel) {
			// 失败自动重试（最多 3 次，指数退避），降低群机器人偶发限流/网络抖动导致通知丢失的概率。
			var derr error
			attempts := 0
			for attempt := 1; attempt <= 3; attempt++ {
				attempts = attempt
				if attempt > 1 {
					time.Sleep(time.Duration(attempt-1) * time.Second)
				}
				pushCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				derr = s.DispatchWebhook(pushCtx, target, kind, title, body, refType, refID)
				cancel()
				if derr == nil {
					break
				}
			}
			status, errMsg := "succeeded", ""
			if derr != nil {
				status, errMsg = "failed", fmt.Sprintf("%v（已重试 %d 次）", derr, attempts)
				if s.logger != nil {
					s.logger.Warn("外部通知渠道推送失败", "channel", target.Name, "type", target.ChannelType, "attempts", attempts, "error", derr)
				}
			}
			// 记录最近一次送达结果，便于管理员在渠道列表确认消息是否真实送达。
			recCtx, recCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer recCancel()
			_ = s.store.UpdateNotificationChannelDelivery(recCtx, target.OrganizationID, target.ID, status, errMsg)
		}(ch)
	}
}

// DispatchWebhook 按渠道类型构造标准载荷并执行 HTTP POST 推送。
func (s *Service) DispatchWebhook(ctx context.Context, ch domain.NotificationChannel, kind, title, body, refType, refID string) error {
	text := fmt.Sprintf("【平台通知】%s\n%s", title, body)
	var payload any
	switch strings.ToLower(strings.TrimSpace(ch.ChannelType)) {
	case "feishu":
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": text},
		}
	case "dingtalk", "wecom":
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": text},
		}
	case "slack":
		payload = map[string]any{
			"text": fmt.Sprintf("*%s*\n%s", title, body),
		}
	default:
		payload = map[string]any{
			"event":     kind,
			"title":     title,
			"body":      body,
			"ref_type":  refType,
			"ref_id":    refID,
			"timestamp": timeutil.Now().Format(time.RFC3339),
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("编码通知载荷失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ch.WebhookURL, bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("构造通知请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("发送通知请求失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("通知渠道返回异常状态码: %d", resp.StatusCode)
	}
	return nil
}
