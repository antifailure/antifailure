package insights

import (
	"context"
	"slices"
	"strings"
	"unicode"

	"github.com/jackc/pgx/v5"
)

// What a migration may change besides its own database.
//
// THE FAILURE. One server can hold every copy and every golden, and they share
// one login. A golden is kept safe by a mark in the catalog, and the proof that
// it was masked is its comment. ALTER DATABASE and COMMENT work inside a
// transaction, so a migration could take the mark off another copy's golden, or
// write the proof for one that nobody masked.
//
// This reads the statement, so it is the part with a clear message. SQL that
// builds its text while it runs, in a DO block, is not seen here.

// self is the database and the login a migration runs with.
type self struct {
	db, user string
	// recorded is true when the database's comment is the provider's record of
	// this copy.
	recorded bool
}

func readSelf(ctx context.Context, conn *pgx.Conn) (*self, error) {
	var s self
	err := conn.QueryRow(ctx, `
SELECT current_database(), session_user,
       coalesce(shobj_description(oid, 'pg_database'), '') LIKE '{%"antifailure"%'
FROM pg_database WHERE datname = current_database()`).Scan(&s.db, &s.user, &s.recorded)
	return &s, err
}

// token is one word of a statement. name is what Postgres takes it for when it
// is the name of something.
type token struct {
	name           string
	quoted         bool
	literal, empty bool
	unsafeForCode  bool
}

type tokenList []token

// tokens cuts a statement into words, quoted names and single marks. A string is
// one quoted token with nothing in it.
func tokens(sql string) tokenList {
	var out tokenList
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '"':
			end := scanQuoted(sql, i, c)
			name := strings.TrimSuffix(sql[i+1:end], `"`)
			if n := len(out); n > 1 && out[n-1].name == "&" && out[n-2].name == "u" {
				name = "" // U&"..." can spell any name, so it is none we know
			}
			out = append(out, token{name: strings.ReplaceAll(name, `""`, `"`), quoted: true})
			i = end
		case c == '\'':
			start := i
			if isEscapeString(sql, i) {
				i = scanEscaped(sql, i)
			} else {
				i = scanQuoted(sql, i, c)
			}
			// Keep no literal text. For a code conversion, even a nested
			// replacement must not inspect digits or letters or add a log delimiter.
			unsafe := strings.ContainsFunc(sql[start:i], func(r rune) bool {
				return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '"' || r == '\n' || r == '\r'
			})
			out = append(out, token{quoted: true, literal: true, empty: i == start+2, unsafeForCode: unsafe})
		case isIdentByte(c) || c >= 0x80:
			start := i
			for i < len(sql) && (isIdentByte(sql[i]) || sql[i] == '$' || sql[i] >= 0x80) {
				i++
			}
			out = append(out, token{name: strings.ToLower(sql[start:i])})
		case strings.IndexByte(" \t\r\n\v\f", c) >= 0:
			i++
		default:
			out = append(out, token{name: string(c)})
			i++
		}
	}
	return out
}

// at reports whether these keywords stand at i. A quoted name is no keyword.
func (l tokenList) at(i int, words ...string) bool {
	if i < 0 || i+len(words) > len(l) {
		return false
	}
	for k, w := range words {
		if l[i+k].quoted || l[i+k].name != strings.ToLower(w) {
			return false
		}
	}
	return true
}

func (l tokenList) start(words ...string) bool { return l.at(0, words...) }

func (l tokenList) has(words ...string) bool { return l.find(words...) >= 0 }

// find is the index just past these keywords, or -1.
func (l tokenList) find(words ...string) int {
	for i := range l {
		if l.at(i, words...) {
			return i + len(words)
		}
	}
	return -1
}

// is reports whether the token at i names this thing.
func (l tokenList) is(i int, name string) bool {
	return i >= 0 && i < len(l) && l[i].name != "" && l[i].name == name
}

// setsParameter reports whether SET or RESET of a parameter stands at i.
func (l tokenList) setsParameter(i int) bool {
	return (l.at(i, "SET") && !l.at(i+1, "TABLESPACE")) || l.at(i, "RESET")
}

// reachesTheServer names a statement that can change more than the database it
// runs in, and is empty for any other. ALTER ROLE for another role and settings
// on this database are left alone: healthy projects set lock_timeout that way.
func reachesTheServer(sql string, me self) string {
	l := tokens(sql)
	for _, two := range [][2]string{
		{"ALTER", "SYSTEM"}, {"CREATE", "DATABASE"}, {"DROP", "DATABASE"},
		{"CREATE", "TABLESPACE"}, {"DROP", "TABLESPACE"}, {"ALTER", "TABLESPACE"},
		{"PREPARE", "TRANSACTION"}, {"COMMIT", "PREPARED"}, {"ROLLBACK", "PREPARED"},
	} {
		if l.start(two[0], two[1]) {
			return two[0] + " " + two[1]
		}
	}
	switch {
	case l.start("ALTER", "DATABASE"):
		if !l.is(2, me.db) || !l.setsParameter(3) {
			return "ALTER DATABASE"
		}
	case l.start("COMMENT", "ON", "DATABASE"):
		if !l.is(3, me.db) || me.recorded {
			return "COMMENT ON DATABASE"
		}
	case l.start("GRANT"), l.start("REVOKE"):
		if i := l.find("ON", "DATABASE"); i >= 0 {
			for ; i < len(l) && !l.at(i, "TO") && !l.at(i, "FROM"); i++ {
				if !l.is(i, me.db) && !l.at(i, ",") {
					return "GRANT or REVOKE ON DATABASE"
				}
			}
		}
	case l.start("REASSIGN", "OWNED"):
		// It hands over databases as well.
		if l.names(me.user) {
			return "REASSIGN OWNED for the login of this copy"
		}
	case l.start("ALTER"), l.start("DROP"):
		if !l.at(1, "ROLE") && !l.at(1, "USER") && !l.at(1, "GROUP") || l.at(2, "MAPPING") {
			return ""
		}
		own := l.names(me.user) || l.has("U", "&")
		if l.start("ALTER") {
			// Only the role it is about, and not one that is named further on.
			own = l[:min(3, len(l))].names(me.user) || l.at(2, "ALL") || l.at(2, "U", "&")
			if i := l.find("IN", "DATABASE"); own && i == 5 && l.is(i, me.db) && l.setsParameter(i+1) {
				return ""
			}
		}
		if own {
			return strings.ToUpper(l[0].name) + " ROLE for the login of this copy"
		}
	}
	return ""
}

// names reports whether the list names this login, by its name or by the words
// that stand for it.
func (l tokenList) names(user string) bool {
	return slices.ContainsFunc(l, func(t token) bool {
		if t.name == user && user != "" {
			return true
		}
		return !t.quoted && (t.name == "current_user" || t.name == "session_user" || t.name == "current_role")
	})
}
