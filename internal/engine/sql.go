package engine

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/sonadb/sona-db/internal/indexing"
	"github.com/sonadb/sona-db/internal/query"
	"github.com/sonadb/sona-db/internal/schema"
	"github.com/sonadb/sona-db/internal/storage"
	"github.com/sonadb/sona-db/internal/wal"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// PreparedStatement stores a pre-parsed SQL AST scoped to a database for parameterized execution.
type PreparedStatement struct {
	ID        string          `json:"id"`
	Database  string          `json:"database"`
	SQL       string          `json:"sql"`
	Stmt      query.Statement `json:"-"`
	CreatedAt time.Time       `json:"created_at"`
}

// ExecuteSQL parses, plans, and executes a SQL statement against dbName.
func (e *Engine) ExecuteSQL(dbName, sqlText string) (query.Result, error) {
	return e.ExecuteSQLWithParams(dbName, sqlText, nil)
}

// ExecuteSQLWithParams parses, binds positional parameters ($1..$N or ?), and executes a SQL statement.
func (e *Engine) ExecuteSQLWithParams(dbName, sqlText string, rawParams []any) (query.Result, error) {
	params, err := convertRawParams(rawParams)
	if err != nil {
		return query.Result{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return query.Result{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return query.ExecuteWithParams(&sqlBackend{eng: e}, dbName, sqlText, params)
}

// PrepareSQL parses and caches a SQL statement for repeated parameterized execution.
func (e *Engine) PrepareSQL(dbName, sqlText string) (*PreparedStatement, error) {
	stmt, err := query.Parse(sqlText)
	if err != nil {
		return nil, err
	}

	e.preparedMu.Lock()
	defer e.preparedMu.Unlock()
	if e.prepared == nil {
		e.prepared = make(map[string]*PreparedStatement)
	}
	seq := e.prepSeq.Add(1)
	id := fmt.Sprintf("prep_%d", seq)
	ps := &PreparedStatement{
		ID:        id,
		Database:  dbName,
		SQL:       sqlText,
		Stmt:      stmt,
		CreatedAt: time.Now().UTC(),
	}
	e.prepared[id] = ps
	return ps, nil
}

// GetPrepared looks up a cached prepared statement by ID.
func (e *Engine) GetPrepared(id string) (*PreparedStatement, bool) {
	e.preparedMu.RLock()
	defer e.preparedMu.RUnlock()
	if e.prepared == nil {
		return nil, false
	}
	ps, ok := e.prepared[id]
	return ps, ok
}

// ListPrepared returns all cached prepared statements sorted by creation sequence.
func (e *Engine) ListPrepared() []*PreparedStatement {
	e.preparedMu.RLock()
	defer e.preparedMu.RUnlock()
	out := make([]*PreparedStatement, 0, len(e.prepared))
	for _, ps := range e.prepared {
		out = append(out, ps)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// ClosePrepared removes a cached prepared statement.
func (e *Engine) ClosePrepared(id string) error {
	e.preparedMu.Lock()
	defer e.preparedMu.Unlock()
	if e.prepared == nil {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("prepared statement %q not found", id), sonaerr.ErrNotFound)
	}
	if _, ok := e.prepared[id]; !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("prepared statement %q not found", id), sonaerr.ErrNotFound)
	}
	delete(e.prepared, id)
	return nil
}

// ExecutePrepared binds rawParams into a cached prepared statement and executes it.
func (e *Engine) ExecutePrepared(id string, rawParams []any) (query.Result, error) {
	ps, ok := e.GetPrepared(id)
	if !ok {
		return query.Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("prepared statement %q not found", id), sonaerr.ErrNotFound)
	}
	params, err := convertRawParams(rawParams)
	if err != nil {
		return query.Result{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return query.Result{}, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return query.ExecuteStmtWithParams(&sqlBackend{eng: e}, ps.Database, ps.Stmt, params)
}

func convertRawParams(raw []any) ([]schema.Value, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]schema.Value, len(raw))
	for i, item := range raw {
		switch v := item.(type) {
		case nil:
			out[i] = schema.NullValue()
		case schema.Value:
			out[i] = v
		case bool:
			out[i] = schema.BoolValue(v)
		case int:
			out[i] = schema.IntValue(int64(v))
		case int32:
			out[i] = schema.IntValue(int64(v))
		case int64:
			out[i] = schema.IntValue(v)
		case float64:
			if !math.IsNaN(v) && !math.IsInf(v, 0) && math.Trunc(v) == v && v >= math.MinInt64 && v <= math.MaxInt64 {
				out[i] = schema.IntValue(int64(v))
			} else {
				out[i] = schema.FloatValue(v)
			}
		case json.Number:
			if iv, err := v.Int64(); err == nil {
				out[i] = schema.IntValue(iv)
			} else if fv, err := v.Float64(); err == nil {
				out[i] = schema.FloatValue(fv)
			} else {
				return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid numeric parameter at index %d", i+1), sonaerr.ErrInvalidInput)
			}
		case string:
			out[i] = schema.TextValue(v)
		default:
			out[i] = schema.TextValue(fmt.Sprint(v))
		}
	}
	return out, nil
}

// CreateSQLTable creates a schema-backed SQL table and automatically provisions B+ Tree indexes
// for its PRIMARY KEY and UNIQUE columns.
func (e *Engine) CreateSQLTable(dbName string, ts schema.TableSchema) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.createSQLTableLocked(dbName, ts)
}

