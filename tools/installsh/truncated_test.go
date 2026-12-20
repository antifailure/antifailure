package installsh

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A download of the installer that stops part way.
//
// THE DEFECT. `curl -fsSL https://antifailure.dev/install.sh | sh` hands sh a
// stream, and sh runs each command as soon as it has read it. A connection that
// drops in the middle of the script therefore leaves sh holding the first part
// of an installer, which it has already run, and an end of input, which it
// takes for the end of the script. curl exits non zero and nobody is listening:
// a pipeline reports its last command.
//
// Where the cut lands decides what is left behind. Between the command that
// puts the new runner in place and the command that writes af, the machine
// holds the new runner under the old af with the old runner parked beside it,
// a pair the script's own failure paths take apart again. After af is written
// and before the PATH block, the install is complete and nothing has put it on
// the PATH. In both cases a cut between two commands exits 0, and nothing says
// that the script stopped early.
//
// So everything below the first line of the script is one compound command,
// which sh has to read to its closing brace before it runs any of it, and these
// tests cut the script at every line and require that nothing happened.

// treeOf is every file under dir with its mode and the hash of its bytes, so
// two of them compare equal only when nothing was added, removed or rewritten.
func treeOf(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		line := info.Mode().String() + " " + rel
		if info.Mode().IsRegular() {
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(body)
			line += " " + hex.EncodeToString(sum[:])
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatalf("reading the tree under %s: %v", dir, err)
	}
	sort.Strings(out)
	return out
}

// holdsACommand reports whether a piece of the script has anything in it for a
// shell to run, which a blank line and a comment do not.
func holdsACommand(piece string) bool {
	for _, line := range strings.Split(piece, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return true
		}
	}
	return false
}

func TestAnInstallerDownloadCutShortRunsNothing(t *testing.T) {
	s := newSession(t)
	scratch := t.TempDir()
	s.env["TMPDIR"] = scratch

	// A whole install first, for two reasons. It is what a cut short upgrade
	// has to leave alone, and it proves the instrument: if a complete run
	// asked the stand in for nothing, "asked for nothing" below would be true
	// of every script ever written.
	s.install()
	asked := len(s.github.paths())
	if asked == 0 {
		t.Fatal("a whole install asked the stand in for nothing, so a cut short one asking for nothing proves nothing")
	}
	installed := treeOf(t, s.home)

	script, err := os.ReadFile(filepath.Join(s.root, "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(script), "\n")
	if last := len(lines) - 1; lines[last] == "" {
		lines = lines[:last]
	}
	if len(lines) < 100 {
		t.Fatalf("install.sh is %d lines, which is not the installer", len(lines))
	}

	// Every cut that ends on a line boundary and is not the whole script. A
	// cut inside a line is a shorter piece of the same unfinished command, so
	// the boundaries are the cuts that could have been complete commands. A
	// piece that ends in a comment or a blank line is, to a shell, the piece
	// that ends on the line before it, so each of those is run once and not
	// once per comment line: half this script is comment. The first two cuts
	// are run whatever they end in. The first is the one piece allowed to exit
	// 0, and the second is the shortest that has to fail, which a comment
	// between the first line and the brace would otherwise hide from this loop.
	ran := 0
	for cut := 1; cut < len(lines); cut++ {
		if cut > 2 && !holdsACommand(lines[cut-1]) {
			continue
		}
		ran++
		piece := strings.Join(lines[:cut], "")
		cmd := exec.Command("/bin/sh")
		cmd.Stdin = strings.NewReader(piece)
		cmd.Env = s.environ()
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		runErr := cmd.Run()

		if now := len(s.github.paths()); now != asked {
			t.Fatalf("the first %d lines of install.sh, which is a download that stopped there, asked github.com for %v. "+
				"A piece of the installer ran, and what it left behind depends on where the connection dropped. "+
				"Keep every command inside the brace that opens on the second line and closes on the last:\n%s",
				cut, s.github.paths()[asked:], out.String())
		}
		// The first line alone is the one piece allowed to exit 0. It is the
		// interpreter line, a comment to the shell it is piped into, and no
		// script can make a shell fail on a comment. The brace opens on the
		// line after it so that it is the only such piece: with the header
		// comment above the brace, every cut inside the header would be another.
		if cut > 1 && runErr == nil {
			t.Fatalf("the first %d lines of install.sh exited 0, so a download that stopped there is reported as an install that worked. "+
				"Keep everything below the first line inside the brace that opens on the second line and closes on the last, so that every longer piece is an unfinished command. "+
				"It printed:\n%s", cut, out.String())
		}
	}

	if ran < 100 {
		t.Fatalf("only %d cuts were run, so most of the installer was never cut", ran)
	}

	// The cuts above end on a line, so they cannot see a command that shares
	// the last line with the closing brace, and that one is outside the brace
	// all the same: a download that stopped between the two would run the
	// whole installer and leave it out.
	if last := lines[len(lines)-1]; last != "}\n" {
		t.Errorf("install.sh ends with the line %q, and its last line has to be the closing brace and nothing else. "+
			"Whatever shares that line with the brace is outside it, so a download that stopped between the two would run the whole installer without it", last)
	}

	after := treeOf(t, s.home)
	if strings.Join(after, "\n") != strings.Join(installed, "\n") {
		t.Errorf("the cut short downloads changed what the whole install left.\nbefore:\n%s\nafter:\n%s",
			strings.Join(installed, "\n"), strings.Join(after, "\n"))
	}
	left, err := os.ReadDir(scratch)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		t.Errorf("a cut short download left %s in the temporary directory", e.Name())
	}
}

// The first cut the comment at the top describes, pinned by name so the reason
// for the brace survives somebody reading only the failure. The new runner is
// in place and af is not: before the brace this exited 0, having printed
// "Checksum verified" and nothing after it, with the old runner parked under a
// name nothing sweeps.
func TestADownloadCutBetweenTheRunnerAndAfLeavesTheOldInstall(t *testing.T) {
	s := newSession(t)
	s.install()
	installed := treeOf(t, s.home)

	script, err := os.ReadFile(filepath.Join(s.root, "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Found by what the script says rather than by a line number, so an edit
	// above it does not move this test onto a different cut.
	const marker = "\n# af is written to a temporary name in the same directory"
	at := strings.Index(string(script), marker)
	if at < 0 {
		t.Fatalf("install.sh no longer holds %q, so this test does not know where the runner has been placed and af has not", marker)
	}
	cmd := exec.Command("/bin/sh")
	cmd.Stdin = strings.NewReader(string(script[:at+1]))
	cmd.Env = s.environ()
	out, runErr := cmd.CombinedOutput()

	if runErr == nil {
		t.Errorf("a download that stopped between the runner and af exited 0:\n%s", out)
	}
	after := treeOf(t, s.home)
	if strings.Join(after, "\n") != strings.Join(installed, "\n") {
		t.Errorf("a download that stopped between the runner and af changed the install it was upgrading.\nbefore:\n%s\nafter:\n%s",
			strings.Join(installed, "\n"), strings.Join(after, "\n"))
	}
}
