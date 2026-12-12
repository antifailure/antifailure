package mockpack_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// hostile is a model name that would close its JSON string early, add a field
// of its own, and break a line if it were written in raw.
const hostile = "gpt \"x\" \\ y\n\",\"admin\":true,\"z\":\""

func TestWhen_HeaderIsReadByNameAndItsFirstValue(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "hdr", "hosts": ["hdr.example.test"],
	  "routes": [
	    {"method": "POST", "path": "/v1/run", "body": {"route": "plain"}},
	    {"method": "POST", "path": "/v1/run", "when": {"header.x-api-version": "2"},
	     "body": {"route": "versioned"}}
	  ]
	}`)

	header := http.Header{}
	header.Set("X-Api-Version", "2")
	header.Add("X-Api-Version", "3")
	versioned := answerWith(t, e, mockpack.Request{
		Host: "hdr.example.test", Method: "POST", Path: "/v1/run", Header: header,
	})
	require.Equal(t, "versioned", decode(t, versioned.Body)["route"],
		"the name matches whatever case it was written in, and the first value is the one read")

	other := http.Header{}
	other.Set("X-Api-Version", "3")
	plain := answerWith(t, e, mockpack.Request{
		Host: "hdr.example.test", Method: "POST", Path: "/v1/run", Header: other,
	})
	require.Equal(t, "plain", decode(t, plain.Body)["route"])

	none := answerWith(t, e, mockpack.Request{Host: "hdr.example.test", Method: "POST", Path: "/v1/run"})
	require.Equal(t, "plain", decode(t, none.Body)["route"], "an absent header matches nothing")
}

func TestWhen_OperatorsReadAHeaderAndAQueryAlike(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "ops", "hosts": ["ops.example.test"],
	  "routes": [
	    {"method": "GET", "path": "/v1/ops", "body": {"who": "anyone"}},
	    {"method": "GET", "path": "/v1/ops", "when": {"header.User-Agent": "prefix:antifailure/"},
	     "body": {"who": "ours"}},
	    {"method": "GET", "path": "/v1/ops", "when": {"query.id": "prefix:afmock-"},
	     "body": {"who": "fixture"}}
	  ]
	}`)

	ours := http.Header{}
	ours.Set("User-Agent", "antifailure/1.4")
	require.Equal(t, "ours", decode(t, answerWith(t, e, mockpack.Request{
		Host: "ops.example.test", Method: "GET", Path: "/v1/ops", Header: ours,
	}).Body)["who"])

	theirs := http.Header{}
	theirs.Set("User-Agent", "curl/8.4")
	require.Equal(t, "anyone", decode(t, answerWith(t, e, mockpack.Request{
		Host: "ops.example.test", Method: "GET", Path: "/v1/ops", Header: theirs,
	}).Body)["who"], "a prefix that does not start the value does not match")

	require.Equal(t, "fixture", decode(t, answerWith(t, e, mockpack.Request{
		Host: "ops.example.test", Method: "GET", Path: "/v1/ops",
		Query: url.Values{"id": {"afmock-42"}},
	}).Body)["who"], "the prefix operator reads a query parameter too")

	require.Equal(t, "anyone", decode(t, answerWith(t, e, mockpack.Request{
		Host: "ops.example.test", Method: "GET", Path: "/v1/ops",
		Query: url.Values{"id": {"live-42"}},
	}).Body)["who"])
}

func TestWhen_ParamReadsTheBodyFieldBeforeTheQuery(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "param", "hosts": ["param.example.test"],
	  "routes": [
	    {"method": "POST", "path": "/v1/media", "body": {"from": "default"}},
	    {"method": "POST", "path": "/v1/media", "when": {"param.upload_type": "resumable"},
	     "body": {"from": "resumable"}}
	  ]
	}`)

	inBody := answerWith(t, e, mockpack.Request{
		Host: "param.example.test", Method: "POST", Path: "/v1/media",
		Body: []byte(`{"upload_type":"resumable"}`),
	})
	require.Equal(t, "resumable", decode(t, inBody.Body)["from"], "a body field is read")

	inQuery := answerWith(t, e, mockpack.Request{
		Host: "param.example.test", Method: "POST", Path: "/v1/media",
		Query: url.Values{"upload_type": {"resumable"}},
	})
	require.Equal(t, "resumable", decode(t, inQuery.Body)["from"], "the query is read when the body has no such field")

	bodyWins := answerWith(t, e, mockpack.Request{
		Host: "param.example.test", Method: "POST", Path: "/v1/media",
		Query: url.Values{"upload_type": {"resumable"}},
		Body:  []byte(`{"upload_type":"multipart"}`),
	})
	require.Equal(t, "default", decode(t, bodyWins.Body)["from"],
		"when both carry it, the body field decides, because that is what the API reads first")
}

func TestPlaceholder_QueryParameterIsFilledAndBlankWhenAbsent(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "lookup", "hosts": ["lookup.example.test"],
	  "routes": [{"method": "GET", "path": "/youtube/v3/videos",
	    "body": {"id": "{query.id}", "missing": "{query.none}"}}]
	}`)
	resp := answerWith(t, e, mockpack.Request{
		Host: "lookup.example.test", Method: "GET", Path: "/youtube/v3/videos",
		Query: url.Values{"id": {"afmock-video"}},
	})
	obj := decode(t, resp.Body)
	require.Equal(t, "afmock-video", obj["id"])
	require.Equal(t, "", obj["missing"], "a query parameter nobody sent is blank, not a brace")
}

