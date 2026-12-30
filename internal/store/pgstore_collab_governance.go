package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/db"
	"pine/internal/domain"
)

// GetProjectEnvVarRaw 读取指定项目环境变量的明文值（自动解密密文存储）与关联密钥 ID。
func (p *PGStore) GetProjectEnvVarRaw(ctx context.Context, orgID, projectID, key string) (string, string, error) {
	var plain, secretID string
	err := p.pool.QueryRow(ctx, `
		SELECT COALESCE(plain_value, ''), COALESCE(secret_id::text, '')
		FROM project_env_vars
		WHERE organization_id = $1::uuid AND project_id = $2::uuid AND key = $3 AND deleted_at IS NULL
		ORDER BY created_at DESC LIMIT 1
	`, orgID, projectID, key).Scan(&plain, &secretID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return "", "", apperr.NotFound("环境变量不存在")
		}
		return "", "", err
	}
	plain = revealEnvVarSecret(p.cipher, plain)
	return plain, secretID, nil
}

// CreateRequirementAttachment 保存需求附带的多模态参考图或文档附件记录。
func (p *PGStore) CreateRequirementAttachment(ctx context.Context, att domain.RequirementAttachment) (domain.RequirementAttachment, error) {
	if att.ID == "" {
		att.ID = db.NewUUIDv7()
	}
	if att.Kind == "" {
		att.Kind = "image"
	}
	if att.CreatedAt.IsZero() {
		att.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO requirement_attachments (id, organization_id, requirement_id, name, mime_type, kind, size_bytes, content_base64, extracted_text, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10)
	`, att.ID, att.OrganizationID, att.RequirementID, att.Name, att.MimeType, att.Kind, att.SizeBytes, att.ContentBase64, att.ExtractedText, att.CreatedAt)
	if err != nil {
		return domain.RequirementAttachment{}, fmt.Errorf("保存需求附件失败: %w", err)
	}
	return att, nil
}

// ListRequirementAttachments 按创建时间顺序返回指定需求的全部附件。
func (p *PGStore) ListRequirementAttachments(ctx context.Context, orgID, reqID string) ([]domain.RequirementAttachment, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, requirement_id::text, name, mime_type, kind, size_bytes, content_base64, extracted_text, created_at
		FROM requirement_attachments
		WHERE organization_id = $1::uuid AND requirement_id = $2::uuid
		ORDER BY created_at ASC
	`, orgID, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.RequirementAttachment, 0)
	for rows.Next() {
		var a domain.RequirementAttachment
		if err := rows.Scan(&a.ID, &a.OrganizationID, &a.RequirementID, &a.Name, &a.MimeType, &a.Kind, &a.SizeBytes, &a.ContentBase64, &a.ExtractedText, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DeleteRequirementAttachment 删除指定组织与 ID 对应的需求附件。
func (p *PGStore) DeleteRequirementAttachment(ctx context.Context, orgID, attID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM requirement_attachments WHERE id = $1::uuid AND organization_id = $2::uuid`, attID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("附件不存在")
	}
	return nil
}

// UpdateRequirementMeta 按增量补丁更新需求的优化说明、验收标准、摘要与 PR/发布元数据。
func (p *PGStore) UpdateRequirementMeta(ctx context.Context, orgID, reqID string, patch map[string]any) (domain.Requirement, error) {
	if v, ok := patch["clarified_prd"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET clarified_prd = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新优化后需求说明失败: %w", err)
		}
	}
	if v, ok := patch["acceptance_criteria"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET acceptance_criteria = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新验收标准提示失败: %w", err)
		}
	}
	if v, ok := patch["business_summary"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET business_summary = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新需求业务摘要失败: %w", err)
		}
	}
	if v, ok := patch["codebase_handoff"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET codebase_handoff = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新内部代码交接摘要失败: %w", err)
		}
	}
	if v, ok := patch["pr_number"].(int); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET pr_number = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新需求 PR 编号失败: %w", err)
		}
	}
	if v, ok := patch["pr_url"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET pr_url = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新需求 PR 地址失败: %w", err)
		}
	}
	if v, ok := patch["description"].(string); ok && strings.TrimSpace(v) != "" {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET description = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新需求描述失败: %w", err)
		}
	}
	if v, ok := patch["release_tag"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET release_tag = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新发布版本标签失败: %w", err)
		}
	}
	if v, ok := patch["merged_commit_sha"].(string); ok {
		if _, err := p.pool.Exec(ctx, `UPDATE requirements SET merged_commit_sha = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v); err != nil {
			return domain.Requirement{}, fmt.Errorf("更新合并提交 SHA 失败: %w", err)
		}
	}
	det, err := p.GetRequirementDetail(ctx, orgID, reqID)
	if err != nil {
		return domain.Requirement{}, err
	}
	return det.Requirement, nil
}

// SaveAcceptanceArtifact 持久化一条验收截图或交付构建产物记录。
func (p *PGStore) SaveAcceptanceArtifact(ctx context.Context, orgID string, art domain.AcceptanceArtifact) (domain.AcceptanceArtifact, error) {
	if art.ID == "" {
		art.ID = db.NewUUIDv7()
	}
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO acceptance_artifacts (id, organization_id, report_id, kind, name, route_or_label, mime_type, size_bytes, storage_path, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10)
	`, art.ID, orgID, art.ReportID, art.Kind, art.Name, art.RouteOrLabel, art.MimeType, art.SizeBytes, art.StoragePath, art.CreatedAt)
	if err != nil {
		return domain.AcceptanceArtifact{}, fmt.Errorf("保存验收产物失败: %w", err)
	}
	return art, nil
}

// GetAcceptanceArtifact 按组织归属与产物名称查询验收产物记录，避免跨租户读取他人产物。
func (p *PGStore) GetAcceptanceArtifact(ctx context.Context, orgID, name string) (domain.AcceptanceArtifact, error) {
	var art domain.AcceptanceArtifact
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, report_id::text, kind, name, route_or_label, mime_type, size_bytes, storage_path, created_at
		FROM acceptance_artifacts
		WHERE organization_id = $1::uuid AND name = $2
		ORDER BY created_at DESC
		LIMIT 1
	`, orgID, name).Scan(&art.ID, &art.ReportID, &art.Kind, &art.Name, &art.RouteOrLabel, &art.MimeType, &art.SizeBytes, &art.StoragePath, &art.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.AcceptanceArtifact{}, apperr.NotFound("验收产物不存在")
		}
		return domain.AcceptanceArtifact{}, err
	}
	return art, nil
}

