// Command conflictcheck refuses a repository carrying an unresolved merge.
//
// THE FAILURE THAT EARNED IT. A pull request merged with literal conflict
// markers committed into docs/src/content/docs/reference/control-plane.md:
// `<<<<<<< HEAD`, `=======`, and `>>>>>>> 406000d0` around six table rows, two
// of which were the same variable described twice. It reached main, it was in
// the release being prepared, and it was published documentation for the one
// page an operator reads to configure the product.
//
// Every gate this repository has was green about it. Nothing looks for the
// markers, and everything that could have noticed was answering a different
// question: markdown does not fail to parse, prosecheck reads punctuation,
// varcheck and config-docs.test.ts ask whether a variable is DOCUMENTED, and a
// row inside a conflict block still reads as documented to all three. The one
// gate that did go red, wirecheck, went red for a consequence rather than the
// cause: it reported a variable as documented with no way to set it, which sent
// two people looking at Terraform. The cause was four lines of git output in a
// table.
//
// WHY IT IS NOT PART OF ANOTHER TOOL. scanrepo walks the same tree with the
// same skip list and would have been the cheap place to put this. It answers
// "does this repository carry a live credential", using the engine's own
// detector so the check and the proxy cannot disagree. This answers "is any
// file in this repository a merge somebody did not finish". Two questions, and
// a tool that answers two questions reports one number for both.
//
// WHAT IT CANNOT CATCH, said here rather than discovered later. It sees the
// markers git writes and nothing else. A conflict resolved by keeping one side
// whole, when the correct resolution was the union of both, leaves no marker
// and is invisible to this and to git: that is the merge-only defect this
// repository has already shipped, and the instrument for it is diffing the
// resolution against BOTH parents rather than reading it. A file that
// legitimately contains a marker, a document about resolving conflicts for
// instance, needs a row in the exemption file, because a rule with no way to
// say "this one is deliberate" gets deleted the first time it is wrong.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// markers are what git writes into a file it could not merge. The trailing
// space matters on two of the three: a markdown heading of seven equals signs
// is not a conflict, and neither is a line of angle brackets in a diff quoted
// inside a code fence. `=======` is exact-match for the same reason: a table
// separator row or a rule of equals signs is longer or shorter than seven.
var markers = []struct {
	prefix string
	exact  bool
}{
	{prefix: "<<<<<<< "},
	{prefix: "||||||| "},
	{prefix: ">>>>>>> "},
	{prefix: "=======", exact: true},
}

// skipDirs are not source, and one of them is the reason this is not a plain
// grep: .git holds real conflict markers in its own objects and index.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "bin": true,
	".next": true, "vendor": true, "test-results": true, "playwright-report": true,
	"out": true, "coverage": true,
}

// exemptionFile lists paths that may carry a marker, with the reason. Same
// mechanism as tools/docs/figure-exemptions.tsv and the wiring exemptions: the
// reason is mandatory, and a row matching nothing is reported, so the file
// cannot rot into a permanent allowance for a file that has since been fixed.
const exemptionFile = "tools/docs/conflict-exemptions.tsv"

const maxFile = 4 << 20

type finding struct {
	path string
	line int
	text string
}

// result is what the walk found AND what it managed to look at. The second
// half is the point, for the reason tools/scanrepo gives at length: no finding
// only means no unresolved merge when files is not zero and unreadable is
// empty. This tool printed "0 files, no unresolved merge" for a root that held
// nothing, and the same sentence for a file carrying all three markers that it
// could not open.
type result struct {
	findings []finding
	// files is how many regular files were read to their end.
	files int
	// unreadable is every path the walk could not look at, with the reason. A
	// directory here takes its whole subtree with it.
	unreadable []string
	// unlooked is the same paths relative to the root, slash separated, so an
	// exemption can be matched against them.
	unlooked []string
	// used is every exempt path that did carry a marker.
	used map[string]bool
}

// refused is the decision, split out from the printing so that a test can
// reach it. Four ways to refuse: a marker, a stale exemption, a path that
// could not be read, and a walk that read nothing at all. A file that could
// not be read and a walk that read nothing used to print the sentence a clean
// tree prints.
func refused(res result, stale []string) bool {
	return len(res.findings) > 0 || len(stale) > 0 || len(res.unreadable) > 0 || res.files == 0
}

// missed records a path the walk could not look at, with the reason.
func (res *result) missed(path, rel string, err error) {
	res.unreadable = append(res.unreadable, fmt.Sprintf("%s (%v)", path, err))
	res.unlooked = append(res.unlooked, rel)
}

// relTo is path relative to root, slash separated. When there is no relative
// form it is the path as given, which matches no exemption and so leaves every
// row to be judged on what was read.
func relTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(rel)
}

