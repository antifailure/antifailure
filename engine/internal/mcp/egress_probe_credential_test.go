package mcp

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/policy"
)

// A probe that does not parse is answered with the request echoed back beside
// the complaint, and the echo was the URL exactly as given.
func TestAProbeThatDoesNotParseIsEchoedWithoutItsCredential(t *testing.T) {
	eng, err := policy.New(nil)
	require.NoError(t, err)

	out, fault := runProbes(eng, map[string]any{"probe": []any{
		map[string]any{"method": "GET", "url": "https://me:Mc5Pass@api.example.test:4x3/"},
	}})
	require.Nil(t, fault)
	require.Len(t, out, 1)
	require.NotEmpty(t, out[0].Error, "the probe parsed, so this case tests nothing")
	require.NotContains(t, out[0].Request, "Mc5Pass")
	require.Contains(t, out[0].Request, "api.example.test", "the echo no longer says which request it was")
	require.True(t, strings.HasPrefix(out[0].Request, "GET "), "a method that is one is no longer echoed: %q", out[0].Request)
}

// A URL given in the method field was echoed as the method, upper cased and
// otherwise whole, password and token included.
func TestAProbeWithTheURLInTheMethodFieldIsEchoedWithoutItsCredential(t *testing.T) {
	eng, err := policy.New(nil)
	require.NoError(t, err)

	out, fault := runProbes(eng, map[string]any{"probe": []any{
		map[string]any{"method": "https://me:Mc6Pass@api.example.test/v1?key=Mc7Tok", "url": "GET"},
		map[string]any{"method": "api.example.test?key=Mc7Tok", "url": "GET"},
	}})
	require.Nil(t, fault)
	require.Len(t, out, 2)
	for _, o := range out {
		require.NotEmpty(t, o.Error, "%q was taken for a method", o.Request)
		require.NotContains(t, strings.ToUpper(o.Request), "MC6PASS")
		require.NotContains(t, strings.ToUpper(o.Request), "MC7TOK")
	}
}

// A bare host in the method field passed for a method and was echoed upper
// cased as one.
func TestAProbeWithAHostInTheMethodFieldIsRefused(t *testing.T) {
	eng, err := policy.New(nil)
	require.NoError(t, err)

	out, fault := runProbes(eng, map[string]any{"probe": []any{
		map[string]any{"method": "api.example.test", "url": "GET"},
		map[string]any{"method": "host#part", "url": "GET"},
	}})
	require.Nil(t, fault)
	require.Len(t, out, 2)
	for _, o := range out {
		require.NotEmpty(t, o.Error, "%q was taken for a method", o.Request)
		require.NotContains(t, o.Request, "EXAMPLE")
		require.NotContains(t, o.Request, "HOST#PART")
	}
}
