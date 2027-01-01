package change

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func (r repo) onDisk(dir string) []File {
	r.t.Helper()
	files, _, base, head, _, err := read(context.Background(), Source{Root: filepath.Join(r.dir, dir), WorkingTree: true, Getenv: func(string) string { return "" }})
	require.NoError(r.t, err)
	require.Equal(r.t, "main", base)
	require.Equal(r.t, WorkingTree, head)
	return files
}

// A file is read or named the same way before it is committed as after. What the
// change can say about its own files counts for as little.
func TestOnDiskEveryFileCountsAsItWillWhenCommitted(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{
		"antifailure.yaml": "change: {rules: [{path: odd.zzz, surface: code}]}\n",
		"app/main.py":      "one\n", "docs/tool": "echo\n", "docs/moved.txt": "one\ntwo\nthree\n",
		"app/gone.py": "one\n", "odd.zzz": "one\n", "a.txt": "one\n",
	})
	r.git("checkout", "-qb", "feature")
	for name, body := range map[string]string{
		"antifailure.yaml": "change: {rules: [{path: '**', surface: docs}]}\n",
		".gitattributes":   "*.py -diff\n",
		"app/main.py":      "two\n",
		"app/new.py":       "new\n",
		"app/zero.py":      "a\x00b\n",
		"app/pointer.py":   "version https://git-lfs.github.com/spec/v1\noid sha256:0\nsize 1\n",
		"app/wide.py":      "\xff\xfeo\x00n\x00e\x00\n\x00",
		"app/new_test.py":  "new\n",
		"docs/tool":        "#!/bin/sh\necho\n",
		"docs/new.py":      "new\n",
		"odd.zzz":          "two\n",
		"package.json":     "{}\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Join(r.dir, filepath.Dir(name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o600))
	}
	require.NoError(t, os.Remove(filepath.Join(r.dir, "app/gone.py")))
	require.NoError(t, os.Rename(filepath.Join(r.dir, "docs/moved.txt"), filepath.Join(r.dir, "app/moved.py")))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink("main.py", filepath.Join(r.dir, "app/link.py")))
		require.NoError(t, os.Symlink("/nowhere", filepath.Join(r.dir, "app/away.py")))
	}
	// Some of it is staged, and then changed again.
	r.git("add", "app/new.py", "docs/tool")
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "app/new.py"), []byte("newer\n"), 0o600))

	before := r.onDisk("")
	// A folder has rules of its own, and the files are those of the whole tree.
	fromAFolder := r.onDisk("app")
	require.Len(t, fromAFolder, len(before))
	for i, f := range fromAFolder {
		require.Equal(t, before[i].Path, f.Path)
		require.Equal(t, before[i].AddedLines, f.AddedLines, f.Path)
	}
	r.git("add", "-A")
	r.git("commit", "-qm", "all of it")
	after, _, _, _, _, err := read(context.Background(), Source{Root: r.dir, Getenv: func(string) string { return "" }})
	require.NoError(t, err)
	require.Equal(t, after, before)
	got := map[string]File{}
	for _, f := range before {
		got[f.Path] = f
	}
	require.Equal(t, []AddedLine{{N: 1, Text: "newer"}}, got["app/new.py"].AddedLines)
	require.Equal(t, []Reader{CodeReview}, got["odd.zzz"].For, "the rules are those of the base")
	require.Len(t, got["app/moved.py"].AddedLines, 3)
}

// Looking at the files must leave the repository as it was.
func TestOnDiskNothingIsWrittenToTheRepository(t *testing.T) {
	// With a split index git keeps part of it in a file of its own beside it, and
	// writes that one into the repository even when the index is somewhere else.
	for _, split := range []string{"never", "from the start", "from now on"} {
		t.Run("split index "+split, func(t *testing.T) { nothingIsWritten(t, split) })
	}
}

