package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestResolvePersona_Found(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
		{Name: "bob", Email: "bob@example.com", Login: schema.LoginPassword},
	}

	p, err := cli.ResolvePersona(ps, "alice")
	require.NoError(t, err)
	require.Equal(t, "alice", p.Name)
	require.Equal(t, "alice@example.com", p.Email)
}

func TestResolvePersona_NotFound(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := cli.ResolvePersona(ps, "charlie")
	require.Error(t, err)
	require.Equal(t, "no persona named charlie is declared", err.Error())
	require.NotContains(t, err.Error(), "@")
	require.NotContains(t, err.Error(), "example.com")
}

func TestResolvePersona_EmptyName(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := cli.ResolvePersona(ps, "")
	require.Error(t, err)
	require.Equal(t, "persona name is required", err.Error())
}

func TestInboxWaitTarget_ToOnly(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := cli.InboxWaitTarget(ps, "direct@example.com", "")
	require.NoError(t, err)
	require.Equal(t, "direct@example.com", to)
}

func TestInboxWaitTarget_PersonaOnly(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := cli.InboxWaitTarget(ps, "", "alice")
	require.NoError(t, err)
	require.Equal(t, "alice@example.com", to)
}

func TestInboxWaitTarget_BothSet(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := cli.InboxWaitTarget(ps, "direct@example.com", "alice")
	require.Error(t, err)
	require.Equal(t, "use --to or --persona, not both", err.Error())
}

func TestInboxWaitTarget_Neither(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := cli.InboxWaitTarget(ps, "", "")
	require.NoError(t, err)
	require.Equal(t, "", to)
}

func TestRenderSessionHuman(t *testing.T) {
	b := cli.PersonaSessionBundle{
		Storage: "cookie",
		Items: []cli.PersonaSessionItem{
			{Kind: "cookie", Name: "sb-abc-auth-token", Value: "COOKIE-VALUE-CANARY"},
			{Kind: "cookie", Name: "sb-abc-auth-token.0", Value: "ANOTHER-CANARY"},
		},
	}

	out := cli.RenderSessionHuman("alice", b)
	require.Equal(t, "A session for alice was made (cookie, 2 items).\nUse -o json to read it.\n", out)
	require.NotContains(t, out, "COOKIE-VALUE-CANARY")
	require.NotContains(t, out, "ANOTHER-CANARY")
	require.NotContains(t, out, "sb-abc-auth-token")
}