// CreatePreviewAnnotation 创建一条可视化预览点选标注记录。
func (p *PGStore) CreatePreviewAnnotation(ctx context.Context, ann domain.PreviewAnnotation) (domain.PreviewAnnotation, error) {
	if ann.ID == "" {
		ann.ID = db.NewUUIDv7()
	}
	if ann.Status == "" {
		ann.Status = "open"
	}
	if ann.CreatedAt.IsZero() {
		ann.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO preview_annotations (id, organization_id, project_id, requirement_id, selector, element_label, page_url, pos_x, pos_y, comment, status, created_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`, ann.ID, ann.OrganizationID, ann.ProjectID, ann.RequirementID, ann.Selector, ann.ElementLabel, ann.PageURL, ann.PosX, ann.PosY, ann.Comment, ann.Status, ann.CreatedBy, ann.CreatedAt)
	if err != nil {
		return domain.PreviewAnnotation{}, fmt.Errorf("保存预览标注失败: %w", err)
	}
	return ann, nil
}

// ListPreviewAnnotations 返回指定需求的全部可视化预览标注。
func (p *PGStore) ListPreviewAnnotations(ctx context.Context, orgID, reqID string) ([]domain.PreviewAnnotation, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, requirement_id::text, selector, element_label, page_url, pos_x, pos_y, comment, status, created_by, created_at
		FROM preview_annotations
		WHERE organization_id = $1::uuid AND requirement_id = $2::uuid
		ORDER BY created_at ASC
	`, orgID, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.PreviewAnnotation, 0)
	for rows.Next() {
		var a domain.PreviewAnnotation
		if err := rows.Scan(&a.ID, &a.OrganizationID, &a.ProjectID, &a.RequirementID, &a.Selector, &a.ElementLabel, &a.PageURL, &a.PosX, &a.PosY, &a.Comment, &a.Status, &a.CreatedBy, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdatePreviewAnnotationStatus 更新指定预览标注的处理状态。
func (p *PGStore) UpdatePreviewAnnotationStatus(ctx context.Context, orgID, annID, status string) error {
	ct, err := p.pool.Exec(ctx, `UPDATE preview_annotations SET status = $3 WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, annID, status)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("标注不存在")
	}
	return nil
}

// CreatePreviewShareLink 创建免登录外部预览分享链接记录。
func (p *PGStore) CreatePreviewShareLink(ctx context.Context, link domain.PreviewShareLink) (domain.PreviewShareLink, error) {
	if link.ID == "" {
		link.ID = db.NewUUIDv7()
	}
	if link.CreatedAt.IsZero() {
		link.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO preview_share_links (id, organization_id, project_id, requirement_id, sandbox_id, token, label, expires_at, created_by, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10)
	`, link.ID, link.OrganizationID, link.ProjectID, link.RequirementID, link.SandboxID, link.Token, link.Label, link.ExpiresAt, link.CreatedBy, link.CreatedAt)
	if err != nil {
		return domain.PreviewShareLink{}, fmt.Errorf("创建外部预览分享链接失败: %w", err)
	}
	return link, nil
}

// ListPreviewShareLinks 列出组织或指定项目下已创建的预览分享链接。
func (p *PGStore) ListPreviewShareLinks(ctx context.Context, orgID, projectID string) ([]domain.PreviewShareLink, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(requirement_id::text, ''), sandbox_id, token, label, expires_at, created_by, created_at
		FROM preview_share_links
		WHERE organization_id = $1::uuid AND ($2 = '' OR project_id = NULLIF($2, '')::uuid)
		ORDER BY created_at DESC
	`, orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.PreviewShareLink, 0)
	for rows.Next() {
		var l domain.PreviewShareLink
		if err := rows.Scan(&l.ID, &l.OrganizationID, &l.ProjectID, &l.RequirementID, &l.SandboxID, &l.Token, &l.Label, &l.ExpiresAt, &l.CreatedBy, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetPreviewShareLinkByToken 按分享令牌查询归属活跃组织的预览分享链接。
func (p *PGStore) GetPreviewShareLinkByToken(ctx context.Context, token string) (domain.PreviewShareLink, error) {
	var l domain.PreviewShareLink
	err := p.pool.QueryRow(ctx, `
		SELECT l.id::text, l.organization_id::text, l.project_id::text, COALESCE(l.requirement_id::text, ''), l.sandbox_id, l.token, l.label, l.expires_at, l.created_by, l.created_at
		FROM preview_share_links l
		JOIN organizations o ON o.id = l.organization_id
		WHERE l.token = $1 AND o.deleted_at IS NULL AND o.status = 'active'
	`, token).Scan(&l.ID, &l.OrganizationID, &l.ProjectID, &l.RequirementID, &l.SandboxID, &l.Token, &l.Label, &l.ExpiresAt, &l.CreatedBy, &l.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.PreviewShareLink{}, apperr.NotFound("分享链接不存在或已失效")
		}
		return domain.PreviewShareLink{}, err
	}
	return l, nil
}

// DeletePreviewShareLink 删除指定的外部预览分享链接。
func (p *PGStore) DeletePreviewShareLink(ctx context.Context, orgID, linkID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM preview_share_links WHERE id = $1::uuid AND organization_id = $2::uuid`, linkID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("分享链接不存在")
	}
	return nil
}

// CreateNotification 持久化一条站内通知并推送至实时事件总线。
func (p *PGStore) CreateNotification(ctx context.Context, n domain.Notification) (domain.Notification, error) {
	if n.ID == "" {
		n.ID = db.NewUUIDv7()
	}
	if n.Kind == "" {
		n.Kind = "system"
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO notifications (id, organization_id, user_id, kind, title, body, ref_type, ref_id, is_read, created_at)
		VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, $9, $10)
	`, n.ID, n.OrganizationID, n.UserID, n.Kind, n.Title, n.Body, n.RefType, n.RefID, n.IsRead, n.CreatedAt)
	if err != nil {
		return domain.Notification{}, fmt.Errorf("写入站内通知失败: %w", err)
	}
	p.publishNotification(n)
	return n, nil
}

// ListNotifications 返回指定组织及用户的最新站内通知列表与未读总数。
func (p *PGStore) ListNotifications(ctx context.Context, orgID, userID string, limit int) ([]domain.Notification, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var unread int
	_ = p.pool.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM notifications n
		LEFT JOIN notification_reads nr ON nr.notification_id = n.id AND nr.user_id = NULLIF($2, '')::uuid
		WHERE n.organization_id = $1::uuid
		  AND (n.user_id IS NULL OR n.user_id = NULLIF($2, '')::uuid)
		  AND NOT n.is_read
		  AND nr.notification_id IS NULL
	`, orgID, userID).Scan(&unread)
	rows, err := p.pool.Query(ctx, `
		SELECT n.id::text, n.organization_id::text, COALESCE(n.user_id::text, ''), n.kind, n.title, n.body, n.ref_type, n.ref_id,
		       (n.is_read OR nr.notification_id IS NOT NULL) AS is_read, n.created_at
		FROM notifications n
		LEFT JOIN notification_reads nr ON nr.notification_id = n.id AND nr.user_id = NULLIF($2, '')::uuid
		WHERE n.organization_id = $1::uuid
		  AND (n.user_id IS NULL OR n.user_id = NULLIF($2, '')::uuid)
		ORDER BY n.created_at DESC LIMIT $3
	`, orgID, userID, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]domain.Notification, 0)
	for rows.Next() {
		var n domain.Notification
		if err := rows.Scan(&n.ID, &n.OrganizationID, &n.UserID, &n.Kind, &n.Title, &n.Body, &n.RefType, &n.RefID, &n.IsRead, &n.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, n)
	}
	return out, unread, rows.Err()
}

// MarkNotificationRead 将单条或全部可见站内通知标记为当前用户已读。
func (p *PGStore) MarkNotificationRead(ctx context.Context, orgID, userID, notifID string) error {
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	if strings.TrimSpace(notifID) == "" {
		_, err := p.pool.Exec(ctx, `
			INSERT INTO notification_reads (organization_id, user_id, notification_id)
			SELECT n.organization_id, $2::uuid, n.id
			FROM notifications n
			WHERE n.organization_id = $1::uuid
			  AND (n.user_id IS NULL OR n.user_id = $2::uuid)
			ON CONFLICT (user_id, notification_id) DO NOTHING
		`, orgID, userID)
		return err
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO notification_reads (organization_id, user_id, notification_id)
		SELECT n.organization_id, $2::uuid, n.id
		FROM notifications n
		WHERE n.organization_id = $1::uuid
		  AND n.id = $3::uuid
		  AND (n.user_id IS NULL OR n.user_id = $2::uuid)
		ON CONFLICT (user_id, notification_id) DO NOTHING
	`, orgID, userID, notifID)
	return err
}

// ListNotificationChannels 返回组织配置的全部外部 Webhook 通知渠道。
func (p *PGStore) ListNotificationChannels(ctx context.Context, orgID string) ([]domain.NotificationChannel, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, channel_type, name, webhook_url, events, enabled,
		       last_delivery_status, last_delivery_at, last_delivery_error, created_at
		FROM notification_channels WHERE organization_id = $1::uuid ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.NotificationChannel, 0)
	for rows.Next() {
		var ch domain.NotificationChannel
		var evBytes []byte
		if err := rows.Scan(&ch.ID, &ch.OrganizationID, &ch.ChannelType, &ch.Name, &ch.WebhookURL, &evBytes, &ch.Enabled,
			&ch.LastDeliveryStatus, &ch.LastDeliveryAt, &ch.LastDeliveryError, &ch.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(evBytes, &ch.Events)
		out = append(out, ch)
	}
	return out, rows.Err()
}

// CreateNotificationChannel 创建一条新的组织外部通知渠道记录。
func (p *PGStore) CreateNotificationChannel(ctx context.Context, ch domain.NotificationChannel) (domain.NotificationChannel, error) {
	if ch.ID == "" {
		ch.ID = db.NewUUIDv7()
	}
	if ch.CreatedAt.IsZero() {
		ch.CreatedAt = time.Now()
	}
	evBytes, _ := json.Marshal(ch.Events)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO notification_channels (id, organization_id, channel_type, name, webhook_url, events, enabled, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8)
	`, ch.ID, ch.OrganizationID, ch.ChannelType, ch.Name, ch.WebhookURL, evBytes, ch.Enabled, ch.CreatedAt)
	if err != nil {
		return domain.NotificationChannel{}, fmt.Errorf("创建通知渠道失败: %w", err)
	}
	return ch, nil
}

// UpdateNotificationChannelDelivery 记录外部通知渠道最近一次投递结果与错误信息。
func (p *PGStore) UpdateNotificationChannelDelivery(ctx context.Context, orgID, channelID, status, errMsg string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE notification_channels
		SET last_delivery_status = $3, last_delivery_at = NOW(), last_delivery_error = $4
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, channelID, orgID, status, errMsg)
	return err
}

