package personas

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// ownsUsers is that the users table is the application's own. One that a
// framework made is described completely by its scheme.
func (a *SQLAdapter) ownsUsers() bool { return a.scheme.Name == "generic" }

// usersFor is the users table for one test user. An attribute without a mapping
// goes in the column with its name, which is what the guide says. A table with a
// JSON column keeps such an attribute there, as it always did.
func (a *SQLAdapter) usersFor(ctx context.Context, p schema.Persona) (Table, error) {
	t := a.scheme.Users
	if !a.ownsUsers() || t.JSON != "" {
		return t, nil
	}
	written := append([]string{t.ID, t.Email, t.Password, t.Role, t.Phone}, t.Timestamps...)
	mapped := maps.Clone(t.Attributes)
	if mapped == nil {
		mapped = map[string]string{}
	}
	for _, name := range SortedAttributes(p.Attributes) {
		if mapped[name] != "" || slices.Contains(written, name) {
			continue
		}
		found, err := (ConnProbe{Conn: a.conn}).HasColumn(ctx, t.schema(), t.Name, name)
		if err != nil {
			return t, err
		}
		if found {
			mapped[name] = name
		}
	}
	t.Attributes = mapped
	return t, nil
}

func (t Table) schema() string {
	if t.Schema == "" {
		return "public"
	}
	return t.Schema
}

// filling is a value for a required column: SQL, or a parameter.
type filling struct {
	sql string
	arg any
}

// These are the columns whose names say what an ordinary new user has in them.
// Every other required column is named to the reader and not filled in: a value
// that is only allowed by its type can keep the user from signing in, or put them
// in somebody else's team, and nobody would be told.
var (
	callsSomebody = regexp.MustCompile(`(?i)^(full|first|last|middle|given|family|display|user|nick|screen|short|public|login|preferred|legal)?_?(name|handle|slug|initials|surname|nickname|username)$`)
	countsUp      = regexp.MustCompile(`^(?i:(.*_)?(count|total|visits|logins|points|credits|score|balance|attempts|failures))$|[a-z](Count|Total)$`)
	hasHappened   = regexp.MustCompile(`(?i)^(date_?)?(created|updated|modified|changed|registered|joined|inserted|added|signed_?up|member_?since)(_?(at|on|date|time))?$`)
	lettingIn     = map[string]bool{
		"active": true, "isactive": true, "activated": true, "isactivated": true, "enabled": true, "isenabled": true,
		"verified": true, "isverified": true, "emailverified": true, "isemailverified": true,
		"confirmed": true, "isconfirmed": true, "emailconfirmed": true, "isemailconfirmed": true,
		"approved": true, "isapproved": true, "canlogin": true, "loginenabled": true,
	}
	// A yes or no with one of these in its name may decide whether the user gets
	// in. The opposite of one, and a second factor, are no by nature.
	mayLetIn    = regexp.MustCompile(`active|enabled|verified|confirmed|approved|allowed|valid|authori[sz]ed|granted|permitted|signin|login`)
	isNo        = regexp.MustCompile(`^(is|has)?(inactive|unverified|unconfirmed|unapproved|disallowed|unauthori[sz]ed|(email|phone)?invalid|(email|phone)(unverified|unconfirmed)|(mfa|2fa|totp|twofactor)(enabled|active|verified|confirmed))$`)
	holdsSecret = regexp.MustCompile(`(?i)pass|pwd|secret|hash|token|salt|digest|credential|key$|\bpin$|_pin$`)
)

// missing is what to put in the column whose absence made the database refuse the
// row, and false when that is not the reason or nothing sensible can be said.
//
// A handmade users table nearly always requires something like a name. Without
// this no test user could be created there and nothing was tested.
func (a *SQLAdapter) missing(ctx context.Context, err error, t Table, p schema.Persona) (string, filling, bool) {
	var pg *pgconn.PgError
	if !a.ownsUsers() || !errors.As(err, &pg) || pg.Code != "23502" ||
		// A trigger can write to another table, which has columns of its own.
		pg.TableName != t.Name || pg.SchemaName != t.schema() {
		return "", filling{}, false
	}
	col := pg.ColumnName
	if holdsSecret.MatchString(col) || slices.Contains([]string{t.Email, t.Password, t.Role, t.Phone}, col) {
		return "", filling{}, false
	}
	if value, given := p.Attributes[col]; given {
		return col, filling{arg: value}, true
	}
	var kind string
	var limit int
	var points bool
	if a.conn.QueryRow(ctx, `
		SELECT CASE WHEN t.typname IN ('json', 'jsonb', 'uuid') THEN t.typname::text ELSE t.typcategory::text END,
		       CASE WHEN t.typname IN ('varchar', 'bpchar') AND a.atttypmod > 4 THEN a.atttypmod - 4 ELSE 0 END,
		       EXISTS (SELECT 1 FROM pg_constraint c WHERE c.conrelid = a.attrelid AND c.contype = 'f' AND a.attnum = ANY (c.conkey))
		FROM pg_attribute a JOIN pg_type t ON t.oid = a.atttypid
		WHERE a.attrelid = to_regclass($1) AND a.attname = $2`, t.qualified(), col).Scan(&kind, &limit, &points) != nil || points {
		return "", filling{}, false
	}
	switch {
	case col == t.ID && (kind == "uuid" || kind == "S" && (limit == 0 || limit >= 36)):
		return col, filling{sql: "gen_random_uuid()"}, true
	case col == t.ID:
	case kind == "S" && callsSomebody.MatchString(col):
		text := []rune(p.Name)
		if limit > 0 && len(text) > limit {
			text = text[:limit]
		}
		return col, filling{arg: string(text)}, true
	case kind == "B":
		plain := strings.ToLower(strings.ReplaceAll(col, "_", ""))
		if !lettingIn[plain] && mayLetIn.MatchString(plain) && !isNo.MatchString(plain) {
			return "", filling{}, false
		}
		return col, filling{sql: fmt.Sprint(lettingIn[plain])}, true
	case kind == "N" && countsUp.MatchString(col):
		return col, filling{sql: "0"}, true
	case kind == "D" && hasHappened.MatchString(col):
		return col, filling{sql: "now()"}, true
	case kind == "json" || kind == "jsonb":
		return col, filling{sql: "'{}'"}, true
	}
	return "", filling{}, false
}

// refused adds what to do to the database's reason for not taking an account.
func (a *SQLAdapter) refused(p schema.Persona, err error) error {
	err = fmt.Errorf("creating persona %q: %w", p.Name, err)
	var pg *pgconn.PgError
	// 23 is a row that breaks a rule of the table, and 22 a value of the wrong kind.
	if !a.ownsUsers() || !errors.As(err, &pg) || !strings.HasPrefix(pg.Code, "23") && !strings.HasPrefix(pg.Code, "22") {
		return err
	}
	choose := "To choose the value of a column, write it under attributes for this test user."
	switch t := a.scheme.Users; pg.ColumnName {
	case "":
		choose += " A role or a phone number goes under role or phone."
	case t.Role:
		choose = "Write the role of this test user under role."
	case t.Phone:
		choose = "Write the phone number of this test user under phone."
	case t.Password:
		choose = "The column gets a password only for a test user with login: password."
	}
	return fmt.Errorf("%w. "+choose+" "+
		"To create the users with a command of your own, set auth.adapter: seed. "+
		"If nobody signs in to your app, give the test user 'login: none'", err)
}
