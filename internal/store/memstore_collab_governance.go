package store

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/db"
	"matrix/internal/domain"
)

func (m *MemStore) CreateRequirementAttachment(_ context.Context, att domain.RequirementAttachment) (domain.RequirementAttachment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if att.ID == "" {
		att.ID = db.NewUUIDv7()
	}
	if att.CreatedAt.IsZero() {
		att.CreatedAt = time.Now()
	}
	if att.Kind == "" {
		att.Kind = "image"
	}
	m.attachments[att.RequirementID] = append(m.attachments[att.RequirementID], att)
	return att, nil
}

func (m *MemStore) ListRequirementAttachments(_ context.Context, orgID, reqID string) ([]domain.RequirementAttachment, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := m.attachments[reqID]
	out := make([]domain.RequirementAttachment, 0, len(items))
	for _, item := range items {
		if item.OrganizationID == orgID {
			out = append(out, item)
		}
	}
	return out, nil
}

func (m *MemStore) DeleteRequirementAttachment(_ context.Context, orgID, attID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for reqID, list := range m.attachments {
		for idx, item := range list {
			if item.ID == attID && item.OrganizationID == orgID {
				m.attachments[reqID] = slices.Delete(list, idx, idx+1)
				return nil
			}
		}
	}
	return apperr.NotFound("附件不存在")
}

func (m *MemStore) UpdateRequirementMeta(_ context.Context, orgID, reqID string, patch map[string]any) (domain.Requirement, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requirements[reqID]
	if !ok || r.OrganizationID != orgID {
		return domain.Requirement{}, apperr.NotFound("需求不存在")
	}
	if v, ok := patch["clarified_prd"].(string); ok {
		r.ClarifiedPRD = v
	}
	if v, ok := patch["business_summary"].(string); ok {
		r.BusinessSummary = v
	}
	if v, ok := patch["pr_number"].(int); ok {
		r.PRNumber = v
	}
	if v, ok := patch["pr_url"].(string); ok {
		r.PRURL = v
	}
	if v, ok := patch["description"].(string); ok && strings.TrimSpace(v) != "" {
		r.Description = v
	}
	if v, ok := patch["release_tag"].(string); ok {
		r.ReleaseTag = v
	}
	if v, ok := patch["merged_commit_sha"].(string); ok {
		r.MergedCommitSHA = v
	}
	if criteria, ok := patch["criteria"].([]string); ok && len(criteria) > 0 {
		existing := m.checkItems[reqID]
		order := len(existing)
		for _, title := range criteria {
			title = strings.TrimSpace(title)
			if title == "" {
				continue
			}
			order++
			existing = append(existing, domain.AcceptanceCheckItem{
				ID:            db.NewUUIDv7(),
				RequirementID: reqID,
				SortOrder:     order,
				Title:         title,
				AIStatus:      "pending",
			})
		}
		m.checkItems[reqID] = existing
	}
	r.UpdatedAt = time.Now()
	m.requirements[reqID] = r
	return r, nil
}

func (m *MemStore) SaveAcceptanceArtifact(_ context.Context, _ string, art domain.AcceptanceArtifact) (domain.AcceptanceArtifact, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if art.ID == "" {
		art.ID = db.NewUUIDv7()
	}
	if art.CreatedAt.IsZero() {
		art.CreatedAt = time.Now()
	}
	m.artifacts[art.ReportID] = append(m.artifacts[art.ReportID], art)
	return art, nil
}

// GetAcceptanceArtifact 按组织归属与产物名称查询验收产物记录（仅遍历该组织的验收报告）。
func (m *MemStore) GetAcceptanceArtifact(_ context.Context, orgID, name string) (domain.AcceptanceArtifact, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, list := range m.reports {
		for _, rep := range list {
			if rep.OrganizationID != orgID {
				continue
			}
			for _, art := range m.artifacts[rep.ID] {
				if art.Name == name {
					return art, nil
				}
			}
		}
	}
	return domain.AcceptanceArtifact{}, apperr.NotFound("验收产物不存在")
}

func (m *MemStore) CreatePreviewAnnotation(_ context.Context, ann domain.PreviewAnnotation) (domain.PreviewAnnotation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ann.ID == "" {
		ann.ID = db.NewUUIDv7()
	}
	if ann.Status == "" {
		ann.Status = "open"
	}
	if ann.CreatedAt.IsZero() {
		ann.CreatedAt = time.Now()
	}
	m.annotations[ann.RequirementID] = append(m.annotations[ann.RequirementID], ann)
	return ann, nil
}

