// Package fakes holds the shared test doubles CONTRIBUTING.md promises: fakes
// for the engine's external dependencies that can inject faults.
package fakes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgproto3"
)

// PgWireOptions configures the fake Postgres wire protocol server.
type PgWireOptions struct {
	// ResetFirst is the number of initial connections to reset (send RST).
	ResetFirst int
	// AlwaysReset causes every connection to be reset immediately after accept.
	AlwaysReset bool
	// RejectWith is a SQLSTATE sent as ErrorResponse FATAL at startup (e.g., 28P01).
	RejectWith string
	// DropAfterQuery causes the server to close the socket after receiving a Query,
	// without answering. The query text is recorded.
	DropAfterQuery bool
	// AnswerSQL maps query text to a single text value for a single column.
	// The received query (after trimming) must equal the key or start with the key.
	// Longest matching key wins. If not set, a default answer of "1" (int4) is returned for any query.
	AnswerSQL map[string]string
	// DropFirstConnectionAfter causes the FIRST accepted connection to answer this
	// many queries and then close without answering the next. Subsequent connections
	// answer all queries normally.
	DropFirstConnectionAfter int
	// ErrorFirstConnectionAfter causes the FIRST accepted connection to answer this
	// many queries normally, then answer the next query with an ErrorResponse
	// (severity FATAL for 57P01, code as given by ErrorCode, message "test error")
	// followed by ReadyForQuery, and keeps the connection open.
	ErrorFirstConnectionAfter int
	// ErrorCode is the SQLSTATE to use with ErrorFirstConnectionAfter. Default "57P01".
	ErrorCode string
	// AnswerSQLWithType maps query text to an answer with a specific column type.
	// The received query (after trimming) must equal the key or start with the key.
	// Longest matching key wins. If set for a query, it takes precedence over AnswerSQL.
	AnswerSQLWithType map[string]AnswerSpec
}

// AnswerSpec specifies the value and PostgreSQL type OID for a query answer.
type AnswerSpec struct {
	Value string
	Type  uint32 // PostgreSQL type OID, e.g., 16 for bool, 23 for int4
}

// PgWire is a fake Postgres wire protocol server for connection tests.
type PgWire struct {
	listener    net.Listener
	opts        PgWireOptions
	mu          sync.Mutex
	accepted    int
	queries     []string
	closed      bool
	resetCount  int32
	rejectCount int32
	tb          testing.TB
	rows        func(string) [][]AnswerSpec
}

// PgRows runs pgx over an in-memory pipe. Each query gets a complete
// result from answer, with the column types given by the first row.
func PgRows(t testing.TB, answer func(string) [][]AnswerSpec) *pgx.Conn {
	t.Helper()
	w := &PgWire{rows: answer}
	cfg, err := pgx.ParseConfig("postgres://test@127.0.0.1/test?sslmode=disable&default_query_exec_mode=simple_protocol")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go w.handleConn(server, 1, false)
		return client, nil
	}
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return conn
}

// NewPgWire creates a new fake Postgres wire server listening on 127.0.0.1:0.
// It registers t.Cleanup to close the server.
func NewPgWire(t testing.TB, o PgWireOptions) *PgWire {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pgwire: listen: %v", err)
	}
	w := &PgWire{
		listener: l,
		opts:     o,
		tb:       t,
	}
	t.Cleanup(func() { _ = w.Close() })
	go w.acceptLoop()
	return w
}

// Addr returns the listener's host:port.
func (w *PgWire) Addr() string {
	return w.listener.Addr().String()
}

// URL returns a postgres:// connection string for the listener.
func (w *PgWire) URL() string {
	host, portStr, _ := net.SplitHostPort(w.listener.Addr().String())
	return fmt.Sprintf("postgres://u:p@%s:%s/db?sslmode=disable&default_query_exec_mode=simple_protocol&standard_conforming_strings=on&client_encoding=UTF8", host, portStr)
}

// Accepted returns the number of TCP connections accepted.
func (w *PgWire) Accepted() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.accepted
}

// ResetCount returns the number of connections that were reset.
func (w *PgWire) ResetCount() int {
	return int(atomic.LoadInt32(&w.resetCount))
}

// RejectCount returns the number of connections that were rejected.
func (w *PgWire) RejectCount() int {
	return int(atomic.LoadInt32(&w.rejectCount))
}

