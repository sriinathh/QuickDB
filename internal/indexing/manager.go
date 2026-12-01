package indexing

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

const (
	indexFileMagic   = "SIDX0001"
	indexFileVersion = uint32(1)
	// 8B magic + 4B version + 4B order + 8B tableMaxLSN + 8B count
	indexHeaderSize = 32
)

// RowRecord pairs a storage record key with its decoded SQL row for index building.
type RowRecord struct {
	RecordKey string
	Row       schema.Row
}

type tableIndex struct {
	def  schema.IndexDef
	tree *BPlusTree
}

// Manager manages B+ Tree indexes across databases and tables with binary disk persistence.
type Manager struct {
	mu          sync.RWMutex
	dataDir     string
	syncOnWrite bool
	order       int
	// db -> table -> indexName -> *tableIndex
	indexes map[string]map[string]map[string]*tableIndex
}

// NewManager creates an index Manager rooted at dataDir.
func NewManager(dataDir string, syncOnWrite bool) *Manager {
	return &Manager{
		dataDir:     dataDir,
		syncOnWrite: syncOnWrite,
		order:       DefaultBPlusOrder,
		indexes:     make(map[string]map[string]map[string]*tableIndex),
	}
}

// LoadTableIndexes loads persisted index definitions and B+ Tree snapshots for a table,
// rebuilding any missing or stale .idx file from the table's rows.
func (m *Manager) LoadTableIndexes(
	dbName, tableName string,
	tableMaxLSN uint64,
	loadRows func() ([]RowRecord, error),
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	defsPath := m.defsPath(dbName, tableName)
	raw, err := os.ReadFile(defsPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to read table index definitions", err)
	}

	var defs []schema.IndexDef
	if err := json.Unmarshal(raw, &defs); err != nil {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted index definitions file", err)
	}

	tblMap := m.ensureTableMapLocked(dbName, tableName)
	var rowsCache []RowRecord
	rowsLoaded := false

	for _, def := range defs {
		idxPath := m.indexFilePath(dbName, tableName, def.Name)
		tree, fileLSN, ok := loadTreeFile(idxPath)
		if !ok || fileLSN < tableMaxLSN {
			if !rowsLoaded {
				rowsCache, err = loadRows()
				if err != nil {
					return err
				}
				rowsLoaded = true
			}
			tree = NewBPlusTree(m.order)
			for _, rr := range rowsCache {
				val, has := rr.Row[def.Column]
				if !has {
					val = schema.NullValue()
				}
				tree.Insert(Entry{Key: val, RecordKey: rr.RecordKey})
			}
			if err := saveTreeFile(idxPath, tree, tableMaxLSN, m.syncOnWrite); err != nil {
				return err
			}
		}
		tblMap[def.Name] = &tableIndex{def: def, tree: tree}
	}
	return nil
}

// CreateIndex registers a new index on a table column, validates uniqueness across existing rows,
// populates the B+ Tree, and persists both definition and .idx snapshot.
func (m *Manager) CreateIndex(
	dbName, tableName string,
	def schema.IndexDef,
	tableMaxLSN uint64,
	rows []RowRecord,
) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tblMap := m.ensureTableMapLocked(dbName, tableName)
	if _, exists := tblMap[def.Name]; exists {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("index %q already exists on %s.%s", def.Name, dbName, tableName), sonaerr.ErrAlreadyExists)
	}

	tree := NewBPlusTree(m.order)
	for _, rr := range rows {
		val, ok := rr.Row[def.Column]
		if !ok {
			val = schema.NullValue()
		}
		if def.Unique && !val.IsNull() && tree.HasValue(val) {
			return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("cannot create unique index %q: duplicate value %q", def.Name, val.String()), sonaerr.ErrAlreadyExists)
		}
		tree.Insert(Entry{Key: val, RecordKey: rr.RecordKey})
	}

	tblMap[def.Name] = &tableIndex{def: def, tree: tree}
	if err := m.saveDefsLocked(dbName, tableName); err != nil {
		delete(tblMap, def.Name)
		return err
	}
	if err := saveTreeFile(m.indexFilePath(dbName, tableName, def.Name), tree, tableMaxLSN, m.syncOnWrite); err != nil {
		return err
	}
	return nil
}

