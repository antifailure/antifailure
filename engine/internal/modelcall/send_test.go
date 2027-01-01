package modelcall

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPromptWithoutAGuardIsNotSent(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer srv.Close()
	_, err := Send(t.Context(), &http.Client{}, Provider{Name: "anthropic", Key: "k", BaseURL: srv.URL}, Safe{})
	require.ErrorContains(t, err, "guard")
	require.Zero(t, calls.Load())
}

// The key and the prompt go to the provider and not to wherever it points.
func TestARedirectIsNotFollowed(t *testing.T) {
	t.Parallel()
	var elsewhere atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer other.Close()
	for _, code := range []int{301, 302, 307, 308} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, code) }))
		for _, name := range []string{"anthropic", "openai"} {
			_, err := Send(t.Context(), &http.Client{}, Provider{Name: name, Key: "topsecretkey", BaseURL: srv.URL}, Safe{text: "x"})
			require.ErrorContains(t, err, "redirect")
			require.NotContains(t, err.Error(), "topsecretkey")
			require.NotContains(t, err.Error(), srv.URL)
		}
		srv.Close()
	}
	require.Zero(t, elsewhere.Load())
}

func TestBothProvidersAreAskedInTheirOwnWay(t *testing.T) {
	t.Parallel()
	for name, one := range map[string]struct{ path, header, value, reply string }{
		"anthropic": {"/v1/messages", "x-api-key", "k", `{"content":[{"type":"text","text":"he"},{"type":"text","text":"llo"}]}`},
		"openai":    {"/v1/chat/completions", "authorization", "Bearer k", `{"choices":[{"message":{"content":"hello"}}]}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if r.URL.Path != one.path || r.Header.Get(one.header) != one.value || string(body) != `{"max_tokens":1024,"messages":[{"content":"say hello","role":"user"}],"model":"m"}` {
				http.Error(w, "wrong", http.StatusTeapot)
				return
			}
			_, _ = io.WriteString(w, one.reply)
		}))
		got, err := Send(t.Context(), &http.Client{}, Provider{Name: name, Key: "k", Model: "m", BaseURL: srv.URL}, Safe{text: "say hello"})
		srv.Close()
		require.NoError(t, err, name)
		require.Equal(t, "hello", got)
	}
}