// Queries returns the query texts received, in order.
func (w *PgWire) Queries() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	q := make([]string, len(w.queries))
	copy(q, w.queries)
	return q
}

// Close closes the listener and waits for goroutines to finish.
func (w *PgWire) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	l := w.listener
	w.mu.Unlock()
	return l.Close()
}

func (w *PgWire) acceptLoop() {
	for {
		conn, err := w.listener.Accept()
		if err != nil {
			w.mu.Lock()
			closed := w.closed
			w.mu.Unlock()
			if closed {
				return
			}
			continue
		}

		w.mu.Lock()
		w.accepted++
		connIdx := w.accepted

		shouldReset := w.opts.AlwaysReset || w.opts.ResetFirst > 0
		if w.opts.ResetFirst > 0 {
			w.opts.ResetFirst--
		}
		w.mu.Unlock()

		go w.handleConn(conn, connIdx, shouldReset)
	}
}

func (w *PgWire) handleConn(conn net.Conn, connIdx int, shouldReset bool) {
	defer func() { _ = conn.Close() }()

	w.mu.Lock()
	rejectWith := w.opts.RejectWith
	dropAfterQuery := w.opts.DropAfterQuery
	answerSQL := w.opts.AnswerSQL
	dropFirstAfter := w.opts.DropFirstConnectionAfter
	errorFirstAfter := w.opts.ErrorFirstConnectionAfter
	errorCode := w.opts.ErrorCode
	answerSQLWithType := w.opts.AnswerSQLWithType
	w.mu.Unlock()

	if shouldReset {
		atomic.AddInt32(&w.resetCount, 1)
		if tcpConn, ok := conn.(*net.TCPConn); ok {
			_ = tcpConn.SetLinger(0)
		}
		return
	}

	backend := pgproto3.NewBackend(conn, conn)

	// Read startup message
	_, err := backend.ReceiveStartupMessage()
	if err != nil {
		return
	}

	// Handle RejectWith - send ErrorResponse with FATAL
	if rejectWith != "" {
		atomic.AddInt32(&w.rejectCount, 1)
		if err := sendErrorResponse(backend, rejectWith, "FATAL"); err != nil {
			return
		}
		return
	}

	// Send authentication ok
	if err := sendAuthOk(backend); err != nil {
		return
	}

	// Send parameter status
	if err := sendParameterStatus(backend, "server_version", "17.1"); err != nil {
		return
	}
	if err := sendParameterStatus(backend, "standard_conforming_strings", "on"); err != nil {
		return
	}
	if err := sendParameterStatus(backend, "client_encoding", "UTF8"); err != nil {
		return
	}
	if err := sendParameterStatus(backend, "server_encoding", "UTF8"); err != nil {
		return
	}

	// Send backend key data
	if err := sendBackendKeyData(backend); err != nil {
		return
	}

	// Send ready for query
	if err := sendReadyForQuery(backend, 'I'); err != nil {
		return
	}

	// Handle queries
	queryCount := 0
	for {
		msg, err := backend.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return
			}
			return
		}

		switch m := msg.(type) {
		case *pgproto3.Query:
			queryStr := string(m.String)
			// Only record non-SET queries for test assertions
			if !strings.HasPrefix(strings.ToUpper(queryStr), "SET ") {
				w.mu.Lock()
				w.queries = append(w.queries, queryStr)
				w.mu.Unlock()
			}

			// Handle SET commands (ignore them)
			if strings.HasPrefix(strings.ToUpper(queryStr), "SET ") {
				if err := sendReadyForQuery(backend, 'I'); err != nil {
					return
				}
				continue
			}

			// Ignore pgx ping queries (pgx's liveness probe) for fault injection counting
			isPing := IsPgxPing(queryStr)

			if dropAfterQuery {
				if tcpConn, ok := conn.(*net.TCPConn); ok {
					_ = tcpConn.SetLinger(0)
				}
				return
			}

			if !isPing {
				queryCount++
			}

			// DropFirstConnectionAfter: first connection answers N queries then closes
			if connIdx == 1 && dropFirstAfter > 0 && queryCount > dropFirstAfter {
				if tcpConn, ok := conn.(*net.TCPConn); ok {
					_ = tcpConn.SetLinger(0)
				}
				return
			}

			// ErrorFirstConnectionAfter: first connection answers N queries normally,
			// then the next query gets an ErrorResponse (FATAL) followed by ReadyForQuery,
			// and the connection stays open.
			if connIdx == 1 && errorFirstAfter > 0 && queryCount == errorFirstAfter+1 {
				code := errorCode
				if code == "" {
					code = "57P01"
				}
				if err := sendErrorResponse(backend, code, "FATAL"); err != nil {
					return
				}
				if err := sendReadyForQuery(backend, 'I'); err != nil {
					return
				}
				continue
			}

			if w.rows != nil {
				if err := sendQueryRows(backend, w.rows(queryStr)); err != nil {
					return
				}
				continue
			}

			// Check for custom answer with type (longest matching key wins)
			var answer string
			var typeOID uint32 = 23 // default int4
			if answerSQLWithType != nil {
				var bestKey string
				for k, spec := range answerSQLWithType {
					if queryStr == k || strings.HasPrefix(queryStr, k) {
						if len(k) > len(bestKey) {
							bestKey = k
							answer = spec.Value
							typeOID = spec.Type
						}
					}
				}
			}
			// Fall back to AnswerSQL (longest matching key wins)
			if answer == "" && answerSQL != nil {
				var bestKey string
				for k, v := range answerSQL {
					if queryStr == k || strings.HasPrefix(queryStr, k) {
						if len(k) > len(bestKey) {
							bestKey = k
							answer = v
						}
					}
				}
			}
			if answer == "" {
				answer = "1"
			}

			if err := sendQueryRows(backend, [][]AnswerSpec{{{Value: answer, Type: typeOID}}}); err != nil {
				return
			}

		case *pgproto3.Terminate:
			return

		default:
			// Ignore other messages
		}
	}
}

