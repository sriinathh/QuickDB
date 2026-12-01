package storage

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sonadb/sona-db/internal/buffer"
	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

const (
	dataFileMagic   = "SONADB01"
	dataFileVersion = uint32(1)
	// dataHeaderSize: 8B magic + 4B version + 4B reserved + 8B createLSN
	dataHeaderSize = 24

	// recordHeaderSize: 4B CRC + 1B flags + 8B LSN + 8B Timestamp + 4B KeyLen + 4B ValLen
	recordHeaderSize = 29

	catalogMagic      = "SCAT"
	catalogVersion    = uint32(1)
	catalogHeaderSize = 16 // 4B magic + 4B version + 8B maxDDLLSN

	dbMetaMagic   = "SDBM"
	dbMetaVersion = uint32(1)
	dbMetaSize    = 16 // 4B magic + 4B version + 8B createdAtUnixNano

	flagActive       uint8 = 1
	flagTombstone    uint8 = 2
	flagEncryptedBit uint8 = 0x80
)

// ValueCipher encrypts and decrypts record values stored on disk.
type ValueCipher interface {
	Encrypt(plaintext []byte) ([]byte, error)
	Decrypt(payload []byte) ([]byte, error)
}

// Record represents a materialized key-value record returned by storage.
type Record struct {
	Key       string
	Value     []byte
	LSN       uint64
	UpdatedAt time.Time
}

// DatabaseInfo summarizes a database stored on disk.
type DatabaseInfo struct {
	Name      string
	Tables    int
	CreatedAt time.Time
}

// TableInfo summarizes a table stored on disk.
type TableInfo struct {
	Database    string
	Name        string
	RecordCount int
	CreateLSN   uint64
	MaxLSN      uint64
}

// IntegrityReport summarizes a full disk scan of all table data files.
type IntegrityReport struct {
	Valid          bool
	FilesChecked   int
	RecordsChecked int
	Errors         []string
}

// TableStorageInfo describes exact disk bytes consumed by a table and its index files.
type TableStorageInfo struct {
	Name        string
	RecordCount int
	DataBytes   int64
	IndexBytes  int64
	TotalBytes  int64
}

// DatabaseStorageInfo aggregates disk usage for a database.
type DatabaseStorageInfo struct {
	Name       string
	DataBytes  int64
	IndexBytes int64
	TotalBytes int64
	Tables     []TableStorageInfo
}

// StorageUsageReport summarizes actual on-disk bytes across WAL, catalog, and databases.
type StorageUsageReport struct {
	TotalBytes int64
	WALBytes   int64
	DataBytes  int64
	IndexBytes int64
	Databases  []DatabaseStorageInfo
}

type recordIndex struct {
	offset    int64
	size      uint32
	lsn       uint64
	updatedAt time.Time
}

type tableStore struct {
	name      string
	path      string
	file      *os.File
	createLSN uint64
	maxLSN    uint64
	endOffset int64
	index     map[string]recordIndex
	schema    *schema.TableSchema
}

type dbStore struct {
	name      string
	dir       string
	createdAt time.Time
	tables    map[string]*tableStore
}

// Manager manages persistent databases, tables, binary record files, and the buffer pool.
type Manager struct {
	mu          sync.RWMutex
	dataDir     string
	syncOnWrite bool
	pool        *buffer.Pool
	cipher      ValueCipher
	catalogPath string
	maxDDLLSN   uint64
	maxDataLSN  uint64
	databases   map[string]*dbStore
	closed      bool
}

// Open initializes the storage Manager under dataDir and loads all persisted databases and tables.
func Open(dataDir string, syncOnWrite bool, pool *buffer.Pool) (*Manager, error) {
	return OpenWithCipher(dataDir, syncOnWrite, pool, nil)
}

// OpenWithCipher initializes the storage Manager with an optional at-rest ValueCipher.
func OpenWithCipher(dataDir string, syncOnWrite bool, pool *buffer.Pool, cipher ValueCipher) (*Manager, error) {
	if strings.TrimSpace(dataDir) == "" {
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "data directory is required", sonaerr.ErrInvalidInput)
	}
	if pool == nil {
		pool = buffer.NewPool(0)
	}

	dbRoot := filepath.Join(dataDir, "databases")
	if err := os.MkdirAll(dbRoot, 0o755); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to create databases directory", err)
	}

	m := &Manager{
		dataDir:     dataDir,
		syncOnWrite: syncOnWrite,
		pool:        pool,
		cipher:      cipher,
		catalogPath: filepath.Join(dataDir, "catalog.meta"),
		databases:   make(map[string]*dbStore),
	}

	if err := m.loadCatalog(); err != nil {
		return nil, err
	}
	if err := m.loadAllDatabases(dbRoot); err != nil {
		_ = m.Close()
		return nil, err
	}

	return m, nil
}

