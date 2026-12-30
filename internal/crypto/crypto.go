// Package crypto 提供基于 AES-256-GCM 的敏感凭证加解密与基于 HMAC-SHA256 的短时预览令牌签发校验。
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Cipher 封装租户敏感凭证加解密与预览令牌签名能力。
type Cipher struct {
	key []byte
}

// PreviewClaims 定义泛域名预览访问令牌的载荷。
type PreviewClaims struct {
	OrganizationID string `json:"organization_id"`
	SandboxID      string `json:"sandbox_id"`
	ExpiresAt      int64  `json:"exp"`
}

// NewCipher 根据 64 位十六进制主密钥初始化加密器。
func NewCipher(masterKeyHex string) (*Cipher, error) {
	key, err := hex.DecodeString(strings.TrimSpace(masterKeyHex))
	if err != nil {
		return nil, fmt.Errorf("解析主密钥失败: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("主密钥长度必须为 32 字节，当前为 %d 字节", len(key))
	}
	return &Cipher{key: key}, nil
}

// EncryptSecret 使用 AES-256-GCM 加密敏感明文，返回密文与随机 Nonce。
func (c *Cipher) EncryptSecret(plaintext string) (ciphertext, nonce []byte, err error) {
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, nil, fmt.Errorf("创建 AES 密码器失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("创建 GCM 模式失败: %w", err)
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("生成随机 Nonce 失败: %w", err)
	}
	ciphertext = gcm.Seal(nil, nonce, []byte(plaintext), nil)
	return ciphertext, nonce, nil
}

// DecryptSecret 使用 AES-256-GCM 解密敏感密文。
func (c *Cipher) DecryptSecret(ciphertext, nonce []byte) (string, error) {
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return "", fmt.Errorf("创建 AES 密码器失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("创建 GCM 模式失败: %w", err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("解密密文失败: %w", err)
	}
	return string(plain), nil
}

// SignPreviewToken 为指定组织与沙箱签发带过期时间的 HMAC-SHA256 预览令牌。
func (c *Cipher) SignPreviewToken(orgID, sandboxID string, ttl time.Duration) (string, error) {
	claims := PreviewClaims{
		OrganizationID: orgID,
		SandboxID:      sandboxID,
		ExpiresAt:      time.Now().Add(ttl).Unix(),
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("序列化预览令牌失败: %w", err)
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	sig := c.computeHMAC(payload)
	return payload + "." + sig, nil
}

// VerifyPreviewToken 校验预览令牌签名与有效期，并验证所属沙箱。
func (c *Cipher) VerifyPreviewToken(token, expectedSandboxID string) (PreviewClaims, error) {
	payload, sig, ok := strings.Cut(token, ".")
	if !ok || payload == "" || sig == "" {
		return PreviewClaims{}, fmt.Errorf("预览令牌格式无效")
	}
	expectedSig := c.computeHMAC(payload)
	if !hmac.Equal([]byte(sig), []byte(expectedSig)) {
		return PreviewClaims{}, fmt.Errorf("预览令牌签名校验失败")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return PreviewClaims{}, fmt.Errorf("解码预览令牌失败: %w", err)
	}
	var claims PreviewClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return PreviewClaims{}, fmt.Errorf("解析预览令牌载荷失败: %w", err)
	}
	if claims.ExpiresAt < time.Now().Unix() {
		return PreviewClaims{}, fmt.Errorf("预览令牌已过期")
	}
	if expectedSandboxID != "" && claims.SandboxID != expectedSandboxID {
		return PreviewClaims{}, fmt.Errorf("预览令牌与目标沙箱不匹配")
	}
	return claims, nil
}

// HashToken 对会话明文 Token 计算 SHA-256 摘要，避免明文落库。
func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// DeriveCredential 基于服务端主密钥通过 HMAC-SHA256 为特定租户/项目/资源派生确定性高熵随机凭据（32 位十六进制），
// 消除跨租户共享硬编码默认密码（如 pine/minioadmin）并保证容器重建后仍与持久化数据卷凭据一致。
func (c *Cipher) DeriveCredential(scope, purpose string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte("pine-cred:"))
	mac.Write([]byte(strings.TrimSpace(scope)))
	mac.Write([]byte(":"))
	mac.Write([]byte(strings.TrimSpace(purpose)))
	return hex.EncodeToString(mac.Sum(nil))[:32]
}

func (c *Cipher) computeHMAC(payload string) string {
	mac := hmac.New(sha256.New, c.key)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