// DropIndex deletes an index from memory and disk.
func (m *Manager) DropIndex(dbName, tableName, indexName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	if tblMap == nil {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("index %q not found", indexName), sonaerr.ErrNotFound)
	}
	ti, exists := tblMap[indexName]
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("index %q not found on %s.%s", indexName, dbName, tableName), sonaerr.ErrNotFound)
	}
	if ti.def.Primary {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "cannot drop primary key index directly", sonaerr.ErrInvalidInput)
	}

	delete(tblMap, indexName)
	if err := os.Remove(m.indexFilePath(dbName, tableName, indexName)); err != nil && !os.IsNotExist(err) {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to remove index file", err)
	}
	return m.saveDefsLocked(dbName, tableName)
}

// DropTableIndexes removes all in-memory and on-disk indexes associated with a table.
func (m *Manager) DropTableIndexes(dbName, tableName string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if dbMap, ok := m.indexes[dbName]; ok {
		if tblMap, ok := dbMap[tableName]; ok {
			for idxName := range tblMap {
				_ = os.Remove(m.indexFilePath(dbName, tableName, idxName))
			}
			delete(dbMap, tableName)
		}
	}
	_ = os.Remove(m.defsPath(dbName, tableName))
}

// DropDatabaseIndexes drops all cached indexes for a database.
func (m *Manager) DropDatabaseIndexes(dbName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.indexes, dbName)
}

// ListIndexes returns all index definitions on a table sorted by name.
func (m *Manager) ListIndexes(dbName, tableName string) []schema.IndexDef {
	m.mu.RLock()
	defer m.mu.RUnlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	out := make([]schema.IndexDef, 0, len(tblMap))
	for _, ti := range tblMap {
		out = append(out, ti.def)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FindIndexForColumn selects the best index on colName (preferring primary/unique over secondary).
func (m *Manager) FindIndexForColumn(dbName, tableName, colName string) (schema.IndexDef, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	var best *tableIndex
	for _, ti := range tblMap {
		if ti.def.Column != colName {
			continue
		}
		if best == nil || (ti.def.Primary && !best.def.Primary) || (ti.def.Unique && !best.def.Unique && !best.def.Primary) {
			best = ti
		}
	}
	if best == nil {
		return schema.IndexDef{}, false
	}
	return best.def, true
}

// ValidateAndInsert checks unique constraints across all table indexes and inserts the row's keys.
func (m *Manager) ValidateAndInsert(dbName, tableName, recordKey string, row schema.Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	if len(tblMap) == 0 {
		return nil
	}

	// Validate unique constraints first so partial mutations never occur.
	for _, ti := range tblMap {
		if !ti.def.Unique {
			continue
		}
		val, ok := row[ti.def.Column]
		if !ok {
			val = schema.NullValue()
		}
		if !val.IsNull() && ti.tree.HasValue(val) {
			return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("unique constraint violation on index %q (%s=%s)", ti.def.Name, ti.def.Column, val.String()), sonaerr.ErrAlreadyExists)
		}
	}

	for _, ti := range tblMap {
		val, ok := row[ti.def.Column]
		if !ok {
			val = schema.NullValue()
		}
		ti.tree.Insert(Entry{Key: val, RecordKey: recordKey})
	}
	return nil
}

// ValidateAndUpdate updates all affected index entries atomically with respect to unique constraints.
func (m *Manager) ValidateAndUpdate(dbName, tableName, recordKey string, oldRow, newRow schema.Row) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	if len(tblMap) == 0 {
		return nil
	}

	for _, ti := range tblMap {
		if !ti.def.Unique {
			continue
		}
		oldVal := rowVal(oldRow, ti.def.Column)
		newVal := rowVal(newRow, ti.def.Column)
		if schema.CompareValues(oldVal, newVal) == 0 {
			continue
		}
		if !newVal.IsNull() && ti.tree.HasValue(newVal) {
			return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("unique constraint violation on index %q (%s=%s)", ti.def.Name, ti.def.Column, newVal.String()), sonaerr.ErrAlreadyExists)
		}
	}

	for _, ti := range tblMap {
		oldVal := rowVal(oldRow, ti.def.Column)
		newVal := rowVal(newRow, ti.def.Column)
		if schema.CompareValues(oldVal, newVal) == 0 {
			continue
		}
		ti.tree.Delete(Entry{Key: oldVal, RecordKey: recordKey})
		ti.tree.Insert(Entry{Key: newVal, RecordKey: recordKey})
	}
	return nil
}

