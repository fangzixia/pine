package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/auth"
	"matrix/internal/authz"
	"matrix/internal/domain"
	"matrix/internal/gitops"
	"matrix/internal/llm"
	"matrix/internal/mcp"
	"matrix/internal/sandbox/docker"
	"matrix/internal/storage"
)

func (s *Server) registerProjectGovernanceAndPRRoutes() {
	// P1.5 项目级长期记忆与设计规范资产
	s.api("GET /api/v1/projects/{id}/memories", authz.PermProjectRead, s.handleListProjectMemories)
	s.api("POST /api/v1/projects/{id}/memories", authz.PermProjectWrite, s.handleCreateProjectMemory)
	s.api("PATCH /api/v1/projects/{id}/memories/{memId}", authz.PermProjectWrite, s.handleUpdateProjectMemory)
	s.api("DELETE /api/v1/projects/{id}/memories/{memId}", authz.PermProjectWrite, s.handleDeleteProjectMemory)

	// P1.6 生产托管：自定义域名、线上运行日志与 AI 一键诊断
	s.api("GET /api/v1/projects/{id}/domains", authz.PermProjectRead, s.handleListProjectDomains)
	s.api("POST /api/v1/projects/{id}/domains", authz.PermProjectManage, s.handleCreateProjectDomain)
	s.api("DELETE /api/v1/projects/{id}/domains/{domainId}", authz.PermProjectManage, s.handleDeleteProjectDomain)
	s.api("POST /api/v1/projects/{id}/domains/{domainId}/verify", authz.PermProjectManage, s.handleVerifyProjectDomain)
	s.api("GET /api/v1/projects/{id}/runtime-logs", authz.PermProjectRead, s.handleGetRuntimeLogs)
	s.api("POST /api/v1/projects/{id}/diagnose", authz.PermProjectWrite, s.handleDiagnoseRuntimeError)

	// P1.7 团队成员邀请、多组织切换、角色管理与审计日志
	s.authOnly("GET /api/v1/auth/orgs", s.handleListUserOrgs)
	s.authOnly("POST /api/v1/auth/switch-org", s.handleSwitchOrg)
	s.api("GET /api/v1/org/invitations", authz.PermMemberInvite, s.handleListOrgInvitations)
	s.api("POST /api/v1/org/invitations", authz.PermMemberInvite, s.handleCreateOrgInvitation)
	s.authOnly("POST /api/v1/org/invitations/accept", s.handleAcceptOrgInvitation)
	s.api("DELETE /api/v1/org/invitations/{id}", authz.PermMemberInvite, s.handleRevokeOrgInvitation)
	// 高风险需求技术复核（管理员执行；未复核前禁止验收通过与上线发布）
	s.api("POST /api/v1/requirements/{id}/tech-review", authz.PermRequirementReview, s.handleTechReviewRequirement)
	s.api("GET /api/v1/requirements/{id}/tech-review", authz.PermProjectRead, s.handleGetTechReviewStatus)
	s.api("PATCH /api/v1/org/members/{userId}/role", authz.PermMemberManage, s.handleUpdateMemberRole)
	s.api("DELETE /api/v1/org/members/{userId}", authz.PermMemberManage, s.handleRemoveOrgMember)
	// 组织管理员（owner/admin）在本组织内创建与管理普通成员账号（不能创建或管理管理员账号）。
	// 组织管理员为未注册邮箱开户并建立成员关系（账号待激活，密码由本人设置），以及重发激活邮件。
	s.api("POST /api/v1/org/members", authz.PermMemberAccount, s.handleCreateOrgMemberAccount)
	s.api("POST /api/v1/org/members/{userId}/activation", authz.PermMemberAccount, s.handleResendOrgMemberActivation)
	s.api("GET /api/v1/org/audit-logs", authz.PermAuditRead, s.handleListAuditLogs)

	// P1.8 Git PR 闭环与一键源码导出
	s.api("POST /api/v1/requirements/{id}/pr", authz.PermProjectWrite, s.handleCreateRequirementPR)
	s.api("POST /api/v1/requirements/{id}/pr/merge", authz.PermProjectDeploy, s.handleMergeRequirementPR)
	s.api("GET /api/v1/projects/{id}/export.zip", authz.PermProjectManage, s.handleExportProjectZip)

	// P2.9 MCP 外部工具与数据源连接 & 门禁截图产物访问
	s.api("GET /api/v1/mcp-servers", authz.PermProjectRead, s.handleListMCPServers)
	s.api("POST /api/v1/mcp-servers", authz.PermOrgManage, s.handleCreateMCPServer)
	s.api("POST /api/v1/mcp-servers/{id}/discover", authz.PermOrgManage, s.handleDiscoverMCPServer)
	s.api("DELETE /api/v1/mcp-servers/{id}", authz.PermOrgManage, s.handleDeleteMCPServer)
	s.api("GET /api/v1/artifacts/file/{name}", authz.PermProjectRead, s.handleServeArtifactFile)
}

