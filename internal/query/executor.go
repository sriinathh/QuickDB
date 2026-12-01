package query

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// RowEntry pairs a storage record key with a decoded SQL row.
type RowEntry struct {
	RecordKey string
	Row       schema.Row
}

// Backend abstracts engine storage and index operations required to execute SQL statements.
type Backend interface {
	DatabaseExists(db string) bool
	CreateDatabase(name string) error
	DropDatabase(name string) error
	ListDatabases() ([]string, error)

	CreateSQLTable(db string, ts schema.TableSchema) error
	DropTable(db, table string) error
	ListTables(db string) ([]string, error)
	GetTableSchema(db, table string) (schema.TableSchema, bool)

	CreateIndex(db string, def schema.IndexDef) error
	DropIndex(db, table, idxName string) error
	ListIndexes(db, table string) ([]schema.IndexDef, error)
	FindIndexForColumn(db, table, col string) (schema.IndexDef, bool)
	IndexSearchExact(db, table, idxName string, val schema.Value) ([]string, error)
	IndexSearchRange(db, table, idxName string, low *schema.Value, lowInc bool, high *schema.Value, highInc bool) ([]string, error)

	ScanTableRows(db, table string) ([]RowEntry, error)
	GetRowByKey(db, table, recordKey string) (schema.Row, bool, error)
	InsertRow(db, table, recordKey string, row schema.Row) error
	UpdateRow(db, table, recordKey string, oldRow, newRow schema.Row) error
	DeleteRow(db, table, recordKey string, oldRow schema.Row) error
	NextRowKey(db, table string) string
}

// Result contains the structured output of an executed SQL statement.
type Result struct {
	Columns      []string `json:"columns,omitempty"`
	Rows         [][]any  `json:"rows,omitempty"`
	RowsAffected int      `json:"rows_affected"`
	Plan         string   `json:"plan,omitempty"`
	Message      string   `json:"message,omitempty"`
	DurationMs   float64  `json:"duration_ms"`
}

// Execute parses and runs a SQL query against the provided Backend in the context of dbName.
func Execute(backend Backend, dbName, sqlText string) (Result, error) {
	start := time.Now()
	stmt, err := Parse(sqlText)
	if err != nil {
		return Result{}, err
	}
	res, err := executeStmt(backend, dbName, stmt)
	if err != nil {
		return Result{}, err
	}
	res.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return res, nil
}