// ValidateIdentifier ensures database and table names are safe, portable filesystem identifiers.
func ValidateIdentifier(name string) error {
	if len(name) == 0 || len(name) > 64 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "identifier must be 1 to 64 characters", sonaerr.ErrInvalidInput)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isValid := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '-'
		if !isValid {
			return sonaerr.Wrap(
				sonaerr.CodeInvalidInput,
				fmt.Sprintf("identifier %q contains invalid character %q; allowed: [a-zA-Z0-9_-]", name, c),
				sonaerr.ErrInvalidInput,
			)
		}
	}
	return nil
}

// ValidateKey checks that a record key is non-empty and within supported bounds.
func ValidateKey(key string) error {
	if len(key) == 0 || len(key) > 4096 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "record key must be 1 to 4096 bytes", sonaerr.ErrInvalidInput)
	}
	return nil
}

func (m *Manager) loadCatalog() error {
	data, err := os.ReadFile(m.catalogPath)
	if os.IsNotExist(err) {
		return m.saveCatalog()
	}
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to read catalog metadata", err)
	}
	if len(data) != catalogHeaderSize || string(data[0:4]) != catalogMagic {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted catalog metadata", sonaerr.ErrCorruptedData)
	}
	if ver := binary.LittleEndian.Uint32(data[4:8]); ver != catalogVersion {
		return sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("unsupported catalog version %d", ver), sonaerr.ErrCorruptedData)
	}
	m.maxDDLLSN = binary.LittleEndian.Uint64(data[8:16])
	return nil
}

func (m *Manager) saveCatalog() error {
	var buf [catalogHeaderSize]byte
	copy(buf[0:4], catalogMagic)
	binary.LittleEndian.PutUint32(buf[4:8], catalogVersion)
	binary.LittleEndian.PutUint64(buf[8:16], m.maxDDLLSN)

	tmpPath := m.catalogPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write catalog temp file", err)
	}
	if _, err := f.Write(buf[:]); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write catalog metadata", err)
	}
	if m.syncOnWrite {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync catalog metadata", err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close catalog temp file", err)
	}
	if err := os.Rename(tmpPath, m.catalogPath); err != nil {
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to replace catalog metadata", err)
	}
	return nil
}

func (m *Manager) loadAllDatabases(dbRoot string) error {
	entries, err := os.ReadDir(dbRoot)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to read databases directory", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dbName := entry.Name()
		if err := ValidateIdentifier(dbName); err != nil {
			continue
		}
		dbDir := filepath.Join(dbRoot, dbName)
		metaPath := filepath.Join(dbDir, "db.meta")
		createdAt, err := readDBMeta(metaPath)
		if err != nil {
			return err
		}

		db := &dbStore{
			name:      dbName,
			dir:       dbDir,
			createdAt: createdAt,
			tables:    make(map[string]*tableStore),
		}

		tblEntries, err := os.ReadDir(dbDir)
		if err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to list table files", err)
		}
		for _, te := range tblEntries {
			if te.IsDir() || !strings.HasSuffix(te.Name(), ".sdb") {
				continue
			}
			tblName := strings.TrimSuffix(te.Name(), ".sdb")
			if err := ValidateIdentifier(tblName); err != nil {
				continue
			}
			tblPath := filepath.Join(dbDir, te.Name())
			tbl, err := openAndIndexTable(tblName, tblPath, m.syncOnWrite)
			if err != nil {
				return err
			}
			schemaPath := filepath.Join(dbDir, tblName+".schema.json")
			if ts, err := readTableSchema(schemaPath); err != nil {
				_ = tbl.file.Close()
				return err
			} else if ts != nil {
				tbl.schema = ts
			}
			if tbl.maxLSN > m.maxDataLSN {
				m.maxDataLSN = tbl.maxLSN
			}
			db.tables[tblName] = tbl
		}
		m.databases[dbName] = db
	}
	return nil
}

func writeDBMeta(path string, createdAt time.Time, syncFile bool) error {
	var buf [dbMetaSize]byte
	copy(buf[0:4], dbMetaMagic)
	binary.LittleEndian.PutUint32(buf[4:8], dbMetaVersion)
	binary.LittleEndian.PutUint64(buf[8:16], uint64(createdAt.UTC().UnixNano()))

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create db.meta", err)
	}
	if _, err := f.Write(buf[:]); err != nil {
		_ = f.Close()
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write db.meta", err)
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync db.meta", err)
		}
	}
	return f.Close()
}

