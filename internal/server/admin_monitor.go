package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

func (s *Server) registerAdminMonitorRoutes() {
	s.adminAPI("GET /api/v1/admin/monitor/overview", s.handleAdminMonitorOverview)
	s.adminAPI("GET /api/v1/admin/monitor/history", s.handleAdminMonitorHistory)
	s.adminAPI("GET /api/v1/admin/monitor/containers", s.handleAdminMonitorContainers)
	s.adminAPI("POST /api/v1/admin/monitor/containers/{id}/action", s.handleAdminMonitorContainerAction)
	s.adminAPI("POST /api/v1/admin/monitor/cleanup", s.handleAdminMonitorCleanup)
	s.adminAPI("GET /api/v1/admin/monitor/alerts", s.handleAdminMonitorAlerts)
	s.adminAPI("POST /api/v1/admin/monitor/alerts/rules", s.handleAdminMonitorCreateAlertRule)
	s.adminAPI("PUT /api/v1/admin/monitor/alerts/rules/{id}", s.handleAdminMonitorUpdateAlertRule)
	s.adminAPI("DELETE /api/v1/admin/monitor/alerts/rules/{id}", s.handleAdminMonitorDeleteAlertRule)
	s.adminAPI("POST /api/v1/admin/monitor/alerts/events/{id}/resolve", s.handleAdminMonitorResolveAlertEvent)
}

func (s *Server) requireMonitorService() error {
	if s.monitor == nil {
		return apperr.New(http.StatusServiceUnavailable, "MONITOR_UNAVAILABLE", "服务器资源监控服务尚未初始化")
	}
	return nil
}

func (s *Server) handleAdminMonitorOverview(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	ov, err := s.monitor.CollectOverview(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, ov, reqID)
	return nil
}

func (s *Server) handleAdminMonitorHistory(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	rangeKey := strings.TrimSpace(r.URL.Query().Get("range"))
	items, err := s.monitor.GetHistory(r.Context(), rangeKey)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleAdminMonitorContainers(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	report, err := s.monitor.CollectContainers(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, report, reqID)
	return nil
}

func (s *Server) handleAdminMonitorContainerAction(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	containerID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	action := strings.ToLower(strings.TrimSpace(body.Action))
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		return apperr.Validation("请填写操作原因，将记入平台审计日志", map[string]string{"reason": "必填"})
	}
	target, err := s.monitor.ContainerAction(r.Context(), containerID, action)
	if err != nil {
		return err
	}
	actionText := "停止"
	if action == "remove" {
		actionText = "删除"
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.container."+action, "container", target.ShortID,
		fmt.Sprintf("系统管理员%s受管容器 %s（类型：%s）：%s", actionText, target.Name, target.Category, reason),
		map[string]any{
			"container_id":    target.ID,
			"container_name":  target.Name,
			"category":        target.Category,
			"organization_id": target.OrganizationID,
			"action":          action,
			"reason":          reason,
		},
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"container": target,
		"action":    action,
	}, reqID)
	return nil
}

func (s *Server) handleAdminMonitorCleanup(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	var body struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		return apperr.Validation("请填写清理原因，将记入平台审计日志", map[string]string{"reason": "必填"})
	}
	res, err := s.monitor.Cleanup(r.Context(), body.Action)
	if err != nil {
		return err
	}
	label := "已退出沙箱容器"
	if res.Action == "dangling_images" {
		label = "悬空 Docker 镜像"
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.cleanup."+res.Action, "server", res.Action,
		fmt.Sprintf("系统管理员清理%s（共 %d 项，回收 %d 字节）：%s", label, res.RemovedCount, res.ReclaimedBytes, reason),
		map[string]any{
			"action":          res.Action,
			"removed_count":   res.RemovedCount,
			"reclaimed_bytes": res.ReclaimedBytes,
			"reason":          reason,
		},
	)
	writeJSON(w, http.StatusOK, res, reqID)
	return nil
}

func (s *Server) handleAdminMonitorAlerts(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	rules, err := s.repo.ListServerAlertRules(r.Context())
	if err != nil {
		return err
	}
	events, err := s.repo.ListServerAlertEvents(r.Context(), limit)
	if err != nil {
		return err
	}
	firingCount, err := s.repo.CountFiringServerAlerts(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, domain.ServerAlertsPayload{
		Rules:       rules,
		Events:      events,
		FiringCount: firingCount,
	}, reqID)
	return nil
}

func validateAlertRuleInput(in *domain.UpsertServerAlertRuleInput) map[string]string {
	fields := map[string]string{}
	in.Name = strings.TrimSpace(in.Name)
	in.Metric = strings.TrimSpace(in.Metric)
	in.Severity = strings.ToLower(strings.TrimSpace(in.Severity))
	in.Reason = strings.TrimSpace(in.Reason)

	if in.Name == "" {
		fields["name"] = "必填"
	} else if utf8.RuneCountInString(in.Name) > 80 {
		fields["name"] = "不能超过 80 个字符"
	}

	switch in.Metric {
	case "cpu_percent", "memory_percent", "disk_percent":
		if in.Threshold <= 0 || in.Threshold > 100 {
			fields["threshold"] = "百分比指标阈值需在 1 ~ 100 之间"
		}
	case "sandboxes_running", "containers_running":
		if in.Threshold < 1 || in.Threshold > 10000 {
			fields["threshold"] = "数量指标阈值需在 1 ~ 10000 之间"
		}
	default:
		fields["metric"] = "不支持的监控指标"
	}

	if in.DurationSeconds < 0 || in.DurationSeconds > 3600 {
		fields["duration_seconds"] = "持续时长需在 0 ~ 3600 秒之间"
	}
	if in.Severity != "warning" && in.Severity != "critical" {
		fields["severity"] = "仅支持 warning 或 critical"
	}
	if in.CooldownMinutes < 1 || in.CooldownMinutes > 1440 {
		fields["cooldown_minutes"] = "冷却时间需在 1 ~ 1440 分钟之间"
	}
	return fields
}

