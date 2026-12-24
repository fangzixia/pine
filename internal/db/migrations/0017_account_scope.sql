-- 账号管理分层：区分个人工作区与团队组织，供平台系统管理员只管理团队组织中的所有者/管理员账号。
ALTER TABLE organizations ADD COLUMN IF NOT EXISTS is_personal BOOLEAN NOT NULL DEFAULT FALSE;
COMMENT ON COLUMN organizations.is_personal IS '是否为个人工作区：注册或平台开通账号时自动创建的单人空间，不计入“管理员账号”管理范围';

-- 存量个人工作区回填：由唯一所有者本人创建且仅有一名成员的组织视为个人工作区。
UPDATE organizations o
SET is_personal = TRUE
WHERE o.deleted_at IS NULL
  AND o.created_by IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM organization_members om
      WHERE om.organization_id = o.id AND om.user_id = o.created_by AND om.role = 'owner'
  )
  AND (
      SELECT COUNT(*) FROM organization_members om2 WHERE om2.organization_id = o.id
  ) = 1;
