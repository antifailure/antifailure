package insights

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// fileTx runs one migration file with the transactions its tool would use.
//
// THE FAILURE. Every file ran in one transaction. Postgres refuses CREATE INDEX
// CONCURRENTLY there, so the safe way to add an index failed the check, and the
// blocking way passed it.
//
// What the tools do, read from their source on 2026-12-23:
//
//   - Prisma from 7.4 sends each statement on its own. Before that the whole
//     file went as one script, so only a file with nothing else in it worked.
//   - The Supabase CLI runs such a statement alone and the rest in batches.
//   - Flyway runs the whole file without a transaction, and refuses a file that
//     mixes both kinds unless `mixed` is set.
//   - Drizzle runs everything in one transaction, so it always fails.
//
// So the statements around such a statement share a transaction, and it runs
// alone. Only one that stays inside this copy's database may do that. The server
// can hold other copies and the goldens, and there the transaction is what makes
// Postgres refuse DROP DATABASE. So everything not recognised stays in it.
// The two cases this lets through are an old Prisma and a mixed Flyway
// file. The version and the setting are not in the migration, and a failure
// invented here would cost more than one the tool reports by itself.
type fileTx struct {
	limits  *migrationLimits
	conn    *pgx.Conn
	tx      pgx.Tx
	whole   bool
	partial bool // A commit or a standalone statement may have taken effect.
	// own is true between a BEGIN and a COMMIT the file wrote itself. A
	// statement that needs to be alone fails in there in production too.
	own bool
	// self is this connection's database and login, read before the first
	// statement.
	self *self
	// beforeCommit, when set, is called while the transaction still holds its
	// locks. A file with a statement that runs alone commits more than once.
	beforeCommit func(context.Context)
}

// declined is a statement that Antifailure would not run. That says nothing about
// the migration, which can be a healthy one.
type declined string

func (d declined) Error() string { return string(d) }

// exec runs one statement, and reports false for the ones it takes over: the
// file's own BEGIN and COMMIT, which would end the transaction held here.
func (f *fileTx) exec(ctx context.Context, sql string) (bool, error) {
	if f.self == nil {
		who, err := readSelf(ctx, f.conn)
		if err != nil {
			return false, err
		}
		f.self = who
	}
	if what := reachesTheServer(sql, *f.self); what != "" {
		return false, declined(what + " can change more of the database server than this copy, " +
			"so Antifailure does not run it. Do it outside your migrations")
	}
	words := tokens(sql)
	if words.start("COPY") && (words.has("FROM", "STDIN") || words.has("TO", "STDOUT")) {
		// The rows stand behind the statement and are not SQL. The server would
		// wait for them for ever.
		return false, declined("COPY FROM STDIN reads rows that follow in the file, and this check cannot send them")
	}
	switch {
	case words.start("BEGIN"), words.start("START"):
		f.own = true
		return false, nil
	case words.start("ROLLBACK") && words.has("TO"):
		// Back to a savepoint. The transaction goes on, and so does the file's.
	case words.start("COMMIT"), words.start("END"), words.start("ROLLBACK"), words.start("ABORT"):
		ends := f.own && !f.whole && (words.start("COMMIT") || words.start("END"))
		f.own = f.own && words.has("AND", "CHAIN")
		if ends {
			// The file gives its locks back here, so the statements after it must not
			// look as if they held them.
			return false, f.commit(ctx)
		}
		return false, nil
	}
	if !f.whole && !f.own && runsAlone(sql, f.major()) {
		if err := f.commit(ctx); err != nil {
			return false, err
		}
		f.partial = true
		return true, f.one(ctx, sql)
	}
	// Asked of the server and not remembered: a statement can end a transaction
	// in a way nobody here recognised, and the next one must not run without.
	if f.tx != nil && f.conn.PgConn().TxStatus() == 'I' {
		f.partial = true
		f.tx = nil
	}
	if f.tx == nil {
		tx, err := f.conn.Begin(ctx)
		if err != nil {
			return false, err
		}
		f.tx = tx
	}
	return true, f.one(ctx, sql)
}

// one sends a single statement. This protocol refuses text that holds two, so
// where Split and Postgres disagree about the end of a statement the file fails
// and the hidden half does not run.
func (f *fileTx) one(ctx context.Context, sql string) error {
	f.limits.running()
	_, err := f.conn.PgConn().ExecParams(ctx, sql, nil, nil, nil, nil).Close()
	if err != nil {
		return f.limits.failure(ctx, err)
	}
	f.limits.applied(sql)
	return nil
}

// major is the server's major version, or 0 when it does not say.
func (f *fileTx) major() int { return serverMajor(f.conn) }

func serverMajor(conn *pgx.Conn) int {
	v, _, _ := strings.Cut(conn.PgConn().ParameterStatus("server_version"), ".")
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}

func (f *fileTx) commit(ctx context.Context) error {
	if f.tx == nil {
		return nil
	}
	f.partial = true
	tx := f.tx
	f.tx = nil
	if f.conn.PgConn().TxStatus() == 'I' {
		return nil
	}
	if f.beforeCommit != nil {
		f.beforeCommit(ctx)
	}
	if err := tx.Commit(ctx); err != nil {
		return f.limits.failure(ctx, err)
	}
	f.limits.committed()
	return nil
}

func (f *fileTx) rollback(ctx context.Context) {
	if f.tx != nil {
		_ = f.tx.Rollback(ctx)
		f.tx = nil
	}
}

// keywords is a statement folded, with every quoted name and string replaced by
// one mark, so a name that spells a keyword is not read as one.
func keywords(sql string) string {
	var b strings.Builder
	for i := 0; i < len(sql); {
		if c := sql[i]; c == '"' || c == '\'' {
			if c == '\'' && isEscapeString(sql, i) {
				i = scanEscaped(sql, i)
			} else {
				i = scanQuoted(sql, i, c)
			}
			b.WriteString("?")
			continue
		}
		b.WriteByte(sql[i])
		i++
	}
	return fold(b.String())
}

// runsAlone reports whether Postgres refuses this statement inside a
// transaction block although it stays inside one database.
func runsAlone(sql string, major int) bool {
	s := keywords(sql)
	has := func(prefix string) bool { return strings.HasPrefix(s+" ", prefix+" ") }
	switch {
	case has("CREATE INDEX CONCURRENTLY"), has("CREATE UNIQUE INDEX CONCURRENTLY"),
		has("DROP INDEX CONCURRENTLY"), has("VACUUM"), strings.HasPrefix(s, "VACUUM("):
		return true
	case has("REINDEX"), strings.HasPrefix(s, "REINDEX("):
		return strings.Contains(s, "CONCURRENTLY")
	case has("ALTER TABLE"):
		return strings.Contains(s, " DETACH PARTITION ") && strings.HasSuffix(s, " CONCURRENTLY")
	case has("ALTER TYPE"):
		return major > 0 && major < 12 && strings.Contains(s, " ADD VALUE ")
	}
	return false
}