func (s *Server) handleAdminMonitorCreateAlertRule(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	var body domain.UpsertServerAlertRuleInput
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if fields := validateAlertRuleInput(&body); len(fields) > 0 {
		return apperr.Validation("告警规则参数不合法", fields)
	}

	rule := domain.ServerAlertRule{
		Name:            body.Name,
		Metric:          body.Metric,
		Threshold:       body.Threshold,
		DurationSeconds: body.DurationSeconds,
		Severity:        body.Severity,
		Enabled:         body.Enabled,
		NotifyEmail:     body.NotifyEmail,
		CooldownMinutes: body.CooldownMinutes,
	}
	if strings.TrimSpace(body.WebhookURL) != "" {
		ct, nc, masked, err := s.monitor.EncryptWebhook(body.WebhookURL)
		if err != nil {
			return err
		}
		rule.WebhookCiphertext = ct
		rule.WebhookNonce = nc
		rule.WebhookMasked = masked
	}

	created, err := s.repo.CreateServerAlertRule(r.Context(), rule, actor.UserID)
	if err != nil {
		return err
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.alert_rule.create", "alert_rule", created.ID,
		fmt.Sprintf("系统管理员新增服务器告警规则 %s（指标 %s >= %.1f）", created.Name, created.Metric, created.Threshold),
		map[string]any{
			"metric":    created.Metric,
			"threshold": created.Threshold,
			"severity":  created.Severity,
			"enabled":   created.Enabled,
			"reason":    body.Reason,
		},
	)
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleAdminMonitorUpdateAlertRule(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	if err := s.requireMonitorService(); err != nil {
		return err
	}
	ruleID := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.repo.GetServerAlertRule(r.Context(), ruleID)
	if err != nil {
		return err
	}

	var body domain.UpsertServerAlertRuleInput
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if fields := validateAlertRuleInput(&body); len(fields) > 0 {
		return apperr.Validation("告警规则参数不合法", fields)
	}

	next := *existing
	next.Name = body.Name
	next.Metric = body.Metric
	next.Threshold = body.Threshold
	next.DurationSeconds = body.DurationSeconds
	next.Severity = body.Severity
	next.Enabled = body.Enabled
	next.NotifyEmail = body.NotifyEmail
	next.CooldownMinutes = body.CooldownMinutes

	if body.ClearWebhook {
		next.WebhookCiphertext = nil
		next.WebhookNonce = nil
		next.WebhookMasked = ""
	} else if strings.TrimSpace(body.WebhookURL) != "" {
		ct, nc, masked, cerr := s.monitor.EncryptWebhook(body.WebhookURL)
		if cerr != nil {
			return cerr
		}
		next.WebhookCiphertext = ct
		next.WebhookNonce = nc
		next.WebhookMasked = masked
	}

	updated, err := s.repo.UpdateServerAlertRule(r.Context(), next, actor.UserID)
	if err != nil {
		return err
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.alert_rule.update", "alert_rule", updated.ID,
		fmt.Sprintf("系统管理员更新服务器告警规则 %s（指标 %s >= %.1f，启用=%v）", updated.Name, updated.Metric, updated.Threshold, updated.Enabled),
		map[string]any{
			"metric":    updated.Metric,
			"threshold": updated.Threshold,
			"severity":  updated.Severity,
			"enabled":   updated.Enabled,
			"reason":    body.Reason,
		},
	)
	writeJSON(w, http.StatusOK, updated, reqID)
	return nil
}

func (s *Server) handleAdminMonitorDeleteAlertRule(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	ruleID := strings.TrimSpace(r.PathValue("id"))
	existing, err := s.repo.GetServerAlertRule(r.Context(), ruleID)
	if err != nil {
		return err
	}
	if err := s.repo.DeleteServerAlertRule(r.Context(), ruleID); err != nil {
		return err
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.alert_rule.delete", "alert_rule", ruleID,
		fmt.Sprintf("系统管理员删除服务器告警规则 %s（%s）", existing.Name, existing.Metric),
		map[string]any{"metric": existing.Metric, "threshold": existing.Threshold},
	)
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true}, reqID)
	return nil
}

func (s *Server) handleAdminMonitorResolveAlertEvent(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	eventID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Reason string `json:"reason"`
	}
	_ = decodeJSON(r, &body)
	reason := strings.TrimSpace(body.Reason)
	summary := "系统管理员已手动确认并恢复告警"
	if reason != "" {
		summary += "：" + reason
	}
	if err := s.repo.ResolveServerAlertEvent(r.Context(), eventID, timeutil.Now(), summary); err != nil {
		return err
	}
	s.recordPlatformAudit(
		r.Context(), actor,
		"monitor.alert_event.resolve", "alert_event", eventID,
		summary,
		map[string]any{"reason": reason},
	)
	writeJSON(w, http.StatusOK, map[string]bool{"resolved": true}, reqID)
	return nil
}
