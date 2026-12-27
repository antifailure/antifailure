package installsh

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// with runs the installer with arguments, piped as curl would and as a saved file.
func (s *session) with(piped bool, args ...string) (string, error) {
	s.t.Helper()
	script := filepath.Join(s.root, "install.sh")
	line := `script=$1; shift; sh "$script" "$@"`
	if piped {
		line = `script=$1; shift; cat "$script" | sh -s -- "$@"`
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c", line, "sh", script}, args...)...)
	cmd.Env = s.environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func assertHomeIsEmpty(t *testing.T, s *session) {
	t.Helper()
	entries, err := os.ReadDir(s.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("nothing was to be installed, and %s was written", e.Name())
	}
}

// The installer once ignored its arguments: --help installed the newest build and
// added a line to the reader's profile.
func TestHelpPrintsTheSettingsAndInstallsNothing(t *testing.T) {
	for _, piped := range []bool{true, false} {
		for _, flag := range []string{"--help", "-h"} {
			s := newSession(t)
			out, err := s.with(piped, flag)
			if err != nil {
				t.Fatalf("%s failed: %v\n%s", flag, err, out)
			}
			for _, name := range []string{"AF_VERSION", "AF_PREFIX", "AF_BIN_DIR", "AF_NO_MODIFY_PATH"} {
				contains(t, out, name)
			}
			contains(t, out, "Nothing was installed.")
			absent(t, out, "Downloading")
			assertHomeIsEmpty(t, s)
		}
	}
}

// An argument that is not known may be a wish, such as --dry-run or a version, that
// the installer would not have followed.
func TestAnArgumentIsRefusedAndInstallsNothing(t *testing.T) {
	for _, arg := range []string{"--dry-run", "1.4.1", ""} {
		s := newSession(t)
		out, err := s.with(true, arg)
		if err == nil {
			t.Fatalf("%q was accepted:\n%s", arg, out)
		}
		contains(t, out, "takes no arguments")
		absent(t, out, "Downloading")
		assertHomeIsEmpty(t, s)
	}

	s := newSession(t)
	if out, err := s.with(true); err != nil {
		t.Fatalf("no arguments is the normal install: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(s.binDir(), "af")); err != nil {
		t.Fatal("the control installed nothing, so an empty home proves nothing above")
	}
}