func readDBMeta(path string) (time.Time, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		now := time.Now().UTC()
		if err := writeDBMeta(path, now, true); err != nil {
			return time.Time{}, err
		}
		return now, nil
	}
	if err != nil {
		return time.Time{}, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read db.meta", err)
	}
	if len(data) != dbMetaSize || string(data[0:4]) != dbMetaMagic {
		return time.Time{}, sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted db.meta", sonaerr.ErrCorruptedData)
	}
	ns := int64(binary.LittleEndian.Uint64(data[8:16]))
	return time.Unix(0, ns).UTC(), nil
}

func openAndIndexTable(name, path string, syncOnWrite bool) (*tableStore, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to open table data file", err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to stat table data file", err)
	}

	if info.Size() < dataHeaderSize {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("table file %s has truncated header", path), sonaerr.ErrCorruptedData)
	}

	var hdr [dataHeaderSize]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "failed to read table header", sonaerr.ErrCorruptedData)
	}
	if string(hdr[0:8]) != dataFileMagic {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("invalid magic header in %s", path), sonaerr.ErrCorruptedData)
	}
	if ver := binary.LittleEndian.Uint32(hdr[8:12]); ver != dataFileVersion {
		_ = f.Close()
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("unsupported table file version %d", ver), sonaerr.ErrCorruptedData)
	}
	createLSN := binary.LittleEndian.Uint64(hdr[16:24])

	tbl := &tableStore{
		name:      name,
		path:      path,
		file:      f,
		createLSN: createLSN,
		maxLSN:    createLSN,
		endOffset: dataHeaderSize,
		index:     make(map[string]recordIndex),
	}

	offset := int64(dataHeaderSize)
	for {
		rec, flags, frameSize, torn, err := readRecordFrame(f, offset)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		if torn {
			if err := f.Truncate(offset); err != nil {
				_ = f.Close()
				return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to truncate torn table record", err)
			}
			if syncOnWrite {
				_ = f.Sync()
			}
			break
		}
		if rec == nil {
			break
		}

		if rec.LSN > tbl.maxLSN {
			tbl.maxLSN = rec.LSN
		}
		baseFlag := flags &^ flagEncryptedBit
		switch baseFlag {
		case flagActive:
			tbl.index[rec.Key] = recordIndex{
				offset:    offset,
				size:      frameSize,
				lsn:       rec.LSN,
				updatedAt: rec.UpdatedAt,
			}
		case flagTombstone:
			delete(tbl.index, rec.Key)
		default:
			_ = f.Close()
			return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("unknown record flag %d in %s", flags, path), sonaerr.ErrCorruptedData)
		}

		offset += int64(frameSize)
	}
	tbl.endOffset = offset
	return tbl, nil
}

// MaxDDLLSN returns the highest DDL LSN durably persisted in catalog metadata.
func (m *Manager) MaxDDLLSN() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxDDLLSN
}

// MaxDataLSN returns the highest LSN observed across all loaded table files.
func (m *Manager) MaxDataLSN() uint64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.maxDataLSN
}

// TableLSNBounds returns (createLSN, maxLSN, exists) for a table, used by recovery.
func (m *Manager) TableLSNBounds(dbName, tableName string) (uint64, uint64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases[dbName]
	if !ok {
		return 0, 0, false
	}
	tbl, ok := db.tables[tableName]
	if !ok {
		return 0, 0, false
	}
	return tbl.createLSN, tbl.maxLSN, true
}

// RecordDDLLSN advances the persisted catalog DDL watermark.
func (m *Manager) RecordDDLLSN(lsn uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	if lsn > m.maxDDLLSN {
		m.maxDDLLSN = lsn
		return m.saveCatalog()
	}
	return nil
}

// GetTableSchema returns the persisted SQL schema for a table, if it has one.
func (m *Manager) GetTableSchema(dbName, tableName string) (schema.TableSchema, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	db, ok := m.databases[dbName]
	if !ok {
		return schema.TableSchema{}, false
	}
	tbl, ok := db.tables[tableName]
	if !ok || tbl.schema == nil {
		return schema.TableSchema{}, false
	}
	return *tbl.schema, true
}

// DatabaseExists reports whether a database exists in storage.
func (m *Manager) DatabaseExists(name string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.databases[name]
	return ok
}

// TableExists reports whether a table exists inside a database.
func (m *Manager) TableExists(dbName, tableName string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	db, ok := m.databases[dbName]
	if !ok {
		return false
	}
	_, ok = db.tables[tableName]
	return ok
}

// HasKey reports whether an active key exists in a table.
func (m *Manager) HasKey(dbName, tableName, key string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return false, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return false, err
	}
	_, exists := tbl.index[key]
	return exists, nil
}

