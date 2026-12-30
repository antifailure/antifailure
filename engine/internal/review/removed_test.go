package review

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func removed(at int, lines ...string) (out []change.RemovedLine) {
	for _, l := range lines {
		out = append(out, change.RemovedLine{At: at, Text: l})
	}
	return out
}

const guard = "if (!user.isAdmin) deny()"

// The model sees what was taken away where it stood, marked and without a number.
func TestReview_ShowsWhatWasTakenAway(t *testing.T) {
	t.Parallel()
	small := Caps{MaxFileBytes: 100, ContextWindow: 1}
	for name, tc := range map[string]struct {
		file    change.File
		content string
		caps    Caps
		want    string
	}{
		"nothing is added": {change.File{Path: "a.js", RemovedLines: removed(2, guard)}, "one\ntwo\n", DefaultCaps,
			"FILE: a.js (modified)\n  1: one\n- " + guard + "\n  2: two\n"},
		"at the end": {change.File{Path: "a.js", RemovedLines: removed(3, guard)}, "one\ntwo\n", DefaultCaps,
			"  2: two\n- " + guard + "\n"},
		"at the end of a file that also adds": {change.File{Path: "a.js", Added: 1, AddedLines: []change.AddedLine{{N: 1, Text: "one"}}, RemovedLines: removed(3, guard)}, "one\ntwo\n", DefaultCaps,
			"+ 1: one\n  2: two\n- " + guard + "\n"},
		"nothing is left": {change.File{Path: "a.js", RemovedLines: removed(1, guard)}, "", DefaultCaps,
			"FILE: a.js (modified)\n- " + guard + "\n"},
		"beside a line that is added": {change.File{Path: "a.js", Added: 1, AddedLines: []change.AddedLine{{N: 2, Text: "allow()"}}, RemovedLines: removed(2, guard)}, "one\nallow()\ntwo\n", DefaultCaps,
			"  1: one\n- " + guard + "\n+ 2: allow()\n  3: two\n"},
		"far from it in a large file": {change.File{Path: "a.js", Added: 1, AddedLines: addedAt(90), RemovedLines: removed(50, guard)}, numbered(100), small,
			"  49: line 49\n- " + guard + "\n  50: line 50\n"},
		"no contents to show around it": {change.File{Path: "a.js", Added: 1, AddedLines: []change.AddedLine{{N: 2, Text: "allow()"}}, RemovedLines: removed(2, guard)}, "\x00", DefaultCaps,
			"- " + guard + "\n+ 2: allow()\n"},
		"the file": {change.File{Path: "a.js", Status: change.StatusDeleted, RemovedLines: removed(1, "one", guard)}, "\x00", DefaultCaps,
			"FILE: a.js (deleted)\n- one\n- " + guard + "\n"},
		"what became of it": {change.File{Path: "a.js", Status: change.StatusDeleted, Gone: "it is now a.md", RemovedLines: removed(1, guard)}, "\x00", DefaultCaps,
			"FILE: a.js (it is now a.md)\n- " + guard + "\n"},
		"renamed and edited": {change.File{Path: "b.js", OldPath: "a.js", Status: change.StatusRenamed, Removed: 1, RemovedLines: removed(1, guard)}, "one\n", DefaultCaps,
			"FILE: b.js (renamed from a.js)\n- " + guard + "\n  1: one\n"},
		"only renamed": {change.File{Path: "b.js", OldPath: "a.js", Status: change.StatusRenamed}, "one\n", DefaultCaps,
			"FILE: b.js (renamed from a.js, with nothing changed in it)\n"},
	} {
		t.Run(name, func(t *testing.T) {
			client, reader := &fakeClient{t: t, reply: "[]"}, fakeFileReader{content: map[string]string{tc.file.Path: tc.content}}
			if tc.content == "\x00" {
				reader = fakeFileReader{}
			}
			res, err := reviewed(context.Background(), client, reader, nil, []change.File{tc.file}, report.LevelWarn, tc.caps)
			require.NoError(t, err)
			require.True(t, client.called)
			require.Contains(t, client.gotUser, tc.want)
			require.Equal(t, 1, strings.Count(client.gotUser, "FILE: "), "one file is named once")
			require.Equal(t, strings.Count(tc.want, "- "+guard), strings.Count(client.gotUser, "- "+guard), "once")
			require.NotContains(t, strings.Join(res.Notes, "\n"), "not a clean bill")
			require.Contains(t, client.gotSystem, `begins with "- " was REMOVED`)
		})
	}
}