// DeleteNotificationChannel 删除指定的组织通知渠道。
func (p *PGStore) DeleteNotificationChannel(ctx context.Context, orgID, channelID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM notification_channels WHERE id = $1::uuid AND organization_id = $2::uuid`, channelID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("通知渠道不存在")
	}
	return nil
}

// ListProjectDomains 返回指定项目绑定的全部自定义域名记录。
func (p *PGStore) ListProjectDomains(ctx context.Context, orgID, projectID string) ([]domain.ProjectDomain, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(environment_id::text, ''), hostname, tls_mode, status, target_upstream, verification_token, verified_at, created_at
		FROM project_domains WHERE organization_id = $1::uuid AND project_id = $2::uuid
		ORDER BY created_at DESC
	`, orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.ProjectDomain, 0)
	for rows.Next() {
		var d domain.ProjectDomain
		if err := rows.Scan(&d.ID, &d.OrganizationID, &d.ProjectID, &d.EnvironmentID, &d.Hostname, &d.TLSMode, &d.Status, &d.TargetUpstream, &d.VerificationToken, &d.VerifiedAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// CreateProjectDomain 为项目登记新的自定义域名并校验跨组织冲突。
func (p *PGStore) CreateProjectDomain(ctx context.Context, d domain.ProjectDomain) (domain.ProjectDomain, error) {
	if d.ID == "" {
		d.ID = db.NewUUIDv7()
	}
	d.Hostname = strings.ToLower(strings.TrimSpace(d.Hostname))
	if d.TLSMode == "" {
		d.TLSMode = "auto_https"
	}
	if d.Status == "" {
		d.Status = "pending_dns"
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	// 若其他组织已通过归属验证并激活该域名，提前拒绝重复登记。
	var activeElsewhere bool
	if err := p.pool.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM project_domains WHERE hostname = $1 AND status = 'active' AND organization_id <> $2::uuid)
	`, d.Hostname, d.OrganizationID).Scan(&activeElsewhere); err == nil && activeElsewhere {
		return domain.ProjectDomain{}, apperr.Conflict("DOMAIN_ALREADY_ACTIVE", "该域名已被其他组织验证并启用")
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_domains (id, organization_id, project_id, environment_id, hostname, tls_mode, status, target_upstream, verification_token, verified_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10, $11)
	`, d.ID, d.OrganizationID, d.ProjectID, d.EnvironmentID, d.Hostname, d.TLSMode, d.Status, d.TargetUpstream, d.VerificationToken, d.VerifiedAt, d.CreatedAt)
	if err != nil {
		if isUniqueViolation(err) {
			return domain.ProjectDomain{}, apperr.Conflict("DOMAIN_EXISTS", "当前组织已登记该域名，或该域名已被激活")
		}
		return domain.ProjectDomain{}, fmt.Errorf("保存域名绑定失败: %w", err)
	}
	return d, nil
}

// DeleteProjectDomain 删除项目的指定自定义域名绑定。
func (p *PGStore) DeleteProjectDomain(ctx context.Context, orgID, domainID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM project_domains WHERE id = $1::uuid AND organization_id = $2::uuid`, domainID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("域名绑定不存在")
	}
	return nil
}

// MarkProjectDomainVerified 将已完成 DNS 归属验证的项目域名标记为激活状态。
func (p *PGStore) MarkProjectDomainVerified(ctx context.Context, orgID, domainID string) error {
	ct, err := p.pool.Exec(ctx, `
		UPDATE project_domains SET status = 'active', verified_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, domainID, orgID)
	if err != nil {
		if isUniqueViolation(err) {
			return apperr.Conflict("DOMAIN_ALREADY_ACTIVE", "该域名已被其他组织验证并启用")
		}
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("域名绑定不存在")
	}
	return nil
}

