package hostshell_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/hostshell"
)

// The command a manifest writes is shell: a variable, a pipe and a redirect
// into a path relative to where it runs. All three have to mean what they mean
// in sh, on every platform, or a seed that works on a Mac writes nowhere on
// Windows.
func TestAManifestCommandRunsAsShell(t *testing.T) {
	dir := t.TempDir()
	cmd, err := hostshell.Command(context.Background(),
		`printf '%s' "$AF_TEST_VALUE" | tr a-z A-Z > out/seeded.txt`)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "out"), 0o755))
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AF_TEST_VALUE=seeded")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)

	got, err := os.ReadFile(filepath.Join(dir, "out", "seeded.txt"))
	require.NoError(t, err)
	require.Equal(t, "SEEDED", string(got))
}

func TestImageCommand(t *testing.T) {
	for line, want := range map[string][]string{
		" /usr/bin/reader\t-migrate ": {"/usr/bin/reader", "-migrate"},
		"reader -port=8080":           {"reader", "-port=8080"},
		"./create db":                 {"./create", "db"},
		"reader cd":                   {"reader", "cd"},
		"/bin/echo a\u00a0b":          {"/bin/echo", "a\u00a0b"},
	} {
		require.Equal(t, want, hostshell.ImageCommand(line), line)
	}
	for _, line := range []string{
		"cd", "exec", "export X", ":", "true", "test -f x", "command -v reader", "wait", "if", "read X",
		"X=1 reader", "reader 'two words'", "reader \"x\"", "reader a\\ b", "reader $DB", "reader *",
		"reader a?", "reader a[12]", "reader ~", "reader | tee log", "reader >log", "reader <file",
		"reader && run", "reader; run", "reader # note", "reader\nrun", "reader $(pwd)", "reader `pwd`",
	} {
		require.Equal(t, []string{"/bin/sh", "-c", line}, hostshell.ImageCommand(line), line)
	}
}

func TestSeedUsesThePathOfTheCopy(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "tools")
	require.NoError(t, os.Mkdir(dir, 0o755))
	program, err := os.Executable()
	require.NoError(t, err)
	name := filepath.Base(program)
	target := filepath.Join(dir, name)
	raw, err := os.ReadFile(program)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(target, raw, 0o700))
	t.Setenv("PATH", "")
	cmd, err := hostshell.CommandIn(t.Context(), name+" -test.run=NoSuchTest", root, []string{"PATH=tools"})
	require.NoError(t, err)
	require.Equal(t, target, cmd.Path)
	require.Equal(t, []string{name, "-test.run=NoSuchTest"}, cmd.Args)
}
