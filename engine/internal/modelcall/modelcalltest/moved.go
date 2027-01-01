package modelcalltest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// MovedSecrets makes one repository for each way in which a password can stand in a file of
// a change that nobody reviews, and again in a.go, under no name. ask reviews the change on
// the branch it is on, against main, and returns what the model was sent and whether the
// report holds the change. No rule reads a .pgpass, so there the report has to hold.
func MovedSecrets(t *testing.T, ask func(t *testing.T, root string) (sent string, held bool)) {
	t.Helper()
	const secret = "velvetOtter29"
	for name, text := range map[string]string{
		".env":           "DB_PASSWORD=" + secret + "\n",
		".pgpass":        "db:5432:shop:app:" + secret + "\n",
		".npmrc":         "//r.test/:_authToken=" + secret + "\n",
		"config/app.yml": "password: " + secret + "\n",
		"a_test.go":      "package a\n\nvar password = \"" + secret + "\"\n",
		"deploy.ps1":     utf16LE("$password = \"" + secret + "\"\n"),
		"users.sql":      utf16LE("ALTER USER bob PASSWORD '" + secret + "';\n"),
	} {
		for way, do := range map[string]func(put func(name, text string)){
			"written": func(put func(name, text string)) { put(name, text) },
			"a line left it": func(put func(name, text string)) {
				put(name, "\n")
			},
			"renamed": func(put func(name, text string)) {
				put(name, "")
				put("moved/"+name, text)
			},
			"gone": func(put func(name, text string)) { put(name, "") },
		} {
			t.Run(name+" "+way, func(t *testing.T) {
				root := changed(t, func(put func(name, text string)) {
					put("a.go", "package a\n")
					if way != "written" {
						put(name, text)
					}
				}, func(put func(name, text string)) {
					put("a.go", "package a\n\nfunc f() { login(\"bob\", \""+secret+"\") }\n")
					do(put)
				})
				sent, held := ask(t, root)
				require.Contains(t, sent, "func f() { login(", "the control: a.go was sent")
				if name == ".pgpass" {
					require.True(t, held)
					return
				}
				require.False(t, strings.Contains(sent, secret), sent)
			})
		}
	}
}

// utf16LE is a text the way Windows can write it.
func utf16LE(text string) string {
	wide := []byte{0xff, 0xfe}
	for _, c := range []byte(text) {
		wide = append(wide, c, 0)
	}
	return string(wide)
}

// changed is a new repository in a folder of the test. It has one commit on main and one on
// the branch change, which it is on. Git is told where the repository is, so that it opens no
// other one, whatever its environment names.
func changed(t *testing.T, before, after func(put func(name, text string))) (root string) {
	t.Helper()
	root = t.TempDir()
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = root
		at := filepath.Join(root, ".git")
		cmd.Env = append(os.Environ(), "GIT_DIR="+at, "GIT_WORK_TREE="+root, "GIT_INDEX_FILE="+filepath.Join(at, "index"))
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	put := func(name, text string) {
		file := filepath.Join(root, name)
		if text == "" {
			require.NoError(t, os.Remove(file))
			return
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(text), 0o600))
	}
	commit := func(write func(put func(name, text string))) {
		write(put)
		git("add", "-Af")
		git("commit", "-qm", "x")
	}
	git("init", "-q", "-b", "main")
	commit(before)
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	git("checkout", "-qb", "change")
	commit(after)
	return root
}

// Reader reads a file as it is after a change, and as it was before.
type Reader interface {
	FullFile(ctx context.Context, path string) (string, bool, error)
	OldFile(ctx context.Context, path string) (string, bool, error)
}

// ReadSideBySide asks a reader for both sides of many files at the same time, as the
// reviewer does, and each answer has to be the file that was asked for. open makes the reader
// for a repository on the branch change. Run with -race it also finds what two calls share.
func ReadSideBySide(t *testing.T, open func(t *testing.T, root string) Reader) {
	t.Helper()
	const files = 12
	write := func(side string) func(put func(name, text string)) {
		return func(put func(name, text string)) {
			for i := range files {
				put(fmt.Sprintf("a%d.go", i), fmt.Sprintf("package a // %s %d\n", side, i))
			}
		}
	}
	reader := open(t, changed(t, write("old"), write("new")))
	var all sync.WaitGroup
	start := make(chan struct{})
	got := make([]string, 2*files)
	for i := range got {
		all.Add(1)
		go func() {
			defer all.Done()
			read := reader.FullFile
			if i%2 == 1 {
				read = reader.OldFile
			}
			<-start
			text, ok, err := read(t.Context(), fmt.Sprintf("a%d.go", i/2))
			got[i] = fmt.Sprint(text, ok, err)
		}()
	}
	close(start)
	all.Wait()
	for i, text := range got {
		require.Equal(t, fmt.Sprintf("package a // %s %d\n", []string{"new", "old"}[i%2], i/2)+"true <nil>", text)
	}
}
