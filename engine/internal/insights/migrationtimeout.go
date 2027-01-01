package insights

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
)

// Track only settings that actually ran on the applier's connection.
// The sampler has a separate connection with limits of its own.
type migrationLimits struct {
	statement, lock sessionTimeout
	// ran is whose limit the last statement ran with.
	ran ownLimit
}

func newMigrationLimits() *migrationLimits {
	l := &migrationLimits{statement: *newSessionTimeout(false), lock: *newSessionTimeout(false)}
	l.statement.setting = "STATEMENT_TIMEOUT"
	return l
}

func (l *migrationLimits) applied(sql string) {
	if l == nil {
		return
	}
	words := tokens(sql)
	if !words.start("set") && !words.start("reset") && !words.start("rollback") &&
		!words.start("select", "set_config", "(") && !words.start("select", "pg_catalog", ".", "set_config", "(") {
		return
	}
	upper := fold(sql)
	upper = strings.ReplaceAll(upper, `"LOCK_TIMEOUT"`, "LOCK_TIMEOUT")
	upper = strings.ReplaceAll(upper, `"STATEMENT_TIMEOUT"`, "STATEMENT_TIMEOUT")
	upper = strings.ReplaceAll(upper, "SET_CONFIG (", "SET_CONFIG(")
	if words.start("select") && (!strings.HasSuffix(upper, ")") || words.has("where") || words.has("from")) {
		return
	}
	l.lock.apply(Statement{}, upper)
	l.statement.apply(Statement{}, upper)
}

func (l *migrationLimits) committed() {
	if l != nil {
		l.lock.commit("commit")
		l.statement.commit("commit")
	}
}

type migrationTimeout struct {
	setting string
	err     error
}

func (m *migrationTimeout) Error() string { return m.err.Error() }
func (m *migrationTimeout) Unwrap() error { return m.err }

func (l *migrationLimits) failure(ctx context.Context, err error) error {
	var pg *pgconn.PgError
	if l == nil || !errors.As(err, &pg) || raised(pg) {
		return err
	}
	if ctx.Err() != nil && (pg.Code == "57014" || pg.Code == "55P03") {
		return ctx.Err()
	}
	if ctx.Err() != nil {
		return err
	}
	switch {
	case pg.Code == "57014" && strings.Contains(pg.Message, "statement timeout") && l.statement.effective().state == timeoutOn:
		return &migrationTimeout{"statement_timeout", err}
	case pg.Code == "55P03" && strings.Contains(pg.Message, "lock timeout") && l.lock.effective().state == timeoutOn:
		return &migrationTimeout{"lock_timeout", err}
	}
	return err
}
