package masking

import (
	"strings"
	"unicode"
)

// checkToken is one token from a CHECK constraint definition.
type checkToken struct {
	kind  tokenKind
	text  string // original text for punctuation and keywords; unquoted for identifiers and string literals
	value string // for string literals: the unescaped content; for numbers: the number text
}

type tokenKind int

const (
	tokenEOF         tokenKind = iota
	tokenWord                  // letters, digits, underscore, starting with letter or underscore
	tokenQuotedIdent           // double quoted identifier
	tokenString                // single quoted string literal
	tokenNumber                // digits with optional single dot
	tokenPunct                 // punctuation: ::, (, ), [, ], ,, =, and every other single char
)

// tokenizeCheck tokenizes a CHECK constraint definition.
// Returns the tokens and ok=false if tokenizing fails (unterminated quote, E'...' string).
func tokenizeCheck(def string) ([]checkToken, bool) {
	var tokens []checkToken
	i := 0
	for i < len(def) {
		// Skip whitespace
		if unicode.IsSpace(rune(def[i])) {
			i++
			continue
		}

		// Check for :: punctuation first (two chars)
		if i+1 < len(def) && def[i] == ':' && def[i+1] == ':' {
			tokens = append(tokens, checkToken{kind: tokenPunct, text: "::"})
			i += 2
			continue
		}

		ch := def[i]

		// Check for E'...' or e'...' prefix before parsing word
		if (ch == 'e' || ch == 'E') && i+1 < len(def) && def[i+1] == '\'' {
			return nil, false // E'...' not supported
		}

		// Single character punctuation
		if strings.ContainsAny(string(ch), "()[],=") || ch == '>' || ch == '<' || ch == '~' || ch == '|' || ch == '+' || ch == '-' || ch == '*' || ch == '/' || ch == '%' || ch == '^' || ch == '@' || ch == '#' || ch == '$' || ch == '&' || ch == '!' || ch == '?' || ch == '.' || ch == ':' || ch == ';' {
			// But don't treat '.' as punctuation if it's part of a number (handled below)
			// Don't treat '-' as punctuation if it's part of a negative number (handled in parser)
			tokens = append(tokens, checkToken{kind: tokenPunct, text: string(ch)})
			i++
			continue
		}

		// Quoted identifier: "name" with "" escape
		if ch == '"' {
			i++
			var ident strings.Builder
			closed := false
			for i < len(def) {
				if def[i] == '"' {
					if i+1 < len(def) && def[i+1] == '"' {
						ident.WriteByte('"')
						i += 2
						continue
					}
					// End of quoted identifier
					tokens = append(tokens, checkToken{kind: tokenQuotedIdent, text: ident.String()})
					i++
					closed = true
					break
				}
				ident.WriteByte(def[i])
				i++
			}
			if !closed {
				return nil, false // unterminated quote
			}
			continue
		}

		// String literal: 'text' with '' escape. E'...' is NOT supported.
		if ch == '\'' {
			i++
			var literal strings.Builder
			closed := false
			for i < len(def) {
				if def[i] == '\'' {
					if i+1 < len(def) && def[i+1] == '\'' {
						literal.WriteByte('\'')
						i += 2
						continue
					}
					// End of string literal
					tokens = append(tokens, checkToken{kind: tokenString, text: "'", value: literal.String()})
					i++
					closed = true
					break
				}
				literal.WriteByte(def[i])
				i++
			}
			if !closed {
				return nil, false // unterminated quote
			}
			continue
		}

		// Number: digits with optional single dot
		if unicode.IsDigit(rune(ch)) || (ch == '.' && i+1 < len(def) && unicode.IsDigit(rune(def[i+1]))) {
			start := i
			hasDot := false
			for i < len(def) {
				c := def[i]
				if unicode.IsDigit(rune(c)) {
					i++
					continue
				}
				if c == '.' && !hasDot {
					hasDot = true
					i++
					continue
				}
				break
			}
			numText := def[start:i]
			tokens = append(tokens, checkToken{kind: tokenNumber, text: numText, value: numText})
			continue
		}

		// Word: letters, digits, underscore, starting with letter or underscore
		if unicode.IsLetter(rune(ch)) || ch == '_' {
			start := i
			for i < len(def) {
				c := def[i]
				if unicode.IsLetter(rune(c)) || unicode.IsDigit(rune(c)) || c == '_' {
					i++
					continue
				}
				break
			}
			word := def[start:i]
			tokens = append(tokens, checkToken{kind: tokenWord, text: word})
			continue
		}

		// Any other character as punctuation
		tokens = append(tokens, checkToken{kind: tokenPunct, text: string(ch)})
		i++
	}
	tokens = append(tokens, checkToken{kind: tokenEOF})
	return tokens, true
}

// checkParser is a recursive descent parser over checkToken slice.
type checkParser struct {
	tokens     []checkToken
	pos        int
	parenDepth int // tracks balance of parentheses
}

func newCheckParser(tokens []checkToken) *checkParser {
	return &checkParser{tokens: tokens, pos: 0, parenDepth: 0}
}

func (p *checkParser) peek() checkToken {
	if p.pos < len(p.tokens) {
		return p.tokens[p.pos]
	}
	return checkToken{kind: tokenEOF}
}

func (p *checkParser) consume() checkToken {
	tok := p.peek()
	p.pos++
	return tok
}

func (p *checkParser) expect(kind tokenKind, text ...string) bool {
	tok := p.peek()
	if tok.kind != kind {
		return false
	}
	if len(text) > 0 {
		for _, t := range text {
			if strings.EqualFold(tok.text, t) {
				p.consume()
				return true
			}
		}
		return false
	}
	p.consume()
	return true
}

