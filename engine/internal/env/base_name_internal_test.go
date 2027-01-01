package env

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The code review, the dependency check and the base copy each ask for the base
// by themselves. A pushed tag called origin/main must blind none of them.
func TestATagLikeTheBaseBlindsNobodyWhoReadsTheChange(t *testing.T) {
	c := pullRequest(t)
	c.env["CI"], c.env["GITHUB_BASE_REF"] = "true", "main"
	c.write("server/app.py", "three\n")
	c.write("package.json", `{"dependencies":{"left-pad":"1.0.0"}}`)
	c.commit()
	o := c.orchestrator()
	want, _, err := resolveBaseline(c.root, schema.BaselineMergeBase, "")
	require.NoError(t, err)
	c.git("tag", "origin/main")
	c.git("tag", "origin/HEAD")

	opts := ChangeOptions{Getenv: o.getenv}
	code, err := o.CodeFiles(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, code, 1, "the code review")
	deps, err := o.DependencyFiles(context.Background(), opts)
	require.NoError(t, err)
	require.Len(t, deps, 1, "the dependency check")
	got, how, err := resolveBaseline(c.root, schema.BaselineMergeBase, "")
	require.NoError(t, err)
	require.Equal(t, want, got, "the base copy, which would have been the change itself")
	require.NotContains(t, how, "refs/")
}

// git lists files by name, so one large file in front pushed every other out of
// what was read: no review, no dependency check, and nobody said so.
func TestALargeFileInFrontHidesNothing(t *testing.T) {
	for name, large := range map[string]string{
		"many lines":    strings.Repeat("0123456789 0123456789 0123456789\n", 1<<20),
		"one long line": strings.Repeat("0123456789", 2<<20),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := pullRequest(t)
			c.write("a.txt", large)
			c.write("requirements.txt", "left-pad==1.0.0\n")
			c.write("server/app.py", "three\n")
			c.commit()
			o := c.orchestrator()
			opts := ChangeOptions{Getenv: o.getenv}
			code, err := o.CodeFiles(context.Background(), opts)
			require.NoError(t, err)
			require.Len(t, code, 1, "the code review")
			deps, err := o.DependencyFiles(context.Background(), opts)
			require.NoError(t, err)
			require.Len(t, deps, 1, "the dependency check")
			require.Nil(t, o.ReadChange(context.Background(), "", false), "nobody would have read it")
			got := o.extentOfChange(context.Background())
			require.False(t, got.same, "large is not identical")
			require.Equal(t, []string{"server/app.py"}, got.files)

			c.git("rm", "-q", "--cached", "requirements.txt", "server/app.py")
			c.git("commit", "-q", "--amend", "-m", "x")
			require.False(t, c.extent().same)
		})
	}
}

func TestNoLineOfALockfileIsLeftOut(t *testing.T) {
	c := pullRequest(t)
	body := strings.Repeat("  some-package@^1.0.0:\n", change.MaxAddedLines+500) + "the-last-one@^6.6.6:\n"
	c.write("yarn.lock", body)
	c.write("server/long.py", strings.Repeat("x = 1\n", change.MaxAddedLines+500))
	c.commit()
	o := c.orchestrator()
	deps, err := o.DependencyFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	require.Equal(t, "the-last-one@^6.6.6:", deps[0].AddedLines[len(deps[0].AddedLines)-1].Text)
	code, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.Len(t, code[0].AddedLines, change.MaxAddedLines+500, "nor of a source file")
}

