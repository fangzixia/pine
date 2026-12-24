package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"matrix/internal/apperr"
	"matrix/internal/db"
	"matrix/internal/domain"
)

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
	if strings.TrimSpace(proj.ProjectType) == "" {
		proj.ProjectType = "general"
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
func (p *PGStore) GetProjectBySlug(ctx context.Context, slug string) (domain.Project, error) {
	proj, err := scanProject(p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, slug, name, description, project_type, avatar_color, tech_stack,
		       repo_provider, default_branch, branch_prefix, repo_auth_type, COALESCE(git_secret_id::text, ''),
		       last_commit_sha, last_synced_at, runtime_image, install_cmd, build_cmd, test_cmd,
		       dockerfile_mode, coding_guidelines, managed_mode, template_id, detected_summary,
		       agent_mode, agent_cli_driver, COALESCE(llm_provider_id::text, ''), llm_model_override, created_at, updated_at
		FROM projects WHERE slug = $1 AND deleted_at IS NULL
	`, slug))
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.Project{}, apperr.NotFound("项目不存在")
		}
		return domain.Project{}, err
	}
	return proj, nil
}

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
		SELECT id::text, organization_id::text, project_id::text, COALESCE(environment_id::text, ''), key, is_secret, COALESCE(plain_value, ''), COALESCE(secret_id::text, ''), COALESCE(source_resource_id::text, ''), created_at
		FROM project_env_vars WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY key
	`, projectID, orgID)
	if err == nil {
		defer evRows.Close()
		for evRows.Next() {
			var v domain.ProjectEnvVar
			if evRows.Scan(&v.ID, &v.OrganizationID, &v.ProjectID, &v.EnvironmentID, &v.Key, &v.IsSecret, &v.Value, &v.SecretID, &v.SourceResourceID, &v.CreatedAt) == nil {
				if v.IsSecret {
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
	det.Memories, _ = p.ListProjectMemories(ctx, orgID, projectID)
	det.Domains, _ = p.ListProjectDomains(ctx, orgID, projectID)
	det.Style, _ = p.GetProjectStyle(ctx, orgID, projectID)
	return det, nil
}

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
		proj.BranchPrefix = "matrix/req-"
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
	if strings.TrimSpace(proj.ProjectType) == "" {
		proj.ProjectType = "general"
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
	for _, r := range normalizeProjectRepos(proj.OrganizationID, proj.ID, proj.Repositories) {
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
			ID: db.NewUUIDv7(), EnvironmentID: prodEnvID, Name: "Blue-Green Deployer", Provider: "deployer_bluegreen", IsActive: true,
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

func (p *PGStore) CreateEnvVar(ctx context.Context, v domain.ProjectEnvVar) (domain.ProjectEnvVar, error) {
	if v.ID == "" {
		v.ID = db.NewUUIDv7()
	}
	v.CreatedAt = time.Now()
	v = encryptEnvVarSecret(p.cipher, v)
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_env_vars (id, organization_id, project_id, environment_id, key, is_secret, plain_value)
		VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7)
	`, v.ID, v.OrganizationID, v.ProjectID, v.EnvironmentID, v.Key, v.IsSecret, v.Value)
	return maskEnvVarSecret(v), err
}

func (p *PGStore) UpdateDeployTarget(ctx context.Context, orgID, projectID, provider string) error {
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
	_ = p.pool.QueryRow(ctx, `SELECT id::text FROM project_environments WHERE project_id = $1::uuid AND deleted_at IS NULL LIMIT 1`, projectID).Scan(&envID)
	if envID == "" {
		return apperr.BadRequest("NO_ENV", "项目缺少运行环境，无法绑定部署目标")
	}
	_, err = p.pool.Exec(ctx, `
		INSERT INTO project_deploy_targets (id, organization_id, project_id, environment_id, name, provider, is_active)
		VALUES ($1, $2::uuid, $3::uuid, $4::uuid, $5, $5, TRUE)
	`, db.NewUUIDv7(), orgID, projectID, envID, provider)
	return err
}

func (p *PGStore) ListRequirements(ctx context.Context, orgID, projectID string) ([]domain.Requirement, error) {
	q := `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(created_by::text, ''), seq_number, title, description, priority, status,
		       branch_name, base_commit_sha, COALESCE(pr_number, 0), pr_url, plan_markdown, current_round,
		       COALESCE(agent_mode_override, ''), COALESCE(active_sandbox_id::text, ''), latest_commit_sha,
		       accepted_at, deployed_at, created_at, updated_at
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
			&r.ID, &r.OrganizationID, &r.ProjectID, &r.CreatedBy, &r.SeqNumber, &r.Title, &r.Description, &r.Priority, &r.Status,
			&r.BranchName, &r.BaseCommitSHA, &r.PRNumber, &r.PRURL, &r.PlanMarkdown, &r.CurrentRound,
			&r.AgentModeOverride, &r.ActiveSandboxID, &r.LatestCommitSHA, &r.AcceptedAt, &r.DeployedAt, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (p *PGStore) CreateRequirement(ctx context.Context, r domain.Requirement, criteria []string, startNow bool) (domain.Requirement, string, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.Requirement{}, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 锁定项目行串行化同项目需求序号分配，避免并发创建命中 uq_requirements_proj_seq 唯一约束报错。
	if _, err := tx.Exec(ctx, `SELECT id FROM projects WHERE id = $1::uuid FOR UPDATE`, r.ProjectID); err != nil {
		return domain.Requirement{}, "", err
	}
	var maxSeq int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq_number), 0) FROM requirements WHERE project_id = $1::uuid`, r.ProjectID).Scan(&maxSeq); err != nil {
		return domain.Requirement{}, "", err
	}
	r.ID = db.NewUUIDv7()
	r.SeqNumber = maxSeq + 1
	r.BranchName = fmt.Sprintf("matrix/req-%d", r.SeqNumber)
	r.Status = domain.StatusDraft
	if startNow {
		r.Status = domain.StatusPlanning
		r.CurrentRound = 1
	}
	r.CreatedAt = time.Now()
	r.UpdatedAt = r.CreatedAt

	if _, err := tx.Exec(ctx, `
		INSERT INTO requirements (id, organization_id, project_id, seq_number, title, description, priority, status, branch_name, current_round, created_by)
		VALUES ($1, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, '')::uuid)
	`, r.ID, r.OrganizationID, r.ProjectID, r.SeqNumber, r.Title, r.Description, r.Priority, string(r.Status), r.BranchName, r.CurrentRound, r.CreatedBy); err != nil {
		return domain.Requirement{}, "", err
	}

	for idx, title := range criteria {
		if _, err := tx.Exec(ctx, `
			INSERT INTO acceptance_check_items (id, organization_id, requirement_id, sort_order, title, ai_status)
			VALUES ($1, $2::uuid, $3::uuid, $4, $5, 'pending')
		`, db.NewUUIDv7(), r.OrganizationID, r.ID, idx+1, title); err != nil {
			return domain.Requirement{}, "", err
		}
	}

	var jobID string
	if startNow {
		jobID = db.NewUUIDv7()
		payloadBytes, _ := json.Marshal(map[string]any{"round": 1})
		if _, err := tx.Exec(ctx, `
			INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'analyze', $5, $6, 'queued')
		`, jobID, r.OrganizationID, r.ProjectID, r.ID, fmt.Sprintf("AI 需求分析与优化 · #%d %s", r.SeqNumber, r.Title), payloadBytes); err != nil {
			return domain.Requirement{}, "", err
		}
	}
	return r, jobID, tx.Commit(ctx)
}

func (p *PGStore) GetRequirementDetail(ctx context.Context, orgID, reqID string) (*RequirementDetail, error) {
	var r domain.Requirement
	err := p.pool.QueryRow(ctx, `
		SELECT id::text, organization_id::text, project_id::text, COALESCE(created_by::text, ''), seq_number, title, description, priority, status,
		       branch_name, base_commit_sha, COALESCE(pr_number, 0), pr_url, plan_markdown, current_round,
		       COALESCE(agent_mode_override, ''), COALESCE(active_sandbox_id::text, ''), latest_commit_sha,
		       COALESCE(release_tag, ''), COALESCE(merged_commit_sha, ''),
		       accepted_at, deployed_at, created_at, updated_at
		FROM requirements WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
	`, reqID, orgID).Scan(
		&r.ID, &r.OrganizationID, &r.ProjectID, &r.CreatedBy, &r.SeqNumber, &r.Title, &r.Description, &r.Priority, &r.Status,
		&r.BranchName, &r.BaseCommitSHA, &r.PRNumber, &r.PRURL, &r.PlanMarkdown, &r.CurrentRound,
		&r.AgentModeOverride, &r.ActiveSandboxID, &r.LatestCommitSHA, &r.ReleaseTag, &r.MergedCommitSHA,
		&r.AcceptedAt, &r.DeployedAt, &r.CreatedAt, &r.UpdatedAt,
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
		SELECT id::text, organization_id::text, requirement_id::text, COALESCE(sandbox_id::text, ''), round_no, phase, instruction, current_action, agent_mode, llm_provider, llm_model, status, commit_sha, tool_calls, additions, deletions, token_input, token_output, cost_micros, summary, error_message, started_at, finished_at, created_at
		FROM requirement_runs WHERE requirement_id = $1::uuid AND organization_id = $2::uuid ORDER BY round_no DESC, created_at DESC
	`, reqID, orgID)
	if err == nil {
		defer runRows.Close()
		for runRows.Next() {
			var run domain.RequirementRun
			if runRows.Scan(&run.ID, &run.OrganizationID, &run.RequirementID, &run.SandboxID, &run.RoundNo, &run.Phase, &run.Instruction, &run.CurrentAction, &run.AgentMode, &run.LLMProvider, &run.LLMModel, &run.Status, &run.CommitSHA, &run.ToolCalls, &run.Additions, &run.Deletions, &run.TokenInput, &run.TokenOutput, &run.CostMicros, &run.Summary, &run.ErrorMessage, &run.StartedAt, &run.FinishedAt, &run.CreatedAt) == nil {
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

	chkRows, err := p.pool.Query(ctx, `
		SELECT id::text, requirement_id::text, COALESCE(report_id::text, ''), sort_order, title, ai_status, COALESCE(evidence, ''), confirmed, fixed_in_round, checked_at, verdict, sign_note, signed_by
		FROM acceptance_check_items WHERE requirement_id = $1::uuid AND organization_id = $2::uuid ORDER BY sort_order
	`, reqID, orgID)
	if err == nil {
		defer chkRows.Close()
		for chkRows.Next() {
			var ci domain.AcceptanceCheckItem
			if chkRows.Scan(&ci.ID, &ci.RequirementID, &ci.ReportID, &ci.SortOrder, &ci.Title, &ci.AIStatus, &ci.Evidence, &ci.Confirmed, &ci.FixedInRound, &ci.CheckedAt, &ci.Verdict, &ci.SignNote, &ci.SignedBy) == nil {
				det.CheckItems = append(det.CheckItems, ci)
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
		SELECT id::text FROM jobs WHERE requirement_id = $1::uuid AND organization_id = $2::uuid AND status IN ('queued','running') ORDER BY created_at DESC LIMIT 1
	`, reqID, orgID).Scan(&det.ActiveJobID)
	return det, nil
}

// UpsertCheckItems 批量写入或更新需求的验收标准条目及其 AI 核验状态与证据。
func (p *PGStore) UpsertCheckItems(ctx context.Context, orgID, reqID string, items []domain.AcceptanceCheckItem) ([]domain.AcceptanceCheckItem, error) {
	out := make([]domain.AcceptanceCheckItem, 0, len(items))
	for i, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		if it.ID == "" {
			it.ID = db.NewUUIDv7()
		}
		if it.SortOrder <= 0 {
			it.SortOrder = i + 1
		}
		if strings.TrimSpace(it.AIStatus) == "" {
			it.AIStatus = "pending"
		}
		it.RequirementID = reqID
		_, err := p.pool.Exec(ctx, `
			INSERT INTO acceptance_check_items (id, organization_id, requirement_id, sort_order, title, ai_status, evidence, confirmed, fixed_in_round)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (id) DO UPDATE SET
				sort_order = EXCLUDED.sort_order,
				title = EXCLUDED.title,
				ai_status = EXCLUDED.ai_status,
				evidence = CASE WHEN EXCLUDED.evidence <> '' THEN EXCLUDED.evidence ELSE acceptance_check_items.evidence END,
				fixed_in_round = COALESCE(EXCLUDED.fixed_in_round, acceptance_check_items.fixed_in_round),
				updated_at = NOW()
		`, it.ID, orgID, reqID, it.SortOrder, title, it.AIStatus, it.Evidence, it.Confirmed, it.FixedInRound)
		if err != nil {
			return nil, fmt.Errorf("写入验收标准条目失败: %w", err)
		}
		out = append(out, it)
	}
	return out, nil
}

// ReplaceCheckItems 以事务方式整表替换需求验收标准：保留已有条目的 AI 证据与人工签核记录，未出现条目被删除。
func (p *PGStore) ReplaceCheckItems(ctx context.Context, orgID, reqID string, items []domain.AcceptanceCheckItem) ([]domain.AcceptanceCheckItem, error) {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("开启验收标准替换事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM requirements WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL)`, reqID, orgID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, apperr.NotFound("需求不存在")
	}

	oldRows, err := tx.Query(ctx, `
		SELECT id::text, requirement_id::text, COALESCE(report_id::text, ''), sort_order, title, ai_status, COALESCE(evidence, ''), confirmed, fixed_in_round, checked_at, verdict, sign_note, signed_by
		FROM acceptance_check_items WHERE requirement_id = $1::uuid AND organization_id = $2::uuid
		FOR UPDATE
	`, reqID, orgID)
	if err != nil {
		return nil, err
	}
	existing := make(map[string]domain.AcceptanceCheckItem)
	for oldRows.Next() {
		var ci domain.AcceptanceCheckItem
		if err := oldRows.Scan(&ci.ID, &ci.RequirementID, &ci.ReportID, &ci.SortOrder, &ci.Title, &ci.AIStatus, &ci.Evidence, &ci.Confirmed, &ci.FixedInRound, &ci.CheckedAt, &ci.Verdict, &ci.SignNote, &ci.SignedBy); err != nil {
			oldRows.Close()
			return nil, err
		}
		existing[ci.ID] = ci
	}
	oldRows.Close()
	if err := oldRows.Err(); err != nil {
		return nil, err
	}

	final := make([]domain.AcceptanceCheckItem, 0, len(items))
	for _, it := range items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		var item domain.AcceptanceCheckItem
		if prev, found := existing[it.ID]; found && it.ID != "" {
			item = prev
		} else {
			item = domain.AcceptanceCheckItem{
				AIStatus: "pending",
				Verdict:  "pending",
			}
		}
		item.RequirementID = reqID
		item.Title = title
		item.SortOrder = len(final) + 1
		final = append(final, item)
	}

	if _, err := tx.Exec(ctx, `DELETE FROM acceptance_check_items WHERE requirement_id = $1::uuid AND organization_id = $2::uuid`, reqID, orgID); err != nil {
		return nil, fmt.Errorf("清理旧验收标准失败: %w", err)
	}
	for i := range final {
		if final[i].ID == "" {
			final[i].ID = db.NewUUIDv7()
		}
		it := final[i]
		if _, err := tx.Exec(ctx, `
			INSERT INTO acceptance_check_items
				(id, organization_id, requirement_id, report_id, sort_order, title, ai_status, evidence, confirmed, fixed_in_round, checked_at, verdict, sign_note, signed_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		`, it.ID, orgID, reqID, it.ReportID, it.SortOrder, it.Title, it.AIStatus, it.Evidence, it.Confirmed, it.FixedInRound, it.CheckedAt, it.Verdict, it.SignNote, it.SignedBy); err != nil {
			return nil, fmt.Errorf("写入验收标准失败: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("提交验收标准替换事务失败: %w", err)
	}
	return final, nil
}

// SignOffCheckItem 记录真人对单条验收标准的签核结论与说明，只更新人工签核字段。
func (p *PGStore) SignOffCheckItem(ctx context.Context, orgID, reqID, itemID, verdict, note, signedBy string, at time.Time) (domain.AcceptanceCheckItem, error) {
	signNote := strings.TrimSpace(note)
	by := signedBy
	confirmed := verdict == "passed"
	var checkedAtArg any
	if verdict == "pending" {
		confirmed = false
		signNote = ""
		by = ""
	} else {
		checkedAtArg = at
	}
	tag, err := p.pool.Exec(ctx, `
		UPDATE acceptance_check_items SET
			verdict = $4,
			sign_note = $5,
			signed_by = $6,
			confirmed = $7,
			checked_at = $8,
			updated_at = NOW()
		WHERE id = $1::uuid AND requirement_id = $2::uuid AND organization_id = $3::uuid
	`, itemID, reqID, orgID, verdict, signNote, by, confirmed, checkedAtArg)
	if err != nil {
		return domain.AcceptanceCheckItem{}, fmt.Errorf("保存验收签核失败: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.AcceptanceCheckItem{}, apperr.NotFound("验收标准不存在")
	}
	return p.getCheckItemByID(ctx, orgID, reqID, itemID)
}

func (p *PGStore) getCheckItemByID(ctx context.Context, orgID, reqID, itemID string) (domain.AcceptanceCheckItem, error) {
	var ci domain.AcceptanceCheckItem
	if err := p.pool.QueryRow(ctx, `
		SELECT id::text, requirement_id::text, COALESCE(report_id::text, ''), sort_order, title, ai_status, COALESCE(evidence, ''), confirmed, fixed_in_round, checked_at, verdict, sign_note, signed_by
		FROM acceptance_check_items WHERE id = $1::uuid AND requirement_id = $2::uuid AND organization_id = $3::uuid
	`, itemID, reqID, orgID).Scan(&ci.ID, &ci.RequirementID, &ci.ReportID, &ci.SortOrder, &ci.Title, &ci.AIStatus, &ci.Evidence, &ci.Confirmed, &ci.FixedInRound, &ci.CheckedAt, &ci.Verdict, &ci.SignNote, &ci.SignedBy); err != nil {
		return domain.AcceptanceCheckItem{}, err
	}
	return ci, nil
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

// ResetAcceptanceSignOffs 清空上一轮人工签核与报告结论，用于开始新一轮开发时重置验收状态。
func (p *PGStore) ResetAcceptanceSignOffs(ctx context.Context, orgID, reqID string) error {
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE acceptance_check_items SET verdict = 'pending', sign_note = '', signed_by = '', confirmed = FALSE, checked_at = NULL, updated_at = NOW()
		WHERE requirement_id = $1::uuid AND organization_id = $2::uuid
	`, reqID, orgID); err != nil {
		return fmt.Errorf("重置验收签核失败: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE acceptance_reports SET decision = 'pending', review_note = '', reviewed_at = NULL
		WHERE id = (
			SELECT id FROM acceptance_reports WHERE requirement_id = $1::uuid AND organization_id = $2::uuid
			ORDER BY round_no DESC, created_at DESC LIMIT 1
		)
	`, reqID, orgID); err != nil {
		return fmt.Errorf("重置验收结论失败: %w", err)
	}
	return tx.Commit(ctx)
}

func (p *PGStore) TransitionRequirement(ctx context.Context, orgID, reqID string, target domain.RequirementStatus, note string) (domain.Requirement, string, error) {
	// 状态流转必须在事务中锁定需求行后完成“校验 + 建任务 + 改状态”，避免并发请求重复增加轮次或重复创建任务。
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return domain.Requirement{}, "", fmt.Errorf("开启状态流转事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var curStatus string
	var currentRound, seqNumber int
	var projectID, title string
	err = tx.QueryRow(ctx, `
		SELECT status, current_round, project_id::text, seq_number, title
		FROM requirements
		WHERE id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL
		FOR UPDATE
	`, reqID, orgID).Scan(&curStatus, &currentRound, &projectID, &seqNumber, &title)
	if err != nil {
		if err == pgx.ErrNoRows {
			return domain.Requirement{}, "", apperr.NotFound("需求不存在")
		}
		return domain.Requirement{}, "", err
	}
	if err := domain.ValidateTransition(domain.RequirementStatus(curStatus), target); err != nil {
		return domain.Requirement{}, "", apperr.Conflict("INVALID_STATE_TRANSITION", err.Error())
	}
	if curStatus == string(domain.StatusReviewing) && target == domain.StatusDeveloping && strings.TrimSpace(note) == "" {
		return domain.Requirement{}, "", apperr.Validation("驳回验收时必须填写反馈意见", map[string]string{"note": "必填"})
	}

	var jobID string
	if target == domain.StatusDeveloping {
		currentRound++
		jobID = db.NewUUIDv7()
		payloadBytes, _ := json.Marshal(map[string]any{"round": currentRound, "instruction": note})
		if _, err = tx.Exec(ctx, `
			INSERT INTO jobs (id, organization_id, project_id, requirement_id, kind, title, payload, status)
			VALUES ($1, $2::uuid, $3::uuid, $4::uuid, 'develop', $5, $6, 'queued')
		`, jobID, orgID, projectID, reqID, fmt.Sprintf("AI develop · #%d %s", seqNumber, title), payloadBytes); err != nil {
			return domain.Requirement{}, "", err
		}
	}
	if _, err = tx.Exec(ctx, `
		UPDATE requirements SET status = $3, current_round = $4,
		       accepted_at = CASE WHEN $3 = 'accepted' THEN NOW() ELSE accepted_at END,
		       deployed_at = CASE WHEN $3 = 'deployed' THEN NOW() ELSE deployed_at END,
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
	return det.Requirement, jobID, nil
}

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

func (p *PGStore) CancelJob(ctx context.Context, orgID, jobID string) error {
	_, err := p.pool.Exec(ctx, `UPDATE jobs SET status = 'canceled', finished_at = NOW(), updated_at = NOW() WHERE id = $1::uuid AND organization_id = $2::uuid`, jobID, orgID)
	return err
}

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
	return j, err
}

func (p *PGStore) AppendJobLog(ctx context.Context, jobID, kind, text string) (domain.JobLog, error) {
	var lg domain.JobLog
	err := p.pool.QueryRow(ctx, `
		INSERT INTO job_logs (job_id, kind, text) VALUES ($1::uuid, $2, $3)
		RETURNING id, job_id::text, ts, kind, text
	`, jobID, kind, text).Scan(&lg.ID, &lg.JobID, &lg.TS, &lg.Kind, &lg.Text)
	return lg, err
}

func (p *PGStore) UpdateJobState(ctx context.Context, jobID, status string, progress int, errMsg string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE jobs SET status = $2, progress = $3, last_error = $4,
		       started_at = CASE WHEN $2 = 'running' AND started_at IS NULL THEN NOW() ELSE started_at END,
		       finished_at = CASE WHEN $2 IN ('succeeded','failed','canceled') THEN NOW() ELSE finished_at END,
		       updated_at = NOW()
		WHERE id = $1::uuid
	`, jobID, status, progress, errMsg)
	return err
}

func (p *PGStore) CreateRun(ctx context.Context, run domain.RequirementRun) (domain.RequirementRun, error) {
	if run.ID == "" {
		run.ID = db.NewUUIDv7()
	}
	now := time.Now()
	run.CreatedAt = now
	if run.StartedAt == nil {
		run.StartedAt = &now
	}
	_, err := p.pool.Exec(ctx, `
		INSERT INTO requirement_runs (id, organization_id, requirement_id, sandbox_id, round_no, phase, instruction, current_action, agent_mode, llm_provider, llm_model, status, started_at)
		VALUES ($1, $2::uuid, $3::uuid, NULLIF($4, '')::uuid, $5, $6, $7, $8, COALESCE(NULLIF($9,''),'builtin'), $10, $11, $12, $13)
	`, run.ID, run.OrganizationID, run.RequirementID, run.SandboxID, run.RoundNo, run.Phase, run.Instruction, run.CurrentAction, run.AgentMode, run.LLMProvider, run.LLMModel, run.Status, run.StartedAt)
	return run, err
}

func (p *PGStore) FinishRun(ctx context.Context, runID, status, summary, errMsg, commitSHA string, toolCalls, additions, deletions int, tokIn, tokOut, costMicros int64) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE requirement_runs SET status = $2, summary = $3, error_message = $4, commit_sha = $5,
		       tool_calls = $6, additions = $7, deletions = $8, token_input = $9, token_output = $10, cost_micros = $11, finished_at = NOW()
		WHERE id = $1::uuid
	`, runID, status, summary, errMsg, commitSHA, toolCalls, additions, deletions, tokIn, tokOut, costMicros)
	return err
}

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

func (p *PGStore) UpdateRequirementRuntime(ctx context.Context, orgID, reqID string, status domain.RequirementStatus, commitSHA, sandboxID string) error {
	_, err := p.pool.Exec(ctx, `
		UPDATE requirements SET
		       status = COALESCE(NULLIF($3, ''), status),
		       latest_commit_sha = COALESCE(NULLIF($4, ''), latest_commit_sha),
		       active_sandbox_id = COALESCE(NULLIF($5, '')::uuid, active_sandbox_id),
		       updated_at = NOW()
		WHERE id = $1::uuid AND organization_id = $2::uuid
	`, reqID, orgID, string(status), commitSHA, sandboxID)
	return err
}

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

func (p *PGStore) TriggerDeployment(ctx context.Context, orgID, projectID, envID, versionTag string, reqIDs []string, rollbackOf string) (domain.Deployment, error) {
	var targetID string
	_ = p.pool.QueryRow(ctx, `
		SELECT id::text FROM project_deploy_targets WHERE project_id = $1::uuid AND organization_id = $2::uuid AND deleted_at IS NULL ORDER BY is_active DESC LIMIT 1
	`, projectID, orgID).Scan(&targetID)
	if envID == "" {
		_ = p.pool.QueryRow(ctx, `SELECT id::text FROM project_environments WHERE project_id = $1::uuid AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1`, projectID).Scan(&envID)
	}
	if targetID == "" || envID == "" {
		return domain.Deployment{}, apperr.BadRequest("NO_DEPLOY_TARGET", "项目尚未配置部署环境或部署目标")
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

func (p *PGStore) UpdateDeploymentStatus(ctx context.Context, depID, status, slot string, steps []domain.DeploymentStep, durationMS int64) error {
	stepsBytes, _ := json.Marshal(steps)
	_, err := p.pool.Exec(ctx, `
		UPDATE deployments SET status = $2, slot = COALESCE(NULLIF($3, ''), slot), steps = $4, duration_ms = $5,
		       finished_at = CASE WHEN $2 IN ('active','failed','rolled_back') THEN NOW() ELSE finished_at END, updated_at = NOW()
		WHERE id = $1::uuid
	`, depID, status, slot, stepsBytes, durationMS)
	return err
}

func (p *PGStore) AdvanceMockJobs(context.Context, time.Time) error {
	return nil
}
