-- 验收标准逐条签核：将「用户对每条验收标准的判定、说明、签核人」与 AI 自检状态分离，形成可追溯的人工签核证据。
ALTER TABLE acceptance_check_items
    ADD COLUMN IF NOT EXISTS verdict TEXT NOT NULL DEFAULT 'pending',
    ADD COLUMN IF NOT EXISTS sign_note TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS signed_by TEXT NOT NULL DEFAULT '';

COMMENT ON COLUMN acceptance_check_items.verdict IS '人工签核结论：pending（未签核）/ passed（认可通过）/ failed（不认可）';
COMMENT ON COLUMN acceptance_check_items.sign_note IS '人工签核说明，例如不认可的具体原因';
COMMENT ON COLUMN acceptance_check_items.signed_by IS '签核人标识（用户 ID 或邮箱），用于追溯每条验收标准的确认来源';
COMMENT ON COLUMN acceptance_check_items.confirmed IS '兼容字段：verdict = passed 时为 true';
