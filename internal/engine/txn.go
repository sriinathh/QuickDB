package engine

import (
	"fmt"
	"time"

	"github.com/sonadb/sona-db/internal/query"
	"github.com/sonadb/sona-db/internal/schema"
	"github.com/sonadb/sona-db/internal/storage"
	"github.com/sonadb/sona-db/internal/transaction"
	"github.com/sonadb/sona-db/internal/wal"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// BeginTxn starts a new ACID transaction with the specified isolation level.
func (e *Engine) BeginTxn(isolation transaction.IsolationLevel) (*transaction.Txn, error) {
	e.mu.RLock()
	closed := e.closed
	e.mu.RUnlock()
	if closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.txnMgr.Begin(isolation)
}

// GetTxn retrieves an active transaction by ID.
func (e *Engine) GetTxn(id uint64) (*transaction.Txn, error) {
	return e.txnMgr.Get(id)
}

// ListActiveTxns returns all currently active transactions on the engine.
func (e *Engine) ListActiveTxns() []*transaction.Txn {
	return e.txnMgr.ListActive()
}

// RollbackTxn aborts txn, discards staged mutations, and releases all locks.
func (e *Engine) RollbackTxn(txn *transaction.Txn) error {
	if txn == nil {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "transaction must not be nil", sonaerr.ErrInvalidInput)
	}
	return e.txnMgr.Rollback(txn)
}

// CommitTxn durably commits all staged operations of txn via an atomic WAL batch,
// updates storage and B+ Tree indexes, and releases all locks.
func (e *Engine) CommitTxn(txn *transaction.Txn) error {
	if txn == nil {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "transaction must not be nil", sonaerr.ErrInvalidInput)
	}

	return e.txnMgr.Commit(txn, func(ops []transaction.StagedOp) error {
		e.mu.Lock()
		defer e.mu.Unlock()

		if e.closed {
			return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
		}

		now := time.Now().UTC()

		// Build atomic WAL batch: OpTxnBegin + staged operations + OpTxnCommit.
		entries := make([]wal.Entry, 0, len(ops)+2)
		entries = append(entries, wal.Entry{
			Timestamp: now.UnixNano(),
			Op:        wal.OpTxnBegin,
			TxnID:     txn.ID,
		})

		for _, op := range ops {
			switch op.Kind {
			case transaction.OpPut:
				entries = append(entries, wal.Entry{
					Timestamp: now.UnixNano(),
					Op:        wal.OpPut,
					TxnID:     txn.ID,
					Database:  op.Database,
					Table:     op.Table,
					Key:       op.Key,
					Value:     op.Value,
				})
			case transaction.OpDelete:
				entries = append(entries, wal.Entry{
					Timestamp: now.UnixNano(),
					Op:        wal.OpDelete,
					TxnID:     txn.ID,
					Database:  op.Database,
					Table:     op.Table,
					Key:       op.Key,
				})
			}
		}

		entries = append(entries, wal.Entry{
			Timestamp: now.UnixNano(),
			Op:        wal.OpTxnCommit,
			TxnID:     txn.ID,
		})

		lsns, err := e.wal.AppendBatch(entries)
		if err != nil {
			return err
		}

		// Apply committed operations to storage & indexes using assigned WAL LSNs.
		for i, op := range ops {
			opLSN := lsns[i+1]
			switch op.Kind {
			case transaction.OpPut:
				var oldRow schema.Row
				var hadOld bool
				if op.HasRow {
					if ts, hasSchema := e.store.GetTableSchema(op.Database, op.Table); hasSchema {
						if prevRec, err := e.store.GetRecord(op.Database, op.Table, op.Key); err == nil {
							if r, err2 := schema.DecodeRow(ts, prevRec.Value); err2 == nil {
								oldRow = r
								hadOld = true
							}
						}
						if hadOld {
							if err := e.idxMgr.ValidateAndUpdate(op.Database, op.Table, op.Key, oldRow, op.Row); err != nil {
								return err
							}
						} else {
							if err := e.idxMgr.ValidateAndInsert(op.Database, op.Table, op.Key, op.Row); err != nil {
								return err
							}
						}
					}
				}
				if err := e.store.PutRecord(op.Database, op.Table, op.Key, op.Value, opLSN, now); err != nil {
					return err
				}

			case transaction.OpDelete:
				var oldRow schema.Row
				if op.OldRow != nil {
					oldRow = op.OldRow
				} else if ts, hasSchema := e.store.GetTableSchema(op.Database, op.Table); hasSchema {
					if prevRec, err := e.store.GetRecord(op.Database, op.Table, op.Key); err == nil {
						oldRow, _ = schema.DecodeRow(ts, prevRec.Value)
					}
				}
				if err := e.store.DeleteRecord(op.Database, op.Table, op.Key, opLSN, now); err != nil {
					return err
				}
				if oldRow != nil {
					e.idxMgr.DeleteRow(op.Database, op.Table, op.Key, oldRow)
				}
			}
		}

		return nil
	})
}

