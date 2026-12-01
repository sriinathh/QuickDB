package query

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/sonadb/sona-db/internal/schema"
	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// Parser parses SONA SQL tokens into a Statement AST.
type Parser struct {
	tokens    []Token
	pos       int
	nextParam int
}

// Parse lexes and parses a single SQL statement into an AST node.
func Parse(sql string) (Statement, error) {
	tokens, err := Tokenize(sql)
	if err != nil {
		return nil, err
	}
	p := &Parser{tokens: tokens, nextParam: 1}
	stmt, err := p.parseStatement()
	if err != nil {
		return nil, err
	}
	// Allow optional trailing semicolons.
	for p.match(TokenSemicolon) {
	}
	if p.peek().Type != TokenEOF {
		tok := p.peek()
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected token %q at position %d", tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
	}
	return stmt, nil
}

func (p *Parser) peek() Token {
	if p.pos >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[p.pos]
}

func (p *Parser) peekN(offset int) Token {
	idx := p.pos + offset
	if idx >= len(p.tokens) {
		return Token{Type: TokenEOF}
	}
	return p.tokens[idx]
}

func (p *Parser) advance() Token {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *Parser) match(tt TokenType) bool {
	if p.peek().Type == tt {
		p.advance()
		return true
	}
	return false
}

func (p *Parser) matchKeyword(kw string) bool {
	tok := p.peek()
	if tok.Type == TokenKeyword && tok.Literal == kw {
		p.advance()
		return true
	}
	return false
}

func (p *Parser) expectKeyword(kw string) error {
	tok := p.peek()
	if tok.Type == TokenKeyword && tok.Literal == kw {
		p.advance()
		return nil
	}
	return sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected keyword %s, got %q at position %d", kw, tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
}

