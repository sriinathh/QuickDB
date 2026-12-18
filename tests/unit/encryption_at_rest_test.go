package unit_test

import (
	"bytes"
	"path/filepath"
	"os"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/pkg/config"
)

func TestEncryptionAtRestRoundTripAndRestart(t *testing.T) {
	dir := t.TempDir()
	keyHex := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	wrongKeyHex := "ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100"

	cfg := config.DefaultConfig()
	cfg.DataDir = dir
	cfg.SyncOnWrite = false
	cfg.EncryptAtRest = true
	cfg.EncryptionKeyHex = keyHex

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open encrypted engine: %v", err)
	}
	if err := eng.CreateDatabase("vault"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("vault", "secrets"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	secretVal := []byte(`{"token":"super_secret_plaintext_987654"}`)
	if _, err := eng.Insert("vault", "secrets", "k1", secretVal); err != nil {
		t.Fatalf("insert encrypted record: %v", err)
	}
	if _, err := eng.ExecuteSQL("vault", "CREATE TABLE credentials (id INT PRIMARY KEY, api_key TEXT)"); err != nil {
		t.Fatalf("create sql table: %v", err)
	}
	if _, err := eng.ExecuteSQL("vault", "INSERT INTO credentials (id, api_key) VALUES (1, 'sk_live_confidential_xyz')"); err != nil {
		t.Fatalf("insert sql row: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("close engine: %v", err)
	}

	// Verify disk table file does not contain plaintext payload.
	sdbBytes, err := os.ReadFile(filepath.Join(dir, "databases", "vault", "secrets.sdb"))
	if err != nil {
		t.Fatalf("read secrets.sdb: %v", err)
	}
	if bytes.Contains(sdbBytes, []byte("super_secret_plaintext_987654")) {
		t.Fatalf("expected encrypted table bytes on disk, found plaintext secret")
	}

	sqlBytes, err := os.ReadFile(filepath.Join(dir, "databases", "vault", "credentials.sdb"))
	if err != nil {
		t.Fatalf("read credentials.sdb: %v", err)
	}
	if bytes.Contains(sqlBytes, []byte("sk_live_confidential_xyz")) {
		t.Fatalf("expected encrypted SQL table bytes on disk, found plaintext secret")
	}

	// Reopen with the same encryption key and verify decryption + integrity.
	eng2, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("reopen encrypted engine: %v", err)
	}
	t.Cleanup(func() { _ = eng2.Close() })

	rec, err := eng2.Get("vault", "secrets", "k1")
	if err != nil {
		t.Fatalf("get encrypted record after restart: %v", err)
	}
	if string(rec.Value) != string(secretVal) {
		t.Fatalf("expected decrypted record %q, got %q", secretVal, rec.Value)
	}
	res, err := eng2.ExecuteSQL("vault", "SELECT api_key FROM credentials WHERE id = 1")
	if err != nil {
		t.Fatalf("select sql row after restart: %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0][0] != "sk_live_confidential_xyz" {
		t.Fatalf("unexpected decrypted SQL rows: %+v", res.Rows)
	}
	rep, err := eng2.VerifyIntegrity()
	if err != nil || !rep.Valid {
		t.Fatalf("expected valid integrity check, got valid=%v err=%v details=%v", rep.Valid, err, rep.Errors)
	}
	_ = eng2.Close()

	// Opening with a mismatched key must fail decryption instead of returning corrupted data.
	badCfg := cfg
	badCfg.EncryptionKeyHex = wrongKeyHex
	if badEng, err := engine.Open(badCfg); err == nil {
		_, getErr := badEng.Get("vault", "secrets", "k1")
		_ = badEng.Close()
		if getErr == nil {
			t.Fatalf("expected decryption failure with wrong encryption key")
		}
	}
}
