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
