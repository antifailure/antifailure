package telemetry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestAnExportEndpointThatDoesNotParseIsRefusedWithoutItsCredential(t *testing.T) {
	_, err := newOTLPJSONExporter("https://otel:Ot2Pass@collector.example.test:43x8/v1/traces", nil, nil)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "Ot2Pass")
	require.Contains(t, err.Error(), "invalid port", "the refusal no longer says what is wrong")
}

// noCollector answers every export itself, so nothing here reaches a network.
type noCollector func(*http.Request) (*http.Response, error)

func (n noCollector) RoundTrip(req *http.Request) (*http.Response, error) { return n(req) }

// The constructor above keeps a credential out of its own refusal, and then
// every failed export quoted the endpoint whole: the user, the password and
// the query, any of which can hold a collector's key. The SDK hands an export
// error to a handler that prints it, so a collector that was down wrote its
// own credential into the build log.
//
// The exporter is called directly rather than through a tracer provider. The
// provider's batcher exports on a timer of its own, and a test that raced it
// would be asserting on whichever of the two got to the batch first.
func TestAFailedExportDoesNotQuoteTheCredentialInItsEndpoint(t *testing.T) {
	const endpoint = "https://otel:Ot3Pass@collector.example.test/v1/traces?api_key=Ot3Query"
	errDown := errors.New("connection refused")
	spans := tracetest.SpanStubs{{Name: "af up"}}.Snapshots()

	t.Run("nobody answers", func(t *testing.T) {
		exp, err := newOTLPJSONExporter(endpoint, nil, &http.Client{
			Transport: noCollector(func(*http.Request) (*http.Response, error) { return nil, errDown }),
		})
		require.NoError(t, err)

		err = exp.ExportSpans(context.Background(), spans)
		// The whole sentence: the collector is still named, the reason is
		// still given, and the transport did not put the address back in
		// between them with only the password masked.
		require.EqualError(t, err,
			"telemetry: export to https://***@collector.example.test/v1/traces?***: connection refused")
		require.ErrorIs(t, err, errDown, "the reason was lost with the address")
	})

	t.Run("the collector refuses", func(t *testing.T) {
		exp, err := newOTLPJSONExporter(endpoint, nil, &http.Client{
			Transport: noCollector(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable",
					Body: io.NopCloser(strings.NewReader(`{}`)), Request: req,
				}, nil
			}),
		})
		require.NoError(t, err)

		err = exp.ExportSpans(context.Background(), spans)
		require.EqualError(t, err,
			"telemetry: https://***@collector.example.test/v1/traces?*** answered 503 Service Unavailable")
	})
}

// An endpoint with nothing to hide is named exactly as it was given.
func TestAnEndpointWithNoCredentialIsStillNamedWhole(t *testing.T) {
	exp, err := newOTLPJSONExporter("http://localhost:4318/v1/traces", nil, &http.Client{
		Transport: noCollector(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		}),
	})
	require.NoError(t, err)

	err = exp.ExportSpans(context.Background(), tracetest.SpanStubs{{Name: "af up"}}.Snapshots())
	require.EqualError(t, err, "telemetry: export to http://localhost:4318/v1/traces: connection refused")
}