func (m *MemStore) ListPreviewAnnotations(_ context.Context, orgID, reqID string) ([]domain.PreviewAnnotation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	items := m.annotations[reqID]
	out := make([]domain.PreviewAnnotation, 0, len(items))
	for _, item := range items {
		if item.OrganizationID == orgID {
			out = append(out, item)
		}
	}
	return out, nil
}

func (m *MemStore) UpdatePreviewAnnotationStatus(_ context.Context, orgID, annID, status string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for reqID, list := range m.annotations {
		for idx, item := range list {
			if item.ID == annID && item.OrganizationID == orgID {
				list[idx].Status = status
				m.annotations[reqID] = list
				return nil
			}
		}
	}
	return apperr.NotFound("标注不存在")
}

func (m *MemStore) CreatePreviewShareLink(_ context.Context, link domain.PreviewShareLink) (domain.PreviewShareLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if link.ID == "" {
		link.ID = db.NewUUIDv7()
	}
	if link.CreatedAt.IsZero() {
		link.CreatedAt = time.Now()
	}
	m.shareLinks[link.ID] = link
	return link, nil
}

func (m *MemStore) ListPreviewShareLinks(_ context.Context, orgID, projectID string) ([]domain.PreviewShareLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.PreviewShareLink, 0)
	for _, link := range m.shareLinks {
		if link.OrganizationID == orgID && (projectID == "" || link.ProjectID == projectID) {
			out = append(out, link)
		}
	}
	slices.SortFunc(out, func(a, b domain.PreviewShareLink) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return out, nil
}

func (m *MemStore) GetPreviewShareLinkByToken(_ context.Context, token string) (domain.PreviewShareLink, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, link := range m.shareLinks {
		if link.Token == token {
			return link, nil
		}
	}
	return domain.PreviewShareLink{}, apperr.NotFound("分享链接不存在或已失效")
}

func (m *MemStore) DeletePreviewShareLink(_ context.Context, orgID, linkID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	link, ok := m.shareLinks[linkID]
	if !ok || link.OrganizationID != orgID {
		return apperr.NotFound("分享链接不存在")
	}
	delete(m.shareLinks, linkID)
	return nil
}

func (m *MemStore) CreateNotification(_ context.Context, n domain.Notification) (domain.Notification, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n.ID == "" {
		n.ID = db.NewUUIDv7()
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now()
	}
	if n.Kind == "" {
		n.Kind = "system"
	}
	m.notifications[n.OrganizationID] = append([]domain.Notification{n}, m.notifications[n.OrganizationID]...)
	if len(m.notifications[n.OrganizationID]) > 200 {
		m.notifications[n.OrganizationID] = m.notifications[n.OrganizationID][:200]
	}
	return n, nil
}

func (m *MemStore) ListNotifications(_ context.Context, orgID string, limit int) ([]domain.Notification, int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	list := m.notifications[orgID]
	unread := 0
	for _, n := range list {
		if !n.IsRead {
			unread++
		}
	}
	n := min(len(list), limit)
	out := make([]domain.Notification, n)
	copy(out, list[:n])
	return out, unread, nil
}

func (m *MemStore) MarkNotificationRead(_ context.Context, orgID, notifID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.notifications[orgID]
	for idx := range list {
		if notifID == "" || list[idx].ID == notifID {
			list[idx].IsRead = true
		}
	}
	m.notifications[orgID] = list
	return nil
}

func (m *MemStore) ListNotificationChannels(_ context.Context, orgID string) ([]domain.NotificationChannel, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.notifChannels[orgID]
	out := make([]domain.NotificationChannel, len(list))
	copy(out, list)
	return out, nil
}

func (m *MemStore) CreateNotificationChannel(_ context.Context, ch domain.NotificationChannel) (domain.NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ch.ID == "" {
		ch.ID = db.NewUUIDv7()
	}
	if ch.CreatedAt.IsZero() {
		ch.CreatedAt = time.Now()
	}
	m.notifChannels[ch.OrganizationID] = append(m.notifChannels[ch.OrganizationID], ch)
	return ch, nil
}

func (m *MemStore) UpdateNotificationChannelDelivery(_ context.Context, orgID, channelID, status, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.notifChannels[orgID]
	for idx := range list {
		if list[idx].ID == channelID {
			now := time.Now()
			list[idx].LastDeliveryStatus = status
			list[idx].LastDeliveryAt = &now
			list[idx].LastDeliveryError = errMsg
			m.notifChannels[orgID] = list
			return nil
		}
	}
	return apperr.NotFound("通知渠道不存在")
}

func (m *MemStore) DeleteNotificationChannel(_ context.Context, orgID, channelID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.notifChannels[orgID]
	for idx, ch := range list {
		if ch.ID == channelID {
			m.notifChannels[orgID] = slices.Delete(list, idx, idx+1)
			return nil
		}
	}
	return apperr.NotFound("通知渠道不存在")
}

