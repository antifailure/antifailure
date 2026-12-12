package mockpack_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/mockpack"
)

// aliasPack has one route whose alias defines {deployment}. The primary path
// does not, so the same route answers two ways depending on which path matched.
const aliasPack = `{
  "name": "aliased", "hosts": ["alias.example.test"],
  "routes": [{
    "method": "POST",
    "path": "/v1/things",
    "aliases": ["/openai/deployments/{deployment}/things"],
    "headers": {"X-Deployment": "{deployment}"},
    "body": {"deployment": "{deployment}", "literal": "{notacapture}"}
  }, {
    "method": "POST",
    "path": "/v1/text",
    "aliases": ["/openai/deployments/{deployment}/text"],
    "text": "deployment={deployment} literal={notacapture}"
  }]
}`

func aliasAnswer(t *testing.T, e *mockpack.Engine, path string) mockpack.Response {
	t.Helper()
	return answerWith(t, e, mockpack.Request{
		Host: "alias.example.test", Method: "POST", Path: path, Body: []byte(`{}`),
	})
}

func TestAliasCapture_MatchedThroughTheAliasFillsThePlaceholder(t *testing.T) {
	t.Parallel()
	e := engineOf(t, aliasPack)
	resp := aliasAnswer(t, e, "/openai/deployments/dep-1/things")
	got := decodeAnswer(t, resp.Body)
	require.Equal(t, "dep-1", got["deployment"])
	require.Equal(t, "dep-1", resp.Headers["X-Deployment"])
}

func TestAliasCapture_MatchedThroughThePrimaryPathBlanksThePlaceholder(t *testing.T) {
	t.Parallel()
	e := engineOf(t, aliasPack)
	resp := aliasAnswer(t, e, "/v1/things")
	got := decodeAnswer(t, resp.Body)
	require.Equal(t, "", got["deployment"], "an alias-only capture is blank, never a brace")
	require.Equal(t, "", resp.Headers["X-Deployment"], "the same for a header value")
	require.NotContains(t, string(resp.Body), "{deployment}")
}

func TestAliasCapture_ATextRouteIsFilledOrBlankedTheSameWay(t *testing.T) {
	t.Parallel()
	e := engineOf(t, aliasPack)

	viaAlias := aliasAnswer(t, e, "/openai/deployments/dep-2/text")
	require.Equal(t, "deployment=dep-2 literal={notacapture}", string(viaAlias.Body))

	viaPrimary := aliasAnswer(t, e, "/v1/text")
	require.Equal(t, "deployment= literal={notacapture}", string(viaPrimary.Body),
		"a brace that is not a capture name of the route stays as the pack wrote it")
	require.NotContains(t, string(viaPrimary.Body), "{deployment}")
}
