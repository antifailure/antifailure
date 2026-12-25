// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package auditsink

// A destination that cannot be reached, and what the report of it carries.
//
// The other delivery failures these two sinks are tested for are a destination
// that ANSWERED: a 500, a 400 that echoes the entry, a 412. Those are errors
// this package writes, and each one names the destination through Name, which
// leaves the query out. The failure here is the one net/http writes instead. A
// request that never got an answer comes back as a *url.Error, and its message
// quotes the address the request was for with its query intact, and the query
// is where a webhook token and an Azure shared access signature both travel.
// The engine prints a sink's error through progress, so that is a terminal and
// a CI log.

import (
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// unreachable is a transport for a destination nothing answers at.
type unreachable struct{ cause error }

func (u unreachable) RoundTrip(*http.Request) (*http.Response, error) { return nil, u.cause }

var errRefused = errors.New("dial tcp 10.0.0.9:443: connect: connection refused")

// The key is under code, the name an Azure Functions endpoint takes it by,
// rather than under token. The redaction a progress line passes through on its
// way to the terminal masks a value named like a token or a secret, and a key
// under any other name went through it whole.
func TestAnUnreachableWebhookDoesNotPrintTheTokenInItsAddress(t *testing.T) {
	t.Parallel()
	dead := filepath.Join(t.TempDir(), "dead.jsonl")
	w, err := NewWebhook(WebhookConfig{
		URL:            "https://siem.acme.example/audit?code=s3cr3t-do-not-print",
		DeadLetterFile: dead,
		Client:         &http.Client{Transport: unreachable{errRefused}},
		Now:            at(forwarded),
		sleep:          func(time.Duration) {},
	})
	require.NoError(t, err)

	err = w.Write(licensed(t), entry())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "s3cr3t-do-not-print",
		"a receiver that was down put the webhook's key into the failure the engine prints")
	require.NotContains(t, err.Error(), "code=")

	// Everything an operator needs is still there: which destination, why it
	// could not be reached, and where the entry went instead.
	require.ErrorContains(t, err, "https://siem.acme.example/audit")
	require.ErrorContains(t, err, "connection refused")
	require.ErrorContains(t, err, dead)
	require.ErrorIs(t, err, errRefused, "the cause was replaced rather than carried")
}

func TestAnUnreachableAzureContainerDoesNotPrintItsSharedAccessSignature(t *testing.T) {
	t.Parallel()
	o, err := NewObjectStore(ObjectStoreConfig{
		URL:    "https://acme.blob.core.windows.net/audit?sv=2021-08-06&sig=notarealsignature",
		Getenv: func(string) string { return "" },
		Client: &http.Client{Transport: unreachable{errRefused}},
		Now:    at(forwarded),
		suffix: func() string { return "cafebabe" },
	})
	require.NoError(t, err)

	err = o.Write(licensed(t), entry())
	require.Error(t, err)
	require.NotContains(t, err.Error(), "notarealsignature",
		"a container that could not be reached put its shared access signature into the "+
			"failure the engine prints, and the signature is the credential")
	require.NotContains(t, err.Error(), "sig=")

	require.ErrorContains(t, err, "https://acme.blob.core.windows.net/audit")
	require.ErrorContains(t, err, "connection refused")
	require.ErrorIs(t, err, errRefused, "the cause was replaced rather than carried")
}

// Unwrapping must never turn a failure into a success. net/http does not build
// a *url.Error with nothing underneath, but if anything ever did, handing back
// its nil cause would make post and do report the entry as delivered, and it
// would be neither at the receiver nor in the dead letter file.
func TestUnwrappingAFailureNeverReportsItAsDelivered(t *testing.T) {
	t.Parallel()
	require.Error(t, unanswered(&url.Error{Op: "Post", URL: "https://siem.acme.example/audit"}),
		"a request that got no answer was reported as delivered")
	require.Equal(t, errRefused, unanswered(errRefused),
		"a failure that is not net/http's was changed on its way through")
}
