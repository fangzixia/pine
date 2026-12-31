// Package exporter 实现项目资产的归属分流导出引擎：
// 按「仅导出归属项目本身与平台托管资产」原则打包平台托管源码（含 .git 历史）、
// 双格式需求列表及附件（Markdown + JSON）、以及平台托管存储数据（PostgreSQL / Redis / MinIO）。
package exporter

import (
	"archive/zip"
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"pine/internal/domain"
	"pine/internal/sandbox/docker"
	"pine/internal/storage"
	"pine/internal/store"
	"pine/internal/timeutil"
)

// ManagedResourceExporter 抽象平台托管存储资源的导出能力（由 Docker 沙箱驱动实现）。
type ManagedResourceExporter interface {
	ExportManagedResource(
		ctx context.Context,
		orgID, projectID string,
		res domain.ProjectResource,
		writeFile func(relPath string, r io.Reader) (int64, error),
	) (filesExported int, totalBytes int64, err error)
}

// ProgressFunc 用于向异步任务日志与进度条实时回报打包阶段。
type ProgressFunc func(progress int, kind, text string)

// Request 描述一次项目归档导出执行参数。
type Request struct {
	ExportID       string
	OrganizationID string
	ProjectID      string
	Options        domain.ProjectExportOptions
	OnProgress     ProgressFunc
}

// Result 记录导出完成后的归档元数据与清单摘要。
type Result struct {
	Manifest    domain.ProjectExportManifest
	Filename    string
	StoragePath string
	SizeBytes   int64
}

// Exporter 封装项目资产打包导出服务。
type Exporter struct {
	repo            store.Repository
	managedExporter ManagedResourceExporter
}

// New 创建项目导出服务实例。
func New(repo store.Repository, managedExporter ManagedResourceExporter) *Exporter {
	return &Exporter{
		repo:            repo,
		managedExporter: managedExporter,
	}
}

type exportedRequirementJSON struct {
	SeqNumber          int                      `json:"seq_number"`
	Title              string                   `json:"title"`
	Description        string                   `json:"description"`
	Status             domain.RequirementStatus `json:"status"`
	ClarifiedPRD       string                   `json:"clarified_prd,omitempty"`
	AcceptanceCriteria string                   `json:"acceptance_criteria,omitempty"`
	BusinessSummary    string                   `json:"business_summary,omitempty"`
	BranchName         string                   `json:"branch_name,omitempty"`
	PRNumber           int                      `json:"pr_number,omitempty"`
	PRURL              string                   `json:"pr_url,omitempty"`
	ReleaseTag         string                   `json:"release_tag,omitempty"`
	MarkdownPath       string                   `json:"markdown_path"`
	Attachments        []exportedAttachmentJSON `json:"attachments,omitempty"`
	CreatedAt          time.Time                `json:"created_at"`
	AcceptedAt         *time.Time               `json:"accepted_at,omitempty"`
	DeployedAt         *time.Time               `json:"deployed_at,omitempty"`
}

type exportedAttachmentJSON struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	MimeType      string `json:"mime_type"`
	SizeBytes     int64  `json:"size_bytes"`
	ArchivePath   string `json:"archive_path,omitempty"`
	ExtractedText string `json:"extracted_text,omitempty"`
}

