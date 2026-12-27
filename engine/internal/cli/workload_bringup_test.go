package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/workload"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

type foundEnvironment struct {
	workload.Runner
	found env.Found
	// under is what is there once the lock is held.
	under   env.Found
	findErr error
	mine    bool
	upErr   error
	ups     int
	td      *env.Teardown
	downErr error
}

func (f *foundEnvironment) EnvID() string { return "main-1" }

func (f *foundEnvironment) Find(context.Context, bool) (env.Found, error) { return f.found, f.findErr }

func (f *foundEnvironment) UpIfNone(context.Context, bool) (env.Found, bool, error) {
	f.ups++
	return f.under, f.mine, f.upErr
}

func (f *foundEnvironment) Down(context.Context) (*env.Teardown, error) { return f.td, f.downErr }

func TestARunStartsAnEnvironmentOnlyWhenNoneIsThere(t *testing.T) {
	stopped := env.Found{There: true, Stopped: "web is exited"}
	for _, c := range []struct {
		name string
		o    foundEnvironment
		ups  int
		err  string
	}{
		{"none", foundEnvironment{mine: true}, 1, ""},
		{"none, and it does not start", foundEnvironment{mine: true, upErr: errors.New("web did not start")}, 1, "web did not start"},
		{"none, and the start is refused", foundEnvironment{upErr: errors.New("somebody else has it")}, 1, "somebody else has it"},
		{"one is up", foundEnvironment{found: env.Found{There: true}}, 0, ""},
		{"one is there and stopped", foundEnvironment{found: stopped}, 0, "web is exited. It may still be starting"},
		{"one came up before the lock", foundEnvironment{under: env.Found{There: true}}, 1, ""},
		{"one came before the lock and is not ready", foundEnvironment{under: stopped}, 1, "web is exited. It may still be starting"},
		{"its database is left", foundEnvironment{found: env.Found{Left: "the database br-7"}, under: env.Found{Left: "the database br-7"}}, 1, ""},
		{"nobody can say", foundEnvironment{findErr: errors.New("the cluster does not answer")}, 0, "the cluster does not answer"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := &Env{Out: NewOutput(&bytes.Buffer{}, &bytes.Buffer{}), Getenv: func(string) string { return "" }}
			mine, left, err := bringUpIfNone(e, &c.o, false)(context.Background())
			if c.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, c.err)
			}
			require.Equal(t, c.ups, c.o.ups)
			require.Equal(t, c.o.mine, mine, "whether the run may remove it")
			require.Equal(t, c.o.under.Left, left)
		})
	}
}

// A service that does not start prints what it wants, and the console shows it.
func TestAWorkloadResultHoldsNoSecret(t *testing.T) {
	const secret = "pa55-of-the-database"
	says := errors.New("web did not start: cannot reach postgres://app:" + secret + "@db/shop")
	stopped := errors.New("stopped")
	for name, o := range map[string]foundEnvironment{
		"looking":  {findErr: says},
		"starting": {mine: true, upErr: says},
		"removing": {mine: true, upErr: stopped, downErr: says},
		"removing one piece": {mine: true, upErr: stopped, td: &env.Teardown{
			Pending: []provider.PendingResource{{Kind: "network", ID: "n", Reason: says.Error()}}}},
		"removing because of --teardown": {found: env.Found{There: true, Stopped: "web is exited"}, downErr: says},
	} {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			e := &Env{
				Out: NewOutput(&out, &out), Clock: clock.New(), Redactor: redact.New(),
				Getenv: func(string) string { return "" },
			}
			e.Redactor.Register(secret)
			plan, err := workload.Parse(workload.Request{Kind: "agents"})
			require.NoError(t, err)
			res, err := workload.Execute(context.Background(), workload.Options{
				Plan: plan, Runner: &o, Clock: e.Clock, BringUp: bringUpIfNone(e, &o, false),
				Teardown: name == "removing because of --teardown",
			})
			require.NoError(t, err)
			cleanWorkloadResult(res, cleanerFor(e))
			file := t.TempDir() + "/result.json"
			require.NoError(t, writeWorkloadResult(e, res, file))
			written, err := os.ReadFile(file)
			require.NoError(t, err)
			require.Contains(t, string(written), "web did not start", "the reason itself is gone")
			require.NotContains(t, string(written), secret, "the result file")
			sent, err := json.Marshal(res)
			require.NoError(t, err)
			require.NotContains(t, string(sent), secret, "what goes to the control plane")
			e.Out.Error(workloadExit(res))
			require.NotContains(t, out.String(), secret, "the output")
		})
	}
}

// Everybody who can read the project reads the log of a CI job.
func TestAWorkloadResultQuotesNoRowInCI(t *testing.T) {
	const says = `invalid input syntax for type integer: "zedekiah"`
	for ci, quoted := range map[string]bool{"true": false, "": true} {
		e := &Env{Redactor: redact.New(), Getenv: func(k string) string { return map[string]string{"CI": ci}[k] }}
		res := &workload.Result{Detail: says, Teardown: &workload.TeardownResult{Error: says}}
		cleanWorkloadResult(res, reasonCleaner(e))
		for _, got := range []string{res.Detail, res.Teardown.Error} {
			require.Contains(t, got, "invalid input syntax")
			require.Equal(t, quoted, strings.Contains(got, "zedekiah"), got)
		}
	}
}
