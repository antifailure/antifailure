package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestResolvePersona_Found(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
		{Name: "bob", Email: "bob@example.com", Login: schema.LoginPassword},
	}

	p, err := resolvePersona(ps, "alice")
	require.NoError(t, err)
	require.Equal(t, "alice", p.Name)
	require.Equal(t, "alice@example.com", p.Email)
}

func TestResolvePersona_NotFound(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := resolvePersona(ps, "charlie")
	require.Error(t, err)
	require.Equal(t, "antifailure.yaml has no test user named charlie", err.Error())
	require.NotContains(t, err.Error(), "@")
	require.NotContains(t, err.Error(), "example.com")
}

func TestResolvePersona_EmptyName(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := resolvePersona(ps, "")
	require.Error(t, err)
	require.Equal(t, "a test user name is required", err.Error())
}

func TestInboxWaitTarget_ToOnly(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := inboxWaitTarget(ps, "direct@example.com", "")
	require.NoError(t, err)
	require.Equal(t, "direct@example.com", to)
}

func TestInboxWaitTarget_PersonaOnly(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := inboxWaitTarget(ps, "", "alice")
	require.NoError(t, err)
	require.Equal(t, "alice@example.com", to)
}

func TestInboxWaitTarget_BothSet(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	_, err := inboxWaitTarget(ps, "direct@example.com", "alice")
	require.Error(t, err)
	require.Equal(t, "use --to or --persona, not both", err.Error())
}

func TestInboxWaitTarget_Neither(t *testing.T) {
	ps := []schema.Persona{
		{Name: "alice", Email: "alice@example.com", Login: schema.LoginSession},
	}

	to, err := inboxWaitTarget(ps, "", "")
	require.NoError(t, err)
	require.Equal(t, "", to)
}

func TestRenderSessionHuman(t *testing.T) {
	b := personas.SessionBundle{
		Storage: "cookie",
		Items: []personas.SessionItem{
			{Kind: "cookie", Name: "sb-abc-auth-token", Value: "COOKIE-VALUE-CANARY"},
			{Kind: "cookie", Name: "sb-abc-auth-token.0", Value: "ANOTHER-CANARY"},
		},
	}

	out := renderSessionHuman("alice", b)
	require.Equal(t, "A session for alice was made (cookie, 2 items).\nUse -o json to read it.\n", out)
	require.NotContains(t, out, "COOKIE-VALUE-CANARY")
	require.NotContains(t, out, "ANOTHER-CANARY")
	require.NotContains(t, out, "sb-abc-auth-token")
}

func TestValidateWaitSelector_Conflict(t *testing.T) {
	err := ValidateWaitSelector("direct@example.com", "alice")
	require.Error(t, err)
	require.Equal(t, "use --to or --persona, not both", err.Error())
}

func TestValidateWaitSelector_NoConflict(t *testing.T) {
	require.NoError(t, ValidateWaitSelector("direct@example.com", ""))
	require.NoError(t, ValidateWaitSelector("", "alice"))
	require.NoError(t, ValidateWaitSelector("", ""))
}

func TestWaitCommand_ConflictBeforeOrchestrator(t *testing.T) {
	// Create a minimal Env with a temp dir that has no manifest
	// so any attempt to build an orchestrator would fail
	dir := t.TempDir()
	env := &Env{
		WorkDir: dir,
		Getenv:  func(string) string { return "" },
	}

	cmd := NewInboxWaitCommand(env)
	cmd.SetArgs([]string{"--to", "direct@example.com", "--persona", "alice"})
	cmd.SetOut(bytes.NewBuffer(nil))
	cmd.SetErr(bytes.NewBuffer(nil))

	err := cmd.Execute()
	require.Error(t, err)
	require.Equal(t, "use --to or --persona, not both", err.Error())
}

func TestPrintSession_HumanFormat_NoValues(t *testing.T) {
	var buf bytes.Buffer
	env := &Env{
		Out: NewOutput(&buf, &buf),
	}

	b := personas.SessionBundle{
		Storage: "cookie",
		Items: []personas.SessionItem{
			{Kind: "cookie", Name: "sb-abc-auth-token", Value: "COOKIE-VALUE-CANARY"},
			{Kind: "cookie", Name: "sb-abc-auth-token.0", Value: "ANOTHER-CANARY"},
		},
	}

	err := PrintSession(env, "alice", b)
	require.NoError(t, err)

	out := buf.String()
	require.Equal(t, "A session for alice was made (cookie, 2 items).\nUse -o json to read it.\n", out)
	require.NotContains(t, out, "COOKIE-VALUE-CANARY")
	require.NotContains(t, out, "ANOTHER-CANARY")
	require.NotContains(t, out, "sb-abc-auth-token")
}

func TestPrintSession_JSONFormat_ContainsCanaryOnce(t *testing.T) {
	var buf bytes.Buffer
	env := &Env{
		Out: NewOutput(&buf, &buf),
	}
	env.Out.Format = FormatJSON

	b := personas.SessionBundle{
		Storage: "cookie",
		Items: []personas.SessionItem{
			{Kind: "cookie", Name: "sb-abc-auth-token", Value: "COOKIE-VALUE-CANARY"},
		},
	}

	err := PrintSession(env, "alice", b)
	require.NoError(t, err)

	out := buf.String()
	// The canary value should appear exactly once in JSON output
	require.Contains(t, out, "COOKIE-VALUE-CANARY")
	// Count occurrences - should be exactly 1
	count := bytes.Count([]byte(out), []byte("COOKIE-VALUE-CANARY"))
	require.Equal(t, 1, count, "canary value should appear exactly once in JSON output")
}
