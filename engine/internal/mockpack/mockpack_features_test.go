package mockpack_test

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// engineOf parses each pack the way the sidecar does, so a test exercises the
// same refusals and decoding a real manifest gets.
func engineOf(t *testing.T, packs ...string) *mockpack.Engine {
	t.Helper()
	parsed := make([]mockpack.Pack, 0, len(packs))
	for _, raw := range packs {
		p, err := mockpack.Parse([]byte(raw))
		require.NoError(t, err)
		parsed = append(parsed, p)
	}
	return mockpack.New(parsed)
}

func answerWith(t *testing.T, e *mockpack.Engine, req mockpack.Request) mockpack.Response {
	t.Helper()
	resp, ok := e.AnswerRequest(req)
	require.True(t, ok, "no route answered %s %s", req.Method, req.Path)
	return resp
}

const chatPack = `{
  "name": "chat", "hosts": ["chat.example.test"],
  "routes": [
    {"method": "POST", "path": "/v1/chat", "body": {"kind": "json"}},
    {"method": "POST", "path": "/v1/chat", "when": {"stream": "true"},
     "text": "data: {\"delta\":\"hi\"}\n\n",
     "headers": {"Content-Type": "text/event-stream"}}
  ]
}`

func TestWhen_ABodyFieldSelectsTheConditionalRoute(t *testing.T) {
	t.Parallel()
	e := engineOf(t, chatPack)

	streamed := answerWith(t, e, mockpack.Request{
		Host: "chat.example.test", Method: "POST", Path: "/v1/chat",
		Body: []byte(`{"stream":true}`),
	})
	require.Equal(t, "data: {\"delta\":\"hi\"}\n\n", string(streamed.Body),
		"a JSON boolean true is the string \"true\" to a when condition")
	require.Equal(t, "text/event-stream", streamed.Headers["Content-Type"])

	plain := answerWith(t, e, mockpack.Request{
		Host: "chat.example.test", Method: "POST", Path: "/v1/chat",
		Body: []byte(`{"stream":false}`),
	})
	require.Contains(t, string(plain.Body), `"kind"`, "false must not select the streaming route")
}

func TestWhen_AMismatchFallsToTheUnconditionalRoute(t *testing.T) {
	t.Parallel()
	e := engineOf(t, chatPack)

	// A body that does not carry the field at all, and one that carries it
	// with a different value, both have to fall through to the route that
	// asks for nothing.
	for _, body := range []string{`{}`, `{"stream":"yes"}`} {
		resp := answerWith(t, e, mockpack.Request{
			Host: "chat.example.test", Method: "POST", Path: "/v1/chat", Body: []byte(body),
		})
		require.Contains(t, string(resp.Body), `"kind"`, "body %s should not stream", body)
	}
}

func TestWhen_AConditionalRouteBeatsTheSameRouteWithoutIt(t *testing.T) {
	t.Parallel()
	// The unconditional route is declared FIRST, so only specificity can make
	// the conditional one win.
	e := engineOf(t, chatPack)
	resp := answerWith(t, e, mockpack.Request{
		Host: "chat.example.test", Method: "POST", Path: "/v1/chat",
		Body: []byte(`{"stream":true}`),
	})
	require.Equal(t, "data: {\"delta\":\"hi\"}\n\n", string(resp.Body),
		"the conditional route must win although the unconditional one was declared first")
	require.Equal(t, "text/event-stream", resp.Headers["Content-Type"])
}

func TestWhen_AQueryParameterIsMatchedByName(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "media", "hosts": ["media.example.test"],
	  "routes": [
	    {"method": "GET", "path": "/v1/files", "body": {"mode": "json"}},
	    {"method": "GET", "path": "/v1/files", "when": {"query.alt": "sse"},
	     "text": "event: file\n\n"}
	  ]
	}`)

	withAlt := answerWith(t, e, mockpack.Request{
		Host: "media.example.test", Method: "GET", Path: "/v1/files",
		Query: url.Values{"alt": {"sse"}},
	})
	require.Equal(t, "event: file\n\n", string(withAlt.Body))

	otherValue := answerWith(t, e, mockpack.Request{
		Host: "media.example.test", Method: "GET", Path: "/v1/files",
		Query: url.Values{"alt": {"json"}},
	})
	require.Contains(t, string(otherValue.Body), `"mode"`, "a different value must not match")

	noQuery := answerWith(t, e, mockpack.Request{
		Host: "media.example.test", Method: "GET", Path: "/v1/files",
	})
	require.Contains(t, string(noQuery.Body), `"mode"`, "with no query the unconditional route answers")
}

func TestWhen_StarMeansPresentAndNonEmpty(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "format", "hosts": ["format.example.test"],
	  "routes": [
	    {"method": "POST", "path": "/v1/parse", "body": {"format": "plain"}},
	    {"method": "POST", "path": "/v1/parse", "when": {"response_format.type": "*"},
	     "body": {"format": "structured"}}
	  ]
	}`)

	nested := answerWith(t, e, mockpack.Request{
		Host: "format.example.test", Method: "POST", Path: "/v1/parse",
		Body: []byte(`{"response_format":{"type":"json_object"}}`),
	})
	require.Contains(t, string(nested.Body), "structured", "a nested field is named with a dot")

	empty := answerWith(t, e, mockpack.Request{
		Host: "format.example.test", Method: "POST", Path: "/v1/parse",
		Body: []byte(`{"response_format":{"type":""}}`),
	})
	require.Contains(t, string(empty.Body), "plain", "an empty value is not present")
}

