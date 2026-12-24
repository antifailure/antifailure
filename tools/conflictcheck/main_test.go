package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

// Each of these is one assertion in its own function rather than a table with
// stacked requires, because a helper that stops at the first failure hides
// every assertion after it, and an assertion that can never be seen going red
// is not an assertion.

func TestTheThreeMarkersGitWrites(t *testing.T) {
	for _, line := range []string{
		"<<<<<<< HEAD",
		"<<<<<<< ours",
		"||||||| merged common ancestors",
		">>>>>>> 406000d0 (enterprise: a way to ask, a way to read it, and a first operator)",
		"=======",
	} {
		if !isMarker(line) {
			t.Errorf("did not recognise a marker git writes: %q", line)
		}
	}
}

// The reason `=======` is matched exactly and the others by prefix. Every line
// here appears in this repository's own documentation, and calling any of them
// a conflict would make the gate one somebody turns off.
func TestPunctuationThatIsNotAConflict(t *testing.T) {
	for _, line := range []string{
		"=========",                      // a rule under a heading
		"======",                         // six, one short
		"| --- | --- |",                  // a table separator
		"<<<<<<<",                        // seven angle brackets and no space
		">>>>>>>",                        // the same, closing
		"    <<<<<<< HEAD",               // indented, so inside a code fence
		"Setext heading",                 //
		"=== a shell script section ===", //
	} {
		if isMarker(line) {
			t.Errorf("called ordinary text a conflict marker: %q", line)
		}
	}
}

// An exemption with no reason is refused. A row that says only a path cannot be
// told apart from somebody silencing a finding they did not understand.
func TestAnExemptionWithNoReasonIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	if err := writeFile(path, "docs/merging.md\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readExemptions(path); err == nil {
		t.Fatal("a row with no reason was accepted")
	}
}

func TestAnExemptionWhoseReasonIsOnlyWhitespaceIsRefused(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	if err := writeFile(path, "docs/merging.md\t   \n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readExemptions(path); err == nil {
		t.Fatal("a row whose reason is whitespace was accepted")
	}
}

