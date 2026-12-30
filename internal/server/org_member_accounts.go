package server

import (
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/domain"
)

// handleCreateOrgMemberAccount 由组织所有者或管理员（需 member:account 权限）按邮箱为本组织新增成员，
// 开户时可分配组织角色（admin 或 member，默认 member），权限随角色由权限矩阵自动生效。
// 领域不变量：所有者可添加管理员或成员，管理员仅可添加成员。
// 若邮箱尚未注册，创建全局账号（初始无密码、待激活）并发送激活邮件由本人设置密码；
// 若邮箱已注册但尚未加入本组织，直接建立本组织成员关系（不重复开户）。
func (s *Server) handleCreateOrgMemberAccount(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Role        string `json:"role"`
		Reason      string `json:"reason"`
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
	role := strings.ToLower(strings.TrimSpace(body.Role))
	if role == "" {
		role = domain.RoleMember
	}
	if role != domain.RoleAdmin && role != domain.RoleMember {
		fields["role"] = "仅支持 admin / member"
	}
	if len(fields) > 0 {
		return apperr.Validation("成员开户信息校验失败", fields)
	}
	if !domain.CanCreateMemberRole(org.Role, role) {
		return apperr.Forbidden("当前角色仅可添加普通成员，仅组织所有者可直接添加管理员")
	}
	reason := strings.TrimSpace(body.Reason)
	created, err := s.repo.CreateOrgMemberAccount(r.Context(), domain.CreateOrgMemberAccountInput{
		OrganizationID: org.OrganizationID,
		Email:          email,
		DisplayName:    displayName,
		Role:           role,
		Reason:         reason,
		CreatedBy:      org.UserID,
	})
	if err != nil {
		return err
	}
	mailSent := false
	if created.InvitationPending {
		if sendErr := s.sendOrgInvitationEmail(r.Context(), created.Email, org.OrgName, created.Role); sendErr == nil {
			mailSent = true
		}
	} else if created.PendingActivation {
		if rawToken, terr := s.authSvc.IssueActivationToken(r.Context(), created.UserID); terr == nil {
			if sendErr := s.sendActivationEmail(r.Context(), created.Email, created.DisplayName, rawToken); sendErr == nil {
				mailSent = true
			}
		} else {
			s.logger.WarnContext(r.Context(), "签发激活令牌失败", "user_id", created.UserID, "error", terr)
		}
	}
	roleName := "成员"
	if created.Role == domain.RoleAdmin {
		roleName = "管理员"
	}
	auditAction := "member.account_create"
	resourceID := created.UserID
	summary := fmt.Sprintf("将 %s（%s）作为%s加入组织", created.DisplayName, created.Email, roleName)
	meta := map[string]any{"email": created.Email, "role": created.Role, "pending_activation": created.PendingActivation}
	if created.InvitationPending {
		auditAction = "member.invitation_create"
		resourceID = created.Email
		summary = fmt.Sprintf("向已有账号 %s 发送作为%s加入组织的邀请", created.Email, roleName)
		meta["invitation_pending"] = true
		meta["invitation_mail_sent"] = mailSent
	} else if created.PendingActivation {
		summary = fmt.Sprintf("为 %s（%s）开户并作为%s加入组织（待激活）", created.DisplayName, created.Email, roleName)
		meta["activation_mail_sent"] = mailSent
	}
	if reason != "" {
		meta["reason"] = reason
		summary += "：" + reason
	}
	s.recordAudit(r.Context(), org, auditAction, "organization_member", resourceID, summary, meta)
	writeJSON(w, http.StatusCreated, created, reqID)
	return nil
}

// handleListMyInvitations 返回当前登录账号待确认加入的组织邀请列表。
func (s *Server) handleListMyInvitations(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListUserPendingInvitations(r.Context(), org.Email)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

// handleAcceptOrgInvitation 由受邀账号本人确认接受邀请并正式加入目标组织。
func (s *Server) handleAcceptOrgInvitation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	code := strings.TrimSpace(r.PathValue("code"))
	if code == "" {
		return apperr.BadRequest("INVALID_INVITE_CODE", "邀请码不能为空")
	}
	inv, err := s.repo.AcceptOrgInvitation(r.Context(), org.UserID, org.Email, code)
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), &auth.OrgContext{
		UserID:         org.UserID,
		Email:          org.Email,
		OrganizationID: inv.OrganizationID,
		Role:           inv.Role,
	}, "member.invitation_accept", "organization_member", org.UserID,
		fmt.Sprintf("成员 %s（%s）接受邀请并作为 %s 加入组织", org.DisplayName, org.Email, inv.Role),
		map[string]any{"role": inv.Role})
	writeJSON(w, http.StatusOK, inv, reqID)
	return nil
}

// handleDeclineOrgInvitation 由受邀账号本人拒绝组织加入邀请。
func (s *Server) handleDeclineOrgInvitation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	code := strings.TrimSpace(r.PathValue("code"))
	if code == "" {
		return apperr.BadRequest("INVALID_INVITE_CODE", "邀请码不能为空")
	}
	if err := s.repo.DeclineOrgInvitation(r.Context(), org.Email, code); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

// handleResendOrgMemberActivation 为仍处于待激活状态的成员重新签发并发送激活邮件（需 member:account 权限）。
func (s *Server) handleResendOrgMemberActivation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	targetUserID := r.PathValue("userId")
	members, err := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	var target *auth.OrgMember
	for i := range members {
		if members[i].UserID == targetUserID {
			target = &members[i]
			break
		}
	}
	if target == nil {
		return apperr.NotFound("组织成员不存在")
	}
	if !target.PendingActivation {
		return apperr.New(http.StatusUnprocessableEntity, "ALREADY_ACTIVATED", "该成员已完成激活，无需重新发送激活邮件")
	}
	rawToken, err := s.authSvc.IssueActivationToken(r.Context(), target.UserID)
	if err != nil {
		return fmt.Errorf("签发激活令牌失败: %w", err)
	}
	if err := s.sendActivationEmail(r.Context(), target.Email, target.DisplayName, rawToken); err != nil {
		return apperr.New(http.StatusBadGateway, "MAIL_SEND_FAILED", "激活邮件发送失败，请稍后重试或联系平台管理员检查邮件服务配置")
	}
	s.recordAudit(r.Context(), org, "member.activation_resend", "organization_member", target.UserID,
		fmt.Sprintf("重新发送成员 %s（%s）的激活邮件", target.DisplayName, target.Email),
		map[string]any{"email": target.Email})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}
