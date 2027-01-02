package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/apperr"
	"pine/internal/db"
	"pine/internal/domain"
)

// ListProjects 返回指定组织下未删除的全部项目及其关联仓库。
func (p *PGStore) ListProjects(ctx context.Context, orgID string) ([]domain.Project, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, slug, name, description, project_type, avatar_color, tech_stack,
		       repo_provider, default_branch, branch_prefix, repo_auth_type, COALESCE(git_secret_id::text, ''),
		       last_commit_sha, last_synced_at, runtime_image, install_cmd, build_cmd, test_cmd,
		       dockerfile_mode, coding_guidelines, managed_mode, template_id, detected_summary,
		       agent_mode, agent_cli_driver, COALESCE(llm_provider_id::text, ''), llm_model_override, created_at, updated_at
		FROM projects WHERE organization_id = $1::uuid AND deleted_at IS NULL ORDER BY updated_at DESC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	repoMap, _ := p.listRepositoriesByOrg(ctx, orgID)
	var out []domain.Project
	for rows.Next() {
		proj, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		proj.Repositories = repoMap[proj.ID]
		out = append(out, proj)
	}
	return out, rows.Err()
}

func scanProject(row pgx.Row) (domain.Project, error) {
	var proj domain.Project
	var stackRaw []byte
	err := row.Scan(
		&proj.ID, &proj.OrganizationID, &proj.Slug, &proj.Name, &proj.Description, &proj.ProjectType, &proj.AvatarColor, &stackRaw,
		&proj.RepoProvider, &proj.DefaultBranch, &proj.BranchPrefix, &proj.RepoAuthType, &proj.GitSecretID,
		&proj.LastCommitSHA, &proj.LastSyncedAt, &proj.RuntimeImage, &proj.InstallCmd, &proj.BuildCmd, &proj.TestCmd,
		&proj.DockerfileMode, &proj.CodingGuidelines, &proj.ManagedMode, &proj.TemplateID, &proj.DetectedSummary,
		&proj.AgentMode, &proj.AgentCLIDriver, &proj.LLMProviderID, &proj.LLMModelOverride, &proj.CreatedAt, &proj.UpdatedAt,
	)
	if err != nil {
		return domain.Project{}, err
	}
	_ = json.Unmarshal(stackRaw, &proj.TechStack)
	return proj, nil
}