func executeStmt(backend Backend, dbName string, stmt Statement) (Result, error) {
	switch s := stmt.(type) {
	case CreateDatabaseStmt:
		if s.IfNotExists && backend.DatabaseExists(s.Name) {
			return Result{Message: fmt.Sprintf("database %q already exists", s.Name)}, nil
		}
		if err := backend.CreateDatabase(s.Name); err != nil {
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("database %q created", s.Name)}, nil

	case DropDatabaseStmt:
		if s.IfExists && !backend.DatabaseExists(s.Name) {
			return Result{Message: fmt.Sprintf("database %q does not exist", s.Name)}, nil
		}
		if err := backend.DropDatabase(s.Name); err != nil {
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("database %q dropped", s.Name)}, nil

	case ShowDatabasesStmt:
		dbs, err := backend.ListDatabases()
		if err != nil {
			return Result{}, err
		}
		rows := make([][]any, 0, len(dbs))
		for _, d := range dbs {
			rows = append(rows, []any{d})
		}
		return Result{Columns: []string{"database"}, Rows: rows, RowsAffected: len(rows)}, nil

	case CreateTableStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		if s.IfNotExists {
			if _, exists := backend.GetTableSchema(dbName, s.Name); exists {
				return Result{Message: fmt.Sprintf("table %q already exists", s.Name)}, nil
			}
		}
		ts := schema.TableSchema{
			Database:    dbName,
			Table:       s.Name,
			Columns:     s.Columns,
			PrimaryKey:  s.PrimaryKey,
			ForeignKeys: s.ForeignKeys,
		}
		if err := ts.Validate(); err != nil {
			return Result{}, err
		}
		if err := validateForeignKeyDefs(backend, dbName, ts); err != nil {
			return Result{}, err
		}
		if err := backend.CreateSQLTable(dbName, ts); err != nil {
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("table %q created", s.Name)}, nil

	case DropTableStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		if s.IfExists {
			if _, exists := backend.GetTableSchema(dbName, s.Name); !exists {
				return Result{Message: fmt.Sprintf("table %q does not exist", s.Name)}, nil
			}
		}
		if err := backend.DropTable(dbName, s.Name); err != nil {
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("table %q dropped", s.Name)}, nil

	case ShowTablesStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		tbls, err := backend.ListTables(dbName)
		if err != nil {
			return Result{}, err
		}
		rows := make([][]any, 0, len(tbls))
		for _, t := range tbls {
			rows = append(rows, []any{t})
		}
		return Result{Columns: []string{"table"}, Rows: rows, RowsAffected: len(rows)}, nil

	case CreateIndexStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		ts, ok := backend.GetTableSchema(dbName, s.Table)
		if !ok {
			return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, s.Table), sonaerr.ErrTableNotFound)
		}
		colDef, ok := ts.Column(s.Column)
		if !ok {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("column %q not found on table %q", s.Column, s.Table), sonaerr.ErrInvalidInput)
		}
		if s.IfNotExists {
			for _, idx := range mustListIndexes(backend, dbName, s.Table) {
				if idx.Name == s.Name {
					return Result{Message: fmt.Sprintf("index %q already exists", s.Name)}, nil
				}
			}
		}
		def := schema.IndexDef{
			Name:   s.Name,
			Table:  s.Table,
			Column: colDef.Name,
			Unique: s.Unique,
		}
		if err := backend.CreateIndex(dbName, def); err != nil {
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("index %q created on %s(%s)", s.Name, s.Table, colDef.Name)}, nil

	case DropIndexStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		if s.Table == "" {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "DROP INDEX requires ON <table>", sonaerr.ErrInvalidInput)
		}
		err := backend.DropIndex(dbName, s.Table, s.Name)
		if err != nil {
			if s.IfExists && sonaerr.Is(err, sonaerr.ErrNotFound) {
				return Result{Message: fmt.Sprintf("index %q does not exist", s.Name)}, nil
			}
			return Result{}, err
		}
		return Result{Message: fmt.Sprintf("index %q dropped", s.Name)}, nil

	case ShowIndexesStmt:
		if err := requireDB(dbName); err != nil {
			return Result{}, err
		}
		var defs []schema.IndexDef
		if s.Table != "" {
			list, err := backend.ListIndexes(dbName, s.Table)
			if err != nil {
				return Result{}, err
			}
			defs = list
		} else {
			tbls, err := backend.ListTables(dbName)
			if err != nil {
				return Result{}, err
			}
			for _, t := range tbls {
				list, err := backend.ListIndexes(dbName, t)
				if err != nil {
					return Result{}, err
				}
				defs = append(defs, list...)
			}
		}
		rows := make([][]any, 0, len(defs))
		for _, d := range defs {
			rows = append(rows, []any{d.Name, d.Table, d.Column, d.Unique, d.Primary})
		}
		return Result{
			Columns:      []string{"index_name", "table", "column", "unique", "primary"},
			Rows:         rows,
			RowsAffected: len(rows),
		}, nil

	case InsertStmt:
		return execInsert(backend, dbName, s)

	case SelectStmt:
		return execSelect(backend, dbName, s)

	case UpdateStmt:
		return execUpdate(backend, dbName, s)

	case DeleteStmt:
		return execDelete(backend, dbName, s)

	case ExplainStmt:
		return execExplain(backend, dbName, s.Inner)

	default:
		return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "unsupported SQL statement", sonaerr.ErrInvalidInput)
	}
}

