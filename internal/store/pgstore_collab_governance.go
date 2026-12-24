package store

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"matrix/internal/apperr"
	"matrix/internal/db"
	"matrix/internal/domain"
)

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

func (p *PGStore) UpdateRequirementMeta(ctx context.Context, orgID, reqID string, patch map[string]any) (domain.Requirement, error) {
	if v, ok := patch["clarified_prd"].(string); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET clarified_prd = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["business_summary"].(string); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET business_summary = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["pr_number"].(int); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET pr_number = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["pr_url"].(string); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET pr_url = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["description"].(string); ok && strings.TrimSpace(v) != "" {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET description = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["release_tag"].(string); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET release_tag = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if v, ok := patch["merged_commit_sha"].(string); ok {
		_, _ = p.pool.Exec(ctx, `UPDATE requirements SET merged_commit_sha = $3, updated_at = NOW() WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, reqID, v)
	}
	if criteria, ok := patch["criteria"].([]string); ok && len(criteria) > 0 {
		var maxOrder int
		_ = p.pool.QueryRow(ctx, `SELECT COALESCE(MAX(sort_order), 0) FROM acceptance_check_items WHERE requirement_id = $1::uuid`, reqID).Scan(&maxOrder)
		for _, title := range criteria {
			title = strings.TrimSpace(title)
			if title == "" {
				continue
			}
			maxOrder++
			_, _ = p.pool.Exec(ctx, `
				INSERT INTO acceptance_check_items (id, organization_id, requirement_id, sort_order, title, ai_status)
				VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, 'pending')
			`, db.NewUUIDv7(), orgID, reqID, maxOrder, title)
		}
	}
	det, err := p.GetRequirementDetail(ctx, orgID, reqID)
	if err != nil {
		return domain.Requirement{}, err
	}
	return det.Requirement, nil
}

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

func (p *PGStore) GetPreviewShareLinkByToken(ctx context.Context, token string) (domain.PreviewShareLink, error) {
	var l domain.PreviewShareLink
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(requirement_id::text, ''), sandbox_id, token, label, expires_at, created_by, created_at
		FROM preview_share_links WHERE token = $1
	`, token).Scan(&l.ID, &l.OrganizationID, &l.ProjectID, &l.RequirementID, &l.SandboxID, &l.Token, &l.Label, &l.ExpiresAt, &l.CreatedBy, &l.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.PreviewShareLink{}, apperr.NotFound("分享链接不存在或已失效")
		}
		return domain.PreviewShareLink{}, err
	}
	return l, nil
}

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
	return n, nil
}

func (p *PGStore) ListNotifications(ctx context.Context, orgID string, limit int) ([]domain.Notification, int, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	var unread int
	_ = p.pool.QueryRow(ctx, `SELECT COUNT(*) FROM notifications WHERE organization_id = $1::uuid AND is_read = FALSE`, orgID).Scan(&unread)
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(user_id::text, ''), kind, title, body, ref_type, ref_id, is_read, created_at
		FROM notifications WHERE organization_id = $1::uuid
		ORDER BY created_at DESC LIMIT $2
	`, orgID, limit)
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

func (p *PGStore) MarkNotificationRead(ctx context.Context, orgID, notifID string) error {
	if notifID == "" {
		_, err := p.pool.Exec(ctx, `UPDATE notifications SET is_read = TRUE WHERE organization_id = $1::uuid`, orgID)
		return err
	}
	_, err := p.pool.Exec(ctx, `UPDATE notifications SET is_read = TRUE WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, notifID)
	return err
}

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

func (p *PGStore) UpdateNotificationChannelDelivery(ctx context.Context, orgID, channelID, status, errMsg string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE notification_channels
		SET last_delivery_status = $3, last_delivery_at = NOW(), last_delivery_error = $4
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, channelID, orgID, status, errMsg)
	return err
}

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