// GetTableSchema returns the schema for a SQL table, if defined.
func (e *Engine) GetTableSchema(dbName, tableName string) (schema.TableSchema, bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.store.GetTableSchema(dbName, tableName)
}

// CreateIndex creates a persistent B+ Tree index on an existing SQL table column.
func (e *Engine) CreateIndex(dbName string, def schema.IndexDef) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.createIndexLocked(dbName, def)
}

// DropIndex deletes an existing secondary B+ Tree index from a table.
func (e *Engine) DropIndex(dbName, tableName, indexName string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.closed {
		return sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	return e.dropIndexLocked(dbName, tableName, indexName)
}

// ListIndexes returns all B+ Tree index definitions on a table.
func (e *Engine) ListIndexes(dbName, tableName string) ([]schema.IndexDef, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.closed {
		return nil, sonaerr.Wrap(sonaerr.CodeEngineClosed, "engine is closed", sonaerr.ErrEngineClosed)
	}
	if !e.store.DatabaseExists(dbName) {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if !e.store.TableExists(dbName, tableName) {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}
	return e.idxMgr.ListIndexes(dbName, tableName), nil
}

func (e *Engine) loadAllIndexes(pendingOps []wal.Entry) error {
	dbs, err := e.store.ListDatabases()
	if err != nil {
		return err
	}
	for _, db := range dbs {
		tables, err := e.store.ListTables(db.Name)
		if err != nil {
			return err
		}
		for _, tbl := range tables {
			ts, hasSchema := e.store.GetTableSchema(db.Name, tbl.Name)
			if !hasSchema {
				continue
			}
			err := e.idxMgr.LoadTableIndexes(db.Name, tbl.Name, tbl.MaxLSN, func() ([]indexing.RowRecord, error) {
				recs, err := e.store.ScanRecords(db.Name, tbl.Name)
				if err != nil {
					return nil, err
				}
				rows := make([]indexing.RowRecord, 0, len(recs))
				for _, r := range recs {
					row, err := schema.DecodeRow(ts, r.Value)
					if err != nil {
						return nil, err
					}
					rows = append(rows, indexing.RowRecord{RecordKey: r.Key, Row: row})
				}
				return rows, nil
			})
			if err != nil {
				return err
			}
		}
	}

	for _, entry := range pendingOps {
		switch entry.Op {
		case wal.OpCreateIndex:
			var def schema.IndexDef
			if err := json.Unmarshal(entry.Value, &def); err != nil {
				return err
			}
			if !e.store.TableExists(entry.Database, entry.Table) {
				continue
			}
			existing := e.idxMgr.ListIndexes(entry.Database, entry.Table)
			already := false
			for _, idx := range existing {
				if idx.Name == def.Name {
					already = true
					break
				}
			}
			if !already {
				if err := e.applyCreateIndexLocked(entry.Database, def, entry.LSN); err != nil {
					return err
				}
				e.recoveryStats.EntriesReplayed++
			}
		case wal.OpDropIndex:
			if !e.store.TableExists(entry.Database, entry.Table) {
				continue
			}
			if err := e.idxMgr.DropIndex(entry.Database, entry.Table, entry.Key); err == nil {
				if err := e.store.RecordDDLLSN(entry.LSN); err != nil {
					return err
				}
				e.recoveryStats.EntriesReplayed++
			}
		}
	}
	return nil
}

func (e *Engine) createSQLTableLocked(dbName string, ts schema.TableSchema) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(ts.Table); err != nil {
		return err
	}
	if !e.store.DatabaseExists(dbName) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("database %q not found", dbName), sonaerr.ErrDatabaseNotFound)
	}
	if e.store.TableExists(dbName, ts.Table) {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("table %q.%q already exists", dbName, ts.Table), sonaerr.ErrTableExists)
	}

	ts.Database = dbName
	if err := ts.Validate(); err != nil {
		return err
	}
	schemaBytes, err := json.Marshal(ts)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to encode table schema", err)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpCreateTable,
		Database: dbName,
		Table:    ts.Table,
		Value:    schemaBytes,
	})
	if err != nil {
		return err
	}
	if err := e.store.CreateTableWithSchema(dbName, ts.Table, &ts, lsn); err != nil {
		return err
	}

	// Provision B+ Tree indexes for PRIMARY KEY and UNIQUE columns.
	for _, col := range ts.Columns {
		if col.PrimaryKey {
			def := schema.IndexDef{
				Name:    fmt.Sprintf("pk_%s_%s", ts.Table, col.Name),
				Table:   ts.Table,
				Column:  col.Name,
				Unique:  true,
				Primary: true,
			}
			if err := e.createIndexLocked(dbName, def); err != nil {
				return err
			}
		} else if col.Unique {
			def := schema.IndexDef{
				Name:   fmt.Sprintf("uq_%s_%s", ts.Table, col.Name),
				Table:  ts.Table,
				Column: col.Name,
				Unique: true,
			}
			if err := e.createIndexLocked(dbName, def); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) createIndexLocked(dbName string, def schema.IndexDef) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(def.Table); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(def.Name); err != nil {
		return err
	}
	ts, hasSchema := e.store.GetTableSchema(dbName, def.Table)
	if !hasSchema {
		if !e.store.TableExists(dbName, def.Table) {
			return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, def.Table), sonaerr.ErrTableNotFound)
		}
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("table %q.%q has no SQL schema", dbName, def.Table), sonaerr.ErrInvalidInput)
	}
	colDef, ok := ts.Column(def.Column)
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("column %q not found on %s.%s", def.Column, dbName, def.Table), sonaerr.ErrInvalidInput)
	}
	def.Column = colDef.Name

	for _, existing := range e.idxMgr.ListIndexes(dbName, def.Table) {
		if existing.Name == def.Name {
			return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("index %q already exists", def.Name), sonaerr.ErrAlreadyExists)
		}
	}

	defJSON, err := json.Marshal(def)
	if err != nil {
		return sonaerr.Wrap(sonaerr.CodeInternal, "failed to encode index definition", err)
	}
	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpCreateIndex,
		Database: dbName,
		Table:    def.Table,
		Key:      def.Name,
		Value:    defJSON,
	})
	if err != nil {
		return err
	}
	return e.applyCreateIndexLocked(dbName, def, lsn)
}

