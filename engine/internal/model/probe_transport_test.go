package model_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/model"
)

// closedPort is an address nothing is listening on: a server that was started
// to learn a free port and stopped before the probe runs.
func closedPort(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()
	return host
}

func TestProbeNeverQuotesATokenCarriedAsTheUserNameOfAnUnreachableGateway(t *testing.T) {
	// The transport's own error quotes the address it could not reach. It
	// hides a password and prints a user name, and a gateway token written as
	// https://TOKEN@host is a user name.
	host := closedPort(t)
	cfg := gatewayConfig(t, "http://Tk5Tok2@"+host)

	res := model.Probe(context.Background(), http.DefaultClient, cfg, fixedNow)

	require.Equal(t, model.OutcomeUnreachable, res.Outcome)
	require.NotContains(t, res.Detail, "Tk5Tok2")
	require.NotContains(t, res.NextStep, "Tk5Tok2")
	require.Contains(t, res.Detail, host, "the result still says which address did not answer")
	require.Contains(t, res.Detail, "connect", "and still carries what the transport said was wrong")
}
