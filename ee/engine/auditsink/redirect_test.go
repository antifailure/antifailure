// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package auditsink

// A destination that answers with a redirect has not taken the entry.
//
// The shape this comes from is ordinary: something in front of the receiver,
// an access proxy or a single sign on gateway, answers a request it will not
// pass on with a redirect to its own sign in page, and the sign in page
// answers 200. net/http follows a 302 for a POST or a PUT by sending a GET
// with no body to wherever it points, and hands back the page's 200. Read as
// the receiver's answer, that 200 is a delivery, so nothing was retried,
// nothing was spooled, and the entry was in nobody's SIEM and nobody's bucket.
// That is the invisible hole the dead letter file exists to close, reached by
// a road the dead letter file was never on.
//
// A 307 or a 308 is the other half. It keeps the method and the body, so the
// entry was sent again to whatever the redirect named, over plain http if that
// is what it named, from a sink that refuses an http address at construction.

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// gateway answers the path a sink posts to with a redirect and counts what
// reaches the place it pointed at.
type gateway struct {
	*httptest.Server
	mu       sync.Mutex
	followed int
}

// signInGateway redirects every write to its own sign in page, which answers
// 200 the way a sign in page does.
func signInGateway(t *testing.T, status int) *gateway {
	t.Helper()
	g := &gateway{}
	g.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		if req.URL.Path == "/login" {
			g.mu.Lock()
			g.followed++
			g.mu.Unlock()
			_, _ = w.Write([]byte("<html>sign in</html>"))
			return
		}
		http.Redirect(w, req, "/login", status)
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *gateway) followedCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.followed
}

func TestAWebhookThatAnswersWithARedirectHasNotTakenTheEntry(t *testing.T) {
	t.Parallel()
	g := signInGateway(t, http.StatusFound)
	dead := filepath.Join(t.TempDir(), "dead.jsonl")
	injected := g.Client()
	w, err := NewWebhook(WebhookConfig{
		URL: g.URL + "/audit", DeadLetterFile: dead, Client: injected,
		Now: at(forwarded), sleep: func(time.Duration) {},
	})
	require.NoError(t, err)
	require.Nil(t, injected.CheckRedirect,
		"the sink changed the redirect policy of a client that belongs to whoever passed it in")

	err = w.Write(licensed(t), entry())
	require.Error(t, err,
		"a sign in page's 200 was read as the receiver accepting the entry, so it was neither retried nor spooled")
	require.ErrorContains(t, err, "the receiver answered 302 Found",
		"the redirect was not reported as the status it is")
	require.Zero(t, g.followedCount(), "the redirect was followed")

	spooled, readErr := os.ReadFile(dead)
	require.NoError(t, readErr, "an entry the receiver never took is not in the dead letter file either")
	require.Contains(t, string(spooled), "golden.published")
}

func TestAWebhookRedirectDoesNotCarryTheEntryOntoPlaintext(t *testing.T) {
	t.Parallel()
	// What a 307 named is somebody else's choice of address. The sink refuses
	// an http address at construction, and a receiver could send it to one
	// anyway, with the entry and the extra header both attached.
	var mu sync.Mutex
	var plaintext [][]byte
	var keys []string
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		mu.Lock()
		plaintext = append(plaintext, body)
		keys = append(keys, req.Header.Get("X-Api-Key"))
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(plain.Close)

	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		http.Redirect(w, req, plain.URL+"/audit", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(front.Close)

	dead := filepath.Join(t.TempDir(), "dead.jsonl")
	w, err := NewWebhook(WebhookConfig{
		URL: front.URL + "/audit", DeadLetterFile: dead, Client: front.Client(),
		Header: "X-Api-Key: the-receivers-key",
		Now:    at(forwarded), sleep: func(time.Duration) {},
	})
	require.NoError(t, err)

	err = w.Write(licensed(t), entry())
	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, plaintext, "the audit entry was sent over plain http to wherever the receiver pointed")
	require.Empty(t, keys, "the receiver's key was sent there with it")
	require.Error(t, err)
	require.ErrorContains(t, err, "the receiver answered 307 Temporary Redirect")
	require.FileExists(t, dead)
}

