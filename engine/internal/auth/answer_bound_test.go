package auth_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/auth"
)

// How much of an answer is read.
//
// Whatever answers at the address this client was given chooses how long its
// answer is, and every answer and every refusal was decoded to its end: an
// identity whose login never stopped was held in memory until the request
// timed out.

// answerBound is the most this client reads of one answer. Written out rather
// than taken from the package, so that a bound somebody raises or lowers has to
// be raised or lowered here as well.
const answerBound = 8 << 20

// tooLong is what an answer the bound cut off is reported as.
const tooLong = "does not end within the 8 MiB an answer may be"

// answerTransport is a transport that answers every request itself, so nothing in
// this file reaches a network.
type answerTransport func(*http.Request) *http.Response

func (a answerTransport) RoundTrip(req *http.Request) (*http.Response, error) { return a(req), nil }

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

func answering(status int, body io.Reader) answerTransport {
	return func(req *http.Request) *http.Response {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(body),
			Request:    req,
		}
	}
}

// answerOfLength is a well formed JSON answer of exactly length bytes: opening,
// which ends inside a string, then that string's letters, then its end. It is
// never held whole, and taken says how much of it the client asked for.
func answerOfLength(status int, opening string, length int64, taken *atomic.Int64) answerTransport {
	const closing = `"}`
	letters := length - int64(len(opening)) - int64(len(closing))
	return answering(status, metered{taken: taken, r: io.MultiReader(
		strings.NewReader(opening), io.LimitReader(repeating{}, letters), strings.NewReader(closing))})
}

// clientAnsweredBy is a client with no timer of its own, so a test here waits
// on nothing but the answer it was handed.
func clientAnsweredBy(transport http.RoundTripper) *auth.Client {
	return &auth.Client{BaseURL: "https://cp.example.test", HTTP: &http.Client{Transport: transport}}
}

// Every call the client makes, so that one which still decodes its answer
// whole cannot hide behind the others. The answer here is thirty two mebibytes
// and finite, so that a client with no bound reads all of it and fails the
// count rather than taking the run down.
func TestAnAnswerIsNotReadPastWhatAnAnswerCanBe(t *testing.T) {
	ctx := context.Background()
	const personal = "afu_personal_token"
	calls := map[string]struct {
		status  int
		opening string
		call    func(*auth.Client) error
		// says is what the error has to carry. An answer says it did not end;
		// a refusal that cannot be read falls back to the status it came with.
		says string
	}{
		"whoami": {http.StatusOK, `{"login":"`, func(c *auth.Client) error {
			_, err := c.Whoami(ctx, personal)
			return err
		}, tooLong},
		"the device code": {http.StatusOK, `{"device_code":"`, func(c *auth.Client) error {
			_, err := c.Begin(ctx, "a laptop", nil)
			return err
		}, tooLong},
		"a refused device code": {http.StatusBadRequest, `{"error":"`, func(c *auth.Client) error {
			_, err := c.Begin(ctx, "a laptop", nil)
			return err
		}, "answered 400"},
		"the approved login": {http.StatusOK, `{"access_token":"`, func(c *auth.Client) error {
			_, err := c.Poll(ctx, auth.Start{DeviceCode: "dc_1", Interval: 1, ExpiresIn: 60},
				func(time.Duration) {}, nil)
			return err
		}, tooLong},
		"a refused logout": {http.StatusBadRequest, `{"error_description":"`, func(c *auth.Client) error {
			return c.Revoke(ctx, personal)
		}, "answered 400"},
		"the provider list": {http.StatusOK, `{"keys":[],"budgets":[],"x":"`, func(c *auth.Client) error {
			_, err := c.ListProviders(ctx, personal)
			return err
		}, tooLong},
		"a stored provider key": {http.StatusOK, `{"provider":"`, func(c *auth.Client) error {
			_, err := c.SetProviderKey(ctx, personal, "anthropic", "an-anthropic-key")
			return err
		}, tooLong},
		"a removed provider key": {http.StatusOK, `{"revoked":true,"x":"`, func(c *auth.Client) error {
			_, err := c.RemoveProviderKey(ctx, personal, "anthropic")
			return err
		}, tooLong},
		"a provider budget": {http.StatusOK, `{"provider":"`, func(c *auth.Client) error {
			_, err := c.SetProviderBudget(ctx, personal, "anthropic", 50)
			return err
		}, tooLong},
		"a refused provider call": {http.StatusForbidden, `{"error":"`, func(c *auth.Client) error {
			_, err := c.ListProviders(ctx, personal)
			return err
		}, "answered 403"},
		"a minted engine token": {http.StatusCreated, `{"token":"`, func(c *auth.Client) error {
			_, err := c.CreateEngineToken(ctx, personal, "ci")
			return err
		}, tooLong},
		"a revoked engine token": {http.StatusOK, `{"name":"`, func(c *auth.Client) error {
			_, _, err := c.RevokeEngineToken(ctx, personal, "aft_AbCdEfGh")
			return err
		}, tooLong},
		// The token list itself is read whole, and its refusal is not.
		"a refused token list": {http.StatusForbidden, `{"error":"`, func(c *auth.Client) error {
			_, err := c.ListEngineTokens(ctx, personal)
			return err
		}, "answered 403"},
	}
	for name, tc := range calls {
		t.Run(name, func(t *testing.T) {
			var taken atomic.Int64
			err := tc.call(clientAnsweredBy(answerOfLength(tc.status, tc.opening, 32<<20, &taken)))

			require.Error(t, err, "an answer of thirty two mebibytes was accepted")
			require.LessOrEqual(t, taken.Load(), int64(answerBound),
				"%d bytes of one answer were read", taken.Load())
			require.Contains(t, err.Error(), tc.says)
			require.NotContains(t, err.Error(), "EOF")
		})
	}
}

