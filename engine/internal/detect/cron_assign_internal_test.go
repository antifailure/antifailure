package detect

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A cron declared at the repository root with two web services also at the
// root must not be silently assigned to one of them. The platform secret is
// sent to the cron's target, so a wrong guess hands the secret to the wrong
// service. Directory evidence matches both root web services, so detection
// leaves DependsOn empty and asks which target to use, offering both names.
func TestAssignCronTargets_RootWebServicesBothListedAsOptions(t *testing.T) {
	t.Parallel()

	questions := []Question{}
	out := []schema.Service{
		{Name: "a", Kind: schema.ServiceWeb, Path: ""},
		{Name: "b", Kind: schema.ServiceWeb, Path: ""},
		{Name: "tick", Kind: schema.ServiceCron, HealthPath: "/t"},
	}
	byName := map[string]*candidate{"tick": {cronDir: ""}}
	assignCronTargets(out, byName, &questions)

	require.Empty(t, out[2].DependsOn, "both root web services match, so neither is chosen")
	require.Len(t, questions, 1, "a question replaces the silent choice")
	require.Equal(t, "cron.tick.target", questions[0].ID)
	require.ElementsMatch(t, []string{"a", "b"}, questions[0].Options, "both root web services are offered")

	// When only one web service lives where the schedule file is declared,
	// that directory is the evidence and it becomes the target with no
	// question asked.
	questions = []Question{}
	out = []schema.Service{
		{Name: "a", Kind: schema.ServiceWeb, Path: "apps/a"},
		{Name: "b", Kind: schema.ServiceWeb, Path: ""},
		{Name: "tick", Kind: schema.ServiceCron, HealthPath: "/t"},
	}
	byName = map[string]*candidate{"tick": {cronDir: "apps/a"}}
	assignCronTargets(out, byName, &questions)

	require.Equal(t, []string{"a"}, out[2].DependsOn, "the web service in the cron's directory is the target")
	require.Empty(t, questions, "one matching directory means nothing to ask")
}
