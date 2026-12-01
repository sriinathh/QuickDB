package schema

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// DataType identifies the SQL column type supported by SONA DB.
type DataType string

const (
	TypeInt       DataType = "INT"
	TypeFloat     DataType = "FLOAT"
	TypeText      DataType = "TEXT"
	TypeBool      DataType = "BOOL"
	TypeTimestamp DataType = "TIMESTAMP"
	TypeJSON      DataType = "JSON"
	TypeNull      DataType = "NULL"
)

// ParseDataType normalizes SQL type aliases into a canonical DataType.
func ParseDataType(raw string) (DataType, error) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "INT", "INTEGER", "BIGINT", "SMALLINT":
		return TypeInt, nil
	case "FLOAT", "DOUBLE", "REAL", "NUMERIC", "DECIMAL":
		return TypeFloat, nil
	case "TEXT", "VARCHAR", "CHAR", "STRING":
		return TypeText, nil
	case "BOOL", "BOOLEAN":
		return TypeBool, nil
	case "TIMESTAMP", "DATETIME", "DATE":
		return TypeTimestamp, nil
	case "JSON", "JSONB":
		return TypeJSON, nil
	default:
		return "", sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported column type %q", raw), sonaerr.ErrInvalidInput)
	}
}

// Value represents a strongly typed SQL cell value.
type Value struct {
	Type  DataType `json:"type"`
	Int   int64    `json:"int,omitempty"`
	Float float64  `json:"float,omitempty"`
	Text  string   `json:"text,omitempty"`
	Bool  bool     `json:"bool,omitempty"`
}

// NullValue constructs a SQL NULL value.
func NullValue() Value { return Value{Type: TypeNull} }

// IntValue constructs an integer Value.
func IntValue(v int64) Value { return Value{Type: TypeInt, Int: v} }

// FloatValue constructs a floating-point Value.
func FloatValue(v float64) Value { return Value{Type: TypeFloat, Float: v} }

// TextValue constructs a text Value.
func TextValue(v string) Value { return Value{Type: TypeText, Text: v} }

// BoolValue constructs a boolean Value.
func BoolValue(v bool) Value { return Value{Type: TypeBool, Bool: v} }

// IsNull reports whether the Value is SQL NULL.
func (v Value) IsNull() bool {
	return v.Type == "" || v.Type == TypeNull
}

// IsNumeric reports whether the Value is INT or FLOAT.
func (v Value) IsNumeric() bool {
	return v.Type == TypeInt || v.Type == TypeFloat
}

// AsFloat returns the numeric representation of an INT or FLOAT value.
func (v Value) AsFloat() (float64, bool) {
	switch v.Type {
	case TypeInt:
		return float64(v.Int), true
	case TypeFloat:
		return v.Float, true
	default:
		return 0, false
	}
}

// String renders a canonical string form suitable for record keys and display.
func (v Value) String() string {
	switch v.Type {
	case TypeNull, "":
		return "NULL"
	case TypeInt:
		return strconv.FormatInt(v.Int, 10)
	case TypeFloat:
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
	case TypeText, TypeTimestamp, TypeJSON:
		return v.Text
	case TypeBool:
		if v.Bool {
			return "true"
		}
		return "false"
	default:
		return v.Text
	}
}

// ToAny converts Value into a standard Go value for JSON serialization.
func (v Value) ToAny() any {
	switch v.Type {
	case TypeNull, "":
		return nil
	case TypeInt:
		return v.Int
	case TypeFloat:
		return v.Float
	case TypeText, TypeTimestamp:
		return v.Text
	case TypeJSON:
		if json.Valid([]byte(v.Text)) {
			return json.RawMessage(v.Text)
		}
		return v.Text
	case TypeBool:
		return v.Bool
	default:
		return v.Text
	}
}

