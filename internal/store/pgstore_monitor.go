package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/db"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

// InsertServerMetricSample 写入一条 Pine 平台与受管容器资源汇总采样点。
func (p *PGStore) InsertServerMetricSample(ctx context.Context, s domain.ServerMetricSample) error {
	collectedAt := s.CollectedAt
	if collectedAt.IsZero() {
		collectedAt = timeutil.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO server_metric_samples (
			collected_at, cpu_percent, memory_used_bytes, memory_total_bytes, memory_percent,
			disk_used_bytes, disk_total_bytes, disk_percent,
			containers_running, containers_total, sandboxes_running, go_goroutines, go_heap_bytes,
			self_cpu_percent, self_memory_bytes, db_size_bytes, db_connections
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8,
			$9, $10, $11, $12, $13,
			$14, $15, $16, $17
		)
	`, collectedAt, s.CPUPercent, int64(s.MemoryUsedBytes), int64(s.MemoryTotalBytes), s.MemoryPercent,
		int64(s.DiskUsedBytes), int64(s.DiskTotalBytes), s.DiskPercent,
		s.ContainersRunning, s.ContainersTotal, s.SandboxesRunning, s.GoGoroutines, int64(s.GoHeapBytes),
		s.SelfCPUPercent, int64(s.SelfMemoryBytes), int64(s.DBSizeBytes), s.DBConnections)
	return err
}

// PruneServerMetricSamples 清理早于指定时间的历史采样记录，控制表体积。
func (p *PGStore) PruneServerMetricSamples(ctx context.Context, before time.Time) (int64, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM server_metric_samples WHERE collected_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ListServerMetricSamples 查询 since 之后的资源采样时序；
// 窗口跨度较大时直接在 PostgreSQL 侧按时间桶聚合，仅回传最多约 maxPoints 条记录。
func (p *PGStore) ListServerMetricSamples(ctx context.Context, since time.Time, maxPoints int) ([]domain.ServerMetricSample, error) {
	if maxPoints <= 0 {
		maxPoints = 120
	}
	spanSec := int64(time.Since(since).Seconds())
	bucketSec := spanSec / int64(maxPoints)

	// 短窗口（如 1h，桶宽 <= 30s 等于原始采样周期）直接读取原始点，免去聚合计算。
	if bucketSec <= 30 {
		rows, err := p.pool.Query(ctx, `
			SELECT id, collected_at, cpu_percent, memory_used_bytes, memory_total_bytes, memory_percent,
			       disk_used_bytes, disk_total_bytes, disk_percent,
			       containers_running, containers_total, sandboxes_running, go_goroutines, go_heap_bytes,
			       self_cpu_percent, self_memory_bytes, db_size_bytes, db_connections
			FROM server_metric_samples
			WHERE collected_at >= $1
			ORDER BY collected_at ASC
		`, since)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		out := make([]domain.ServerMetricSample, 0, maxPoints)
		for rows.Next() {
			var s domain.ServerMetricSample
			var memUsed, memTotal, diskUsed, diskTotal, goHeap, selfMem, dbSize int64
			if err := rows.Scan(
				&s.ID, &s.CollectedAt, &s.CPUPercent, &memUsed, &memTotal, &s.MemoryPercent,
				&diskUsed, &diskTotal, &s.DiskPercent,
				&s.ContainersRunning, &s.ContainersTotal, &s.SandboxesRunning, &s.GoGoroutines, &goHeap,
				&s.SelfCPUPercent, &selfMem, &dbSize, &s.DBConnections,
			); err != nil {
				return nil, err
			}
			s.MemoryUsedBytes = uint64(max(0, memUsed))
			s.MemoryTotalBytes = uint64(max(0, memTotal))
			s.DiskUsedBytes = uint64(max(0, diskUsed))
			s.DiskTotalBytes = uint64(max(0, diskTotal))
			s.GoHeapBytes = uint64(max(0, goHeap))
			s.SelfMemoryBytes = uint64(max(0, selfMem))
			s.DBSizeBytes = uint64(max(0, dbSize))
			out = append(out, s)
		}
		return out, rows.Err()
	}

	// 长窗口（6h / 24h / 7d）在数据库侧按固定秒数时间桶聚合，避免将上万条明细拉入控制面内存。
	rows, err := p.pool.Query(ctx, `
		SELECT
			MAX(collected_at) AS collected_at,
			ROUND(AVG(cpu_percent)::numeric, 2)::double precision AS cpu_percent,
			ROUND(AVG(memory_used_bytes))::bigint AS memory_used_bytes,
			MAX(memory_total_bytes)::bigint AS memory_total_bytes,
			ROUND(AVG(memory_percent)::numeric, 2)::double precision AS memory_percent,
			ROUND(AVG(disk_used_bytes))::bigint AS disk_used_bytes,
			MAX(disk_total_bytes)::bigint AS disk_total_bytes,
			ROUND(AVG(disk_percent)::numeric, 2)::double precision AS disk_percent,
			MAX(containers_running)::integer AS containers_running,
			MAX(containers_total)::integer AS containers_total,
			MAX(sandboxes_running)::integer AS sandboxes_running,
			MAX(go_goroutines)::integer AS go_goroutines,
			MAX(go_heap_bytes)::bigint AS go_heap_bytes,
			ROUND(AVG(self_cpu_percent)::numeric, 2)::double precision AS self_cpu_percent,
			ROUND(AVG(self_memory_bytes))::bigint AS self_memory_bytes,
			MAX(db_size_bytes)::bigint AS db_size_bytes,
			MAX(db_connections)::integer AS db_connections
		FROM server_metric_samples
		WHERE collected_at >= $1
		GROUP BY FLOOR(EXTRACT(EPOCH FROM collected_at) / $2)
		ORDER BY MAX(collected_at) ASC
	`, since, bucketSec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.ServerMetricSample, 0, maxPoints)
	for rows.Next() {
		var s domain.ServerMetricSample
		var memUsed, memTotal, diskUsed, diskTotal, goHeap, selfMem, dbSize int64
		if err := rows.Scan(
			&s.CollectedAt, &s.CPUPercent, &memUsed, &memTotal, &s.MemoryPercent,
			&diskUsed, &diskTotal, &s.DiskPercent,
			&s.ContainersRunning, &s.ContainersTotal, &s.SandboxesRunning, &s.GoGoroutines, &goHeap,
			&s.SelfCPUPercent, &selfMem, &dbSize, &s.DBConnections,
		); err != nil {
			return nil, err
		}
		s.MemoryUsedBytes = uint64(max(0, memUsed))
		s.MemoryTotalBytes = uint64(max(0, memTotal))
		s.DiskUsedBytes = uint64(max(0, diskUsed))
		s.DiskTotalBytes = uint64(max(0, diskTotal))
		s.GoHeapBytes = uint64(max(0, goHeap))
		s.SelfMemoryBytes = uint64(max(0, selfMem))
		s.DBSizeBytes = uint64(max(0, dbSize))
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListServerAlertRules 列出全部平台服务器资源告警规则。
func (p *PGStore) ListServerAlertRules(ctx context.Context) ([]domain.ServerAlertRule, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, name, metric, threshold, duration_seconds, severity, enabled,
		       notify_email, webhook_ciphertext, webhook_nonce, webhook_masked,
		       cooldown_minutes, created_at, updated_at
		FROM server_alert_rules
		ORDER BY created_at ASC, id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.ServerAlertRule, 0)
	for rows.Next() {
		r, err := scanServerAlertRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetServerAlertRule 按 ID 查询单条告警规则。
func (p *PGStore) GetServerAlertRule(ctx context.Context, ruleID string) (*domain.ServerAlertRule, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id::text, name, metric, threshold, duration_seconds, severity, enabled,
		       notify_email, webhook_ciphertext, webhook_nonce, webhook_masked,
		       cooldown_minutes, created_at, updated_at
		FROM server_alert_rules
		WHERE id = $1::uuid
	`, strings.TrimSpace(ruleID))
	r, err := scanServerAlertRule(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("告警规则不存在")
		}
		return nil, err
	}
	return &r, nil
}