// read examines one file to its end and adds what it found to res: its
// markers, and either one more file read or one more path missed.
//
// It takes a reader rather than opening the file itself, so that a test can
// hand it a read that fails partway through, which no file on a working disk
// does on request.
func (res *result) read(r io.Reader, path, rel string, exempt map[string]string) {
	s := bufio.NewScanner(r)
	// One byte past the size bound. The scanner gives up with ErrTooLong when
	// a line fills its whole buffer, and it checks that before it reads again,
	// so with a limit of exactly maxFile a file of exactly maxFile bytes and no
	// newline stops one read short of its end. The bound lets that file
	// through, so the buffer has to be able to hold all of it.
	s.Buffer(make([]byte, 0, 64*1024), maxFile+1)
	n := 0
	var found []finding
	for s.Scan() {
		n++
		line := s.Text()
		if !isMarker(line) {
			continue
		}
		if _, ok := exempt[rel]; ok {
			res.used[rel] = true
			continue
		}
		found = append(found, finding{path: rel, line: n, text: line})
	}
	// A read that stopped early is a file whose tail was never examined,
	// and the loop above ends the same way for that as for the last line.
	// The markers it did see before stopping are still reported.
	if err := s.Err(); err != nil {
		res.missed(path, rel, err)
	} else {
		res.files++
	}
	res.findings = append(res.findings, found...)
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}

	exempt, err := readExemptions(filepath.Join(root, exemptionFile))
	if err != nil {
		fmt.Fprintf(os.Stderr, "conflictcheck: %v\n", err)
		os.Exit(1)
	}

	res := scan(root, exempt)
	stale := staleExemptions(exempt, res)

	if !refused(res, stale) {
		fmt.Printf("conflictcheck: %d files, no unresolved merge, %d exemptions all still needed\n",
			res.files, len(exempt))
		return
	}

	for _, f := range res.findings {
		fmt.Printf("%s:%d carries a merge conflict marker\n    %s\n", f.path, f.line, f.text)
	}
	for _, p := range stale {
		fmt.Printf("%s is exempt in %s and carries no marker, so the row can go\n", p, exemptionFile)
	}
	if len(res.findings) > 0 {
		fmt.Printf("\nconflictcheck: %d files, %d unresolved merge markers\n", res.files, len(res.findings))
		fmt.Printf("Finish the merge. If both sides were meant to survive, the resolution is the\n")
		fmt.Printf("union of them, and neither git nor the compiler can tell you that: diff the\n")
		fmt.Printf("result against BOTH parents rather than reading it.\n")
	}
	// The two ways of having looked at less than the tree, reported separately
	// because they send somebody to different places.
	if res.files == 0 {
		fmt.Fprintf(os.Stderr,
			"conflictcheck: read 0 files under %s, so this check is looking in the wrong place "+
				"rather than at a tree with no unfinished merge. Point it at the repository root.\n", root)
	}
	if len(res.unreadable) > 0 {
		fmt.Fprintf(os.Stderr,
			"conflictcheck: read %d files and could not look at %d more:\n", res.files, len(res.unreadable))
		for _, u := range res.unreadable {
			fmt.Fprintf(os.Stderr, "  %s\n", u)
		}
		fmt.Fprintf(os.Stderr,
			"\nA conflict marker in one of those would not have been found. Make them readable "+
				"and run this again, or add the directory to skipDirs with a reason.\n")
	}
	os.Exit(1)
}

// scan walks a tree and reports every conflict marker in it, along with what
// it was able to read.
//
// The walk continues past a path it cannot read rather than stopping, so the
// refusal lists every path that was missed instead of only the first. Every
// one of those is recorded and main refuses on the list. A failed stat and a
// failed open each used to end in a bare `return nil`, and a read that stopped
// early was never asked why, so a file never examined, or examined only in
// part, sat inside a tree reported clean.
func scan(root string, exempt map[string]string) result {
	res := result{used: map[string]bool{}}

	// WalkDir hands every failure to the callback and the callback records it
	// and carries on, so there is no error left for the walk itself to return.
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			res.missed(path, relTo(root, path), err)
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			res.missed(path, relTo(root, path), err)
			return nil
		}
		// Not failures: a socket, a device or a symlink has nothing in it to
		// read, and the size bound is a decision rather than an accident.
		if info.Size() > maxFile || !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			res.missed(path, path, err)
			return nil
		}
		rel = filepath.ToSlash(rel)

		f, err := os.Open(path)
		if err != nil {
			res.missed(path, rel, err)
			return nil
		}
		defer func() { _ = f.Close() }()

		res.read(f, path, rel, exempt)
		return nil
	})
	sort.Strings(res.unreadable)
	return res
}

// staleExemptions are the rows that matched nothing. A row that no longer
// matches anything is dead, and dead rows in an exemption file read as
// protection that is not there.
//
// A row for a path the walk could not look at, or one inside a directory it
// could not enter, is left out: its file was never read, so it is neither
// proven stale nor proven needed, and "the row can go" would be advice to
// delete a row that may still be needed. The unreadable path refuses the run
// on its own.
func staleExemptions(exempt map[string]string, res result) []string {
	var stale []string
	for path := range exempt {
		if !res.used[path] && !unlooked(path, res.unlooked) {
			stale = append(stale, path)
		}
	}
	sort.Strings(stale)
	return stale
}

// unlooked reports whether path is one of the paths the walk could not look
// at, or lies under one of them.
func unlooked(path string, missed []string) bool {
	for _, m := range missed {
		if m == "." || path == m || strings.HasPrefix(path, m+"/") {
			return true
		}
	}
	return false
}

func isMarker(line string) bool {
	for _, m := range markers {
		if m.exact {
			if line == strings.TrimSuffix(m.prefix, " ") {
				return true
			}
			continue
		}
		if strings.HasPrefix(line, m.prefix) {
			return true
		}
	}
	return false
}

// readExemptions reads path<TAB>reason. A missing file is not an error: the
// honest state today is that nothing needs exempting.
func readExemptions(path string) (map[string]string, error) {
	out := map[string]string{}
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for i, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("%s:%d has no reason. An exemption with no argument behind it cannot be told apart from somebody silencing a finding they did not understand", path, i+1)
		}
		out[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	return out, nil
}

// osWriteFile is os.WriteFile, named so the test can write a fixture without
// importing os for one call.
func osWriteFile(path string, b []byte, perm os.FileMode) error {
	return os.WriteFile(path, b, perm)
}