func TestText_IsReturnedVerbatimWithPlaceholdersFilled(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "events", "hosts": ["events.example.test"],
	  "routes": [{
	    "method": "POST", "path": "/v1/runs/{id}/events",
	    "text": "event: started\ndata: {\"run\":\"{id}\",\"who\":\"{request.name}\",\"at\":\"{now}\",\"ref\":\"{id:evt_}\"}\n\n",
	    "headers": {"Content-Type": "text/event-stream"}
	  }]
	}`)

	resp := answerWith(t, e, mockpack.Request{
		Host: "events.example.test", Method: "POST", Path: "/v1/runs/run_1/events",
		Body: []byte(`{"name":"Ada"}`),
	})
	body := string(resp.Body)
	require.True(t, strings.HasPrefix(body, "event: started\ndata: {"), "got %q", body)
	require.Contains(t, body, `"run":"run_1"`, "a capture fills the text")
	require.Contains(t, body, `"who":"Ada"`, "a request field fills the text")
	require.Contains(t, body, `"at":"1767225600"`, "now fills the text")
	require.True(t, strings.HasSuffix(body, "\n\n"), "the trailing newlines are the response, verbatim")
	require.NotContains(t, body, "{id", "no placeholder is left behind")
	require.Equal(t, "text/event-stream", resp.Headers["Content-Type"], "the route's type is kept")
}

func TestText_DoesNotProcessJSONScalars(t *testing.T) {
	t.Parallel()
	// A scalar is a JSON value, and nothing in a text body is meant to be one,
	// so the placeholder reaches the client as written rather than being
	// turned into a number it was never meant to be.
	e := engineOf(t, `{
	  "name": "scalars", "hosts": ["scalars.example.test"],
	  "routes": [{"method": "GET", "path": "/v1/tick", "text": "data: {\"at\":{json:now}}\n\n"}]
	}`)
	resp := answerWith(t, e, mockpack.Request{Host: "scalars.example.test", Method: "GET", Path: "/v1/tick"})
	require.Equal(t, "data: {\"at\":{json:now}}\n\n", string(resp.Body))
}

func TestBodyBase64_RoundTripsExactBytes(t *testing.T) {
	t.Parallel()
	// A zero byte and a 0xFF byte are the two a text path would mangle first:
	// one ends a C string and the other is not valid UTF-8 on its own.
	want := []byte{0x00, 0x52, 0x49, 0x46, 0x46, 0xFF, 0x00, 0x7F, 'a'}
	encoded := base64.StdEncoding.EncodeToString(want)
	e := engineOf(t, `{
	  "name": "audio", "hosts": ["audio.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/speech", "body_base64": "`+encoded+`",
	    "headers": {"Content-Type": "audio/mpeg"}}]
	}`)

	resp := answerWith(t, e, mockpack.Request{Host: "audio.example.test", Method: "POST", Path: "/v1/speech"})
	require.Equal(t, want, resp.Body, "the bytes must come back exactly, with the 0x00 and 0xFF intact")
	require.Equal(t, "audio/mpeg", resp.Headers["Content-Type"])
}

func TestBodyBase64_DefaultsToAnOctetStream(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "blob", "hosts": ["blob.example.test"],
	  "routes": [{"method": "GET", "path": "/v1/blob", "body_base64": "AP8="}]
	}`)
	resp := answerWith(t, e, mockpack.Request{Host: "blob.example.test", Method: "GET", Path: "/v1/blob"})
	require.Equal(t, []byte{0x00, 0xFF}, resp.Body)
	require.Equal(t, "application/octet-stream", resp.Headers["Content-Type"],
		"a binary body with no type named would otherwise go out as JSON")
}