// Export 执行完整的项目归档打包并原子落盘至 <PINE_DATA_DIR>/exports/<orgID>/<exportID>.zip。
func (e *Exporter) Export(ctx context.Context, req Request) (*Result, error) {
	report := func(progress int, kind, text string) {
		if req.OnProgress != nil {
			req.OnProgress(progress, kind, text)
		}
	}

	if !storage.ValidObjectID(req.ExportID) {
		return nil, fmt.Errorf("导出标识不合法")
	}

	report(15, "info", "正在读取项目配置与资源归属信息...")
	projDet, err := e.repo.GetProjectDetail(ctx, req.OrganizationID, req.ProjectID)
	if err != nil {
		return nil, fmt.Errorf("读取项目详情失败: %w", err)
	}

	outDir, err := storage.ExportDir(req.OrganizationID)
	if err != nil {
		return nil, fmt.Errorf("解析导出归档目录失败: %w", err)
	}
	if err := os.MkdirAll(outDir, 0o750); err != nil {
		return nil, fmt.Errorf("创建导出归档目录失败: %w", err)
	}

	storageName := req.ExportID + ".zip"
	finalPath := filepath.Join(outDir, storageName)
	tmpPath := finalPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return nil, fmt.Errorf("创建临时归档文件失败: %w", err)
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = f.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(f)
	now := timeutil.Now()

	manifest := domain.ProjectExportManifest{
		SchemaVersion: "1.0",
		ExportedAt:    now,
		Project: domain.ExportProjectSnapshot{
			ID:            projDet.Project.ID,
			Slug:          projDet.Project.Slug,
			Name:          projDet.Project.Name,
			Description:   projDet.Project.Description,
			ProjectType:   projDet.Project.ProjectType,
			TechStack:     projDet.Project.TechStack,
			ManagedMode:   projDet.Project.IsManaged(),
			DefaultBranch: projDet.Project.DefaultBranch,
		},
		Data: make([]domain.ExportDataResourceResult, 0, len(projDet.Resources)),
	}
	if !projDet.Project.IsManaged() {
		for _, r := range projDet.Project.Repositories {
			manifest.Project.ExternalRepositories = append(manifest.Project.ExternalRepositories, domain.ExportExternalRepoInfo{
				Name:      r.Name,
				RepoURL:   r.RepoURL,
				MountPath: r.MountPath,
				IsPrimary: r.IsPrimary,
			})
		}
	}

	// 1. 源码导出（仅平台托管仓库，保留 .git 完整提交历史）
	report(25, "info", "正在处理项目源码...")
	if err := e.exportSource(ctx, zw, projDet.Project, req.Options.IncludeSource, &manifest.Source, report); err != nil {
		_ = zw.Close()
		return nil, err
	}

	// 2. 需求列表与附件导出（双格式 Markdown + JSON + 原附件文件）
	report(50, "info", "正在导出需求列表与附件...")
	if err := e.exportRequirements(ctx, zw, projDet.Project, projDet.Requirements, req.Options.IncludeRequirements, &manifest.Requirements, report); err != nil {
		_ = zw.Close()
		return nil, err
	}

	// 3. 平台托管数据存储导出（PostgreSQL / Redis / MinIO）
	report(70, "info", "正在检查并导出平台托管存储数据...")
	if err := e.exportManagedData(ctx, zw, projDet.Project, projDet.Resources, req.Options.IncludeData, &manifest.Data, report); err != nil {
		_ = zw.Close()
		return nil, err
	}

	// 4. 写入导出清单 manifest.json
	report(92, "info", "正在写入导出清单 manifest.json 并封装 ZIP 归档...")
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		_ = zw.Close()
		return nil, fmt.Errorf("序列化导出清单失败: %w", err)
	}
	if _, err := writeZipBytes(zw, "manifest.json", manifestBytes, now); err != nil {
		_ = zw.Close()
		return nil, fmt.Errorf("写入导出清单失败: %w", err)
	}

	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("封装 ZIP 归档失败: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("关闭临时归档文件失败: %w", err)
	}
	info, err := os.Stat(tmpPath)
	if err != nil {
		return nil, fmt.Errorf("读取导出归档大小失败: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return nil, fmt.Errorf("落盘导出归档失败: %w", err)
	}
	cleanupTmp = false

	slug := projDet.Project.Slug
	if slug == "" {
		slug = "project"
	}
	filename := fmt.Sprintf("%s-export-%s.zip", slug, now.Format("20060102-150405"))
	report(100, "ok", fmt.Sprintf("✓ 导出完成：%s（%s）", filename, formatHumanBytes(info.Size())))
	return &Result{
		Manifest:    manifest,
		Filename:    filename,
		StoragePath: storageName,
		SizeBytes:   info.Size(),
	}, nil
}

