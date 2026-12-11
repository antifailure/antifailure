package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The draft says how the personas sign in, and when that is an emailed code it
// says why and how to switch, because Posthouse has both an emailed code and a
// password form and the personas typed a password (sixth Posthouse proof).
func TestInit_SaysWhenPersonasSignInByEmailedCode(t *testing.T) {
	draft := &schema.Manifest{Personas: []schema.Persona{
		{Name: "owner", Email: "owner@example.test", Login: schema.LoginEmailCode},
		{Name: "member", Email: "member@example.test", Login: schema.LoginEmailCode},
	}}
	got := assumedByConstruction(draft)["personas"]
	require.Contains(t, got, "emailed code")
	require.Contains(t, got, "change login to password")
	require.NotContains(t, got, "with a password,")

	draft.Personas[1].Login = schema.LoginPassword
	require.Contains(t, assumedByConstruction(draft)["personas"], "sign in with a password")
}
