package env

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// fakeDriver is an application that sends mail in each pass.
type fakeDriver struct {
	ran     []string
	mail    map[string]int
	sent    []local.Message
	fail    string
	blocked string
	empty   string
	noUsers bool
}

func (f *fakeDriver) pass(name string) (*explore.Report, error) {
	f.ran = append(f.ran, name)
	if f.fail == name {
		return nil, errors.New("runner exited 1")
	}
	if f.empty == name {
		return nil, nil
	}
	for range f.mail[name] {
		f.sent = append(f.sent, local.Message{Kind: "email"})
	}
	x := explore.Exploration{Name: name}
	x.Outcome.Verdict = "pass"
	if f.blocked == name {
		x.Outcome.Verdict = "blocked"
	}
	return &explore.Report{Explorations: []explore.Exploration{x}}, nil
}

func (f *fakeDriver) Explore(context.Context, ExploreOptions) (*explore.Report, error) {
	return f.pass("explore")
}

func (f *fakeDriver) AccessProbe(context.Context, AccessProbeOptions) (*explore.Report, error) {
	if f.noUsers {
		return nil, personas.ErrNoUsersTable
	}
	return f.pass("access")
}

func (f *fakeDriver) Test(context.Context, TestOptions) (*TestReport, error) {
	if _, err := f.pass("test"); err != nil {
		return nil, err
	}
	return &TestReport{Results: []WorkflowResult{{Workflow: "sign-in"}}}, nil
}

func (f *fakeDriver) ReadPages(_ context.Context, opts PageReading) (*samepage.Side, error) {
	if _, err := f.pass("pages"); err != nil {
		return nil, err
	}
	return &samepage.Side{Visits: opts.Visits}, nil
}

func drove(ctx context.Context, d baselineDriver, m *schema.Manifest, runner string) error {
	_, err := driveBaseline(ctx, d, m, runner, func(drive func()) { drive() })
	return err
}

func driven() *schema.Manifest {
	return &schema.Manifest{
		Workflows: []schema.Workflow{{Name: "sign-in"}},
		Explore:   &schema.Explore{Enabled: true, Goals: []schema.Goal{{Name: "g"}}},
		Security:  &schema.Security{Access: &schema.SecurityAccess{Objects: []schema.AccessObject{{ID: "1"}}}},
	}
}

func TestDriveBaseline_DoesWhatTheChangeWasPutThrough(t *testing.T) {
	d := &fakeDriver{}
	require.NoError(t, drove(context.Background(), d, driven(), ""))
	require.Equal(t, []string{"explore", "access", "test"}, d.ran)
	results, err := driveBaseline(context.Background(), &fakeDriver{}, driven(), "", func(drive func()) { drive() })
	require.NoError(t, err)
	require.Len(t, results, 1, "the results of the workflows are handed on")

	d = &fakeDriver{noUsers: true}
	require.NoError(t, drove(t.Context(), d, driven(), ""))
	require.Equal(t, []string{"explore", "test"}, d.ran)
}

func TestDriveBaselineWithoutTasks(t *testing.T) {
	m := driven()
	m.Workflows = nil
	d := &fakeDriver{fail: "test", mail: map[string]int{"access": 1}}
	require.NoError(t, drove(t.Context(), d, m, ""))
	require.Equal(t, []string{"explore", "access"}, d.ran)
	require.Len(t, d.sent, 1)

	m.TerminalWorkflows = []schema.TerminalWorkflow{{Name: "help"}}
	require.ErrorContains(t, drove(t.Context(), d, m, ""), "runner exited")
}

func TestDriveBaseline_APassThatDidNotRunIsNotAMeasurement(t *testing.T) {
	for _, pass := range []string{"explore", "access", "test"} {
		require.Error(t, drove(context.Background(), &fakeDriver{fail: pass}, driven(), ""), pass)
	}
	// The runner says this without an error, when nobody could sign in.
	for _, pass := range []string{"explore", "access"} {
		require.ErrorContains(t, drove(context.Background(), &fakeDriver{blocked: pass}, driven(), ""), "blocked", pass)
		require.ErrorContains(t, drove(context.Background(), &fakeDriver{empty: pass}, driven(), ""), "nothing", pass)
	}
}

// The counts of our own console: 24 in the goals and workflows and two when the
// access probe signs in.
func TestDriveBaseline_OnlyMailTheChangeAddsIsReported(t *testing.T) {
	sent := func(mail map[string]int) []local.Message {
		d := &fakeDriver{mail: mail}
		require.NoError(t, drove(context.Background(), d, driven(), ""))
		return d.sent
	}
	base := sent(map[string]int{"explore": 8, "access": 2, "test": 16})
	for name, tc := range map[string]struct {
		change map[string]int
		extra  int
	}{
		"nothing new":                     {map[string]int{"explore": 8, "access": 2, "test": 16}, 0},
		"one more in a workflow":          {map[string]int{"explore": 8, "access": 2, "test": 17}, 1},
		"one more only while being asked": {map[string]int{"explore": 8, "access": 3, "test": 16}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := sideeffect.New().Probe(context.Background(), security.Input{Policy: report.Policy{
				Security: map[report.PolicyKey]report.Level{sideeffect.RuleExternalCall: report.LevelWarn},
			}}.WithRunArtifacts(security.RunArtifacts{
				Decisions: []local.Decision{}, Messages: sent(tc.change), Baseline: &security.Baseline{Messages: base},
			}))
			require.NoError(t, err)
			if tc.extra == 0 {
				require.Empty(t, got)
				return
			}
			require.Len(t, got, 1)
			require.Equal(t, tc.extra, got[0].Count)
		})
	}
}