// ProjectSlugExists 检查活跃项目 slug 是否已在全平台被占用（不限于当前组织）。
func (p *PGStore) ProjectSlugExists(ctx context.Context, slug string) (bool, error) {
	var exists bool
	if err := p.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE slug = $1 AND deleted_at IS NULL)`, slug).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

// GetProjectBySlug 按全平台唯一的活跃项目 slug 定位项目，供公开托管入口 /apps/{slug} 解析所属租户。
// 同步校验所属组织处于 active 且未删除状态，避免停用或删除组织的托管应用继续对外服务。
func (p *PGStore) GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	proj, err := scanProject(p.pool.QueryRow(ctx, `
		SELECT p.id::text, p.organization_id::text, p.slug, p.name, p.description, p.project_type, p.avatar_color, p.tech_stack,
		       p.repo_provider, p.default_branch, p.branch_prefix, p.repo_auth_type, COALESCE(p.git_secret_id::text, ''),
		       p.last_commit_sha, p.last_synced_at, p.runtime_image, p.install_cmd, p.build_cmd, p.test_cmd,
		       p.dockerfile_mode, p.coding_guidelines, p.managed_mode, p.template_id, p.detected_summary,
		       p.agent_mode, p.agent_cli_driver, COALESCE(p.llm_provider_id::text, ''), p.llm_model_override, p.created_at, p.updated_at
		FROM projects p
		JOIN organizations o ON o.id = p.organization_id
		WHERE p.slug = $1 AND p.deleted_at IS NULL AND o.deleted_at IS NULL AND o.status = 'active'
	`, slug))
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.Project{}, apperr.NotFound("项目不存在")
		}
		return domain.Project{}, err
	}
	return proj, nil
}

// GetProjectByActiveDomain 按已激活的自定义域名（project_domains.status = 'active'）定位所属活跃项目。
// 同步校验项目未删除且所属组织处于 active 状态，避免已停用组织的自定义域名继续对外服务。
func (p *PGStore) GetProjectByActiveDomain(ctx context.Context, hostname string) (domain.Project, error) {
	hostname = strings.ToLower(strings.TrimSpace(hostname))
	if hostname == "" {
		return domain.Project{}, apperr.NotFound("域名绑定不存在")
	}
	proj, err := scanProject(p.pool.QueryRow(ctx, `
		SELECT p.id::text, p.organization_id::text, p.slug, p.name, p.description, p.project_type, p.avatar_color, p.tech_stack,
		       p.repo_provider, p.default_branch, p.branch_prefix, p.repo_auth_type, COALESCE(p.git_secret_id::text, ''),
		       p.last_commit_sha, p.last_synced_at, p.runtime_image, p.install_cmd, p.build_cmd, p.test_cmd,
		       p.dockerfile_mode, p.coding_guidelines, p.managed_mode, p.template_id, p.detected_summary,
		       p.agent_mode, p.agent_cli_driver, COALESCE(p.llm_provider_id::text, ''), p.llm_model_override, p.created_at, p.updated_at
		FROM project_domains pd
		JOIN projects p ON p.id = pd.project_id AND p.organization_id = pd.organization_id
		JOIN organizations o ON o.id = p.organization_id
		WHERE pd.hostname = $1 AND pd.status = 'active'
		  AND p.deleted_at IS NULL AND o.deleted_at IS NULL AND o.status = 'active'
		LIMIT 1
	`, hostname))
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.Project{}, apperr.NotFound("域名绑定不存在")
		}
		return domain.Project{}, err
	}
	return proj, nil
}

// GetProjectDetail 查询单个项目的完整详情（含环境、资源、环境变量、部署目标与仓库列表）。
func (p *PGStore) GetProjectDetail(ctx context.Context, orgID, projectID string) (*ProjectDetail, error) {
	proj, err := scanProject(p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, slug, name, description, project_type, avatar_color, tech_stack,
		       repo_provider, default_branch, branch_prefix, repo_auth_type, COALESCE(git_secret_id::text, ''),
		       last_commit_sha, last_synced_at, runtime_image, install_cmd, build_cmd, test_cmd,
		       dockerfile_mode, coding_guidelines, managed_mode, template_id, detected_summary,
		       agent_mode, agent_cli_driver, COALESCE(llm_provider_id::text, ''), llm_model_override, created_at, updated_at
		FROM projects WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, projectID, orgID))
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("项目不存在")
		}
		return nil, err
	}
	proj.Repositories, _ = p.listRepositoriesByProject(ctx, orgID, projectID)

	det := &ProjectDetail{Project: proj}
	envRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, name, kind, url, port, replicas, cpu, memory_mb, status, COALESCE(current_deployment_id::text, ''), created_at
		FROM project_environments WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at
	`, projectID, orgID)
	if err == nil {
		defer envRows.Close()
		for envRows.Next() {
			var e domain.ProjectEnvironment
			if envRows.Scan(&e.ID, &e.OrganizationID, &e.ProjectID, &e.Name, &e.Kind, &e.URL, &e.Port, &e.Replicas, &e.CPU, &e.MemoryMB, &e.Status, &e.CurrentDeploymentID, &e.CreatedAt) == nil {
				det.Environments = append(det.Environments, e)
			}
		}
	}

	resRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(environment_id::text, ''), name, resource_type, engine, purpose, version, provision_mode, env_inject_key, migrate_cmd, config, COALESCE(secret_id::text, ''), health, created_at
		FROM project_resources WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at
	`, projectID, orgID)
	if err == nil {
		defer resRows.Close()
		for resRows.Next() {
			var r domain.ProjectResource
			var cfgRaw []byte
			if resRows.Scan(&r.ID, &r.OrganizationID, &r.ProjectID, &r.EnvironmentID, &r.Name, &r.ResourceType, &r.Engine, &r.Purpose, &r.Version, &r.ProvisionMode, &r.EnvInjectKey, &r.MigrateCmd, &cfgRaw, &r.SecretID, &r.Health, &r.CreatedAt) == nil {
				_ = json.Unmarshal(cfgRaw, &r.Config)
				det.Resources = append(det.Resources, r)
			}
		}
	}

	tgtRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, environment_id::text, name, provider, config, COALESCE(secret_id::text, ''), is_active, created_at
		FROM project_deploy_targets WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at
	`, projectID, orgID)
	if err == nil {
		defer tgtRows.Close()
		for tgtRows.Next() {
			var t domain.ProjectDeployTarget
			var cfgRaw []byte
			if tgtRows.Scan(&t.ID, &t.OrganizationID, &t.ProjectID, &t.EnvironmentID, &t.Name, &t.Provider, &cfgRaw, &t.SecretID, &t.IsActive, &t.CreatedAt) == nil {
				_ = json.Unmarshal(cfgRaw, &t.Config)
				det.DeployTargets = append(det.DeployTargets, t)
			}
		}
	}

	evRows, err := p.pool.Query(ctx, `
		SELECT e.id::text, e.organization_id::text, e.project_id::text, COALESCE(e.environment_id::text, ''),
		       e.key, e.is_secret, COALESCE(e.plain_value, ''), COALESCE(e.secret_id::text, ''),
		       COALESCE(s.name, ''), COALESCE(e.source_resource_id::text, ''), e.created_at
		FROM project_env_vars e
		LEFT JOIN secrets s ON s.id = e.secret_id AND s.organization_id = e.organization_id AND s.deleted_at IS NULL
		WHERE e.project_id = $1::uuid AND e.organization_id = $2::uuid AND e.deleted_at IS NULL
		ORDER BY e.key, e.created_at DESC
	`, projectID, orgID)
	if err == nil {
		defer evRows.Close()
		for evRows.Next() {
			var v domain.ProjectEnvVar
			if evRows.Scan(&v.ID, &v.OrganizationID, &v.ProjectID, &v.EnvironmentID, &v.Key, &v.IsSecret, &v.Value, &v.SecretID, &v.SecretName, &v.SourceResourceID, &v.CreatedAt) == nil {
				if v.IsSecret || v.SecretID != "" {
					v.IsSecret = true
					v.Value = "••••••••"
				}
				det.EnvVars = append(det.EnvVars, v)
			}
		}
	}

	actRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, activity_type, summary, COALESCE(ref_id::text, ''), created_at
		FROM project_activities WHERE project_id = $1::uuid AND organization_id = $2::uuid ORDER BY created_at DESC LIMIT 20
	`, projectID, orgID)
	if err == nil {
		defer actRows.Close()
		for actRows.Next() {
			var a domain.ProjectActivity
			if actRows.Scan(&a.ID, &a.OrganizationID, &a.ProjectID, &a.ActivityType, &a.Summary, &a.RefID, &a.CreatedAt) == nil {
				det.Activities = append(det.Activities, a)
			}
		}
	}

	det.Requirements, _ = p.ListRequirements(ctx, orgID, projectID)
	det.Deployments, _ = p.ListDeployments(ctx, orgID, projectID)
	det.PendingReleaseRequirements = domain.PendingReleaseRequirements(det.Requirements, det.Deployments)
	det.Domains, _ = p.ListProjectDomains(ctx, orgID, projectID)
	det.Style, _ = p.GetProjectStyle(ctx, orgID, projectID)
	return det, nil
}

// CreateProject 在事务中创建项目及其初始环境、资源、仓库与部署目标记录。
func (p *PGStore) CreateProject(ctx context.Context, proj domain.Project, envs []domain.ProjectEnvironment, res []domain.ProjectResource, targets []domain.ProjectDeployTarget) (domain.Project, error) {
	if proj.ID == "" {
		proj.ID = db.NewUUIDv7()
	}
	if proj.Slug == "" {
		proj.Slug = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(proj.Name), " ", "-")) + "-" + proj.ID[:6]
	}
	if proj.RepoProvider == "" {
		proj.RepoProvider = "github"
	}
	if proj.DefaultBranch == "" {
		proj.DefaultBranch = "main"
	}
	if proj.BranchPrefix == "" {
		proj.BranchPrefix = "pine/req-"
	}
	if proj.RepoAuthType == "" {
		proj.RepoAuthType = "none"
	}
	if proj.DockerfileMode == "" {
		proj.DockerfileMode = "auto"
	}
	if proj.AgentMode == "" {
		proj.AgentMode = "builtin"
	}
	proj.ProjectType = domain.NormalizeProjectType(proj.ProjectType)
	if proj.ProjectType == "" {
		return domain.Project{}, apperr.Validation("项目类型必须明确为 web / backend / desktop / cli", map[string]string{"project_type": "必填"})
	}
	now := time.Now()
	proj.CreatedAt = now
	proj.UpdatedAt = now
	stackBytes, _ := json.Marshal(proj.TechStack)

	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.Project{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 全局唯一 slug 预检（数据库层另有 uq_projects_slug_active 唯一索引兜底并发场景）。
	var slugTaken bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM projects WHERE slug = $1 AND deleted_at IS NULL)`, proj.Slug).Scan(&slugTaken); err != nil {
		return domain.Project{}, err
	}
	if slugTaken {
		return domain.Project{}, fmt.Errorf("项目标识（%s）已被其他项目占用，请更换 slug", proj.Slug)
	}

	primaryURL := ""
	if pr, ok := proj.PrimaryRepository(); ok {
		primaryURL = pr.RepoURL
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO projects (id, organization_id, slug, name, description, project_type, avatar_color, tech_stack, repo_provider, repo_url, default_branch, branch_prefix, repo_auth_type, runtime_image, install_cmd, build_cmd, test_cmd, dockerfile_mode, coding_guidelines, managed_mode, template_id, detected_summary, agent_mode, agent_cli_driver)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)
	`, proj.ID, proj.OrganizationID, proj.Slug, proj.Name, proj.Description, proj.ProjectType, proj.AvatarColor, stackBytes, proj.RepoProvider, primaryURL, proj.DefaultBranch, proj.BranchPrefix, proj.RepoAuthType, proj.RuntimeImage, proj.InstallCmd, proj.BuildCmd, proj.TestCmd, proj.DockerfileMode, proj.CodingGuidelines, proj.ManagedMode, proj.TemplateID, proj.DetectedSummary, proj.AgentMode, proj.AgentCLIDriver); err != nil {
		return domain.Project{}, err
	}
	normRepos := normalizeProjectRepos(proj.OrganizationID, proj.ID, proj.Repositories)
	proj.Repositories = normRepos
	for _, r := range normRepos {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_repositories (id, organization_id, project_id, name, repo_url, mount_path, is_primary, last_commit_sha)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8)
		`, r.ID, r.OrganizationID, r.ProjectID, r.Name, r.RepoURL, r.MountPath, r.IsPrimary, r.LastCommitSHA); err != nil {
			return domain.Project{}, err
		}
	}

	if len(envs) == 0 {
		envs = []domain.ProjectEnvironment{
			{ID: db.NewUUIDv7(), Name: "preview", Kind: "preview", Status: "stopped"},
			{ID: db.NewUUIDv7(), Name: "production", Kind: "production", Status: "stopped"},
		}
	}
	var prodEnvID string
	for _, e := range envs {
		if e.ID == "" {
			e.ID = db.NewUUIDv7()
		}
		if e.Kind == "production" {
			prodEnvID = e.ID
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_environments (id, organization_id, project_id, name, kind, url, port, status)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, COALESCE(NULLIF($8,''), 'stopped'))
		`, e.ID, proj.OrganizationID, proj.ID, e.Name, e.Kind, e.URL, max(8080, e.Port), e.Status); err != nil {
			return domain.Project{}, err
		}
	}
	for _, r := range res {
		if r.ID == "" {
			r.ID = db.NewUUIDv7()
		}
		cfgBytes, _ := json.Marshal(r.Config)
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_resources (id, organization_id, project_id, name, resource_type, engine, purpose, version, provision_mode, env_inject_key, migrate_cmd, config)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, COALESCE(NULLIF($9,''),'sandbox_sidecar'), $10, $11, $12)
		`, r.ID, proj.OrganizationID, proj.ID, r.Name, r.ResourceType, r.Engine, r.Purpose, r.Version, r.ProvisionMode, r.EnvInjectKey, r.MigrateCmd, cfgBytes); err != nil {
			return domain.Project{}, err
		}
	}
	if len(targets) == 0 && prodEnvID != "" {
		targets = []domain.ProjectDeployTarget{{
			ID: db.NewUUIDv7(), EnvironmentID: prodEnvID, Name: "Docker 本地托管", Provider: "docker_local", IsActive: true,
		}}
	}
	for _, t := range targets {
		if t.ID == "" {
			t.ID = db.NewUUIDv7()
		}
		cfgBytes, _ := json.Marshal(t.Config)
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_deploy_targets (id, organization_id, project_id, environment_id, name, provider, config, is_active)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8)
		`, t.ID, proj.OrganizationID, proj.ID, t.EnvironmentID, t.Name, t.Provider, cfgBytes, t.IsActive); err != nil {
			return domain.Project{}, err
		}
	}
	return proj, tx.Commit(ctx)
}

// UpdateProject 按增量字段更新项目的基础配置与构建命令。
func (p *PGStore) UpdateProject(ctx context.Context, orgID, projectID string, patch map[string]any) (domain.Project, error) {
	allowed := map[string]string{
		"name": "name", "description": "description", "project_type": "project_type",
		"repo_provider": "repo_provider", "repo_auth_type": "repo_auth_type",
		"repo_url": "repo_url", "default_branch": "default_branch",
		"install_cmd": "install_cmd", "build_cmd": "build_cmd", "test_cmd": "test_cmd",
		"coding_guidelines": "coding_guidelines",
		"agent_mode":        "agent_mode", "agent_cli_driver": "agent_cli_driver", "runtime_image": "runtime_image",
	}
	sets := []string{"updated_at = NOW()"}
	args := []any{projectID, orgID}
	idx := 3
	for k, col := range allowed {
		if v, ok := patch[k]; ok {
			sets = append(sets, fmt.Sprintf("%s = $%d", col, idx))
			args = append(args, fmt.Sprint(v))
			idx++
		}
	}
	if ts, ok := patch["tech_stack"]; ok {
		if raw, merr := json.Marshal(ts); merr == nil {
			sets = append(sets, fmt.Sprintf("tech_stack = $%d::jsonb", idx))
			args = append(args, string(raw))
			idx++
		}
	}
	if mm, ok := patch["managed_mode"].(bool); ok {
		sets = append(sets, fmt.Sprintf("managed_mode = $%d", idx))
		args = append(args, mm)
		idx++
	}
	if sid, ok := patch["git_secret_id"].(string); ok {
		sets = append(sets, fmt.Sprintf("git_secret_id = NULLIF($%d, '')::uuid", idx))
		args = append(args, strings.TrimSpace(sid))
	}
	q := fmt.Sprintf("UPDATE projects SET %s WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL", strings.Join(sets, ", "))
	if _, err := p.pool.Exec(ctx, q, args...); err != nil {
		return domain.Project{}, err
	}
	det, err := p.GetProjectDetail(ctx, orgID, projectID)
	if err != nil {
		return domain.Project{}, err
	}
	return det.Project, nil
}

// CreateResource 为指定项目登记新的数据库、缓存或对象存储资源。
func (p *PGStore) CreateResource(ctx context.Context, r domain.ProjectResource) (domain.ProjectResource, error) {
	if r.ID == "" {
		r.ID = db.NewUUIDv7()
	}
	if r.ProvisionMode == "" {
		r.ProvisionMode = "sandbox_sidecar"
	}
	if r.Health == "" {
		r.Health = "healthy"
	}
	if r.EnvInjectKey == "" {
		r.EnvInjectKey = strings.ToUpper(r.Engine) + "_URL"
	}
	r.CreatedAt = time.Now()
	cfgBytes, _ := json.Marshal(r.Config)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_resources (id, organization_id, project_id, environment_id, name, resource_type, engine, purpose, version, provision_mode, env_inject_key, migrate_cmd, config, health)
		VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, r.ID, r.OrganizationID, r.ProjectID, r.EnvironmentID, r.Name, r.ResourceType, r.Engine, r.Purpose, r.Version, r.ProvisionMode, r.EnvInjectKey, r.MigrateCmd, cfgBytes, r.Health)
	return r, err
}

// CreateEnvVar 创建或更新项目环境变量，并在标记为密钥或引用组织共享密钥时自动加密/关联落库。
func (p *PGStore) CreateEnvVar(ctx context.Context, v domain.ProjectEnvVar) (domain.ProjectEnvVar, error) {
	if v.ID == "" {
		v.ID = db.NewUUIDv7()
	}
	v.CreatedAt = time.Now()
	v.SecretID = strings.TrimSpace(v.SecretID)
	if v.SecretID != "" {
		// 引用组织共享密钥池时不在项目表冗余保存明文，仅关联 secret_id 并强制标记为密文。
		v.IsSecret = true
		v.Value = ""
	} else {
		v = encryptEnvVarSecret(p.cipher, v)
	}
	err := p.pool.QueryRow(ctx, `
		INSERT INTO project_env_vars (id, organization_id, project_id, environment_id, key, is_secret, plain_value, secret_id)
		VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, NULLIF($8, '')::uuid)
		ON CONFLICT (
			organization_id,
			project_id,
			COALESCE(environment_id, '00000000-0000-0000-0000-000000000000'::uuid),
			key
		) WHERE deleted_at IS NULL
		DO UPDATE SET
			is_secret = EXCLUDED.is_secret,
			plain_value = EXCLUDED.plain_value,
			secret_id = EXCLUDED.secret_id,
			updated_at = NOW()
		RETURNING id::text, created_at
	`, v.ID, v.OrganizationID, v.ProjectID, v.EnvironmentID, v.Key, v.IsSecret, v.Value, v.SecretID).Scan(&v.ID, &v.CreatedAt)
	return maskEnvVarSecret(v), err
}

// DeleteEnvVar 软删除指定项目下的自定义环境变量。
func (p *PGStore) DeleteEnvVar(ctx context.Context, orgID, projectID, envID string) error {
	tag, err := p.pool.Exec(ctx, `
		UPDATE project_env_vars SET deleted_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid AND project_id = $3::uuid AND deleted_at IS NULL
	`, envID, orgID, projectID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("环境变量不存在")
	}
	return nil
}

// ensureHostedDeployProject 校验项目形态是否支持部署到服务器：仅 web 与 backend 可配置部署目标并触发部署，
// CLI 与桌面端直接提供构建产物下载，在存储层兜底拦截所有调用路径（含 AI 工具与状态跃迁触发的部署）。
func (p *PGStore) ensureHostedDeployProject(ctx context.Context, orgID, projectID string) error {
	var rawType string
	err := p.pool.QueryRow(ctx, `
		SELECT project_type FROM projects WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, projectID, orgID).Scan(&rawType)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("项目不存在")
		}
		return err
	}
	profile, ok := domain.ProfileForProjectType(rawType)
	if !ok {
		return apperr.Validation("项目尚未设置有效的项目类型，请先在项目设置中明确项目类型", map[string]string{"project_type": "无效的项目类型"})
	}
	if !profile.SupportsHostedDeployment() {
		return apperr.Validation("CLI 与桌面端项目不部署到服务器，请直接在验收台下载构建产物", map[string]string{"project_type": "无需部署"})
	}
	return nil
}