func (p *Parser) expect(tt TokenType, desc string) (Token, error) {
	tok := p.peek()
	if tok.Type == tt {
		p.advance()
		return tok, nil
	}
	return Token{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected %s, got %q at position %d", desc, tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
}

func (p *Parser) expectIdent(desc string) (string, error) {
	tok := p.peek()
	if tok.Type == TokenIdent {
		p.advance()
		return tok.Literal, nil
	}
	return "", sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected %s identifier, got %q at position %d", desc, tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
}

func (p *Parser) parseStatement() (Statement, error) {
	tok := p.peek()
	if tok.Type != TokenKeyword {
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected SQL statement, got %q at position %d", tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
	}

	switch tok.Literal {
	case "CREATE":
		return p.parseCreate()
	case "DROP":
		return p.parseDrop()
	case "SHOW":
		return p.parseShow()
	case "INSERT":
		return p.parseInsert()
	case "SELECT":
		return p.parseSelect()
	case "UPDATE":
		return p.parseUpdate()
	case "DELETE":
		return p.parseDelete()
	case "EXPLAIN":
		p.advance()
		inner, err := p.parseStatement()
		if err != nil {
			return nil, err
		}
		return ExplainStmt{Inner: inner}, nil
	default:
		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unsupported SQL statement starting with %q", tok.Literal), sonaerr.ErrInvalidInput)
	}
}

func (p *Parser) parseCreate() (Statement, error) {
	p.advance() // CREATE
	if p.matchKeyword("DATABASE") {
		ifNotExists := p.parseIfNotExists()
		name, err := p.expectIdent("database")
		if err != nil {
			return nil, err
		}
		return CreateDatabaseStmt{Name: name, IfNotExists: ifNotExists}, nil
	}
	if p.matchKeyword("TABLE") {
		return p.parseCreateTable()
	}
	unique := p.matchKeyword("UNIQUE")
	if p.matchKeyword("INDEX") {
		return p.parseCreateIndex(unique)
	}
	tok := p.peek()
	return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected token %q after CREATE", tok.Literal), sonaerr.ErrInvalidInput)
}

func (p *Parser) parseCreateTable() (Statement, error) {
	ifNotExists := p.parseIfNotExists()
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenLParen, "'('"); err != nil {
		return nil, err
	}

	var cols []schema.ColumnDef
	var tablePK string
	var fks []schema.ForeignKeyDef

	for {
		if p.matchKeyword("PRIMARY") {
			if err := p.expectKeyword("KEY"); err != nil {
				return nil, err
			}
			if _, err := p.expect(TokenLParen, "'('"); err != nil {
				return nil, err
			}
			pkCol, err := p.expectIdent("primary key column")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(TokenRParen, "')'"); err != nil {
				return nil, err
			}
			tablePK = pkCol
		} else if p.matchKeyword("FOREIGN") {
			if err := p.expectKeyword("KEY"); err != nil {
				return nil, err
			}
			if _, err := p.expect(TokenLParen, "'('"); err != nil {
				return nil, err
			}
			fkCol, err := p.expectIdent("foreign key column")
			if err != nil {
				return nil, err
			}
			if _, err := p.expect(TokenRParen, "')'"); err != nil {
				return nil, err
			}
			refTbl, refCol, err := p.parseReferencesClause()
			if err != nil {
				return nil, err
			}
			fks = append(fks, schema.ForeignKeyDef{
				Column:    fkCol,
				RefTable:  refTbl,
				RefColumn: refCol,
			})
		} else {
			col, err := p.parseColumnDef()
			if err != nil {
				return nil, err
			}
			cols = append(cols, col)
		}

		if p.match(TokenComma) {
			continue
		}
		break
	}

	if _, err := p.expect(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return CreateTableStmt{
		Name:        tableName,
		IfNotExists: ifNotExists,
		Columns:     cols,
		PrimaryKey:  tablePK,
		ForeignKeys: fks,
	}, nil
}

func (p *Parser) parseReferencesClause() (string, string, error) {
	if err := p.expectKeyword("REFERENCES"); err != nil {
		return "", "", err
	}
	refTbl, err := p.expectIdent("referenced table")
	if err != nil {
		return "", "", err
	}
	if _, err := p.expect(TokenLParen, "'('"); err != nil {
		return "", "", err
	}
	refCol, err := p.expectIdent("referenced column")
	if err != nil {
		return "", "", err
	}
	if _, err := p.expect(TokenRParen, "')'"); err != nil {
		return "", "", err
	}
	return refTbl, refCol, nil
}

func (p *Parser) parseColumnDef() (schema.ColumnDef, error) {
	colName, err := p.expectIdent("column")
	if err != nil {
		return schema.ColumnDef{}, err
	}
	typeTok, err := p.expect(TokenIdent, "column data type")
	if err != nil {
		return schema.ColumnDef{}, err
	}
	dt, err := schema.ParseDataType(typeTok.Literal)
	if err != nil {
		return schema.ColumnDef{}, err
	}

	// Optional type size like VARCHAR(255).
	if p.match(TokenLParen) {
		if _, err := p.expect(TokenInt, "type length"); err != nil {
			return schema.ColumnDef{}, err
		}
		if _, err := p.expect(TokenRParen, "')'"); err != nil {
			return schema.ColumnDef{}, err
		}
	}

	col := schema.ColumnDef{
		Name: colName,
		Type: dt,
	}

	for {
		if p.matchKeyword("PRIMARY") {
			if err := p.expectKeyword("KEY"); err != nil {
				return schema.ColumnDef{}, err
			}
			col.PrimaryKey = true
			col.NotNull = true
			col.Unique = true
			continue
		}
		if p.matchKeyword("NOT") {
			if err := p.expectKeyword("NULL"); err != nil {
				return schema.ColumnDef{}, err
			}
			col.NotNull = true
			continue
		}
		if p.matchKeyword("NULL") {
			col.NotNull = false
			continue
		}
		if p.matchKeyword("UNIQUE") {
			col.Unique = true
			continue
		}
		if p.peek().Type == TokenKeyword && p.peek().Literal == "REFERENCES" {
			refTbl, refCol, err := p.parseReferencesClause()
			if err != nil {
				return schema.ColumnDef{}, err
			}
			col.RefTable = refTbl
			col.RefColumn = refCol
			continue
		}
		if p.matchKeyword("DEFAULT") {
			expr, err := p.parsePrimary()
			if err != nil {
				return schema.ColumnDef{}, err
			}
			lit, ok := expr.(LiteralExpr)
			if !ok {
				// Allow unary negative number default.
				if ue, ok2 := expr.(UnaryExpr); ok2 {
					if val, err2 := evalUnaryLiteral(ue); err2 == nil {
						v := val
						col.Default = &v
						continue
					}
				}
				return schema.ColumnDef{}, sonaerr.Wrap(sonaerr.CodeInvalidInput, "DEFAULT constraint requires a literal value", sonaerr.ErrInvalidInput)
			}
			v := lit.Value
			col.Default = &v
			continue
		}
		break
	}

	return col, nil
}

func (p *Parser) parseCreateIndex(unique bool) (Statement, error) {
	ifNotExists := p.parseIfNotExists()
	idxName, err := p.expectIdent("index")
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("ON"); err != nil {
		return nil, err
	}
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenLParen, "'('"); err != nil {
		return nil, err
	}
	colName, err := p.expectIdent("column")
	if err != nil {
		return nil, err
	}
	if _, err := p.expect(TokenRParen, "')'"); err != nil {
		return nil, err
	}
	return CreateIndexStmt{
		Name:        idxName,
		Table:       tableName,
		Column:      colName,
		Unique:      unique,
		IfNotExists: ifNotExists,
	}, nil
}