func (s *Server) handleServeArtifactFile(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	name := filepath.Base(strings.TrimSpace(r.PathValue("name")))
	if name == "" || name == "." || name == ".." {
		return apperr.NotFound("验收产物不存在")
	}
	// 租户隔离：必须存在归属于当前组织的产物记录，且仅允许读取持久化产物目录 artifacts/<orgID>/ 下的文件。
	art, err := s.repo.GetAcceptanceArtifact(r.Context(), org.OrganizationID, name)
	if err != nil {
		return apperr.NotFound("验收产物不存在")
	}
	baseName := filepath.Base(strings.TrimSpace(art.StoragePath))
	if baseName == "" || baseName == "." || baseName == ".." {
		return apperr.NotFound("验收产物不存在")
	}
	root, dirErr := storage.ArtifactDir(org.OrganizationID)
	if dirErr != nil {
		return apperr.NotFound("验收产物不存在")
	}
	fullPath := filepath.Join(root, baseName)
	if rel, rerr := filepath.Rel(root, fullPath); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return apperr.NotFound("验收产物不存在")
	}
	if st, serr := os.Stat(fullPath); serr != nil || st.IsDir() {
		return apperr.NotFound("验收产物不存在")
	}
	http.ServeFile(w, r, fullPath)
	return nil
}

func (s *Server) recordAudit(ctx context.Context, org *auth.OrgContext, action, resourceType, resourceID, summary string, meta map[string]any) {
	if org == nil || s.repo == nil {
		return
	}
	_, _ = s.repo.AppendAuditLog(ctx, domain.AuditLog{
		OrganizationID: org.OrganizationID,
		ActorUserID:    org.UserID,
		ActorEmail:     org.Email,
		Action:         action,
		ResourceType:   resourceType,
		ResourceID:     resourceID,
		Summary:        summary,
		Metadata:       meta,
	})
}

// --- P1.5 项目长期记忆与设计规范 ---

