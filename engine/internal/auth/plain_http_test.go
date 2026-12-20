package auth_test

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/auth"
)

// Where a credential may travel.
//
// Every request this client makes carries a credential or is answered with
// one, and the engine's own client refuses to put a token on the wire in the
// clear. This one did not: it sent whatever address it was given, so af login
// against an http address on another host received its token where anybody on
// the path could read it.

// plainHTTPWire answers every request itself, so nothing in this file reaches
// a network, and keeps what it was asked to carry.
type plainHTTPWire struct {
	mu   sync.Mutex
	seen []*http.Request
}

// One answer that satisfies every call below: a pair of codes for Begin, a
// token for Poll, an identity for Whoami. The rest decode it and ignore it.
const plainHTTPAnswer = `{"device_code":"d","user_code":"u","access_token":"t","login":"ada"}`

func (w *plainHTTPWire) RoundTrip(req *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.seen = append(w.seen, req)
	w.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(plainHTTPAnswer)),
		Request:    req,
	}, nil
}

// sent is every address a request left for.
func (w *plainHTTPWire) sent() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.seen))
	for _, req := range w.seen {
		out = append(out, req.URL.String())
	}
	return out
}

// plainHTTPClient is the real client with only its transport replaced.
func plainHTTPClient(base string) (*auth.Client, *plainHTTPWire) {
	w := &plainHTTPWire{}
	c := auth.NewClient(base)
	c.HTTP.Transport = w
	return c, w
}

const plainHTTPToken = "afu_personal_token"

// plainHTTPCall is one method of the client, named as Go names it and as a
// person would.
type plainHTTPCall struct {
	method string
	name   string
	call   func(*testing.T, *auth.Client) error
}

// plainHTTPCalls is every method of the client, each of which makes a request
// that carries the personal token or is answered with a credential.
func plainHTTPCalls() []plainHTTPCall {
	ctx := context.Background()
	return []plainHTTPCall{
		{"Begin", "the device code request", func(_ *testing.T, c *auth.Client) error {
			_, err := c.Begin(ctx, "a laptop", nil)
			return err
		}},
		{"Poll", "the poll that is answered with the token", func(t *testing.T, c *auth.Client) error {
			// No real sleep: a poll that is refused or answered returns at
			// once, and one that went on to wait would be a second request.
			neverSleeps := func(time.Duration) { t.Fatal("the poll went on to wait for an approval") }
			_, err := c.Poll(ctx, auth.Start{DeviceCode: "the-device-code", Interval: 5}, neverSleeps, nil)
			return err
		}},
		{"Whoami", "whoami", func(_ *testing.T, c *auth.Client) error {
			_, err := c.Whoami(ctx, plainHTTPToken)
			return err
		}},
		{"Revoke", "logout", func(_ *testing.T, c *auth.Client) error { return c.Revoke(ctx, plainHTTPToken) }},
		{"ListProviders", "the provider list", func(_ *testing.T, c *auth.Client) error {
			_, err := c.ListProviders(ctx, plainHTTPToken)
			return err
		}},
		{"SetProviderKey", "a provider key on its way up", func(_ *testing.T, c *auth.Client) error {
			_, err := c.SetProviderKey(ctx, plainHTTPToken, "anthropic", testKey)
			return err
		}},
		{"RemoveProviderKey", "a provider key removed", func(_ *testing.T, c *auth.Client) error {
			_, err := c.RemoveProviderKey(ctx, plainHTTPToken, "anthropic")
			return err
		}},
		{"SetProviderBudget", "a provider budget", func(_ *testing.T, c *auth.Client) error {
			_, err := c.SetProviderBudget(ctx, plainHTTPToken, "anthropic", 25)
			return err
		}},
		{"CreateEngineToken", "an engine token on its way down", func(_ *testing.T, c *auth.Client) error {
			_, err := c.CreateEngineToken(ctx, plainHTTPToken, "ci")
			return err
		}},
		{"ListEngineTokens", "the engine token list", func(_ *testing.T, c *auth.Client) error {
			_, err := c.ListEngineTokens(ctx, plainHTTPToken)
			return err
		}},
		{"RevokeEngineToken", "an engine token revoked", func(_ *testing.T, c *auth.Client) error {
			_, _, err := c.RevokeEngineToken(ctx, plainHTTPToken, "aft_prefix")
			return err
		}},
	}
}

