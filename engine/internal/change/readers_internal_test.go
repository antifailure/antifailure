package change

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) repo {
	r := repo{t, t.TempDir()}
	r.git("init", "-q", "-b", "main")
	return r
}

func (r repo) git(args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", r.dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
	require.NoErrorf(r.t, err, "%v: %s", args, out)
	return strings.TrimSpace(string(out))
}

func (r repo) commit(files map[string]string) string {
	r.t.Helper()
	for name, body := range files {
		p := filepath.Join(r.dir, name)
		require.NoError(r.t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(r.t, os.WriteFile(p, []byte(body), 0o600))
	}
	r.git("add", "-A")
	r.git("commit", "-qm", "x")
	return r.git("rev-parse", "HEAD")
}

// When the diff and the trees do not name the same files, no line can be said to
// belong to a file, and none is passed on as read.
func TestJoinCountsNothingAsSeenWhenThePiecesDoNotFit(t *testing.T) {
	entries, err := parseRaw(":100644 100644 aa bb M\x00a.py\x00:100644 100644 cc dd M\x00b.py\x00")
	require.NoError(t, err)
	for _, shown := range [][]File{nil, {{Path: "b.py"}}, {{Path: "a.py"}, {Path: "b.py"}, {Path: "c.py"}}} {
		files := join(entries, shown)
		assignReaders(files, nil)
		require.Len(t, files, 2)
		for _, f := range files {
			require.Equal(t, "git did not show what changed in it", f.NotRead)
			require.True(t, f.Hides)
		}
	}
	for _, broken := range []string{"x", ":1 2 3 4 M", ":1 2 3 4 R100\x00a", ":1 2 3 M\x00a\x00"} {
		_, err := parseRaw(broken)
		require.Error(t, err, "%q", broken)
	}
	none, err := parseRaw("")
	require.NoError(t, err)
	require.Empty(t, none)
}

// What git cannot answer for is not read. A checkout that holds only part of the
// repository is such a case.
func TestJoinLeavesTheKindOpenUntilGitAnswers(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"a.py": "a\n"})
	there, gone := r.git("rev-parse", "HEAD:a.py"), strings.Repeat("1", 40)
	files := join([]entry{{status: "M", path: "gone.py", mode: "100644", blob: gone}, {status: "M", path: "a.py", mode: "100644", blob: there}},
		[]File{{Kind: KindFile}, {Kind: KindFile}})
	askKinds(context.Background(), r.dir, files)
	assignReaders(files, nil)
	require.Equal(t, "git could not say what it is", files[0].NotRead)
	require.True(t, files[0].Hides)
	require.True(t, files[1].ReadBy(CodeReview), "and the next one is still asked for")
}

func TestReadMovedInKeepsToTheLimits(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"a.py": "0123456789\n", "b.py": "ab\n", "c.py": "cd\n"})
	for name, tc := range map[string]struct {
		perFile, inAll int
		want           []string
	}{
		"room for all":    {100, 100, []string{"", "", ""}},
		"one too large":   {5, 100, []string{"the file is too large", "", ""}},
		"too many in all": {100, 13, []string{"", "the file is too large", "the file is too large"}},
	} {
		t.Run(name, func(t *testing.T) {
			var files []File
			for _, n := range []string{"a.py", "b.py", "c.py"} {
				files = append(files, File{Path: n, OldPath: n + ".md", Status: StatusRenamed, Kind: KindFile, blob: r.git("rev-parse", "HEAD:"+n)})
			}
			readMovedIn(context.Background(), r.dir, files, nil, tc.perFile, tc.inAll)
			assignReaders(files, nil)
			for i, f := range files {
				require.Equal(t, tc.want[i], f.NotRead, f.Path)
			}
		})
	}
	gone := []File{{Path: "a.py", OldPath: "a.md", Status: StatusRenamed, Kind: KindFile, blob: strings.Repeat("1", 40)}}
	readMovedIn(context.Background(), r.dir, gone, nil, 100, 100)
	assignReaders(gone, nil)
	require.True(t, gone[0].Hides, "its contents did not come")
}