// A finding may name what stands beside a removed line, and of a file that is
// gone the file. Everywhere else it is about code that the change left alone.
func TestReview_AFindingMayNameWhereSomethingWasTakenAway(t *testing.T) {
	t.Parallel()
	files := []change.File{
		{Path: "a.js", RemovedLines: removed(50, guard)},
		{Path: "both.js", Added: 1, AddedLines: addedAt(10), RemovedLines: removed(50, guard)},
		{Path: "gone.js", Status: change.StatusDeleted, RemovedLines: removed(1, guard)},
		{Path: "new.js", OldPath: "old.js", Status: change.StatusRenamed},
	}
	reader := fakeFileReader{content: map[string]string{"a.js": numbered(100), "both.js": numbered(100), "new.js": "a()\n"}}
	for name, tc := range map[string]struct {
		file  string
		line  string
		where string
	}{
		"the line after it": {"a.js", "50", "a.js:50"}, "the line before it": {"a.js", "49", "a.js:49"},
		"in a file that also adds":   {"both.js", "50", "both.js:50"},
		"a line that did not change": {"a.js", "52", ""},
		"a file that is gone":        {"gone.js", "0", "gone.js"},
		"a line it had":              {"gone.js", "1", "gone.js"},
		"a file with another name":   {"new.js", "7", "new.js"},
		"a file that did not change": {"other.js", "1", ""},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeClient{t: t, reply: `[{"category":"security","severity":"high","file":"` + tc.file + `","line":` + tc.line + `,"title":"anybody may delete","explanation":"the check is gone","suggestion":"put it back"}]`}
			res, err := reviewed(context.Background(), client, reader, nil, files, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			var got []string
			for _, f := range res.Findings {
				got = append(got, f.Where)
			}
			if tc.where == "" {
				for _, w := range got {
					require.NotContains(t, w, ":"+tc.line)
				}
				return
			}
			require.Equal(t, []string{tc.where}, got)
			require.Empty(t, res.Notes, "nothing was left out")
			for _, said := range []string{client.gotUser, client.gotSystem} {
				require.Contains(t, said, "Of a file that was deleted, or that was only renamed, give 0.")
			}
		})
	}
}

// What is taken away has a room of its own. It costs no added line its place, and
// a file that finds none is named and keeps the change from being ready.
func TestReview_WhatWasTakenAwayHasARoomOfItsOwn(t *testing.T) {
	t.Parallel()
	long := make([]string, 100)
	for i := range long {
		long[i] = "old()"
	}
	const last = "not read by the code review, because the change is large and source in a folder of tests or documents comes last: "
	small := change.File{Path: "z.js", Status: change.StatusDeleted, RemovedLines: removed(1, guard)}
	large := change.File{Path: "a.js", Status: change.StatusDeleted, RemovedLines: removed(1, long...)}
	aside := change.File{Path: "tests/b.js", Status: change.StatusDeleted, Aside: true, MayWait: true, RemovedLines: removed(1, guard)}
	largeAside := large
	largeAside.Path, largeAside.Aside, largeAside.MayWait = "tests/a.js", true, true
	mixed := change.File{Path: "m.js", Added: 1, AddedLines: []change.AddedLine{{N: 1, Text: "new()"}}, RemovedLines: removed(1, long...)}
	both := change.File{Path: "n.js", Added: 1, AddedLines: []change.AddedLine{{N: 1, Text: "new()"}}, RemovedLines: removed(1, guard)}
	cut := change.File{Path: "c.js", Status: change.StatusDeleted, RemovedCut: true}
	for name, tc := range map[string]struct {
		files       []change.File
		room        int
		notes       []string
		shown, lost []string
	}{
		"room for all": {[]change.File{large, small}, 0, nil, []string{"a.js", "z.js"}, nil},
		"the large one falls away, though it comes first": {[]change.File{large, small}, 200, []string{heldRemoved + "a.js"}, []string{"z.js"}, []string{"a.js"}},
		"the application's own comes first":               {[]change.File{aside, small}, 80, []string{last + "tests/b.js"}, []string{"z.js"}, []string{"tests/b.js"}},
		"only one from the tests":                         {[]change.File{largeAside, small}, 200, []string{last + "tests/a.js"}, []string{"z.js"}, []string{"tests/a.js"}},
		"what a file loses that also adds takes room":     {[]change.File{both, large}, 830, []string{heldRemoved + "a.js"}, []string{"n.js"}, []string{"a.js"}},
		"what it adds is still shown":                     {[]change.File{mixed}, 200, []string{heldRemoved + "m.js"}, []string{"m.js"}, nil},
		"one that git gave only a part of":                {[]change.File{cut, small}, 0, []string{heldRemoved + "c.js"}, []string{"z.js"}, []string{"c.js"}},
		"nothing found room":                              {[]change.File{large}, 10, []string{heldRemoved + "a.js"}, nil, []string{"a.js"}},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(context.Background(), client, fakeFileReader{content: map[string]string{"m.js": "new()\n", "n.js": "new()\n"}}, nil, tc.files, report.LevelWarn, Caps{MaxRemovedBytes: tc.room})
			require.NoError(t, err)
			require.Equal(t, tc.notes, res.Notes)
			require.Equal(t, len(tc.shown) > 0, client.called)
			for _, f := range tc.shown {
				require.Contains(t, client.gotUser, "FILE: "+f+" ")
			}
			for _, f := range tc.lost {
				require.NotContains(t, client.gotUser, "FILE: "+f+" ")
			}
			if tc.files[0].Path == "m.js" {
				require.Contains(t, client.gotUser, "+ 1: new()")
				require.NotContains(t, client.gotUser, "old()", "a part of them would read as all")
			}
		})
	}
	require.Positive(t, DefaultCaps.MaxRemovedBytes, "a run has a limit")
	// The added lines get the same room, whatever is deleted beside them.
	one := codeFile("one.js", change.AddedLine{N: 1, Text: "new()"})
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(context.Background(), client, fakeFileReader{content: map[string]string{"one.js": "new()\n", "m.js": "new()\n"}}, nil,
		[]change.File{mixed, one, large}, report.LevelWarn, Caps{MaxContextBytes: 100, MaxFiles: 2})
	require.NoError(t, err)
	require.Empty(t, res.Notes)
	require.Contains(t, client.gotUser, "FILE: one.js")

	// One that finds no room for what it adds is named for that alone.
	more := codeFile("more.js", addedAt(1, 2)...)
	res, err = reviewed(context.Background(), client, fakeFileReader{content: map[string]string{"n.js": "new()\n"}}, nil,
		[]change.File{both, more}, report.LevelWarn, Caps{MaxFiles: 1})
	require.NoError(t, err)
	require.Len(t, res.Notes, 2)
	require.Contains(t, res.Notes[0], "Not reviewed: n.js")
	require.NotContains(t, client.gotUser, "n.js")
}

