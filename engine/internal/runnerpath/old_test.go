package runnerpath

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// release is an installed af with the runner source that came with it.
func release(t *testing.T) (bin, shipped string) {
	t.Helper()
	prefix := t.TempDir()
	bin = filepath.Join(prefix, "bin", "af")
	write(t, bin, "af")
	return bin, source(t, filepath.Join(prefix, "share", "antifailure", "runner"))
}

func runs(t *testing.T, bin string) {
	t.Helper()
	before := executable
	executable = func() (string, error) { return bin, nil }
	t.Cleanup(func() { executable = before })
}

func homeCopy(t *testing.T) string {
	t.Helper()
	useHome(t)
	home, err := Home()
	if err != nil {
		t.Fatal(err)
	}
	return installed(t, home)
}

func TestOldComparesTheInstalledCopyWithTheOneThatCame(t *testing.T) {
	const other, unreadable = "is from another version", "could not be compared"
	for _, c := range []struct {
		name string
		// change gets the installed copy and the shipped source.
		change func(t *testing.T, home, shipped string)
		want   string
	}{
		{"the same files", func(*testing.T, string, string) {}, ""},
		{"a changed source file", func(t *testing.T, home, _ string) { write(t, filepath.Join(home, "src", "main.ts"), "// old\n") }, other},
		{"a source file that is new", func(t *testing.T, _, shipped string) { write(t, filepath.Join(shipped, "src", "a", "new.ts"), "") }, other},
		{"other dependencies", func(t *testing.T, home, _ string) { write(t, filepath.Join(home, "package.json"), manifest+" ") }, other},
		{"other pins", func(t *testing.T, home, _ string) { write(t, filepath.Join(home, "package-lock.json"), "{}") }, other},
		{"another node setting", func(t *testing.T, _, shipped string) { write(t, filepath.Join(shipped, "tsconfig.json"), "{}") }, other},
		// What an earlier version or a checkout left there is not run.
		{"files that did not ship", func(t *testing.T, home, _ string) {
			write(t, filepath.Join(home, "src", "gone.ts"), "x")
			write(t, filepath.Join(home, "test", "a.test.ts"), "x")
			write(t, filepath.Join(home, "scripts", "a.ts"), "x")
		}, ""},
		{"another README", func(t *testing.T, _, shipped string) { write(t, filepath.Join(shipped, "README.md"), "x") }, ""},
		{"a file that cannot be read", func(t *testing.T, home, _ string) {
			name := filepath.Join(home, "package-lock.json")
			if err := os.Remove(name); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(name, 0o755); err != nil {
				t.Fatal(err)
			}
		}, unreadable},
		{"an install that did not finish", func(t *testing.T, home, _ string) {
			if _, err := BeginInstall(home); err != nil {
				t.Fatal(err)
			}
		}, "did not finish"},
		{"an install that finished", func(t *testing.T, home, _ string) {
			done, err := BeginInstall(home)
			if err != nil {
				t.Fatal(err)
			}
			// The second is the end of another install at the same time.
			for range 2 {
				if err := done(); err != nil {
					t.Fatal(err)
				}
			}
		}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := homeCopy(t)
			bin, shipped := release(t)
			runs(t, bin)
			c.change(t, home, shipped)
			chosen := Choose(t.TempDir()).Runner
			if chosen.Dir != home {
				t.Fatalf("a run uses %q and not the installed copy", chosen.Dir)
			}
			got, note := chosen.Old(), chosen.OldNote()
			if c.want == "" {
				if got != "" || note != "" {
					t.Errorf("got %q and the note %q, want nothing", got, note)
				}
				return
			}
			if !strings.Contains(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
			if !strings.HasPrefix(note, OldNote+". ") || !strings.Contains(note, got) || !strings.Contains(note, "'af runner install'") {
				t.Errorf("the note is %q", note)
			}
			if strings.Contains(note, home) {
				t.Errorf("the note has a path of this machine: %q", note)
			}
		})
	}
}

// Two versions of af on one machine share the copy. Each says what it sees, and
// neither changes anything.
func TestTwoVersionsShareOneCopy(t *testing.T) {
	home := homeCopy(t)
	first, _ := release(t)
	second, shipped := release(t)
	write(t, filepath.Join(shipped, "src", "main.ts"), "// newer\n")
	for range 2 {
		runs(t, first)
		if got := Inspect(home).Old(); got != "" {
			t.Errorf("the version that installed it says %q", got)
		}
		runs(t, second)
		if got := Inspect(home).Old(); got == "" {
			t.Error("the other version says nothing")
		}
	}
}

func TestOldLeavesARunnerThatWasChosenAlone(t *testing.T) {
	homeCopy(t)
	bin, shipped := release(t)
	runs(t, bin)
	repo := gitCheckout(t)
	mine := installed(t, filepath.Join(repo, "runner"))
	write(t, filepath.Join(mine, "src", "main.ts"), "// mine\n")
	chosen := Choose(repo).Runner
	if chosen.Dir != mine || chosen.Old() != "" || chosen.Unknown() {
		t.Errorf("the runner of the checkout is judged: %+v %q", chosen, chosen.Old())
	}
	if s := Inspect(shipped); s.Old() != "" || s.Unknown() {
		t.Error("the source that came with af is judged")
	}
}

func TestShippedIsFoundThroughALinkAndIsNeverTheCopy(t *testing.T) {
	home := homeCopy(t)
	bin, shipped := release(t)
	link := filepath.Join(t.TempDir(), "af")
	if err := os.Symlink(bin, link); err != nil {
		t.Skipf("this system makes no links: %v", err)
	}
	runs(t, link)
	if got := Shipped(); resolvePath(got) != resolvePath(shipped) {
		t.Errorf("through a link the shipped source is %q, want %q", got, shipped)
	}
	// af in ~/.antifailure itself has the copy beside it.
	runs(t, filepath.Join(filepath.Dir(home), "af"))
	if got := Shipped(); got != "" {
		t.Errorf("the copy is compared with itself: %q", got)
	}
	if s := Inspect(home); !s.Unknown() || s.Old() != "" {
		t.Error("with no source to compare with, the answer is not unknown")
	}
	runs(t, bin)
	if Inspect(home).Unknown() {
		t.Error("with a source to compare with, the answer is unknown")
	}
}
