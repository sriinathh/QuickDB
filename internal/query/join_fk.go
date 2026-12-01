package query

import (
	"fmt"
	"strings"
	"time"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// ExecuteWithParams parses a parameterized SQL query, binds positional parameters ($1..$N or ?), and executes it.
func ExecuteWithParams(backend Backend, dbName, sqlText string, params []schema.Value) (Result, error) {
	start := time.Now()
	stmt, err := Parse(sqlText)
	if err != nil {
		return Result{}, err
	}
	res, err := ExecuteStmtWithParams(backend, dbName, stmt, params)
	if err != nil {
		return Result{}, err
	}
	res.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return res, nil
}

// ExecuteStmtWithParams binds positional parameters into a pre-parsed Statement and executes it.
func ExecuteStmtWithParams(backend Backend, dbName string, stmt Statement, params []schema.Value) (Result, error) {
	start := time.Now()
	bound, err := bindStmtParams(stmt, params)
	if err != nil {
		return Result{}, err
	}
	res, err := executeStmt(backend, dbName, bound)
	if err != nil {
		return Result{}, err
	}
	res.DurationMs = float64(time.Since(start).Microseconds()) / 1000.0
	return res, nil
}

func bindStmtParams(stmt Statement, params []schema.Value) (Statement, error) {
	switch s := stmt.(type) {
	case SelectStmt:
		cols := make([]SelectItem, len(s.Columns))
		for i, c := range s.Columns {
			ex, err := bindExprParams(c.Expr, params)
			if err != nil {
				return nil, err
			}
			cols[i] = SelectItem{Expr: ex, Alias: c.Alias}
		}
		s.Columns = cols
		if len(s.Joins) > 0 {
			joins := make([]JoinClause, len(s.Joins))
			for i, j := range s.Joins {
				onExpr, err := bindExprParams(j.On, params)
				if err != nil {
					return nil, err
				}
				j.On = onExpr
				joins[i] = j
			}
			s.Joins = joins
		}
		if s.Where != nil {
			w, err := bindExprParams(s.Where, params)
			if err != nil {
				return nil, err
			}
			s.Where = w
		}
		if s.Having != nil {
			h, err := bindExprParams(s.Having, params)
			if err != nil {
				return nil, err
			}
			s.Having = h
		}
		if len(s.OrderBy) > 0 {
			obs := make([]OrderByItem, len(s.OrderBy))
			for i, ob := range s.OrderBy {
				ex, err := bindExprParams(ob.Expr, params)
				if err != nil {
					return nil, err
				}
				obs[i] = OrderByItem{Expr: ex, Desc: ob.Desc}
			}
			s.OrderBy = obs
		}
		return s, nil

	case InsertStmt:
		rows := make([][]Expr, len(s.Rows))
		for i, r := range s.Rows {
			boundRow := make([]Expr, len(r))
			for j, ex := range r {
				b, err := bindExprParams(ex, params)
				if err != nil {
					return nil, err
				}
				boundRow[j] = b
			}
			rows[i] = boundRow
		}
		s.Rows = rows
		return s, nil

	case UpdateStmt:
		assigns := make([]Assignment, len(s.Assignments))
		for i, a := range s.Assignments {
			b, err := bindExprParams(a.Value, params)
			if err != nil {
				return nil, err
			}
			assigns[i] = Assignment{Column: a.Column, Value: b}
		}
		s.Assignments = assigns
		if s.Where != nil {
			w, err := bindExprParams(s.Where, params)
			if err != nil {
				return nil, err
			}
			s.Where = w
		}
		return s, nil

	case DeleteStmt:
		if s.Where != nil {
			w, err := bindExprParams(s.Where, params)
			if err != nil {
				return nil, err
			}
			s.Where = w
		}
		return s, nil

	case ExplainStmt:
		inner, err := bindStmtParams(s.Inner, params)
		if err != nil {
			return nil, err
		}
		s.Inner = inner
		return s, nil

	default:
		return stmt, nil
	}
}

func bindExprParams(expr Expr, params []schema.Value) (Expr, error) {
	if expr == nil {
		return nil, nil
	}
	switch e := expr.(type) {
	case ParamExpr:
		if e.Index <= 0 || e.Index > len(params) {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("missing parameter $%d", e.Index), sonaerr.ErrInvalidInput)
		}
		return LiteralExpr{Value: params[e.Index-1]}, nil
	case UnaryExpr:
		r, err := bindExprParams(e.Right, params)
		if err != nil {
			return nil, err
		}
		e.Right = r
		return e, nil
	case BinaryExpr:
		l, err := bindExprParams(e.Left, params)
		if err != nil {
			return nil, err
		}
		r, err := bindExprParams(e.Right, params)
		if err != nil {
			return nil, err
		}
		e.Left = l
		e.Right = r
		return e, nil
	case IsNullExpr:
		inner, err := bindExprParams(e.Expr, params)
		if err != nil {
			return nil, err
		}
		e.Expr = inner
		return e, nil
	case InExpr:
		target, err := bindExprParams(e.Expr, params)
		if err != nil {
			return nil, err
		}
		list := make([]Expr, len(e.List))
		for i, item := range e.List {
			b, err := bindExprParams(item, params)
			if err != nil {
				return nil, err
			}
			list[i] = b
		}
		e.Expr = target
		e.List = list
		return e, nil
	case BetweenExpr:
		target, err := bindExprParams(e.Expr, params)
		if err != nil {
			return nil, err
		}
		low, err := bindExprParams(e.Low, params)
		if err != nil {
			return nil, err
		}
		high, err := bindExprParams(e.High, params)
		if err != nil {
			return nil, err
		}
		e.Expr = target
		e.Low = low
		e.High = high
		return e, nil
	case CallExpr:
		args := make([]Expr, len(e.Args))
		for i, a := range e.Args {
			b, err := bindExprParams(a, params)
			if err != nil {
				return nil, err
			}
			args[i] = b
		}
		e.Args = args
		return e, nil
	default:
		return expr, nil
	}
}

