-- 0014: 项目 slug 全局唯一化。
-- 背景：/apps/{slug} 公开托管入口与托管静态发布目录过去只按 slug 定位，
-- 不同租户使用相同 slug 会互相覆盖目录或串站访问。现将活跃项目的 slug 收紧为全平台唯一。
-- 1) 对历史跨租户重复的 slug 去重：保留最早创建的一条，其余追加项目 ID 前缀作为后缀。
UPDATE projects p
SET slug = left(p.slug, 34) || '-' || left(replace(p.id::text, '-', ''), 6),
    updated_at = NOW()
WHERE p.deleted_at IS NULL
  AND EXISTS (
    SELECT 1 FROM projects q
    WHERE q.deleted_at IS NULL
      AND q.slug = p.slug
      AND q.id <> p.id
      AND (q.created_at < p.created_at OR (q.created_at = p.created_at AND q.id < p.id))
  );

-- 2) 全平台活跃项目 slug 唯一约束（软删除项目不占用 slug，但发布目录已按 organization_id 分目录隔离）。
CREATE UNIQUE INDEX IF NOT EXISTS uq_projects_slug_active ON projects (slug) WHERE deleted_at IS NULL;
COMMENT ON INDEX uq_projects_slug_active IS '活跃项目 slug 全平台唯一，保证 /apps/{slug} 与托管静态目录能唯一定位到租户项目';