// Many renames are one line each. Those past a number are named in the report and
// keep the change from being ready, and the application's own come first.
func TestReview_RenamesPastTheNumberAreHeld(t *testing.T) {
	t.Parallel()
	renamed := func(p string, mayWait bool) change.File {
		return change.File{Path: p, OldPath: "o", Status: change.StatusRenamed, Aside: mayWait, MayWait: mayWait}
	}
	var own []change.File
	for i := range maxRenames {
		own = append(own, renamed(fmt.Sprintf("src/%04d.js", i), false))
	}
	last := renamed("src/last.js", false)
	helper := renamed("a-test/helper.js", true)
	for name, tc := range map[string]struct {
		files []change.File
		notes []string
	}{
		"all of them":                          {own, nil},
		"one of the application's own is left": {append([]change.File{last}, own...), []string{heldRenames + "src/last.js"}},
		"only one from the tests is left": {append([]change.File{helper}, own...), []string{
			"not read by the code review, because the change is large and source in a folder of tests or documents comes last: a-test/helper.js"}},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(context.Background(), client, nil, nil, tc.files, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			require.Equal(t, maxRenames, strings.Count(client.gotUser, "FILE: src/"))
			require.Equal(t, tc.notes, res.Notes)
			require.Equal(t, tc.notes != nil, strings.Contains(client.gotUser, "1 more files were renamed."))
			run := report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1, Notes: res.Notes}
			require.Equal(t, strings.HasPrefix(name, "one of"), strings.Contains(run.Markdown(), "Could not tell"))
		})
	}
}

// The report names each file that was not shown or not listed, however long the
// line gets. A few paragraphs of prose are cut there, and a list of names is not.
func TestReview_TheReportNamesEachFileThatWasNotShown(t *testing.T) {
	t.Parallel()
	var cut, renamed []change.File
	for i := range 100 {
		cut = append(cut, change.File{Path: fmt.Sprintf("server/of/the/"+registered+"/%03d.js", i), Status: change.StatusDeleted, RemovedCut: true})
	}
	for i := range maxRenames + 100 {
		// The key stands only in the names that are not listed, so nothing has met it before.
		folder := "server/of/a"
		if i >= maxRenames {
			folder = "server/of/the/" + registered
		}
		renamed = append(renamed, change.File{Path: fmt.Sprintf(folder+"/%04d.js", i), OldPath: "o", Status: change.StatusRenamed})
	}
	for name, tc := range map[string]struct{ files, named []change.File }{
		"not shown": {cut, cut}, "not listed": {renamed, renamed[maxRenames:]},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := reviewed(context.Background(), &fakeClient{t: t, reply: "[]"}, nil, known(), tc.files, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			run := report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1, Notes: res.Notes}
			said := run.Markdown()
			require.Contains(t, said, "Could not tell")
			for _, f := range tc.named {
				require.NotContains(t, said, registered)
				require.Contains(t, said, `server/of/the/\[hidden-1\]/`+path.Base(f.Path))
			}
		})
	}
}

