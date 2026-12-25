package env

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A page that asks for a username is signed in to with the persona's own username
// attribute. The runner is told it under the name it reads, and a persona without one
// is told nothing, so the runner types the address there instead.
func TestThePersonasUsernameReachesTheRunner(t *testing.T) {
	o := &Orchestrator{opts: Options{Manifest: &schema.Manifest{Personas: []schema.Persona{
		{Name: "owner", Email: "owner@example.test", Attributes: map[string]string{"username": "olive", "plan": "free"}},
		{Name: "member", Email: "member@example.test"},
	}}}}

	raw, err := json.Marshal(o.personaDocs(nil))
	require.NoError(t, err)
	var docs []map[string]any
	require.NoError(t, json.Unmarshal(raw, &docs))
	require.Len(t, docs, 2)
	require.Equal(t, "olive", docs[0]["username"])
	require.NotContains(t, docs[1], "username")
}