// validateForeignKeyDefs verifies that referenced tables and columns exist when creating a table.
func validateForeignKeyDefs(backend Backend, dbName string, ts schema.TableSchema) error {
	for _, fk := range ts.ForeignKeys {
		var refTS schema.TableSchema
		if strings.EqualFold(fk.RefTable, ts.Table) {
			refTS = ts
		} else {
			found, ok := backend.GetTableSchema(dbName, fk.RefTable)
			if !ok {
				return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("foreign key references unknown table %q", fk.RefTable), sonaerr.ErrInvalidInput)
			}
			refTS = found
		}
		if _, ok := refTS.Column(fk.RefColumn); !ok {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("foreign key references unknown column %q.%q", fk.RefTable, fk.RefColumn), sonaerr.ErrInvalidInput)
		}
	}
	return nil
}

func validateRowForeignKeys(backend Backend, dbName string, ts schema.TableSchema, row schema.Row) error {
	for _, fk := range ts.ForeignKeys {
		val, present := row[fk.Column]
		if !present || val.IsNull() {
			continue
		}
		exists, err := rowWithColumnValueExists(backend, dbName, fk.RefTable, fk.RefColumn, val, "")
		if err != nil {
			return err
		}
		if !exists {
			return sonaerr.Wrap(
				sonaerr.CodeInvalidInput,
				fmt.Sprintf("foreign key constraint failed: %s(%s)=%s not found in %s(%s)", ts.Table, fk.Column, val.String(), fk.RefTable, fk.RefColumn),
				sonaerr.ErrInvalidInput,
			)
		}
	}
	return nil
}

func ensureNoChildForeignKeyReferences(backend Backend, dbName, parentTable string, oldRow schema.Row, excludeSelfKey string) error {
	tables, err := backend.ListTables(dbName)
	if err != nil {
		return err
	}
	for _, tbl := range tables {
		childTS, ok := backend.GetTableSchema(dbName, tbl)
		if !ok || len(childTS.ForeignKeys) == 0 {
			continue
		}
		for _, fk := range childTS.ForeignKeys {
			if !strings.EqualFold(fk.RefTable, parentTable) {
				continue
			}
			parentVal, ok := oldRow[fk.RefColumn]
			if !ok || parentVal.IsNull() {
				continue
			}
			skipKey := ""
			if strings.EqualFold(childTS.Table, parentTable) {
				skipKey = excludeSelfKey
			}
			referenced, err := rowWithColumnValueExists(backend, dbName, childTS.Table, fk.Column, parentVal, skipKey)
			if err != nil {
				return err
			}
			if referenced {
				return sonaerr.Wrap(
					sonaerr.CodeInvalidInput,
					fmt.Sprintf("foreign key constraint violation: %s(%s) still references %s(%s)=%s", childTS.Table, fk.Column, parentTable, fk.RefColumn, parentVal.String()),
					sonaerr.ErrInvalidInput,
				)
			}
		}
	}
	return nil
}

