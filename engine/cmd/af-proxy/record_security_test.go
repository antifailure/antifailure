package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
	"github.com/antifailure/antifailure/engine/internal/recordpack"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// Every value in this test is fake and says so in its name. They are planted
// where a recording could pick them up: in the response headers the sidecar
// never reads, in the response body under a secret field name and under an
// innocent one, and in the request, which the sidecar must never read at all.
const (
	secretSetCookie  = "SECRET-HEADER-FAKE-0001"
	secretAPIKeyHdr  = "SECRET-HEADER-FAKE-0002"
	secretTokenField = "SECRET-FIELD-FAKE-0003"
	secretInnocent   = "sk-FAKE0000000000000000000004"
	secretEmail      = "real.person@example.org"
	secretAuthHeader = "SECRET-REQUEST-FAKE-0005"
	secretQuery      = "SECRET-QUERY-FAKE-0006"
	secretReqBody    = "SECRET-BODY-FAKE-0007"
)

// securityResponse is the origin's body. The access_token field and the
// innocent field carry secrets, and the email is a real looking address. The
// sanitizer has to find all three, by name and by shape.
const securityResponse = `{"id":"rec_9","access_token":"` + secretTokenField + `",` +
	`"reference":"` + secretInnocent + `","owner":{"email":"` + secretEmail + `"},` +
	`"status":"active"}`

// TestRecordSecurity_NoSecretOrPersonalValueReachesTheLogTheRecordingsOrThePack
// runs one request through the sidecar's forwarding code, then the host side:
// the recording lines are read back, merged into the repository's recordings
// file, and written as a pack. None of the planted values may appear in any of
// those three places. The pack must still answer the recorded route, so the
// test cannot pass by recording nothing.
func TestRecordSecurity_NoSecretOrPersonalValueReachesTheLogTheRecordingsOrThePack(t *testing.T) {
	t.Parallel()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Set-Cookie", "session="+secretSetCookie)
		w.Header().Set("X-Api-Key", secretAPIKeyHdr)
		_, _ = w.Write([]byte(securityResponse))
	}))
	t.Cleanup(origin.Close)
	host := hostOf(t, origin.URL)

	s, out := newRecordingSidecar(t, allowRecording(host, true))

	req, err := http.NewRequest(http.MethodPost,
		origin.URL+"/v1/records?api_key="+secretQuery+"&page=2",
		strings.NewReader("masked rows: "+secretReqBody))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+secretAuthHeader)
	req.Header.Set("Content-Type", "text/plain")
	status, _, _ := fetch(t, s, req)
	require.Equal(t, http.StatusOK, status)

	waitForRecordings(t, out, 1)
	logLines := out.Bytes()

	// The host side: the same reads the command makes.
	recs, err := local.ParseRecordings(logLines)
	require.NoError(t, err)
	require.Len(t, recs, 1)

	root := t.TempDir()
	const fixture = "fixtures/security.json"
	res, err := recordpack.Write(root, host, recs, recordpack.Options{Out: fixture})
	require.NoError(t, err)
	require.Equal(t, 1, res.Routes)

	recordingsFile, err := os.ReadFile(filepath.Join(root, ".antifailure", "recordings", host+".jsonl"))
	require.NoError(t, err)
	packFile, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(fixture)))
	require.NoError(t, err)

	planted := []string{secretSetCookie, secretAPIKeyHdr, secretTokenField, secretInnocent,
		secretEmail, secretAuthHeader, secretQuery, secretReqBody}
	for name, where := range map[string][]byte{
		"the decision log":    logLines,
		"the recordings file": recordingsFile,
		"the pack file":       packFile,
	} {
		for _, secret := range planted {
			require.NotContains(t, string(where), secret, "%s holds a planted value", name)
		}
	}

	// The sanitizer ran on the body, so the replacements are there.
	require.Contains(t, string(logLines), "REDACTED")
	require.Contains(t, string(logLines), "user@example.test")

	// And the pack still answers the route the application called.
	pack, err := mockpack.Parse(packFile)
	require.NoError(t, err)
	answer, ok := mockpack.New([]mockpack.Pack{pack}).Answer(host, http.MethodPost, "/v1/records", nil)
	require.True(t, ok, "the pack answers nothing, so the test above proved nothing")
	require.Equal(t, http.StatusOK, answer.Status)
	require.Contains(t, string(answer.Body), "rec_9")
}