func (s *Server) handleListProjectMemories(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListProjectMemories(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateProjectMemory(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	var body struct {
		Category string `json:"category"`
		Title    string `json:"title"`
		Content  string `json:"content"`
		Pinned   *bool  `json:"pinned"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Title) == "" || strings.TrimSpace(body.Content) == "" {
		return apperr.Validation("标题与规范内容不能为空", map[string]string{"title": "必填"})
	}
	pinned := true
	if body.Pinned != nil {
		pinned = *body.Pinned
	}
	mem, err := s.repo.CreateProjectMemory(r.Context(), domain.ProjectMemory{
		OrganizationID: org.OrganizationID,
		ProjectID:      projID,
		Category:       strings.TrimSpace(body.Category),
		Title:          strings.TrimSpace(body.Title),
		Content:        strings.TrimSpace(body.Content),
		Pinned:         pinned,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, mem, reqID)
	return nil
}

func (s *Server) handleUpdateProjectMemory(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Title    string `json:"title"`
		Content  string `json:"content"`
		Category string `json:"category"`
		Pinned   bool   `json:"pinned"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	mem, err := s.repo.UpdateProjectMemory(r.Context(), org.OrganizationID, r.PathValue("memId"), body.Title, body.Content, body.Category, body.Pinned)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, mem, reqID)
	return nil
}

func (s *Server) handleDeleteProjectMemory(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.DeleteProjectMemory(r.Context(), org.OrganizationID, r.PathValue("memId")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- P1.6 生产域名、运行日志与 AI 诊断 ---

func (s *Server) handleListProjectDomains(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListProjectDomains(r.Context(), org.OrganizationID, r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateProjectDomain(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	if _, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID); err != nil {
		return err
	}
	var body struct {
		Hostname       string `json:"hostname"`
		EnvironmentID  string `json:"environment_id"`
		TLSMode        string `json:"tls_mode"`
		TargetUpstream string `json:"target_upstream"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	host := strings.ToLower(strings.TrimSpace(body.Hostname))
	if host == "" || !strings.Contains(host, ".") {
		return apperr.Validation("请输入合法的域名（例如 app.example.com）", map[string]string{"hostname": "格式无效"})
	}
	upstream := strings.TrimSpace(body.TargetUpstream)
	if upstream == "" {
		upstream = "127.0.0.1:8080"
	}
	tokenRaw := make([]byte, 12)
	_, _ = rand.Read(tokenRaw)
	verifyToken := fmt.Sprintf("matrix-verify=%x", tokenRaw)
	dom, err := s.repo.CreateProjectDomain(r.Context(), domain.ProjectDomain{
		OrganizationID:    org.OrganizationID,
		ProjectID:         projID,
		EnvironmentID:     body.EnvironmentID,
		Hostname:          host,
		TLSMode:           body.TLSMode,
		Status:            "pending_dns",
		TargetUpstream:    upstream,
		VerificationToken: verifyToken,
	})
	if err != nil {
		return err
	}
	caddySnippet := fmt.Sprintf("%s {\n    reverse_proxy %s\n}\n", dom.Hostname, dom.TargetUpstream)
	// 未完成归属验证前不推送边缘路由，避免任意用户把他人域名或内网上游接入平台。
	s.recordAudit(r.Context(), org, "domain.create", "project_domain", dom.ID, "绑定自定义域名 "+dom.Hostname, map[string]any{"caddy_synced": false, "pending_verification": true})
	cnameTarget := strings.TrimSpace(os.Getenv("MATRIX_DOMAIN_CNAME_TARGET"))
	if cnameTarget == "" {
		cnameTarget = "cname.matrix-platform.example"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"domain":        dom,
		"caddy_snippet": caddySnippet,
		"caddy_synced":  false,
		"dns_instructions": map[string]any{
			"verify_txt_name":  "_matrix-verify." + dom.Hostname,
			"verify_txt_value": dom.VerificationToken,
			"cname_name":       dom.Hostname,
			"cname_target":     cnameTarget,
			"steps":            "1) 添加上述 TXT 记录完成域名归属验证；2) 添加 CNAME 记录指向平台接入域名；3) 调用验证接口，通过后自动签发 HTTPS 并生效。",
		},
		"verification_endpoint": "/api/v1/projects/" + projID + "/domains/" + dom.ID + "/verify",
	}, reqID)
	return nil
}

// handleVerifyProjectDomain 校验域名归属（DNS TXT 记录），通过后激活域名并推送 Caddy 自动 HTTPS 路由。
func (s *Server) handleVerifyProjectDomain(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	domainID := r.PathValue("domainId")
	items, err := s.repo.ListProjectDomains(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	var target *domain.ProjectDomain
	for i := range items {
		if items[i].ID == domainID {
			target = &items[i]
			break
		}
	}
	if target == nil {
		return apperr.NotFound("域名绑定不存在")
	}
	lookupName := "_matrix-verify." + target.Hostname
	lookupCtx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	txts, lerr := net.DefaultResolver.LookupTXT(lookupCtx, lookupName)
	if lerr != nil {
		return apperr.New(http.StatusBadRequest, "DOMAIN_VERIFY_FAILED", fmt.Sprintf("未查询到域名验证记录 %s 的 TXT，请确认 DNS 已生效后重试：%v", lookupName, lerr))
	}
	verified := slices.Contains(txts, target.VerificationToken)
	if !verified {
		for _, txt := range txts {
			if strings.TrimSpace(txt) == target.VerificationToken {
				verified = true
				break
			}
		}
	}
	if !verified {
		return apperr.New(http.StatusBadRequest, "DOMAIN_TXT_MISMATCH", fmt.Sprintf("域名 %s 的 TXT 记录 %s 尚未匹配预期验证值，请等待 DNS 解析生效后重试", lookupName, target.VerificationToken))
	}
	if err := s.repo.MarkProjectDomainVerified(r.Context(), org.OrganizationID, domainID); err != nil {
		return err
	}
	caddySynced := syncRouteToCaddyAdmin(r.Context(), target.Hostname, target.TargetUpstream)
	s.recordAudit(r.Context(), org, "domain.verify", "project_domain", domainID, "域名归属验证通过并激活 "+target.Hostname, map[string]any{"caddy_synced": caddySynced})
	writeJSON(w, http.StatusOK, map[string]any{
		"domain_id":     domainID,
		"status":        "active",
		"verified":      true,
		"caddy_synced":  caddySynced,
		"dns_txt_name":  lookupName,
		"dns_txt_value": target.VerificationToken,
		"caddy_snippet": fmt.Sprintf("%s {\n    reverse_proxy %s\n}\n", target.Hostname, target.TargetUpstream),
	}, reqID)
	return nil
}

// removeRouteFromCaddyAdmin 删除自定义域名时同步撤销 Caddy Admin API 中按 @id 注册的反向代理路由，避免残留路由继续引流。
func removeRouteFromCaddyAdmin(ctx context.Context, hostname string) bool {
	adminURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MATRIX_CADDY_ADMIN_URL")), "/")
	if adminURL == "" {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, adminURL+"/id/mx-domain-"+hostname, nil)
	if err != nil {
		return false
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 300
}

// syncRouteToCaddyAdmin 若配置了 MATRIX_CADDY_ADMIN_URL（如 http://127.0.0.1:2019），自动通过 Caddy Admin API 热更新反代与自动 HTTPS 路由。
func syncRouteToCaddyAdmin(ctx context.Context, hostname, upstream string) bool {
	adminURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MATRIX_CADDY_ADMIN_URL")), "/")
	if adminURL == "" {
		return false
	}
	route := map[string]any{
		"@id":   "mx-domain-" + hostname,
		"match": []map[string]any{{"host": []string{hostname}}},
		"handle": []map[string]any{
			{
				"handler":   "reverse_proxy",
				"upstreams": []map[string]any{{"dial": upstream}},
			},
		},
	}
	raw, _ := json.Marshal(route)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, adminURL+"/config/apps/http/servers/srv0/routes", bytes.NewReader(raw))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode < 300
}

func (s *Server) handleDeleteProjectDomain(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	projID := r.PathValue("id")
	domainID := r.PathValue("domainId")
	hostname := ""
	if items, lerr := s.repo.ListProjectDomains(r.Context(), org.OrganizationID, projID); lerr == nil {
		for _, item := range items {
			if item.ID == domainID {
				hostname = item.Hostname
				break
			}
		}
	}
	if err := s.repo.DeleteProjectDomain(r.Context(), org.OrganizationID, domainID); err != nil {
		return err
	}
	// 删除域名后同步撤销边缘反向代理路由，避免残留路由继续把流量引向旧上游或内网地址。
	routeRemoved := false
	if hostname != "" {
		routeRemoved = removeRouteFromCaddyAdmin(r.Context(), hostname)
	}
	s.recordAudit(r.Context(), org, "domain.delete", "project_domain", domainID, "解绑自定义域名 "+hostname, map[string]any{"hostname": hostname, "caddy_route_removed": routeRemoved})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleGetRuntimeLogs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	containerName := fmt.Sprintf("mx-%s-production", strings.ToLower(strings.TrimSpace(det.Project.Slug)))
	var logsText string
	source := "docker_sdk"
	if out, err := docker.TailContainerLogs(r.Context(), containerName, "120"); err == nil {
		logsText = out
	} else {
		source = "deployment_history"
		var sb strings.Builder
		fmt.Fprintf(&sb, "当前未检测到运行中的本地容器 %s，以下为最近一次部署日志摘要：\n", containerName)
		if len(det.Deployments) > 0 && det.Deployments[0].JobID != "" {
			if _, jlogs, jerr := s.repo.GetJobWithLogs(r.Context(), org.OrganizationID, det.Deployments[0].JobID, 0); jerr == nil {
				for _, l := range jlogs {
					fmt.Fprintf(&sb, "[%s] %s\n", l.Kind, l.Text)
				}
			}
		} else {
			sb.WriteString("暂无已发布记录。\n")
		}
		logsText = sb.String()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"container": containerName,
		"source":    source,
		"logs":      logsText,
	}, reqID)
	return nil
}

func (s *Server) handleDiagnoseRuntimeError(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	var body struct {
		ErrorLog          string `json:"error_log"`
		CreateRequirement bool   `json:"create_requirement"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	errLog := strings.TrimSpace(body.ErrorLog)
	if errLog == "" {
		return apperr.Validation("请提供需要诊断的线上报错日志", map[string]string{"error_log": "必填"})
	}

	diagnosis := fmt.Sprintf("【初步诊断结论】\n项目「%s」捕获到线上异常：\n- 关键错误片段：%s\n- 建议排查方向：检查环境变量注入、接口超时或空指针边界条件，并在沙箱中补充对应回归测试。", det.Project.Name, errLog[:min(len(errLog), 300)])
	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	if s.gateway != nil && llmReq.ProviderType != "" && llmReq.ProviderType != "mock" {
		llmReq.Messages = []llm.Message{
			{Role: "system", Content: "你是线上故障诊断专家，请用简明中文给出：1）可能根因 2）业务影响 3）推荐修复方案。"},
			{Role: "user", Content: fmt.Sprintf("项目：%s\n技术栈：%s\n报错日志：\n%s", det.Project.Name, strings.Join(det.Project.TechStack, ", "), errLog)},
		}
		if res, cerr := s.gateway.Chat(r.Context(), llmReq); cerr == nil && strings.TrimSpace(res.Content) != "" {
			diagnosis = strings.TrimSpace(res.Content)
		}
	}

	var createdReq *domain.Requirement
	if body.CreateRequirement {
		reqObj, _, rerr := s.repo.CreateRequirement(r.Context(), domain.Requirement{
			OrganizationID: org.OrganizationID,
			ProjectID:      projID,
			Title:          "线上故障自动修复：" + time.Now().Format("01-02 15:04"),
			Description:    fmt.Sprintf("【线上报错日志】\n%s\n\n【AI 诊断结论】\n%s", errLog, diagnosis),
			Priority:       "high",
		}, []string{"复现并消除线上报错", "补充回归测试防止复发"}, false)
		if rerr == nil {
			createdReq = &reqObj
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"diagnosis":   diagnosis,
		"requirement": createdReq,
	}, reqID)
	return nil
}

// --- P1.7 团队成员、邀请、组织切换与审计日志 ---

func (s *Server) handleListUserOrgs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	orgs, err := s.repo.ListUserOrgs(r.Context(), org.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, orgs, reqID)
	return nil
}

func (s *Server) handleSwitchOrg(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		OrganizationID string `json:"organization_id"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	c, err := r.Cookie(auth.SessionCookieName)
	if err != nil || c.Value == "" {
		return apperr.Unauthorized("缺少有效会话 Cookie")
	}
	if err := s.authSvc.SwitchOrg(r.Context(), c.Value, body.OrganizationID); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "organization_id": body.OrganizationID}, reqID)
	return nil
}

func (s *Server) handleListOrgInvitations(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListOrgInvitations(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateOrgInvitation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	email := strings.ToLower(strings.TrimSpace(body.Email))
	if email == "" || !strings.Contains(email, "@") {
		return apperr.Validation("请输入有效的受邀人邮箱", map[string]string{"email": "格式无效"})
	}
	role := strings.ToLower(strings.TrimSpace(body.Role))
	if role != "admin" && role != "member" {
		role = "member"
	}
	// 领域不变量：管理员只能邀请 member，只有所有者可邀请 admin。
	if !domain.CanInviteRole(org.Role, role) {
		return apperr.Forbidden("当前角色无权邀请该角色成员")
	}
	raw := make([]byte, 12)
	_, _ = rand.Read(raw)
	code := "INV-" + strings.ToUpper(base64.RawURLEncoding.EncodeToString(raw))

	inv, err := s.repo.CreateOrgInvitation(r.Context(), domain.OrgInvitation{
		OrganizationID: org.OrganizationID,
		Email:          email,
		Role:           role,
		InviteCode:     code,
		InvitedBy:      org.Email,
		ExpiresAt:      time.Now().Add(7 * 24 * time.Hour),
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "member.invite", "org_invitation", inv.ID, fmt.Sprintf("邀请 %s 加入组织（角色：%s）", email, role), nil)
	writeJSON(w, http.StatusCreated, inv, reqID)
	return nil
}

func (s *Server) handleAcceptOrgInvitation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		InviteCode string `json:"invite_code"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	inv, err := s.repo.AcceptOrgInvitation(r.Context(), strings.TrimSpace(body.InviteCode), org.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, inv, reqID)
	return nil
}

func (s *Server) handleRevokeOrgInvitation(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.RevokeOrgInvitation(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "member.invite_revoke", "org_invitation", r.PathValue("id"), "撤销组织成员邀请", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleUpdateMemberRole(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	role := strings.ToLower(strings.TrimSpace(body.Role))
	if role != "owner" && role != "admin" && role != "member" {
		return apperr.Validation("角色仅支持 owner / admin / member", map[string]string{"role": "非法角色"})
	}
	targetUser := r.PathValue("userId")
	members, err := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	targetRole := ""
	ownerCount := 0
	for _, mem := range members {
		if mem.Role == "owner" {
			ownerCount++
		}
		if mem.UserID == targetUser {
			targetRole = mem.Role
		}
	}
	if targetRole == "" {
		return apperr.NotFound("组织成员不存在")
	}
	// 领域不变量：目标角色不得高于操作者；管理员只能授予 member，只有所有者可任免 owner/admin。
	if !domain.CanAssignRole(org.Role, targetRole, role) {
		return apperr.Forbidden("当前角色无权调整该成员或授予该角色")
	}
	// 保护最后一名所有者：不允许把唯一 owner 降级，转让所有权需先将另一名成员提升为 owner。
	if targetRole == "owner" && role != "owner" && ownerCount <= 1 {
		return apperr.Validation("组织至少需要保留一名所有者，请先将其他成员设为所有者后再调整", map[string]string{"role": "不能降级最后一名所有者"})
	}
	if err := s.repo.UpdateOrgMemberRole(r.Context(), org.OrganizationID, targetUser, role); err != nil {
		return err
	}
	action := "member.role_update"
	summary := "调整成员角色为 " + role
	if role == "owner" {
		action = "member.owner_transfer"
		summary = "将成员提升为所有者（所有权共享/转让）"
	}
	s.recordAudit(r.Context(), org, action, "organization_member", targetUser, summary, map[string]any{"role": role})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true}, reqID)
	return nil
}

func (s *Server) handleRemoveOrgMember(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	targetUser := r.PathValue("userId")
	if targetUser == org.UserID {
		return apperr.Validation("不能移除当前登录的自己，请由其他所有者操作或先转让所有权", map[string]string{"user_id": "不能移除自己"})
	}
	members, err := s.repo.ListOrgMembers(r.Context(), org.OrganizationID)
	if err != nil {
		return err
	}
	ownerCount := 0
	targetRole := ""
	targetEmail := ""
	for _, mem := range members {
		if mem.Role == "owner" {
			ownerCount++
		}
		if mem.UserID == targetUser {
			targetRole = mem.Role
			targetEmail = mem.Email
		}
	}
	if targetRole == "" {
		return apperr.NotFound("组织成员不存在")
	}
	// 领域不变量：目标成员角色不得高于操作者；管理员只能移除 member，只有所有者可移除 admin/owner。
	if !domain.CanManageMember(org.Role, targetRole) {
		return apperr.Forbidden("当前角色无权移除该成员")
	}
	if targetRole == "owner" && ownerCount <= 1 {
		return apperr.Validation("组织至少需要保留一名所有者，无法移除最后一名所有者", map[string]string{"user_id": "最后一名所有者"})
	}
	if err := s.repo.RemoveOrgMember(r.Context(), org.OrganizationID, targetUser); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "member.remove", "organization_member", targetUser, "移除组织成员 "+targetEmail, map[string]any{"email": targetEmail, "role": targetRole})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	items, err := s.repo.ListAuditLogs(r.Context(), org.OrganizationID, 80)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

// highRiskReviewState 根据审计记录判断需求是否命中高风险以及是否已完成管理员技术复核。
func (s *Server) highRiskReviewState(ctx context.Context, orgID, reqID string) (highRisk bool, reviewed bool, reasons string) {
	entries, err := s.repo.ListAuditLogs(ctx, orgID, 200)
	if err != nil {
		return false, false, ""
	}
	for _, e := range entries {
		if e.ResourceType != "requirement" || e.ResourceID != reqID {
			continue
		}
		switch e.Action {
		case "requirement.high_risk_detected":
			highRisk = true
			reasons = e.Summary
		case "requirement.tech_review":
			reviewed = true
		}
	}
	return highRisk, reviewed, reasons
}

// handleTechReviewRequirement 由管理员对高风险需求执行上线前技术复核并留痕（支付、认证权限、敏感信息、数据操作等关键路径）。
func (s *Server) handleTechReviewRequirement(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqId := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqId); err != nil {
		return err
	}
	var body struct {
		Conclusion string `json:"conclusion"`
		Checklist  string `json:"checklist"`
	}
	_ = decodeJSON(r, &body)
	conclusion := strings.TrimSpace(body.Conclusion)
	if conclusion == "" {
		conclusion = "已完成高风险关键路径（支付/认证权限/敏感数据/外部集成/批量数据操作）技术复核，未见阻断性问题"
	}
	highRisk, _, reasons := s.highRiskReviewState(r.Context(), org.OrganizationID, reqId)
	s.recordAudit(r.Context(), org, "requirement.tech_review", "requirement", reqId,
		fmt.Sprintf("管理员完成高风险需求技术复核：%s", conclusion),
		map[string]any{"high_risk": highRisk, "risk_reasons": reasons, "checklist": strings.TrimSpace(body.Checklist)})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"reviewed":    true,
		"reviewed_by": org.Email,
		"reviewed_at": time.Now().UTC().Format(time.RFC3339),
		"high_risk":   highRisk,
		"conclusion":  conclusion,
	}, reqID)
	return nil
}

// handleGetTechReviewStatus 返回高风险需求技术复核状态，供验收页展示“需技术复核 / 已复核”。
func (s *Server) handleGetTechReviewStatus(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqId := r.PathValue("id")
	if _, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqId); err != nil {
		return err
	}
	highRisk, reviewed, summary := s.highRiskReviewState(r.Context(), org.OrganizationID, reqId)
	writeJSON(w, http.StatusOK, map[string]any{
		"requirement_id": reqId,
		"high_risk":      highRisk,
		"reviewed":       reviewed,
		"summary":        summary,
		"required":       highRisk && !reviewed,
	}, reqID)
	return nil
}

// --- P1.8 Git PR 闭环与源码导出 ---

func (s *Server) handleCreateRequirementPR(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	projDet, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, det.Requirement.ProjectID)
	if err != nil {
		return err
	}
	primary, ok := projDet.Project.PrimaryRepository()
	if !ok || strings.TrimSpace(primary.RepoURL) == "" {
		return apperr.BadRequest("NO_REMOTE_REPO", "该项目未绑定外部 Git 仓库")
	}
	token := s.resolveProjectGitToken(r.Context(), org.OrganizationID, projDet.Project.ID)
	gc := gitops.NewClient()
	// 创建 PR 前先校验远端仓库是否已存在该需求分支，避免创建出源分支不存在的残缺 PR/MR。
	checkCtx, checkCancel := context.WithTimeout(r.Context(), 15*time.Second)
	exists, checkErr := gc.RemoteBranchExists(checkCtx, primary.RepoURL, det.Requirement.BranchName, token)
	checkCancel()
	if checkErr != nil {
		return apperr.BadRequest("REMOTE_CHECK_FAILED", "校验远端 Git 分支失败，请检查仓库地址与访问令牌权限: "+checkErr.Error())
	}
	if !exists {
		// 若本地沙箱目录仍在，尝试自动补推一次需求分支后再创建 PR。
		pushed := false
		if sbxID := strings.TrimSpace(det.Requirement.ActiveSandboxID); sbxID != "" {
			mp := domain.NormalizeMountPath(primary.MountPath)
			if mp == "" {
				mp = domain.DeriveRepoMountPath(primary.RepoURL, primary.Name)
			}
			// 沙箱工作目录已迁移至持久化数据根目录（<root>/work/<sandboxID>），并校验挂载子路径不越界。
			localRepoDir := ""
			if sbxDir, baseErr := storage.SandboxDir(sbxID); baseErr == nil {
				candidate := filepath.Join(sbxDir, filepath.FromSlash(mp))
				if rel, relErr := filepath.Rel(sbxDir, candidate); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					localRepoDir = candidate
				}
			}
			if localRepoDir != "" {
				if st, serr := os.Stat(filepath.Join(localRepoDir, ".git")); serr == nil && st.IsDir() {
					pushCtx, pushCancel := context.WithTimeout(r.Context(), 20*time.Second)
					if perr := gc.Push(pushCtx, localRepoDir, det.Requirement.BranchName, token); perr == nil {
						pushed = true
					} else {
						pushCancel()
						return apperr.BadRequest("REMOTE_BRANCH_PUSH_FAILED",
							fmt.Sprintf("远端仓库尚不存在分支 %s，自动补推也失败（请检查 Git 令牌是否具备 write_repository 写权限）: %v", det.Requirement.BranchName, perr))
					}
					pushCancel()
				}
			}
		}
		if !pushed {
			return apperr.BadRequest("REMOTE_BRANCH_NOT_FOUND",
				fmt.Sprintf("远端仓库中尚不存在分支 %s（可能因之前推送失败或本次未提交代码变更）。请确认 Git 令牌具备写权限后重新运行一次开发或补充指令触发推送。", det.Requirement.BranchName))
		}
	}

	prRes, err := gc.CreatePullRequest(
		r.Context(),
		projDet.Project.RepoProvider,
		primary.RepoURL,
		det.Requirement.BranchName,
		projDet.Project.DefaultBranch,
		fmt.Sprintf("[#%d] %s", det.Requirement.SeqNumber, det.Requirement.Title),
		det.Requirement.Description,
		token,
	)
	if err != nil {
		return apperr.BadRequest("CREATE_PR_FAILED", err.Error())
	}
	updated, _ := s.repo.UpdateRequirementMeta(r.Context(), org.OrganizationID, reqIDPath, map[string]any{
		"pr_number": prRes.Number,
		"pr_url":    prRes.URL,
	})
	s.recordAudit(r.Context(), org, "requirement.pr_create", "requirement", reqIDPath, fmt.Sprintf("创建 PR #%d", prRes.Number), map[string]any{"pr_url": prRes.URL})
	writeJSON(w, http.StatusCreated, map[string]any{"pr": prRes, "requirement": updated}, reqID)
	return nil
}