// Coerce converts v into targetType when valid, validating strict SQL type rules.
func Coerce(v Value, targetType DataType) (Value, error) {
	if v.IsNull() {
		return NullValue(), nil
	}
	switch targetType {
	case TypeInt:
		switch v.Type {
		case TypeInt:
			return v, nil
		case TypeFloat:
			if math.Trunc(v.Float) == v.Float {
				return IntValue(int64(v.Float)), nil
			}
			return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("cannot coerce float %v to INT", v.Float), sonaerr.ErrInvalidInput)
		case TypeText:
			n, err := strconv.ParseInt(strings.TrimSpace(v.Text), 10, 64)
			if err != nil {
				return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("cannot coerce %q to INT", v.Text), sonaerr.ErrInvalidInput)
			}
			return IntValue(n), nil
		}
	case TypeFloat:
		switch v.Type {
		case TypeFloat:
			return v, nil
		case TypeInt:
			return FloatValue(float64(v.Int)), nil
		case TypeText:
			f, err := strconv.ParseFloat(strings.TrimSpace(v.Text), 64)
			if err != nil {
				return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("cannot coerce %q to FLOAT", v.Text), sonaerr.ErrInvalidInput)
			}
			return FloatValue(f), nil
		}
	case TypeText, TypeTimestamp:
		if v.Type == TypeText || v.Type == TypeTimestamp {
			return Value{Type: targetType, Text: v.Text}, nil
		}
		return Value{Type: targetType, Text: v.String()}, nil
	case TypeJSON:
		switch v.Type {
		case TypeText, TypeJSON:
			if !json.Valid([]byte(v.Text)) {
				return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "invalid JSON literal", sonaerr.ErrInvalidInput)
			}
			return Value{Type: TypeJSON, Text: v.Text}, nil
		default:
			raw, _ := json.Marshal(v.ToAny())
			return Value{Type: TypeJSON, Text: string(raw)}, nil
		}
	case TypeBool:
		switch v.Type {
		case TypeBool:
			return v, nil
		case TypeInt:
			return BoolValue(v.Int != 0), nil
		case TypeText:
			b, err := strconv.ParseBool(strings.TrimSpace(v.Text))
			if err != nil {
				return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("cannot coerce %q to BOOL", v.Text), sonaerr.ErrInvalidInput)
			}
			return BoolValue(b), nil
		}
	}
	return Value{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("cannot convert %s to %s", v.Type, targetType), sonaerr.ErrInvalidInput)
}

// CompareValues compares two typed Values, returning -1, 0, or 1.
// Numeric types (INT, FLOAT) compare numerically; NULL sorts before non-NULL.
func CompareValues(a, b Value) int {
	aNull := a.IsNull()
	bNull := b.IsNull()
	if aNull && bNull {
		return 0
	}
	if aNull {
		return -1
	}
	if bNull {
		return 1
	}

	if a.Type == TypeInt && b.Type == TypeInt {
		if a.Int < b.Int {
			return -1
		}
		if a.Int > b.Int {
			return 1
		}
		return 0
	}
	if a.IsNumeric() && b.IsNumeric() {
		af, _ := a.AsFloat()
		bf, _ := b.AsFloat()
		if af < bf {
			return -1
		}
		if af > bf {
			return 1
		}
		return 0
	}
	if a.Type == TypeBool && b.Type == TypeBool {
		if a.Bool == b.Bool {
			return 0
		}
		if !a.Bool && b.Bool {
			return -1
		}
		return 1
	}

	as := a.String()
	bs := b.String()
	if as < bs {
		return -1
	}
	if as > bs {
		return 1
	}
	return 0
}

// ForeignKeyDef declares a referential integrity constraint to another table's column.
type ForeignKeyDef struct {
	Column    string `json:"column"`
	RefTable  string `json:"ref_table"`
	RefColumn string `json:"ref_column"`
}

// ColumnDef describes a single column in a SQL table schema.
type ColumnDef struct {
	Name       string   `json:"name"`
	Type       DataType `json:"type"`
	PrimaryKey bool     `json:"primary_key,omitempty"`
	NotNull    bool     `json:"not_null,omitempty"`
	Unique     bool     `json:"unique,omitempty"`
	Default    *Value   `json:"default,omitempty"`
	RefTable   string   `json:"ref_table,omitempty"`
	RefColumn  string   `json:"ref_column,omitempty"`
}

// TableSchema describes the structure and constraints of a SQL table.
type TableSchema struct {
	Database    string          `json:"database"`
	Table       string          `json:"table"`
	Columns     []ColumnDef     `json:"columns"`
	PrimaryKey  string          `json:"primary_key,omitempty"`
	ForeignKeys []ForeignKeyDef `json:"foreign_keys,omitempty"`
}

// Column returns the ColumnDef for colName, if present.
func (ts TableSchema) Column(colName string) (ColumnDef, bool) {
	for _, c := range ts.Columns {
		if strings.EqualFold(c.Name, colName) {
			return c, true
		}
	}
	return ColumnDef{}, false
}

