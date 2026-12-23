package uiinspect

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const terminalDoc = `{"surface":"terminal","verdict":"fail","detail":"1 defect","findings":[
 {"kind":"option_does_not_work","severity":"defect","url":"notes list --since 2024-01-15","control":"--since","viewports":[],"confidence":"high","detail":"The help names --since.","fix":"Add it.","measured":{},"reproduction":["Run notes list --since 2024-01-15"]},
 {"kind":"text_cut","severity":"advice","url":"notes list","viewports":["40 by 24"],"confidence":"high","detail":"Cut.","fix":"Wrap.","measured":{},"reproduction":[]}],
 "pages":[],"conditions":[],"users":0,"map":{"states":4,"transitions":40,"flows":[],"unreached":[],"refused":["notes remove, because it says remove","a","b","c"]},
 "walks":{"taken":0,"longest":0,"unseen":0,"ended":"finished"},"missing":["notes has no help."],"durationMs":1}`

func decoded(t *testing.T, raw string) *Report {
	t.Helper()
	r, err := Decode(json.RawMessage(raw))
	require.NoError(t, err)
	require.NotNil(t, r)
	return r
}

// A command is where a finding about a program is, and reducing it the way an
// address is reduced would leave a reader with nothing they could run.
func TestACommandIsKeptWholeAndAnAddressIsNot(t *testing.T) {
	r := decoded(t, terminalDoc)
	require.Equal(t, SurfaceTerminal, r.Surface)
	require.Equal(t, "notes list --since 2024-01-15", r.Findings[0].URL)
	require.Equal(t, "Option does not work in notes list --since 2024-01-15", Title(r.Findings[0]))

	web := decoded(t, `{"verdict":"fail","findings":[{"kind":"raw_error","severity":"defect","url":"https://host.example/a?token=abc"}]}`)
	require.Equal(t, "Raw error on /a?token=", Title(web.Findings[0]))
}

func TestAFindingAboutAProgramIsGivenItsLevel(t *testing.T) {
	policy := report.Configure(&schema.Policy{})
	got := Findings(decoded(t, terminalDoc), nil, policy)
	require.Len(t, got, 2)
	require.Equal(t, report.LevelFail, got[0].Level)
	require.Equal(t, "ui.option_does_not_work", got[0].Rule)
	require.Contains(t, got[0].Detail, "To see it: Run notes list --since 2024-01-15.")
	require.Equal(t, report.LevelWarn, got[1].Level)

	accepted := &schema.UI{Ignore: []schema.UIIgnore{{Kind: "option_does_not_work", Path: "notes list --since 2024-01-15", Reason: "next week"}}}
	require.Len(t, Findings(decoded(t, terminalDoc), accepted, policy), 1)
	require.Contains(t, Summary(decoded(t, terminalDoc), accepted), "1 accepted by the manifest.")
}

// Every order in which the surfaces can come back, or not.
func TestTheSurfacesMakeOneReport(t *testing.T) {
	web := func() *Report { return decoded(t, `{"verdict":"pass","missing":["the database"],"map":{"states":3}}`) }
	terminal := func() *Report { return decoded(t, terminalDoc) }

	require.Nil(t, Join(nil))
	require.Nil(t, Join([]*Report{nil, nil}))

	one := Join([]*Report{web()})
	require.Empty(t, one.Also)
	require.Equal(t, "Interface: 3 screens, 0 flows and 0 longer walks, up to 0 steps from the start page.", Summary(one, nil))

	lost := Join([]*Report{nil, terminal()})
	require.Equal(t, SurfaceTerminal, lost.Surface)
	require.Equal(t, "Command line: 4 screens and commands, used in 40 ways. Left alone on purpose: "+
		"notes remove, because it says remove; a; b; and 1 more.", Summary(lost, nil))

	both := Join([]*Report{web(), terminal()})
	require.Empty(t, both.Surface)
	require.Len(t, both.Also, 1)
	require.Contains(t, Summary(both, nil), "Interface: 3 screens")
	require.Contains(t, Summary(both, nil), "Command line: 4 screens")
	require.Equal(t, []string{"the database", "notes has no help."}, both.NotChecked())
	require.Nil(t, (*Report)(nil).NotChecked())
}

func TestWhatASecondSurfaceSaysIsCleanedAsWell(t *testing.T) {
	r := Join([]*Report{decoded(t, `{"verdict":"pass"}`), decoded(t, terminalDoc)})
	r.Redact(func(s string) string {
		if s == "The help names --since." {
			return "clean"
		}
		return s
	})
	require.Equal(t, "clean", r.Also[0].Findings[0].Detail)
}

func TestASecondSurfaceThatWasCutShortIsUnfinished(t *testing.T) {
	short := decoded(t, `{"surface":"terminal","verdict":"blocked","detail":"d","missing":["The time ran out before notes: NO_COLOR.","notes has no help."]}`)
	require.Equal(t, []string{"The time ran out before notes: NO_COLOR."}, Unfinished(Join([]*Report{decoded(t, `{"verdict":"pass"}`), short})))
	require.Equal(t, "Command line: d", Summary(short, nil))
}