// UpdateDeployTarget 更新指定项目的默认部署目标驱动类型。
func (p *PGStore) UpdateDeployTarget(ctx context.Context, orgID, projectID, provider string) error {
	if err := p.ensureHostedDeployProject(ctx, orgID, projectID); err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE project_deploy_targets SET provider = $3, updated_at = NOW()
		WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, projectID, orgID, provider)
	if err != nil {
		return err
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var envID string
	_ = p.pool.QueryRow(ctx, `SELECT id::text FROM project_environments WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL LIMIT 1`, projectID, orgID).Scan(&envID)
	if envID == "" {
		return apperr.BadRequest("NO_ENV", "项目缺少运行环境，无法绑定部署目标")
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO project_deploy_targets (id, organization_id, project_id, environment_id, name, provider, is_active)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $5, TRUE)
	`, db.NewUUIDv7(), orgID, projectID, envID, provider)
	return err
}

// ListRequirements 返回组织或指定项目下未删除的需求列表。
func (p *PGStore) ListRequirements(ctx context.Context, orgID, projectID string) ([]domain.Requirement, error) {
	q := `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(created_by::text, ''), seq_number, title, description, status,
		       branch_name, base_commit_sha, COALESCE(pr_number, 0), pr_url, plan_markdown, COALESCE(clarified_prd, ''), COALESCE(acceptance_criteria, ''), COALESCE(business_summary, ''), COALESCE(codebase_handoff, ''), current_round,
		       COALESCE(agent_mode_override, ''), COALESCE(active_sandbox_id::text, ''), latest_commit_sha,
		       accepted_at, created_at, updated_at
		FROM requirements WHERE organization_id = $1::uuid AND deleted_at IS NULL`
	args := []any{orgID}
	if projectID != "" {
		q += ` AND project_id = $2::uuid`
		args = append(args, projectID)
	}
	q += ` ORDER BY seq_number DESC`
	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Requirement
	for rows.Next() {
		var r domain.Requirement
		if err := rows.Scan(
			&r.ID, &r.OrganizationID, &r.ProjectID, &r.CreatedBy, &r.SeqNumber, &r.Title, &r.Description, &r.Status,
			&r.BranchName, &r.BaseCommitSHA, &r.PRNumber, &r.PRURL, &r.PlanMarkdown, &r.ClarifiedPRD, &r.AcceptanceCriteria, &r.BusinessSummary, &r.CodebaseHandoff, &r.CurrentRound,
			&r.AgentModeOverride, &r.ActiveSandboxID, &r.LatestCommitSHA, &r.AcceptedAt, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p.attachLatestActivities(ctx, orgID, out, nil)
	return out, nil
}

// CreateRequirement 创建新需求及其初始附件，并在 startNow 为真时同步入队首轮分析任务。
func (p *PGStore) CreateRequirement(ctx context.Context, r domain.Requirement, attachments []domain.RequirementAttachment, startNow bool) (domain.Requirement, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.Requirement{}, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 锁定项目行串行化同项目需求序号分配，并校验项目归属当前组织，防止跨租户写入与并发序号冲突。
	var lockedProjID string
	if err := tx.QueryRow(ctx, `
		SELECT id::text FROM projects WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL FOR UPDATE
	`, r.ProjectID, r.OrganizationID).Scan(&lockedProjID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Requirement{}, "", apperr.NotFound("项目不存在")
		}
		return domain.Requirement{}, "", err
	}
	var maxSeq int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq_number), 0) FROM requirements WHERE project_id = $1::uuid AND organization_id = $2::uuid`, r.ProjectID, r.OrganizationID).Scan(&maxSeq); err != nil {
		return domain.Requirement{}, "", err
	}
	r.ID = db.NewUUIDv7()
	r.SeqNumber = maxSeq + 1
	r.BranchName = fmt.Sprintf("pine/req-%d", r.SeqNumber)
	r.Status = domain.StatusDraft
	if startNow {
		r.Status = domain.StatusPlanning
		r.CurrentRound = 1
	}
	r.CreatedAt = time.Now()
	r.UpdatedAt = r.CreatedAt

	if _, err := tx.Exec(ctx, `
		INSERT INTO requirements (id, organization_id, project_id, seq_number, title, description, status, branch_name, current_round, created_by)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)
	`, r.ID, r.OrganizationID, r.ProjectID, r.SeqNumber, r.Title, r.Description, string(r.Status), r.BranchName, r.CurrentRound, r.CreatedBy); err != nil {
		return domain.Requirement{}, "", err
	}

	// 将初始参考附件与 queued 分析任务放入同一事务提交，避免 Worker 抢跑漏读附件。
	for _, att := range attachments {
		attID := att.ID
		if attID == "" {
			attID = db.NewUUIDv7()
		}
		kind := strings.TrimSpace(att.Kind)
		if kind == "" {
			kind = "image"
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO requirement_attachments (id, organization_id, requirement_id, name, mime_type, kind, size_bytes, content_base64, extracted_text, created_at)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10)
		`, attID, r.OrganizationID, r.ID, strings.TrimSpace(att.Name), att.MimeType, kind, att.SizeBytes, att.ContentBase64, att.ExtractedText, r.CreatedAt); err != nil {
			return domain.Requirement{}, "", fmt.Errorf("保存需求初始附件失败: %w", err)
		}
	}

	var jobID string
	var jobTitle string
	if startNow {
		jobID = db.NewUUIDv7()
		jobTitle = fmt.Sprintf("AI 需求分析与优化 · #%d %s", r.SeqNumber, r.Title)
		payloadBytes, _ := json.Marshal(map[string]any{"round": 1})
		if _, err := tx.Exec(ctx, `
			INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'analyze', $5, $6, 'queued')
		`, jobID, r.OrganizationID, r.ProjectID, r.ID, jobTitle, payloadBytes); err != nil {
			return domain.Requirement{}, "", err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Requirement{}, "", err
	}
	p.publishRequirementState(r.OrganizationID, r.ProjectID, r.ID, r.Status, r.CurrentRound, r.UpdatedAt)
	if jobID != "" {
		p.publishJobState(domain.Job{
			ID:             jobID,
			OrganizationID: r.OrganizationID,
			ProjectID:      r.ProjectID,
			RequirementID:  r.ID,
			Kind:           "analyze",
			Title:          jobTitle,
			Status:         "queued",
		})
	}
	return r, jobID, nil
}

// GetRequirementDetail 查询需求完整详情（含历史轮次、文件变更、测试记录、验收报告与动作清单）。
func (p *PGStore) GetRequirementDetail(ctx context.Context, orgID, reqID string) (*RequirementDetail, error) {
	var r domain.Requirement
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(created_by::text, ''), seq_number, title, description, status,
		       branch_name, base_commit_sha, COALESCE(pr_number, 0), pr_url, plan_markdown, COALESCE(clarified_prd, ''), COALESCE(acceptance_criteria, ''), COALESCE(business_summary, ''), COALESCE(codebase_handoff, ''), current_round,
		       COALESCE(agent_mode_override, ''), COALESCE(active_sandbox_id::text, ''), latest_commit_sha,
		       COALESCE(release_tag, ''), COALESCE(merged_commit_sha, ''),
		       accepted_at, created_at, updated_at
		FROM requirements WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, reqID, orgID).Scan(
		&r.ID, &r.OrganizationID, &r.ProjectID, &r.CreatedBy, &r.SeqNumber, &r.Title, &r.Description, &r.Status,
		&r.BranchName, &r.BaseCommitSHA, &r.PRNumber, &r.PRURL, &r.PlanMarkdown, &r.ClarifiedPRD, &r.AcceptanceCriteria, &r.BusinessSummary, &r.CodebaseHandoff, &r.CurrentRound,
		&r.AgentModeOverride, &r.ActiveSandboxID, &r.LatestCommitSHA, &r.ReleaseTag, &r.MergedCommitSHA,
		&r.AcceptedAt, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil, apperr.NotFound("需求不存在")
		}
		return nil, err
	}
	det := &RequirementDetail{
		Requirement: r,
		Actions:     domain.AvailableActions(r.Status),
	}

	runRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, requirement_id::text, COALESCE(sandbox_id::text, ''), round_no, phase, instruction, current_action, agent_mode, llm_provider, llm_model, status, commit_sha, tool_calls, additions, deletions, token_input, token_output, summary, error_message, started_at, finished_at, created_at
		FROM requirement_runs WHERE requirement_id = $1::uuid AND organization_id = $2::uuid ORDER BY round_no DESC, created_at DESC
	`, reqID, orgID)
	if err == nil {
		defer runRows.Close()
		for runRows.Next() {
			var run domain.RequirementRun
			if runRows.Scan(&run.ID, &run.OrganizationID, &run.RequirementID, &run.SandboxID, &run.RoundNo, &run.Phase, &run.Instruction, &run.CurrentAction, &run.AgentMode, &run.LLMProvider, &run.LLMModel, &run.Status, &run.CommitSHA, &run.ToolCalls, &run.Additions, &run.Deletions, &run.TokenInput, &run.TokenOutput, &run.Summary, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt, &run.CreatedAt) == nil {
				det.Runs = append(det.Runs, run)
			}
		}
	}

	fcRows, err := p.pool.Query(ctx, `
		SELECT fc.id::text, fc.run_id::text, fc.path, fc.change_type, fc.additions, fc.deletions, fc.patch, fc.is_core_path, fc.created_at
		FROM file_changes fc JOIN requirement_runs rr ON rr.id = fc.run_id
		WHERE rr.requirement_id = $1::uuid AND fc.organization_id = $2::uuid ORDER BY fc.created_at DESC
	`, reqID, orgID)
	if err == nil {
		defer fcRows.Close()
		for fcRows.Next() {
			var fc domain.FileChange
			if fcRows.Scan(&fc.ID, &fc.RunID, &fc.Path, &fc.ChangeType, &fc.Additions, &fc.Deletions, &fc.Patch, &fc.IsCorePath, &fc.CreatedAt) == nil {
				det.FileChanges = append(det.FileChanges, fc)
			}
		}
	}

	trRows, err := p.pool.Query(ctx, `
		SELECT id::text, requirement_id::text, run_id::text, attempt, status, passed, failed, total, suites, duration_ms, created_at
		FROM test_runs WHERE requirement_id = $1::uuid AND organization_id = $2::uuid ORDER BY created_at DESC
	`, reqID, orgID)
	if err == nil {
		defer trRows.Close()
		for trRows.Next() {
			var tr domain.TestRun
			var suitesRaw []byte
			if trRows.Scan(&tr.ID, &tr.RequirementID, &tr.RunID, &tr.Attempt, &tr.Status, &tr.Passed, &tr.Failed, &tr.Total, &suitesRaw, &tr.DurationMS, &tr.CreatedAt) == nil {
				_ = json.Unmarshal(suitesRaw, &tr.Suites)
				det.TestRuns = append(det.TestRuns, tr)
			}
		}
	}

	repRows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, requirement_id::text, run_id::text, COALESCE(sandbox_id::text, ''), round_no, git_commit_sha, preview_url, ai_change_summary, gate_results, decision, review_note, reviewed_at, created_at
		FROM acceptance_reports WHERE requirement_id = $1::uuid AND organization_id = $2::uuid ORDER BY round_no DESC
	`, reqID, orgID)
	if err == nil {
		defer repRows.Close()
		for repRows.Next() {
			var rep domain.AcceptanceReport
			var gateRaw []byte
			if repRows.Scan(&rep.ID, &rep.OrganizationID, &rep.RequirementID, &rep.RunID, &rep.SandboxID, &rep.RoundNo, &rep.GitCommitSHA, &rep.PreviewURL, &rep.AIChangeSummary, &gateRaw, &rep.Decision, &rep.ReviewNote, &rep.ReviewedAt, &rep.CreatedAt) == nil {
				_ = json.Unmarshal(gateRaw, &rep.GateResults)
				det.Reports = append(det.Reports, rep)
			}
		}
	}

	det.Attachments, _ = p.ListRequirementAttachments(ctx, orgID, reqID)
	det.Annotations, _ = p.ListPreviewAnnotations(ctx, orgID, reqID)
	artRows, err := p.pool.Query(ctx, `
		SELECT aa.id::text, aa.report_id::text, aa.kind, aa.name, aa.route_or_label, aa.mime_type, aa.size_bytes, aa.storage_path, aa.created_at
		FROM acceptance_artifacts aa
		JOIN acceptance_reports ar ON ar.id = aa.report_id
		WHERE ar.requirement_id = $1::uuid AND aa.organization_id = $2::uuid
		ORDER BY aa.created_at ASC
	`, reqID, orgID)
	if err == nil {
		defer artRows.Close()
		for artRows.Next() {
			var art domain.AcceptanceArtifact
			if artRows.Scan(&art.ID, &art.ReportID, &art.Kind, &art.Name, &art.RouteOrLabel, &art.MimeType, &art.SizeBytes, &art.StoragePath, &art.CreatedAt) == nil {
				det.Artifacts = append(det.Artifacts, art)
			}
		}
	}

	_ = p.pool.QueryRow(ctx, `
		SELECT id::text FROM jobs WHERE requirement_id = $1::uuid AND organization_id = $2::uuid AND kind <> 'learn' AND status IN ('queued','running') ORDER BY created_at DESC LIMIT 1
	`, reqID, orgID).Scan(&det.ActiveJobID)

	_ = p.pool.QueryRow(ctx, `
		SELECT id::text, kind, status, COALESCE(last_error, '')
		FROM jobs
		WHERE requirement_id = $1::uuid AND organization_id = $2::uuid AND kind <> 'learn'
		ORDER BY created_at DESC LIMIT 1
	`, reqID, orgID).Scan(&det.LatestJobID, &det.LatestJobKind, &det.LatestJobStatus, &det.LatestJobError)

	// 聚合项目级派生发布状态与已上线访问地址（发布独立于需求状态机，按项目当前生效版本反推）。
	var projSlug, projType string
	if p.pool.QueryRow(ctx, `
		SELECT slug, project_type FROM projects WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, r.ProjectID, orgID).Scan(&projSlug, &projType) == nil {
		if profile, ok := domain.ProfileForProjectType(projType); ok && profile.SupportsHostedDeployment() {
			projDeps, _ := p.ListDeployments(ctx, orgID, r.ProjectID)
			for _, dep := range projDeps {
				if slices.Contains(dep.RequirementIDs, r.ID) {
					det.Deployments = append(det.Deployments, dep)
				}
			}
			if r.Status == domain.StatusAccepted {
				projReqs, _ := p.ListRequirements(ctx, orgID, r.ProjectID)
				det.ReleaseInfo = domain.ResolveRequirementReleaseInfo(r, projReqs, projDeps)
			}
			var activeHost, tlsMode string
			_ = p.pool.QueryRow(ctx, `
				SELECT hostname, tls_mode FROM project_domains
				WHERE project_id = $1::uuid AND organization_id = $2::uuid AND status = 'active'
				ORDER BY created_at ASC LIMIT 1
			`, r.ProjectID, orgID).Scan(&activeHost, &tlsMode)
			if h := strings.TrimSpace(activeHost); h != "" {
				scheme := "https://"
				if strings.EqualFold(strings.TrimSpace(tlsMode), "http") {
					scheme = "http://"
				}
				det.ProjectAccessURL = scheme + h
			}
			if det.ProjectAccessURL == "" {
				var envURL string
				_ = p.pool.QueryRow(ctx, `
					SELECT COALESCE(url, '') FROM project_environments
					WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL AND COALESCE(url, '') <> ''
					ORDER BY CASE WHEN kind = 'production' THEN 0 ELSE 1 END, updated_at DESC LIMIT 1
				`, r.ProjectID, orgID).Scan(&envURL)
				det.ProjectAccessURL = strings.TrimSpace(envURL)
			}
			if det.ProjectAccessURL == "" && det.ReleaseInfo != nil && det.ReleaseInfo.State == "deployed" && strings.TrimSpace(projSlug) != "" {
				det.ProjectAccessURL = "/apps/" + strings.TrimSpace(projSlug) + "/"
			}
		}
	}

	// plan_review 状态下若存在未回答的业务澄清问题，禁止直接开放「确认并开始编码」动作。
	if r.Status == domain.StatusPlanReview {
		var pendingKind string
		_ = p.pool.QueryRow(ctx, `
			SELECT COALESCE(pending_interaction->>'kind', '')
			FROM agent_sessions
			WHERE organization_id = $1::uuid AND scope_type = 'requirement' AND scope_id = $2::uuid
			ORDER BY updated_at DESC LIMIT 1
		`, orgID, reqID).Scan(&pendingKind)
		if pendingKind == "analysis_clarify" {
			filtered := make([]domain.ActionDescriptor, 0, len(det.Actions))
			for _, act := range det.Actions {
				if act.Action != "approve_plan" {
					filtered = append(filtered, act)
				}
			}
			det.Actions = filtered
		}
	}
	// failed 状态下根据最近一次失败任务类型决定主重试动作：分析失败优先重跑分析，编码/测试失败可修复或重跑分析。
	if r.Status == domain.StatusFailed {
		lastFailedKind := det.LatestJobKind
		if det.LatestJobStatus != "failed" {
			_ = p.pool.QueryRow(ctx, `
				SELECT kind, COALESCE(last_error, '') FROM jobs
				WHERE requirement_id = $1::uuid AND organization_id = $2::uuid AND status = 'failed'
				ORDER BY created_at DESC LIMIT 1
			`, reqID, orgID).Scan(&lastFailedKind, &det.LatestJobError)
		}
		if lastFailedKind == "develop" || lastFailedKind == "test" {
			det.Actions = []domain.ActionDescriptor{
				{Action: "ai_fix", Label: "让 AI 修复", Style: "primary"},
				{Action: "retry_analyze", Label: "重新 AI 分析", Style: "outline"},
			}
		}
	}
	return det, nil
}

