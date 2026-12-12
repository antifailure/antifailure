package mockpack_test

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// packJSON marshals a pack the way it is written to disk.
func packJSON(t *testing.T, pack mockpack.Pack) []byte {
	t.Helper()
	out, err := json.Marshal(pack)
	require.NoError(t, err)
	return out
}

// assertScrubbed checks that none of the planted values survives Sanitize or
// the pack built from the same response.
func assertScrubbed(t *testing.T, contentType string, body []byte, planted ...string) {
	t.Helper()
	clean, _ := mockpack.Sanitize(contentType, body)
	pack, _, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
		Method: "GET", Path: "/v1/records", Status: 200, ContentType: contentType, Body: body,
	}})
	require.NoError(t, err)
	out := packJSON(t, pack)
	for _, secret := range planted {
		require.NotContains(t, string(clean), secret, "Sanitize kept a planted value")
		require.NotContains(t, string(out), secret, "the pack kept a planted value")
	}
}

// fakeAWSKey is built at run time so the tree never holds a string shaped like
// an AWS access key, which the repository's secret scan rightly refuses.
var fakeAWSKey = "AKIA" + strings.Repeat("X", 16)

func TestSanitize_RemovesEachPlantedSecret(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		contentType string
		body        string
		planted     []string
	}{
		{
			name:        "a token under a secret field name",
			contentType: "application/json",
			body:        `{"access_token":"FAKEACCESSTOKEN123","expires_in":3600}`,
			planted:     []string{"FAKEACCESSTOKEN123"},
		},
		{
			name:        "a client secret nested in an array of objects",
			contentType: "application/json",
			body:        `{"data":[{"id":"obj_1","client_secret":"FAKECLIENTSECRET45"}]}`,
			planted:     []string{"FAKECLIENTSECRET45"},
		},
		{
			name:        "a provider key in a field with an innocent name",
			contentType: "application/json",
			body:        `{"note":"Use sk-FAKEtestKEY0123 for the demo"}`,
			planted:     []string{"sk-FAKEtestKEY0123"},
		},
		{
			name:        "a JWT in a field named data",
			contentType: "application/json",
			body:        `{"data":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.ZmFrZXNpZ25hdHVyZQ"}`,
			planted:     []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJmYWtlIn0.ZmFrZXNpZ25hdHVyZQ"},
		},
		{
			name:        "a bearer token in a plain text body",
			contentType: "text/plain",
			body:        "Authorization failed for Bearer FAKEBEARERVALUE9",
			planted:     []string{"FAKEBEARERVALUE9"},
		},
		{
			name:        "an AWS access key",
			contentType: "application/json",
			body:        `{"detail":"rotate ` + fakeAWSKey + ` now"}`,
			planted:     []string{fakeAWSKey},
		},
		{
			name:        "a signed URL with signature and token parameters",
			contentType: "application/json",
			body:        `{"url":"https://files.example.test/obj.bin?X-Amz-Signature=FAKESIG123456&token=FAKETOKEN456&page=2"}`,
			planted:     []string{"FAKESIG123456", "FAKETOKEN456"},
		},
		{
			name:        "an Authorization field",
			contentType: "application/json",
			body:        `{"Authorization":"Basic FAKEBASICVALUE7"}`,
			planted:     []string{"FAKEBASICVALUE7"},
		},
		{
			name:        "a GitHub token in a note",
			contentType: "application/json",
			body:        `{"note":"ghp_FAKEGITHUBTOKEN000000"}`,
			planted:     []string{"ghp_FAKEGITHUBTOKEN000000"},
		},
		{
			name:        "a PEM private key in a text body",
			contentType: "text/plain",
			body:        "-----BEGIN PRIVATE KEY-----\nFAKEPEMBODY\n-----END PRIVATE KEY-----",
			planted:     []string{"FAKEPEMBODY"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertScrubbed(t, tc.contentType, []byte(tc.body), tc.planted...)
		})
	}
}

