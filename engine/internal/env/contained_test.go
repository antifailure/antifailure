package env

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// A contained check sees what git tracks and nothing else: not .git, where the
// checkout step keeps its token, not a credentials file a sign in step left
// behind, and not what a link points at outside the checkout.
func TestCheckout_LeavesCredentialsBehind(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(name, body string, mode os.FileMode) {
		p := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), mode))
	}
	git("init", "-q")
	write("app/main.py", "print(1)", 0o644)
	write("run.sh", "#!/bin/sh", 0o755)
	write("gone.py", "", 0o644)
	write("dir/inside.py", "", 0o644)
	write(".gitignore", ".env\n", 0o644)
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(root, "link")))
	git("add", "-A")
	require.NoError(t, os.Remove(filepath.Join(root, "gone.py")))
	// A tracked directory replaced with a link to somewhere else.
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "inside.py"), []byte("secret"), 0o644))
	require.NoError(t, os.RemoveAll(filepath.Join(root, "dir")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "dir")))
	write("gha-creds-1.json", "secret", 0o644)
	write(".env", "secret", 0o644)

	read := func(ci bool) map[string]string {
		files, _, err := checkoutFiles(t.Context(), root, ci)
		require.NoError(t, err)
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		require.NoError(t, writeCheckout(w, root, files, time.Now()))
		require.NoError(t, w.Close())
		got := map[string]string{}
		for r := tar.NewReader(&b); ; {
			h, err := r.Next()
			if errors.Is(err, io.EOF) {
				return got
			}
			require.NoError(t, err)
			require.Equal(t, 1000, h.Uid, h.Name)
			body, err := io.ReadAll(r)
			require.NoError(t, err)
			require.NotContains(t, string(body), "secret", h.Name)
			if h.Typeflag != tar.TypeDir {
				got[h.Name] = string(body) + h.Linkname
				if h.Name == "work/src/run.sh" {
					require.EqualValues(t, 0o755, h.Mode)
				}
			}
		}
	}
	require.Equal(t, map[string]string{
		"work/src/app/main.py": "print(1)", "work/src/run.sh": "#!/bin/sh", "work/src/.gitignore": ".env\n", "work/src/link": "/etc/passwd",
	}, read(true))
}

// On a person's own machine a test they have just written runs too.
func TestCheckout_ANewFileRunsOutsideCI(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", root, "init", "-q").Run())
	require.NoError(t, os.WriteFile(filepath.Join(root, "new_test.py"), nil, 0o644))
	files, _, err := checkoutFiles(t.Context(), root, false)
	require.NoError(t, err)
	require.Equal(t, []string{"new_test.py"}, files)
	files, _, err = checkoutFiles(t.Context(), root, true)
	require.NoError(t, err)
	require.Empty(t, files)
}

func TestCheckoutPrivateFiles(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, exec.Command("git", "-C", root, "init", "-q").Run())
	require.NoError(t, os.Mkdir(filepath.Join(root, ".antifailure"), 0o700))
	for _, name := range []string{".antifailure/state.db", ".env.production", ".npmrc", "gha-creds-123.json", "test.py"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), nil, 0o600))
	}
	require.NoError(t, exec.Command("git", "-C", root, "add", ".env.production", "test.py").Run())
	for _, ci := range []bool{false, true} {
		files, _, err := checkoutFiles(t.Context(), root, ci)
		require.NoError(t, err)
		require.Equal(t, []string{"test.py"}, files)
	}
}

func TestAfterHandoffSurvivesStderrFirst(t *testing.T) {
	for name, c := range map[string]struct {
		raw, output string
		started     bool
	}{
		"the line comes first":  {check.Handoff + "ok\n", "ok\n", true},
		"stderr comes first":    {"warning\n" + check.Handoff + "ok\n", "warning\nok\n", true},
		"nothing else":          {check.Handoff, "", true},
		"the shell refused":     {"af-start: no such file\n", "af-start: no such file\n", false},
		"only one line is ours": {check.Handoff + check.Handoff, check.Handoff, true},
	} {
		t.Run(name, func(t *testing.T) {
			output, started := afterHandoff(c.raw)
			require.Equal(t, c.output, output)
			require.Equal(t, c.started, started)
		})
	}
}