// DeleteRow removes a row's entries from every B+ Tree index on the table.
func (m *Manager) DeleteRow(dbName, tableName, recordKey string, oldRow schema.Row) {
	m.mu.Lock()
	defer m.mu.Unlock()

	tblMap := m.getTableMapLocked(dbName, tableName)
	for _, ti := range tblMap {
		oldVal := rowVal(oldRow, ti.def.Column)
		ti.tree.Delete(Entry{Key: oldVal, RecordKey: recordKey})
	}
}

// SearchExact returns matching record keys for col = val using the named B+ Tree index.
func (m *Manager) SearchExact(dbName, tableName, indexName string, val schema.Value) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ti, err := m.getIndexLocked(dbName, tableName, indexName)
	if err != nil {
		return nil, err
	}
	return ti.tree.SearchExact(val), nil
}

// SearchRange returns matching record keys for bounded range scans using the named B+ Tree index.
func (m *Manager) SearchRange(dbName, tableName, indexName string, low *schema.Value, lowInc bool, high *schema.Value, highInc bool) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	ti, err := m.getIndexLocked(dbName, tableName, indexName)
	if err != nil {
		return nil, err
	}
	return ti.tree.SearchRange(low, lowInc, high, highInc), nil
}

// PersistAll flushes all in-memory B+ Tree snapshots to their .idx files on disk.
func (m *Manager) PersistAll(tableLSNLookup func(db, table string) uint64) error {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for dbName, dbMap := range m.indexes {
		for tblName, tblMap := range dbMap {
			lsn := uint64(0)
			if tableLSNLookup != nil {
				lsn = tableLSNLookup(dbName, tblName)
			}
			for idxName, ti := range tblMap {
				if err := saveTreeFile(m.indexFilePath(dbName, tblName, idxName), ti.tree, lsn, m.syncOnWrite); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func rowVal(r schema.Row, col string) schema.Value {
	if r == nil {
		return schema.NullValue()
	}
	if v, ok := r[col]; ok {
		return v
	}
	return schema.NullValue()
}

func (m *Manager) ensureTableMapLocked(dbName, tableName string) map[string]*tableIndex {
	dbMap, ok := m.indexes[dbName]
	if !ok {
		dbMap = make(map[string]map[string]*tableIndex)
		m.indexes[dbName] = dbMap
	}
	tblMap, ok := dbMap[tableName]
	if !ok {
		tblMap = make(map[string]*tableIndex)
		dbMap[tableName] = tblMap
	}
	return tblMap
}

func (m *Manager) getTableMapLocked(dbName, tableName string) map[string]*tableIndex {
	dbMap, ok := m.indexes[dbName]
	if !ok {
		return nil
	}
	return dbMap[tableName]
}

func (m *Manager) getIndexLocked(dbName, tableName, indexName string) (*tableIndex, error) {
	tblMap := m.getTableMapLocked(dbName, tableName)
	if tblMap == nil {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("index %q not found", indexName), sonaerr.ErrNotFound)
	}
	ti, ok := tblMap[indexName]
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("index %q not found", indexName), sonaerr.ErrNotFound)
	}
	return ti, nil
}

func (m *Manager) defsPath(dbName, tableName string) string {
	return filepath.Join(m.dataDir, "databases", dbName, tableName+".indexes.json")
}

func (m *Manager) indexFilePath(dbName, tableName, indexName string) string {
	return filepath.Join(m.dataDir, "databases", dbName, fmt.Sprintf("%s.%s.idx", tableName, indexName))
}

func (m *Manager) saveDefsLocked(dbName, tableName string) error {
	tblMap := m.getTableMapLocked(dbName, tableName)
	defs := make([]schema.IndexDef, 0, len(tblMap))
	for _, ti := range tblMap {
		defs = append(defs, ti.def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })

	data, err := json.MarshalIndent(defs, "", "  ")
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to marshal index definitions", err)
	}
	defsPath := m.defsPath(dbName, tableName)
	tmp := defsPath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write index definitions", err)
	}
	if err := os.Rename(tmp, defsPath); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to replace index definitions", err)
	}
	return nil
}