func TestAWebhookDoesNotFollowARedirectEvenToItsOwnHost(t *testing.T) {
	t.Parallel()
	// The redirect that looks harmless: the same host, over https, keeping the
	// method and the body, which is how a receiver asks for a trailing slash.
	// It is refused all the same, which is the rule the control plane's audit
	// stream keeps too. Following it means delivering to an address nobody
	// configured, and a sign in page on the receiver's own host could answer
	// the POST with 200 as readily as anything else there. The entry waits in
	// the dead letter file until the address is corrected.
	var mu sync.Mutex
	reached := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.Copy(io.Discard, req.Body)
		if req.URL.Path == "/audit" {
			http.Redirect(w, req, "/audit/", http.StatusPermanentRedirect)
			return
		}
		mu.Lock()
		reached++
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)

	dead := filepath.Join(t.TempDir(), "dead.jsonl")
	w, err := NewWebhook(WebhookConfig{
		URL: srv.URL + "/audit", DeadLetterFile: dead, Client: srv.Client(),
		Now: at(forwarded), sleep: func(time.Duration) {},
	})
	require.NoError(t, err)

	err = w.Write(licensed(t), entry())
	require.ErrorContains(t, err, "the receiver answered 308 Permanent Redirect")
	mu.Lock()
	require.Zero(t, reached, "the redirect was followed to an address nobody configured")
	mu.Unlock()
	spooled, readErr := os.ReadFile(dead)
	require.NoError(t, readErr)
	require.Contains(t, string(spooled), "golden.published")
}

func TestAnObjectStoreThatAnswersWithARedirectHasNotStoredTheEntry(t *testing.T) {
	t.Parallel()
	g := signInGateway(t, http.StatusFound)
	injected := g.Client()
	o, err := NewObjectStore(ObjectStoreConfig{
		URL: g.URL + "/audit-archive", Getenv: awsEnv(nil), Client: injected,
		Now: at(forwarded), suffix: func() string { return "cafebabe" },
	})
	require.NoError(t, err)
	require.Nil(t, injected.CheckRedirect,
		"the sink changed the redirect policy of a client that belongs to whoever passed it in")

	err = o.Write(licensed(t), entry())
	require.Error(t, err,
		"a sign in page's 200 was read as the store keeping the object, and the archive has a hole nobody was told about")
	require.ErrorContains(t, err, "the store answered 302 Found",
		"the redirect was not reported as the status it is")
	require.Zero(t, g.followedCount(), "the redirect was followed")
}

func TestTheSinksAnInstallationBuildsDoNotFollowARedirectEither(t *testing.T) {
	t.Parallel()
	// Every test above injects a client, because nothing else trusts a test
	// receiver's certificate. What an installation runs is the client the
	// sinks build for themselves, and a policy applied only to an injected
	// client would pass every test above and follow every redirect in
	// production. So this asks the clients the variables actually build, and
	// asks too that the copy kept the air gap guard and the bound on one
	// request that it was copied from.
	sinks, err := FromEnvironment(envMap(map[string]string{
		SinksEnv:              "webhook, object_store",
		WebhookURLEnv:         "https://siem.acme.example/audit",
		WebhookDeadLetterEnv:  filepath.Join(t.TempDir(), "dead.jsonl"),
		ObjectStoreURLEnv:     "s3://acme-audit/entries",
		AWSAccessKeyIDEnv:     "AKIA",
		AWSSecretAccessKeyEnv: "secret",
	}))
	require.NoError(t, err)
	require.Len(t, sinks, 2)
	webhook, ok := sinks[0].(*Webhook)
	require.True(t, ok)
	store, ok := sinks[1].(*ObjectStore)
	require.True(t, ok)

	guarded := airgap.Client(airgap.SiteAuditSink, 0).Transport
	for _, c := range []struct {
		name    string
		client  *http.Client
		timeout time.Duration
	}{
		{"webhook", webhook.client, webhookTimeout},
		{"object store", store.client, objectTimeout},
	} {
		require.NotNil(t, c.client.CheckRedirect, "the %s follows every redirect", c.name)
		require.ErrorIs(t, c.client.CheckRedirect(&http.Request{}, []*http.Request{{}}), http.ErrUseLastResponse,
			"the %s does not hand a redirect back as the answer", c.name)
		require.Same(t, guarded, c.client.Transport, "the %s lost the air gap guard", c.name)
		require.Equal(t, c.timeout, c.client.Timeout, "the %s lost its bound on one request", c.name)
	}
}
