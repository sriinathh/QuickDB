package indexing

import (
	"sort"
	"strings"
	"sync"

	"github.com/quickdb/quick-db/internal/schema"
)

const DefaultBPlusOrder = 64

// Entry represents a single B+ Tree leaf item pairing an indexed column value
// with the underlying table record key.
type Entry struct {
	Key       schema.Value `json:"key"`
	RecordKey string       `json:"record_key"`
}

func compareEntries(a, b Entry) int {
	if cmp := schema.CompareValues(a.Key, b.Key); cmp != 0 {
		return cmp
	}
	return strings.Compare(a.RecordKey, b.RecordKey)
}

type node struct {
	isLeaf   bool
	entries  []Entry // leaf only
	keys     []Entry // internal only (separator entries)
	children []*node // internal only
	next     *node   // leaf sibling link
}

// BPlusTree is a thread-safe in-memory B+ Tree supporting exact lookups,
// ordered leaf-linked range scans, insertions with splits, and deletions with rebalancing.
type BPlusTree struct {
	mu      sync.RWMutex
	order   int
	maxKeys int
	minKeys int
	root    *node
	count   int
}

// NewBPlusTree creates an empty B+ Tree of the specified branching order (minimum 4).
func NewBPlusTree(order int) *BPlusTree {
	if order < 4 {
		order = 4
	}
	maxKeys := order - 1
	minKeys := maxKeys / 2
	if minKeys < 1 {
		minKeys = 1
	}
	return &BPlusTree{
		order:   order,
		maxKeys: maxKeys,
		minKeys: minKeys,
		root:    &node{isLeaf: true},
	}
}

// Order returns the branching order of this B+ Tree.
func (t *BPlusTree) Order() int {
	return t.order
}

// Count returns the number of entries currently indexed.
func (t *BPlusTree) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.count
}

// Height returns the number of levels in the B+ Tree.
func (t *BPlusTree) Height() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	h := 1
	curr := t.root
	for curr != nil && !curr.isLeaf {
		h++
		curr = curr.children[0]
	}
	return h
}

// Insert adds (or updates if identical Key+RecordKey) an entry into the B+ Tree.
func (t *BPlusTree) Insert(e Entry) {
	t.mu.Lock()
	defer t.mu.Unlock()

	splitKey, rightChild, inserted := t.insertInto(t.root, e)
	if inserted {
		t.count++
	}
	if rightChild != nil {
		t.root = &node{
			isLeaf:   false,
			keys:     []Entry{splitKey},
			children: []*node{t.root, rightChild},
		}
	}
}

func (t *BPlusTree) insertInto(n *node, e Entry) (Entry, *node, bool) {
	if n.isLeaf {
		idx := sort.Search(len(n.entries), func(i int) bool {
			return compareEntries(n.entries[i], e) >= 0
		})
		if idx < len(n.entries) && compareEntries(n.entries[idx], e) == 0 {
			n.entries[idx] = e
			return Entry{}, nil, false
		}
		n.entries = append(n.entries, Entry{})
		copy(n.entries[idx+1:], n.entries[idx:])
		n.entries[idx] = e

		if len(n.entries) <= t.maxKeys {
			return Entry{}, nil, true
		}

		mid := len(n.entries) / 2
		right := &node{
			isLeaf:  true,
			entries: append([]Entry(nil), n.entries[mid:]...),
			next:    n.next,
		}
		n.entries = n.entries[:mid]
		n.next = right
		return right.entries[0], right, true
	}

	childIdx := sort.Search(len(n.keys), func(i int) bool {
		return compareEntries(e, n.keys[i]) < 0
	})
	splitKey, rightChild, inserted := t.insertInto(n.children[childIdx], e)
	if rightChild == nil {
		return Entry{}, nil, inserted
	}

	n.keys = append(n.keys, Entry{})
	copy(n.keys[childIdx+1:], n.keys[childIdx:])
	n.keys[childIdx] = splitKey

	n.children = append(n.children, nil)
	copy(n.children[childIdx+2:], n.children[childIdx+1:])
	n.children[childIdx+1] = rightChild

	if len(n.keys) <= t.maxKeys {
		return Entry{}, nil, inserted
	}

	mid := len(n.keys) / 2
	promoted := n.keys[mid]
	right := &node{
		isLeaf:   false,
		keys:     append([]Entry(nil), n.keys[mid+1:]...),
		children: append([]*node(nil), n.children[mid+1:]...),
	}
	n.keys = n.keys[:mid]
	n.children = n.children[:mid+1]
	return promoted, right, inserted
}

