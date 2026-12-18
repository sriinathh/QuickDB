package query

import (
	"fmt"

	"github.com/quickdb/quick-db/internal/schema"
)

// PlanType identifies the physical access path chosen by the query planner.
type PlanType string

const (
	PlanSeqScan        PlanType = "SeqScan"
	PlanIndexLookup    PlanType = "IndexLookup"
	PlanIndexRangeScan PlanType = "IndexRangeScan"
)

// ScanPlan describes how rows for a table scan will be retrieved.
type ScanPlan struct {
	Type      PlanType
	Table     string
	IndexDef  schema.IndexDef
	ExactVal  *schema.Value
	LowVal    *schema.Value
	LowInc    bool
	HighVal   *schema.Value
	HighInc   bool
}

// String renders a concise human-readable plan summary for EXPLAIN and diagnostics.
func (p ScanPlan) String() string {
	switch p.Type {
	case PlanIndexLookup:
		return fmt.Sprintf("IndexLookup(%s on %s.%s = %s)", p.IndexDef.Name, p.Table, p.IndexDef.Column, p.ExactVal.String())
	case PlanIndexRangeScan:
		lowStr := "-inf"
		if p.LowVal != nil {
			op := ">"
			if p.LowInc {
				op = ">="
			}
			lowStr = fmt.Sprintf("%s %s", op, p.LowVal.String())
		}
		highStr := "+inf"
		if p.HighVal != nil {
			op := "<"
			if p.HighInc {
				op = "<="
			}
			highStr = fmt.Sprintf("%s %s", op, p.HighVal.String())
		}
		return fmt.Sprintf("IndexRangeScan(%s on %s.%s [%s, %s])", p.IndexDef.Name, p.Table, p.IndexDef.Column, lowStr, highStr)
	default:
		return fmt.Sprintf("SeqScan(%s)", p.Table)
	}
}