// CreateDatabase creates a persistent database directory and metadata file.
func (m *Manager) CreateDatabase(name string, lsn uint64) error {
	if err := ValidateIdentifier(name); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	if _, exists := m.databases[name]; exists {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("database %q already exists", name), sonaerr.ErrDatabaseExists)
	}

	dbDir := filepath.Join(m.dataDir, "databases", name)
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create database directory", err)
	}

	now := time.Now().UTC()
	if err := writeDBMeta(filepath.Join(dbDir, "db.meta"), now, m.syncOnWrite); err != nil {
		_ = os.RemoveAll(dbDir)
		return err
	}

	m.databases[name] = &dbStore{
		name:      name,
		dir:       dbDir,
		createdAt: now,
		tables:    make(map[string]*tableStore),
	}
	if lsn > m.maxDDLLSN {
		m.maxDDLLSN = lsn
		if err := m.saveCatalog(); err != nil {
			return err
		}
	}
	return nil
}

// DropDatabase closes all table files inside the database and removes its storage directory.
func (m *Manager) DropDatabase(name string, lsn uint64) error {
	if err := ValidateIdentifier(name); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	db, exists := m.databases[name]
	if !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", name), sonaerr.ErrDatabaseNotFound)
	}

	for _, tbl := range db.tables {
		if tbl.file != nil {
			_ = tbl.file.Close()
		}
	}

	if err := os.RemoveAll(db.dir); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to remove database directory", err)
	}

	delete(m.databases, name)
	m.pool.InvalidatePrefix(buffer.DatabasePrefix(name))

	if lsn > m.maxDDLLSN {
		m.maxDDLLSN = lsn
		if err := m.saveCatalog(); err != nil {
			return err
		}
	}
	return nil
}

// ListDatabases returns metadata for all databases sorted by name.
func (m *Manager) ListDatabases() ([]DatabaseInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}

	out := make([]DatabaseInfo, 0, len(m.databases))
	for _, db := range m.databases {
		out = append(out, DatabaseInfo{
			Name:      db.name,
			Tables:    len(db.tables),
			CreatedAt: db.createdAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// CreateTable creates a new binary .sdb table file inside the given database.
func (m *Manager) CreateTable(dbName, tableName string, lsn uint64) error {
	return m.CreateTableWithSchema(dbName, tableName, nil, lsn)
}

// CreateTableWithSchema creates a new binary .sdb table file and optionally persists its SQL schema.
func (m *Manager) CreateTableWithSchema(dbName, tableName string, ts *schema.TableSchema, lsn uint64) error {
	if err := ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	db, ok := m.databases[dbName]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if _, exists := db.tables[tableName]; exists {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("table %q.%q already exists", dbName, tableName), sonaerr.ErrTableExists)
	}

	var storedSchema *schema.TableSchema
	if ts != nil {
		copyTS := *ts
		copyTS.Database = dbName
		copyTS.Table = tableName
		if err := copyTS.Validate(); err != nil {
			return err
		}
		schemaPath := filepath.Join(db.dir, tableName+".schema.json")
		if err := writeTableSchema(schemaPath, copyTS, m.syncOnWrite); err != nil {
			return err
		}
		storedSchema = &copyTS
	}

	tblPath := filepath.Join(db.dir, tableName+".sdb")
	f, err := os.OpenFile(tblPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		if storedSchema != nil {
			_ = os.Remove(filepath.Join(db.dir, tableName+".schema.json"))
		}
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create table file", err)
	}

	if err := writeDataHeader(f, lsn, m.syncOnWrite); err != nil {
		_ = f.Close()
		_ = os.Remove(tblPath)
		if storedSchema != nil {
			_ = os.Remove(filepath.Join(db.dir, tableName+".schema.json"))
		}
		return err
	}

	db.tables[tableName] = &tableStore{
		name:      tableName,
		path:      tblPath,
		file:      f,
		createLSN: lsn,
		maxLSN:    lsn,
		endOffset: dataHeaderSize,
		index:     make(map[string]recordIndex),
		schema:    storedSchema,
	}

	if lsn > m.maxDDLLSN {
		m.maxDDLLSN = lsn
		if err := m.saveCatalog(); err != nil {
			return err
		}
	}
	if lsn > m.maxDataLSN {
		m.maxDataLSN = lsn
	}
	return nil
}

// DropTable closes and deletes a table file from disk.
func (m *Manager) DropTable(dbName, tableName string, lsn uint64) error {
	if err := ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	db, ok := m.databases[dbName]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	tbl, ok := db.tables[tableName]
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}

	if tbl.file != nil {
		_ = tbl.file.Close()
	}
	if err := os.Remove(tbl.path); err != nil && !os.IsNotExist(err) {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to remove table file", err)
	}
	_ = os.Remove(filepath.Join(db.dir, tableName+".schema.json"))

	delete(db.tables, tableName)
	m.pool.InvalidatePrefix(buffer.TablePrefix(dbName, tableName))

	if lsn > m.maxDDLLSN {
		m.maxDDLLSN = lsn
		if err := m.saveCatalog(); err != nil {
			return err
		}
	}
	return nil
}

func writeTableSchema(path string, ts schema.TableSchema, syncFile bool) error {
	data, err := json.MarshalIndent(ts, "", "  ")
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to marshal table schema", err)
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create schema temp file", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write table schema", err)
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync table schema", err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close schema temp file", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to swap table schema file", err)
	}
	return nil
}