func (p *Parser) parseDrop() (Statement, error) {
	p.advance() // DROP
	if p.matchKeyword("DATABASE") {
		ifExists := p.parseIfExists()
		name, err := p.expectIdent("database")
		if err != nil {
			return nil, err
		}
		return DropDatabaseStmt{Name: name, IfExists: ifExists}, nil
	}
	if p.matchKeyword("TABLE") {
		ifExists := p.parseIfExists()
		name, err := p.expectIdent("table")
		if err != nil {
			return nil, err
		}
		return DropTableStmt{Name: name, IfExists: ifExists}, nil
	}
	if p.matchKeyword("INDEX") {
		ifExists := p.parseIfExists()
		idxName, err := p.expectIdent("index")
		if err != nil {
			return nil, err
		}
		var tblName string
		if p.matchKeyword("ON") {
			tblName, err = p.expectIdent("table")
			if err != nil {
				return nil, err
			}
		}
		return DropIndexStmt{Name: idxName, Table: tblName, IfExists: ifExists}, nil
	}
	tok := p.peek()
	return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected token %q after DROP", tok.Literal), sonaerr.ErrInvalidInput)
}

func (p *Parser) parseShow() (Statement, error) {
	p.advance() // SHOW
	if p.matchKeyword("DATABASES") {
		return ShowDatabasesStmt{}, nil
	}
	if p.matchKeyword("TABLES") {
		return ShowTablesStmt{}, nil
	}
	if p.matchKeyword("INDEXES") {
		var tbl string
		if p.matchKeyword("FROM") || p.matchKeyword("ON") {
			name, err := p.expectIdent("table")
			if err != nil {
				return nil, err
			}
			tbl = name
		}
		return ShowIndexesStmt{Table: tbl}, nil
	}
	tok := p.peek()
	return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected token %q after SHOW", tok.Literal), sonaerr.ErrInvalidInput)
}

func (p *Parser) parseInsert() (Statement, error) {
	p.advance() // INSERT
	if err := p.expectKeyword("INTO"); err != nil {
		return nil, err
	}
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}

	var cols []string
	if p.match(TokenLParen) {
		for {
			col, err := p.expectIdent("column")
			if err != nil {
				return nil, err
			}
			cols = append(cols, col)
			if p.match(TokenComma) {
				continue
			}
			break
		}
		if _, err := p.expect(TokenRParen, "')'"); err != nil {
			return nil, err
		}
	}

	if err := p.expectKeyword("VALUES"); err != nil {
		return nil, err
	}

	var rows [][]Expr
	for {
		if _, err := p.expect(TokenLParen, "'('"); err != nil {
			return nil, err
		}
		var row []Expr
		for {
			expr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			row = append(row, expr)
			if p.match(TokenComma) {
				continue
			}
			break
		}
		if _, err := p.expect(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		rows = append(rows, row)
		if p.match(TokenComma) {
			continue
		}
		break
	}

	return InsertStmt{
		Table:   tableName,
		Columns: cols,
		Rows:    rows,
	}, nil
}