func execInsert(backend Backend, dbName string, s InsertStmt) (Result, error) {
	if err := requireDB(dbName); err != nil {
		return Result{}, err
	}
	ts, ok := backend.GetTableSchema(dbName, s.Table)
	if !ok {
		return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, s.Table), sonaerr.ErrTableNotFound)
	}

	targetCols := make([]schema.ColumnDef, 0, len(ts.Columns))
	if len(s.Columns) == 0 {
		targetCols = append(targetCols, ts.Columns...)
	} else {
		for _, name := range s.Columns {
			colDef, exists := ts.Column(name)
			if !exists {
				return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown column %q in table %q", name, s.Table), sonaerr.ErrInvalidInput)
			}
			targetCols = append(targetCols, colDef)
		}
	}

	inserted := 0
	for _, valueExprs := range s.Rows {
		if len(valueExprs) != len(targetCols) {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("column count (%d) does not match value count (%d)", len(targetCols), len(valueExprs)), sonaerr.ErrInvalidInput)
		}

		row := make(schema.Row, len(ts.Columns))
		for i, colDef := range targetCols {
			rawVal, err := EvalExpr(valueExprs[i], schema.Row{})
			if err != nil {
				return Result{}, err
			}
			coerced, err := schema.Coerce(rawVal, colDef.Type)
			if err != nil {
				return Result{}, err
			}
			row[colDef.Name] = coerced
		}

		// Apply defaults and validate NOT NULL / PRIMARY KEY constraints.
		for _, colDef := range ts.Columns {
			val, present := row[colDef.Name]
			if !present {
				if colDef.Default != nil {
					coerced, err := schema.Coerce(*colDef.Default, colDef.Type)
					if err != nil {
						return Result{}, err
					}
					val = coerced
				} else {
					val = schema.NullValue()
				}
				row[colDef.Name] = val
			}
			if colDef.NotNull && val.IsNull() {
				return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("NOT NULL constraint failed for column %q", colDef.Name), sonaerr.ErrInvalidInput)
			}
		}

		var recordKey string
		if ts.PrimaryKey != "" {
			pkVal := row[ts.PrimaryKey]
			if pkVal.IsNull() {
				return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("PRIMARY KEY column %q cannot be NULL", ts.PrimaryKey), sonaerr.ErrInvalidInput)
			}
			recordKey = pkVal.String()
		} else {
			recordKey = backend.NextRowKey(dbName, s.Table)
			row["_rowid"] = schema.TextValue(recordKey)
		}

		if err := validateRowForeignKeys(backend, dbName, ts, row); err != nil {
			return Result{}, err
		}
		if err := backend.InsertRow(dbName, s.Table, recordKey, row); err != nil {
			return Result{}, err
		}
		inserted++
	}

	return Result{
		RowsAffected: inserted,
		Message:      fmt.Sprintf("%d row(s) inserted", inserted),
	}, nil
}