// RecordAcceptanceDecision 将验收结论与评语写入需求最新一轮验收报告。
func (p *PGStore) RecordAcceptanceDecision(ctx context.Context, orgID, reqID, decision, note string, reviewedAt time.Time) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE acceptance_reports SET decision = $3, review_note = $4, reviewed_at = $5
		WHERE id = (
			SELECT id FROM acceptance_reports
			WHERE requirement_id = $1::uuid AND organization_id = $2::uuid
			ORDER BY round_no DESC, created_at DESC LIMIT 1
		)
	`, reqID, orgID, decision, strings.TrimSpace(note), reviewedAt)
	if err != nil {
		return fmt.Errorf("保存验收结论失败: %w", err)
	}
	return nil
}

// TransitionRequirement 按状态机校验并流转需求状态，必要时自动创建对应异步研发或部署任务。
func (p *PGStore) TransitionRequirement(ctx context.Context, orgID, reqID string, target domain.RequirementStatus, note string) (domain.Requirement, string, error) {
	// 状态流转必须在事务中锁定需求行后完成“校验 + 建任务 + 改状态”，避免并发请求重复增加轮次或重复创建任务。
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.Requirement{}, "", fmt.Errorf("开启状态流转事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curStatus, clarifiedPRD string
	var currentRound, seqNumber int
	var projectID, title string
	err = tx.QueryRow(ctx, `
		SELECT status, COALESCE(clarified_prd, ''), current_round, project_id::text, seq_number, title
		FROM requirements
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
		FOR UPDATE
	`, reqID, orgID).Scan(&curStatus, &clarifiedPRD, &currentRound, &projectID, &seqNumber, &title)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.Requirement{}, "", apperr.NotFound("需求不存在")
		}
		return domain.Requirement{}, "", err
	}
	if err := domain.ValidateTransition(domain.RequirementStatus(curStatus), target); err != nil {
		return domain.Requirement{}, "", apperr.Conflict("INVALID_STATE_TRANSITION", err.Error())
	}
	if curStatus == string(domain.StatusReviewing) && target == domain.StatusPlanning && strings.TrimSpace(note) == "" {
		return domain.Requirement{}, "", apperr.Validation("退回修改时必须填写反馈意见", map[string]string{"note": "必填"})
	}

	var jobID string
	switch target {
	case domain.StatusPlanning:
		switch domain.RequirementStatus(curStatus) {
		case domain.StatusReviewing, domain.StatusAccepted:
			currentRound++
		default:
			if currentRound <= 0 {
				currentRound = 1
			}
		}
		jobID = db.NewUUIDv7()
		payloadBytes, _ := json.Marshal(map[string]any{"round": currentRound, "instruction": strings.TrimSpace(note)})
		if _, err = tx.Exec(ctx, `
			INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'analyze', $5, $6, 'queued')
		`, jobID, orgID, projectID, reqID, fmt.Sprintf("AI 需求分析与优化 · #%d %s", seqNumber, title), payloadBytes); err != nil {
			return domain.Requirement{}, "", err
		}
		if _, err = tx.Exec(ctx, `
			UPDATE agent_sessions SET status = 'running', pending_interaction = '{}'::jsonb, updated_at = NOW()
			WHERE organization_id = $1::uuid AND scope_type = 'requirement' AND scope_id = $2::uuid
		`, orgID, reqID); err != nil {
			return domain.Requirement{}, "", fmt.Errorf("重置需求会话交互状态失败: %w", err)
		}

	case domain.StatusDeveloping:
		// 从 plan_review 进入编码前必须校验不存在未解答的业务澄清问题，防止绕过前端门禁直接编码。
		if curStatus == string(domain.StatusPlanReview) {
			var pendingKind string
			qerr := tx.QueryRow(ctx, `
				SELECT COALESCE(pending_interaction->>'kind', '')
				FROM agent_sessions
				WHERE organization_id = $1::uuid AND scope_type = 'requirement' AND scope_id = $2::uuid
				ORDER BY updated_at DESC LIMIT 1
			`, orgID, reqID).Scan(&pendingKind)
			if qerr != nil && qerr != pgx.ErrNoRows {
				return domain.Requirement{}, "", fmt.Errorf("校验需求澄清状态失败: %w", qerr)
			}
			if pendingKind == "analysis_clarify" {
				return domain.Requirement{}, "", apperr.Conflict("ANALYSIS_QUESTIONS_PENDING", "当前存在待确认的业务问题，请先回复并重新分析后再开始编码")
			}
		}
		// 从 failed 进入编码修复前，若最近一次失败发生在分析阶段或尚未产出有效分析结论，必须先完成分析。
		if curStatus == string(domain.StatusFailed) {
			var lastFailedKind string
			qerr := tx.QueryRow(ctx, `
				SELECT kind FROM jobs
				WHERE requirement_id = $1::uuid AND organization_id = $2::uuid AND status = 'failed'
				ORDER BY created_at DESC LIMIT 1
			`, reqID, orgID).Scan(&lastFailedKind)
			if qerr != nil && qerr != pgx.ErrNoRows {
				return domain.Requirement{}, "", fmt.Errorf("校验最近失败任务失败: %w", qerr)
			}
			if lastFailedKind == "analyze" || strings.TrimSpace(clarifiedPRD) == "" {
				return domain.Requirement{}, "", apperr.Conflict("ANALYSIS_REQUIRED", "当前需求尚未完成 AI 分析优化，请先重新分析并确认后再开始编码")
			}
		}
		if currentRound <= 0 {
			currentRound = 1
		}
		jobID = db.NewUUIDv7()
		payloadBytes, _ := json.Marshal(map[string]any{"round": currentRound, "instruction": strings.TrimSpace(note)})
		if _, err = tx.Exec(ctx, `
			INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'develop', $5, $6, 'queued')
		`, jobID, orgID, projectID, reqID, fmt.Sprintf("AI 自治编码 · #%d %s", seqNumber, title), payloadBytes); err != nil {
			return domain.Requirement{}, "", err
		}
		if _, err = tx.Exec(ctx, `
			UPDATE agent_sessions SET status = 'running', pending_interaction = '{}'::jsonb, updated_at = NOW()
			WHERE organization_id = $1::uuid AND scope_type = 'requirement' AND scope_id = $2::uuid
		`, orgID, reqID); err != nil {
			return domain.Requirement{}, "", fmt.Errorf("清理分析确认交互状态失败: %w", err)
		}
	}

	if _, err = tx.Exec(ctx, `
		UPDATE requirements SET status = $3, current_round = $4,
		       accepted_at = CASE WHEN $3 = 'accepted' THEN NOW() ELSE accepted_at END,
		       updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, reqID, orgID, string(target), currentRound); err != nil {
		return domain.Requirement{}, "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return domain.Requirement{}, "", fmt.Errorf("提交状态流转事务失败: %w", err)
	}
	det, err := p.GetRequirementDetail(ctx, orgID, reqID)
	if err != nil {
		return domain.Requirement{}, "", err
	}
	p.publishRequirementState(orgID, det.Requirement.ProjectID, det.Requirement.ID, det.Requirement.Status, det.Requirement.CurrentRound, det.Requirement.UpdatedAt)
	if jobID != "" {
		if createdJob, jerr := p.GetJobByID(ctx, jobID); jerr == nil {
			p.publishJobState(createdJob)
		}
	}
	return det.Requirement, jobID, nil
}

