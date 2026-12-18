package recovery_test

import (
	"path/filepath"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/internal/wal"
	"github.com/quickdb/quick-db/pkg/config"
	qdberr "github.com/quickdb/quick-db/pkg/errors"
)

func TestCrashRecoveryReplaysCommittedTxnsAndIgnoresUncommittedTxns(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()

	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 1: %v", err)
	}
	if err := eng.CreateDatabase("payments"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("payments", "txns"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	_ = eng.Close()

	// Append WAL entries for a committed txn (TxnID=101) and an uncommitted txn (TxnID=102).
	walPath := filepath.Join(cfg.DataDir, "wal", "quickdb.wal")
	w, err := wal.Open(walPath, true)
	if err != nil {
		t.Fatalf("open wal: %v", err)
	}
	_, err = w.AppendBatch([]wal.Entry{
		{Op: wal.OpTxnBegin, TxnID: 101},
		{Op: wal.OpPut, TxnID: 101, Database: "payments", Table: "txns", Key: "t-ok", Value: []byte(`{"status":"committed"}`)},
		{Op: wal.OpTxnCommit, TxnID: 101},
		{Op: wal.OpTxnBegin, TxnID: 102},
		{Op: wal.OpPut, TxnID: 102, Database: "payments", Table: "txns", Key: "t-dirty", Value: []byte(`{"status":"uncommitted"}`)},
	})
	if err != nil {
		t.Fatalf("append batch: %v", err)
	}
	_ = w.Close()

	eng2, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 2: %v", err)
	}
	defer eng2.Close()

	okRec, err := eng2.Get("payments", "txns", "t-ok")
	if err != nil || string(okRec.Value) != `{"status":"committed"}` {
		t.Fatalf("expected committed txn record recovered, got %+v (err=%v)", okRec, err)
	}
	if _, err := eng2.Get("payments", "txns", "t-dirty"); !qdberr.Is(err, qdberr.ErrKeyNotFound) {
		t.Fatalf("uncommitted txn record must NOT be recovered, got %v", err)
	}
}