func execSelect(backend Backend, dbName string, s SelectStmt) (Result, error) {
	if err := requireDB(dbName); err != nil {
		return Result{}, err
	}
	ts, ok := backend.GetTableSchema(dbName, s.Table)
	if !ok {
		return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, s.Table), sonaerr.ErrTableNotFound)
	}
	if len(s.Joins) > 0 {
		return execJoinedSelect(backend, dbName, ts, s)
	}

	plan, entries, err := fetchCandidates(backend, dbName, s.Table, ts, s.Where)
	if err != nil {
		return Result{}, err
	}

	filtered := make([]RowEntry, 0, len(entries))
	for _, entry := range entries {
		if s.Where != nil {
			condVal, err := EvalExpr(s.Where, entry.Row)
			if err != nil {
				return Result{}, err
			}
			if !IsTruthy(condVal) {
				continue
			}
		}
		filtered = append(filtered, entry)
	}

	hasAgg := len(s.GroupBy) > 0 || selectItemsContainAggregate(s.Columns)
	if hasAgg {
		return execGroupedSelect(ts, s, filtered, plan.String())
	}

	if len(s.OrderBy) > 0 {
		sortRowEntries(filtered, s.OrderBy)
	}

	// Project columns.
	colNames, projExprs, err := expandSelectItems(ts, s.TableAlias, s.Columns)
	if err != nil {
		return Result{}, err
	}

	projectedRows := make([][]schema.Value, 0, len(filtered))
	for _, entry := range filtered {
		vals := make([]schema.Value, len(projExprs))
		for i, expr := range projExprs {
			v, err := EvalExpr(expr, entry.Row)
			if err != nil {
				return Result{}, err
			}
			vals[i] = v
		}
		projectedRows = append(projectedRows, vals)
	}

	if s.Distinct {
		projectedRows = deduplicateRows(projectedRows)
	}

	projectedRows = applyOffsetLimit(projectedRows, s.Offset, s.Limit)

	out := make([][]any, len(projectedRows))
	for i, r := range projectedRows {
		rowAny := make([]any, len(r))
		for j, cell := range r {
			rowAny[j] = cell.ToAny()
		}
		out[i] = rowAny
	}

	return Result{
		Columns:      colNames,
		Rows:         out,
		RowsAffected: len(out),
		Plan:         plan.String(),
	}, nil
}

func execGroupedSelect(ts schema.TableSchema, s SelectStmt, rows []RowEntry, planStr string) (Result, error) {
	// Resolve canonical group-by column names.
	groupCols := make([]string, len(s.GroupBy))
	for i, g := range s.GroupBy {
		lookup := g
		if dot := strings.IndexByte(g, '.'); dot >= 0 {
			prefix := g[:dot]
			if strings.EqualFold(prefix, ts.Table) || (s.TableAlias != "" && strings.EqualFold(prefix, s.TableAlias)) {
				lookup = g[dot+1:]
			}
		}
		colDef, ok := ts.Column(lookup)
		if !ok {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown GROUP BY column %q", g), sonaerr.ErrInvalidInput)
		}
		groupCols[i] = colDef.Name
	}
	return execGroupedSelectWithKeys(groupCols, s, rows, planStr)
}

func execGroupedSelectWithKeys(groupCols []string, s SelectStmt, rows []RowEntry, planStr string) (Result, error) {

	type groupBucket struct {
		keyVals []schema.Value
		rows    []RowEntry
	}

	var groupOrder []string
	buckets := make(map[string]*groupBucket)

	if len(groupCols) == 0 {
		// Global aggregation produces 1 group even if rows is empty.
		buckets[""] = &groupBucket{rows: rows}
		groupOrder = []string{""}
	} else {
		for _, entry := range rows {
			var kb strings.Builder
			kvals := make([]schema.Value, len(groupCols))
			for i, col := range groupCols {
				v, _ := lookupRowColumn(entry.Row, col)
				kvals[i] = v
				if i > 0 {
					kb.WriteByte('\x00')
				}
				kb.WriteString(string(v.Type))
				kb.WriteByte(':')
				kb.WriteString(v.String())
			}
			keyStr := kb.String()
			b, exists := buckets[keyStr]
			if !exists {
				b = &groupBucket{keyVals: kvals}
				buckets[keyStr] = b
				groupOrder = append(groupOrder, keyStr)
			}
			b.rows = append(b.rows, entry)
		}
	}

	colNames := make([]string, len(s.Columns))
	for i, item := range s.Columns {
		if item.Alias != "" {
			colNames[i] = item.Alias
		} else {
			colNames[i] = formatExprName(item.Expr)
		}
	}

	type groupResultRow struct {
		repRow schema.Row
		vals   []schema.Value
	}

	var resultRows []groupResultRow
	for _, keyStr := range groupOrder {
		b := buckets[keyStr]
		var repRow schema.Row
		if len(b.rows) > 0 {
			repRow = b.rows[0].Row
		} else {
			repRow = schema.Row{}
		}

		if s.Having != nil {
			hv, err := evalAggregateExpr(s.Having, b.rows, repRow)
			if err != nil {
				return Result{}, err
			}
			if !IsTruthy(hv) {
				continue
			}
		}

		vals := make([]schema.Value, len(s.Columns))
		for i, item := range s.Columns {
			v, err := evalAggregateExpr(item.Expr, b.rows, repRow)
			if err != nil {
				return Result{}, err
			}
			vals[i] = v
		}
		resultRows = append(resultRows, groupResultRow{repRow: repRow, vals: vals})
	}

	if len(s.OrderBy) > 0 {
		sort.SliceStable(resultRows, func(i, j int) bool {
			for _, ob := range s.OrderBy {
				lv, err1 := evalOrderExprForGroup(ob.Expr, colNames, resultRows[i].vals, resultRows[i].repRow)
				rv, err2 := evalOrderExprForGroup(ob.Expr, colNames, resultRows[j].vals, resultRows[j].repRow)
				if err1 != nil || err2 != nil {
					continue
				}
				cmp := schema.CompareValues(lv, rv)
				if cmp == 0 {
					continue
				}
				if ob.Desc {
					return cmp > 0
				}
				return cmp < 0
			}
			return false
		})
	}

	valMatrix := make([][]schema.Value, len(resultRows))
	for i, gr := range resultRows {
		valMatrix[i] = gr.vals
	}
	if s.Distinct {
		valMatrix = deduplicateRows(valMatrix)
	}
	valMatrix = applyOffsetLimit(valMatrix, s.Offset, s.Limit)

	out := make([][]any, len(valMatrix))
	for i, r := range valMatrix {
		rowAny := make([]any, len(r))
		for j, cell := range r {
			rowAny[j] = cell.ToAny()
		}
		out[i] = rowAny
	}

	return Result{
		Columns:      colNames,
		Rows:         out,
		RowsAffected: len(out),
		Plan:         planStr,
	}, nil
}

