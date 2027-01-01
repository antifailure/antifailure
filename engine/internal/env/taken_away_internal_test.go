package env

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/modelcall/modelcalltest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/review"
)

// What a change takes away reaches the review, whatever becomes of the file: the
// lines, where they stood, and the name they stood under.
func TestTheReviewIsHandedWhatAChangeTakesAway(t *testing.T) {
	const guard = "if (!user.isAdmin) deny()\n"
	body := func(middle string) string { return "one()\ntwo()\n" + middle + "three()\nfour()\n" }
	all := []string{"one()", "two()", strings.TrimSpace(guard), "three()", "four()"}
	at := func(n int, lines ...string) (out []change.RemovedLine) {
		for _, l := range lines {
			out = append(out, change.RemovedLine{At: n, Text: l})
		}
		return out
	}
	for name, tc := range map[string]struct {
		file, was string
		do        func(c checkout)
		want      []change.RemovedLine
		status    change.Status
		cut       bool
		gone      string
		link      string
		rules     string
	}{
		"a guard, and nothing else": {file: "server/pay.js", was: body(guard), status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.js", body("")) }, want: at(3, all[2])},
		"a guard that is replaced": {file: "server/pay.js", was: body(guard), status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.js", body("allow()\n")) }, want: at(3, all[2])},
		"the last line": {file: "server/pay.js", was: body("") + guard, status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.js", body("")) }, want: at(5, all[2])},
		"the first line": {file: "server/pay.js", was: guard + body(""), status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.js", body("")) }, want: at(1, all[2])},
		"all of it": {file: "server/pay.js", was: body(guard), status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.js", "") }, want: at(1, all...)},
		"the file": {file: "server/pay.js", was: body(guard), status: change.StatusDeleted,
			do: func(c checkout) { c.git("rm", "-q", "server/pay.js") }, want: at(1, all...)},
		"a script without an ending": {file: "tools/deploy", was: "#!/bin/sh\ncheck\n", status: change.StatusDeleted,
			do: func(c checkout) { c.git("rm", "-q", "tools/deploy") }, want: at(1, "#!/bin/sh", "check")},
		"renamed and edited": {file: "server/new.js", was: body(guard), status: change.StatusRenamed,
			do: func(c checkout) {
				c.git("rm", "-q", "server/new.js")
				c.write("server/later.js", body(""))
			}, want: at(3, all[2])},
		"text of Windows": {file: "server/pay.ps1", was: wide(binary.LittleEndian, body(guard)), status: change.StatusModified,
			do: func(c checkout) { c.write("server/pay.ps1", wide(binary.LittleEndian, body(""))) }, want: at(3, all[2])},
		"text of Windows, the file": {file: "server/pay.ps1", was: wide(binary.LittleEndian, body(guard)), status: change.StatusDeleted,
			do: func(c checkout) { c.git("rm", "-q", "server/pay.ps1") }, want: at(1, all...)},
		"moved to where nobody reads": {file: "server/pay.js", was: body(guard), status: change.StatusDeleted, gone: "it is now server/pay.md",
			do: func(c checkout) { c.git("mv", "server/pay.js", "server/pay.md") }, want: at(1, all...)},
		"a helper of a test, moved there": {file: "tests/pay.js", was: body(guard), status: change.StatusDeleted, gone: "it is now tests/pay.md",
			do: func(c checkout) { c.git("mv", "tests/pay.js", "tests/pay.md") }, want: at(1, all...)},
		"moved there and edited": {file: "server/pay.js", was: body(guard), status: change.StatusDeleted, gone: "it is now server/pay.md",
			do: func(c checkout) {
				c.git("rm", "-q", "server/pay.js")
				c.write("server/pay.md", body(""))
			}, want: at(1, all...)},
		"a link that is a file now": {file: "server/pay.js", link: "app.py", status: change.StatusModified,
			do: func(c checkout) {
				require.NoError(t, os.Remove(filepath.Join(c.root, "server/pay.js")))
				c.write("server/pay.js", body(""))
			}, want: at(1, "app.py")},
		"a script without its first line": {file: "tools/deploy", was: "#!/bin/sh\ncheck\n", status: change.StatusModified,
			do: func(c checkout) { c.write("tools/deploy", "check\n") }, want: at(1, "#!/bin/sh")},
		"read by a second check from now on": {file: "app/list.kts", was: body(guard), status: change.StatusRenamed,
			do: func(c checkout) {
				c.git("rm", "-q", "app/list.kts")
				c.write("app/build.gradle.kts", body(""))
			}, want: at(3, all[2])},
		"read by a second check, text of Windows": {file: "app/list.ps1", was: wide(binary.LittleEndian, body(guard)), status: change.StatusRenamed,
			rules: ruleFor("lists/**", "dependency"),
			do: func(c checkout) {
				c.git("rm", "-q", "app/list.ps1")
				c.write("lists/list.ps1", wide(binary.LittleEndian, body("")))
			}, want: at(3, all[2])},
		"more than is kept": {file: "server/pay.js", was: strings.Repeat("0123456789 0123456789 0123456789\n", 1<<20), status: change.StatusDeleted, cut: true,
			do: func(c checkout) { c.git("rm", "-q", "server/pay.js") }},
		"more than is kept, moved to where nobody reads": {file: "server/pay.js", was: strings.Repeat("0123456789 0123456789 0123456789\n", 1<<20), status: change.StatusDeleted, cut: true,
			gone: "it is now server/pay.md", do: func(c checkout) { c.git("mv", "server/pay.js", "server/pay.md") }},
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				if tc.link != "" {
					require.NoError(t, os.MkdirAll(filepath.Join(c.root, filepath.Dir(tc.file)), 0o755))
					require.NoError(t, os.Symlink(tc.link, filepath.Join(c.root, tc.file)))
				} else {
					c.write(tc.file, tc.was)
				}
				if tc.rules != "" {
					c.write("antifailure.yaml", tc.rules)
				}
			})
			tc.do(c)
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			var got []change.File
			for _, f := range files {
				if len(f.RemovedLines) > 0 || f.RemovedCut {
					got = append(got, f)
				}
			}
			require.Len(t, got, 1)
			f := got[0]
			require.Equal(t, tc.status, f.Status)
			require.Equal(t, tc.cut, f.RemovedCut)
			require.Equal(t, strings.HasPrefix(tc.file, "tests/"), f.MayWait, "only what was a test may wait")
			if !tc.cut {
				require.Equal(t, tc.want, f.RemovedLines)
			}
			if tc.gone == "" {
				require.Empty(t, f.Gone)
			} else {
				require.Contains(t, f.Gone, tc.gone)
				require.Equal(t, tc.file, f.Path, "the name it was read under")
			}
			require.Empty(t, o.ReadChange(context.Background(), "", false), "nothing here keeps a change from being ready by itself")
		})
	}
}

// What the application loses is excused only when the file was a test before as
// well. Moved among the tests, it is still the application that lost its guard.
func TestAFileMovedAmongTheTestsIsStillTheApplications(t *testing.T) {
	kept := strings.Repeat("a line that stays as it was\n", 5)
	for was, mayWait := range map[string]bool{
		"server/pay.js": false, "deploy/pay.js": false, ".github/pay.js": false, "tests/old/pay.js": true, "docs/pay.js": true, "docs/pay.md": true, "data/pay.csv": true,
	} {
		t.Run(was, func(t *testing.T) {
			c := based(t, func(c checkout) { c.write(was, kept+"if (!user.isAdmin) deny()\n") })
			c.git("rm", "-q", was)
			c.write("tests/pay.js", kept)
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			i := slices.IndexFunc(files, func(f change.File) bool { return f.Path == "tests/pay.js" })
			require.GreaterOrEqual(t, i, 0)
			require.Equal(t, change.StatusRenamed, files[i].Status)
			require.Equal(t, mayWait, files[i].MayWait)
			require.Equal(t, was != "server/pay.js", files[i].Aside)
		})
	}
}

// The review may have had no room for a file of the tests. Moved to where it runs for
// the application, all of it is read, and not only what changed.
func TestAFileThatNoLongerWaitsIsReadInFull(t *testing.T) {
	kept := strings.Repeat("a line that stays as it was\n", 5)
	for name, tc := range map[string]struct {
		was, now string
		full     bool
	}{
		"out of the tests":              {"tests/pay.js", "server/pay.js", true},
		"to what builds it":             {"tests/pay.js", ".github/pay.js", true},
		"to another folder of tests":    {"tests/pay.js", "tests/new/pay.js", false},
		"within the application":        {"server/old.js", "server/pay.js", false},
		"out of the application":        {"server/pay.js", "tests/pay.js", false},
		"out of tests called code":      {"tests/called/pay.js", "server/pay.js", false},
		"to tests that are called code": {"tests/pay.js", "tests/called/pay.js", true},
		"from an accepted path":         {"server/gen.js", "server/pay.js", true},
		"edited at an accepted path":    {"server/gen.js", "server/gen.js", false},
		"from there to the tests":       {"server/gen.js", "tests/pay.js", false},
		"between accepted paths":        {"server/gen.js", "server/made.js", false},
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				c.write("antifailure.yaml", ruleFor("tests/called/**", "code")+"    - {path: server/gen.js, surface: dependency}\n    - {path: server/made.js, surface: dependency}\n")
				c.write(tc.was, kept)
			})
			c.git("rm", "-q", tc.was)
			c.write(tc.now, kept+"new()\n")
			c.commit()
			o := c.orchestrator()
			want := []string{"new()"}
			if tc.full {
				want = strings.Split(kept+"new()", "\n")
			}
			require.Equal(t, want, linesRead(t, o.CodeFiles, o)[tc.now])
		})
	}
}