func (p *Parser) parseSelect() (Statement, error) {
	p.advance() // SELECT
	distinct := p.matchKeyword("DISTINCT")

	var items []SelectItem
	for {
		var expr Expr
		var err error
		if p.match(TokenStar) {
			expr = StarExpr{}
		} else if p.peek().Type == TokenIdent && p.peekN(1).Type == TokenDot && p.peekN(2).Type == TokenStar {
			tbl := p.advance().Literal
			p.advance() // .
			p.advance() // *
			expr = StarExpr{Table: tbl}
		} else {
			expr, err = p.parseExpr()
			if err != nil {
				return nil, err
			}
		}
		var alias string
		if p.matchKeyword("AS") {
			alias, err = p.expectIdent("alias")
			if err != nil {
				return nil, err
			}
		} else if p.peek().Type == TokenIdent {
			alias = p.advance().Literal
		}
		items = append(items, SelectItem{Expr: expr, Alias: alias})
		if p.match(TokenComma) {
			continue
		}
		break
	}

	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}
	tableAlias := ""
	if p.matchKeyword("AS") {
		tableAlias, err = p.expectIdent("table alias")
		if err != nil {
			return nil, err
		}
	} else if p.peek().Type == TokenIdent {
		tableAlias = p.advance().Literal
	}

	var joins []JoinClause
	for {
		joinType := ""
		if p.matchKeyword("INNER") {
			if err := p.expectKeyword("JOIN"); err != nil {
				return nil, err
			}
			joinType = "INNER"
		} else if p.matchKeyword("LEFT") {
			_ = p.matchKeyword("OUTER")
			if err := p.expectKeyword("JOIN"); err != nil {
				return nil, err
			}
			joinType = "LEFT"
		} else if p.matchKeyword("JOIN") {
			joinType = "INNER"
		}
		if joinType == "" {
			break
		}
		jTable, err := p.expectIdent("join table")
		if err != nil {
			return nil, err
		}
		jAlias := ""
		if p.matchKeyword("AS") {
			jAlias, err = p.expectIdent("join table alias")
			if err != nil {
				return nil, err
			}
		} else if p.peek().Type == TokenIdent {
			jAlias = p.advance().Literal
		}
		if err := p.expectKeyword("ON"); err != nil {
			return nil, err
		}
		onExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		joins = append(joins, JoinClause{
			Type:  joinType,
			Table: jTable,
			Alias: jAlias,
			On:    onExpr,
		})
	}

	var whereExpr Expr
	if p.matchKeyword("WHERE") {
		whereExpr, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}

	var groupBy []string
	if p.matchKeyword("GROUP") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		for {
			col, err := p.expectIdent("group by column")
			if err != nil {
				return nil, err
			}
			if p.match(TokenDot) {
				sub, err := p.expectIdent("qualified group by column")
				if err != nil {
					return nil, err
				}
				col = col + "." + sub
			}
			groupBy = append(groupBy, col)
			if p.match(TokenComma) {
				continue
			}
			break
		}
	}

	var havingExpr Expr
	if p.matchKeyword("HAVING") {
		havingExpr, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}

	var orderBy []OrderByItem
	if p.matchKeyword("ORDER") {
		if err := p.expectKeyword("BY"); err != nil {
			return nil, err
		}
		for {
			expr, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			desc := false
			if p.matchKeyword("DESC") {
				desc = true
			} else {
				_ = p.matchKeyword("ASC")
			}
			orderBy = append(orderBy, OrderByItem{Expr: expr, Desc: desc})
			if p.match(TokenComma) {
				continue
			}
			break
		}
	}

	var limitPtr, offsetPtr *int
	if p.matchKeyword("LIMIT") {
		tok, err := p.expect(TokenInt, "LIMIT integer")
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(tok.Literal)
		if err != nil || n < 0 {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "LIMIT must be a non-negative integer", sonaerr.ErrInvalidInput)
		}
		limitPtr = &n
	}
	if p.matchKeyword("OFFSET") {
		tok, err := p.expect(TokenInt, "OFFSET integer")
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(tok.Literal)
		if err != nil || n < 0 {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, "OFFSET must be a non-negative integer", sonaerr.ErrInvalidInput)
		}
		offsetPtr = &n
	}

	return SelectStmt{
		Distinct:   distinct,
		Columns:    items,
		Table:      tableName,
		TableAlias: tableAlias,
		Joins:      joins,
		Where:      whereExpr,
		GroupBy:    groupBy,
		Having:     havingExpr,
		OrderBy:    orderBy,
		Limit:      limitPtr,
		Offset:     offsetPtr,
	}, nil
}

func (p *Parser) parseUpdate() (Statement, error) {
	p.advance() // UPDATE
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}
	if err := p.expectKeyword("SET"); err != nil {
		return nil, err
	}

	var assignments []Assignment
	for {
		col, err := p.expectIdent("column")
		if err != nil {
			return nil, err
		}
		opTok := p.peek()
		if opTok.Type != TokenOperator || opTok.Literal != "=" {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected '=' in SET clause, got %q", opTok.Literal), sonaerr.ErrInvalidInput)
		}
		p.advance()
		valExpr, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		assignments = append(assignments, Assignment{Column: col, Value: valExpr})
		if p.match(TokenComma) {
			continue
		}
		break
	}

	var whereExpr Expr
	if p.matchKeyword("WHERE") {
		whereExpr, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	return UpdateStmt{
		Table:       tableName,
		Assignments: assignments,
		Where:       whereExpr,
	}, nil
}