func TestSanitize_ReplacesEachPlantedPersonalValue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		body    string
		planted string
	}{
		{"an email field", `{"email":"casey.planted@mailbox.test"}`, "casey.planted@mailbox.test"},
		{"an email inside a sentence", `{"message":"Reply to casey.planted@mailbox.test today."}`, "casey.planted@mailbox.test"},
		{"a phone field", `{"phone":"+1-202-555-0147"}`, "+1-202-555-0147"},
		{"a first name field", `{"first_name":"Quillon"}`, "Quillon"},
		{"a last name field", `{"last_name":"Varnoff"}`, "Varnoff"},
		{"an address field", `{"address":"42 Planted Lane"}`, "42 Planted Lane"},
		{"an IP address field", `{"ip_address":"203.0.113.77"}`, "203.0.113.77"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertScrubbed(t, "application/json", []byte(tc.body), tc.planted)
		})
	}
}

func TestSanitize_OrdinaryFieldsSurvive(t *testing.T) {
	t.Parallel()
	body := `{"name":"gpt-4o","bucket":"assets","count":3,"ok":true,"usage":{"prompt_tokens":12,"total_tokens":20},"items":[{"status":"paid","amount":4900}]}`
	clean, report := mockpack.Sanitize("application/json", []byte(body))
	require.JSONEq(t, body, string(clean), "a name, a count, a flag and a usage count are not secrets")
	require.Equal(t, mockpack.Redactions{}, report)
}

func TestSanitize_CountsWhatItReplacedNotWhatIt(t *testing.T) {
	t.Parallel()
	body := `{"access_token":"FAKEACCESSTOKEN123","email":"casey.planted@mailbox.test"}`
	clean, report := mockpack.Sanitize("application/json", []byte(body))
	require.Equal(t, 1, report.Secrets)
	require.Equal(t, 1, report.Personal)
	require.Equal(t, 0, report.Patterns)
	require.NotContains(t, string(clean), "FAKEACCESSTOKEN123")
}

func TestBuildPack_DedupesAndTemplatesIdentifiers(t *testing.T) {
	t.Parallel()
	recs := []mockpack.Recording{
		{Method: "GET", Path: "/v1/things/3f2b8c1e-9a4d-4b7e-8c21-5d6e7f8a9b0c", Status: 200,
			ContentType: "application/json", Body: []byte(`{"id":"thing_a"}`)},
		{Method: "GET", Path: "/v1/things/0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d", Status: 200,
			ContentType: "application/json", Body: []byte(`{"id":"thing_b"}`)},
		{Method: "GET", Path: "/v1/orders/1234567890/lines/0a1b2c3d4e5f6a7b", Status: 200,
			ContentType: "application/json", Body: []byte(`{"id":"order_1"}`)},
	}
	pack, warnings, err := mockpack.BuildPack("api.example.test", recs)
	require.NoError(t, err)

	require.Len(t, pack.Routes, 2)
	require.Equal(t, "/v1/orders/{tok1}/lines/{id}", pack.Routes[0].Path) // a bare 10 digit id reads as a phone number, so it is a capture placeholder, never a literal; the route still matches any id
	require.Equal(t, "/v1/things/{id}", pack.Routes[1].Path)
	require.JSONEq(t, `{"id":"thing_a"}`, string(pack.Routes[1].Body), "the first recording of a group wins")

	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "recorded 2 times")
}

func TestBuildPack_RoutesAreInADeterministicOrder(t *testing.T) {
	t.Parallel()
	recs := []mockpack.Recording{
		{Method: "POST", Path: "/v1/zeta", Status: 201, ContentType: "application/json", Body: []byte(`{}`)},
		{Method: "GET", Path: "/v1/alpha", Status: 404, ContentType: "application/json", Body: []byte(`{}`)},
		{Method: "GET", Path: "/v1/beta", Status: 200, ContentType: "application/json", Body: []byte(`{}`)},
		{Method: "GET", Path: "/v1/alpha", Status: 200, ContentType: "application/json", Body: []byte(`{}`)},
	}
	reversed := make([]mockpack.Recording, len(recs))
	for i, rec := range recs {
		reversed[len(recs)-1-i] = rec
	}

	forward, _, err := mockpack.BuildPack("api.example.test", recs)
	require.NoError(t, err)
	backward, _, err := mockpack.BuildPack("api.example.test", reversed)
	require.NoError(t, err)
	require.Equal(t, packJSON(t, forward), packJSON(t, backward), "input order must not change the pack")

	var got []string
	for _, r := range forward.Routes {
		got = append(got, r.Method+" "+r.Path+" "+strconv.Itoa(r.Status))
	}
	require.Equal(t, []string{
		"GET /v1/alpha 200",
		"GET /v1/alpha 404",
		"GET /v1/beta 200",
		"POST /v1/zeta 201",
	}, got)
}