// TxnGet reads a record within txn, enforcing 2PL read locks and read-your-own-writes.
func (e *Engine) TxnGet(txn *transaction.Txn, dbName, tableName, key string) (storage.Record, error) {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return storage.Record{}, err
	}
	if err := e.txnMgr.AcquireRead(txn, dbName, tableName, key); err != nil {
		return storage.Record{}, err
	}

	if staged, ok := txn.LookupStaged(dbName, tableName, key); ok {
		if staged.Kind == transaction.OpDelete {
			return storage.Record{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
		}
		valCopy := make([]byte, len(staged.Value))
		copy(valCopy, staged.Value)
		return storage.Record{
			Key:       key,
			Value:     valCopy,
			UpdatedAt: time.Now().UTC(),
		}, nil
	}

	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed {
		return storage.Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.store.GetRecord(dbName, tableName, key)
}

// TxnPut stages an insert or update inside txn after acquiring an exclusive 2PL lock.
func (e *Engine) TxnPut(txn *transaction.Txn, dbName, tableName, key string, value []byte) error {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return err
	}
	if err := e.txnMgr.AcquireWrite(txn, dbName, tableName, key); err != nil {
		return err
	}

	e.mu.RLock()
	closed := e.closed
	exists := e.store.TableExists(dbName, tableName)
	e.mu.RUnlock()
	if closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}

	return txn.StagePut(dbName, tableName, key, value, nil, false)
}

// TxnDelete stages a key deletion inside txn after acquiring an exclusive 2PL lock.
func (e *Engine) TxnDelete(txn *transaction.Txn, dbName, tableName, key string) error {
	if err := validateMutationInputs(dbName, tableName, key); err != nil {
		return err
	}
	if err := e.txnMgr.AcquireWrite(txn, dbName, tableName, key); err != nil {
		return err
	}

	if staged, ok := txn.LookupStaged(dbName, tableName, key); ok {
		if staged.Kind == transaction.OpDelete {
			return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
		}
		return txn.StageDelete(dbName, tableName, key, staged.Row)
	}

	e.mu.RLock()
	closed := e.closed
	hasKey, err := e.store.HasKey(dbName, tableName, key)
	e.mu.RUnlock()
	if closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if err != nil {
		return err
	}
	if !hasKey {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
	}
	return txn.StageDelete(dbName, tableName, key, nil)
}

// ExecuteSQLInTxn executes a SQL DML query within an active transaction using 2PL locks and staged writes.
func (e *Engine) ExecuteSQLInTxn(txn *transaction.Txn, dbName, sqlText string) (query.Result, error) {
	if txn == nil {
		return query.Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "transaction must not be nil", sonaerr.ErrInvalidInput)
	}
	return query.Execute(&txnSQLBackend{eng: e, txn: txn}, dbName, sqlText)
}

// txnSQLBackend implements query.Backend scoped to an active transaction.
// Locks are ALWAYS acquired outside e.mu to prevent mutex inversion.
type txnSQLBackend struct {
	eng *Engine
	txn *transaction.Txn
}

func (b *txnSQLBackend) DatabaseExists(db string) bool {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.store.DatabaseExists(db)
}

func (b *txnSQLBackend) CreateDatabase(string) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL CREATE DATABASE is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) DropDatabase(string) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL DROP DATABASE is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) ListDatabases() ([]string, error) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	dbs, err := b.eng.store.ListDatabases()
	if err != nil {
		return nil, err
	}
	out := make([]string, len(dbs))
	for i, d := range dbs {
		out[i] = d.Name
	}
	return out, nil
}

func (b *txnSQLBackend) CreateSQLTable(string, schema.TableSchema) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL CREATE TABLE is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) DropTable(string, string) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL DROP TABLE is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) ListTables(db string) ([]string, error) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	tbls, err := b.eng.store.ListTables(db)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(tbls))
	for i, t := range tbls {
		out[i] = t.Name
	}
	return out, nil
}

func (b *txnSQLBackend) GetTableSchema(db, table string) (schema.TableSchema, bool) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.store.GetTableSchema(db, table)
}

func (b *txnSQLBackend) CreateIndex(string, schema.IndexDef) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL CREATE INDEX is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) DropIndex(string, string, string) error {
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, "DDL DROP INDEX is not allowed inside a transaction", sonaerr.ErrInvalidInput)
}

func (b *txnSQLBackend) ListIndexes(db, table string) ([]schema.IndexDef, error) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.idxMgr.ListIndexes(db, table), nil
}

func (b *txnSQLBackend) FindIndexForColumn(db, table, col string) (schema.IndexDef, bool) {
	// Fall back to transactional ScanTableRows if this txn has staged mutations on the table
	// so uncommitted writes/deletes remain 100% consistent with SELECT/UPDATE/DELETE.
	if len(b.txn.StagedForTable(db, table)) > 0 {
		return schema.IndexDef{}, false
	}
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.idxMgr.FindIndexForColumn(db, table, col)
}