func TestAnExemptionWithAReasonIsRead(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/exemptions.tsv"
	body := "# a comment\n\ndocs/merging.md\tthis page teaches somebody to resolve one, so it quotes the markers\n"
	if err := writeFile(path, body); err != nil {
		t.Fatal(err)
	}
	got, err := readExemptions(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["docs/merging.md"] == "" {
		t.Fatalf("expected one row with a reason, got %v", got)
	}
}

// A missing file is not an error, and that is the honest state today: nothing
// in this repository needs exempting, so the file does not exist.
func TestAMissingExemptionFileIsNotAnError(t *testing.T) {
	got, err := readExemptions(t.TempDir() + "/absent.tsv")
	if err != nil {
		t.Fatalf("a missing exemption file was an error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no rows, got %v", got)
	}
}

func writeFile(path, body string) error {
	return osWriteFile(path, []byte(body), 0o644)
}

// tree writes a fixture repository. The markers in these tests are always
// written inside a string on a line that starts with something else, because a
// marker at the start of a line of this file is a marker this tool finds in
// its own test.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const unfinished = "| a | b |\n<<<<<<< HEAD\n| ours |\n=======\n| theirs |\n>>>>>>> 406000d0\n"

// The positive control, against the walk rather than against isMarker. A scan
// that found nothing anywhere would satisfy every refusal below.
func TestAnUnfinishedMergeIsFoundWhereItIs(t *testing.T) {
	root := tree(t, map[string]string{
		"docs/reference/control-plane.md": unfinished,
		"readme.md":                       "nothing here\n",
	})
	res := scan(root, nil)
	if len(res.findings) != 3 {
		t.Fatalf("found %d markers, want the 3 git wrote: %+v", len(res.findings), res.findings)
	}
	if got := res.findings[0]; got.path != "docs/reference/control-plane.md" || got.line != 2 {
		t.Errorf("the first marker is reported at %s:%d", got.path, got.line)
	}
	if !refused(res, nil) {
		t.Fatal("a tree carrying an unfinished merge was not refused")
	}
}

// The other direction. A gate tightened until nothing passes is the same
// defect wearing the opposite sign.
func TestACleanTreeIsReadAndPasses(t *testing.T) {
	root := tree(t, map[string]string{
		"main.go":      "package main\n\nfunc main() {}\n",
		"docs/page.md": "Heading\n=========\n\n| --- | --- |\n",
	})
	res := scan(root, nil)
	if res.files != 2 {
		t.Fatalf("read %d files, want 2", res.files)
	}
	if len(res.unreadable) != 0 {
		t.Fatalf("a readable tree reported paths it could not read: %v", res.unreadable)
	}
	if refused(res, nil) {
		t.Fatalf("a clean readable tree was refused: %+v", res)
	}
}

// A tree with no files in it is not a tree with no unfinished merge in it.
// This printed "0 files, no unresolved merge" and exited 0, which is what a
// recipe pointed at the wrong directory would have reported for ever.
func TestReadingNothingIsRefusedRatherThanReportedClean(t *testing.T) {
	res := scan(t.TempDir(), nil)
	if len(res.findings) != 0 || res.files != 0 {
		t.Fatalf("an empty directory: %d findings, %d files", len(res.findings), res.files)
	}
	if !refused(res, nil) {
		t.Fatal("a walk that read no file at all was reported clean")
	}
}

func TestAMissingRootIsNotASilentPass(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	res := scan(missing, nil)
	if len(res.unreadable) != 1 || !strings.Contains(res.unreadable[0], "does-not-exist") {
		t.Fatalf("a root that does not exist was not recorded as unreadable: %v", res.unreadable)
	}
	if !refused(res, nil) {
		t.Fatal("a root that does not exist was reported clean")
	}
}

// The file that carries the markers is the one that will not open. The open
// error used to end in a bare `return nil`, so this tree printed the clean
// sentence with the merge sitting in it.
func TestAFileItCannotOpenIsNotACleanTree(t *testing.T) {
	if os.Geteuid() == 0 {
		// Root reads a 0000 file, so the case cannot be built here. Loudly in
		// CI rather than as a quiet skip, as tools/scanrepo does.
		if os.Getenv("CI") != "" {
			t.Fatal("running as root, so the unreadable file case cannot be built and was NOT checked")
		}
		t.Skip("running as root: chmod 000 does not stop a read")
	}
	root := tree(t, map[string]string{
		"readme.md":    "nothing here\n",
		"docs/page.md": unfinished,
	})
	closed := filepath.Join(root, "docs", "page.md")
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o600) })

	res := scan(root, nil)
	if len(res.findings) != 0 {
		t.Fatalf("the unreadable file was read after all: %+v", res.findings)
	}
	if res.files != 1 {
		t.Fatalf("read %d files, want the 1 readable one", res.files)
	}
	if len(res.unreadable) != 1 || !strings.Contains(res.unreadable[0], "page.md") {
		t.Fatalf("a file that would not open was not recorded: %v", res.unreadable)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with a file that would not open was reported clean")
	}
}

// An exemption is used by the file it names and by nothing else, and one that
// matched nothing is reported so the file cannot rot into a permanent
// allowance.
func TestAnExemptionCoversItsFileAndAStaleOneIsReported(t *testing.T) {
	root := tree(t, map[string]string{
		"docs/merging.md": unfinished,
		"readme.md":       "nothing here\n",
	})
	exempt := map[string]string{
		"docs/merging.md": "this page teaches somebody to resolve one",
		"docs/gone.md":    "a page that has since been fixed",
	}
	res := scan(root, exempt)
	if len(res.findings) != 0 {
		t.Fatalf("an exempt file was reported: %+v", res.findings)
	}
	stale := staleExemptions(exempt, res)
	if len(stale) != 1 || stale[0] != "docs/gone.md" {
		t.Fatalf("stale exemptions are %v, want only docs/gone.md", stale)
	}
	if !refused(res, stale) {
		t.Fatal("a stale exemption did not refuse")
	}
}

