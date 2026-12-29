package report

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func olderButton() Finding {
	return Finding{
		Rule: "ui.dead_control", Level: LevelWarn, Older: true, FromPage: true,
		Title: "Dead control on /cart", Where: "/cart", Count: 1,
		Detail: "Nothing happens. To see it: Open /cart, then press Pay.", Fix: "Connect Pay to checkout.",
	}
}

func ExampleRun_Markdown_olderProblems() {
	r := Run{InterfaceInspected: true, Findings: []Finding{olderButton()}}
	_, fold, _ := strings.Cut(r.Markdown(), "<details>")
	body, _, _ := strings.Cut(fold, "</details>")
	fmt.Println(strings.TrimSpace(body))
	// Output:
	// <summary>1 older problem, and everything else this run recorded</summary>
	//
	// **Older problems**
	//
	// The target branch shows these problems too, so they were there before this change and do not count against it.
	//
	// Dead control on /cart `ui.dead_control` on `/cart`
	//
	// Nothing happens.
	//
	// - See it again: Open /cart, then press Pay.
	// - Fix: Connect Pay to checkout.
}

func TestOlderProblemsAreNotWarnings(t *testing.T) {
	r := Run{InterfaceInspected: true, Findings: []Finding{olderButton()}}
	require.Empty(t, r.warnings())
	require.Equal(t, VerdictPass, r.Verdict())
	require.Equal(t, "The interface was checked.", r.Headline())
	require.Equal(t, MayMergeYes, r.Answer().MayMerge)
	_, found := r.Worst()
	require.False(t, found)
	body := r.Comment()
	require.Contains(t, body, "**Checked:** 1 older problem.")
	require.Contains(t, body, "<summary>1 older problem, and")
	require.NotContains(t, strings.ToLower(body), "warning")

	second := Finding{Rule: "ui.low_contrast", Level: LevelWarn, Older: true, Title: "Faint text"}
	warning := Finding{Rule: "migration_lock", Level: LevelWarn, Title: "A slow lock"}
	r.Findings = append(r.Findings, warning, second)
	require.Equal(t, []Finding{warning}, r.warnings())
	require.Equal(t, VerdictWarn, r.Verdict())
	require.Equal(t, "Nothing failed, with 1 warning.", r.Headline())
	body = r.Comment()
	require.Contains(t, body, "**Checked:** 1 warning, 2 older problems.")
	require.Contains(t, body, "<summary>1 warning, 2 older problems, and")
	above, fold, ok := strings.Cut(body, "<details>")
	require.True(t, ok)
	warnings, older, ok := strings.Cut(fold, "**Older problems**")
	require.True(t, ok)
	require.Contains(t, warnings, "**Warnings**")
	require.Contains(t, warnings, "A slow lock")
	require.NotContains(t, older, "A slow lock")
	for _, title := range []string{"Dead control on /cart", "Faint text"} {
		require.NotContains(t, above, title)
		require.NotContains(t, warnings, title)
		require.Contains(t, older, title)
		require.Equal(t, 1, strings.Count(body, title))
	}

	r.Findings = []Finding{warning}
	require.NotContains(t, strings.ToLower(r.Comment()), "older problem")
}

func TestOlderProblemsLeaveEveryOtherAnswerAlone(t *testing.T) {
	for _, verdict := range []string{VerdictPass, VerdictFail, VerdictFlaky, VerdictBlocked, VerdictUnverified} {
		t.Run(verdict, func(t *testing.T) {
			r := Run{Declared: 1, Workflows: []Workflow{{Name: "pay", Verdict: verdict}}}
			before, heading := r.Answer(), r.Headline()
			r.Findings = []Finding{olderButton()}
			require.Equal(t, verdict, r.Verdict())
			require.Equal(t, before, r.Answer())
			require.Equal(t, heading, r.Headline())
			require.Contains(t, r.Markdown(), "**Older problems**")
		})
	}
}

func TestOlderProblemsKeepTheSameSharingRules(t *testing.T) {
	f := olderButton()
	f.Title = "Pay <img> @octocat"
	f.Detail = "No response. To see it: Press **Pay**."
	f.Fix = "See https://evil.test/cart"
	f.Quoted = "private line"
	r := Run{InterfaceInspected: true, Findings: []Finding{f}}
	shared := r.ForSharing()
	require.True(t, shared.Findings[0].FromPage)
	require.True(t, shared.Findings[0].Older)
	require.Equal(t, seeQuoted, shared.Findings[0].Quoted)
	require.Equal(t, "private line", r.Findings[0].Quoted)
	data, err := json.Marshal(shared)
	require.NoError(t, err)
	require.Contains(t, string(data), `"older":true`)
	require.NotContains(t, string(data), "private line")
	require.NotContains(t, string(data), "FromPage")
	body := r.Comment()
	require.Contains(t, body, "**Older problems**")
	require.Contains(t, body, "octocat")
	require.Contains(t, body, "evil.test")
	for _, live := range []string{"<img>", "@octocat", "**Pay**", "https://evil", "private line"} {
		require.NotContains(t, body, live)
	}
}