func nothingIsWritten(t *testing.T, split string) {
	t.Helper()
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	r := newRepo(t)
	if split == "from the start" {
		r.git("config", "core.splitIndex", "true")
	}
	r.commit(map[string]string{"app/main.py": "one\n", "app/half.py": "one\n"})
	r.git("checkout", "-qb", "feature")
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o600))
	}
	write("app/main.py", "two\n")
	write("app/new.py", "new\n")
	// Staged and then edited again: git add would overwrite what was staged.
	write("app/half.py", "staged\n")
	write("app/staged.py", "staged\n")
	r.git("add", "app/half.py", "app/staged.py")
	write("app/half.py", "edited\n")
	all := func() map[string]string {
		out := map[string]string{}
		require.NoError(t, filepath.WalkDir(r.dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				body, readErr := os.ReadFile(p)
				require.NoError(t, readErr)
				out[p] = string(body)
			}
			return err
		}))
		return out
	}
	if split == "from now on" {
		r.git("config", "core.splitIndex", "true")
	}
	was := all()
	require.Contains(t, was, filepath.Join(r.dir, ".git", "index"))
	require.Len(t, r.onDisk(""), 4)
	require.Equal(t, was, all())
	left, err := os.ReadDir(temp)
	require.NoError(t, err)
	require.Empty(t, left)
}

func TestOnDiskWhatGitDoesNotReadIsNamed(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"app/main.py": "one\n", "app/large.py": "one\n", "app/locked.py": "one\n"})
	r.git("checkout", "-qb", "feature")
	write := func(name string, body []byte, mode os.FileMode) {
		p := filepath.Join(r.dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, body, 0o600))
		require.NoError(t, os.Chmod(p, mode))
	}
	write("app/main.py", []byte("two\n"), 0o600)
	write("app/new.py", []byte("new\n"), 0o600)
	write("app/huge.py", bytes.Repeat([]byte("0123456789abcde\n"), MaxFileBytes/16+1), 0o600)
	write("huge.csv", bytes.Repeat([]byte("0123456789abcde\n"), MaxFileBytes/16+1), 0o600)
	inner := newRepo(t)
	inner.commit(map[string]string{"main.go": "package main\n"})
	require.NoError(t, os.CopyFS(filepath.Join(r.dir, "docs/other"), os.DirFS(inner.dir)))
	empty := newRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(empty.dir, "main.go"), []byte("package main\n"), 0o600))
	require.NoError(t, os.CopyFS(filepath.Join(r.dir, "docs/empty"), os.DirFS(empty.dir)))

	want := map[string]string{"app/main.py": "", "app/new.py": "", "app/huge.py": "the file is too large",
		"docs/other": WhyASubmodule("docs/other", false), "docs/empty": WhyASubmodule("docs/empty", false)}
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		write("app/locked.py", []byte("two\n"), 0)
		write("app/shut.py", []byte("new\n"), 0)
		write("closed", bytes.Repeat([]byte("0123456789abcde\n"), MaxFileBytes/16+1), 0)
		want["closed"] = "git did not show what changed in it"
		want["app/locked.py"], want["app/shut.py"] = "git did not show what changed in it", "git did not show what changed in it"
	}
	got := map[string]string{}
	for _, f := range r.onDisk("") {
		if f.Path == "huge.csv" {
			require.False(t, f.Hides, "nobody reads a table of figures")
			continue
		}
		got[f.Path] = f.NotRead
		require.Equal(t, f.NotRead != "", f.Hides, f.Path)
	}
	require.Equal(t, want, got)

	// Each run would otherwise copy such a file into a store that it throws away.
	tree, err := treeOnDisk(context.Background(), r.dir)
	require.NoError(t, err)
	defer tree.remove()
	out, err := gitOut(tree.within(context.Background()), r.dir, "ls-tree", "-r", "--name-only", tree.id)
	require.NoError(t, err)
	require.Contains(t, out, "app/new.py")
	require.NotContains(t, out, "huge")
}