func (s *Server) handleMergeRequirementPR(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	reqIDPath := r.PathValue("id")
	det, err := s.repo.GetRequirementDetail(r.Context(), org.OrganizationID, reqIDPath)
	if err != nil {
		return err
	}
	if det.Requirement.PRNumber <= 0 {
		return apperr.BadRequest("NO_PR", "当前需求尚未关联 Pull Request")
	}
	projDet, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, det.Requirement.ProjectID)
	if err != nil {
		return err
	}
	primary, ok := projDet.Project.PrimaryRepository()
	if !ok {
		return apperr.BadRequest("NO_REMOTE_REPO", "该项目未绑定外部 Git 仓库")
	}
	token := s.resolveProjectGitToken(r.Context(), org.OrganizationID, projDet.Project.ID)
	if err := gitops.NewClient().MergePullRequest(r.Context(), projDet.Project.RepoProvider, primary.RepoURL, det.Requirement.PRNumber, token); err != nil {
		return apperr.BadRequest("MERGE_PR_FAILED", err.Error())
	}
	s.recordAudit(r.Context(), org, "requirement.pr_merge", "requirement", reqIDPath, fmt.Sprintf("合并 PR #%d 至主分支", det.Requirement.PRNumber), nil)
	writeJSON(w, http.StatusOK, map[string]bool{"merged": true}, reqID)
	return nil
}

