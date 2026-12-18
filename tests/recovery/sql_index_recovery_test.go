package recovery_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/pkg/config"
)

func TestSQLSchemaAndBPlusTreeIndexPersistenceAndRebuild(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()

	eng1, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 1: %v", err)
	}
	if _, err := eng1.ExecuteSQL("", "CREATE DATABASE analytics;"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if _, err := eng1.ExecuteSQL("analytics", `CREATE TABLE orders (id INT PRIMARY KEY, region TEXT NOT NULL, amount FLOAT);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng1.ExecuteSQL("analytics", `CREATE INDEX idx_orders_region ON orders (region);`); err != nil {
		t.Fatalf("create index: %v", err)
	}
	if _, err := eng1.ExecuteSQL("analytics", `INSERT INTO orders (id, region, amount) VALUES (10, 'us-east', 99.5), (20, 'eu-west', 149.0), (30, 'us-east', 45.0);`); err != nil {
		t.Fatalf("insert orders: %v", err)
	}
	if err := eng1.Close(); err != nil {
		t.Fatalf("close engine 1: %v", err)
	}

	// Verify .idx file was persisted on disk.
	idxPath := filepath.Join(cfg.DataDir, "databases", "analytics", "orders.idx_orders_region.idx")
	if _, err := os.Stat(idxPath); err != nil {
		t.Fatalf("expected persisted index file %s: %v", idxPath, err)
	}

	// Reopen and verify indexed queries work immediately from persisted .idx.
	eng2, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 2: %v", err)
	}
	res, err := eng2.ExecuteSQL("analytics", `SELECT SUM(amount) AS total FROM orders WHERE region = 'us-east';`)
	if err != nil {
		t.Fatalf("select from persisted index: %v", err)
	}
	if !strings.HasPrefix(res.Plan, "IndexLookup(idx_orders_region") {
		t.Fatalf("expected IndexLookup after restart, got %q", res.Plan)
	}
	if len(res.Rows) != 1 || res.Rows[0][0] != float64(144.5) {
		t.Fatalf("unexpected sum after restart: %+v", res.Rows)
	}
	_ = eng2.Close()

	// Simulate missing/corrupted .idx file: engine must rebuild B+ Tree from .sdb records on startup.
	if err := os.Remove(idxPath); err != nil {
		t.Fatalf("remove idx file: %v", err)
	}
	eng3, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine 3 after idx removal: %v", err)
	}
	defer eng3.Close()

	res3, err := eng3.ExecuteSQL("analytics", `SELECT id FROM orders WHERE region = 'us-east' ORDER BY id ASC;`)
	if err != nil {
		t.Fatalf("select after index rebuild: %v", err)
	}
	if !strings.HasPrefix(res3.Plan, "IndexLookup(idx_orders_region") {
		t.Fatalf("expected rebuilt IndexLookup, got %q", res3.Plan)
	}
	if len(res3.Rows) != 2 || res3.Rows[0][0] != int64(10) || res3.Rows[1][0] != int64(30) {
		t.Fatalf("unexpected rows after index rebuild: %+v", res3.Rows)
	}
}