// CreateServerAlertRule 新建平台级服务器资源告警规则。
func (p *PGStore) CreateServerAlertRule(ctx context.Context, rule domain.ServerAlertRule, actorUserID string) (*domain.ServerAlertRule, error) {
	id := db.NewUUIDv7()
	var actor any
	if strings.TrimSpace(actorUserID) != "" {
		actor = strings.TrimSpace(actorUserID)
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO server_alert_rules (
			id, name, metric, threshold, duration_seconds, severity, enabled,
			notify_email, webhook_ciphertext, webhook_nonce, webhook_masked,
			cooldown_minutes, updated_by
		) VALUES (
			$1::uuid, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11,
			$12, $13::uuid
		)
		RETURNING id::text, name, metric, threshold, duration_seconds, severity, enabled,
		          notify_email, webhook_ciphertext, webhook_nonce, webhook_masked,
		          cooldown_minutes, created_at, updated_at
	`, id, rule.Name, rule.Metric, rule.Threshold, rule.DurationSeconds, rule.Severity, rule.Enabled,
		rule.NotifyEmail, rule.WebhookCiphertext, rule.WebhookNonce, rule.WebhookMasked,
		rule.CooldownMinutes, actor)
	created, err := scanServerAlertRule(row)
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// UpdateServerAlertRule 更新指定服务器资源告警规则。
func (p *PGStore) UpdateServerAlertRule(ctx context.Context, rule domain.ServerAlertRule, actorUserID string) (*domain.ServerAlertRule, error) {
	var actor any
	if strings.TrimSpace(actorUserID) != "" {
		actor = strings.TrimSpace(actorUserID)
	}
	row := p.pool.QueryRow(ctx, `
		UPDATE server_alert_rules
		SET name = $2,
		    metric = $3,
		    threshold = $4,
		    duration_seconds = $5,
		    severity = $6,
		    enabled = $7,
		    notify_email = $8,
		    webhook_ciphertext = $9,
		    webhook_nonce = $10,
		    webhook_masked = $11,
		    cooldown_minutes = $12,
		    updated_by = $13::uuid,
		    updated_at = NOW()
		WHERE id = $1::uuid
		RETURNING id::text, name, metric, threshold, duration_seconds, severity, enabled,
		          notify_email, webhook_ciphertext, webhook_nonce, webhook_masked,
		          cooldown_minutes, created_at, updated_at
	`, rule.ID, rule.Name, rule.Metric, rule.Threshold, rule.DurationSeconds, rule.Severity, rule.Enabled,
		rule.NotifyEmail, rule.WebhookCiphertext, rule.WebhookNonce, rule.WebhookMasked,
		rule.CooldownMinutes, actor)
	updated, err := scanServerAlertRule(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("告警规则不存在")
		}
		return nil, err
	}
	return &updated, nil
}

// DeleteServerAlertRule 删除指定告警规则（历史事件保留并自动置空 rule_id）。
func (p *PGStore) DeleteServerAlertRule(ctx context.Context, ruleID string) error {
	tag, err := p.pool.Exec(ctx, `DELETE FROM server_alert_rules WHERE id = $1::uuid`, strings.TrimSpace(ruleID))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("告警规则不存在")
	}
	return nil
}

// ListServerAlertEvents 列出最近的资源告警事件（告警中优先，按触发时间倒序）。
func (p *PGStore) ListServerAlertEvents(ctx context.Context, limit int) ([]domain.ServerAlertEvent, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, COALESCE(rule_id::text, ''), rule_name, metric, severity, status,
		       current_value, threshold, summary, fired_at, resolved_at, notified_at
		FROM server_alert_events
		ORDER BY CASE WHEN status = 'firing' THEN 0 ELSE 1 END, fired_at DESC
		LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.ServerAlertEvent, 0, limit)
	for rows.Next() {
		ev, err := scanServerAlertEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// CountFiringServerAlerts 返回当前处于告警中（firing）的资源告警数量。
func (p *PGStore) CountFiringServerAlerts(ctx context.Context) (int, error) {
	var count int
	err := p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM server_alert_events WHERE status = 'firing'`).Scan(&count)
	return count, err
}