// UpdateOrgMemberRole 调整组织内指定成员的角色。
func (p *PGStore) UpdateOrgMemberRole(ctx context.Context, orgID, userID, role string) error {
	ct, err := p.pool.Exec(ctx, `UPDATE organization_members SET role = $3 WHERE organization_id = $1::uuid AND user_id = $2::uuid`, orgID, userID, role)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织成员不存在")
	}
	return nil
}

// RemoveOrgMember 移除指定组织成员并同步吊销其在本组织的活跃会话。
func (p *PGStore) RemoveOrgMember(ctx context.Context, orgID, userID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ct, err := tx.Exec(ctx, `DELETE FROM organization_members WHERE organization_id = $1::uuid AND user_id = $2::uuid`, orgID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织成员不存在")
	}
	// 同步吊销该成员绑定在本组织的活跃会话，避免旧会话滞留或后续重新加入时“复活”。
	if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1::uuid AND active_organization_id = $2::uuid`, userID, orgID); err != nil {
		return fmt.Errorf("吊销被移除成员的组织会话失败: %w", err)
	}
	return tx.Commit(ctx)
}

// AppendAuditLog 追加一条不可变组织级审计日志记录。
func (p *PGStore) AppendAuditLog(ctx context.Context, entry domain.AuditLog) (domain.AuditLog, error) {
	if entry.ID == "" {
		entry.ID = db.NewUUIDv7()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	metaBytes, _ := json.Marshal(entry.Metadata)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO audit_logs (id, organization_id, actor_user_id, actor_email, action, resource_type, resource_id, summary, metadata, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10)
	`, entry.ID, entry.OrganizationID, entry.ActorUserID, entry.ActorEmail, entry.Action, entry.ResourceType, entry.ResourceID, entry.Summary, metaBytes, entry.CreatedAt)
	if err != nil {
		return domain.AuditLog{}, fmt.Errorf("写入审计日志失败: %w", err)
	}
	return entry, nil
}