func (p *Parser) parseDelete() (Statement, error) {
	p.advance() // DELETE
	if err := p.expectKeyword("FROM"); err != nil {
		return nil, err
	}
	tableName, err := p.expectIdent("table")
	if err != nil {
		return nil, err
	}
	var whereExpr Expr
	if p.matchKeyword("WHERE") {
		whereExpr, err = p.parseExpr()
		if err != nil {
			return nil, err
		}
	}
	return DeleteStmt{
		Table: tableName,
		Where: whereExpr,
	}, nil
}

func (p *Parser) parseIfNotExists() bool {
	if p.matchKeyword("IF") {
		if p.matchKeyword("NOT") && p.matchKeyword("EXISTS") {
			return true
		}
	}
	return false
}

func (p *Parser) parseIfExists() bool {
	if p.matchKeyword("IF") && p.matchKeyword("EXISTS") {
		return true
	}
	return false
}

func (p *Parser) parseExpr() (Expr, error) {
	return p.parseOr()
}

func (p *Parser) parseOr() (Expr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("OR") {
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = BinaryExpr{Left: left, Op: "OR", Right: right}
	}
	return left, nil
}

func (p *Parser) parseAnd() (Expr, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.matchKeyword("AND") {
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = BinaryExpr{Left: left, Op: "AND", Right: right}
	}
	return left, nil
}

func (p *Parser) parseNot() (Expr, error) {
	if p.matchKeyword("NOT") {
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return UnaryExpr{Op: "NOT", Right: right}, nil
	}
	return p.parseComparison()
}

func (p *Parser) parseComparison() (Expr, error) {
	left, err := p.parseAdditive()
	if err != nil {
		return nil, err
	}

	// IS [NOT] NULL
	if p.matchKeyword("IS") {
		not := p.matchKeyword("NOT")
		if err := p.expectKeyword("NULL"); err != nil {
			return nil, err
		}
		return IsNullExpr{Expr: left, Not: not}, nil
	}

	// [NOT] IN (...) / [NOT] BETWEEN ... AND ... / [NOT] LIKE ...
	not := false
	if p.peek().Type == TokenKeyword && p.peek().Literal == "NOT" {
		next := p.peekN(1)
		if next.Type == TokenKeyword && (next.Literal == "IN" || next.Literal == "BETWEEN" || next.Literal == "LIKE") {
			p.advance() // NOT
			not = true
		}
	}

	if p.matchKeyword("IN") {
		if _, err := p.expect(TokenLParen, "'('"); err != nil {
			return nil, err
		}
		var list []Expr
		for {
			item, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			list = append(list, item)
			if p.match(TokenComma) {
				continue
			}
			break
		}
		if _, err := p.expect(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return InExpr{Expr: left, List: list, Not: not}, nil
	}

	if p.matchKeyword("BETWEEN") {
		low, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		if err := p.expectKeyword("AND"); err != nil {
			return nil, err
		}
		high, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		return BetweenExpr{Expr: left, Low: low, High: high, Not: not}, nil
	}

	if p.matchKeyword("LIKE") {
		right, err := p.parseAdditive()
		if err != nil {
			return nil, err
		}
		expr := Expr(BinaryExpr{Left: left, Op: "LIKE", Right: right})
		if not {
			expr = UnaryExpr{Op: "NOT", Right: expr}
		}
		return expr, nil
	}

	tok := p.peek()
	if tok.Type == TokenOperator {
		switch tok.Literal {
		case "=", "!=", "<", "<=", ">", ">=":
			p.advance()
			right, err := p.parseAdditive()
			if err != nil {
				return nil, err
			}
			return BinaryExpr{Left: left, Op: tok.Literal, Right: right}, nil
		}
	}

	return left, nil
}

func (p *Parser) parseAdditive() (Expr, error) {
	left, err := p.parseMultiplicative()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.peek()
		if tok.Type == TokenOperator && (tok.Literal == "+" || tok.Literal == "-") {
			p.advance()
			right, err := p.parseMultiplicative()
			if err != nil {
				return nil, err
			}
			left = BinaryExpr{Left: left, Op: tok.Literal, Right: right}
			continue
		}
		break
	}
	return left, nil
}

