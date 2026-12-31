package server

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
)

// orgSlugPattern 约束平台管理员手工创建/修改组织时使用的 slug：2-40 位字母数字或连字符，首尾必须为字母或数字。
var orgSlugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}[A-Za-z0-9]$`)

func normalizeOrgNameSlug(name, slug string) (string, string, map[string]string) {
	name = strings.TrimSpace(name)
	slug = strings.TrimSpace(slug)
	fields := map[string]string{}
	if name == "" {
		fields["name"] = "必填"
	} else if utf8.RuneCountInString(name) > 80 {
		fields["name"] = "不能超过 80 个字符"
	}
	if slug == "" {
		fields["slug"] = "必填"
	} else if !orgSlugPattern.MatchString(slug) {
		fields["slug"] = "仅支持字母、数字与连字符，长度 2-40，且首尾必须为字母或数字"
	}
	return name, slug, fields
}

func (s *Server) registerAdminRoutes() {
	// 平台管理端（系统管理员）：仅返回组织/用户元数据与统计，不暴露租户项目、需求、密钥内容。
	s.adminAPI("GET /api/v1/admin/overview", s.handleAdminOverview)
	s.adminAPI("GET /api/v1/admin/orgs", s.handleAdminListOrgs)
	s.adminAPI("POST /api/v1/admin/orgs", s.handleAdminCreateOrg)
	s.adminAPI("GET /api/v1/admin/orgs/{id}", s.handleAdminGetOrg)
	s.adminAPI("PATCH /api/v1/admin/orgs/{id}", s.handleAdminUpdateOrg)
	s.adminAPI("DELETE /api/v1/admin/orgs/{id}", s.handleAdminDeleteOrg)
	s.adminAPI("GET /api/v1/admin/orgs/{id}/authz", s.handleAdminGetOrgAuthz)
	s.adminAPI("PUT /api/v1/admin/orgs/{id}/authz", s.handleAdminSaveOrgAuthz)
	s.adminAPI("DELETE /api/v1/admin/orgs/{id}/authz", s.handleAdminResetOrgAuthz)
	s.adminAPI("GET /api/v1/admin/users", s.handleAdminListUsers)
	s.adminAPI("POST /api/v1/admin/users", s.handleAdminCreateUser)
	s.adminAPI("PATCH /api/v1/admin/users/{id}", s.handleAdminUpdateUser)
	s.adminAPI("DELETE /api/v1/admin/users/{id}", s.handleAdminDeleteUser)
	s.adminAPI("POST /api/v1/admin/users/{id}/password-reset", s.handleAdminSendPasswordReset)
	s.adminAPI("GET /api/v1/admin/authz", s.handleAdminGetAuthz)
	s.adminAPI("PUT /api/v1/admin/authz", s.handleAdminSaveAuthz)
	s.adminAPI("GET /api/v1/admin/authz/revisions", s.handleAdminListAuthzRevisions)
	s.adminAPI("POST /api/v1/admin/authz/revisions/{id}/rollback", s.handleAdminRollbackAuthz)
	s.adminAPI("GET /api/v1/admin/audit", s.handleAdminListAudit)
	s.registerAdminMonitorRoutes()

	// 组织端只读角色权限说明（所有成员可查看，用于理解各角色能力；不可编辑）。
	s.api("GET /api/v1/org/roles", authz.PermMemberRead, s.handleGetOrgRoles)
}

func (s *Server) recordPlatformAudit(ctx context.Context, org *auth.OrgContext, action, targetType, targetID, summary string, meta map[string]any) {
	if org == nil || s.repo == nil {
		return
	}
	if err := s.repo.AppendPlatformAuditLog(ctx, domain.PlatformAuditLog{
		ActorUserID: org.UserID,
		ActorEmail:  org.Email,
		Action:      action,
		TargetType:  targetType,
		TargetID:    targetID,
		Summary:     summary,
		Metadata:    meta,
	}); err != nil {
		s.logger.WarnContext(ctx, "写入平台审计日志失败", "error", err, "action", action)
	}
}

func (s *Server) handleAdminOverview(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	overview, err := s.repo.GetAdminOverview(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, overview, reqID)
	return nil
}

func (s *Server) handleAdminListOrgs(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	items, err := s.repo.ListAdminOrgs(r.Context(), strings.TrimSpace(r.URL.Query().Get("q")), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleAdminGetOrg(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	item, err := s.repo.GetAdminOrg(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, item, reqID)
	return nil
}

// handleAdminCreateOrg 创建组织：可指定所有者邮箱，并记录平台审计。
// 所有者邮箱已注册时直接绑定为 owner；尚未注册时自动创建待激活账号（不设密码）并发送激活邮件，
// 由所有者本人在激活链接中设置密码，平台管理员全程不接触密码。
func (s *Server) handleAdminCreateOrg(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	var body domain.CreateAdminOrgInput
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	name, slug, fields := normalizeOrgNameSlug(body.Name, body.Slug)
	if len(fields) > 0 {
		return apperr.Validation("组织名称或标识不合法", fields)
	}
	body.Name = name
	body.Slug = slug
	body.Reason = strings.TrimSpace(body.Reason)
	body.OwnerEmail = strings.TrimSpace(body.OwnerEmail)
	if body.OwnerEmail != "" {
		ownerEmail, msg := normalizeAdminUserEmail(body.OwnerEmail)
		if msg != "" {
			return apperr.Validation("所有者邮箱格式无效", map[string]string{"owner_email": msg})
		}
		body.OwnerEmail = ownerEmail
	}
	body.CreatedBy = actor.UserID
	created, pendingOwner, err := s.repo.CreateAdminOrg(r.Context(), body)
	if err != nil {
		return err
	}
	meta := map[string]any{"name": created.Name, "slug": created.Slug}
	summary := fmt.Sprintf("平台管理员创建组织 %s（%s）", created.Name, created.Slug)
	if body.OwnerEmail != "" {
		meta["owner_email"] = body.OwnerEmail
		summary += "，所有者：" + body.OwnerEmail
	}
	mailSent := false
	if pendingOwner != nil {
		created.OwnerPendingActivation = true
		if rawToken, terr := s.authSvc.IssueActivationToken(r.Context(), pendingOwner.ID); terr == nil {
			if sendErr := s.sendActivationEmail(r.Context(), pendingOwner.Email, pendingOwner.DisplayName, rawToken); sendErr == nil {
				mailSent = true
			}
		} else {
			s.logger.WarnContext(r.Context(), "签发所有者账号激活令牌失败", "user_id", pendingOwner.ID, "error", terr)
		}
		meta["owner_account_created"] = true
		meta["owner_pending_activation"] = true
		meta["activation_mail_sent"] = mailSent
		summary += "（邮箱尚未注册，已自动创建待激活账号并发送激活邮件）"
	}
	if body.Reason != "" {
		meta["reason"] = body.Reason
		summary += "：" + body.Reason
	}
	s.recordPlatformAudit(r.Context(), actor, "org.create", "organization", created.ID, summary, meta)
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleAdminUpdateOrg(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	orgID := r.PathValue("id")
	var body domain.UpdateAdminOrgPatch
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Name == nil && body.Slug == nil && body.Status == nil &&
		body.MaxProjects == nil && body.DailyTokenLimit == nil && body.MaxActiveSandboxes == nil {
		return apperr.Validation("请至少提供组织名称、标识、状态或配额中的一项", map[string]string{"body": "无变更字段"})
	}
	reason := strings.TrimSpace(body.Reason)

	fields := map[string]string{}
	if body.Name != nil {
		*body.Name = strings.TrimSpace(*body.Name)
		if *body.Name == "" {
			fields["name"] = "必填"
		} else if utf8.RuneCountInString(*body.Name) > 80 {
			fields["name"] = "不能超过 80 个字符"
		}
	}
	if body.Slug != nil {
		*body.Slug = strings.TrimSpace(*body.Slug)
		if !orgSlugPattern.MatchString(*body.Slug) {
			fields["slug"] = "仅支持字母、数字与连字符，长度 2-40，且首尾必须为字母或数字"
		}
	}
	if body.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*body.Status))
		if st != "active" && st != "suspended" {
			fields["status"] = "仅支持 active / suspended"
		}
		if st == "suspended" && reason == "" {
			fields["reason"] = "停用组织必须填写原因"
		}
		*body.Status = st
	}
	if body.MaxProjects != nil && *body.MaxProjects < 0 {
		fields["max_projects"] = "不能小于 0"
	}
	if body.DailyTokenLimit != nil && *body.DailyTokenLimit < 0 {
		fields["daily_token_limit"] = "不能小于 0"
	}
	if body.MaxActiveSandboxes != nil && *body.MaxActiveSandboxes < 0 {
		fields["max_active_sandboxes"] = "不能小于 0"
	}
	if len(fields) > 0 {
		return apperr.Validation("组织信息校验失败", fields)
	}

	if body.Name != nil || body.Slug != nil {
		if err := s.repo.UpdateAdminOrgProfile(r.Context(), orgID, body.Name, body.Slug); err != nil {
			return err
		}
	}
	if body.MaxProjects != nil || body.DailyTokenLimit != nil || body.MaxActiveSandboxes != nil {
		if err := s.repo.UpdateAdminOrgQuotas(r.Context(), orgID, body.MaxProjects, body.DailyTokenLimit, body.MaxActiveSandboxes); err != nil {
			return err
		}
	}
	if body.Status != nil {
		if err := s.repo.UpdateOrgStatus(r.Context(), orgID, *body.Status, reason); err != nil {
			return err
		}
		if *body.Status == "suspended" {
			// 停用组织时立即断开该组织全部 SSE 长连接、驱逐内存预览路由并中止在途运行任务与沙箱。
			if s.bus != nil {
				s.bus.CloseOrg(orgID)
			}
			if s.preview != nil {
				s.preview.EvictOrg(orgID)
			}
			if s.worker != nil {
				s.worker.CleanupOrgRuntime(r.Context(), orgID, false)
			}
		}
	}
	updated, err := s.repo.GetAdminOrg(r.Context(), orgID)
	if err != nil {
		return err
	}
	meta := map[string]any{"reason": reason}
	if body.Name != nil {
		meta["name"] = updated.Name
	}
	if body.Slug != nil {
		meta["slug"] = updated.Slug
	}
	if body.Status != nil {
		meta["status"] = *body.Status
	}
	summary := fmt.Sprintf("平台管理员更新组织 %s（%s）", updated.Name, updated.Slug)
	if reason != "" {
		summary += "：" + reason
	}
	s.recordPlatformAudit(r.Context(), org, "org.update", "organization", orgID, summary, meta)
	writeJSON(w, http.StatusOK, updated, reqID)
	return nil
}

// handleAdminDeleteOrg 删除（软删除）组织：必须填写原因，且不允许删除当前登录会话所在组织以防管理员自锁。
func (s *Server) handleAdminDeleteOrg(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, _ string) error {
	orgID := r.PathValue("id")
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if reason == "" {
		return apperr.Validation("删除组织必须填写原因", map[string]string{"reason": "必填"})
	}
	current, err := s.repo.GetAdminOrg(r.Context(), orgID)
	if err != nil {
		return err
	}
	if orgID == actor.OrganizationID {
		return apperr.New(http.StatusUnprocessableEntity, "CANNOT_DELETE_ACTIVE_ORG", "不能删除当前登录会话所在的组织，请先切换到其他组织后再操作")
	}
	if err := s.repo.DeleteAdminOrg(r.Context(), orgID); err != nil {
		return err
	}
	// 删除组织后立即断开 SSE、驱逐内存预览路由，并销毁该组织的在途任务、沙箱、托管容器与工作目录。
	if s.bus != nil {
		s.bus.CloseOrg(orgID)
	}
	if s.preview != nil {
		s.preview.EvictOrg(orgID)
	}
	if s.worker != nil {
		s.worker.CleanupOrgRuntime(r.Context(), orgID, true)
	}
	s.recordPlatformAudit(r.Context(), actor, "org.delete", "organization", orgID,
		fmt.Sprintf("平台管理员删除组织 %s（%s）：%s", current.Name, current.Slug, reason),
		map[string]any{
			"reason": reason, "name": current.Name, "slug": current.Slug,
			"member_count": current.MemberCount, "project_count": current.ProjectCount,
		})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	items, err := s.repo.ListAdminUsers(r.Context(), strings.TrimSpace(r.URL.Query().Get("q")), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

// normalizeAdminUserEmail 规范化并校验平台管理端使用的邮箱。
func normalizeAdminUserEmail(raw string) (string, string) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" {
		return "", "必填"
	}
	if utf8.RuneCountInString(email) > 254 || strings.ContainsAny(email, " \t\r\n") || strings.Count(email, "@") != 1 {
		return "", "邮箱格式无效"
	}
	local, domainPart, _ := strings.Cut(email, "@")
	if local == "" || domainPart == "" || !strings.Contains(domainPart, ".") ||
		strings.HasPrefix(domainPart, ".") || strings.HasSuffix(domainPart, ".") {
		return "", "邮箱格式无效"
	}
	return email, ""
}

// handleAdminCreateUser 由系统管理员创建管理员账号：平台端只创建“非系统管理员 + 组织所有者”账号，
// 必须指定加入的团队组织，不接收平台角色与组织内角色（固定为空平台角色 + owner）。
// 系统管理员角色可在创建后通过账号调整单独授予，组织管理员与普通成员账号由组织所有者/管理员在组织端开户创建。
func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	var body struct {
		domain.CreateAdminUserInput
		// 以下两个字段仅为兼容旧请求体而解码，用于明确拒绝而非静默忽略。
		PlatformRole string `json:"platform_role"`
		OrgRole      string `json:"org_role"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	fields := map[string]string{}
	email, msg := normalizeAdminUserEmail(body.Email)
	if msg != "" {
		fields["email"] = msg
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" && email != "" {
		displayName, _, _ = strings.Cut(email, "@")
	}
	if utf8.RuneCountInString(displayName) > 80 {
		fields["display_name"] = "不能超过 80 个字符"
	}
	if strings.TrimSpace(body.PlatformRole) != "" {
		fields["platform_role"] = "平台端创建的账号固定为非系统管理员，如需系统管理员请在创建后单独授予"
	}
	if orgRole := strings.ToLower(strings.TrimSpace(body.OrgRole)); orgRole != "" && orgRole != domain.RoleOwner {
		fields["org_role"] = "平台端创建的账号固定为组织所有者（owner）"
	}
	orgID := strings.TrimSpace(body.OrganizationID)
	var targetOrg *domain.AdminOrg
	if orgID == "" {
		fields["organization_id"] = "必填"
	} else if _, err := uuid.Parse(orgID); err != nil {
		fields["organization_id"] = "不是合法的组织 ID"
	} else if target, err := s.repo.GetAdminOrg(r.Context(), orgID); err != nil {
		if appErr, ok := apperr.AsAppError(err); ok && appErr.HTTPStatus == http.StatusNotFound {
			fields["organization_id"] = "组织不存在或已删除"
		} else {
			return err
		}
	} else {
		targetOrg = target
	}
	if len(fields) > 0 {
		return apperr.Validation("管理员账号信息校验失败", fields)
	}
	body.Email = email
	body.DisplayName = displayName
	body.OrganizationID = orgID
	body.Reason = strings.TrimSpace(body.Reason)
	body.CreatedBy = actor.UserID

	created, err := s.repo.CreateAdminUser(r.Context(), domain.CreateAdminUserInput{
		Email:          body.Email,
		DisplayName:    body.DisplayName,
		OrganizationID: body.OrganizationID,
		Reason:         body.Reason,
		CreatedBy:      body.CreatedBy,
	})
	if err != nil {
		return err
	}
	mailSent := false
	if rawToken, terr := s.authSvc.IssueActivationToken(r.Context(), created.ID); terr == nil {
		if sendErr := s.sendActivationEmail(r.Context(), created.Email, created.DisplayName, rawToken); sendErr == nil {
			mailSent = true
		}
	} else {
		s.logger.WarnContext(r.Context(), "签发管理员账号激活令牌失败", "user_id", created.ID, "error", terr)
	}
	meta := map[string]any{
		"email": created.Email, "display_name": created.DisplayName, "pending_activation": true,
		"activation_mail_sent": mailSent, "organization_id": targetOrg.ID, "organization_name": targetOrg.Name, "org_role": domain.RoleOwner,
	}
	summary := fmt.Sprintf("平台管理员创建组织所有者账号 %s（%s），加入组织 %s（%s）",
		created.DisplayName, created.Email, targetOrg.Name, domain.RoleOwner)
	if body.Reason != "" {
		meta["reason"] = body.Reason
		summary += "：" + body.Reason
	}
	s.recordPlatformAudit(r.Context(), actor, "user.create", "user", created.ID, summary, meta)
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	userID := r.PathValue("id")
	var body domain.UpdateAdminUserPatch
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.PlatformRole == nil {
		return apperr.Validation("平台管理端仅支持调整平台角色；账号资料与密码请由账号本人在账号中心管理", map[string]string{"body": "缺少 platform_role"})
	}
	role := strings.ToLower(strings.TrimSpace(*body.PlatformRole))
	if role != "" && role != "system_admin" {
		return apperr.Validation("平台角色仅支持置空或 system_admin", map[string]string{"platform_role": "非法值"})
	}
	body.PlatformRole = &role
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		reason = "平台管理员调整系统管理员角色"
	}

	updated, err := s.repo.UpdateAdminUser(r.Context(), userID, domain.UpdateAdminUserInput{PlatformRole: body.PlatformRole})
	if err != nil {
		return err
	}

	roleChanged := body.PlatformRole != nil
	action := "user.update"
	summary := fmt.Sprintf("平台管理员更新管理员账号 %s（%s）", updated.DisplayName, updated.Email)
	if roleChanged {
		if *body.PlatformRole == "" {
			action = "user.platform_admin_revoke"
			summary = fmt.Sprintf("回收 %s 的系统管理员权限", updated.Email)
			if updated.ID == org.UserID {
				summary = fmt.Sprintf("系统管理员 %s 回收了自己的系统管理员权限", updated.Email)
			}
		} else {
			action = "user.platform_admin_grant"
			summary = fmt.Sprintf("授予 %s 系统管理员权限", updated.Email)
		}
	}
	meta := map[string]any{"reason": reason}
	if roleChanged {
		meta["platform_role"] = *body.PlatformRole
	}
	s.recordPlatformAudit(r.Context(), org, action, "user", userID, summary, meta)
	writeJSON(w, http.StatusOK, updated, reqID)
	return nil
}

