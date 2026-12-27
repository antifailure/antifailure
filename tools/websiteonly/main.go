// Command websiteonly says whether a pull request changes the website and nothing
// else.
//
//	go run ./tools/websiteonly -base <commit> -head <commit>
//
// It prints one word and says why on stderr: website-only, everything, or unknown
// when the change could not be read. Whoever asks has to treat unknown as the
// answer that runs more tests, and which one that is depends on the question. The
// long engine and Windows tests cannot be changed by a file under www/, so a
// pull request that holds nothing else does not wait for them. They run on main
// after the merge.
//
// A doubt is never answered with website-only. Running a test that was not needed
// costs minutes. Leaving one out that was needed puts a change on main that
// nobody tested. So the paths that count are a list of what is allowed, and not a
// list of what is not, and a diff that cannot be read in full is no answer.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

const (
	websiteOnly = "website-only"
	everything  = "everything"
	unknown     = "unknown"
)

// site is the website, and notes holds the release note that goes with a change.
// docs/ is not here, because the engine embeds the documentation pages, and
// web/packages/website is not either, because the console and the API use it.
const (
	site  = "www/"
	notes = ".changes/"
)

func main() {
	base := flag.String("base", "", "the commit the pull request merges into")
	head := flag.String("head", "", "the last commit of the pull request")
	root := flag.String("root", ".", "the repository")
	flag.Parse()
	answer, why := decide(*root, *base, *head)
	report(os.Stdout, os.Stderr, answer, why)
}

func report(out, log io.Writer, answer, why string) {
	_, _ = fmt.Fprintf(log, "%s: %s\n", answer, why)
	_, _ = fmt.Fprintln(out, answer)
}

func decide(root, base, head string) (answer, why string) {
	diff, err := rawDiff(root, base, head)
	if err != nil {
		return unknown, err.Error()
	}
	changes, err := parse(diff)
	if err != nil {
		return unknown, err.Error()
	}
	return judge(changes)
}

// change is one path and the kind of file on each side. A side where the file does
// not exist has the mode 000000.
type change struct {
	path     string
	old, new string
}

func judge(changes []change) (answer, why string) {
	website := 0
	for _, c := range changes {
		for _, mode := range []string{c.old, c.new} {
			switch mode {
			case "000000", "100644", "100755":
			case "120000":
				return everything, fmt.Sprintf("%s is a symbolic link, so it can stand for a file anywhere", c.path)
			case "160000":
				return everything, fmt.Sprintf("%s is a submodule, so its files are not in this diff", c.path)
			default:
				return everything, fmt.Sprintf("%s has the mode %q, which this does not know", c.path, mode)
			}
		}
		switch {
		case strings.HasPrefix(c.path, site):
			website++
		case strings.HasPrefix(c.path, notes):
		default:
			return everything, fmt.Sprintf("%s is outside %s and %s", c.path, site, notes)
		}
	}
	if website == 0 {
		return everything, "no file of the website changed"
	}
	return websiteOnly, fmt.Sprintf("all %d changed files are in %s or %s", len(changes), site, notes)
}

// rawDiff is what the pull request changes, measured from where it left the base.
func rawDiff(root, base, head string) (string, error) {
	for name, sha := range map[string]string{"base": base, "head": head} {
		// A branch name moves, and a word that starts with a hyphen is an option.
		if len(sha) != 40 || strings.Trim(sha, "0123456789abcdef") != "" {
			return "", fmt.Errorf("the %s is %q, which is not a full commit id", name, sha)
		}
	}
	bases, err := git(root, "merge-base", "--all", base, head)
	if err != nil {
		return "", fmt.Errorf("where the change left the base is unknown: %w", err)
	}
	from := strings.Fields(bases)
	if len(from) != 1 {
		return "", fmt.Errorf("the change left the base in %d places, so no one diff holds it", len(from))
	}
	// With renames off, a moved file is one file deleted and one added, so both of
	// its names are here. A repository can tell git to hide submodules.
	return git(root, "diff", "--raw", "-z", "--no-renames", "--no-ext-diff", "--no-abbrev",
		"--ignore-submodules=none", from[0], head)
}

func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)+" "+err.Error()))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}

// parse reads `git diff --raw -z`, where a file is two fields:
//
//	:100644 100644 <old id> <new id> M NUL path NUL
//
// It refuses whatever does not have that shape, and does not skip it.
func parse(raw string) ([]change, error) {
	if raw == "" {
		return nil, errors.New("the diff is empty")
	}
	body, whole := strings.CutSuffix(raw, "\x00")
	fields := strings.Split(body, "\x00")
	if !whole || len(fields)%2 != 0 {
		return nil, errors.New("the diff ends in the middle of a file")
	}
	var out []change
	for i := 0; i < len(fields); i += 2 {
		head, path := strings.Fields(fields[i]), fields[i+1]
		if len(head) != 5 || !strings.HasPrefix(head[0], ":") || path == "" {
			return nil, fmt.Errorf("the diff has a line this cannot read: %q", fields[i])
		}
		if !strings.Contains("AMDT", head[4]) {
			return nil, fmt.Errorf("%s has the change %q, which this does not know", path, head[4])
		}
		out = append(out, change{path: path, old: strings.TrimPrefix(head[0], ":"), new: head[1]})
	}
	return out, nil
}
