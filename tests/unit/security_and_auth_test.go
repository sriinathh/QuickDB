package unit_test

import (
	"strings"
	"testing"
	"time"

	"github.com/sonadb/sona-db/internal/auth"
	"github.com/sonadb/sona-db/internal/security"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

func fastArgonParams() security.Argon2idParams {
	return security.Argon2idParams{
		MemoryKB:    8 * 1024,
		Iterations:  1,
		Parallelism: 1,
		SaltLength:  16,
		KeyLength:   32,
	}
}

func TestArgon2idPasswordHashingAndTokens(t *testing.T) {
	hash, err := security.HashPassword("SonaSecure#2026", fastArgonParams())
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") {
		t.Fatalf("unexpected PHC hash format: %s", hash)
	}

	ok, err := security.VerifyPassword("SonaSecure#2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected password verification to pass, ok=%v err=%v", ok, err)
	}
	bad, err := security.VerifyPassword("WrongPassword!", hash)
	if err != nil || bad {
		t.Fatalf("expected wrong password to fail, bad=%v err=%v", bad, err)
	}

	tm, err := security.NewTokenManager([]byte("0123456789abcdef0123456789abcdef"), time.Hour)
	if err != nil {
		t.Fatalf("new token manager: %v", err)
	}
	tok, _, err := tm.Issue("alice", "developer", []string{"app_db"})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	claims, err := tm.Verify(tok)
	if err != nil {
		t.Fatalf("verify token: %v", err)
	}
	if claims.Subject != "alice" || claims.Role != "developer" {
		t.Fatalf("unexpected claims: %+v", claims)
	}

	// Tampered token must be rejected.
	if _, err := tm.Verify(tok + "tamper"); !sonaerr.Is(err, sonaerr.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for tampered token, got %v", err)
	}
}

func TestAuthRBACDatabaseIsolationAndAPIKeyPersistence(t *testing.T) {
	dir := t.TempDir()
	mgr, err := auth.Open(dir, "", time.Hour)
	if err != nil {
		t.Fatalf("open auth mgr: %v", err)
	}
	mgr.SetArgon2idParams(fastArgonParams())

	if _, err := mgr.BootstrapAdmin("root", "RootPass#123"); err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	if _, err := mgr.BootstrapAdmin("root2", "RootPass#123"); !sonaerr.Is(err, sonaerr.ErrForbidden) {
		t.Fatalf("expected second bootstrap to fail with ErrForbidden, got %v", err)
	}

	if _, err := mgr.CreateUser("dev_a", "DevPass#1234", auth.RoleDeveloper, []string{"db_a"}); err != nil {
		t.Fatalf("create dev_a: %v", err)
	}
	if _, err := mgr.CreateUser("reader_a", "ReadPass#123", auth.RoleReadOnly, []string{"db_a"}); err != nil {
		t.Fatalf("create reader_a: %v", err)
	}

	devP, devTok, err := mgr.AuthenticatePassword("dev_a", "DevPass#1234")
	if err != nil || devTok == "" {
		t.Fatalf("authenticate dev_a: %v", err)
	}
	if err := auth.Authorize(devP, "db_a", auth.ActionWrite); err != nil {
		t.Fatalf("dev_a should write db_a: %v", err)
	}
	if err := auth.Authorize(devP, "db_b", auth.ActionRead); !sonaerr.Is(err, sonaerr.ErrForbidden) {
		t.Fatalf("dev_a should be forbidden on db_b, got %v", err)
	}
	if err := auth.Authorize(devP, "", auth.ActionAdmin); !sonaerr.Is(err, sonaerr.ErrForbidden) {
		t.Fatalf("dev_a should be forbidden from admin actions, got %v", err)
	}

	roP, _, err := mgr.AuthenticatePassword("reader_a", "ReadPass#123")
	if err != nil {
		t.Fatalf("authenticate reader_a: %v", err)
	}
	if err := auth.Authorize(roP, "db_a", auth.ActionRead); err != nil {
		t.Fatalf("reader_a should read db_a: %v", err)
	}
	if err := auth.Authorize(roP, "db_a", auth.ActionWrite); !sonaerr.Is(err, sonaerr.ErrForbidden) {
		t.Fatalf("reader_a should not write db_a, got %v", err)
	}

	keyMeta, plaintext, err := mgr.CreateAPIKey("dev_a", "ci-runner", auth.RoleDeveloper, []string{"db_a"})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	// Reopen auth manager from disk and verify users + API keys persist.
	mgr2, err := auth.Open(dir, "", time.Hour)
	if err != nil {
		t.Fatalf("reopen auth mgr: %v", err)
	}
	keyPrincipal, err := mgr2.AuthenticateAPIKey(plaintext)
	if err != nil {
		t.Fatalf("auth api key after reopen: %v", err)
	}
	if keyPrincipal.Subject != "dev_a" || keyPrincipal.KeyID != keyMeta.ID {
		t.Fatalf("unexpected api key principal: %+v", keyPrincipal)
	}

	if err := mgr2.RevokeAPIKey(keyMeta.ID, devP); err != nil {
		t.Fatalf("revoke api key: %v", err)
	}
	if _, err := mgr2.AuthenticateAPIKey(plaintext); !sonaerr.Is(err, sonaerr.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for revoked API key, got %v", err)
	}
}

func TestRateLimiterBurst(t *testing.T) {
	rl := security.NewRateLimiter(1, 2)
	if !rl.Allow("10.0.0.1") || !rl.Allow("10.0.0.1") {
		t.Fatalf("expected initial burst of 2 to pass")
	}
	if rl.Allow("10.0.0.1") {
		t.Fatalf("expected 3rd immediate request to be rate-limited")
	}
	if !rl.Allow("10.0.0.2") {
		t.Fatalf("expected independent IP bucket to pass")
	}
}
