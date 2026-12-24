-- 账号去归属化：账号只属于用户本人，组织仅维护成员关系；新增一次性账号令牌承载激活与密码重置。
CREATE TABLE IF NOT EXISTS account_tokens (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id),
    purpose TEXT NOT NULL CHECK (purpose IN ('activate', 'password_reset')),
    token_hash BYTEA UNIQUE NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_account_tokens_user_purpose ON account_tokens (user_id, purpose);
COMMENT ON TABLE account_tokens IS '账号一次性令牌：账号激活（组织/平台开户）与密码重置；库内仅存 SHA-256 摘要，使用后即失效';
COMMENT ON COLUMN users.password_hash IS 'Argon2id 密码哈希；为 NULL 表示账号尚未激活（由本人通过激活邮件设置密码后方可登录）';