func (b *txnSQLBackend) IndexSearchExact(db, table, idxName string, val schema.Value) ([]string, error) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.idxMgr.SearchExact(db, table, idxName, val)
}

func (b *txnSQLBackend) IndexSearchRange(db, table, idxName string, low *schema.Value, lowInc bool, high *schema.Value, highInc bool) ([]string, error) {
	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	return b.eng.idxMgr.SearchRange(db, table, idxName, low, lowInc, high, highInc)
}

func (b *txnSQLBackend) ScanTableRows(db, table string) ([]query.RowEntry, error) {
	b.eng.mu.RLock()
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		b.eng.mu.RUnlock()
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	recs, err := b.eng.store.ScanRecords(db, table)
	b.eng.mu.RUnlock()
	if err != nil {
		return nil, err
	}

	byKey := make(map[string]schema.Row, len(recs))
	order := make([]string, 0, len(recs))
	for _, r := range recs {
		if err := b.eng.txnMgr.AcquireRead(b.txn, db, table, r.Key); err != nil {
			return nil, err
		}
		row, err := schema.DecodeRow(ts, r.Value)
		if err != nil {
			return nil, err
		}
		byKey[r.Key] = row
		order = append(order, r.Key)
	}

	// Overlay transaction-local staged writes/deletes.
	for _, op := range b.txn.StagedForTable(db, table) {
		switch op.Kind {
		case transaction.OpPut:
			if _, exists := byKey[op.Key]; !exists {
				order = append(order, op.Key)
			}
			byKey[op.Key] = op.Row
		case transaction.OpDelete:
			delete(byKey, op.Key)
		}
	}

	out := make([]query.RowEntry, 0, len(byKey))
	for _, k := range order {
		if row, ok := byKey[k]; ok {
			out = append(out, query.RowEntry{RecordKey: k, Row: row})
		}
	}
	return out, nil
}

func (b *txnSQLBackend) GetRowByKey(db, table, recordKey string) (schema.Row, bool, error) {
	if err := b.eng.txnMgr.AcquireRead(b.txn, db, table, recordKey); err != nil {
		return nil, false, err
	}
	if staged, ok := b.txn.LookupStaged(db, table, recordKey); ok {
		if staged.Kind == transaction.OpDelete {
			return nil, false, nil
		}
		return staged.Row, true, nil
	}

	b.eng.mu.RLock()
	defer b.eng.mu.RUnlock()
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		return nil, false, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	rec, err := b.eng.store.GetRecord(db, table, recordKey)
	if err != nil {
		if sonaerr.Is(err, sonaerr.ErrKeyNotFound) {
			return nil, false, nil
		}
		return nil, false, err
	}
	row, err := schema.DecodeRow(ts, rec.Value)
	if err != nil {
		return nil, false, err
	}
	return row, true, nil
}

func (b *txnSQLBackend) InsertRow(db, table, recordKey string, row schema.Row) error {
	if err := b.eng.txnMgr.AcquireWrite(b.txn, db, table, recordKey); err != nil {
		return err
	}

	if staged, ok := b.txn.LookupStaged(db, table, recordKey); ok && staged.Kind == transaction.OpPut {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("duplicate primary key %q in %s.%s", recordKey, db, table), sonaerr.ErrKeyExists)
	}

	b.eng.mu.RLock()
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		b.eng.mu.RUnlock()
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	exists, err := b.eng.store.HasKey(db, table, recordKey)
	b.eng.mu.RUnlock()
	if err != nil {
		return err
	}
	if exists {
		// Allow re-inserting a key deleted earlier within the same transaction.
		if staged, ok := b.txn.LookupStaged(db, table, recordKey); !ok || staged.Kind != transaction.OpDelete {
			return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("duplicate primary key %q in %s.%s", recordKey, db, table), sonaerr.ErrKeyExists)
		}
	}

	encoded, err := schema.EncodeRow(ts, row)
	if err != nil {
		return err
	}
	return b.txn.StagePut(db, table, recordKey, encoded, row, true)
}

func (b *txnSQLBackend) UpdateRow(db, table, recordKey string, oldRow, newRow schema.Row) error {
	if err := b.eng.txnMgr.AcquireWrite(b.txn, db, table, recordKey); err != nil {
		return err
	}

	b.eng.mu.RLock()
	ts, ok := b.eng.store.GetTableSchema(db, table)
	b.eng.mu.RUnlock()
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	encoded, err := schema.EncodeRow(ts, newRow)
	if err != nil {
		return err
	}
	return b.txn.StagePut(db, table, recordKey, encoded, newRow, true)
}

func (b *txnSQLBackend) DeleteRow(db, table, recordKey string, oldRow schema.Row) error {
	if err := b.eng.txnMgr.AcquireWrite(b.txn, db, table, recordKey); err != nil {
		return err
	}
	return b.txn.StageDelete(db, table, recordKey, oldRow)
}

func (b *txnSQLBackend) NextRowKey(db, table string) string {
	seq := b.eng.rowSeq.Add(1)
	return fmt.Sprintf("_row:%d", seq)
}
