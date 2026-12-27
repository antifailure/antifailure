// Package installsh tests install.sh by running it.
//
// The script had a defect that reading it would not obviously show and that no
// test could have caught, because there was no test: it decided BIN_DIR was
// missing from PATH, printed an export line, and then printed three bare `af`
// commands to run next. Every one of them answered "command not found".
// `docs/plan/STATUS.md` called install.sh proven with "the failure path is
// tested", and nothing anywhere ran it.
//
// It now puts af on the PATH itself, which raises the stakes on all of this: it
// writes to a real file in somebody's home directory by default. So these run
// it, for real, in a throwaway HOME with a fake curl serving a fixture release.
// They check the parts a reader cannot check by eye: which profile each shell
// gets, that three runs leave one line, that a genuinely new terminal finds af,
// and that no branch which failed to set PATH up prints a bare `af` anyway.
package installsh

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const version = "v9.9.9"

// release is one published release as the fixture and the stand in know it.
// tag is the release tag, which is the download path segment. bare is the version
// token in the archive name, which is the build id for a build and the semver for
// a release from before builds existed.
type release struct {
	tag  string
	bare string
}

var (
	legacyRelease = release{tag: "v9.9.9", bare: "9.9.9"}
	buildRelease  = release{tag: "build-20261212-153045-1a2b3c4", bare: "20261212-153045-1a2b3c4"}
)

// archiveName is what install.sh builds from uname, which for the platforms this
// release supports is exactly GOOS and GOARCH.
func archiveName(bare string) string {
	return fmt.Sprintf("antifailure_%s_%s_%s", bare, runtime.GOOS, runtime.GOARCH)
}

// name is the archive stem of the legacy release every older test installs.
func name() string {
	return archiveName(legacyRelease.bare)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(wd))
	// Read rather than stat, and read the whole thing.
	//
	// The script is run through `sh`, so nothing in this package opens it and
	// go test's cache never learns it is an input. `just test-tools` runs
	// `go test ./...` with no -count, and it reported ok on a deliberately
	// broken install.sh from cache: the one gate protecting the installer went
	// green without running. Reading the file here puts it in the cache key,
	// so editing install.sh invalidates these tests.
	if _, err := os.ReadFile(filepath.Join(root, "install.sh")); err != nil {
		t.Fatalf("install.sh not found from %s: %v", wd, err)
	}
	return root
}

