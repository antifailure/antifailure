package auth_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/auth"
)

// What an error may say about the address a request was sent to.
//
// The control plane's address comes from a flag or from the environment, and
// it can be written with a user and a password. This client's errors quoted
// the address as it was given: once in the client's own sentence, and again in
// the transport's error behind it, which masks a password and prints a user
// name and a query as they are.

// noNetwork answers every request itself, so nothing in this file leaves the
// process.
type noNetwork func(*http.Request) (*http.Response, error)

func (n noNetwork) RoundTrip(req *http.Request) (*http.Response, error) { return n(req) }

// errNobodyHome stands in for whatever the network said. A value rather than a
// sentence, so that a test can ask whether the reason itself survived.
var errNobodyHome = errors.New("connection refused")

func nobodyAnswers(*http.Request) (*http.Response, error) { return nil, errNobodyHome }

func answersWith(status int, body string) noNetwork {
	return func(req *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	}
}

// clientWithNoNetwork is the client a command builds, with the network taken
// away.
func clientWithNoNetwork(base string, transport noNetwork) *auth.Client {
	c := auth.NewClient(base)
	c.HTTP = &http.Client{Transport: transport}
	return c
}

// oneCallPerRequestBuilder makes one call through each of the three places
// this client builds a request: the device grant, whoami, and the route the
// provider and token commands share.
func oneCallPerRequestBuilder(c *auth.Client) map[string]error {
	ctx := context.Background()
	_, begin := c.Begin(ctx, "a laptop", nil)
	_, who := c.Whoami(ctx, "afu_personal_token")
	_, list := c.ListProviders(ctx, "afu_personal_token")
	return map[string]error{"the device code request": begin, "whoami": who, "the provider list": list}
}

// The address written with a user and a password was quoted whole by the error
// saying nobody answered, by the one saying a gateway answered instead, and by
// the one saying the answer could not be read.
func TestAnAddressCarryingAPasswordIsNotQuotedInAnError(t *testing.T) {
	const base = "https://ci:Cp5Pass@cp.example.test"
	farEnds := map[string]noNetwork{
		"nobody answers":        nobodyAnswers,
		"a gateway answers 502": answersWith(http.StatusBadGateway, `not json`),
		// A 200 that is not an answer, which is what a captive portal sends.
		"the answer is not JSON": answersWith(http.StatusOK, `not json`),
	}
	for name, farEnd := range farEnds {
		for call, err := range oneCallPerRequestBuilder(clientWithNoNetwork(base, farEnd)) {
			require.Error(t, err, "%s, %s", name, call)
			require.NotContains(t, err.Error(), "Cp5Pass", "%s, %s", name, call)
			require.Contains(t, err.Error(), "cp.example.test",
				"%s, %s: the error no longer names the host", name, call)
		}
	}
}

// The transport's own error quotes the request address in front of its reason
// and masks a password and nothing else. Redacting the client's half of the
// sentence is therefore not enough: a token written as the user name is still
// printed by the transport's half.
func TestATokenWrittenAsTheUserNameIsNotQuotedEither(t *testing.T) {
	c := clientWithNoNetwork("https://afu_token_as_user@cp.example.test", nobodyAnswers)
	for call, err := range oneCallPerRequestBuilder(c) {
		require.Error(t, err, call)
		require.NotContains(t, err.Error(), "afu_token_as_user", call)
		require.Contains(t, err.Error(), "cp.example.test", "%s: the error no longer names the host", call)
		require.ErrorIs(t, err, errNobodyHome, "%s: the reason was lost with the address", call)
	}
}

// An address with nothing to hide is named exactly as it was, and the reason
// follows it once, without the transport repeating the address in between.
func TestAnAddressWithNoCredentialIsStillNamedWhole(t *testing.T) {
	const base = "https://cp.example.test"

	down := oneCallPerRequestBuilder(clientWithNoNetwork(base, nobodyAnswers))
	require.EqualError(t, down["the device code request"],
		"reach https://cp.example.test/auth/device/code: connection refused")
	require.EqualError(t, down["whoami"],
		"ask https://cp.example.test who this token belongs to: connection refused")
	require.EqualError(t, down["the provider list"],
		"reach https://cp.example.test/v1/providers: connection refused")

	refused := oneCallPerRequestBuilder(clientWithNoNetwork(base, answersWith(http.StatusBadGateway, `not json`)))
	require.EqualError(t, refused["the device code request"],
		"https://cp.example.test/auth/device/code answered 502")
	require.EqualError(t, refused["whoami"], "https://cp.example.test/v1/whoami answered 502")
	require.EqualError(t, refused["the provider list"], "https://cp.example.test/v1/providers answered 502")

	// The route is this client's own and is printed as it was built. A token
	// id is whatever a person typed, and redacting the address and the route
	// together would cut at an @ in one and take the host out of the message.
	_, _, err := clientWithNoNetwork(base, nobodyAnswers).RevokeEngineToken(
		context.Background(), "afu_personal_token", "ci@laptop")
	require.EqualError(t, err, "reach https://cp.example.test/v1/tokens/ci@laptop: connection refused")

	unreadable := oneCallPerRequestBuilder(clientWithNoNetwork(base, answersWith(http.StatusOK, `not json`)))
	for call, want := range map[string]string{
		"the device code request": "read the answer from https://cp.example.test/auth/device/code: ",
		"whoami":                  "read the answer from https://cp.example.test: ",
		"the provider list":       "read the answer from https://cp.example.test/v1/providers: ",
	} {
		require.Error(t, unreadable[call], call)
		require.True(t, strings.HasPrefix(unreadable[call].Error(), want),
			"%s: got %q, want it to start with %q", call, unreadable[call], want)
	}
}
