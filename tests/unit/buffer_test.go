package unit_test

import (
	"bytes"
	"testing"

	"github.com/quickdb/quick-db/internal/buffer"
)

func TestBufferPoolLRUEvictionAndIsolation(t *testing.T) {
	pool := buffer.NewPool(2)

	k1 := buffer.MakeKey("app", "users", "u1")
	k2 := buffer.MakeKey("app", "users", "u2")
	k3 := buffer.MakeKey("app", "users", "u3")

	pool.Put(k1, []byte("alice"))
	pool.Put(k2, []byte("bob"))

	// Access k1 so k2 becomes the least recently used entry.
	got, ok := pool.Get(k1)
	if !ok || !bytes.Equal(got, []byte("alice")) {
		t.Fatalf("expected hit for k1, got ok=%v val=%q", ok, got)
	}

	// Mutating returned slice must not mutate cached bytes.
	got[0] = 'X'
	gotAgain, ok := pool.Get(k1)
	if !ok || !bytes.Equal(gotAgain, []byte("alice")) {
		t.Fatalf("cache was mutated by caller: got %q", gotAgain)
	}

	// Adding k3 should evict k2.
	pool.Put(k3, []byte("charlie"))
	if _, ok := pool.Get(k2); ok {
		t.Fatalf("expected k2 to be evicted")
	}
	if _, ok := pool.Get(k1); !ok {
		t.Fatalf("expected k1 to remain cached")
	}
	if _, ok := pool.Get(k3); !ok {
		t.Fatalf("expected k3 to remain cached")
	}

	stats := pool.Stats()
	if stats.Evictions != 1 || stats.Hits != 4 || stats.Misses != 1 {
		t.Fatalf("unexpected buffer stats: %+v", stats)
	}
}

func TestBufferPoolPrefixInvalidation(t *testing.T) {
	pool := buffer.NewPool(8)
	pool.Put(buffer.MakeKey("db1", "t1", "a"), []byte("1"))
	pool.Put(buffer.MakeKey("db1", "t2", "b"), []byte("2"))
	pool.Put(buffer.MakeKey("db2", "t1", "c"), []byte("3"))

	pool.InvalidatePrefix(buffer.TablePrefix("db1", "t1"))
	if _, ok := pool.Get(buffer.MakeKey("db1", "t1", "a")); ok {
		t.Fatalf("expected db1.t1 entry to be invalidated")
	}
	if _, ok := pool.Get(buffer.MakeKey("db1", "t2", "b")); !ok {
		t.Fatalf("expected db1.t2 entry to remain")
	}

	pool.InvalidatePrefix(buffer.DatabasePrefix("db1"))
	if _, ok := pool.Get(buffer.MakeKey("db1", "t2", "b")); ok {
		t.Fatalf("expected db1.t2 entry to be invalidated")
	}
	if _, ok := pool.Get(buffer.MakeKey("db2", "t1", "c")); !ok {
		t.Fatalf("expected db2.t1 entry to remain")
	}
}
