package insights

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// RunsAlone is the list in filetx.go.
var RunsAlone = runsAlone

// ReachesTheServer is the list in server.go, for a login and a database.
func ReachesTheServer(sql, db, user string, recorded bool) string {
	return reachesTheServer(sql, self{db: db, user: user, recorded: recorded})
}

// FileTx is one file's transaction, statement by statement.
type FileTx = fileTx

// NewFileTx starts one on a connection.
func NewFileTx(conn *pgx.Conn) *FileTx { return &fileTx{conn: conn} }

// Exec is exec.
func (f *fileTx) Exec(ctx context.Context, sql string) (bool, error) { return f.exec(ctx, sql) }

// IsActiveTransaction reports the error Postgres gives a statement that cannot
// run inside a transaction block.
func IsActiveTransaction(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "25001"
}

// CollectTo is Collect with the number of statements kept in all chosen by the
// test, so the cut can be reached without recording a thousand statements.
var CollectTo = collect
