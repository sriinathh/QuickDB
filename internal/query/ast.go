package query

import "github.com/quickdb/quick-db/internal/schema"

// Statement is a marker interface implemented by all SQL AST statements.
type Statement interface {
	stmtNode()
}

// Expr is a marker interface implemented by all SQL expression AST nodes.
type Expr interface {
	exprNode()
}

type CreateDatabaseStmt struct {
	Name        string
	IfNotExists bool
}

type DropDatabaseStmt struct {
	Name     string
	IfExists bool
}

type ShowDatabasesStmt struct{}

type CreateTableStmt struct {
	Name        string
	IfNotExists bool
	Columns     []schema.ColumnDef
	PrimaryKey  string
	ForeignKeys []schema.ForeignKeyDef
}

type DropTableStmt struct {
	Name     string
	IfExists bool
}

type ShowTablesStmt struct{}

type CreateIndexStmt struct {
	Name        string
	Table       string
	Column      string
	Unique      bool
	IfNotExists bool
}

type DropIndexStmt struct {
	Name     string
	Table    string
	IfExists bool
}

type ShowIndexesStmt struct {
	Table string
}

type InsertStmt struct {
	Table   string
	Columns []string
	Rows    [][]Expr
}

type SelectItem struct {
	Expr  Expr
	Alias string
}

type OrderByItem struct {
	Expr Expr
	Desc bool
}

type JoinClause struct {
	Type  string // "INNER" or "LEFT"
	Table string
	Alias string
	On    Expr
}

type SelectStmt struct {
	Distinct   bool
	Columns    []SelectItem
	Table      string
	TableAlias string
	Joins      []JoinClause
	Where      Expr
	GroupBy    []string
	Having     Expr
	OrderBy    []OrderByItem
	Limit      *int
	Offset     *int
}

type Assignment struct {
	Column string
	Value  Expr
}

type UpdateStmt struct {
	Table       string
	Assignments []Assignment
	Where       Expr
}

type DeleteStmt struct {
	Table string
	Where Expr
}

type ExplainStmt struct {
	Inner Statement
}

func (CreateDatabaseStmt) stmtNode() {}
func (DropDatabaseStmt) stmtNode()   {}
func (ShowDatabasesStmt) stmtNode()  {}
func (CreateTableStmt) stmtNode()    {}
func (DropTableStmt) stmtNode()      {}
func (ShowTablesStmt) stmtNode()     {}
func (CreateIndexStmt) stmtNode()    {}
func (DropIndexStmt) stmtNode()      {}
func (ShowIndexesStmt) stmtNode()    {}
func (InsertStmt) stmtNode()         {}
func (SelectStmt) stmtNode()         {}
func (UpdateStmt) stmtNode()         {}
func (DeleteStmt) stmtNode()         {}
func (ExplainStmt) stmtNode()        {}

type LiteralExpr struct {
	Value schema.Value
}

type ColumnExpr struct {
	Table string
	Name  string
}

type StarExpr struct {
	Table string
}

type ParamExpr struct {
	Index int
}

type UnaryExpr struct {
	Op    string
	Right Expr
}

type BinaryExpr struct {
	Left  Expr
	Op    string
	Right Expr
}

type IsNullExpr struct {
	Expr Expr
	Not  bool
}

type InExpr struct {
	Expr Expr
	List []Expr
	Not  bool
}

type BetweenExpr struct {
	Expr Expr
	Low  Expr
	High Expr
	Not  bool
}

type CallExpr struct {
	Name string
	Args []Expr
}

func (LiteralExpr) exprNode() {}
func (ColumnExpr) exprNode()  {}
func (StarExpr) exprNode()    {}
func (ParamExpr) exprNode()   {}
func (UnaryExpr) exprNode()   {}
func (BinaryExpr) exprNode()  {}
func (IsNullExpr) exprNode()  {}
func (InExpr) exprNode()      {}
func (BetweenExpr) exprNode() {}
func (CallExpr) exprNode()    {}
