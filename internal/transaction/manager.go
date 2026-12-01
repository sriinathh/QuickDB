package transaction

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// IsolationLevel defines transaction locking and visibility behavior.
type IsolationLevel string

const (
	IsolationReadCommitted  IsolationLevel = "READ COMMITTED"
	IsolationRepeatableRead IsolationLevel = "REPEATABLE READ"
	IsolationSerializable   IsolationLevel = "SERIALIZABLE"
)

// ParseIsolationLevel parses a SQL isolation level string.
func ParseIsolationLevel(raw string) (IsolationLevel, error) {
	norm := strings.ToUpper(strings.TrimSpace(raw))
	if norm == "" {
		return IsolationSerializable, nil
	}
	switch IsolationLevel(norm) {
	case IsolationReadCommitted, IsolationRepeatableRead, IsolationSerializable:
		return IsolationLevel(norm), nil
	default:
		return "", sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported isolation level %q", raw), sonaerr.ErrInvalidInput)
	}
}

// State tracks the lifecycle of a transaction.
type State string

const (
	StateActive    State = "ACTIVE"
	StateCommitted State = "COMMITTED"
	StateAborted   State = "ABORTED"
)

// OpKind identifies a staged mutation inside an active transaction.
type OpKind uint8

const (
	OpPut OpKind = 1
	OpDelete OpKind = 2
)

// StagedOp represents an uncommitted write staged inside a transaction buffer.
type StagedOp struct {
	Kind     OpKind
	Database string
	Table    string
	Key      string
	Value    []byte
	HasRow   bool
	Row      schema.Row
	OldRow   schema.Row
}

// Txn represents an active or completed database transaction.
type Txn struct {
	mu        sync.Mutex
	ID        uint64
	Isolation IsolationLevel
	State     State
	CreatedAt time.Time
	writeList []string            // preserves chronological staging order of composite keys
	writeMap  map[string]StagedOp // db\x00table\x00key -> StagedOp
}

// Manager coordinates active transactions, 2PL locks, and deadlock handling.
type Manager struct {
	mu          sync.RWMutex
	locks       *LockManager
	txns        map[uint64]*Txn
	nextID      atomic.Uint64
	lockTimeout time.Duration
}

// NewManager creates a transaction Manager with the configured lock wait timeout.
func NewManager(lockTimeout time.Duration) *Manager {
	if lockTimeout <= 0 {
		lockTimeout = 5 * time.Second
	}
	return &Manager{
		locks:       NewLockManager(),
		txns:        make(map[uint64]*Txn),
		lockTimeout: lockTimeout,
	}
}

// Begin starts a new transaction at the given isolation level.
func (m *Manager) Begin(isolation IsolationLevel) (*Txn, error) {
	if isolation == "" {
		isolation = IsolationSerializable
	}
	if _, err := ParseIsolationLevel(string(isolation)); err != nil {
		return nil, err
	}

	id := m.nextID.Add(1)
	txn := &Txn{
		ID:        id,
		Isolation: isolation,
		State:     StateActive,
		CreatedAt: time.Now().UTC(),
		writeMap:  make(map[string]StagedOp),
	}

	m.mu.Lock()
	m.txns[id] = txn
	m.mu.Unlock()
	return txn, nil
}

// Get returns an active or completed transaction by ID.
func (m *Manager) Get(id uint64) (*Txn, error) {
	m.mu.RLock()
	txn, ok := m.txns[id]
	m.mu.RUnlock()
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("transaction %d not found", id), sonaerr.ErrNotFound)
	}
	return txn, nil
}

