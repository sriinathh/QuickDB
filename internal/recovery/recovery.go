package recovery

import (
	"encoding/json"
	"time"

	"github.com/quickdb/quick-db/internal/schema"
	"github.com/quickdb/quick-db/internal/storage"
	"github.com/quickdb/quick-db/internal/wal"
)

// Stats summarizes the actions taken during crash recovery.
type Stats struct {
	WALEntriesScanned int
	EntriesReplayed   int
	EntriesSkipped    int
	HighestLSN        uint64
	PendingIndexOps   []wal.Entry `json:"-"`
}

// Recover replays any WAL entries that were logged but not yet persisted to table/catalog storage.
func Recover(store *storage.Manager, w *wal.WAL) (Stats, error) {
	entries, err := w.ReadAll()
	if err != nil {
		return Stats{}, err
	}

	stats := Stats{
		WALEntriesScanned: len(entries),
		HighestLSN:        maxUint64(store.MaxDataLSN(), store.MaxDDLLSN(), w.LastLSN()),
	}

	// Analysis pass: identify committed transactions so uncommitted WAL records are never replayed.
	committedTxns := make(map[uint64]bool)
	for _, entry := range entries {
		if entry.LSN > stats.HighestLSN {
			stats.HighestLSN = entry.LSN
		}
		if entry.Op == wal.OpTxnCommit && entry.TxnID != 0 {
			committedTxns[entry.TxnID] = true
		}
	}

	for _, entry := range entries {
		if entry.Op == wal.OpTxnBegin || entry.Op == wal.OpTxnCommit || entry.Op == wal.OpTxnAbort {
			stats.EntriesSkipped++
			continue
		}
		if entry.TxnID != 0 && !committedTxns[entry.TxnID] {
			stats.EntriesSkipped++
			continue
		}

		switch entry.Op {
		case wal.OpCreateDatabase:
			if entry.LSN <= store.MaxDDLLSN() || store.DatabaseExists(entry.Database) {
				stats.EntriesSkipped++
				continue
			}
			if err := store.CreateDatabase(entry.Database, entry.LSN); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpDropDatabase:
			if entry.LSN <= store.MaxDDLLSN() || !store.DatabaseExists(entry.Database) {
				stats.EntriesSkipped++
				continue
			}
			if err := store.DropDatabase(entry.Database, entry.LSN); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpCreateTable:
			if entry.LSN <= store.MaxDDLLSN() || store.TableExists(entry.Database, entry.Table) {
				stats.EntriesSkipped++
				continue
			}
			var tsPtr *schema.TableSchema
			if len(entry.Value) > 0 {
				var ts schema.TableSchema
				if err := json.Unmarshal(entry.Value, &ts); err != nil {
					return stats, err
				}
				tsPtr = &ts
			}
			if err := store.CreateTableWithSchema(entry.Database, entry.Table, tsPtr, entry.LSN); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpDropTable:
			if entry.LSN <= store.MaxDDLLSN() || !store.TableExists(entry.Database, entry.Table) {
				stats.EntriesSkipped++
				continue
			}
			if err := store.DropTable(entry.Database, entry.Table, entry.LSN); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpCreateIndex, wal.OpDropIndex:
			if entry.LSN <= store.MaxDDLLSN() {
				stats.EntriesSkipped++
				continue
			}
			stats.PendingIndexOps = append(stats.PendingIndexOps, entry)

		case wal.OpPut:
			createLSN, tableMaxLSN, exists := store.TableLSNBounds(entry.Database, entry.Table)
			if !exists || entry.LSN < createLSN || entry.LSN <= tableMaxLSN {
				stats.EntriesSkipped++
				continue
			}
			ts := time.Unix(0, entry.Timestamp).UTC()
			if err := store.PutRecord(entry.Database, entry.Table, entry.Key, entry.Value, entry.LSN, ts); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpDelete:
			createLSN, tableMaxLSN, exists := store.TableLSNBounds(entry.Database, entry.Table)
			if !exists || entry.LSN < createLSN || entry.LSN <= tableMaxLSN {
				stats.EntriesSkipped++
				continue
			}
			hasKey, err := store.HasKey(entry.Database, entry.Table, entry.Key)
			if err != nil {
				return stats, err
			}
			if !hasKey {
				stats.EntriesSkipped++
				continue
			}
			ts := time.Unix(0, entry.Timestamp).UTC()
			if err := store.DeleteRecord(entry.Database, entry.Table, entry.Key, entry.LSN, ts); err != nil {
				return stats, err
			}
			stats.EntriesReplayed++

		case wal.OpCheckpoint:
			stats.EntriesSkipped++
		}
	}

	w.SetMinLSN(stats.HighestLSN)
	return stats, nil
}

// Checkpoint flushes all storage files to disk, appends a checkpoint marker, and truncates the WAL.
func Checkpoint(store *storage.Manager, w *wal.WAL) (uint64, error) {
	if err := store.SyncAll(); err != nil {
		return 0, err
	}
	lsn, err := w.Append(wal.Entry{Op: wal.OpCheckpoint})
	if err != nil {
		return 0, err
	}
	if err := w.Reset(lsn); err != nil {
		return 0, err
	}
	return lsn, nil
}

func maxUint64(values ...uint64) uint64 {
	var m uint64
	for _, v := range values {
		if v > m {
			m = v
		}
	}
	return m
}
