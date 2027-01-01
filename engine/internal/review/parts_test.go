package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/modelcall/modelcalltest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// partsClient answers each call by the files in it and keeps the files of each.
type partsClient struct {
	t      *testing.T
	answer func(files []string) (string, error)
	mu     sync.Mutex
	parts  [][]string
	texts  []string
}

var fileLine = regexp.MustCompile(`(?m)^FILE: (.+) \(\w+\)$`)

func (c *partsClient) Complete(_ context.Context, prompt modelcall.Safe) (string, error) {
	_, user := modelcalltest.Read(c.t, prompt)
	var files []string
	for _, m := range fileLine.FindAllStringSubmatch(user, -1) {
		files = append(files, m[1])
	}
	c.mu.Lock()
	c.parts, c.texts = append(c.parts, files), append(c.texts, user)
	c.mu.Unlock()
	if c.answer == nil {
		return "[]", nil
	}
	return c.answer(files)
}

// asked are the parts by their first file, since the calls run side by side.
func (c *partsClient) asked() [][]string {
	slices.SortFunc(c.parts, func(a, b []string) int { return strings.Compare(a[0], b[0]) })
	return c.parts
}

func askedIn(n int) string {
	return fmt.Sprintf("the code review asked the model in %d parts, each a call of its own, because the change is large", n)
}

// oneLine are files that add one line each, whose text is the same everywhere.
func linesOf(names ...string) []change.File {
	var out []change.File
	for _, n := range names {
		out = append(out, codeFile(n, change.AddedLine{N: 1, Text: "xx"}))
	}
	return out
}

func contentOf(files []change.File, text string) fakeFileReader {
	r := fakeFileReader{content: map[string]string{}}
	for _, f := range files {
		r.content[f.Path] = text
	}
	return r
}

func heldNotes(notes []string) []string {
	return slices.DeleteFunc(slices.Clone(notes), func(n string) bool { return !report.HoldsBack(n) })
}

// Whichever limit is reached, the next file begins the next part, and nothing is
// asked twice or left out before the fourth part is full.
func TestReview_AChangeThatDoesNotFitIsAskedInParts(t *testing.T) {
	t.Parallel()
	const held = "Not reviewed: "
	two := func(edit func(*Caps)) Caps { c := Caps{MaxParts: 4}; edit(&c); return c }
	byFiles := two(func(c *Caps) { c.MaxFiles = 2 })
	for name, tc := range map[string]struct {
		caps  Caps
		files string
		parts [][]string
		held  string
	}{
		"it fits":              {byFiles, "a b", [][]string{{"a", "b"}}, ""},
		"by files":             {byFiles, "e d c b a", [][]string{{"a", "b"}, {"c", "d"}, {"e"}}, ""},
		"by lines":             {two(func(c *Caps) { c.MaxLines = 2 }), "a b c", [][]string{{"a", "b"}, {"c"}}, ""},
		"by bytes":             {two(func(c *Caps) { c.MaxBytes = 5 }), "a b c", [][]string{{"a", "b"}, {"c"}}, ""},
		"by the text around":   {two(func(c *Caps) { c.MaxContextBytes = 60 }), "a b c", [][]string{{"a", "b"}, {"c"}}, ""},
		"four are full":        {byFiles, "a b c d e f g h", [][]string{{"a", "b"}, {"c", "d"}, {"e", "f"}, {"g", "h"}}, ""},
		"one more than four":   {byFiles, "a b c d e f g h i", [][]string{{"a", "b"}, {"c", "d"}, {"e", "f"}, {"g", "h"}}, "read the 8 highest-signal files of 9 and did not review the rest; a finding's absence on an unreviewed file is not a clean bill. " + held + "i"},
		"and by what's around": {two(func(c *Caps) { c.MaxContextBytes = 1 }), "a b c d e f", [][]string{{"a"}, {"b"}, {"c"}, {"d"}}, "did not send the remaining 2; a finding's absence on an unsent file is not a clean bill. Not sent: e, f"},
		"the order stays":      {Caps{MaxParts: 2, MaxFiles: 2, MaxContextBytes: 1}, "a b c", [][]string{{"a"}, {"b"}}, "Not sent: c"},
		"one part at most":     {Caps{MaxFiles: 1}, "a b", [][]string{{"a"}}, held + "b"},
	} {
		t.Run(name, func(t *testing.T) {
			files := linesOf(strings.Fields(tc.files)...)
			client := &partsClient{t: t}
			res, err := reviewed(context.Background(), client, contentOf(files, "xx\n"), nil, files, report.LevelWarn, tc.caps)
			require.NoError(t, err)
			require.True(t, res.Answered)
			require.Equal(t, tc.parts, client.asked())
			if len(tc.parts) > 1 {
				require.Contains(t, res.Notes, askedIn(len(tc.parts)), "the customer pays for each")
			} else {
				require.NotContains(t, strings.Join(res.Notes, "\n"), "parts, each a call")
			}
			if tc.held == "" {
				require.Empty(t, heldNotes(res.Notes))
				return
			}
			require.Len(t, heldNotes(res.Notes), 1)
			require.True(t, strings.HasSuffix(heldNotes(res.Notes)[0], tc.held), "%v", res.Notes)
		})
	}
}