func evalOrderExprForGroup(expr Expr, colNames []string, projected []schema.Value, repRow schema.Row) (schema.Value, error) {
	if ce, ok := expr.(ColumnExpr); ok {
		for i, name := range colNames {
			if strings.EqualFold(name, ce.Name) {
				return projected[i], nil
			}
		}
	}
	return EvalExpr(expr, repRow)
}

func evalAggregateExpr(expr Expr, groupRows []RowEntry, repRow schema.Row) (schema.Value, error) {
	switch e := expr.(type) {
	case CallExpr:
		switch e.Name {
		case "COUNT", "SUM", "AVG", "MIN", "MAX":
			return computeAggregate(e, groupRows)
		}
	case BinaryExpr:
		lv, err := evalAggregateExpr(e.Left, groupRows, repRow)
		if err != nil {
			return schema.Value{}, err
		}
		rv, err := evalAggregateExpr(e.Right, groupRows, repRow)
		if err != nil {
			return schema.Value{}, err
		}
		// Reuse binary evaluator with a synthetic literal expression.
		return evalBinary(BinaryExpr{
			Left:  LiteralExpr{Value: lv},
			Op:    e.Op,
			Right: LiteralExpr{Value: rv},
		}, repRow)
	case UnaryExpr:
		rv, err := evalAggregateExpr(e.Right, groupRows, repRow)
		if err != nil {
			return schema.Value{}, err
		}
		return EvalExpr(UnaryExpr{Op: e.Op, Right: LiteralExpr{Value: rv}}, repRow)
	}
	return EvalExpr(expr, repRow)
}

