package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"matrix/internal/apperr"
	"matrix/internal/db"
	"matrix/internal/domain"
)

func (p *PGStore) listRepositoriesByOrg(ctx context.Context, orgID string) (map[string][]domain.ProjectRepository, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, name, repo_url, mount_path, is_primary, last_commit_sha, created_at, updated_at
		FROM project_repositories
		WHERE organization_id = $1::uuid
		ORDER BY is_primary DESC, created_at ASC
	`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]domain.ProjectRepository)
	for rows.Next() {
		var r domain.ProjectRepository
		if err := rows.Scan(&r.ID, &r.OrganizationID, &r.ProjectID, &r.Name, &r.RepoURL, &r.MountPath, &r.IsPrimary, &r.LastCommitSHA, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out[r.ProjectID] = append(out[r.ProjectID], r)
	}
	return out, rows.Err()
}

func (p *PGStore) listRepositoriesByProject(ctx context.Context, orgID, projectID string) ([]domain.ProjectRepository, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT id::text, organization_id::text, project_id::text, name, repo_url, mount_path, is_primary, last_commit_sha, created_at, updated_at
		FROM project_repositories
		WHERE organization_id = $1::uuid AND project_id = $2::uuid
		ORDER BY is_primary DESC, created_at ASC
	`, orgID, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.ProjectRepository, 0)
	for rows.Next() {
		var r domain.ProjectRepository
		if err := rows.Scan(&r.ID, &r.OrganizationID, &r.ProjectID, &r.Name, &r.RepoURL, &r.MountPath, &r.IsPrimary, &r.LastCommitSHA, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddProjectRepository 为项目新增一个 Git 仓库挂载条目。
func (p *PGStore) AddProjectRepository(ctx context.Context, repo domain.ProjectRepository) (domain.ProjectRepository, error) {
	if repo.ID == "" {
		repo.ID = db.NewUUIDv7()
	}
	repo.MountPath = domain.NormalizeMountPath(repo.MountPath)
	if repo.MountPath == "" {
		repo.MountPath = domain.DeriveRepoMountPath(repo.RepoURL, repo.Name)
	}
	if repo.Name == "" {
		repo.Name = repo.MountPath
	}
	now := time.Now()
	repo.CreatedAt = now
	repo.UpdatedAt = now
	_, err := p.pool.Exec(ctx, `
		INSERT INTO project_repositories (id, organization_id, project_id, name, repo_url, mount_path, is_primary, last_commit_sha)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8)
	`, repo.ID, repo.OrganizationID, repo.ProjectID, repo.Name, repo.RepoURL, repo.MountPath, repo.IsPrimary, repo.LastCommitSHA)
	return repo, err
}

// DeleteProjectRepository 删除项目下的指定 Git 仓库条目。
func (p *PGStore) DeleteProjectRepository(ctx context.Context, orgID, projectID, repoID string) error {
	tag, err := p.pool.Exec(ctx, `
		DELETE FROM project_repositories WHERE id = $1::uuid AND organization_id = $2::uuid AND project_id = $3::uuid
	`, repoID, orgID, projectID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.NotFound("仓库记录不存在")
	}
	return nil
}

// ReplaceProjectRepositories 事务性全量替换项目的 Git 仓库列表。
func (p *PGStore) ReplaceProjectRepositories(ctx context.Context, orgID, projectID string, repos []domain.ProjectRepository) ([]domain.ProjectRepository, error) {
	norm := normalizeProjectRepos(orgID, projectID, repos)
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `DELETE FROM project_repositories WHERE organization_id = $1::uuid AND project_id = $2::uuid`, orgID, projectID); err != nil {
		return nil, err
	}
	for _, r := range norm {
		if _, err := tx.Exec(ctx, `
			INSERT INTO project_repositories (id, organization_id, project_id, name, repo_url, mount_path, is_primary, last_commit_sha)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8)
		`, r.ID, r.OrganizationID, r.ProjectID, r.Name, r.RepoURL, r.MountPath, r.IsPrimary, r.LastCommitSHA); err != nil {
			return nil, err
		}
	}
	return norm, tx.Commit(ctx)
}

func normalizeProjectRepos(orgID, projectID string, repos []domain.ProjectRepository) []domain.ProjectRepository {
	now := time.Now()
	usedMount := make(map[string]bool, len(repos))
	out := make([]domain.ProjectRepository, 0, len(repos))
	hasPrimary := false
	for _, r := range repos {
		urlStr := strings.TrimSpace(r.RepoURL)
		if urlStr == "" {
			continue
		}
		if r.ID == "" {
			r.ID = db.NewUUIDv7()
		}
		r.OrganizationID = orgID
		r.ProjectID = projectID
		r.RepoURL = urlStr
		base := domain.NormalizeMountPath(r.MountPath)
		if base == "" {
			base = domain.DeriveRepoMountPath(urlStr, r.Name)
		}
		mp := base
		for suffix := 2; usedMount[mp]; suffix++ {
			mp = fmt.Sprintf("%s-%d", base, suffix)
		}
		usedMount[mp] = true
		r.MountPath = mp
		if strings.TrimSpace(r.Name) == "" {
			r.Name = mp
		}
		if r.IsPrimary {
			hasPrimary = true
		}
		if r.CreatedAt.IsZero() {
			r.CreatedAt = now
		}
		r.UpdatedAt = now
		out = append(out, r)
	}
	if len(out) > 0 && !hasPrimary {
		out[0].IsPrimary = true
	}
	return out
}