// A file that fits in no part must not cost a call, and it is held.
func TestReview_AFileLargerThanAPartCostsNoCall(t *testing.T) {
	t.Parallel()
	big := codeFile("big.go", addedAt(1, 2, 3)...)
	caps := Caps{MaxParts: 4, MaxLines: 2}
	client := &partsClient{t: t}
	res, err := reviewed(context.Background(), client, nil, nil, append(linesOf("a", "b", "c"), big), report.LevelWarn, caps)
	require.NoError(t, err)
	require.Equal(t, [][]string{{"a", "b"}, {"c"}}, client.asked())
	require.Len(t, heldNotes(res.Notes), 1)
	require.Contains(t, heldNotes(res.Notes)[0], "the 3 highest-signal files of 4")
	require.Contains(t, heldNotes(res.Notes)[0], "Not reviewed: big.go")

	client = &partsClient{t: t}
	res, err = reviewed(context.Background(), client, nil, nil, []change.File{big}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.Empty(t, client.parts)
	require.False(t, res.Answered)
	require.Len(t, heldNotes(res.Notes), 1)
}

// A review of four parts takes as long as the slowest of them.
func TestReview_ThePartsAreAskedSideBySide(t *testing.T) {
	t.Parallel()
	var all sync.WaitGroup
	all.Add(4)
	together := make(chan struct{})
	go func() { all.Wait(); close(together) }()
	client := &partsClient{t: t, answer: func([]string) (string, error) {
		all.Done()
		select {
		case <-together:
			return "[]", nil
		case <-time.After(20 * time.Second):
			return "", errors.New("the other parts were not asked meanwhile")
		}
	}}
	res, err := reviewed(context.Background(), client, nil, nil, linesOf("a", "b", "c", "d"), report.LevelWarn, Caps{MaxParts: 4, MaxFiles: 1})
	require.NoError(t, err)
	require.Empty(t, res.Failed)
	require.Equal(t, []string{askedIn(4)}, res.Notes)
}

// The files of a part without an answer were read by nobody. What the other
// parts found stands.
func TestReview_APartWithoutAnAnswerIsHeldAndTheOthersCount(t *testing.T) {
	t.Parallel()
	overloaded := &StatusError{Status: 529, msg: "words of the provider"}
	const bug = `[{"file":%q,"line":1,"title":"off by one"}]`
	caps := Caps{MaxParts: 4, MaxFiles: 2, MaxFileBytes: 1}
	for name, tc := range map[string]struct {
		answer string
		err    error
		why    string
	}{
		"it failed":                  {"", overloaded, "the model call failed with HTTP 529"},
		"it answered something else": {"I will not", nil, "the model's answer was not the expected JSON"},
	} {
		t.Run(name, func(t *testing.T) {
			files := linesOf("a", "b", "c", "d", "e")
			client := &partsClient{t: t, answer: func(files []string) (string, error) {
				if files[0] == "c" {
					return tc.answer, tc.err
				}
				return fmt.Sprintf(bug, files[0]), nil
			}}
			res, err := reviewed(context.Background(), client, contentOf(files, "xx\n"), nil, files, report.LevelWarn, caps)
			require.NoError(t, err, "what the others found must not be lost")
			require.True(t, res.Answered)
			require.False(t, res.Incomplete)
			var where []string
			for _, f := range res.Findings {
				where = append(where, f.Where)
			}
			require.Equal(t, []string{"a:1", "e:1"}, where)
			require.Equal(t, []string{"part 2 of 3 of the code review reached no verdict, because " + tc.why +
				"; a finding's absence on its files is not a clean bill. Not reviewed: c, d"}, heldNotes(res.Notes))
			require.Contains(t, res.Notes, readAround(0, "a, b, e"), "nobody read c and d")
			if tc.err != nil {
				require.Equal(t, []error{tc.err}, res.Failed, "for the log")
			} else {
				require.Empty(t, res.Failed)
			}

			// With no answer at all there is no review.
			none := &partsClient{t: t, answer: func([]string) (string, error) { return tc.answer, tc.err }}
			res, err = reviewed(context.Background(), none, contentOf(files, "xx\n"), nil, files, report.LevelWarn, caps)
			require.ErrorIs(t, err, tc.err)
			require.True(t, res.Incomplete)
			require.False(t, res.Answered)
			require.Contains(t, res.Notes, askedIn(3), "they were paid for all the same")
			require.Equal(t, tc.err == nil, len(heldNotes(res.Notes)) == 1, "the caller says what a failed call means")
		})
	}
}

// A part says something about the files it was shown and about no other.
func TestReview_AFindingCountsOnlyForAFileOfItsOwnPart(t *testing.T) {
	t.Parallel()
	client := &partsClient{t: t, answer: func([]string) (string, error) {
		return `[{"file":"a","line":1,"title":"one"},{"file":"b","line":1,"title":"two"},{"file":"b","line":7,"title":"three"}]`, nil
	}}
	res, err := reviewed(context.Background(), client, nil, nil, linesOf("a", "b"), report.LevelWarn, Caps{MaxParts: 4, MaxFiles: 1})
	require.NoError(t, err)
	require.Len(t, res.Findings, 2)
	require.Equal(t, []string{"a:1", "b:1"}, []string{res.Findings[0].Where, res.Findings[1].Where})
	require.Contains(t, res.Notes, "the code reviewer's model returned findings that were left out: 3 named a file it was not shown; 1 sat on a line the change did not add")
}

// What a program wrote comes last, and that is all the comment does. The author of a
// change can write it, so a file with it that nobody read is held like any other.
func TestReview_GeneratedFilesComeLast(t *testing.T) {
	t.Parallel()
	const marked = "// Code generated by x. DO NOT EDIT.\nxx\n"
	generated := codeFile("0.gen.go", change.AddedLine{N: 2, Text: "xx"})
	inTests := generated
	inTests.Aside, inTests.MayWait = true, true
	fresh := codeFile("0.gen.go", change.AddedLine{N: 1, Text: "// Code generated by x. DO NOT EDIT."}, change.AddedLine{N: 2, Text: "xx"})
	fresh.Status = change.StatusAdded
	moved := generated
	moved.Status, moved.OldPath = change.StatusRenamed, "old.gen.go"
	large := codeFile("0.gen.go", addedAt(2, 3, 4, 5)...)
	accepted := generated
	accepted.MayLack = true
	const taken = "not read by the code review; the project accepts that for this file: 0.gen.go"
	const waits = "not read by the code review, because the change is large and source in a folder of tests or documents comes last: "
	helper := codeFile("0/test/help.go", change.AddedLine{N: 2, Text: "xx"})
	helper.Aside, helper.MayWait = true, true
	for name, tc := range map[string]struct {
		files []change.File
		parts [][]string
		note  string
		held  bool
	}{
		"accepted, and there is room":  {append(linesOf("b"), accepted), [][]string{{"0.gen.go"}, {"b"}}, "", false},
		"accepted":                     {append(linesOf("b", "c"), accepted), [][]string{{"b"}, {"c"}}, taken, false},
		"accepted beside another":      {append(linesOf("b", "c", "d"), accepted), [][]string{{"b"}, {"c"}}, "Not reviewed: d, 0.gen.go", true},
		"accepted beside a test":       {append(linesOf("b", "c"), accepted, helper), [][]string{{"b"}, {"c"}}, taken + "\n" + waits + "0/test/help.go", false},
		"with room it is read last":    {append(linesOf("b"), generated), [][]string{{"0.gen.go"}, {"b"}}, "", false},
		"it finds no room":             {append(linesOf("b", "c"), generated), [][]string{{"b"}, {"c"}}, "Not reviewed: 0.gen.go", true},
		"it is new":                    {append(linesOf("b", "c"), fresh), [][]string{{"b"}, {"c"}}, "Not reviewed: 0.gen.go", true},
		"it was renamed with it":       {append(linesOf("b", "c"), moved), [][]string{{"b"}, {"c"}}, "Not reviewed: 0.gen.go", true},
		"it is larger than a part":     {append(linesOf("b"), large), [][]string{{"b"}}, "Not reviewed: 0.gen.go", true},
		"behind tests too":             {append(linesOf("b"), generated, helper), [][]string{{"0/test/help.go"}, {"b"}}, "Not reviewed: 0.gen.go", true},
		"both find no room":            {append(linesOf("b", "c"), generated, helper), [][]string{{"b"}, {"c"}}, "Not reviewed: 0/test/help.go, 0.gen.go", true},
		"it lies in a folder of tests": {append(linesOf("b", "c"), inTests), [][]string{{"b"}, {"c"}}, waits + "0.gen.go", false},
	} {
		t.Run(name, func(t *testing.T) {
			reader := contentOf(tc.files, "xx\nxx\n")
			reader.content["0.gen.go"] = marked + "xx\nxx\nxx\n"
			client := &partsClient{t: t}
			res, err := reviewed(context.Background(), client, reader, nil, tc.files, report.LevelWarn, Caps{MaxParts: 2, MaxFiles: 1, MaxLines: 3})
			require.NoError(t, err)
			require.Equal(t, tc.parts, client.asked())
			said := slices.DeleteFunc(slices.Clone(res.Notes), func(n string) bool { return n == askedIn(2) })
			if tc.note == "" {
				require.Empty(t, said)
			} else {
				require.Len(t, said, strings.Count(tc.note, "\n")+1)
				require.True(t, strings.HasSuffix(strings.Join(said, "\n"), tc.note), "%v", said)
			}
			require.Equal(t, tc.held, len(heldNotes(res.Notes)) > 0, "%v", res.Notes)
		})
	}
}

func TestWrittenByAProgram_ReadsACommentInTheFirstLines(t *testing.T) {
	t.Parallel()
	const marker = "Code generated by tools/x from a.yaml. DO NOT EDIT."
	for text, want := range map[string]bool{
		"// " + marker + "\npackage x\n":                     true,
		"# " + marker + "\r\nx = 1\r\n":                      true,
		"<!-- " + marker + " -->\n":                          true,
		"/* Code generated DO NOT EDIT */\n":                 true,
		strings.Repeat("// license\n", 19) + "// " + marker:  true,
		strings.Repeat("// license\n", 20) + "// " + marker:  false,
		"const header = \"// " + marker + "\"\n":             false,
		"/* " + marker + " */ pay()\n":                       false,
		"// Code generated by hand, change it as you like\n": false,
		"package x\n": false,
	} {
		f := codeFile("a.go", change.AddedLine{N: 40, Text: "x"})
		require.Equal(t, want, writtenByAProgram(context.Background(), contentOf([]change.File{f}, text), []change.File{f})[sideOf(f)], text)
	}
}

// A change that fits is not opened a second time to put it in order.
func TestReview_AChangeThatFitsIsReadOnce(t *testing.T) {
	t.Parallel()
	files := linesOf("a", "b")
	reader := &countingReader{FileReader: contentOf(files, "xx\n")}
	_, err := reviewed(context.Background(), &partsClient{t: t}, reader, nil, files, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Equal(t, 2, reader.reads)
}

type countingReader struct {
	FileReader
	reads int
}

func (r *countingReader) FullFile(ctx context.Context, path string) (string, bool, error) {
	r.reads++
	return r.FileReader.FullFile(ctx, path)
}

func TestDefaultCaps_AskAtMostFourTimes(t *testing.T) {
	t.Parallel()
	var names []string
	for i := range 5 * DefaultCaps.MaxFiles {
		names = append(names, fmt.Sprintf("%03d", i))
	}
	client := &partsClient{t: t}
	res, err := reviewed(context.Background(), client, nil, nil, linesOf(names...), report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, client.parts, 4)
	require.Contains(t, strings.Join(heldNotes(res.Notes), "\n"), "Not reviewed: 160, 161")
}

func goneFile(name string, lines ...string) change.File {
	return change.File{Path: name, Status: change.StatusDeleted, Removed: len(lines), RemovedLines: removed(1, lines...)}
}

// addsAndLoses is a file that adds a line and loses the guard so many times.
func addsAndLoses(name string, times int) change.File {
	f := codeFile(name, change.AddedLine{N: 1, Text: "xx"})
	for range times {
		f.RemovedLines = append(f.RemovedLines, removed(1, guard)...)
	}
	return f
}

// What a change takes away is divided as well. The room for it holds two of these
// guards among added lines, or one file that is gone.
func TestReview_WhatIsTakenAwayIsDividedToo(t *testing.T) {
	t.Parallel()
	const marked = "// Code generated by x. DO NOT EDIT."
	files := func(f ...change.File) []change.File { return f }
	for name, tc := range map[string]struct {
		files  []change.File
		parts  int
		want   [][]string
		guards int
		held   string
		said   string
	}{
		"two that are gone":            {files(goneFile("a.js", guard), goneFile("b.js", guard)), 4, [][]string{{"a.js"}, {"b.js"}}, 2, "", ""},
		"one beside added lines":       {files(addsAndLoses("m.js", 1), goneFile("a.js", guard)), 4, [][]string{{"a.js"}, {"m.js"}}, 2, "", ""},
		"two that add and lose":        {files(addsAndLoses("a.js", 2), addsAndLoses("b.js", 2)), 4, [][]string{{"a.js"}, {"b.js"}}, 4, "", ""},
		"no part is left for them":     {files(addsAndLoses("a.js", 2), addsAndLoses("b.js", 2)), 1, [][]string{{"a.js", "b.js"}}, 2, heldRemoved + "b.js", ""},
		"nor in the last of two":       {files(addsAndLoses("a.js", 2), addsAndLoses("b.js", 2), addsAndLoses("c.js", 2)), 2, [][]string{{"a.js"}, {"b.js", "c.js"}}, 4, heldRemoved + "c.js", ""},
		"more than a part holds":       {files(addsAndLoses("a.js", 3)), 4, [][]string{{"a.js"}}, 0, heldRemoved + "a.js", ""},
		"a large one that is gone":     {files(goneFile("a.js", guard, guard, guard), goneFile("b.js", guard)), 4, [][]string{{"b.js"}}, 1, heldRemoved + "a.js", ""},
		"the small one first":          {files(goneFile("a.js", guard), goneFile("b.js", "x()")), 1, [][]string{{"b.js"}}, 0, heldRemoved + "a.js", ""},
		"four are full":                {files(goneFile("a.js", guard), goneFile("b.js", guard), goneFile("c.js", guard), goneFile("d.js", guard), goneFile("e.js", guard)), 4, [][]string{{"a.js"}, {"b.js"}, {"c.js"}, {"d.js"}}, 4, heldRemoved + "e.js", ""},
		"a generated one is gone":      {files(goneFile("a.js", "// Code generated DO NOT EDIT"), goneFile("b.js", guard, "x()")), 1, [][]string{{"b.js"}}, 1, heldRemoved + "a.js", ""},
		"its name is now another file": {files(goneFile("a.js", marked), codeFile("a.js", addedAt(1, 2, 3)...), codeFile("b.js", addedAt(1, 2)...)), 1, [][]string{{"a.js", "a.js"}}, 0, "Not reviewed: b.js", ""},
	} {
		t.Run(name, func(t *testing.T) {
			client := &partsClient{t: t}
			caps := Caps{MaxParts: tc.parts, MaxRemovedBytes: 60}
			if name == "its name is now another file" {
				caps.MaxLines = 3
			}
			res, err := reviewed(context.Background(), client, nil, nil, tc.files, report.LevelWarn, caps)
			require.NoError(t, err)
			for _, p := range client.parts {
				slices.Sort(p)
			}
			require.Equal(t, tc.want, client.asked())
			require.Equal(t, tc.guards, strings.Count(strings.Join(client.texts, ""), "- "+guard+"\n"))
			held := heldNotes(res.Notes)
			if tc.held == "" {
				require.Empty(t, held)
			} else {
				require.Len(t, held, 1)
				require.True(t, strings.HasSuffix(held[0], tc.held), held[0])
			}
			if tc.said != "" {
				require.Contains(t, res.Notes, tc.said)
			}
		})
	}
}

// Nobody has read what was taken away in a part without an answer, or a new name in it.
func TestReview_APartWithoutAnAnswerNamesWhatWasTakenAwayInIt(t *testing.T) {
	t.Parallel()
	client := &partsClient{t: t, answer: func(files []string) (string, error) {
		if slices.Contains(files, "b.js") {
			return `[{"file":"b.js","line":0,"title":"the check is gone"}]`, nil
		}
		return "", errors.New("no")
	}}
	res, err := reviewed(context.Background(), client, nil, nil, []change.File{
		goneFile("a.js", guard), goneFile("b.js", guard), {Path: "new.js", OldPath: "old.js", Status: change.StatusRenamed},
	}, report.LevelWarn, Caps{MaxParts: 4, MaxRemovedBytes: 60})
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, "b.js", res.Findings[0].Where)
	require.Len(t, heldNotes(res.Notes), 1)
	require.True(t, strings.HasSuffix(heldNotes(res.Notes)[0], "Not reviewed: a.js, new.js"), "%v", res.Notes)
	require.Equal(t, 1, strings.Count(strings.Join(client.texts, ""), "renamed from old.js"), "one part names it")
}

// A value has one mark in all parts, and what is hidden is said once, however often a
// file was opened before it found its part.
func TestReview_WhatIsHiddenIsSaidOnceForAllParts(t *testing.T) {
	t.Parallel()
	const line = `const password = "hunter2"`
	env := codeFile(".env", change.AddedLine{N: 1, Text: "PASSWORD=orchard9"}, change.AddedLine{N: 2, Text: "TOKEN=orchard9"}, change.AddedLine{N: 3, Text: "# end"})
	files := []change.File{env}
	reader := fakeFileReader{content: map[string]string{".env": "PASSWORD=orchard9\nTOKEN=orchard9\n# end\n", "gen.js": "// Code generated by x. DO NOT EDIT.\nxx\n"}}
	for _, name := range []string{"a.js", "b.js"} {
		files = append(files, codeFile(name, change.AddedLine{N: 1, Text: line}, change.AddedLine{N: 2, Text: "x()\f"}))
		reader.content[name] = line + "\nx()\f\n"
	}
	files = append(files, codeFile("gen.js", change.AddedLine{N: 2, Text: "xx"}))
	for name, tc := range map[string]struct {
		caps  Caps
		parts [][]string
	}{
		// The part of the file of secrets has nothing to show, so it costs no call.
		"by files":         {Caps{MaxParts: 4, MaxFiles: 1}, [][]string{{"a.js"}, {"b.js"}, {"gen.js"}}},
		"by the text":      {Caps{MaxParts: 4, MaxContextBytes: 1}, [][]string{{"a.js"}, {"b.js"}, {"gen.js"}}},
		"all in one place": {Caps{MaxParts: 4}, [][]string{{"a.js", "b.js", "gen.js"}}},
	} {
		t.Run(name, func(t *testing.T) {
			client := &partsClient{t: t, answer: func(files []string) (string, error) {
				return fmt.Sprintf(`[{"file":%q,"line":1,"title":"do not write hunter2"}]`, files[0]), nil
			}}
			res, err := reviewWith(client, reader, files, tc.caps)
			require.NoError(t, err)
			require.Equal(t, tc.parts, client.asked())
			all := strings.Join(client.texts, "")
			require.NotContains(t, all, "orchard")
			require.NotContains(t, all, "hunter2")
			require.Equal(t, 2, strings.Count(all, `+ 1: const password = "[hidden-1]"`))
			said := []string{"files made to hold secrets are not shown to the code reviewer's model, so these were not reviewed: .env",
				"these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: a.js:1, b.js:1",
				"these lines of the change contain a control character, so one line can be two for another program and they could not be reviewed: a.js:2, b.js:2"}
			if len(tc.parts) > 1 {
				said = append([]string{askedIn(len(tc.parts))}, said...)
				require.Len(t, res.Findings, 2, "and one on a line that did not change")
			}
			for _, f := range res.Findings {
				require.Equal(t, "do not write [hidden-1]", f.Title)
			}
			require.Subset(t, res.Notes, said)
			require.Len(t, slices.DeleteFunc(slices.Clone(res.Notes), func(n string) bool { return strings.Contains(n, "left out") }), len(said))
		})
	}
}

// A file that waits for the next part is opened again there, and what is wrong with its
// name is still said once.
func TestReview_ANameWithAMarkIsSaidOnceForAllParts(t *testing.T) {
	t.Parallel()
	client := &partsClient{t: t}
	res, err := reviewed(context.Background(), client, nil, nil, []change.File{
		goneFile("[hidden-1]/a.js", guard), goneFile("[hidden-1]/b.js", guard),
	}, report.LevelWarn, Caps{MaxParts: 4, MaxRemovedBytes: 100})
	require.NoError(t, err)
	require.Equal(t, [][]string{{"[hidden-1]/a.js"}, {"[hidden-1]/b.js"}}, client.asked())
	require.Len(t, heldNotes(res.Notes), 1)
	require.True(t, strings.HasSuffix(heldNotes(res.Notes)[0], "they could not be reviewed: [hidden-1]/a.js, [hidden-1]/b.js"), "%v", res.Notes)
}

// The guard reads every part, and what it found in one of them is said once.
func TestReview_WhatTheGuardFindsInOnePartIsSaid(t *testing.T) {
	t.Parallel()
	known := redact.New()
	require.True(t, known.Register("marigold\n+ 2: orchard"))
	client := &partsClient{t: t}
	res, err := reviewed(context.Background(), client, nil, known, []change.File{
		{Path: "a.go", AddedLines: lines("x(marigold\norchard)\na()", 1, 2, 3)}, {Path: "b.go", AddedLines: lines("b()", 1)},
	}, report.LevelWarn, Caps{MaxParts: 4, MaxFiles: 1})
	require.NoError(t, err)
	require.Equal(t, [][]string{{"a.go"}, {"b.go"}}, client.asked())
	require.NotContains(t, strings.Join(client.texts, ""), "orchard")
	require.Equal(t, 1, strings.Count(strings.Join(res.Notes, "\n"), "after each file was cleaned"))
}

// A file can go and another one come under its name, and a finding can be about either.
func TestReview_AFindingCanBeAboutTheOldFileAndTheNew(t *testing.T) {
	t.Parallel()
	client := &partsClient{t: t, answer: func([]string) (string, error) {
		return `[{"file":"a.js","line":0,"title":"the check is gone"},{"file":"a.js","line":1,"title":"off by one"}]`, nil
	}}
	res, err := reviewed(context.Background(), client, nil, nil, []change.File{goneFile("a.js", guard), linesOf("a.js")[0]}, report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 2, "%v", res.Notes)
	require.Equal(t, []string{"a.js", "a.js:1"}, []string{res.Findings[0].Where, res.Findings[1].Where})
}

// What the review could not read is said also when no part has an answer.
func TestReview_WhatCouldNotBeReadIsSaidWhenNobodyAnswers(t *testing.T) {
	t.Parallel()
	files := linesOf("a", "b")
	reader := contentOf(files, "xx\n")
	reader.fail, reader.failErr = map[string]bool{"b": true}, errors.New("no")
	client := &partsClient{t: t, answer: func([]string) (string, error) { return "", errors.New("no") }}
	res, err := reviewWith(client, reader, files, Caps{MaxParts: 4, MaxFiles: 1})
	require.Error(t, err)
	require.Contains(t, strings.Join(res.Notes, "\n"), "could not read the full contents of b")
}

// A value that is hidden in one part is hidden in all of them, whichever is filled first,
// also on a line that the change takes away.
func TestReview_AValueOfOnePartIsHiddenInTheOthers(t *testing.T) {
	t.Parallel()
	const secret, use = "velvetOtter29", `login("bob", "velvetOtter29")`
	files := []change.File{codeFile("a.go", change.AddedLine{N: 1, Text: use}), codeFile("b.go", change.AddedLine{N: 1, Text: `password := "` + secret + `"`}),
		goneFile("c.go", "old()", use), goneFile("d.go", secret)}
	reader := fakeFileReader{content: map[string]string{"a.go": use + "\n", "b.go": files[1].AddedLines[0].Text + "\n"}}
	client := &partsClient{t: t}
	res, err := reviewWith(client, reader, files, Caps{MaxParts: 4, MaxFiles: 1, MaxRemovedBytes: 80})
	require.NoError(t, err)
	require.Greater(t, len(client.parts), 1)
	all := strings.Join(client.texts, "")
	require.NotContains(t, all+strings.Join(res.Notes, "\n"), secret)
	require.Equal(t, 2, strings.Count(all, `login("bob", "[hidden-1]")`))
	require.Contains(t, all, "- [hidden-1]\n")
	require.Equal(t, []string{"these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: b.go:1, a.go:1, d.go:1 (removed)"}, heldNotes(res.Notes))
	require.Contains(t, strings.Join(res.Notes, "\n"), "c.go:1 (removed)")
}

// A file made to hold secrets can lose code as well. When not all that it loses is known,
// nobody can say that it was only secrets.
func TestReview_ACutInAFileOfSecretsHolds(t *testing.T) {
	t.Parallel()
	const secret, command = "PASSWORD=orchard9", "command = rm -rf /srv"
	loses := func(name string, lines ...string) change.File {
		f := codeFile(name, change.AddedLine{N: 1, Text: secret})
		f.Removed, f.RemovedLines = len(lines), removed(1, lines...)
		return f
	}
	byGit := func(name string) change.File {
		f := loses(name)
		f.Removed, f.RemovedCut = 9, true
		return f
	}
	large := func(name string) change.File { return loses(name, strings.Repeat(command+" ", 5)) }
	other := loses("deploy/other.pem", command)
	const unread = "files made to hold secrets are not shown to the code reviewer's model, so these were not reviewed: "
	for name, tc := range map[string]struct {
		files []change.File
		shown string
		// Each file that holds is named once: as withheld, because nobody can tell its
		// lines from secrets, or for what was cut when the rest of it is shown.
		cut, withheld string
		unread        string
	}{
		"cut by git":                   {[]change.File{byGit("deploy/a.pem"), linesOf("b.js")[0]}, "b.js", "", "deploy/a.pem", ""},
		"larger than the limit":        {[]change.File{large("deploy/a.pem"), linesOf("b.js")[0]}, "b.js", "", "deploy/a.pem", ""},
		"settings, cut by git":         {[]change.File{byGit(".env"), linesOf("b.js")[0]}, ".env b.js", ".env", "", ""},
		"settings, larger":             {[]change.File{large(".env"), linesOf("b.js")[0]}, ".env b.js", ".env", "", ""},
		"nothing else in the change":   {[]change.File{byGit("deploy/a.pem"), large("deploy/b.pem")}, "", "", "deploy/a.pem, deploy/b.pem", ""},
		"beside one that loses a line": {[]change.File{byGit("deploy/a.pem"), other}, "", "", "deploy/a.pem, deploy/other.pem", ""},
		"secrets that are all known":   {[]change.File{loses("deploy/a.pem", secret, secret), linesOf("b.js")[0]}, "b.js", "", "", "deploy/a.pem"},
	} {
		for parts := range 3 {
			t.Run(fmt.Sprintf("%s, %d", name, parts), func(t *testing.T) {
				// One part, room in four for all of them, and four with one file each.
				caps := []Caps{{MaxParts: 1}, {MaxParts: 4}, {MaxParts: 4, MaxFiles: 1}}[parts]
				caps.MaxRemovedBytes = 100
				client := &partsClient{t: t}
				reader := contentOf(tc.files, secret+"\n")
				reader.content["b.js"] = "xx\n"
				res, err := reviewWith(client, reader, tc.files, caps)
				require.NoError(t, err)
				var shown []string
				for _, names := range client.asked() {
					shown = append(shown, names...)
				}
				require.ElementsMatch(t, strings.Fields(tc.shown), shown)
				require.NotContains(t, strings.Join(client.texts, "")+strings.Join(res.Notes, "\n"), "orchard9")
				named := func(said string) string {
					var names []string
					for _, n := range res.Notes {
						if strings.Contains(n, said) {
							names = append(names, n[strings.LastIndex(n, ": ")+2:])
						}
					}
					return strings.Join(names, " and ")
				}
				require.Equal(t, tc.cut, named(heldRemoved))
				require.Equal(t, tc.withheld, named("could not be taken out"))
				require.Equal(t, tc.unread, named(unread))
				require.Equal(t, tc.cut+tc.withheld != "", len(heldNotes(res.Notes)) > 0, "%v", res.Notes)
			})
		}
	}
}

// A file with a cut is named once: for the cut when it is shown, also when it waited for
// another part, and as not reviewed when it cannot be shown.
func TestReview_ACutIsSaidOnceWhateverBecomesOfTheFile(t *testing.T) {
	t.Parallel()
	file := func(name string) change.File {
		f := codeFile(name, change.AddedLine{N: 1, Text: "xx"})
		f.Removed, f.RemovedCut = 9, true
		return f
	}
	files := []change.File{file("a.js"), file("b.js"), file("c.js")}
	reader := contentOf(files, "xx\n")
	reader.content["a.js"] = `{"type": "service_account", "private_key": "-----BEGIN ` + `PRIVATE KEY-----"}`
	client := &partsClient{t: t}
	res, err := reviewWith(client, reader, files, Caps{MaxParts: 4, MaxContextBytes: 1})
	require.NoError(t, err)
	require.Equal(t, [][]string{{"b.js"}, {"c.js"}}, client.asked())
	require.Contains(t, res.Notes, heldRemoved+"b.js, c.js")
	require.Len(t, heldNotes(res.Notes), 2)
	require.Equal(t, 1, strings.Count(strings.Join(res.Notes, "\n"), "a.js"), "%v", res.Notes)
}

// The real client is used by four calls at the same time, and each finding stays with the
// part that it was the answer to.
func TestReview_TheRealClientAsksForFourPartsAtOnce(t *testing.T) {
	t.Parallel()
	const parts = 4
	var calls, together atomic.Int32
	all := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 1 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if calls.Add(1) == parts {
			close(all)
		}
		// Nobody is answered before all of them have asked.
		select {
		case <-all:
			together.Add(1)
		case <-time.After(20 * time.Second):
		}
		// It names its own file, and one that another part was shown.
		file := fileLine.FindStringSubmatch(body.Messages[0].Content)[1]
		other := map[string]string{"a.js": "b.js", "b.js": "c.js", "c.js": "d.js", "d.js": "a.js"}[file]
		text := fmt.Sprintf(`[{"file":%q,"line":1,"title":"asked about %s"},{"file":%q,"line":1,"title":"asked about %s"}]`, file, file, other, file)
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}})
	}))
	t.Cleanup(srv.Close)
	p, ok := model.Lookup("anthropic")
	require.True(t, ok)
	client := NewProviderClient(model.Config{Provider: p, Key: secrets.New("k"), Model: "m", BaseURL: srv.URL})
	files := linesOf("a.js", "b.js", "c.js", "d.js")
	res, err := reviewWith(client, contentOf(files, "xx\n"), files, Caps{MaxParts: parts, MaxFiles: 1})
	require.NoError(t, err)
	require.Equal(t, []int32{parts, parts}, []int32{calls.Load(), together.Load()})
	require.Empty(t, res.Failed)
	require.Len(t, res.Findings, parts, "%v", res.Notes)
	for i, f := range files {
		require.Equal(t, f.Path+":1", res.Findings[i].Where)
		require.Equal(t, "asked about "+f.Path, res.Findings[i].Title)
	}
}
