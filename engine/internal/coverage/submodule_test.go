package coverage

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestWhatIsCopiedMeetsWhatIsAboveAndBelowIt(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		copied, file string
		want         bool
	}{
		{".", "a/b", true},
		{"libs/kit/src", "libs/kit", true},
		{"libs/kit", "libs/kit/src/a.js", true},
		{"libs/*/src", "libs/kit", true},
		{"libs/*/src", "libs/kit/src/a.js", true},
		{"libs/*/src", "libs/kit/test", false},
		{"libs/kit", "libs/kitten", false},
		{"app/[id]/x", "app/[id]", true},
		{"app/a[/x", "app/b", true},
	} {
		require.Equal(t, c.want, meets(c.copied, c.file), "%s and %s", c.copied, c.file)
	}
}

// git reports a changed submodule as one path, the folder it is in.
func TestASubmoduleHoldsTheContextOfABuild(t *testing.T) {
	t.Parallel()
	root := project(t, map[string]string{"repo/web/Dockerfile": "FROM node\nCOPY src ./\n", "repo/web/src/a.js": ""}, nil)
	b := SourcesOf(root, &schema.Manifest{Services: []schema.Service{
		web("api", "api", nil),
		web("site", "", &schema.Build{Context: "repo/web", Dockerfile: "repo/web/Dockerfile"}),
	}})
	in, _ := b.Built("site", "repo")
	require.True(t, in)
	in, sure := b.Built("site", "tools")
	require.False(t, in)
	require.True(t, sure)
}