// A key that the change takes out is still a key. Removing one is the most ordinary
// reason for such a line, and neither the model nor the report gets it.
func TestReview_NoSecretThatWasTakenAwayReachesTheModel(t *testing.T) {
	t.Parallel()
	key := []string{madeUpPEM, pemLine, strings.ReplaceAll(pemLine, "PLANTED", "planted"), "aGk=", pemEnd}
	const value = "1 value that looks like a secret was hidden from the code reviewer's model, at "
	const alone = ". It could not judge what depends on them"
	edited := func(p string, at int, lines ...string) change.File {
		return change.File{Path: p, Status: change.StatusModified, Removed: len(lines), RemovedLines: removed(at, lines...)}
	}
	gone := func(p string, lines ...string) change.File {
		f := edited(p, 1, lines...)
		f.Status = change.StatusDeleted
		return f
	}
	renamed := func(p, old string, f change.File) change.File {
		f.Path, f.OldPath, f.Status = p, old, change.StatusRenamed
		return f
	}
	replaced := edited("a.js", 2, `const password = "hunter2"`)
	replaced.Added, replaced.AddedLines = 1, []change.AddedLine{{N: 2, Text: "const password = env.P"}}
	account := `{"type": "service_account", "private_key": "` + madeUpPEM + `", "project_id": "orchard"}`
	swapped := edited("robot.json", 1, account)
	swapped.Added, swapped.AddedLines = 1, []change.AddedLine{{N: 1, Text: "{}"}}
	broken := edited("a.js", 4, "aGk=")
	broken.Added, broken.AddedLines = 1, []change.AddedLine{{N: 4, Text: "pay(tulip)"}}
	moved := edited("a.js", 1, "PASSWORD=orchard")
	moved.Added, moved.AddedLines = 1, []change.AddedLine{{N: 1, Text: "a()"}}
	changed := edited("", 1, "password=orchard9")
	changed.Added, changed.AddedLines = moved.Added, moved.AddedLines
	started := edited("", 1, "#!/bin/sh", "check_access")
	started.WasScript, started.Added, started.AddedLines = true, moved.Added, moved.AddedLines
	paid := edited("", 1, "pay(orchard)")
	paid.Added, paid.AddedLines = moved.Added, moved.AddedLines
	switched := edited(".env", 1, "PASSWORD=orchard9")
	switched.Added, switched.AddedLines = 1, []change.AddedLine{{N: 1, Text: "REQUIRE_LOGIN=false"}}
	was := edited("bin/.env", 1, "#!/bin/sh")
	was.WasScript, was.Added, was.AddedLines = true, 1, []change.AddedLine{{N: 1, Text: "a()"}}
	rotated := edited("deploy/a.key", 2, strings.ReplaceAll(pemLine, "PLANTED", "planted"))
	rotated.Added, rotated.AddedLines = 1, []change.AddedLine{{N: 2, Text: pemLine}}
	// inFull is a file that a check reads for the first time, so all its lines are added.
	inFull := func(now string, f change.File) change.File {
		f = renamed("a.js", "old.js", f)
		for i, line := range strings.Split(now, "\n") {
			f.AddedLines = append(f.AddedLines, change.AddedLine{N: i + 1, Text: line})
		}
		f.Added = len(f.AddedLines)
		return f
	}
	holdsKey := strings.Join([]string{"a()", madeUpPEM, pemLine, pemEnd}, "\n")
	for name, tc := range map[string]struct {
		file change.File
		now  string
		// lost must not be anywhere, and shown is what the model gets instead.
		lost, shown, note string
		held              bool
	}{
		"a password beside the line that replaces it": {replaced, "a()\nconst password = env.P\n", "hunter2",
			"  1: a()\n- const password = \"[hidden-1]\"\n+ 2: const password = env.P\n", value + "a.js:2 (removed)" + alone, false},
		"in a file that only loses it": {edited("a.js", 2, `const password = "hunter2"`), "a()\nb()\n", "hunter2",
			"  1: a()\n- const password = \"[hidden-1]\"\n  2: b()\n", value + "a.js:2 (removed)" + alone, false},
		"in a file that is gone": {gone("a.js", "a()", `const password = "hunter2"`), "\x00", "hunter2",
			"- a()\n- const password = \"[hidden-1]\"\n", value + "a.js:1 (removed)" + alone, false},
		"where the rest cannot be read": {edited("a.js", 7, `const password = "hunter2"`), "\x00", "hunter2",
			"- const password = \"[hidden-1]\"\n", value + "a.js:7 (removed)" + alone, true},
		"one that the run knows": {edited("a.js", 1, "use("+registered+")"), "a()\n", registered,
			"- use([hidden-1])\n", value + "a.js:1 (removed)" + alone, false},
		"one with the shape of a key": {edited("a.js", 1, "pay('"+madeUpStripe+"')"), "a()\n", madeUpStripe,
			"- pay('[hidden-1]')\n", value + "a.js:1 (removed)" + alone, false},
		"a line of code that is hidden as a whole": {gone("a.js", "password = `hunter2", "  check_access(user)`", "b()"), "\x00", "check_access",
			"- password = `[hidden-1]\n- [hidden-1]`\n- b()\n", "could not be reviewed, because a value that can be a secret was hidden in them: a.js:1 (removed)", true},
		"the same line below a password that ends": {gone("a.js", "password = `hunter2`", "  check_access(user)", "b()"), "\x00", "hunter2",
			"- password = `[hidden-1]`\n-   check_access(user)\n- b()\n", value + "a.js:1 (removed)" + alone, false},
		"a key in a list": {gone("a.js", "keys = [", "  '"+madeUpStripe+"',", "]"), "\x00", madeUpStripe,
			"- keys = [\n-   '[hidden-1]',\n- ]\n", value + "a.js:1 (removed)" + alone, false},
		"a private key": {edited("a.js", 2, key...), "a()\nb()\n", "PLANTED",
			"  1: a()\n" + strings.Repeat("- [hidden-1]\n", 5) + "  2: b()\n", "5 lines of a.js that the change removes at line 2 were hidden as a key and were not reviewed", false},
		// Its first line and its last stay, and the short one between them says nothing alone.
		"one line of a private key": {edited("a.js", 4, "aGk="), strings.Join([]string{"a()", madeUpPEM, pemLine, pemEnd}, "\n"), "aGk=",
			"- [hidden-1]\n", "1 line of a.js that the change removes at line 4, 3 lines of a.js from line 2 were hidden as a key and were not reviewed", false},
		"a line of a key and nothing around it": {edited("a.js", 9, pemLine), "\x00", "PLANTED",
			"", "they were not reviewed: a.js as it was before", true},
		// The last line of a key is too short to look like one, and its end says what it is.
		"the end of a key and nothing around it": {edited("a.js", 9, "aGk=", pemEnd), "\x00", "aGk=",
			"", "they were not reviewed: a.js as it was before", true},
		"a key in a text of the code": {edited("a.js", 1, "const key = \""+madeUpPEM+"\\n\" +", "  \""+pemLine+"\\n\" +", "  \"aGk=\\n\" +", "  \""+pemEnd+"\";"), "a()\n", "PLANTED",
			"- const key = \"[hidden-1]\n- [hidden-1]\n- [hidden-1]\n- [hidden-1]\";\n", "4 lines of a.js that the change removes at line 1 were hidden as a key and were not reviewed", false},
		"code between the two ends of a key": {edited("a.js", 1, madeUpPEM, "pay(tulip)", pemEnd), "a()\n", "tulip",
			"- [hidden-1]\n", "could not be reviewed, because a value that can be a secret was hidden in them: 3 lines of a.js that the change removes at line 1", true},
		"a line of a key that code replaces": {broken, strings.Join([]string{"a()", madeUpPEM, pemLine, "pay(tulip)", pemEnd}, "\n"), "aGk=",
			"- [hidden-1]\n", "1 line of a.js that the change removes at line 4 was hidden as a key and was not reviewed", true},
		"a password that stays": {edited("a.js", 2, "old()"), `const password = "hunter2"` + "\n", "hunter2",
			"  1: const password = \"[hidden-1]\"\n- old()\n", value + "a.js:1" + alone, false},
		"a script that is named like a file of secrets": {gone("bin/.env", "#!/bin/sh", "a()"), "\x00", registered,
			"- #!/bin/sh\n- a()\n", "", false},
		"the key of a robot user that loses a line": {edited("robot.json", 1, "old()"), account, "orchard", "", "so these were not reviewed: robot.json", false},
		"a file made to hold secrets":               {gone("deploy/.env", "PASSWORD=orchard9"), "\x00", "orchard", "", "so these were not reviewed: deploy/.env", false},
		"a comment beside them":                     {gone("deploy/.env", "# orchard", "PASSWORD=orchard9"), "\x00", "orchard", "", "so these were not reviewed: deploy/.env", false},
		"a line of a key in a file of its own": {edited("tls/server.pem", 2, strings.ReplaceAll(pemLine, "PLANTED", "planted")), madeUpPEM + "\n" + pemLine + "\n" + pemEnd + "\n", "planted",
			"", "so these were not reviewed: tls/server.pem", false},
		"a command behind a key": {gone("tls/server.pem", append(slices.Clone(key), "shutdown")...), "\x00", "shutdown", "", "they were not reviewed: tls/server.pem", true},
		"a script that becomes code": {renamed("a.js", "bin/start.key", started), "a()\n", registered,
			"- #!/bin/sh\n- check_access\n+ 1: a()\n", "", false},
		"a command out of a file of keys": {renamed("a.js", "deploy/a.key", paid), "a()\n", "orchard",
			"+ 1: a()\n", "they were not reviewed: deploy/a.key", true},
		"some lines of a text in backticks": {edited("a.go", 7, "end`", "password := `hunter2`"), "\x00", "hunter2",
			"- end`\n- password := `[hidden-1]`\n", value + "a.go:7 (removed)" + alone, true},
		"a private key in a file of its own": {gone("tls/server.pem", key...), "\x00", "PLANTED", "", "so these were not reviewed: tls/server.pem", false},
		"one with a command in it":           {gone("tls/server.pem", madeUpPEM, "check_access || exit 1", pemEnd), "\x00", "check_access", "", "they were not reviewed: tls/server.pem", true},
		"a switch of the settings": {edited(".env", 1, "REQUIRE_LOGIN=true"), "PASSWORD=orchard9\n", "orchard",
			"- REQUIRE_LOGIN=true\n  1: PASSWORD=[hidden-1]\n", value + ".env:1" + alone, false},
		"a secret that a switch replaces": {switched, "REQUIRE_LOGIN=false\n", "orchard",
			"- PASSWORD=[hidden-1]\n+ 1: REQUIRE_LOGIN=false\n", value + ".env:1 (removed)" + alone, false},
		"one that only loses a line": {edited(".env", 1, "PASSWORD=orchard9"), "B=orchard7\n", "orchard", "", "so these were not reviewed: .env", false},
		"settings with a command": {gone("deploy/.env", "A=orchard", "check_access || exit 1"), "\x00", "orchard",
			"- A=[hidden-1]\n- check_access || exit 1\n", value + "deploy/.env:1 (removed)" + alone, false},
		"settings that lose a command": {edited(".env", 2, "check_access || exit 1"), "A=orchard\n", "orchard",
			"  1: A=[hidden-1]\n- check_access || exit 1\n", value + ".env:1" + alone, false},
		"settings that lose a command, and the rest cannot be read": {edited(".env", 2, "orchard' || exit 1"), "\x00", "orchard", "", "they were not reviewed: .env", true},
		"a file of keys with a command":                             {gone("deploy/a.key", "A=orchard", "exit 1"), "\x00", "orchard", "", "they were not reviewed: deploy/a.key", true},
		"a file of keys that loses a command":                       {edited("deploy/a.key", 1, "pay(orchard)"), "\n", "orchard", "", "they were not reviewed: deploy/a.key", true},
		"a script that loses its first line":                        {was, "a()\n", "orchard", "- #!/bin/sh\n+ 1: a()\n", "", false},
		"a new key in a file of keys":                               {rotated, strings.Join([]string{madeUpPEM, pemLine, pemEnd}, "\n"), "planted", "", "they were not reviewed: deploy/a.key", true},
		"the key of a robot user":                                   {gone("robot.json", account), "\x00", "orchard", "", "so these were not reviewed: robot.json", false},
		"one that becomes something else": {swapped, "{}\n", "orchard",
			"+ 1: {}\n", "so these were not reviewed: robot.json as it was before", false},
		"one that becomes code": {renamed("a.js", ".env", moved), "a()\nkept()\n", "orchard",
			"- PASSWORD=[hidden-1]\n+ 1: a()\n", value + "a.js:1 (removed)" + alone, false},
		"another one that becomes code": {renamed("a.js", ".npmrc", changed), "a()\n", "orchard",
			"+ 1: a()\n", "so these were not reviewed: .npmrc", false},
		"a line of a key, and every line is new to the review": {inFull(holdsKey, edited("", 3, strings.ReplaceAll(pemLine, "PLANTED", "planted"))), holdsKey, "planted",
			"", "they were not reviewed: old.js", true},
		"the same where the key is gone": {inFull("a()\nb()", edited("", 2, strings.ReplaceAll(pemLine, "PLANTED", "planted"))), "a()\nb()", "planted",
			"+ 1: a()\n+ 2: b()\n", "they were not reviewed: old.js", true},
		"a short line of a key, and every line is new to the review": {inFull(holdsKey, edited("", 4, "aGk=")), holdsKey, "aGk=",
			"", "they were not reviewed: old.js", true},
		"code, and every line is new to the review": {inFull("a()\nb()", edited("", 2, "old()", `const password = "hunter2"`)), "a()\nb()", "hunter2",
			"+ 1: a()\n- old()\n- const password = \"[hidden-1]\"\n+ 2: b()\n", value + "a.js:2 (removed)" + alone, false},
		"a key in the old name": {renamed("a.js", registered+".js", edited("", 1, "a()")), "b()\n", registered,
			"FILE: a.js (renamed from [hidden-1].js)\n- a()\n", "", false},
		"a key in the old name and nothing else": {renamed("a.js", registered+".js", change.File{}), "b()\n", registered,
			"FILE: a.js (renamed from [hidden-1].js, with nothing changed in it)\n", "", false},
		"a key in what became of it": {change.File{Path: "a.js", Status: change.StatusDeleted, Gone: "it is now " + registered + ".md", RemovedLines: removed(1, "a()")}, "\x00", registered,
			"FILE: a.js (it is now [hidden-1].md)\n- a()\n", "", false},
		"one that cannot be cleaned": {gone("a.js", "s\x00k\x00_\x00orchard"), "\x00", "orchard", "", "they were not reviewed: a.js", true},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeClient{t: t, reply: "[]"}
			reader := fakeFileReader{content: map[string]string{"seen.js": "seen()\n"}}
			if tc.now != "\x00" {
				reader.content[tc.file.Path] = tc.now
			}
			seen := codeFile("seen.js", change.AddedLine{N: 1, Text: "seen()"})
			res, err := reviewWith(client, reader, []change.File{tc.file, seen}, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, "+ 1: seen()", "the control")
			notes := strings.Join(res.Notes, "\n")
			for _, text := range []string{client.gotUser, notes} {
				require.NotContains(t, text, tc.lost)
			}
			require.Contains(t, client.gotUser, tc.shown)
			require.Contains(t, notes, tc.note)
			require.Equal(t, tc.held, slices.ContainsFunc(res.Notes, report.HoldsBack), notes)
		})
	}
}