func TestBuildPack_ABinaryResponseIsBodilessWithAWarning(t *testing.T) {
	t.Parallel()
	pack, warnings, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
		Method: "GET", Path: "/v1/files/report", Status: 200,
		ContentType: "image/png", Body: []byte{0x89, 'P', 'N', 'G'},
	}})
	require.NoError(t, err)
	require.Len(t, pack.Routes, 1)
	require.Equal(t, 200, pack.Routes[0].Status)
	require.Empty(t, pack.Routes[0].Body)
	require.Empty(t, pack.Routes[0].Text)
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "image/png")
}

func TestBuildPack_ATruncatedOrOversizedBodyIsDroppedWithAWarning(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		rec       mockpack.Recording
		warnWords string
	}{
		{
			name: "a body marked truncated",
			rec: mockpack.Recording{Method: "GET", Path: "/v1/things", Status: 200,
				ContentType: "application/json", Body: []byte(`{"ok":true}`), Truncated: true},
			warnWords: "cut short",
		},
		{
			name: "a body over 256 KiB",
			rec: mockpack.Recording{Method: "GET", Path: "/v1/things", Status: 200,
				ContentType: "application/json", Body: []byte(`{"blob":"` + strings.Repeat("a", 256<<10) + `"}`)},
			warnWords: "256 KiB",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pack, warnings, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{tc.rec})
			require.NoError(t, err)
			require.Len(t, pack.Routes, 1)
			require.Empty(t, pack.Routes[0].Body, "a cut or oversized document is not a fixture")
			require.Len(t, warnings, 1)
			require.Contains(t, warnings[0], tc.warnWords)
		})
	}
}

func TestBuildPack_RefusesAHostThatIsNotABareName(t *testing.T) {
	t.Parallel()
	rec := []mockpack.Recording{{Method: "GET", Path: "/v1/things", Status: 200,
		ContentType: "application/json", Body: []byte(`{}`)}}
	for _, host := range []string{
		"",
		"https://api.example.test",
		"api.example.test/v1",
		"*.example.test",
		"api.example.test:8443",
		"api example test",
	} {
		_, _, err := mockpack.BuildPack(host, rec)
		require.Error(t, err, "host %q should be refused", host)
	}
}

func TestBuildPack_RoundTripsThroughParseAndAnswersAsRecorded(t *testing.T) {
	t.Parallel()
	recs := []mockpack.Recording{
		{Method: "POST", Path: "/v1/things", Status: 201, ContentType: "application/json",
			Body: []byte(`{"id":"thing_1","object":"thing","amount":4900}`)},
		{Method: "GET", Path: "/v1/things/3f2b8c1e-9a4d-4b7e-8c21-5d6e7f8a9b0c", Status: 200,
			ContentType: "application/json", Body: []byte(`{"id":"thing_1","object":"thing"}`)},
	}
	pack, warnings, err := mockpack.BuildPack("api.example.test", recs)
	require.NoError(t, err)
	require.Empty(t, warnings)

	parsed, err := mockpack.Parse(packJSON(t, pack))
	require.NoError(t, err)
	engine := mockpack.New([]mockpack.Pack{parsed})

	created := answerWith(t, engine, mockpack.Request{
		Host: "api.example.test", Method: "POST", Path: "/v1/things",
	})
	require.Equal(t, 201, created.Status)
	require.JSONEq(t, `{"id":"thing_1","object":"thing","amount":4900}`, string(created.Body))

	read := answerWith(t, engine, mockpack.Request{
		Host: "api.example.test", Method: "GET", Path: "/v1/things/0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d",
	})
	require.Equal(t, 200, read.Status)
	require.JSONEq(t, `{"id":"thing_1","object":"thing"}`, string(read.Body))
}