// GetOpenServerAlertByRule 查询某条规则当前尚未恢复的活跃告警事件。
func (p *PGStore) GetOpenServerAlertByRule(ctx context.Context, ruleID string) (*domain.ServerAlertEvent, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id::text, COALESCE(rule_id::text, ''), rule_name, metric, severity, status,
		       current_value, threshold, summary, fired_at, resolved_at, notified_at
		FROM server_alert_events
		WHERE rule_id = $1::uuid AND status = 'firing'
		ORDER BY fired_at DESC
		LIMIT 1
	`, strings.TrimSpace(ruleID))
	ev, err := scanServerAlertEvent(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return &ev, nil
}

// CreateServerAlertEvent 记录一条新的资源告警触发事件。
func (p *PGStore) CreateServerAlertEvent(ctx context.Context, ev domain.ServerAlertEvent) (*domain.ServerAlertEvent, error) {
	id := db.NewUUIDv7()
	var ruleID any
	if strings.TrimSpace(ev.RuleID) != "" {
		ruleID = strings.TrimSpace(ev.RuleID)
	}
	firedAt := ev.FiredAt
	if firedAt.IsZero() {
		firedAt = timeutil.Now()
	}
	row := p.pool.QueryRow(ctx, `
		INSERT INTO server_alert_events (
			id, rule_id, rule_name, metric, severity, status,
			current_value, threshold, summary, fired_at, notified_at
		) VALUES (
			$1::uuid, $2::uuid, $3, $4, $5, $6,
			$7, $8, $9, $10, $11
		)
		RETURNING id::text, COALESCE(rule_id::text, ''), rule_name, metric, severity, status,
		          current_value, threshold, summary, fired_at, resolved_at, notified_at
	`, id, ruleID, ev.RuleName, ev.Metric, ev.Severity, ev.Status,
		ev.CurrentValue, ev.Threshold, ev.Summary, firedAt, ev.NotifiedAt)
	created, err := scanServerAlertEvent(row)
	if err != nil {
		return nil, err
	}
	return &created, nil
}

// UpdateServerAlertEvent 更新活跃告警事件的最新观测值与通知时间。
func (p *PGStore) UpdateServerAlertEvent(ctx context.Context, eventID string, currentValue float64, summary string, notifiedAt *time.Time) error {
	if notifiedAt != nil {
		_, err := p.pool.Exec(ctx, `
			UPDATE server_alert_events
			SET current_value = $2, summary = $3, notified_at = $4
			WHERE id = $1::uuid
		`, strings.TrimSpace(eventID), currentValue, summary, *notifiedAt)
		return err
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE server_alert_events
		SET current_value = $2, summary = $3
		WHERE id = $1::uuid
	`, strings.TrimSpace(eventID), currentValue, summary)
	return err
}

