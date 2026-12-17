package subset

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"
)

// wireRecorder is a Postgres that says yes to everything and writes down
// which protocol each piece of SQL arrived on. It needs no server, which is
// what lets the property below run on every test run rather than only where
// Docker is.
type wireRecorder struct {
	mu     sync.Mutex
	simple []string // Query messages: the protocol that runs several statements
	parsed []string // Parse messages: the protocol that refuses more than one
}

func (w *wireRecorder) serve(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		be := pgproto3.NewBackend(conn, conn)
		if _, err := be.ReceiveStartupMessage(); err != nil {
			return
		}
		be.Send(&pgproto3.AuthenticationOk{})
		be.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "17.1"})
		be.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
		be.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
		be.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 1}})
		be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		if err := be.Flush(); err != nil {
			return
		}
		for {
			msg, err := be.Receive()
			if err != nil {
				return
			}
			switch m := msg.(type) {
			case *pgproto3.Query:
				w.mu.Lock()
				w.simple = append(w.simple, m.String)
				w.mu.Unlock()
				be.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 0")})
				be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			case *pgproto3.Parse:
				w.mu.Lock()
				w.parsed = append(w.parsed, m.Query)
				w.mu.Unlock()
				be.Send(&pgproto3.ParseComplete{})
			case *pgproto3.Describe:
				be.Send(&pgproto3.ParameterDescription{})
				be.Send(&pgproto3.NoData{})
			case *pgproto3.Sync:
				be.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			case *pgproto3.Terminate:
				return
			}
			if err := be.Flush(); err != nil {
				return
			}
		}
	}()
	return "postgres://u@" + l.Addr().String() + "/db?sslmode=disable"
}

func TestCheckSeed_SendsThePredicateOnlyThroughParse(t *testing.T) {
	// The read only transaction is the boundary around a manifest's SQL, and
	// the simple query protocol runs as many statements as a string holds. A
	// predicate that closes its parentheses, commits, and writes was a writer
	// against production the moment checkSeed sent it that way. Parse refuses
	// a second command, so the predicate must reach the server through Parse
	// and never through Query.
	const predicate = `region = 'eu')) x; COMMIT; DELETE FROM audit_log; COMMIT; ` +
		`SELECT 1 FROM (SELECT 1 AS region WHERE (true`
	tenants := Table{
		Schema: "public", Name: "tenants",
		Columns:    []Column{{Name: "region", Type: "text"}},
		PrimaryKey: []string{"region"},
	}
	plan, err := Build(&Catalog{Tables: []Table{tenants}}, Config{
		SeedTable: "tenants", SeedWhere: predicate,
	})
	require.NoError(t, err)

	rec := &wireRecorder{}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, rec.serve(t))
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()

	require.NoError(t, checkSeed(ctx, conn, plan))

	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, q := range rec.simple {
		require.NotContains(t, q, "DELETE FROM audit_log",
			"the predicate went out on the protocol that runs every statement in it")
	}
	require.NotEmpty(t, rec.parsed, "the predicate was not checked at all")
	require.True(t, strings.Contains(strings.Join(rec.parsed, "\n"), "DELETE FROM audit_log"),
		"the predicate was checked through Parse, which refuses a second command")
}