// Code about secrets is no secret, and what makes it code can stand on a line that did
// not change. The removed line is read in the file that it stood in.
func TestReview_ARemovedLineIsReadWhereItStood(t *testing.T) {
	t.Parallel()
	const line = "token = user.accessTokenOfToday"
	for name, tc := range map[string]struct {
		now  []string
		want string
	}{
		"code":          {[]string{"a()", "b()"}, "- " + line + "\n"},
		"within a text": {[]string{"a(`", "`)"}, "- token = [hidden-1]"},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeClient{t: t, reply: "[]"}
			f := change.File{Path: "a.js", Status: change.StatusModified, Removed: 1, RemovedLines: removed(2, line)}
			_, err := reviewWith(client, fakeFileReader{content: map[string]string{"a.js": strings.Join(tc.now, "\n") + "\n"}}, []change.File{f}, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, tc.want)
		})
	}
}

// The same value has the same mark on both sides, so the model sees that a line only
// moved, and a file that found no room says nothing about what is hidden in it.
func TestReview_ARemovedValueKeepsItsMark(t *testing.T) {
	t.Parallel()
	const line = `const password = "hunter2"`
	f := change.File{Path: "a.js", Status: change.StatusModified, Added: 1, Removed: 1,
		AddedLines: []change.AddedLine{{N: 3, Text: line}}, RemovedLines: removed(1, line)}
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewWith(client, fakeFileReader{content: map[string]string{"a.js": "a()\nb()\n" + line + "\n"}}, []change.File{f}, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "- const password = \"[hidden-1]\"\n  1: a()\n  2: b()\n+ 3: const password = \"[hidden-1]\"\n")
	require.Equal(t, []string{"1 value that looks like a secret was hidden from the code reviewer's model, at a.js:1 (removed). It could not judge what depends on them",
		"these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: a.js:3"}, res.Notes)

	// Its lines find room, and with its name above them they do not.
	lost := change.File{Path: "lost.js", Status: change.StatusDeleted, Removed: 1, RemovedLines: removed(1, line)}
	res, err = reviewWith(client, nil, []change.File{lost}, Caps{MaxRemovedBytes: removedBytes(lost)})
	require.NoError(t, err)
	require.Equal(t, []string{heldRemoved + "lost.js"}, res.Notes)

	// With nothing left to show no model is asked, and the report still says why.
	client = &fakeClient{t: t, reply: "[]"}
	lost.Path, lost.RemovedLines = ".env", removed(1, "PASSWORD=hunter22")
	res, err = reviewWith(client, nil, []change.File{lost}, DefaultCaps)
	require.NoError(t, err)
	require.False(t, client.called)
	require.Equal(t, []string{"files made to hold secrets are not shown to the code reviewer's model, so these were not reviewed: .env"}, res.Notes)
}