// Validate validates column names, uniqueness of column definitions, and primary key references.
func (ts *TableSchema) Validate() error {
	if len(ts.Columns) == 0 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "table schema must define at least one column", sonaerr.ErrInvalidInput)
	}
	seen := make(map[string]struct{}, len(ts.Columns))
	pkCount := 0
	for i := range ts.Columns {
		col := &ts.Columns[i]
		col.Name = strings.TrimSpace(col.Name)
		if col.Name == "" || len(col.Name) > 64 {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, "column name must be 1 to 64 characters", sonaerr.ErrInvalidInput)
		}
		lower := strings.ToLower(col.Name)
		if _, dup := seen[lower]; dup {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("duplicate column %q", col.Name), sonaerr.ErrInvalidInput)
		}
		seen[lower] = struct{}{}

		if col.PrimaryKey {
			col.NotNull = true
			col.Unique = true
			pkCount++
			if ts.PrimaryKey == "" {
				ts.PrimaryKey = col.Name
			}
		}
	}
	if pkCount > 1 {
		return sonaerr.Wrap(sonaerr.CodeInvalidInput, "only single-column PRIMARY KEY is currently supported", sonaerr.ErrInvalidInput)
	}
	if ts.PrimaryKey != "" {
		found := false
		for i := range ts.Columns {
			if strings.EqualFold(ts.Columns[i].Name, ts.PrimaryKey) {
				ts.Columns[i].PrimaryKey = true
				ts.Columns[i].NotNull = true
				ts.Columns[i].Unique = true
				ts.PrimaryKey = ts.Columns[i].Name
				found = true
				break
			}
		}
		if !found {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("primary key column %q does not exist", ts.PrimaryKey), sonaerr.ErrInvalidInput)
		}
	}

	// Normalize inline column REFERENCES into ForeignKeys without duplicating.
	fkSeen := make(map[string]struct{})
	for i := range ts.ForeignKeys {
		fk := &ts.ForeignKeys[i]
		colDef, ok := ts.Column(fk.Column)
		if !ok {
			return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("foreign key column %q does not exist", fk.Column), sonaerr.ErrInvalidInput)
		}
		fk.Column = colDef.Name
		fkSeen[strings.ToLower(fk.Column)] = struct{}{}
	}
	for _, col := range ts.Columns {
		if col.RefTable != "" {
			key := strings.ToLower(col.Name)
			if _, ok := fkSeen[key]; !ok {
				ts.ForeignKeys = append(ts.ForeignKeys, ForeignKeyDef{
					Column:    col.Name,
					RefTable:  col.RefTable,
					RefColumn: col.RefColumn,
				})
				fkSeen[key] = struct{}{}
			}
		}
	}
	return nil
}

// IndexDef describes a persistent B+ Tree index on a table column.
type IndexDef struct {
	Name    string `json:"name"`
	Table   string `json:"table"`
	Column  string `json:"column"`
	Unique  bool   `json:"unique"`
	Primary bool   `json:"primary,omitempty"`
}

// Row represents a deserialized SQL row mapping column names to typed Values.
type Row map[string]Value

// EncodeRow serializes a SQL row into deterministic JSON bytes using typed Value metadata.
func EncodeRow(ts TableSchema, row Row) ([]byte, error) {
	rawMap := make(map[string]any, len(ts.Columns)+1)
	for _, col := range ts.Columns {
		val, ok := row[col.Name]
		if !ok {
			val = NullValue()
		}
		rawMap[col.Name] = val.ToAny()
	}
	// Preserve synthetic _rowid if present.
	if rid, ok := row["_rowid"]; ok {
		rawMap["_rowid"] = rid.ToAny()
	}
	return json.Marshal(rawMap)
}

// DecodeRow deserializes JSON record bytes into a typed Row guided by TableSchema.
func DecodeRow(ts TableSchema, data []byte) (Row, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return nil, sonaerr.Wrap(sonaerr.CodeCorruptedData, "failed to decode SQL row JSON", err)
	}
	row := make(Row, len(ts.Columns))
	for _, col := range ts.Columns {
		raw, ok := rawMap[col.Name]
		if !ok || len(raw) == 0 || string(raw) == "null" {
			row[col.Name] = NullValue()
			continue
		}
		val, err := decodeJSONValue(col.Type, raw)
		if err != nil {
			return nil, err
		}
		row[col.Name] = val
	}
	if rawID, ok := rawMap["_rowid"]; ok {
		if v, err := decodeJSONValue(TypeText, rawID); err == nil {
			row["_rowid"] = v
		}
	}
	return row, nil
}

func decodeJSONValue(dt DataType, raw json.RawMessage) (Value, error) {
	switch dt {
	case TypeInt:
		var v int64
		if err := json.Unmarshal(raw, &v); err != nil {
			var f float64
			if err2 := json.Unmarshal(raw, &f); err2 == nil {
				return IntValue(int64(f)), nil
			}
			return Value{}, sonaerr.Wrap(sonaerr.CodeCorruptedData, "invalid INT value in row", err)
		}
		return IntValue(v), nil
	case TypeFloat:
		var v float64
		if err := json.Unmarshal(raw, &v); err != nil {
			return Value{}, sonaerr.Wrap(sonaerr.CodeCorruptedData, "invalid FLOAT value in row", err)
		}
		return FloatValue(v), nil
	case TypeBool:
		var v bool
		if err := json.Unmarshal(raw, &v); err != nil {
			return Value{}, sonaerr.Wrap(sonaerr.CodeCorruptedData, "invalid BOOL value in row", err)
		}
		return BoolValue(v), nil
	case TypeJSON:
		return Value{Type: TypeJSON, Text: strings.TrimSpace(string(raw))}, nil
	default:
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return Value{Type: dt, Text: strings.TrimSpace(string(raw))}, nil
		}
		return Value{Type: dt, Text: s}, nil
	}
}