// fixture builds the release install.sh will "download": a tarball holding an
// af that reports a version, a runner directory, and a checksums.txt that
// matches. The checksum has to be real, because refusing a download that does
// not match its checksum is behaviour worth keeping and a fixture that failed
// it would be indistinguishable from a break.
func fixture(t *testing.T, rel release) string {
	t.Helper()
	dir := t.TempDir()
	stage := filepath.Join(dir, archiveName(rel.bare))
	if err := os.MkdirAll(filepath.Join(stage, "runner", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	// src/main.ts is the file the engine stats to decide a directory is a
	// runner, so the fixture has to carry it for a placement test to mean
	// anything.
	if err := os.WriteFile(filepath.Join(stage, "runner", "src", "main.ts"), []byte("// fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	af := fmt.Sprintf("#!/bin/sh\necho \"antifailure %s (fixture)\"\n", rel.bare)
	if err := os.WriteFile(filepath.Join(stage, "af"), []byte(af), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "runner", "package.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The lockfile is part of what a release archive promises, and the
	// installer refuses an archive without it, so the fixture has to carry one
	// or every test here would be testing that refusal instead.
	if err := os.WriteFile(filepath.Join(stage, "runner", "package-lock.json"), []byte("{\"lockfileVersion\": 3}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tarball := archiveName(rel.bare) + ".tar.gz"
	cmd := exec.Command("tar", "-C", dir, "-czf", filepath.Join(dir, tarball), archiveName(rel.bare))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("tar: %v: %s", err, out)
	}
	blob, err := os.ReadFile(filepath.Join(dir, tarball))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(blob)
	line := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), tarball)
	if err := os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// session is one install, in its own HOME, with its own PATH.
type session struct {
	t        *testing.T
	home     string
	path     string
	env      map[string]string
	stubs    string
	fixtures string
	root     string
	// hidden accumulates tools removed from this session's PATH, so a test
	// about a machine missing all three sha256 tools can hide them one call at
	// a time and have the third hiding keep the first two.
	hidden []string
	// github stands in for github.com over a real socket.
	github *githubStandIn
	// wgetOnly is set once curl has been taken away, and run() re-checks it on
	// every invocation. A session that means to exercise the wget half and
	// silently runs curl instead proves nothing, and one already did.
	wgetOnly bool
	// asked is what AF_VERSION is set to. Empty means it is not set at all,
	// which is the state every customer's first install is in: the script
	// resolves "latest" itself. Every session used to set it, so the resolution
	// was the one part of this installer no test could reach.
	asked string
	// rel is the release this session's fixture and stand in serve.
	rel release
}

// archive is the archive file name this session's release is published under.
func (s *session) archive() string { return archiveName(s.rel.bare) + ".tar.gz" }

func newSession(t *testing.T) *session {
	t.Helper()
	return newSessionFor(t, legacyRelease)
}

// newSessionFor is a session that serves rel as the newest release and pins
// nothing: the asked field is set to the release's own tag, so an install asks
// for exactly what the fixture holds. A test that means to resolve latest clears
// it, as the latest tests do.
func newSessionFor(t *testing.T, rel release) *session {
	t.Helper()
	fx := fixture(t, rel)
	s := &session{
		t:        t,
		home:     t.TempDir(),
		fixtures: fx,
		stubs:    t.TempDir(),
		root:     repoRoot(t),
		env:      map[string]string{"SHELL": "/bin/zsh"},
		asked:    rel.tag,
		rel:      rel,
	}
	s.github = newStandIn(t, fx)
	s.github.set(func(g *githubStandIn) { g.tag = rel.tag })
	writeWrappers(t, s.stubs, s.github.base())
	s.path = s.stubs + ":/usr/bin:/bin:/usr/sbin:/sbin"
	return s
}

func (s *session) binDir() string { return filepath.Join(s.home, ".antifailure", "bin") }

// install pipes install.sh into sh, which is how curl | sh delivers it: the
// script arrives on stdin and there is no stdin left to prompt on.
func (s *session) install() string {
	s.t.Helper()
	out, err := s.run()
	if err != nil {
		s.t.Fatalf("install.sh failed: %v\n%s", err, out)
	}
	assertNumberedStepsAreIndented(s.t, out)
	return out
}

func (s *session) run() (string, error) {
	if s.wgetOnly && onPathIn(s.path, "curl") {
		s.t.Fatal("curl is reachable again in a session that removed it, so the wget half of the installer is not what this ran")
	}
	cmd := pipedInstall(s.t, s.root)
	cmd.Env = s.environ()
	out, err := cmd.CombinedOutput()
	assertNoRawToolErrorReachedTheReader(s.t, string(out))
	return string(out), err
}

// environ is the whole environment an installer run gets, and nothing else.
func (s *session) environ() []string {
	env := []string{
		"HOME=" + s.home,
		"PATH=" + s.path,
		"TERM=dumb",
	}
	if s.asked != "" {
		env = append(env, "AF_VERSION="+s.asked)
	}
	for k, v := range s.env {
		env = append(env, k+"="+v)
	}
	return env
}

// pipedInstall is `cat install.sh | sh` for the install.sh under root.
//
// The path is handed to the shell as an argument rather than pasted into the
// command. Pasted, a checkout under a directory with a space in its name, which
// is every checkout under macOS's "Application Support", gave cat two paths that
// did not exist; cat failed, sh read an empty script and exited 0, and every
// install() in this package "succeeded" having run nothing. The tests that look
// for a file then failed for a reason that had nothing to do with the
// installer, and any that only looked for an absence passed without testing
// anything. The stat is for the same silence: a pipeline reports the status of
// its last command, so a script that is not there is otherwise a clean run.
func pipedInstall(t *testing.T, root string) *exec.Cmd {
	t.Helper()
	script := filepath.Join(root, "install.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("there is no installer to run: %v", err)
	}
	return exec.Command("/bin/sh", "-c", `cat "$1" | sh`, "sh", script)
}

// assertNoRawToolErrorReachedTheReader is checked on EVERY invocation, and that
// placement is the whole point rather than a convenience.
//
// The shell half of this list is not new. install() has carried it since a read
// only profile append reported "Permission denied" before the explanation and a
// helper called without its argument reported "unbound variable" where the next
// steps go. What WAS wrong is where it lived: install() fatals when the run
// returned an error, so the list only ever ran on installs that SUCCEEDED, which
// are the runs least able to produce the defect. Every failure path test calls
// run() directly and was asserting nothing about raw output at all.
//
// That gap hid a second leak in the same breath as the first. `mkdir -p "$BIN_DIR"
// "$PREFIX"` was unguarded, so an unwritable target printed `mkdir: /path:
// Permission denied` straight after "Checksum verified" with none of the script's
// own words, and twice over whenever BIN_DIR sat under PREFIX. The repository had
// owned the right assertion for that since the profile defect and had it pointed
// at the wrong set of runs.
//
// The fetcher half catches the leak this function was added for, and it survived
// the same way. THREE tests drive an archive download to a
// refusal, TestAReleaseWithNoBuildForThisPlatformSaysThat,
// TestAVersionNobodyPublishedIsNotAMissingBuild and
// TestADownloadRefusedByARateLimitIsNotReportedAsAMissingBuild, and all three
// were green while the reader got `curl: (56) The requested URL returned error:
// 404` in front of the message each of those tests exists to protect. A test
// that only requires its own sentence to be PRESENT cannot see anything added
// beside it.
//
// Every signature here is some tool's own voice and nothing else speaks them:
// curl writes `curl: (<code>) ...` on stderr under -sS, wget prefixes `wget: ` in
// both the GNU and the BusyBox spellings, and `mkdir: ` is mkdir's. install.sh's
// own prose contains none of them, and the one occurrence of `wget: ` in the file
// is inside a comment, which never reaches a terminal.
//
// This is deliberately not a check that stderr is EMPTY. The script writes its
// own refusals there, and requiring silence would be a check on a different
// question. It is a check that whatever the reader is told, THIS SCRIPT said it.
func assertNoRawToolErrorReachedTheReader(t *testing.T, out string) {
	t.Helper()
	for _, voice := range []string{
		"curl: (", "wget: ", "mkdir: ",
		"unbound variable", "sh: line", "Permission denied", "command not found",
	} {
		if strings.Contains(out, voice) {
			t.Errorf("a raw tool error reached the reader: %q. Something other than this "+
				"script's own die() spoke, so the sentence composed for this case is sitting "+
				"beside output nobody wrote for a reader. Guard the command, discard its "+
				"stderr, and say what happened in this script's own words\n--- output ---\n%s",
				voice, out)
		}
	}
}

func (s *session) read(rel string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.home, rel))
	if err != nil {
		s.t.Fatalf("reading %s: %v", rel, err)
	}
	return string(b)
}

// newTerminal is the case the old script failed silently: a process that
// inherits nothing from the install, reading the profile the way a terminal
// emulator's interactive shell does.
func (s *session) newTerminal(shell string, args ...string) (string, error) {
	cmd := exec.Command(shell, args...)
	cmd.Env = []string{"HOME=" + s.home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=dumb"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func contains(t *testing.T, out, want string) {
	t.Helper()
	if !strings.Contains(out, want) {
		t.Errorf("output does not contain %q\n--- output ---\n%s", want, out)
	}
}

func absent(t *testing.T, out, unwanted string) {
	t.Helper()
	if strings.Contains(out, unwanted) {
		t.Errorf("output should not contain %q\n--- output ---\n%s", unwanted, out)
	}
}

// printedCommands are the indented lines the reader is meant to paste. Prose
// sits at column zero and every command is indented, which is what separates
// "run af doctor" as an instruction from the word af inside a sentence.
func printedCommands(out string) []string {
	var cmds []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ") && strings.TrimSpace(l) != "" {
			cmds = append(cmds, strings.TrimSpace(l))
		}
	}
	return cmds
}

// pasteHere is how the installer introduces the one line that fixes the terminal
// it ran in.
const pasteHere = "Paste this to fix it here:"

// pastedLine is the command printed under pasteHere, or nothing.
func pastedLine(out string) string {
	_, after, found := strings.Cut(out, pasteHere)
	if !found {
		return ""
	}
	return printedCommands(after)[0]
}

// The defect this file exists for, as an invariant rather than a string match:
// a bare `af` may only be printed once something earlier in the same output has
// made af resolvable.
func assertEveryPrintedAfIsReachable(t *testing.T, out string, alreadyOnPath bool) {
	t.Helper()
	reachable := alreadyOnPath
	// The last line of prose above a command, which is what says whether the
	// reader is told to paste it here or to add it to a file.
	prose := ""
	for _, l := range strings.Split(out, "\n") {
		c := strings.TrimSpace(l)
		if c == "" {
			continue
		}
		if !strings.HasPrefix(l, "  ") {
			prose = l
			continue
		}
		if strings.Contains(c, "export PATH=") || strings.HasPrefix(c, "fish_add_path") {
			// Only the pasteable form makes af reachable in this terminal. A
			// line the reader is told to add to a file does not.
			if strings.Contains(prose, pasteHere) {
				reachable = true
			}
			continue
		}
		if strings.HasPrefix(c, "af ") && !reachable {
			t.Errorf("printed %q while af is not reachable\n--- output ---\n%s", c, out)
		}
	}
}

// The full path branches print a path with ~ where one applies, because an
// absolute temp path is unreadable and a real home makes it long. Rather than
// match the string, expand it and run it: a printed path that does not execute
// is the same defect as a printed name that does not resolve.
func assertPrintedFullPathsRun(t *testing.T, s *session, out string) {
	t.Helper()
	found := 0
	for _, c := range printedCommands(out) {
		p := strings.Fields(c)[0]
		// The export line names the bin directory too, and is not a command
		// the reader is meant to run on its own.
		if !strings.HasSuffix(p, "/af") {
			continue
		}
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(s.home, strings.TrimPrefix(p, "~/"))
		}
		got, err := exec.Command(p).CombinedOutput()
		if err != nil {
			t.Errorf("printed %q, which does not run: %v\n%s", c, err, got)
			continue
		}
		if !strings.Contains(string(got), "antifailure 9.9.9") {
			t.Errorf("printed %q, which ran the wrong thing: %s", c, got)
		}
		found++
	}
	// One, not three. The installer used to print af doctor, af runner install
	// and af init, which was right about the order and wrong about the shape:
	// nothing in a printed list tells somebody who came back an hour later
	// which of them they had already run. af setup skips those itself.
	if found != 1 {
		t.Errorf("expected one next step as a full path, found %d\n--- output ---\n%s", found, out)
	}
}

// A numbered step's commands have to sit under the number that owns them. This
// is not fussiness: next_steps_rest takes its indent as a positional argument,
// and the call site that forgot it printed the two commands flush against the
// left margin under "2. Then:", which reads as a separate list rather than as
// the contents of step 2. The first version of that omission was worse, an
// "unbound variable" from set -u printed where the steps belong.
func assertNumberedStepsAreIndented(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "2. ") {
			continue
		}
		for _, rest := range lines[i+1:] {
			if strings.TrimSpace(rest) == "" || strings.HasPrefix(rest, "   ") {
				continue
			}
			if strings.HasPrefix(strings.TrimSpace(rest), "af ") ||
				strings.Contains(rest, "/af ") {
				t.Errorf("a command under %q is indented %d spaces, so it reads as its own list\n--- output ---\n%s",
					l, len(rest)-len(strings.TrimLeft(rest, " ")), out)
			}
			break
		}
	}
}