// Delete removes an entry matching (Key, RecordKey) from the B+ Tree and rebalances if needed.
func (t *BPlusTree) Delete(e Entry) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	deleted := t.deleteFrom(t.root, e)
	if deleted {
		t.count--
		if !t.root.isLeaf && len(t.root.keys) == 0 && len(t.root.children) == 1 {
			t.root = t.root.children[0]
		}
	}
	return deleted
}

func (t *BPlusTree) deleteFrom(n *node, e Entry) bool {
	if n.isLeaf {
		idx := sort.Search(len(n.entries), func(i int) bool {
			return compareEntries(n.entries[i], e) >= 0
		})
		if idx >= len(n.entries) || compareEntries(n.entries[idx], e) != 0 {
			return false
		}
		copy(n.entries[idx:], n.entries[idx+1:])
		n.entries = n.entries[:len(n.entries)-1]
		return true
	}

	childIdx := sort.Search(len(n.keys), func(i int) bool {
		return compareEntries(e, n.keys[i]) < 0
	})
	deleted := t.deleteFrom(n.children[childIdx], e)
	if !deleted {
		return false
	}

	child := n.children[childIdx]
	if child.isLeaf && len(child.entries) < t.minKeys {
		t.rebalanceLeaf(n, childIdx)
	} else if !child.isLeaf && len(child.keys) < t.minKeys {
		t.rebalanceInternal(n, childIdx)
	}
	return true
}

func (t *BPlusTree) rebalanceLeaf(parent *node, idx int) {
	child := parent.children[idx]

	// Try borrow from left sibling.
	if idx > 0 {
		left := parent.children[idx-1]
		if len(left.entries) > t.minKeys {
			borrowed := left.entries[len(left.entries)-1]
			left.entries = left.entries[:len(left.entries)-1]
			child.entries = append([]Entry{borrowed}, child.entries...)
			parent.keys[idx-1] = child.entries[0]
			return
		}
	}

	// Try borrow from right sibling.
	if idx+1 < len(parent.children) {
		right := parent.children[idx+1]
		if len(right.entries) > t.minKeys {
			borrowed := right.entries[0]
			right.entries = right.entries[1:]
			child.entries = append(child.entries, borrowed)
			parent.keys[idx] = right.entries[0]
			return
		}
	}

	// Merge with left or right sibling.
	if idx > 0 {
		left := parent.children[idx-1]
		left.entries = append(left.entries, child.entries...)
		left.next = child.next
		parent.keys = append(parent.keys[:idx-1], parent.keys[idx:]...)
		parent.children = append(parent.children[:idx], parent.children[idx+1:]...)
		return
	}

	right := parent.children[idx+1]
	child.entries = append(child.entries, right.entries...)
	child.next = right.next
	parent.keys = append(parent.keys[:idx], parent.keys[idx+1:]...)
	parent.children = append(parent.children[:idx+1], parent.children[idx+2:]...)
}

