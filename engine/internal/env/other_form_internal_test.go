package env

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/review"
)

func (c checkout) link(name, to string) {
	p := filepath.Join(c.root, name)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(p), 0o755))
	_ = os.Remove(p)
	require.NoError(c.t, os.Symlink(to, p))
}

// A file that takes another form still runs where it ran. It is read, or it is
// named.
func TestAFileInAnotherFormIsReadOrNamed(t *testing.T) {
	const link = "it is a link to another file"
	piece := "G@\x00\x10" + strings.Repeat("\x00", 184) + "G" + strings.Repeat("\x00", 187)
	for name, tc := range map[string]struct {
		before map[string]string
		after  func(c checkout)
		file   string
		// lines are what the review gets, when it gets the file.
		lines []string
		why   string
	}{
		"a script loses its first line": {map[string]string{"bin/x": "#!/bin/sh\nold\n"},
			func(c checkout) { c.write("bin/x", "old\nevil\n") }, "bin/x", []string{"evil"}, ""},
		"and gets another name": {map[string]string{"bin/x": "#!/bin/sh\n" + strings.Repeat("a line that stays\n", 9)},
			func(c checkout) {
				c.git("mv", "bin/x", "bin/y")
				c.write("bin/y", strings.Repeat("a line that stays\n", 9)+"evil\n")
			}, "bin/y", []string{"evil"}, ""},
		"a script becomes a link that leads outside": {map[string]string{"bin/x": "#!/bin/sh\nold\n"},
			func(c checkout) { c.link("bin/x", "/elsewhere") }, "bin/x", nil, link},
		"a script becomes a link to a file nobody reads": {map[string]string{"bin/x": "#!/bin/sh\nold\n", "notes.txt": "evil\n"},
			func(c checkout) { c.link("bin/x", "../notes.txt") }, "bin/x", nil, link},
		// Its name says document. Only its first line said that it runs.
		"a script named like a text becomes a link": {map[string]string{"bin/deploy.txt": "#!/bin/sh\nold\n"},
			func(c checkout) { c.link("bin/deploy.txt", "/elsewhere") }, "bin/deploy.txt", nil, link},
		"a piece of a video becomes a script": {map[string]string{"web/seg0.ts": piece},
			func(c checkout) { c.git("mv", "web/seg0.ts", "web/go.sh") }, "web/go.sh", nil, notText},
		"a text of Windows goes to a shell": {map[string]string{"run.ps1": wide(binary.LittleEndian, "one\n")},
			func(c checkout) { c.git("mv", "run.ps1", "run.sh") }, "run.sh", nil, notText},
		"JavaScript becomes TypeScript": {map[string]string{"a.js": "one\ntwo\n"},
			func(c checkout) { c.git("mv", "a.js", "a.ts") }, "a.ts", []string{}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := based(t, func(c checkout) {
				for file, body := range tc.before {
					c.write(file, body)
				}
			})
			tc.after(c)
			c.commit()
			o := c.orchestrator()
			got, isRead := linesRead(t, o.CodeFiles, o)[tc.file]
			require.Equal(t, tc.why == "", isRead)
			require.Equal(t, tc.lines, got)
			var unread []UnreadFile
			if tc.why != "" {
				unread = []UnreadFile{{tc.file, tc.why}}
			}
			require.Equal(t, unread, o.ReadChange(context.Background(), "", false))
		})
	}
}

// An install goes by the name of the list. The folder it lies in, or a rule that
// calls it something else, takes it from no check.
func TestAListOfPackagesIsReadInAnyFolder(t *testing.T) {
	for _, file := range []string{"docs/package.json", "test/requirements.txt", "infra/pom.xml", "server/package.json"} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			c := based(t, func(c checkout) { c.write("antifailure.yaml", ruleFor("server/package.json", "docs")) })
			c.write(file, "new\n")
			c.commit()
			o := c.orchestrator()
			require.Equal(t, []string{"new"}, linesRead(t, o.DependencyFiles, o)[file])
			p, err := o.Change(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.True(t, p.Reads(change.DependencyCheck), "or the check is never started")
		})
	}
}

