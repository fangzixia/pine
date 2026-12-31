package worker

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"pine/internal/domain"
	"pine/internal/exporter"
	"pine/internal/storage"
	"pine/internal/timeutil"
)

const (
	// exportRetentionTTL 控制项目导出临时归档在磁盘上的默认保留时长（24 小时）。
	exportRetentionTTL = 24 * time.Hour
	// exportCleanupInterval 控制后台清理过期导出归档的巡检周期。
	exportCleanupInterval = 30 * time.Minute
)

func (w *Worker) runExport(ctx context.Context, job domain.Job) {
	logFn := func(kind, text string) {
		_, _ = w.deps.Repo.AppendJobLog(ctx, job.ID, kind, text)
	}
	exportID, _ := job.Payload["export_id"].(string)
	exportID = strings.TrimSpace(exportID)
	if exportID == "" {
		logFn("err", "导出任务缺少 export_id 参数")
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, "导出任务缺少 export_id 参数")
		return
	}

	expRec, err := w.deps.Repo.GetProjectExport(ctx, job.OrganizationID, exportID)
	if err != nil {
		logFn("err", "读取项目导出记录失败: "+err.Error())
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, err.Error())
		return
	}

	_ = w.deps.Repo.UpdateProjectExportState(ctx, exportID, "running", domain.ProjectExportManifest{}, "", "", 0, "", nil)

	var managedExp exporter.ManagedResourceExporter
	if w.deps.Sandbox != nil {
		if drv, derr := w.deps.Sandbox.Driver("docker"); derr == nil {
			if me, ok := drv.(exporter.ManagedResourceExporter); ok {
				managedExp = me
			}
		}
	}

	svc := exporter.New(w.deps.Repo, managedExp)
	res, err := svc.Export(ctx, exporter.Request{
		ExportID:       exportID,
		OrganizationID: job.OrganizationID,
		ProjectID:      job.ProjectID,
		Options:        expRec.Options,
		OnProgress: func(progress int, kind, text string) {
			logFn(kind, text)
			if progress > 0 && progress < 100 {
				_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "running", progress, "")
			}
		},
	})
	if err != nil {
		errMsg := err.Error()
		logFn("err", "✗ 项目导出失败: "+errMsg)
		_ = w.deps.Repo.UpdateProjectExportState(ctx, exportID, "failed", domain.ProjectExportManifest{}, "", "", 0, errMsg, nil)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, errMsg)
		return
	}

	expiresAt := timeutil.Now().Add(exportRetentionTTL)
	if uerr := w.deps.Repo.UpdateProjectExportState(
		ctx,
		exportID,
		"succeeded",
		res.Manifest,
		res.Filename,
		res.StoragePath,
		res.SizeBytes,
		"",
		&expiresAt,
	); uerr != nil {
		errMsg := fmt.Sprintf("保存导出结果元数据失败: %v", uerr)
		logFn("err", errMsg)
		_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "failed", 100, errMsg)
		return
	}

	_ = w.deps.Repo.UpdateJobState(ctx, job.ID, "succeeded", 100, "")
}

// exportCleanupLoop 定期扫描已过期的临时导出归档，删除磁盘文件并更新数据库状态，避免磁盘空间无限增长。
func (w *Worker) exportCleanupLoop(ctx context.Context) {
	w.cleanupExpiredExports(ctx)
	ticker := time.NewTicker(exportCleanupInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.cleanupExpiredExports(ctx)
		}
	}
}

func (w *Worker) cleanupExpiredExports(ctx context.Context) {
	if w.deps.Repo == nil {
		return
	}
	expired, err := w.deps.Repo.ListExpiredProjectExports(ctx, timeutil.Now())
	if err != nil {
		if w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "查询过期项目导出归档失败", "error", err)
		}
		return
	}
	for _, exp := range expired {
		if base := filepath.Base(strings.TrimSpace(exp.StoragePath)); base != "" && base != "." && base != ".." {
			if dir, derr := storage.ExportDir(exp.OrganizationID); derr == nil {
				fullPath := filepath.Join(dir, base)
				if rel, rerr := filepath.Rel(dir, fullPath); rerr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					if rerr := os.Remove(fullPath); rerr != nil && !os.IsNotExist(rerr) && w.deps.Logger != nil {
						w.deps.Logger.WarnContext(ctx, "清理过期项目导出文件失败", "export_id", exp.ID, "error", rerr)
						continue
					}
				}
			}
		}
		if merr := w.deps.Repo.MarkProjectExportExpired(ctx, exp.ID); merr != nil && w.deps.Logger != nil {
			w.deps.Logger.WarnContext(ctx, "更新过期导出记录状态失败", "export_id", exp.ID, "error", merr)
		}
	}
}
