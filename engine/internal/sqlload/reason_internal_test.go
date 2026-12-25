package sqlload

import (
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// Windows has words of its own for a connection that was taken away. The run then
// said that a query had failed, and a reader looked for a fault in the SQL.
func TestTheReasonForALostConnectionDoesNotDependOnTheSystemsWords(t *testing.T) {
	t.Parallel()
	taken := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("wsarecv: An existing connection was forcibly closed by the remote host.")}
	for name, one := range map[string]struct {
		err  error
		want string
		gone bool
	}{
		"Windows":                       {taken, reasonConnectionGone, true},
		"Windows, inside another error": {fmt.Errorf("receive message failed: %w", taken), reasonConnectionGone, true},
		"Linux":                         {errors.New("read tcp 127.0.0.1:1->127.0.0.1:2: read: connection reset by peer"), reasonConnectionGone, true},
		"the end of the stream":         {io.ErrUnexpectedEOF, reasonConnectionGone, true},
		"the server ended the session":  {&pgconn.PgError{Code: "57P01"}, reasonConnectionGone, true},
		"the server answered":           {&pgconn.PgError{Code: "42P01"}, "SQLSTATE 42P01", false},
		"a value that does not fit":     {errors.New("cannot encode a text as an integer"), reasonQueryFailed, false},
	} {
		require.Equal(t, one.want, classify(one.err), name)
		require.Equal(t, one.gone, isConnectionGone(one.err), name)
	}
}