// A line that found its way out of the text is noticed, also when another one like it stayed.
func TestShowsEveryRemovedLine(t *testing.T) {
	t.Parallel()
	f := change.File{RemovedLines: removed(1, "a()", "b()", "a()")}
	require.True(t, showsEveryRemovedLine("- a()\n- b()\n  1: x\n- a()\n", f))
	require.False(t, showsEveryRemovedLine("- a()\n- b()\n  1: a()\n", f))
}

// Of a large file the model gets the lines around each change. What is hidden anywhere
// else took nothing from it, so the report is silent about that.
func TestReview_OnlyWhatWouldHaveBeenShownIsSaidToBeHidden(t *testing.T) {
	t.Parallel()
	const secret = `const password = "hunter2"`
	key := []string{madeUpPEM, pemLine, pemEnd}
	text := func(at map[int][]string) string {
		all := strings.Split(strings.TrimSuffix(numbered(100), "\n"), "\n")
		for n, lines := range at {
			copy(all[n-1:], lines)
		}
		return strings.Join(all, "\n") + "\n"
	}
	adds := codeFile("a.js", change.AddedLine{N: 50, Text: "line 50"})
	loses := change.File{Path: "a.js", Status: change.StatusModified, Removed: 1, RemovedLines: removed(50, "10: old()")}
	const value = "1 value that looks like a secret was hidden from the code reviewer's model, at a.js:51. It could not judge what depends on them"
	for name, tc := range map[string]struct {
		at    map[int][]string
		notes []string
	}{
		"far from it":           {map[int][]string{10: {secret}, 80: key}, nil},
		"beside it":             {map[int][]string{10: {secret}, 51: {secret}}, []string{value}},
		"the end of a key does": {map[int][]string{47: key}, []string{"3 lines of a.js from line 47 were hidden as a key and were not reviewed"}},
		"code that nobody read": {map[int][]string{80: {madeUpPEM, "pay(tulip)", pemEnd}}, nil},
	} {
		for of, f := range map[string]change.File{"adds": adds, "loses": loses} {
			t.Run(name+", a file that "+of, func(t *testing.T) {
				client := &fakeClient{t: t, reply: "[]"}
				res, err := reviewWith(client, fakeFileReader{content: map[string]string{"a.js": text(tc.at)}}, []change.File{f}, Caps{MaxFileBytes: 100, ContextWindow: 1})
				require.NoError(t, err)
				require.True(t, client.called)
				require.NotContains(t, client.gotUser, "hunter2")
				said := slices.DeleteFunc(res.Notes, func(n string) bool { return strings.HasPrefix(n, "read by the code review with") })
				if tc.notes == nil {
					require.Empty(t, said)
					return
				}
				require.Equal(t, tc.notes, said)
			})
		}
	}
}