// ListActive returns all currently active transactions sorted by ID.
func (m *Manager) ListActive() []*Txn {
	m.mu.RLock()
	out := make([]*Txn, 0, len(m.txns))
	for _, txn := range m.txns {
		txn.mu.Lock()
		active := txn.State == StateActive
		txn.mu.Unlock()
		if active {
			out = append(out, txn)
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// AcquireRead acquires a shared lock (released immediately under READ COMMITTED, held until commit otherwise).
func (m *Manager) AcquireRead(txn *Txn, db, table, key string) error {
	if err := txn.ensureActive(); err != nil {
		return err
	}
	res := ResourceKey(db, table, key)
	if err := m.locks.Acquire(txn.ID, res, LockShared, m.lockTimeout); err != nil {
		return err
	}
	if txn.Isolation == IsolationReadCommitted {
		m.locks.Release(txn.ID, res)
	}
	return nil
}

// AcquireWrite acquires an exclusive lock held until commit or rollback.
func (m *Manager) AcquireWrite(txn *Txn, db, table, key string) error {
	if err := txn.ensureActive(); err != nil {
		return err
	}
	res := ResourceKey(db, table, key)
	return m.locks.Acquire(txn.ID, res, LockExclusive, m.lockTimeout)
}

// Commit validates transaction state, runs applier atomically, marks committed, and releases all locks.
func (m *Manager) Commit(txn *Txn, applier func(ops []StagedOp) error) error {
	txn.mu.Lock()
	if txn.State != StateActive {
		state := txn.State
		txn.mu.Unlock()
		return sonaerr.Wrap(sonaerr.CodeTxnClosed, fmt.Sprintf("cannot commit transaction %d in state %s", txn.ID, state), sonaerr.ErrTxnClosed)
	}
	ops := make([]StagedOp, 0, len(txn.writeList))
	for _, k := range txn.writeList {
		if op, ok := txn.writeMap[k]; ok {
			ops = append(ops, op)
		}
	}
	txn.mu.Unlock()

	if applier != nil && len(ops) > 0 {
		if err := applier(ops); err != nil {
			_ = m.Rollback(txn)
			return err
		}
	}

	txn.mu.Lock()
	txn.State = StateCommitted
	txn.mu.Unlock()

	m.locks.ReleaseAll(txn.ID)
	m.mu.Lock()
	delete(m.txns, txn.ID)
	m.mu.Unlock()
	return nil
}

// Rollback discards staged mutations, marks the transaction aborted, and releases all locks.
func (m *Manager) Rollback(txn *Txn) error {
	txn.mu.Lock()
	if txn.State != StateActive {
		state := txn.State
		txn.mu.Unlock()
		return sonaerr.Wrap(sonaerr.CodeTxnClosed, fmt.Sprintf("cannot rollback transaction %d in state %s", txn.ID, state), sonaerr.ErrTxnClosed)
	}
	txn.State = StateAborted
	txn.writeList = nil
	txn.writeMap = nil
	txn.mu.Unlock()

	m.locks.ReleaseAll(txn.ID)
	m.mu.Lock()
	delete(m.txns, txn.ID)
	m.mu.Unlock()
	return nil
}

// StagePut buffers a record insert/update inside txn's private write set.
func (t *Txn) StagePut(db, table, key string, value []byte, row schema.Row, hasRow bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.State != StateActive {
		return sonaerr.Wrap(sonaerr.CodeTxnClosed, fmt.Sprintf("transaction %d is %s", t.ID, t.State), sonaerr.ErrTxnClosed)
	}
	rk := ResourceKey(db, table, key)
	if _, exists := t.writeMap[rk]; !exists {
		t.writeList = append(t.writeList, rk)
	}
	valCopy := make([]byte, len(value))
	copy(valCopy, value)
	t.writeMap[rk] = StagedOp{
		Kind:     OpPut,
		Database: db,
		Table:    table,
		Key:      key,
		Value:    valCopy,
		HasRow:   hasRow,
		Row:      cloneRow(row),
	}
	return nil
}

// StageDelete buffers a record deletion inside txn's private write set.
func (t *Txn) StageDelete(db, table, key string, oldRow schema.Row) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.State != StateActive {
		return sonaerr.Wrap(sonaerr.CodeTxnClosed, fmt.Sprintf("transaction %d is %s", t.ID, t.State), sonaerr.ErrTxnClosed)
	}
	rk := ResourceKey(db, table, key)
	if _, exists := t.writeMap[rk]; !exists {
		t.writeList = append(t.writeList, rk)
	}
	t.writeMap[rk] = StagedOp{
		Kind:     OpDelete,
		Database: db,
		Table:    table,
		Key:      key,
		OldRow:   cloneRow(oldRow),
	}
	return nil
}

// LookupStaged returns a staged write for (db, table, key) if modified inside this transaction.
func (t *Txn) LookupStaged(db, table, key string) (StagedOp, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.State != StateActive {
		return StagedOp{}, false
	}
	op, ok := t.writeMap[ResourceKey(db, table, key)]
	return op, ok
}

// StagedForTable returns all staged operations targeting (db, table) in staging order.
func (t *Txn) StagedForTable(db, table string) []StagedOp {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.State != StateActive {
		return nil
	}
	var out []StagedOp
	for _, rk := range t.writeList {
		op := t.writeMap[rk]
		if op.Database == db && op.Table == table {
			out = append(out, op)
		}
	}
	return out
}

func (t *Txn) ensureActive() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.State != StateActive {
		return sonaerr.Wrap(sonaerr.CodeTxnClosed, fmt.Sprintf("transaction %d is %s", t.ID, t.State), sonaerr.ErrTxnClosed)
	}
	return nil
}

func cloneRow(r schema.Row) schema.Row {
	if r == nil {
		return nil
	}
	cp := make(schema.Row, len(r))
	for k, v := range r {
		cp[k] = v
	}
	return cp
}