// Everything here is something that a pull request can bring by itself.
func TestAChangeCannotHideAFileFromItsReaders(t *testing.T) {
	const evil, dep = "evil()\n", "left-pad==6.6.6\n"
	const pointer = "version https://git-lfs.github.com/spec/v1\noid sha256:00\nsize 5\n"
	link := func(t *testing.T, c checkout, name string) {
		require.NoError(t, os.Remove(filepath.Join(c.root, name)))
		require.NoError(t, os.Symlink("elsewhere", filepath.Join(c.root, name)))
	}
	both := func(app, reqs string) func(*testing.T, checkout) {
		return func(_ *testing.T, c checkout) { c.write("server/app.py", app); c.write("requirements.txt", reqs) }
	}
	why := func(reason string) []UnreadFile {
		return []UnreadFile{{"requirements.txt", reason}, {"server/app.py", reason}}
	}
	for name, tc := range map[string]struct {
		attributes string
		do         func(*testing.T, checkout)
		read       bool
		unread     []UnreadFile
	}{
		"the control":              {"", both(evil, dep), true, nil},
		"called no text":           {"*.py -diff\n*.txt -diff\n", both(evil, dep), true, nil},
		"called binary":            {"* binary\n", both(evil, dep), true, nil},
		"called generated":         {"* linguist-generated\n", both(evil, dep), true, nil},
		"a byte that is no text":   {"", both(evil+"#\x00\n", dep+"#\x00\n"), false, why("it holds bytes that are not text")},
		"stored elsewhere":         {"", both(pointer, pointer), false, why("it is only a pointer, and the file itself is stored elsewhere")},
		"a picture is no surprise": {"", func(t *testing.T, c checkout) { both(evil, dep)(t, c); c.write("logo.png", "\x89PNG\x00\x00") }, true, nil},
		"links":                    {"", func(t *testing.T, c checkout) { link(t, c, "server/app.py"); link(t, c, "requirements.txt") }, false, why("it is a link to another file")},
		"a link that was there and leads elsewhere now": {"", func(t *testing.T, c checkout) {
			both(evil, dep)(t, c)
			require.NoError(t, os.Remove(filepath.Join(c.root, "server/link.py")))
			require.NoError(t, os.Symlink("/etc/other", filepath.Join(c.root, "server/link.py")))
		}, true, []UnreadFile{{"server/link.py", "it is a link to another file"}}},
		"a submodule that is kept quiet": {"", func(t *testing.T, c checkout) {
			both(evil, dep)(t, c)
			part := checkout{t: t, root: t.TempDir()}
			part.git("init", "-q")
			part.write("a.py", evil)
			part.commit()
			c.git("submodule", "add", "-q", part.root, "vendor/part")
			c.git("config", "-f", ".gitmodules", "submodule.vendor/part.ignore", "all")
		}, true, []UnreadFile{{"vendor/part", change.WhyASubmodule("vendor/part", true)}}},
		"names that are hard to read": {"", func(t *testing.T, c checkout) {
			both(evil, dep)(t, c)
			if runtime.GOOS == "windows" {
				t.Skip("Windows has no such names")
			}
			require.NoError(t, os.MkdirAll(filepath.Join(c.root, "server/a\nb \"c\" b"), 0o755))
			c.git("mv", "server/old.py", "server/a\nb \"c\" b/new.py")
		}, true, nil},
		// Git writes this one in quotes too, and every system can hold it.
		"names beyond plain letters": {"", func(t *testing.T, c checkout) {
			both(evil, dep)(t, c)
			require.NoError(t, os.MkdirAll(filepath.Join(c.root, "server/\u00e4 b"), 0o755))
			c.git("mv", "server/old.py", "server/\u00e4 b/n\u00e9w.py")
		}, true, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := pullRequest(t)
			c.write("requirements.txt", "left-pad==1.0.0\n")
			c.write("server/old.py", strings.Repeat("a = 1\n", 30))
			require.NoError(t, os.Symlink("old.py", filepath.Join(c.root, "server/link.py")))
			c.commit()
			c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
			c.git("remote", "set-head", "origin", "trunk")
			if tc.attributes != "" {
				c.write(".gitattributes", tc.attributes)
			}
			tc.do(t, c)
			c.commit()
			o := c.orchestrator()
			opts := ChangeOptions{Getenv: o.getenv}
			code, err := o.CodeFiles(context.Background(), opts)
			require.NoError(t, err)
			deps, err := o.DependencyFiles(context.Background(), opts)
			require.NoError(t, err)
			seen := map[string][]string{}
			for _, f := range append(code, deps...) {
				for _, l := range f.AddedLines {
					seen[f.Path] = append(seen[f.Path], l.Text+"\n")
				}
			}
			if tc.read {
				require.Equal(t, []string{evil}, seen["server/app.py"], "the code review")
				require.Equal(t, []string{dep}, seen["requirements.txt"], "the dependency check")
			}
			require.Equal(t, tc.unread, o.ReadChange(context.Background(), "", false))
		})
	}
}