// An exemption for a file the walk never read is not stale. Telling somebody
// "the row can go" for a file behind a directory the walk could not enter is
// advice to delete a row that is still needed, and the next readable run
// refuses that file. The closed directory still refuses the run, and a row
// for a file that really is gone is still reported next to it.
func TestAnExemptFileBehindAClosedDirectoryIsNotCalledStale(t *testing.T) {
	if os.Geteuid() == 0 {
		if os.Getenv("CI") != "" {
			t.Fatal("running as root, so the unreadable directory case cannot be built and was NOT checked")
		}
		t.Skip("running as root: chmod 000 does not stop a read")
	}
	root := tree(t, map[string]string{
		"docs/x/merging.md": unfinished,
		"readme.md":         "nothing here\n",
	})
	closed := filepath.Join(root, "docs", "x")
	if err := os.Chmod(closed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	exempt := map[string]string{
		"docs/x/merging.md": "this page teaches somebody to resolve one",
		"docs/gone.md":      "a page that has since been fixed",
	}

	res := scan(root, exempt)
	stale := staleExemptions(exempt, res)
	if len(stale) != 1 || stale[0] != "docs/gone.md" {
		t.Fatalf("stale exemptions are %v, want only docs/gone.md", stale)
	}
	if len(res.unreadable) != 1 || !strings.Contains(res.unreadable[0], "x") {
		t.Fatalf("the closed directory was not recorded: %v", res.unreadable)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with a directory the walk could not enter was reported clean")
	}
}

// The same for a file whose read failed before it reached a marker: its tail
// was never examined, so its row is not proven stale either.
func TestAnExemptFileWhoseReadFailedIsNotCalledStale(t *testing.T) {
	exempt := map[string]string{"docs/merging.md": "this page teaches somebody to resolve one"}
	res := result{used: map[string]bool{}}
	res.read(strings.NewReader("nothing here\n"), "/repo/readme.md", "readme.md", exempt)
	res.read(failingRead("| a | b |\n"), "/repo/docs/merging.md", "docs/merging.md", exempt)
	if stale := staleExemptions(exempt, res); len(stale) != 0 {
		t.Fatalf("an exemption for a file read only in part was called stale: %v", stale)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with a file read only in part was reported clean")
	}
}

// The walk carries on past what it cannot enter, so the refusal names every
// hole rather than the first one. Two closed directories either side of a
// readable file: a walk that stopped at the first would list one path and
// never reach the file.
func TestEveryDirectoryItCannotEnterIsListed(t *testing.T) {
	if os.Geteuid() == 0 {
		if os.Getenv("CI") != "" {
			t.Fatal("running as root, so the unreadable directory case cannot be built and was NOT checked")
		}
		t.Skip("running as root: chmod 000 does not stop a read")
	}
	root := tree(t, map[string]string{
		"a/page.md": unfinished,
		"b.md":      "nothing here\n",
		"c/page.md": unfinished,
	})
	for _, dir := range []string{"a", "c"} {
		closed := filepath.Join(root, dir)
		if err := os.Chmod(closed, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
	}

	res := scan(root, nil)
	if len(res.unreadable) != 2 {
		t.Fatalf("listed %d paths it could not enter, want both closed directories: %v",
			len(res.unreadable), res.unreadable)
	}
	if res.files != 1 {
		t.Fatalf("read %d files, want the 1 readable one between the closed directories", res.files)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with directories the walk could not enter was reported clean")
	}
}

// The stat is the third place a file could go missing quietly. A directory
// with read permission and no search permission lists its entries and refuses
// an lstat on any of them, so the walk sees the file and cannot ask what it
// is.
func TestAFileItCannotStatIsNotACleanTree(t *testing.T) {
	if os.Geteuid() == 0 {
		if os.Getenv("CI") != "" {
			t.Fatal("running as root, so the file that cannot be statted cannot be built and was NOT checked")
		}
		t.Skip("running as root: a missing search permission does not stop an lstat")
	}
	root := tree(t, map[string]string{
		"readme.md":    "nothing here\n",
		"docs/page.md": unfinished,
	})
	listable := filepath.Join(root, "docs")
	if err := os.Chmod(listable, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(listable, 0o755) })

	res := scan(root, nil)
	if len(res.findings) != 0 {
		t.Fatalf("the file behind the closed directory was read after all: %+v", res.findings)
	}
	if res.files != 1 {
		t.Fatalf("read %d files, want the 1 readable one", res.files)
	}
	if len(res.unreadable) != 1 || !strings.Contains(res.unreadable[0], "page.md") {
		t.Fatalf("a file the walk could list and not stat was not recorded: %v", res.unreadable)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with a file that could not be statted was reported clean")
	}
}

// failingRead is a disk giving up partway through a file: what was read so
// far, then an error rather than the end.
func failingRead(before string) io.Reader {
	return io.MultiReader(strings.NewReader(before), iotest.ErrReader(errors.New("input/output error")))
}

// A read that fails partway is a file whose tail was never examined, and the
// scanner's loop ends for that exactly as it ends after the last line. It is
// missed, not counted as read. The readable file first, so that the refusal
// below comes from the missed path rather than from a walk that read nothing.
func TestAReadThatStopsEarlyIsNotAFileRead(t *testing.T) {
	res := result{used: map[string]bool{}}
	res.read(strings.NewReader("nothing here\n"), "/repo/readme.md", "readme.md", nil)
	res.read(failingRead("| a | b |\n"), "/repo/docs/page.md", "docs/page.md", nil)

	if res.files != 1 {
		t.Fatalf("counted %d files as read, want only the one that reached its end", res.files)
	}
	if len(res.unreadable) != 1 || !strings.Contains(res.unreadable[0], "docs/page.md") ||
		!strings.Contains(res.unreadable[0], "input/output error") {
		t.Fatalf("a read that failed partway was not recorded with its reason: %v", res.unreadable)
	}
	if !refused(res, nil) {
		t.Fatal("a tree with a file read only in part was reported clean")
	}
}

// The other half of a failed read: the markers it did reach are real, and
// throwing them away with the rest would hide the one thing the check found.
func TestMarkersSeenBeforeAReadFailedAreStillReported(t *testing.T) {
	res := result{used: map[string]bool{}}
	res.read(failingRead(unfinished), "/repo/docs/page.md", "docs/page.md", nil)
	if len(res.findings) != 3 {
		t.Fatalf("reported %d markers from before the failure, want the 3 git wrote: %+v",
			len(res.findings), res.findings)
	}
}

// The size bound lets a file of exactly maxFile bytes through, so the reader
// has to finish it. With the scanner's limit at maxFile, a file that size with
// no newline stopped with ErrTooLong one read short of its end, and the tree
// was refused for a file it had been told to read. Its one line is a marker
// here so that reading it to its end is visible as a finding.
func TestAFileOfExactlyTheBoundIsReadToItsEnd(t *testing.T) {
	const open = ">>>>>>> "
	body := open + strings.Repeat("x", maxFile-len(open))
	if len(body) != maxFile {
		t.Fatalf("the fixture is %d bytes, want exactly %d", len(body), maxFile)
	}
	root := tree(t, map[string]string{"blob.txt": body})

	res := scan(root, nil)
	if len(res.unreadable) != 0 {
		t.Fatalf("a file inside the size bound could not be read: %v", res.unreadable)
	}
	if res.files != 1 || len(res.findings) != 1 || res.findings[0].line != 1 {
		t.Fatalf("read %d files and found %+v, want the one line of the one file", res.files, res.findings)
	}
}