func (m *MemStore) ListProjectMemories(_ context.Context, orgID, projectID string) ([]domain.ProjectMemory, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.memories[projectID]
	out := make([]domain.ProjectMemory, 0, len(list))
	for _, mem := range list {
		if mem.OrganizationID == orgID {
			out = append(out, mem)
		}
	}
	return out, nil
}

func (m *MemStore) CreateProjectMemory(_ context.Context, mem domain.ProjectMemory) (domain.ProjectMemory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if mem.ID == "" {
		mem.ID = db.NewUUIDv7()
	}
	if mem.Category == "" {
		mem.Category = "business_rule"
	}
	mem.CreatedAt = now
	mem.UpdatedAt = now
	m.memories[mem.ProjectID] = append(m.memories[mem.ProjectID], mem)
	return mem, nil
}

func (m *MemStore) UpdateProjectMemory(_ context.Context, orgID, memID, title, content, category string, pinned bool) (domain.ProjectMemory, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for pid, list := range m.memories {
		for idx, item := range list {
			if item.ID == memID && item.OrganizationID == orgID {
				if strings.TrimSpace(title) != "" {
					item.Title = strings.TrimSpace(title)
				}
				if strings.TrimSpace(content) != "" {
					item.Content = content
				}
				if strings.TrimSpace(category) != "" {
					item.Category = category
				}
				item.Pinned = pinned
				item.UpdatedAt = time.Now()
				list[idx] = item
				m.memories[pid] = list
				return item, nil
			}
		}
	}
	return domain.ProjectMemory{}, apperr.NotFound("记忆条目不存在")
}

func (m *MemStore) DeleteProjectMemory(_ context.Context, orgID, memID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for pid, list := range m.memories {
		for idx, item := range list {
			if item.ID == memID && item.OrganizationID == orgID {
				m.memories[pid] = slices.Delete(list, idx, idx+1)
				return nil
			}
		}
	}
	return apperr.NotFound("记忆条目不存在")
}