// PlanScan inspects WHERE predicates and selects a B+ Tree index access path when beneficial.
func PlanScan(
	tableName string,
	ts schema.TableSchema,
	where Expr,
	findIndex func(col string) (schema.IndexDef, bool),
) ScanPlan {
	seq := ScanPlan{Type: PlanSeqScan, Table: tableName}
	if where == nil || findIndex == nil {
		return seq
	}

	conjuncts := splitAndConjuncts(where)

	// Pass 1: Look for exact equality on an indexed column (prefer Primary/Unique).
	var bestExact *ScanPlan
	for _, c := range conjuncts {
		colName, op, litVal, ok := extractSimpleComparison(c)
		if !ok || op != "=" {
			continue
		}
		colDef, colExists := ts.Column(colName)
		if !colExists {
			continue
		}
		idxDef, hasIdx := findIndex(colDef.Name)
		if !hasIdx {
			continue
		}
		coerced, err := schema.Coerce(litVal, colDef.Type)
		if err != nil {
			continue
		}
		if coerced.IsNull() {
			continue
		}
		candidate := ScanPlan{
			Type:     PlanIndexLookup,
			Table:    tableName,
			IndexDef: idxDef,
			ExactVal: &coerced,
		}
		if bestExact == nil || (idxDef.Primary && !bestExact.IndexDef.Primary) || (idxDef.Unique && !bestExact.IndexDef.Unique && !bestExact.IndexDef.Primary) {
			bestExact = &candidate
		}
	}
	if bestExact != nil {
		return *bestExact
	}

	// Pass 2: Look for bounded range predicates (>, >=, <, <=, BETWEEN) on an indexed column.
	rangePlans := make(map[string]*ScanPlan)
	for _, c := range conjuncts {
		if be, ok := c.(BetweenExpr); ok && !be.Not {
			colExpr, isCol := be.Expr.(ColumnExpr)
			lowLit, isLow := extractConstantLiteral(be.Low)
			highLit, isHigh := extractConstantLiteral(be.High)
			if isCol && isLow && isHigh {
				colDef, colExists := ts.Column(colExpr.Name)
				if !colExists {
					continue
				}
				idxDef, hasIdx := findIndex(colDef.Name)
				if !hasIdx {
					continue
				}
				lv, err1 := schema.Coerce(lowLit, colDef.Type)
				hv, err2 := schema.Coerce(highLit, colDef.Type)
				if err1 == nil && err2 == nil && !lv.IsNull() && !hv.IsNull() {
					return ScanPlan{
						Type:     PlanIndexRangeScan,
						Table:    tableName,
						IndexDef: idxDef,
						LowVal:   &lv,
						LowInc:   true,
						HighVal:  &hv,
						HighInc:  true,
					}
				}
			}
			continue
		}

		colName, op, litVal, ok := extractSimpleComparison(c)
		if !ok || (op != ">" && op != ">=" && op != "<" && op != "<=") {
			continue
		}
		colDef, colExists := ts.Column(colName)
		if !colExists {
			continue
		}
		idxDef, hasIdx := findIndex(colDef.Name)
		if !hasIdx {
			continue
		}
		coerced, err := schema.Coerce(litVal, colDef.Type)
		if err != nil || coerced.IsNull() {
			continue
		}

		rp, exists := rangePlans[colDef.Name]
		if !exists {
			rp = &ScanPlan{
				Type:     PlanIndexRangeScan,
				Table:    tableName,
				IndexDef: idxDef,
			}
			rangePlans[colDef.Name] = rp
		}
		switch op {
		case ">":
			v := coerced
			rp.LowVal = &v
			rp.LowInc = false
		case ">=":
			v := coerced
			rp.LowVal = &v
			rp.LowInc = true
		case "<":
			v := coerced
			rp.HighVal = &v
			rp.HighInc = false
		case "<=":
			v := coerced
			rp.HighVal = &v
			rp.HighInc = true
		}
	}

	var bestRange *ScanPlan
	for _, rp := range rangePlans {
		if bestRange == nil ||
			(rp.LowVal != nil && rp.HighVal != nil && (bestRange.LowVal == nil || bestRange.HighVal == nil)) ||
			(rp.IndexDef.Primary && !bestRange.IndexDef.Primary) {
			bestRange = rp
		}
	}
	if bestRange != nil {
		return *bestRange
	}

	return seq
}

func splitAndConjuncts(expr Expr) []Expr {
	if be, ok := expr.(BinaryExpr); ok && be.Op == "AND" {
		left := splitAndConjuncts(be.Left)
		right := splitAndConjuncts(be.Right)
		return append(left, right...)
	}
	return []Expr{expr}
}

func extractSimpleComparison(expr Expr) (string, string, schema.Value, bool) {
	be, ok := expr.(BinaryExpr)
	if !ok {
		return "", "", schema.Value{}, false
	}
	switch be.Op {
	case "=", ">", ">=", "<", "<=":
	default:
		return "", "", schema.Value{}, false
	}

	if ce, ok := be.Left.(ColumnExpr); ok {
		if val, ok := extractConstantLiteral(be.Right); ok {
			return ce.Name, be.Op, val, true
		}
	}
	if ce, ok := be.Right.(ColumnExpr); ok {
		if val, ok := extractConstantLiteral(be.Left); ok {
			return ce.Name, flipOp(be.Op), val, true
		}
	}
	return "", "", schema.Value{}, false
}

func extractConstantLiteral(expr Expr) (schema.Value, bool) {
	switch e := expr.(type) {
	case LiteralExpr:
		return e.Value, true
	case UnaryExpr:
		if v, err := evalUnaryLiteral(e); err == nil {
			return v, true
		}
	}
	return schema.Value{}, false
}

func flipOp(op string) string {
	switch op {
	case "<":
		return ">"
	case "<=":
		return ">="
	case ">":
		return "<"
	case ">=":
		return "<="
	default:
		return op
	}
}