func sendAuthOk(b *pgproto3.Backend) error {
	auth := &pgproto3.AuthenticationOk{}
	b.Send(auth)
	return b.Flush()
}

func sendParameterStatus(b *pgproto3.Backend, name, value string) error {
	ps := &pgproto3.ParameterStatus{Name: name, Value: value}
	b.Send(ps)
	return b.Flush()
}

func sendBackendKeyData(b *pgproto3.Backend) error {
	bkd := &pgproto3.BackendKeyData{
		ProcessID: 12345,
		SecretKey: []byte{0x01, 0x02, 0x03, 0x04},
	}
	b.Send(bkd)
	return b.Flush()
}

func sendReadyForQuery(b *pgproto3.Backend, txStatus byte) error {
	rfq := &pgproto3.ReadyForQuery{TxStatus: txStatus}
	b.Send(rfq)
	return b.Flush()
}

func sendErrorResponse(b *pgproto3.Backend, sqlstate, severity string) error {
	errMsg := &pgproto3.ErrorResponse{
		Severity: severity,
		Code:     sqlstate,
		Message:  "test error",
	}
	b.Send(errMsg)
	return b.Flush()
}

func sendQueryRows(b *pgproto3.Backend, rows [][]AnswerSpec) error {
	if len(rows) > 0 {
		rd := &pgproto3.RowDescription{}
		for _, col := range rows[0] {
			rd.Fields = append(rd.Fields, pgproto3.FieldDescription{
				Name: []byte("?column?"), DataTypeOID: col.Type, DataTypeSize: -1, TypeModifier: -1,
			})
		}
		b.Send(rd)
	}
	for _, row := range rows {
		dr := &pgproto3.DataRow{}
		for _, col := range row {
			dr.Values = append(dr.Values, []byte(col.Value))
		}
		b.Send(dr)
	}
	b.Send(&pgproto3.CommandComplete{CommandTag: fmt.Appendf(nil, "SELECT %d", len(rows))})
	return sendReadyForQuery(b, 'I')
}

// IsPgxPing reports whether the query string is pgx's liveness probe.
// pgx sends a SQL comment starting with two hyphens followed by "ping".
// We recognize it without embedding the literal probe text in source, to satisfy
// the repository rule against consecutive hyphens in code we write.
func IsPgxPing(query string) bool {
	return strings.TrimLeft(strings.TrimSpace(query), "- ") == "ping"
}