func ensureNoChildForeignKeyReferencesOnUpdate(backend Backend, dbName string, ts schema.TableSchema, oldRow, newRow schema.Row, recordKey string) error {
	tables, err := backend.ListTables(dbName)
	if err != nil {
		return err
	}
	for _, tbl := range tables {
		childTS, ok := backend.GetTableSchema(dbName, tbl)
		if !ok || len(childTS.ForeignKeys) == 0 {
			continue
		}
		for _, fk := range childTS.ForeignKeys {
			if !strings.EqualFold(fk.RefTable, ts.Table) {
				continue
			}
			oldVal := oldRow[fk.RefColumn]
			newVal := newRow[fk.RefColumn]
			if oldVal.IsNull() || schema.CompareValues(oldVal, newVal) == 0 {
				continue
			}
			skipKey := ""
			if strings.EqualFold(childTS.Table, ts.Table) {
				skipKey = recordKey
			}
			referenced, err := rowWithColumnValueExists(backend, dbName, childTS.Table, fk.Column, oldVal, skipKey)
			if err != nil {
				return err
			}
			if referenced {
				return sonaerr.Wrap(
					sonaerr.CodeInvalidInput,
					fmt.Sprintf("foreign key constraint violation: cannot change %s.%s=%s while referenced by %s(%s)", ts.Table, fk.RefColumn, oldVal.String(), childTS.Table, fk.Column),
					sonaerr.ErrInvalidInput,
				)
			}
		}
	}
	return nil
}

func rowWithColumnValueExists(backend Backend, dbName, table, col string, target schema.Value, skipKey string) (bool, error) {
	if idxDef, hasIdx := backend.FindIndexForColumn(dbName, table, col); hasIdx {
		keys, err := backend.IndexSearchExact(dbName, table, idxDef.Name, target)
		if err != nil {
			return false, err
		}
		for _, k := range keys {
			if skipKey != "" && k == skipKey {
				continue
			}
			if _, ok, err := backend.GetRowByKey(dbName, table, k); err == nil && ok {
				return true, nil
			}
		}
		return false, nil
	}

	entries, err := backend.ScanTableRows(dbName, table)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if skipKey != "" && entry.RecordKey == skipKey {
			continue
		}
		v, ok := entry.Row[col]
		if !ok || v.IsNull() {
			continue
		}
		if schema.CompareValues(v, target) == 0 {
			return true, nil
		}
	}
	return false, nil
}

type joinedTableInfo struct {
	alias  string
	table  string
	schema schema.TableSchema
	rows   []RowEntry
}

func execJoinedSelect(backend Backend, dbName string, leftSchema schema.TableSchema, s SelectStmt) (Result, error) {
	leftAlias := s.TableAlias
	if leftAlias == "" {
		leftAlias = s.Table
	}
	leftRows, err := backend.ScanTableRows(dbName, s.Table)
	if err != nil {
		return Result{}, err
	}

	tables := make([]joinedTableInfo, 0, 1+len(s.Joins))
	tables = append(tables, joinedTableInfo{
		alias:  leftAlias,
		table:  s.Table,
		schema: leftSchema,
		rows:   leftRows,
	})

	for _, j := range s.Joins {
		rightSchema, ok := backend.GetTableSchema(dbName, j.Table)
		if !ok {
			return Result{}, sonaerr.Wrap(sonaerr.CodeNotFound, fmt.Sprintf("table %q.%q not found", dbName, j.Table), sonaerr.ErrTableNotFound)
		}
		rightRows, err := backend.ScanTableRows(dbName, j.Table)
		if err != nil {
			return Result{}, err
		}
		alias := j.Alias
		if alias == "" {
			alias = j.Table
		}
		tables = append(tables, joinedTableInfo{
			alias:  alias,
			table:  j.Table,
			schema: rightSchema,
			rows:   rightRows,
		})
	}

	current := make([][]schema.Row, len(leftRows))
	for i, lr := range leftRows {
		current[i] = []schema.Row{lr.Row}
	}

	planParts := []string{fmt.Sprintf("SeqScan(%s)", s.Table)}
	for ji, j := range s.Joins {
		joinType := strings.ToUpper(j.Type)
		if joinType == "" {
			joinType = "INNER"
		}
		planParts = append(planParts, fmt.Sprintf("%sJoin(%s)", joinType, j.Table))
		rightInfo := tables[ji+1]
		activeTables := tables[:ji+2]
		next := make([][]schema.Row, 0, len(current))

		for _, prefix := range current {
			matched := false
			for _, rightEntry := range rightInfo.rows {
				cand := make([]schema.Row, len(prefix)+1)
				copy(cand, prefix)
				cand[len(prefix)] = rightEntry.Row
				composite := buildCompositeRow(activeTables, cand)

				okMatch := true
				if j.On != nil {
					v, err := EvalExpr(j.On, composite)
					if err != nil {
						return Result{}, err
					}
					okMatch = IsTruthy(v)
				}
				if okMatch {
					next = append(next, cand)
					matched = true
				}
			}
			if !matched && joinType == "LEFT" {
				nullRow := make(schema.Row, len(rightInfo.schema.Columns))
				for _, col := range rightInfo.schema.Columns {
					nullRow[col.Name] = schema.NullValue()
				}
				cand := make([]schema.Row, len(prefix)+1)
				copy(cand, prefix)
				cand[len(prefix)] = nullRow
				next = append(next, cand)
			}
		}
		current = next
	}

	filtered := make([]RowEntry, 0, len(current))
	for i, rowSlice := range current {
		composite := buildCompositeRow(tables, rowSlice)
		if s.Where != nil {
			condVal, err := EvalExpr(s.Where, composite)
			if err != nil {
				return Result{}, err
			}
			if !IsTruthy(condVal) {
				continue
			}
		}
		filtered = append(filtered, RowEntry{
			RecordKey: fmt.Sprintf("join:%d", i),
			Row:       composite,
		})
	}

	planStr := strings.Join(planParts, " -> ")
	hasAgg := len(s.GroupBy) > 0 || selectItemsContainAggregate(s.Columns)
	if hasAgg {
		return execGroupedJoinedSelect(tables, s, filtered, planStr)
	}

	if len(s.OrderBy) > 0 {
		sortRowEntries(filtered, s.OrderBy)
	}

	colNames, projExprs, err := expandJoinedSelectItems(tables, s.Columns)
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
		Plan:         planStr,
	}, nil
}