// zshPath finds the shell these tests need, rather than assuming /bin/zsh.
//
// The installer's whole subject is which profile file a shell reads, so a run
// that never starts a real zsh has not tested the thing. macOS always has one;
// a Linux runner does not unless somebody installed it. Both facts are true, so
// this refuses rather than skips wherever CI is set: a skipped check reads as a
// pass, and this is the check that proves the installer works at all.
func zshPath(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("zsh")
	if err == nil {
		return path
	}
	if os.Getenv("CI") != "" {
		t.Fatalf("zsh is not on PATH and CI is set, so this cannot be skipped: %v.\n"+
			"The workflow has to install it; these tests start a real zsh on purpose.", err)
	}
	t.Skipf("zsh is not on PATH, so the shell this test drives does not exist here: %v", err)
	return ""
}

// The whole point, end to end: install, then open a genuinely new terminal.
func TestTheDefaultInstallMakesANewTerminalWork(t *testing.T) {
	s := newSession(t)
	out := s.install()

	contains(t, out, "Added this to ~/.zshrc")
	contains(t, out, "AF_NO_MODIFY_PATH=1")
	assertEveryPrintedAfIsReachable(t, out, false)

	rc := s.read(".zshrc")
	want := `export PATH="$HOME/.antifailure/bin:$PATH"`
	if !strings.Contains(rc, want) {
		t.Fatalf("~/.zshrc does not export the bin dir:\n%s", rc)
	}
	// The line printed is the line written, or the reader cannot undo it.
	contains(t, out, want)

	got, err := s.newTerminal(zshPath(t), "-ic", "af")
	if err != nil {
		t.Fatalf("a new terminal could not find af: %v\n%s", err, got)
	}
	if !strings.Contains(got, "antifailure 9.9.9") {
		t.Errorf("a new terminal ran something, but not the installed af: %s", got)
	}
}

