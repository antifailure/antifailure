package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// decisionDoc and outcomeOf are unexported, so these tests live in the package
// they test. They cover the upload fields a discarded mock route records: the
// script-readable key and the outcome text a person reads in af net log.

func TestDecisionDoc_CarriesAnUploadsSizeAndType(t *testing.T) {
	t.Parallel()
	d := local.Decision{
		Event: "decision", Method: "POST", Host: "upload.example.test", TLS: true,
		Path: "/v1/files", Mode: "mock", Allowed: true, Status: 201, Bytes: 40,
		Pack: "uploads", Fixture: "POST /v1/files",
		RequestBytes: 3 << 20, RequestType: "video/mp4",
	}

	doc := decisionDoc(d)
	require.Equal(t, int64(3<<20), doc.RequestBytes)
	require.Equal(t, "video/mp4", doc.RequestType)

	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"request_bytes":3145728`)
	require.Contains(t, string(raw), `"request_type":"video/mp4"`)
}

func TestDecisionDoc_OmitsTheUploadKeysWhenNothingWasDiscarded(t *testing.T) {
	t.Parallel()
	// Every other request answers zero bytes, and a key on every line that
	// says so would make "an upload" and "a request with no body" the same
	// document.
	raw, err := json.Marshal(decisionDoc(local.Decision{Method: "GET", Host: "api.example.test", Mode: "mock"}))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "request_bytes")
	require.NotContains(t, string(raw), "request_type")
}

func TestOutcomeOf_NamesADiscardedUpload(t *testing.T) {
	t.Parallel()
	d := local.Decision{
		Status: 201, Bytes: 40, Pack: "uploads", Fixture: "POST /v1/files",
		RequestBytes: 52 << 20, RequestType: "video/mp4",
	}
	got := outcomeOf(d)
	require.Contains(t, got, "received "+humanBytes(uint64(52<<20))+" video/mp4, discarded",
		"the outcome must say what arrived and that it was not kept, got %q", got)
	require.True(t, strings.HasPrefix(got, "201, "), "the status still leads, got %q", got)
}

func TestOutcomeOf_LeavesAnOrdinaryMockOutcomeAlone(t *testing.T) {
	t.Parallel()
	// The outcome for a request nothing was discarded from must not change.
	got := outcomeOf(local.Decision{Status: 200, Bytes: 12, Pack: "uploads", Fixture: "GET /v1/files"})
	require.Equal(t, "200, "+humanBytes(12)+", from uploads/GET /v1/files", got)
	require.NotContains(t, got, "discarded")
}

func TestOutcomeOf_AnUploadWithoutAContentTypeSaysSoAndNoMore(t *testing.T) {
	t.Parallel()
	got := outcomeOf(local.Decision{Status: 201, RequestBytes: 900})
	require.Equal(t, "201, received "+humanBytes(900)+", discarded", got)
}