// A checkout without a remote has the target as a branch of its own.
func TestTheNamedTargetMayBeALocalBranch(t *testing.T) {
	c := pullRequest(t)
	c.git("remote", "remove", "origin")
	c.env["CI"], c.env["GITHUB_BASE_REF"] = "true", "main"
	require.True(t, c.extent().same)
}

func ruleFor(path, surface string) string {
	return "change:\n  rules:\n    - path: \"" + path + "\"\n      surface: " + surface + "\n"
}

// Each of these is a file that somebody reads because of what this project says
// or because of what was there before, so the diff alone does not tell.
func TestWhatIsUnreadIsDecidedWithTheProjectAndTheWholeFile(t *testing.T) {
	pointer := func(oid string) string {
		return "version https://git-lfs.github.com/spec/v1\noid sha256:" + strings.Repeat(oid, 64) + "\nsize 5\n"
	}
	old := func(oid string) string {
		return strings.Replace(pointer(oid), "git-lfs", "hawser", 1)
	}
	for name, tc := range map[string]struct {
		file, before, after string
		base, own           string
		why                 string
	}{
		"a pointer that leads elsewhere now":       {"requirements.txt", pointer("a"), pointer("b"), "", "", "it is only a pointer, and the file itself is stored elsewhere"},
		"a pointer of an old version":              {"requirements.txt", old("a"), old("b"), "", "", "it is only a pointer, and the file itself is stored elsewhere"},
		"a new pointer of the oldest version":      {"requirements.txt", "a==1\n", "version http://git-media.io/v/2\noid sha256:b\nsize 5\n", "", "", "it is only a pointer, and the file itself is stored elsewhere"},
		"a pointer below an empty line":            {"requirements.txt", "a==1\n", "\n" + pointer("b"), "", "", "it is only a pointer, and the file itself is stored elsewhere"},
		"a file that quotes a pointer":             {"server/lfs.py", "a = 1\n", "a = 1\nversion https://git-lfs.github.com/spec/v1\n", "", "", ""},
		"a file that speaks of pointers":           {"server/lfs.py", "a = 1\n", "a = 1\noid sha256:x\n", "", "", ""},
		"code by the project's own rule":           {"flows/pay.csv", "a\n", "b\x00\n", ruleFor("flows/**", "code"), "", "it holds bytes that are not text"},
		"packages by the project's own rule":       {"deps/tools.tsv", "a\n", "b\x00\n", ruleFor("deps/**", "dependency"), "", "it holds bytes that are not text"},
		"nothing by any rule":                      {"flows/pay.csv", "a\n", "b\x00\n", "", "", ""},
		"code that only the change calls so":       {"flows/pay.csv", "a\n", "b\x00\n", "", ruleFor("flows/**", "code"), ""},
		"code that the base calls a document":      {"server/app.py", "a\n", "b\x00\n", ruleFor("server/**", "docs"), "", "it holds bytes that are not text"},
		"code that the change stops calling so":    {"flows/pay.csv", "a\n", "b\x00\n", ruleFor("flows/**", "code"), "version: 1\n", "it holds bytes that are not text"},
		"a base manifest that is broken elsewhere": {"flows/pay.csv", "a\n", "b\x00\n", "services: 7\n" + ruleFor("flows/**", "code"), "", "it holds bytes that are not text"},
		"code that the change calls a document":    {"server/app.py", "a\n", "b\x00\n", "", ruleFor("server/**", "docs"), "it holds bytes that are not text"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := pullRequest(t)
			c.write(tc.file, tc.before)
			c.write("antifailure.yaml", tc.base)
			c.commit()
			c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
			c.git("remote", "set-head", "origin", "trunk")
			c.write(tc.file, tc.after)
			if tc.own != "" {
				c.write("antifailure.yaml", tc.own)
			}
			c.commit()
			o := c.orchestrator()
			var want []UnreadFile
			if tc.why != "" {
				want = []UnreadFile{{tc.file, tc.why}}
			}
			require.Equal(t, want, o.ReadChange(context.Background(), "", false))
		})
	}
}

func TestAPackageListOfTheProjectsOwnIsReadWhole(t *testing.T) {
	c := pullRequest(t)
	c.write("antifailure.yaml", ruleFor("deps/**", "dependency"))
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
	c.git("remote", "set-head", "origin", "trunk")
	c.write("deps/tools.list", strings.Repeat("tool==1\n", change.MaxAddedLines+500)+"the-last-one==6\n")
	c.commit()
	o := c.orchestrator()
	deps, err := o.DependencyFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.Len(t, deps, 1)
	require.Equal(t, "the-last-one==6", deps[0].AddedLines[len(deps[0].AddedLines)-1].Text)
}

