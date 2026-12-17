package auth_test

import (
	"testing"

	"matrix/internal/auth"
)

func TestPasswordHashing(t *testing.T) {
	hash, err := auth.HashPassword("MatrixPass2026!")
	if err != nil {
		t.Fatalf("HashPassword() error = %v", err)
	}
	if !auth.VerifyPassword("MatrixPass2026!", hash) {
		t.Fatal("VerifyPassword() should succeed for matching password")
	}
	if auth.VerifyPassword("WrongPass!", hash) {
		t.Fatal("VerifyPassword() should fail for non-matching password")
	}
}
