package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/cli/cilive"
	"github.com/antifailure/antifailure/engine/internal/clock"
)

// Whoever opens a pull request chooses the names of its files, and a build service
// takes a line that begins with two colons for a command of its own.
func TestAProgressLineIsAlwaysOneLine(t *testing.T) {
	t.Parallel()
	for said, want := range map[string]string{
		"because a\n::error::hidden is part of it":    "because a ::error::hidden is part of it",
		"because a\r\n::error::x":                     "because a  ::error::x",
		"a\u2028b\u2029c\td\u0085e":                   "a b c de",
		"red \x1b[31mtext\x1b[0m and a bell\a":        "red [31mtext[0m and a bell",
		"turned \u202egnp.exe\u202c, hid\u200bden":    "turned gnp.exe, hidden",
		"apps/crème brûlée/größe 2.tsx is part of it": "apps/crème brûlée/größe 2.tsx is part of it",
		// GitHub still knows ##[ and Azure Pipelines ##vso[, wherever they stand.
		"because a/##[error]b.tsx is part of it":           "because a/# #[error]b.tsx is part of it",
		"because a/##vso[task.setvariable]b is part of it": "because a/# #vso[task.setvariable]b is part of it",
		"because a/##VsO[x]b and ##[group]c":               "because a/# #VsO[x]b and # #[group]c",
		"##[error]x":                                       "# #[error]x",
		"##vso[task.complete]x":                            "# #vso[task.complete]x",
		"::error::x":                                       ": :error::x",
		" \t ::error::x":                                   "   : :error::x",
		"###[error]x":                                      "## #[error]x",
		":::error::x":                                      ": ::error::x",
		"a #\u200b#[error]x":                               "a # #[error]x",
		"a ##v\u200bso\x1b[x]":                             "a # #vso[x]",
		":\u2060:error::x":                                 ": :error::x",
		"because a/::error::b.tsx is part of it":           "because a/::error::b.tsx is part of it",
		"because src/std::vector.cpp is part of it":        "because src/std::vector.cpp is part of it",
		"## a heading [x] and #[x]":                        "## a heading [x] and #[x]",
		"two  spaces   stay":                               "two  spaces   stay",
	} {
		var buf cilive.Buffer
		p := cli.NewProgress(cli.NewOutput(&buf, &buf), clock.NewFake(epoch))
		p.Step(said)
		p.Close()
		require.Equal(t, "  "+want+"\n", buf.String(), "%q", said)
	}
}
