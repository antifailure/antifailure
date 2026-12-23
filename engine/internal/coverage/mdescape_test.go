package coverage

import (
	"strings"
	"testing"
)

// injectionReport is a report whose route pattern, unmatched request and note
// carry the values a hostile path could hold: a newline, a link, raw HTML, a
// mention and a backtick.
func injectionReport() Report {
	inv := Inventory{
		Routes: []Route{
			{Kind: KindPage, Method: "GET", Pattern: "/x\n[x](https://evil.example) <img src=x> @someone `tick`", Source: "app/x/page.tsx", Framework: "nextapp"},
		},
		Notes: []string{"ping @someone | pipe"},
	}
	visits := []Visit{
		{Source: "load", Method: "GET", Path: "/evil/<img>@someone", Observed: true},
		{Source: "load", Method: "GET", Path: "/evil/<img>", Observed: true},
	}
	return Compute(inv, visits, Options{})
}

// TestCoverageMarkdownEscapesHostileValues checks that a hostile path, route
// pattern and note cannot add a link, HTML, a mention or a new line to the PR
// comment. Every item must stay on one line that starts with a list marker.
func TestCoverageMarkdownEscapesHostileValues(t *testing.T) {
	out := injectionReport().Markdown(0)

	// Inside a code span the link and the tag are shown as typed, not rendered,
	// so the check is that they stay inside their span on one line, and that no
	// mention survives without its zero width space.
	if strings.Contains(out, "@someone") {
		t.Errorf("Markdown contains a bare mention:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "evil") && !strings.HasPrefix(line, "- ") {
			t.Errorf("a hostile value started a new line: %q\n%s", line, out)
		}
	}
	wantRoute := "- `` GET /x [x](https://evil.example) <img src=x> @\u200Bsomeone `tick` ``\n"
	if !strings.Contains(out, wantRoute) {
		t.Errorf("route item not escaped as one code span, want line %q:\n%s", wantRoute, out)
	}
	// The request is reduced first. A part that names somebody is replaced whole,
	// and angle brackets in one that does not come out percent-encoded.
	for _, want := range []string{"- `GET /evil/:token`\n", "- `GET /evil/%3Cimg%3E`\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("unmatched request not reduced and escaped as one code span, want %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "- ping @\u200Bsomeone \\| pipe\n") {
		t.Errorf("note not escaped as text:\n%s", out)
	}
}

// TestCoverageMarkdownPatternWithTripleBackticks checks that a backtick run in a
// pattern cannot close the code span early: the fence is one longer than the
// longest run.
func TestCoverageMarkdownPatternWithTripleBackticks(t *testing.T) {
	inv := Inventory{Routes: []Route{{Kind: KindPage, Method: "GET", Pattern: "/a```b", Source: "app"}}}
	out := Compute(inv, nil, Options{}).Markdown(0)
	if !strings.Contains(out, "- ````GET /a```b````\n") {
		t.Errorf("triple-backtick pattern not fenced with four backticks:\n%s", out)
	}
}

// TestCoverageMdCodeFencesAndPads checks the code span helper on its own: the
// fence grows past the longest backtick run, and a value that starts or ends
// with a backtick is padded so the fence stays separate from it.
func TestCoverageMdCodeFencesAndPads(t *testing.T) {
	cases := map[string]string{
		"plain":         "`plain`",
		"a```b":         "````a```b````",
		"`edge":         "`` `edge ``",
		"edge`":         "`` edge` ``",
		"":              "",
		"line\nbreak":   "`line break`",
		"x\r\n\ty":      "`x y`",
		"a @user":       "`a @\u200Buser`",
		"[l](http://e)": "`[l](http://e)`",
	}
	for in, want := range cases {
		if got := mdCode(in); got != want {
			t.Errorf("mdCode(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCoverageMdCodeCapsLength checks that a long value is cut to 160 runes and
// ends with an ellipsis, so a single item cannot flood the comment.
func TestCoverageMdCodeCapsLength(t *testing.T) {
	got := mdCode(strings.Repeat("a", 400))
	inner := strings.TrimSuffix(strings.TrimPrefix(got, "`"), "`")
	if n := len([]rune(inner)); n != 160 {
		t.Errorf("capped code span holds %d runes, want 160: %q", n, got)
	}
	if !strings.HasSuffix(inner, ellipsis) {
		t.Errorf("capped value does not end with an ellipsis: %q", got)
	}
}

// TestCoverageMdTextEscapesMetacharacters checks the running-text helper: each
// Markdown metacharacter is backslash-escaped, a mention is broken, control
// characters collapse to one space and the length is capped at 300 runes.
func TestCoverageMdTextEscapesMetacharacters(t *testing.T) {
	if got, want := mdText(`a*b_c[d](e)<f>#g+h-i!j|k~l&m\n`), "a\\*b\\_c\\[d\\]\\(e\\)\\<f\\>\\#g\\+h\\-i\\!j\\|k\\~l\\&m\\\\n"; got != want {
		t.Errorf("mdText metacharacters\n got %q\nwant %q", got, want)
	}
	if got, want := mdText("hi @sam"), "hi @\u200Bsam"; got != want {
		t.Errorf("mdText mention %q, want %q", got, want)
	}
	if got, want := mdText("a\r\nb\tc"), "a b c"; got != want {
		t.Errorf("mdText control characters %q, want %q", got, want)
	}
	long := mdText(strings.Repeat("b", 400))
	if n := len([]rune(long)); n != 300 || !strings.HasSuffix(long, ellipsis) {
		t.Errorf("mdText cap: %d runes, suffix ok %v", n, strings.HasSuffix(long, ellipsis))
	}
}

// TestCoverageTextKeepsPlainValues checks that the terminal rendering shows a
// hostile path on one line and otherwise unchanged.
func TestCoverageTextKeepsPlainValues(t *testing.T) {
	out := injectionReport().Text(0)
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "evil") && strings.TrimSpace(line) == "" {
			t.Errorf("blank line from a hostile value")
		}
	}
	if !strings.Contains(out, "GET /x [x](https://evil.example) <img src=x> @someone `tick`") {
		t.Errorf("terminal text changed the route value beyond collapsing control characters:\n%s", out)
	}
}

// TestCoverageUnreadableAddressRecordsNothing checks that an observed address
// with a control character, which no URL parser accepts, is dropped rather than
// stored with the character in it. The report must not show a line break from a
// request.
func TestCoverageUnreadableAddressRecordsNothing(t *testing.T) {
	inv := Inventory{Routes: []Route{{Kind: KindPage, Method: "GET", Pattern: "/x", Source: "app/x/page.tsx"}}}
	visits := []Visit{{Source: "load", Method: "GET", Path: "/evil\n<img src=x>", Observed: true}}
	rep := Compute(inv, visits, Options{})
	if rep.UnmatchedObservedCount != 0 || len(rep.UnmatchedObserved) != 0 {
		t.Fatalf("an unreadable address was recorded: %+v", rep.UnmatchedObserved)
	}
	if strings.Contains(rep.Markdown(0), "evil") {
		t.Errorf("an unreadable address reached the Markdown:\n%s", rep.Markdown(0))
	}
}
