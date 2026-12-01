package unit_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/sonadb/sona-db/internal/engine"
	"github.com/sonadb/sona-db/pkg/config"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

func openTestEngine(t *testing.T) (*engine.Engine, config.Config) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.DataDir = t.TempDir()
	eng, err := engine.Open(cfg)
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	return eng, cfg
}

func TestEngineDatabaseTableAndCRUDLifecycle(t *testing.T) {
	eng, _ := openTestEngine(t)
	defer eng.Close()

	// Security: reject unsafe identifiers.
	if err := eng.CreateDatabase("../escape"); !sonaerr.Is(err, sonaerr.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for traversal name, got %v", err)
	}

	if err := eng.CreateDatabase("ecommerce"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateDatabase("ecommerce"); !sonaerr.Is(err, sonaerr.ErrDatabaseExists) {
		t.Fatalf("expected ErrDatabaseExists, got %v", err)
	}

	if err := eng.CreateTable("ecommerce", "products"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if err := eng.CreateTable("ecommerce", "products"); !sonaerr.Is(err, sonaerr.ErrTableExists) {
		t.Fatalf("expected ErrTableExists, got %v", err)
	}

	// Insert
	rec1, err := eng.Insert("ecommerce", "products", "sku-2", []byte(`{"name":"Keyboard","price":79}`))
	if err != nil {
		t.Fatalf("insert sku-2: %v", err)
	}
	if rec1.LSN == 0 {
		t.Fatalf("expected non-zero LSN")
	}
	if _, err := eng.Insert("ecommerce", "products", "sku-2", []byte(`{}`)); !sonaerr.Is(err, sonaerr.ErrKeyExists) {
		t.Fatalf("expected ErrKeyExists on duplicate insert, got %v", err)
	}
	if _, err := eng.Insert("ecommerce", "products", "sku-1", []byte(`{"name":"Mouse","price":39}`)); err != nil {
		t.Fatalf("insert sku-1: %v", err)
	}

	// Get
	got, err := eng.Get("ecommerce", "products", "sku-1")
	if err != nil {
		t.Fatalf("get sku-1: %v", err)
	}
	if !bytes.Equal(got.Value, []byte(`{"name":"Mouse","price":39}`)) {
		t.Fatalf("unexpected value: %s", got.Value)
	}

	// Update
	if _, err := eng.Update("ecommerce", "products", "missing", []byte(`{}`)); !sonaerr.Is(err, sonaerr.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound on missing update, got %v", err)
	}
	updated, err := eng.Update("ecommerce", "products", "sku-1", []byte(`{"name":"Mouse Pro","price":49}`))
	if err != nil {
		t.Fatalf("update sku-1: %v", err)
	}
	if updated.LSN <= rec1.LSN {
		t.Fatalf("expected updated LSN > initial LSN")
	}

	// Scan (sorted by key)
	records, err := eng.Scan("ecommerce", "products")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(records) != 2 || records[0].Key != "sku-1" || records[1].Key != "sku-2" {
		t.Fatalf("unexpected scan results: %+v", records)
	}

	// Delete
	if err := eng.Delete("ecommerce", "products", "sku-2"); err != nil {
		t.Fatalf("delete sku-2: %v", err)
	}
	if _, err := eng.Get("ecommerce", "products", "sku-2"); !sonaerr.Is(err, sonaerr.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound after delete, got %v", err)
	}
	if err := eng.Delete("ecommerce", "products", "sku-2"); !sonaerr.Is(err, sonaerr.ErrKeyNotFound) {
		t.Fatalf("expected ErrKeyNotFound on double delete, got %v", err)
	}

	// Integrity check
	report, err := eng.VerifyIntegrity()
	if err != nil {
		t.Fatalf("verify integrity: %v", err)
	}
	if !report.Valid || report.FilesChecked != 1 || report.RecordsChecked != 4 {
		t.Fatalf("unexpected integrity report: %+v", report)
	}

	// Drop table & drop database
	if err := eng.DropTable("ecommerce", "products"); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	if err := eng.DropDatabase("ecommerce"); err != nil {
		t.Fatalf("drop database: %v", err)
	}
	dbs, err := eng.ListDatabases()
	if err != nil || len(dbs) != 0 {
		t.Fatalf("expected 0 databases, got %+v (err=%v)", dbs, err)
	}
}

func TestEngineCompactionReclaimsSpaceAndPreservesData(t *testing.T) {
	eng, cfg := openTestEngine(t)
	defer eng.Close()

	if err := eng.CreateDatabase("metrics"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("metrics", "events"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	for i := 0; i < 50; i++ {
		if _, err := eng.Put("metrics", "events", "hot-key", []byte(fmt.Sprintf(`{"seq":%d}`, i))); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
	if _, err := eng.Insert("metrics", "events", "temp-key", []byte(`{"temp":true}`)); err != nil {
		t.Fatalf("insert temp-key: %v", err)
	}
	if err := eng.Delete("metrics", "events", "temp-key"); err != nil {
		t.Fatalf("delete temp-key: %v", err)
	}

	tblPath := filepath.Join(cfg.DataDir, "databases", "metrics", "events.sdb")
	beforeInfo, err := os.Stat(tblPath)
	if err != nil {
		t.Fatalf("stat before compact: %v", err)
	}

	if err := eng.Compact("metrics", "events"); err != nil {
		t.Fatalf("compact: %v", err)
	}

	afterInfo, err := os.Stat(tblPath)
	if err != nil {
		t.Fatalf("stat after compact: %v", err)
	}
	if afterInfo.Size() >= beforeInfo.Size() {
		t.Fatalf("expected compacted file size (%d) < before (%d)", afterInfo.Size(), beforeInfo.Size())
	}

	got, err := eng.Get("metrics", "events", "hot-key")
	if err != nil || string(got.Value) != `{"seq":49}` {
		t.Fatalf("unexpected hot-key after compact: %+v (err=%v)", got, err)
	}
	if _, err := eng.Get("metrics", "events", "temp-key"); !sonaerr.Is(err, sonaerr.ErrKeyNotFound) {
		t.Fatalf("expected temp-key deleted after compact, got %v", err)
	}
}

func TestEngineDetectsStorageCorruption(t *testing.T) {
	eng, cfg := openTestEngine(t)

	if err := eng.CreateDatabase("sec"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("sec", "audit"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := eng.Insert("sec", "audit", "evt-1", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("insert: %v", err)
	}
	_ = eng.Close()

	tblPath := filepath.Join(cfg.DataDir, "databases", "sec", "audit.sdb")
	raw, err := os.ReadFile(tblPath)
	if err != nil {
		t.Fatalf("read raw table: %v", err)
	}
	raw[len(raw)-2] ^= 0x55
	if err := os.WriteFile(tblPath, raw, 0o644); err != nil {
		t.Fatalf("corrupt table file: %v", err)
	}

	_, err = engine.Open(cfg)
	if !sonaerr.Is(err, sonaerr.ErrCorruptedData) {
		t.Fatalf("expected ErrCorruptedData on tampered .sdb file, got %v", err)
	}
}

func TestEngineConcurrentReadsAndWrites(t *testing.T) {
	eng, _ := openTestEngine(t)
	defer eng.Close()

	if err := eng.CreateDatabase("conc"); err != nil {
		t.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("conc", "items"); err != nil {
		t.Fatalf("create table: %v", err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				key := fmt.Sprintf("w%d-k%d", worker, i)
				val := []byte(fmt.Sprintf(`{"w":%d,"i":%d}`, worker, i))
				if _, err := eng.Insert("conc", "items", key, val); err != nil {
					t.Errorf("insert %s: %v", key, err)
					return
				}
				if _, err := eng.Get("conc", "items", key); err != nil {
					t.Errorf("get %s: %v", key, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	records, err := eng.Scan("conc", "items")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(records) != 120 {
		t.Fatalf("expected 120 records, got %d", len(records))
	}
}