func (s *Server) handleExportProjectZip(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	srcDir := ""
	// 仅允许导出平台受管仓库目录，或把受信任的远端仓库临时克隆后打包；
	// 禁止把项目仓库地址当作本机任意目录直接打包，避免越权读取服务器文件。
	// 托管仓库按租户分目录隔离持久化在 <root>/repositories/<orgID>/<slug>。
	managedRoot := storage.RepositoriesDir()
	if repoDir, rerr := storage.RepositoryDir(org.OrganizationID, det.Project.Slug); rerr == nil {
		if st, serr := os.Stat(repoDir); serr == nil && st.IsDir() {
			if rel, relErr := filepath.Rel(managedRoot, repoDir); relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				srcDir = repoDir
			}
		}
	}
	var cleanupDir string
	if srcDir == "" {
		if primary, ok := det.Project.PrimaryRepository(); ok && isRemoteRepoURL(primary.RepoURL) {
			tmpDir, terr := os.MkdirTemp("", "matrix-export-*")
			if terr != nil {
				return terr
			}
			cleanupDir = tmpDir
			defer func() { _ = os.RemoveAll(cleanupDir) }()
			token := s.resolveProjectGitToken(r.Context(), org.OrganizationID, projID)
			if cerr := gitops.NewClient().Clone(r.Context(), primary.RepoURL, det.Project.DefaultBranch, tmpDir, token); cerr != nil {
				return apperr.BadRequest("EXPORT_CLONE_FAILED", "拉取项目源码失败: "+cerr.Error())
			}
			srcDir = tmpDir
		}
	}
	if srcDir == "" {
		return apperr.NotFound("当前项目尚无可供导出的源码目录")
	}

	filename := fmt.Sprintf("%s-source.zip", det.Project.Slug)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	return gitops.ExportDirectoryZip(srcDir, w)
}