func TestHeaders_AnIdentifierInBodyAndHeaderIsOneIdentifier(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "ids", "hosts": ["ids.example.test"],
	  "routes": [{
	    "method": "POST", "path": "/v1/sessions",
	    "body": {"id": "{id:cs_}", "url": "https://checkout.example.test/c/{id:cs_}"},
	    "headers": {"Location": "https://checkout.example.test/c/{id:cs_}"}
	  }]
	}`)

	resp := answerWith(t, e, mockpack.Request{Host: "ids.example.test", Method: "POST", Path: "/v1/sessions"})
	obj := decode(t, resp.Body)
	id, _ := obj["id"].(string)
	require.True(t, strings.HasPrefix(id, "cs_"), "id was %q", id)
	require.Equal(t, "https://checkout.example.test/c/"+id, obj["url"], "the body names one identifier")
	require.Equal(t, "https://checkout.example.test/c/"+id, resp.Headers["Location"],
		"the header names the same identifier as the body")
}

func TestHeaders_ARequestValueCannotInjectALineBreak(t *testing.T) {
	t.Parallel()
	// A JSON string can carry a newline, and a header written with one in it
	// would hand the caller a header of its own choosing in the response.
	e := engineOf(t, `{
	  "name": "echo", "hosts": ["echo.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/echo", "body": {"ok": true},
	    "headers": {"X-Echo": "{request.note}"}}]
	}`)
	resp := answerWith(t, e, mockpack.Request{
		Host: "echo.example.test", Method: "POST", Path: "/v1/echo",
		Body: []byte(`{"note":"a\r\nSet-Cookie: pwned=1"}`),
	})
	require.NotContains(t, resp.Headers["X-Echo"], "\r")
	require.NotContains(t, resp.Headers["X-Echo"], "\n")
}

func TestDiscard_IsReportedOnTheMatchedRouteOnly(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "uploads", "hosts": ["upload.example.test"],
	  "routes": [
	    {"method": "POST", "path": "/v1/files", "discard": true, "body": {"ok": true}},
	    {"method": "GET", "path": "/v1/files", "body": {"ok": true}}
	  ]
	}`)
	upload := answerWith(t, e, mockpack.Request{Host: "upload.example.test", Method: "POST", Path: "/v1/files"})
	require.True(t, upload.Discard)
	read := answerWith(t, e, mockpack.Request{Host: "upload.example.test", Method: "GET", Path: "/v1/files"})
	require.False(t, read.Discard)
}

func TestParse_RefusesTwoBodyKinds(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{"ok":true},"text":"hi"}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "one body kind")
}

func TestParse_RefusesBase64ThatIsNotBase64(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body_base64":"not base64!!"}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "base64")
}

func TestParse_RefusesTextThatIsStored(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"POST","path":"/a","text":"hi","store":"things"}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "JSON object")
}

func TestParse_RefusesAReservedHeader(t *testing.T) {
	t.Parallel()
	// Content-Length is the one a pack would most plausibly set by mistake,
	// and a wrong one truncates or hangs the client's read of the body.
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{},"headers":{"content-length":"3"}}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "Content-Length")
}

func TestParse_RefusesACRLFInAHeaderValue(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{},"headers":{"X-Trace":"a\r\nSet-Cookie: x=1"}}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "line break")
}

func TestParse_RefusesAHeaderNameThatIsNotAToken(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{},"headers":{"Bad Name":"x"}}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "not a valid header name")
}

func TestParse_RefusesDiscardThatIsStored(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"POST","path":"/a","discard":true,"store":"uploads","body":{}}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "never remembered")
}

func TestParse_RefusesAnEmptyWhenKey(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{},"when":{"":"*"}}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "empty when key")
}

