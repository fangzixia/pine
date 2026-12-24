package store

import (
	"encoding/base64"
	"strings"

	"matrix/internal/crypto"
	"matrix/internal/domain"
)

// encryptedEnvPrefix 标记项目环境变量中已用 AES-256-GCM 加密的敏感值，避免明文落库。
const encryptedEnvPrefix = "enc:v1:"

// SetCipher 注入主密钥加密器，用于项目敏感环境变量的静态加密与透明解密。
func (p *PGStore) SetCipher(c *crypto.Cipher) { p.cipher = c }

// SetCipher 注入主密钥加密器，用于项目敏感环境变量的静态加密与透明解密。
func (m *MemStore) SetCipher(c *crypto.Cipher) { m.cipher = c }

// encryptEnvVarSecret 对 is_secret=true 的环境变量值做静态加密，返回待落库副本。
func encryptEnvVarSecret(c *crypto.Cipher, v domain.ProjectEnvVar) domain.ProjectEnvVar {
	original := v.Value
	if c != nil && v.IsSecret && original != "" && !strings.HasPrefix(original, encryptedEnvPrefix) {
		if ct, nonce, err := c.EncryptSecret(original); err == nil {
			v.Value = encryptedEnvPrefix + base64.StdEncoding.EncodeToString(nonce) + ":" + base64.StdEncoding.EncodeToString(ct)
		}
	}
	return v
}

// maskEnvVarSecret 抹去返回给 API 的敏感环境变量明文。
func maskEnvVarSecret(v domain.ProjectEnvVar) domain.ProjectEnvVar {
	if v.IsSecret {
		v.Value = "••••••••"
	}
	return v
}

// revealEnvVarSecret 在服务端读取时透明解密敏感环境变量；未加密的历史明文保持兼容。
func revealEnvVarSecret(c *crypto.Cipher, value string) string {
	if c == nil || !strings.HasPrefix(value, encryptedEnvPrefix) {
		return value
	}
	parts := strings.SplitN(strings.TrimPrefix(value, encryptedEnvPrefix), ":", 2)
	if len(parts) != 2 {
		return value
	}
	nonce, err1 := base64.StdEncoding.DecodeString(parts[0])
	ct, err2 := base64.StdEncoding.DecodeString(parts[1])
	if err1 != nil || err2 != nil {
		return value
	}
	plain, err := c.DecryptSecret(ct, nonce)
	if err != nil {
		return value
	}
	return plain
}