// The bound is on what is read, and an answer that fits is read as it always
// was: one of exactly the bound decodes, and one byte more is refused.
func TestAnAnswerOfExactlyTheBoundIsReadAndOneByteMoreIsNot(t *testing.T) {
	const opening = `{"login":"ada","name":"`
	ctx := context.Background()

	var taken atomic.Int64
	id, err := clientAnsweredBy(answerOfLength(http.StatusOK, opening, answerBound, &taken)).
		Whoami(ctx, "afu_personal_token")
	require.NoError(t, err)
	require.Equal(t, "ada", id.Login)
	require.Len(t, id.Name, answerBound-len(opening)-len(`"}`))
	require.Equal(t, int64(answerBound), taken.Load())

	var again atomic.Int64
	_, err = clientAnsweredBy(answerOfLength(http.StatusOK, opening, answerBound+1, &again)).
		Whoami(ctx, "afu_personal_token")
	require.Error(t, err)
	require.Contains(t, err.Error(), tooLong)
}

// The list of engine tokens is read to its end, however long it is. The
// control plane sends every one the organization has with no paging, and adds
// one each time a workflow trades its identity for a credential, so any bound
// here is a length a busy organization reaches, and af token list would stop
// working for it from then on.
//
// The names are the ones the control plane gives the tokens it mints for a
// workflow run, and the list is a quarter longer than any other answer may be.
func TestTheListOfEngineTokensIsReadWhateverItsLength(t *testing.T) {
	var list strings.Builder
	list.WriteString(`{"tokens":[`)
	tokens := 0
	for ; list.Len() <= answerBound+answerBound/4; tokens++ {
		if tokens > 0 {
			list.WriteByte(',')
		}
		fmt.Fprintf(&list, `{"id":"0190a6f0-5b1c-7d3e-8f4a-%012d","name":"acme/payments run %d",`+
			`"prefix":"aft_AbCdEfGh","createdAt":"2026-01-02T03:04:05.678Z",`+
			`"lastUsedAt":"2026-01-02T03:04:05.678Z","revokedAt":null}`, tokens, 17_000_000_000+tokens)
	}
	list.WriteString(`]}`)

	got, err := clientAnsweredBy(answering(http.StatusOK, strings.NewReader(list.String()))).
		ListEngineTokens(context.Background(), "afu_personal_token")

	require.NoError(t, err, "a list of %d tokens in %d bytes was refused", tokens, list.Len())
	require.Len(t, got, tokens)
	require.Equal(t, fmt.Sprintf("0190a6f0-5b1c-7d3e-8f4a-%012d", tokens-1), got[tokens-1].ID)
}

// An answer that stops early is a connection that dropped, and is still
// reported as one. Only an answer the bound cut off is said not to end.
func TestAnAnswerCutShortIsNotCalledTooLong(t *testing.T) {
	_, err := clientAnsweredBy(answering(http.StatusOK, strings.NewReader(`{"login":"ad`))).
		Whoami(context.Background(), "afu_personal_token")

	require.Error(t, err)
	require.Contains(t, err.Error(), "read the answer from")
	require.NotContains(t, err.Error(), "does not end")
}

// An answer that fits and is the wrong shape is reported as the wrong shape,
// even when it is exactly as long as an answer may be and the whole allowance
// was read to decode it.
func TestAnAnswerOfTheWrongShapeIsNotCalledTooLong(t *testing.T) {
	var taken atomic.Int64
	_, err := clientAnsweredBy(answerOfLength(http.StatusOK, `{"login":5,"name":"`, answerBound, &taken)).
		Whoami(context.Background(), "afu_personal_token")

	require.Error(t, err)
	require.Equal(t, int64(answerBound), taken.Load())
	require.Contains(t, err.Error(), "read the answer from")
	require.NotContains(t, err.Error(), "does not end")
}