// handleAdminSendPasswordReset 平台管理员为管理员账号发送一次性重置密码邮件（不直接设定密码，原因必填并写平台审计）。
func (s *Server) handleAdminSendPasswordReset(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	userID := r.PathValue("id")
	var body struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	reason := strings.TrimSpace(body.Reason)
	if reason == "" {
		return apperr.Validation("发送重置密码邮件必须填写原因", map[string]string{"reason": "必填"})
	}
	target, err := s.repo.GetAdminUser(r.Context(), userID)
	if err != nil {
		return err
	}
	if !target.AdminAccount {
		return apperr.New(http.StatusForbidden, "NOT_ADMIN_ACCOUNT", "系统管理员只能管理管理员账号，该用户是普通成员账号，请由账号本人通过登录页“忘记密码”找回")
	}
	rawToken, err := s.authSvc.IssuePasswordResetToken(r.Context(), userID)
	if err != nil {
		return fmt.Errorf("签发重置密码令牌失败: %w", err)
	}
	if err := s.sendPasswordResetEmail(r.Context(), target.Email, target.DisplayName, rawToken); err != nil {
		return apperr.New(http.StatusBadGateway, "MAIL_SEND_FAILED", "重置密码邮件发送失败，请稍后重试或检查邮件服务配置")
	}
	s.recordPlatformAudit(r.Context(), org, "user.password_reset_send", "user", userID,
		fmt.Sprintf("平台管理员向 %s（%s）发送重置密码邮件：%s", target.DisplayName, target.Email, reason),
		map[string]any{"reason": reason, "email": target.Email})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

// handleAdminDeleteUser 删除（软删除）管理员账号或无组织账号：必须填写原因；不允许删除当前会话用户，
// 且最后一名系统管理员、仍有其他成员组织的唯一所有者会受到保护；普通成员账号请由组织管理员删除。
func (s *Server) handleAdminDeleteUser(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, _ string) error {
	userID := r.PathValue("id")
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	if reason == "" {
		return apperr.Validation("删除用户必须填写原因", map[string]string{"reason": "必填"})
	}
	if userID == actor.UserID {
		return apperr.New(http.StatusUnprocessableEntity, "CANNOT_DELETE_SELF", "不能删除当前登录会话对应的用户")
	}
	deleted, err := s.repo.DeleteAdminUser(r.Context(), userID)
	if err != nil {
		return err
	}
	meta := map[string]any{
		"reason": reason, "email": deleted.Email, "display_name": deleted.DisplayName,
		"platform_role": deleted.PlatformRole, "org_count": deleted.OrgCount,
	}
	label := "管理员账号"
	if deleted.OrgCount == 0 && deleted.PlatformRole != "system_admin" {
		label = "无组织账号"
		meta["orgless"] = true
	}
	s.recordPlatformAudit(r.Context(), actor, "user.delete", "user", userID,
		fmt.Sprintf("平台管理员删除%s %s（%s）：%s", label, deleted.DisplayName, deleted.Email, reason), meta)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleAdminGetAuthz(w http.ResponseWriter, _ *http.Request, _ *auth.OrgContext, reqID string) error {
	writeJSON(w, http.StatusOK, s.authz.Matrix(), reqID)
	return nil
}

func (s *Server) handleAdminSaveAuthz(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Version int                 `json:"version"`
		Direct  map[string][]string `json:"direct"`
		Reason  string              `json:"reason"`
		Confirm bool                `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Direct == nil {
		return apperr.Validation("缺少权限矩阵数据", map[string]string{"direct": "必填"})
	}
	matrix, err := s.authz.SavePolicy(r.Context(), body.Version, body.Direct, org.UserID, org.Email, body.Reason, body.Confirm)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, matrix, reqID)
	return nil
}

func (s *Server) handleAdminListAuthzRevisions(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	items, err := s.authz.Revisions(r.Context(), 30)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleAdminRollbackAuthz(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	revisionID := r.PathValue("id")
	var body struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	matrix, err := s.authz.Rollback(r.Context(), revisionID, org.UserID, org.Email, body.Reason)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, matrix, reqID)
	return nil
}

func (s *Server) handleAdminListAudit(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	limit, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	items, err := s.repo.ListPlatformAuditLogs(r.Context(), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleAdminGetOrgAuthz(w http.ResponseWriter, r *http.Request, _ *auth.OrgContext, reqID string) error {
	orgID := r.PathValue("id")
	if _, err := s.repo.GetAdminOrg(r.Context(), orgID); err != nil {
		return err
	}
	matrix, custom := s.authz.MatrixForOrg(orgID)
	writeJSON(w, http.StatusOK, map[string]any{
		"matrix":   matrix,
		"override": custom,
	}, reqID)
	return nil
}

func (s *Server) handleAdminSaveOrgAuthz(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	orgID := r.PathValue("id")
	if _, err := s.repo.GetAdminOrg(r.Context(), orgID); err != nil {
		return err
	}
	var body struct {
		Direct  map[string][]string `json:"direct"`
		Reason  string              `json:"reason"`
		Confirm bool                `json:"confirm"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if body.Direct == nil {
		return apperr.Validation("缺少权限矩阵数据", map[string]string{"direct": "必填"})
	}
	matrix, err := s.authz.SaveOrgPolicy(r.Context(), orgID, body.Direct, actor.UserID, actor.Email, body.Reason, body.Confirm)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"matrix": matrix, "override": true}, reqID)
	return nil
}

func (s *Server) handleAdminResetOrgAuthz(w http.ResponseWriter, r *http.Request, actor *auth.OrgContext, reqID string) error {
	orgID := r.PathValue("id")
	if _, err := s.repo.GetAdminOrg(r.Context(), orgID); err != nil {
		return err
	}
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	matrix, err := s.authz.DeleteOrgPolicy(r.Context(), orgID, actor.UserID, actor.Email, reason)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"matrix": matrix, "override": false}, reqID)
	return nil
}

func (s *Server) handleGetOrgRoles(w http.ResponseWriter, _ *http.Request, org *auth.OrgContext, reqID string) error {
	m, custom := s.authz.MatrixForOrg(org.OrganizationID)
	writeJSON(w, http.StatusOK, map[string]any{
		"roles":           m.Roles,
		"permissions":     m.Permissions,
		"permission_tree": m.PermissionTree,
		"effective":       m.Effective,
		"version":         m.Version,
		"custom_policy":   custom,
	}, reqID)
	return nil
}
