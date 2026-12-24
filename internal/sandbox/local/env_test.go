package local

import (
	"strings"
	"testing"
)

func TestSanitizedEnvironStripsPlatformSecrets(t *testing.T) {
	t.Setenv("MATRIX_MASTER_KEY", "super-secret-master-key")
	t.Setenv("OPENAI_API_KEY", "sk-platform-key")
	t.Setenv("MY_SERVICE_PASSWORD", "p@ssw0rd")
	t.Setenv("PLAIN_FEATURE_FLAG", "enabled")

	env := sanitizedEnviron()
	var sawPlain, sawPath bool
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "MATRIX_MASTER_KEY":
			t.Fatal("MATRIX_MASTER_KEY must not be passed to local sandbox commands")
		case "OPENAI_API_KEY":
			t.Fatal("OPENAI_API_KEY must not be passed to local sandbox commands")
		case "MY_SERVICE_PASSWORD":
			t.Fatal("variables containing PASSWORD must not be passed to local sandbox commands")
		case "PLAIN_FEATURE_FLAG":
			sawPlain = true
		case "PATH":
			sawPath = true
		}
	}
	if !sawPlain {
		t.Fatal("non-sensitive variables should be preserved")
	}
	if !sawPath {
		t.Fatal("PATH should be preserved for command execution")
	}
}
