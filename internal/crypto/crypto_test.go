package crypto_test

import (
	"testing"
	"time"

	"matrix/internal/crypto"
)

const testKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestEncryptDecryptSecret(t *testing.T) {
	c, err := crypto.NewCipher(testKeyHex)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}

	cases := []struct {
		name      string
		plaintext string
	}{
		{name: "API Key", plaintext: "sk-proj-secret-token-123456"},
		{name: "Empty", plaintext: ""},
		{name: "Unicode", plaintext: "中文凭证内容-!@#$%"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct, nonce, err := c.EncryptSecret(tc.plaintext)
			if err != nil {
				t.Fatalf("EncryptSecret() error = %v", err)
			}
			got, err := c.DecryptSecret(ct, nonce)
			if err != nil {
				t.Fatalf("DecryptSecret() error = %v", err)
			}
			if got != tc.plaintext {
				t.Fatalf("DecryptSecret() = %q, want %q", got, tc.plaintext)
			}
		})
	}
}

func TestPreviewTokenSignAndVerify(t *testing.T) {
	c, err := crypto.NewCipher(testKeyHex)
	if err != nil {
		t.Fatalf("NewCipher() error = %v", err)
	}

	token, err := c.SignPreviewToken("org-1", "sbx-1", 5*time.Minute)
	if err != nil {
		t.Fatalf("SignPreviewToken() error = %v", err)
	}

	claims, err := c.VerifyPreviewToken(token, "sbx-1")
	if err != nil {
		t.Fatalf("VerifyPreviewToken() error = %v", err)
	}
	if claims.OrganizationID != "org-1" || claims.SandboxID != "sbx-1" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	if _, err := c.VerifyPreviewToken(token, "sbx-other"); err == nil {
		t.Fatalf("expected sandbox mismatch error")
	}

	expired, err := c.SignPreviewToken("org-1", "sbx-1", -1*time.Minute)
	if err != nil {
		t.Fatalf("SignPreviewToken() expired error = %v", err)
	}
	if _, err := c.VerifyPreviewToken(expired, "sbx-1"); err == nil {
		t.Fatalf("expected expired token error")
	}
}
