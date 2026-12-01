package query

import (
	"fmt"
	"strings"
	"unicode"

	sonaerr "github.com/sonadb/sona-db/pkg/errors"
)

// TokenType identifies lexical token categories in SONA SQL.
type TokenType int

const (
	TokenEOF TokenType = iota
	TokenIdent
	TokenString
	TokenInt
	TokenFloat
	TokenKeyword
	TokenOperator
	TokenLParen
	TokenRParen
	TokenComma
	TokenSemicolon
	TokenDot
	TokenStar
	TokenParam
)

// Token represents a single scanned SQL token with its source offset.
type Token struct {
	Type    TokenType
	Literal string
	Pos     int
}

var keywords = map[string]struct{}{
	"CREATE": {}, "DATABASE": {}, "DATABASES": {}, "DROP": {}, "TABLE": {}, "TABLES": {},
	"INDEX": {}, "INDEXES": {}, "ON": {}, "IF": {}, "NOT": {}, "EXISTS": {},
	"PRIMARY": {}, "KEY": {}, "UNIQUE": {}, "NULL": {}, "DEFAULT": {},
	"INSERT": {}, "INTO": {}, "VALUES": {}, "SELECT": {}, "DISTINCT": {}, "FROM": {},
	"WHERE": {}, "AND": {}, "OR": {}, "IS": {}, "LIKE": {}, "IN": {}, "BETWEEN": {},
	"ORDER": {}, "BY": {}, "ASC": {}, "DESC": {}, "LIMIT": {}, "OFFSET": {},
	"UPDATE": {}, "SET": {}, "DELETE": {}, "GROUP": {}, "HAVING": {}, "AS": {},
	"EXPLAIN": {}, "SHOW": {}, "TRUE": {}, "FALSE": {},
	"INNER": {}, "LEFT": {}, "OUTER": {}, "JOIN": {},
	"FOREIGN": {}, "REFERENCES": {},
}

