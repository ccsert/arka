package auth

import (
	"testing"
	"time"

	"github.com/ccsert/arka/internal/domain"
)

func TestSessionTokenRoundTripAndTamperRejection(t *testing.T) {
	svc := NewService(nil, "unit-test-secret", time.Hour)
	uid := domain.NewUserID()

	tok, exp, err := svc.IssueSessionToken(domain.User{
		ID:       uid,
		Username: "alice",
		Role:     domain.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if time.Until(exp) <= 0 {
		t.Fatalf("expected future expiry, got %v", exp)
	}

	p, err := svc.ParseSessionToken(tok)
	if err != nil {
		t.Fatalf("parse valid token: %v", err)
	}
	if !p.Authenticated || p.UserID != uid || p.Username != "alice" || p.Role != domain.RoleAdmin {
		t.Fatalf("unexpected principal: %+v", p)
	}

	if _, err := svc.ParseSessionToken(tok + "tampered"); err == nil {
		t.Fatal("expected tampered token to be rejected")
	}
}

func TestGenerateAPITokenFormatAndHash(t *testing.T) {
	plain, prefix, hash, err := GenerateAPIToken()
	if err != nil {
		t.Fatalf("generate api token: %v", err)
	}
	if len(prefix) != 8 || len(hash) != 64 {
		t.Fatalf("unexpected prefix/hash lengths: %d / %d", len(prefix), len(hash))
	}
	if HashAPIToken(plain) != hash {
		t.Fatal("HashAPIToken must deterministically match generated hash")
	}
}
