package mockpack_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// Each sentinel below is fake and planted in one hole the sanitizer must close.
// Each test checks that the sentinel appears nowhere a recording can leave:
// the sanitized body, the marshalled pack, every warning, every route label and
// the sanitized path.

// requireAbsent fails when a sentinel appears in the pack, a warning or a route
// label.
func requireAbsent(t *testing.T, sentinel string, pack mockpack.Pack, warnings []string) {
	t.Helper()
	require.NotContains(t, string(packJSON(t, pack)), sentinel, "the pack kept a planted value")
	for _, w := range warnings {
		require.NotContains(t, w, sentinel, "a warning kept a planted value")
	}
	for _, r := range pack.Routes {
		require.NotContains(t, r.Method+" "+r.Path, sentinel, "a route label kept a planted value")
	}
}

// checkBody records one response and checks every sentinel against the sanitized
// body and against the pack built from it.
func checkBody(t *testing.T, contentType, body string, sentinels ...string) {
	t.Helper()
	clean, _ := mockpack.Sanitize(contentType, []byte(body))
	pack, warnings, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
		Method: "GET", Path: "/v1/records", Status: 200, ContentType: contentType, Body: []byte(body),
	}})
	require.NoError(t, err)
	for _, sentinel := range sentinels {
		require.NotContains(t, string(clean), sentinel, "Sanitize kept a planted value")
		requireAbsent(t, sentinel, pack, warnings)
	}
}

// checkPath records one request path under a host and checks every sentinel
// against the sanitized path and against the pack built from it.
func checkPath(t *testing.T, host, path string, sentinels ...string) {
	t.Helper()
	pack, warnings, err := mockpack.BuildPack(host, []mockpack.Recording{{
		Method: "GET", Path: path, Status: 200, ContentType: "application/json", Body: []byte(`{"ok":true}`),
	}})
	require.NoError(t, err)
	sanitized := mockpack.SanitizeHostPath(host, path)
	for _, sentinel := range sentinels {
		require.NotContains(t, sanitized, sentinel, "SanitizeHostPath kept a planted value")
		requireAbsent(t, sentinel, pack, warnings)
	}
}

// stripeLivePrefix is built at run time so the source holds no credential-shaped literal.
const stripeLivePrefix = "sk_" + "live_"

func TestHole_FormBodyFieldsAreRedactedByNameAndByValue(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/x-www-form-urlencoded",
		"status=ok&access_token=SECRET-FORM-FAKE-0001&note="+stripeLivePrefix+"SECRETFORMNOTE0002",
		"SECRET-FORM-FAKE-0001", "SECRETFORMNOTE0002")
}

func TestHole_XMLAttributeAndElementAreRedacted(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/xml",
		`<?xml version="1.0"?><r><credentials apiKey="SECRET-XMLATTR-FAKE-0003">SECRET-XMLELEM-FAKE-0004</credentials><note>`+stripeLivePrefix+`SECRETXMLNOTE0005</note></r>`,
		"SECRET-XMLATTR-FAKE-0003", "SECRET-XMLELEM-FAKE-0004", "SECRETXMLNOTE0005")
}

func TestHole_ServerSentEventJSONDataIsSanitized(t *testing.T) {
	t.Parallel()
	checkBody(t, "text/event-stream",
		"event: message\ndata: {\"access_token\":\"SECRET-SSE-FAKE-0006\",\"ok\":true}\n\n"+
			"data: {\"access_token\":\ndata: \"SECRET-SSE-FAKE-0007\"}\n\n"+
			"data: [DONE]\n\n",
		"SECRET-SSE-FAKE-0006", "SECRET-SSE-FAKE-0007")
}

func TestHole_NewlineDelimitedJSONLineIsSanitized(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/x-ndjson",
		"{\"client_secret\":\"SECRET-NDJSON-FAKE-0008\"}\n{\"ok\":true}\n",
		"SECRET-NDJSON-FAKE-0008")
}

func TestHole_JSONStringThatContainsJSONIsSanitizedAsJSON(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"payload":"{\"access_token\":\"SECRET-NESTED-FAKE-0009\"}"}`,
		"SECRET-NESTED-FAKE-0009")
}

func TestHole_JSONMemberNameThatIsAValueIsReplaced(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"`+stripeLivePrefix+`SECRETKEYNAME0010":"ok","status":"active"}`,
		""+stripeLivePrefix+"SECRETKEYNAME0010", "SECRETKEYNAME0010")
}