// The line offered for the terminal the installer ran in is pasted and run
// rather than pattern matched, because a message that looks right and does not
// work is the failure being fixed.
func TestThePastedLineFixesTheCurrentTerminal(t *testing.T) {
	s := newSession(t)
	out := s.install()

	paste := pastedLine(out)
	if paste == "" {
		t.Fatalf("no pasteable line for the current terminal\n%s", out)
	}

	// af setup writes files and belongs in the reader's project. A line pasted
	// wherever they happen to be must not run it.
	absent(t, paste, "af setup")

	// A shell with the installer's PATH and no profile sourced, which is what
	// the terminal that ran curl | sh actually is.
	cmd := exec.Command(zshPath(t), "-c", paste+" && af")
	cmd.Env = []string{"HOME=" + s.home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TERM=dumb"}
	got, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the pasted line did not make af work here: %v\n%s", err, got)
	}
	if !strings.Contains(string(got), "antifailure 9.9.9") {
		t.Errorf("the pasted line ran the wrong thing: %s", got)
	}
}

// Idempotency is load bearing now that this writes by default. Three runs,
// because two can hide an off by one that a third exposes.
func TestThreeRunsLeaveExactlyOneLine(t *testing.T) {
	s := newSession(t)
	s.install()
	after := s.read(".zshrc")
	s.install()
	s.install()
	final := s.read(".zshrc")

	if final != after {
		t.Errorf("runs two and three changed ~/.zshrc\nafter one:\n%s\nafter three:\n%s", after, final)
	}
	if n := strings.Count(final, ".antifailure/bin"); n != 1 {
		t.Errorf("~/.zshrc names the bin dir %d times after three installs, want 1:\n%s", n, final)
	}
}

// A second install from a terminal that predates the profile line must not
// repeat the "Added this" message, and must still hand back something that
// works here and now.
func TestASecondInstallSaysTheProfileAlreadyHasIt(t *testing.T) {
	s := newSession(t)
	s.install()
	out := s.install()

	contains(t, out, "already puts af on the PATH")
	absent(t, out, "Added this to")
	assertEveryPrintedAfIsReachable(t, out, false)
}

