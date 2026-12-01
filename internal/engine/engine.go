package engine

import (
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sonadb/sona-db/internal/buffer"
	"github.com/sonadb/sona-db/internal/indexing"
	"github.com/sonadb/sona-db/internal/recovery"
	"github.com/sonadb/sona-db/internal/security"
	"github.com/sonadb/sona-db/internal/storage"
	"github.com/sonadb/sona-db/internal/transaction"
	"github.com/sonadb/sona-db/internal/wal"
	"github.com/sonadb/sona-db/pkg/config"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

const EngineVersion = "0.3.0-phase3"

// EngineStats summarizes runtime metrics for the SONA DB core engine.
type EngineStats struct {
	Version       string
	Uptime        time.Duration
	Databases     int
	TotalTables   int
	TotalRecords  int
	LastLSN       uint64
	BufferStats   buffer.Stats
	RecoveryStats recovery.Stats
}

// Engine coordinates the buffer pool, WAL, disk storage manager, B+ Tree indexes, and crash recovery.
type Engine struct {
	mu            sync.RWMutex
	cfg           config.Config
	pool          *buffer.Pool
	cipher        storage.ValueCipher
	store         *storage.Manager
	wal           *wal.WAL
	idxMgr        *indexing.Manager
	txnMgr        *transaction.Manager
	recoveryStats recovery.Stats
	startedAt     time.Time
	rowSeq        atomic.Uint64
	preparedMu     sync.RWMutex
	prepared       map[string]*PreparedStatement
	prepSeq        atomic.Uint64
	pendingRepTxns map[uint64][]wal.Entry
	closed         bool
}

// Open initializes the SONA DB engine under cfg.DataDir, opens the WAL,
// loads persistent storage files, replays any unapplied WAL entries, and loads/rebuilds indexes.
func Open(cfg config.Config) (*Engine, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	var cipher storage.ValueCipher
	if cfg.EncryptAtRest {
		keyPath := filepath.Join(cfg.DataDir, "security", "master.key")
		rawKey, err := security.LoadOrCreateMasterKey(keyPath, cfg.EncryptionKeyHex)
		if err != nil {
			return nil, err
		}
		c, err := security.NewAtRestCipher(rawKey)
		if err != nil {
			return nil, err
		}
		cipher = c
	}

	pool := buffer.NewPool(cfg.BufferPoolCapacity)
	store, err := storage.OpenWithCipher(cfg.DataDir, cfg.SyncOnWrite, pool, cipher)
	if err != nil {
		return nil, err
	}

	walPath := filepath.Join(cfg.DataDir, "wal", "sona.wal")
	w, err := wal.Open(walPath, cfg.SyncOnWrite)
	if err != nil {
		_ = store.Close()
		return nil, err
	}

	recStats, err := recovery.Recover(store, w)
	if err != nil {
		_ = w.Close()
		_ = store.Close()
		return nil, err
	}

	idxMgr := indexing.NewManager(cfg.DataDir, cfg.SyncOnWrite)
	txnMgr := transaction.NewManager(cfg.LockTimeout)
	eng := &Engine{
		cfg:           cfg,
		pool:          pool,
		cipher:        cipher,
		store:         store,
		wal:           w,
		idxMgr:        idxMgr,
		txnMgr:        txnMgr,
		recoveryStats: recStats,
		startedAt:     time.Now().UTC(),
		prepared:      make(map[string]*PreparedStatement),
	}
	eng.rowSeq.Store(recStats.HighestLSN + 1)

	if err := eng.loadAllIndexes(recStats.PendingIndexOps); err != nil {
		_ = w.Close()
		_ = store.Close()
		return nil, err
	}

	return eng, nil
}

// Close persists indexes and flushes/closes the WAL and all storage files cleanly.
func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return nil
	}
	e.closed = true

	var idxErr, walErr, storeErr error
	if e.idxMgr != nil {
		idxErr = e.persistAllIndexesLocked()
	}
	if e.wal != nil {
		walErr = e.wal.Close()
	}
	if e.store != nil {
		storeErr = e.store.Close()
	}
	if idxErr != nil {
		return idxErr
	}
	if walErr != nil {
		return walErr
	}
	return storeErr
}