func (e *Exporter) exportSource(
	ctx context.Context,
	zw *zip.Writer,
	proj domain.Project,
	requested bool,
	status *domain.ExportItemStatus,
	report ProgressFunc,
) error {
	status.Requested = requested
	if !requested {
		status.Status = "skipped"
		status.Reason = "未勾选源码导出"
		report(35, "dim", "已跳过源码导出（未勾选）")
		return nil
	}
	if !proj.IsManaged() {
		status.Status = "skipped"
		status.Reason = "项目绑定外部 Git 仓库，按归属原则跳过源码导出"
		report(35, "info", "项目使用外部 Git 仓库，已按归属原则跳过源码打包（仓库地址已记入清单）")
		return nil
	}

	managedRoot := storage.RepositoriesDir()
	repoDir, err := storage.RepositoryDir(proj.OrganizationID, proj.Slug)
	if err != nil {
		return fmt.Errorf("解析托管源码目录失败: %w", err)
	}
	relCheck, relErr := filepath.Rel(managedRoot, repoDir)
	if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return fmt.Errorf("托管源码目录越界，拒绝导出")
	}
	st, statErr := os.Stat(repoDir)
	if statErr != nil || !st.IsDir() {
		status.Status = "skipped"
		status.Reason = "平台托管源码目录尚未初始化"
		report(35, "info", "平台托管源码目录尚未初始化，已跳过源码打包")
		return nil
	}

	fileCount := 0
	var totalBytes int64
	walkErr := filepath.WalkDir(repoDir, func(p string, d os.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := d.Name()
		if d.IsDir() {
			// 保留 .git 完整提交历史；仅跳过体量庞大的可重装依赖缓存与构建输出目录。
			if name == "node_modules" || name == ".next" {
				return filepath.SkipDir
			}
			return nil
		}
		// 跳过符号链接，防止将链接目标（可能指向宿主机敏感文件）打入压缩包。
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(repoDir, p)
		if err != nil {
			return err
		}
		archivePath := path.Join("source", filepath.ToSlash(rel))
		srcFile, err := os.Open(p)
		if err != nil {
			return err
		}
		info, serr := srcFile.Stat()
		if serr != nil || info.IsDir() {
			_ = srcFile.Close()
			return nil
		}
		hdr, herr := zip.FileInfoHeader(info)
		if herr != nil {
			_ = srcFile.Close()
			return herr
		}
		hdr.Name = archivePath
		hdr.Method = zip.Deflate
		fw, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = srcFile.Close()
			return err
		}
		n, copyErr := io.Copy(fw, srcFile)
		_ = srcFile.Close()
		if copyErr != nil {
			return copyErr
		}
		fileCount++
		totalBytes += n
		return nil
	})
	if walkErr != nil {
		return fmt.Errorf("打包平台托管源码失败: %w", walkErr)
	}

	status.Status = "included"
	status.Details = map[string]any{
		"archive_dir":      "source/",
		"includes_git":     true,
		"file_count":       fileCount,
		"uncompressed_len": totalBytes,
	}
	report(42, "ok", fmt.Sprintf("✓ 已打包平台托管源码（含 .git 历史，共 %d 个文件）", fileCount))
	return nil
}