func computeAggregate(c CallExpr, groupRows []RowEntry) (schema.Value, error) {
	if len(c.Args) != 1 {
		return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("%s expects 1 argument", c.Name), sonaerr.ErrInvalidInput)
	}

	if c.Name == "COUNT" {
		if _, isStar := c.Args[0].(StarExpr); isStar {
			return schema.IntValue(int64(len(groupRows))), nil
		}
		var cnt int64
		for _, entry := range groupRows {
			v, err := EvalExpr(c.Args[0], entry.Row)
			if err != nil {
				return schema.Value{}, err
			}
			if !v.IsNull() {
				cnt++
			}
		}
		return schema.IntValue(cnt), nil
	}

	var values []schema.Value
	for _, entry := range groupRows {
		v, err := EvalExpr(c.Args[0], entry.Row)
		if err != nil {
			return schema.Value{}, err
		}
		if !v.IsNull() {
			values = append(values, v)
		}
	}
	if len(values) == 0 {
		return schema.NullValue(), nil
	}

	switch c.Name {
	case "SUM":
		allInts := true
		var intSum int64
		var floatSum float64
		for _, v := range values {
			if !v.IsNumeric() {
				return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "SUM requires numeric column values", sonaerr.ErrInvalidInput)
			}
			if v.Type == schema.TypeInt {
				intSum += v.Int
				floatSum += float64(v.Int)
			} else {
				allInts = false
				floatSum += v.Float
			}
		}
		if allInts {
			return schema.IntValue(intSum), nil
		}
		return schema.FloatValue(floatSum), nil

	case "AVG":
		var sum float64
		for _, v := range values {
			f, ok := v.AsFloat()
			if !ok {
				return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "AVG requires numeric column values", sonaerr.ErrInvalidInput)
			}
			sum += f
		}
		return schema.FloatValue(sum / float64(len(values))), nil

	case "MIN":
		best := values[0]
		for _, v := range values[1:] {
			if schema.CompareValues(v, best) < 0 {
				best = v
			}
		}
		return best, nil

	case "MAX":
		best := values[0]
		for _, v := range values[1:] {
			if schema.CompareValues(v, best) > 0 {
				best = v
			}
		}
		return best, nil
	}

	return schema.Value{}, sonaerr.ErrInvalidInput
}

func execUpdate(backend Backend, dbName string, s UpdateStmt) (Result, error) {
	if err := requireDB(dbName); err != nil {
		return Result{}, err
	}
	ts, ok := backend.GetTableSchema(dbName, s.Table)
	if !ok {
		return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, s.Table), sonaerr.ErrTableNotFound)
	}

	// Validate assignment column names upfront.
	resolvedCols := make([]schema.ColumnDef, len(s.Assignments))
	for i, a := range s.Assignments {
		colDef, exists := ts.Column(a.Column)
		if !exists {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown column %q in table %q", a.Column, s.Table), sonaerr.ErrInvalidInput)
		}
		if colDef.PrimaryKey {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("updating PRIMARY KEY column %q is not supported in Phase 2", colDef.Name), sonaerr.ErrInvalidInput)
		}
		resolvedCols[i] = colDef
	}

	plan, entries, err := fetchCandidates(backend, dbName, s.Table, ts, s.Where)
	if err != nil {
		return Result{}, err
	}

	updated := 0
	for _, entry := range entries {
		if s.Where != nil {
			condVal, err := EvalExpr(s.Where, entry.Row)
			if err != nil {
				return Result{}, err
			}
			if !IsTruthy(condVal) {
				continue
			}
		}

		newRow := make(schema.Row, len(entry.Row))
		for k, v := range entry.Row {
			newRow[k] = v
		}
		for i, a := range s.Assignments {
			colDef := resolvedCols[i]
			val, err := EvalExpr(a.Value, entry.Row)
			if err != nil {
				return Result{}, err
			}
			coerced, err := schema.Coerce(val, colDef.Type)
			if err != nil {
				return Result{}, err
			}
			if colDef.NotNull && coerced.IsNull() {
				return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("NOT NULL constraint failed for column %q", colDef.Name), sonaerr.ErrInvalidInput)
			}
			newRow[colDef.Name] = coerced
		}

		if err := validateRowForeignKeys(backend, dbName, ts, newRow); err != nil {
			return Result{}, err
		}
		if err := ensureNoChildForeignKeyReferencesOnUpdate(backend, dbName, ts, entry.Row, newRow, entry.RecordKey); err != nil {
			return Result{}, err
		}
		if err := backend.UpdateRow(dbName, s.Table, entry.RecordKey, entry.Row, newRow); err != nil {
			return Result{}, err
		}
		updated++
	}

	return Result{
		RowsAffected: updated,
		Plan:         plan.String(),
		Message:      fmt.Sprintf("%d row(s) updated", updated),
	}, nil
}