// CreateDatabase creates a new isolated database.
func (e *Engine) CreateDatabase(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.createDatabaseLocked(name)
}

func (e *Engine) createDatabaseLocked(name string) error {
	if err := storage.ValidateIdentifier(name); err != nil {
		return err
	}
	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if e.store.DatabaseExists(name) {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("database %q already exists", name), sonaerr.ErrDatabaseExists)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpCreateDatabase,
		Database: name,
	})
	if err != nil {
		return err
	}
	return e.store.CreateDatabase(name, lsn)
}

// DropDatabase deletes an existing database and all of its tables.
func (e *Engine) DropDatabase(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dropDatabaseLocked(name)
}

func (e *Engine) dropDatabaseLocked(name string) error {
	if err := storage.ValidateIdentifier(name); err != nil {
		return err
	}
	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !e.store.DatabaseExists(name) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", name), sonaerr.ErrDatabaseNotFound)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpDropDatabase,
		Database: name,
	})
	if err != nil {
		return err
	}
	if err := e.store.DropDatabase(name, lsn); err != nil {
		return err
	}
	e.idxMgr.DropDatabaseIndexes(name)
	return nil
}

// ListDatabases lists all databases managed by the engine.
func (e *Engine) ListDatabases() ([]storage.DatabaseInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.ListDatabases()
}

// CreateTable creates a persistent table within an existing database.
func (e *Engine) CreateTable(dbName, tableName string) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(tableName); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !e.store.DatabaseExists(dbName) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if e.store.TableExists(dbName, tableName) {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("table %q.%q already exists", dbName, tableName), sonaerr.ErrTableExists)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpCreateTable,
		Database: dbName,
		Table:    tableName,
	})
	if err != nil {
		return err
	}
	return e.store.CreateTable(dbName, tableName, lsn)
}

// DropTable deletes a table and its underlying storage file.
func (e *Engine) DropTable(dbName, tableName string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dropTableLocked(dbName, tableName)
}

func (e *Engine) dropTableLocked(dbName, tableName string) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(tableName); err != nil {
		return err
	}
	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !e.store.DatabaseExists(dbName) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if !e.store.TableExists(dbName, tableName) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpDropTable,
		Database: dbName,
		Table:    tableName,
	})
	if err != nil {
		return err
	}
	if err := e.store.DropTable(dbName, tableName, lsn); err != nil {
		return err
	}
	e.idxMgr.DropTableIndexes(dbName, tableName)
	return nil
}

// ListTables lists all tables inside a database.
func (e *Engine) ListTables(dbName string) ([]storage.TableInfo, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.ListTables(dbName)
}

// Insert creates a new record and fails with ErrKeyExists if the key already exists.
func (e *Engine) Insert(dbName, tableName, key string, value []byte) (storage.Record, error) {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return storage.Record{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	exists, err := e.store.HasKey(dbName, tableName, key)
	if err != nil {
		return storage.Record{}, err
	}
	if exists {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("key %q already exists in %s.%s", key, dbName, tableName), sonaerr.ErrKeyExists)
	}

	return e.putLocked(dbName, tableName, key, value)
}