func (p *checkParser) expectWord(text string) bool {
	tok := p.peek()
	if tok.kind != tokenWord {
		return false
	}
	if strings.EqualFold(tok.text, text) {
		p.consume()
		return true
	}
	return false
}

func (p *checkParser) expectPunct(text string) bool {
	tok := p.peek()
	if tok.kind != tokenPunct || tok.text != text {
		return false
	}
	p.consume()
	if text == "(" {
		p.parenDepth++
	} else if text == ")" {
		p.parenDepth--
		if p.parenDepth < 0 {
			// More closing than opening
			return false
		}
	}
	return true
}

// parseParenOptional parses zero or more opening parentheses.
func (p *checkParser) parseParenOptional() {
	for p.expectPunct("(") {
		// continue
	}
}

// parseParenCloseOptional parses zero or more closing parentheses.
func (p *checkParser) parseParenCloseOptional() {
	for p.expectPunct(")") {
		// continue
	}
}

// parseType parses a type name: one or more words, optionally followed by ( number [, number] ).
func (p *checkParser) parseType() bool {
	// Must have at least one word
	if !p.expect(tokenWord) {
		return false
	}
	// Additional words (e.g., "character varying")
	for p.peek().kind == tokenWord {
		p.consume()
	}
	// Optional ( number [, number] )
	if p.expectPunct("(") {
		if !p.expect(tokenNumber) {
			return false
		}
		if p.expectPunct(",") {
			if !p.expect(tokenNumber) {
				return false
			}
		}
		if !p.expectPunct(")") {
			return false
		}
	}
	return true
}

// parseLHS parses the left-hand side: column name (word or quoted ident) optionally wrapped in extra parens, optionally followed by :: TYPE.
func (p *checkParser) parseLHS() (string, bool) {
	p.parseParenOptional()

	var colName string
	tok := p.peek()
	if tok.kind == tokenWord {
		colName = tok.text
		p.consume()
	} else if tok.kind == tokenQuotedIdent {
		colName = tok.text
		p.consume()
	} else {
		return "", false
	}

	p.parseParenCloseOptional()

	// Optional :: TYPE
	if p.expectPunct("::") {
		if !p.parseType() {
			return "", false
		}
	}

	return colName, true
}

// parseLIT parses a literal: string literal or number optionally preceded by - punct, optionally followed by :: TYPE.
func (p *checkParser) parseLIT() bool {
	// Optional leading minus
	if p.expectPunct("-") {
		// minus consumed, continue to literal
	}

	tok := p.peek()
	if tok.kind == tokenString {
		p.consume()
	} else if tok.kind == tokenNumber {
		p.consume()
	} else {
		return false
	}

	// Optional :: TYPE
	if p.expectPunct("::") {
		if !p.parseType() {
			return false
		}
	}
	return true
}

// enumeratedColumn checks if the entire definition matches the enumerated check grammar.
// Returns the column name and true if it matches exactly.
func enumeratedColumn(def string) (string, bool) {
	tokens, ok := tokenizeCheck(def)
	if !ok {
		return "", false
	}
	p := newCheckParser(tokens)

	// CHECK
	if !p.expectWord("CHECK") {
		return "", false
	}

	// '('
	if !p.expectPunct("(") {
		return "", false
	}

	// PAREN*
	p.parseParenOptional()

	// LHS (column name)
	colName, ok := p.parseLHS()
	if !ok {
		return "", false
	}

	// PAREN_CLOSE*
	p.parseParenCloseOptional()

	// '='
	if !p.expectPunct("=") {
		return "", false
	}

	// ANY
	if !p.expectWord("ANY") {
		return "", false
	}

	// '('
	if !p.expectPunct("(") {
		return "", false
	}

	// Optional '('
	p.expectPunct("(")

	// ARRAY
	if !p.expectWord("ARRAY") {
		return "", false
	}

	// '['
	if !p.expectPunct("[") {
		return "", false
	}

	// LIT (first element)
	if !p.parseLIT() {
		return "", false
	}

	// (',' LIT)*
	for p.expectPunct(",") {
		if !p.parseLIT() {
			return "", false
		}
	}

	// ']'
	if !p.expectPunct("]") {
		return "", false
	}

	// Optional :: TYPE
	if p.expectPunct("::") {
		if !p.parseType() {
			return "", false
		}
	}

	// Optional ')'
	p.expectPunct(")")

	// Optional :: TYPE [ '[' ']' ]
	if p.expectPunct("::") {
		if !p.parseType() {
			return "", false
		}
		// Optional [] for array type
		if p.expectPunct("[") {
			if !p.expectPunct("]") {
				return "", false
			}
		}
	}

	// ')'
	if !p.expectPunct(")") {
		return "", false
	}

	// PAREN_CLOSE*
	p.parseParenCloseOptional()

	// Optional NOT VALID
	if p.expectWord("NOT") {
		if !p.expectWord("VALID") {
			return "", false
		}
	}

	// Paren depth must be zero (all parentheses balanced)
	if p.parenDepth != 0 {
		return "", false
	}

	// Must be at EOF
	if p.peek().kind != tokenEOF {
		return "", false
	}

	return colName, true
}

// checkMentionsNull reports true if any WORD token (never inside a string or quoted identifier)
// equals, case insensitively, one of NULL, IS, COALESCE, NULLIF, DISTINCT.
// Also returns true when tokenizing fails (fail closed).
func checkMentionsNull(def string) bool {
	tokens, ok := tokenizeCheck(def)
	if !ok {
		return true // fail closed
	}
	for _, tok := range tokens {
		if tok.kind == tokenWord {
			upper := strings.ToUpper(tok.text)
			if upper == "NULL" || upper == "IS" || upper == "COALESCE" || upper == "NULLIF" || upper == "DISTINCT" {
				return true
			}
		}
	}
	return false
}