func (t *BPlusTree) rebalanceInternal(parent *node, idx int) {
	child := parent.children[idx]

	if idx > 0 {
		left := parent.children[idx-1]
		if len(left.keys) > t.minKeys {
			child.keys = append([]Entry{parent.keys[idx-1]}, child.keys...)
			parent.keys[idx-1] = left.keys[len(left.keys)-1]
			left.keys = left.keys[:len(left.keys)-1]

			movedChild := left.children[len(left.children)-1]
			left.children = left.children[:len(left.children)-1]
			child.children = append([]*node{movedChild}, child.children...)
			return
		}
	}

	if idx+1 < len(parent.children) {
		right := parent.children[idx+1]
		if len(right.keys) > t.minKeys {
			child.keys = append(child.keys, parent.keys[idx])
			parent.keys[idx] = right.keys[0]
			right.keys = right.keys[1:]

			movedChild := right.children[0]
			right.children = right.children[1:]
			child.children = append(child.children, movedChild)
			return
		}
	}

	if idx > 0 {
		left := parent.children[idx-1]
		left.keys = append(left.keys, parent.keys[idx-1])
		left.keys = append(left.keys, child.keys...)
		left.children = append(left.children, child.children...)
		parent.keys = append(parent.keys[:idx-1], parent.keys[idx:]...)
		parent.children = append(parent.children[:idx], parent.children[idx+1:]...)
		return
	}

	right := parent.children[idx+1]
	child.keys = append(child.keys, parent.keys[idx])
	child.keys = append(child.keys, right.keys...)
	child.children = append(child.children, right.children...)
	parent.keys = append(parent.keys[:idx], parent.keys[idx+1:]...)
	parent.children = append(parent.children[:idx+1], parent.children[idx+2:]...)
}

// HasValue reports whether any indexed entry matches val.
func (t *BPlusTree) HasValue(val schema.Value) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()

	leaf := t.findLeafForValue(val)
	if leaf == nil {
		return false
	}
	for leaf != nil {
		for _, e := range leaf.entries {
			cmp := schema.CompareValues(e.Key, val)
			if cmp == 0 {
				return true
			}
			if cmp > 0 {
				return false
			}
		}
		leaf = leaf.next
	}
	return false
}

// SearchExact returns all RecordKeys whose indexed column value equals val.
func (t *BPlusTree) SearchExact(val schema.Value) []string {
	return t.SearchRange(&val, true, &val, true)
}

// SearchRange returns all RecordKeys satisfying the optional lower and upper value bounds.
func (t *BPlusTree) SearchRange(low *schema.Value, lowInc bool, high *schema.Value, highInc bool) []string {
	t.mu.RLock()
	defer t.mu.RUnlock()

	var leaf *node
	if low != nil {
		leaf = t.findLeafForValue(*low)
	} else {
		leaf = t.leftmostLeaf()
	}

	var out []string
	for leaf != nil {
		for _, e := range leaf.entries {
			if low != nil {
				cmpLow := schema.CompareValues(e.Key, *low)
				if cmpLow < 0 || (cmpLow == 0 && !lowInc) {
					continue
				}
			}
			if high != nil {
				cmpHigh := schema.CompareValues(e.Key, *high)
				if cmpHigh > 0 || (cmpHigh == 0 && !highInc) {
					return out
				}
			}
			out = append(out, e.RecordKey)
		}
		leaf = leaf.next
	}
	return out
}

// AllEntries returns all indexed entries in sorted order via leaf traversal.
func (t *BPlusTree) AllEntries() []Entry {
	t.mu.RLock()
	defer t.mu.RUnlock()

	out := make([]Entry, 0, t.count)
	leaf := t.leftmostLeaf()
	for leaf != nil {
		out = append(out, leaf.entries...)
		leaf = leaf.next
	}
	return out
}

func (t *BPlusTree) leftmostLeaf() *node {
	curr := t.root
	for curr != nil && !curr.isLeaf {
		curr = curr.children[0]
	}
	return curr
}

func (t *BPlusTree) findLeafForValue(val schema.Value) *node {
	curr := t.root
	target := Entry{Key: val, RecordKey: ""}
	for curr != nil && !curr.isLeaf {
		idx := sort.Search(len(curr.keys), func(i int) bool {
			return compareEntries(target, curr.keys[i]) < 0
		})
		curr = curr.children[idx]
	}
	return curr
}
