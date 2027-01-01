package insights

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// The same looks at the locks as in a rehearsal, for a run in which an application
// uses the database at the same time.

// MigrationSession is the application_name of the sessions that apply migrations. It tells
// them apart from those of the application. A tool that gives its session a name of its own
// cannot be told apart.
const MigrationSession = "antifailure-migration"

// LiveWatch looks at what a migration locks while an application is running.
type LiveWatch struct {
	conn    *pgx.Conn
	locks   *sampler
	waits   *waitLog
	capture *capture
	remove  func()
}

// Watched is what a LiveWatch saw.
type Watched struct {
	// Waits are the tables that others had to wait for. Nil means that nobody could look,
	// and an empty list that there were none.
	Waits []Wait
	// Others are tables that a session closed of which nobody can say whose it was.
	Others []Wait
	// Commands is how many commands of the migration that change the schema the server saw,
	// and Counted says that it could be asked. Unclaimed are those of which nobody can say
	// whose they were.
	Commands, Unclaimed int
	Counted             bool
	// Removes says that the migration drops or renames a table or a column.
	Removes bool
	// Widest is the longest time in which nobody looked.
	Widest time.Duration
	// CutOff says that the looks ended before the watch did.
	CutOff bool
}

// Between is from when to when others had to wait, by the clock of this computer. Each
// end is known to one look, so the time can be a little longer than MS.
func (w Wait) Between() (from, to time.Time) { return w.since, w.until }

// Seen is the wait with those times.
func (w Wait) Seen(from, to time.Time) Wait {
	w.since, w.until = from, to
	return w
}

// WatchLive starts to look. Both connections belong to the watch until Finish, and
// closing them is left to the caller.
//
// With alone, only the sessions of the migration count, and what the application locks is
// not told as the migration's. Without it, everybody's locks count.
func WatchLive(ctx context.Context, conn, watch *pgx.Conn, alone bool) (*LiveWatch, error) {
	var exclude []int32
	query := `SELECT pg_backend_pid()`
	if alone {
		query = `SELECT pid FROM pg_stat_activity WHERE datname = current_database()`
	}
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	if exclude, err = pgx.CollectRows(rows, pgx.RowTo[int32]); err != nil {
		return nil, err
	}
	w := &LiveWatch{conn: conn, remove: func() {}}
	if alone {
		// Without the right to do this, the waits have no statement. They are still right.
		if c, remove, err := installCapture(ctx, conn); err == nil {
			w.capture, w.remove = c, remove
		}
	}
	if w.waits = newWaitLog(ctx, watch); w.waits != nil {
		w.waits.apart = true
		if alone {
			w.waits.only = MigrationSession
		}
	}
	w.locks = watchLocks(ctx, watch, exclude, LockSampleInterval, w.waits)
	return w, nil
}

// Finish stops looking and says what was seen. files are the SQL files that ran, when they
// are known. The server tells only of commands that change the schema, and a lock can last
// because of something else.
func (w *LiveWatch) Finish(ctx context.Context, files []Migration) Watched {
	w.locks.finish()
	defer w.remove()
	out := Watched{Widest: w.locks.apart(), CutOff: w.locks.cutOff}
	var ran []StatementTiming
	if w.capture != nil {
		waitForQuiet(ctx, w.conn, 5*time.Second)
		all := w.capture.timings(ctx)
		ran = slices.DeleteFunc(slices.Clone(all), func(t StatementTiming) bool { return t.session != MigrationSession })
		out.Commands, out.Unclaimed, out.Counted = len(ran), len(all)-len(ran), true
	}
	// SQL files run in a session of ours. A command of the project opens its own, and does
	// not have to give them the name that it was told. Neither does a file that sets one, or
	// that opens a session from inside the database.
	ours := len(files) > 0 && !w.opensSessions(ctx) && !slices.ContainsFunc(files, func(m Migration) bool {
		return ownSession.MatchString(m.SQL)
	})
	if len(files) > 0 {
		ran = fromFiles(files, ran)
	}
	out.Waits, out.Removes = w.waits.result(ran), removes(ran)
	if !ours {
		out.Others = w.waits.others()
	}
	return out
}

var ownSession = regexp.MustCompile(`(?i)application_name|dblink|postgres_fdw`)

// opensSessions reports whether the database has an extension with which a statement can
// work in another session. A foreign table does not say so in the statement.
func (w *LiveWatch) opensSessions(ctx context.Context) bool {
	var has bool
	err := w.conn.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_extension WHERE extname IN ('dblink', 'postgres_fdw'))`).Scan(&has)
	return has || err != nil
}

// removes reports whether a statement takes away what the release that runs today can use.
func removes(ran []StatementTiming) bool {
	return slices.ContainsFunc(ran, func(t StatementTiming) bool {
		return slices.ContainsFunc(NarrowingChanges(t.CommandStatements()), func(c SchemaChange) bool {
			return slices.Contains([]ChangeKind{ChangeDropColumn, ChangeRenameColumn, ChangeDropTable, ChangeRenameTable}, c.Kind)
		})
	})
}

// fromFiles are the statements of the files in their order, with the times that the server
// has for some of them.
func fromFiles(files []Migration, timed []StatementTiming) (out []StatementTiming) {
	for _, m := range files {
		for _, st := range Split(m.Name, m.SQL) {
			one := StatementTiming{Migration: m.Name, Index: st.Index, SQL: normalise(st.SQL), raw: st.SQL}
			if i := slices.IndexFunc(timed, func(t StatementTiming) bool { return sameSQL(t.raw, st.SQL) }); i >= 0 {
				one.MS = timed[i].MS
			}
			out = append(out, one)
		}
	}
	return out
}

// MigrationStopped says why an Apply ended. fault is only true when the migration itself
// was the reason. Everything else, such as a container that did not start or a copy that ran
// out of space, says nothing about it. cause is in words of our own, or empty when there
// are none.
func MigrationStopped(err error) (fault bool, cause string) {
	var r Rehearsal
	r.stop(err)
	var taken networkInUse
	if errors.As(err, &taken) {
		return false, taken.Error() // with the command that removes it
	}
	if r.Interrupted != "" {
		cause, _ = r.Interrupted.Advice()
		return false, cause
	}
	if r.Declined {
		return false, r.Error
	}
	var ran *applyFailure
	var command *classifiedFailure
	var own *migrationTimeout
	return errors.As(err, &ran) || errors.As(err, &command) || errors.As(err, &own), ""
}