// Somebody who added the line by hand wrote the expanded path where the
// installer writes $HOME. Not recognising that is how a profile collects a
// duplicate on every run.
func TestAHandWrittenLineCountsAsAlreadyThere(t *testing.T) {
	s := newSession(t)
	line := fmt.Sprintf("export PATH=\"%s:$PATH\"\n", s.binDir())
	if err := os.WriteFile(filepath.Join(s.home, ".zshrc"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	s.install()
	if got := s.read(".zshrc"); got != line {
		t.Errorf("~/.zshrc was appended to when the line was already there:\n%s", got)
	}
}

func TestAlreadyOnPathWritesNothingExtraAndSaysNothingAboutPath(t *testing.T) {
	s := newSession(t)
	s.install()
	before := s.read(".zshrc")

	// Second install from a terminal that already has it, which is the shape
	// of every install after the first.
	s.path = s.binDir() + ":" + s.path
	out := s.install()

	contains(t, out, "Next:")
	contains(t, out, "af setup")
	absent(t, out, "start here")
	assertEveryPrintedAfIsReachable(t, out, true)
	if s.read(".zshrc") != before {
		t.Error("a run with the bin dir already on PATH changed the profile")
	}
}

func TestEachShellGetsItsOwnProfileFile(t *testing.T) {
	darwin := runtime.GOOS == "darwin"
	bashFile := ".bashrc"
	if darwin {
		bashFile = ".bash_profile"
	}
	cases := []struct {
		shell string
		file  string
		line  string
		other []string
	}{
		{
			shell: "/bin/zsh", file: ".zshrc",
			line:  `export PATH="$HOME/.antifailure/bin:$PATH"`,
			other: []string{".bashrc", ".bash_profile", ".profile", ".config/fish/config.fish"},
		},
		{
			shell: "/bin/bash", file: bashFile,
			line:  `export PATH="$HOME/.antifailure/bin:$PATH"`,
			other: []string{".zshrc", ".profile", ".config/fish/config.fish"},
		},
		{
			shell: "/usr/local/bin/fish", file: ".config/fish/config.fish",
			line:  `fish_add_path "$HOME/.antifailure/bin"`,
			other: []string{".zshrc", ".bashrc", ".bash_profile", ".profile"},
		},
	}
	for _, c := range cases {
		t.Run(filepath.Base(c.shell), func(t *testing.T) {
			s := newSession(t)
			s.env["SHELL"] = c.shell
			out := s.install()

			body, err := os.ReadFile(filepath.Join(s.home, c.file))
			if err != nil {
				t.Fatalf("%s was not written: %v\n%s", c.file, err, out)
			}
			if !strings.Contains(string(body), c.line) {
				t.Errorf("%s does not contain %q:\n%s", c.file, c.line, body)
			}
			contains(t, out, c.line)
			for _, o := range c.other {
				if _, err := os.Stat(filepath.Join(s.home, o)); err == nil {
					t.Errorf("%s was written for a %s user", o, filepath.Base(c.shell))
				}
			}
			assertEveryPrintedAfIsReachable(t, out, false)
		})
	}
}

// A shell whose startup file this cannot name gets told so and gets commands
// that run, rather than a guessed file and three names that will not resolve.
func TestAnUnrecognisedShellGuessesAtNothing(t *testing.T) {
	s := newSession(t)
	s.env["SHELL"] = "/bin/ksh"
	out := s.install()

	contains(t, out, "login shell is ksh")
	contains(t, out, "~/.profile")
	assertEveryPrintedAfIsReachable(t, out, false)
	assertPrintedFullPathsRun(t, s, out)

	entries, err := os.ReadDir(s.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".antifailure" {
			t.Errorf("guessed at %s for an unknown shell", e.Name())
		}
	}
}

// An empty SHELL rather than an absent one, because bash in sh mode fills an
// absent one in from the passwd entry, so this branch is only reachable on
// macOS by leaving it set and empty. A getent that fails stands in for a
// machine that does not have one, which is every macOS machine and is the state
// this branch is actually for.
func TestNoShellAtAllGuessesAtNothing(t *testing.T) {
	s := newSession(t)
	s.env["SHELL"] = ""
	if err := os.WriteFile(filepath.Join(s.stubs, "getent"), []byte("#!/bin/sh\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := s.install()

	contains(t, out, "because SHELL is not")
	assertEveryPrintedAfIsReachable(t, out, false)
	assertPrintedFullPathsRun(t, s, out)
	for _, f := range []string{".zshrc", ".bashrc", ".bash_profile", ".profile"} {
		if _, err := os.Stat(filepath.Join(s.home, f)); err == nil {
			t.Errorf("guessed at %s with no shell to go on", f)
		}
	}
}

func TestAfNoModifyPathTouchesNothing(t *testing.T) {
	s := newSession(t)
	s.env["AF_NO_MODIFY_PATH"] = "1"
	out := s.install()

	contains(t, out, "AF_NO_MODIFY_PATH is set")
	contains(t, out, "~/.zshrc was left alone")
	assertEveryPrintedAfIsReachable(t, out, false)
	assertPrintedFullPathsRun(t, s, out)

	entries, err := os.ReadDir(s.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".antifailure" {
			t.Errorf("AF_NO_MODIFY_PATH was set and %s was written anyway", e.Name())
		}
	}
}

// A profile that cannot be appended to is not a reason to print three commands
// that will not run.
func TestAProfileItCannotWriteIsReportedRatherThanIgnored(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read only file, so this cannot be provoked here")
	}
	s := newSession(t)
	rc := filepath.Join(s.home, ".zshrc")
	if err := os.WriteFile(rc, []byte("# mine\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	out := s.install()

	contains(t, out, "could not be written")
	if strings.Contains(out, "Permission denied") {
		t.Errorf("a raw shell error leaked above the message written to explain it:\n%s", out)
	}
	assertEveryPrintedAfIsReachable(t, out, false)
	assertPrintedFullPathsRun(t, s, out)
	if got := s.read(".zshrc"); got != "# mine\n" {
		t.Errorf("a read only profile was modified:\n%s", got)
	}
}

// And a TARGET DIRECTORY that cannot be created, which is the same failure one
// step earlier and was the last place in this script where a tool spoke instead
// of it.
//
// The test above is its sibling and shows why this one had to exist separately.
// That one provokes a read only PROFILE, which is a warning on a run that still
// succeeds, so it goes through install() and install() carried the raw error
// check. This provokes a read only INSTALL TARGET, which is fatal, so it goes
// through run(), and run() asserted nothing until the check moved there. The
// defect and the check that catches it were four lines apart in the same file for
// as long as the check sat in the wrong helper.
//
// AF_BIN_DIR rather than AF_PREFIX, for two reasons worth stating. It is the
// variable this change documents, so the sentence in quickstart.md about what
// happens when the write fails is measured here rather than asserted. And it is
// the arm that also proves the SECOND half of the defect: BIN_DIR and PREFIX went
// to one mkdir, BSD mkdir creates the argument that can be created before set -e
// stops the script, so an unwritable BIN_DIR used to leave an empty PREFIX behind
// as well.
func TestAnInstallDirectoryItCannotCreateIsReportedRatherThanLeftToMkdir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read only directory, so this cannot be provoked here")
	}
	s := newSession(t)
	locked := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	// Restored, because a read only directory inside t.TempDir() defeats the
	// cleanup that removes it and the failure would be reported against whatever
	// test ran next.
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	target := filepath.Join(locked, "bin")
	s.env["AF_BIN_DIR"] = target

	out, err := s.run()
	if err == nil {
		t.Fatalf("the installer succeeded although %s could not be created:\n%s", target, out)
	}
	// Its own words, naming the path and the way out. run() has already asserted
	// that mkdir did not speak, which is the other half of this.
	contains(t, out, target)
	contains(t, out, "could not be created")
	contains(t, out, "nothing was installed")
	if _, statErr := os.Stat(filepath.Join(target, "af")); statErr == nil {
		t.Error("af was installed into a directory that could not be created")
	}
	// The empty PREFIX the one shared mkdir used to leave behind. Asserted on the
	// FILESYSTEM rather than on the message, because it is a fact about what the
	// reader is left holding rather than about what they were told.
	if _, statErr := os.Stat(filepath.Join(s.home, ".antifailure")); statErr == nil {
		t.Errorf("a refused install left %s behind, so the reader has a half made "+
			"installation and no explanation of it", filepath.Join(s.home, ".antifailure"))
	}
}

func TestZdotdirIsRespected(t *testing.T) {
	s := newSession(t)
	zdot := filepath.Join(s.home, "cfg", "zsh")
	if err := os.MkdirAll(zdot, 0o755); err != nil {
		t.Fatal(err)
	}
	s.env["ZDOTDIR"] = zdot
	s.install()

	if _, err := os.Stat(filepath.Join(zdot, ".zshrc")); err != nil {
		t.Fatalf("ZDOTDIR was ignored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".zshrc")); err == nil {
		t.Error("wrote ~/.zshrc while ZDOTDIR named somewhere else")
	}
}

// GitHub Actions gives every step a fresh PATH, so a workflow that installs in
// one step and runs af in the next needs GITHUB_PATH written. The documented
// workflow does exactly that and did not work.
func TestGithubActionsGetsPathForLaterStepsAndKeepsItsProfile(t *testing.T) {
	s := newSession(t)
	gp := filepath.Join(t.TempDir(), "github_path")
	if err := os.WriteFile(gp, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.env["GITHUB_PATH"] = gp

	out := s.install()
	contains(t, out, "for the rest of this job")
	assertEveryPrintedAfIsReachable(t, out, true)
	absent(t, out, "export PATH=")

	body, err := os.ReadFile(gp)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(body)) != s.binDir() {
		t.Errorf("GITHUB_PATH is %q, want %q", string(body), s.binDir())
	}

	s.install()
	body, err = os.ReadFile(gp)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(body), s.binDir()); got != 1 {
		t.Errorf("GITHUB_PATH names the bin dir %d times after two installs, want 1:\n%s", got, body)
	}
	// GITHUB_PATH is the mechanism a job has; a runner's profile is not the
	// installer's to edit.
	if _, err := os.Stat(filepath.Join(s.home, ".zshrc")); err == nil {
		t.Error("the installer wrote ~/.zshrc in a CI job")
	}
}

// The installer is fed to sh from wherever the checkout is, and that can be
// a directory whose name has a space in it. This one runs it from such a copy
// and needs af to exist afterwards, which an empty script piped into sh cannot
// produce.
func TestTheHarnessRunsTheInstallerFromAPathWithASpace(t *testing.T) {
	s := newSession(t)
	checkout := filepath.Join(t.TempDir(), "a checkout with spaces")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile(filepath.Join(s.root, "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "install.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	s.root = checkout
	out := s.install()
	if _, err := os.Stat(filepath.Join(s.binDir(), "af")); err != nil {
		t.Fatalf("the installer did not run from %q, although the run reported success: %v\n%s", checkout, err, out)
	}
}

// AF_PREFIX with no HOME is an ordinary shape inside a container, and the
// script dereferences HOME in several places that have to survive it.
func TestNoHomeStillInstalls(t *testing.T) {
	s := newSession(t)
	prefix := filepath.Join(t.TempDir(), "opt", "af")
	cmd := pipedInstall(t, s.root)
	cmd.Env = []string{
		"PATH=" + s.path,
		"AF_VERSION=" + version,
		"AF_PREFIX=" + prefix,
		"TERM=dumb",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("install.sh failed with no HOME: %v\n%s", err, out)
	}
	contains(t, string(out), "HOME is not set")
	contains(t, string(out), filepath.Join(prefix, "bin")+"/af setup")
	assertEveryPrintedAfIsReachable(t, string(out), false)
	assertPrintedFullPathsRun(t, s, string(out))
	if _, err := os.Stat(filepath.Join(prefix, "bin", "af")); err != nil {
		t.Fatalf("af was not installed: %v", err)
	}
}

// A bin dir outside HOME cannot be written as $HOME/... into a profile, and
// writing it that way would produce a line that silently points nowhere.
func TestAPrefixOutsideHomeIsWrittenAbsolute(t *testing.T) {
	s := newSession(t)
	prefix := filepath.Join(t.TempDir(), "opt", "af")
	s.env["AF_PREFIX"] = prefix
	s.install()

	got := s.read(".zshrc")
	want := fmt.Sprintf("export PATH=\"%s/bin:$PATH\"", prefix)
	if !strings.Contains(got, want) {
		t.Errorf("~/.zshrc has %q, want it to contain %q", got, want)
	}
	if strings.Contains(got, "$HOME/opt") {
		t.Errorf("a prefix outside HOME was written as $HOME:\n%s", got)
	}
}

// A directory outside HOME that the reader has already put on their PATH is
// one they manage. Writing a profile line for something that already works is
// the unrequested change worth not making.
func TestADirectoryOutsideHomeAlreadyOnPathIsLeftAlone(t *testing.T) {
	s := newSession(t)
	prefix := filepath.Join(t.TempDir(), "opt", "af")
	s.env["AF_PREFIX"] = prefix
	s.path = filepath.Join(prefix, "bin") + ":" + s.path
	out := s.install()

	contains(t, out, "Next:")
	assertEveryPrintedAfIsReachable(t, out, true)
	if _, err := os.Stat(filepath.Join(s.home, ".zshrc")); err == nil {
		t.Error("wrote a profile line for a directory already on PATH outside HOME")
	}
}

// The checksum refusal is the one failure path STATUS already claimed was
// tested. It was not.
func TestABadChecksumRefusesToInstall(t *testing.T) {
	s := newSession(t)
	bad := fmt.Sprintf("%s  %s.tar.gz\n", strings.Repeat("0", 64), name())
	if err := os.WriteFile(filepath.Join(s.fixtures, "checksums.txt"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := s.run()
	if err == nil {
		t.Fatalf("a mismatched checksum installed anyway:\n%s", out)
	}
	contains(t, out, "does not match its published checksum")
	if _, err := os.Stat(filepath.Join(s.binDir(), "af")); err == nil {
		t.Error("af was installed despite the checksum mismatch")
	}
	if _, err := os.Stat(filepath.Join(s.home, ".zshrc")); err == nil {
		t.Error("a refused install still edited the profile")
	}
}

// The second command the installer prints has to be one that can succeed.
//
// It could not: install.sh put the runner source at $PREFIX/runner, which is
// where af looks for an INSTALLED runner, and `af runner install` searches
// $PREFIX/bin/runner and $PREFIX/share/antifailure/runner for a SOURCE. So on
// every machine installed with curl | sh it answered AF-AGT-004 and advised
// running itself. Reproduced against the released v0.1.1 binary.
func TestTheRunnerSourceLandsWhereRunnerInstallLooks(t *testing.T) {
	s := newSession(t)
	s.install()

	prefix := filepath.Join(s.home, ".antifailure")
	// The path runnerSource builds from the binary's own directory:
	// dir(af)/../share/antifailure/runner.
	want := filepath.Join(prefix, "share", "antifailure", "runner", "src", "main.ts")
	if _, err := os.Stat(want); err != nil {
		t.Errorf("no runner source where af runner install looks: %v", err)
	}
	// And not at the installed location, which is af runner install's output
	// rather than its input. A source there is a runner with no node_modules
	// that af test finds first and fails on inside node.
	if _, err := os.Stat(filepath.Join(prefix, "runner")); err == nil {
		t.Error("the runner source was left where an installed runner belongs")
	}
}

func TestAHalfInstalledRunnerFromAnOlderInstallerIsCleanedUp(t *testing.T) {
	s := newSession(t)
	stale := filepath.Join(s.home, ".antifailure", "runner", "src")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "main.ts"), []byte("// stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.install()
	if _, err := os.Stat(filepath.Join(s.home, ".antifailure", "runner")); err == nil {
		t.Error("a runner with no node_modules survived, so af test still finds it first")
	}
}

func TestARealInstalledRunnerIsNotDeleted(t *testing.T) {
	s := newSession(t)
	installed := filepath.Join(s.home, ".antifailure", "runner")
	if err := os.MkdirAll(filepath.Join(installed, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(installed, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installed, "src", "main.ts"), []byte("// mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.install()
	if _, err := os.Stat(filepath.Join(installed, "node_modules")); err != nil {
		t.Errorf("an installed runner with dependencies was deleted: %v", err)
	}
}

// A new af leaves the copy that af runner install made as it was, and af test runs
// that copy, so the installer says when the two differ.
func TestAnOldInstalledRunnerIsNamedAtTheEnd(t *testing.T) {
	const says = "still use the old runner"
	s := newSession(t)
	absent(t, s.install(), says)
	copied := filepath.Join(s.home, ".antifailure", "runner")
	shipped := filepath.Join(s.home, ".antifailure", "share", "antifailure", "runner")
	if out, err := exec.Command("cp", "-R", shipped, copied).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v: %s", err, out)
	}
	if err := os.MkdirAll(filepath.Join(copied, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	absent(t, s.install(), says)
	for _, name := range []string{"src/main.ts", "package-lock.json"} {
		path := filepath.Join(copied, filepath.FromSlash(name))
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		out := s.install()
		contains(t, out, says)
		if !strings.HasSuffix(strings.TrimSpace(out), "af runner install") {
			t.Errorf("the step is not the last line:\n%s", out)
		}
		if err := os.WriteFile(path, before, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A dependency named at the end of a successful install costs a minute. The
// same one discovered three commands later is a bug report.
func TestMissingNodeIsNamedWhileTheReaderIsStillLooking(t *testing.T) {
	s := newSession(t)
	if _, err := exec.LookPath("node"); err == nil {
		// The session PATH is deliberately narrow, but say so rather than
		// silently testing nothing if that ever changes.
		if strings.Contains(s.path, filepath.Dir(mustLookPath(t, "node"))) {
			t.Skip("node is on the session PATH, so its absence cannot be provoked")
		}
	}
	out := s.install()
	contains(t, out, "node was not found")
	contains(t, out, "22.6")
	contains(t, out, "https://nodejs.org")
}

func TestNodePresentSaysNothingAboutNode(t *testing.T) {
	s := newSession(t)
	if err := os.WriteFile(filepath.Join(s.stubs, "node"), []byte("#!/bin/sh\necho v24.0.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := s.install()
	absent(t, out, "node was not found")
}

func mustLookPath(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// af looks for the runner it shipped with relative to ITSELF, at
// <bin>/../share/antifailure/runner, never under AF_PREFIX. The runner used to
// go under AF_PREFIX whatever AF_BIN_DIR said, so an install into a custom bin
// directory reported success with a runner `af runner install` could not find.
func TestACustomBinDirKeepsTheRunnerWhereAFLooks(t *testing.T) {
	s := newSession(t)
	tools := filepath.Join(s.home, ".local")
	s.env["AF_BIN_DIR"] = filepath.Join(tools, "bin")
	s.install()

	want := filepath.Join(tools, "share", "antifailure", "runner", "src", "main.ts")
	if _, err := os.Stat(want); err != nil {
		t.Errorf("with AF_BIN_DIR=%s the runner is not where af looks for it: %v", s.env["AF_BIN_DIR"], err)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".antifailure", "share", "antifailure", "runner")); err == nil {
		t.Error("the runner went under AF_PREFIX, where an af in a custom bin directory never looks")
	}
}

// An upgrade that cannot write the new runner leaves the old installation as it
// was. It used to replace af first and then rm -rf the old runner before
// copying the new one, so a copy that failed left a new af and no runner.
func TestAnUpgradeThatCannotWriteTheRunnerLeavesTheOldInstall(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write a read only directory, so this cannot be provoked here")
	}
	s := newSession(t)
	s.install()

	share := filepath.Join(s.home, ".antifailure", "share", "antifailure")
	marker := filepath.Join(share, "runner", "OLD")
	if err := os.WriteFile(marker, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	af := filepath.Join(s.binDir(), "af")
	if err := os.WriteFile(af, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The directory the new runner is staged in cannot take a new entry, so
	// the copy fails before anything is replaced.
	if err := os.Chmod(share, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(share, 0o755) })

	out, err := s.run()
	if err == nil {
		t.Fatalf("the upgrade succeeded although the runner could not be written:\n%s", out)
	}
	contains(t, out, "nothing was installed")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the old runner is gone after a failed upgrade: %v", err)
	}
	if body, _ := os.ReadFile(af); string(body) != "#!/bin/sh\necho old\n" {
		t.Errorf("af was replaced by an upgrade that then failed, so it no longer matches its runner")
	}
	entries, _ := os.ReadDir(share)
	for _, e := range entries {
		if e.Name() != "runner" {
			t.Errorf("a failed upgrade left %s behind in %s", e.Name(), share)
		}
	}
}
