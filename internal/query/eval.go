package query

import (
	"fmt"
	"strings"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// EvalExpr evaluates a scalar SQL expression against a single row.
func EvalExpr(expr Expr, row schema.Row) (schema.Value, error) {
	return EvalExprWithParams(expr, row, nil)
}

// EvalExprWithParams evaluates a scalar SQL expression against a single row with positional parameters ($1..$N).
func EvalExprWithParams(expr Expr, row schema.Row, params []schema.Value) (schema.Value, error) {
	switch e := expr.(type) {
	case LiteralExpr:
		return e.Value, nil

	case ParamExpr:
		if e.Index <= 0 || e.Index > len(params) {
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("missing parameter $%d", e.Index), sonaerr.ErrInvalidInput)
		}
		return params[e.Index-1], nil

	case ColumnExpr:
		if e.Table != "" {
			if val, ok := lookupRowColumn(row, e.Table+"."+e.Name); ok {
				return val, nil
			}
			// In single-table queries rows may not be prefixed; fall back only if row has no qualified keys.
			if !rowHasQualifiedKeys(row) {
				if val, ok := lookupRowColumn(row, e.Name); ok {
					return val, nil
				}
			}
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown column %q.%q", e.Table, e.Name), sonaerr.ErrInvalidInput)
		}
		if val, ok := lookupRowColumn(row, e.Name); ok {
			return val, nil
		}
		return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown column %q", e.Name), sonaerr.ErrInvalidInput)

	case UnaryExpr:
		val, err := EvalExprWithParams(e.Right, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		switch e.Op {
		case "NOT":
			if val.IsNull() {
				return schema.NullValue(), nil
			}
			return schema.BoolValue(!IsTruthy(val)), nil
		case "-":
			if val.IsNull() {
				return schema.NullValue(), nil
			}
			if val.Type == schema.TypeInt {
				return schema.IntValue(-val.Int), nil
			}
			if val.Type == schema.TypeFloat {
				return schema.FloatValue(-val.Float), nil
			}
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "unary '-' requires a numeric operand", sonaerr.ErrInvalidInput)
		case "+":
			if val.IsNull() {
				return schema.NullValue(), nil
			}
			if val.IsNumeric() {
				return val, nil
			}
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "unary '+' requires a numeric operand", sonaerr.ErrInvalidInput)
		default:
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported unary operator %q", e.Op), sonaerr.ErrInvalidInput)
		}

	case IsNullExpr:
		val, err := EvalExprWithParams(e.Expr, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		res := val.IsNull()
		if e.Not {
			res = !res
		}
		return schema.BoolValue(res), nil

	case InExpr:
		target, err := EvalExprWithParams(e.Expr, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if target.IsNull() {
			return schema.NullValue(), nil
		}
		hasNull := false
		for _, itemExpr := range e.List {
			itemVal, err := EvalExprWithParams(itemExpr, row, params)
			if err != nil {
				return schema.Value{}, err
			}
			if itemVal.IsNull() {
				hasNull = true
				continue
			}
			if schema.CompareValues(target, itemVal) == 0 {
				return schema.BoolValue(!e.Not), nil
			}
		}
		if hasNull {
			return schema.NullValue(), nil
		}
		return schema.BoolValue(e.Not), nil

	case BetweenExpr:
		target, err := EvalExprWithParams(e.Expr, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		low, err := EvalExprWithParams(e.Low, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		high, err := EvalExprWithParams(e.High, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if target.IsNull() || low.IsNull() || high.IsNull() {
			return schema.NullValue(), nil
		}
		inRange := schema.CompareValues(target, low) >= 0 && schema.CompareValues(target, high) <= 0
		if e.Not {
			inRange = !inRange
		}
		return schema.BoolValue(inRange), nil

	case BinaryExpr:
		return evalBinaryWithParams(e, row, params)

	case CallExpr:
		return evalScalarCallWithParams(e, row, params)

	default:
		return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "unsupported expression node", sonaerr.ErrInvalidInput)
	}
}

func evalBinary(e BinaryExpr, row schema.Row) (schema.Value, error) {
	return evalBinaryWithParams(e, row, nil)
}

func evalBinaryWithParams(e BinaryExpr, row schema.Row, params []schema.Value) (schema.Value, error) {
	switch e.Op {
	case "AND":
		lv, err := EvalExprWithParams(e.Left, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if !lv.IsNull() && !IsTruthy(lv) {
			return schema.BoolValue(false), nil
		}
		rv, err := EvalExprWithParams(e.Right, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if !rv.IsNull() && !IsTruthy(rv) {
			return schema.BoolValue(false), nil
		}
		if lv.IsNull() || rv.IsNull() {
			return schema.NullValue(), nil
		}
		return schema.BoolValue(true), nil

	case "OR":
		lv, err := EvalExprWithParams(e.Left, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if !lv.IsNull() && IsTruthy(lv) {
			return schema.BoolValue(true), nil
		}
		rv, err := EvalExprWithParams(e.Right, row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if !rv.IsNull() && IsTruthy(rv) {
			return schema.BoolValue(true), nil
		}
		if lv.IsNull() || rv.IsNull() {
			return schema.NullValue(), nil
		}
		return schema.BoolValue(false), nil
	}

	lv, err := EvalExprWithParams(e.Left, row, params)
	if err != nil {
		return schema.Value{}, err
	}
	rv, err := EvalExprWithParams(e.Right, row, params)
	if err != nil {
		return schema.Value{}, err
	}

	if lv.IsNull() || rv.IsNull() {
		return schema.NullValue(), nil
	}

	switch e.Op {
	case "=", "!=", "<", "<=", ">", ">=":
		cmp := schema.CompareValues(lv, rv)
		switch e.Op {
		case "=":
			return schema.BoolValue(cmp == 0), nil
		case "!=":
			return schema.BoolValue(cmp != 0), nil
		case "<":
			return schema.BoolValue(cmp < 0), nil
		case "<=":
			return schema.BoolValue(cmp <= 0), nil
		case ">":
			return schema.BoolValue(cmp > 0), nil
		case ">=":
			return schema.BoolValue(cmp >= 0), nil
		}

	case "LIKE":
		return schema.BoolValue(matchLike(lv.String(), rv.String())), nil

	case "+", "-", "*", "/":
		return evalArithmetic(e.Op, lv, rv)
	}

	return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported binary operator %q", e.Op), sonaerr.ErrInvalidInput)
}

func evalArithmetic(op string, lv, rv schema.Value) (schema.Value, error) {
	if !lv.IsNumeric() || !rv.IsNumeric() {
		return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("operator %q requires numeric operands", op), sonaerr.ErrInvalidInput)
	}
	if lv.Type == schema.TypeInt && rv.Type == schema.TypeInt {
		switch op {
		case "+":
			return schema.IntValue(lv.Int + rv.Int), nil
		case "-":
			return schema.IntValue(lv.Int - rv.Int), nil
		case "*":
			return schema.IntValue(lv.Int * rv.Int), nil
		case "/":
			if rv.Int == 0 {
				return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "division by zero", sonaerr.ErrInvalidInput)
			}
			return schema.IntValue(lv.Int / rv.Int), nil
		}
	}

	lf, _ := lv.AsFloat()
	rf, _ := rv.AsFloat()
	switch op {
	case "+":
		return schema.FloatValue(lf + rf), nil
	case "-":
		return schema.FloatValue(lf - rf), nil
	case "*":
		return schema.FloatValue(lf * rf), nil
	case "/":
		if rf == 0 {
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "division by zero", sonaerr.ErrInvalidInput)
		}
		return schema.FloatValue(lf / rf), nil
	}
	return schema.Value{}, sonaerr.ErrInvalidInput
}

func evalScalarCallWithParams(c CallExpr, row schema.Row, params []schema.Value) (schema.Value, error) {
	switch c.Name {
	case "LOWER":
		if len(c.Args) != 1 {
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "LOWER expects 1 argument", sonaerr.ErrInvalidInput)
		}
		v, err := EvalExprWithParams(c.Args[0], row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if v.IsNull() {
			return schema.NullValue(), nil
		}
		return schema.TextValue(strings.ToLower(v.String())), nil

	case "UPPER":
		if len(c.Args) != 1 {
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "UPPER expects 1 argument", sonaerr.ErrInvalidInput)
		}
		v, err := EvalExprWithParams(c.Args[0], row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if v.IsNull() {
			return schema.NullValue(), nil
		}
		return schema.TextValue(strings.ToUpper(v.String())), nil

	case "LENGTH":
		if len(c.Args) != 1 {
			return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "LENGTH expects 1 argument", sonaerr.ErrInvalidInput)
		}
		v, err := EvalExprWithParams(c.Args[0], row, params)
		if err != nil {
			return schema.Value{}, err
		}
		if v.IsNull() {
			return schema.NullValue(), nil
		}
		return schema.IntValue(int64(len([]rune(v.String())))), nil

	case "COALESCE":
		for _, arg := range c.Args {
			v, err := EvalExprWithParams(arg, row, params)
			if err != nil {
				return schema.Value{}, err
			}
			if !v.IsNull() {
				return v, nil
			}
		}
		return schema.NullValue(), nil

	default:
		return schema.Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unknown function %q", c.Name), sonaerr.ErrInvalidInput)
	}
}

// IsTruthy returns true only when a Value is boolean true.
func IsTruthy(v schema.Value) bool {
	return v.Type == schema.TypeBool && v.Bool
}

func rowHasQualifiedKeys(row schema.Row) bool {
	for k := range row {
		if strings.ContainsRune(k, '.') {
			return true
		}
	}
	return false
}

func lookupRowColumn(row schema.Row, name string) (schema.Value, bool) {
	if val, ok := row[name]; ok {
		return val, true
	}
	for k, v := range row {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return schema.Value{}, false
}

// matchLike implements SQL LIKE pattern matching ('%' matches 0+ runes, '_' matches 1 rune).
func matchLike(text, pattern string) bool {
	s := []rune(text)
	p := []rune(pattern)

	si, pi := 0, 0
	starIdx, matchIdx := -1, 0

	for si < len(s) {
		if pi < len(p) && (p[pi] == '_' || p[pi] == s[si]) {
			si++
			pi++
			continue
		}
		if pi < len(p) && p[pi] == '%' {
			starIdx = pi
			matchIdx = si
			pi++
			continue
		}
		if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
			continue
		}
		return false
	}

	for pi < len(p) && p[pi] == '%' {
		pi++
	}
	return pi == len(p)
}