// isRemoteRepoURL 判断仓库地址是否为可克隆的远端 URL（拒绝本地路径与 file:// 协议）。
func isRemoteRepoURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" {
		return false
	}
	lower := strings.ToLower(u)
	if strings.HasPrefix(lower, "file://") {
		return false
	}
	for _, prefix := range []string{"https://", "http://", "ssh://", "git://", "git@"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) resolveProjectGitToken(ctx context.Context, orgID, projectID string) string {
	// 1. 优先从项目加密密钥库读取最新的 git_credential（与 Git 探测、Worker 编码推码保持一致）。
	if s.cipher != nil && projectID != "" {
		if secrets, err := s.repo.ListSecrets(ctx, orgID); err == nil {
			var latestID string
			var latestAt time.Time
			for _, sec := range secrets {
				if sec.ProjectID == projectID && sec.Kind == "git_credential" {
					if latestID == "" || sec.CreatedAt.After(latestAt) {
						latestID = sec.ID
						latestAt = sec.CreatedAt
					}
				}
			}
			if latestID != "" {
				if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, latestID); gerr == nil {
					if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
						return strings.TrimSpace(raw)
					}
				}
			}
		}
		// 2. 回退检查项目记录显式绑定的 git_secret_id。
		if det, derr := s.repo.GetProjectDetail(ctx, orgID, projectID); derr == nil && det != nil && det.Project.GitSecretID != "" {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, det.Project.GitSecretID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
			}
		}
	}
	// 3. 兜底读取项目环境变量 GIT_TOKEN。
	plain, secretID, err := s.repo.GetProjectEnvVarRaw(ctx, orgID, projectID, "GIT_TOKEN")
	if err == nil {
		if strings.TrimSpace(plain) != "" {
			return strings.TrimSpace(plain)
		}
		if secretID != "" && s.cipher != nil {
			if ct, nonce, gerr := s.repo.GetEncryptedSecret(ctx, orgID, secretID); gerr == nil {
				if raw, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil && strings.TrimSpace(raw) != "" {
					return strings.TrimSpace(raw)
				}
			}
		}
	}
	return ""
}

