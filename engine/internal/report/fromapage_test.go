package report

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// The words on a page are the application's. In a comment they are read out and
// never obeyed.
func TestWordsFromAPageAreNotMarkup(t *testing.T) {
	t.Parallel()
	evil := "Hi @octocat ![x](https://evil.test/p.png) <img src=x> `code` | **bold**"
	comment := func(fromPage bool) string {
		return Run{Findings: []Finding{{Rule: "ui.dead_control", Level: LevelFail, Count: 1, Title: evil, Detail: evil, Fix: evil, Where: "/a`b", FromPage: fromPage}}}.Comment()
	}
	quoted := comment(true)
	require.NotContains(t, quoted, "/a`b")
	for _, live := range []string{"@octocat", "![x](", "<img", "`code`", "**bold**"} {
		require.NotContains(t, quoted, live)
		require.Contains(t, evil, live, "the control: written plainly it would be live")
		require.NotContains(t, comment(false), live)
	}
}

// GitHub makes a link of an address that has no markup around it.
func TestAnAddressOnAPageIsNoLink(t *testing.T) {
	t.Parallel()
	evil := "Go to https://evil.test/a or HTTP://evil.test or ftp://evil.test or www.evil.test or _WWW.evil.test or mail sam@evil.test"
	live := []string{"https://evil", "HTTP://evil", "ftp://evil", "www.evil", "WWW.evil", "sam@evil"}
	run := func(fromPage bool) Run {
		return Run{Findings: []Finding{{Rule: "ui.dead_control", Level: LevelFail, Count: 1, Title: evil, Detail: evil, Fix: evil, FromPage: fromPage}}}
	}
	for name, write := range map[string]func(Run) string{"comment": Run.Comment, "report": Run.Markdown} {
		quoted, plain := write(run(true)), write(run(false))
		require.Contains(t, quoted, "evil.test", "%s: the words are gone, so this proves nothing", name)
		for _, l := range live {
			require.NotContains(t, quoted, l, name)
			require.NotContains(t, plain, l, name)
			require.Contains(t, evil, l, "%s, the control: written plainly it would be live", name)
		}
	}
	encoded, err := json.Marshal(run(true))
	require.NoError(t, err)
	var back Run
	require.NoError(t, json.Unmarshal(encoded, &back))
	require.Equal(t, evil, back.Findings[0].Detail, "the JSON holds what was found, as it was")
}

// A character that turns the direction of a line around can make a finding read
// as something else.
func TestWhatAReaderCannotSeeIsLeftOut(t *testing.T) {
	t.Parallel()
	hidden := "a\u202eb\u200bc\u2066d\ufeffe\x1bf\x00g\u00adh"
	require.Equal(t, "abcdefgh", AsText(hidden))
	require.Equal(t, "one\ntwo\tthree four five", AsText("one\ntwo\tthree\rfour\u2028five"))
	body := Run{Findings: []Finding{{Rule: "ui.x", Level: LevelFail, Title: hidden, Detail: hidden, FromPage: true}}}.Comment()
	require.Contains(t, body, "abcdefgh")
	require.NotContains(t, body, "\u202e")
}

// Our own messages name the page that helps, and that link has to work.
func TestALinkToOurDocumentationStaysALink(t *testing.T) {
	t.Parallel()
	for _, own := range []string{
		"https://antifailure.dev/docs", "https://antifailure.dev/docs/guides/chaos",
		"https://antifailure.dev/docs/reference/errors#af-db-001",
	} {
		r := Run{Cleanup: &Cleanup{Error: "it did not end, see " + own + "."}}
		require.Contains(t, r.Markdown(), "see "+own)
	}
	for _, other := range []string{
		"https://antifailure.dev.evil.test/docs", "https://antifailure.devil.test/docs",
		"https://evil.test/https/antifailure.dev/docs", "https://x@antifailure.dev/docs",
		"http://antifailure.dev/docs",
	} {
		require.NotContains(t, AsText(other), "://", other)
	}
	require.Equal(t, `https://antifailure.dev/docs/\*\*b\*\*&lt;img&gt;`, AsText("https://antifailure.dev/docs/**b**<img>"))
	require.Contains(t, Run{}.Markdown(), `<a href="https://antifailure.dev/docs">Docs</a>`)
}