// The review may run out of room for a file in a folder of tests. Not for one
// that the application runs through a link.
func TestALinkGivesItsWeightToTheFileItLeadsTo(t *testing.T) {
	for link, waits := range map[string]bool{"server/run.go": false, "test/run.go": true} {
		t.Run(link, func(t *testing.T) {
			t.Parallel()
			c := based(t, nil)
			c.write("test/data.go", "package data\n")
			c.link(link, "../test/data.go")
			c.commit()
			o := c.orchestrator()
			require.Empty(t, o.ReadChange(context.Background(), "", false))
			require.Equal(t, []string{link + " to test/data.go"}, o.change.links)
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, []bool{waits, waits}, []bool{files[0].Aside, files[0].MayWait})
		})
	}
}

// What the project's own rules call code has its place in the review, whatever the name
// of the folder says.
func TestAFileThatTheProjectCallsCodeDoesNotWait(t *testing.T) {
	for file, waits := range map[string]bool{"test/server.go": false, "test/helper.go": true} {
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			c := based(t, func(c checkout) { c.write("antifailure.yaml", ruleFor("test/server.go", "code")) })
			c.write(file, "package data\n")
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Len(t, files, 1)
			require.Equal(t, []bool{waits, waits}, []bool{files[0].Aside, files[0].MayWait})
		})
	}
}

type onDisk struct{ o *Orchestrator }

func (d onDisk) FullFile(ctx context.Context, path string) (string, bool, error) {
	return d.o.FileContent(ctx, change.WorkingTree, path)
}

// Only the base says which file may go unread for lack of room. A comment that calls it
// generated does not, and neither do the rules that the change brings along.
func TestAMarkedFileWithoutRoomIsHeldUnlessTheBaseLetsItWait(t *testing.T) {
	const marked = "// Code generated by x. DO NOT EDIT.\n\npackage x\n"
	for name, tc := range map[string]struct {
		file, base, own string
		held            bool
	}{
		"the application's":                   {"server/x.gen.go", "", "", true},
		"only the change calls it a document": {"server/x.gen.go", "", ruleFor("server/x.gen.go", "docs"), true},
		"only the change calls it a test":     {"server/x.gen.go", "", ruleFor("server/x.gen.go", "test"), true},
		"in a folder of tests":                {"test/x.gen.go", "", "", false},
		"the base calls it code":              {"test/x.gen.go", ruleFor("test/**", "code"), "", true},
		"the change withdraws that":           {"test/x.gen.go", ruleFor("test/**", "code"), "version: 1\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				c.write("server/x.go", "package x\n")
				if tc.base != "" {
					c.write("antifailure.yaml", tc.base)
				}
			})
			c.write("server/x.go", "package x\n\nvar a = 1\n")
			c.write(tc.file, marked)
			if tc.own != "" {
				c.write("antifailure.yaml", tc.own)
			}
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			require.Len(t, files, 2)
			client := &oneAnswer{t: t, reply: "[]"}
			res, err := review.Review(context.Background(), client, onDisk{o}, nil, files, files, report.LevelWarn, review.Caps{MaxParts: 1, MaxFiles: 1})
			require.NoError(t, err)
			require.Contains(t, client.asked, "FILE: server/x.go")
			require.Len(t, res.Notes, 1)
			require.Contains(t, res.Notes[0], tc.file)
			require.Equal(t, tc.held, report.HoldsBack(res.Notes[0]), res.Notes[0])
		})
	}
}