func (p *PGStore) ListProjectMemories(ctx context.Context, orgID, projectID string) ([]domain.ProjectMemory, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, category, title, content, pinned, created_at, updated_at
		FROM project_memories WHERE organization_id = $1::uuid AND project_id = $2::uuid
		ORDER BY pinned DESC, updated_at DESC
	`, orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.ProjectMemory, 0)
	for rows.Next() {
		var m domain.ProjectMemory
		if err := rows.Scan(&m.ID, &m.OrganizationID, &m.ProjectID, &m.Category, &m.Title, &m.Content, &m.Pinned, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (p *PGStore) CreateProjectMemory(ctx context.Context, mem domain.ProjectMemory) (domain.ProjectMemory, error) {
	now := time.Now()
	if mem.ID == "" {
		mem.ID = db.NewUUIDv7()
	}
	if mem.Category == "" {
		mem.Category = "business_rule"
	}
	mem.CreatedAt = now
	mem.UpdatedAt = now
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_memories (id, organization_id, project_id, category, title, content, pinned, created_at, updated_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9)
	`, mem.ID, mem.OrganizationID, mem.ProjectID, mem.Category, mem.Title, mem.Content, mem.Pinned, mem.CreatedAt, mem.UpdatedAt)
	if err != nil {
		return domain.ProjectMemory{}, fmt.Errorf("创建项目记忆失败: %w", err)
	}
	return mem, nil
}

func (p *PGStore) UpdateProjectMemory(ctx context.Context, orgID, memID, title, content, category string, pinned bool) (domain.ProjectMemory, error) {
	var m domain.ProjectMemory
	err := p.pool.QueryRow(ctx, `
		UPDATE project_memories
		SET title = COALESCE(NULLIF($3, ''), title),
		    content = COALESCE(NULLIF($4, ''), content),
		    category = COALESCE(NULLIF($5, ''), category),
		    pinned = $6,
		    updated_at = NOW()
		WHERE organization_id = $1::uuid AND id = $2::uuid
		RETURNING id::text, organization_id::text, project_id::text, category, title, content, pinned, created_at, updated_at
	`, orgID, memID, title, content, category, pinned).Scan(&m.ID, &m.OrganizationID, &m.ProjectID, &m.Category, &m.Title, &m.Content, &m.Pinned, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.ProjectMemory{}, apperr.NotFound("记忆条目不存在")
		}
		return domain.ProjectMemory{}, err
	}
	return m, nil
}

func (p *PGStore) DeleteProjectMemory(ctx context.Context, orgID, memID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM project_memories WHERE id = $1::uuid AND organization_id = $2::uuid`, memID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("记忆条目不存在")
	}
	return nil
}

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

func (p *PGStore) CreateProjectDomain(ctx context.Context, d domain.ProjectDomain) (domain.ProjectDomain, error) {
	if d.ID == "" {
		d.ID = db.NewUUIDv7()
	}
	d.Hostname = strings.ToLower(strings.TrimSpace(d.Hostname))
	if d.TLSMode == "" {
		d.TLSMode = "auto_https"
	}
	if d.Status == "" {
		d.Status = "active"
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_domains (id, organization_id, project_id, environment_id, hostname, tls_mode, status, target_upstream, verification_token, verified_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10, $11)
	`, d.ID, d.OrganizationID, d.ProjectID, d.EnvironmentID, d.Hostname, d.TLSMode, d.Status, d.TargetUpstream, d.VerificationToken, d.VerifiedAt, d.CreatedAt)
	if err != nil {
		return domain.ProjectDomain{}, apperr.Conflict("DOMAIN_EXISTS", "该域名已被绑定或写入失败")
	}
	return d, nil
}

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

