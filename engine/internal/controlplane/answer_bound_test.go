package controlplane_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/controlplane"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// How much of an answer is read.
//
// A refusal was read through a limit and an answer was not, and a server that
// is not the one intended can say 200 as easily as 500. An answer whose one
// string never stopped was held in memory until the request timed out.

// answerBound is the most this client reads of one answer. Written out rather
// than taken from the package, so that a bound somebody raises or lowers has to
// be raised or lowered here as well.
const answerBound = 8 << 20

// tooLong is what an answer the bound cut off is reported as.
const tooLong = "does not end within the 8 MiB an answer may be"

// answersWith is a transport that answers every request itself, so nothing in
// this file reaches a network.
type answersWith func(*http.Request) *http.Response

func (a answersWith) RoundTrip(req *http.Request) (*http.Response, error) { return a(req), nil }

// repeating is one letter for as long as anybody keeps reading.
type repeating struct{}

func (repeating) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

// metered counts what was taken from the reader under it.
type metered struct {
	r     io.Reader
	taken *atomic.Int64
}

func (m metered) Read(p []byte) (int, error) {
	n, err := m.r.Read(p)
	m.taken.Add(int64(n))
	return n, err
}

// answerOfLength is a well formed JSON answer of exactly length bytes: opening,
// which ends inside a string, then that string's letters, then closing, which
// ends the string and everything opening left open. It is never held whole,
// and taken says how much of it the client asked for.
func answerOfLength(status int, opening, closing string, length int64, taken *atomic.Int64) answersWith {
	letters := length - int64(len(opening)) - int64(len(closing))
	return func(req *http.Request) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(metered{taken: taken, r: io.MultiReader(
				strings.NewReader(opening), io.LimitReader(repeating{}, letters), strings.NewReader(closing))}),
			Request: req,
		}
	}
}

func clientAnsweredBy(t *testing.T, transport http.RoundTripper) *controlplane.Client {
	t.Helper()
	c, err := controlplane.New(controlplane.Options{
		BaseURL:  "https://cp.example.test",
		Token:    "aft_engine_token",
		HTTP:     &http.Client{Transport: transport},
		Redactor: redact.New(),
	})
	require.NoError(t, err)
	return c
}

// The answer here is sixty four mebibytes and finite, so that a client with no
// bound reads all of it and fails the count rather than taking the run down.
func TestAnAnswerIsNotReadPastWhatAnAnswerCanBe(t *testing.T) {
	ctx := context.Background()
	calls := map[string]struct {
		status           int
		opening, closing string
		call             func(*controlplane.Client) error
	}{
		"a batch's outcomes": {http.StatusAccepted, `{"outcomes":[],"x":"`, `"}`, func(c *controlplane.Client) error {
			_, err := c.Send(ctx, []controlplane.Event{{ID: "evt_1", Type: "environment.ready", EnvID: "af-1"}})
			return err
		}},
		"a partly rejected batch": {http.StatusMultiStatus, `{"rejected":1,"x":"`, `"}`, func(c *controlplane.Client) error {
			_, err := c.Send(ctx, []controlplane.Event{{ID: "evt_1", Type: "environment.ready", EnvID: "af-1"}})
			return err
		}},
		"an environment": {http.StatusOK, `{"env_id":"`, `"}`, func(c *controlplane.Client) error {
			_, err := c.Pull(ctx, "af-1")
			return err
		}},
		"a claimed run": {http.StatusOK, `{"run":{"runId":"`, `"}}`, func(c *controlplane.Client) error {
			_, err := c.ClaimWorkload(ctx, "af-1")
			return err
		}},
		"a heartbeat": {http.StatusOK, `{"held":true,"x":"`, `"}`, func(c *controlplane.Client) error {
			_, err := c.Heartbeat(ctx, "run_1")
			return err
		}},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			var taken atomic.Int64
			err := tc.call(clientAnsweredBy(t,
				answerOfLength(tc.status, tc.opening, tc.closing, 64<<20, &taken)))

			require.Error(t, err, "an answer of sixty four mebibytes was accepted")
			require.LessOrEqual(t, taken.Load(), int64(answerBound),
				"%d bytes of one answer were read", taken.Load())
			// Said as what it is. The decoder's own words for an answer that
			// ran out are the ones for a connection that dropped.
			require.Contains(t, err.Error(), tooLong)
			require.NotContains(t, err.Error(), "EOF")
		})
	}
}

// The bound is on what is read, and an answer that fits is read as it always
// was: one of exactly the bound decodes, and one byte more is refused.
func TestAnAnswerOfExactlyTheBoundIsReadAndOneByteMoreIsNot(t *testing.T) {
	const opening, closing = `{"env_id":"af-1","branch":"`, `"}`
	ctx := context.Background()

	var taken atomic.Int64
	env, err := clientAnsweredBy(t, answerOfLength(http.StatusOK, opening, closing, answerBound, &taken)).
		Pull(ctx, "af-1")
	require.NoError(t, err)
	require.Equal(t, "af-1", env.EnvID)
	require.Len(t, env.Branch, answerBound-len(opening)-len(closing))
	require.Equal(t, int64(answerBound), taken.Load())

	var again atomic.Int64
	_, err = clientAnsweredBy(t, answerOfLength(http.StatusOK, opening, closing, answerBound+1, &again)).
		Pull(ctx, "af-1")
	require.Error(t, err)
	require.Contains(t, err.Error(), tooLong)
}

// An answer that stops early is a connection that dropped, and is still
// reported as one. Only an answer the bound cut off is said not to end.
func TestAnAnswerCutShortIsNotCalledTooLong(t *testing.T) {
	cut := answersWith(func(req *http.Request) *http.Response {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"env_id":"af-`)),
			Request:    req,
		}
	})
	_, err := clientAnsweredBy(t, cut).Pull(context.Background(), "af-1")

	require.Error(t, err)
	require.Contains(t, err.Error(), "not the expected shape")
	require.NotContains(t, err.Error(), "does not end")
}

// An answer that fits and is the wrong shape is reported as the wrong shape,
// even when it is exactly as long as an answer may be and the whole allowance
// was read to decode it.
func TestAnAnswerOfTheWrongShapeIsNotCalledTooLong(t *testing.T) {
	var taken atomic.Int64
	_, err := clientAnsweredBy(t,
		answerOfLength(http.StatusOK, `{"env_id":5,"branch":"`, `"}`, answerBound, &taken)).
		Pull(context.Background(), "af-1")

	require.Error(t, err)
	require.Equal(t, int64(answerBound), taken.Load())
	require.Contains(t, err.Error(), "not the expected shape")
	require.NotContains(t, err.Error(), "does not end")
}