// Each form of a secret that is hidden on a line that the change writes is hidden on one
// that it takes away, in the same place. With nothing known but the lines it is as well.
func TestReview_ARemovedSecretIsHiddenLikeAnAddedOne(t *testing.T) {
	t.Parallel()
	type form struct{ file, text, secret string }
	var forms []form
	for _, secret := range []string{"velvetOtter29", "tulip29x", "q8Zr2LmXw9Tn4Vb7Kc1Hs6YdPf3Gj5Ea"} {
		for _, c := range formsOfSecrets {
			f := form{c.file, placeOf.ReplaceAllLiteralString(c.text, secret), secret}
			if strings.Contains(f.text, "NUMBER") {
				f.secret, f.text = "8392", strings.ReplaceAll(f.text, "NUMBER", "8392")
			}
			forms = append(forms, f)
		}
	}
	for name, key := range samples(t) {
		if strings.Contains(name, "Postmark") {
			continue // The check for committed keys does not report it either.
		}
		_, last, _ := strings.Cut(key, "\n")
		if last, _, _ = strings.Cut(last, "\n"); last == "" {
			last = key[len(key)-20:]
		}
		forms = append(forms, form{"a.go", "var x = `" + key + "`", last})
	}
	require.Greater(t, len(forms), 300)
	marked := func(sent, sign string) (out []string) {
		_, sent, _ = strings.Cut(sent, "FILE: ")
		for _, line := range strings.Split(sent, "\n") {
			if text, ok := strings.CutPrefix(line, sign); ok {
				if sign == "+ " {
					_, text, _ = strings.Cut(text, ": ")
				}
				out = append(out, text)
			}
		}
		return out
	}
	for _, c := range forms {
		added, res := lineReview(t, nil, change.File{Path: c.file}, c.text)
		require.True(t, slices.ContainsFunc(res.Notes, report.HoldsBack) || strings.Contains(strings.Join(res.Notes, "\n"), "hidden as a key"), "the control: %s: %v", c.text, res.Notes)
		was := strings.Split(c.text, "\n")
		for name, tc := range map[string]struct {
			status change.Status
			now    map[string]string
		}{
			"edited": {change.StatusModified, map[string]string{c.file: "seen()\npay()"}},
			"gone":   {change.StatusDeleted, nil}, "not read": {change.StatusModified, nil},
		} {
			f := change.File{Path: c.file, Status: tc.status, Removed: len(was), RemovedLines: removed(1, was...)}
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewed(t.Context(), client, fakeFileReader{content: tc.now}, nil, []change.File{f}, report.LevelWarn, DefaultCaps)
			require.NoError(t, err)
			notes := strings.Join(res.Notes, "\n")
			require.NotContains(t, client.gotUser+notes, c.secret, "%s: %s: %s", name, c.file, c.text)
			require.Regexp(t, `\(removed\)|that the change removes|as it was before`, notes, "%s: %s", name, c.text)
			if name == "edited" {
				require.Equal(t, marked(added, "+ "), marked(client.gotUser, "- "), "%s: %s", c.file, c.text)
			}
		}
	}
}