func (e *Exporter) exportRequirements(
	ctx context.Context,
	zw *zip.Writer,
	proj domain.Project,
	reqs []domain.Requirement,
	requested bool,
	status *domain.ExportItemStatus,
	report ProgressFunc,
) error {
	status.Requested = requested
	if !requested {
		status.Status = "skipped"
		status.Reason = "未勾选需求列表导出"
		report(60, "dim", "已跳过需求列表导出（未勾选）")
		return nil
	}

	sorted := slices.Clone(reqs)
	slices.SortFunc(sorted, func(a, b domain.Requirement) int {
		return cmp.Compare(a.SeqNumber, b.SeqNumber)
	})

	now := timeutil.Now()
	var indexBuf strings.Builder
	fmt.Fprintf(&indexBuf, "# %s 需求列表\n\n", proj.Name)
	fmt.Fprintf(&indexBuf, "- 项目标识：`%s`\n", proj.Slug)
	fmt.Fprintf(&indexBuf, "- 导出时间：%s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&indexBuf, "- 需求总数：%d\n\n", len(sorted))
	if len(sorted) == 0 {
		indexBuf.WriteString("当前项目暂无需求记录。\n")
	} else {
		indexBuf.WriteString("| 编号 | 标题 | 状态 | 版本标签 | 创建时间 | 详情文档 |\n")
		indexBuf.WriteString("| :--- | :--- | :--- | :--- | :--- | :--- |\n")
	}

	jsonList := make([]exportedRequirementJSON, 0, len(sorted))
	attachmentCount := 0

	for _, r := range sorted {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		reqCode := fmt.Sprintf("REQ-%03d", r.SeqNumber)
		safeTitle := sanitizeFilenameSlug(r.Title, 40)
		mdFileName := reqCode + ".md"
		if safeTitle != "" {
			mdFileName = fmt.Sprintf("%s-%s.md", reqCode, safeTitle)
		}
		mdArchivePath := path.Join("requirements", mdFileName)

		atts, err := e.repo.ListRequirementAttachments(ctx, proj.OrganizationID, r.ID)
		if err != nil {
			return fmt.Errorf("读取需求 #%d 附件失败: %w", r.SeqNumber, err)
		}

		usedNames := make(map[string]int)
		exportedAtts := make([]exportedAttachmentJSON, 0, len(atts))
		for _, att := range atts {
			attItem := exportedAttachmentJSON{
				Name:          att.Name,
				Kind:          att.Kind,
				MimeType:      att.MimeType,
				SizeBytes:     att.SizeBytes,
				ExtractedText: att.ExtractedText,
			}
			if raw, ok := decodeAttachmentBase64(att.ContentBase64); ok && len(raw) > 0 {
				attName := uniqueAttachmentName(sanitizeAttachmentFilename(att.Name), usedNames)
				attArchivePath := path.Join("requirements", "attachments", reqCode, attName)
				if _, werr := writeZipBytes(zw, attArchivePath, raw, att.CreatedAt); werr != nil {
					return fmt.Errorf("写入需求 #%d 附件 %s 失败: %w", r.SeqNumber, att.Name, werr)
				}
				attItem.ArchivePath = attArchivePath
				attachmentCount++
			}
			exportedAtts = append(exportedAtts, attItem)
		}

		mdBytes := renderRequirementMarkdown(r, exportedAtts)
		if _, err := writeZipBytes(zw, mdArchivePath, mdBytes, r.UpdatedAt); err != nil {
			return fmt.Errorf("写入需求 #%d Markdown 失败: %w", r.SeqNumber, err)
		}

		fmt.Fprintf(&indexBuf, "| #%d | %s | `%s` | %s | %s | [%s](./%s) |\n",
			r.SeqNumber,
			escapeMarkdownTableCell(r.Title),
			r.Status,
			escapeMarkdownTableCell(r.ReleaseTag),
			timeutil.InLocal(r.CreatedAt).Format("2006-01-02 15:04"),
			mdFileName,
			mdFileName,
		)

		jsonList = append(jsonList, exportedRequirementJSON{
			SeqNumber:          r.SeqNumber,
			Title:              r.Title,
			Description:        r.Description,
			Status:             r.Status,
			ClarifiedPRD:       r.ClarifiedPRD,
			AcceptanceCriteria: r.AcceptanceCriteria,
			BusinessSummary:    r.BusinessSummary,
			BranchName:         r.BranchName,
			PRNumber:           r.PRNumber,
			PRURL:              r.PRURL,
			ReleaseTag:         r.ReleaseTag,
			MarkdownPath:       mdArchivePath,
			Attachments:        exportedAtts,
			CreatedAt:          r.CreatedAt,
			AcceptedAt:         r.AcceptedAt,
			DeployedAt:         r.DeployedAt,
		})
	}

	if _, err := writeZipBytes(zw, "requirements/index.md", []byte(indexBuf.String()), now); err != nil {
		return fmt.Errorf("写入需求总览 index.md 失败: %w", err)
	}
	jsonBytes, err := json.MarshalIndent(jsonList, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化需求 JSON 失败: %w", err)
	}
	if _, err := writeZipBytes(zw, "requirements/requirements.json", jsonBytes, now); err != nil {
		return fmt.Errorf("写入 requirements.json 失败: %w", err)
	}

	status.Status = "included"
	status.Details = map[string]any{
		"requirement_count": len(sorted),
		"attachment_count":  attachmentCount,
		"index_path":        "requirements/index.md",
		"json_path":         "requirements/requirements.json",
	}
	report(65, "ok", fmt.Sprintf("✓ 已导出 %d 条需求文档与 %d 个附件", len(sorted), attachmentCount))
	return nil
}

func (e *Exporter) exportManagedData(
	ctx context.Context,
	zw *zip.Writer,
	proj domain.Project,
	resources []domain.ProjectResource,
	requested bool,
	results *[]domain.ExportDataResourceResult,
	report ProgressFunc,
) error {
	if len(resources) == 0 {
		report(88, "dim", "项目未配置存储资源，跳过数据导出")
		return nil
	}

	usedResNames := make(map[string]int)
	includedCount := 0

	for idx, res := range resources {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		entry := domain.ExportDataResourceResult{
			ResourceID:    res.ID,
			Name:          res.Name,
			Engine:        res.Engine,
			ProvisionMode: res.ProvisionMode,
		}
		if !requested {
			entry.Status = "skipped"
			entry.Reason = "未勾选托管数据导出"
			*results = append(*results, entry)
			continue
		}
		if !docker.IsPlatformManagedResource(res) {
			entry.Status = "skipped"
			entry.Reason = "外部接入数据源，按归属原则跳过导出"
			*results = append(*results, entry)
			report(75, "info", fmt.Sprintf("跳过外部数据源：%s（%s）", res.Name, res.Engine))
			continue
		}
		engine := docker.NormalizeManagedEngine(res.Engine)
		if engine == "" {
			entry.Status = "skipped"
			entry.Reason = "暂不支持导出该托管存储引擎"
			*results = append(*results, entry)
			continue
		}
		if e.managedExporter == nil {
			return fmt.Errorf("未启用 Docker 托管存储驱动，无法导出平台托管数据资源 %s（%s）", res.Name, engine)
		}

		safeResName := uniqueAttachmentName(sanitizeFilenameSlug(res.Name, 32), usedResNames)
		if safeResName == "" {
			safeResName = fmt.Sprintf("%s-%d", engine, idx+1)
		}
		report(75+min(12, idx*3), "info", fmt.Sprintf("正在导出平台托管 %s：%s...", engine, res.Name))

		var archiveRoot string
		switch engine {
		case "postgres":
			archiveRoot = path.Join("data", "postgres", safeResName+".sql")
		case "redis":
			archiveRoot = path.Join("data", "redis", safeResName)
		case "minio":
			archiveRoot = path.Join("data", "minio", safeResName)
		}

		files, sizeBytes, err := e.managedExporter.ExportManagedResource(ctx, proj.OrganizationID, proj.ID, res, func(relPath string, r io.Reader) (int64, error) {
			target := archiveRoot
			if engine != "postgres" {
				target = path.Join(archiveRoot, strings.TrimPrefix(path.Clean("/"+relPath), "/"))
			}
			return writeZipStream(zw, target, r, timeutil.Now())
		})
		if err != nil {
			if errors.Is(err, docker.ErrResourceNotInitialized) {
				entry.Status = "skipped"
				entry.Reason = "平台托管实例尚未初始化，暂无业务数据"
				*results = append(*results, entry)
				report(80, "dim", fmt.Sprintf("托管 %s（%s）尚未初始化数据卷，已跳过", engine, res.Name))
				continue
			}
			// 已存在数据卷但导出失败时直接报错中止，避免静默漏数据。
			return fmt.Errorf("导出平台托管 %s（%s）失败: %w", engine, res.Name, err)
		}

		entry.Status = "included"
		entry.ArchivePath = archiveRoot
		entry.FileCount = files
		entry.SizeBytes = sizeBytes
		*results = append(*results, entry)
		includedCount++
		report(86, "ok", fmt.Sprintf("✓ 已导出平台托管 %s（%s，%d 个文件，%s）", engine, res.Name, files, formatHumanBytes(sizeBytes)))
	}

	if requested && includedCount == 0 {
		report(88, "info", "未检测到已初始化的平台托管数据，已完成存储检查")
	}
	return nil
}

func renderRequirementMarkdown(r domain.Requirement, atts []exportedAttachmentJSON) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# #%d %s\n\n", r.SeqNumber, r.Title)
	fmt.Fprintf(&b, "- **状态**：`%s`\n", r.Status)
	fmt.Fprintf(&b, "- **创建时间**：%s\n", timeutil.InLocal(r.CreatedAt).Format(time.RFC3339))
	if r.AcceptedAt != nil {
		fmt.Fprintf(&b, "- **验收通过时间**：%s\n", timeutil.InLocal(*r.AcceptedAt).Format(time.RFC3339))
	}
	if r.DeployedAt != nil {
		fmt.Fprintf(&b, "- **上线时间**：%s\n", timeutil.InLocal(*r.DeployedAt).Format(time.RFC3339))
	}
	if strings.TrimSpace(r.BranchName) != "" {
		fmt.Fprintf(&b, "- **关联分支**：`%s`\n", r.BranchName)
	}
	if strings.TrimSpace(r.ReleaseTag) != "" {
		fmt.Fprintf(&b, "- **版本标签**：`%s`\n", r.ReleaseTag)
	}
	if strings.TrimSpace(r.PRURL) != "" {
		fmt.Fprintf(&b, "- **Pull Request**：%s\n", r.PRURL)
	}

	writeSection := func(heading, content string) {
		content = strings.TrimSpace(content)
		if content == "" {
			return
		}
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", heading, content)
	}
	writeSection("需求描述", r.Description)
	writeSection("澄清后的 PRD", r.ClarifiedPRD)
	writeSection("验收标准", r.AcceptanceCriteria)
	writeSection("业务总结", r.BusinessSummary)

	if len(atts) > 0 {
		b.WriteString("\n## 附件\n\n")
		for _, a := range atts {
			if a.ArchivePath != "" {
				relFromReq := strings.TrimPrefix(a.ArchivePath, "requirements/")
				fmt.Fprintf(&b, "- [%s](./%s)（%s，%s）\n", a.Name, relFromReq, a.MimeType, formatHumanBytes(a.SizeBytes))
			} else {
				fmt.Fprintf(&b, "- %s（%s）\n", a.Name, a.MimeType)
			}
		}
	}
	return []byte(b.String())
}