func (e *Engine) applyCreateIndexLocked(dbName string, def schema.IndexDef, lsn uint64) error {
	ts, _ := e.store.GetTableSchema(dbName, def.Table)
	recs, err := e.store.ScanRecords(dbName, def.Table)
	if err != nil {
		return err
	}
	rows := make([]indexing.RowRecord, 0, len(recs))
	for _, r := range recs {
		row, err := schema.DecodeRow(ts, r.Value)
		if err != nil {
			return err
		}
		rows = append(rows, indexing.RowRecord{RecordKey: r.Key, Row: row})
	}
	_, tblMaxLSN, _ := e.store.TableLSNBounds(dbName, def.Table)
	if err := e.idxMgr.CreateIndex(dbName, def.Table, def, tblMaxLSN, rows); err != nil {
		return err
	}
	return e.store.RecordDDLLSN(lsn)
}

func (e *Engine) dropIndexLocked(dbName, tableName, indexName string) error {
	if err := storage.ValidateIdentifier(dbName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(tableName); err != nil {
		return err
	}
	if err := storage.ValidateIdentifier(indexName); err != nil {
		return err
	}
	if !e.store.TableExists(dbName, tableName) {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}

	// Validate index exists and is droppable before appending to WAL.
	found := false
	for _, idx := range e.idxMgr.ListIndexes(dbName, tableName) {
		if idx.Name == indexName {
			if idx.Primary {
				return sonaerr.Wrap(sonaerr.CodeInvalidInput, "cannot drop primary key index directly", sonaerr.ErrInvalidInput)
			}
			found = true
			break
		}
	}
	if !found {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("index %q not found on %s.%s", indexName, dbName, tableName), sonaerr.ErrNotFound)
	}

	lsn, err := e.wal.Append(wal.Entry{
		Op:       wal.OpDropIndex,
		Database: dbName,
		Table:    tableName,
		Key:      indexName,
	})
	if err != nil {
		return err
	}
	if err := e.idxMgr.DropIndex(dbName, tableName, indexName); err != nil {
		return err
	}
	return e.store.RecordDDLLSN(lsn)
}

// sqlBackend implements query.Backend under Engine's exclusive lock.
type sqlBackend struct {
	eng *Engine
}

func (b *sqlBackend) DatabaseExists(db string) bool {
	return b.eng.store.DatabaseExists(db)
}

func (b *sqlBackend) CreateDatabase(name string) error {
	return b.eng.createDatabaseLocked(name)
}