// The refusal lives where a request address is built, so a method that built
// its own would send in the clear and every test below would still pass,
// having never heard of it. This fails the moment the client gains a method
// the list above does not name.
func TestEveryMethodOfTheClientIsHeldToTheRefusal(t *testing.T) {
	var listed []string
	for _, tc := range plainHTTPCalls() {
		listed = append(listed, tc.method)
	}
	sort.Strings(listed)

	client := reflect.TypeOf(&auth.Client{})
	var exists []string
	for i := range client.NumMethod() {
		exists = append(exists, client.Method(i).Name)
	}
	sort.Strings(exists)

	require.Equal(t, exists, listed,
		"add the new method to plainHTTPCalls, so that it is proved to send nothing to a plain HTTP address")
}

func TestNothingIsSentToAPlainHTTPControlPlane(t *testing.T) {
	for _, tc := range plainHTTPCalls() {
		t.Run(tc.name, func(t *testing.T) {
			c, w := plainHTTPClient("http://cp.example.test")
			err := tc.call(t, c)

			require.Error(t, err)
			require.Contains(t, err.Error(), "http://cp.example.test is not https")
			require.Contains(t, err.Error(), "Use the https address of your control plane")
			require.Empty(t, w.sent(), "the request left before the address was refused")
			require.NotContains(t, err.Error(), plainHTTPToken)
			require.NotContains(t, err.Error(), testKey)
		})
	}
}

// The refusal is of plain HTTP to another machine and of nothing else. A
// control plane under development on this machine is plain HTTP and its
// traffic never leaves the machine, so refusing it would break every local
// setup, and an https address is the case the client exists for.
func TestEveryCallStillReachesThisMachineAndAnHTTPSAddress(t *testing.T) {
	for _, base := range []string{
		"http://localhost:3000",
		"http://127.0.0.1:3000",
		"http://localhost",
		"https://cp.example.test",
	} {
		for _, tc := range plainHTTPCalls() {
			t.Run(base+" "+tc.name, func(t *testing.T) {
				c, w := plainHTTPClient(base)

				require.NoError(t, tc.call(t, c))
				sent := w.sent()
				require.Len(t, sent, 1)
				require.True(t, strings.HasPrefix(sent[0], base+"/"),
					"the request left for %s, which is not under %s", sent[0], base)
			})
		}
	}
}

// The exception is for this machine by its exact name. An address that only
// looks like it names this machine is another host, and so is one written
// with no scheme, which nothing says is https.
func TestAnAddressThatOnlyLooksLocalIsRefused(t *testing.T) {
	for _, base := range []string{
		"http://localhost.example.test",
		"http://127.0.0.1.example.test",
		"http://localhost@cp.example.test",
		"http://127.0.0.1:3000@cp.example.test",
		"http://cp.example.test/localhost",
		"http://cp.example.test?localhost",
		"cp.example.test",
	} {
		for _, tc := range plainHTTPCalls() {
			t.Run(base+" "+tc.name, func(t *testing.T) {
				c, w := plainHTTPClient(base)
				err := tc.call(t, c)

				require.Error(t, err)
				require.Contains(t, err.Error(), "is not https")
				require.Empty(t, w.sent(), "the request left before the address was refused")
			})
		}
	}
}

// The address comes from a flag or from the environment, and the refusal names
// it. One written with a user and a password is named without them, or the
// message saying a credential must not travel in the clear would print one.
func TestTheRefusalDoesNotQuoteAPasswordInTheAddress(t *testing.T) {
	password := strings.Join([]string{"Cp5", "Pass"}, "")
	for _, tc := range plainHTTPCalls() {
		t.Run(tc.name, func(t *testing.T) {
			c, w := plainHTTPClient("http://ci:" + password + "@cp.example.test")
			err := tc.call(t, c)

			require.Error(t, err)
			require.Contains(t, err.Error(), "cp.example.test is not https")
			require.NotContains(t, err.Error(), password)
			require.NotContains(t, err.Error(), "ci:")
			require.Empty(t, w.sent())
		})
	}
}

// An address that does not parse is refused before anything is sent. Here the
// part that does not parse is the password, so the error describing the fault
// must not quote it.
func TestAnAddressThatIsNotAURLIsRefusedWithoutQuotingItsPassword(t *testing.T) {
	password := strings.Join([]string{"Cp5", "%zz", "Pass"}, "")
	for _, tc := range plainHTTPCalls() {
		t.Run(tc.name, func(t *testing.T) {
			c, w := plainHTTPClient("https://ci:" + password + "@cp.example.test")
			err := tc.call(t, c)

			require.Error(t, err)
			require.Contains(t, err.Error(), "the control plane address is not a URL")
			require.NotContains(t, err.Error(), "Cp5")
			require.NotContains(t, err.Error(), "Pass")
			require.Empty(t, w.sent())
		})
	}
}