func saveTreeFile(path string, tree *BPlusTree, tableMaxLSN uint64, syncFile bool) error {
	entries := tree.AllEntries()

	var buf bytes.Buffer
	var hdr [indexHeaderSize]byte
	copy(hdr[0:8], indexFileMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], indexFileVersion)
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(tree.Order()))
	binary.LittleEndian.PutUint64(hdr[16:24], tableMaxLSN)
	binary.LittleEndian.PutUint64(hdr[24:32], uint64(len(entries)))
	buf.Write(hdr[:])

	var lenBuf [4]byte
	for _, e := range entries {
		keyJSON, err := json.Marshal(e.Key)
		if err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to encode index key", err)
		}
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(keyJSON)))
		buf.Write(lenBuf[:])
		buf.Write(keyJSON)

		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(e.RecordKey)))
		buf.Write(lenBuf[:])
		buf.WriteString(e.RecordKey)
	}

	checksum := crc32.ChecksumIEEE(buf.Bytes())
	var crcBuf [4]byte
	binary.LittleEndian.PutUint32(crcBuf[:], checksum)
	buf.Write(crcBuf[:])

	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create temp index file", err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write index snapshot", err)
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync index snapshot", err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close index snapshot", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to swap index snapshot", err)
	}
	return nil
}

func loadTreeFile(path string) (*BPlusTree, uint64, bool) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < indexHeaderSize+4 {
		return nil, 0, false
	}

	body := raw[:len(raw)-4]
	expectedCRC := binary.LittleEndian.Uint32(raw[len(raw)-4:])
	if crc32.ChecksumIEEE(body) != expectedCRC {
		return nil, 0, false
	}
	if string(body[0:8]) != indexFileMagic {
		return nil, 0, false
	}
	if binary.LittleEndian.Uint32(body[8:12]) != indexFileVersion {
		return nil, 0, false
	}

	order := int(binary.LittleEndian.Uint32(body[12:16]))
	tableMaxLSN := binary.LittleEndian.Uint64(body[16:24])
	count := binary.LittleEndian.Uint64(body[24:32])

	tree := NewBPlusTree(order)
	pos := indexHeaderSize
	for i := uint64(0); i < count; i++ {
		if pos+4 > len(body) {
			return nil, 0, false
		}
		kLen := int(binary.LittleEndian.Uint32(body[pos : pos+4]))
		pos += 4
		if pos+kLen+4 > len(body) {
			return nil, 0, false
		}
		var keyVal schema.Value
		if err := json.Unmarshal(body[pos:pos+kLen], &keyVal); err != nil {
			return nil, 0, false
		}
		pos += kLen

		rkLen := int(binary.LittleEndian.Uint32(body[pos : pos+4]))
		pos += 4
		if pos+rkLen > len(body) {
			return nil, 0, false
		}
		rk := string(body[pos : pos+rkLen])
		pos += rkLen

		tree.Insert(Entry{Key: keyVal, RecordKey: rk})
	}
	return tree, tableMaxLSN, true
}