func execDelete(backend Backend, dbName string, s DeleteStmt) (Result, error) {
	if err := requireDB(dbName); err != nil {
		return Result{}, err
	}
	ts, ok := backend.GetTableSchema(dbName, s.Table)
	if !ok {
		return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, s.Table), sonaerr.ErrTableNotFound)
	}

	plan, entries, err := fetchCandidates(backend, dbName, s.Table, ts, s.Where)
	if err != nil {
		return Result{}, err
	}

	deleted := 0
	for _, entry := range entries {
		if s.Where != nil {
			condVal, err := EvalExpr(s.Where, entry.Row)
			if err != nil {
				return Result{}, err
			}
			if !IsTruthy(condVal) {
				continue
			}
		}
		if err := ensureNoChildForeignKeyReferences(backend, dbName, s.Table, entry.Row, entry.RecordKey); err != nil {
			return Result{}, err
		}
		if err := backend.DeleteRow(dbName, s.Table, entry.RecordKey, entry.Row); err != nil {
			return Result{}, err
		}
		deleted++
	}

	return Result{
		RowsAffected: deleted,
		Plan:         plan.String(),
		Message:      fmt.Sprintf("%d row(s) deleted", deleted),
	}, nil
}

func execExplain(backend Backend, dbName string, inner Statement) (Result, error) {
	if err := requireDB(dbName); err != nil {
		return Result{}, err
	}
	var tableName string
	var where Expr
	switch s := inner.(type) {
	case SelectStmt:
		tableName, where = s.Table, s.Where
	case UpdateStmt:
		tableName, where = s.Table, s.Where
	case DeleteStmt:
		tableName, where = s.Table, s.Where
	default:
		return Result{
			Columns: []string{"plan"},
			Rows:    [][]any{{"DirectCommand"}},
			Plan:    "DirectCommand",
		}, nil
	}

	ts, ok := backend.GetTableSchema(dbName, tableName)
	if !ok {
		return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, tableName), sonaerr.ErrTableNotFound)
	}
	plan := PlanScan(tableName, ts, where, func(col string) (schema.IndexDef, bool) {
		return backend.FindIndexForColumn(dbName, tableName, col)
	})
	return Result{
		Columns:      []string{"plan"},
		Rows:         [][]any{{plan.String()}},
		RowsAffected: 1,
		Plan:         plan.String(),
	}, nil
}

func fetchCandidates(backend Backend, dbName, tableName string, ts schema.TableSchema, where Expr) (ScanPlan, []RowEntry, error) {
	plan := PlanScan(tableName, ts, where, func(col string) (schema.IndexDef, bool) {
		return backend.FindIndexForColumn(dbName, tableName, col)
	})

	switch plan.Type {
	case PlanIndexLookup:
		keys, err := backend.IndexSearchExact(dbName, tableName, plan.IndexDef.Name, *plan.ExactVal)
		if err != nil {
			return plan, nil, err
		}
		entries, err := materializeByKeys(backend, dbName, tableName, keys)
		return plan, entries, err

	case PlanIndexRangeScan:
		keys, err := backend.IndexSearchRange(dbName, tableName, plan.IndexDef.Name, plan.LowVal, plan.LowInc, plan.HighVal, plan.HighInc)
		if err != nil {
			return plan, nil, err
		}
		entries, err := materializeByKeys(backend, dbName, tableName, keys)
		return plan, entries, err

	default:
		entries, err := backend.ScanTableRows(dbName, tableName)
		return plan, entries, err
	}
}

