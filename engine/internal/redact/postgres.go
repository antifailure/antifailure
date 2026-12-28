package redact

import (
	"regexp"
	"strings"
)

// postgresSecret finds a statement that may carry a credential: by the name of
// an option, setting, argument, column or function, or by the look of the value.
var postgresSecret = regexp.MustCompile(`(?i)passw|passphrase|pwd|secret|token|credential|bearer|` +
	`(?:api|access|private|signing|encryption|account|master)_?-?key|connection|conninfo|dblink|` +
	`crypt|pgp_|hmac|scram-sha-256|\bmd5[0-9a-f]{32}|[a-z]://[^/\s]*@`)

// PostgresStatement removes credentials before a statement from
// pg_stat_statements is shortened, compared or saved. Postgres replaces the
// values of ordinary queries with $1 itself, but keeps the text of ALTER ROLE,
// DO, CALL, SET and the like.
//
// It does not work out which value is the secret. There are too many ways to
// write one: a cast, a format call, a named argument, a string in two halves.
// When anything in the text hints at a credential, every quoted value and every
// comment goes. Nobody needs those to recognise a slow statement.
func PostgresStatement(sql string) string {
	if !postgresSecret.MatchString(sql) {
		return sql
	}
	var out strings.Builder
	keep := 0
	replace := func(start, end int, with string) {
		out.WriteString(sql[keep:start])
		out.WriteString(with)
		keep = end
	}
	const mask = "'" + Marker + "'"
	// Postgres joins string constants on separate lines, and the first one
	// decides whether a backslash escapes in the rest.
	escape := false
	for i := 0; i < len(sql); {
		start := i
		switch {
		case strings.IndexByte(" \t\r\n\f\v", sql[i]) >= 0:
			i++
		case strings.HasPrefix(sql[i:], "/*"):
			i = postgresCommentEnd(sql, i)
			replace(start, i, "/* "+Marker+" */")
		case strings.HasPrefix(sql[i:], "-\x2d"):
			for i < len(sql) && sql[i] != '\r' && sql[i] != '\n' {
				i++
			}
			replace(start+2, i, " "+Marker)
		case sql[i] == '"':
			i = postgresQuoteEnd(sql, i, false)
			escape = false
		case (sql[i] == 'e' || sql[i] == 'E' || sql[i] == 'n' || sql[i] == 'N') &&
			i+1 < len(sql) && sql[i+1] == '\'':
			escape = sql[i] == 'e' || sql[i] == 'E'
			i = postgresQuoteEnd(sql, i+1, escape)
			replace(start, i, mask)
		case strings.HasPrefix(sql[i:], "U&'") || strings.HasPrefix(sql[i:], "u&'"):
			i = postgresQuoteEnd(sql, i+2, false)
			replace(start, i, mask)
		case sql[i] == '\'':
			i = postgresQuoteEnd(sql, i, escape)
			replace(start, i, mask)
		case sql[i] == '$':
			escape = false
			tag := postgresDollarTag.FindString(sql[i:])
			if tag == "" {
				i++
				continue
			}
			i += len(tag)
			if end := strings.Index(sql[i:], tag); end >= 0 {
				i += end + len(tag)
			} else {
				i = len(sql)
			}
			replace(start, i, mask)
		case postgresWord(sql[i]):
			for i < len(sql) && (postgresWord(sql[i]) || sql[i] == '$') {
				i++
			}
			escape = false
		default:
			escape = false
			i++
		}
	}
	out.WriteString(sql[keep:])
	return out.String()
}

var postgresDollarTag = regexp.MustCompile(`^\$(?:[a-zA-Z_\x80-\x{10ffff}][a-zA-Z_0-9\x80-\x{10ffff}]*)?\$`)

func postgresWord(c byte) bool {
	return c == '_' || c >= 0x80 || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

func postgresQuoteEnd(sql string, i int, escape bool) int {
	quote := sql[i]
	for i++; i < len(sql); i++ {
		switch {
		case escape && sql[i] == '\\':
			i++
		case sql[i] == quote:
			if i+1 == len(sql) || sql[i+1] != quote {
				return i + 1
			}
			i++
		}
	}
	return len(sql)
}

func postgresCommentEnd(sql string, i int) int {
	i += 2
	for depth := 1; i < len(sql) && depth > 0; {
		switch {
		case strings.HasPrefix(sql[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(sql[i:], "*/"):
			depth -= 1
			i += 2
		default:
			i++
		}
	}
	return i
}