func TestParse_RefusesAnEmptyAlias(t *testing.T) {
	t.Parallel()
	_, err := mockpack.Parse([]byte(`{"name":"x","hosts":["x.test"],"routes":[
	  {"method":"GET","path":"/a","body":{},"aliases":[""]}]}`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "empty alias")
}

// The next two tests pin the tie-break Answer uses, because a manifest's pack
// overriding a shipped one depends on it. A later pack wins a tie, and inside
// one pack the first route declared wins.

func TestTieBreak_ALaterPackWinsAnEqualSpecificityTie(t *testing.T) {
	t.Parallel()
	shipped := `{"name":"shipped","hosts":["tie.example.test"],
	  "routes":[{"method":"GET","path":"/v1/thing","body":{"from":"shipped"}}]}`
	manifest := `{"name":"manifest","hosts":["tie.example.test"],
	  "routes":[{"method":"GET","path":"/v1/thing","body":{"from":"manifest"}}]}`

	resp := answerWith(t, engineOf(t, shipped, manifest),
		mockpack.Request{Host: "tie.example.test", Method: "GET", Path: "/v1/thing"})
	require.Equal(t, "manifest", decode(t, resp.Body)["from"],
		"a pack loaded later must be able to override one loaded earlier")
	require.Equal(t, "manifest", resp.Pack)
}

func TestTieBreak_TheFirstRouteOfOnePackWinsATie(t *testing.T) {
	t.Parallel()
	one := `{"name":"one","hosts":["first.example.test"],"routes":[
	  {"method":"GET","path":"/v1/thing","body":{"pick":"first"}},
	  {"method":"GET","path":"/v1/thing","body":{"pick":"second"}}]}`

	resp := answerWith(t, engineOf(t, one),
		mockpack.Request{Host: "first.example.test", Method: "GET", Path: "/v1/thing"})
	require.Equal(t, "first", decode(t, resp.Body)["pick"])
}

func TestTieBreak_SpecificityStillBeatsPackOrder(t *testing.T) {
	t.Parallel()
	// The later pack only wins a tie. A literal path in an earlier pack beats a
	// placeholder path in a later one, so a manifest cannot shadow a precise
	// shipped route by declaring a vaguer one.
	literal := `{"name":"literal","hosts":["spec.example.test"],
	  "routes":[{"method":"GET","path":"/v1/customers/deleted","body":{"from":"literal"}}]}`
	vague := `{"name":"vague","hosts":["spec.example.test"],
	  "routes":[{"method":"GET","path":"/v1/customers/{id}","body":{"from":"vague"}}]}`

	resp := answerWith(t, engineOf(t, literal, vague),
		mockpack.Request{Host: "spec.example.test", Method: "GET", Path: "/v1/customers/deleted"})
	require.Equal(t, "literal", decode(t, resp.Body)["from"])
}

// --- Alias tests ---

func TestAlias_PrimaryPathAndAliasBothMatchCapturesFromMatchedPath(t *testing.T) {
	t.Parallel()
	// One route with an alias: primary is /v1/chat/completions, alias is
	// /openai/deployments/{deployment}/chat/completions. The alias captures
	// {deployment} which should be available in the response body.
	e := engineOf(t, `{
	  "name": "chat", "hosts": ["api.openai.com"],
	  "routes": [{
	    "method": "POST",
	    "path": "/v1/chat/completions",
	    "aliases": ["/openai/deployments/{deployment}/chat/completions"],
	    "body": {"id": "{id:chatcmpl-}", "deployment": "{deployment}", "model": "{request.model}"}
	  }]
	}`)

	// Request to primary path - no deployment capture
	resp1 := answerWith(t, e, mockpack.Request{
		Host: "api.openai.com", Method: "POST", Path: "/v1/chat/completions",
		Body: []byte(`{"model":"gpt-4"}`),
	})
	obj1 := decode(t, resp1.Body)
	require.Equal(t, "gpt-4", obj1["model"])
	require.NotContains(t, fmt.Sprint(obj1["deployment"]), "deployment") // empty string

	// Request to alias path - deployment captured
	resp2 := answerWith(t, e, mockpack.Request{
		Host: "api.openai.com", Method: "POST", Path: "/openai/deployments/my-deployment/chat/completions",
		Body: []byte(`{"model":"gpt-4"}`),
	})
	obj2 := decode(t, resp2.Body)
	require.Equal(t, "gpt-4", obj2["model"])
	require.Equal(t, "my-deployment", obj2["deployment"], "alias capture {deployment} must be available")
}

func TestAlias_SpecificityPrefersLiteralOverAliasPlaceholder(t *testing.T) {
	t.Parallel()
	// A route reached through an alias with a placeholder must lose to a route
	// whose own path is the literal the request names.
	e := engineOf(t, `{
	  "name": "chat", "hosts": ["api.openai.com"],
	  "routes": [
	    {"method": "POST", "path": "/v1/a", "aliases": ["/v1/b/{x}"], "body": {"via": "alias-placeholder"}},
	    {"method": "POST", "path": "/v1/b/literal", "body": {"via": "literal"}}
	  ]
	}`)

	resp := answerWith(t, e, mockpack.Request{
		Host: "api.openai.com", Method: "POST", Path: "/v1/b/literal",
		Body: []byte(`{}`),
	})
	require.Equal(t, "literal", decode(t, resp.Body)["via"], "literal path beats alias with placeholder")
}

func TestAlias_AliasCaptureAvailableInResponse(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "azure", "hosts": ["api.openai.com"],
	  "routes": [{
	    "method": "POST",
	    "path": "/v1/chat/completions",
	    "aliases": ["/openai/deployments/{deployment}/chat/completions"],
	    "body": {"id": "{id:chatcmpl-}", "deployment": "{deployment}", "model": "{request.model}"}
	  }]
	}`)

	resp := answerWith(t, e, mockpack.Request{
		Host: "api.openai.com", Method: "POST", Path: "/openai/deployments/gpt-4-deploy/chat/completions",
		Body: []byte(`{"model":"gpt-4"}`),
	})
	obj := decode(t, resp.Body)
	require.Equal(t, "gpt-4-deploy", obj["deployment"])
	require.Contains(t, obj["id"].(string), "chatcmpl-")
}