// Every reader is handed the one commit that is checked out when the run
// starts. What bears the branch's name, or is committed later, is not read.
func TestEveryReaderLooksAtTheSameHead(t *testing.T) {
	for name, later := range map[string]func(c checkout, elsewhere string){
		"a tag named like the branch": func(c checkout, elsewhere string) { c.git("tag", "work", elsewhere) },
		"a tag named HEAD":            func(c checkout, elsewhere string) { c.git("update-ref", "refs/tags/HEAD", elsewhere) },
		"a branch named HEAD":         func(c checkout, elsewhere string) { c.git("update-ref", "refs/heads/HEAD", elsewhere) },
		"a commit while the run is going": func(c checkout, _ string) {
			c.write("server/app.py", "later\n")
			c.write("package.json", "{}\n")
			c.commit()
		},
		"another branch is checked out": func(c checkout, _ string) { c.git("checkout", "-q", "main") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, c := context.Background(), pullRequest(t)
			c.git("checkout", "-qb", "other")
			c.write("server/app.py", "elsewhere\n")
			c.commit()
			c.git("checkout", "-q", "work")
			c.write("server/app.py", "mine\n")
			c.write("package.json", "{\"a\":\n1}\n")
			c.write("big.py", "a\x00\n")
			c.commit()
			o := c.orchestrator()
			head := o.headCommit(ctx)
			require.Len(t, head, 40)
			later(c, "other")

			require.Equal(t, []UnreadFile{{"big.py", "it holds bytes that are not text"}}, o.ReadChange(ctx, head, false))
			opts := ChangeOptions{Head: head, Getenv: o.getenv}
			code, err := o.CodeFiles(ctx, opts)
			require.NoError(t, err)
			require.Len(t, code, 1, "the other one is named above")
			require.Equal(t, "mine", code[0].AddedLines[0].Text)
			deps, err := o.DependencyFiles(ctx, opts)
			require.NoError(t, err)
			require.Len(t, deps, 1)
			require.Len(t, deps[0].AddedLines, 2)
			text, ok, err := o.FileContent(ctx, head, "server/app.py")
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, "mine\n", text)
		})
	}
}

// A run started on an unchanged tree says so only while that is what lies here.
func TestACommitDuringTheRunIsNotProvenUnchanged(t *testing.T) {
	ctx, c := context.Background(), pullRequest(t)
	o := c.orchestrator()
	head := o.headCommit(ctx)
	o.ReadChange(ctx, head, false)
	require.True(t, o.change.same, "the control")
	c.write("server/app.py", "later\n")
	c.commit()
	o.ReadChange(ctx, head, false)
	require.False(t, o.change.same)
}

// Outside af ci a branch can be named. The branch is meant, never a tag.
func TestANamedHeadIsTheBranch(t *testing.T) {
	ctx, c := context.Background(), pullRequest(t)
	c.write("server/app.py", "mine\n")
	c.commit()
	c.git("tag", "work", "main")
	c.git("tag", "main", "refs/heads/work")
	c.git("tag", "v1", "refs/heads/work")
	c.git("update-ref", "refs/heads/refs/heads/work", "refs/heads/main")
	o := c.orchestrator()
	head := o.headCommit(ctx)
	c.git("update-ref", "refs/heads/"+head, "refs/heads/main")
	for _, name := range []string{"work", "v1", "refs/heads/work", head, head[:12]} {
		require.Equal(t, head, o.CommitOf(ctx, name), name)
	}
	require.Equal(t, "nothing", o.CommitOf(ctx, "nothing"), "for git to say so")
	for _, name := range []string{"work", "v1", "refs/heads/work"} {
		for _, base := range []string{"", "main", "origin/main"} {
			code, err := o.CodeFiles(ctx, ChangeOptions{Head: name, Base: base, Getenv: o.getenv})
			require.NoError(t, err)
			require.Lenf(t, code, 1, "%s against %s", name, base)
		}
		text, _, err := o.FileContent(ctx, name, "server/app.py")
		require.NoError(t, err)
		require.Equal(t, "mine\n", text)
	}
}

