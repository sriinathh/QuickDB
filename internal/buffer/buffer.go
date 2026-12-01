package buffer

import (
	"container/list"
	"strings"
	"sync"
)

// Stats captures buffer pool cache metrics.
type Stats struct {
	Capacity  int
	Size      int
	Hits      uint64
	Misses    uint64
	Evictions uint64
}

type entry struct {
	key   string
	value []byte
}

// Pool is a thread-safe LRU record cache used to reduce redundant disk reads.
type Pool struct {
	mu        sync.Mutex
	capacity  int
	items     map[string]*list.Element
	lru       *list.List
	hits      uint64
	misses    uint64
	evictions uint64
}

// NewPool creates an LRU buffer pool with the specified maximum entry capacity.
// A capacity of 0 disables caching while preserving a valid Pool instance.
func NewPool(capacity int) *Pool {
	if capacity < 0 {
		capacity = 0
	}
	return &Pool{
		capacity: capacity,
		items:    make(map[string]*list.Element, capacity),
		lru:      list.New(),
	}
}

// MakeKey builds a collision-free cache key for a database/table/record tuple.
func MakeKey(db, table, key string) string {
	return db + "\x00" + table + "\x00" + key
}

// TablePrefix builds the cache key prefix for all records belonging to a table.
func TablePrefix(db, table string) string {
	return db + "\x00" + table + "\x00"
}

// DatabasePrefix builds the cache key prefix for all records belonging to a database.
func DatabasePrefix(db string) string {
	return db + "\x00"
}

// Get retrieves a defensive copy of a cached record value and promotes it as most recently used.
func (p *Pool) Get(cacheKey string) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.capacity == 0 {
		p.misses++
		return nil, false
	}

	elem, ok := p.items[cacheKey]
	if !ok {
		p.misses++
		return nil, false
	}

	p.lru.MoveToFront(elem)
	p.hits++
	val := elem.Value.(*entry).value
	out := make([]byte, len(val))
	copy(out, val)
	return out, true
}

// Put inserts or updates a record value in the cache, evicting the least recently used entry if full.
func (p *Pool) Put(cacheKey string, value []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.capacity == 0 {
		return
	}

	valCopy := make([]byte, len(value))
	copy(valCopy, value)

	if elem, ok := p.items[cacheKey]; ok {
		p.lru.MoveToFront(elem)
		elem.Value.(*entry).value = valCopy
		return
	}

	if p.lru.Len() >= p.capacity {
		oldest := p.lru.Back()
		if oldest != nil {
			p.lru.Remove(oldest)
			delete(p.items, oldest.Value.(*entry).key)
			p.evictions++
		}
	}

	elem := p.lru.PushFront(&entry{key: cacheKey, value: valCopy})
	p.items[cacheKey] = elem
}

// Delete removes a single key from the cache if present.
func (p *Pool) Delete(cacheKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if elem, ok := p.items[cacheKey]; ok {
		p.lru.Remove(elem)
		delete(p.items, cacheKey)
	}
}

// InvalidatePrefix removes all cached entries whose key starts with prefix.
func (p *Pool) InvalidatePrefix(prefix string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for k, elem := range p.items {
		if strings.HasPrefix(k, prefix) {
			p.lru.Remove(elem)
			delete(p.items, k)
		}
	}
}

// Clear empties the buffer pool.
func (p *Pool) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.items = make(map[string]*list.Element, p.capacity)
	p.lru.Init()
}

// Stats returns a snapshot of buffer pool usage and hit/miss counters.
func (p *Pool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()

	return Stats{
		Capacity:  p.capacity,
		Size:      p.lru.Len(),
		Hits:      p.hits,
		Misses:    p.misses,
		Evictions: p.evictions,
	}
}