// ListAuditLogs 按时间倒序查询指定组织的审计日志。
func (p *PGStore) ListAuditLogs(ctx context.Context, orgID string, limit int) ([]domain.AuditLog, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, actor_user_id, actor_email, action, resource_type, resource_id, summary, metadata, created_at
		FROM audit_logs WHERE organization_id = $1::uuid ORDER BY created_at DESC LIMIT $2
	`, orgID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.AuditLog, 0)
	for rows.Next() {
		var a domain.AuditLog
		var metaBytes []byte
		if err := rows.Scan(&a.ID, &a.OrganizationID, &a.ActorUserID, &a.ActorEmail, &a.Action, &a.ResourceType, &a.ResourceID, &a.Summary, &metaBytes, &a.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(metaBytes, &a.Metadata)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListMCPServers 列出组织或指定项目可见的 MCP 外部服务配置。
func (p *PGStore) ListMCPServers(ctx context.Context, orgID, projectID string) ([]domain.MCPServer, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), name, transport, endpoint_url,
		       command, args, COALESCE(secret_id::text, ''), auth_header, enabled, cached_tools, cached_resources, last_checked_at, created_at
		FROM mcp_servers
		WHERE organization_id = $1::uuid AND ($2 = '' OR project_id IS NULL OR project_id = NULLIF($2, '')::uuid)
		ORDER BY created_at DESC
	`, orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.MCPServer, 0)
	for rows.Next() {
		var s domain.MCPServer
		var argsBytes, toolsBytes, resBytes []byte
		if err := rows.Scan(&s.ID, &s.OrganizationID, &s.ProjectID, &s.Name, &s.Transport, &s.EndpointURL, &s.Command, &argsBytes, &s.SecretID, &s.AuthHeader, &s.Enabled, &toolsBytes, &resBytes, &s.LastCheckedAt, &s.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(argsBytes, &s.Args)
		_ = json.Unmarshal(toolsBytes, &s.CachedTools)
		_ = json.Unmarshal(resBytes, &s.CachedResources)
		s.HasSecret = s.SecretID != "" || s.AuthHeader != ""
		out = append(out, s)
	}
	return out, rows.Err()
}