func buildCompositeRow(tables []joinedTableInfo, rowSlice []schema.Row) schema.Row {
	colCounts := make(map[string]int)
	for _, t := range tables {
		for _, col := range t.schema.Columns {
			colCounts[strings.ToLower(col.Name)]++
		}
	}

	out := make(schema.Row, len(tables)*4)
	for ti, t := range tables {
		r := rowSlice[ti]
		for _, col := range t.schema.Columns {
			val, ok := r[col.Name]
			if !ok {
				val = schema.NullValue()
			}
			out[t.alias+"."+col.Name] = val
			if !strings.EqualFold(t.alias, t.table) {
				// Also expose table.col when table name itself is unique across joined tables.
				out[t.table+"."+col.Name] = val
			}
			if colCounts[strings.ToLower(col.Name)] == 1 {
				out[col.Name] = val
			}
		}
	}
	return out
}

func expandJoinedSelectItems(tables []joinedTableInfo, items []SelectItem) ([]string, []Expr, error) {
	var names []string
	var exprs []Expr
	for _, item := range items {
		if star, isStar := item.Expr.(StarExpr); isStar {
			if star.Table != "" {
				matched := false
				for _, t := range tables {
					if strings.EqualFold(t.alias, star.Table) || strings.EqualFold(t.table, star.Table) {
						matched = true
						for _, col := range t.schema.Columns {
							names = append(names, col.Name)
							exprs = append(exprs, ColumnExpr{Table: t.alias, Name: col.Name})
						}
						break
					}
				}
				if !matched {
					return nil, nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown table or alias %q in SELECT *", star.Table), sonaerr.ErrInvalidInput)
				}
				continue
			}
			for _, t := range tables {
				for _, col := range t.schema.Columns {
					names = append(names, t.alias+"."+col.Name)
					exprs = append(exprs, ColumnExpr{Table: t.alias, Name: col.Name})
				}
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

func execGroupedJoinedSelect(tables []joinedTableInfo, s SelectStmt, rows []RowEntry, planStr string) (Result, error) {
	// Resolve canonical GROUP BY keys against joined tables.
	groupKeys := make([]string, len(s.GroupBy))
	for i, g := range s.GroupBy {
		resolved, ok := resolveJoinedGroupColumn(tables, g)
		if !ok {
			return Result{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown GROUP BY column %q", g), sonaerr.ErrInvalidInput)
		}
		groupKeys[i] = resolved
	}
	return execGroupedSelectWithKeys(groupKeys, s, rows, planStr)
}

func resolveJoinedGroupColumn(tables []joinedTableInfo, col string) (string, bool) {
	if dot := strings.IndexByte(col, '.'); dot >= 0 {
		tblPart := col[:dot]
		colPart := col[dot+1:]
		for _, t := range tables {
			if strings.EqualFold(t.alias, tblPart) || strings.EqualFold(t.table, tblPart) {
				if colDef, ok := t.schema.Column(colPart); ok {
					return t.alias + "." + colDef.Name, true
				}
			}
		}
		return "", false
	}
	matches := make([]string, 0, 1)
	for _, t := range tables {
		if colDef, ok := t.schema.Column(col); ok {
			matches = append(matches, t.alias+"."+colDef.Name)
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return "", false
}
