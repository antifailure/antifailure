package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Plain words, on the pages a new developer reads first.
//
// The reader knows Postgres and GitHub and has never heard of Antifailure. The
// punctuation rules cannot help them: a page full of private words passes every
// one. So these pages also refuse the words only this project uses, and the
// "this rather than that" sentence that filled the documentation.
//
// The list of pages is explicit. A page joins it when it has been rewritten,
// and a listed page that is missing fails the check, so a rename cannot quietly
// take a page out.
var plainPages = []string{
	"README.md",
	"AGENTS.md",
	"CONTRIBUTING.md",
	".github/pull_request_template.md",
	"docs/src/content/docs/index.md",
	"docs/src/content/docs/getting-started/quickstart.md",
	"docs/src/content/docs/getting-started/install.md",
	"docs/src/content/docs/getting-started/hosted.md",
	"docs/src/content/docs/concepts/goldens.md",
	"docs/src/content/docs/concepts/masking.md",
	"docs/src/content/docs/concepts/verification.md",
	"docs/src/content/docs/concepts/egress.md",
	"docs/src/content/docs/concepts/agents.md",
	"docs/src/content/docs/concepts/insights.md",
	"docs/src/content/docs/concepts/oracle.md",
	"docs/src/content/docs/concepts/journal.md",
	"docs/src/content/docs/concepts/load.md",
	"docs/src/content/docs/concepts/sql-workloads.md",
	"docs/src/content/docs/guides/workflows.md",
	"docs/src/content/docs/guides/personas.md",
	"docs/src/content/docs/guides/model-keys.md",
	"docs/src/content/docs/guides/build.md",
	"docs/src/content/docs/reference/errors.md",
	"docs/src/content/docs/reference/mcp.md",
	"www/lib/nav.ts",
	"www/app/about/page.tsx",
	"www/app/careers/page.tsx",
	"www/app/contact/page.tsx",
	"www/app/request-demo/page.tsx",
	"www/app/llms.txt/route.ts",
	"www/content/compare",
	"www/components/pages/compare",
	"www/lib/compare.ts",
	"www/components/home",
	"www/components/pages/case-studies",
	"www/components/pages/product",
	"www/components/pages/security",
	"www/components/pages/solutions",
}

var plainExts = map[string]bool{
	".md": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true,
}

// plainWords are what to avoid and what to write.
//
// "golden" needs a word in front of it, because `golden` is also the name of a
// command and of keys in the code. The phrase can wrap across lines, so every
// space in a pattern matches a line break too.
var plainWords = []struct {
	pattern *regexp.Regexp
	what    string
	instead string
}{
	{regexp.MustCompile(`(?i)\brather\s+than\b`), `"rather than"`, "what happens, and leave the other half out"},
	{regexp.MustCompile(`(?i)\b(?:a|the|masked|verified|unverified|each|every|one)\s+goldens?\b`), `"golden"`, `"safe database copy"`},
	{regexp.MustCompile(`(?i)\battest(?:ation|ations|ed)\b`), `"attestation"`, `"scan report"`},
	{regexp.MustCompile(`(?i)\bsidecars?\b`), `"sidecar"`, `"gateway"`},
	{regexp.MustCompile(`(?i)\bjournal(?:ed|s)\b`), `"journaled"`, `"logged"`},
	{regexp.MustCompile(`(?i)\bsealed\b`), `"sealed"`, `"closed" or "encrypted"`},
	{regexp.MustCompile(`(?i)\brehears(?:e|es|ed|ing)\b`), `"rehearse"`, `"test" or "run"`},
	{regexp.MustCompile(`(?i)\breferential\s+subsets?\b`), `"referential subset"`, `"related rows, copied together"`},
	{regexp.MustCompile(`(?i)\bfail[- ]closed\b`), `"fail closed"`, `"blocked by default"`},
	{regexp.MustCompile(`(?i)\bload[- ]bearing\b`), `"load bearing"`, `"important", or why it matters`},
}

var (
	fencedBlock  = regexp.MustCompile("(?ms)^[ \t]*```.*?^[ \t]*```[ \t]*$")
	styleBlock   = regexp.MustCompile(`(?s)<style>.*?</style>`)
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
	lineComment  = regexp.MustCompile(`(?m)(^|[ \t])//.*$`)
)

// blank replaces a match with spaces, keeping line breaks so that a finding
// after it still has the right line number.
func blank(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, s)
}

// CheckPlain reports the private words in one page.
//
// Commands and settings keep their names, so code is left out: fenced blocks and
// backtick spans in Markdown. In the site's source, comments are left out,
// because a visitor never sees them.
func CheckPlain(name, body string) []finding {
	text := body
	if filepath.Ext(name) == ".md" {
		text = fencedBlock.ReplaceAllStringFunc(text, blank)
		text = styleBlock.ReplaceAllStringFunc(text, blank)
		text = inlineCode.ReplaceAllStringFunc(text, blank)
	} else {
		text = blockComment.ReplaceAllStringFunc(text, blank)
		text = lineComment.ReplaceAllStringFunc(text, blank)
	}
	lines := strings.Split(body, "\n")
	var out []finding
	for _, w := range plainWords {
		for _, at := range w.pattern.FindAllStringIndex(text, -1) {
			num := strings.Count(text[:at[0]], "\n") + 1
			out = append(out, finding{
				file: name, num: num, line: lines[num-1],
				what: w.what + " means nothing to a new reader", instead: w.instead,
			})
		}
	}
	return out
}

// plainFiles lists the files behind plainPages.
func plainFiles(root string) ([]string, error) {
	var out []string
	for _, page := range plainPages {
		before := len(out)
		err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(page)), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !plainExts[filepath.Ext(p)] {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			out = append(out, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("reading %s, which must stay in plain words: %w", page, err)
		}
		if len(out) == before {
			return nil, fmt.Errorf("%s has no page to read, so its plain words were not checked", page)
		}
	}
	return out, nil
}

// checkPlainPages reads every page on the list.
func checkPlainPages(root string) (int, []finding, error) {
	files, err := plainFiles(root)
	if err != nil {
		return 0, nil, err
	}
	var found []finding
	for _, f := range files {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			return 0, nil, err
		}
		found = append(found, CheckPlain(f, string(body))...)
	}
	return len(files), found, nil
}

// runPlain reports the private words on the listed pages.
func runPlain(root string, out io.Writer) error {
	files, found, err := checkPlainPages(root)
	if err != nil {
		return err
	}
	for _, f := range found {
		_, _ = fmt.Fprintf(out, "%s:%d  %s. Write %s.\n    %s\n", f.file, f.num, f.what, f.instead, strings.TrimSpace(f.line))
	}
	_, _ = fmt.Fprintf(out, "prosecheck: %d files in plain words, %d %s a new reader would not understand\n",
		files, len(found), plural(len(found), "place", "places"))
	if len(found) > 0 {
		return fmt.Errorf("%d %s use words only this project knows", len(found), plural(len(found), "place", "places"))
	}
	return nil
}
