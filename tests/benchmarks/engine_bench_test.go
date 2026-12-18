package benchmarks_test

import (
	"fmt"
	"testing"

	"github.com/quickdb/quick-db/internal/engine"
	"github.com/quickdb/quick-db/pkg/config"
)

func setupBenchEngine(b *testing.B, syncOnWrite bool, cacheCap int) *engine.Engine {
	b.Helper()
	cfg := config.DefaultConfig()
	cfg.DataDir = b.TempDir()
	cfg.SyncOnWrite = syncOnWrite
	cfg.BufferPoolCapacity = cacheCap

	eng, err := engine.Open(cfg)
	if err != nil {
		b.Fatalf("open engine: %v", err)
	}
	if err := eng.CreateDatabase("bench"); err != nil {
		b.Fatalf("create db: %v", err)
	}
	if err := eng.CreateTable("bench", "kv"); err != nil {
		b.Fatalf("create table: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })
	return eng
}

func BenchmarkEngineInsertBuffered(b *testing.B) {
	eng := setupBenchEngine(b, false, 4096)
	val := []byte(`{"user":"benchmark","active":true}`)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := fmt.Sprintf("k-%d", i)
		if _, err := eng.Insert("bench", "kv", key, val); err != nil {
			b.Fatalf("insert: %v", err)
		}
	}
}

func BenchmarkEngineGetCached(b *testing.B) {
	eng := setupBenchEngine(b, false, 4096)
	val := []byte(`{"user":"benchmark","active":true}`)
	for i := 0; i < 1000; i++ {
		if _, err := eng.Insert("bench", "kv", fmt.Sprintf("k-%d", i), val); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Get("bench", "kv", fmt.Sprintf("k-%d", i%1000)); err != nil {
			b.Fatalf("get: %v", err)
		}
	}
}

func BenchmarkEngineGetUncached(b *testing.B) {
	eng := setupBenchEngine(b, false, 0)
	val := []byte(`{"user":"benchmark","active":true}`)
	for i := 0; i < 1000; i++ {
		if _, err := eng.Insert("bench", "kv", fmt.Sprintf("k-%d", i), val); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.Get("bench", "kv", fmt.Sprintf("k-%d", i%1000)); err != nil {
			b.Fatalf("get: %v", err)
		}
	}
}

func BenchmarkSQLSelectIndexedLookup(b *testing.B) {
	cfg := config.DefaultConfig()
	cfg.DataDir = b.TempDir()
	cfg.SyncOnWrite = false
	eng, err := engine.Open(cfg)
	if err != nil {
		b.Fatalf("open: %v", err)
	}
	b.Cleanup(func() { _ = eng.Close() })

	if _, err := eng.ExecuteSQL("", "CREATE DATABASE benchsql;"); err != nil {
		b.Fatalf("create db: %v", err)
	}
	if _, err := eng.ExecuteSQL("benchsql", "CREATE TABLE items (id INT PRIMARY KEY, category TEXT, val INT);"); err != nil {
		b.Fatalf("create table: %v", err)
	}
	for i := 0; i < 500; i++ {
		q := fmt.Sprintf("INSERT INTO items (id, category, val) VALUES (%d, 'cat-%d', %d);", i, i%10, i*10)
		if _, err := eng.ExecuteSQL("benchsql", q); err != nil {
			b.Fatalf("seed: %v", err)
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		q := fmt.Sprintf("SELECT id, val FROM items WHERE id = %d;", i%500)
		if _, err := eng.ExecuteSQL("benchsql", q); err != nil {
			b.Fatalf("select: %v", err)
		}
	}
}