// Every kind of file against every reader. What is read and what is not are one
// list, so together they are the files that changed, whatever those are.
func TestEveryChangedFileIsReadOrNamed(t *testing.T) {
	const text, pointer = "one\n", "version https://git-lfs.github.com/spec/v1\noid sha256:00\nsize 5\n"
	const link, bytes, stored, kind, part, large = "it is a link to another file", "it holds bytes that are not text",
		"it is only a pointer, and the file itself is stored elsewhere", "no check reads a file of this kind",
		"submodule", "the file is too large"
	names := map[change.Reader]string{change.CodeReview: "server/new.py", change.DependencyCheck: "requirements.txt", "nobody": "notes.md", "no ending": "bin/tool"}
	symlink := func(c checkout, name string) { c.link(name, "elsewhere") }
	submodule := func(c checkout, name string) {
		c.git("update-index", "--add", "--cacheinfo", "160000,"+c.gitOut("rev-parse", "HEAD")+","+name)
	}
	for what, tc := range map[string]struct {
		before, after func(c checkout, name string)
		// lines is what a reader is shown, and why the reason when it is not read.
		// anyFile says that the reason counts for a file nobody reads as well.
		lines   []string
		why     string
		anyFile bool
	}{
		"new":           {nil, func(c checkout, n string) { c.write(n, text) }, []string{"one"}, "", false},
		"edited":        {func(c checkout, n string) { c.write(n, text) }, func(c checkout, n string) { c.write(n, "two\n") }, []string{"two"}, "", false},
		"emptied":       {func(c checkout, n string) { c.write(n, text) }, func(c checkout, n string) { c.write(n, "") }, nil, "", false},
		"deleted":       {func(c checkout, n string) { c.write(n, text) }, func(c checkout, n string) { c.git("rm", "-q", n) }, nil, "", false},
		"made runnable": {func(c checkout, n string) { c.write(n, text) }, func(c checkout, n string) { c.git("update-index", "--chmod=+x", n) }, nil, "", false},
		"moved here from where nobody reads": {func(c checkout, _ string) { c.write("old.md", "a\nb\nc\nd\n") }, func(c checkout, n string) {
			c.git("rm", "-q", "old.md")
			c.write(n, "a\nb\nc\nd\n")
		}, []string{"a", "b", "c", "d"}, "", false},
		"moved here and edited": {func(c checkout, _ string) { c.write("old.md", "a\nb\nc\nd\ne\nf\n") }, func(c checkout, n string) {
			c.git("rm", "-q", "old.md")
			c.write(n, "a\nb\nc\nd\ne\ng\n")
		}, []string{"a", "b", "c", "d", "e", "g"}, "", false},
		"moved here with bytes": {func(c checkout, _ string) { c.write("old.md", "a\x00\nb\nc\nd\n") }, func(c checkout, n string) {
			c.git("rm", "-q", "old.md")
			c.write(n, "a\x00\nb\nc\nd\n")
		}, nil, bytes, false},
		"bytes":                          {nil, func(c checkout, n string) { c.write(n, "a\x00\n") }, nil, bytes, false},
		"a link":                         {nil, symlink, nil, link, false},
		"a file that became a link":      {func(c checkout, n string) { c.write(n, text) }, symlink, nil, link, false},
		"a link that became a file":      {symlink, func(c checkout, n string) { require.NoError(t, os.Remove(filepath.Join(c.root, n))); c.write(n, text) }, []string{"one"}, "", false},
		"a pointer":                      {nil, func(c checkout, n string) { c.write(n, pointer) }, nil, stored, false},
		"a pointer that leads elsewhere": {func(c checkout, n string) { c.write(n, pointer) }, func(c checkout, n string) { c.write(n, strings.Replace(pointer, "00", "11", 1)) }, nil, stored, false},
		"a pointer that moved here":      {func(c checkout, _ string) { c.write("old.md", pointer) }, func(c checkout, n string) { c.git("rm", "-q", "old.md"); c.write(n, pointer) }, nil, stored, false},
		"longer than any pointer":        {nil, func(c checkout, n string) { c.write(n, pointer+strings.Repeat("x", 1024)+"\n") }, []string{"version https://git-lfs.github.com/spec/v1", "oid sha256:00", "size 5", strings.Repeat("x", 1024)}, "", false},
		"a submodule":                    {nil, submodule, nil, part, true},
		"a file that became a submodule": {func(c checkout, n string) { c.write(n, text) }, submodule, nil, part, true},
		"too large":                      {nil, func(c checkout, n string) { c.write(n, strings.Repeat("0123456789 0123456789 0123456789\n", 1<<20)) }, nil, large, false},
	} {
		for reader, file := range names {
			t.Run(what+"/"+string(reader), func(t *testing.T) {
				t.Parallel()
				c := pullRequest(t)
				if tc.before != nil {
					tc.before(c, file)
					c.commit()
				}
				c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
				c.git("remote", "set-head", "origin", "trunk")
				// Neighbours on both sides, whose lines must stay their own.
				c.write("a.py", "first\n")
				c.write("z.py", "last\n")
				c.git("add", "-A")
				tc.after(c, file)
				if tc.why != part && what != "made runnable" {
					c.git("add", "-A")
				}
				c.git("commit", "-qm", "x")

				ctx, o := context.Background(), c.orchestrator()
				opts := ChangeOptions{Getenv: o.getenv}
				all, _, _, _, err := change.Read(ctx, change.Source{Root: c.root, Getenv: o.getenv})
				require.NoError(t, err)
				changed := strings.Count(c.gitOut("diff", "--name-only", "--find-renames", "origin/HEAD...HEAD")+"\n", "\n")
				require.Len(t, all, changed, "every file that changed")

				got := map[change.Reader]map[string][]string{}
				for r, ask := range map[change.Reader]func(context.Context, ChangeOptions) ([]change.File, error){
					change.CodeReview: o.CodeFiles, change.DependencyCheck: o.DependencyFiles,
				} {
					files, err := ask(ctx, opts)
					require.NoError(t, err)
					got[r] = map[string][]string{}
					for _, f := range files {
						var lines []string
						for _, l := range f.AddedLines {
							lines = append(lines, l.Text)
						}
						got[r][f.Path] = lines
					}
				}
				require.Equal(t, []string{"first"}, got[change.CodeReview]["a.py"])
				require.Equal(t, []string{"last"}, got[change.CodeReview]["z.py"])

				read, named := 0, 0
				for _, f := range all {
					_, byReview := got[change.CodeReview][f.Path]
					_, byDeps := got[change.DependencyCheck][f.Path]
					require.NotEqual(t, byReview || byDeps, f.NotRead != "", "%s is one or the other", f.Path)
					if byReview || byDeps {
						read++
					} else {
						named++
					}
				}
				require.Equal(t, changed, read+named)

				// What cannot be read and does not say what it is can be a program.
				nobody := reader == "nobody" || reader == "no ending" && tc.why == ""
				lines, isRead := got[reader][file]
				var unread []UnreadFile
				switch {
				case nobody && !tc.anyFile:
					require.False(t, isRead)
					require.Contains(t, all[slices.IndexFunc(all, func(f change.File) bool { return f.Path == file })].NotRead, kind)
				case tc.why != "":
					require.False(t, isRead)
					unread = []UnreadFile{{file, tc.why}}
					if tc.why == part {
						unread[0].Why = change.WhyASubmodule(file, false)
					} else if reader == "no ending" {
						unread[0].Why += change.HowToAccept(file)
					}
				default:
					require.True(t, isRead)
					require.Equal(t, tc.lines, lines)
				}
				require.Equal(t, unread, o.ReadChange(ctx, "", false))
			})
		}
	}
}