func TestHole_InnocentNamedFieldHoldingAProviderKeyIsRedacted(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"description":"`+stripeLivePrefix+`SECRETINNOCENT0011","status":"ok"}`,
		"SECRETINNOCENT0011")
}

func TestHole_TokenLikePathSegmentIsReplaced(t *testing.T) {
	t.Parallel()
	checkPath(t, "api.example.test", "/v1/exports/SECRETPATHFAKE0012abcd/rows", "SECRETPATHFAKE0012abcd")
}

func TestHole_SlackWebhookPathTailIsSecret(t *testing.T) {
	t.Parallel()
	const path = "/services/T0000FAKE/B0000FAKE/SECRETSLACK0013xyz"
	require.Equal(t, "/services/{tok1}/{tok2}/{tok3}", mockpack.SanitizeHostPath("hooks.slack.com", path))
	checkPath(t, "hooks.slack.com", path, "SECRETSLACK0013xyz")
}

func TestHole_URLUserinfoIsStripped(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"url":"https://user:SECRETUSERINFO0014@api.example.test/v1/x"}`,
		"SECRETUSERINFO0014")
}

func TestHole_URLFragmentParameterIsRedacted(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"url":"https://app.example.test/callback#code=SECRETFRAGMENT0015&state=abc"}`,
		"SECRETFRAGMENT0015")
}

func TestHole_WSSAndFTPURLsAreSanitized(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"ws":"wss://ws:SECRETWSS0016@socket.example.test/stream?token=SECRETWSSQUERY0017","ftp":"ftp://ftpuser:SECRETFTP0018@files.example.test/export.csv"}`,
		"SECRETWSS0016", "SECRETWSSQUERY0017", "SECRETFTP0018")
}

func TestHole_UnparseableOrUnkeptContentTypeIsBodilessWithAWarning(t *testing.T) {
	t.Parallel()
	const sentinel = "SECRET-MULTIPART-FAKE-0019"
	for _, contentType := range []string{
		"text/plain; charset",
		"text/html",
		"text/csv",
		"multipart/form-data; boundary=afboundary",
	} {
		t.Run(contentType, func(t *testing.T) {
			t.Parallel()
			pack, warnings, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
				Method: "GET", Path: "/v1/files/report", Status: 200, ContentType: contentType,
				Body: []byte("--afboundary\r\nContent-Disposition: form-data; name=\"x\"\r\n\r\n" + sentinel + "\r\n--afboundary--\r\n"),
			}})
			require.NoError(t, err)
			require.Len(t, pack.Routes, 1)
			require.Empty(t, pack.Routes[0].Body)
			require.Empty(t, pack.Routes[0].Text)
			require.False(t, pack.Routes[0].Literal)
			require.Len(t, warnings, 1)
			requireAbsent(t, sentinel, pack, warnings)
		})
	}
}

func TestScanPack_FindsAPlantedLeakByPathAndNeverReturnsIt(t *testing.T) {
	t.Parallel()
	const (
		bodySentinel   = "SECRET-SCAN-FAKE-0020"
		headerSentinel = "SECRET-SCAN-FAKE-0021"
		pathSentinel   = "SECRETSCANPATH0022"
	)
	pack := mockpack.Pack{
		Name: "planted", Hosts: []string{"api.example.test"},
		Routes: []mockpack.Route{
			{Method: "GET", Path: "/v1/a", Literal: true,
				Body: json.RawMessage(`{"access_token":"` + bodySentinel + `","ok":true}`)},
			{Method: "GET", Path: "/v1/b", Literal: true, Text: "fine",
				Headers: map[string]string{"X-Link": "https://x.example.test/?token=" + headerSentinel}},
			{Method: "GET", Path: "/v1/" + stripeLivePrefix + "" + pathSentinel},
		},
	}
	got := mockpack.ScanPack(pack)
	require.ElementsMatch(t, []string{
		"/routes/0/body/access_token",
		"/routes/1/headers/X-Link",
		"/routes/2/path",
	}, got)
	for _, path := range got {
		require.NotContains(t, path, bodySentinel)
		require.NotContains(t, path, headerSentinel)
		require.NotContains(t, path, pathSentinel)
	}
}

