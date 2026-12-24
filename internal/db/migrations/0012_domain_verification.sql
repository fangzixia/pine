-- 0012 域名归属验证：为自定义域名补充 DNS TXT 验证令牌与验证时间，支持删除域名时同步撤销边缘路由。
ALTER TABLE project_domains ADD COLUMN IF NOT EXISTS verification_token TEXT NOT NULL DEFAULT '';
ALTER TABLE project_domains ADD COLUMN IF NOT EXISTS verified_at TIMESTAMPTZ;

COMMENT ON COLUMN project_domains.verification_token IS '域名归属验证令牌：需在 _matrix-verify.<hostname> 添加 TXT 记录 matrix-verify=<token>';
COMMENT ON COLUMN project_domains.verified_at IS '域名归属验证通过时间；未验证的域名不推送边缘反向代理路由';
