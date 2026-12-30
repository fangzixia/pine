package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/db"
	"pine/internal/domain"
)

// CreateProjectExport 在同一事务中创建导出记录与异步导出任务（jobs.kind = export），避免任务抢跑读不到导出记录。
func (p *PGStore) CreateProjectExport(ctx context.Context, exp domain.ProjectExport, jobTitle string) (domain.ProjectExport, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.ProjectExport{}, "", fmt.Errorf("开启项目导出事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	now := time.Now()
	if exp.ID == "" {
		exp.ID = db.NewUUIDv7()
	}
	jobID := db.NewUUIDv7()
	exp.JobID = jobID
	exp.Status = "queued"
	exp.CreatedAt = now

	if strings.TrimSpace(jobTitle) == "" {
		jobTitle = "项目导出打包"
	}
	payloadBytes, _ := json.Marshal(map[string]any{
		"export_id":            exp.ID,
		"include_source":       exp.Options.IncludeSource,
		"include_requirements": exp.Options.IncludeRequirements,
		"include_data":         exp.Options.IncludeData,
	})
	if _, err := tx.Exec(ctx, `
		INSERT INTO jobs (id, organization_id, project_id, kind, title, payload, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'export', $4, $5, 'queued')
	`, jobID, exp.OrganizationID, exp.ProjectID, jobTitle, payloadBytes); err != nil {
		return domain.ProjectExport{}, "", fmt.Errorf("创建项目导出后台任务失败: %w", err)
	}

	optsBytes, _ := json.Marshal(exp.Options)
	if _, err := tx.Exec(ctx, `
		INSERT INTO project_exports (id, organization_id, project_id, job_id, created_by, status, options, created_at)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, NULLIF($5, '')::uuid, 'queued', $6, $7)
	`, exp.ID, exp.OrganizationID, exp.ProjectID, jobID, exp.CreatedBy, optsBytes, now); err != nil {
		return domain.ProjectExport{}, "", fmt.Errorf("创建项目导出记录失败: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.ProjectExport{}, "", fmt.Errorf("提交项目导出事务失败: %w", err)
	}

	p.publishJobState(domain.Job{
		ID:             jobID,
		OrganizationID: exp.OrganizationID,
		ProjectID:      exp.ProjectID,
		Kind:           "export",
		Title:          jobTitle,
		Status:         "queued",
		CreatedAt:      now,
	})
	return exp, jobID, nil
}

// GetProjectExport 按组织隔离查询单条项目导出记录。
func (p *PGStore) GetProjectExport(ctx context.Context, orgID, exportID string) (domain.ProjectExport, error) {
	row := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(job_id::text, ''), COALESCE(created_by::text, ''),
		       status, options, manifest, filename, storage_path, size_bytes, error_message, expires_at, created_at, finished_at
		FROM project_exports
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, exportID, orgID)
	exp, err := scanProjectExport(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ProjectExport{}, apperr.NotFound("导出记录不存在")
		}
		return domain.ProjectExport{}, err
	}
	return exp, nil
}

// ListProjectExports 查询指定项目最近的导出记录列表（按创建时间倒序）。
func (p *PGStore) ListProjectExports(ctx context.Context, orgID, projectID string, limit int) ([]domain.ProjectExport, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(job_id::text, ''), COALESCE(created_by::text, ''),
		       status, options, manifest, filename, storage_path, size_bytes, error_message, expires_at, created_at, finished_at
		FROM project_exports
		WHERE organization_id = $1::uuid AND project_id = $2::uuid
		ORDER BY created_at DESC
		LIMIT $3
	`, orgID, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.ProjectExport, 0)
	for rows.Next() {
		exp, err := scanProjectExport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, exp)
	}
	return out, rows.Err()
}

// UpdateProjectExportState 更新导出记录状态、清单、归档文件信息与过期时间。
func (p *PGStore) UpdateProjectExportState(
	ctx context.Context,
	exportID, status string,
	manifest domain.ProjectExportManifest,
	filename, storagePath string,
	sizeBytes int64,
	errMsg string,
	expiresAt *time.Time,
) error {
	manifestBytes, _ := json.Marshal(manifest)
	var finishedAt *time.Time
	if status == "succeeded" || status == "failed" || status == "expired" {
		now := time.Now()
		finishedAt = &now
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE project_exports
		SET status = $2,
		    manifest = CASE WHEN $3::jsonb <> '{}'::jsonb THEN $3::jsonb ELSE manifest END,
		    filename = CASE WHEN $4 <> '' THEN $4 ELSE filename END,
		    storage_path = CASE WHEN $5 <> '' THEN $5 ELSE storage_path END,
		    size_bytes = CASE WHEN $6 > 0 THEN $6 ELSE size_bytes END,
		    error_message = $7,
		    expires_at = COALESCE($8, expires_at),
		    finished_at = COALESCE($9, finished_at)
		WHERE id = $1::uuid
	`, exportID, status, manifestBytes, filename, storagePath, sizeBytes, errMsg, expiresAt, finishedAt)
	if err != nil {
		return fmt.Errorf("更新项目导出状态失败: %w", err)
	}
	return nil
}

// ListExpiredProjectExports 查询已到过期时间但尚未清理的项目导出归档记录。
func (p *PGStore) ListExpiredProjectExports(ctx context.Context, now time.Time) ([]domain.ProjectExport, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(job_id::text, ''), COALESCE(created_by::text, ''),
		       status, options, manifest, filename, storage_path, size_bytes, error_message, expires_at, created_at, finished_at
		FROM project_exports
		WHERE status = 'succeeded' AND expires_at IS NOT NULL AND expires_at <= $1
		ORDER BY expires_at ASC
		LIMIT 100
	`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ProjectExport
	for rows.Next() {
		exp, err := scanProjectExport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, exp)
	}
	return out, rows.Err()
}

// MarkProjectExportExpired 将已删除磁盘文件的导出记录标记为 expired 并清空存储路径。
func (p *PGStore) MarkProjectExportExpired(ctx context.Context, exportID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE project_exports
		SET status = 'expired',
		    storage_path = ''
		WHERE id = $1::uuid AND status = 'succeeded'
	`, exportID)
	return err
}

func scanProjectExport(row pgx.Row) (domain.ProjectExport, error) {
	var exp domain.ProjectExport
	var optsRaw, manifestRaw []byte
	err := row.Scan(
		&exp.ID, &exp.OrganizationID, &exp.ProjectID, &exp.JobID, &exp.CreatedBy,
		&exp.Status, &optsRaw, &manifestRaw, &exp.Filename, &exp.StoragePath,
		&exp.SizeBytes, &exp.ErrorMessage, &exp.ExpiresAt, &exp.CreatedAt, &exp.FinishedAt,
	)
	if err != nil {
		return domain.ProjectExport{}, err
	}
	_ = json.Unmarshal(optsRaw, &exp.Options)
	_ = json.Unmarshal(manifestRaw, &exp.Manifest)
	return exp, nil
}