// The base may name one file that the review can go without when it has no room. That
// counts for the path as it is written and for what the base has there.
func TestTheBaseMayAcceptAFileThatFindsNoRoom(t *testing.T) {
	const file, before = "server/x.gen.go", "// Code generated by x. DO NOT EDIT.\n\npackage x\n\nvar kept, longer, names = 1, 2, 3\n"
	const after = before + "\nvar b = 1\n"
	exact := ruleFor(file, "dependency")
	there := func(name string) func(checkout) { return func(c checkout) { c.write(name, before) } }
	change := func(name string) func(checkout) { return func(c checkout) { c.write(name, after) } }
	move := func(from, to string) func(checkout) {
		return func(c checkout) { c.git("rm", "-q", from); c.write(to, after) }
	}
	for name, tc := range map[string]struct {
		base, own string
		was, do   func(checkout)
		file      string
		held      bool
	}{
		"the base names it":              {exact, "", there(file), change(file), file, false},
		"the change withdraws that":      {exact, "version: 1\n", there(file), change(file), file, false},
		"only the change names it":       {"", exact, there(file), change(file), file, true},
		"a neighbour in the same folder": {exact, "", there("server/y.gen.go"), change("server/y.gen.go"), "server/y.gen.go", true},
		"a pattern":                      {ruleFor("server/*.gen.go", "dependency"), "", there(file), change(file), file, true},
		"the folder":                     {ruleFor("server/**", "dependency"), "", there(file), change(file), file, true},
		"another surface":                {ruleFor(file, "docs"), "", there(file), change(file), file, true},
		"it has another name now":        {exact, "", there(file), move(file, "server/z.gen.go"), "server/z.gen.go", true},
		"a new link leads to it":         {exact, "", there(file), func(c checkout) { change(file)(c); c.link("bin/run.go", "../"+file) }, file, true},
		"a new link of the tests":        {exact, "", there(file), func(c checkout) { change(file)(c); c.link("tests/run.go", "../"+file) }, file, true},
		"another one takes its name":     {exact, "", there("server/z.gen.go"), move("server/z.gen.go", file), file, true},
		"it is new":                      {exact, "", there("server/other.txt"), change(file), file, true},
		"it was a link":                  {exact, "", func(c checkout) { c.link(file, "/elsewhere") }, func(c checkout) { require.NoError(t, os.Remove(filepath.Join(c.root, file))); c.write(file, after) }, file, true},
	} {
		t.Run(name, func(t *testing.T) {
			c := based(t, func(c checkout) {
				c.write("server/x.go", "package x\n")
				c.write("antifailure.yaml", "version: 1\n"+tc.base)
				tc.was(c)
			})
			c.write("server/x.go", "package x\n\nvar a = 1\n")
			if tc.own != "" {
				c.write("antifailure.yaml", tc.own)
			}
			tc.do(c)
			c.commit()
			o := c.orchestrator()
			files, err := o.CodeFiles(context.Background(), ChangeOptions{Getenv: o.getenv})
			require.NoError(t, err)
			client := &oneAnswer{t: t, reply: "[]"}
			res, err := review.Review(context.Background(), client, onDisk{o}, nil, files, files, report.LevelWarn, review.Caps{MaxParts: 1, MaxFiles: 1})
			require.NoError(t, err)
			require.Contains(t, client.asked, "FILE: server/x.go")
			require.Len(t, res.Notes, 1)
			require.True(t, strings.HasSuffix(res.Notes[0], ": "+tc.file), res.Notes[0])
			require.Equal(t, tc.held, report.HoldsBack(res.Notes[0]), res.Notes[0])
			require.Empty(t, o.ReadChange(context.Background(), "", false))
			said := o.LeftOutNotes()
			if strings.Contains(name, "new link") {
				require.Len(t, said, 1)
				require.Contains(t, said[0], "/run.go to "+file)
				said = nil
			}
			require.Empty(t, said, "the review says it, and nobody else says that no check read it")

			// With room it is read like any other.
			client.asked = ""
			res, err = review.Review(context.Background(), client, onDisk{o}, nil, files, files, report.LevelWarn, review.DefaultCaps)
			require.NoError(t, err)
			require.Empty(t, res.Notes)
			require.Contains(t, client.asked, "FILE: "+tc.file)
		})
	}
}