// oneAnswer says the same to every part of a change, and asked is what all of them were
// shown.
type oneAnswer struct {
	t     *testing.T
	reply string
	mu    sync.Mutex
	asked string
}

func (o *oneAnswer) Complete(_ context.Context, prompt modelcall.Safe) (string, error) {
	_, user := modelcalltest.Read(o.t, prompt)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asked += user
	return o.reply, nil
}

// What the model says about a file reaches the report, for one that nobody read
// under its old name and for one that is gone.
func TestWhatIsSaidOfAMovedOrDeletedFileIsInTheReport(t *testing.T) {
	for name, tc := range map[string]struct {
		do              func(c checkout)
		file, where, in string
	}{
		"renamed to code, unedited": {func(c checkout) { c.git("mv", "notes.md", "notes.js") }, "notes.js", "notes.js:2", "+ 2: allow(everybody)"},
		"deleted":                   {func(c checkout) { c.git("rm", "-q", "server/guard.js") }, "server/guard.js", "server/guard.js", "- if (!user.isAdmin) deny()"},
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				c.write("notes.md", "one()\nallow(everybody)\n")
				c.write("server/guard.js", "one()\nif (!user.isAdmin) deny()\n")
			})
			tc.do(c)
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			client := &oneAnswer{t: t, reply: `[{"category":"security","severity":"high","file":"` + tc.file + `","line":2,"title":"anybody may do it","explanation":"x","suggested_fix":"y"}]`}
			res, err := review.Review(context.Background(), client, nil, nil, files, files, report.LevelFail, review.DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.asked, tc.in)
			require.Len(t, res.Findings, 1, "%v", res.Notes)
			require.Equal(t, tc.where, res.Findings[0].Where)
			run := report.Run{Findings: res.Findings}
			require.Contains(t, run.Markdown(), "anybody may do it")
		})
	}
}