// ListJobs 按创建时间倒序返回指定组织最近的异步任务列表。
func (p *PGStore) ListJobs(ctx context.Context, orgID string) ([]domain.Job, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		       kind, title, status, progress, payload, last_error, started_at, finished_at, created_at
		FROM jobs WHERE organization_id = $1::uuid ORDER BY created_at DESC LIMIT 100
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Job
	for rows.Next() {
		var j domain.Job
		var payloadRaw []byte
		if err := rows.Scan(&j.ID, &j.OrganizationID, &j.ProjectID, &j.RequirementID, &j.Kind, &j.Title, &j.Status, &j.Progress, &payloadRaw, &j.LastError, &j.StartedAt, &j.FinishedAt, &j.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(payloadRaw, &j.Payload)
		out = append(out, j)
	}
	return out, rows.Err()
}

// GetJobByID 按任务 ID 查询单条异步任务元数据。
func (p *PGStore) GetJobByID(ctx context.Context, jobID string) (domain.Job, error) {
	var j domain.Job
	var payloadRaw []byte
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		       kind, title, status, progress, payload, last_error, started_at, finished_at, created_at
		FROM jobs WHERE id = $1::uuid
	`, jobID).Scan(&j.ID, &j.OrganizationID, &j.ProjectID, &j.RequirementID, &j.Kind, &j.Title, &j.Status, &j.Progress, &payloadRaw, &j.LastError, &j.StartedAt, &j.FinishedAt, &j.CreatedAt)
	if err != nil {
		return domain.Job{}, apperr.NotFound("任务不存在")
	}
	_ = json.Unmarshal(payloadRaw, &j.Payload)
	return j, nil
}

// GetJobWithLogs 按组织与游标查询指定任务及其增量执行日志。
func (p *PGStore) GetJobWithLogs(ctx context.Context, orgID, jobID string, sinceID int64) (domain.Job, []domain.JobLog, error) {
	j, err := p.GetJobByID(ctx, jobID)
	if err != nil || j.OrganizationID != orgID {
		return domain.Job{}, nil, apperr.NotFound("任务不存在")
	}
	rows, err := p.pool.Query(ctx, `
		SELECT id, job_id::text, ts, kind, text, meta FROM job_logs WHERE job_id = $1::uuid AND id > $2 ORDER BY id ASC
	`, jobID, sinceID)
	if err != nil {
		return j, nil, err
	}
	defer rows.Close()
	var logs []domain.JobLog
	for rows.Next() {
		var lg domain.JobLog
		var metaRaw []byte
		if rows.Scan(&lg.ID, &lg.JobID, &lg.TS, &lg.Kind, &lg.Text, &metaRaw) == nil {
			_ = json.Unmarshal(metaRaw, &lg.Meta)
			logs = append(logs, lg)
		}
	}
	return j, logs, rows.Err()
}

// CancelJob 将排队或运行中的异步任务标记为已取消并发布状态变更事件。
func (p *PGStore) CancelJob(ctx context.Context, orgID, jobID string) error {
	var j domain.Job
	err := p.pool.QueryRow(ctx, `
		UPDATE jobs SET status = 'canceled', finished_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid AND status IN ('queued', 'running')
		RETURNING id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		          kind, title, status, progress, last_error
	`, jobID, orgID).Scan(&j.ID, &j.OrganizationID, &j.ProjectID, &j.RequirementID, &j.Kind, &j.Title, &j.Status, &j.Progress, &j.LastError)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	p.publishJobState(j)
	return nil
}

// CancelActiveJobsByRequirement 批量取消指定需求下全部排队中或运行中的异步任务，并返回被取消的任务 ID 列表。
func (p *PGStore) CancelActiveJobsByRequirement(ctx context.Context, orgID, reqID string) ([]string, error) {
	rows, err := p.pool.Query(ctx, `
		UPDATE jobs SET status = 'canceled', finished_at = NOW(), updated_at = NOW()
		WHERE organization_id = $1::uuid AND requirement_id = $2::uuid AND status IN ('queued', 'running')
		RETURNING id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		          kind, title, status, progress, last_error
	`, orgID, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var j domain.Job
		if scanErr := rows.Scan(&j.ID, &j.OrganizationID, &j.ProjectID, &j.RequirementID, &j.Kind, &j.Title, &j.Status, &j.Progress, &j.LastError); scanErr == nil {
			ids = append(ids, j.ID)
			p.publishJobState(j)
		}
	}
	return ids, rows.Err()
}

// CreateJob 持久化写入一条新的异步任务记录并广播初始状态事件。
func (p *PGStore) CreateJob(ctx context.Context, j domain.Job) (domain.Job, error) {
	if j.ID == "" {
		j.ID = db.NewUUIDv7()
	}
	if j.Status == "" {
		j.Status = "queued"
	}
	j.CreatedAt = time.Now()
	payloadBytes, _ := json.Marshal(j.Payload)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status, progress)
		VALUES ($1, $2::uuid, NULLIF($3, '')::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9)
	`, j.ID, j.OrganizationID, j.ProjectID, j.RequirementID, j.Kind, j.Title, payloadBytes, j.Status, j.Progress)
	if err == nil {
		p.publishJobState(j)
	}
	return j, err
}