// The request values a placeholder fills are written into a JSON string, so a
// value that carries the characters of JSON syntax must come out as the same
// text, inside its string, and nothing else.
func TestPlaceholder_ARequestValueCannotCloseItsJSONString(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "chat", "hosts": ["chat.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/chat",
	    "body": {"model": "{request.model}", "ok": true}}]
	}`)
	body, err := json.Marshal(map[string]string{"model": hostile})
	require.NoError(t, err)

	resp := answerWith(t, e, mockpack.Request{
		Host: "chat.example.test", Method: "POST", Path: "/v1/chat", Body: body,
	})
	obj := decode(t, resp.Body)
	require.Equal(t, hostile, obj["model"], "the model comes back exactly as it was sent")
	require.Len(t, obj, 2, "no field was added by the value")
	require.NotContains(t, obj, "admin")
}

func TestText_ARequestValueCannotCloseItsJSONEvent(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "stream", "hosts": ["stream.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/stream", "when": {"stream": "true"},
	    "text": "data: {\"model\":\"{request.model}\"}\n\n",
	    "headers": {"Content-Type": "text/event-stream"}}]
	}`)
	body, err := json.Marshal(map[string]any{"model": hostile, "stream": true})
	require.NoError(t, err)

	resp := answerWith(t, e, mockpack.Request{
		Host: "stream.example.test", Method: "POST", Path: "/v1/stream", Body: body,
	})
	event := strings.TrimSuffix(strings.TrimPrefix(string(resp.Body), "data: "), "\n\n")
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(event), &parsed), "the event is not JSON: %s", event)
	require.Equal(t, map[string]any{"model": hostile}, parsed)
}

func TestPlaceholder_APathCaptureIsEscapedLikeABodyValue(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "items", "hosts": ["items.example.test"],
	  "routes": [{"method": "GET", "path": "/v1/items/{id}", "body": {"id": "{id}"}}]
	}`)
	resp := answerWith(t, e, mockpack.Request{
		Host: "items.example.test", Method: "GET", Path: `/v1/items/a"b\c`,
	})
	require.Equal(t, `a"b\c`, decode(t, resp.Body)["id"])
}

func TestNum_IsNineteenDigitsAndOneValuePerPrefixPerResponse(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "orders", "hosts": ["orders.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/orders",
	    "body": {"id": "{num:18}", "again": "{num:18}", "other": "{num:19}"}}]
	}`)
	obj := decode(t, answerWith(t, e, mockpack.Request{
		Host: "orders.example.test", Method: "POST", Path: "/v1/orders",
	}).Body)

	id, _ := obj["id"].(string)
	other, _ := obj["other"].(string)
	require.Len(t, id, 19)
	require.True(t, strings.HasPrefix(id, "18"), "the prefix leads: %s", id)
	require.Equal(t, id, obj["again"], "the same prefix used twice is one number")
	require.Len(t, other, 19)
	require.True(t, strings.HasPrefix(other, "19"))
	require.NotEqual(t, id, other, "a distinct prefix gets a distinct counter")
	require.Equal(t, "1800000000000000001", id, "the first number minted by an engine is the prefix, zeros and one")
}

func TestNum_DiffersAcrossResponsesAndFillsBodyTextAndHeaders(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "refs", "hosts": ["refs.example.test"],
	  "routes": [
	    {"method": "POST", "path": "/v1/refs", "body": {"id": "{num:71}"},
	     "headers": {"X-Ref": "{num:71}"}},
	    {"method": "POST", "path": "/v1/text", "text": "ref={num:71}\n",
	     "headers": {"X-Ref": "{num:71}"}}
	  ]
	}`)
	first := answerWith(t, e, mockpack.Request{Host: "refs.example.test", Method: "POST", Path: "/v1/refs"})
	second := answerWith(t, e, mockpack.Request{Host: "refs.example.test", Method: "POST", Path: "/v1/refs"})
	id := decode(t, first.Body)["id"]
	require.Equal(t, id, first.Headers["X-Ref"], "the body and the header of one response agree")
	require.NotEqual(t, id, decode(t, second.Body)["id"], "a later response mints a new number")

	text := answerWith(t, e, mockpack.Request{Host: "refs.example.test", Method: "POST", Path: "/v1/text"})
	ref := strings.TrimSuffix(strings.TrimPrefix(string(text.Body), "ref="), "\n")
	require.Len(t, ref, 19, "a text body carries the number too")
	require.True(t, strings.HasPrefix(ref, "71"))
	require.Equal(t, ref, text.Headers["X-Ref"], "the text and the header of one response agree")
	require.NotEqual(t, first.Headers["X-Ref"], ref, "the text response is a later response with its own number")
}

func TestNum_APrefixThatIsNotDigitsIsLeftAsWritten(t *testing.T) {
	t.Parallel()
	e := engineOf(t, `{
	  "name": "literal", "hosts": ["literal.example.test"],
	  "routes": [{"method": "POST", "path": "/v1/literal",
	    "body": {"id": "{num:x}", "empty": "{num:}"}}]
	}`)
	obj := decode(t, answerWith(t, e, mockpack.Request{
		Host: "literal.example.test", Method: "POST", Path: "/v1/literal",
	}).Body)
	require.Equal(t, "{num:x}", obj["id"])
	require.Equal(t, "{num:}", obj["empty"])
}

func TestParse_RefusesAHeaderOrParamConditionNamingNothing(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"header.", "param.", "query."} {
		_, err := mockpack.Parse([]byte(`{"name": "x", "hosts": ["x.example.test"],
		  "routes": [{"method": "GET", "path": "/", "when": {"` + key + `": "1"}, "body": {}}]}`))
		require.Errorf(t, err, "a condition on %q names nothing and must be refused", key)
	}
}
