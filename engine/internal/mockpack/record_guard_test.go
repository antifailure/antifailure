package mockpack

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestBuildPack_ScanPackStopsAPackThatTheSanitizerLetLeak replaces the sanitizer
// with one that removes nothing, so a credential reaches the pack unchanged. The
// scan inside BuildPack must then refuse the pack, and name the field path only.
// It is not parallel, because it replaces a package variable.
func TestBuildPack_ScanPackStopsAPackThatTheSanitizerLetLeak(t *testing.T) {
	saved := sanitizeAnswer
	sanitizeAnswer = func(_ string, body []byte) ([]byte, Redactions) { return body, Redactions{} }
	t.Cleanup(func() { sanitizeAnswer = saved })

	const sentinel = "SECRET-GUARD-FAKE-0025"
	pack, _, err := BuildPack("api.example.test", []Recording{{
		Method: "GET", Path: "/v1/records", Status: 200, ContentType: "application/json",
		Body: []byte(`{"access_token":"` + sentinel + `"}`),
	}})
	require.Error(t, err)
	require.NotContains(t, err.Error(), sentinel)
	require.Contains(t, err.Error(), "/routes/0/body/access_token")
	require.Empty(t, pack.Routes, "no pack is returned when the scan finds a value")
}