// AppendJobLog 向指定异步任务追加一条不带扩展元数据的日志。
func (p *PGStore) AppendJobLog(ctx context.Context, jobID, kind, text string) (domain.JobLog, error) {
	var lg domain.JobLog
	err := p.pool.QueryRow(ctx, `
		INSERT INTO job_logs (job_id, organization_id, kind, text)
		SELECT id, organization_id, $2, $3 FROM jobs WHERE id = $1::uuid
		RETURNING id, job_id::text, ts, kind, text
	`, jobID, kind, text).Scan(&lg.ID, &lg.JobID, &lg.TS, &lg.Kind, &lg.Text)
	if err == nil {
		p.publishJobLog(ctx, lg)
	}
	return lg, err
}

// UpdateJobState 更新异步任务的执行状态、进度百分比与错误信息并推送实时事件。
func (p *PGStore) UpdateJobState(ctx context.Context, jobID, status string, progress int, errMsg string) error {
	var j domain.Job
	// 防止已取消任务被迟到的后台协程覆写回 running/succeeded/failed。
	err := p.pool.QueryRow(ctx, `
		UPDATE jobs SET status = $2, progress = $3, last_error = $4,
		       started_at = CASE WHEN $2 = 'running' AND started_at IS NULL THEN NOW() ELSE started_at END,
		       finished_at = CASE WHEN $2 IN ('succeeded','failed','canceled') THEN NOW() ELSE finished_at END,
		       updated_at = NOW()
		WHERE id = $1::uuid AND (status <> 'canceled' OR $2 = 'canceled')
		RETURNING id::text, organization_id::text, COALESCE(project_id::text, ''), COALESCE(requirement_id::text, ''),
		          kind, title, status, progress, last_error
	`, jobID, status, progress, errMsg).Scan(&j.ID, &j.OrganizationID, &j.ProjectID, &j.RequirementID, &j.Kind, &j.Title, &j.Status, &j.Progress, &j.LastError)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	p.publishJobState(j)
	return nil
}