func (m *MemStore) ListProjectDomains(_ context.Context, orgID, projectID string) ([]domain.ProjectDomain, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.domains[projectID]
	out := make([]domain.ProjectDomain, 0, len(list))
	for _, d := range list {
		if d.OrganizationID == orgID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *MemStore) CreateProjectDomain(_ context.Context, d domain.ProjectDomain) (domain.ProjectDomain, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	host := strings.ToLower(strings.TrimSpace(d.Hostname))
	for _, list := range m.domains {
		for _, item := range list {
			if strings.EqualFold(item.Hostname, host) {
				return domain.ProjectDomain{}, apperr.Conflict("DOMAIN_EXISTS", "该域名已被其他项目绑定")
			}
		}
	}
	if d.ID == "" {
		d.ID = db.NewUUIDv7()
	}
	d.Hostname = host
	if d.TLSMode == "" {
		d.TLSMode = "auto_https"
	}
	if d.Status == "" {
		d.Status = "active"
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	m.domains[d.ProjectID] = append(m.domains[d.ProjectID], d)
	return d, nil
}

func (m *MemStore) DeleteProjectDomain(_ context.Context, orgID, domainID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for pid, list := range m.domains {
		for idx, item := range list {
			if item.ID == domainID && item.OrganizationID == orgID {
				m.domains[pid] = slices.Delete(list, idx, idx+1)
				return nil
			}
		}
	}
	return apperr.NotFound("域名绑定不存在")
}

func (m *MemStore) MarkProjectDomainVerified(_ context.Context, orgID, domainID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for pid, list := range m.domains {
		for idx := range list {
			if list[idx].ID == domainID && list[idx].OrganizationID == orgID {
				now := time.Now()
				list[idx].Status = "active"
				list[idx].VerifiedAt = &now
				m.domains[pid] = list
				return nil
			}
		}
	}
	return apperr.NotFound("域名绑定不存在")
}

func (m *MemStore) CreateOrgInvitation(_ context.Context, inv domain.OrgInvitation) (domain.OrgInvitation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	m.invitations[inv.ID] = inv
	return inv, nil
}

func (m *MemStore) ListOrgInvitations(_ context.Context, orgID string) ([]domain.OrgInvitation, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]domain.OrgInvitation, 0)
	for _, inv := range m.invitations {
		if inv.OrganizationID == orgID {
			out = append(out, inv)
		}
	}
	slices.SortFunc(out, func(a, b domain.OrgInvitation) int {
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	return out, nil
}

func (m *MemStore) AcceptOrgInvitation(_ context.Context, inviteCode, userID string) (domain.OrgInvitation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, inv := range m.invitations {
		if inv.InviteCode == inviteCode {
			if inv.Status != "pending" || time.Now().After(inv.ExpiresAt) {
				return domain.OrgInvitation{}, apperr.BadRequest("INVITE_INVALID", "邀请码已失效或已被使用")
			}
			u, ok := m.users[userID]
			if !ok {
				return domain.OrgInvitation{}, apperr.NotFound("用户不存在")
			}
			if strings.TrimSpace(inv.Email) != "" && !strings.EqualFold(strings.TrimSpace(inv.Email), strings.TrimSpace(u.user.Email)) {
				return domain.OrgInvitation{}, apperr.New(http.StatusForbidden, "INVITE_EMAIL_MISMATCH", "该邀请发送给其他邮箱，请使用受邀邮箱对应的账号登录后接受")
			}
			exists := false
			for _, mem := range m.members[inv.OrganizationID] {
				if mem.UserID == userID {
					exists = true
					break
				}
			}
			if !exists {
				m.members[inv.OrganizationID] = append(m.members[inv.OrganizationID], auth.OrgMember{
					UserID:      userID,
					Email:       u.user.Email,
					DisplayName: u.user.DisplayName,
					Role:        inv.Role,
					JoinedAt:    time.Now(),
				})
			}
			inv.Status = "accepted"
			m.invitations[id] = inv
			return inv, nil
		}
	}
	return domain.OrgInvitation{}, apperr.NotFound("邀请码不存在")
}

func (m *MemStore) RevokeOrgInvitation(_ context.Context, orgID, inviteID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	inv, ok := m.invitations[inviteID]
	if !ok || inv.OrganizationID != orgID {
		return apperr.NotFound("邀请记录不存在")
	}
	inv.Status = "revoked"
	m.invitations[inviteID] = inv
	return nil
}

func (m *MemStore) UpdateOrgMemberRole(_ context.Context, orgID, userID, role string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.members[orgID]
	for idx, mem := range list {
		if mem.UserID == userID {
			list[idx].Role = role
			m.members[orgID] = list
			return nil
		}
	}
	return apperr.NotFound("组织成员不存在")
}

func (m *MemStore) RemoveOrgMember(_ context.Context, orgID, userID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.members[orgID]
	for idx, mem := range list {
		if mem.UserID == userID {
			m.members[orgID] = slices.Delete(list, idx, idx+1)
			return nil
		}
	}
	return apperr.NotFound("组织成员不存在")
}

func (m *MemStore) AppendAuditLog(_ context.Context, entry domain.AuditLog) (domain.AuditLog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.ID == "" {
		entry.ID = db.NewUUIDv7()
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now()
	}
	m.auditLogs[entry.OrganizationID] = append([]domain.AuditLog{entry}, m.auditLogs[entry.OrganizationID]...)
	if len(m.auditLogs[entry.OrganizationID]) > 500 {
		m.auditLogs[entry.OrganizationID] = m.auditLogs[entry.OrganizationID][:500]
	}
	return entry, nil
}

func (m *MemStore) ListAuditLogs(_ context.Context, orgID string, limit int) ([]domain.AuditLog, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	list := m.auditLogs[orgID]
	n := min(len(list), limit)
	out := make([]domain.AuditLog, n)
	copy(out, list[:n])
	return out, nil
}

func (m *MemStore) ListMCPServers(_ context.Context, orgID, projectID string) ([]domain.MCPServer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.mcpServers[orgID]
	out := make([]domain.MCPServer, 0, len(list))
	for _, srv := range list {
		if projectID == "" || srv.ProjectID == "" || srv.ProjectID == projectID {
			out = append(out, srv)
		}
	}
	return out, nil
}

func (m *MemStore) CreateMCPServer(_ context.Context, srv domain.MCPServer) (domain.MCPServer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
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
	m.mcpServers[srv.OrganizationID] = append(m.mcpServers[srv.OrganizationID], srv)
	return srv, nil
}

func (m *MemStore) UpdateMCPServerCapabilities(_ context.Context, orgID, serverID string, tools []domain.MCPToolMeta, resources []domain.MCPResourceMeta, checkedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.mcpServers[orgID]
	for idx, srv := range list {
		if srv.ID == serverID {
			list[idx].CachedTools = tools
			list[idx].CachedResources = resources
			t := checkedAt
			list[idx].LastCheckedAt = &t
			m.mcpServers[orgID] = list
			return nil
		}
	}
	return apperr.NotFound("MCP 服务不存在")
}

func (m *MemStore) DeleteMCPServer(_ context.Context, orgID, serverID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.mcpServers[orgID]
	for idx, srv := range list {
		if srv.ID == serverID {
			m.mcpServers[orgID] = slices.Delete(list, idx, idx+1)
			return nil
		}
	}
	return apperr.NotFound("MCP 服务不存在")
}
