package unit_test

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/quickdb/quick-db/internal/indexing"
	"github.com/quickdb/quick-db/internal/schema"
)

func TestBPlusTreeSplitsRangeScansAndDeletes(t *testing.T) {
	// Small order forces frequent leaf and internal node splits & merges.
	tree := indexing.NewBPlusTree(4)

	const total = 200
	perm := rand.New(rand.NewSource(42)).Perm(total)
	for _, n := range perm {
		tree.Insert(indexing.Entry{
			Key:       schema.IntValue(int64(n)),
			RecordKey: fmt.Sprintf("rec-%03d", n),
		})
	}

	if tree.Count() != total {
		t.Fatalf("expected count %d, got %d", total, tree.Count())
	}
	if tree.Height() < 3 {
		t.Fatalf("expected multi-level B+ tree height >= 3, got %d", tree.Height())
	}

	// Verify full leaf-chain ordering.
	all := tree.AllEntries()
	if len(all) != total {
		t.Fatalf("expected %d sorted entries, got %d", total, len(all))
	}
	for i := 0; i < total; i++ {
		if all[i].Key.Int != int64(i) {
			t.Fatalf("entry %d out of order: got %d", i, all[i].Key.Int)
		}
	}

	// Verify exact lookup.
	exact := tree.SearchExact(schema.IntValue(137))
	if len(exact) != 1 || exact[0] != "rec-137" {
		t.Fatalf("unexpected SearchExact result: %v", exact)
	}

	// Verify range scan [25, 30).
	low := schema.IntValue(25)
	high := schema.IntValue(30)
	rng := tree.SearchRange(&low, true, &high, false)
	if len(rng) != 5 || rng[0] != "rec-025" || rng[4] != "rec-029" {
		t.Fatalf("unexpected SearchRange [25, 30): %v", rng)
	}

	// Delete 150 entries and verify remaining 50 entries stay intact & sorted.
	for i := 0; i < 150; i++ {
		ok := tree.Delete(indexing.Entry{
			Key:       schema.IntValue(int64(i)),
			RecordKey: fmt.Sprintf("rec-%03d", i),
		})
		if !ok {
			t.Fatalf("expected delete of %d to succeed", i)
		}
	}
	if tree.Count() != 50 {
		t.Fatalf("expected count 50 after deletes, got %d", tree.Count())
	}
	rem := tree.AllEntries()
	if len(rem) != 50 || rem[0].Key.Int != 150 || rem[49].Key.Int != 199 {
		t.Fatalf("unexpected remaining entries after delete: len=%d first=%+v last=%+v", len(rem), rem[0], rem[len(rem)-1])
	}
}

func TestBPlusTreeSecondaryDuplicates(t *testing.T) {
	tree := indexing.NewBPlusTree(4)
	tree.Insert(indexing.Entry{Key: schema.TextValue("engineering"), RecordKey: "emp-1"})
	tree.Insert(indexing.Entry{Key: schema.TextValue("engineering"), RecordKey: "emp-2"})
	tree.Insert(indexing.Entry{Key: schema.TextValue("sales"), RecordKey: "emp-3"})

	eng := tree.SearchExact(schema.TextValue("engineering"))
	if len(eng) != 2 || eng[0] != "emp-1" || eng[1] != "emp-2" {
		t.Fatalf("expected 2 engineering records, got %v", eng)
	}

	tree.Delete(indexing.Entry{Key: schema.TextValue("engineering"), RecordKey: "emp-1"})
	eng2 := tree.SearchExact(schema.TextValue("engineering"))
	if len(eng2) != 1 || eng2[0] != "emp-2" {
		t.Fatalf("expected only emp-2 after deleting emp-1, got %v", eng2)
	}
}