// CreateMCPServer 创建一条新的 MCP 外部服务配置记录。
func (p *PGStore) CreateMCPServer(ctx context.Context, srv domain.MCPServer) (domain.MCPServer, error) {
	if srv.ID == "" {
		srv.ID = db.NewUUIDv7()
	}
	if srv.Transport == "" {
		srv.Transport = "streamable_http"
	}
	srv.HasSecret = srv.SecretID != "" || srv.AuthHeader != ""
	if srv.CreatedAt.IsZero() {
		srv.CreatedAt = time.Now()
	}
	argsBytes, _ := json.Marshal(srv.Args)
	toolsBytes, _ := json.Marshal(srv.CachedTools)
	resBytes, _ := json.Marshal(srv.CachedResources)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO mcp_servers (id, organization_id, project_id, name, transport, endpoint_url, command, args, secret_id, auth_header, enabled, cached_tools, cached_resources, last_checked_at, created_at)
		VALUES ($1::uuid, $2::uuid, NULLIF($3, '')::uuid, $4, $5, $6, $7, $8, NULLIF($9, '')::uuid, '', $10, $11, $12, $13, $14)
	`, srv.ID, srv.OrganizationID, srv.ProjectID, srv.Name, srv.Transport, srv.EndpointURL, srv.Command, argsBytes, srv.SecretID, srv.Enabled, toolsBytes, resBytes, srv.LastCheckedAt, srv.CreatedAt)
	if err != nil {
		return domain.MCPServer{}, fmt.Errorf("创建 MCP 服务配置失败: %w", err)
	}
	return srv, nil
}

// UpdateMCPServerCapabilities 更新 MCP 服务缓存的工具与资源能力清单。
func (p *PGStore) UpdateMCPServerCapabilities(ctx context.Context, orgID, serverID string, tools []domain.MCPToolMeta, resources []domain.MCPResourceMeta, checkedAt time.Time) error {
	toolsBytes, _ := json.Marshal(tools)
	resBytes, _ := json.Marshal(resources)
	ct, err := p.pool.Exec(ctx, `
		UPDATE mcp_servers SET cached_tools = $3, cached_resources = $4, last_checked_at = $5
		WHERE organization_id = $1::uuid AND id = $2::uuid
	`, orgID, serverID, toolsBytes, resBytes, checkedAt)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("MCP 服务不存在")
	}
	return nil
}

// DeleteMCPServer 删除指定的 MCP 外部服务配置。
func (p *PGStore) DeleteMCPServer(ctx context.Context, orgID, serverID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM mcp_servers WHERE id = $1::uuid AND organization_id = $2::uuid`, serverID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("MCP 服务不存在")
	}
	return nil
}
