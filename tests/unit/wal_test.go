package unit_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/quickdb/quick-db/internal/wal"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestWALAppendReadResetAndTornTailRecovery(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "wal", "quickdb.wal")

	w, err := wal.Open(walPath, true)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}

	lsn1, err := w.Append(wal.Entry{
		Op:       wal.OpCreateDatabase,
		Database: "app",
	})
	if err != nil {
		t.Fatalf("append 1: %v", err)
	}
	lsn2, err := w.Append(wal.Entry{
		Op:       wal.OpPut,
		Database: "app",
		Table:    "users",
		Key:      "u1",
		Value:    []byte(`{"name":"Ada"}`),
	})
	if err != nil {
		t.Fatalf("append 2: %v", err)
	}
	if lsn1 != 1 || lsn2 != 2 {
		t.Fatalf("expected sequential LSNs 1, 2; got %d, %d", lsn1, lsn2)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close wal: %v", err)
	}

	// Simulate an unclean crash mid-write by appending partial garbage bytes at EOF.
	f, err := os.OpenFile(walPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open raw wal: %v", err)
	}
	if _, err := f.Write([]byte{0xDE, 0xAD, 0xBE, 0xEF, 0x01, 0x02}); err != nil {
		t.Fatalf("write torn tail: %v", err)
	}
	_ = f.Close()

	// Reopening must cleanly truncate the torn tail and preserve valid entries.
	w2, err := wal.Open(walPath, true)
	if err != nil {
		t.Fatalf("reopen wal after torn tail: %v", err)
	}
	defer w2.Close()

	entries, err := w2.ReadAll()
	if err != nil {
		t.Fatalf("read all: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[1].Key != "u1" || !bytes.Equal(entries[1].Value, []byte(`{"name":"Ada"}`)) {
		t.Fatalf("unexpected entry 2: %+v", entries[1])
	}

	lsn3, err := w2.Append(wal.Entry{
		Op:       wal.OpDelete,
		Database: "app",
		Table:    "users",
		Key:      "u1",
	})
	if err != nil || lsn3 != 3 {
		t.Fatalf("expected LSN 3 after torn-tail recovery, got %d (err=%v)", lsn3, err)
	}

	if err := w2.Reset(lsn3); err != nil {
		t.Fatalf("reset wal: %v", err)
	}
	afterReset, err := w2.ReadAll()
	if err != nil {
		t.Fatalf("read all after reset: %v", err)
	}
	if len(afterReset) != 0 {
		t.Fatalf("expected 0 entries after reset, got %d", len(afterReset))
	}
	if w2.LastLSN() != 3 {
		t.Fatalf("expected LastLSN 3 preserved after reset, got %d", w2.LastLSN())
	}
}

func TestWALDetectsMidFrameCorruption(t *testing.T) {
	walPath := filepath.Join(t.TempDir(), "quickdb.wal")

	w, err := wal.Open(walPath, true)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpPut,
		Database: "db",
		Table:    "tbl",
		Key:      "k1",
		Value:    []byte("important-payload"),
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	_ = w.Close()

	// Flip a byte inside the payload at the end of the file.
	raw, err := os.ReadFile(walPath)
	if err != nil {
		t.Fatalf("read raw wal: %v", err)
	}
	raw[len(raw)-1] ^= 0xFF
	if err := os.WriteFile(walPath, raw, 0o644); err != nil {
		t.Fatalf("write corrupted wal: %v", err)
	}

	_, err = wal.Open(walPath, true)
	if !qdberr.Is(err, qdberr.ErrCorruptedData) {
		t.Fatalf("expected ErrCorruptedData, got %v", err)
	}
}