// ResolveServerAlertEvent 将指定告警事件置为已恢复（resolved）。
func (p *PGStore) ResolveServerAlertEvent(ctx context.Context, eventID string, resolvedAt time.Time, summary string) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE server_alert_events
		SET status = 'resolved', resolved_at = $2, summary = CASE WHEN $3 <> '' THEN $3 ELSE summary END
		WHERE id = $1::uuid AND status = 'firing'
	`, strings.TrimSpace(eventID), resolvedAt, strings.TrimSpace(summary))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("活跃告警事件不存在或已恢复")
	}
	return nil
}

// ListSystemAdminEmails 返回所有未删除的系统管理员邮箱列表，用于资源告警邮件通知。
func (p *PGStore) ListSystemAdminEmails(ctx context.Context) ([]string, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT email FROM users
		WHERE platform_role = 'system_admin' AND deleted_at IS NULL AND email <> ''
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	emails := make([]string, 0)
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		emails = append(emails, email)
	}
	return emails, rows.Err()
}

// GetDatabaseRuntimeSnapshot 返回当前 PostgreSQL 业务库占用空间与连接数状态。
func (p *PGStore) GetDatabaseRuntimeSnapshot(ctx context.Context) (domain.DatabaseRuntimeSnapshot, error) {
	var out domain.DatabaseRuntimeSnapshot
	var dbSize int64
	err := p.pool.QueryRow(ctx, `
		SELECT
			pg_database_size(current_database()),
			(SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active'),
			(SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database()),
			current_setting('max_connections')::integer
	`).Scan(&dbSize, &out.ActiveConnections, &out.TotalConnections, &out.MaxConnections)
	if err != nil {
		return domain.DatabaseRuntimeSnapshot{}, err
	}
	out.SizeBytes = uint64(max(0, dbSize))
	return out, nil
}

// ListSandboxRuntimeBindings 查询所有活跃沙箱的脱敏运行绑定态（仅任务类型/进度、需求状态枚举与保活到期时间，
// 严格不查询租户项目名称、需求标题或任何业务正文，供平台管理员识别沙箱用途与是否可安全清理）。
func (p *PGStore) ListSandboxRuntimeBindings(ctx context.Context) (map[string]domain.SandboxRuntimeBinding, error) {
	out := make(map[string]domain.SandboxRuntimeBinding)

	// 1. 沙箱保活租约（验收预览期间自动保活）
	leaseRows, err := p.pool.Query(ctx, `
		SELECT sandbox_id, expires_at
		FROM sandbox_leases
		WHERE expires_at > NOW()
	`)
	if err != nil {
		return nil, err
	}
	for leaseRows.Next() {
		var sbxID string
		var exp time.Time
		if err := leaseRows.Scan(&sbxID, &exp); err != nil {
			leaseRows.Close()
			return nil, err
		}
		sbxID = strings.TrimSpace(sbxID)
		if sbxID == "" {
			continue
		}
		t := timeutil.InLocal(exp)
		b := out[sbxID]
		b.SandboxID = sbxID
		b.LeaseExpiresAt = &t
		out[sbxID] = b
	}
	if err := leaseRows.Err(); err != nil {
		leaseRows.Close()
		return nil, err
	}
	leaseRows.Close()

	// 2. 通过需求当前绑定的 active_sandbox_id 关联需求阶段枚举与正在运行的任务类型/进度
	reqRows, err := p.pool.Query(ctx, `
		SELECT
			r.active_sandbox_id::text,
			r.status,
			COALESCE(j.kind, ''),
			COALESCE(j.status, ''),
			COALESCE(j.progress, 0)
		FROM requirements r
		LEFT JOIN LATERAL (
			SELECT kind, status, progress
			FROM jobs
			WHERE requirement_id = r.id AND status IN ('running', 'queued')
			ORDER BY CASE WHEN status = 'running' THEN 0 ELSE 1 END, created_at DESC
			LIMIT 1
		) j ON TRUE
		WHERE r.active_sandbox_id IS NOT NULL
	`)
	if err != nil {
		return nil, err
	}
	defer reqRows.Close()

	for reqRows.Next() {
		var sbxID, reqStatus, jobKind, jobStatus string
		var jobProgress int
		if err := reqRows.Scan(&sbxID, &reqStatus, &jobKind, &jobStatus, &jobProgress); err != nil {
			return nil, err
		}
		sbxID = strings.TrimSpace(sbxID)
		if sbxID == "" {
			continue
		}
		b := out[sbxID]
		b.SandboxID = sbxID
		b.RequirementStatus = strings.TrimSpace(reqStatus)
		if jobKind != "" {
			b.JobKind = strings.TrimSpace(jobKind)
			b.JobStatus = strings.TrimSpace(jobStatus)
			b.JobProgress = jobProgress
		}
		out[sbxID] = b
	}
	return out, reqRows.Err()
}

// ListHostedAppRouteTargets 查询所有平台已发布动态托管应用的代理目标（route_key LIKE 'app:%' 且 kind='target'），
// 仅返回组织 ID 与内部转发地址，供监控服务按暴露端口精准认领历史未打标签的应用容器。
func (p *PGStore) ListHostedAppRouteTargets(ctx context.Context) ([]domain.HostedAppRouteTarget, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT organization_id::text, target
		FROM preview_routes
		WHERE kind = 'target' AND route_key LIKE 'app:%' AND target <> ''
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.HostedAppRouteTarget, 0)
	for rows.Next() {
		var item domain.HostedAppRouteTarget
		if err := rows.Scan(&item.OrganizationID, &item.Target); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type monitorRowScanner interface {
	Scan(dest ...any) error
}

func scanServerAlertRule(s monitorRowScanner) (domain.ServerAlertRule, error) {
	var r domain.ServerAlertRule
	if err := s.Scan(
		&r.ID, &r.Name, &r.Metric, &r.Threshold, &r.DurationSeconds, &r.Severity, &r.Enabled,
		&r.NotifyEmail, &r.WebhookCiphertext, &r.WebhookNonce, &r.WebhookMasked,
		&r.CooldownMinutes, &r.CreatedAt, &r.UpdatedAt,
	); err != nil {
		return domain.ServerAlertRule{}, err
	}
	r.HasWebhook = len(r.WebhookCiphertext) > 0 && len(r.WebhookNonce) > 0
	return r, nil
}

func scanServerAlertEvent(s monitorRowScanner) (domain.ServerAlertEvent, error) {
	var ev domain.ServerAlertEvent
	if err := s.Scan(
		&ev.ID, &ev.RuleID, &ev.RuleName, &ev.Metric, &ev.Severity, &ev.Status,
		&ev.CurrentValue, &ev.Threshold, &ev.Summary, &ev.FiredAt, &ev.ResolvedAt, &ev.NotifiedAt,
	); err != nil {
		return domain.ServerAlertEvent{}, err
	}
	return ev, nil
}