func writeZipBytes(zw *zip.Writer, name string, data []byte, modTime time.Time) (int64, error) {
	return writeZipStream(zw, name, bytes.NewReader(data), modTime)
}

func writeZipStream(zw *zip.Writer, name string, r io.Reader, modTime time.Time) (int64, error) {
	if modTime.IsZero() {
		modTime = timeutil.Now()
	} else {
		modTime = timeutil.InLocal(modTime)
	}
	hdr := &zip.FileHeader{
		Name:     strings.TrimPrefix(filepath.ToSlash(name), "/"),
		Method:   zip.Deflate,
		Modified: modTime,
	}
	fw, err := zw.CreateHeader(hdr)
	if err != nil {
		return 0, err
	}
	return io.Copy(fw, r)
}

func decodeAttachmentBase64(raw string) ([]byte, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	if strings.HasPrefix(s, "data:") {
		if idx := strings.Index(s, ","); idx >= 0 {
			s = s[idx+1:]
		}
	}
	if decoded, err := base64.StdEncoding.DecodeString(s); err == nil {
		return decoded, true
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return decoded, true
	}
	return nil, false
}

func sanitizeFilenameSlug(s string, maxRunes int) string {
	var b strings.Builder
	prevDash := false
	count := 0
	for _, r := range strings.TrimSpace(s) {
		if count >= maxRunes {
			break
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
			count++
		} else if !prevDash && b.Len() > 0 {
			b.WriteRune('-')
			prevDash = true
			count++
		}
	}
	return strings.Trim(b.String(), "-")
}

func sanitizeAttachmentFilename(name string) string {
	base := filepath.Base(strings.TrimSpace(strings.ReplaceAll(name, "\\", "/")))
	if base == "" || base == "." || base == ".." || base == "/" {
		return "attachment.bin"
	}
	var b strings.Builder
	for _, r := range base {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteRune('_')
		default:
			if r >= 32 {
				b.WriteRune(r)
			}
		}
	}
	res := strings.TrimSpace(b.String())
	if res == "" || res == "." || res == ".." {
		return "attachment.bin"
	}
	return res
}

func uniqueAttachmentName(name string, used map[string]int) string {
	if name == "" {
		return ""
	}
	key := strings.ToLower(name)
	n := used[key]
	used[key] = n + 1
	if n == 0 {
		return name
	}
	ext := path.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	return fmt.Sprintf("%s-%d%s", stem, n+1, ext)
}

func escapeMarkdownTableCell(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.TrimSpace(s)
}

func formatHumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit && exp < 3; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}
