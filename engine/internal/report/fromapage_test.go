package report

import (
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
		require.Contains(t, comment(false), live, "the control: written plainly it would be live")
	}
}