// CreateRun 为需求创建新一轮 AI 研发执行记录并递增当前轮次。
func (p *PGStore) CreateRun(ctx context.Context, run domain.RequirementRun) (domain.RequirementRun, error) {
	if run.ID == "" {
		run.ID = db.NewUUIDv7()
	}
	now := time.Now()
	run.CreatedAt = now
	if run.StartedAt == nil {
		run.StartedAt = &now
	}
	// 开启新一轮运行前，自动收口同一需求同阶段因进程崩溃或租约回收遗留的僵尸 running 记录。
	if run.Status == "running" {
		_, _ = p.pool.Exec(ctx, `
			UPDATE requirement_runs
			SET status = 'failed',
			    error_message = CASE WHEN error_message = '' THEN '历史运行因任务中断或重试被自动收口' ELSE error_message END,
			    finished_at = NOW()
			WHERE organization_id = $1::uuid
			  AND requirement_id = $2::uuid
			  AND phase = $3
			  AND status = 'running'
		`, run.OrganizationID, run.RequirementID, run.Phase)
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO requirement_runs (id, organization_id, requirement_id, sandbox_id, round_no, phase, instruction, current_action, agent_mode, llm_provider, llm_model, status, started_at)
		VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, COALESCE(NULLIF($9,''),'builtin'), $10, $11, $12, $13)
	`, run.ID, run.OrganizationID, run.RequirementID, run.SandboxID, run.RoundNo, run.Phase, run.Instruction, run.CurrentAction, run.AgentMode, run.LLMProvider, run.LLMModel, run.Status, run.StartedAt)
	return run, err
}

// CloseStaleRuns 收口指定需求与阶段残留的 running 状态记录，防止异常失败时留下僵尸运行记录。
func (p *PGStore) CloseStaleRuns(ctx context.Context, orgID, requirementID, phase, reason string) error {
	if strings.TrimSpace(reason) == "" {
		reason = "任务异常终止，自动收口历史运行记录"
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE requirement_runs
		SET status = 'failed',
		    error_message = CASE WHEN error_message = '' THEN $4 ELSE error_message END,
		    finished_at = NOW()
		WHERE organization_id = $1::uuid
		  AND requirement_id = $2::uuid
		  AND ($3 = '' OR phase = $3)
		  AND status = 'running'
	`, orgID, requirementID, phase, reason)
	return err
}

// FinishRun 结算指定执行轮次的状态、摘要、变更统计与 Token 消耗。
func (p *PGStore) FinishRun(ctx context.Context, runID, status, summary, errMsg, commitSHA string, toolCalls, additions, deletions int, tokIn, tokOut int64) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE requirement_runs SET status = $2, summary = $3, error_message = $4, commit_sha = $5,
		       tool_calls = $6, additions = $7, deletions = $8, token_input = $9, token_output = $10, finished_at = NOW()
		WHERE id = $1::uuid
	`, runID, status, summary, errMsg, commitSHA, toolCalls, additions, deletions, tokIn, tokOut)
	return err
}

// SaveFileChanges 批量持久化单轮 AI 研发产生的文件级变更清单。
func (p *PGStore) SaveFileChanges(ctx context.Context, orgID, _ string, runID string, changes []domain.FileChange) error {
	for _, fc := range changes {
		id := fc.ID
		if id == "" {
			id = db.NewUUIDv7()
		}
		if _, err := p.pool.Exec(ctx, `
			INSERT INTO file_changes (id, organization_id, run_id, path, change_type, additions, deletions, patch, is_core_path)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9)
		`, id, orgID, runID, fc.Path, fc.ChangeType, fc.Additions, fc.Deletions, fc.Patch, domain.IsCorePath(fc.Path)); err != nil {
			return err
		}
	}
	return nil
}

// SaveTestRun 持久化自动化构建与测试门禁的执行结果。
func (p *PGStore) SaveTestRun(ctx context.Context, tr domain.TestRun) (domain.TestRun, error) {
	if tr.ID == "" {
		tr.ID = db.NewUUIDv7()
	}
	tr.CreatedAt = time.Now()
	var orgID string
	_ = p.pool.QueryRow(ctx, `SELECT organization_id::text FROM requirements WHERE id = $1::uuid`, tr.RequirementID).Scan(&orgID)
	suitesBytes, _ := json.Marshal(tr.Suites)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO test_runs (id, organization_id, requirement_id, run_id, attempt, status, passed, failed, total, suites, duration_ms, finished_at)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $6, $7, $8, $9, $10, $11, NOW())
	`, tr.ID, orgID, tr.RequirementID, tr.RunID, max(1, tr.Attempt), tr.Status, tr.Passed, tr.Failed, tr.Total, suitesBytes, tr.DurationMS)
	return tr, err
}

// SaveAcceptanceReport 持久化需求验收报告（含检查项、摘要与可视化预览地址）。
func (p *PGStore) SaveAcceptanceReport(ctx context.Context, rep domain.AcceptanceReport) (domain.AcceptanceReport, error) {
	if rep.ID == "" {
		rep.ID = db.NewUUIDv7()
	}
	rep.CreatedAt = time.Now()
	if rep.Decision == "" {
		rep.Decision = "pending"
	}
	gateBytes, _ := json.Marshal(rep.GateResults)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO acceptance_reports (id, organization_id, requirement_id, run_id, sandbox_id, round_no, git_commit_sha, preview_url, ai_change_summary, gate_results, decision)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, NULLIF($5, '')::uuid, $6, $7, $8, $9, $10, $11)
	`, rep.ID, rep.OrganizationID, rep.RequirementID, rep.RunID, rep.SandboxID, rep.RoundNo, rep.GitCommitSHA, rep.PreviewURL, rep.AIChangeSummary, gateBytes, rep.Decision)
	return rep, err
}

// UpdateRequirementRuntime 更新需求当前状态、最近提交 SHA 与关联沙箱 ID 并广播实时状态事件。
func (p *PGStore) UpdateRequirementRuntime(ctx context.Context, orgID, reqID string, status domain.RequirementStatus, commitSHA, sandboxID string) error {
	var projectID, newStatus string
	var currentRound int
	var updatedAt time.Time
	err := p.pool.QueryRow(ctx, `
		UPDATE requirements SET
		       status = COALESCE(NULLIF($3, ''), status),
		       latest_commit_sha = COALESCE(NULLIF($4, ''), latest_commit_sha),
		       active_sandbox_id = COALESCE(NULLIF($5, '')::uuid, active_sandbox_id),
		       updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid
		RETURNING project_id::text, status, current_round, updated_at
	`, reqID, orgID, string(status), commitSHA, sandboxID).Scan(&projectID, &newStatus, &currentRound, &updatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nil
		}
		return err
	}
	p.publishRequirementState(orgID, projectID, reqID, domain.RequirementStatus(newStatus), currentRound, updatedAt)
	return nil
}

// ListDeployments 返回组织或指定项目最近 50 条部署发布记录。
func (p *PGStore) ListDeployments(ctx context.Context, orgID, projectID string) ([]domain.Deployment, error) {
	q := `
		SELECT id::text, organization_id::text, project_id::text, environment_id::text, deploy_target_id::text,
		       requirement_ids, COALESCE(previous_deployment_id::text, ''), commit_sha, version_tag, COALESCE(slot, ''),
		       status, steps, duration_ms, COALESCE(job_id::text, ''), started_at, finished_at, created_at
		FROM deployments WHERE organization_id = $1::uuid`
	args := []any{orgID}
	if projectID != "" {
		q += ` AND project_id = $2::uuid`
		args = append(args, projectID)
	}
	q += ` ORDER BY created_at DESC LIMIT 50`
	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Deployment
	for rows.Next() {
		var d domain.Deployment
		var reqRaw, stepsRaw []byte
		if err := rows.Scan(&d.ID, &d.OrganizationID, &d.ProjectID, &d.EnvironmentID, &d.DeployTargetID, &reqRaw, &d.PreviousDeploymentID, &d.CommitSHA, &d.VersionTag, &d.Slot, &d.Status, &stepsRaw, &d.DurationMS, &d.JobID, &d.StartedAt, &d.FinishedAt, &d.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(reqRaw, &d.RequirementIDs)
		_ = json.Unmarshal(stepsRaw, &d.Steps)
		out = append(out, d)
	}
	return out, rows.Err()
}

// TriggerDeployment 创建新的部署记录并生成对应异步发布任务。
func (p *PGStore) TriggerDeployment(ctx context.Context, orgID, projectID, envID, versionTag string, reqIDs []string, rollbackOf string) (domain.Deployment, error) {
	if err := p.ensureHostedDeployProject(ctx, orgID, projectID); err != nil {
		return domain.Deployment{}, err
	}
	var targetID string
	_ = p.pool.QueryRow(ctx, `
		SELECT id::text FROM project_deploy_targets WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY is_active DESC LIMIT 1
	`, projectID, orgID).Scan(&targetID)
	if envID == "" {
		_ = p.pool.QueryRow(ctx, `SELECT id::text FROM project_environments WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1`, projectID, orgID).Scan(&envID)
	}
	if targetID == "" || envID == "" {
		return domain.Deployment{}, apperr.BadRequest("NO_DEPLOY_TARGET", "项目尚未配置部署环境或部署目标")
	}
	// 同一项目与环境同一时刻仅允许一个进行中的发布任务，防止并发构建互相覆盖线上槽位。
	var runningID string
	_ = p.pool.QueryRow(ctx, `
		SELECT id::text FROM deployments
		WHERE organization_id = $1::uuid AND project_id = $2::uuid AND environment_id = $3::uuid
		  AND status IN ('queued', 'building', 'deploying', 'health_checking')
		ORDER BY created_at DESC LIMIT 1
	`, orgID, projectID, envID).Scan(&runningID)
	if runningID != "" {
		return domain.Deployment{}, apperr.Conflict("DEPLOY_IN_PROGRESS", "当前环境已有正在执行中的发布任务，请等待完成后再发起新版本")
	}
	if reqIDs == nil {
		reqIDs = []string{}
	}
	now := time.Now()
	d := domain.Deployment{
		ID:                   db.NewUUIDv7(),
		OrganizationID:       orgID,
		ProjectID:            projectID,
		EnvironmentID:        envID,
		DeployTargetID:       targetID,
		RequirementIDs:       reqIDs,
		PreviousDeploymentID: rollbackOf,
		CommitSHA:            "HEAD",
		VersionTag:           versionTag,
		Slot:                 "green",
		Status:               "deploying",
		Steps:                []domain.DeploymentStep{{Name: "准备发布", Status: "running"}},
		StartedAt:            &now,
		CreatedAt:            now,
	}
	reqBytes, _ := json.Marshal(reqIDs)
	stepsBytes, _ := json.Marshal(d.Steps)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO deployments (id, organization_id, project_id, environment_id, deploy_target_id, requirement_ids, previous_deployment_id, commit_sha, version_tag, slot, status, steps, started_at)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, NULLIF($7, '')::uuid, $8, $9, $10, $11, $12, $13)
	`, d.ID, orgID, projectID, envID, targetID, reqBytes, rollbackOf, d.CommitSHA, versionTag, d.Slot, d.Status, stepsBytes, d.StartedAt)
	return d, err
}

