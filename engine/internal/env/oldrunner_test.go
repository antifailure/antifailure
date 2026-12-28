package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/runnerpath"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A run says that it used an old copy of the runner, whatever its tasks said, and
// says nothing about a runner that somebody chose.
func TestARunSaysThatItsRunnerIsOld(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	self, err := os.Executable()
	require.NoError(t, err)
	shipped := filepath.Join(filepath.Dir(self), "runner")
	t.Cleanup(func() { require.NoError(t, os.RemoveAll(shipped)) })
	put := func(dir, body string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "main.ts"), []byte(body), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o600))
	}
	m := &schema.Manifest{
		Name: "old", Services: []schema.Service{{Name: "web", Kind: schema.ServiceWeb}},
		Workflows: []schema.Workflow{{Name: "checkout"}},
		Explore:   &schema.Explore{Enabled: true, Goals: []schema.Goal{{Name: "look", Goal: "look around"}}},
	}
	for _, c := range []struct {
		name, installed string
		named, says     bool
	}{
		{"an old copy", "// old", false, true},
		{"the copy of this af", "// new", false, false},
		{"an old copy that was named", "// old", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, _ := standInRun(t, false, "", m)
			put(filepath.Join(home, ".antifailure", "runner"), c.installed)
			put(shipped, "// new")
			opts := TestOptions{}
			if c.named {
				opts.RunnerPath = filepath.Join(home, ".antifailure", "runner", "src", "main.ts")
			}
			tested, err := o.Test(t.Context(), opts)
			require.NoError(t, err)
			explored, err := o.Explore(t.Context(), ExploreOptions{RunnerPath: opts.RunnerPath})
			require.NoError(t, err)
			for _, notes := range [][]string{tested.Notes, explored.Notes} {
				if c.says {
					require.NotEmpty(t, notes)
					require.True(t, strings.HasPrefix(notes[0], runnerpath.OldNote), notes[0])
				} else {
					require.NotContains(t, strings.Join(notes, "\n"), runnerpath.OldNote)
				}
			}
		})
	}
}