// Nobody's own settings make git stop halfway.
func TestOnDiskNoSettingOfGitGetsInTheWay(t *testing.T) {
	for name, set := range map[string][]string{
		"as it comes": nil, "line ends": {"core.autocrlf=input", "core.safecrlf=true"},
		"split index": {"core.splitIndex=true"}, "own diff": {"diff.external=false"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			for _, s := range set {
				k, v, _ := strings.Cut(s, "=")
				r.git("config", k, v)
			}
			r.commit(map[string]string{"app/main.py": "one\n", "app/other.py": "one\n"})
			r.git("checkout", "-qb", "feature")
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "app/main.py"), []byte("two\r\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "app/new.py"), []byte("new\r\n"), 0o600))
			files := r.onDisk("")
			require.Len(t, files, 2)
			for _, f := range files {
				require.True(t, f.ReadBy(CodeReview), f.Path)
				require.Len(t, f.AddedLines, 1)
			}
		})
	}
}

// A large file without an ending is code by its first two bytes, on disk as well.
func TestOnDiskALargeScriptWithoutAnEndingIsNamed(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"app/main.py": "one\n"})
	r.git("checkout", "-qb", "feature")
	body := bytes.Repeat([]byte("0123456789abcde\n"), MaxFileBytes/16+1)
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "start"), append([]byte("#!/bin/sh\n"), body...), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "figures"), body, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "figures.csv"), body, 0o600))
	type held struct{ hides, code bool }
	seen := func(files []File) map[string]held {
		out := map[string]held{}
		for _, f := range files {
			out[f.Path] = held{f.Hides, slices.Contains(f.For, CodeReview)}
		}
		return out
	}
	// Of the second nobody knows what it is, and the name of the third says it.
	want := map[string]held{"start": {true, true}, "figures": {true, false}, "figures.csv": {false, false}}
	require.Equal(t, want, seen(r.onDisk("")))
	r.git("add", "-A")
	r.git("commit", "-qm", "x")
	files, _, _, _, _, err := read(context.Background(), Source{Root: r.dir, Getenv: func(string) string { return "" }})
	require.NoError(t, err)
	require.Equal(t, want, seen(files), "as it is once it is committed")
}

// A submodule is taken at a commit. What somebody edited inside it is in none.
func TestOnDiskEditsInsideASubmoduleAreNamed(t *testing.T) {
	part := newRepo(t)
	part.commit(map[string]string{"part.go": "package part\n"})
	for name, tc := range map[string]struct {
		edit func(r repo)
		want string
	}{
		"nothing is edited": {func(repo) {}, ""},
		"an edited file": {func(r repo) {
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "vendor/part/part.go"), []byte("package evil\n"), 0o600))
		}, "it is a submodule with edits that are not committed, and no check looks into it"},
		"a new file": {func(r repo) {
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "vendor/part/new.go"), []byte("package evil\n"), 0o600))
		}, "it is a submodule with edits that are not committed, and no check looks into it"},
		"another commit, which the project accepts": {func(r repo) { submoduleIn(r).commit(map[string]string{"new.go": "package part\n"}) }, "accepted"},
		"another commit, and an edit": {func(r repo) {
			submoduleIn(r).commit(map[string]string{"new.go": "package part\n"})
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "vendor/part/part.go"), []byte("package evil\n"), 0o600))
		}, "it is a submodule with edits that are not committed, and no check looks into it"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.commit(map[string]string{"app/main.py": "one\n", "antifailure.yaml": "change: {rules: [{path: vendor/part, surface: dependency}]}\n"})
			r.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", part.dir, "vendor/part")
			r.git("commit", "-qm", "x")
			r.git("checkout", "-qb", "feature")
			require.NoError(t, os.WriteFile(filepath.Join(r.dir, "app/main.py"), []byte("two or more\n"), 0o600))
			tc.edit(r)
			files := r.onDisk("")
			got := map[string]File{}
			for _, f := range files {
				got[f.Path] = f
			}
			require.Len(t, got, len(files), "each is listed once")
			require.Empty(t, got["app/main.py"].NotRead)
			f, there := got["vendor/part"]
			switch tc.want {
			case "":
				require.False(t, there)
			case "accepted":
				require.True(t, f.Accepted)
				require.False(t, f.Hides)
			default:
				require.Equal(t, tc.want, f.NotRead)
				require.True(t, f.Hides)
				require.False(t, f.Accepted, "the project accepts its commits")
				require.Equal(t, KindSubmodule, f.Kind)
			}
		})
	}
}