func readTableSchema(path string) (*schema.TableSchema, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read table schema", err)
	}
	var ts schema.TableSchema
	if err := json.Unmarshal(data, &ts); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "corrupted table schema file", err)
	}
	if err := ts.Validate(); err != nil {
		return nil, err
	}
	return &ts, nil
}

// ListTables returns metadata for all tables in a database sorted by name.
func (m *Manager) ListTables(dbName string) ([]TableInfo, error) {
	if err := ValidateIdentifier(dbName); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	db, ok := m.databases[dbName]
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}

	out := make([]TableInfo, 0, len(db.tables))
	for _, tbl := range db.tables {
		out = append(out, TableInfo{
			Database:    dbName,
			Name:        tbl.name,
			RecordCount: len(tbl.index),
			CreateLSN:   tbl.createLSN,
			MaxLSN:      tbl.maxLSN,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PutRecord persists an active key-value record to the table file and updates the index and cache.
func (m *Manager) PutRecord(dbName, tableName, key string, value []byte, lsn uint64, updatedAt time.Time) error {
	if err := ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return err
	}
	if err := ValidateKey(key); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return err
	}

	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	flags := flagActive
	diskVal := value
	if m.cipher != nil {
		sealed, err := m.cipher.Encrypt(value)
		if err != nil {
			return err
		}
		diskVal = sealed
		flags |= flagEncryptedBit
	}

	frame := encodeRecordFrame(flags, lsn, updatedAt.UTC().UnixNano(), key, diskVal)
	offset := tbl.endOffset
	if _, err := tbl.file.WriteAt(frame, offset); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write record frame", err)
	}
	if m.syncOnWrite {
		if err := tbl.file.Sync(); err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync table data file", err)
		}
	}

	tbl.endOffset += int64(len(frame))
	if lsn > tbl.maxLSN {
		tbl.maxLSN = lsn
	}
	if lsn > m.maxDataLSN {
		m.maxDataLSN = lsn
	}
	tbl.index[key] = recordIndex{
		offset:    offset,
		size:      uint32(len(frame)),
		lsn:       lsn,
		updatedAt: updatedAt.UTC(),
	}

	m.pool.Put(buffer.MakeKey(dbName, tableName, key), value)
	return nil
}

// DeleteRecord appends a tombstone frame to the table file and removes the key from the index and cache.
func (m *Manager) DeleteRecord(dbName, tableName, key string, lsn uint64, deletedAt time.Time) error {
	if err := ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return err
	}
	if err := ValidateKey(key); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return err
	}
	if _, exists := tbl.index[key]; !exists {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
	}

	if deletedAt.IsZero() {
		deletedAt = time.Now().UTC()
	}

	frame := encodeRecordFrame(flagTombstone, lsn, deletedAt.UTC().UnixNano(), key, nil)
	offset := tbl.endOffset
	if _, err := tbl.file.WriteAt(frame, offset); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write tombstone frame", err)
	}
	if m.syncOnWrite {
		if err := tbl.file.Sync(); err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync tombstone frame", err)
		}
	}

	tbl.endOffset += int64(len(frame))
	if lsn > tbl.maxLSN {
		tbl.maxLSN = lsn
	}
	if lsn > m.maxDataLSN {
		m.maxDataLSN = lsn
	}
	delete(tbl.index, key)
	m.pool.Delete(buffer.MakeKey(dbName, tableName, key))
	return nil
}

