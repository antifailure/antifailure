package schema

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A check and nothing else is the one shape that skips bringing an environment
// up, so every block that needs one is listed in the table: a manifest with a
// check and any of them is not checks only, or the runner would start nothing
// the manifest needs and report the difference as a pass.
func TestChecksOnly(t *testing.T) {
	t.Parallel()
	check := []Check{{Name: "unit", Command: "go"}}
	cases := []struct {
		name string
		m    Manifest
		want bool
	}{
		{name: "no checks is not checks only", m: Manifest{}, want: false},
		{name: "checks alone", m: Manifest{Checks: check}, want: true},
		{name: "a service needs an environment", m: Manifest{Checks: check, Services: []Service{{Name: "web"}}}},
		{name: "a workflow needs an environment", m: Manifest{Checks: check, Workflows: []Workflow{{Name: "sign-in"}}}},
		{name: "a terminal workflow needs an environment", m: Manifest{Checks: check, TerminalWorkflows: []TerminalWorkflow{{Name: "cli"}}}},
		{name: "an invariant needs a database", m: Manifest{Checks: check, Invariants: []Invariant{{Name: "orphans"}}}},
		{name: "a database needs an environment", m: Manifest{Checks: check, Database: &Database{Provider: DBDocker}}},
		{name: "a datastore needs an environment", m: Manifest{Checks: check, Datastores: []Datastore{{Name: "cache"}}}},
		{name: "a chaos block needs an environment", m: Manifest{Checks: check, Chaos: &Chaos{}}},
		{name: "a load block needs an environment", m: Manifest{Checks: check, Load: &Load{}}},
		{name: "an explore block needs an environment", m: Manifest{Checks: check, Explore: &Explore{}}},
		{name: "a fidelity block needs an environment", m: Manifest{Checks: check, Fidelity: &Fidelity{}}},
		{name: "a security block needs an environment", m: Manifest{Checks: check, Security: &Security{}}},
		{name: "a change block needs an environment", m: Manifest{Checks: check, Change: &Change{}}},
		{name: "a diversity block needs an environment", m: Manifest{Checks: check, Diversity: &Diversity{}}},
		{name: "a persona needs an environment", m: Manifest{Checks: check, Personas: []Persona{{Name: "owner"}}}},
		{name: "an auth block needs an environment", m: Manifest{Checks: check, Auth: &Auth{}}},
		{name: "an egress block needs an environment", m: Manifest{Checks: check, Egress: &Egress{}}},
		{name: "an insights block needs an environment", m: Manifest{Checks: check, Insights: &Insights{}}},
		{name: "an oracle block needs an environment", m: Manifest{Checks: check, Oracle: &Oracle{}}},
		{name: "a policy block alone does not", m: Manifest{Checks: check, Policy: &Policy{CheckFailed: PolicyWarn}}, want: true},
		{name: "a runtime block alone does not", m: Manifest{Checks: check, Runtime: &Runtime{}}, want: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, c.m.ChecksOnly())
		})
	}
}

// The default is ten minutes, and a timeout the manifest names replaces it. An
// unparseable or non positive value is not run with as written: it falls back
// to the default, because a check with a zero timeout would be stopped before
// it started.
func TestEffectiveTimeout(t *testing.T) {
	t.Parallel()
	cases := []struct {
		timeout string
		want    time.Duration
	}{
		{"", DefaultCheckTimeout},
		{"90s", 90 * time.Second},
		{"15m", 15 * time.Minute},
		{"2h", 2 * time.Hour},
		{"soon", DefaultCheckTimeout},
		{"0s", DefaultCheckTimeout},
		{"-5m", DefaultCheckTimeout},
	}
	for _, c := range cases {
		t.Run(c.timeout, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.want, Check{Name: "unit", Command: "go", Timeout: c.timeout}.EffectiveTimeout())
		})
	}
	require.Equal(t, 10*time.Minute, DefaultCheckTimeout)
}
