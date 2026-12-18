package recovery_test

import (
	"path/filepath"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/wal"
	"github.com/quickdb/quick-db/pkg/config"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestCrashRecoveryReplaysUnflushedWALEntries(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()

	// Step 1: Create initial DB & table and insert baseline record.
	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 1: %v", err)
	}
	if err := eng.CreateDatabase("billing"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("billing", "invoices"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng.Insert("billing", "invoices", "inv-1", []byte(`{"amount":100}`)); err != nil {
		t.Fatalf("insert inv-1: %v", err)
	}
	if err := eng.Close(); err != nil {
		t.Fatalf("close engine 1: %v", err)
	}

	// Step 2: Simulate crash after WAL fsync but before .sdb/catalog updates by appending directly to WAL.
	walPath := filepath.Join(cfg.DataDir, "wal", "quickdb.wal")
	w, err := wal.Open(walPath, true)
	if err != nil {
		t.Fatalf("open wal directly: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpPut,
		Database: "billing",
		Table:    "invoices",
		Key:      "inv-2",
		Value:    []byte(`{"amount":250}`),
	}); err != nil {
		t.Fatalf("wal append put inv-2: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpDelete,
		Database: "billing",
		Table:    "invoices",
		Key:      "inv-1",
	}); err != nil {
		t.Fatalf("wal append delete inv-1: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpCreateTable,
		Database: "billing",
		Table:    "payments",
	}); err != nil {
		t.Fatalf("wal append create payments: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpPut,
		Database: "billing",
		Table:    "payments",
		Key:      "pay-1",
		Value:    []byte(`{"status":"settled"}`),
	}); err != nil {
		t.Fatalf("wal append put pay-1: %v", err)
	}
	_ = w.Close()

	// Step 3: Reopen engine and verify crash recovery replayed all 4 unapplied WAL entries.
	eng2, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 2: %v", err)
	}
	defer eng2.Close()

	stats, err := eng2.Stats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats.RecoveryStats.EntriesReplayed != 4 {
		t.Fatalf("expected 4 replayed WAL entries, got %+v", stats.RecoveryStats)
	}

	if _, err := eng2.Get("billing", "invoices", "inv-1"); !qdberr.Is(err, qdberr.ErrKeyNotFound) {
		t.Fatalf("expected inv-1 to be deleted during recovery, got %v", err)
	}
	inv2, err := eng2.Get("billing", "invoices", "inv-2")
	if err != nil || string(inv2.Value) != `{"amount":250}` {
		t.Fatalf("expected inv-2 recovered, got %+v (err=%v)", inv2, err)
	}
	pay1, err := eng2.Get("billing", "payments", "pay-1")
	if err != nil || string(pay1.Value) != `{"status":"settled"}` {
		t.Fatalf("expected pay-1 recovered, got %+v (err=%v)", pay1, err)
	}
}

func TestCrashRecoveryIgnoresOldTableEntriesAfterDropAndRecreate(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	if err := eng.CreateDatabase("app"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("app", "sessions"); err != nil {
		t.Fatalf("create table 1: %v", err)
	}
	if _, err := eng.Insert("app", "sessions", "stale-key", []byte(`{"old":true}`)); err != nil {
		t.Fatalf("insert stale-key: %v", err)
	}
	if err := eng.DropTable("app", "sessions"); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if err := eng.CreateTable("app", "sessions"); err != nil {
		t.Fatalf("recreate table: %v", err)
	}
	_ = eng.Close()

	// Append a WAL-only write for the recreated table.
	w, err := wal.Open(filepath.Join(cfg.DataDir, "wal", "quickdb.wal"), true)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	if _, err := w.Append(wal.Entry{
		Op:       wal.OpPut,
		Database: "app",
		Table:    "sessions",
		Key:      "fresh-key",
		Value:    []byte(`{"fresh":true}`),
	}); err != nil {
		t.Fatalf("append fresh-key: %v", err)
	}
	_ = w.Close()

	eng2, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("reopen engine: %v", err)
	}
	defer eng2.Close()

	// Stale key from dropped table incarnation must NOT resurrect.
	if _, err := eng2.Get("app", "sessions", "stale-key"); !qdberr.Is(err, qdberr.ErrKeyNotFound) {
		t.Fatalf("stale-key resurrected unexpectedly: %v", err)
	}
	fresh, err := eng2.Get("app", "sessions", "fresh-key")
	if err != nil || string(fresh.Value) != `{"fresh":true}` {
		t.Fatalf("expected fresh-key recovered, got %+v (err=%v)", fresh, err)
	}
}
