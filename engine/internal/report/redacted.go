package report

import (
	"reflect"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// asWritten are the fields Redacted leaves alone. A program finds a result by
// them, and none can hold the text of an error, for the reason beside each.
var asWritten = map[redact.Field]bool{
	// Made by env.EnvID from the project and the branch. It holds only lower
	// case letters, digits and hyphens, and it ends in a hash.
	{Of: reflect.TypeFor[Run](), Name: "Environment"}: true,
	// A git commit, from GitHub or from git itself.
	{Of: reflect.TypeFor[Run](), Name: "Commit"}: true,
	// The --docs flag, or our own address.
	{Of: reflect.TypeFor[Run](), Name: "DocsBase"}: true,
	// The person who opened the pull request chose it, and the pull request
	// shows it. Replacing part of it would hide nothing. It would also tell that
	// person when a branch name they chose holds a secret of the run.
	{Of: reflect.TypeFor[Run](), Name: "Branch"}: true,
	// A name fixed in the engine or in the runner.
	{Of: reflect.TypeFor[Finding](), Name: "Rule"}: true,
	// Fail, warn or ignore.
	{Of: reflect.TypeFor[Finding](), Name: "Level"}: true,
	// One of three words, and two levels. The control plane decides by them.
	{Of: reflect.TypeFor[Conclusion](), Name: "Answer"}:      true,
	{Of: reflect.TypeFor[Conclusion](), Name: "CheckFailed"}: true,
	{Of: reflect.TypeFor[Conclusion](), Name: "Unevaluated"}: true,
	// One of Verdicts, written by the runner or the engine.
	{Of: reflect.TypeFor[Workflow](), Name: "Verdict"}:                   true,
	{Of: reflect.TypeFor[Check](), Name: "Verdict"}:                      true,
	{Of: reflect.TypeOf(explore.Exploration{}.Outcome), Name: "Verdict"}: true,
}

// Redacted returns a copy of the run with its text passed through clean. Call
// it before Markdown, Comment or an encoder. See redact.Copy.
func (r Run) Redacted(clean func(string) string) Run {
	out := redact.Copy(r, clean, asWritten)
	for i, original := range r.Findings {
		f := &out.Findings[i]
		if f.FixLine != original.FixLine && strings.Contains(original.FixLine, "antifailure: ") {
			page := "https://antifailure.dev/docs/concepts/insights#records-before-and-after-the-migration"
			if strings.HasPrefix(original.FixLine, "#") {
				page = "https://antifailure.dev/docs/concepts/cloud-setup#when-it-is-meant-to-happen"
			}
			f.FixLine = ""
			f.Fix = "The name was redacted. See " + page
		}
	}
	return out
}