func (p *PGStore) MarkProjectDomainVerified(ctx context.Context, orgID, domainID string) error {
	ct, err := p.pool.Exec(ctx, `
		UPDATE project_domains SET status = 'active', verified_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, domainID, orgID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("域名绑定不存在")
	}
	return nil
}

func (p *PGStore) CreateOrgInvitation(ctx context.Context, inv domain.OrgInvitation) (domain.OrgInvitation, error) {
	if inv.ID == "" {
		inv.ID = db.NewUUIDv7()
	}
	if inv.Status == "" {
		inv.Status = "pending"
	}
	if inv.Role == "" {
		inv.Role = "member"
	}
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = time.Now()
	}
	if inv.ExpiresAt.IsZero() {
		inv.ExpiresAt = time.Now().Add(7 * 24 * time.Hour)
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO org_invitations (id, organization_id, email, role, invite_code, status, invited_by, expires_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9)
	`, inv.ID, inv.OrganizationID, inv.Email, inv.Role, inv.InviteCode, inv.Status, inv.InvitedBy, inv.ExpiresAt, inv.CreatedAt)
	if err != nil {
		return domain.OrgInvitation{}, fmt.Errorf("创建组织邀请失败: %w", err)
	}
	return inv, nil
}

func (p *PGStore) ListOrgInvitations(ctx context.Context, orgID string) ([]domain.OrgInvitation, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, email, role, invite_code, status, invited_by, expires_at, created_at
		FROM org_invitations WHERE organization_id = $1::uuid ORDER BY created_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.OrgInvitation, 0)
	for rows.Next() {
		var inv domain.OrgInvitation
		if err := rows.Scan(&inv.ID, &inv.OrganizationID, &inv.Email, &inv.Role, &inv.InviteCode, &inv.Status, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (p *PGStore) AcceptOrgInvitation(ctx context.Context, inviteCode, userID string) (domain.OrgInvitation, error) {
	var inv domain.OrgInvitation
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, email, role, invite_code, status, invited_by, expires_at, created_at
		FROM org_invitations WHERE invite_code = $1
	`, inviteCode).Scan(&inv.ID, &inv.OrganizationID, &inv.Email, &inv.Role, &inv.InviteCode, &inv.Status, &inv.InvitedBy, &inv.ExpiresAt, &inv.CreatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.OrgInvitation{}, apperr.NotFound("邀请码不存在")
		}
		return domain.OrgInvitation{}, err
	}
	if inv.Status != "pending" || time.Now().After(inv.ExpiresAt) {
		return domain.OrgInvitation{}, apperr.BadRequest("INVITE_INVALID", "邀请码已失效或已被使用")
	}
	var userEmail string
	if err := p.pool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1::uuid AND deleted_at IS NULL`, userID).Scan(&userEmail); err != nil {
		if err == pgx.ErrNoRows {
			return domain.OrgInvitation{}, apperr.NotFound("用户不存在")
		}
		return domain.OrgInvitation{}, err
	}
	if strings.TrimSpace(inv.Email) != "" && !strings.EqualFold(strings.TrimSpace(inv.Email), strings.TrimSpace(userEmail)) {
		return domain.OrgInvitation{}, apperr.New(http.StatusForbidden, "INVITE_EMAIL_MISMATCH", "该邀请发送给其他邮箱，请使用受邀邮箱对应的账号登录后接受")
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO organization_members (organization_id, user_id, role)
		VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (organization_id, user_id) DO NOTHING
	`, inv.OrganizationID, userID, inv.Role)
	if err != nil {
		return domain.OrgInvitation{}, fmt.Errorf("加入组织失败: %w", err)
	}
	_, _ = p.pool.Exec(ctx, `UPDATE org_invitations SET status = 'accepted' WHERE id = $1::uuid`, inv.ID)
	inv.Status = "accepted"
	return inv, nil
}

func (p *PGStore) RevokeOrgInvitation(ctx context.Context, orgID, inviteID string) error {
	ct, err := p.pool.Exec(ctx, `UPDATE org_invitations SET status = 'revoked' WHERE organization_id = $1::uuid AND id = $2::uuid`, orgID, inviteID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("邀请记录不存在")
	}
	return nil
}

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

func (p *PGStore) RemoveOrgMember(ctx context.Context, orgID, userID string) error {
	ct, err := p.pool.Exec(ctx, `DELETE FROM organization_members WHERE organization_id = $1::uuid AND user_id = $2::uuid`, orgID, userID)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return apperr.NotFound("组织成员不存在")
	}
	return nil
}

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