// A file that comes to the review with this change was read by nobody before, so
// what it lost on the way is no loss. A test that goes is none either.
func TestWhatNobodyReadIsNotTakenAway(t *testing.T) {
	for name, do := range map[string]func(c checkout){
		"moved here": func(c checkout) { c.git("rm", "-q", "notes.md"); c.write("server/notes.js", "a\nb\nc\nd\n") },
		"moved here, text of Windows": func(c checkout) {
			c.git("rm", "-q", "wide.txt")
			c.write("server/wide.ps1", wide(binary.LittleEndian, "a\nb\nc\nd\n"))
		},
		"a deleted test": func(c checkout) { c.git("rm", "-q", "server/x_test.py") },
		"a text":         func(c checkout) { c.git("rm", "-q", "notes.md") },
		"a picture":      func(c checkout) { c.git("rm", "-q", "logo.png") },
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				c.write("notes.md", "a\nb\nc\nd\ne\n")
				c.write("wide.txt", wide(binary.LittleEndian, "a\nb\nc\nd\ne\n"))
				c.write("server/x_test.py", "a\n")
				c.write("logo.png", "\x89PNG\x00\x00")
			})
			do(c)
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			for _, f := range files {
				require.Empty(t, f.RemovedLines, f.Path)
				require.False(t, f.RemovedCut, f.Path)
			}
		})
	}
}