func TestBuildPack_BracePlaceholdersComeBackVerbatim(t *testing.T) {
	t.Parallel()
	jsonBody := `{"object":"template","message":"Fill {id} and {request.email} in later","ref":"{id:cus_}","when":"{json:now}","count":"{num:18}","raw":"{request.email}"}`
	textBody := "Use {id} then {request.email} and {json:now}"
	recs := []mockpack.Recording{
		{Method: "GET", Path: "/v1/notes", Status: 200, ContentType: "application/json", Body: []byte(jsonBody)},
		{Method: "GET", Path: "/v1/export", Status: 200, ContentType: "text/plain", Body: []byte(textBody)},
	}
	pack, _, err := mockpack.BuildPack("api.example.test", recs)
	require.NoError(t, err)
	parsed, err := mockpack.Parse(packJSON(t, pack))
	require.NoError(t, err)
	engine := mockpack.New([]mockpack.Pack{parsed})

	notes := answerWith(t, engine, mockpack.Request{
		Host: "api.example.test", Method: "GET", Path: "/v1/notes",
		Body: []byte(`{"email":"casey.planted@mailbox.test"}`),
	})
	require.JSONEq(t, jsonBody, string(notes.Body))

	export := answerWith(t, engine, mockpack.Request{
		Host: "api.example.test", Method: "GET", Path: "/v1/export",
	})
	require.Equal(t, textBody, string(export.Body))
}

func TestLiteral_HeadersAreNotSubstituted(t *testing.T) {
	t.Parallel()
	pack, err := mockpack.Parse([]byte(`{
  "name": "lit", "hosts": ["lit.example.test"],
  "routes": [
    {"method": "GET", "path": "/v1/a/{id}", "literal": true,
     "body": {"ok": true}, "headers": {"X-Note": "{id} and {request.email}"}}
  ]
}`))
	require.NoError(t, err)
	engine := mockpack.New([]mockpack.Pack{pack})
	resp := answerWith(t, engine, mockpack.Request{
		Host: "lit.example.test", Method: "GET", Path: "/v1/a/cus_42",
	})
	require.Equal(t, "{id} and {request.email}", resp.Headers["X-Note"])
}

func TestParse_RefusesALiteralRouteThatWouldNotBeAnsweredAsWritten(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"store":       `{"method":"POST","path":"/v1/a","literal":true,"body":{"id":"x"},"store":"things"}`,
		"list":        `{"method":"GET","path":"/v1/a","literal":true,"body":{"data":"{items}"},"list":"things"}`,
		"merge":       `{"method":"POST","path":"/v1/a/{id}","literal":true,"body":{"id":"x"},"merge":"things"}`,
		"discard":     `{"method":"POST","path":"/v1/a","literal":true,"body":{"ok":true},"discard":true}`,
		"body_base64": `{"method":"GET","path":"/v1/a","literal":true,"body_base64":"AAEC"}`,
		"no body":     `{"method":"GET","path":"/v1/a","literal":true}`,
	}
	for name, route := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := mockpack.Parse([]byte(`{"name":"lit","hosts":["lit.example.test"],"routes":[` + route + `]}`))
			require.Error(t, err)
		})
	}
}

func TestRecording_HasNoFieldThatCouldCarryARequest(t *testing.T) {
	t.Parallel()
	banned := []string{"header", "query", "request", "cookie", "auth", "credential", "token"}
	typ := reflect.TypeOf(mockpack.Recording{})
	for i := range typ.NumField() {
		name := strings.ToLower(typ.Field(i).Name)
		for _, word := range banned {
			require.NotContains(t, name, word,
				"Recording field %s could carry request data, which a fixture must never hold", typ.Field(i).Name)
		}
	}
}

func TestBuildPack_AnOmittedBodyIsBodilessWithAWarningNamingTheType(t *testing.T) {
	t.Parallel()
	pack, warnings, err := mockpack.BuildPack("api.example.test", []mockpack.Recording{{
		Method: "GET", Path: "/v1/files/report", Status: 200,
		ContentType: "application/pdf", Omitted: true,
	}})
	require.NoError(t, err)
	require.Len(t, pack.Routes, 1)
	require.Empty(t, pack.Routes[0].Body)
	require.False(t, pack.Routes[0].Literal, "a bodyless route is not literal, because Parse refuses one")
	require.Len(t, warnings, 1)
	require.Contains(t, warnings[0], "application/pdf")
	require.Contains(t, warnings[0], "left out")
}