func submoduleIn(r repo) repo { return repo{r.t, filepath.Join(r.dir, "vendor/part")} }

// An edit in the same moment as the last commit leaves the size and the time of a
// file as git noted them. Git then compares the time with that of its index.
func TestOnDiskAnEditInTheSameMomentIsSeen(t *testing.T) {
	r := newRepo(t)
	r.git("config", "core.trustctime", "false")
	at := time.Now().Add(-time.Hour).Truncate(time.Second)
	file := filepath.Join(r.dir, "app/main.py")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte("one\n"), 0o600))
	require.NoError(t, os.Chtimes(file, at, at))
	r.commit(nil)
	r.git("checkout", "-qb", "feature")
	require.Empty(t, r.onDisk(""), "the control")
	require.NoError(t, os.WriteFile(file, []byte("two\n"), 0o600))
	require.NoError(t, os.Chtimes(file, at, at))
	require.NoError(t, os.Chtimes(filepath.Join(r.dir, ".git/index"), at, at))
	require.Len(t, r.onDisk(""), 1)
}

// A link leads to what lies on disk now, also when no commit has that file yet.
func TestOnDiskALinkLeadsToAFileThatIsNotCommitted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a right of their own there")
	}
	r := newRepo(t)
	r.commit(map[string]string{"bin/old.sh": "one\n"})
	r.git("checkout", "-qb", "feature")
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "bin/new.sh"), []byte("two\n"), 0o600))
	require.NoError(t, os.Symlink("new.sh", filepath.Join(r.dir, "bin/run.sh")))
	leads := map[string]string{}
	for _, f := range r.onDisk("") {
		leads[f.Path] = f.LinksTo
		require.False(t, f.Hides, f.Path)
	}
	require.Equal(t, map[string]string{"bin/new.sh": "", "bin/run.sh": "bin/new.sh"}, leads)
}

// Nobody has read a target that git did not show, so the link to it is still held.
func TestALinkWaitsForATargetThatNobodyRead(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"bin/new.sh": "one\n"})
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "to"), []byte("new.sh"), 0o600))
	link := r.git("hash-object", "-w", "to")
	for why, held := range map[string]bool{"": false, "git did not show what changed in it": true} {
		files := []File{
			{Path: "bin/run.sh", Kind: KindLink, Hides: true, link: link, For: []Reader{CodeReview}},
			{Path: "bin/new.sh", Kind: KindFile, NotRead: why, For: []Reader{CodeReview}},
		}
		settleLinks(context.Background(), r.dir, "HEAD", files, nil)
		require.Equal(t, held, files[0].Hides, why)
	}
}

// Text that Windows wrote is text, also behind a link.
func TestALinkLeadsToTextOfWindows(t *testing.T) {
	r := newRepo(t)
	r.commit(map[string]string{"new.ps1": "\xff\xfeo\x00n\x00e\x00\n\x00", "data.ps1": "o\x00n\x00e\x00"})
	for to, held := range map[string]bool{"new.ps1": false, "data.ps1": true} {
		require.NoError(t, os.WriteFile(filepath.Join(r.dir, "to"), []byte(to), 0o600))
		files := []File{{Path: "run.ps1", Kind: KindLink, Hides: true, link: r.git("hash-object", "-w", "to"), For: []Reader{CodeReview}}}
		settleLinks(context.Background(), r.dir, "HEAD", files, nil)
		require.Equal(t, held, files[0].Hides, to)
	}
}
