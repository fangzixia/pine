package server

import (
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"pine/internal/apperr"
	"pine/internal/auth"
	"pine/internal/authz"
	"pine/internal/domain"
	"pine/internal/sandbox/docker"
	"pine/internal/storage"
	"pine/internal/timeutil"
)

func (s *Server) registerProjectExportRoutes() {
	s.api("GET /api/v1/projects/{id}/exports", authz.PermProjectManage, s.handleListProjectExports)
	s.api("POST /api/v1/projects/{id}/exports", authz.PermProjectManage, s.handleCreateProjectExport)
	s.api("GET /api/v1/projects/{id}/exports/{exportId}/download", authz.PermProjectManage, s.handleDownloadProjectExport)
}

type exportResourceSummary struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	ProvisionMode string `json:"provision_mode"`
}

type projectExportCapabilities struct {
	SourceManaged     bool                    `json:"source_managed"`
	ExternalRepoCount int                     `json:"external_repo_count"`
	RequirementCount  int                     `json:"requirement_count"`
	ManagedResources  []exportResourceSummary `json:"managed_resources"`
	ExternalResources []exportResourceSummary `json:"external_resources"`
}

func (s *Server) handleListProjectExports(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}
	exports, err := s.repo.ListProjectExports(r.Context(), org.OrganizationID, projID, 20)
	if err != nil {
		return err
	}

	isManaged := det.Project.IsManaged()
	caps := projectExportCapabilities{
		SourceManaged:     isManaged,
		ExternalRepoCount: len(det.Project.Repositories),
		RequirementCount:  len(det.Requirements),
		ManagedResources:  make([]exportResourceSummary, 0),
		ExternalResources: make([]exportResourceSummary, 0),
	}
	if isManaged {
		caps.ExternalRepoCount = 0
	}
	for _, res := range det.Resources {
		item := exportResourceSummary{
			ID:            res.ID,
			Name:          res.Name,
			Engine:        res.Engine,
			ProvisionMode: res.ProvisionMode,
		}
		if docker.IsPlatformManagedResource(res) {
			caps.ManagedResources = append(caps.ManagedResources, item)
		} else {
			caps.ExternalResources = append(caps.ExternalResources, item)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"exports":      exports,
		"capabilities": caps,
	}, reqID)
	return nil
}

func (s *Server) handleCreateProjectExport(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, reqID string) error {
	projID := r.PathValue("id")
	det, err := s.repo.GetProjectDetail(r.Context(), org.OrganizationID, projID)
	if err != nil {
		return err
	}

	var body struct {
		IncludeSource       *bool `json:"include_source"`
		IncludeRequirements *bool `json:"include_requirements"`
		IncludeData         *bool `json:"include_data"`
	}
	if err := decodeJSON(r, &body); err != nil && !errors.Is(err, io.EOF) {
		return err
	}

	opts := domain.ProjectExportOptions{
		IncludeSource:       det.Project.IsManaged(),
		IncludeRequirements: true,
		IncludeData:         hasPlatformManagedResources(det.Resources),
	}
	if body.IncludeSource != nil {
		opts.IncludeSource = *body.IncludeSource
	}
	if body.IncludeRequirements != nil {
		opts.IncludeRequirements = *body.IncludeRequirements
	}
	if body.IncludeData != nil {
		opts.IncludeData = *body.IncludeData
	}

	if !opts.IncludeSource && !opts.IncludeRequirements && !opts.IncludeData {
		return apperr.Validation("请至少勾选一项要导出的内容", map[string]string{
			"options": "至少选择源码、需求列表或托管数据中的一项",
		})
	}

	jobTitle := fmt.Sprintf("项目导出 · %s", det.Project.Name)
	exp, jobID, err := s.repo.CreateProjectExport(r.Context(), domain.ProjectExport{
		OrganizationID: org.OrganizationID,
		ProjectID:      projID,
		CreatedBy:      org.UserID,
		Options:        opts,
	}, jobTitle)
	if err != nil {
		return err
	}

	s.recordAudit(r.Context(), org, "project.export", "project", projID,
		fmt.Sprintf("发起项目导出 %s", det.Project.Name),
		map[string]any{
			"export_id":            exp.ID,
			"job_id":               jobID,
			"include_source":       opts.IncludeSource,
			"include_requirements": opts.IncludeRequirements,
			"include_data":         opts.IncludeData,
		})

	if s.worker != nil {
		s.worker.Enqueue(r.Context(), jobID)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"export": exp,
		"job_id": jobID,
	}, reqID)
	return nil
}

func (s *Server) handleDownloadProjectExport(w http.ResponseWriter, r *http.Request, org *auth.OrgContext, _ string) error {
	projID := r.PathValue("id")
	exportID := r.PathValue("exportId")

	exp, err := s.repo.GetProjectExport(r.Context(), org.OrganizationID, exportID)
	if err != nil {
		return err
	}
	if exp.ProjectID != projID {
		return apperr.NotFound("导出记录不存在")
	}
	if exp.Status == "expired" || (exp.ExpiresAt != nil && timeutil.Now().After(*exp.ExpiresAt)) {
		return apperr.BadRequest("EXPORT_EXPIRED", "该导出归档已过期并清理，请重新发起导出")
	}
	if exp.Status != "succeeded" {
		return apperr.BadRequest("EXPORT_NOT_READY", "导出任务尚未完成，暂不可下载")
	}

	baseName := filepath.Base(strings.TrimSpace(exp.StoragePath))
	if baseName == "" || baseName == "." || baseName == ".." {
		return apperr.NotFound("导出归档文件不存在")
	}
	root, dirErr := storage.ExportDir(org.OrganizationID)
	if dirErr != nil {
		return apperr.NotFound("导出归档文件不存在")
	}
	fullPath := filepath.Join(root, baseName)
	if rel, rerr := filepath.Rel(root, fullPath); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return apperr.NotFound("导出归档文件不存在")
	}
	if st, serr := os.Stat(fullPath); serr != nil || st.IsDir() {
		return apperr.NotFound("导出归档文件已被清理，请重新发起导出")
	}

	downloadName := filepath.Base(strings.TrimSpace(exp.Filename))
	if downloadName == "" || downloadName == "." || downloadName == "/" {
		downloadName = baseName
	}
	w.Header().Set("Content-Type", "application/zip")
	if disposition := mime.FormatMediaType("attachment", map[string]string{"filename": downloadName}); disposition != "" {
		w.Header().Set("Content-Disposition", disposition)
	}
	http.ServeFile(w, r, fullPath)
	return nil
}

func hasPlatformManagedResources(resources []domain.ProjectResource) bool {
	for _, res := range resources {
		if docker.IsPlatformManagedResource(res) && docker.NormalizeManagedEngine(res.Engine) != "" {
			return true
		}
	}
	return false
}