// Tokenize converts a SQL query string into a slice of Tokens ending with TokenEOF.
func Tokenize(input string) ([]Token, error) {
	var tokens []Token
	n := len(input)
	i := 0

	for i < n {
		ch := input[i]

		// Skip whitespace.
		if unicode.IsSpace(rune(ch)) {
			i++
			continue
		}

		// Skip -- single-line comments.
		if ch == '-' && i+1 < n && input[i+1] == '-' {
			i += 2
			for i < n && input[i] != '\n' {
				i++
			}
			continue
		}

		// Skip /* ... */ block comments.
		if ch == '/' && i+1 < n && input[i+1] == '*' {
			start := i
			i += 2
			closed := false
			for i+1 < n {
				if input[i] == '*' && input[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unterminated block comment at position %d", start), sonaerr.ErrInvalidInput)
			}
			continue
		}

		// String literal '...' with '' escape.
		if ch == '\'' {
			start := i
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if input[i] == '\'' {
					if i+1 < n && input[i+1] == '\'' {
						sb.WriteByte('\'')
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(input[i])
				i++
			}
			if !closed {
				return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unterminated string literal at position %d", start), sonaerr.ErrInvalidInput)
			}
			tokens = append(tokens, Token{Type: TokenString, Literal: sb.String(), Pos: start})
			continue
		}

		// Quoted identifier "..." or `...`.
		if ch == '"' || ch == '`' {
			quote := ch
			start := i
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				if input[i] == quote {
					if i+1 < n && input[i+1] == quote {
						sb.WriteByte(quote)
						i += 2
						continue
					}
					i++
					closed = true
					break
				}
				sb.WriteByte(input[i])
				i++
			}
			if !closed {
				return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unterminated quoted identifier at position %d", start), sonaerr.ErrInvalidInput)
			}
			tokens = append(tokens, Token{Type: TokenIdent, Literal: sb.String(), Pos: start})
			continue
		}

		// Single-character delimiters.
		switch ch {
		case '(':
			tokens = append(tokens, Token{Type: TokenLParen, Literal: "(", Pos: i})
			i++
			continue
		case ')':
			tokens = append(tokens, Token{Type: TokenRParen, Literal: ")", Pos: i})
			i++
			continue
		case ',':
			tokens = append(tokens, Token{Type: TokenComma, Literal: ",", Pos: i})
			i++
			continue
		case ';':
			tokens = append(tokens, Token{Type: TokenSemicolon, Literal: ";", Pos: i})
			i++
			continue
		case '.':
			tokens = append(tokens, Token{Type: TokenDot, Literal: ".", Pos: i})
			i++
			continue
		case '*':
			tokens = append(tokens, Token{Type: TokenStar, Literal: "*", Pos: i})
			i++
			continue
		case '+', '-', '/':
			tokens = append(tokens, Token{Type: TokenOperator, Literal: string(ch), Pos: i})
			i++
			continue
		case '=':
			tokens = append(tokens, Token{Type: TokenOperator, Literal: "=", Pos: i})
			i++
			continue
		case '!':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenOperator, Literal: "!=", Pos: i})
				i += 2
				continue
			}
			return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected character '!' at position %d", i), sonaerr.ErrInvalidInput)
		case '<':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenOperator, Literal: "<=", Pos: i})
				i += 2
				continue
			}
			if i+1 < n && input[i+1] == '>' {
				tokens = append(tokens, Token{Type: TokenOperator, Literal: "!=", Pos: i})
				i += 2
				continue
			}
			tokens = append(tokens, Token{Type: TokenOperator, Literal: "<", Pos: i})
			i++
			continue
		case '>':
			if i+1 < n && input[i+1] == '=' {
				tokens = append(tokens, Token{Type: TokenOperator, Literal: ">=", Pos: i})
				i += 2
				continue
			}
			tokens = append(tokens, Token{Type: TokenOperator, Literal: ">", Pos: i})
			i++
			continue
		}

		// Numeric literal.
		if ch >= '0' && ch <= '9' {
			start := i
			hasDot := false
			for i < n {
				c := input[i]
				if c >= '0' && c <= '9' {
					i++
					continue
				}
				if c == '.' && !hasDot && i+1 < n && input[i+1] >= '0' && input[i+1] <= '9' {
					hasDot = true
					i++
					continue
				}
				break
			}
			tt := TokenInt
			if hasDot {
				tt = TokenFloat
			}
			tokens = append(tokens, Token{Type: tt, Literal: input[start:i], Pos: start})
			continue
		}

		// Parameter placeholder ($1, $2, ... or ?).
		if ch == '$' {
			start := i
			i++
			numStart := i
			for i < n && input[i] >= '0' && input[i] <= '9' {
				i++
			}
			if i == numStart {
				return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("expected parameter index after '$' at position %d", start), sonaerr.ErrInvalidInput)
			}
			tokens = append(tokens, Token{Type: TokenParam, Literal: input[numStart:i], Pos: start})
			continue
		}
		if ch == '?' {
			tokens = append(tokens, Token{Type: TokenParam, Literal: "?", Pos: i})
			i++
			continue
		}

		// Unquoted identifier or keyword.
		if isIdentStart(ch) {
			start := i
			i++
			for i < n && isIdentPart(input[i]) {
				i++
			}
			word := input[start:i]
			upper := strings.ToUpper(word)
			if _, isKW := keywords[upper]; isKW {
				tokens = append(tokens, Token{Type: TokenKeyword, Literal: upper, Pos: start})
			} else {
				tokens = append(tokens, Token{Type: TokenIdent, Literal: word, Pos: start})
			}
			continue
		}

		return nil, sonaerr.Wrap(sonaerr.CodeInvalidInput, fmt.Sprintf("unexpected character %q at position %d", ch, i), sonaerr.ErrInvalidInput)
	}

	tokens = append(tokens, Token{Type: TokenEOF, Pos: n})
	return tokens, nil
}

func isIdentStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
}

func isIdentPart(ch byte) bool {
	return isIdentStart(ch) || (ch >= '0' && ch <= '9')
}