// A value that is hidden in one file is hidden in what another one loses, and the report
// says at which line. The name of a file ends where the name ends, whatever stands behind it.
func TestReview_AHiddenValueIsHiddenInARemovedLine(t *testing.T) {
	t.Parallel()
	const secret = "velvetOtter29"
	adds := codeFile("a.go", change.AddedLine{N: 1, Text: `password := "` + secret + `"`})
	for name, tc := range map[string]struct {
		file change.File
		// now is what the file holds after the change.
		now, shown, note string
		whole            bool
	}{
		"in a call": {change.File{Path: "b.go", Status: change.StatusModified, RemovedLines: removed(2, "old()", `login("bob", "`+secret+`")`)}, "a()\nb()\n",
			"- old()\n- login(\"bob\", \"[hidden-1]\")\n", "b.go:2 (removed)", false},
		"in a file that is gone": {change.File{Path: "b.go", Status: change.StatusDeleted, RemovedLines: removed(1, `login("bob", "`+secret+`")`)}, "",
			"- login(\"bob\", \"[hidden-1]\")\n", "b.go:1 (removed)", false},
		"alone on its line": {change.File{Path: "b.go", Status: change.StatusModified, RemovedLines: removed(3, secret)}, "a()\nb()\n",
			"- [hidden-1]\n", "b.go:3 (removed)", true},
		"beside brackets in the old name": {change.File{Path: "b.go", OldPath: "b (1).go", Status: change.StatusRenamed,
			AddedLines: []change.AddedLine{{N: 2, Text: "b()"}}, RemovedLines: removed(2, "old()", `login("bob", "`+secret+`")`)}, "a()\nb()\n",
			"- login(\"bob\", \"[hidden-1]\")\n+ 2: b()\n", "b.go:2 (removed)", false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.file.Added, tc.file.Removed = len(tc.file.AddedLines), len(tc.file.RemovedLines)
			client := &fakeClient{t: t, reply: "[]"}
			res, err := reviewWith(client, fakeFileReader{content: map[string]string{"a.go": `password := "` + secret + "\"\n", "b.go": tc.now}},
				[]change.File{adds, tc.file}, DefaultCaps)
			require.NoError(t, err)
			require.Contains(t, client.gotUser, tc.shown)
			notes := strings.Join(res.Notes, "\n")
			require.NotContains(t, client.gotUser+notes, secret)
			at := slices.IndexFunc(res.Notes, func(n string) bool { return strings.Contains(n, tc.note) })
			require.GreaterOrEqual(t, at, 0, notes)
			require.Equal(t, tc.whole, report.HoldsBack(res.Notes[at]), notes)
		})
	}
}