func TestScanPack_ACleanPackHasNoFindings(t *testing.T) {
	t.Parallel()
	pack, _, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{
		{Method: "POST", Path: "/v1/things", Status: 201, ContentType: "application/json",
			Body: []byte(`{"id":"thing_1","email":"casey.planted@mailbox.test","note":"` + stripeLivePrefix + `SECRETCLEAN0023"}`)},
		{Method: "GET", Path: "/v1/things/3f2b8c1e-9a4d-4b7e-8c21-5d6e7f8a9b0c", Status: 200,
			ContentType: "text/plain", Body: []byte("Bearer SECRETCLEAN0024")},
	})
	require.NoError(t, err)
	require.Empty(t, mockpack.ScanPack(pack))
	require.Empty(t, mockpack.ScanPack(mockpack.Pack{
		Name: "placeholders", Hosts: []string{"api.example.test"},
		Routes: []mockpack.Route{{Method: "GET", Path: "/v1/a", Literal: true,
			Body: json.RawMessage(`{"email":"user@example.test","access_token":"REDACTED","count":3}`)}},
	}))
}

func TestHole_CredentialNamesInPlainTextAreRedactedWhereverTheyAre(t *testing.T) {
	t.Parallel()
	checkBody(t, "text/plain",
		"user: alice password: SECRET-TEXT-FAKE-0027\n"+
			"password='SECRET-QUOTE-FAKE-0028'\n"+
			"password=ab,SECRET-COMMA-FAKE-0029;tail\n",
		"SECRET-TEXT-FAKE-0027", "SECRET-QUOTE-FAKE-0028", "SECRET-COMMA-FAKE-0029")
}

func TestHole_XMLChildOfACredentialElementIsRedacted(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/xml",
		`<r><password><v>SECRET-XMLNEST-FAKE-0030</v></password></r>`,
		"SECRET-XMLNEST-FAKE-0030")
}

func TestHole_PersonalFieldsWithOtherSpellingsAreReplaced(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"phones":["+14155550123"],"mobile_phone":"+14155550124","home_telephone":14155550125,"client_ip":"203.0.113.88"}`,
		"+14155550123", "+14155550124", "14155550125", "203.0.113.88")
}

func TestHole_PersonalObjectsAreReplacedLeafByLeaf(t *testing.T) {
	t.Parallel()
	checkBody(t, "application/json",
		`{"address":{"line1":"12 Oak Lane","city":"Austin","postal_code":"78701"},"phones":[{"number":"+14155550126"}],"client_ip_address":"203.0.113.90"}`,
		"12 Oak Lane", "Austin", "78701", "+14155550126", "203.0.113.90")
}

func TestHole_TeamsAndDiscordWebhookPathsAreSecret(t *testing.T) {
	t.Parallel()
	checkPath(t, "outlook.office.com", "/webhookb2/SECRETTEAMS0031xyz@tenantgroup/IncomingWebhook/SECRETTEAMS0032abc/owner",
		"SECRETTEAMS0031xyz", "SECRETTEAMS0032abc")
	checkPath(t, "discord.com", "/api/v10/webhooks/SECRETDISCORD0033/discordtail0034",
		"SECRETDISCORD0033", "discordtail0034")
}

func TestSanitize_OrdinaryStructuredBodiesKeepTheirShape(t *testing.T) {
	t.Parallel()
	clean, report := mockpack.Sanitize("application/x-www-form-urlencoded", []byte("page=2&status=paid&prompt_tokens=12"))
	require.Equal(t, "page=2&status=paid&prompt_tokens=12", string(clean))
	require.Equal(t, mockpack.Redactions{}, report)

	clean, _ = mockpack.Sanitize("application/x-ndjson", []byte("{\"status\":\"ok\"}\n{\"n\":2}"))
	require.Equal(t, "{\"status\":\"ok\"}\n{\"n\":2}", string(clean))

	clean, _ = mockpack.Sanitize("application/xml", []byte("<r><status>ok</status></r>"))
	require.Equal(t, "<r><status>ok</status></r>", string(clean))
}