func TestRulesAtReadsTheManifestOfThisFolder(t *testing.T) {
	r := newRepo(t)
	at := r.commit(map[string]string{
		"antifailure.yaml":     "change: {rules: [{path: top, surface: code}]}\n",
		"app/antifailure.yaml": "change: {rules: [{path: app, surface: code}]}\n",
		"none/x":               "",
		"bad/antifailure.yaml": "a: [",
	})
	for dir, want := range map[string]string{"": "top", "app": "app", "none": "", "bad": ""} {
		rules, err := rulesAt(context.Background(), filepath.Join(r.dir, dir), at)
		require.NoError(t, err)
		if want == "" {
			require.Nil(t, rules)
			continue
		}
		require.Equal(t, []schema.ChangeRule{{Path: want, Surface: "code"}}, rules.Rules)
	}
	_, err := rulesAt(context.Background(), r.dir, strings.Repeat("1", 40))
	require.Error(t, err, "git could not be asked, which is not the same as no rules")
}

// The rules of a project add readers and take none away. What a name says by
// itself is the same in capitals, and a word that ends in test is no test.
func TestReadersOfAsksEveryRule(t *testing.T) {
	prose := &schema.Change{Rules: []schema.ChangeRule{{Path: "**", Surface: string(SurfaceDocs)}}}
	require.Equal(t, []Reader{DependencyCheck}, readersOf("package.json", false, prose))
	require.Equal(t, []Reader{CodeReview}, readersOf("server/auth/roles.rego", false, prose), "who may do what, by the built in rules alone")
	require.Equal(t, []Reader{CodeReview}, readersOf("docs/RUN.PY", false, nil))
	require.Equal(t, []Reader{CodeReview}, readersOf("docs/Contest.java", false, nil))
	require.Empty(t, readersOf("docs/ShopTest.java", false, nil))

	files := []File{{Path: "docs/run.py", Kind: KindFile}, {Path: "server/run.py", Kind: KindFile}, {Path: "docs/run.md", Kind: KindFile}}
	assignReaders(files, nil)
	require.Equal(t, []bool{true, false, false}, []bool{files[0].Aside, files[1].Aside, files[2].Aside})
}

// A file that nobody would read holds nothing back when it is only too large. It
// does when git could not say what changed in it, because it may be anything.
func TestAFileNobodyReadsIsNamedOnlyWhenItWasNotSeen(t *testing.T) {
	files := []File{{Path: "notes.txt", Kind: KindFile, TooLarge: true}, {Path: "notes.txt", Kind: KindFile, unseen: true}, {Path: "notes.txt"}}
	assignReaders(files, nil)
	require.Equal(t, []bool{false, true, true}, []bool{files[0].Hides, files[1].Hides, files[2].Hides})
}

// A link that leads elsewhere now has its mode at the end of another line.
func TestParseFindsALinkThatChangedItsTarget(t *testing.T) {
	files, _, err := ParseUnifiedDiff(strings.NewReader("diff --git a/a.py b/a.py\nindex 111..222 120000\n--- a/a.py\n+++ b/a.py\n@@ -1 +1 @@\n-b.py\n+c.py\n"))
	require.NoError(t, err)
	require.Equal(t, KindLink, files[0].Kind)
}

// Shells pass over a mark and over zero bytes, so none of their files is text of
// Windows, with an ending or without.
func TestTextOfWindowsIsOnlyForLanguagesThatGoByTheMark(t *testing.T) {
	raw := []byte("\xff\xfea\x00\n\x00")
	for file, want := range map[string]bool{
		"a.ps1": true, "a.PSM1": true, "a.cs": true, "a.vb": true, "a.fs": true, "a.fsx": true, "a.ts": true, "a.tsx": true, "a.mts": true, "a.cts": true,
		"a.sql": true, "requirements.txt": true, "requirements/base.txt": true,
		"a.sh": false, "start": false, "a.bash": false, "a.zsh": false, "a.py": false, "a.js": false, "a.rb": false, "a.cmd": false, "notes.txt": false,
	} {
		_, ok := textOf(file, raw)
		require.Equal(t, want, ok, file)
	}
}
