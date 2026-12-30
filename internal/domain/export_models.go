package domain

import "time"

// ProjectExportOptions 描述一次项目导出任务勾选包含的资产维度。
type ProjectExportOptions struct {
	IncludeSource       bool `json:"include_source"`
	IncludeRequirements bool `json:"include_requirements"`
	IncludeData         bool `json:"include_data"`
}

// ExportItemStatus 描述单个导出维度（源码或需求列表）的导出结果状态与说明。
type ExportItemStatus struct {
	Requested bool           `json:"requested"`
	Status    string         `json:"status"` // included | skipped | failed
	Reason    string         `json:"reason,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

// ExportDataResourceResult 描述单个项目存储资源在导出包中的处理结果。
type ExportDataResourceResult struct {
	ResourceID    string `json:"resource_id"`
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	ProvisionMode string `json:"provision_mode"`
	Status        string `json:"status"` // included | skipped | failed
	Reason        string `json:"reason,omitempty"`
	ArchivePath   string `json:"archive_path,omitempty"`
	FileCount     int    `json:"file_count,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
}

// ExportProjectSnapshot 记录写入导出清单 manifest.json 的项目基础属性（不含任何密钥或平台内部过程数据）。
type ExportProjectSnapshot struct {
	ID                   string                   `json:"id"`
	Slug                 string                   `json:"slug"`
	Name                 string                   `json:"name"`
	Description          string                   `json:"description,omitempty"`
	ProjectType          string                   `json:"project_type"`
	TechStack            []string                 `json:"tech_stack,omitempty"`
	ManagedMode          bool                     `json:"managed_mode"`
	DefaultBranch        string                   `json:"default_branch"`
	ExternalRepositories []ExportExternalRepoInfo `json:"external_repositories,omitempty"`
}

// ExportExternalRepoInfo 记录外部 Git 仓库的公开定位信息（跳过源码导出时写入清单备查）。
type ExportExternalRepoInfo struct {
	Name      string `json:"name"`
	RepoURL   string `json:"repo_url"`
	MountPath string `json:"mount_path,omitempty"`
	IsPrimary bool   `json:"is_primary"`
}

// ProjectExportManifest 表示项目导出压缩包根目录 manifest.json 的完整结构。
type ProjectExportManifest struct {
	SchemaVersion string                     `json:"schema_version"`
	ExportedAt    time.Time                  `json:"exported_at"`
	Project       ExportProjectSnapshot      `json:"project"`
	Source        ExportItemStatus           `json:"source"`
	Requirements  ExportItemStatus           `json:"requirements"`
	Data          []ExportDataResourceResult `json:"data"`
}

// ProjectExport 表示数据库持久化的一条项目异步导出任务与临时归档记录。
type ProjectExport struct {
	ID             string                `json:"id"`
	OrganizationID string                `json:"organization_id"`
	ProjectID      string                `json:"project_id"`
	JobID          string                `json:"job_id,omitempty"`
	CreatedBy      string                `json:"created_by,omitempty"`
	Status         string                `json:"status"` // queued | running | succeeded | failed | expired
	Options        ProjectExportOptions  `json:"options"`
	Manifest       ProjectExportManifest `json:"manifest"`
	Filename       string                `json:"filename,omitempty"`
	StoragePath    string                `json:"-"` // 仅服务端内部使用，不对外暴露服务器文件路径
	SizeBytes      int64                 `json:"size_bytes"`
	ErrorMessage   string                `json:"error_message,omitempty"`
	ExpiresAt      *time.Time            `json:"expires_at,omitempty"`
	CreatedAt      time.Time             `json:"created_at"`
	FinishedAt     *time.Time            `json:"finished_at,omitempty"`
}