func materializeByKeys(backend Backend, dbName, tableName string, keys []string) ([]RowEntry, error) {
	entries := make([]RowEntry, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		row, ok, err := backend.GetRowByKey(dbName, tableName, k)
		if err != nil {
			return nil, err
		}
		if ok {
			entries = append(entries, RowEntry{RecordKey: k, Row: row})
		}
	}
	return entries, nil
}

func sortRowEntries(entries []RowEntry, orderBy []OrderByItem) {
	sort.SliceStable(entries, func(i, j int) bool {
		for _, ob := range orderBy {
			lv, err1 := EvalExpr(ob.Expr, entries[i].Row)
			rv, err2 := EvalExpr(ob.Expr, entries[j].Row)
			if err1 != nil || err2 != nil {
				continue
			}
			cmp := schema.CompareValues(lv, rv)
			if cmp == 0 {
				continue
			}
			if ob.Desc {
				return cmp > 0
			}
			return cmp < 0
		}
		return false
	})
}

func expandSelectItems(ts schema.TableSchema, tableAlias string, items []SelectItem) ([]string, []Expr, error) {
	var names []string
	var exprs []Expr
	for _, item := range items {
		if star, isStar := item.Expr.(StarExpr); isStar {
			if star.Table != "" && !strings.EqualFold(star.Table, ts.Table) && (tableAlias == "" || !strings.EqualFold(star.Table, tableAlias)) {
				return nil, nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown table or alias %q in SELECT *", star.Table), sonaerr.ErrInvalidInput)
			}
			for _, col := range ts.Columns {
				names = append(names, col.Name)
				exprs = append(exprs, ColumnExpr{Name: col.Name})
			}
			continue
		}
		name := item.Alias
		if name == "" {
			name = formatExprName(item.Expr)
		}
		names = append(names, name)
		exprs = append(exprs, item.Expr)
	}
	return names, exprs, nil
}

func selectItemsContainAggregate(items []SelectItem) bool {
	for _, item := range items {
		if exprHasAggregate(item.Expr) {
			return true
		}
	}
	return false
}

func exprHasAggregate(expr Expr) bool {
	switch e := expr.(type) {
	case CallExpr:
		switch e.Name {
		case "COUNT", "SUM", "AVG", "MIN", "MAX":
			return true
		}
		for _, arg := range e.Args {
			if exprHasAggregate(arg) {
				return true
			}
		}
	case BinaryExpr:
		return exprHasAggregate(e.Left) || exprHasAggregate(e.Right)
	case UnaryExpr:
		return exprHasAggregate(e.Right)
	}
	return false
}

func formatExprName(expr Expr) string {
	switch e := expr.(type) {
	case ColumnExpr:
		return e.Name
	case CallExpr:
		return strings.ToLower(e.Name)
	case StarExpr:
		return "*"
	default:
		return "expr"
	}
}

func deduplicateRows(rows [][]schema.Value) [][]schema.Value {
	seen := make(map[string]struct{}, len(rows))
	out := make([][]schema.Value, 0, len(rows))
	for _, r := range rows {
		var kb strings.Builder
		for i, c := range r {
			if i > 0 {
				kb.WriteByte('\x00')
			}
			kb.WriteString(string(c.Type))
			kb.WriteByte(':')
			kb.WriteString(c.String())
		}
		key := kb.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, r)
	}
	return out
}

func applyOffsetLimit(rows [][]schema.Value, offset, limit *int) [][]schema.Value {
	start := 0
	if offset != nil && *offset > 0 {
		start = *offset
	}
	if start >= len(rows) {
		return nil
	}
	sliced := rows[start:]
	if limit != nil && *limit >= 0 && *limit < len(sliced) {
		sliced = sliced[:*limit]
	}
	return sliced
}

func requireDB(dbName string) error {
	if strings.TrimSpace(dbName) == "" {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "database name is required for this SQL statement", sonaerr.ErrInvalidInput)
	}
	return nil
}

func mustListIndexes(backend Backend, db, table string) []schema.IndexDef {
	list, err := backend.ListIndexes(db, table)
	if err != nil {
		return nil
	}
	return list
}
