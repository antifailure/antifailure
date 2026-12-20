package controlplane_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/controlplane"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// What a failed request may say about the address it was sent to.
//
// Every message in this package that reports nobody answering was written to
// name the host at most, and the one about the runner says in its own comment
// that nothing from the runner's address goes into a build log. Each of them
// was followed by the transport's error, which quotes the whole request
// address and masks only a password. A token written as the user name, or
// carried in a query, went into the build log behind the sentence written to
// keep it out.

// noNetwork answers every request itself, so nothing in this file leaves the
// process.
type noNetwork func(*http.Request) (*http.Response, error)

func (n noNetwork) RoundTrip(req *http.Request) (*http.Response, error) { return n(req) }

// errCutOff stands in for whatever the network said. A value rather than a
// sentence, so that a test can ask whether the reason itself survived.
var errCutOff = errors.New("the connection was cut")

func cutOff(*http.Request) (*http.Response, error) { return nil, errCutOff }

func TestAFailedRequestDoesNotQuoteTheAddressItWasSentTo(t *testing.T) {
	ctx := context.Background()
	c, err := controlplane.New(controlplane.Options{
		BaseURL:  "https://aft_token_as_user@cp.example.test/?key=aft_token_in_query",
		Token:    "aft_engine_token",
		HTTP:     &http.Client{Transport: noNetwork(cutOff)},
		Redactor: redact.New(),
	})
	require.NoError(t, err)

	_, readErr := c.Pull(ctx, "af-1")
	_, sendErr := c.Send(ctx, []controlplane.Event{{ID: "evt_1", Type: "environment.ready", EnvID: "af-1"}})
	_, uploadErr := c.UploadArtifact(ctx, controlplane.ArtifactUpload{
		EnvID: "af-1", RunID: "run_1", Kind: "video", ContentType: "video/webm", Size: 4,
	}, strings.NewReader("webm"))

	for name, err := range map[string]error{
		"a read": readErr, "a batch of events": sendErr, "a recording": uploadErr,
	} {
		// The whole sentence, so that the host is still named, the reason is
		// still given, and nothing else of the address is anywhere in it.
		require.EqualError(t, err, "controlplane: could not reach cp.example.test: the connection was cut", name)
		require.ErrorIs(t, err, errCutOff, "%s: the reason was lost with the address", name)
	}
}

// The identity exchange makes two requests of its own. The first goes to the
// runner, whose address oidc.go says carries a token in its query on some
// runners, and the second to the control plane.
func TestAFailedIdentityExchangeDoesNotQuoteEitherAddress(t *testing.T) {
	ctx := context.Background()
	lookup := func(k string) (string, bool) {
		v, ok := map[string]string{
			"ACTIONS_ID_TOKEN_REQUEST_URL":   "https://runner.example.test/idtoken?api-version=2&sig=RunnerQuerySecret",
			"ACTIONS_ID_TOKEN_REQUEST_TOKEN": "the-runner-request-token",
		}[k]
		return v, ok
	}

	_, err := controlplane.TokenFromWorkflowIdentity(ctx, controlplane.WorkflowIdentityOptions{
		Lookup: lookup, BaseURL: "https://cp.example.test",
		HTTP: &http.Client{Transport: noNetwork(cutOff)},
	})
	require.EqualError(t, err,
		"controlplane: the runner would not answer with a workflow identity: the connection was cut")
	require.ErrorIs(t, err, errCutOff, "the reason was lost with the address")

	// The runner answers and the control plane does not.
	asked := 0
	planeDown := noNetwork(func(req *http.Request) (*http.Response, error) {
		asked++
		if asked == 1 {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"value":"the.signed.identity"}`)),
				Request:    req,
			}, nil
		}
		return nil, errCutOff
	})
	_, err = controlplane.TokenFromWorkflowIdentity(ctx, controlplane.WorkflowIdentityOptions{
		Lookup: lookup, BaseURL: "https://aft_token_as_user@cp.example.test",
		HTTP: &http.Client{Transport: planeDown},
	})
	require.Equal(t, 2, asked, "the exchange never reached the control plane")
	require.EqualError(t, err,
		"controlplane: could not reach the control plane to exchange this job's identity: the connection was cut")
	require.ErrorIs(t, err, errCutOff, "the reason was lost with the address")
}