func (p *Parser) parseMultiplicative() (Expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.peek()
		if (tok.Type == TokenStar) || (tok.Type == TokenOperator && tok.Literal == "/") {
			op := tok.Literal
			p.advance()
			right, err := p.parseUnary()
			if err != nil {
				return nil, err
			}
			left = BinaryExpr{Left: left, Op: op, Right: right}
			continue
		}
		break
	}
	return left, nil
}

func (p *Parser) parseUnary() (Expr, error) {
	tok := p.peek()
	if tok.Type == TokenOperator && (tok.Literal == "-" || tok.Literal == "+") {
		p.advance()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return UnaryExpr{Op: tok.Literal, Right: right}, nil
	}
	return p.parsePrimary()
}

func (p *Parser) parsePrimary() (Expr, error) {
	tok := p.peek()
	switch tok.Type {
	case TokenInt:
		p.advance()
		n, err := strconv.ParseInt(tok.Literal, 10, 64)
		if err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid integer literal %q", tok.Literal), sonaerr.ErrInvalidInput)
		}
		return LiteralExpr{Value: schema.IntValue(n)}, nil
	case TokenFloat:
		p.advance()
		f, err := strconv.ParseFloat(tok.Literal, 64)
		if err != nil {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid float literal %q", tok.Literal), sonaerr.ErrInvalidInput)
		}
		return LiteralExpr{Value: schema.FloatValue(f)}, nil
	case TokenString:
		p.advance()
		return LiteralExpr{Value: schema.TextValue(tok.Literal)}, nil
	case TokenParam:
		p.advance()
		if tok.Literal == "?" {
			idx := p.nextParam
			p.nextParam++
			return ParamExpr{Index: idx}, nil
		}
		idx, err := strconv.Atoi(tok.Literal)
		if err != nil || idx <= 0 {
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("invalid parameter $%s", tok.Literal), sonaerr.ErrInvalidInput)
		}
		if idx >= p.nextParam {
			p.nextParam = idx + 1
		}
		return ParamExpr{Index: idx}, nil
	case TokenKeyword:
		switch tok.Literal {
		case "TRUE":
			p.advance()
			return LiteralExpr{Value: schema.BoolValue(true)}, nil
		case "FALSE":
			p.advance()
			return LiteralExpr{Value: schema.BoolValue(false)}, nil
		case "NULL":
			p.advance()
			return LiteralExpr{Value: schema.NullValue()}, nil
		}
	case TokenIdent:
		p.advance()
		if p.match(TokenLParen) {
			var args []Expr
			if !p.match(TokenRParen) {
				for {
					var arg Expr
					var err error
					if p.match(TokenStar) {
						arg = StarExpr{}
					} else {
						arg, err = p.parseExpr()
						if err != nil {
							return nil, err
						}
					}
					args = append(args, arg)
					if p.match(TokenComma) {
						continue
					}
					break
				}
				if _, err := p.expect(TokenRParen, "')'"); err != nil {
					return nil, err
				}
			}
			return CallExpr{Name: strings.ToUpper(tok.Literal), Args: args}, nil
		}
		if p.match(TokenDot) {
			col, err := p.expectIdent("column")
			if err != nil {
				return nil, err
			}
			return ColumnExpr{Table: tok.Literal, Name: col}, nil
		}
		return ColumnExpr{Name: tok.Literal}, nil
	case TokenLParen:
		p.advance()
		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if _, err := p.expect(TokenRParen, "')'"); err != nil {
			return nil, err
		}
		return inner, nil
	}

	return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected token %q at position %d", tok.Literal, tok.Pos), sonaerr.ErrInvalidInput)
}

func evalUnaryLiteral(ue UnaryExpr) (schema.Value, error) {
	lit, ok := ue.Right.(LiteralExpr)
	if !ok {
		return schema.Value{}, sonaerr.ErrInvalidInput
	}
	switch ue.Op {
	case "-":
		if lit.Value.Type == schema.TypeInt {
			return schema.IntValue(-lit.Value.Int), nil
		}
		if lit.Value.Type == schema.TypeFloat {
			return schema.FloatValue(-lit.Value.Float), nil
		}
	case "+":
		if lit.Value.IsNumeric() {
			return lit.Value, nil
		}
	}
	return schema.Value{}, sonaerr.ErrInvalidInput
}
