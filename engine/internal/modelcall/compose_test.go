package modelcall

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// The guard behind the cleaning: with nobody cleaning at all, what a run knows and
// what has the shape of a key still does not leave.
func TestComposeHidesWhatNobodyCleaned(t *testing.T) {
	t.Parallel()
	known := redact.New()
	known.Register("marigold-orchard-plum-91")
	key := "sk_" + "live_" + "PLANTEDplantedPLANTED1234"
	require.Equal(t, "a [hidden] b [hidden] token = readAccessToken()", Compose("x", "a marigold-orchard-plum-91 b "+key+" token = readAccessToken()", known).text)
	require.Equal(t, "a [hidden]", Compose("x", "a "+key, nil).text)
	require.True(t, Compose("x", "a "+key, nil).Caught())
	marked := "postgres://app:[hidden-1]@db/x"
	require.Equal(t, marked, Compose("x", marked, nil).text)
	require.False(t, Compose("x", marked, nil).Caught())
	require.True(t, Compose("x", "postgres://app:[hidden-1]rosebud@db/x", nil).Caught())
	require.False(t, Compose("x", "token = readAccessToken()", nil).Caught())
}

func TestAnInstructionAndTheBoundsReachBothProviders(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{
		"anthropic": `{"max_tokens":9,"messages":[{"content":"t","role":"user"}],"model":"m","system":"i"}`,
		"openai":    `{"max_completion_tokens":9,"max_tokens":9,"messages":[{"content":"i","role":"system"},{"content":"t","role":"user"}],"model":"m"}`,
	} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			got = string(raw)
			w.WriteHeader(http.StatusTeapot)
			_ = json.NewEncoder(w).Encode("no")
		}))
		_, err := Send(t.Context(), srv.Client(), Provider{Name: name, Key: "k", Model: "m", BaseURL: srv.URL, Tokens: 9}, Compose("i", "t", nil))
		srv.Close()
		var refused *Refused
		require.ErrorAs(t, err, &refused)
		require.Equal(t, http.StatusTeapot, refused.Status)
		require.NotContains(t, err.Error(), "no")
		require.JSONEq(t, want, got, name)
	}
}
