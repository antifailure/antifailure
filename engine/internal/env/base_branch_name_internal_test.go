package env

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Git takes a local branch called origin/main before the main branch of the
// remote, as it does a tag. Nobody has to push one: the branch of a pull request
// can bear that name, and a job that checks it out by name has it.
func TestABranchNamedLikeTheBaseIsNotTheBase(t *testing.T) {
	both := func(c checkout) {
		c.git("update-ref", "refs/heads/origin/main", "HEAD")
		c.git("update-ref", "refs/heads/origin/HEAD", "HEAD")
	}
	for name, tc := range map[string]struct {
		target string
		do     func(checkout)
	}{
		"a branch, and the job names its target":   {"main", both},
		"a branch, and no target is named":         {"", both},
		"a branch beside a tag":                    {"main", func(c checkout) { both(c); c.git("tag", "origin/main"); c.git("tag", "origin/HEAD") }},
		"the branch that the pull request is from": {"main", func(c checkout) { c.git("checkout", "-qb", "origin/main") }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := pullRequest(t)
			c.env["GITHUB_BASE_REF"] = tc.target
			c.write("server/app.py", "three\n")
			c.write("package.json", `{"dependencies":{"left-pad":"1.0.0"}}`)
			c.commit()
			want := gitOutput(c.root, "rev-parse", "refs/remotes/origin/main")
			require.NotEmpty(t, want)
			require.NotEqual(t, want, gitOutput(c.root, "rev-parse", "HEAD"))
			tc.do(c)
			o := c.orchestrator()
			opts := ChangeOptions{Getenv: o.getenv}

			// One test each, or the first that is fooled hides the others.
			t.Run("the code review", func(t *testing.T) {
				files, err := o.CodeFiles(context.Background(), opts)
				require.NoError(t, err)
				require.Len(t, files, 1)
			})
			t.Run("the dependency check", func(t *testing.T) {
				files, err := o.DependencyFiles(context.Background(), opts)
				require.NoError(t, err)
				require.Len(t, files, 1)
			})
			t.Run("the copy of the base", func(t *testing.T) {
				got, how, err := resolveBaseline(c.root, schema.BaselineMergeBase, "")
				require.NoError(t, err)
				require.Equal(t, want, got)
				require.NotContains(t, how, "refs/")
			})
			t.Run("the previous release", func(t *testing.T) {
				got, how, err := o.previousCommit("")
				require.NoError(t, err)
				require.Equal(t, want, got)
				require.NotContains(t, how, "refs/")
			})
			t.Run("which migrations are new", func(t *testing.T) {
				require.Equal(t, want, o.previousRef(""))
			})
			t.Run("which pages are opened", func(t *testing.T) {
				got := o.extentOfChange(context.Background())
				require.False(t, got.same)
				require.Equal(t, []string{"server/app.py"}, got.files)
			})
		})
	}
}