// GetRecord retrieves a record by key, consulting the buffer pool before reading from disk.
func (m *Manager) GetRecord(dbName, tableName, key string) (Record, error) {
	if err := ValidateIdentifier(dbName); err != nil {
		return Record{}, err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return Record{}, err
	}
	if err := ValidateKey(key); err != nil {
		return Record{}, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return Record{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return Record{}, err
	}

	meta, exists := tbl.index[key]
	if !exists {
		return Record{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("key %q not found in %s.%s", key, dbName, tableName), sonaerr.ErrKeyNotFound)
	}

	cacheKey := buffer.MakeKey(dbName, tableName, key)
	if cached, ok := m.pool.Get(cacheKey); ok {
		return Record{
			Key:       key,
			Value:     cached,
			LSN:       meta.lsn,
			UpdatedAt: meta.updatedAt,
		}, nil
	}

	rec, err := readRecordAt(tbl.file, meta.offset, meta.size, m.cipher)
	if err != nil {
		return Record{}, err
	}

	m.pool.Put(cacheKey, rec.Value)
	return *rec, nil
}

// ScanRecords returns all active records in a table sorted deterministically by key.
func (m *Manager) ScanRecords(dbName, tableName string) ([]Record, error) {
	if err := ValidateIdentifier(dbName); err != nil {
		return nil, err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return nil, err
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return nil, err
	}

	keys := make([]string, 0, len(tbl.index))
	for k := range tbl.index {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	records := make([]Record, 0, len(keys))
	for _, k := range keys {
		meta := tbl.index[k]
		cacheKey := buffer.MakeKey(dbName, tableName, k)
		if cached, ok := m.pool.Get(cacheKey); ok {
			records = append(records, Record{
				Key:       k,
				Value:     cached,
				LSN:       meta.lsn,
				UpdatedAt: meta.updatedAt,
			})
			continue
		}
		rec, err := readRecordAt(tbl.file, meta.offset, meta.size, m.cipher)
		if err != nil {
			return nil, err
		}
		m.pool.Put(cacheKey, rec.Value)
		records = append(records, *rec)
	}
	return records, nil
}

// Compact rewrites a table file to retain only active records and reclaim space from updates/tombstones.
func (m *Manager) Compact(dbName, tableName string) error {
	if err := ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := ValidateIdentifier(tableName); err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}
	tbl, err := m.getTableLocked(dbName, tableName)
	if err != nil {
		return err
	}

	tmpPath := tbl.path + ".compact.tmp"
	tmpFile, err := os.OpenFile(tmpPath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to create compaction temp file", err)
	}

	if err := writeDataHeader(tmpFile, tbl.createLSN, false); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return err
	}

	keys := make([]string, 0, len(tbl.index))
	for k := range tbl.index {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	newIndex := make(map[string]recordIndex, len(keys))
	offset := int64(dataHeaderSize)
	for _, k := range keys {
		meta := tbl.index[k]
		rec, err := readRecordAt(tbl.file, meta.offset, meta.size, m.cipher)
		if err != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		flags := flagActive
		diskVal := rec.Value
		if m.cipher != nil {
			sealed, err := m.cipher.Encrypt(rec.Value)
			if err != nil {
				_ = tmpFile.Close()
				_ = os.Remove(tmpPath)
				return err
			}
			diskVal = sealed
			flags |= flagEncryptedBit
		}
		frame := encodeRecordFrame(flags, rec.LSN, rec.UpdatedAt.UTC().UnixNano(), rec.Key, diskVal)
		if _, err := tmpFile.WriteAt(frame, offset); err != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write compacted record", err)
		}
		newIndex[k] = recordIndex{
			offset:    offset,
			size:      uint32(len(frame)),
			lsn:       rec.LSN,
			updatedAt: rec.UpdatedAt,
		}
		offset += int64(len(frame))
	}

	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync compacted file", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close compacted file", err)
	}

	// Close original file handle before renaming on Windows.
	if err := tbl.file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to close table file prior to compaction swap", err)
	}
	if err := os.Rename(tmpPath, tbl.path); err != nil {
		_ = os.Remove(tmpPath)
		// Reopen original path to avoid leaving tbl.file nil.
		reopened, openErr := os.OpenFile(tbl.path, os.O_RDWR, 0o644)
		if openErr == nil {
			tbl.file = reopened
		}
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to swap compacted table file", err)
	}

	reopened, err := os.OpenFile(tbl.path, os.O_RDWR, 0o644)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to reopen compacted table file", err)
	}
	tbl.file = reopened
	tbl.index = newIndex
	tbl.endOffset = offset
	return nil
}

// VerifyIntegrity scans every table data file on disk and validates headers and record CRC32 checksums.
func (m *Manager) VerifyIntegrity() (IntegrityReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return IntegrityReport{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}

	report := IntegrityReport{Valid: true}
	for dbName, db := range m.databases {
		for tblName, tbl := range db.tables {
			report.FilesChecked++
			var hdr [dataHeaderSize]byte
			if _, err := tbl.file.ReadAt(hdr[:], 0); err != nil || string(hdr[0:8]) != dataFileMagic {
				report.Valid = false
				report.Errors = append(report.Errors, fmt.Sprintf("%s.%s: invalid file header", dbName, tblName))
				continue
			}

			offset := int64(dataHeaderSize)
			for offset < tbl.endOffset {
				rec, _, frameSize, torn, err := readRecordFrame(tbl.file, offset)
				if err != nil {
					report.Valid = false
					report.Errors = append(report.Errors, fmt.Sprintf("%s.%s: %v", dbName, tblName, err))
					break
				}
				if torn {
					report.Valid = false
					report.Errors = append(report.Errors, fmt.Sprintf("%s.%s: truncated record at offset %d", dbName, tblName, offset))
					break
				}
				if rec == nil {
					break
				}
				report.RecordsChecked++
				offset += int64(frameSize)
			}
		}
	}
	return report, nil
}