// --- P2.9 MCP 外部工具与数据源连接 ---

func (s *Server) handleListMCPServers(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	items, err := s.repo.ListMCPServers(r.Context(), org.OrganizationID, projectID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items, reqID)
	return nil
}

func (s *Server) handleCreateMCPServer(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	var body struct {
		ProjectID   string            `json:"project_id"`
		Name        string            `json:"name"`
		Transport   string            `json:"transport"` // streamable_http | sse | stdio
		EndpointURL string            `json:"endpoint_url"`
		Command     string            `json:"command"`
		Args        []string          `json:"args"`
		AuthHeader  string            `json:"auth_header"`
		Env         map[string]string `json:"env"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		return apperr.Validation("MCP 服务名称不能为空", map[string]string{"name": "必填"})
	}
	transport := strings.ToLower(strings.TrimSpace(body.Transport))
	if transport == "" || transport == "http_jsonrpc" {
		transport = "streamable_http"
	}
	switch transport {
	case "streamable_http", "sse":
		if strings.TrimSpace(body.EndpointURL) == "" {
			return apperr.Validation("远程 MCP 服务必须提供 Endpoint URL", map[string]string{"endpoint_url": "必填"})
		}
	case "stdio":
		if !s.authz.Can(org.Role, org.OrganizationID, authz.PermMCPStdio) {
			return apperr.Forbidden("Stdio 本地命令模式需要 mcp:stdio 权限")
		}
		if strings.TrimSpace(body.Command) == "" {
			return apperr.Validation("Stdio 模式必须提供可执行命令 command", map[string]string{"command": "必填"})
		}
	default:
		return apperr.Validation("不支持的传输协议，仅支持 streamable_http / sse / stdio", map[string]string{"transport": "非法值"})
	}

	var secretID string
	if strings.TrimSpace(body.AuthHeader) != "" || len(body.Env) > 0 {
		credJSON, _ := json.Marshal(mcp.Credentials{
			AuthHeader: strings.TrimSpace(body.AuthHeader),
			Env:        body.Env,
		})
		sec, serr := s.authSvc.StoreSecret(r.Context(), org, strings.TrimSpace(body.ProjectID), "org", "mcp_credential", "mcp:"+name, string(credJSON), nil)
		if serr != nil {
			return serr
		}
		secretID = sec.ID
	}

	srv, err := s.repo.CreateMCPServer(r.Context(), domain.MCPServer{
		OrganizationID: org.OrganizationID,
		ProjectID:      strings.TrimSpace(body.ProjectID),
		Name:           name,
		Transport:      transport,
		EndpointURL:    strings.TrimSpace(body.EndpointURL),
		Command:        strings.TrimSpace(body.Command),
		Args:           body.Args,
		SecretID:       secretID,
		HasSecret:      secretID != "",
		Enabled:        true,
	})
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "mcp_server.create", "mcp_server", srv.ID, fmt.Sprintf("新增 MCP 外部工具服务 %s (%s)", srv.Name, srv.Transport), nil)
	writeJSON(w, http.StatusCreated, srv, reqID)
	return nil
}

func (s *Server) decryptMCPCreds(ctx context.Context, orgID string, srv domain.MCPServer) mcp.Credentials {
	if srv.SecretID != "" && s.cipher != nil {
		if ct, nonce, err := s.repo.GetEncryptedSecret(ctx, orgID, srv.SecretID); err == nil {
			if plain, derr := s.cipher.DecryptSecret(ct, nonce); derr == nil {
				return mcp.ParseCredentials(plain)
			}
		}
	}
	if srv.AuthHeader != "" {
		return mcp.Credentials{AuthHeader: srv.AuthHeader}
	}
	return mcp.Credentials{}
}

func (s *Server) handleDiscoverMCPServer(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	serverID := r.PathValue("id")
	items, err := s.repo.ListMCPServers(r.Context(), org.OrganizationID, "")
	if err != nil {
		return err
	}
	for _, srv := range items {
		if srv.ID == serverID {
			creds := s.decryptMCPCreds(r.Context(), org.OrganizationID, srv)
			tools, resources, derr := mcp.NewClient().Discover(r.Context(), srv, creds)
			if derr != nil {
				return apperr.BadRequest("MCP_DISCOVER_FAILED", derr.Error())
			}
			now := time.Now()
			_ = s.repo.UpdateMCPServerCapabilities(r.Context(), org.OrganizationID, serverID, tools, resources, now)
			writeJSON(w, http.StatusOK, map[string]any{
				"tools":      tools,
				"resources":  resources,
				"checked_at": now,
			}, reqID)
			return nil
		}
	}
	return apperr.NotFound("MCP 服务不存在")
}

func (s *Server) handleDeleteMCPServer(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	if err := s.repo.DeleteMCPServer(r.Context(), org.OrganizationID, r.PathValue("id")); err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "mcp_server.delete", "mcp_server", r.PathValue("id"), "删除 MCP 外部工具服务", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}
