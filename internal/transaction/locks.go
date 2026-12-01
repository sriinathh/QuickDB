package transaction

import (
	"fmt"
	"sync"
	"time"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// LockMode specifies shared or exclusive access under Two-Phase Locking (2PL).
type LockMode uint8

const (
	LockShared LockMode = iota + 1
	LockExclusive
)

func (m LockMode) String() string {
	if m == LockExclusive {
		return "X"
	}
	return "S"
}

type lockState struct {
	holders map[uint64]LockMode
	waitCh  chan struct{}
}

// LockManager implements strict Two-Phase Locking with wait-for-graph deadlock detection.
type LockManager struct {
	mu          sync.Mutex
	locks       map[string]*lockState
	heldByTxn   map[uint64]map[string]struct{}
	waitingFor  map[uint64]map[uint64]struct{} // waiterTxnID -> set of holderTxnIDs
}

// NewLockManager creates an initialized LockManager.
func NewLockManager() *LockManager {
	return &LockManager{
		locks:      make(map[string]*lockState),
		heldByTxn:  make(map[uint64]map[string]struct{}),
		waitingFor: make(map[uint64]map[uint64]struct{}),
	}
}

// ResourceKey builds a canonical lock resource identifier.
func ResourceKey(db, table, key string) string {
	return db + "\x00" + table + "\x00" + key
}

// Acquire requests a lock in mode for txnID on resource, waiting up to timeout.
// Returns ErrDeadlock immediately if acquiring would form a wait-for cycle.
func (lm *LockManager) Acquire(txnID uint64, resource string, mode LockMode, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)

	lm.mu.Lock()
	for {
		ls, exists := lm.locks[resource]
		if !exists {
			ls = &lockState{
				holders: make(map[uint64]LockMode),
				waitCh:  make(chan struct{}),
			}
			lm.locks[resource] = ls
		}

		if lm.canGrantLocked(ls, txnID, mode) {
			lm.grantLocked(ls, txnID, resource, mode)
			delete(lm.waitingFor, txnID)
			lm.mu.Unlock()
			return nil
		}

		// Record wait-for edges against conflicting holders and run cycle detection.
		blockers := lm.conflictingHoldersLocked(ls, txnID, mode)
		lm.setWaitingLocked(txnID, blockers)
		if lm.hasCycleLocked(txnID) {
			delete(lm.waitingFor, txnID)
			lm.mu.Unlock()
			return sonaerr.Wrap(sonaerr.CodeDeadlock, fmt.Sprintf("deadlock detected for transaction %d on %s", txnID, resource), sonaerr.ErrDeadlock)
		}

		waitCh := ls.waitCh
		lm.mu.Unlock()

		var timer *time.Timer
		var timerCh <-chan time.Time
		if timeout > 0 {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				lm.mu.Lock()
				delete(lm.waitingFor, txnID)
				lm.mu.Unlock()
				return sonaerr.Wrap(sonaerr.CodeDeadlock, fmt.Sprintf("lock timeout for transaction %d on %s", txnID, resource), sonaerr.ErrDeadlock)
			}
			timer = time.NewTimer(remaining)
			timerCh = timer.C
		}

		select {
		case <-waitCh:
			if timer != nil {
				timer.Stop()
			}
		case <-timerCh:
			lm.mu.Lock()
			delete(lm.waitingFor, txnID)
			lm.mu.Unlock()
			return sonaerr.Wrap(sonaerr.CodeDeadlock, fmt.Sprintf("lock timeout for transaction %d on %s", txnID, resource), sonaerr.ErrDeadlock)
		}

		lm.mu.Lock()
	}
}

// Release releases a single lock held by txnID (used by READ COMMITTED after read completion).
func (lm *LockManager) Release(txnID uint64, resource string) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	ls, exists := lm.locks[resource]
	if !exists {
		return
	}
	if _, held := ls.holders[txnID]; !held {
		return
	}
	delete(ls.holders, txnID)
	if set, ok := lm.heldByTxn[txnID]; ok {
		delete(set, resource)
		if len(set) == 0 {
			delete(lm.heldByTxn, txnID)
		}
	}
	lm.notifyLocked(ls)
	if len(ls.holders) == 0 {
		delete(lm.locks, resource)
	}
}

// ReleaseAll releases every lock held by txnID and wakes waiting transactions.
func (lm *LockManager) ReleaseAll(txnID uint64) {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	delete(lm.waitingFor, txnID)
	resources, ok := lm.heldByTxn[txnID]
	if !ok {
		return
	}
	for res := range resources {
		if ls, exists := lm.locks[res]; exists {
			delete(ls.holders, txnID)
			lm.notifyLocked(ls)
			if len(ls.holders) == 0 {
				delete(lm.locks, res)
			}
		}
	}
	delete(lm.heldByTxn, txnID)
}

func (lm *LockManager) canGrantLocked(ls *lockState, txnID uint64, mode LockMode) bool {
	if len(ls.holders) == 0 {
		return true
	}
	currentMode, alreadyHeld := ls.holders[txnID]
	if mode == LockShared {
		if alreadyHeld {
			return true
		}
		for _, m := range ls.holders {
			if m == LockExclusive {
				return false
			}
		}
		return true
	}
	// LockExclusive: allowed only if no other transaction holds any lock on this resource.
	if alreadyHeld && len(ls.holders) == 1 {
		_ = currentMode
		return true
	}
	return false
}

func (lm *LockManager) grantLocked(ls *lockState, txnID uint64, resource string, mode LockMode) {
	if prev, ok := ls.holders[txnID]; ok && prev == LockExclusive {
		return
	}
	ls.holders[txnID] = mode
	set, ok := lm.heldByTxn[txnID]
	if !ok {
		set = make(map[string]struct{})
		lm.heldByTxn[txnID] = set
	}
	set[resource] = struct{}{}
}

func (lm *LockManager) conflictingHoldersLocked(ls *lockState, txnID uint64, mode LockMode) map[uint64]struct{} {
	blockers := make(map[uint64]struct{})
	for holderID, holderMode := range ls.holders {
		if holderID == txnID {
			continue
		}
		if mode == LockExclusive || holderMode == LockExclusive {
			blockers[holderID] = struct{}{}
		}
	}
	return blockers
}

func (lm *LockManager) setWaitingLocked(txnID uint64, blockers map[uint64]struct{}) {
	if len(blockers) == 0 {
		delete(lm.waitingFor, txnID)
		return
	}
	lm.waitingFor[txnID] = blockers
}

func (lm *LockManager) hasCycleLocked(start uint64) bool {
	visited := make(map[uint64]bool)
	var dfs func(uint64) bool
	dfs = func(curr uint64) bool {
		for next := range lm.waitingFor[curr] {
			if next == start {
				return true
			}
			if !visited[next] {
				visited[next] = true
				if dfs(next) {
					return true
				}
			}
		}
		return false
	}
	return dfs(start)
}

func (lm *LockManager) notifyLocked(ls *lockState) {
	close(ls.waitCh)
	ls.waitCh = make(chan struct{})
}