// StorageUsage computes exact on-disk file sizes across WAL, catalog, databases, tables, and indexes.
func (m *Manager) StorageUsage() (StorageUsageReport, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if m.closed {
		return StorageUsageReport{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}

	report := StorageUsageReport{}
	if info, err := os.Stat(filepath.Join(m.dataDir, "wal", "sona.wal")); err == nil {
		report.WALBytes = info.Size()
		report.TotalBytes += info.Size()
	}
	if info, err := os.Stat(m.catalogPath); err == nil {
		report.TotalBytes += info.Size()
	}

	dbNames := make([]string, 0, len(m.databases))
	for name := range m.databases {
		dbNames = append(dbNames, name)
	}
	sort.Strings(dbNames)

	for _, dbName := range dbNames {
		db := m.databases[dbName]
		dbUsage := DatabaseStorageInfo{Name: dbName}

		entries, err := os.ReadDir(db.dir)
		if err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				info, statErr := e.Info()
				if statErr != nil {
					continue
				}
				sz := info.Size()
				if strings.HasSuffix(e.Name(), ".idx") || strings.HasSuffix(e.Name(), ".indexes.json") {
					dbUsage.IndexBytes += sz
				} else if strings.HasSuffix(e.Name(), ".sdb") || strings.HasSuffix(e.Name(), ".schema.json") || e.Name() == "db.meta" {
					dbUsage.DataBytes += sz
				}
			}
		}
		dbUsage.TotalBytes = dbUsage.DataBytes + dbUsage.IndexBytes

		tblNames := make([]string, 0, len(db.tables))
		for tName := range db.tables {
			tblNames = append(tblNames, tName)
		}
		sort.Strings(tblNames)

		for _, tName := range tblNames {
			tbl := db.tables[tName]
			tInfo := TableStorageInfo{
				Name:        tName,
				RecordCount: len(tbl.index),
			}
			if fi, err := os.Stat(tbl.path); err == nil {
				tInfo.DataBytes = fi.Size()
			}
			if entries != nil {
				idxPrefix := tName + "."
				for _, e := range entries {
					if strings.HasPrefix(e.Name(), idxPrefix) && (strings.HasSuffix(e.Name(), ".idx") || strings.HasSuffix(e.Name(), ".indexes.json")) {
						if fi, err := e.Info(); err == nil {
							tInfo.IndexBytes += fi.Size()
						}
					}
				}
			}
			tInfo.TotalBytes = tInfo.DataBytes + tInfo.IndexBytes
			dbUsage.Tables = append(dbUsage.Tables, tInfo)
		}

		report.DataBytes += dbUsage.DataBytes
		report.IndexBytes += dbUsage.IndexBytes
		report.TotalBytes += dbUsage.TotalBytes
		report.Databases = append(report.Databases, dbUsage)
	}
	return report, nil
}

// SyncAll flushes every open table data file to disk.
func (m *Manager) SyncAll() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "storage manager is closed", sonaerr.ErrEngineClosed)
	}

	for _, db := range m.databases {
		for _, tbl := range db.tables {
			if tbl.file != nil {
				if err := tbl.file.Sync(); err != nil {
					return sonaerr.Wrap(sonaerr.CodeInternal, fmt.Sprintf("failed to sync table %s.%s", db.name, tbl.name), err)
				}
			}
		}
	}
	return nil
}

// Close flushes and closes all open table file handles.
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.closed {
		return nil
	}
	m.closed = true

	var firstErr error
	for _, db := range m.databases {
		for _, tbl := range db.tables {
			if tbl.file != nil {
				if err := tbl.file.Sync(); err != nil && firstErr == nil {
					firstErr = err
				}
				if err := tbl.file.Close(); err != nil && firstErr == nil {
					firstErr = err
				}
				tbl.file = nil
			}
		}
	}
	if firstErr != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed closing table files", firstErr)
	}
	return nil
}

func (m *Manager) getTableLocked(dbName, tableName string) (*tableStore, error) {
	db, ok := m.databases[dbName]
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	tbl, ok := db.tables[tableName]
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}
	return tbl, nil
}

func writeDataHeader(f *os.File, createLSN uint64, syncFile bool) error {
	var hdr [dataHeaderSize]byte
	copy(hdr[0:8], dataFileMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], dataFileVersion)
	binary.LittleEndian.PutUint32(hdr[12:16], 0)
	binary.LittleEndian.PutUint64(hdr[16:24], createLSN)

	if _, err := f.WriteAt(hdr[:], 0); err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to write table header", err)
	}
	if syncFile {
		if err := f.Sync(); err != nil {
			return sonaerr.Wrap(sonaerr.CodeInternal, "failed to sync table header", err)
		}
	}
	return nil
}

