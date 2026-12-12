package mockpack_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// formPart is one field of a multipart/form-data body. A filename makes it a
// file part, which the engine must never expose as a field.
type formPart struct {
	name, filename, value string
}

// multipartForm builds the body a browser or an SDK sends for a form upload.
func multipartForm(boundary string, parts ...formPart) string {
	var b strings.Builder
	for _, p := range parts {
		fmt.Fprintf(&b, "--%s\r\nContent-Disposition: form-data; name=%q", boundary, p.name)
		if p.filename != "" {
			fmt.Fprintf(&b, "; filename=%q\r\nContent-Type: application/octet-stream", p.filename)
		}
		fmt.Fprintf(&b, "\r\n\r\n%s\r\n", p.value)
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.String()
}

const uploadPack = `{
  "name": "uploads", "hosts": ["uploads.example.test"],
  "routes": [
    {"method": "POST", "path": "/v1/audio", "when": {"response_format": "verbose_json"},
     "body": {"model": "{request.model}", "format": "verbose_json", "leak": "{request.file}"}},
    {"method": "POST", "path": "/v1/audio",
     "body": {"model": "{request.model}", "format": "default", "leak": "{request.file}"}}
  ]
}`

const uploadMarker = "ANTIFAILURE-MARKER-FILE-BYTES-7c1e"

func TestMultipart_FieldsAreReadAndTheFileIsNot(t *testing.T) {
	t.Parallel()
	e := engineOf(t, uploadPack)

	// The file comes first and the fields after it, which is the order that
	// matters: the fields must still be seen once the file has been read past.
	body := multipartForm("afFormBoundary7c1e",
		formPart{name: "file", filename: "speech.wav", value: uploadMarker},
		formPart{name: "model", value: "whisper-afmock"},
		formPart{name: "response_format", value: "verbose_json"},
	)
	resp := answerWith(t, e, mockpack.Request{
		Host: "uploads.example.test", Method: "POST", Path: "/v1/audio", Body: []byte(body),
	})

	got := decodeAnswer(t, resp.Body)
	require.Equal(t, "whisper-afmock", got["model"], "a non-file part is read as a field")
	require.Equal(t, "verbose_json", got["format"], "response_format is read, so the route it selects answers")
	require.Equal(t, "", got["leak"], "a file part is never a field, so a placeholder naming it is blank")
	require.NotContains(t, string(resp.Body), uploadMarker,
		"the bytes of an upload never reach a response")
}

func TestMultipart_ATruncatedBodyKeepsTheFieldsBeforeTheCut(t *testing.T) {
	t.Parallel()
	e := engineOf(t, uploadPack)

	full := multipartForm("afFormBoundary7c1e",
		formPart{name: "model", value: "whisper-afmock"},
		formPart{name: "response_format", value: "verbose_json"},
		formPart{name: "prompt", value: "a sentence that the cut will not finish"},
	)
	// Cut inside the last part, so the two complete fields before it are all
	// the parser can keep.
	cut := full[:strings.Index(full, "a sentence")+len("a sen")]

	resp := answerWith(t, e, mockpack.Request{
		Host: "uploads.example.test", Method: "POST", Path: "/v1/audio", Body: []byte(cut),
	})
	got := decodeAnswer(t, resp.Body)
	require.Equal(t, "whisper-afmock", got["model"])
	require.Equal(t, "verbose_json", got["format"], "the field before the cut still selects its route")
}

// decodeAnswer reads a JSON answer into a map, so an assertion does not depend
// on the whitespace the pack file happens to use.
func decodeAnswer(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var got map[string]any
	require.NoError(t, json.Unmarshal(body, &got), "answer is not JSON: %s", body)
	return got
}
