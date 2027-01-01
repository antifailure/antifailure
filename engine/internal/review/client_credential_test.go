package review

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestProviderClient_AnUnreachableGatewayIsNamedWithoutTheTokenInItsAddress(t *testing.T) {
	// The error becomes a run note, and a run note is written into the report
	// and the pull request comment. The transport's error quotes the address
	// it could not reach, hiding a password and printing a user name, and a
	// gateway token written as https://TOKEN@host is a user name.
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close()

	p, ok := model.Lookup("anthropic")
	require.True(t, ok)
	cfg := model.Config{
		Provider: p, Key: secrets.New("sk-test"), Model: "test-model",
		BaseURL: "http://Tk6Tok1@" + host,
	}

	_, err := NewProviderClient(cfg).Complete(context.Background(), modelcall.Compose("system", "user", nil))

	require.Error(t, err)
	require.NotContains(t, err.Error(), "Tk6Tok1")
	require.Contains(t, err.Error(), "could not reach the model")
	require.Contains(t, err.Error(), host, "the note still says which address did not answer")
}