// Put inserts or overwrites a record by key.
func (e *Engine) Put(dbName, tableName, key string, value []byte) (storage.Record, error) {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return storage.Record{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !e.store.DatabaseExists(dbName) {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if !e.store.TableExists(dbName, tableName) {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}

	return e.putLocked(dbName, tableName, key, value)
}

// Update replaces the value of an existing record and fails with ErrKeyNotFound if missing.
func (e *Engine) Update(dbName, tableName, key string, value []byte) (storage.Record, error) {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return storage.Record{}, err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	exists, err := e.store.HasKey(dbName, tableName, key)
	if err != nil {
		return storage.Record{}, err
	}
	if !exists {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
	}

	return e.putLocked(dbName, tableName, key, value)
}

func (e *Engine) putLocked(dbName, tableName, key string, value []byte) (storage.Record, error) {
	now := time.Now().UTC()
	valCopy := make([]byte, len(value))
	copy(valCopy, value)

	lsn, err := e.wal.Append(wal.Entry{
		Timestamp: now.UnixNano(),
		Op:        wal.OpPut,
		Database:  dbName,
		Table:     tableName,
		Key:       key,
		Value:     valCopy,
	})
	if err != nil {
		return storage.Record{}, err
	}
	if err := e.store.PutRecord(dbName, tableName, key, valCopy, lsn, now); err != nil {
		return storage.Record{}, err
	}
	return storage.Record{
		Key:       key,
		Value:     valCopy,
		LSN:       lsn,
		UpdatedAt: now,
	}, nil
}

// Get retrieves a single active record by key.
func (e *Engine) Get(dbName, tableName, key string) (storage.Record, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.GetRecord(dbName, tableName, key)
}

// Delete removes an existing record by key, logging a tombstone to WAL and disk storage.
func (e *Engine) Delete(dbName, tableName, key string) error {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return err
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	exists, err := e.store.HasKey(dbName, tableName, key)
	if err != nil {
		return err
	}
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
	}

	now := time.Now().UTC()
	lsn, err := e.wal.Append(wal.Entry{
		Timestamp: now.UnixNano(),
		Op:        wal.OpDelete,
		Database:  dbName,
		Table:     tableName,
		Key:       key,
	})
	if err != nil {
		return err
	}
	return e.store.DeleteRecord(dbName, tableName, key, lsn, now)
}

// Scan returns all active records in a table ordered by key.
func (e *Engine) Scan(dbName, tableName string) ([]storage.Record, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.ScanRecords(dbName, tableName)
}

// Compact rewrites a table's data file to reclaim space from overwritten or deleted records.
func (e *Engine) Compact(dbName, tableName string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.Compact(dbName, tableName)
}

// Checkpoint flushes all storage files and index snapshots and truncates the WAL cleanly.
func (e *Engine) Checkpoint() (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return 0, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if err := e.persistAllIndexesLocked(); err != nil {
		return 0, err
	}
	return recovery.Checkpoint(e.store, e.wal)
}

func (e *Engine) persistAllIndexesLocked() error {
	return e.idxMgr.PersistAll(func(db, table string) uint64 {
		_, maxLSN, ok := e.store.TableLSNBounds(db, table)
		if !ok {
			return 0
		}
		return maxLSN
	})
}

// VerifyIntegrity validates all on-disk table headers and record CRC32 checksums.
func (e *Engine) VerifyIntegrity() (storage.IntegrityReport, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return storage.IntegrityReport{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.VerifyIntegrity()
}

// Stats returns a snapshot of engine, buffer pool, and recovery metrics.
func (e *Engine) Stats() (EngineStats, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return EngineStats{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}

	dbs, err := e.store.ListDatabases()
	if err != nil {
		return EngineStats{}, err
	}

	totalTables := 0
	totalRecords := 0
	for _, db := range dbs {
		tables, err := e.store.ListTables(db.Name)
		if err != nil {
			return EngineStats{}, err
		}
		totalTables += len(tables)
		for _, t := range tables {
			totalRecords += t.RecordCount
		}
	}

	return EngineStats{
		Version:       EngineVersion,
		Uptime:        time.Since(e.startedAt),
		Databases:     len(dbs),
		TotalTables:   totalTables,
		TotalRecords:  totalRecords,
		LastLSN:       e.wal.LastLSN(),
		BufferStats:   e.pool.Stats(),
		RecoveryStats: e.recoveryStats,
	}, nil
}

func validateMutationInputs(dbName, tableName, key string) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(tableName); err != nil {
		return err
	}
	return storage.ValidateKey(key)
}
