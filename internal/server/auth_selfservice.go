package server

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/crypto"
	"pine/internal/mail"
)

// accountLink 生成激活/重置密码的前端链接（指向统一的重置密码页）。
func (s *Server) accountLink(rawToken string) string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	return base + "/reset-password?token=" + url.QueryEscape(rawToken)
}

// sendAccountMail 通过已配置的邮件发送器发送事务邮件；未配置 SMTP 时由日志发送器输出链接。
func (s *Server) sendAccountMail(ctx context.Context, to, subject, text string) error {
	if s.mailer == nil {
		s.mailer = mail.NewLogSender(s.logger)
	}
	return s.mailer.Send(ctx, mail.Message{To: to, Subject: subject, Text: text})
}

// sendActivationEmail 发送账号激活邮件，引导账号本人设置密码（管理员全程不接触密码）。
func (s *Server) sendActivationEmail(ctx context.Context, to, displayName, rawToken string) error {
	link := s.accountLink(rawToken)
	name := displayName
	if name == "" {
		name = to
	}
	text := fmt.Sprintf("你好，%s：\n\n"+
		"你的账号已开通，请点击以下链接设置登录密码（7 天内有效，仅可使用一次）：\n%s\n\n"+
		"密码仅由你本人设置与保管，组织管理员和平台管理员都无法查看或代改。如果这不是你预期的操作，请忽略本邮件。\n", name, link)
	if err := s.sendAccountMail(ctx, to, "【平台】请设置你的账号密码", text); err != nil {
		s.logger.WarnContext(ctx, "发送账号激活邮件失败", "to", to, "error", err)
		return err
	}
	return nil
}

// sendOrgInvitationEmail 向已有平台账号发送组织加入邀请邮件，需本人在账号管理页确认接受后才生效。
func (s *Server) sendOrgInvitationEmail(ctx context.Context, to, orgName, role string) error {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicBaseURL), "/")
	if base == "" {
		base = "http://localhost:8080"
	}
	roleLabel := "成员"
	if role == "admin" {
		roleLabel = "管理员"
	}
	text := fmt.Sprintf("你好：\n\n"+
		"组织「%s」邀请你作为%s加入。请登录平台前往账号管理页面查看并确认是否接受该邀请（7 天内有效）：\n%s/account\n\n"+
		"在您本人主动接受邀请之前，您的账号不会被加入该组织。如非预期操作请直接忽略或拒绝。\n", orgName, roleLabel, base)
	if err := s.sendAccountMail(ctx, to, fmt.Sprintf("【平台】组织「%s」邀请你加入", orgName), text); err != nil {
		s.logger.WarnContext(ctx, "发送组织加入邀请邮件失败", "to", to, "error", err)
		return err
	}
	return nil
}

// sendPasswordResetEmail 发送密码重置邮件（30 分钟内有效，仅可使用一次）。
func (s *Server) sendPasswordResetEmail(ctx context.Context, to, displayName, rawToken string) error {
	link := s.accountLink(rawToken)
	name := displayName
	if name == "" {
		name = to
	}
	text := fmt.Sprintf("你好，%s：\n\n"+
		"我们收到了重置账号密码的请求，请点击以下链接设置新密码（30 分钟内有效，仅可使用一次）：\n%s\n\n"+
		"设置成功后，该账号的全部登录会话将被吊销。如果这不是你本人的操作，请忽略本邮件，你的密码不会改变。\n", name, link)
	if err := s.sendAccountMail(ctx, to, "【平台】重置你的账号密码", text); err != nil {
		s.logger.WarnContext(ctx, "发送密码重置邮件失败", "to", to, "error", err)
		return err
	}
	return nil
}

// handleForgotPassword 处理“忘记密码”：无论邮箱是否存在都返回统一成功响应，避免账号枚举；命中账号时发送重置邮件。
func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request, reqID string) error {
	var body struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || !strings.Contains(email, "@") {
		return apperr.Validation("请输入有效的邮箱地址", map[string]string{"email": "邮箱格式无效"})
	}
	raw, displayName, err := s.authSvc.RequestPasswordReset(r.Context(), email, clientIP(r))
	if err != nil {
		if appErr, ok := apperr.AsAppError(err); ok && appErr.HTTPStatus == http.StatusTooManyRequests {
			return err
		}
		if appErr, ok := apperr.AsAppError(err); !ok || appErr.HTTPStatus != http.StatusNotFound {
			s.logger.WarnContext(r.Context(), "处理密码找回请求失败", "error", err)
		}
	} else {
		// 邮件发送失败不向调用方暴露账号存在与否（底层 sendPasswordResetEmail 已写告警日志）。
		_ = s.sendPasswordResetEmail(r.Context(), email, displayName, raw)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

// handleResetPassword 使用激活/密码重置令牌设置新密码（账号本人操作，令牌一次性有效）。
func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request, reqID string) error {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if err := s.authSvc.ResetPassword(r.Context(), body.Token, body.Password); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

// handleChangePassword 由当前登录账号本人修改密码，需校验当前密码；成功后仅保留当前会话。
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	var keep []byte
	if raw := auth.SessionTokenFromRequest(r); raw != "" {
		keep = crypto.HashToken(raw)
	}
	if err := s.authSvc.ChangePassword(r.Context(), org.UserID, body.CurrentPassword, body.NewPassword, keep); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

// handleUpdateProfile 由当前登录账号本人修改显示名或登录邮箱（修改邮箱需校验当前密码）。
func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		DisplayName     *string `json:"display_name"`
		Email           *string `json:"email"`
		CurrentPassword string  `json:"current_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	email, displayName, err := s.authSvc.UpdateProfile(r.Context(), org.UserID, auth.ProfilePatch{
		DisplayName: body.DisplayName, Email: body.Email, CurrentPassword: body.CurrentPassword,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": org.UserID, "email": email, "display_name": displayName,
	}, reqID)
	return nil
}
