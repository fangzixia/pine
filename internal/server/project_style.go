package server

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
	"pine/internal/gitops"
	"pine/internal/llm"
	"pine/internal/storage"
	"pine/internal/style"
)

func (s *Server) registerStyleRoutes() {
	s.api("GET /api/v1/style-presets", authz.PermProjectRead, s.handleListStylePresets)
	s.api("GET /api/v1/projects/{id}/style", authz.PermProjectRead, s.handleGetProjectStyle)
	s.api("PUT /api/v1/projects/{id}/style", authz.PermProjectWrite, s.handleUpdateProjectStyle)
	s.api("POST /api/v1/projects/{id}/style/refine", authz.PermProjectWrite, s.handleRefineProjectStyle)
	s.api("POST /api/v1/projects/{id}/style/extract", authz.PermProjectWrite, s.handleExtractProjectStyle)
}

func (s *Server) handleListStylePresets(w http.ResponseWriter, _ *http.Request, _ *auth.OrgContext, reqID string) error {
	writeJSON(w, http.StatusOK, style.ListPresets(), reqID)
	return nil
}

func (s *Server) handleGetProjectStyle(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	if _, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID); err != nil {
		return err
	}
	st, err := s.repo.GetProjectStyle(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	if st == nil {
		def := domain.ProjectStyle{
			ProjectID:       projID,
			OrganizationID:  org.OrganizationID,
			ReferenceImages: []domain.StyleReferenceImage{},
			StyleSummary:    "尚未填写项目约束与参考资料，AI 将自动探索并遵循仓库现有结构与工程习惯。",
		}
		st = &def
	}
	writeJSON(w, http.StatusOK, st, reqID)
	return nil
}

