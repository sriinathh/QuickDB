package engine

import (
	"encoding/json"
	"time"

	"github.com/sonadb/sona-db/internal/schema"
	"github.com/sonadb/sona-db/internal/wal"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// WALEntriesSince returns committed WAL entries with LSN strictly greater than sinceLSN,
// along with the engine's current LastLSN.
func (e *Engine) WALEntriesSince(sinceLSN uint64) ([]wal.Entry, uint64, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return nil, 0, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	all, err := e.wal.ReadAll()
	if err != nil {
		return nil, 0, err
	}

	out := make([]wal.Entry, 0)
	for _, entry := range all {
		if entry.LSN <= sinceLSN || entry.Op == wal.OpCheckpoint {
			continue
		}
		out = append(out, entry)
	}
	return out, e.wal.LastLSN(), nil
}

// ApplyReplicatedWAL applies a sequential slice of WAL entries streamed from a primary node
// to this replica's WAL, persistent storage, and B+ Tree indexes.
func (e *Engine) ApplyReplicatedWAL(entries []wal.Entry) (uint64, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return 0, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if e.pendingRepTxns == nil {
		e.pendingRepTxns = make(map[uint64][]wal.Entry)
	}

	appliedLSN := e.wal.LastLSN()
	for _, entry := range entries {
		if entry.LSN <= appliedLSN {
			continue
		}

		// Record replicated WAL entry locally so crash recovery and post-promotion WAL streaming stay intact.
		if _, err := e.wal.Append(entry); err != nil {
			return appliedLSN, err
		}

		switch entry.Op {
		case wal.OpTxnBegin:
			e.pendingRepTxns[entry.TxnID] = e.pendingRepTxns[entry.TxnID][:0]

		case wal.OpTxnAbort:
			delete(e.pendingRepTxns, entry.TxnID)

		case wal.OpTxnCommit:
			buffered := e.pendingRepTxns[entry.TxnID]
			delete(e.pendingRepTxns, entry.TxnID)
			for _, op := range buffered {
				if err := e.applySingleReplicatedOpLocked(op); err != nil {
					return appliedLSN, err
				}
			}

		case wal.OpCheckpoint:
			// No storage mutation required.

		default:
			if entry.TxnID != 0 {
				e.pendingRepTxns[entry.TxnID] = append(e.pendingRepTxns[entry.TxnID], entry)
			} else {
				if err := e.applySingleReplicatedOpLocked(entry); err != nil {
					return appliedLSN, err
				}
			}
		}

		if entry.LSN > appliedLSN {
			appliedLSN = entry.LSN
		}
		e.bumpRowSeq(entry.LSN)
	}
	return appliedLSN, nil
}

func (e *Engine) applySingleReplicatedOpLocked(entry wal.Entry) error {
	tsTime := time.Unix(0, entry.Timestamp).UTC()
	if entry.Timestamp == 0 {
		tsTime = time.Now().UTC()
	}

	switch entry.Op {
	case wal.OpCreateDatabase:
		if e.store.DatabaseExists(entry.Database) {
			return nil
		}
		return e.store.CreateDatabase(entry.Database, entry.LSN)

	case wal.OpDropDatabase:
		if !e.store.DatabaseExists(entry.Database) {
			return nil
		}
		if tbls, err := e.store.ListTables(entry.Database); err == nil {
			for _, tbl := range tbls {
				e.idxMgr.DropTableIndexes(entry.Database, tbl.Name)
			}
		}
		return e.store.DropDatabase(entry.Database, entry.LSN)

	case wal.OpCreateTable:
		if e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		var tsPtr *schema.TableSchema
		if len(entry.Value) > 0 {
			var ts schema.TableSchema
			if err := json.Unmarshal(entry.Value, &ts); err != nil {
				return err
			}
			tsPtr = &ts
		}
		return e.store.CreateTableWithSchema(entry.Database, entry.Table, tsPtr, entry.LSN)

	case wal.OpDropTable:
		if !e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		if err := e.store.DropTable(entry.Database, entry.Table, entry.LSN); err != nil {
			return err
		}
		e.idxMgr.DropTableIndexes(entry.Database, entry.Table)
		return nil

	case wal.OpCreateIndex:
		if !e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		var def schema.IndexDef
		if err := json.Unmarshal(entry.Value, &def); err != nil {
			return err
		}
		for _, idx := range e.idxMgr.ListIndexes(entry.Database, entry.Table) {
			if idx.Name == def.Name {
				return nil
			}
		}
		return e.applyCreateIndexLocked(entry.Database, def, entry.LSN)

	case wal.OpDropIndex:
		if !e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		_ = e.idxMgr.DropIndex(entry.Database, entry.Table, entry.Key)
		return e.store.RecordDDLLSN(entry.LSN)

	case wal.OpPut:
		if !e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		ts, hasSchema := e.store.GetTableSchema(entry.Database, entry.Table)
		var oldRow schema.Row
		hadOld := false
		if hasSchema {
			if oldRec, err := e.store.GetRecord(entry.Database, entry.Table, entry.Key); err == nil {
				if decoded, decErr := schema.DecodeRow(ts, oldRec.Value); decErr == nil {
					oldRow = decoded
					hadOld = true
				}
			}
		}

		if err := e.store.PutRecord(entry.Database, entry.Table, entry.Key, entry.Value, entry.LSN, tsTime); err != nil {
			return err
		}
		if hasSchema {
			newRow, err := schema.DecodeRow(ts, entry.Value)
			if err != nil {
				return err
			}
			if hadOld {
				if err := e.idxMgr.ValidateAndUpdate(entry.Database, entry.Table, entry.Key, oldRow, newRow); err != nil {
					return err
				}
			} else {
				if err := e.idxMgr.ValidateAndInsert(entry.Database, entry.Table, entry.Key, newRow); err != nil {
					return err
				}
			}
		}
		return nil

	case wal.OpDelete:
		if !e.store.TableExists(entry.Database, entry.Table) {
			return nil
		}
		hasKey, err := e.store.HasKey(entry.Database, entry.Table, entry.Key)
		if err != nil || !hasKey {
			return err
		}
		ts, hasSchema := e.store.GetTableSchema(entry.Database, entry.Table)
		var oldRow schema.Row
		hadOld := false
		if hasSchema {
			if oldRec, err := e.store.GetRecord(entry.Database, entry.Table, entry.Key); err == nil {
				if decoded, decErr := schema.DecodeRow(ts, oldRec.Value); decErr == nil {
					oldRow = decoded
					hadOld = true
				}
			}
		}
		if err := e.store.DeleteRecord(entry.Database, entry.Table, entry.Key, entry.LSN, tsTime); err != nil {
			return err
		}
		if hasSchema && hadOld {
			e.idxMgr.DeleteRow(entry.Database, entry.Table, entry.Key, oldRow)
		}
		return nil
	}
	return nil
}

func (e *Engine) bumpRowSeq(lsn uint64) {
	for {
		cur := e.rowSeq.Load()
		if lsn < cur {
			return
		}
		if e.rowSeq.CompareAndSwap(cur, lsn+1) {
			return
		}
	}
}