func (b *sqlBackend) DropDatabase(name string) error {
	return b.eng.dropDatabaseLocked(name)
}

func (b *sqlBackend) ListDatabases() ([]string, error) {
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

func (b *sqlBackend) CreateSQLTable(db string, ts schema.TableSchema) error {
	return b.eng.createSQLTableLocked(db, ts)
}

func (b *sqlBackend) DropTable(db, table string) error {
	return b.eng.dropTableLocked(db, table)
}

func (b *sqlBackend) ListTables(db string) ([]string, error) {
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

func (b *sqlBackend) GetTableSchema(db, table string) (schema.TableSchema, bool) {
	return b.eng.store.GetTableSchema(db, table)
}

func (b *sqlBackend) CreateIndex(db string, def schema.IndexDef) error {
	return b.eng.createIndexLocked(db, def)
}

func (b *sqlBackend) DropIndex(db, table, idxName string) error {
	return b.eng.dropIndexLocked(db, table, idxName)
}

func (b *sqlBackend) ListIndexes(db, table string) ([]schema.IndexDef, error) {
	return b.eng.idxMgr.ListIndexes(db, table), nil
}

func (b *sqlBackend) FindIndexForColumn(db, table, col string) (schema.IndexDef, bool) {
	return b.eng.idxMgr.FindIndexForColumn(db, table, col)
}

func (b *sqlBackend) IndexSearchExact(db, table, idxName string, val schema.Value) ([]string, error) {
	return b.eng.idxMgr.SearchExact(db, table, idxName, val)
}

func (b *sqlBackend) IndexSearchRange(db, table, idxName string, low *schema.Value, lowInc bool, high *schema.Value, highInc bool) ([]string, error) {
	return b.eng.idxMgr.SearchRange(db, table, idxName, low, lowInc, high, highInc)
}

func (b *sqlBackend) ScanTableRows(db, table string) ([]query.RowEntry, error) {
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		return nil, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	recs, err := b.eng.store.ScanRecords(db, table)
	if err != nil {
		return nil, err
	}
	out := make([]query.RowEntry, 0, len(recs))
	for _, r := range recs {
		row, err := schema.DecodeRow(ts, r.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, query.RowEntry{RecordKey: r.Key, Row: row})
	}
	return out, nil
}

func (b *sqlBackend) GetRowByKey(db, table, recordKey string) (schema.Row, bool, error) {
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

func (b *sqlBackend) InsertRow(db, table, recordKey string, row schema.Row) error {
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	exists, err := b.eng.store.HasKey(db, table, recordKey)
	if err != nil {
		return err
	}
	if exists {
		return sonaerr.Wrap(sonaerr.CodeAlreadyExists, fmt.Sprintf("duplicate primary key %q in %s.%s", recordKey, db, table), sonaerr.ErrKeyExists)
	}

	encoded, err := schema.EncodeRow(ts, row)
	if err != nil {
		return err
	}
	if err := b.eng.idxMgr.ValidateAndInsert(db, table, recordKey, row); err != nil {
		return err
	}
	if _, err := b.eng.putLocked(db, table, recordKey, encoded); err != nil {
		b.eng.idxMgr.DeleteRow(db, table, recordKey, row)
		return err
	}
	return nil
}

func (b *sqlBackend) UpdateRow(db, table, recordKey string, oldRow, newRow schema.Row) error {
	ts, ok := b.eng.store.GetTableSchema(db, table)
	if !ok {
		return sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q has no SQL schema", db, table), sonaerr.ErrTableNotFound)
	}
	encoded, err := schema.EncodeRow(ts, newRow)
	if err != nil {
		return err
	}
	if err := b.eng.idxMgr.ValidateAndUpdate(db, table, recordKey, oldRow, newRow); err != nil {
		return err
	}
	if _, err := b.eng.putLocked(db, table, recordKey, encoded); err != nil {
		_ = b.eng.idxMgr.ValidateAndUpdate(db, table, recordKey, newRow, oldRow)
		return err
	}
	return nil
}

func (b *sqlBackend) DeleteRow(db, table, recordKey string, oldRow schema.Row) error {
	now := time.Now().UTC()
	lsn, err := b.eng.wal.Append(wal.Entry{
		Timestamp: now.UnixNano(),
		Op:        wal.OpDelete,
		Database:  db,
		Table:     table,
		Key:       recordKey,
	})
	if err != nil {
		return err
	}
	if err := b.eng.store.DeleteRecord(db, table, recordKey, lsn, now); err != nil {
		return err
	}
	b.eng.idxMgr.DeleteRow(db, table, recordKey, oldRow)
	return nil
}

func (b *sqlBackend) NextRowKey(db, table string) string {
	seq := b.eng.rowSeq.Add(1)
	return fmt.Sprintf("_row:%d", seq)
}