// The profile starts the checks, and the change's own rules must not stop one.
func TestTheChangesOwnRulesStopNoCheck(t *testing.T) {
	c := pullRequest(t)
	c.write("server/app.py", "three\n")
	c.write("requirements.txt", "a==1\n")
	c.write("antifailure.yaml", ruleFor("**/*.py", "docs"))
	c.commit()
	o := c.orchestrator()
	o.opts.Manifest.Change = &schema.Change{Rules: []schema.ChangeRule{{Path: "server/**", Surface: "docs"}, {Path: "*.txt", Surface: "docs"}}}
	p, err := o.Change(context.Background(), ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.True(t, p.Reads(change.CodeReview))
	require.True(t, p.Reads(change.DependencyCheck))
	var surfaces []change.Surface
	for _, f := range p.Facts {
		surfaces = append(surfaces, f.Surface)
	}
	require.Contains(t, surfaces, change.SurfaceCode, "and the facts follow the base too")

	c.git("reset", "-q", "--hard", "origin/main")
	c.write("notes.md", "x")
	c.commit()
	p, err = o.Change(context.Background(), ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.False(t, p.Reads(change.CodeReview))
	require.False(t, p.Reads(change.DependencyCheck))
}

// The folder says where a file lies and not what it is. The code review reads
// source wherever it lies, and what it leaves out is named.
func TestAFolderHidesNoSource(t *testing.T) {
	const evil = "evil()\n"
	for name, tc := range map[string]struct {
		read, aside bool
		body        string
	}{
		"src/handler.ts":                 {true, false, evil},
		"src/test/handler.ts":            {true, false, evil},
		"app/docs/handler.py":            {true, false, evil},
		"src/fixtures/x.js":              {true, false, evil},
		"infra/worker.py":                {true, false, evil},
		".github/scripts/x.sh":           {true, false, evil},
		"webpack.config.js":              {true, false, evil},
		"src/worker.mts":                 {true, false, evil},
		"src/UPPER.PY":                   {true, false, evil},
		"docs/run":                       {true, false, "#!/bin/sh\n" + evil},
		"bin/deploy.txt":                 {true, false, "#!/usr/bin/env python3\n" + evil},
		"bin/long":                       {true, false, "#!/bin/sh\n" + strings.Repeat("true\n", 1000) + evil},
		"src/test_x.go":                  {true, false, evil},
		"src/handler.test.helper.ts":     {true, false, evil},
		"src/Contest.java":               {true, false, evil},
		"src/x_test.go":                  {false, true, evil},
		"src/x.spec.ts":                  {false, true, evil},
		"src/test_x.py":                  {false, true, evil},
		"src/test/java/HandlerTest.java": {false, true, evil},
		"docs/guide.md":                  {false, false, evil},
		"docs/words":                     {false, false, "plain\n#!/bin/sh\n"},
		"logo.png":                       {false, false, "\x89PNG\x00"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, c := context.Background(), pullRequest(t)
			c.write(name, tc.body)
			c.commit()
			o := c.orchestrator()
			code, err := o.CodeFiles(ctx, ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Equal(t, tc.read, len(code) == 1)
			if tc.read {
				require.Equal(t, "evil()", code[0].AddedLines[len(code[0].AddedLines)-1].Text)
			}
			p, err := o.Change(ctx, ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Equal(t, tc.read, p.Reads(change.CodeReview), "or the review is never started")
			require.Empty(t, o.ReadChange(ctx, "", false), "nothing here keeps a change from being ready")
			var aside []string
			if tc.aside {
				aside = []string{name}
			}
			require.Equal(t, aside, o.change.leftOut)
		})
	}
}

// Nobody has read a file of words. When it becomes a script all of it is new to
// the review, although the diff shows one line or none.
func TestAFileThatBecomesAScriptIsReadWhole(t *testing.T) {
	const evil = "evil()\n"
	for name, tc := range map[string]struct{ before, after, was string }{
		"the line is added":         {evil, "#!/bin/sh\n" + evil, "bin/x"},
		"the line above goes away":  {"words\n#!/bin/sh\n" + evil, "#!/bin/sh\n" + evil, "bin/x"},
		"a test takes another name": {evil + "a\nb\nc\n", evil + "a\nb\nc\n", "bin/x_test.py"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, c := context.Background(), pullRequest(t)
			c.write(tc.was, tc.before)
			c.commit()
			c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
			c.git("remote", "set-head", "origin", "trunk")
			if tc.was != "bin/x" {
				c.git("mv", tc.was, "bin/x.py")
			} else {
				c.write(tc.was, tc.after)
			}
			c.commit()
			o := c.orchestrator()
			code, err := o.CodeFiles(ctx, ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Len(t, code, 1)
			var lines string
			for _, l := range code[0].AddedLines {
				lines += l.Text + "\n"
			}
			require.Equal(t, tc.after, lines)
		})
	}
	// One that was a script before has been read, so only the edit is shown.
	ctx, c := context.Background(), pullRequest(t)
	c.write("bin/x", "#!/bin/sh\nold\n")
	c.commit()
	c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
	c.git("remote", "set-head", "origin", "trunk")
	c.write("bin/x", "#!/bin/sh\nold\nnew\n")
	c.commit()
	o := c.orchestrator()
	code, err := o.CodeFiles(ctx, ChangeOptions{Getenv: o.getenv})
	require.NoError(t, err)
	require.Len(t, code, 1)
	require.Len(t, code[0].AddedLines, 1)
}

// The base may say that it takes a submodule as it comes. The change may not say
// so itself, and may not send the accepted one to another address.
func TestTheBaseMayAcceptASubmodule(t *testing.T) {
	const part = "vendor/part"
	for name, tc := range map[string]struct {
		base, own, modules string
		accepted           bool
	}{
		"nobody says so":       {"", "", "", false},
		"the base does":        {ruleFor(part, "dependency"), "", "", true},
		"only the change does": {"", ruleFor(part, "dependency"), "", false},
		"a pattern is no name": {ruleFor("vendor/**", "dependency"), "", "", false},
		"another surface":      {ruleFor(part, "code"), "", "", false},
		"with another address": {ruleFor(part, "dependency"), "", "[submodule \"x\"]\n\tpath = vendor/part\n\turl = https://example.test/other\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, c := context.Background(), pullRequest(t)
			c.write("antifailure.yaml", tc.base)
			c.commit()
			c.git("push", "-q", "origin", "HEAD:refs/heads/trunk")
			c.git("remote", "set-head", "origin", "trunk")
			if tc.own != "" {
				c.write("antifailure.yaml", tc.own)
			}
			if tc.modules != "" {
				c.write(".gitmodules", tc.modules)
			}
			c.git("add", "-A")
			c.git("update-index", "--add", "--cacheinfo", "160000,"+c.gitOut("rev-parse", "HEAD")+","+part)
			c.git("commit", "-qm", "x")
			o := c.orchestrator()
			unread := o.ReadChange(ctx, "", false)
			if tc.accepted {
				require.Empty(t, unread)
				require.Equal(t, []string{part}, o.change.accepted)
				return
			}
			require.Len(t, unread, 1)
			require.Equal(t, part, unread[0].Path)
			require.Empty(t, o.change.accepted)
			if tc.modules != "" {
				require.Contains(t, unread[0].Why, ".gitmodules")
			} else {
				require.Contains(t, unread[0].Why, `- {path: "vendor/part", surface: dependency}`, "the line that accepts it")
			}
		})
	}
}

// The release that a rolling deploy compares with is asked for by itself too.
func TestATagLikeTheBaseIsNotThePreviousRelease(t *testing.T) {
	for name, target := range map[string]string{"a named target": "main", "no target": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := pullRequest(t)
			c.env["GITHUB_BASE_REF"] = target
			c.write("server/app.py", "three\n")
			c.commit()
			c.write("server/app.py", "four\n")
			c.commit()
			o := c.orchestrator()
			want, _, err := o.previousCommit("")
			require.NoError(t, err)
			require.Equal(t, c.gitOut("rev-parse", "refs/remotes/origin/main"), want, "the control")
			for _, tag := range []string{"origin/main", "origin/HEAD", "main"} {
				c.git("tag", tag, "refs/heads/work~1")
			}
			got, how, err := o.previousCommit("")
			require.NoError(t, err)
			require.Equal(t, want, got)
			require.NotContains(t, how, "refs/")
			require.Equal(t, want, o.previousRef(""), "or a new migration is taken for an old one")
		})
	}
}

// Code that moves to where nobody reads it is taken away. The change still has it
// under the name it had, and so does the review.
func TestCodeThatMovesToWhereNobodyReadsIsStillInTheChange(t *testing.T) {
	for name, onDisk := range map[string]bool{"committed": false, "on disk": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := based(t, func(c checkout) { c.write("server/pay.js", "one()\ntwo()\nthree()\n") })
			c.git("mv", "server/pay.js", "server/pay.md")
			opts := ChangeOptions{Getenv: c.orchestrator().getenv, WorkingTree: onDisk}
			if !onDisk {
				c.commit()
			}
			o := c.orchestrator()
			require.Empty(t, o.ReadChange(context.Background(), "", onDisk))
			require.Equal(t, []string{"server/pay.js"}, o.change.files)
			files, err := o.CodeFiles(context.Background(), opts)
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, "server/pay.js", files[0].Path)
			require.Equal(t, change.StatusDeleted, files[0].Status)
		})
	}
}