// BindDeploymentJob 将部署记录与对应的异步部署任务关联，便于运行日志接口与审计追踪直接回查部署任务日志。
func (p *PGStore) BindDeploymentJob(ctx context.Context, depID, jobID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE deployments SET job_id = NULLIF($2, '')::uuid, updated_at = NOW() WHERE id = $1::uuid
	`, depID, jobID)
	return err
}

// UpdateDeploymentStatus 更新部署状态、活跃槽位、执行步骤明细与总耗时。
// 当新部署变为 active 时，自动将同一项目与环境下的历史 active 部署标记为 superseded，确保线上版本唯一。
func (p *PGStore) UpdateDeploymentStatus(ctx context.Context, depID, status, slot string, steps []domain.DeploymentStep, durationMS int64) error {
	stepsBytes, _ := json.Marshal(steps)
	if status == "active" {
		_, err := p.pool.Exec(ctx, `
			WITH cur AS (
				UPDATE deployments
				SET status = $2, slot = COALESCE(NULLIF($3, ''), slot), steps = $4, duration_ms = $5,
				    finished_at = NOW(), updated_at = NOW()
				WHERE id = $1::uuid
				RETURNING id, organization_id, project_id, environment_id
			)
			UPDATE deployments d
			SET status = 'superseded', updated_at = NOW()
			FROM cur
			WHERE d.organization_id = cur.organization_id
			  AND d.project_id = cur.project_id
			  AND d.environment_id = cur.environment_id
			  AND d.id <> cur.id
			  AND d.status = 'active'
		`, depID, status, slot, stepsBytes, durationMS)
		return err
	}
	_, err := p.pool.Exec(ctx, `
		UPDATE deployments SET status = $2, slot = COALESCE(NULLIF($3, ''), slot), steps = $4, duration_ms = $5,
		       finished_at = CASE WHEN $2 IN ('active','failed','rolled_back') THEN NOW() ELSE finished_at END, updated_at = NOW()
		WHERE id = $1::uuid
	`, depID, status, slot, stepsBytes, durationMS)
	return err
}

// UpdateProjectEnvironmentURL 在部署成功后回写项目运行环境的真实可访问地址。
func (p *PGStore) UpdateProjectEnvironmentURL(ctx context.Context, orgID, projectID, envKind, accessURL string) error {
	accessURL = strings.TrimSpace(accessURL)
	if accessURL == "" {
		return nil
	}
	envKind = strings.TrimSpace(envKind)
	if envKind == "" {
		envKind = "production"
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE project_environments SET url = $4, status = 'running', updated_at = NOW()
		WHERE organization_id = $1::uuid AND project_id = $2::uuid AND kind = $3 AND deleted_at IS NULL
	`, orgID, projectID, envKind, accessURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		_, err = p.pool.Exec(ctx, `
			UPDATE project_environments SET url = $3, status = 'running', updated_at = NOW()
			WHERE id = (
				SELECT id FROM project_environments
				WHERE organization_id = $1::uuid AND project_id = $2::uuid AND deleted_at IS NULL
				ORDER BY created_at DESC LIMIT 1
			)
		`, orgID, projectID, accessURL)
		return err
	}
	return nil
}

// GetProjectDeployScript 按项目、部署目标与目标驱动类型读取已沉淀的可复用部署脚本；不存在时返回 (nil, nil)。
func (p *PGStore) GetProjectDeployScript(ctx context.Context, orgID, projectID, deployTargetID, provider string) (*domain.ProjectDeployScript, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "docker_local"
	}
	var ds domain.ProjectDeployScript
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, project_id::text, deploy_target_id::text,
		       provider, script, notes, last_verified_at, last_version_tag, updated_by, created_at, updated_at
		FROM project_deploy_scripts
		WHERE organization_id = $1::uuid
		  AND project_id = $2::uuid
		  AND deploy_target_id = $3::uuid
		  AND provider = $4
	`, orgID, projectID, deployTargetID, provider).Scan(
		&ds.ID, &ds.OrganizationID, &ds.ProjectID, &ds.DeployTargetID,
		&ds.Provider, &ds.Script, &ds.Notes, &ds.LastVerifiedAt, &ds.LastVersionTag, &ds.UpdatedBy, &ds.CreatedAt, &ds.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("查询项目部署脚本失败: %w", err)
	}
	return &ds, nil
}

// UpsertProjectDeployScript 保存或更新指定项目与部署目标的可复用部署脚本。
func (p *PGStore) UpsertProjectDeployScript(ctx context.Context, ds domain.ProjectDeployScript) (domain.ProjectDeployScript, error) {
	ds.Provider = strings.TrimSpace(ds.Provider)
	if ds.Provider == "" {
		ds.Provider = "docker_local"
	}
	if ds.UpdatedBy != "user" {
		ds.UpdatedBy = "ai"
	}
	if strings.TrimSpace(ds.ID) == "" {
		ds.ID = db.NewUUIDv7()
	}
	var out domain.ProjectDeployScript
	err := p.pool.QueryRow(ctx, `
		INSERT INTO project_deploy_scripts (
			id, organization_id, project_id, deploy_target_id, provider,
			script, notes, last_verified_at, last_version_tag, updated_by, created_at, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3::uuid, $4::uuid, $5,
			$6, $7, $8, $9, $10, NOW(), NOW()
		)
		ON CONFLICT (organization_id, project_id, deploy_target_id, provider)
		DO UPDATE SET
			script = EXCLUDED.script,
			notes = EXCLUDED.notes,
			last_verified_at = COALESCE(EXCLUDED.last_verified_at, project_deploy_scripts.last_verified_at),
			last_version_tag = CASE WHEN EXCLUDED.last_version_tag <> '' THEN EXCLUDED.last_version_tag ELSE project_deploy_scripts.last_version_tag END,
			updated_by = EXCLUDED.updated_by,
			updated_at = NOW()
		RETURNING id::text, organization_id::text, project_id::text, deploy_target_id::text,
		          provider, script, notes, last_verified_at, last_version_tag, updated_by, created_at, updated_at
	`, ds.ID, ds.OrganizationID, ds.ProjectID, ds.DeployTargetID, ds.Provider,
		ds.Script, ds.Notes, ds.LastVerifiedAt, ds.LastVersionTag, ds.UpdatedBy,
	).Scan(
		&out.ID, &out.OrganizationID, &out.ProjectID, &out.DeployTargetID,
		&out.Provider, &out.Script, &out.Notes, &out.LastVerifiedAt, &out.LastVersionTag, &out.UpdatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return domain.ProjectDeployScript{}, fmt.Errorf("保存项目部署脚本失败: %w", err)
	}
	return out, nil
}

// DeleteProjectDeployScript 清空指定项目与部署目标已保存的部署脚本，下次部署将重新由 AI 探索生成。
func (p *PGStore) DeleteProjectDeployScript(ctx context.Context, orgID, projectID, deployTargetID, provider string) error {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		provider = "docker_local"
	}
	_, err := p.pool.Exec(ctx, `
		DELETE FROM project_deploy_scripts
		WHERE organization_id = $1::uuid
		  AND project_id = $2::uuid
		  AND deploy_target_id = $3::uuid
		  AND provider = $4
	`, orgID, projectID, deployTargetID, provider)
	if err != nil {
		return fmt.Errorf("删除项目部署脚本失败: %w", err)
	}
	return nil
}