func encodeRecordFrame(flags uint8, lsn uint64, timestamp int64, key string, value []byte) []byte {
	keyBytes := []byte(key)
	totalLen := recordHeaderSize + len(keyBytes) + len(value)
	buf := make([]byte, totalLen)

	buf[4] = flags
	binary.LittleEndian.PutUint64(buf[5:13], lsn)
	binary.LittleEndian.PutUint64(buf[13:21], uint64(timestamp))
	binary.LittleEndian.PutUint32(buf[21:25], uint32(len(keyBytes)))
	binary.LittleEndian.PutUint32(buf[25:29], uint32(len(value)))

	copy(buf[recordHeaderSize:], keyBytes)
	copy(buf[recordHeaderSize+len(keyBytes):], value)

	checksum := crc32.ChecksumIEEE(buf[4:])
	binary.LittleEndian.PutUint32(buf[0:4], checksum)
	return buf
}

func readRecordAt(f *os.File, offset int64, size uint32, cipher ValueCipher) (*Record, error) {
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, offset); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("failed to read record at offset %d", offset), sonaerr.ErrCorruptedData)
	}
	if len(buf) < recordHeaderSize {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "truncated record buffer", sonaerr.ErrCorruptedData)
	}
	expectedCRC := binary.LittleEndian.Uint32(buf[0:4])
	if crc32.ChecksumIEEE(buf[4:]) != expectedCRC {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, fmt.Sprintf("record checksum mismatch at offset %d", offset), sonaerr.ErrCorruptedData)
	}

	flags := buf[4]
	lsn := binary.LittleEndian.Uint64(buf[5:13])
	ts := int64(binary.LittleEndian.Uint64(buf[13:21]))
	keyLen := int(binary.LittleEndian.Uint32(buf[21:25]))
	valLen := int(binary.LittleEndian.Uint32(buf[25:29]))
	if recordHeaderSize+keyLen+valLen != len(buf) {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "record length mismatch", sonaerr.ErrCorruptedData)
	}

	key := string(buf[recordHeaderSize : recordHeaderSize+keyLen])
	val := make([]byte, valLen)
	copy(val, buf[recordHeaderSize+keyLen:])
	if (flags & flagEncryptedBit) != 0 {
		if cipher == nil {
			return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "encrypted record encountered without master key", sonaerr.ErrCorruptedData)
		}
		plain, err := cipher.Decrypt(val)
		if err != nil {
			return nil, err
		}
		val = plain
	}
	return &Record{
		Key:       key,
		Value:     val,
		LSN:       lsn,
		UpdatedAt: time.Unix(0, ts).UTC(),
	}, nil
}

func readRecordFrame(f *os.File, offset int64) (*Record, uint8, uint32, bool, error) {
	var hdr [recordHeaderSize]byte
	n, err := f.ReadAt(hdr[:], offset)
	if err == io.EOF && n == 0 {
		return nil, 0, 0, false, nil
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return nil, 0, 0, true, nil
	}
	if err != nil {
		return nil, 0, 0, false, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read record header", err)
	}

	expectedCRC := binary.LittleEndian.Uint32(hdr[0:4])
	flags := hdr[4]
	lsn := binary.LittleEndian.Uint64(hdr[5:13])
	ts := int64(binary.LittleEndian.Uint64(hdr[13:21]))
	keyLen := int(binary.LittleEndian.Uint32(hdr[21:25]))
	valLen := int(binary.LittleEndian.Uint32(hdr[25:29]))

	payloadLen := keyLen + valLen
	payload := make([]byte, payloadLen)
	pn, err := f.ReadAt(payload, offset+recordHeaderSize)
	if err != nil && err != io.EOF {
		return nil, 0, 0, false, sonaerr.Wrap(sonaerr.CodeInternal, "failed to read record payload", err)
	}
	if pn < payloadLen {
		return nil, 0, 0, true, nil
	}

	h := crc32.NewIEEE()
	_, _ = h.Write(hdr[4:])
	_, _ = h.Write(payload)
	if h.Sum32() != expectedCRC {
		return nil, 0, 0, false, sonaerr.Wrap(
			sonaerr.CodeCorruptedData,
			fmt.Sprintf("record checksum mismatch at offset %d", offset),
			sonaerr.ErrCorruptedData,
		)
	}

	key := string(payload[:keyLen])
	val := make([]byte, valLen)
	copy(val, payload[keyLen:])
	totalSize := uint32(recordHeaderSize + payloadLen)

	return &Record{
		Key:       key,
		Value:     val,
		LSN:       lsn,
		UpdatedAt: time.Unix(0, ts).UTC(),
	}, flags, totalSize, false, nil
}
