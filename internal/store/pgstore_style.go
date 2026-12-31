package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"pine/internal/domain"
	"pine/internal/timeutil"
)

// GetProjectStyle 查询指定项目的产品风格与编译后的设计规范（未配置时返回 nil）。
func (p *PGStore) GetProjectStyle(ctx context.Context, orgID, projectID string) (*domain.ProjectStyle, error) {
	var (
		st     domain.ProjectStyle
		imgRaw []byte
	)
	err := p.pool.QueryRow(ctx, `
		SELECT project_id::text, organization_id::text, preset_id, brand_color, density,
		       preference_note, reference_images, COALESCE(source_project_id::text, ''),
		       style_summary, compiled_spec_md, updated_at
		FROM project_styles
		WHERE project_id = $1::uuid AND organization_id = $2::uuid
	`, projectID, orgID).Scan(
		&st.ProjectID, &st.OrganizationID, &st.PresetID, &st.BrandColor, &st.Density,
		&st.PreferenceNote, &imgRaw, &st.SourceProjectID,
		&st.StyleSummary, &st.CompiledSpecMD, &st.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("查询项目产品风格失败: %w", err)
	}
	if len(imgRaw) > 0 {
		_ = json.Unmarshal(imgRaw, &st.ReferenceImages)
	}
	if st.ReferenceImages == nil {
		st.ReferenceImages = []domain.StyleReferenceImage{}
	}
	return &st, nil
}

// UpsertProjectStyle 保存或更新项目的产品风格配置与编译后的工程设计规范。
func (p *PGStore) UpsertProjectStyle(ctx context.Context, style domain.ProjectStyle) (domain.ProjectStyle, error) {
	if style.ReferenceImages == nil {
		style.ReferenceImages = []domain.StyleReferenceImage{}
	}
	imgRaw, err := json.Marshal(style.ReferenceImages)
	if err != nil {
		return domain.ProjectStyle{}, fmt.Errorf("序列化参考图片失败: %w", err)
	}
	var srcPtr *string
	if s := strings.TrimSpace(style.SourceProjectID); s != "" {
		srcPtr = &s
	}
	now := timeutil.Now()
	var updatedAt time.Time
	err = p.pool.QueryRow(ctx, `
		INSERT INTO project_styles (
			project_id, organization_id, preset_id, brand_color, density,
			preference_note, reference_images, source_project_id,
			style_summary, compiled_spec_md, updated_at
		) VALUES (
			$1::uuid, $2::uuid, $3, $4, $5,
			$6, $7::jsonb, $8::uuid,
			$9, $10, $11
		)
		ON CONFLICT (project_id) DO UPDATE SET
			preset_id = EXCLUDED.preset_id,
			brand_color = EXCLUDED.brand_color,
			density = EXCLUDED.density,
			preference_note = EXCLUDED.preference_note,
			reference_images = EXCLUDED.reference_images,
			source_project_id = EXCLUDED.source_project_id,
			style_summary = EXCLUDED.style_summary,
			compiled_spec_md = EXCLUDED.compiled_spec_md,
			updated_at = EXCLUDED.updated_at
		WHERE project_styles.organization_id = EXCLUDED.organization_id
		RETURNING updated_at
	`, style.ProjectID, style.OrganizationID, style.PresetID, style.BrandColor, style.Density,
		style.PreferenceNote, imgRaw, srcPtr,
		style.StyleSummary, style.CompiledSpecMD, now,
	).Scan(&updatedAt)
	if err != nil {
		return domain.ProjectStyle{}, fmt.Errorf("保存项目产品风格失败: %w", err)
	}
	style.UpdatedAt = updatedAt
	return style, nil
}