func (s *Server) handleUpdateProjectStyle(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}

	var body struct {
		PresetID        string                       `json:"preset_id"`
		BrandColor      string                       `json:"brand_color"`
		Density         string                       `json:"density"`
		PreferenceNote  string                       `json:"preference_note"`
		ReferenceImages []domain.StyleReferenceImage `json:"reference_images"`
		SourceProjectID string                       `json:"source_project_id"`
		CompiledSpecMD  string                       `json:"compiled_spec_md"`
		SkipAICompile   bool                         `json:"skip_ai_compile"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}

	next := domain.ProjectStyle{
		ProjectID:       projID,
		OrganizationID:  org.OrganizationID,
		ReferenceImages: body.ReferenceImages,
	}

	// 支持一键复制同组织已有项目的产品风格。
	if srcID := strings.TrimSpace(body.SourceProjectID); srcID != "" && srcID != projID {
		srcStyle, serr := s.repo.GetProjectStyle(r.Context(), org.OrganizationID, srcID)
		if serr != nil {
			return serr
		}
		if srcStyle == nil {
			return apperr.NotFound("来源项目尚未配置产品风格")
		}
		next.PresetID = srcStyle.PresetID
		next.BrandColor = srcStyle.BrandColor
		next.Density = srcStyle.Density
		next.PreferenceNote = srcStyle.PreferenceNote
		next.ReferenceImages = srcStyle.ReferenceImages
		next.SourceProjectID = srcID
		next.StyleSummary = srcStyle.StyleSummary
		next.CompiledSpecMD = srcStyle.CompiledSpecMD
		saved, uerr := s.repo.UpsertProjectStyle(r.Context(), next)
		if uerr != nil {
			return uerr
		}
		s.recordAudit(r.Context(), org, "project.style.copy", "project", projID,
			fmt.Sprintf("从已有项目复制了产品风格至「%s」", det.Project.Name), map[string]any{"source_project_id": srcID})
		writeJSON(w, http.StatusOK, saved, reqID)
		return nil
	}

	next.PresetID = strings.TrimSpace(body.PresetID)
	next.BrandColor = strings.TrimSpace(body.BrandColor)
	next.Density = strings.TrimSpace(body.Density)
	next.PreferenceNote = strings.TrimSpace(body.PreferenceNote)
	if len(next.ReferenceImages) > 5 {
		next.ReferenceImages = next.ReferenceImages[:5]
	}

	if body.SkipAICompile && strings.TrimSpace(body.CompiledSpecMD) != "" {
		next.StyleSummary = strings.TrimSpace(body.PreferenceNote)
		if next.StyleSummary == "" {
			next.StyleSummary = "已保存自定义项目约束与参考规范。"
		}
		next.CompiledSpecMD = strings.TrimSpace(body.CompiledSpecMD)
	} else {
		llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
		styleCtx := llm.WithUsageScope(r.Context(), llm.UsageScope{
			OrganizationID: org.OrganizationID,
			ProjectID:      projID,
			Phase:          "style",
		})
		compiled := style.CompileWithAI(styleCtx, s.gateway, llmReq, det.Project.Name, det.Project.TechStack, next, "")
		next.StyleSummary = compiled.StyleSummary
		next.CompiledSpecMD = compiled.CompiledSpecMD
		next.PreferenceNote = compiled.PreferenceNote
	}

	saved, err := s.repo.UpsertProjectStyle(r.Context(), next)
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "project.style.update", "project", projID,
		fmt.Sprintf("更新项目「%s」的项目约束与参考配置", det.Project.Name), nil)
	writeJSON(w, http.StatusOK, saved, reqID)
	return nil
}

func (s *Server) handleRefineProjectStyle(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	var body struct {
		Feedback string `json:"feedback"`
	}
	if err := decodeJSON(r, &body); err != nil {
		return err
	}
	fb := strings.TrimSpace(body.Feedback)
	if fb == "" {
		return apperr.BadRequest("STYLE_FEEDBACK_REQUIRED", "请输入希望调整的风格描述")
	}

	cur, err := s.repo.GetProjectStyle(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	if cur == nil {
		preset := style.GetPreset("enterprise_clean")
		cur = &domain.ProjectStyle{
			ProjectID:       projID,
			OrganizationID:  org.OrganizationID,
			PresetID:        preset.ID,
			BrandColor:      preset.DefaultColor,
			Density:         preset.DefaultDensity,
			ReferenceImages: []domain.StyleReferenceImage{},
		}
	}

	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	styleCtx := llm.WithUsageScope(r.Context(), llm.UsageScope{
		OrganizationID: org.OrganizationID,
		ProjectID:      projID,
		Phase:          "style",
	})
	compiled := style.CompileWithAI(styleCtx, s.gateway, llmReq, det.Project.Name, det.Project.TechStack, *cur, fb)
	cur.PreferenceNote = compiled.PreferenceNote
	cur.StyleSummary = compiled.StyleSummary
	cur.CompiledSpecMD = compiled.CompiledSpecMD

	saved, err := s.repo.UpsertProjectStyle(r.Context(), *cur)
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "project.style.refine", "project", projID,
		fmt.Sprintf("使用自然语言微调项目「%s」产品风格", det.Project.Name), map[string]any{"feedback": fb})
	writeJSON(w, http.StatusOK, saved, reqID)
	return nil
}

func (s *Server) handleExtractProjectStyle(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	var repoTarget, token string
	if det.Project.IsManaged() {
		repoDir, rerr := storage.ResolveManagedRepoDir(det.Project.OrganizationID, det.Project.Slug)
		if rerr != nil {
			return apperr.BadRequest("MANAGED_REPO_MISSING", rerr.Error())
		}
		repoTarget = repoDir
	} else {
		primary, ok := det.Project.PrimaryRepository()
		if !ok || strings.TrimSpace(primary.RepoURL) == "" {
			return apperr.BadRequest("REPO_NOT_BOUND", "当前项目未绑定代码仓库，请直接选择企业级风格样板")
		}
		repoTarget = primary.RepoURL
		token = s.resolveProjectGitToken(r.Context(), org.OrganizationID, projID)
	}

	tmpDir, err := os.MkdirTemp("", "pine-style-scan-*")
	if err != nil {
		return fmt.Errorf("创建临时扫描目录失败: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	scanCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	gitClient := gitops.NewClient()
	branch := strings.TrimSpace(det.Project.DefaultBranch)
	if branch == "" {
		branch = "main"
	}
	if err := gitClient.Clone(scanCtx, repoTarget, branch, tmpDir, token); err != nil {
		return apperr.BadRequest("REPO_CLONE_FAILED", "拉取代码仓库失败，无法自动识别风格: "+err.Error())
	}

	snapshot := collectFrontendStyleSnapshot(tmpDir)
	llmReq := s.resolveOrgLLMRequest(r.Context(), org.OrganizationID)
	styleCtx := llm.WithUsageScope(r.Context(), llm.UsageScope{
		OrganizationID: org.OrganizationID,
		ProjectID:      projID,
		Phase:          "style",
	})
	extracted := style.ExtractFromRepo(styleCtx, s.gateway, llmReq, det.Project.Name, snapshot)
	extracted.ProjectID = projID
	extracted.OrganizationID = org.OrganizationID
	extracted.ReferenceImages = []domain.StyleReferenceImage{}

	saved, err := s.repo.UpsertProjectStyle(r.Context(), extracted)
	if err != nil {
		return err
	}
	s.recordAudit(r.Context(), org, "project.style.extract", "project", projID,
		fmt.Sprintf("从现有代码库自动识别项目「%s」的产品风格", det.Project.Name), nil)
	writeJSON(w, http.StatusOK, saved, reqID)
	return nil
}

// collectFrontendStyleSnapshot 扫描代码库中的前端依赖、样式 Token 与基础组件文件清单，供 AI 提炼风格。
func collectFrontendStyleSnapshot(root string) string {
	var sb strings.Builder
	var componentPaths []string
	var styleSamples []string

	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" || name == "dist" || name == "build" || name == ".next" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		lower := strings.ToLower(rel)

		if strings.Contains(lower, "components/") && len(componentPaths) < 40 {
			componentPaths = append(componentPaths, rel)
		}

		isKeyFile := name == "package.json" ||
			strings.HasPrefix(name, "tailwind.config.") ||
			strings.Contains(lower, "tokens.css") ||
			strings.Contains(lower, "theme.") ||
			strings.Contains(lower, "primitives.") ||
			strings.HasSuffix(lower, "globals.css") ||
			strings.HasSuffix(lower, "variables.css")
		if isKeyFile && len(styleSamples) < 6 {
			if raw, rerr := os.ReadFile(p); rerr == nil && len(raw) > 0 {
				content := string(raw)
				if len(content) > 1500 {
					content = content[:1500] + "\n... (truncated)"
				}
				styleSamples = append(styleSamples, fmt.Sprintf("--- %s ---\n%s", rel, content))
			}
		}
		return nil
	})

	if len(componentPaths) > 0 {
		sb.WriteString("【已有组件文件列表】\n")
		sb.WriteString(strings.Join(componentPaths, "\n"))
		sb.WriteString("\n\n")
	}
	if len(styleSamples) > 0 {
		sb.WriteString("【关键依赖与样式文件节选】\n")
		sb.WriteString(strings.Join(styleSamples, "\n\n"))
	}
	return sb.String()
}
